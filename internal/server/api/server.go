package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/ethanfly/remote-agent/internal/agent/bootstrap"
	"github.com/ethanfly/remote-agent/internal/server/agent"
	"github.com/ethanfly/remote-agent/internal/server/alert"
	"github.com/ethanfly/remote-agent/internal/server/auth"
	"github.com/ethanfly/remote-agent/internal/server/config"
	"github.com/ethanfly/remote-agent/internal/server/hub"
	"github.com/ethanfly/remote-agent/internal/server/sse"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
)

const sessionCookieName = "ra_session"

type ctxKey string

const (
	ctxUserKey        ctxKey = "user"
	ctxSessionHashKey ctxKey = "session_hash"
)

type Server struct {
	screenVideos  sync.Map // device ID -> *videoJoin
	desktopSteps  sync.Map // device ID -> *pendingDesktopStep
	frames        frameCache
	native        nativeRuns
	wx            weixinService
	notifyMu      sync.Mutex
	notifications *http.Client
	cfg           *config.Config
	store         *store.Store
	hub           *hub.Hub
	broker        *sse.Broker
	tasks         taskQueue
	coord         *agent.Coordinator
	version       string
	logger        *slog.Logger
	spaFS         fs.FS
	router        chi.Router
	alerts        *alert.Manager
}

func New(cfg *config.Config, st *store.Store, h *hub.Hub, broker *sse.Broker, coord *agent.Coordinator, version string, spaFS fs.FS, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	s := &Server{
		notifications: noticeClient,
		cfg:           cfg,
		store:         st,
		hub:           h,
		broker:        broker,
		coord:         coord,
		version:       version,
		logger:        logger,
		spaFS:         spaFS,
	}
	s.alerts = alert.New(st, broker, cfg, logger)

	h.SetHandlers(
		func(device *store.Device, dec proto.ApprovalDecisionPayload) {
			if _, err := coord.ResolveApproval(context.Background(), dec.ApprovalID, dec.State, "local:"+device.Name, "local_tray"); err != nil {
				logger.Warn("local tray approval decision failed", "approval_id", dec.ApprovalID, "err", err)
			}
		},
		func(deviceID, status string, paused bool) {
			broker.BroadcastUsers("device_status", map[string]any{
				"device_id":    deviceID,
				"status":       status,
				"paused":       paused,
				"last_seen_at": time.Now().UnixMilli(),
			})
			if status == "online" || status == "offline" {
				s.alerts.HandleStatusChange(deviceID, "", status)
			}
		},
	)
	h.SetEventHooks(hub.EventHooks{
		OnAgentRegistered: func(d *store.Device, reg proto.RegisterPayload) {
			s.onAgentRegisteredForUpdate(d, reg)
		},
		OnUpdateProgress: func(d *store.Device, p proto.UpdateProgressPayload) {
			s.broadcastUpdateProgress(d, &p)
			if p.Phase == proto.UpdatePhaseFailed {
				s.alerts.Notify(d.ID, d.Name, "update_failed", "warning", "执行端版本更新失败",
					fmt.Sprintf("设备 %s 从 v%s 更新到 v%s 失败：%s", d.Name, p.From, p.Version, p.Message))
			}
		},
		OnInputControlChange: func(d *store.Device, g *hub.InputGrant) {
			if g == nil || !g.Active {
				s.desktopSteps.Delete(d.ID)
			}
			payload := map[string]any{
				"device_id": d.ID, "device_name": d.Name, "active": g != nil, "grant": g,
			}
			if g != nil {
				payload["by"] = g.By
				payload["user_id"] = g.UserID
				payload["expires_at"] = g.ExpiresAt
			}
			broker.BroadcastUsers("device_input_control", payload)
		},
		OnPauseChanged: func(d *store.Device, paused bool) {
			if paused {
				s.alerts.Notify(d.ID, d.Name, "estop", "warning", "设备本机急停已触发",
					"设备 "+d.Name+" 在本地触发了急停/暂停，所有远程工具调用与远程键鼠控制已被停止。")
			}
		},
	})
	coord.OutputSink = s.persistToolOutput
	coord.ApprovalNotice = func(owner, id string) { go s.notify(owner, id, "approval", 0) }
	h.SetUpdatePubKey(s.updatePublicKey())

	s.initWeixin()
	s.router = s.buildRouter()
	s.startTasks()
	return s
}

func (s *Server) Handler() http.Handler {
	return s.router
}

