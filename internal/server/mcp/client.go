// Package mcp implements a lightweight pure-Go MCP (Model Context Protocol)
// client supporting Streamable HTTP, legacy HTTP+SSE, and stdio transports.
package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type ServerConfig struct {
	ID        string
	Name      string
	Transport string // "http" | "sse" | "stdio"
	URL       string
	Headers   map[string]string
	Command   string
	Args      []string
	Env       map[string]string
}

type ToolInfo struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type callToolResult struct {
	Content []struct {
		Type string `json:"type"`
		Text string `json:"text,omitempty"`
	} `json:"content"`
	IsError bool `json:"isError"`
}

var reqID atomic.Int64

func nextID() int64 {
	return reqID.Add(1)
}

func initParams() map[string]any {
	return map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"clientInfo": map[string]string{
			"name":    "remote-agent-server",
			"version": "1.2.0",
		},
	}
}

// ListTools connects to the configured MCP server, completes initialize, and lists tools.
func ListTools(ctx context.Context, cfg ServerConfig) ([]ToolInfo, error) {
	switch strings.ToLower(strings.TrimSpace(cfg.Transport)) {
	case "", "http", "streamable_http":
		return httpListTools(ctx, cfg)
	case "sse":
		return sseListTools(ctx, cfg)
	case "stdio":
		return stdioListTools(ctx, cfg)
	default:
		return nil, fmt.Errorf("unsupported MCP transport: %s", cfg.Transport)
	}
}

// CallTool connects to the configured MCP server and executes a single tool call.
func CallTool(ctx context.Context, cfg ServerConfig, toolName string, args json.RawMessage) (string, bool, error) {
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	var parsedArgs any
	if err := json.Unmarshal(args, &parsedArgs); err != nil {
		parsedArgs = map[string]any{}
	}
	switch strings.ToLower(strings.TrimSpace(cfg.Transport)) {
	case "", "http", "streamable_http":
		return httpCallTool(ctx, cfg, toolName, parsedArgs)
	case "sse":
		return sseCallTool(ctx, cfg, toolName, parsedArgs)
	case "stdio":
		return stdioCallTool(ctx, cfg, toolName, parsedArgs)
	default:
		return "", true, fmt.Errorf("unsupported MCP transport: %s", cfg.Transport)
	}
}

func formatToolResult(raw json.RawMessage) (string, bool, error) {
	var res callToolResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return string(raw), false, nil
	}
	var parts []string
	for _, c := range res.Content {
		if c.Text != "" {
			parts = append(parts, c.Text)
		} else {
			b, _ := json.Marshal(c)
			parts = append(parts, string(b))
		}
	}
	if len(parts) == 0 {
		return string(raw), res.IsError, nil
	}
	return strings.Join(parts, "\n"), res.IsError, nil
}

// ---------- Streamable HTTP ----------

func httpRPC(ctx context.Context, client *http.Client, cfg ServerConfig, sessionID *string, req rpcRequest) (*rpcResponse, error) {
	b, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSpace(cfg.URL), bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json, text/event-stream")
	if sessionID != nil && *sessionID != "" {
		httpReq.Header.Set("Mcp-Session-Id", *sessionID)
	}
	for k, v := range cfg.Headers {
		if strings.TrimSpace(k) != "" {
			httpReq.Header.Set(k, v)
		}
	}
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" && sessionID != nil {
		*sessionID = sid
	}
	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNoContent {
		return nil, nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		return nil, fmt.Errorf("MCP HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	if req.ID == 0 {
		return nil, nil
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "text/event-stream") {
		return parseSSERPCResponse(raw, req.ID)
	}
	var out rpcResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("decode MCP JSON-RPC response: %w (%s)", err, trimSnippet(string(raw)))
	}
	if out.Error != nil {
		return nil, fmt.Errorf("MCP error %d: %s", out.Error.Code, out.Error.Message)
	}
	return &out, nil
}

