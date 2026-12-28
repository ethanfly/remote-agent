package api

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/json"
	"fmt"
	"github.com/ethanfly/remote-agent/internal/store"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"
)

type preferences struct {
	Start, End, Zone string
	Minutes          int
	Channels         map[string]string
}

func (p preferences) quiet(now time.Time) bool {
	loc, err := time.LoadLocation(p.Zone)
	if err != nil {
		return true
	}
	clock := now.In(loc).Format("15:04")
	if p.Start > p.End {
		return clock >= p.Start || clock < p.End
	}
	return clock >= p.Start && clock < p.End
}
func (s *Server) preferences(owner string) (preferences, cipher.AEAD, error) {
	p := preferences{Minutes: 10, Zone: "UTC", Channels: map[string]string{}}
	block, _ := aes.NewCipher(s.notificationKey(owner, "settings"))
	box, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return p, nil, err
	}
	var data []byte
	ok, err := s.store.GetSetting(context.Background(), "notify/"+owner, &data)
	if !ok || err != nil {
		return p, box, err
	}
	raw, err := box.Open(nil, nil, data, nil)
	if err != nil {
		return p, nil, err
	}
	err = json.Unmarshal(raw, &p)
	return p, box, err
}

var botToken = regexp.MustCompile("^[0-9]+:[A-Za-z0-9_-]+$")
var chatID = regexp.MustCompile("^(-?[0-9]+|@[A-Za-z0-9_]+)$")
var barkKey = regexp.MustCompile("^[A-Za-z0-9_-]+$")

func publicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return false
	}
	if ip.Is6() && !netip.MustParsePrefix("2000::/3").Contains(ip) {
		return false
	}
	for _, prefix := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "192.88.99.0/24", "198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "2001::/23", "2001:db8::/32", "2002::/16"} {
		if netip.MustParsePrefix(prefix).Contains(ip) {
			return false
		}
	}
	return true
}
func validChannel(kind, value string) bool {
	if len(value) > 4096 {
		return false
	}
	switch kind {
	case "telegram":
		token, chat, _ := strings.Cut(value, " ")
		return botToken.MatchString(token) && chatID.MatchString(chat)
	case "bark":
		return barkKey.MatchString(value)
	case "push":
		var sub subscription
		if json.Unmarshal([]byte(value), &sub) != nil {
			return false
		}
		if _, _, err := sub.decode(); err != nil {
			return false
		}
		value = sub.Endpoint
	case "wecom", "feishu", "webhook":
	default:
		return false
	}
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.Port() != "" && u.Port() != "443" {
		return false
	}
	if ip, err := netip.ParseAddr(u.Hostname()); err == nil && !publicIP(ip) {
		return false
	}
	switch kind {
	case "wecom":
		return u.Host == "qyapi.weixin.qq.com" && u.Path == "/cgi-bin/webhook/send" && u.Query().Get("key") != ""
	case "feishu":
		return u.Host == "open.feishu.cn" && strings.HasPrefix(u.Path, "/open-apis/bot/v2/hook/") && len(strings.TrimPrefix(u.Path, "/open-apis/bot/v2/hook/")) > 0
	}
	return u.Hostname() != "localhost"
}
func (s *Server) handleNotifications(w http.ResponseWriter, r *http.Request) {
	owner := currentUser(r).ID
	s.notifyMu.Lock()
	defer s.notifyMu.Unlock()
	p, box, err := s.preferences(owner)
	if err != nil {
		writeError(w, 500, "通知配置读取失败")
		return
	}
	if r.Method == "POST" {
		var change preferences
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768)).Decode(&change) != nil {
			writeError(w, 400, "格式错误")
			return
		}
		_, zoneErr := time.LoadLocation(change.Zone)
		_, startErr := time.Parse("15:04", change.Start)
		_, endErr := time.Parse("15:04", change.End)
		if zoneErr != nil || change.Zone == "" || change.Minutes < 1 || change.Minutes > 1440 || (change.Start != "" || change.End != "") && (startErr != nil || endErr != nil || len(change.Start) != 5 || len(change.End) != 5) {
			writeError(w, 400, "请检查时区、时段和长任务分钟数")
			return
		}
		for kind, v := range change.Channels {
			if v == "" {
				delete(p.Channels, kind)
				continue
			}
			if !validChannel(kind, v) {
				writeError(w, 400, "通知渠道格式或地址无效")
				return
			}
			p.Channels[kind] = v
		}
		p.Start, p.End, p.Zone, p.Minutes = change.Start, change.End, change.Zone, change.Minutes
		raw, _ := json.Marshal(p)
		if s.store.SetSetting(r.Context(), "notify/"+owner, box.Seal(nil, nil, raw, nil)) != nil {
			writeError(w, 500, "通知保存失败")
			return
		}
		slog.Info("notification settings updated", "owner", owner, "channels", len(p.Channels))
	}
	for kind := range p.Channels {
		p.Channels[kind] = "已配置"
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, struct {
		preferences
		PublicKey string
	}{p, publicKey(s.vapid(owner))})
}

