package agent

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
)

const executionKey = "agent/execution"
const repeatLimit = 5
const repeatMessage = "连续 5 次执行相同操作且结果没有变化，已暂停本轮。请检查任务进度，必要时发送「继续」或补充新的指令。"

type ExecutionSettings struct {
	FreeHandMaxTurns int  `json:"freehand_max_turns"`
	ClassicMaxSteps  int  `json:"classic_max_steps"`
	AutoCompact      bool `json:"auto_compact"`
	RepeatGuard      bool `json:"repeat_guard"`
}

func (s ExecutionSettings) Valid() bool {
	return s.FreeHandMaxTurns >= 0 && s.ClassicMaxSteps >= 0
}

// Each run takes one snapshot. Resetting the override follows the environment again.
func (c *Coordinator) ExecutionSettings(ctx context.Context) (ExecutionSettings, bool, error) {
	var saved *ExecutionSettings
	if _, err := c.store.GetSetting(ctx, executionKey, &saved); err != nil {
		return ExecutionSettings{}, false, err
	}
	if saved == nil {
		return ExecutionSettings{FreeHandMaxTurns: c.cfg.FreeHandMaxTurns, ClassicMaxSteps: c.cfg.AgentMaxSteps, AutoCompact: true, RepeatGuard: true}, false, nil
	}
	if !saved.Valid() {
		return ExecutionSettings{}, false, errors.New("invalid execution settings")
	}
	return *saved, true, nil
}

func (c *Coordinator) SaveExecutionSettings(ctx context.Context, s *ExecutionSettings) error {
	if s != nil && !s.Valid() {
		return errors.New("invalid execution settings")
	}
	return c.store.SetSetting(ctx, executionKey, s)
}

// Compare complete ordered batches, excluding the provider's per-request call IDs.
type repeatedBatch struct {
	last  [32]byte
	count int
}

func (r *repeatedBatch) observe(calls []toolCall, results []string) bool {
	h := sha256.New()
	enc := json.NewEncoder(h)
	for i, call := range calls {
		_ = enc.Encode(call.Function.Name)
		var args any
		if json.Unmarshal([]byte(call.Function.Arguments), &args) != nil {
			args = call.Function.Arguments
		}
		_ = enc.Encode(args)
		_ = enc.Encode(results[i])
	}
	digest := [32]byte(h.Sum(nil))
	if digest != r.last {
		r.last, r.count = digest, 0
	}
	r.count++
	return r.count >= repeatLimit
}