func parseSSERPCResponse(raw []byte, wantID int64) (*rpcResponse, error) {
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	var dataLines []string
	var last *rpcResponse
	wantStr := fmt.Sprintf("%d", wantID)
	flush := func() (*rpcResponse, error) {
		if len(dataLines) == 0 {
			return nil, nil
		}
		payload := strings.Join(dataLines, "\n")
		dataLines = nil
		var r rpcResponse
		if err := json.Unmarshal([]byte(payload), &r); err != nil {
			return nil, nil
		}
		last = &r
		idStr := strings.Trim(string(r.ID), `" `)
		if idStr == wantStr {
			if r.Error != nil {
				return nil, fmt.Errorf("MCP error %d: %s", r.Error.Code, r.Error.Message)
			}
			return &r, nil
		}
		return nil, nil
	}
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if r, err := flush(); err != nil || r != nil {
				return r, err
			}
			continue
		}
		if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	if r, err := flush(); err != nil || r != nil {
		return r, err
	}
	if last != nil {
		if last.Error != nil {
			return nil, fmt.Errorf("MCP error %d: %s", last.Error.Code, last.Error.Message)
		}
		return last, nil
	}
	return nil, errors.New("no JSON-RPC response found in SSE stream")
}

func httpSession(ctx context.Context, cfg ServerConfig) (*http.Client, *string, error) {
	client := &http.Client{Timeout: 30 * time.Second}
	var sid string
	_, err := httpRPC(ctx, client, cfg, &sid, rpcRequest{
		JSONRPC: "2.0",
		ID:      nextID(),
		Method:  "initialize",
		Params:  initParams(),
	})
	if err != nil {
		return nil, nil, err
	}
	_, _ = httpRPC(ctx, client, cfg, &sid, rpcRequest{
		JSONRPC: "2.0",
		Method:  "notifications/initialized",
	})
	return client, &sid, nil
}

func httpListTools(ctx context.Context, cfg ServerConfig) ([]ToolInfo, error) {
	client, sid, err := httpSession(ctx, cfg)
	if err != nil {
		return nil, err
	}
	resp, err := httpRPC(ctx, client, cfg, sid, rpcRequest{
		JSONRPC: "2.0",
		ID:      nextID(),
		Method:  "tools/list",
		Params:  map[string]any{},
	})
	if err != nil {
		return nil, err
	}
	var out struct {
		Tools []ToolInfo `json:"tools"`
	}
	if err := json.Unmarshal(resp.Result, &out); err != nil {
		return nil, err
	}
	return out.Tools, nil
}

func httpCallTool(ctx context.Context, cfg ServerConfig, toolName string, args any) (string, bool, error) {
	client, sid, err := httpSession(ctx, cfg)
	if err != nil {
		return "", true, err
	}
	resp, err := httpRPC(ctx, client, cfg, sid, rpcRequest{
		JSONRPC: "2.0",
		ID:      nextID(),
		Method:  "tools/call",
		Params: map[string]any{
			"name":      toolName,
			"arguments": args,
		},
	})
	if err != nil {
		return "", true, err
	}
	return formatToolResult(resp.Result)
}

// ---------- Legacy HTTP+SSE ----------

