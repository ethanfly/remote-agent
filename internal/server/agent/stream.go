package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ethanfly/remote-agent/internal/server/auth"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Keep explicitly configured local model servers usable. Check the resolved
// address at dial time so DNS cannot redirect a model request to metadata.
func modelClient() *http.Client {
	dialer := &net.Dialer{Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip := net.ParseIP(strings.Split(host, "%")[0])
		if ip == nil || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
			return errors.New("禁止访问此模型地址")
		}
		return nil
	}}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = dialer.DialContext
	transport.TLSHandshakeTimeout = 0 // the connection phase includes TLS
	return &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// ModelHTTPClient applies the same network restrictions to admin discovery and tests.
func ModelHTTPClient(timeout time.Duration) *http.Client {
	client := modelClient()
	client.Timeout = timeout
	return client
}

// BeginTurn acquires the per-session operation lock without marking it as a
// running turn. Configuration updates and deletion use this lock only, so they
// never appear in session lists as running.
func (c *Coordinator) BeginTurn(id string) (context.Context, func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.turns[id] != nil {
		return nil, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	t := &sessionTurn{cancel: cancel}
	c.turns[id] = t
	return ctx, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.turns[id] != t {
			cancel()
			return
		}
		delete(c.turns, id)
		delete(c.inboxes, id)
		if t.running {
			c.publishRunning(t.owner, id, false)
		}
		cancel()
	}
}

// StartRun marks an acquired lock as a real running turn owned by the session
// owner. State changes are published while holding the coordinator lock so a
// finish from the previous turn can never arrive after the next start.
func (c *Coordinator) StartRun(id, owner string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := c.turns[id]
	if t == nil || t.running {
		return false
	}
	t.running = true
	t.owner = owner
	c.publishRunning(owner, id, true)
	return true
}

func (c *Coordinator) publishRunning(owner, id string, running bool) {
	if c.broker == nil || owner == "" {
		return
	}
	c.broker.PublishUser(owner, "session_running", map[string]any{
		"session_id": id,
		"running":    running,
	})
}

// StartChainRun marks a web turn chain as running so follow-up inputs can be
// steered into it or queued on its turn lock.
func (c *Coordinator) StartChainRun(id, owner string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := c.turns[id]
	if t == nil || t.running {
		return false
	}
	t.running = true
	t.chain = true
	t.stopped = false
	t.owner = owner
	c.publishRunning(owner, id, true)
	return true
}

// SessionTurnState reports whether a turn is running and whether it is a web
// chain-managed turn that accepts live steering/queueing.
func (c *Coordinator) SessionTurnState(id string) (active bool, chain bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := c.turns[id]
	if t == nil || !t.running {
		return false, false
	}
	return true, t.chain && !t.stopped
}

func (c *Coordinator) StopTurn(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := c.turns[id]
	if t == nil || !t.running {
		return false
	}
	t.stopped = true
	c.clearInboxItemsLocked(id)
	t.cancel()
	return true
}

// TurnActive reports whether a real turn (not a config or delete lock) is running.
func (c *Coordinator) TurnActive(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := c.turns[id]
	return t != nil && t.running
}

var (
	errVision     = errors.New("模型不支持图片输入")
	errStopped    = errors.New("已停止本轮执行")
	errStream     = errors.New("模型不支持流式请求")
	errIncomplete = errors.New("模型响应中断或格式不完整")
	errLimited    = errors.New("模型请求受限，请稍后再试")
)

func modelError(status int, raw []byte) error {
	msg := strings.ToLower(string(raw))
	if status == 429 || strings.Contains(msg, "rate_limit") || strings.Contains(msg, "rate limit") {
		return errLimited
	}
	if status >= 500 && status != 504 {
		return transientError(fmt.Sprintf("模型服务错误 (HTTP %d)", status))
	}
	if status == 408 || status == 504 {
		return transientError(fmt.Sprintf("模型服务超时 (HTTP %d)", status))
	}
	if status == 401 || status == 403 {
		return fmt.Errorf("模型访问被拒绝 (HTTP %d)", status)
	}
	if status == 400 || status == 422 || status == 200 {
		unsupported := strings.Contains(msg, "support") || strings.Contains(msg, "not allowed") || strings.Contains(msg, "unknown parameter") || strings.Contains(msg, "only text")
		if (unsupported || strings.Contains(msg, "does not accept")) && (strings.Contains(msg, "vision") || strings.Contains(msg, "image") || strings.Contains(msg, "multimodal")) {
			return errVision
		}
		if (unsupported || strings.Contains(msg, "must be false")) && strings.Contains(msg, "stream") {
			return errStream
		}
	}
	return fmt.Errorf("模型服务错误 (HTTP %d)", status)
}

