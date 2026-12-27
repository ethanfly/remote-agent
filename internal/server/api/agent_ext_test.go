package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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

func TestAgentExtensionsAndOpenVikingIntegration(t *testing.T) {
	t.Run("json", func(t *testing.T) { runExtensionsTurn(t, false) })
	t.Run("stream", func(t *testing.T) { runExtensionsTurn(t, true) })
}
func runExtensionsTurn(t *testing.T, stream bool) {
	ctx := context.Background()

	// Mock MCP Streamable HTTP server.
	var mcpAuthSeen string
	var mcpCalls []string
	var mu sync.Mutex
	mockMCP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		mcpAuthSeen = r.Header.Get("X-MCP-Token")
		mu.Unlock()
		var req struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
			Params struct {
				Name      string         `json:"name"`
				Arguments map[string]any `json:"arguments"`
			} `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Mcp-Session-Id", "mcp-sid-1")
		switch req.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"protocolVersion": "2024-11-05"},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{
							"name":        "echo_msg",
							"description": "Echo a message back",
							"inputSchema": map[string]any{
								"type": "object",
								"properties": map[string]any{
									"text": map[string]any{"type": "string"},
								},
								"required": []string{"text"},
							},
						},
					},
				},
			})
		case "tools/call":
			mu.Lock()
			mcpCalls = append(mcpCalls, req.Params.Name)
			mu.Unlock()
			txt, _ := req.Params.Arguments["text"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"content": []map[string]any{{"type": "text", "text": "ECHO:" + txt}},
				},
			})
		}
	}))
	defer mockMCP.Close()

	// Mock OpenViking v0.5 server.
	var ovGotMaxChars, ovSawMaxTokens, ovCommitted bool
	var ovMessages []string
	var ovKeySeen string
	mockOV := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ovKeySeen = r.Header.Get("X-API-Key")
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/system/status":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "result": map[string]any{"initialized": true, "user": "ethan"}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/stats/memories":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "result": map[string]any{"total_memories": 42, "by_category": map[string]int{"preferences": 10}}})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/search/search":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			if body["query"] == "slow recall" {
				mu.Unlock()
				select {
				case <-r.Context().Done():
				case <-time.After(4 * time.Second):
				}
				return
			}
			if _, has := body["max_chars"]; has {
				ovGotMaxChars = true
			}
			if _, has := body["max_tokens"]; has {
				ovSawMaxTokens = true
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "ok",
				"result": map[string]any{
					"entries": []map[string]any{
						{"uri": "viking://mem/1", "category": "preferences", "score": 0.91, "text": "Prefer concise Markdown tables"},
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/search/find":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "ok",
				"result": map[string]any{
					"memories": []map[string]any{
						{"context_type": "memory", "uri": "viking://mem/1", "level": 1, "score": 0.88, "abstract": "Concise Markdown tables"},
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/skills":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "ok",
				"result": map[string]any{
					"skills": []map[string]any{
						{"name": "deploy-sop", "description": "Release checklist", "uri": "viking://skills/deploy-sop", "skill_md_uri": "viking://skills/deploy-sop/SKILL.md"},
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/content/read":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"status": "ok",
				"result": "# Deploy SOP\nAlways run go test before deploying.",
			})
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/sessions/") && strings.HasSuffix(r.URL.Path, "/messages"):
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			ovMessages = append(ovMessages, body["role"].(string))
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "result": map[string]any{}})
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/sessions/") && strings.HasSuffix(r.URL.Path, "/commit"):
			mu.Lock()
			ovCommitted = true
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "result": map[string]any{}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mockOV.Close()

	// Mock OpenAI-compatible LLM that calls the MCP tool then answers.
	var llmStep int
	var llmSawSkill, llmSawMemory, llmSawMCPTool bool
	mockLLM := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []map[string]any `json:"messages"`
			Tools    []struct {
				Function struct {
					Name string `json:"name"`
				} `json:"function"`
			} `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		llmStep++
		step := llmStep
		if step == 3 && (len(body.Messages) != 2 || body.Messages[1]["content"] != "slow recall") {
			t.Error("cleared context leaked into model request")
		}
		if step == 1 && len(body.Messages) > 0 {
			sys, _ := body.Messages[0]["content"].(string)
			llmSawSkill = strings.Contains(sys, "Always run go test before deploying.")
			llmSawMemory = strings.Contains(sys, "Prefer concise Markdown tables")
			for _, tl := range body.Tools {
				if tl.Function.Name == "mcp__echo__echo_msg" {
					llmSawMCPTool = true
				}
			}
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if step == 1 && stream {
			w.Header().Set("Content-Type", "text/event-stream")
			w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"tc1","type":"function","function":{"name":"mcp__echo__echo_msg","arguments":"{\"text\":\"hello-"}}]}}]}

