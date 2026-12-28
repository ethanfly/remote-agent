package api

import (
	"encoding/json"
	"github.com/ethanfly/remote-agent/internal/agent/localagents"
	"github.com/ethanfly/remote-agent/proto"
	"github.com/go-chi/chi/v5"
	"io"
	"net/http"
	"sync"
)

func (s *Server) handleAgentInstall(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	u := currentUser(r)
	d, _, ok := s.loadDeviceWithRole(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if d.OwnerID != u.ID || d.Policy.AgentCenterOwner != u.ID || d.Paused || d.RevokedAt != 0 {
		writeError(w, 403, "设备授权不可用")
		return
	}
	var input struct {
		Provider        localagents.Provider
		Version, SHA256 string
		Apply           bool
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if dec.Decode(&input) != nil || dec.Decode(new(any)) != io.EOF {
		writeError(w, 400, "安装参数无效")
		return
	}
	q := localagents.InstallRequest{Device: d.ID, Provider: input.Provider, Version: input.Version, SHA256: input.SHA256}
	if !q.Valid(input.Apply) {
		writeError(w, 400, "请重新检查安装包")
		return
	}
	if !s.hub.IsOnline(d.ID) || !s.hub.SupportsTool(d.ID, proto.AgentInstall) || !s.hub.SupportsTool(d.ID, proto.AgentPreview) {
		writeError(w, 409, "设备离线或需更新执行端")
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	var mu sync.Mutex
	done := false
	send := func(report localagents.InstallReport, final bool) {
		mu.Lock()
		defer mu.Unlock()
		if done {
			return
		}
		done = final
		_ = json.NewEncoder(w).Encode(report)
		_ = http.NewResponseController(w).Flush()
	}
	args, _ := json.Marshal(q)
	rec, err := s.coord.InstallAgent(r.Context(), u, d, args, input.Apply, func(stage string) {
		switch stage {
		case "verify", "stage", "recheck":
			send(localagents.InstallReport{Status: stage}, false)
		}
	})
	report := localagents.InstallReport{Status: "failed"}
	if err == nil && rec != nil && len(rec.RawOutput) > 0 {
		latest, e := s.store.GetDeviceByID(r.Context(), d.ID)
		if e == nil && latest.OwnerID == u.ID && latest.Policy.AgentCenterOwner == u.ID && !latest.Paused && latest.RevokedAt == 0 {
			var result localagents.InstallReport
			if json.Unmarshal(rec.RawOutput, &result) == nil {
				report = result
			}
		}
	}
	send(report, true)
}
