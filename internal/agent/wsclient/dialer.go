package wsclient

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// Fake-IP ranges commonly assigned by transparent proxy / router DNS (Clash,
// sing-box, OpenClash): 198.18.0.0/15. Dialing a fake-IP forces all traffic into
// the tunnel, where tunnel idle/lifetime limits cut long-lived WSS sessions.
func isFakeIP(ip net.IP) bool {
	v4 := ip.To4()
	return v4 != nil && v4[0] == 198 && (v4[1] == 18 || v4[1] == 19)
}

func isPublicRoutableIPv4(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil || isFakeIP(v4) {
		return false
	}
	if v4[0] == 0 || v4[0] == 10 || v4[0] == 127 || v4[0] >= 224 {
		return false
	}
	if v4[0] == 169 && v4[1] == 254 {
		return false
	}
	if v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31 {
		return false
	}
	if v4[0] == 192 && v4[1] == 168 {
		return false
	}
	if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
		return false
	}
	return true
}

// dohResolve resolves A records via IP-literal DNS-over-HTTPS endpoints (no
// system DNS dependency, Proxy disabled so tunnel DNS hijack cannot interfere).
func dohResolve(ctx context.Context, host string) []string {
	type dohAnswer struct {
		Type int    `json:"type"`
		Data string `json:"data"`
	}
	type dohResp struct {
		Answer []dohAnswer `json:"Answer"`
	}
	endpoints := []string{
		"https://223.5.5.5/resolve?name=" + url.QueryEscape(host) + "&type=A",
		"https://120.53.53.53/resolve?name=" + url.QueryEscape(host) + "&type=A",
		"https://1.1.1.1/dns-query?name=" + url.QueryEscape(host) + "&type=A",
	}
	transport := &http.Transport{Proxy: nil, DialContext: (&net.Dialer{Timeout: 3 * time.Second}).DialContext}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 4 * time.Second}

	seen := map[string]bool{}
	var out []string
	for _, ep := range endpoints {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ep, nil)
		if err != nil {
			continue
		}
		req.Header.Set("Accept", "application/dns-json")
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			continue
		}
		var dr dohResp
		if err := json.Unmarshal(b, &dr); err != nil {
			continue
		}
		for _, a := range dr.Answer {
			ip := net.ParseIP(strings.TrimSpace(a.Data))
			if isPublicRoutableIPv4(ip) {
				s := ip.String()
				if !seen[s] {
					seen[s] = true
					out = append(out, s)
				}
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

// resolveDirectCandidates returns real server IPs to dial directly when fake-IP
// interception is detected (or cfg.DirectIP is explicitly set).
func (c *Client) resolveDirectCandidates(ctx context.Context, host string) ([]string, bool) {
	if c.cfg.DisableDirectIP {
		return nil, false
	}
	c.dialMu.Lock()
	if !c.directCooldownUntil.IsZero() && time.Now().Before(c.directCooldownUntil) {
		c.dialMu.Unlock()
		return nil, false
	}
	// Reuse last verified working direct IP first so reconnects are fast.
	if c.lastGoodDirectIP != "" {
		ip := c.lastGoodDirectIP
		c.dialMu.Unlock()
		return []string{ip}, true
	}
	c.dialMu.Unlock()

	if cfgIP := strings.TrimSpace(c.cfg.DirectIP); cfgIP != "" {
		if ip := net.ParseIP(cfgIP); ip != nil {
			return []string{ip.String()}, true
		}
	}
	if envIP := strings.TrimSpace(getenvDirectIP()); envIP != "" {
		if ip := net.ParseIP(envIP); ip != nil {
			return []string{ip.String()}, true
		}
	}

	if net.ParseIP(host) != nil {
		return nil, false
	}
	sysIPs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil {
		return nil, false
	}
	hasFake := false
	for _, s := range sysIPs {
		if isFakeIP(s.IP) {
			hasFake = true
			break
		}
	}
	if !hasFake {
		return nil, false
	}
	real := dohResolve(ctx, host)
	if len(real) > 0 {
		c.logger.Info("fake-IP DNS detected; dialing server directly via DoH-resolved IP", "fake_count", len(sysIPs), "direct_ips", real)
	}
	return real, len(real) > 0
}

// dialAgentWebSocket dials the WSS endpoint, optionally through a direct IP with
// TLS SNI/certificate verification still bound to the original hostname.
func (c *Client) dialAgentWebSocket(ctx context.Context, wsURL string, headers http.Header) (*websocket.Conn, *http.Response, bool, error) {
	u, err := url.Parse(wsURL)
	if err != nil {
		return nil, nil, false, err
	}
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		if u.Scheme == "wss" {
			port = "443"
		} else {
			port = "80"
		}
	}
	directIPs, useDirect := c.resolveDirectCandidates(ctx, host)
	if !useDirect || len(directIPs) == 0 {
		conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: headers})
		return conn, resp, false, err
	}

	baseTr, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: headers})
		return conn, resp, false, err
	}
	tr := baseTr.Clone()
	// Crucial: never send the direct connection through an HTTP proxy — we are
	// explicitly trying to reach the server IP directly.
	tr.Proxy = nil
	origDial := tr.DialContext
	directAddrs := make([]string, 0, len(directIPs))
	for _, ip := range directIPs {
		directAddrs = append(directAddrs, net.JoinHostPort(ip, port))
	}
	targetAddr := net.JoinHostPort(host, port)
	tr.DialContext = func(dctx context.Context, network, addr string) (net.Conn, error) {
		if strings.EqualFold(addr, targetAddr) {
			d := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 15 * time.Second}
			var lastErr error
			for _, da := range directAddrs {
				conn, err := d.DialContext(dctx, network, da)
				if err == nil {
					return conn, nil
				}
				lastErr = err
			}
			// Fall back to normal resolution so misconfigured direct IP never strands us.
			c.logger.Warn("direct IP dial failed; falling back to system resolver", "target", targetAddr, "err", lastErr)
		}
		return origDial(dctx, network, addr)
	}
	hc := &http.Client{Transport: tr}
	conn, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: headers,
		HTTPClient: hc,
	})
	if err != nil {
		tr.CloseIdleConnections()
		return conn, resp, false, fmt.Errorf("%w (direct dial attempted)", err)
	}
	// A secondary media connection must not replace the main connection's
	// transport. The upgraded socket is independent of this idle pool.
	if strings.HasSuffix(u.Path, "/ws/agent/video") {
		tr.CloseIdleConnections()
		return conn, resp, true, nil
	}
	// Keep transport alive while connection is open (websocket hijacks the conn).
	c.dialMu.Lock()
	c.directTransport = tr
	c.lastGoodDirectIP = directIPs[0]
	c.dialMu.Unlock()
	return conn, resp, true, nil
}

func (c *Client) closeDirectTransport() {
	c.dialMu.Lock()
	tr := c.directTransport
	c.directTransport = nil
	c.dialMu.Unlock()
	if tr != nil {
		tr.CloseIdleConnections()
	}
}

func getenvDirectIP() string { return os.Getenv("RA_DIRECT_IP") }

func (c *Client) noteDirectResult(usedDirect bool, connectedFor time.Duration) {
	c.dialMu.Lock()
	defer c.dialMu.Unlock()
	if !usedDirect {
		return
	}
	if connectedFor >= 60*time.Second {
		c.directShortFailCount = 0
		return
	}
	c.directShortFailCount++
	if c.directShortFailCount >= 3 {
		c.directCooldownUntil = time.Now().Add(10 * time.Minute)
		c.lastGoodDirectIP = ""
		c.directShortFailCount = 0
		c.logger.Warn("direct-IP connections dropped quickly 3 times; disabling direct IP for 10 minutes")
	}
}
