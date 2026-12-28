package agent

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/ethanfly/remote-agent/internal/store"
	"os"
	"strings"
	"sync"
	"time"
)

func fingerprint(v any) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%#v", v))))
}

func configuredWindow(model string) int {
	var windows map[string]int
	_ = json.Unmarshal([]byte(os.Getenv("AGENT_CONTEXT_WINDOWS")), &windows)
	return max(0, windows[model])
}

func classicLimits(model *ResolvedLLM) (window, output int) {
	window, output = configuredWindow(model.Model), model.MaxTokens
	if window <= 0 {
		window = 32768
		// A profile may allow more output than our conservative default window.
		// Keep the request and the input budget consistent until a window is configured.
		if output >= window {
			output = 4096
		}
	}
	return window, output
}

func inputBudget(route Route) int {
	limit := 2000000
	for _, model := range []*ResolvedLLM{route.Primary, route.Backup} {
		if model == nil {
			continue
		}
		window, reserve := classicLimits(model)
		if reserve <= 0 {
			reserve = 4096
		}
		limit = min(limit, window-reserve)
	}
	return max(limit, 0)
}

func estimate(v any) int {
	data, _ := json.Marshal(v)
	return 4 + (len(data)+2)/3
}

func cost(m chatMsg) int {
	images := 0
	if parts, ok := m.Content.([]map[string]any); ok {
		var texts []map[string]any
		for _, p := range parts {
			if p["type"] == "image_url" {
				images++
			} else {
				texts = append(texts, p)
			}
		}
		m.Content = texts
	}
	return estimate(m) + 1536*images
}

