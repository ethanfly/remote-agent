package api_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"github.com/ethanfly/remote-agent/internal/server/api"
	"github.com/ethanfly/remote-agent/internal/store"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type wxTransport func(*http.Request) (*http.Response, error)

func (f wxTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func testWeixin(t *testing.T, s *api.Server, st *store.Store, ts *httptest.Server, owner, other, device string) {
	defer s.StopWeixin()
	var polls, updates, sends, handled atomic.Int32
	waiting := make(chan bool, 2)
	const page = `{"get_updates_buf":"opaque","msgs":[{"message_id":18446744073709551615,"from_user_id":"u","to_user_id":"b","message_type":1,"message_state":2,"context_token":"thread","item_list":[{"type":1,"text_item":{"text":"你好"}}]}]}`
	mock := wxTransport(func(r *http.Request) (*http.Response, error) {
		uin, _ := base64.StdEncoding.DecodeString(r.Header.Get("X-WECHAT-UIN"))
		_, err := strconv.ParseUint(string(uin), 10, 32)
		if err != nil || r.URL.Scheme != "https" || r.URL.Host != "ilinkai.weixin.qq.com" || r.Header.Get("AuthorizationType") != "ilink_bot_token" || r.Header.Get("iLink-App-Id") != "bot" || r.Header.Get("iLink-App-ClientVersion") != "132106" {
			t.Error("请求头或目标错误")
		}
		body, _ := io.ReadAll(r.Body)
		if r.Method == "POST" && !strings.Contains(string(body), `"base_info":{"channel_version":"2.4.10"}`) {
			t.Error("版本错误")
		}
		result := `{}`
		switch strings.TrimPrefix(r.URL.Path, "/ilink/bot/") {
		case "get_bot_qrcode":
			if r.Method != "POST" || r.URL.RawQuery != "bot_type=3" || !strings.Contains(string(body), `"local_token_list":[]`) {
				t.Error("扫码请求错误")
			}
			result = `{"qrcode":"private+qr","qrcode_img_content":"scan"}`
		case "get_qrcode_status":
			if r.Method != "GET" || r.URL.Query().Get("qrcode") != "private+qr" || r.URL.Query().Get("verify_code") != "1234" {
				t.Error("扫码参数错误")
			}
			switch polls.Add(1) {
			case 1:
				result = `{"status":"expired"}`
			case 2:
				result = `{"status":"confirmed","baseurl":"https://ilinkai.weixin.qq.com.invalid"}`
			case 3:
				result = `{"status":"scaned"}`
			default:
				result = `{"status":"confirmed","ilink_bot_id":"b","bot_token":"fixture-only","baseurl":"https://ilinkai.weixin.qq.com/"}`
			}
		case "getupdates":
			if r.Header.Get("Authorization") != "Bearer fixture-only" || r.Method != "POST" {
				t.Error("认证失败")
			}
			n := updates.Add(1)
			if n >= 3 && n < 6 && !strings.Contains(string(body), `"get_updates_buf":"opaque"`) {
				t.Error("游标丢失")
			}
			switch n {
			case 1:
				return nil, io.ErrUnexpectedEOF
			case 2, 4:
				result = page
			case 3, 6:
				waiting <- true
				<-r.Context().Done()
				return nil, r.Context().Err()
			default:
				result = `{"ret":-1,"errcode":-14}`
			}
		case "sendmessage":
			sends.Add(1)
			var envelope struct {
				Msg struct {
					Context string `json:"context_token"`
					To      string `json:"to_user_id"`
					Client  string `json:"client_id"`
				}
			}
			if json.Unmarshal(body, &envelope) != nil || envelope.Msg.Context != "thread" || envelope.Msg.To != "u" || envelope.Msg.Client == "" || !strings.Contains(string(body), "收到") || r.Header.Get("Authorization") != "Bearer fixture-only" {
				t.Error("回复上下文错误")
			}
		default:
			t.Error("未知请求")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(result))}, nil
	})
	handle := func(ctx context.Context, input api.WeixinInput, reply func(string) error) error {
		handled.Add(1)
		if input.ID != "18446744073709551615" || input.Device != device || input.Text != "你好" || input.Owner == "" || input.Binding == "" {
			t.Error("消息错误")
		}
		return reply("收到")
	}
	s.MockWeixin(mock, handle)
	call := func(token, action string, want int) string {
		method := "POST"
		var input any = map[string]string{"action": action, "device_id": device, "verify_code": "1234"}
		if action == "" {
			method = "GET"
			input = nil
		}
		code, raw := doJSON(t, ts.Client(), method, ts.URL+"/api/v1/weixin", token, input)
		if code != want || strings.Contains(string(raw), "fixture-only") || strings.Contains(string(raw), "private+qr") {
			t.Fatalf("%s HTTP %d", action, code)
		}
		var out struct{ Status string }
		json.Unmarshal(raw, &out)
		return out.Status
	}
	call("", "", 401)
	call(other, "login", 403)
	if call(owner, "login", 200) != "wait" || call(other, "", 200) != "disabled" || call(owner, "poll", 200) != "expired" {
		t.Fatal("扫码状态错误")
	}
	call(owner, "login", 200)
	call(owner, "poll", 502)
	if call(owner, "poll", 200) != "scaned" {
		t.Fatal("未扫码")
	}
	call(owner, "poll", 200)
	call(owner, "login", 409)
	awaitPoll := func() {
		select {
		case <-waiting:
		case <-time.After(5 * time.Second):
			t.Fatal("未进入长轮询")
		}
	}
	awaitPoll()
	rows, err := st.WeixinAccounts()
	if err != nil || len(rows) != 1 || strings.Contains(rows[0].Payload, "fixture-only") || strings.Contains(rows[0].Payload, "opaque") || st.LeaseWeixin(rows[0].Binding, "second") {
		t.Fatal("加密或租约错误")
	}
	duplicate := rows[0]
	duplicate.Owner = "other"
	duplicate.Binding = "other"
	if st.BindWeixin(duplicate) == nil {
		t.Fatal("允许重复账号")
	}
	s.MockWeixin(mock, handle)
	deadline := time.Now().Add(4 * time.Second)
	for call(owner, "", 200) != "expired" {
		if time.Now().After(deadline) {
			t.Fatal("失效未提示")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if sends.Load() != 1 || handled.Load() != 1 {
		t.Fatal("重放或丢失")
	}
	s.MockWeixin(mock, handle)
	if call(owner, "", 200) != "expired" || updates.Load() != 5 {
		t.Fatal("失效账号重启后仍被消费")
	}
	call(owner, "logout", 200)
	call(owner, "login", 200)
	call(owner, "poll", 200)
	awaitPoll()
	call(owner, "logout", 200)
	if rows, err := st.WeixinAccounts(); err != nil || len(rows) != 0 {
		t.Fatal("注销残留")
	}
	// A ciphertext copied into another binding must fail authentication.
	tampered := rows[0]
	tampered.Binding = "changed"
	if err := st.BindWeixin(tampered); err != nil {
		t.Fatal(err)
	}
	s.MockWeixin(mock, handle)
	if call(owner, "", 200) != "decrypt_failed" {
		t.Fatal("错误绑定解密成功")
	}
	call(owner, "logout", 200)
}
