package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/ethanfly/remote-agent/internal/server/auth"
	"github.com/ethanfly/remote-agent/internal/server/memory"
	"github.com/ethanfly/remote-agent/internal/store"
)

type freeHandBridgeEvent struct {
	Type             string          `json:"type"`
	Kind             string          `json:"kind"`
	Text             string          `json:"text"`
	Status           string          `json:"status"`
	OK               bool            `json:"ok"`
	Reply            string          `json:"reply"`
	Meta             json.RawMessage `json:"meta"`
	IDs              []string        `json:"ids"`
	UnconsumedSteers []string        `json:"unconsumed_steers"`
	Reason           string          `json:"reason"`
	Error            string          `json:"error"`
	Message          string          `json:"message"`
	Turn             int             `json:"turn"`
	Attempt          int             `json:"attempt"`
	WaitS            float64         `json:"wait_s"`
	TokensBefore     int             `json:"tokens_before"`
	TokensAfter      int             `json:"tokens_after"`
}

type freeHandStats struct {
	OK                  bool   `json:"ok"`
	Exists              bool   `json:"exists"`
	Items               int    `json:"items"`
	EstimatedTokens     int    `json:"estimated_tokens"`
	LastContextTokens   int    `json:"last_context_tokens"`
	Turn                int    `json:"turn"`
	ContextWindow       int    `json:"context_window"`
	AutoCompact         bool   `json:"auto_compact"`
	CompactionThreshold int    `json:"compaction_threshold"`
	Error               string `json:"error"`
}

type freeHandCompactResult struct {
	OK           bool   `json:"ok"`
	Compacted    bool   `json:"compacted"`
	TokensBefore int    `json:"tokens_before"`
	TokensAfter  int    `json:"tokens_after"`
	OldItems     int    `json:"old_items"`
	NewItems     int    `json:"new_items"`
	Reason       string `json:"reason"`
	Error        string `json:"error"`
}

type freeHandMetaStats struct {
	ModelCalls        int      `json:"model_calls"`
	BashCalls         int      `json:"bash_calls"`
	InputTokens       int      `json:"input_tokens"`
	OutputTokens      int      `json:"output_tokens"`
	CachedTokens      int      `json:"cached_tokens"`
	LastContextTokens int      `json:"last_context_tokens"`
	CostUSD           *float64 `json:"cost_usd"`
	Version           string   `json:"version"`
}

// SessionAgentEngine resolves the effective engine for a session.
func (c *Coordinator) SessionAgentEngine(session *store.ChatSession) string {
	if !c.cfg.FreeHandEnabled {
		return EngineClassic
	}
	if session != nil {
		switch strings.ToLower(strings.TrimSpace(session.AgentEngine)) {
		case EngineClassic, "go", "builtin", "legacy":
			return EngineClassic
		case EngineFreeHand:
			return EngineFreeHand
		}
		// Project workbench sessions rely on project-scoped fs/search tools that classic provides.
		if session.Project != nil {
			return EngineClassic
		}
	}
	return c.DefaultAgentEngine()
}

// SessionBashTarget resolves where FreeHand bash runs for a session ("device" or "sandbox").
func (c *Coordinator) SessionBashTarget(session *store.ChatSession) string {
	if session != nil {
		return NormalizeBashTarget(session.BashTarget)
	}
	return TargetDevice
}

