package agent

import (
	"context"
	"errors"
	"github.com/ethanfly/remote-agent/internal/server/auth"
	"time"
)

type transientError string

func (e transientError) Error() string { return string(e) }

type attemptKey struct{}
type modelUsage struct {
	Input   *int64 `json:"prompt_tokens"`
	Output  *int64 `json:"completion_tokens"`
	Total   *int64 `json:"total_tokens"`
	Hit     *int64 `json:"prompt_cache_hit_tokens"`
	Details struct {
		Cached *int64 `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
}
type modelAttempt struct {
	ID, Model, State string
	MS               int64
	Usage            *modelUsage
}
type ModelTrace struct {
	Context            string
	Owner              string
	Resume             bool
	PrepareMS, TotalMS int64
	FirstMS            *int64
	Attempts           []*modelAttempt
}
type circuit struct {
	failures int
	until    time.Time
	probing  bool
}

func (c *Coordinator) admit(key string, now time.Time) (bool, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	h := c.health[key]
	if h.until.IsZero() {
		return true, false
	}
	if h.probing || now.Before(h.until) {
		return false, false
	}
	h.probing = true
	c.health[key] = h
	return true, true
}
func (c *Coordinator) report(key string, probe, failed, stopped bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.health == nil {
		c.health = make(map[string]circuit)
	}
	h := c.health[key]
	if !probe && !h.until.IsZero() {
		return
	}
	h.probing = false
	if stopped {
		if probe {
			c.health[key] = h
		}
		return
	}
	if !failed {
		delete(c.health, key)
		return
	}
	h.failures++
	if h.failures >= 3 {
		h.until = time.Now().Add(time.Minute)
	}
	c.health[key] = h
}

type Route struct {
	Answer          *string
	Primary, Backup *ResolvedLLM
	Resume          bool
	onDoneCont      func(bool) // internal: notifies chain runner whether agent_done advertised queued follow-ups
}

func (c *Coordinator) complete(ctx context.Context, route *Route, msgs []chatMsg, tools []map[string]any, emit func(string), trace *ModelTrace, start time.Time) (*chatMsg, error) {
	defer func() { trace.TotalMS = time.Since(start).Milliseconds() }()
	markFirst := func() {
		if trace.FirstMS == nil {
			ms := time.Since(start).Milliseconds()
			trace.FirstMS = &ms
		}
	}
	result := &chatMsg{Content: ""}
	var err error
	for _, model := range []*ResolvedLLM{route.Primary, route.Backup} {
		if model == nil {
			break
		}
		key := trace.Owner + "|" + model.ProfileID + "|" + model.BaseURL + "|" + model.Model
		for i := 0; i < 3; i++ {
			if ctx.Err() != nil {
				return result, errStopped
			}
			attempt := &modelAttempt{ID: auth.NewID("req"), Model: model.Model, State: "成功"}
			trace.Attempts = append(trace.Attempts, attempt)
			allowed, probe := c.admit(key, time.Now())
			if !allowed {
				attempt.State = "熔断中"
				err = errors.New("模型熔断中，请稍后继续")
				break
			}
			began := time.Now()
			result, err = c.callLLM(context.WithValue(ctx, attemptKey{}, attempt), model, msgs, tools, func(s string) { markFirst(); emit(s) })
			attempt.MS = time.Since(began).Milliseconds()
			if text, _ := result.Content.(string); text != "" {
				markFirst()
			}
			var transient transientError
			retry := errors.As(err, &transient) || errors.Is(err, errLimited) || errors.Is(err, errIncomplete)
			c.report(key, probe, retry, ctx.Err() != nil)
			if err != nil {
				attempt.State = err.Error()
			}
			if probe {
				attempt.State = "恢复探测 · " + attempt.State
			}
			if !retry || trace.FirstMS != nil || len(result.ToolCalls) > 0 || ctx.Err() != nil {
				return result, err
			}
			if probe || i == 2 {
				break
			}
			select {
			case <-ctx.Done():
				return result, errStopped
			case <-time.After((250 * time.Millisecond) << i):
			}
		}
	}
	return result, err
}
