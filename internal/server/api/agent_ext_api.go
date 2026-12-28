package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/ethanfly/remote-agent/internal/server/auth"
	"github.com/ethanfly/remote-agent/internal/server/mcp"
	"github.com/ethanfly/remote-agent/internal/server/memory"
	"github.com/ethanfly/remote-agent/internal/store"
)

// ---------- Agent Skills ----------

func (s *Server) handleListSkills(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListAgentSkills(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if list == nil {
		list = []store.AgentSkill{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"skills": list})
}

func (s *Server) handleCreateSkill(w http.ResponseWriter, r *http.Request) {
	if currentUser(r).Role != "admin" {
		writeError(w, http.StatusForbidden, "admin role required to manage skills")
		return
	}
	var req struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Content     string `json:"content"`
		Enabled     *bool  `json:"enabled"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	sk := &store.AgentSkill{
		ID:          auth.NewID("skl"),
		Name:        name,
		Description: strings.TrimSpace(req.Description),
		Content:     req.Content,
		Source:      "manual",
		Enabled:     enabled,
		CreatedBy:   currentUser(r).ID,
	}
	if err := s.store.CreateAgentSkill(r.Context(), sk); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "skill name already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, sk)
}

func (s *Server) handleUpdateSkill(w http.ResponseWriter, r *http.Request) {
	if currentUser(r).Role != "admin" {
		writeError(w, http.StatusForbidden, "admin role required to manage skills")
		return
	}
	id := chi.URLParam(r, "id")
	sk, err := s.store.GetAgentSkill(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "skill not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var req struct {
		Name        *string `json:"name"`
		Description *string `json:"description"`
		Content     *string `json:"content"`
		Enabled     *bool   `json:"enabled"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			writeError(w, http.StatusBadRequest, "name cannot be empty")
			return
		}
		sk.Name = name
	}
	if req.Description != nil {
		sk.Description = strings.TrimSpace(*req.Description)
	}
	if req.Content != nil {
		sk.Content = *req.Content
	}
	if req.Enabled != nil {
		sk.Enabled = *req.Enabled
	}
	if err := s.store.UpdateAgentSkill(r.Context(), sk); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "skill name already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, sk)
}