func (s *Server) buildRouter() chi.Router {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	r.Use(middleware.RealIP)
	r.Use(middleware.Recoverer)
	r.Use(s.securityHeaders)
	r.Use(s.corsMiddleware)

	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":            true,
			"version":       s.version,
			"online_agents": s.hub.OnlineCount(),
			"db":            s.store.Dialect(),
		})
	})

	// Agent daemon WebSocket endpoint (Bearer device_token auth).
	r.Get("/ws/agent", s.handleAgentWS)
	r.Get("/ws/agent/video", s.handleVideoUpload)

	r.Route("/api/v1", func(api chi.Router) {
		api.Get("/meta", s.handleMeta)

		// Public auth & pairing endpoints.
		api.Post("/auth/register", s.handleRegister)
		api.Post("/auth/login", s.handleLogin)
		api.Post("/devices/pair", s.handlePairDevice)
		api.Get("/devices/pair-download", s.handlePairDownload)

		// Signed agent update endpoints.
		api.Get("/agent/latest", s.handleAgentLatest)
		api.Get("/agent/download/{file}", s.handleAgentDownload)
		api.Get("/agent/download-history/{os}/{arch}/{version}", s.handleAgentDownloadHistory)

		// Internal callbacks from the FreeHand bridge sidecar / one-time context tokens.
		api.Post("/internal/freehand/exec", s.handleFreeHandInternalExec)
		api.Post("/internal/freehand/ov-tool", s.handleFreeHandInternalOpenVikingTool)
		api.Post("/internal/freehand/server-tool", s.handleFreeHandInternalServerTool)
		api.Post("/internal/freehand/cancel-exec", s.handleFreeHandInternalCancelExec)
		api.Get("/internal/freehand/context/{token}", s.handleFreeHandContext)
		api.Put("/internal/freehand/context/{token}", s.handleFreeHandContext)

		// Authenticated user endpoints.
		api.Group(func(pr chi.Router) {
			pr.Use(s.requireAuth)

			pr.Post("/auth/logout", s.handleLogout)
			pr.Get("/auth/me", s.handleMe)
			pr.Post("/auth/mfa/setup", s.handleMFASetup)
			pr.Post("/auth/mfa/enable", s.handleMFAEnable)
			pr.Post("/auth/mfa/disable", s.handleMFADisable)
			pr.Get("/users", s.handleListUsers)
			pr.Post("/users", s.handleAdminCreateUser)

			pr.Get("/models", s.handleListModels)
			pr.Post("/models", s.handleCreateModel)
			pr.Patch("/models/{id}", s.handleUpdateModel)
			pr.Delete("/models/{id}", s.handleDeleteModel)
			pr.Post("/models/{id}/activate", s.handleActivateModel)
			pr.Post("/models/discover", s.handleDiscoverModels)
			pr.Post("/models/endpoint", s.handleSaveEndpoint)
			pr.Post("/models/test", s.handleTestModel)

			pr.Get("/skills", s.handleListSkills)
			pr.Post("/skills", s.handleCreateSkill)
			pr.Patch("/skills/{id}", s.handleUpdateSkill)
			pr.Delete("/skills/{id}", s.handleDeleteSkill)

			pr.Get("/mcp", s.handleListMCPServers)
			pr.Post("/mcp", s.handleCreateMCPServer)
			pr.Patch("/mcp/{id}", s.handleUpdateMCPServer)
			pr.Delete("/mcp/{id}", s.handleDeleteMCPServer)
			pr.Post("/mcp/{id}/test", s.handleTestMCPServer)

			pr.Get("/memory", s.handleGetMemoryConfig)
			pr.Put("/memory", s.handleSaveMemoryConfig)
			pr.Post("/memory/test", s.handleTestMemory)
			pr.Post("/memory/search", s.handleSearchMemory)
			pr.Post("/memory/sync-skills", s.handleSyncMemorySkills)
			pr.Post("/memory/install-experience-skill", s.handleInstallExperienceSkill)

			pr.Get("/events", s.handleUserSSE)

			pr.Get("/devices", s.handleListDevices)
			pr.Post("/devices/pair-code", s.handleCreatePairCode)
			pr.Post("/devices/ssh-install", s.handleSSHInstallDevice)
			pr.Get("/devices/{id}", s.handleGetDevice)
			pr.Patch("/devices/{id}", s.handleUpdateDevice)
			pr.Delete("/devices/{id}", s.handleRevokeDevice)
			pr.Get("/devices/{id}/grants", s.handleListGrants)
			pr.Post("/devices/{id}/grants", s.handleUpsertGrant)
			pr.Delete("/devices/{id}/grants/{userID}", s.handleDeleteGrant)
			pr.Post("/devices/{id}/agents/install", s.handleAgentInstall)
			pr.Get("/devices/{id}/terminal", s.handleTerminal)
			pr.Get("/devices/{id}/terminal/sessions", s.handleTerminalSessions)
			pr.Post("/devices/{id}/agents/probe", s.handleAgentProbe)
			pr.Post("/devices/{id}/agents/history", s.handleAgentHistory)
			pr.Post("/devices/{id}/agents/chat", s.handleNative)
			pr.Post("/devices/{id}/screen-capture", s.handleScreenCapture)
			pr.Get("/devices/{id}/screen-video", s.handleScreenVideo)
			pr.Get("/devices/{id}/screen-preview", s.handleGetScreenPreview)
			pr.Get("/devices/{id}/screen-preview/image", s.handleScreenPreviewImage)
			pr.Post("/devices/{id}/push-update", s.handlePushDeviceUpdate)
			pr.Post("/devices/{id}/tools/run", s.handleRunDeviceTool)
			pr.Post("/devices/{id}/tool-calls/run", s.handleRunDeviceTool)
			pr.Get("/devices/{id}/input-control", s.handleGetInputControl)
			pr.Post("/devices/{id}/input-control/grant", s.handleGrantInputControl)
			pr.Post("/devices/{id}/input-control/revoke", s.handleRevokeInputControl)
			pr.Post("/devices/{id}/input-control/run", s.handleRunInputControl)
			pr.Post("/devices/{id}/computer-use/plan", s.handleDesktopPlan)
			pr.Post("/devices/{id}/computer-use/confirm", s.handleDesktopConfirm)
			pr.Get("/tool-calls/{callID}", s.handleGetToolCall)
			pr.Post("/tool-calls/{callID}/cancel", s.handleCancelToolCall)
			pr.Get("/alerts/config", s.handleGetAlertConfig)
			pr.Put("/alerts/config", s.handleSaveAlertConfig)
			pr.Post("/alerts/test", s.handleTestAlert)
			pr.Get("/alerts/events", s.handleListAlertEvents)
			pr.Get("/system/maintenance", s.handleGetMaintenance)
			pr.Get("/system/execution", s.handleExecutionSettings)
			pr.Put("/system/execution", s.handleExecutionSettings)
			pr.Delete("/system/execution", s.handleExecutionSettings)
			pr.Put("/system/maintenance", s.handleSaveMaintenance)
			pr.Post("/system/backup", s.handleRunBackupNow)
			pr.Post("/system/cleanup-audit", s.handleCleanupAuditNow)
			pr.Get("/system/backup/download/{file}", s.handleDownloadBackup)

			// Signed agent release management (admin) and fleet-wide push.
			pr.Get("/agent/releases", s.handleListReleases)
			pr.Post("/agent/publish", s.handlePublishAgent)
			pr.Post("/agent/auto-build", s.handleAutoBuildAgent)
			pr.Post("/agent/signing-key", s.handleCreateSigningKey)
			pr.Post("/agent/push-update", s.handlePushUpdateAll)
			pr.Post("/agent/releases/activate", s.handleActivateAgentRelease)

			pr.Get("/sessions", s.handleListSessions)
			pr.Post("/sessions", s.handleCreateSession)
			pr.Get("/sessions/{id}", s.handleGetSession)
			// Sandbox-generated deliverables live in the bind-mounted workspace directory;
			// stream them directly from the host without touching the container.
			pr.Get("/sessions/{id}/sandbox-file", s.handleSandboxFileDownload)
			pr.Get("/chat/input-prefs", s.handleChatInputPrefs)
			pr.Put("/chat/input-prefs", s.handleChatInputPrefs)
			pr.Delete("/sessions/{id}/pending-inputs/{inputID}", s.handleCancelPendingInput)
			pr.Delete("/sessions/{id}/pending-inputs", s.handleClearPendingInputs)
			pr.Post("/sessions/{id}/pending-inputs/clear", s.handleClearPendingInputs)
			pr.Patch("/sessions/{id}/agent-config", s.handleUpdateSessionAgentConfig)
			pr.Post("/sessions/{id}/agent-config", s.handleUpdateSessionAgentConfig)
			pr.Delete("/sessions/{id}", s.handleDeleteSession)
			pr.Post("/attachments", s.handleUploadAttachment)
			pr.Get("/attachments/{id}", s.handleDownloadAttachment)
			pr.Get("/monitor", s.handleMonitor)
			pr.Post("/monitor", s.handleMonitor)
			pr.Get("/schedules", s.handleSchedules)
			pr.Post("/schedules", s.handleSchedules)
			pr.Get("/tasks", s.handleTasks)
			pr.Get("/weixin", s.handleWeixin)
			pr.Get("/weixin/projects", s.handleWeixinProjects)
			pr.Post("/weixin", s.handleWeixin)
			pr.Get("/notifications", s.handleNotifications)
			pr.Post("/notifications", s.handleNotifications)
			pr.Post("/tasks", s.handleTasks)
			pr.Post("/sessions/{id}/messages", s.handlePostMessage)
			pr.Post("/sessions/{id}/tool-run", s.handleToolRun)
			pr.Post("/sessions/{id}/stop", s.handleStopTurn)
			pr.Post("/sessions/{id}/calls/{callID}/cancel", s.handleCancelCall)
			pr.Get("/sessions/{id}/events", s.handleSessionSSE)

			pr.Get("/approvals", s.handleListApprovals)
			pr.Post("/approvals/{id}/decide", s.handleDecideApproval)

			pr.Get("/audit", s.handleListAudit)
		})
	})

	// Serve embedded SPA static assets with fallback to index.html.
	if s.spaFS != nil {
		fileServer := http.FileServer(http.FS(s.spaFS))
		r.NotFound(func(w http.ResponseWriter, req *http.Request) {
			if strings.HasPrefix(req.URL.Path, "/api/") || strings.HasPrefix(req.URL.Path, "/ws/") {
				writeError(w, http.StatusNotFound, "not found")
				return
			}
			clean := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(req.URL.Path)), "/")
			if clean == "" {
				clean = "index.html"
			}
			if _, err := fs.Stat(s.spaFS, clean); err == nil {
				if strings.HasSuffix(clean, "sw.js") || strings.HasSuffix(clean, "index.html") || strings.HasSuffix(clean, "manifest.webmanifest") {
					w.Header().Set("Cache-Control", "no-cache")
				} else if strings.HasPrefix(clean, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				fileServer.ServeHTTP(w, req)
				return
			}
			indexBytes, err := fs.ReadFile(s.spaFS, "index.html")
			if err != nil {
				writeError(w, http.StatusNotFound, "frontend not built")
				return
			}
			w.Header().Set("Cache-Control", "no-cache")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(indexBytes)
		})
	}

	return r
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && s.originAllowed(origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, OPTIONS")
			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) originAllowed(origin string) bool {
	for _, o := range s.cfg.CORSOrigins {
		if o == "*" || strings.EqualFold(o, origin) {
			return true
		}
	}
	return false
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := extractBearer(r.Header.Get("Authorization"))
		if token == "" {
			if ck, err := r.Cookie(sessionCookieName); err == nil {
				token = ck.Value
			}
		}
		if token == "" {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		hash := auth.HashToken(token)
		u, _, err := s.store.GetUserBySessionTokenHash(r.Context(), hash, time.Now().UnixMilli())
		if err != nil {
			writeError(w, http.StatusUnauthorized, "invalid or expired session")
			return
		}
		ctx := context.WithValue(r.Context(), ctxUserKey, u)
		ctx = context.WithValue(ctx, ctxSessionHashKey, hash)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func currentUser(r *http.Request) *store.User {
	u, _ := r.Context().Value(ctxUserKey).(*store.User)
	return u
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string, exp time.Time) {
	secure := s.cfg.BehindHTTPSProxy || r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		Expires:  exp,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
	})
}