func timeoutOr(value time.Duration, seconds int) time.Duration {
	if value > 0 {
		return value
	}
	return time.Duration(seconds) * time.Second
}

func (c *Coordinator) callLLM(parent context.Context, llm *ResolvedLLM, msgs []chatMsg, tools []map[string]any, emit func(string)) (*chatMsg, error) {
	ctx, stop := context.WithTimeoutCause(parent, timeoutOr(c.cfg.LLMTotalTimeout, 600), transientError("模型总时限超时"))
	defer stop()
	body := chatCompletionReq{Model: llm.Model, Messages: msgs, Tools: tools, Stream: true}
	if llm.Temperature > 0 {
		body.Temperature = &llm.Temperature
	}
	if _, output := classicLimits(llm); output > 0 {
		body.MaxTokens = output
	}
	result := &chatMsg{Role: "assistant", Content: ""}
	if parent.Value(attemptKey{}) != nil {
		body.StreamOptions = map[string]bool{"include_usage": true}
	}
	err := c.requestModel(ctx, llm, body, result, emit)
	if body.StreamOptions != nil && errors.Is(err, errStream) && result.Content == "" && len(result.ToolCalls) == 0 && ctx.Err() == nil {
		body.StreamOptions = nil
		err = c.requestModel(ctx, llm, body, result, emit)
	}
	if errors.Is(err, errStream) && result.Content == "" && len(result.ToolCalls) == 0 && ctx.Err() == nil {
		body.Stream = false
		err = c.requestModel(ctx, llm, body, result, emit)
	}
	if parent.Err() != nil {
		return result, errStopped
	}
	return result, err
}

func (c *Coordinator) requestModel(parent context.Context, llm *ResolvedLLM, body chatCompletionReq, result *chatMsg, emit func(string)) (err error) {
	body.ReasoningOptions = ModelReasoning(llm.BaseURL, llm.Model, llm.ReasoningEffort)
	if completionTokens(llm.Model) {
		body.MaxCompletionTokens, body.MaxTokens = body.MaxTokens, 0
		if llm.ReasoningEffort != "none" {
			body.Temperature = nil
		}
	}
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	var mu sync.Mutex
	var timer *time.Timer
	var generation int
	arm := func(d time.Duration, label string) {
		mu.Lock()
		defer mu.Unlock()
		generation++
		current := generation
		if timer != nil {
			timer.Stop()
		}
		if d == 0 {
			return
		}
		timer = time.AfterFunc(d, func() {
			mu.Lock()
			defer mu.Unlock()
			if generation == current {
				cancel(transientError(label))
			}
		})
	}
	defer func() {
		arm(0, "")
		if ctx.Err() != nil {
			err = context.Cause(ctx)
		}
	}()
	arm(timeoutOr(c.cfg.LLMConnectTimeout, 10), "模型连接超时")
	trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) {
		arm(timeoutOr(c.cfg.LLMFirstTimeout, 180), "模型首响应超时")
	}}
	endpoint := strings.TrimRight(llm.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequestWithContext(httptrace.WithClientTrace(ctx, trace), "POST", endpoint, bytes.NewReader(data))
	if err != nil || req.URL.User != nil || req.URL.Hostname() == "" || (req.URL.Scheme != "http" && req.URL.Scheme != "https") {
		return errors.New("模型地址无效")
	}
	attempt, _ := parent.Value(attemptKey{}).(*modelAttempt)
	if attempt != nil {
		req.Header.Set("X-Request-ID", attempt.ID)
	}
	req.Header.Set("Content-Type", "application/json")
	if key := strings.TrimSpace(llm.APIKey); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := c.httpC.Do(req)
	if err != nil {
		return transientError("模型连接失败")
	}
	defer resp.Body.Close()
	reader := bufio.NewReader(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode == http.StatusTooManyRequests {
		return errLimited
	}
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(reader, 65536))
		return modelError(resp.StatusCode, raw)
	}
	idle := func() { arm(timeoutOr(c.cfg.LLMIdleTimeout, 90), "模型流空闲超时") }
	first, err := reader.Peek(1)
	if err != nil {
		return errIncomplete
	}
	if strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") || first[0] == 'd' || first[0] == ':' {
		return readStream(reader, result, emit, idle, attempt)
	}
	idle()
	var parsed chatCompletionResp
	var payload bytes.Buffer
	buf := make([]byte, 32768)
	for {
		n, readErr := reader.Read(buf)
		if n > 0 {
			idle()
			payload.Write(buf[:n])
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return errIncomplete
		}
	}
	raw := payload.Bytes()
	if json.Unmarshal(raw, &parsed) != nil {
		return errIncomplete
	}
	if parsed.Error != nil {
		return modelError(200, raw)
	}
	if len(parsed.Choices) == 0 {
		return errIncomplete
	}
	if attempt != nil {
		attempt.Usage = parsed.Usage
	}
	choice := parsed.Choices[0]
	*result = choice.Message
	result.Role = "assistant"
	return validateCalls(result, choice.FinishReason)
}

