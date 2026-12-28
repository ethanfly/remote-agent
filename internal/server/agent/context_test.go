package agent

import (
	"github.com/ethanfly/remote-agent/internal/store"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestContextPacking(t *testing.T) {
	t.Setenv("AGENT_CONTEXT_WINDOWS", "{\"small\":9000}")
	large := &ResolvedLLM{Model: "large", MaxTokens: 128000}
	if _, output := classicLimits(large); output != 4096 || inputBudget(Route{Primary: large}) != 32768-4096 {
		t.Fatal("default window exhausted by large output limit")
	}
	limit := inputBudget(Route{Primary: &ResolvedLLM{}, Backup: &ResolvedLLM{Model: "small", MaxTokens: 1000}})
	if limit != 8000 {
		t.Fatal(limit)
	}
	body := strings.Repeat("文", 20000)
	msgs := []chatMsg{{Role: "system"}, {Role: "user", Content: body}, {Role: "user", Content: "current"}, {Role: "assistant", ToolCalls: []toolCall{{ID: "a"}, {ID: "b"}}}, {Role: "tool", ToolCallID: "a", Content: body}, {Role: "tool", ToolCallID: "b", Content: body}}
	out, n, err := pack(msgs, nil, limit)
	if err != nil || n > limit || len(out) != 6 || !strings.Contains(out[1].Content.(string), "摘要") || out[2].Content != "current" || out[4].Content == body || out[5].Content != "同工具结果 a" || msgs[4].Content != body {
		t.Fatalf("count=%d used=%d err=%v", len(out), n, err)
	}
	var retained []chatMsg
	if _, _, err := packWindow(msgs, nil, limit, &retained); err != nil || len(retained) != 6 || retained[5].Content != body || retained[2].Content != "current" {
		t.Fatalf("lost original tool result in rolling window: %v", err)
	}
	out, _, err = pack(msgs[:5], nil, limit)
	if err != nil || len(out) != 3 {
		t.Fatal(len(out), err)
	}
	if _, _, err = pack(msgs[:2], nil, limit); err == nil {
		t.Fatal("oversized prompt accepted")
	}
}
func TestContextBatch(t *testing.T) {
	var running, peak, done atomic.Int32
	calls := make([]toolCall, 10)
	for i := range calls {
		calls[i].Function.Name = "fs_read"
		calls[i].ID = string(rune('a' + i))
	}
	calls[8].Function.Name = "fs_write"
	gate := make(chan struct{})
	results := runBatch(calls, func(call toolCall) string {
		if call.Function.Name == "fs_write" {
			if running.Load() != 0 || done.Load() != 8 {
				t.Error("write overlap")
			}
			done.Add(1)
			return call.ID
		}
		if call.ID == "j" && done.Load() != 9 {
			t.Error("read overtook write")
		}
		n := running.Add(1)
		for old := peak.Load(); n > old; old = peak.Load() {
			if peak.CompareAndSwap(old, n) {
				break
			}
		}
		if n == 4 && done.Load() == 0 {
			close(gate)
		}
		select {
		case <-gate:
		case <-time.After(time.Second):
			t.Error("no parallel reads")
		}
		running.Add(-1)
		done.Add(1)
		return call.ID
	})
	if peak.Load() != 4 || strings.Join(results, "") != "abcdefghij" {
		t.Fatal(results, peak.Load())
	}
}
func TestContextIsolation(t *testing.T) {
	c := &Coordinator{mcpCache: map[string]mcpCacheEntry{"a/u": {}, "a/v": {}, "b/u": {}}}
	c.InvalidateMCPCache("a")
	if len(c.mcpCache) != 1 || mcpCacheTTL != 5*time.Minute {
		t.Fatal(c.mcpCache)
	}
	now := time.Now()
	for range 3 {
		if !c.recallAllowed("a", now) {
			t.Fatal("early trip")
		}
		c.recordRecall("a", true, now)
	}
	if c.recallAllowed("a", now.Add(59*time.Second)) || !c.recallAllowed("b", now) || !c.recallAllowed("a", now.Add(time.Minute)) {
		t.Fatal("breaker scope or time")
	}
	ctx := t.Context()
	db, err := store.Open(ctx, "sqlite://:memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	c.store = db
	sk := &store.AgentSkill{ID: "s", Name: "skill", Content: "first", Enabled: true}
	if err = db.CreateAgentSkill(ctx, sk); err != nil {
		t.Fatal(err)
	}
	var status string
	c.buildSkillsPrompt(ctx, "u", &status)
	c.buildSkillsPrompt(ctx, "u", &status)
	if status != "Skills 缓存" {
		t.Fatal(status)
	}
	c.buildSkillsPrompt(ctx, "v", &status)
	if status != "Skills 已刷新" {
		t.Fatal(status)
	}
	sk.Content = "changed"
	if err = db.UpdateAgentSkill(ctx, sk); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.buildSkillsPrompt(ctx, "u", &status), "changed") {
		t.Fatal(status)
	}
}

func TestContextReplay(t *testing.T) {
	history := []store.Message{{Role: "user", Content: "old"}, {Role: "user", Content: "/compact"}, {Role: "assistant", Trace: []byte(`{"Command":"/compact","Summary":"short"}`)}, {Role: "user", Content: "new"}}
	for range 2 {
		active := activeHistory(history)
		if len(active) != 2 || !strings.Contains(active[0].Content, "short") || active[1].Content != "new" {
			t.Fatal(active)
		}
	}
}