func (s *Server) handleDeleteSkill(w http.ResponseWriter, r *http.Request) {
	if currentUser(r).Role != "admin" {
		writeError(w, http.StatusForbidden, "admin role required to manage skills")
		return
	}
	if err := s.store.DeleteAgentSkill(r.Context(), chi.URLParam(r, "id")); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "skill not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---------- MCP Servers ----------

func (s *Server) sortedEncryptedMapKeys(enc string) []string {
	if enc == "" {
		return nil
	}
	plain, err := auth.DecryptSecret(s.cfg.SecretKey, enc)
	if err != nil || plain == "" {
		return nil
	}
	var m map[string]string
	if json.Unmarshal([]byte(plain), &m) != nil || len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func (s *Server) decorateMCPServer(srv *store.MCPServer) {
	srv.HasHeaders = srv.HeadersEnc != ""
	srv.HeaderKeys = s.sortedEncryptedMapKeys(srv.HeadersEnc)
	srv.HasEnv = srv.EnvEnc != ""
	srv.EnvKeys = s.sortedEncryptedMapKeys(srv.EnvEnc)
}

func (s *Server) encryptStringMap(m map[string]string) (string, error) {
	clean := make(map[string]string)
	for k, v := range m {
		k = strings.TrimSpace(k)
		if k != "" {
			clean[k] = v
		}
	}
	if len(clean) == 0 {
		return "", nil
	}
	b, err := json.Marshal(clean)
	if err != nil {
		return "", err
	}
	return auth.EncryptSecret(s.cfg.SecretKey, string(b))
}

func normalizeMCPTransport(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "", "http", "streamable_http":
		return "http"
	case "sse":
		return "sse"
	case "stdio":
		return "stdio"
	default:
		return ""
	}
}

func (s *Server) mcpServerToConfig(srv *store.MCPServer, overrideHeaders, overrideEnv map[string]string) mcp.ServerConfig {
	cfg := mcp.ServerConfig{
		ID:        srv.ID,
		Name:      srv.Name,
		Transport: srv.Transport,
		URL:       srv.URL,
		Command:   srv.Command,
		Args:      srv.Args,
		Headers:   map[string]string{},
		Env:       map[string]string{},
	}
	if srv.HeadersEnc != "" {
		if plain, err := auth.DecryptSecret(s.cfg.SecretKey, srv.HeadersEnc); err == nil && plain != "" {
			_ = json.Unmarshal([]byte(plain), &cfg.Headers)
		}
	}
	if srv.EnvEnc != "" {
		if plain, err := auth.DecryptSecret(s.cfg.SecretKey, srv.EnvEnc); err == nil && plain != "" {
			_ = json.Unmarshal([]byte(plain), &cfg.Env)
		}
	}
	for k, v := range overrideHeaders {
		if strings.TrimSpace(k) != "" {
			cfg.Headers[k] = v
		}
	}
	for k, v := range overrideEnv {
		if strings.TrimSpace(k) != "" {
			cfg.Env[k] = v
		}
	}
	return cfg
}

func (s *Server) handleListMCPServers(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListMCPServers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	for i := range list {
		s.decorateMCPServer(&list[i])
	}
	if list == nil {
		list = []store.MCPServer{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": list})
}

func (s *Server) handleCreateMCPServer(w http.ResponseWriter, r *http.Request) {
	if currentUser(r).Role != "admin" {
		writeError(w, http.StatusForbidden, "admin role required to manage MCP servers")
		return
	}
	var req struct {
		Name      string            `json:"name"`
		Transport string            `json:"transport"`
		URL       string            `json:"url"`
		Headers   map[string]string `json:"headers"`
		Command   string            `json:"command"`
		Args      []string          `json:"args"`
		Env       map[string]string `json:"env"`
		Enabled   *bool             `json:"enabled"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	tr := normalizeMCPTransport(req.Transport)
	if tr == "" {
		writeError(w, http.StatusBadRequest, "transport must be http, sse, or stdio")
		return
	}
	urlStr := strings.TrimSpace(req.URL)
	cmdStr := strings.TrimSpace(req.Command)
	if tr == "stdio" {
		if cmdStr == "" {
			writeError(w, http.StatusBadRequest, "command is required for stdio MCP server")
			return
		}
	} else {
		if !strings.HasPrefix(urlStr, "http://") && !strings.HasPrefix(urlStr, "https://") {
			writeError(w, http.StatusBadRequest, "url must start with http:// or https://")
			return
		}
	}
	headersEnc, err := s.encryptStringMap(req.Headers)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	envEnc, err := s.encryptStringMap(req.Env)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	args := cleanRoots(req.Args)
	srv := &store.MCPServer{
		ID:         auth.NewID("mcp"),
		Name:       name,
		Transport:  tr,
		URL:        urlStr,
		HeadersEnc: headersEnc,
		Command:    cmdStr,
		Args:       args,
		EnvEnc:     envEnc,
		Enabled:    enabled,
		CreatedBy:  currentUser(r).ID,
	}
	if err := s.store.CreateMCPServer(r.Context(), srv); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "MCP server name already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.coord.InvalidateMCPCache(srv.ID)
	s.decorateMCPServer(srv)
	writeJSON(w, http.StatusCreated, srv)
}

func (s *Server) handleUpdateMCPServer(w http.ResponseWriter, r *http.Request) {
	if currentUser(r).Role != "admin" {
		writeError(w, http.StatusForbidden, "admin role required to manage MCP servers")
		return
	}
	id := chi.URLParam(r, "id")
	srv, err := s.store.GetMCPServer(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "MCP server not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var req struct {
		Name         *string           `json:"name"`
		Transport    *string           `json:"transport"`
		URL          *string           `json:"url"`
		Headers      map[string]string `json:"headers"`
		ClearHeaders bool              `json:"clear_headers"`
		Command      *string           `json:"command"`
		Args         []string          `json:"args"`
		Env          map[string]string `json:"env"`
		ClearEnv     bool              `json:"clear_env"`
		Enabled      *bool             `json:"enabled"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" {
			writeError(w, http.StatusBadRequest, "name cannot be empty")
			return
		}
		srv.Name = name
	}
	if req.Transport != nil {
		tr := normalizeMCPTransport(*req.Transport)
		if tr == "" {
			writeError(w, http.StatusBadRequest, "transport must be http, sse, or stdio")
			return
		}
		srv.Transport = tr
	}
	if req.URL != nil {
		srv.URL = strings.TrimSpace(*req.URL)
	}
	if req.Command != nil {
		srv.Command = strings.TrimSpace(*req.Command)
	}
	if req.Args != nil {
		srv.Args = cleanRoots(req.Args)
	}
	if req.ClearHeaders {
		srv.HeadersEnc = ""
	} else if req.Headers != nil {
		enc, err := s.encryptStringMap(req.Headers)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		srv.HeadersEnc = enc
	}
	if req.ClearEnv {
		srv.EnvEnc = ""
	} else if req.Env != nil {
		enc, err := s.encryptStringMap(req.Env)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		srv.EnvEnc = enc
	}
	if req.Enabled != nil {
		srv.Enabled = *req.Enabled
	}
	if srv.Transport == "stdio" {
		if srv.Command == "" {
			writeError(w, http.StatusBadRequest, "command is required for stdio MCP server")
			return
		}
	} else {
		if !strings.HasPrefix(srv.URL, "http://") && !strings.HasPrefix(srv.URL, "https://") {
			writeError(w, http.StatusBadRequest, "url must start with http:// or https://")
			return
		}
	}
	if err := s.store.UpdateMCPServer(r.Context(), srv); err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "MCP server name already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.coord.InvalidateMCPCache(srv.ID)
	s.decorateMCPServer(srv)
	writeJSON(w, http.StatusOK, srv)
}

func (s *Server) handleDeleteMCPServer(w http.ResponseWriter, r *http.Request) {
	if currentUser(r).Role != "admin" {
		writeError(w, http.StatusForbidden, "admin role required to manage MCP servers")
		return
	}
	id := chi.URLParam(r, "id")
	if err := s.store.DeleteMCPServer(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "MCP server not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.coord.InvalidateMCPCache(id)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleTestMCPServer(w http.ResponseWriter, r *http.Request) {
	if currentUser(r).Role != "admin" {
		writeError(w, http.StatusForbidden, "admin role required")
		return
	}
	id := chi.URLParam(r, "id")
	srv, err := s.store.GetMCPServer(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "MCP server not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	cfg := s.mcpServerToConfig(srv, nil, nil)
	start := time.Now()
	tCtx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	tools, tErr := mcp.ListTools(tCtx, cfg)
	latency := time.Since(start).Milliseconds()
	now := time.Now().UnixMilli()
	s.coord.InvalidateMCPCache(srv.ID)
	if tErr != nil {
		_ = s.store.UpdateMCPServerStatus(r.Context(), srv.ID, srv.ToolCount, "error", truncate(tErr.Error(), 300), now)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         false,
			"latency_ms": latency,
			"error":      tErr.Error(),
		})
		return
	}
	_ = s.store.UpdateMCPServerStatus(r.Context(), srv.ID, len(tools), "ok", "", now)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"latency_ms": latency,
		"tool_count": len(tools),
		"tools":      tools,
	})
}

