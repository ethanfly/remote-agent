package api_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"
)

func startFakeSSH(t *testing.T, password string) (string, int, *[]string, func()) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if string(pass) != password {
				return nil, ssh.ErrNoAuth
			}
			return nil, nil
		},
	}
	cfg.AddHostKey(signer)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var cmds []string
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				sconn, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					_ = c.Close()
					return
				}
				defer sconn.Close()
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					if nc.ChannelType() != "session" {
						_ = nc.Reject(ssh.UnknownChannelType, "session only")
						continue
					}
					ch, chReqs, err := nc.Accept()
					if err != nil {
						continue
					}
					go func() {
						defer ch.Close()
						for req := range chReqs {
							if req.Type != "exec" {
								_ = req.Reply(false, nil)
								continue
							}
							var payload struct{ Command string }
							if err := ssh.Unmarshal(req.Payload, &payload); err != nil {
								_ = req.Reply(false, nil)
								continue
							}
							_ = req.Reply(true, nil)
							mu.Lock()
							cmds = append(cmds, payload.Command)
							mu.Unlock()
							cmd := payload.Command
							switch {
							case strings.Contains(cmd, "uname -m"):
								_, _ = io.WriteString(ch, "x86_64\n")
							case strings.Contains(cmd, "printf '%s\\n' \"$HOME\""):
								_, _ = io.WriteString(ch, "/home/tester\n")
							case strings.Contains(cmd, "base64 -d"):
								_, _ = io.Copy(io.Discard, ch)
							default:
								_, _ = io.WriteString(ch, "ok\n")
							}
							_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
							return
						}
					}()
				}
			}(conn)
		}
	}()
	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port := 0
	for _, ch := range portStr {
		port = port*10 + int(ch-'0')
	}
	return host, port, &cmds, func() { _ = ln.Close() }
}

func TestSSHInstallLinuxDevice(t *testing.T) {
	t.Setenv("SSH_INSTALL_ONLINE_WAIT", "150ms")
	ts, cfg := newReleaseServer(t)
	hc := ts.Client()
	admin := registerUser(t, hc, ts.URL, "sshadm")
	// Provide a bundled Linux agent fallback (only needs a valid ELF header).
	elf := append([]byte{0x7f, 'E', 'L', 'F'}, make([]byte, 256)...)
	bundledDir := filepath.Join(cfg.AgentUpdateDir, "bundled")
	if err := os.MkdirAll(bundledDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundledDir, "agentd-linux-amd64"), elf, 0o755); err != nil {
		t.Fatal(err)
	}
	host, port, cmds, closeSSH := startFakeSSH(t, "s3cret")
	defer closeSSH()

	code, data := doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/ssh-install", admin, map[string]any{
		"device_name":   "我的 'Linux' 服务器",
		"host":          host,
		"port":          port,
		"username":      "tester",
		"password":      "s3cret",
		"allowed_roots": []string{"*"},
	})
	if code != http.StatusOK {
		t.Fatalf("ssh-install: %d %s", code, data)
	}
	var res struct {
		OK        bool   `json:"ok"`
		Arch      string `json:"arch"`
		Autostart bool   `json:"autostart"`
		Online    bool   `json:"online"`
		Warning   string `json:"warning"`
	}
	if err := json.Unmarshal(data, &res); err != nil {
		t.Fatal(err)
	}
	if !res.OK || res.Arch != "amd64" || !res.Autostart {
		t.Fatalf("unexpected response: %+v", res)
	}
	// Fake SSH server does not run a real daemon, so the handler must report
	// that the device did not come online instead of claiming success blindly.
	if res.Online || res.Warning == "" || !strings.Contains(res.Warning, "尚未连上服务端") {
		t.Fatalf("expected offline warning, got: %+v", res)
	}
	joined := strings.Join(*cmds, "\n")
	if !strings.Contains(joined, "base64 -d") || !strings.Contains(joined, "install-autostart") || !strings.Contains(joined, "systemctl restart remote-agent.service") {
		t.Fatalf("missing upload/install/restart commands: %s", joined)
	}
	if !strings.Contains(joined, "'pair' '--server'") || !strings.Contains(joined, "我的 '\\''Linux'\\'' 服务器") {
		t.Fatalf("pair command not properly quoted: %s", joined)
	}

	// Wrong password must fail cleanly without leaving a paired device.
	code, data = doJSON(t, hc, "POST", ts.URL+"/api/v1/devices/ssh-install", admin, map[string]any{
		"device_name": "bad", "host": host, "port": port, "username": "tester", "password": "wrong",
	})
	if code != http.StatusBadGateway {
		t.Fatalf("wrong password: expected 502, got %d %s", code, data)
	}
}
