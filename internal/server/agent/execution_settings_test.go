package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethanfly/remote-agent/internal/server/config"
	"github.com/ethanfly/remote-agent/internal/server/hub"
	"github.com/ethanfly/remote-agent/internal/server/sse"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
)

func TestClassicExecutionSettings(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	st, err := store.Open(ctx, "sqlite://:memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u := &store.User{ID: "owner", Username: "owner", Role: "user"}
	d := &store.Device{ID: "d", Name: "fixture", OS: "linux", AllowedRoots: []string{"/work"}, Policy: proto.DevicePolicy{AutoApproveRead: true}}
	seedFreeHandTestDevice(t, st, u, d)
	c := NewCoordinator(&config.Config{AgentMaxSteps: 16}, st, hub.New(st, "test", nil), sse.NewBroker())
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n > 18 {
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"completed"},"finish_reason":"stop"}]}`)
			return
		}
		fmt.Fprintf(w, `{"choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"call_%d","type":"function","function":{"name":"fs_list","arguments":"{}"}}]}}]}`, n)
	}))
	defer srv.Close()
	for _, tc := range []struct {
		name  string
		limit int
		guard bool
		count int32
		text  string
	}{
		{"limited", 2, true, 2, "2 步上限"}, {"repeat", 0, true, 5, "连续 5 次"}, {"unlimited", 0, false, 19, "completed"},
	} {
		calls.Store(0)
		if err := c.SaveExecutionSettings(ctx, &ExecutionSettings{ClassicMaxSteps: tc.limit, RepeatGuard: tc.guard}); err != nil {
			t.Fatal(err)
		}
		cs := &store.ChatSession{ID: tc.name, DeviceID: d.ID, UserID: u.ID, AgentEngine: EngineClassic}
		if err := st.CreateChatSession(ctx, cs); err != nil {
			t.Fatal(err)
		}
		var answer string
		ok := c.RunAgentTurnWithAttachments(ctx, u, d, cs, "list", "", nil, Route{Primary: &ResolvedLLM{Model: "fixture", BaseURL: srv.URL}, Answer: &answer})
		if ok != (tc.text == "completed") || calls.Load() != tc.count || !strings.Contains(answer, tc.text) {
			t.Fatalf("%s ok=%v calls=%d answer=%q", tc.name, ok, calls.Load(), answer)
		}
	}
}

func TestRepeatGuardResetsOnProgress(t *testing.T) {
	var r repeatedBatch
	calls := make([]toolCall, 1)
	calls[0].Function.Name = "fs_list"
	for i := 0; i < 12; i++ {
		calls[0].ID = fmt.Sprint(i)
		calls[0].Function.Arguments = []string{`{"x":1,"y":2}`, `{ "y":2, "x":1 }`}[i%2]
		if r.observe(calls, []string{fmt.Sprint(min(i, 7))}) != (i == 11) {
			t.Fatal(i)
		}
	}
}