func validateCalls(msg *chatMsg, finish string) error {
	if finish == "length" {
		return errors.New("模型输出达到长度上限")
	}
	if finish == "content_filter" {
		return errors.New("模型输出被内容过滤器拦截")
	}
	if finish != "" && finish != "stop" && finish != "tool_calls" {
		return errIncomplete
	}
	seen := map[string]bool{}
	for _, call := range msg.ToolCalls {
		args := strings.TrimSpace(call.Function.Arguments)
		if (call.Type != "" && call.Type != "function") || call.ID == "" || seen[call.ID] || call.Function.Name == "" || !strings.HasPrefix(args, "{") || !json.Valid([]byte(args)) {
			return errIncomplete
		}
		seen[call.ID] = true
	}
	if len(msg.ToolCalls) == 0 && (msg.Content == nil || msg.Content == "" || finish == "tool_calls") {
		return errIncomplete
	}
	return nil
}

type streamFrame struct {
	Usage   *modelUsage
	Error   json.RawMessage
	Choices []struct {
		Index  int
		Finish string `json:"finish_reason"`
		Delta  struct {
			Content string
			Calls   []struct {
				Index int
				toolCall
			} `json:"tool_calls"`
		}
	}
}

func readStream(reader io.Reader, result *chatMsg, emit func(string), idle func(), attempts ...*modelAttempt) error {
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(nil, 4<<20)
	var text strings.Builder
	defer func() { result.Content = text.String() }()
	finish := ""
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(line[5:])
		if data == "[DONE]" {
			result.Content = text.String()
			return validateCalls(result, finish)
		}
		var frame streamFrame
		if json.Unmarshal([]byte(data), &frame) != nil {
			return errIncomplete
		}
		if len(frame.Error) > 0 && string(frame.Error) != "null" {
			return modelError(200, frame.Error)
		}
		if frame.Usage != nil && len(attempts) > 0 && attempts[0] != nil {
			attempts[0].Usage = frame.Usage
		}
		for _, choice := range frame.Choices {
			if choice.Index != 0 {
				continue
			}
			if finish != "" {
				return errIncomplete
			}
			idle()
			if delta := choice.Delta.Content; delta != "" {
				text.WriteString(delta)
				emit(delta)
			}
			for _, part := range choice.Delta.Calls {
				if part.Index < 0 || part.Index >= 128 || (part.Type != "" && part.Type != "function") {
					return errIncomplete
				}
				for len(result.ToolCalls) <= part.Index {
					result.ToolCalls = append(result.ToolCalls, toolCall{Type: "function"})
				}
				call := &result.ToolCalls[part.Index]
				call.ID += part.ID
				call.Function.Name += part.Function.Name
				call.Function.Arguments += part.Function.Arguments
			}
			finish = choice.Finish
		}
	}
	if scanner.Err() == nil && finish != "" {
		result.Content = text.String()
		return validateCalls(result, finish)
	}
	return errIncomplete
}

// AnalyzeService receives only a validated status code, without history or tools.
func (c *Coordinator) AnalyzeService(ctx context.Context, m *ResolvedLLM, code, owner string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	var result chatMsg
	start := time.Now()
	a := &modelAttempt{ID: auth.NewID("req"), Model: m.Model, State: "成功"}
	ctx = context.WithValue(ctx, attemptKey{}, a)
	err := c.requestModel(ctx, m, chatCompletionReq{Model: m.Model, MaxTokens: 400, Messages: []chatMsg{{Role: "user", Content: "服务巡检异常，信号为 " + code + "。用中文简述可能原因和只读排查步骤，避免假设具体环境。"}}}, &result, func(string) {})
	answer, _ := result.Content.(string)
	a.MS = time.Since(start).Milliseconds()
	if err != nil {
		a.State = "失败"
		if strings.Contains(err.Error(), "超时") || ctx.Err() == context.DeadlineExceeded {
			a.State = "超时"
		}
	}
	t := ModelTrace{Owner: owner, TotalMS: a.MS, Attempts: []*modelAttempt{a}}
	if answer != "" {
		t.FirstMS = &a.MS
	}
	b, _ := json.Marshal(t)
	if c.store.RecordDiagnosis(a.ID, owner, start.UnixMilli(), b) != nil {
		slog.Warn("巡检模型计量写入失败")
	}
	return strings.TrimSpace(answer), err
}
