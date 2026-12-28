package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/ethanfly/remote-agent/internal/server/api"
	"github.com/ethanfly/remote-agent/internal/server/sse"
	"github.com/ethanfly/remote-agent/internal/server/weixin"
	"github.com/ethanfly/remote-agent/internal/store"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testWeixinChat(t *testing.T, s *api.Server, st *store.Store, ts *httptest.Server, owner, other, device string, started chan bool, broker *sse.Broker) {
	ctx := context.Background()
	d, err := st.GetDeviceByID(ctx, device)
	if err != nil {
		t.Fatal(err)
	}
	policy := d.Policy
	policy.FullControl = true
	if err := st.UpdateDeviceConfig(ctx, d, d.Name, d.AllowedRoots, policy, nil); err != nil {
		t.Fatal(err)
	}
	defer func() {
		latest, err := st.GetDeviceByID(ctx, device)
		if err != nil || latest.Policy != policy {
			t.Fatal("微信改变了设备权限")
		}
		if err := st.UpdateDeviceConfig(ctx, latest, d.Name, d.AllowedRoots, d.Policy, nil); err != nil {
			t.Fatal(err)
		}
	}()
	model, err := st.GetDefaultModelProfile(ctx)
	if err != nil {
		t.Fatal(err)
	}
	status, raw := doJSON(t, ts.Client(), "POST", ts.URL+"/api/v1/sessions", owner, map[string]any{"device_id": device, "project": store.Project{Name: "微信项目", Root: `C:\demo`, Model: model.ID}})
	var cs store.ChatSession
	if status != 201 || json.Unmarshal(raw, &cs) != nil {
		t.Fatal(string(raw))
	}
	send, receive, mock := pairMock(t, s, ts, owner, other, device, cs)
	pc := &store.PairingCode{CodeHash: "second-code", OwnerID: d.OwnerID, DeviceName: "另一台电脑", AllowedRoots: []string{"/work"}, ExpiresAt: time.Now().Add(time.Minute).UnixMilli()}
	if err := st.CreatePairingCode(ctx, pc); err != nil {
		t.Fatal(err)
	}
	second := &store.Device{ID: "second-device", TokenHash: "test-token", OS: "linux", Policy: policy}
	if err := st.ConsumePairingCode(ctx, pc.CodeHash, time.Now().UnixMilli(), second); err != nil {
		t.Fatal(err)
	}
	cs2 := &store.ChatSession{ID: "second-project", DeviceID: second.ID, UserID: d.OwnerID, Title: "项目二", Project: &store.Project{Name: "项目二", Root: "/work", Model: model.ID}}
	if err := st.CreateChatSession(ctx, cs2); err != nil {
		t.Fatal(err)
	}
	for token, want := range map[string]bool{owner: true, other: false} {
		code, raw := doJSON(t, ts.Client(), "GET", ts.URL+"/api/v1/weixin/projects", token, nil)
		if code != 200 || strings.Contains(string(raw), cs2.ID) != want || strings.Contains(string(raw), `"project":null`) {
			t.Fatal("invalid project list or leaked grant")
		}
	}
	grant := func(want int, ids ...string) {
		t.Helper()
		status, raw := doJSON(t, ts.Client(), "POST", ts.URL+"/api/v1/weixin", owner, map[string]any{"action": "projects", "projects": ids})
		if status != want {
			t.Fatalf("grant: %d %s", status, raw)
		}
	}
	grant(409, cs.ID, cs.ID)
	grant(409, cs.ID, "missing")
	grant(200, cs.ID, cs2.ID)
	send(71, "alice", "设备列表")
	if !strings.Contains(receive("另一台电脑"), "完全控制") {
		t.Fatal("未提示微信全控权限")
	}
	send(72, "alice", "切换 2")
	receive("项目二")
	s.MockWeixin(mock, nil)
	send(73, "alice", "状态")
	receive("另一台电脑")
	if err := st.UpdateDeviceStatus(ctx, second.ID, "offline", true, 0); err != nil {
		t.Fatal(err)
	}
	send(74, "alice", "状态")
	receive("设备已暂停")
	grant(409, cs.ID, cs2.ID)
	grant(200, cs.ID)
	send(75, "alice", "切换 2")
	receive("序号无效")
	send(4, "mallory", "新建")
	send(5, "alice", "设备")
	receive("微信项目")
	send(6, "alice", "新建")
	receive("微信对话 2")
	grant(200, cs.ID)
	send(7, "alice", "你好")
	receive("已收到图片与文件")
	s.MockWeixin(mock, nil)
	send(7, "alice", "你好")
	send(8, "alice", "状态")
	receive("会话 2")
	send(9, "alice", "继续 1")
	receive("已选择会话 1")
	send(13, "alice", "帮助")
	receive("审批")
	send(14, "alice", "会话列表")
	receive("微信对话 2")
	send(15, "alice", "切换 1")
	receive("已选择会话 1")
	send(77, "alice", "继续")
	receive("已收到图片与文件")
	send(16, "alice", "批准")
	receive("审批")
	send(17, "alice", "wx-long-answer")
	if receive("好")+receive("好")+receive("好") != strings.Repeat("好", 1801) {
		t.Fatal("长答分块错误")
	}
	events, stopEvents := broker.SubscribeUser(cs.UserID)
	defer stopEvents()
	send(10, "alice", "task-probe")
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("未调用模型")
	}
	waitRunningEvent(t, events, cs.ID, true)
	if running, found := listSessionRunning(t, ts.Client(), ts.URL, owner, cs.ID); !found || !running {
		t.Fatalf("微信运行中列表状态错误: running=%v found=%v", running, found)
	}
	send(11, "alice", "停止")
	a, b := receive("停止"), receive("停止")
	if a == b {
		t.Fatal(a)
	}
	waitRunningEvent(t, events, cs.ID, false)
	waitListRunning(t, ts.Client(), ts.URL, owner, cs.ID, false)
	send(76, "alice", "wx-approval")
	receive("已收到图片与文件")
	latest, err := st.GetDeviceByID(ctx, device)
	if err != nil || !latest.Policy.FullControl {
		t.Fatal("微信改变了设备全控权限")
	}
	policy.FullControl, policy.AutoApproveRead = false, false
	if err := st.UpdateDeviceConfig(ctx, latest, d.Name, d.AllowedRoots, policy, nil); err != nil {
		t.Fatal(err)
	}
	send(18, "alice", "wx-approval")
	user, err := st.GetUserByID(ctx, cs.UserID)
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(4 * time.Second)
	var approvalID string
	for approvalID == "" && time.Now().Before(deadline) {
		rows, err := st.ListApprovalsForUser(ctx, user, "pending")
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.SessionID == cs.ID && row.Tool == "fs.list" {
				approvalID = row.ID
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if approvalID == "" {
		t.Fatal("未产生站内审批")
	}
	grant(409, cs.ID)
	send(19, "alice", "批准")
	receive("审批")
	if row, err := st.GetApproval(ctx, approvalID); err != nil || row.State != "pending" {
		t.Fatal("微信改变了审批状态")
	}
	send(20, "alice", "停止")
	receive("停止")
	receive("停止")
	if err := st.DeleteChatSession(ctx, cs.ID); err != nil {
		t.Fatal(err)
	}
	send(12, "alice", "你好")
	receive("授权失效")
}
func pairMock(t *testing.T, s *api.Server, ts *httptest.Server, owner, other, device string, cs store.ChatSession) (func(int, string, string), func(string) string, http.RoundTripper) {
	incoming := make(chan string, 12)
	out := make(chan string, 12)
	mock := wxTransport(func(r *http.Request) (*http.Response, error) {
		data := "{}"
		switch strings.TrimPrefix(r.URL.Path, "/ilink/bot/") {
		case "get_bot_qrcode":
			data = `{"qrcode":"local","qrcode_img_content":"scan"}`
		case "get_qrcode_status":
			data = `{"status":"confirmed","ilink_bot_id":"bot","bot_token":"fixture","baseurl":"https://ilinkai.weixin.qq.com/"}`
		case "getupdates":
			select {
			case data = <-incoming:
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		case "sendmessage":
			var body struct{ Msg weixin.Message }
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Msg.To != "alice" || body.Msg.ContextToken != "thread" || len(body.Msg.Items) != 1 {
				t.Error("回复串线")
				return nil, io.ErrUnexpectedEOF
			}
			out <- body.Msg.Items[0].Text.Text
		default:
			t.Error("unexpected network request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
	})
	s.MockWeixin(mock, nil)
	t.Cleanup(s.StopWeixin)
	call := func(token, action, code string, ids []string, want int) string {
		t.Helper()
		status, raw := doJSON(t, ts.Client(), "POST", ts.URL+"/api/v1/weixin", token, map[string]any{"action": action, "device_id": device, "verify_code": code, "projects": ids})
		if status != want {
			t.Fatalf("%s %d %s", action, status, raw)
		}
		var v struct {
			Image string
			Chat  struct{ Code string }
		}
		json.Unmarshal(raw, &v)
		if action == "login" && !strings.HasPrefix(v.Image, "data:image/png;base64,") {
			t.Fatal("no QR")
		}
		return v.Chat.Code
	}
	send := func(n int, from, text string) {
		incoming <- fmt.Sprintf(`{"get_updates_buf":"%d","msgs":[{"message_id":%d,"from_user_id":%q,"to_user_id":"bot","message_type":1,"message_state":2,"context_token":"thread","item_list":[{"type":1,"text_item":{"text":%q}}]}]}`, n, n, from, text)
	}
	receive := func(want string) string {
		t.Helper()
		select {
		case msg := <-out:
			if !strings.Contains(msg, want) {
				t.Fatalf("want %s got %s", want, msg)
			}
			return msg
		case <-time.After(6 * time.Second):
			t.Fatal("timeout: ", want)
		}
		return ""
	}

	ids := []string{cs.ID}
	call(owner, "login", "", nil, 200)
	call(owner, "poll", "", nil, 200)
	code := call(owner, "pair", "", nil, 200)
	if len(code) != 10 {
		t.Fatal("missing code")
	}
	call(owner, "pair", "", nil, 409)
	send(1, "alice", "hello")
	receive("配对码")
	send(2, "alice", code)
	challenge := strings.Split(receive("核对"), "：")[1]
	send(3, "mallory", code)
	call(other, "confirm", challenge, ids, 409)
	call(owner, "confirm", "invalid", ids, 409)
	call(owner, "confirm", challenge, []string{"unknown"}, 409)
	call(owner, "confirm", challenge, ids, 200)
	call(owner, "confirm", challenge, ids, 409)
	t.Cleanup(func() { call(owner, "logout", "", nil, 200) })
	return send, receive, mock
}