func (c *Coordinator) callbackBaseURL() string {
	host, port, err := net.SplitHostPort(strings.TrimSpace(c.cfg.ListenAddr))
	if err != nil {
		return "http://127.0.0.1:8080"
	}
	switch host {
	case "", "0.0.0.0", "::", "[::]":
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

// PrewarmFreeHand starts (or connects to) the FreeHand Python bridge in the background.
func (c *Coordinator) PrewarmFreeHand(ctx context.Context) {
	if !c.cfg.FreeHandEnabled {
		return
	}
	go func() {
		m, err := c.freeHand()
		if err != nil {
			slog.Warn("freehand init failed", "err", err)
			return
		}
		wctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		if err := m.ensureBridge(wctx); err != nil {
			slog.Warn("freehand bridge prewarm failed (will retry on first turn)", "err", err)
		}
	}()
}

// StopFreeHand shuts down a locally spawned Python bridge (Docker containers are left managed by Docker).
func (c *Coordinator) StopFreeHand() {
	m := c.peekFreeHand()
	if m == nil {
		return
	}
	m.ensureMu.Lock()
	defer m.ensureMu.Unlock()
	if m.localCmd != nil && m.localCmd.Process != nil {
		_ = m.localCmd.Process.Kill()
		m.localCmd = nil
	}
}

// ResetFreeHandContext archives the FreeHand transcript for a session (used by /clear).
func (c *Coordinator) ResetFreeHandContext(ctx context.Context, sessionID string) error {
	m, err := c.freeHand()
	if err != nil {
		return err
	}
	if err := m.ensureBridge(ctx); err != nil {
		return err
	}
	body, _ := json.Marshal(map[string]any{"session_id": sessionID})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.url()+"/reset", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-FreeHand-Bridge-Key", m.bridgeKey)
	resp, err := m.ctrlClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("reset failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	return nil
}

// FetchFreeHandStats reads current transcript token/item statistics from the bridge without calling the model.
func (c *Coordinator) FetchFreeHandStats(ctx context.Context, sessionID string) (*freeHandStats, error) {
	m, err := c.freeHand()
	if err != nil {
		return nil, err
	}
	if err := m.ensureBridge(ctx); err != nil {
		return nil, err
	}
	body, _ := json.Marshal(map[string]any{"session_id": sessionID})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.url()+"/stats", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-FreeHand-Bridge-Key", m.bridgeKey)
	resp, err := m.ctrlClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16384))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("stats failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var st freeHandStats
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

// CompactFreeHandContext triggers an explicit forced compaction on the session's FreeHand transcript.
func (c *Coordinator) CompactFreeHandContext(ctx context.Context, sessionID string, llm *ResolvedLLM) (*freeHandCompactResult, error) {
	m, err := c.freeHand()
	if err != nil {
		return nil, err
	}
	if err := m.ensureBridge(ctx); err != nil {
		return nil, err
	}
	temperature := llm.Temperature
	if completionTokens(llm.Model) && llm.ReasoningEffort != "none" {
		temperature = 0
	}
	payload := map[string]any{
		"session_id": sessionID,
		"model": map[string]any{
			"model":             llm.Model,
			"base_url":          llm.BaseURL,
			"api_key":           llm.APIKey,
			"temperature":       temperature,
			"reasoning_options": ModelReasoning(llm.BaseURL, llm.Model, llm.ReasoningEffort),
			"max_tokens":        llm.MaxTokens,
			"context_window":    configuredWindow(llm.Model),
		},
		"stream_idle_timeout_ms": int(timeoutOr(c.cfg.LLMIdleTimeout, 180).Milliseconds()) + 60000,
	}
	body, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.url()+"/compact", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-FreeHand-Bridge-Key", m.bridgeKey)
	client := &http.Client{Timeout: 3 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16384))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("compact failed (%d): %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var out freeHandCompactResult
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// RunFreeHandTurnWithAttachments executes one user turn with Microsoft's FreeHand loop.
// It mirrors RunAgentTurnWithAttachments's message persistence, SSE event and title behavior
// so FreeHand and classic can be switched back and forth inside the same chat session.
func (c *Coordinator) RunFreeHandTurnWithAttachments(ctx context.Context, user *store.User, device *store.Device, session *store.ChatSession, userPrompt, modelID string, attachments []store.Attachment, routes ...Route) (success bool) {
	started := time.Now()
	route := Route{}
	if len(routes) > 0 {
		route = routes[0]
	}
	publishDone := func(payload any) {
		cont := ctx.Err() == nil && c.hasAnyPendingItems(session.ID)
		payload = withContinuedPayload(payload, cont)
		if route.onDoneCont != nil {
			route.onDoneCont(cont)
		}
		c.broker.PublishSession(session.ID, "agent_done", payload)
	}
	publishErrMsg := func(text string) {
		trace, _ := json.Marshal(&ModelTrace{Owner: user.ID, Context: "FreeHand 引擎"})
		msg := &store.Message{ID: auth.NewID("msg"), SessionID: session.ID, Role: "assistant", Content: text, Trace: trace, CreatedAt: time.Now().UnixMilli()}
		_ = c.store.AppendMessage(context.WithoutCancel(ctx), msg)
		c.broker.PublishSession(session.ID, "message", msg)
	}
	defer func() {
		if r := recover(); r != nil {
			slog.Error("freehand turn panic", "session_id", session.ID, "panic", r)
			publishErrMsg(fmt.Sprintf("本轮执行发生意外错误：%v", r))
			publishDone(map[string]any{"ok": false, "error": fmt.Sprint(r)})
		}
	}()

	var currentID string
	if !route.Resume {
		uMsg := &store.Message{
			ID:          auth.NewID("msg"),
			SessionID:   session.ID,
			Role:        "user",
			Content:     userPrompt,
			Attachments: attachments,
			CreatedAt:   time.Now().UnixMilli(),
		}
		currentID = uMsg.ID
		if err := c.store.AppendMessage(context.WithoutCancel(ctx), uMsg); err != nil {
			publishDone(map[string]any{"ok": false, "error": "无法保存用户消息"})
			return false
		}
		c.broker.PublishSession(session.ID, "message", uMsg)

		if strings.HasPrefix(session.Title, "会话 ·") || session.Title == "新对话" || strings.TrimSpace(session.Title) == "" {
			candidate := strings.TrimSpace(strings.Join(strings.Fields(userPrompt), " "))
			if candidate != "" {
				runes := []rune(candidate)
				if len(runes) > 26 {
					candidate = string(runes[:26]) + "…"
				}
				if err := c.store.UpdateChatSessionTitle(ctx, session.ID, candidate); err == nil {
					session.Title = candidate
					c.broker.PublishSession(session.ID, "session_updated", session)
				}
			}
		}

		if strings.TrimSpace(userPrompt) == "" {
			hasImg := false
			for _, a := range attachments {
				if a.Kind == "image" {
					hasImg = true
					break
				}
			}
			if hasImg {
				userPrompt = "请查看我上传的图片，并结合图片内容帮助我分析或处理任务。"
			} else {
				userPrompt = "请查看并分析我上传的文件。"
			}
		}
	}

	command := !route.Resume && len(attachments) == 0 && isCommand(userPrompt)
	target := c.SessionBashTarget(session)
	targetLabel := "远程设备"
	if target == TargetSandbox {
		targetLabel = "服务端沙箱"
	}
	settings, _, settingsErr := c.ExecutionSettings(ctx)
	if settingsErr != nil {
		if ctx.Err() != nil {
			publishDone(map[string]bool{"ok": false, "cancelled": true})
		} else {
			publishErrMsg("无法读取 Agent 执行设置，请稍后重试。")
			publishDone(map[string]bool{"ok": false})
		}
		return false
	}

	if command {
		switch userPrompt {
		case "/clear":
			err := c.ResetFreeHandContext(ctx, session.ID)
			reply := "会话上下文已清空，原件保留。"
			if err != nil {
				publishErrMsg("未能清空上下文：" + err.Error())
				publishDone(map[string]bool{"ok": false})
				return false
			}
			marker := contextMarker{Command: "/clear"}
			trace, _ := json.Marshal(marker)
			m := &store.Message{ID: auth.NewID("msg"), SessionID: session.ID, Role: "assistant", Content: reply, Trace: trace, CreatedAt: time.Now().UnixMilli()}
			e := c.store.AppendMessage(ctx, m)
			if e == nil {
				c.broker.PublishSession(session.ID, "message", m)
			}
			publishDone(map[string]any{"ok": e == nil})
			return e == nil
		case "/context":
			limit := "不限"
			if settings.FreeHandMaxTurns > 0 {
				limit = fmt.Sprintf("%d 轮", settings.FreeHandMaxTurns)
			}
			compact := "已关闭"
			if settings.AutoCompact {
				compact = "已开启"
			}
			var lines []string
			lines = append(lines, fmt.Sprintf("**FreeHand · %s**\n", targetLabel))
			lines = append(lines, fmt.Sprintf("- 每条消息轮次上限：%s", limit))
			lines = append(lines, fmt.Sprintf("- 自动压缩上下文：%s", compact))
			if llm, lErr := c.ResolveModel(ctx, modelID); lErr == nil && llm != nil {
				w := configuredWindow(llm.Model)
				if w > 0 {
					lines = append(lines, fmt.Sprintf("- 配置模型窗口：%d tokens（%s）", w, llm.Model))
				} else {
					lines = append(lines, fmt.Sprintf("- 配置模型窗口：未显式配置（默认按 32768 估算压缩阈值，可在环境变量 `AGENT_CONTEXT_WINDOWS` 中指定）"))
				}
			}
			func() {
				stCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				defer cancel()
				if st, sErr := c.FetchFreeHandStats(stCtx, session.ID); sErr == nil && st != nil && st.OK {
					if st.Exists {
						lines = append(lines, fmt.Sprintf("- 当前上下文：约 %d tokens（%d 条消息项）", st.EstimatedTokens, st.Items))
						if st.LastContextTokens > 0 {
							lines = append(lines, fmt.Sprintf("- 上次请求实际输入：%d tokens", st.LastContextTokens))
						}
						if st.CompactionThreshold > 0 {
							lines = append(lines, fmt.Sprintf("- 自动压缩触发阈值：%d tokens", st.CompactionThreshold))
						}
					} else {
						lines = append(lines, "- 当前上下文：尚未建立 FreeHand 会话记录")
					}
				}
			}()
			lines = append(lines, "\n发送 `/compact` 可立即压缩历史上下文，发送 `/clear` 可归档并清空上下文。")
			trace, _ := json.Marshal(contextMarker{Command: "/context"})
			m := &store.Message{
				ID: auth.NewID("msg"), SessionID: session.ID, Role: "assistant",
				Content:   strings.Join(lines, "\n"),
				Trace:     trace,
				CreatedAt: time.Now().UnixMilli(),
			}
			e := c.store.AppendMessage(ctx, m)
			if e == nil {
				c.broker.PublishSession(session.ID, "message", m)
			}
			publishDone(map[string]any{"ok": e == nil})
			return e == nil
		case "/compact":
			llm := route.Primary
			var lErr error
			if llm == nil {
				llm, lErr = c.ResolveModel(ctx, modelID)
			}
			var content string
			if lErr != nil || llm == nil {
				content = "无法执行压缩：未找到可用模型配置。"
			} else {
				c.broker.PublishSession(session.ID, "agent_status", map[string]any{
					"phase":  "compaction_start",
					"detail": "正在压缩上下文…",
				})
				res, cErr := c.CompactFreeHandContext(ctx, session.ID, llm)
				if cErr != nil {
					content = "上下文压缩失败：" + cErr.Error()
				} else if !res.OK {
					content = "上下文压缩失败：" + res.Error
				} else if res.Compacted {
					content = fmt.Sprintf("**上下文已压缩**\n\n- Token 估算：%d → %d\n- 消息项：%d → %d\n\n原始记录已归档在服务端会话日志目录。", res.TokensBefore, res.TokensAfter, res.OldItems, res.NewItems)
				} else if res.Reason == "no_history" {
					content = "当前还没有可压缩的 FreeHand 会话历史。"
				} else if res.Error != "" {
					content = "上下文压缩未完成：" + res.Error
				} else {
					content = fmt.Sprintf("当前上下文较短（约 %d tokens，%d 条消息项），暂无需压缩。", res.TokensBefore, res.OldItems)
				}
			}
			trace, _ := json.Marshal(contextMarker{Command: "/compact"})
			m := &store.Message{
				ID: auth.NewID("msg"), SessionID: session.ID, Role: "assistant",
				Content:   content,
				Trace:     trace,
				CreatedAt: time.Now().UnixMilli(),
			}
			e := c.store.AppendMessage(ctx, m)
			if e == nil {
				c.broker.PublishSession(session.ID, "message", m)
			}
			publishDone(map[string]any{"ok": e == nil})
			return e == nil
		}
	}

	llm := route.Primary
	var err error
	if llm == nil {
		llm, err = c.ResolveModel(ctx, modelID)
		route.Primary = llm
	}
	if ctx.Err() != nil {
		publishDone(map[string]bool{"ok": false, "cancelled": true})
		return false
	}
	if err != nil || llm == nil {
		text := "尚未配置大模型。请前往「模型」页面添加你的 vLLM 或 OpenAI 兼容模型地址（支持无 Key 的本地 vLLM），也可以在输入框上方切换到「直连工具」直接执行命令。"
		if err != nil {
			text = "加载所选模型失败：" + err.Error()
		}
		publishErrMsg(text)
		publishDone(map[string]any{"ok": false})
		return false
	}

	m, err := c.freeHand()
	if err != nil {
		publishErrMsg("FreeHand 引擎未就绪：" + err.Error())
		publishDone(map[string]any{"ok": false, "error": err.Error()})
		return false
	}

	// Bring up the Python bridge (Docker container by default, or configured local Python).
	ensureCtx, ensureCancel := context.WithTimeout(ctx, 5*time.Minute)
	ensureErr := m.ensureBridge(ensureCtx)
	ensureCancel()
	if ensureErr != nil {
		if ctx.Err() != nil {
			publishDone(map[string]bool{"ok": false, "cancelled": true})
			return false
		}
		publishErrMsg(fmt.Sprintf("**FreeHand 引擎启动失败**：%s\n\n> 可在输入框工具栏切换到「经典多工具」引擎继续使用。", ensureErr.Error()))
		publishDone(map[string]any{"ok": false, "error": ensureErr.Error()})
		return false
	}

	history, _ := c.store.ListMessages(ctx, session.ID)
	scope := fingerprint([]string{user.ID, device.ID})
	memCfg, _ := c.store.GetMemoryConfig(ctx)
	memClient := c.buildMemoryClient(memCfg)
	if session.Project != nil || ctx.Value(wechatApproval{}) != nil {
		memClient = nil
	}

	// Recall OpenViking memories concurrently with bridge preparation.
	memoryText := ""
	var recall sync.WaitGroup
	if memClient != nil && memCfg != nil && memCfg.AutoRecall && !route.Resume {
		key := scope + fingerprint(*memCfg)
		if c.recallAllowed(key, time.Now()) {
			recall.Add(1)
			go func() {
				defer recall.Done()
				rCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
				defer cancel()
				entries, e := memClient.RecallContext(rCtx, userPrompt, memCfg.RecallLimit, memCfg.RecallMaxTokens)
				if ctx.Err() != nil {
					return
				}
				c.recordRecall(key, e != nil, time.Now())
				if e == nil && len(entries) > 0 {
					memoryText = "\n\nRelevant memories from previous conversations (for reference):\n" + memory.FormatContextMarkdown(entries)
					c.broker.PublishSession(session.ID, "memory_recalled", map[string]any{"count": len(entries), "entries": entries})
				}
			}()
		}
	}

	c.broker.PublishSession(session.ID, "agent_start", map[string]any{
		"model_id":    llm.ProfileID,
		"model_name":  llm.Name,
		"model":       llm.Model,
		"provider":    llm.Provider,
		"engine":      EngineFreeHand,
		"bash_target": target,
	})

	policy := device.Policy.Normalize()
	deviceCwd := ""
	if session.Project != nil && session.Project.Root != "" {
		deviceCwd = session.Project.Root
	} else {
		for _, r := range device.AllowedRoots {
			if strings.TrimSpace(r) != "" && r != "*" {
				deviceCwd = r
				break
			}
		}
	}

	shellName := strings.TrimSpace(device.Shell)
	if shellName == "" {
		if device.OS == "windows" {
			shellName = "powershell"
		} else {
			shellName = "bash"
		}
	}
	shellDesc := shellName + " (" + device.OS + ")"

	var envNote strings.Builder
	if target == TargetSandbox {
		envNote.WriteString("The sandbox has bash, coreutils and python3 preinstalled. Files on the user's remote device are not visible inside the sandbox. Save all user-requested deliverables (images, archives, documents, reports) inside the current working directory /fhdata/workspace/" + session.ID + "/ (never only in /tmp or container-internal paths), then link them in your final answer with their exact container absolute path using Markdown: ![name](/fhdata/workspace/...) for images and [下载 name](/fhdata/workspace/...) for files. Do not use file:// URLs.")
		if os.Getenv("FREEHAND_SANDBOX_NETWORK") != "bridge" {
			envNote.WriteString(" This sandbox has no external network access.")
		}
	} else if device.OS == "windows" {
		envNote.WriteString("Important shell syntax rules for this device: commands run on Windows via PowerShell/pwsh. Write PowerShell syntax (e.g. Get-ChildItem, Select-String, Get-Content, Test-Path), NOT bash syntax. Avoid bash-only operators and quoting. On PowerShell 5 `curl` is an alias — always call `curl.exe` for HTTP requests.")
	} else {
		envNote.WriteString("The remote target device is a Unix-like system; run POSIX sh/bash compatible commands.")
	}
	if target != TargetSandbox {
		envNote.WriteString(" When you generate files or images on the remote device that the user should preview or download, always give their absolute device paths in Markdown links in your final answer: ![name](abs_path) for images and [下载 name](abs_path) for files (use <...> around paths containing spaces). Never use file:// URLs.")
	}
	if policy.FullControl && target == TargetDevice {
		envNote.WriteString(" This device is in full-control mode (commands run directly without per-command prompts).")
	}
	if sp := strings.TrimSpace(llm.SystemPrompt); sp != "" {
		envNote.WriteString("\n\nAdditional instructions:\n" + sp)
	}
	if p := session.Project; p != nil {
		if target == TargetDevice {
			projectConfig, _ := json.Marshal(p)
			envNote.WriteString("\n当前项目配置（执行前核实分支；Env 只引用变量名，禁止输出变量值）：" + string(projectConfig))
		}
	} else if skillsBlock := c.buildSkillsPrompt(ctx, scope, new(string)); skillsBlock != "" {
		sb := skillsBlock
		if len(sb) > 24000 {
			sb = truncateUTF8Bytes(sb, 24000)
		}
		envNote.WriteString("\n\n" + sb)
	}

	text := userPrompt
	if route.Resume {
		text = "请根据当前对话上下文继续完成上次未完成的任务。"
	}
	attachNote, images := c.buildFreeHandAttachmentDelivery(ctx, m, user, device, session, target, attachments, 12)
	if attachNote != "" {
		text += attachNote
		envNote.WriteString("\nUser-uploaded attachments for this turn are already synced to the active bash execution environment (unless explicitly marked failed); their exact absolute paths are listed in the user message. Read and process them directly at those paths instead of searching other directories.")
	}

	// Seed history from stored messages on first FreeHand turn (when transcript.json doesn't exist yet).
	seedHistory := make([]map[string]string, 0, 40)
	resetHistory := false
	// A switch back from classic must also reflect classic /clear and /compact.
	for i := len(history) - 1; i >= 0; i-- {
		h := history[i]
		if h.Role != "assistant" {
			continue
		}
		var marker contextMarker
		_ = json.Unmarshal(h.Trace, &marker)
		if marker.Command == "/context" {
			continue
		}
		var trace ModelTrace
		_ = json.Unmarshal(h.Trace, &trace)
		resetHistory = !strings.HasPrefix(trace.Context, "FreeHand")
		break
	}
	{
		active := activeHistory(history)
		seedBytes := 0
		for i := len(active) - 1; i >= 0 && len(seedHistory) < 40; i-- {
			m := active[i]
			if m.ID == currentID || (m.Role != "user" && m.Role != "assistant") {
				continue
			}
			body := strings.TrimSpace(m.Content)
			if body == "" || isCommand(body) {
				continue
			}
			if len(body) > 12000 {
				body = excerpt(body, 12000)
			}
			if seedBytes+len(body) > 80000 {
				break
			}
			seedBytes += len(body)
			seedHistory = append(seedHistory, map[string]string{"role": m.Role, "content": body})
		}
		for i, j := 0, len(seedHistory)-1; i < j; i, j = i+1, j-1 {
			seedHistory[i], seedHistory[j] = seedHistory[j], seedHistory[i]
		}
	}

	callbackBase := c.callbackBaseURL()

	turnCtx, turn, err := m.registerTurn(ctx, user, device, session, target, deviceCwd)
	if err != nil {
		publishErrMsg(err.Error())
		publishDone(map[string]any{"ok": false, "error": err.Error()})
		return false
	}
	var donePayload any
	defer func() {
		m.unregisterTurn(session.ID, turn)
		if donePayload != nil {
			publishDone(donePayload)
		} else if ctx.Err() != nil {
			publishDone(map[string]bool{"ok": false, "cancelled": true})
		}
	}()

	contextURL := ""
	if target == TargetDevice {
		pub := strings.TrimRight(strings.TrimSpace(c.cfg.PublicURL), "/")
		if pub == "" {
			pub = callbackBase
		}
		contextURL = pub + "/api/v1/internal/freehand/context/" + turn.contextToken
	}

	recall.Wait()
	if memoryText != "" {
		envNote.WriteString(memoryText)
	}

	payload := map[string]any{
		"session_id":             session.ID,
		"run_id":                 turn.runID,
		"text":                   text,
		"exec_target":            target,
		"device_os":              strings.ToLower(device.OS),
		"device_cwd":             deviceCwd,
		"shell_desc":             shellDesc,
		"callback_base":          callbackBase,
		"context_url":            contextURL,
		"env_note":               envNote.String(),
		"max_turns":              settings.FreeHandMaxTurns,
		"auto_compact":           settings.AutoCompact,
		"repeat_guard":           settings.RepeatGuard,
		"repeat_limit":           repeatLimit,
		"default_timeout_s":      120,
		"images":                 images,
		"seed_history":           seedHistory,
		"reset":                  resetHistory,
		"stream_idle_timeout_ms": int(timeoutOr(c.cfg.LLMIdleTimeout, 180).Milliseconds()) + 60000,
		"openviking_tools":       memClient != nil && c.openVikingToolsAllowedForTurn(ctx, session, route, false),
		"server_tools":           c.serverControlToolsAllowedForTurn(ctx, session, route, false),
	}

	finishedCh := make(chan struct{})
	defer close(finishedCh)
	go func() {
		select {
		case <-turnCtx.Done():
			m.cancelTurnOnBridge(session.ID, turn.runID)
		case <-finishedCh:
		}
	}()

	attemptModels := []*ResolvedLLM{llm}
	if route.Backup != nil && route.Backup.Model != "" {
		attemptModels = append(attemptModels, route.Backup)
	}

	for attemptIdx := 0; attemptIdx < len(attemptModels); attemptIdx++ {
		curLLM := attemptModels[attemptIdx]
		if attemptIdx > 0 {
			payload["reset"] = false
			payload["retry"] = true
		}
		temperature := curLLM.Temperature
		if completionTokens(curLLM.Model) && curLLM.ReasoningEffort != "none" {
			temperature = 0
		}
		payload["model"] = map[string]any{
			"model":             curLLM.Model,
			"base_url":          curLLM.BaseURL,
			"api_key":           curLLM.APIKey,
			"temperature":       temperature,
			"reasoning_options": ModelReasoning(curLLM.BaseURL, curLLM.Model, curLLM.ReasoningEffort),
			"max_tokens":        curLLM.MaxTokens,
			"context_window":    configuredWindow(curLLM.Model),
		}
		bodyBytes, _ := json.Marshal(payload)
		if attemptIdx > 0 {
			c.broker.PublishSession(session.ID, "agent_start", map[string]any{
				"model_id": curLLM.ProfileID, "model_name": curLLM.Name, "model": curLLM.Model,
				"provider": curLLM.Provider, "engine": EngineFreeHand, "bash_target": target, "backup": true,
			})
		}
		ok, retriable, replyText := c.runFreeHandBridgeStream(ctx, turnCtx, m, session, user, curLLM, bodyBytes, targetLabel, started, attemptIdx+1 < len(attemptModels), func(payload any) { donePayload = payload })
		if route.Answer != nil {
			*route.Answer = replyText
		}
		if ok {
			if !route.Resume && memClient != nil && memCfg != nil && memCfg.AutoSave && strings.TrimSpace(replyText) != "" {
				go func(sid, uText, aText string) {
					sCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
					defer cancel()
					if sErr := memClient.SaveTurn(sCtx, sid, uText, aText); sErr != nil {
						slog.Warn("openviking save turn failed", "session_id", sid, "err", sErr)
					}
				}(session.ID, userPrompt, replyText)
			}
			return true
		}
		if ctx.Err() != nil || !retriable || attemptIdx+1 >= len(attemptModels) {
			return false
		}
	}
	return false
}

// runFreeHandBridgeStream consumes one /turn NDJSON stream and persists assistant segments.
// Returns (success, retriableWithBackup, finalReplyText).
func (c *Coordinator) runFreeHandBridgeStream(parentCtx, turnCtx context.Context, m *freeHandManager, session *store.ChatSession, user *store.User, llm *ResolvedLLM, bodyBytes []byte, targetLabel string, started time.Time, hasBackup bool, publishDone func(any)) (bool, bool, string) {
	publishErrMsg := func(text string) {
		trace, _ := json.Marshal(&ModelTrace{Owner: user.ID, Context: "FreeHand · " + targetLabel, TotalMS: time.Since(started).Milliseconds(), Attempts: []*modelAttempt{}})
		msg := &store.Message{ID: auth.NewID("msg"), SessionID: session.ID, Role: "assistant", Content: text, Trace: trace, CreatedAt: time.Now().UnixMilli()}
		_ = c.store.AppendMessage(context.WithoutCancel(parentCtx), msg)
		c.broker.PublishSession(session.ID, "message", msg)
	}

	req, err := http.NewRequestWithContext(turnCtx, http.MethodPost, m.url()+"/turn", bytes.NewReader(bodyBytes))
	if err != nil {
		publishErrMsg("构建 FreeHand 请求失败：" + err.Error())
		publishDone(map[string]any{"ok": false, "error": err.Error()})
		return false, false, ""
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-FreeHand-Bridge-Key", m.bridgeKey)
	req.Header.Set("Accept", "application/x-ndjson")

	resp, err := m.bridgeClient.Do(req)
	if err != nil {
		if parentCtx.Err() != nil {
			publishDone(map[string]any{"ok": false, "cancelled": true})
			return false, false, ""
		}
		publishErrMsg("FreeHand 桥接连接失败：" + err.Error())
		publishDone(map[string]any{"ok": false, "error": err.Error()})
		return false, false, ""
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		msg := strings.TrimSpace(string(raw))
		var errObj struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &errObj) == nil && errObj.Error != "" {
			msg = errObj.Error
		}
		if parentCtx.Err() != nil {
			publishDone(map[string]any{"ok": false, "cancelled": true})
			return false, false, ""
		}
		publishErrMsg(fmt.Sprintf("FreeHand 桥接返回错误 (HTTP %d)：%s", resp.StatusCode, msg))
		publishDone(map[string]any{"ok": false, "error": msg})
		return false, false, ""
	}

	// Bridge has registered _ACTIVE[sid] before sending 200 headers: deliver any
	// steering messages queued while the turn was still preparing the bridge.
	if at := m.activeTurn(session.ID); at != nil && parentCtx.Err() == nil {
		c.flushPendingFreeHandSteers(session.ID, at.runID)
	}

	var (
		curID       string
		curCreated  int64
		curBuf      strings.Builder
		lastSaved   string
		savedAny    bool
		lastCreated = time.Now().UnixMilli() - 1
		gotDone     bool
		stats       freeHandMetaStats
	)

	traceFor := func(totalMS int64, extra string) json.RawMessage {
		ctxLine := fmt.Sprintf("FreeHand 引擎 · %s · %s", targetLabel, llm.Model)
		if extra != "" {
			ctxLine = extra
		}
		trace, _ := json.Marshal(&ModelTrace{
			Owner:    user.ID,
			Context:  ctxLine,
			TotalMS:  totalMS,
			Attempts: []*modelAttempt{},
		})
		return trace
	}

	saveSegment := func(text string, suffix string, traceCtx string) {
		text = strings.TrimRight(text, "\n")
		if strings.TrimSpace(text) == "" && suffix == "" {
			return
		}
		content := text
		if suffix != "" {
			if content != "" {
				content += "\n\n"
			}
			content += suffix
		}
		if curID == "" {
			curID = auth.NewID("msg")
			curCreated = max(time.Now().UnixMilli(), lastCreated+1)
		}
		lastCreated = max(curCreated, lastCreated)
		aMsg := &store.Message{
			ID:        curID,
			SessionID: session.ID,
			Role:      "assistant",
			Content:   content,
			Trace:     traceFor(time.Since(started).Milliseconds(), traceCtx),
			CreatedAt: curCreated,
		}
		_ = c.store.AppendMessage(context.WithoutCancel(parentCtx), aMsg)
		c.broker.PublishSession(session.ID, "message", aMsg)
		lastSaved = text
		savedAny = true
		curID = ""
		curCreated = 0
		curBuf.Reset()
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
	var finalReply string
	var doneStatus string
	var doneOK bool

	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var ev freeHandBridgeEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			continue
		}
		switch ev.Type {
		case "delta":
			if curID == "" {
				curID = auth.NewID("msg")
				curCreated = max(time.Now().UnixMilli(), lastCreated+1)
				lastCreated = curCreated
			}
			curBuf.WriteString(ev.Text)
			c.broker.PublishSession(session.ID, "assistant_delta", &store.Message{
				ID: curID, SessionID: session.ID, Role: "assistant", Content: ev.Text, CreatedAt: curCreated,
			})
		case "segment_end":
			txt := ev.Text
			if strings.TrimSpace(curBuf.String()) != "" && strings.TrimSpace(txt) == "" {
				txt = curBuf.String()
			}
			saveSegment(txt, "", "")
		case "steer_consumed":
			// Emitted by BridgeAgent.take_pending before the next model request.
			// Persist the exact user messages that entered the model context now,
			// in order, ahead of the model's upcoming reply segment.
			if strings.TrimSpace(curBuf.String()) != "" {
				saveSegment(curBuf.String(), "", "")
			}
			consumed := c.consumeFreeHandSteers(session.ID, ev.IDs)
			for _, item := range consumed {
				uMsg := &store.Message{
					ID:          auth.NewID("msg"),
					SessionID:   session.ID,
					Role:        "user",
					Content:     item.Content,
					Attachments: item.Attachments,
				}
				if err := c.store.AppendMessage(context.WithoutCancel(parentCtx), uMsg); err != nil {
					continue
				}
				c.broker.PublishSession(session.ID, "message", uMsg)
				lastCreated = max(lastCreated, uMsg.CreatedAt)
			}
		case "progress":
			detail := formatFreeHandProgressDetail(ev)
			if detail != "" {
				c.broker.PublishSession(session.ID, "agent_status", map[string]any{
					"phase":         ev.Kind,
					"detail":        detail,
					"turn":          ev.Turn,
					"attempt":       ev.Attempt,
					"reason":        ev.Reason,
					"tokens_before": ev.TokensBefore,
					"tokens_after":  ev.TokensAfter,
				})
			}
			if ev.Kind == "compaction" {
				c.broker.PublishSession(session.ID, "context_compacted", map[string]any{
					"tokens_before": ev.TokensBefore,
					"tokens_after":  ev.TokensAfter,
					"reason":        ev.Reason,
				})
			}
		case "done":
			gotDone = true
			finalReply = ev.Reply
			doneStatus = ev.Status
			doneOK = ev.OK
			if len(ev.Meta) > 0 {
				_ = json.Unmarshal(ev.Meta, &stats)
			}
			stopped := parentCtx.Err() != nil || doneStatus == "cancelled"
			c.handleFreeHandUnconsumedSteers(session.ID, ev.UnconsumedSteers, stopped)
		}
	}

	if gotDone {
		if doneOK || doneStatus == "replied" || doneStatus == "done" {
			traceCtx := ""
			if stats.ModelCalls > 0 {
				traceCtx = fmt.Sprintf("FreeHand 引擎 · %s · 模型 %d 次 · bash %d 次 · ↑%d ↓%d tokens", targetLabel, stats.ModelCalls, stats.BashCalls, stats.InputTokens, stats.OutputTokens)
			}
			if strings.TrimSpace(curBuf.String()) != "" {
				saveSegment(curBuf.String(), "", traceCtx)
			} else if !savedAny && strings.TrimSpace(finalReply) != "" {
				saveSegment(finalReply, "", traceCtx)
			}
			answer := finalReply
			if strings.TrimSpace(answer) == "" {
				answer = lastSaved
			}
			publishDone(map[string]any{"ok": true})
			return true, false, answer
		}

		if parentCtx.Err() != nil || doneStatus == "cancelled" {
			saveSegment(curBuf.String(), "> 已停止本轮执行", "")
			publishDone(map[string]any{"ok": false, "cancelled": true})
			return false, false, ""
		}
		remaining := curBuf.String()
		if strings.TrimSpace(remaining) != "" {
			saveSegment(remaining, "", "")
		}
		errDetail := strings.TrimSpace(finalReply)
		if errDetail == "" {
			errDetail = "status=" + doneStatus
		}
		msgBody := errDetail
		if lastSaved == errDetail {
			msgBody = fmt.Sprintf("（本轮状态：%s，模型已给出上述内容。）", doneStatus)
		}
		if turn := m.activeTurn(session.ID); hasBackup && turn != nil && !turn.executed.Load() && doneStatus == "error" && stats.BashCalls == 0 && stats.Version != "" && !savedAny {
			return false, true, ""
		}
		message := freeHandFailureMessage(doneStatus, msgBody)
		publishErrMsg(message)
		publishDone(map[string]any{"ok": false, "error": errDetail, "status": doneStatus})
		if doneStatus == "stopped_max_turns" || doneStatus == "stopped_repetition" {
			return false, false, message
		}
		return false, false, ""
	}

	// Stream ended without a "done" frame (bridge crashed or disconnected).
	if parentCtx.Err() != nil || turnCtx.Err() != nil {
		saveSegment(curBuf.String(), "> 已停止本轮执行", "")
		publishDone(map[string]any{"ok": false, "cancelled": true})
		return false, false, ""
	}
	sErr := scanner.Err()
	msg := "FreeHand 桥接连接意外中断，未收到结束事件。"
	if sErr != nil {
		msg += "（" + sErr.Error() + "）"
	}
	if strings.TrimSpace(curBuf.String()) != "" {
		saveSegment(curBuf.String(), "", "")
	}
	publishErrMsg(msg)
	publishDone(map[string]any{"ok": false, "error": msg})
	return false, false, ""
}

func freeHandFailureMessage(status, detail string) string {
	switch status {
	case "context_full":
		return "**上下文长度超出模型窗口**\n\n" + detail + "\n\n> 你可以先让 FreeHand 精简上下文，或发送 `/clear` 清空后重试（聊天记录原件保留）。"
	case "stopped_max_turns":
		return "**本轮已达到 FreeHand 轮次上限**\n\n发送「继续」可接着执行。管理员可在「系统设置 → Agent 执行设置」中调整上限，填 0 表示不限。"
	case "stopped_repetition":
		return repeatMessage
	case "stopped_refusal":
		return "**模型拒绝回答**\n\n" + detail
	case "stopped_usage_limit":
		return "**模型额度/用量达到上限**\n\n" + detail
	default:
		return "**FreeHand 本轮未正常完成**\n\n" + detail
	}
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	b := []byte(s)[:maxBytes]
	for len(b) > 0 && !utf8.Valid(b) {
		b = b[:len(b)-1]
	}
	return string(b)
}

func formatFreeHandProgressDetail(ev freeHandBridgeEvent) string {
	switch ev.Kind {
	case "compaction_start":
		if ev.TokensBefore > 0 {
			return fmt.Sprintf("正在自动压缩上下文（当前约 %d tokens）…", ev.TokensBefore)
		}
		return "正在自动压缩上下文…"
	case "compaction":
		if ev.TokensBefore > 0 && ev.TokensAfter > 0 {
			return fmt.Sprintf("上下文已自动压缩（%d → %d tokens），继续执行…", ev.TokensBefore, ev.TokensAfter)
		}
		return "上下文已自动压缩，继续执行…"
	case "compaction_failed":
		if ev.Error != "" {
			return "上下文自动压缩未生效：" + truncateStr(ev.Error, 80)
		}
		return "上下文自动压缩未生效，继续尝试…"
	case "retry":
		if ev.Reason != "" {
			return fmt.Sprintf("请求重试中（第 %d 次）：%s", ev.Attempt, truncateStr(ev.Reason, 80))
		}
		return fmt.Sprintf("请求重试中（第 %d 次）…", ev.Attempt)
	case "transport_fallback":
		return "流式连接回退，正在重连…"
	case "model_call":
		if ev.Turn > 0 {
			return fmt.Sprintf("正在思考与规划（第 %d 步）…", ev.Turn)
		}
		return "正在思考与规划…"
	default:
		return ""
	}
}