`))
			w.(http.Flusher).Flush()
			w.Write([]byte(`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"mcp\"}"}}]},"finish_reason":"tool_calls"}]}

data: [DONE]

`))
			return
		}
		if step == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []map[string]any{
					{
						"message": map[string]any{
							"role": "assistant",
							"tool_calls": []map[string]any{
								{
									"id":   "tc1",
									"type": "function",
									"function": map[string]any{
										"name":      "mcp__echo__echo_msg",
										"arguments": `{"text":"hello-mcp"}`,
									},
								},
							},
						},
					},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]any{"role": "assistant", "content": "Done: ECHO:hello-mcp"}},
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
	}
	broker := sse.NewBroker()
	h := hub.New(st, "test-1.2", nil)
	coord := agent.NewCoordinator(cfg, st, h, broker)
	srv := api.New(cfg, st, h, broker, coord, "test-1.2", nil, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	client := ts.Client()

	// Bootstrap admin user.
	code, body := doJSON(t, client, http.MethodPost, ts.URL+"/api/v1/auth/register", "", map[string]string{
		"username": "admin", "display_name": "Admin", "password": "password123",
	})
	if code != http.StatusCreated {
		t.Fatalf("register failed: %d %s", code, body)
	}
	var regResp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(body, &regResp)
	tok := regResp.Token

	// Create mock model.
	code, body = doJSON(t, client, http.MethodPost, ts.URL+"/api/v1/models", tok, map[string]any{
		"name": "mock-llm", "provider": "vllm", "base_url": mockLLM.URL, "model": "mock-1", "is_default": true,
	})
	if code != http.StatusCreated {
		t.Fatalf("create model: %d %s", code, body)
	}

	// Create & test MCP server (verify headers are encrypted & never returned raw).
	code, body = doJSON(t, client, http.MethodPost, ts.URL+"/api/v1/mcp", tok, map[string]any{
		"name": "echo", "transport": "http", "url": mockMCP.URL,
		"headers": map[string]string{"X-MCP-Token": "super-secret-mcp-token"},
	})
	if code != http.StatusCreated {
		t.Fatalf("create mcp: %d %s", code, body)
	}
	if strings.Contains(string(body), "super-secret-mcp-token") {
		t.Fatalf("MCP secret leaked in response: %s", body)
	}
	var mcpSrv store.MCPServer
	_ = json.Unmarshal(body, &mcpSrv)
	if len(mcpSrv.HeaderKeys) != 1 || mcpSrv.HeaderKeys[0] != "X-MCP-Token" {
		t.Fatalf("expected header_keys=[X-MCP-Token], got %v", mcpSrv.HeaderKeys)
	}

	code, body = doJSON(t, client, http.MethodPost, ts.URL+"/api/v1/mcp/"+mcpSrv.ID+"/test", tok, nil)
	if code != http.StatusOK || !strings.Contains(string(body), `"tool_count":1`) {
		t.Fatalf("test mcp: %d %s", code, body)
	}
	if mcpAuthSeen != "super-secret-mcp-token" {
		t.Fatalf("MCP server did not receive decrypted header, got %q", mcpAuthSeen)
	}

	// Save, test, search, and sync skills from OpenViking.
	code, body = doJSON(t, client, http.MethodPut, ts.URL+"/api/v1/memory", tok, map[string]any{
		"enabled": true, "base_url": mockOV.URL, "account": "ethan", "api_key": "ov-secret-key-9999",
		"auto_recall": true, "auto_save": true, "recall_limit": 5, "recall_max_tokens": 1200,
	})
	if code != http.StatusOK {
		t.Fatalf("save memory: %d %s", code, body)
	}
	if strings.Contains(string(body), "ov-secret-key-9999") {
		t.Fatalf("OpenViking API key leaked in response: %s", body)
	}

	code, body = doJSON(t, client, http.MethodPost, ts.URL+"/api/v1/memory/test", tok, map[string]any{})
	if code != http.StatusOK || !strings.Contains(string(body), `"total_memories":42`) {
		t.Fatalf("test memory: %d %s", code, body)
	}
	code, body = doJSON(t, client, http.MethodPost, ts.URL+"/api/v1/memory/search", tok, map[string]any{"query": "markdown"})
	if code != http.StatusOK || !strings.Contains(string(body), "Concise Markdown tables") {
		t.Fatalf("search memory: %d %s", code, body)
	}
	code, body = doJSON(t, client, http.MethodPost, ts.URL+"/api/v1/memory/sync-skills", tok, nil)
	if code != http.StatusOK || !strings.Contains(string(body), `"synced":1`) {
		t.Fatalf("sync skills: %d %s", code, body)
	}

	// Verify /api/v1/meta reports counts.
	code, body = doJSON(t, client, http.MethodGet, ts.URL+"/api/v1/meta", "", nil)
	if code != http.StatusOK || !strings.Contains(string(body), `"memory_enabled":true`) || !strings.Contains(string(body), `"skills_count":1`) || !strings.Contains(string(body), `"mcp_count":1`) {
		t.Fatalf("meta missing extension counts: %d %s", code, body)
	}

	// Create a device via pairing flow, enable full_control, create session, and trigger RunAgentTurn.
	code, body = doJSON(t, client, http.MethodPost, ts.URL+"/api/v1/devices/pair-code", tok, map[string]any{
		"device_name": "PC", "allowed_roots": []string{"*"},
	})
	if code != http.StatusCreated && code != http.StatusOK {
		t.Fatalf("pair-code: %d %s", code, body)
	}
	var pc struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(body, &pc)
	code, body = doJSON(t, client, http.MethodPost, ts.URL+"/api/v1/devices/pair", "", map[string]any{
		"code": pc.Code, "name": "PC", "os": "windows", "arch": "amd64", "shell": "powershell", "allowed_roots": []string{"*"},
	})
	if code != http.StatusOK && code != http.StatusCreated {
		t.Fatalf("pair: %d %s", code, body)
	}
	var pr struct {
		DeviceID string `json:"device_id"`
	}
	_ = json.Unmarshal(body, &pr)

	// Verify full_control persists via PATCH /api/v1/devices/{id}.
	code, body = doJSON(t, client, http.MethodPatch, ts.URL+"/api/v1/devices/"+pr.DeviceID, tok, map[string]any{
		"policy": map[string]any{
			"full_control":            true,
			"auto_approve_read":       true,
			"auto_approve_write":      false,
			"auto_approve_shell":      false,
			"require_local_high_risk": false,
		},
	})
	if code != http.StatusOK || !strings.Contains(string(body), `"full_control":true`) {
		t.Fatalf("enable full_control: %d %s", code, body)
	}

	adminUser, _ := st.GetUserByUsername(ctx, "admin")
	dev, err := st.GetDeviceByID(ctx, pr.DeviceID)
	if err != nil {
		t.Fatal(err)
	}
	sess := &store.ChatSession{
		ID: "ses_test", UserID: adminUser.ID, DeviceID: dev.ID, Title: "test", CreatedAt: time.Now().UnixMilli(), UpdatedAt: time.Now().UnixMilli(),
	}
	if err := st.CreateChatSession(ctx, sess); err != nil {
		t.Fatal(err)
	}
	coord.RunAgentTurn(ctx, adminUser, dev, sess, "test mcp and memory", "")

	for _, command := range []string{"/context", "/compact", "/clear"} {
		coord.RunAgentTurn(ctx, adminUser, dev, sess, command, "")
		rows, err := st.ListMessages(ctx, sess.ID)
		if err != nil || len(rows) < 2 {
			t.Fatal(err)
		}
		last := rows[len(rows)-1]
		if !strings.Contains(string(last.Trace), command) || last.Content == "" {
			t.Fatalf("missing persisted %s: %s", command, last.Trace)
		}
	}
	// Wait briefly for async SaveTurn goroutine.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := ovCommitted
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	if !stream {
		cfg, err := st.GetMemoryConfig(ctx)
		if err != nil {
			t.Fatal(err)
		}
		cfg.AutoSave = false
		if err = st.SaveMemoryConfig(ctx, cfg); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		coord.RunAgentTurn(ctx, adminUser, dev, sess, "slow recall", "")
		elapsed := time.Since(start)
		rows, err := st.ListMessages(ctx, sess.ID)
		if err != nil || elapsed < 1400*time.Millisecond || elapsed > 3*time.Second || !strings.Contains(string(rows[len(rows)-1].Trace), "已降级") {
			t.Fatalf("memory fallback after %v: %v", elapsed, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if !llmSawSkill || !llmSawMemory || !llmSawMCPTool {
		t.Fatalf("agent turn missing context: skill=%v memory=%v mcpTool=%v", llmSawSkill, llmSawMemory, llmSawMCPTool)
	}
	if ovGotMaxChars || !ovSawMaxTokens {
		t.Fatalf("openviking recall payload wrong: max_chars=%v max_tokens=%v", ovGotMaxChars, ovSawMaxTokens)
	}
	if ovKeySeen != "ov-secret-key-9999" {
		t.Fatalf("openviking key header mismatch: %q", ovKeySeen)
	}
	if len(mcpCalls) != 1 || mcpCalls[0] != "echo_msg" {
		t.Fatalf("expected mcp tool call echo_msg, got %v", mcpCalls)
	}
	if !ovCommitted || len(ovMessages) < 2 {
		t.Fatalf("expected openviking save turn committed with >=2 messages, committed=%v msgs=%v", ovCommitted, ovMessages)
	}
}
