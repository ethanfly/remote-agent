package api

import (
	"context"
	"net/http"

	"github.com/ethanfly/remote-agent/internal/server/agent"
	"github.com/go-chi/chi/v5"
)

type chatInputPrefs struct {
	InputMode string `json:"input_mode"` // steer | queue
}

func chatInputPrefKey(userID string) string {
	return "chat_input_prefs:" + userID
}

func (s *Server) loadChatInputMode(ctx context.Context, userID string) string {
	var p chatInputPrefs
	if ok, err := s.store.GetSetting(ctx, chatInputPrefKey(userID), &p); err == nil && ok {
		if p.InputMode == agent.LiveInputQueue || p.InputMode == agent.LiveInputSteer {
			return p.InputMode
		}
	}
	return agent.LiveInputSteer
}

func (s *Server) handleChatInputPrefs(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	u := currentUser(r)
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, chatInputPrefs{InputMode: s.loadChatInputMode(r.Context(), u.ID)})
	case http.MethodPut:
		var req chatInputPrefs
		r.Body = http.MaxBytesReader(w, r.Body, 4096)
		defer r.Body.Close()
		if !decodeJSON(w, r, &req) {
			return
		}
		if req.InputMode != agent.LiveInputSteer && req.InputMode != agent.LiveInputQueue {
			writeError(w, http.StatusBadRequest, "input_mode 必须是 steer（引导当前对话）或 queue（排队模式）")
			return
		}
		if err := s.store.SetSetting(r.Context(), chatInputPrefKey(u.ID), chatInputPrefs{InputMode: req.InputMode}); err != nil {
			writeError(w, http.StatusInternalServerError, "保存失败，请稍后重试")
			return
		}
		writeJSON(w, http.StatusOK, chatInputPrefs{InputMode: req.InputMode})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleCancelPendingInput(w http.ResponseWriter, r *http.Request) {
	cs, _, role, ok := s.loadSessionAccess(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if !role.CanOperate() {
		writeError(w, http.StatusForbidden, "operator role required")
		return
	}
	inputID := chi.URLParam(r, "inputID")
	if inputID == "" || len(inputID) > 128 {
		writeError(w, http.StatusBadRequest, "invalid input id")
		return
	}
	removed, delivered, err := s.coord.RemovePendingInput(cs.ID, inputID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "撤回失败，请重试")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"removed": removed, "delivered": delivered})
}

func (s *Server) handleClearPendingInputs(w http.ResponseWriter, r *http.Request) {
	cs, _, role, ok := s.loadSessionAccess(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if !role.CanOperate() {
		writeError(w, http.StatusForbidden, "operator role required")
		return
	}
	cleared := s.coord.ClearPendingInputs(cs.ID)
	writeJSON(w, http.StatusOK, map[string]int{"cleared": cleared})
}
