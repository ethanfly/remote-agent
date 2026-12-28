package api

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"github.com/ethanfly/remote-agent/internal/server/config"
	"github.com/ethanfly/remote-agent/internal/store"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type noticeMock func(*http.Request) (*http.Response, error)

func (m noticeMock) RoundTrip(r *http.Request) (*http.Response, error) { return m(r) }
func TestNotificationDelivery(t *testing.T) {
	st, err := store.Open(t.Context(), filepath.Join(t.TempDir(), "notify.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := &Server{cfg: &config.Config{SecretKey: "local-test", PublicURL: "https://agent.invalid"}, store: st}
	peer, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sub := subscription{Endpoint: "https://push.invalid/sub"}
	sub.Keys.Auth = pushEncoding.EncodeToString(make([]byte, 16))
	sub.Keys.P256dh = pushEncoding.EncodeToString(peer.PublicKey().Bytes())
	encoded, _ := json.Marshal(sub)
	p, box, err := s.preferences("alice")
	if err != nil {
		t.Fatal(err)
	}
	p.Channels = map[string]string{"push": string(encoded), "wecom": "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=fake", "feishu": "https://open.feishu.cn/open-apis/bot/v2/hook/demo", "bark": "example", "telegram": "123:demo -123", "webhook": "https://hook.invalid/demo"}
	raw, _ := json.Marshal(p)
	if err = st.SetSetting(t.Context(), "notify/alice", box.Seal(nil, nil, raw, nil)); err != nil {
		t.Fatal(err)
	}
	seen := map[string]int{}
	s.notifications = &http.Client{Transport: noticeMock(func(r *http.Request) (*http.Response, error) {
		host := r.URL.Host
		seen[host]++
		body, _ := io.ReadAll(r.Body)
		result := "{}"
		if host == "push.invalid" {
			if !strings.HasPrefix(r.Header.Get("Authorization"), "vapid t=") || r.Header.Get("Content-Encoding") != "aes128gcm" || len(body) < 103 || strings.Contains(string(body), "agent.invalid") {
				t.Error("push envelope")
			}
		} else {
			if !strings.Contains(string(body), "https://agent.invalid/#") || !json.Valid(body) {
				t.Error(string(body))
			}
			switch host {
			case "api.day.app":
				result = "{\"code\":200}"
			case "api.telegram.org":
				result = "{\"ok\":true}"
			case "open.feishu.cn":
				result = "{\"code\":0}"
			case "qyapi.weixin.qq.com":
				result = "{\"errcode\":0}"
			case "hook.invalid":
				if strings.Contains(string(body), "审批") != strings.Contains(string(body), "#approval=") {
					t.Error(string(body))
				}
			default:
				t.Error(host)
			}
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(result))}, nil
	})}
	for _, event := range []string{"completed", "failed", "approval"} {
		s.notify("alice", "id", event, 1)
		s.notify("alice", "id", event, 1)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s.watchLong(ctx, "alice", "cancelled", 600001)
	s.watchLong(t.Context(), "alice", "id", 600001)
	if len(seen) != 6 {
		t.Fatal(seen)
	}
	for host, count := range seen {
		if count != 4 {
			t.Error(host, count)
		}
	}
	for _, event := range []string{"down", "recovered", "report"} {
		if noticeTitles[event] == "" {
			t.Fatal(event)
		}
		s.notify("alice", "monitor", event, 2)
		s.notify("alice", "monitor", event, 2)
	}
	for host, count := range seen {
		if count != 7 {
			t.Error(host, count)
		}
	}
	for kind, addr := range p.Channels {
		req, err := s.requestNotice("alice", kind, addr, notice{"完成", "https://agent.invalid/#task=id"})
		if err != nil || !deliverNotice(s.notifications, req, kind) {
			t.Error(kind, err)
		}
	}
}
func TestNoticeLimits(t *testing.T) {
	p := preferences{Start: "22:00", End: "07:00", Zone: "Asia/Singapore"}
	for hour, want := range map[int]bool{14: true, 22: true, 23: false, 13: false} {
		if p.quiet(time.Date(2026, 1, 1, hour, 0, 0, 0, time.UTC)) != want {
			t.Fatal(hour)
		}
	}
	for _, addr := range []string{"http://example.invalid", "https://[::1]", "https://10.1.2.3", "https://169.254.169.254", "https://[::ffff:127.0.0.1]", "https://example.invalid:8080"} {
		if validChannel("webhook", addr) {
			t.Fatal(addr)
		}
	}
	if conn, err := dialPublic(t.Context(), "tcp", "127.0.0.1:443"); err == nil || conn != nil {
		t.Fatal("loopback")
	}
	client := &http.Client{Transport: noticeMock(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{\"ok\":false}"))}, nil
	})}
	req, _ := http.NewRequest("POST", "https://example.invalid", nil)
	if deliverNotice(client, req, "telegram") {
		t.Fatal("provider rejected")
	}
}
