package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/ethanfly/remote-agent/internal/server/agent"
	"github.com/ethanfly/remote-agent/internal/server/auth"
	"github.com/ethanfly/remote-agent/internal/store"
)

func (s *Server) decorateModelProfile(mp *store.ModelProfile) {
	mp.AutoEffort = agent.AutoEffort(mp.Model, mp.ReasoningHint)
	if mp.APIKeyEnc != "" {
		if plain, err := auth.DecryptSecret(s.cfg.SecretKey, mp.APIKeyEnc); err == nil {
			mp.APIKeyMasked = auth.MaskSecret(plain)
		} else {
			mp.APIKeyMasked = "****"
		}
		mp.HasAPIKey = true
	} else {
		mp.APIKeyMasked = ""
		mp.HasAPIKey = false
	}
}

func (s *Server) handleListModels(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListModelProfiles(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.groupEndpoints(list)
	for i := range list {
		s.decorateModelProfile(&list[i])
	}
	if list == nil {
		list = []store.ModelProfile{}
	}
	activeSource := "none"
	activeModel := ""
	if len(list) > 0 {
		activeSource = "db"
		activeModel = list[0].Model
		for _, m := range list {
			if m.IsDefault {
				activeModel = m.Model
				break
			}
		}
	} else if s.cfg.LLMConfigured() {
		activeSource = "env"
		activeModel = s.cfg.OpenAIModel
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"models":        list,
		"active_source": activeSource,
		"active_model":  activeModel,
	})
}

