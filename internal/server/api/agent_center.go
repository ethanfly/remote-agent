package api

import (
	"encoding/json"
	"net/http"

	"github.com/ethanfly/remote-agent/internal/agent/localagents"
	"github.com/ethanfly/remote-agent/proto"
	"github.com/go-chi/chi/v5"
)

func (s *Server) handleAgentProbe(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user := currentUser(r)
	d, _, ok := s.loadDeviceWithRole(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if user.ID != d.OwnerID || d.Policy.AgentCenterOwner != user.ID || d.Paused {
		writeError(w, 403, "仅设备所有者可使用已启用且未暂停的 Agent 中心")
		return
	}
	if r.ContentLength != 0 {
		writeError(w, 400, "探测不接受参数")
		return
	}
	if !s.hub.IsOnline(d.ID) {
		writeError(w, 409, "设备离线")
		return
	}
	if !s.hub.SupportsTool(d.ID, proto.AgentProbe) {
		writeError(w, 409, "请更新设备执行端以支持 Agent 中心")
		return
	}
	rec, err := s.coord.ProbeAgents(r.Context(), user, d)
	if err != nil || rec.Status != proto.CallStatusSucceeded {
		writeError(w, 409, "探测未完成，请检查审批和设备连接")
		return
	}
	latest, err := s.store.GetDeviceByID(r.Context(), d.ID)
	if err != nil || latest.RevokedAt != 0 || latest.Paused || latest.OwnerID != user.ID || latest.Policy.AgentCenterOwner != user.ID {
		writeError(w, 403, "授权已撤销")
		return
	}
	var cards []localagents.Card
	if json.Unmarshal(rec.RawOutput, &cards) != nil || !localagents.ValidInventory(cards) {
		writeError(w, 502, "执行端返回了无效的探测结果")
		return
	}
	writeJSON(w, 200, cards)
}
