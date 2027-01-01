package alert

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ethanfly/remote-agent/internal/server/config"
	"github.com/ethanfly/remote-agent/internal/server/sse"
	"github.com/ethanfly/remote-agent/internal/store"
)

func TestBuildWebhookFormatsAndSigning(t *testing.T) {
	msg := Message{
		Kind: "offline", Severity: "critical", Title: "设备离线", Body: "PC-1 已离线",
		DeviceID: "dev1", DeviceName: "PC-1", Time: "2026-12-23T00:00:00Z",
	}
	now := time.UnixMilli(1767225600123)

	// Generic
	u, body, err := BuildWebhook("generic", "https://example.com/hook", "", msg, now)
	if err != nil || u != "https://example.com/hook" {
		t.Fatalf("generic webhook err=%v", err)
	}
	var gm map[string]any
	_ = json.Unmarshal(body, &gm)
	if gm["type"] != "offline" || gm["title"] != "设备离线" {
		t.Fatalf("unexpected generic body: %v", gm)
	}

	// WeCom
	_, body, _ = BuildWebhook("wecom", "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=k", "", msg, now)
	var wm struct {
		MsgType string `json:"msgtype"`
		Text    struct {
			Content string `json:"content"`
		} `json:"text"`
	}
	_ = json.Unmarshal(body, &wm)
	if wm.MsgType != "text" || !strings.Contains(wm.Text.Content, "设备离线") {
		t.Fatalf("unexpected wecom body: %+v", wm)
	}

	// DingTalk HMAC-SHA256 sign
	secret := "SEC0123456789abcdef"
	u, body, _ = BuildWebhook("dingtalk", "https://oapi.dingtalk.com/robot/send?access_token=abc", secret, msg, now)
	pu, _ := url.Parse(u)
	ts := pu.Query().Get("timestamp")
	sign := pu.Query().Get("sign") // Query().Get already URL-decodes
	if ts != "1767225600123" {
		t.Fatalf("unexpected dingtalk timestamp %s", ts)
	}
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte(ts + "\n" + secret))
	want := base64.StdEncoding.EncodeToString(h.Sum(nil))
	if sign != want {
		t.Fatalf("dingtalk sign mismatch: got %s want %s", sign, want)
	}

	// Feishu HMAC sign (key = ts + "\n" + secret, data = empty)
	u, body, _ = BuildWebhook("feishu", "https://open.feishu.cn/open-apis/bot/v2/hook/xxx", secret, msg, now)
	if u != "https://open.feishu.cn/open-apis/bot/v2/hook/xxx" {
		t.Fatalf("feishu URL should not be modified")
	}
	var fm map[string]any
	_ = json.Unmarshal(body, &fm)
	if fm["msg_type"] != "text" || fm["timestamp"] != "1767225600" {
		t.Fatalf("unexpected feishu payload: %v", fm)
	}
	fh := hmac.New(sha256.New, []byte("1767225600\n"+secret))
	fh.Write([]byte{})
	if fm["sign"] != base64.StdEncoding.EncodeToString(fh.Sum(nil)) {
		t.Fatalf("feishu signature mismatch")
	}
}

