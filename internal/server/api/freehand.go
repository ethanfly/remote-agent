package api

import (
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/ethanfly/remote-agent/internal/server/agent"
	"github.com/ethanfly/remote-agent/internal/store"
)

// handleFreeHandInternalExec is called by the Python bridge sidecar (authenticated with bridge key).
func (s *Server) handleFreeHandInternalExec(w http.ResponseWriter, r *http.Request) {
	if !s.coord.BridgeKeyForInternalHandler(r.Header.Get("X-FreeHand-Bridge-Key")) {
		writeError(w, http.StatusUnauthorized, "unauthorized bridge request")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4*1024*1024)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "exit_code": 1, "output": "read body failed: " + err.Error()})
		return
	}
	res := s.coord.HandleFreeHandExec(r.Context(), body)
	writeJSON(w, http.StatusOK, res)
}

// handleFreeHandInternalOpenVikingTool is called by the Python bridge sidecar to run
// openviking_find / openviking_read on the control plane (bridge-key authenticated).
func (s *Server) handleFreeHandInternalOpenVikingTool(w http.ResponseWriter, r *http.Request) {
	if !s.coord.BridgeKeyForInternalHandler(r.Header.Get("X-FreeHand-Bridge-Key")) {
		writeError(w, http.StatusUnauthorized, "unauthorized bridge request")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 256*1024)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "exit_code": 1, "output": "read body failed: " + err.Error()})
		return
	}
	res := s.coord.HandleFreeHandOpenVikingTool(r.Context(), body)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleFreeHandInternalCancelExec(w http.ResponseWriter, r *http.Request) {
	if !s.coord.BridgeKeyForInternalHandler(r.Header.Get("X-FreeHand-Bridge-Key")) {
		writeError(w, http.StatusUnauthorized, "unauthorized bridge request")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	var req struct {
		ReqID string `json:"req_id"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	cancelled := s.coord.CancelFreeHandExec(strings.TrimSpace(req.ReqID))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "cancelled": cancelled})
}

// handleFreeHandContext serves one-time transcript.json read/write for device-mode bash.
// Authentication is the unguessable, turn-scoped token in the URL path (deleted when the turn ends).
func (s *Server) handleFreeHandContext(w http.ResponseWriter, r *http.Request) {
	token := chi.URLParam(r, "token")
	if len(token) < 32 || len(token) > 128 {
		writeError(w, http.StatusForbidden, "invalid context token")
		return
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		raw, err := s.coord.ReadFreeHandContext(token)
		if err != nil {
			writeError(w, http.StatusForbidden, err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(raw)
		}
	case http.MethodPut, http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, 16*1024*1024)
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			writeError(w, http.StatusBadRequest, "read body failed: "+err.Error())
			return
		}
		n, err := s.coord.WriteFreeHandContext(token, raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "items": n})
	default:
		w.Header().Set("Allow", "GET, PUT")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func normalizeEngineTargetInput(engine, target string) (string, string, error) {
	engine = strings.ToLower(strings.TrimSpace(engine))
	target = strings.ToLower(strings.TrimSpace(target))
	if engine != "" {
		switch engine {
		case agent.EngineFreeHand, agent.EngineClassic:
		default:
			return "", "", errors.New("agent_engine 必须是 freehand 或 classic")
		}
	}
	if target != "" {
		switch target {
		case agent.TargetDevice, agent.TargetSandbox:
		default:
			return "", "", errors.New("bash_target 必须是 device 或 sandbox")
		}
	}
	return engine, target, nil
}

func (s *Server) applySessionAgentConfig(w http.ResponseWriter, r *http.Request, cs *store.ChatSession, reqEngine, reqTarget string) bool {
	eng, tgt, err := normalizeEngineTargetInput(reqEngine, reqTarget)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return false
	}
	newEngine := cs.AgentEngine
	if eng != "" {
		newEngine = eng
	}
	newTarget := cs.BashTarget
	if tgt != "" {
		newTarget = tgt
	}
	if eng == agent.EngineFreeHand && !s.cfg.FreeHandEnabled {
		writeError(w, http.StatusBadRequest, "FreeHand 引擎未启用（FREEHAND_ENABLED=false）")
		return false
	}
	if newEngine != cs.AgentEngine || newTarget != cs.BashTarget {
		if err := s.store.UpdateChatSessionAgentConfig(r.Context(), cs.ID, newEngine, newTarget); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return false
		}
		cs.AgentEngine = newEngine
		cs.BashTarget = newTarget
		s.broker.PublishSession(cs.ID, "session_updated", cs)
	}
	return true
}

func (s *Server) handleUpdateSessionAgentConfig(w http.ResponseWriter, r *http.Request) {
	cs, _, role, ok := s.loadSessionAccess(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if !role.CanOperate() {
		writeError(w, http.StatusForbidden, "operator role required")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	var req struct {
		AgentEngine string `json:"agent_engine"`
		BashTarget  string `json:"bash_target"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	_, finish := s.coord.BeginTurn(cs.ID)
	if finish == nil {
		writeError(w, 409, "会话正在执行中，请等待完成或先停止当前任务")
		return
	}
	defer finish()
	cs, err := s.store.GetChatSession(r.Context(), cs.ID)
	if err != nil {
		writeError(w, 404, "session not found")
		return
	}
	if !s.applySessionAgentConfig(w, r, cs, req.AgentEngine, req.BashTarget) {
		return
	}
	writeJSON(w, http.StatusOK, cs)
}
