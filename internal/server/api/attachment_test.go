package api_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ethanfly/remote-agent/internal/server/agent"
	"github.com/ethanfly/remote-agent/internal/server/api"
	srvcfg "github.com/ethanfly/remote-agent/internal/server/config"
	"github.com/ethanfly/remote-agent/internal/server/hub"
	"github.com/ethanfly/remote-agent/internal/server/sse"
	"github.com/ethanfly/remote-agent/internal/store"
)

func TestAttachmentUploadAndMultimodalTurn(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var mu sync.Mutex
	var llmSawImageURL, llmSawFileText bool

	blockTool := make(chan struct{}, 1)
	stopStream := make(chan struct{})
	firstChunk := make(chan time.Time, 1)
	projectPrompt := make(chan string, 1)
	observed := make(chan string, 4)
	taskStarted := make(chan bool, 3)
	taskRelease := make(chan bool, 3)
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Tools    []json.RawMessage
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if n := len(body.Messages); n > 0 {
			last := string(body.Messages[n-1].Content)
			if containsAll(last, "wx-approval") {
				io.WriteString(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"wxcheck","type":"function","function":{"name":"fs_list","arguments":"{}"}}]}}]}`)
				return
			}
			if containsAll(last, "wx-long-answer") {
				json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": strings.Repeat("好", 1801)}}}})
				return
			}
			if containsAll(last, "plan-example") && len(body.Tools) == 0 {
				json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": "[{\"Text\":\"计划检查\",\"Optional\":true}]"}}}})
				return
			}
			if containsAll(last, "observe-step") {
				observed <- last
				io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
				return
			}
		}
		if n := len(body.Messages); n > 0 && containsAll(string(body.Messages[n-1].Content), "project-probe") {
			projectPrompt <- string(body.Messages[0].Content)
			io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
			return
		}
		if n := len(body.Messages); n > 0 && containsAll(string(body.Messages[n-1].Content), "task-probe") {
			taskStarted <- true
			select {
			case <-taskRelease:
				io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"task-ok"}}]}`)
			case <-r.Context().Done():
			case <-time.After(6 * time.Second):
			}
			return
		}
		if n := len(body.Messages); n > 0 && containsAll(string(body.Messages[n-1].Content), "perf15-probe") {
			w.Header().Set("Content-Type", "text/event-stream")
			select {
			case firstChunk <- time.Now():
			default:
				t.Error("unexpected repeated model request")
			}
			io.WriteString(w, "data: "+`{"choices":[{"delta":{"content":"首段"}}]}`+"\n\n")
			w.(http.Flusher).Flush()
			time.Sleep(120 * time.Millisecond)
			io.WriteString(w, "data: [DONE]\n\n")
			return
		}
		if len(body.Messages) > 0 && containsAll(string(body.Messages[len(body.Messages)-1].Content), "仅输出文字") {
			if len(body.Tools) > 0 {
				t.Error("resume exposed tools")
			}
			select {
			case <-blockTool:
				io.WriteString(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"repeat","type":"function","function":{"name":"fs_list","arguments":"{}"}}]}}]}`)
				return
			default:
			}
		}
		if len(body.Messages) > 0 && containsAll(string(body.Messages[len(body.Messages)-1].Content), "cancel-test") {
			w.Header().Set("Content-Type", "text/event-stream")
			io.WriteString(w, "data: "+`{"choices":[{"delta":{"content":"已生成部分"}}]}`+"\n\n")
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
				close(stopStream)
			case <-time.After(5 * time.Second):
			}
			return
		}
		mu.Lock()
		for _, m := range body.Messages {
			var s string
			if err := json.Unmarshal(m.Content, &s); err == nil {
				if containsAll(s, "你好文件内容-HelloAttachment") {
					llmSawFileText = true
				}
				continue
			}
			var parts []map[string]any
			if err := json.Unmarshal(m.Content, &parts); err == nil {
				for _, p := range parts {
					if p["type"] == "image_url" {
						iu, _ := p["image_url"].(map[string]any)
						u, _ := iu["url"].(string)
						if len(u) > 30 && u[:22] == "data:image/jpeg;base64" {
							llmSawImageURL = true
						}
					}
					if txt, ok := p["text"].(string); ok && containsAll(txt, "你好文件内容-HelloAttachment") {
						llmSawFileText = true
					}
				}
			}
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"role": "assistant", "content": "已收到图片与文件。"}},
			},
		})
	}))
	defer mockLLM.Close()

	st, err := store.Open(ctx, "sqlite://:memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	cfg := &srvcfg.Config{
		ListenAddr:        "127.0.0.1:0",
		DatabaseURL:       "sqlite://:memory:",
		SecretKey:         "test-secret-key-at-least-32-bytes-long-0123456789",
		AllowRegistration: true,
		SessionTTL:        time.Hour,
		PairingTTLSec:     300,
		UploadDir:         t.TempDir(),
		AgentUpdateDir:    t.TempDir(),
	}
	broker := sse.NewBroker()
	h := hub.New(st, "test-1.3", nil)
	coord := agent.NewCoordinator(cfg, st, h, broker)
	srv := api.New(cfg, st, h, broker, coord, "test-1.3", nil, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	hc := ts.Client()

	code, body := doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/auth/register", "", map[string]string{
		"username": "admin", "display_name": "Admin", "password": "password123",
	})
	if code != http.StatusCreated {
		t.Fatalf("register: %d %s", code, body)
	}
	var reg struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(body, &reg)
	tok := reg.Token

	code, _ = doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/auth/register", tok, map[string]string{
		"username": "bob", "display_name": "Bob", "password": "password123",
	})
	if code != http.StatusCreated {
		t.Fatalf("register bob: %d", code)
	}
	code, body = doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/auth/login", "", map[string]string{
		"username": "bob", "password": "password123",
	})
	if code != http.StatusOK {
		t.Fatalf("login bob: %d %s", code, body)
	}
	var bobLogin struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(body, &bobLogin)
	bobTok := bobLogin.Token

	// Create model profile.
	code, body = doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/models", tok, map[string]any{
		"name": "mock-vision", "provider": "openai", "base_url": mockLLM.URL, "model": "vision-1", "is_default": true,
	})
	if code != http.StatusCreated {
		t.Fatalf("create model: %d %s", code, body)
	}

	// Build a 1000x600 PNG in memory and upload via multipart.
	img := image.NewRGBA(image.Rect(0, 0, 1000, 600))
	for y := 0; y < 600; y++ {
		for x := 0; x < 1000; x++ {
			img.Set(x, y, image.White)
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatal(err)
	}
	var mBody bytes.Buffer
	mw := multipart.NewWriter(&mBody)
	fw, err := mw.CreateFormFile("file", "截图测试.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write(pngBuf.Bytes())
	_ = mw.Close()
	upReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/v1/attachments", &mBody)
	upReq.Header.Set("Content-Type", mw.FormDataContentType())
	upReq.Header.Set("Authorization", "Bearer "+tok)
	upResp, err := hc.Do(upReq)
	if err != nil {
		t.Fatal(err)
	}
	upData, _ := io.ReadAll(upResp.Body)
	_ = upResp.Body.Close()
	if upResp.StatusCode != http.StatusCreated {
		t.Fatalf("upload image failed: %d %s", upResp.StatusCode, string(upData))
	}
	var imgAtt store.Attachment
	_ = json.Unmarshal(upData, &imgAtt)
	if imgAtt.Kind != "image" || imgAtt.Width != 1000 || imgAtt.Height != 600 || imgAtt.ThumbURL == "" {
		t.Fatalf("unexpected image attachment metadata: %+v", imgAtt)
	}

	// Bob (different user, not granted) cannot fetch Alice's attachment.
	bobReq, _ := http.NewRequest(http.MethodGet, ts.URL+imgAtt.URL, nil)
	bobReq.Header.Set("Authorization", "Bearer "+bobTok)
	bobResp, err := hc.Do(bobReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = bobResp.Body.Close()
	if bobResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected bob 403 on alice attachment, got %d", bobResp.StatusCode)
	}

	// Upload text file via JSON base64.
	textContent := "你好文件内容-HelloAttachment\n第二行内容"
	code, body = doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/attachments", tok, map[string]any{
		"name": "需求说明.md", "mime": "text/markdown",
		"data_base64": base64.StdEncoding.EncodeToString([]byte(textContent)),
	})
	if code != http.StatusCreated {
		t.Fatalf("upload text file: %d %s", code, body)
	}
	var txtAtt store.Attachment
	_ = json.Unmarshal(body, &txtAtt)
	if txtAtt.Kind != "file" || !containsAll(txtAtt.TextPreview, "HelloAttachment") {
		t.Fatalf("unexpected text attachment: %+v", txtAtt)
	}

	// Pair device & create session.
	code, body = doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/devices/pair-code", tok, map[string]any{
		"device_name": "PC", "allowed_roots": []string{"*"},
	})
	if code != http.StatusCreated {
		t.Fatalf("pair code: %d %s", code, body)
	}
	var pc struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(body, &pc)
	code, body = doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/devices/pair", "", map[string]any{
		"code": pc.Code, "name": "PC", "os": "windows", "arch": "amd64", "shell": "powershell", "allowed_roots": []string{"*"},
	})
	if code != http.StatusCreated {
		t.Fatalf("pair: %d %s", code, body)
	}
	var pr struct {
		DeviceID string `json:"device_id"`
	}
	_ = json.Unmarshal(body, &pr)

	code, body = doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/sessions", tok, map[string]any{
		"device_id": pr.DeviceID, "title": "附件会话",
	})
	if code != http.StatusCreated {
		t.Fatalf("create session: %d %s", code, body)
	}
	var cs store.ChatSession
	_ = json.Unmarshal(body, &cs)

	code, body = doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/sessions/"+cs.ID+"/messages", tok, map[string]any{
		"content": "请看图和文件", "attachment_ids": []string{imgAtt.ID, txtAtt.ID},
	})
	if code != http.StatusAccepted {
		t.Fatalf("post message with attachments: %d %s", code, body)
	}

	// Poll session until assistant reply arrives.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_, detail := doJSON(t, hc, http.MethodGet, ts.URL+"/api/v1/sessions/"+cs.ID, tok, nil)
		if containsAll(string(detail), "已收到图片与文件。") {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	_, detail := doJSON(t, hc, http.MethodGet, ts.URL+"/api/v1/sessions/"+cs.ID, tok, nil)
	if !containsAll(string(detail), imgAtt.URL) || !containsAll(string(detail), "需求说明.md") {
		t.Fatalf("session detail missing attachment URLs/metadata: %s", detail)
	}

	events, unsubscribe := broker.SubscribeSession(cs.ID)
	defer unsubscribe()
	endpoint := ts.URL + "/api/v1/sessions/" + cs.ID
	code, body = doJSON(t, hc, http.MethodPost, endpoint+"/messages", tok, map[string]any{"content": "cancel-test"})
	if code != http.StatusAccepted {
		t.Fatal(code, string(body))
	}
	timeout := time.After(3 * time.Second)
	waitEvent := func(kind string) {
		t.Helper()
		for {
			select {
			case event := <-events:
				if event.Type == kind {
					return
				}
			case <-timeout:
				t.Fatalf("missing event %s", kind)
			}
		}
	}
	waitEvent("assistant_delta")
	code, _ = doJSON(t, hc, http.MethodPost, endpoint+"/stop", bobTok, nil)
	if code != http.StatusForbidden {
		t.Fatalf("unrelated user stop %d", code)
	}
	code, body = doJSON(t, hc, http.MethodPost, endpoint+"/messages", tok, map[string]any{"content": "duplicate", "mode": "steer"})
	if code != http.StatusAccepted || !strings.Contains(string(body), `"queued":true`) {
		t.Fatalf("live steer turn %d %s", code, string(body))
	}
	code, detail = doJSON(t, hc, http.MethodGet, endpoint, tok, nil)
	if code != http.StatusOK || !strings.Contains(string(detail), "duplicate") || !strings.Contains(string(detail), "pending_inputs") {
		t.Fatalf("pending input not visible in detail: %d %s", code, detail)
	}
	code, _ = doJSON(t, hc, http.MethodPost, endpoint+"/stop", tok, nil)
	if code != http.StatusOK {
		t.Fatal(code)
	}
	waitEvent("agent_done")
	select {
	case <-stopStream:
	case <-timeout:
		t.Fatal("upstream still running")
	}
	_, detail = doJSON(t, hc, http.MethodGet, endpoint, tok, nil)
	if bytes.Count(detail, []byte("已生成部分")) != 1 || !containsAll(string(detail), "已停止") {
		t.Fatal(string(detail))
	}
	// The steer message was still pending when stopped, so it must never be persisted.
	if strings.Contains(string(detail), `"content":"duplicate"`) {
		t.Fatalf("stopped pending steer leaked into history: %s", detail)
	}
	code, _ = doJSON(t, hc, http.MethodPost, endpoint+"/stop", tok, nil)
	if code != http.StatusOK {
		t.Fatal(code)
	}
	var snapshot struct{ Messages []store.Message }
	if json.Unmarshal(detail, &snapshot) != nil || len(snapshot.Messages) == 0 {
		t.Fatal(string(detail))
	}
	last := snapshot.Messages[len(snapshot.Messages)-1]
	var trace agent.ModelTrace
	if json.Unmarshal(last.Trace, &trace) != nil || !trace.Resume || trace.FirstMS == nil {
		t.Fatal(string(last.Trace))
	}
	resume := map[string]string{"resume_from": last.ID}
	post := func(token string, payload any, want int) {
		t.Helper()
		status, raw := doJSON(t, hc, http.MethodPost, endpoint+"/messages", token, payload)
		if status != want {
			t.Fatalf("got %d want %d: %s", status, want, raw)
		}
	}
	post(bobTok, resume, 403)
	post(tok, map[string]any{"content": "x", "authorized_backup": map[string]string{"ID": "invalid"}}, 400)
	blockTool <- struct{}{}
	post(tok, resume, 202)
	deadlineResume := time.Now().Add(3 * time.Second)
	for coord.TurnActive(cs.ID) && time.Now().Before(deadlineResume) {
		time.Sleep(time.Millisecond * 10)
	}
	post(tok, resume, 409)
	blocked, _ := st.ListMessages(ctx, cs.ID)
	if len(blocked) != len(snapshot.Messages)+1 || !containsAll(blocked[len(blocked)-1].Content, "阻止工具调用") {
		t.Fatal("unsafe continuation")
	}
	post(tok, map[string]string{"resume_from": blocked[len(blocked)-1].ID}, 202)
	for coord.TurnActive(cs.ID) && time.Now().Before(deadlineResume) {
		time.Sleep(time.Millisecond * 10)
	}
	after, err := st.ListMessages(ctx, cs.ID)
	if err != nil || len(after) != len(snapshot.Messages)+2 || after[len(after)-1].Content != "已收到图片与文件。" {
		t.Fatalf("resume failed %v count %d", err, len(after))
	}
	t.Run("HTTPReplay", func(t *testing.T) {
		readFrame := func(last string) (string, string) {
			ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, "GET", endpoint+"/events?after=stale", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+tok)
			req.Header.Set("Last-Event-ID", last)
			res, err := hc.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			scan := bufio.NewScanner(res.Body)
			var id string
			for scan.Scan() {
				line := scan.Text()
				if strings.HasPrefix(line, "id: ") {
					id = strings.TrimPrefix(line, "id: ")
				}
				if strings.HasPrefix(line, "event: ") {
					return id, strings.TrimPrefix(line, "event: ")
				}
			}
			t.Fatalf("missing SSE frame %d %v", res.StatusCode, scan.Err())
			return "", ""
		}
		id, kind := readFrame("")
		if id == "" || kind != "snapshot" {
			t.Fatal(id, kind)
		}
		broker.PublishSession(cs.ID, "session_updated", true)
		next, kind := readFrame(id)
		if next == id || next == "" || kind != "session_updated" {
			t.Fatal(next, kind)
		}
	})
	t.Run("History", func(t *testing.T) {
		stamp := time.Now().UnixMilli() + 10000
		call := store.ToolCallRecord{ID: "z-call", SessionID: cs.ID, DeviceID: cs.DeviceID, UserID: cs.UserID, CreatedAt: stamp, Tool: "fs_list", OutputText: "lazy-output", Status: "succeeded"}
		if err := st.CreateToolCall(ctx, &call); err != nil {
			t.Fatal(err)
		}
		if err := st.AppendMessage(ctx, &store.Message{ID: "a-message", SessionID: cs.ID, Role: "user", Content: "same-time", CreatedAt: stamp}); err != nil {
			t.Fatal(err)
		}
		status, data := doJSON(t, hc, "GET", endpoint+"?limit=1", tok, nil)
		var page struct {
			Next  string                 `json:"next_cursor"`
			Calls []store.ToolCallRecord `json:"tool_calls"`
		}
		if status != 200 || json.Unmarshal(data, &page) != nil || page.Next == "" || len(page.Calls) != 1 || !page.Calls[0].OutputPending || bytes.Contains(data, []byte("lazy-output")) {
			t.Fatalf("page %d %s", status, data)
		}
		status, data = doJSON(t, hc, "GET", endpoint+"?limit=1&before="+url.QueryEscape(page.Next), tok, nil)
		if status != 200 || !bytes.Contains(data, []byte("same-time")) || bytes.Contains(data, []byte("z-call")) {
			t.Fatalf("second page %s", data)
		}
		imageOnly := store.Message{ID: "image-only", SessionID: cs.ID, Role: "user", Attachments: []store.Attachment{imgAtt}, CreatedAt: stamp + 1}
		if err := st.AppendMessage(ctx, &imageOnly); err != nil {
			t.Fatal(err)
		}
		status, data = doJSON(t, hc, "GET", endpoint+"?limit=1", tok, nil)
		if status != 200 || !bytes.Contains(data, []byte(imageOnly.ID)) || !bytes.Contains(data, []byte(imgAtt.ID)) {
			t.Fatalf("image-only page %d %s", status, data)
		}
		status, data = doJSON(t, hc, "GET", endpoint+"?output=z-call", tok, nil)
		if status != 200 || !bytes.Contains(data, []byte("lazy-output")) {
			t.Fatal(status, string(data))
		}
		for query, want := range map[string]int{"?limit=101": 400, "?limit=1&before=bad": 400, "?output=missing": 404} {
			if got, _ := doJSON(t, hc, "GET", endpoint+query, tok, nil); got != want {
				t.Fatal(query, got)
			}
		}
		for _, query := range []string{"?limit=1", "?output=z-call", "/events"} {
			if got, _ := doJSON(t, hc, "GET", endpoint+query, bobTok, nil); got != 403 {
				t.Fatal(query, got)
			}
		}
	})
	t.Run("Projects", func(t *testing.T) {
		model, err := st.GetDefaultModelProfile(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		url := ts.URL + "/api/v1/sessions"
		create := func(token string, p *store.Project, clone string, want int) store.ChatSession {
			t.Helper()
			status, data := doJSON(t, hc, "POST", url, token, map[string]any{"device_id": pr.DeviceID, "project": p, "clone": clone})
			if status != want {
				t.Fatalf("%d %s", status, data)
			}
			var row store.ChatSession
			if want == 201 && (json.Unmarshal(data, &row) != nil || row.Project == nil) {
				t.Fatal(string(data))
			}
			return row
		}
		p := &store.Project{Name: "demo", Root: `C:\demo`, Model: model.ID, Memory: "only A", Skills: "demo-skill", Rules: "demo-rule", Env: "TOKEN=value"}
		create(tok, p, "", 400)
		p.Env = "TOKEN,HOME"
		a := create(tok, p, "", 201)
		p.Memory = "only B"
		b := create(tok, p, "", 201)
		copy := create(tok, nil, a.ID, 201)
		if copy.Project.ID != a.Project.ID || copy.Project.Memory != "only A" || b.Project.ID == a.Project.ID {
			t.Fatal(copy)
		}
		create(bobTok, nil, a.ID, 403)
		stale := a
		stale.ID = "stale-project-session"
		project := *a.Project
		project.Root = "relative-directory"
		stale.Project = &project
		if err := st.CreateChatSession(ctx, &stale); err != nil {
			t.Fatal(err)
		}
		for _, action := range []string{"plan", "create"} {
			body := map[string]any{"Action": action, "Session": stale.ID, "Key": "stale-project", "Text": "check", "Steps": []string{"/context"}}
			if code, data := doJSON(t, hc, "POST", ts.URL+"/api/v1/tasks", tok, body); code != 403 {
				t.Fatal(action, code, string(data))
			}
		}
		code, data := doJSON(t, hc, "POST", url+"/"+copy.ID+"/messages", tok, map[string]string{"content": "project-probe", "model_id": "missing"})
		if code != 202 {
			t.Fatal(code, string(data))
		}
		select {
		case prompt := <-projectPrompt:
			if !strings.Contains(prompt, "only A") || !strings.Contains(prompt, "demo-skill") || !strings.Contains(prompt, "demo-rule") || !strings.Contains(prompt, "TOKEN,HOME") || strings.Contains(prompt, "only B") {
				t.Fatal(prompt)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("project model timeout")
		}

		status, _ := doJSON(t, hc, "POST", url+"/"+a.ID+"/tool-run", tok, map[string]any{"tool": "fs.read", "args": map[string]string{"path": "../other"}})
		if status != 400 {
			t.Fatal(status)
		}
	})
	t.Run("WeixinChat", func(t *testing.T) { testWeixinChat(t, srv, st, ts, tok, bobTok, pr.DeviceID, taskStarted, broker) })
	t.Run("Weixin", func(t *testing.T) { testWeixin(t, srv, st, ts, tok, bobTok, pr.DeviceID) })
	t.Run("Notifications", func(t *testing.T) {
		endpoint := ts.URL + "/api/v1/notifications"
		for _, tc := range []struct {
			token, addr string
			want        int
		}{{tok, "https://127.0.0.1/a", 400}, {tok, "https://example.invalid/private-hook", 200}, {bobTok, "", 200}, {tok, "", 200}} {
			method := "GET"
			var body any
			if tc.addr != "" {
				method = "POST"
				body = map[string]any{"Zone": "Asia/Singapore", "Minutes": 3, "Channels": map[string]string{"webhook": tc.addr}}
			}
			code, data := doJSON(t, hc, method, endpoint, tc.token, body)
			if code != tc.want || bytes.Contains(data, []byte("private-hook")) || bytes.Contains(data, []byte("webhook")) != (tc.token == tok && code == 200) {
				t.Fatalf("%d %s", code, data)
			}
		}
		code, _ := doJSON(t, hc, "POST", endpoint, tok, map[string]any{"Zone": "UTC", "Minutes": 10, "Channels": map[string]string{"webhook": ""}})
		if code != 200 {
			t.Fatal(code)
		}
	})
	t.Run("BackgroundTasks", func(t *testing.T) {
		url := ts.URL + "/api/v1/tasks"
		postTask := func(token string, body any, want int) store.Task {
			t.Helper()
			code, data := doJSON(t, hc, "POST", url, token, body)
			if code != want {
				t.Fatalf("%d: %s", code, data)
			}
			var task store.Task
			if want == 200 && (json.Unmarshal(data, &task) != nil || task.ID == "" || bytes.Contains(data, []byte("task-probe"))) {
				t.Fatal(string(data))
			}
			return task
		}
		wait := func(id, state string) store.Task {
			t.Helper()
			for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
				code, data := doJSON(t, hc, "GET", url+"?state="+state, tok, nil)
				var rows []store.Task
				if code != 200 || json.Unmarshal(data, &rows) != nil {
					t.Fatal(string(data))
				}
				for _, row := range rows {
					if row.State != state {
						t.Fatal(row)
					}
					if row.ID == id {
						return row
					}
				}
			}
			rows, _ := st.Tasks(cs.UserID, "", id)
			t.Fatal(state, rows)
			return store.Task{}
		}
		create := map[string]any{"Action": "create", "Key": "request-01", "Session": cs.ID, "Steps": []string{"task-probe", "/context"}}
		postTask(bobTok, create, 403)
		postTask(tok, map[string]string{"Action": "create"}, 400)
		first := postTask(tok, create, 200)
		for _, token := range []string{bobTok, tok} {
			code, data := doJSON(t, hc, "GET", url+"?id="+first.ID, token, nil)
			var rows []store.Task
			if code != 200 || json.Unmarshal(data, &rows) != nil || bytes.Contains(data, []byte("task-probe")) {
				t.Fatal(code, string(data))
			}
			if token == bobTok && len(rows) != 0 || token == tok && (len(rows) != 1 || rows[0].ID != first.ID) {
				t.Fatal("unexpected notification target", rows)
			}
		}
		if postTask(tok, create, 200).ID != first.ID {
			t.Fatal("duplicate")
		}
		select {
		case <-taskStarted:
		case <-time.After(4 * time.Second):
			t.Fatal("model")
		}
		control := func(task store.Task, action string) map[string]any {
			return map[string]any{"Action": action, "Revision": task.Revision, "ID": task.ID}
		}
		draft := map[string]any{"Action": "plan", "Session": cs.ID, "Text": "plan-example"}
		postTask(bobTok, draft, 403)
		if code, data := doJSON(t, hc, "POST", url, tok, draft); code != 200 || !bytes.Contains(data, []byte("计划检查")) {
			t.Fatal(code, string(data))
		}
		pause := control(wait(first.ID, "running"), "pause")
		postTask(bobTok, pause, 404)
		postTask(tok, pause, 200)
		postTask(tok, pause, 409)
		create["Key"] = "request-02"
		second := postTask(tok, create, 200)
		wait(second.ID, "queued")
		taskRelease <- true
		paused := wait(first.ID, "paused")
		if paused.Done != 1 {
			t.Fatal(paused)
		}
		select {
		case <-taskStarted:
		case <-time.After(4 * time.Second):
			t.Fatal("second")
		}
		postTask(tok, control(wait(second.ID, "running"), "cancel"), 200)
		wait(second.ID, "cancelled")
		postTask(tok, control(paused, "resume"), 200)
		if done := wait(first.ID, "completed"); done.Done != 2 || len(done.Log) < 6 {
			t.Fatal(done)
		}
		planned := map[string]any{"Action": "create", "Key": "plan-test", "Session": cs.ID, "Steps": []string{"task-probe", "observe-step-skip", "observe-step-old"}, "Optional": []bool{false, true, false}}
		job := postTask(tok, planned, 200)
		select {
		case <-taskStarted:
		case <-time.After(4 * time.Second):
			t.Fatal("start")
		}
		job = wait(job.ID, "running")
		edit := control(job, "edit")
		edit["Index"], edit["Text"] = 0, "observe-step-new"
		postTask(tok, edit, 409)
		edit["Index"] = 2
		postTask(bobTok, edit, 404)
		job = postTask(tok, edit, 200)
		skip := control(job, "skip")
		skip["Index"] = 2
		postTask(tok, skip, 409)
		skip["Index"] = 1
		job = postTask(tok, skip, 200)
		add := control(job, "supplement")
		add["Text"] = "observe-step-extra"
		postTask(tok, add, 200)
		postTask(tok, add, 409)
		if duplicate := postTask(tok, planned, 200); duplicate.ID != job.ID || duplicate.Total != 4 {
			t.Fatal("retry lost edited plan", duplicate)
		}
		planned["Optional"] = []bool{false, false, false}
		postTask(tok, planned, 409)
		planned["Optional"] = []bool{false, true, false}
		planned["Steps"] = []string{"changed", "observe-step-skip", "observe-step-old"}
		postTask(tok, planned, 409)
		current := wait(job.ID, "running")
		inspect := control(current, "inspect")
		postTask(bobTok, inspect, 404)
		code, data := doJSON(t, hc, "POST", url, tok, inspect)
		var steps []string
		if code != 200 || json.Unmarshal(data, &steps) != nil || len(steps) != 4 || steps[1] != "observe-step-extra" || steps[3] != "observe-step-new" {
			t.Fatal(code, string(data))
		}
		if len(observed) > 0 {
			t.Fatal("early execution")
		}
		taskRelease <- true
		done := wait(job.ID, "completed")
		if done.Done != 4 || !done.Plan[2].Skipped || done.Plan[0].Elapsed <= 0 || len(observed) != 2 || !containsAll(<-observed, "extra") || !containsAll(<-observed, "new") {
			t.Fatal(done)
		}
		model, _ := coord.ResolveModel(ctx, "")
		interrupted := store.Task{ID: "interrupted", Owner: cs.UserID, Session: cs.ID, Done: 1, Total: 2, Input: store.TaskInput{Steps: []string{"task-probe", "/context"}, ModelID: model.ProfileID, Model: model.Model, URL: model.BaseURL}}
		if err := st.SaveTask(&interrupted, "running", "test"); err != nil {
			t.Fatal(err)
		}
		api.New(cfg, st, h, broker, coord, "restart", nil, nil)
		pending := wait(interrupted.ID, "confirm")
		postTask(tok, control(pending, "resume"), 409)
		postTask(tok, control(pending, "confirm"), 200)
		wait(interrupted.ID, "completed")
		failed := interrupted
		failed.ID = "failed-task"
		failed.Revision = 0
		failed.Input.ModelID = "missing"
		if err := st.SaveTask(&failed, "queued", "test"); err != nil {
			t.Fatal(err)
		}
		api.New(cfg, st, h, broker, coord, "restart", nil, nil)
		failure := wait(failed.ID, "failed")
		postTask(tok, control(failure, "retry"), 200)
		if retried := wait(failed.ID, "failed"); retried.Revision <= failure.Revision || retried.Done != 1 {
			t.Fatal(retried)
		}
		var jobs []store.Task
		for i, id := range []string{"parallel-A", "parallel-B", "parallel-C"} {
			session := cs
			session.ID = id
			if err := st.CreateChatSession(ctx, &session); err != nil {
				t.Fatal(err)
			}
			create["Session"], create["Key"] = id, id
			jobs = append(jobs, postTask(tok, create, 200))
			if i < 2 {
				select {
				case <-taskStarted:
				case <-time.After(4 * time.Second):
					t.Fatal(id)
				}
			}
		}
		select {
		case <-taskStarted:
			t.Fatal("concurrency exceeded")
		case <-time.After(120 * time.Millisecond):
		}
		postTask(tok, control(wait(jobs[2].ID, "queued"), "cancel"), 200)
		for _, job := range jobs[:2] {
			postTask(tok, control(wait(job.ID, "running"), "cancel"), 200)
			wait(job.ID, "cancelled")
		}

	})
	if os.Getenv("REMOTE_AGENT_PERF15") == "1" {
		t.Run("Performance", func(t *testing.T) {
			measurePerformance(t, hc, endpoint, tok, st, cs.ID, broker, coord, firstChunk)
		})
	}
	mu.Lock()
	defer mu.Unlock()
	if !llmSawImageURL || !llmSawFileText {
		t.Fatalf("LLM did not receive multimodal content: sawImage=%v sawFileText=%v", llmSawImageURL, llmSawFileText)
	}
}

func containsAll(s, sub string) bool {
	return bytes.Contains([]byte(s), []byte(sub))
}