func TestConfigEncryptionAndSecretPreservation(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	m := New(st, sse.NewBroker(), &config.Config{SecretKey: "unit-test-secret-key-32bytes-long!!"}, nil)
	pass1 := "smtp-pass-123"
	wsec1 := "whsec-abc"
	cfg, err := m.SaveConfig(ctx, ConfigInput{
		Enabled: boolPtr(true), WebhookType: strPtr("wecom"), WebhookURL: strPtr("https://example.com/w"),
		WebhookSecret: &wsec1,
		SMTP: &SMTPInput{
			Enabled: boolPtr(true), Host: strPtr("smtp.example.com"), Port: intPtr(465),
			Username: strPtr("bot@example.com"), Password: &pass1, From: strPtr("bot@example.com"),
			To: []string{"ops@example.com"}, UseTLS: boolPtr(true),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.SMTP.PasswordEnc == "" || strings.Contains(cfg.SMTP.PasswordEnc, pass1) {
		t.Fatal("SMTP password must be stored encrypted")
	}
	pv := cfg.PublicView()
	b, _ := json.Marshal(pv)
	if strings.Contains(string(b), cfg.SMTP.PasswordEnc) || strings.Contains(string(b), cfg.WebhookSecretEnc) {
		t.Fatal("PublicView leaked encrypted secret field")
	}
	smap := pv["smtp"].(map[string]any)
	if smap["has_password"] != true || pv["has_webhook_secret"] != true {
		t.Fatalf("PublicView should report has_password / has_webhook_secret")
	}

	// Saving with empty password keeps existing password.
	emptyPass := ""
	cfg2, err := m.SaveConfig(ctx, ConfigInput{SMTP: &SMTPInput{Password: &emptyPass}})
	if err != nil || cfg2.SMTP.PasswordEnc != cfg.SMTP.PasswordEnc {
		t.Fatalf("empty password must preserve previous encrypted password")
	}
	// Invalid webhook URL rejected.
	badURL := "ftp://bad"
	if _, err := m.SaveConfig(ctx, ConfigInput{WebhookURL: &badURL}); err == nil {
		t.Fatal("non-http webhook URL should be rejected")
	}
}

func TestEmergencyAlertBurst(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	m := New(st, nil, &config.Config{}, nil)
	if _, err = m.SaveConfig(ctx, ConfigInput{Enabled: boolPtr(true), NotifyOnEstop: boolPtr(true)}); err != nil {
		t.Fatal(err)
	}
	const devices = 32
	for i := range devices {
		m.Notify("dev"+strconv.Itoa(i), "test", "estop", "warning", "急停", "")
	}
	events, err := st.ListAlertEvents(ctx, devices)
	if err != nil || len(events) != devices {
		t.Fatalf("persisted %d of %d emergency stops: %v", len(events), devices, err)
	}
}

func TestAlertSendTestCooldownAndStatusTracking(t *testing.T) {
	var gotBody []byte
	recv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotBody, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"errcode":0,"errmsg":"ok"}`))
	}))
	defer recv.Close()

	ctx := context.Background()
	st, _ := store.Open(ctx, ":memory:")
	defer st.Close()

	m := New(st, sse.NewBroker(), &config.Config{SecretKey: "unit-test-secret-key-32bytes-long!!"}, nil)
	m.httpC = recv.Client()
	u := recv.URL
	mt := "wecom"
	cfg, err := m.SaveConfig(ctx, ConfigInput{Enabled: boolPtr(true), WebhookURL: &u, WebhookType: &mt})
	if err != nil || cfg.WebhookURL != u {
		t.Fatalf("save webhook config: %v", err)
	}

	res := m.SendTest(ctx, "webhook")
	if res["webhook"] != "ok" {
		t.Fatalf("test webhook failed: %v", res)
	}
	if !strings.Contains(string(gotBody), `"msgtype":"text"`) {
		t.Fatalf("expected wecom text format, got %s", string(gotBody))
	}
	events, err := st.ListAlertEvents(ctx, 10)
	if err != nil || len(events) != 1 || events[0].Kind != "test" {
		t.Fatalf("expected 1 test alert event persisted, got %d err=%v", len(events), err)
	}

	// Cooldown: two immediate identical offline notifications send only once.
	m.Notify("devX", "PC-X", "offline", "critical", "设备离线", "first")
	m.Notify("devX", "PC-X", "offline", "critical", "设备离线", "second")
	events, _ = st.ListAlertEvents(ctx, 10)
	cnt := 0
	for _, e := range events {
		if e.Kind == "offline" {
			cnt++
		}
	}
	if cnt != 1 {
		t.Fatalf("expected cooldown to suppress duplicate offline alert, got %d", cnt)
	}

	// Offline status transition tracking starts timer without firing immediately.
	m.HandleStatusChange("devY", "PC-Y", "offline")
	time.Sleep(20 * time.Millisecond)
	m.HandleStatusChange("devY", "PC-Y", "online") // recovers before threshold (recovery notify default false)
	events, _ = st.ListAlertEvents(ctx, 10)
	for _, e := range events {
		if e.DeviceID == "devY" && e.Kind == "offline" {
			t.Fatal("offline alert should not fire when device recovered before threshold")
		}
	}
}

func boolPtr(b bool) *bool    { return &b }
func strPtr(s string) *string { return &s }
func intPtr(i int) *int       { return &i }