func (s *Server) handleCreateModel(w http.ResponseWriter, r *http.Request) {
	if currentUser(r).Role != "admin" {
		writeError(w, http.StatusForbidden, "admin role required to manage models")
		return
	}
	var req struct {
		Name         string  `json:"name"`
		Provider     string  `json:"provider"`
		BaseURL      string  `json:"base_url"`
		APIKey       string  `json:"api_key"`
		Model        string  `json:"model"`
		Effort       string  `json:"reasoning_effort"`
		Temperature  float64 `json:"temperature"`
		MaxTokens    int     `json:"max_tokens"`
		SystemPrompt string  `json:"system_prompt"`
		IsDefault    bool    `json:"is_default"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	req.BaseURL = strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	req.Model = strings.TrimSpace(req.Model)
	if req.BaseURL == "" || req.Model == "" {
		writeError(w, http.StatusBadRequest, "base_url and model are required")
		return
	}
	if req.Effort != "" && !agent.ValidEffort(req.Effort) {
		writeError(w, 400, "无效思考等级")
		return
	}
	if !validModelURL(req.BaseURL) {
		writeError(w, http.StatusBadRequest, "base_url must start with http:// or https://")
		return
	}
	if req.Name == "" {
		req.Name = req.Model
	}
	if req.Provider == "" {
		req.Provider = "vllm"
	}
	enc, err := auth.EncryptSecret(s.cfg.SecretKey, strings.TrimSpace(req.APIKey))
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	mp := &store.ModelProfile{
		ID:              auth.NewID("mdl"),
		Name:            req.Name,
		Provider:        req.Provider,
		BaseURL:         req.BaseURL,
		APIKeyEnc:       enc,
		Model:           req.Model,
		ReasoningEffort: req.Effort,
		Temperature:     req.Temperature,
		MaxTokens:       req.MaxTokens,
		SystemPrompt:    req.SystemPrompt,
		IsDefault:       req.IsDefault,
		CreatedBy:       currentUser(r).ID,
	}
	if err := s.store.CreateModelProfile(r.Context(), mp); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.decorateModelProfile(mp)
	writeJSON(w, http.StatusCreated, mp)
}

func (s *Server) handleUpdateModel(w http.ResponseWriter, r *http.Request) {
	if currentUser(r).Role != "admin" {
		writeError(w, http.StatusForbidden, "admin role required to manage models")
		return
	}
	id := chi.URLParam(r, "id")
	mp, err := s.store.GetModelProfile(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "model profile not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	var req struct {
		Name         *string  `json:"name"`
		Provider     *string  `json:"provider"`
		BaseURL      *string  `json:"base_url"`
		APIKey       *string  `json:"api_key"`
		ClearAPIKey  bool     `json:"clear_api_key"`
		Model        *string  `json:"model"`
		Effort       *string  `json:"reasoning_effort"`
		Temperature  *float64 `json:"temperature"`
		MaxTokens    *int     `json:"max_tokens"`
		SystemPrompt *string  `json:"system_prompt"`
		IsDefault    *bool    `json:"is_default"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Effort != nil {
		if !agent.ValidEffort(*req.Effort) {
			writeError(w, 400, "无效思考等级")
			return
		}
		mp.ReasoningEffort = *req.Effort
	}
	if mp.EndpointID != "" && (req.APIKey != nil && *req.APIKey != "" || req.ClearAPIKey || req.BaseURL != nil && *req.BaseURL != mp.BaseURL || req.Provider != nil && *req.Provider != mp.Provider || req.Model != nil && *req.Model != mp.Model) {
		writeError(w, 409, "请在供应商端点中修改连接配置和模型列表")
		return
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
		mp.Name = strings.TrimSpace(*req.Name)
	}
	if req.Provider != nil && strings.TrimSpace(*req.Provider) != "" {
		mp.Provider = strings.TrimSpace(*req.Provider)
	}
	if req.BaseURL != nil && strings.TrimSpace(*req.BaseURL) != "" {
		u := strings.TrimRight(strings.TrimSpace(*req.BaseURL), "/")
		if !validModelURL(u) {
			writeError(w, http.StatusBadRequest, "base_url must start with http:// or https://")
			return
		}
		if u != mp.BaseURL && mp.APIKeyEnc != "" && !req.ClearAPIKey && (req.APIKey == nil || strings.TrimSpace(*req.APIKey) == "") {
			writeError(w, 400, "修改地址后请重新输入密钥")
			return
		}
		mp.BaseURL = u
	}
	if req.Model != nil && strings.TrimSpace(*req.Model) != "" {
		if mp.Model != strings.TrimSpace(*req.Model) {
			mp.ReasoningHint = ""
		}
		mp.Model = strings.TrimSpace(*req.Model)
	}
	if req.ClearAPIKey {
		mp.APIKeyEnc = ""
	} else if req.APIKey != nil && strings.TrimSpace(*req.APIKey) != "" {
		enc, err := auth.EncryptSecret(s.cfg.SecretKey, strings.TrimSpace(*req.APIKey))
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		mp.APIKeyEnc = enc
	}
	if req.Temperature != nil {
		mp.Temperature = *req.Temperature
	}
	if req.MaxTokens != nil {
		mp.MaxTokens = *req.MaxTokens
	}
	if req.SystemPrompt != nil {
		mp.SystemPrompt = *req.SystemPrompt
	}
	if req.IsDefault != nil {
		mp.IsDefault = *req.IsDefault
	}
	if err := s.store.UpdateModelProfile(r.Context(), mp); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.decorateModelProfile(mp)
	writeJSON(w, http.StatusOK, mp)
}

func (s *Server) handleActivateModel(w http.ResponseWriter, r *http.Request) {
	if currentUser(r).Role != "admin" {
		writeError(w, http.StatusForbidden, "admin role required")
		return
	}
	id := chi.URLParam(r, "id")
	if err := s.store.SetDefaultModelProfile(r.Context(), id); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "model profile not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDeleteModel(w http.ResponseWriter, r *http.Request) {
	if currentUser(r).Role != "admin" {
		writeError(w, http.StatusForbidden, "admin role required")
		return
	}
	if err := s.store.DeleteModelProfile(r.Context(), chi.URLParam(r, "id")); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "model profile not found")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleDiscoverModels queries GET {base_url}/models directly on a vLLM or
// OpenAI-compatible server so admins can pick available model IDs in one click.
func (s *Server) handleDiscoverModels(w http.ResponseWriter, r *http.Request) {
	if currentUser(r).Role != "admin" {
		writeError(w, http.StatusForbidden, "admin role required")
		return
	}
	var req struct {
		ModelID string `json:"model_id"`
		BaseURL string `json:"base_url"`
		APIKey  string `json:"api_key"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	baseURL := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	apiKey := strings.TrimSpace(req.APIKey)
	if req.ModelID != "" {
		mp, err := s.store.GetModelProfile(r.Context(), req.ModelID)
		if err == nil {
			if baseURL == "" {
				baseURL = strings.TrimRight(mp.BaseURL, "/")
			}
			if apiKey == "" && mp.APIKeyEnc != "" {
				if baseURL != strings.TrimRight(mp.BaseURL, "/") {
					writeError(w, 400, "修改地址后请重新输入密钥")
					return
				}
				apiKey, err = auth.DecryptSecret(s.cfg.SecretKey, mp.APIKeyEnc)
				if err != nil {
					writeError(w, 400, "已保存的密钥不可用，请重新输入")
					return
				}
			}
		} else {
			writeError(w, 404, "模型配置不存在")
			return
		}
	}
	if !validModelURL(baseURL) {
		writeError(w, http.StatusBadRequest, "base_url must start with http:// or https://")
		return
	}
	httpReq, err := http.NewRequestWithContext(r.Context(), http.MethodGet, baseURL+"/models", nil)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}
	client := agent.ModelHTTPClient(15 * time.Second)
	defer client.CloseIdleConnections()
	resp, err := client.Do(httpReq)
	if err != nil {
		writeError(w, http.StatusBadGateway, "无法连接到模型服务: "+err.Error())
		return
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if resp.StatusCode >= 300 {
		writeError(w, http.StatusBadGateway, fmt.Sprintf("模型列表请求失败 (HTTP %d)，请检查地址和 API Key", resp.StatusCode))
		return
	}
	var parsed struct {
		Data []catalogModel `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		writeError(w, http.StatusBadGateway, "解析 /models 响应失败: "+err.Error())
		return
	}
	seen := map[string]bool{}
	models := []catalogModel{}
	for _, m := range parsed.Data {
		m.ID = strings.TrimSpace(m.ID)
		if m.ID == "" || len(m.ID) > 512 || strings.ContainsAny(m.ID, "\r\n\x00") || seen[m.ID] {
			continue
		}
		seen[m.ID] = true
		m.Hint = m.recommendation()
		m.Auto = agent.AutoEffort(m.ID, m.Hint)
		models = append(models, m)
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": models})
}

// handleTestModel sends a tiny chat completion ping to verify connectivity and latency.
func (s *Server) handleTestModel(w http.ResponseWriter, r *http.Request) {
	if currentUser(r).Role != "admin" {
		writeError(w, http.StatusForbidden, "admin role required")
		return
	}
	var req struct {
		ModelID string `json:"model_id"`
		BaseURL string `json:"base_url"`
		APIKey  string `json:"api_key"`
		Model   string `json:"model"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	baseURL := strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	apiKey := strings.TrimSpace(req.APIKey)
	modelName := strings.TrimSpace(req.Model)
	effort := agent.AutoEffort(modelName, "")
	if req.ModelID != "" {
		mp, err := s.store.GetModelProfile(r.Context(), req.ModelID)
		if err == nil {
			if baseURL == "" {
				baseURL = strings.TrimRight(mp.BaseURL, "/")
			}
			if modelName == "" {
				modelName = mp.Model
			}
			if modelName == mp.Model {
				effort = agent.EffectiveEffort(modelName, mp.ReasoningEffort, mp.ReasoningHint)
			}
			if apiKey == "" && mp.APIKeyEnc != "" {
				if baseURL != strings.TrimRight(mp.BaseURL, "/") {
					writeError(w, 400, "修改地址后请重新输入密钥")
					return
				}
				apiKey, err = auth.DecryptSecret(s.cfg.SecretKey, mp.APIKeyEnc)
				if err != nil {
					writeError(w, 400, "已保存的密钥不可用，请重新输入")
					return
				}
			}
		} else {
			writeError(w, 404, "模型配置不存在")
			return
		}
	}
	if !validModelURL(baseURL) {
		writeError(w, http.StatusBadRequest, "base_url must start with http:// or https://")
		return
	}
	if modelName == "" {
		writeError(w, http.StatusBadRequest, "model is required")
		return
	}
	ping := struct {
		agent.ReasoningOptions
		Model               string              `json:"model"`
		Messages            []map[string]string `json:"messages"`
		MaxTokens           int                 `json:"max_tokens,omitempty"`
		MaxCompletionTokens int                 `json:"max_completion_tokens,omitempty"`
	}{ReasoningOptions: agent.ModelReasoning(baseURL, modelName, effort), Model: modelName, Messages: []map[string]string{{"role": "user", "content": "Reply with OK only."}}, MaxTokens: 16}
	if effort != "" {
		ping.MaxTokens = 512
	}
	if agent.UsesCompletionTokens(modelName) {
		ping.MaxCompletionTokens, ping.MaxTokens = ping.MaxTokens, 0
	}
	body, _ := json.Marshal(ping)
	httpReq, err := http.NewRequestWithContext(r.Context(), http.MethodPost, baseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+apiKey)
	}
	start := time.Now()
	client := agent.ModelHTTPClient(30 * time.Second)
	defer client.CloseIdleConnections()
	resp, err := client.Do(httpReq)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "latency_ms": latency, "error": err.Error()})
		return
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1024*1024))
	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &parsed)
	if parsed.Error != nil {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "latency_ms": latency, "error": parsed.Error.Message})
		return
	}
	if resp.StatusCode >= 300 || len(parsed.Choices) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "latency_ms": latency, "error": fmt.Sprintf("HTTP %d: %s", resp.StatusCode, truncate(string(raw), 260))})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"latency_ms": latency,
		"model":      modelName,
		"reply":      strings.TrimSpace(parsed.Choices[0].Message.Content),
	})
}