func withSSESession(ctx context.Context, cfg ServerConfig, fn func(call func(method string, params any) (*rpcResponse, error), notify func(method string)) error) error {
	sCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	req, err := http.NewRequestWithContext(sCtx, http.MethodGet, strings.TrimSpace(cfg.URL), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	for k, v := range cfg.Headers {
		if strings.TrimSpace(k) != "" {
			req.Header.Set(k, v)
		}
	}
	sseClient := &http.Client{}
	resp, err := sseClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("MCP SSE HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	endpointCh := make(chan string, 1)
	var mu sync.Mutex
	pending := map[string]chan *rpcResponse{}
	go func() {
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		var evName string
		var dataLines []string
		flush := func() {
			if len(dataLines) == 0 {
				evName = ""
				return
			}
			data := strings.Join(dataLines, "\n")
			name := evName
			evName = ""
			dataLines = nil
			if name == "endpoint" {
				select {
				case endpointCh <- strings.TrimSpace(data):
				default:
				}
				return
			}
			var r rpcResponse
			if json.Unmarshal([]byte(data), &r) != nil {
				return
			}
			idKey := strings.Trim(string(r.ID), `" `)
			mu.Lock()
			ch := pending[idKey]
			delete(pending, idKey)
			mu.Unlock()
			if ch != nil {
				ch <- &r
			}
		}
		for sc.Scan() {
			line := sc.Text()
			if line == "" {
				flush()
				continue
			}
			if strings.HasPrefix(line, "event:") {
				evName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			} else if strings.HasPrefix(line, "data:") {
				dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
			}
		}
		flush()
	}()

	var rawEp string
	select {
	case rawEp = <-endpointCh:
	case <-sCtx.Done():
		return sCtx.Err()
	case <-time.After(10 * time.Second):
		return errors.New("timed out waiting for MCP SSE endpoint event")
	}

	baseU, _ := url.Parse(strings.TrimSpace(cfg.URL))
	epU, err := url.Parse(rawEp)
	if err != nil {
		return fmt.Errorf("invalid SSE endpoint URL: %w", err)
	}
	msgURL := epU.String()
	if baseU != nil && !epU.IsAbs() {
		msgURL = baseU.ResolveReference(epU).String()
	}

	postClient := &http.Client{Timeout: 20 * time.Second}
	post := func(payload rpcRequest) error {
		b, _ := json.Marshal(payload)
		pReq, err := http.NewRequestWithContext(sCtx, http.MethodPost, msgURL, bytes.NewReader(b))
		if err != nil {
			return err
		}
		pReq.Header.Set("Content-Type", "application/json")
		for k, v := range cfg.Headers {
			if strings.TrimSpace(k) != "" {
				pReq.Header.Set(k, v)
			}
		}
		pResp, err := postClient.Do(pReq)
		if err != nil {
			return err
		}
		defer pResp.Body.Close()
		_, _ = io.Copy(io.Discard, pResp.Body)
		if pResp.StatusCode >= 300 {
			return fmt.Errorf("MCP SSE POST HTTP %d", pResp.StatusCode)
		}
		return nil
	}

	call := func(method string, params any) (*rpcResponse, error) {
		id := nextID()
		idKey := fmt.Sprintf("%d", id)
		ch := make(chan *rpcResponse, 1)
		mu.Lock()
		pending[idKey] = ch
		mu.Unlock()
		defer func() {
			mu.Lock()
			delete(pending, idKey)
			mu.Unlock()
		}()
		if err := post(rpcRequest{JSONRPC: "2.0", ID: id, Method: method, Params: params}); err != nil {
			return nil, err
		}
		select {
		case r := <-ch:
			if r.Error != nil {
				return nil, fmt.Errorf("MCP error %d: %s", r.Error.Code, r.Error.Message)
			}
			return r, nil
		case <-sCtx.Done():
			return nil, sCtx.Err()
		}
	}
	notify := func(method string) {
		_ = post(rpcRequest{JSONRPC: "2.0", Method: method})
	}

	if _, err := call("initialize", initParams()); err != nil {
		return err
	}
	notify("notifications/initialized")
	return fn(call, notify)
}

func sseListTools(ctx context.Context, cfg ServerConfig) ([]ToolInfo, error) {
	var tools []ToolInfo
	err := withSSESession(ctx, cfg, func(call func(string, any) (*rpcResponse, error), _ func(string)) error {
		resp, err := call("tools/list", map[string]any{})
		if err != nil {
			return err
		}
		var out struct {
			Tools []ToolInfo `json:"tools"`
		}
		if err := json.Unmarshal(resp.Result, &out); err != nil {
			return err
		}
		tools = out.Tools
		return nil
	})
	return tools, err
}

func sseCallTool(ctx context.Context, cfg ServerConfig, toolName string, args any) (string, bool, error) {
	var text string
	var isErr bool
	err := withSSESession(ctx, cfg, func(call func(string, any) (*rpcResponse, error), _ func(string)) error {
		resp, err := call("tools/call", map[string]any{"name": toolName, "arguments": args})
		if err != nil {
			return err
		}
		text, isErr, err = formatToolResult(resp.Result)
		return err
	})
	if err != nil {
		return "", true, err
	}
	return text, isErr, nil
}

// ---------- Stdio ----------

func withStdioSession(ctx context.Context, cfg ServerConfig, fn func(call func(method string, params any) (*rpcResponse, error)) error) error {
	if strings.TrimSpace(cfg.Command) == "" {
		return errors.New("stdio MCP server command is empty")
	}
	cmd := exec.CommandContext(ctx, cfg.Command, cfg.Args...)
	env := os.Environ()
	for k, v := range cfg.Env {
		env = append(env, k+"="+v)
	}
	cmd.Env = env
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start MCP command %q: %w", cfg.Command, err)
	}
	defer func() {
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	var writeMu sync.Mutex
	var pendMu sync.Mutex
	pending := map[string]chan *rpcResponse{}
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for sc.Scan() {
			var r rpcResponse
			if json.Unmarshal(sc.Bytes(), &r) != nil {
				continue
			}
			idKey := strings.Trim(string(r.ID), `" `)
			pendMu.Lock()
			ch := pending[idKey]
			delete(pending, idKey)
			pendMu.Unlock()
			if ch != nil {
				ch <- &r
			}
		}
	}()

	send := func(req rpcRequest) error {
		b, err := json.Marshal(req)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		_, err = stdin.Write(append(b, '\n'))
		return err
	}

	call := func(method string, params any) (*rpcResponse, error) {
		id := nextID()
		idKey := fmt.Sprintf("%d", id)
		ch := make(chan *rpcResponse, 1)
		pendMu.Lock()
		pending[idKey] = ch
		pendMu.Unlock()
		defer func() {
			pendMu.Lock()
			delete(pending, idKey)
			pendMu.Unlock()
		}()
		if err := send(rpcRequest{JSONRPC: "2.0", ID: id, Method: method, Params: params}); err != nil {
			return nil, fmt.Errorf("%w (stderr: %s)", err, trimSnippet(stderrBuf.String()))
		}
		select {
		case r := <-ch:
			if r.Error != nil {
				return nil, fmt.Errorf("MCP error %d: %s", r.Error.Code, r.Error.Message)
			}
			return r, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	if _, err := call("initialize", initParams()); err != nil {
		return fmt.Errorf("MCP stdio initialize failed: %w (stderr: %s)", err, trimSnippet(stderrBuf.String()))
	}
	_ = send(rpcRequest{JSONRPC: "2.0", Method: "notifications/initialized"})
	return fn(call)
}

func stdioListTools(ctx context.Context, cfg ServerConfig) ([]ToolInfo, error) {
	var tools []ToolInfo
	err := withStdioSession(ctx, cfg, func(call func(string, any) (*rpcResponse, error)) error {
		resp, err := call("tools/list", map[string]any{})
		if err != nil {
			return err
		}
		var out struct {
			Tools []ToolInfo `json:"tools"`
		}
		if err := json.Unmarshal(resp.Result, &out); err != nil {
			return err
		}
		tools = out.Tools
		return nil
	})
	return tools, err
}

func stdioCallTool(ctx context.Context, cfg ServerConfig, toolName string, args any) (string, bool, error) {
	var text string
	var isErr bool
	err := withStdioSession(ctx, cfg, func(call func(string, any) (*rpcResponse, error)) error {
		resp, err := call("tools/call", map[string]any{"name": toolName, "arguments": args})
		if err != nil {
			return err
		}
		text, isErr, err = formatToolResult(resp.Result)
		return err
	})
	if err != nil {
		return "", true, err
	}
	return text, isErr, nil
}

func trimSnippet(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 240 {
		return s[:240] + "..."
	}
	return s
}