func (s *Server) publicBaseURL(r *http.Request) string {
	if s.cfg.PublicURL != "" && s.cfg.PublicURL != "http://127.0.0.1:8080" {
		return s.cfg.PublicURL
	}
	scheme := "http"
	if s.cfg.BehindHTTPSProxy || r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// ---------- Meta & Auth Handlers ----------

func (s *Server) handleMeta(w http.ResponseWriter, r *http.Request) {
	cnt, _ := s.store.CountUsers(r.Context())
	llmConfigured := s.cfg.LLMConfigured()
	llmModel := s.cfg.OpenAIModel
	if mp, err := s.store.GetDefaultModelProfile(r.Context()); err == nil && mp != nil {
		llmConfigured = true
		llmModel = mp.Model
	}
	_, exeErr := os.Stat(s.agentExePath())
	skills, _ := s.store.ListEnabledAgentSkills(r.Context())
	mcpSrvs, _ := s.store.ListEnabledMCPServers(r.Context())
	memCfg, _ := s.store.GetMemoryConfig(r.Context())
	memEnabled := memCfg != nil && memCfg.Enabled && memCfg.BaseURL != ""
	writeJSON(w, http.StatusOK, map[string]any{
		"version":             s.version,
		"protocol_version":    proto.ProtocolVersion,
		"llm_configured":      llmConfigured,
		"llm_model":           llmModel,
		"allow_registration":  s.cfg.AllowRegistration || cnt == 0,
		"needs_bootstrap":     cnt == 0,
		"update_pubkey":       s.updatePublicKey(),
		"db_dialect":          s.store.Dialect(),
		"installer_available": exeErr == nil,
		"skills_count":        len(skills),
		"mcp_count":           len(mcpSrvs),
		"memory_enabled":      memEnabled,
		"freehand":            s.coord.FreeHandStatus(r.Context()),
	})
}

func (s *Server) agentExePath() string {
	return filepath.Join(s.cfg.AgentUpdateDir, "agentd-windows-amd64.exe")
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	cnt, err := s.store.CountUsers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if cnt > 0 && !s.cfg.AllowRegistration {
		writeError(w, http.StatusForbidden, "public registration is disabled; ask an admin to create your account")
		return
	}
	var req struct {
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		Password    string `json:"password"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Username = strings.TrimSpace(strings.ToLower(req.Username))
	if len(req.Username) < 2 || len(req.Username) > 48 {
		writeError(w, http.StatusBadRequest, "username must be 2-48 characters")
		return
	}
	if len(req.Password) < 6 {
		writeError(w, http.StatusBadRequest, "password must be at least 6 characters")
		return
	}
	if strings.TrimSpace(req.DisplayName) == "" {
		req.DisplayName = req.Username
	}
	pwHash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "hash password failed")
		return
	}
	role := "user"
	if cnt == 0 {
		role = "admin"
	}
	u := &store.User{
		ID:           auth.NewID("usr"),
		Username:     req.Username,
		DisplayName:  strings.TrimSpace(req.DisplayName),
		PasswordHash: pwHash,
		Role:         role,
		CreatedAt:    time.Now().UnixMilli(),
	}
	if err := s.store.CreateUser(r.Context(), u); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "username already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.issueSessionResponse(w, r, u, http.StatusCreated)
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
		TOTPCode string `json:"totp_code"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	u, err := s.store.GetUserByUsername(r.Context(), req.Username)
	if err != nil || !auth.CheckPassword(u.PasswordHash, req.Password) {
		writeError(w, http.StatusUnauthorized, "invalid username or password")
		return
	}
	if u.TOTPEnabled {
		if strings.TrimSpace(req.TOTPCode) == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error":        "totp code required",
				"mfa_required": true,
			})
			return
		}
		if !auth.VerifyTOTP(u.TOTPSecret, req.TOTPCode, time.Now()) {
			writeError(w, http.StatusUnauthorized, "invalid 2FA code")
			return
		}
	}
	s.issueSessionResponse(w, r, u, http.StatusOK)
}

func (s *Server) issueSessionResponse(w http.ResponseWriter, r *http.Request, u *store.User, status int) {
	plain, hash, err := auth.RandomToken("ra_sess_")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	exp := time.Now().Add(s.cfg.SessionTTL)
	if err := s.store.CreateUserSession(r.Context(), &store.UserSession{
		ID:        auth.NewID("sess"),
		UserID:    u.ID,
		TokenHash: hash,
		UserAgent: truncate(r.UserAgent(), 200),
		ExpiresAt: exp.UnixMilli(),
		CreatedAt: time.Now().UnixMilli(),
	}); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.setSessionCookie(w, r, plain, exp)
	writeJSON(w, status, map[string]any{
		"user":       u,
		"token":      plain,
		"expires_at": exp.UnixMilli(),
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if hash, ok := r.Context().Value(ctxSessionHashKey).(string); ok && hash != "" {
		_ = s.store.DeleteUserSession(r.Context(), hash)
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, currentUser(r))
}

func (s *Server) handleMFASetup(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	secret, err := auth.GenerateTOTPSecret()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if err := s.store.UpdateUserTOTP(r.Context(), u.ID, secret, false); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"secret": secret,
		"uri":    auth.TOTPUri("RemoteAgent", u.Username, secret),
	})
}

