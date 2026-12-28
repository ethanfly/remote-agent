package api

import (
	"net/http"

	"github.com/ethanfly/remote-agent/internal/server/agent"
)

func (s *Server) handleExecutionSettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if currentUser(r).Role != "admin" {
		writeError(w, 403, "仅管理员可管理 Agent 执行设置")
		return
	}
	if r.Method != http.MethodGet {
		var settings *agent.ExecutionSettings
		if r.Method == http.MethodPut {
			// Never interpret an omitted limit as an explicit request for unlimited execution.
			var req struct {
				Turns   *int  `json:"freehand_max_turns"`
				Steps   *int  `json:"classic_max_steps"`
				Compact *bool `json:"auto_compact"`
				Guard   *bool `json:"repeat_guard"`
			}
			if !decodeJSON(w, r, &req) {
				return
			}
			if req.Turns == nil || req.Steps == nil || req.Compact == nil || req.Guard == nil || *req.Turns < 0 || *req.Steps < 0 {
				writeError(w, 400, "请填写完整设置，轮次与步数必须为非负整数")
				return
			}
			settings = &agent.ExecutionSettings{FreeHandMaxTurns: *req.Turns, ClassicMaxSteps: *req.Steps, AutoCompact: *req.Compact, RepeatGuard: *req.Guard}
		}
		if err := s.coord.SaveExecutionSettings(r.Context(), settings); err != nil {
			writeError(w, 500, "无法保存 Agent 执行设置")
			return
		}
	}
	value, overridden, err := s.coord.ExecutionSettings(r.Context())
	if err != nil {
		writeError(w, 500, "无法读取 Agent 执行设置")
		return
	}
	writeJSON(w, 200, map[string]any{"settings": value, "overridden": overridden})
}