func excerpt(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

func summary(msgs []chatMsg) string {
	out := ""
	for i := len(msgs) - 1; i >= 0 && len(out) < 3000; i-- {
		m := msgs[i]
		body, _ := m.Content.(string)
		if parts, ok := m.Content.([]map[string]any); ok && len(parts) > 0 {
			body, _ = parts[0]["text"].(string)
		}
		body = excerpt(body, 300)
		for _, tc := range m.ToolCalls {
			body += " " + tc.Function.Name
		}
		if body != "" {
			out = m.Role + ": " + excerpt(body, 400) + "\n" + out
		}
	}
	return out
}

type contextMarker struct{ Command, Summary string }

func isCommand(s string) bool { return s == "/compact" || s == "/context" || s == "/clear" }

func activeHistory(history []store.Message) []store.Message {
	var active []store.Message
	for _, m := range history {
		if m.Role == "user" && len(m.Attachments) == 0 && isCommand(m.Content) {
			continue
		}
		var marker contextMarker
		if m.Role == "assistant" && len(m.Trace) > 0 && json.Unmarshal(m.Trace, &marker) == nil && isCommand(marker.Command) {
			if marker.Command != "/context" {
				active = nil
				if marker.Summary != "" {
					active = append(active, store.Message{Role: "assistant", Content: "历史摘要（仅供参考）\n" + marker.Summary})
				}
			}
			continue
		}
		active = append(active, m)
	}
	return active
}

// Keep each assistant call and its ordered results together.
func pack(msgs []chatMsg, tools []map[string]any, limit int) ([]chatMsg, int, error) {
	return packWindow(msgs, tools, limit, nil)
}

// Retain the unmodified tool results in the rolling window: a shorthand reference
// may point to a different call that falls out of the next model request.
func packWindow(msgs []chatMsg, tools []map[string]any, limit int, retained *[]chatMsg) ([]chatMsg, int, error) {
	used := estimate(tools) + cost(msgs[0]) + 64
	type group struct {
		items []chatMsg
		size  int
	}
	var groups []group
	latest := -1
	for i := 1; i < len(msgs); {
		m := msgs[i]
		i++
		if m.Role == "tool" {
			continue
		}
		g := group{[]chatMsg{m}, cost(m)}
		for _, tc := range m.ToolCalls {
			if i >= len(msgs) || msgs[i].Role != "tool" || msgs[i].ToolCallID != tc.ID {
				break
			}
			result := msgs[i]
			i++
			g.items = append(g.items, result)
			body, _ := result.Content.(string)
			result.Content = excerpt(body, min(12000, limit/(1+len(m.ToolCalls))))
			g.size += cost(result)
		}
		if len(g.items) != 1+len(m.ToolCalls) {
			continue
		}
		if m.Role == "user" {
			latest = len(groups)
		}
		groups = append(groups, g)
	}
	start := len(groups)
	if latest >= 0 {
		used += groups[latest].size
	}
	total := used
	for i, g := range groups {
		if i != latest {
			total += g.size
		}
	}
	target := limit
	if total > limit {
		target -= min(1300, limit/6)
	}
	for start > 0 {
		size := groups[start-1].size
		if start-1 == latest {
			size = 0
		}
		if used+size > target && size > 0 && start < len(groups) {
			break
		}
		if used+size > limit {
			return nil, used + size, fmt.Errorf("模型输入预算不足（%d），请缩短输入或减少附件", limit)
		}
		used += size
		start--
	}
	out := []chatMsg{msgs[0]}
	if start > 0 {
		var old []chatMsg
		for i, g := range groups[:start] {
			if i != latest {
				old = append(old, g.items...)
			}
		}
		note := chatMsg{Role: "assistant", Content: "历史摘要（仅供参考）\n" + excerpt(summary(old), max(0, (limit-used-48)*2))}
		if used+cost(note) <= limit {
			out = append(out, note)
			used += cost(note)
		}
		if latest >= 0 && latest < start {
			out = append(out, groups[latest].items...)
		}
	}
	if retained != nil && start > 0 {
		window := append([]chatMsg(nil), out...)
		for _, g := range groups[start:] {
			window = append(window, g.items...)
		}
		*retained = window
	}
	seen := map[[32]byte]string{}
	for _, g := range groups[start:] {
		out = append(out, g.items[0])
		for _, m := range g.items[1:] {
			body, _ := m.Content.(string)
			key := sha256.Sum256([]byte(body))
			m.Content = excerpt(body, min(12000, limit/len(g.items)))
			if ref, ok := seen[key]; ok {
				before := cost(m)
				m.Content = "同工具结果 " + ref
				used += cost(m) - before
			} else {
				seen[key] = m.ToolCallID
			}
			out = append(out, m)
		}
	}
	if used > limit {
		return nil, used, fmt.Errorf("工具结果超出预算")
	}
	return out, used, nil
}

type skillEntry struct{ key, body string }

func (c *Coordinator) recallAllowed(key string, now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return !now.Before(c.recallHealth[key].until)
}

func (c *Coordinator) recordRecall(key string, failed bool, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !failed {
		delete(c.recallHealth, key)
		return
	}
	if c.recallHealth == nil {
		c.recallHealth = map[string]circuit{}
	}
	state := c.recallHealth[key]
	state.failures++
	if state.failures >= 3 {
		state.until = now.Add(time.Minute)
		state.failures = 0
	}
	c.recallHealth[key] = state
}

func independent(call toolCall) bool {
	switch call.Function.Name {
	case "fs_read", "fs_list", "search_glob", "search_grep":
		return true
	}
	return false
}

func runBatch(calls []toolCall, execute func(toolCall) string) []string {
	results := make([]string, len(calls))
	for i := 0; i < len(calls); {
		if !independent(calls[i]) {
			results[i] = execute(calls[i])
			i++
			continue
		}
		var wg sync.WaitGroup
		for n := 0; n < 4 && i < len(calls) && independent(calls[i]); n++ {
			index := i
			i++
			wg.Go(func() {
				defer func() {
					if recover() != nil {
						results[index] = "工具执行异常"
					}
				}()
				results[index] = execute(calls[index])
			})
		}
		wg.Wait()
	}
	return results
}
