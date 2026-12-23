package api

import (
	"net/http"
	"path/filepath"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/ethanfly/remote-agent/internal/server/alert"
	"github.com/ethanfly/remote-agent/internal/server/maintenance"
)

func (s *Server) Alerts() *alert.Manager { return s.alerts }

func (s *Server) UploadRootDir() string { return s.uploadRootDir() }

func (s *Server) handleGetAlertConfig(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	cfg := s.alerts.LoadConfig(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"config": cfg.PublicView()})
}

func (s *Server) handleSaveAlertConfig(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var in alert.ConfigInput
	if !decodeJSON(w, r, &in) {
		return
	}
	cfg, err := s.alerts.SaveConfig(r.Context(), in)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"config": cfg.PublicView(), "ok": true})
}

func (s *Server) handleTestAlert(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var req struct {
		Channel string `json:"channel"`
	}
	if r.ContentLength != 0 {
		if err := decodeJSONAllowEmpty(r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON")
			return
		}
	}
	results := s.alerts.SendTest(r.Context(), req.Channel)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "results": results})
}

func (s *Server) handleListAlertEvents(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	list, err := s.store.ListAlertEvents(r.Context(), 100)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleGetMaintenance(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	writeJSON(w, http.StatusOK, maintenance.GetOverview(r.Context(), s.store, s.cfg))
}

func (s *Server) handleSaveMaintenance(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var req struct {
		AuditRetentionDays *int `json:"audit_retention_days"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.AuditRetentionDays != nil {
		if err := maintenance.SetAuditRetentionDays(r.Context(), s.store, *req.AuditRetentionDays); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	writeJSON(w, http.StatusOK, maintenance.GetOverview(r.Context(), s.store, s.cfg))
}

func (s *Server) handleRunBackupNow(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	dest, err := maintenance.RunBackup(r.Context(), s.store, s.cfg)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "在线备份失败："+err.Error())
		return
	}
	s.logger.Info("manual sqlite online backup completed", "file", filepath.Base(dest), "by", currentUser(r).Username)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":       true,
		"file":     filepath.Base(dest),
		"overview": maintenance.GetOverview(r.Context(), s.store, s.cfg),
	})
}

func (s *Server) handleCleanupAuditNow(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var req struct {
		RetentionDays int `json:"retention_days"`
	}
	if r.ContentLength != 0 {
		_ = decodeJSONAllowEmpty(r, &req)
	}
	days := req.RetentionDays
	if days <= 0 {
		days = maintenance.AuditRetentionDays(r.Context(), s.store)
	}
	tc, ap, orphan, err := maintenance.CleanupAudit(r.Context(), s.store, s.cfg, days, s.uploadRootDir())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "审计清理失败："+err.Error())
		return
	}
	s.logger.Info("manual audit cleanup completed", "retention_days", days, "tool_calls", tc, "approvals", ap, "orphans", orphan, "by", currentUser(r).Username)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                  true,
		"tool_calls_deleted":  tc,
		"approvals_deleted":   ap,
		"attachments_deleted": orphan,
		"overview":            maintenance.GetOverview(r.Context(), s.store, s.cfg),
	})
}

func (s *Server) handleDownloadBackup(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	name := filepath.Base(chi.URLParam(r, "file"))
	if name != chi.URLParam(r, "file") || strings.Contains(name, "..") {
		writeError(w, http.StatusBadRequest, "invalid filename")
		return
	}
	valid := (strings.HasPrefix(name, "remote-agent-") && strings.HasSuffix(name, ".db")) ||
		(strings.HasPrefix(name, "signing-") && strings.HasSuffix(name, ".key"))
	if !valid {
		writeError(w, http.StatusBadRequest, "invalid backup file name")
		return
	}
	dir := maintenance.BackupsDir(s.store, s.cfg)
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeFile(w, r, filepath.Join(dir, name))
}