// ---------- Memory (OpenViking) ----------

func (s *Server) decorateMemoryConfig(mc *store.MemoryConfig) {
	if mc.APIKeyEnc != "" {
		if plain, err := auth.DecryptSecret(s.cfg.SecretKey, mc.APIKeyEnc); err == nil {
			mc.APIKeyMasked = auth.MaskSecret(plain)
		} else {
			mc.APIKeyMasked = "****"
		}
		mc.HasAPIKey = true
	} else {
		mc.APIKeyMasked = ""
		mc.HasAPIKey = false
	}
}

func (s *Server) buildMemoryClientFromConfig(mc *store.MemoryConfig, overrideURL, overrideAccount, overrideKey string) *memory.Client {
	baseURL := strings.TrimRight(strings.TrimSpace(overrideURL), "/")
	if baseURL == "" && mc != nil {
		baseURL = strings.TrimRight(strings.TrimSpace(mc.BaseURL), "/")
	}
	account := strings.TrimSpace(overrideAccount)
	if account == "" && mc != nil {
		account = strings.TrimSpace(mc.Account)
	}
	apiKey := strings.TrimSpace(overrideKey)
	if apiKey == "" && mc != nil && mc.APIKeyEnc != "" {
		apiKey, _ = auth.DecryptSecret(s.cfg.SecretKey, mc.APIKeyEnc)
	}
	return memory.NewClient(baseURL, apiKey, account)
}