func (s *Server) handleMFAEnable(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var req struct {
		Code string `json:"code"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if u.TOTPSecret == "" {
		writeError(w, http.StatusBadRequest, "call /auth/mfa/setup first")
		return
	}
	if !auth.VerifyTOTP(u.TOTPSecret, req.Code, time.Now()) {
		writeError(w, http.StatusBadRequest, "invalid TOTP code")
		return
	}
	if err := s.store.UpdateUserTOTP(r.Context(), u.ID, u.TOTPSecret, true); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"totp_enabled": true})
}

func (s *Server) handleMFADisable(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	var req struct {
		Code string `json:"code"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if u.TOTPEnabled && !auth.VerifyTOTP(u.TOTPSecret, req.Code, time.Now()) {
		writeError(w, http.StatusBadRequest, "invalid TOTP code")
		return
	}
	if err := s.store.UpdateUserTOTP(r.Context(), u.ID, "", false); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"totp_enabled": false})
}

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.store.ListUsers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, users)
}

func (s *Server) handleAdminCreateUser(w http.ResponseWriter, r *http.Request) {
	if currentUser(r).Role != "admin" {
		writeError(w, http.StatusForbidden, "admin role required")
		return
	}
	var req struct {
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
		Password    string `json:"password"`
		Role        string `json:"role"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Username = strings.TrimSpace(strings.ToLower(req.Username))
	if len(req.Username) < 2 || len(req.Password) < 6 {
		writeError(w, http.StatusBadRequest, "invalid username or password (<6 chars)")
		return
	}
	if req.Role != "admin" {
		req.Role = "user"
	}
	if strings.TrimSpace(req.DisplayName) == "" {
		req.DisplayName = req.Username
	}
	pwHash, err := auth.HashPassword(req.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	u := &store.User{
		ID:           auth.NewID("usr"),
		Username:     req.Username,
		DisplayName:  strings.TrimSpace(req.DisplayName),
		PasswordHash: pwHash,
		Role:         req.Role,
	}
	if err := s.store.CreateUser(r.Context(), u); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "username already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, u)
}

// ---------- Pairing & Devices ----------

func (s *Server) handleCreatePairCode(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DeviceName   string   `json:"device_name"`
		AllowedRoots []string `json:"allowed_roots"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.DeviceName) == "" {
		req.DeviceName = "Windows PC"
	}
	roots := cleanRoots(req.AllowedRoots)
	// Default to allowing all folders/drives ("*") when adding a device.
	if len(roots) == 0 {
		roots = []string{"*"}
	}
	code, hash, err := auth.GeneratePairingCode()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	ttl := time.Duration(s.cfg.PairingTTLSec) * time.Second
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	exp := time.Now().Add(ttl)
	expMS := exp.UnixMilli()
	if err := s.store.CreatePairingCode(r.Context(), &store.PairingCode{
		CodeHash:     hash,
		OwnerID:      currentUser(r).ID,
		DeviceName:   strings.TrimSpace(req.DeviceName),
		AllowedRoots: roots,
		ExpiresAt:    expMS,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	baseURL := s.publicBaseURL(r)
	cmd := fmt.Sprintf(`.\agentd.exe pair --server %s --code %s`, baseURL, code)
	if !(len(roots) == 1 && roots[0] == "*") {
		for _, rt := range roots {
			cmd += fmt.Sprintf(` --root "%s"`, strings.ReplaceAll(rt, `\`, `/`))
		}
	}
	rootsCSV := strings.Join(roots, ",")
	sig := auth.SignPairDownload(s.cfg.SecretKey, code, req.DeviceName, rootsCSV, expMS)
	q := url.Values{}
	q.Set("code", code)
	q.Set("name", strings.TrimSpace(req.DeviceName))
	q.Set("roots", rootsCSV)
	q.Set("exp", strconv.FormatInt(expMS, 10))
	q.Set("sig", sig)
	dlURL := baseURL + "/api/v1/devices/pair-download?" + q.Encode()
	_, exeErr := os.Stat(s.agentExePath())
	writeJSON(w, http.StatusCreated, map[string]any{
		"code":                code,
		"expires_at":          expMS,
		"server_url":          baseURL,
		"pair_command":        cmd,
		"device_name":         req.DeviceName,
		"allowed_roots":       roots,
		"download_url":        dlURL,
		"download_ps1_url":    dlURL + "&format=ps1",
		"installer_available": exeErr == nil,
	})
}

// handlePairDownload streams a pre-configured single Windows installer exe
// (agentd-windows-amd64.exe + RA_PAIR1 embedded trailer) or a PowerShell script.
func (s *Server) handlePairDownload(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	code := strings.ToUpper(strings.TrimSpace(q.Get("code")))
	name := strings.TrimSpace(q.Get("name"))
	rootsCSV := strings.TrimSpace(q.Get("roots"))
	expMS, _ := strconv.ParseInt(q.Get("exp"), 10, 64)
	sig := strings.TrimSpace(q.Get("sig"))
	if !auth.VerifyPairDownload(s.cfg.SecretKey, sig, code, name, rootsCSV, expMS, time.Now().UnixMilli()) {
		writeError(w, http.StatusForbidden, "invalid or expired download signature")
		return
	}
	if !s.store.PairingCodeValid(r.Context(), auth.HashToken(code), time.Now().UnixMilli()) {
		writeError(w, http.StatusGone, "pairing code has already been used or expired")
		return
	}
	var roots []string
	for _, rt := range strings.Split(rootsCSV, ",") {
		if rt = strings.TrimSpace(rt); rt != "" {
			roots = append(roots, rt)
		}
	}
	if len(roots) == 0 {
		roots = []string{"*"}
	}
	baseURL := s.publicBaseURL(r)

	if q.Get("format") == "ps1" {
		rootArgs := ""
		if !(len(roots) == 1 && roots[0] == "*") {
			for _, rt := range roots {
				rootArgs += fmt.Sprintf(` --root "%s"`, strings.ReplaceAll(rt, `\`, `/`))
			}
		}
		script := fmt.Sprintf(`# Remote Agent one-click Windows installer
$ErrorActionPreference = 'Stop'
$dest = Join-Path $env:LOCALAPPDATA 'Programs\remote-agent'
New-Item -ItemType Directory -Force -Path $dest | Out-Null
$exe = Join-Path $dest 'agentd.exe'
Invoke-WebRequest -Uri '%s/api/v1/agent/download/agentd-windows-amd64.exe' -OutFile $exe
$userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
if ($userPath -notlike "*$dest*") {
  [Environment]::SetEnvironmentVariable('Path', ($userPath.TrimEnd(';') + ';' + $dest).TrimStart(';'), 'User')
}
& $exe pair --server '%s' --code '%s' --name '%s'%s
& $exe install-autostart
Start-Process -FilePath (Join-Path $dest 'launch-silent.vbs')
Write-Host 'Remote Agent installed, added to PATH, paired, and running silently!' -ForegroundColor Green
`, baseURL, baseURL, code, strings.ReplaceAll(name, `'`, `''`), rootArgs)
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="install-remote-agent-%s.ps1"`, code))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(script))
		return
	}

	exePath := s.agentExePath()
	f, err := os.Open(exePath)
	if err != nil {
		writeError(w, http.StatusNotFound, "agentd-windows-amd64.exe not uploaded to server update dir")
		return
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	trailer, err := bootstrap.EncodeTrailer(bootstrap.EmbeddedConfig{
		ServerURL:    baseURL,
		Code:         code,
		DeviceName:   name,
		AllowedRoots: roots,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	totalSize := stat.Size() + int64(len(trailer))
	w.Header().Set("Content-Type", "application/vnd.microsoft.portable-executable")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="remote-agent-setup-%s.exe"`, code))
	w.Header().Set("Content-Length", strconv.FormatInt(totalSize, 10))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
	_, _ = w.Write(trailer)
}

func (s *Server) handlePairDevice(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Code         string   `json:"code"`
		Name         string   `json:"name"`
		Hostname     string   `json:"hostname"`
		OS           string   `json:"os"`
		Arch         string   `json:"arch"`
		Version      string   `json:"version"`
		Shell        string   `json:"shell"`
		AllowedRoots []string `json:"allowed_roots"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	code := strings.ToUpper(strings.TrimSpace(req.Code))
	if len(code) != 6 {
		writeError(w, http.StatusBadRequest, "pairing code must be 6 characters")
		return
	}
	plainToken, tokenHash, err := auth.RandomToken("ra_dev_")
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	d := &store.Device{
		ID:           auth.NewID("dev"),
		Name:         strings.TrimSpace(req.Name),
		Hostname:     req.Hostname,
		OS:           req.OS,
		Arch:         req.Arch,
		Version:      req.Version,
		Shell:        req.Shell,
		TokenHash:    tokenHash,
		AllowedRoots: cleanRoots(req.AllowedRoots),
		Policy:       proto.DefaultDevicePolicy(),
	}
	if err := s.store.ConsumePairingCode(r.Context(), auth.HashToken(code), time.Now().UnixMilli(), d); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusUnauthorized, "invalid, used, or expired pairing code")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if len(d.AllowedRoots) == 0 {
		d.AllowedRoots = []string{"*"}
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"device_id":     d.ID,
		"device_name":   d.Name,
		"device_token":  plainToken,
		"allowed_roots": d.AllowedRoots,
		"policy":        d.Policy,
		"update_pubkey": s.updatePublicKey(),
	})
}

func (s *Server) handleAgentWS(w http.ResponseWriter, r *http.Request) {
	token := extractBearer(r.Header.Get("Authorization"))
	if token == "" {
		token = r.URL.Query().Get("token")
	}
	if token == "" {
		writeError(w, http.StatusUnauthorized, "missing device token")
		return
	}
	device, err := s.store.GetDeviceByTokenHash(r.Context(), auth.HashToken(token))
	if err != nil {
		writeError(w, http.StatusUnauthorized, "invalid or revoked device token")
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true, // Authenticated via Bearer device_token, not ambient cookies.
	})
	if err != nil {
		s.logger.Warn("websocket accept failed", "device_id", device.ID, "err", err)
		return
	}
	s.hub.ServeConn(r.Context(), device, conn)
}

func (s *Server) handleListDevices(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListDevicesForUser(r.Context(), currentUser(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for i := range list {
		if s.hub.IsOnline(list[i].ID) {
			list[i].Status = "online"
			list[i].Capabilities = s.hub.Capabilities(list[i].ID)
		} else if list[i].RevokedAt == 0 && list[i].Status != "online" {
			list[i].Status = "offline"
		}
	}
	if list == nil {
		list = []store.Device{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleGetDevice(w http.ResponseWriter, r *http.Request) {
	d, role, ok := s.loadDeviceWithRole(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	d.MyRole = role
	if s.hub.IsOnline(d.ID) {
		d.Status = "online"
		d.Capabilities = s.hub.Capabilities(d.ID)
	} else if d.RevokedAt == 0 && d.Status != "online" {
		d.Status = "offline"
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) handleUpdateDevice(w http.ResponseWriter, r *http.Request) {
	d, role, ok := s.loadDeviceWithRole(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if !role.CanManage() {
		writeError(w, http.StatusForbidden, "owner role required to modify device settings")
		return
	}
	var req struct {
		Name         *string             `json:"name"`
		AllowedRoots []string            `json:"allowed_roots"`
		Policy       *proto.DevicePolicy `json:"policy"`
		GroupName    *string             `json:"group_name"`
		Tags         *[]string           `json:"tags"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	name := d.Name
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		name = strings.TrimSpace(*req.Name)
	}
	roots := d.AllowedRoots
	if req.AllowedRoots != nil {
		roots = cleanRoots(req.AllowedRoots)
	}
	policy := d.Policy
	if req.Policy != nil {
		policy = req.Policy.Normalize()
		if policy.AgentCenterOwner != d.Policy.AgentCenterOwner && (currentUser(r).ID != d.OwnerID || policy.AgentCenterOwner != "" && policy.AgentCenterOwner != d.OwnerID) {
			writeError(w, http.StatusForbidden, "仅设备所有者可授权 Agent 中心")
			return
		}
	}
	if policy.TerminalOwner != "" && (!policy.FullControl || len(roots) != 1 || roots[0] != "*") {
		if d.Policy.TerminalOwner == "" {
			writeError(w, http.StatusForbidden, "受限设备无法授权原始终端")
			return
		}
		policy.TerminalOwner = ""
	}
	if !policy.AllowRemoteInput {
		policy.UnattendedInputOwner = ""
	}
	var audits []*store.ToolCallRecord
	addPolicyAudit := func(tool string, enabled bool) {
		now := time.Now().UnixMilli()
		args, _ := json.Marshal(map[string]bool{"enabled": enabled})
		audit := &store.ToolCallRecord{ID: auth.NewID("call"), DeviceID: d.ID, UserID: d.OwnerID,
			Tool: tool, RiskLevel: proto.RiskCritical, Args: args, Status: proto.CallStatusSucceeded,
			StartedAt: now, FinishedAt: now, CreatedAt: now}
		audit.ArgsHash, _ = proto.ComputeArgsHash(audit.ID, d.ID, audit.Tool, args)
		audits = append(audits, audit)
	}
	unattendedChanged := policy.UnattendedInputOwner != d.Policy.UnattendedInputOwner
	if unattendedChanged {
		if currentUser(r).ID != d.OwnerID || policy.UnattendedInputOwner != "" && policy.UnattendedInputOwner != d.OwnerID {
			writeError(w, http.StatusForbidden, "仅设备所有者可为本人设置无人值守键鼠控制")
			return
		}
		addPolicyAudit("input.unattended.policy", policy.UnattendedInputOwner != "")
	}
	if policy.TerminalOwner != d.Policy.TerminalOwner {
		if currentUser(r).ID != d.OwnerID || policy.TerminalOwner != "" && policy.TerminalOwner != d.OwnerID {
			writeError(w, http.StatusForbidden, "仅设备所有者可变更终端授权")
			return
		}
		addPolicyAudit("terminal.policy", policy.TerminalOwner != "")
	}
	if err := s.store.UpdateDeviceConfig(r.Context(), d, name, roots, policy, audits...); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "设备策略已变化，请刷新后重试")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_ = s.hub.PushPolicy(r.Context(), d.ID, roots, policy)
	if (!policy.AllowRemoteInput || unattendedChanged || policy.RequireLocalHighRisk != d.Policy.RequireLocalHighRisk) && s.hub.GetInputGrant(d.ID) != nil {
		s.hub.RevokeInputControl(r.Context(), d.ID, "policy", "remote input policy changed")
	}
	d.Name = name
	d.AllowedRoots = roots
	d.Policy = policy
	if req.GroupName != nil || req.Tags != nil {
		gname := d.GroupName
		if req.GroupName != nil {
			gname = *req.GroupName
		}
		tags := d.Tags
		if req.Tags != nil {
			tags = *req.Tags
		}
		if err := s.store.SetDeviceGroupTags(r.Context(), d.ID, gname, tags); err == nil {
			updated, _ := s.store.GetDeviceByID(r.Context(), d.ID)
			if updated != nil {
				d.GroupName = updated.GroupName
				d.Tags = updated.Tags
			}
		}
	}
	d.MyRole = role
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) handleRevokeDevice(w http.ResponseWriter, r *http.Request) {
	d, role, ok := s.loadDeviceWithRole(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if !role.CanManage() {
		writeError(w, http.StatusForbidden, "owner role required to revoke device")
		return
	}
	if err := s.store.RevokeDevice(r.Context(), d.ID, time.Now().UnixMilli()); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.hub.RevokeDevice(r.Context(), d.ID, "revoked by owner")
	s.broker.BroadcastUsers("device_status", map[string]any{
		"device_id": d.ID,
		"status":    "revoked",
	})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleListGrants(w http.ResponseWriter, r *http.Request) {
	d, role, ok := s.loadDeviceWithRole(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if !role.CanManage() {
		writeError(w, http.StatusForbidden, "owner role required")
		return
	}
	grants, err := s.store.ListDeviceGrants(r.Context(), d.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if grants == nil {
		grants = []store.DeviceGrant{}
	}
	writeJSON(w, http.StatusOK, grants)
}

func (s *Server) handleUpsertGrant(w http.ResponseWriter, r *http.Request) {
	d, role, ok := s.loadDeviceWithRole(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if !role.CanManage() {
		writeError(w, http.StatusForbidden, "owner role required")
		return
	}
	var req struct {
		Username string `json:"username"`
		UserID   string `json:"user_id"`
		Role     string `json:"role"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	grantRole, valid := proto.ParseDeviceRole(req.Role)
	if !valid {
		writeError(w, http.StatusBadRequest, "role must be viewer, operator, or owner")
		return
	}
	var target *store.User
	var err error
	if req.UserID != "" {
		target, err = s.store.GetUserByID(r.Context(), req.UserID)
	} else {
		target, err = s.store.GetUserByUsername(r.Context(), req.Username)
	}
	if err != nil {
		writeError(w, http.StatusNotFound, "target user not found")
		return
	}
	g := &store.DeviceGrant{
		DeviceID:    d.ID,
		UserID:      target.ID,
		Username:    target.Username,
		DisplayName: target.DisplayName,
		Role:        grantRole,
		GrantedBy:   currentUser(r).ID,
	}
	if err := s.store.UpsertDeviceGrant(r.Context(), g); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, g)
}

func (s *Server) handleDeleteGrant(w http.ResponseWriter, r *http.Request) {
	d, role, ok := s.loadDeviceWithRole(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if !role.CanManage() {
		writeError(w, http.StatusForbidden, "owner role required")
		return
	}
	if err := s.store.DeleteDeviceGrant(r.Context(), d.ID, chi.URLParam(r, "userID")); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---------- Sessions, Messages, Tool Calls & SSE ----------

type sessionListItem struct {
	store.ChatSession
	Running bool `json:"running"`
}

func (s *Server) handleListSessions(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListChatSessions(r.Context(), currentUser(r).ID, r.URL.Query().Get("device_id"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]sessionListItem, 0, len(list))
	for _, cs := range list {
		out = append(out, sessionListItem{ChatSession: cs, Running: s.coord.TurnActive(cs.ID)})
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 32768)
	var req struct {
		Project     *store.Project `json:"project"`
		Clone       string         `json:"clone"`
		DeviceID    string         `json:"device_id"`
		Title       string         `json:"title"`
		AgentEngine string         `json:"agent_engine"`
		BashTarget  string         `json:"bash_target"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	d, role, ok := s.loadDeviceWithRole(w, r, req.DeviceID)
	if !ok {
		return
	}
	agentEngine, bashTarget := strings.TrimSpace(req.AgentEngine), strings.TrimSpace(req.BashTarget)
	if agentEngine != "" && agentEngine != agent.EngineFreeHand && agentEngine != agent.EngineClassic {
		writeError(w, 400, "agent_engine 必须是 freehand 或 classic")
		return
	}
	if bashTarget != "" && bashTarget != agent.TargetDevice && bashTarget != agent.TargetSandbox {
		writeError(w, 400, "bash_target 必须是 device 或 sandbox")
		return
	}
	if req.Clone != "" {
		source, err := s.store.GetChatSession(r.Context(), req.Clone)
		if err != nil || source.UserID != currentUser(r).ID || source.DeviceID != d.ID || source.Project == nil {
			writeError(w, 403, "项目不可用")
			return
		}
		req.Project = source.Project
	} else if req.Project != nil {
		req.Project.ID = auth.NewID("project")
	}
	if agentEngine == agent.EngineFreeHand && !s.cfg.FreeHandEnabled {
		writeError(w, 400, "当前会话或配置不支持 FreeHand 引擎")
		return
	}
	if req.Project != nil && agentEngine == "" {
		agentEngine = agent.EngineClassic
	}
	if p := req.Project; p != nil {
		if !role.CanOperate() {
			writeError(w, 403, "需要设备操作权限")
			return
		}
		if !p.Valid(d) {
			writeError(w, 400, "请检查授权目录、项目名称、环境引用及配置大小")
			return
		}
		m, err := s.coord.ResolveModel(r.Context(), p.Model)
		if err != nil || m == nil || m.ProfileID != p.Model {
			writeError(w, 400, "请选择可用模型")
			return
		}
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = "会话 · " + d.Name
	}
	cs := &store.ChatSession{
		ID: auth.NewID("chat"), Project: req.Project,
		UserID:      currentUser(r).ID,
		DeviceID:    d.ID,
		Title:       title,
		AgentEngine: agentEngine,
		BashTarget:  bashTarget,
	}
	if err := s.store.CreateChatSession(r.Context(), cs); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, cs)
}

func (s *Server) handleDeleteSession(w http.ResponseWriter, r *http.Request) {
	cs, _, _, ok := s.loadSessionAccess(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	_, finish := s.coord.BeginTurn(cs.ID)
	if finish == nil {
		writeError(w, 409, "请先停止当前任务")
		return
	}
	defer finish()
	if err := s.store.DeleteChatSession(r.Context(), cs.ID); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.coord.CleanupFreeHandSession(cs.ID)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handlePostMessage(w http.ResponseWriter, r *http.Request) {
	cs, d, role, ok := s.loadSessionAccess(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if !role.CanOperate() {
		writeError(w, http.StatusForbidden, "operator role required to send instructions")
		return
	}
	var req struct {
		Content       string                           `json:"content"`
		Resume        string                           `json:"resume_from"`
		Backup        *struct{ ID, URL, Model string } `json:"authorized_backup"`
		ModelID       string                           `json:"model_id"`
		AttachmentIDs []string                         `json:"attachment_ids"`
		AgentEngine   string                           `json:"agent_engine"`
		BashTarget    string                           `json:"bash_target"`
		Mode          string                           `json:"mode"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024*1024)
	defer r.Body.Close()
	if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if cs.Project != nil {
		if !cs.Project.Valid(d) {
			writeError(w, 403, "项目目录授权失效")
			return
		}
		req.ModelID = cs.Project.Model
	}
	content := strings.TrimSpace(req.Content)
	if len(req.AttachmentIDs) > maxMessageFiles {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("一次最多发送 %d 个附件", maxMessageFiles))
		return
	}
	route := agent.Route{Resume: req.Resume != ""}
	if route.Resume && (content != "" || len(req.AttachmentIDs) > 0 || len(req.Resume) > 128) {
		writeError(w, 400, "继续时仅允许指定断点和模型")
		return
	}
	if req.Backup != nil || route.Resume {
		primary, err := s.coord.ResolveModel(r.Context(), req.ModelID)
		if err != nil || primary == nil {
			writeError(w, 400, "请选择有效模型")
			return
		}
		route.Primary = primary
		if b := req.Backup; b != nil {
			if strings.TrimSpace(b.ID) == "" || len(b.ID) > 128 {
				writeError(w, 400, "备用模型无效")
				return
			}
			backup, err := s.coord.ResolveModel(r.Context(), b.ID)
			if err != nil || backup == nil || backup.ProfileID == primary.ProfileID || backup.BaseURL != strings.TrimRight(b.URL, "/") || backup.Model != b.Model {
				writeError(w, 400, "备用模型授权不匹配，请重新选择")
				return
			}
			route.Backup = backup
		}
	}
	if !route.Resume && content == "" && len(req.AttachmentIDs) == 0 {
		writeError(w, http.StatusBadRequest, "content or attachments cannot be empty")
		return
	}
	user := currentUser(r)
	var atts []store.Attachment
	if len(req.AttachmentIDs) > 0 {
		found, err := s.store.GetAttachmentsByIDs(r.Context(), req.AttachmentIDs)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		byID := make(map[string]store.Attachment, len(found))
		for _, a := range found {
			byID[a.ID] = a
		}
		// Preserve the exact order sent by the client.
		for _, id := range req.AttachmentIDs {
			a, ok := byID[strings.TrimSpace(id)]
			if !ok {
				writeError(w, http.StatusBadRequest, "存在无效的附件 ID")
				return
			}
			if a.UserID != user.ID {
				writeError(w, http.StatusForbidden, "只能发送自己上传的附件")
				return
			}
			atts = append(atts, a)
		}
	}

	// Pre-extract text on the server in-memory for this turn's LLM context (keep DB UI preview short).
	for i := range atts {
		if atts[i].Kind == "file" {
			if raw, err := os.ReadFile(atts[i].StoragePath); err == nil {
				if isLikelyText(atts[i].Name, atts[i].MIME, raw) {
					atts[i].TextPreview = buildTextPreview(raw, 120*1024)
				}
			}
		}
	}
	// While a web-started turn is running, accept live steering or queueing instead
	// of rejecting with 409. Non-web runs (WeChat/tasks) keep strict single-run lock.
	if active, chain := s.coord.SessionTurnState(cs.ID); active {
		if !chain || route.Resume {
			writeError(w, http.StatusConflict, "当前会话正在执行，请先停止")
			return
		}
		mode := strings.TrimSpace(req.Mode)
		if mode == "" {
			mode = s.loadChatInputMode(r.Context(), user.ID)
		}
		if mode != agent.LiveInputSteer && mode != agent.LiveInputQueue {
			writeError(w, http.StatusBadRequest, "mode 必须是 steer（引导当前对话）或 queue（排队模式）")
			return
		}
		if cs.Project != nil {
			req.ModelID = cs.Project.Model
		}
		_ = s.store.BindAttachmentsToMessage(r.Context(), user.ID, req.AttachmentIDs, cs.ID)
		item := &agent.PendingInput{
			Content:       content,
			ModelID:       req.ModelID,
			UserID:        user.ID,
			Username:      user.Username,
			AttachmentIDs: req.AttachmentIDs,
			Attachments:   atts,
		}
		finalMode, enqErr := s.coord.EnqueueLiveInput(cs.ID, item, mode, s.coord.SessionAgentEngine(cs))
		if enqErr != nil {
			if errors.Is(enqErr, agent.ErrTurnNotRunning) {
				// The turn finished between the check and enqueue: fall through to
				// start a normal new turn immediately so the message never strands.
			} else {
				writeError(w, http.StatusTooManyRequests, enqErr.Error())
				return
			}
		} else {
			writeJSON(w, http.StatusAccepted, map[string]any{
				"accepted": true,
				"queued":   true,
				"mode":     finalMode,
				"input_id": item.ID,
			})
			return
		}
	}

	ctx, finish := s.coord.BeginTurn(cs.ID)
	if finish == nil {
		writeError(w, http.StatusConflict, "当前会话正在执行，请先停止")
		return
	}
	cs, err := s.store.GetChatSession(r.Context(), cs.ID)
	if err != nil {
		finish()
		writeError(w, 404, "session not found")
		return
	}
	if route.Resume {
		if s.coord.SessionAgentEngine(cs) != agent.EngineClassic || (req.AgentEngine != "" && req.AgentEngine != agent.EngineClassic) {
			finish()
			writeError(w, 409, "请切回经典多工具引擎后继续")
			return
		}
		history, err := s.store.ListMessages(r.Context(), cs.ID)
		var trace agent.ModelTrace
		if err != nil || len(history) == 0 || history[len(history)-1].ID != req.Resume || json.Unmarshal(history[len(history)-1].Trace, &trace) != nil || !trace.Resume || trace.Owner != user.ID {
			finish()
			writeError(w, 409, "断点已失效或无权继续")
			return
		}
	} else {
		if !s.applySessionAgentConfig(w, r, cs, req.AgentEngine, req.BashTarget) {
			finish()
			return
		}
		_ = s.store.BindAttachmentsToMessage(r.Context(), user.ID, req.AttachmentIDs, cs.ID)
	}

	if !s.coord.StartChainRun(cs.ID, cs.UserID) {
		finish()
		writeError(w, http.StatusConflict, "当前会话正在执行，请先停止")
		return
	}
	go func() {
		defer finish()
		s.coord.RunWebTurnChain(ctx, user, d, cs, content, req.ModelID, atts, route)
	}()
	writeJSON(w, http.StatusAccepted, map[string]bool{"accepted": true})
}

func (s *Server) handleToolRun(w http.ResponseWriter, r *http.Request) {
	cs, d, role, ok := s.loadSessionAccess(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if !role.CanOperate() {
		writeError(w, http.StatusForbidden, "operator role required to execute tools")
		return
	}
	var req struct {
		Tool string          `json:"tool"`
		Args json.RawMessage `json:"args"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if !proto.IsValidTool(req.Tool) {
		writeError(w, http.StatusBadRequest, "unsupported tool")
		return
	}
	if _, err := cs.Project.ToolArgs(d, req.Tool, req.Args); err != nil {
		writeError(w, 400, err.Error())
		return
	}
	user := currentUser(r)
	if req.Tool == proto.ToolProjectRead || req.Tool == proto.ToolProjectChange {
		if cs.Project == nil || cs.UserID != user.ID {
			writeError(w, 403, "project session required")
			return
		}
		rec, err := s.coord.ExecuteTool(r.Context(), user, d, cs.ID, req.Tool, req.Args)
		if err != nil {
			writeError(w, 400, err.Error())
			return
		}
		if rec.Status != proto.CallStatusSucceeded {
			writeError(w, 409, rec.ErrorText)
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, 200, rec.RawOutput)
		return
	}
	go func() {
		_, _ = s.coord.ExecuteTool(context.Background(), user, d, cs.ID, req.Tool, req.Args)
	}()
	writeJSON(w, http.StatusAccepted, map[string]bool{"accepted": true})
}

func (s *Server) handleStopTurn(w http.ResponseWriter, r *http.Request) {
	cs, _, role, ok := s.loadSessionAccess(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if !role.CanOperate() {
		writeError(w, http.StatusForbidden, "operator role required")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"cancelled": s.coord.StopTurn(cs.ID)})
}

func (s *Server) handleCancelCall(w http.ResponseWriter, r *http.Request) {
	_, d, role, ok := s.loadSessionAccess(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if !role.CanOperate() {
		writeError(w, http.StatusForbidden, "operator role required")
		return
	}
	callID := chi.URLParam(r, "callID")
	cancelled := s.coord.CancelCall(callID)
	_ = s.hub.CancelCall(r.Context(), d.ID, callID, "cancelled by "+currentUser(r).Username)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true, "local_cancelled": cancelled})
}

// ---------- Approvals & Audit ----------

func (s *Server) handleListApprovals(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ApprovalsWithTarget(r.Context(), currentUser(r), r.URL.Query().Get("state"), r.URL.Query().Get("target"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if list == nil {
		list = []store.Approval{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleDecideApproval(w http.ResponseWriter, r *http.Request) {
	apID := chi.URLParam(r, "id")
	ap, err := s.store.GetApproval(r.Context(), apID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "approval not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	_, role, ok := s.loadDeviceWithRole(w, r, ap.DeviceID)
	if !ok {
		return
	}
	if !role.CanOperate() {
		writeError(w, http.StatusForbidden, "operator role required to decide approvals")
		return
	}
	var req struct {
		Decision string `json:"decision"` // "approved" | "denied"
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	updated, err := s.coord.ResolveApproval(r.Context(), apID, proto.ApprovalState(req.Decision), currentUser(r).Username, "web")
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "approval already decided or expired")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) handleListAudit(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	list, err := s.store.ListAuditLogs(r.Context(), currentUser(r), store.AuditFilter{
		DeviceID: r.URL.Query().Get("device_id"),
		Status:   r.URL.Query().Get("status"),
		Tool:     r.URL.Query().Get("tool"),
		Limit:    limit,
		Offset:   offset,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if list == nil {
		list = []store.ToolCallRecord{}
	}
	writeJSON(w, http.StatusOK, list)
}

// ---------- Signed Agent Self-Update ----------

func (s *Server) handleAgentLatest(w http.ResponseWriter, r *http.Request) {
	osName := r.URL.Query().Get("os")
	arch := r.URL.Query().Get("arch")
	version := strings.TrimSpace(r.URL.Query().Get("version"))
	if version != "" {
		m, err := s.readManifestVersion(osName, arch, version)
		if err != nil || m == nil {
			writeError(w, http.StatusNotFound, "no update manifest published for requested version")
			return
		}
		b, _ := json.Marshal(m)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(b)
		return
	}
	manifestPath := filepath.Join(s.cfg.AgentUpdateDir, fmt.Sprintf("manifest-%s-%s.json", filepath.Base(osName), filepath.Base(arch)))
	b, err := os.ReadFile(manifestPath)
	if err != nil {
		manifestPath = filepath.Join(s.cfg.AgentUpdateDir, "manifest.json")
		b, err = os.ReadFile(manifestPath)
		if err != nil {
			writeError(w, http.StatusNotFound, "no update manifest published")
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(b)
}

func (s *Server) handleAgentDownload(w http.ResponseWriter, r *http.Request) {
	// Only published platform binary names belong on the public download route.
	name := chi.URLParam(r, "file")
	if !isAgentBinaryName(name) {
		writeError(w, http.StatusNotFound, "file not found")
		return
	}
	full := filepath.Join(s.cfg.AgentUpdateDir, name)
	if info, err := os.Lstat(full); err != nil || !info.Mode().IsRegular() {
		writeError(w, http.StatusNotFound, "file not found")
		return
	}
	http.ServeFile(w, r, full)
}

// ---------- Helpers ----------

func (s *Server) loadDeviceWithRole(w http.ResponseWriter, r *http.Request, deviceID string) (*store.Device, proto.DeviceRole, bool) {
	d, err := s.store.GetDeviceByID(r.Context(), deviceID)
	if err != nil || d.RevokedAt != 0 {
		writeError(w, http.StatusNotFound, "device not found")
		return nil, "", false
	}
	role, ok := s.store.GetUserDeviceRole(r.Context(), currentUser(r), d)
	if !ok {
		writeError(w, http.StatusForbidden, "no access to this device")
		return nil, "", false
	}
	return d, role, true
}

func (s *Server) loadSessionAccess(w http.ResponseWriter, r *http.Request, sessionID string) (*store.ChatSession, *store.Device, proto.DeviceRole, bool) {
	cs, err := s.store.GetChatSession(r.Context(), sessionID)
	if err != nil {
		writeError(w, http.StatusNotFound, "session not found")
		return nil, nil, "", false
	}
	d, role, ok := s.loadDeviceWithRole(w, r, cs.DeviceID)
	if !ok {
		return nil, nil, "", false
	}
	if cs.UserID != currentUser(r).ID && (cs.Project != nil || !role.CanManage()) {
		writeError(w, http.StatusForbidden, "no access to this session")
		return nil, nil, "", false
	}
	return cs, d, role, true
}

func cleanRoots(in []string) []string {
	var out []string
	for _, r := range in {
		if r = strings.TrimSpace(r); r != "" {
			out = append(out, r)
		}
	}
	if out == nil {
		return []string{}
	}
	return out
}

func extractBearer(header string) string {
	if strings.HasPrefix(strings.ToLower(header), "bearer ") {
		return strings.TrimSpace(header[7:])
	}
	return ""
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	defer r.Body.Close()
	dec := json.NewDecoder(io.LimitReader(r.Body, 2*1024*1024))
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}