// Resolve once and dial the checked address directly. Disable environment proxies and redirects.
func dialPublic(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != "443" {
		return nil, fmt.Errorf("invalid destination")
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	for _, ip := range ips {
		if publicIP(ip) {
			return (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		}
	}
	return nil, fmt.Errorf("private destination")
}

var noticeClient = &http.Client{Timeout: 8 * time.Second, Transport: &http.Transport{DialContext: dialPublic, MaxResponseHeaderBytes: 16384, IdleConnTimeout: 30 * time.Second}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type notice struct{ Title, URL string }

func (s *Server) requestNotice(owner, kind, value string, n notice) (*http.Request, error) {
	if !validChannel(kind, value) {
		return nil, fmt.Errorf("invalid channel")
	}
	text := n.Title + "\n" + n.URL
	var payload any = n
	switch kind {
	case "wecom":
		payload = map[string]any{"msgtype": "text", "text": map[string]string{"content": text}}
	case "feishu":
		payload = map[string]any{"msg_type": "text", "content": map[string]string{"text": text}}
	case "telegram":
		token, chat, _ := strings.Cut(value, " ")
		value = "https://api.telegram.org/bot" + token + "/sendMessage"
		payload = map[string]any{"chat_id": chat, "text": text, "disable_web_page_preview": true}
	case "bark":
		payload = map[string]string{"device_key": value, "title": "Remote Agent", "body": n.Title, "url": n.URL}
		value = "https://api.day.app/push"
	case "push":
		var sub subscription
		json.Unmarshal([]byte(value), &sub)
		body, _ := json.Marshal(n)
		return pushRequest(sub, body, s.vapid(owner), s.cfg.PublicURL)
	}
	raw, _ := json.Marshal(payload)
	req, err := http.NewRequest("POST", value, bytes.NewReader(raw))
	if err == nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, err
}
func deliverNotice(client *http.Client, req *http.Request, kind string) bool {
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return false
	}
	if kind == "push" || kind == "webhook" {
		return true
	}
	var result struct {
		Errcode, Code *int
		OK            bool
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 8192)).Decode(&result) != nil {
		return false
	}
	switch kind {
	case "wecom":
		return result.Errcode != nil && *result.Errcode == 0
	case "feishu":
		return result.Code != nil && *result.Code == 0
	case "telegram":
		return result.OK
	case "bark":
		return result.Code != nil && *result.Code == 200
	}
	return false
}

var noticeTitles = map[string]string{"down": "服务巡检异常", "recovered": "服务已恢复", "report": "工作报告已生成", "completed": "后台任务已完成", "failed": "后台任务失败", "approval": "有操作等待审批", "long": "后台任务仍在运行"}

func (s *Server) notify(owner, id, event string, revision int64) {
	p, _, err := s.preferences(owner)
	if err != nil || len(p.Channels) == 0 {
		return
	}
	if !s.store.ClaimNotification(fmt.Sprintf("%s/%s/%s/%d", owner, id, event, revision)) || p.quiet(time.Now()) {
		return
	}
	target := "task"
	if event == "approval" {
		target = "approval"
	}
	n := notice{noticeTitles[event], strings.TrimRight(s.cfg.PublicURL, "/") + "/#" + target + "=" + url.QueryEscape(id)}
	for kind, value := range p.Channels {
		req, err := s.requestNotice(owner, kind, value, n)
		ok := err == nil && deliverNotice(s.notifications, req, kind)
		slog.Info("notification delivery", "owner", owner, "event", event, "channel", kind, "success", ok)
	}
}
func (s *Server) taskNotice(t store.Task) {
	if event := taskEvent(t); event != "" {
		go s.notify(t.Owner, t.ID, event, t.Revision)
	}
}
func taskEvent(t store.Task) string {
	if t.State != "completed" && t.State != "failed" {
		return ""
	}
	if len(t.Input.Workflow) == 1 && len(t.Plan) == 1 {
		switch t.Plan[0].Health {
		case "up", "stale":
			return ""
		case "down", "recovered":
			return t.Plan[0].Health
		}
		if t.Input.Workflow[0].Kind == "report" && t.State == "completed" {
			return "report"
		}
	}
	return t.State
}
func (s *Server) watchLong(ctx context.Context, owner, id string, elapsed int64) {
	p, _, err := s.preferences(owner)
	if err != nil || len(p.Channels) == 0 {
		return
	}
	timer := time.NewTimer(time.Duration(p.Minutes)*time.Minute - time.Duration(elapsed)*time.Millisecond)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return
	case <-timer.C:
		if ctx.Err() == nil {
			s.notify(owner, id, "long", 0)
		}
	}
}