func (s *Server) handleGetMemoryConfig(w http.ResponseWriter, r *http.Request) {
	mc, err := s.store.GetMemoryConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.decorateMemoryConfig(mc)
	writeJSON(w, http.StatusOK, mc)
}

func (s *Server) handleSaveMemoryConfig(w http.ResponseWriter, r *http.Request) {
	if currentUser(r).Role != "admin" {
		writeError(w, http.StatusForbidden, "admin role required to manage memory settings")
		return
	}
	existing, err := s.store.GetMemoryConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var req struct {
		Provider        *string `json:"provider"`
		Enabled         *bool   `json:"enabled"`
		BaseURL         *string `json:"base_url"`
		Account         *string `json:"account"`
		APIKey          *string `json:"api_key"`
		ClearAPIKey     bool    `json:"clear_api_key"`
		AutoRecall      *bool   `json:"auto_recall"`
		AutoSave        *bool   `json:"auto_save"`
		RecallLimit     *int    `json:"recall_limit"`
		RecallMaxTokens *int    `json:"recall_max_tokens"`
		SyncSkills      *bool   `json:"sync_skills"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Provider != nil && strings.TrimSpace(*req.Provider) != "" {
		existing.Provider = strings.TrimSpace(*req.Provider)
	}
	if req.Enabled != nil {
		existing.Enabled = *req.Enabled
	}
	if req.BaseURL != nil {
		existing.BaseURL = strings.TrimRight(strings.TrimSpace(*req.BaseURL), "/")
	}
	if existing.BaseURL != "" && !strings.HasPrefix(existing.BaseURL, "http://") && !strings.HasPrefix(existing.BaseURL, "https://") {
		writeError(w, http.StatusBadRequest, "base_url must start with http:// or https://")
		return
	}
	if req.Account != nil {
		existing.Account = strings.TrimSpace(*req.Account)
	}
	if req.ClearAPIKey {
		existing.APIKeyEnc = ""
	} else if req.APIKey != nil && strings.TrimSpace(*req.APIKey) != "" {
		enc, err := auth.EncryptSecret(s.cfg.SecretKey, strings.TrimSpace(*req.APIKey))
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		existing.APIKeyEnc = enc
	}
	if req.AutoRecall != nil {
		existing.AutoRecall = *req.AutoRecall
	}
	if req.AutoSave != nil {
		existing.AutoSave = *req.AutoSave
	}
	if req.RecallLimit != nil {
		existing.RecallLimit = *req.RecallLimit
	}
	if req.RecallMaxTokens != nil {
		existing.RecallMaxTokens = *req.RecallMaxTokens
	}
	if req.SyncSkills != nil {
		existing.SyncSkills = *req.SyncSkills
	}
	existing.UpdatedBy = currentUser(r).ID
	if err := s.store.SaveMemoryConfig(r.Context(), existing); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.decorateMemoryConfig(existing)
	writeJSON(w, http.StatusOK, existing)
}

func (s *Server) handleTestMemory(w http.ResponseWriter, r *http.Request) {
	if currentUser(r).Role != "admin" {
		writeError(w, http.StatusForbidden, "admin role required")
		return
	}
	var req struct {
		BaseURL string `json:"base_url"`
		Account string `json:"account"`
		APIKey  string `json:"api_key"`
	}
	_ = decodeJSONAllowEmpty(r, &req)
	existing, _ := s.store.GetMemoryConfig(r.Context())
	client := s.buildMemoryClientFromConfig(existing, req.BaseURL, req.Account, req.APIKey)
	if client.BaseURL == "" {
		writeJSON(w, http.StatusOK, memory.StatusResult{OK: false, Error: "请先填写 OpenViking 服务地址"})
		return
	}
	tCtx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	res, _ := client.Test(tCtx)
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleSearchMemory(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Query       string `json:"query"`
		ContextType string `json:"context_type"`
		Limit       int    `json:"limit"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Query) == "" {
		writeError(w, http.StatusBadRequest, "query is required")
		return
	}
	existing, err := s.store.GetMemoryConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	client := s.buildMemoryClientFromConfig(existing, "", "", "")
	if client.BaseURL == "" {
		writeError(w, http.StatusBadRequest, "OpenViking is not configured")
		return
	}
	tCtx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	hits, err := client.Search(tCtx, req.Query, req.ContextType, req.Limit)
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if hits == nil {
		hits = []memory.SearchHit{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"hits": hits})
}

func (s *Server) handleSyncMemorySkills(w http.ResponseWriter, r *http.Request) {
	if currentUser(r).Role != "admin" {
		writeError(w, http.StatusForbidden, "admin role required to sync skills")
		return
	}
	existing, err := s.store.GetMemoryConfig(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	client := s.buildMemoryClientFromConfig(existing, "", "", "")
	if client.BaseURL == "" {
		writeError(w, http.StatusBadRequest, "OpenViking is not configured")
		return
	}
	tCtx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	remoteSkills, err := client.ListSkills(tCtx)
	if err != nil {
		writeError(w, http.StatusBadGateway, "拉取 OpenViking 技能列表失败: "+err.Error())
		return
	}
	var synced []store.AgentSkill
	var errs []string
	for _, rs := range remoteSkills {
		name := strings.TrimSpace(rs.Name)
		if name == "" {
			continue
		}
		uri := strings.TrimSpace(rs.SkillMDURI)
		if uri == "" && strings.TrimSpace(rs.URI) != "" {
			uri = strings.TrimRight(strings.TrimSpace(rs.URI), "/") + "/SKILL.md"
		}
		content := ""
		if uri != "" {
			txt, rErr := client.ReadContent(tCtx, uri)
			if rErr != nil {
				errs = append(errs, name+": "+rErr.Error())
			} else {
				content = txt
			}
		}
		if strings.TrimSpace(content) == "" {
			if strings.TrimSpace(rs.Abstract) != "" {
				content = rs.Abstract
			} else {
				content = rs.Description
			}
		}
		sk := &store.AgentSkill{
			ID:          auth.NewID("skl"),
			Name:        name,
			Description: strings.TrimSpace(rs.Description),
			Content:     content,
			Source:      "openviking",
			SourceURI:   uri,
			Enabled:     true,
			CreatedBy:   currentUser(r).ID,
		}
		if uErr := s.store.UpsertAgentSkillByName(r.Context(), sk); uErr != nil {
			errs = append(errs, name+": "+uErr.Error())
			continue
		}
		synced = append(synced, *sk)
	}
	if synced == nil {
		synced = []store.AgentSkill{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":     true,
		"synced": len(synced),
		"skills": synced,
		"errors": errs,
	})
}

// handleInstallExperienceSkill installs the OpenViking ov-experience-memory skill
// into server skills and (when configured) into OpenViking's own skill library.
func (s *Server) handleInstallExperienceSkill(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if u == nil || u.Role != "admin" {
		writeError(w, http.StatusForbidden, "admin role required to install skills")
		return
	}
	sk, ovInstalled, ovErr := s.coord.InstallExperienceSkill(r.Context(), u.ID)
	if sk == nil {
		writeError(w, http.StatusInternalServerError, "安装经验技能失败: "+ovErr.Error())
		return
	}
	resp := map[string]any{
		"ok":                   true,
		"skill":                sk,
		"openviking_installed": ovInstalled,
	}
	if ovErr != nil {
		resp["warning"] = "已写入服务端 Skills，但同步到 OpenViking 远端技能库时返回错误：" + ovErr.Error()
	}
	writeJSON(w, http.StatusOK, resp)
}

func decodeJSONAllowEmpty(r *http.Request, dst any) error {
	if r.Body == nil {
		return nil
	}
	defer r.Body.Close()
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		return err
	}
	return nil
}
