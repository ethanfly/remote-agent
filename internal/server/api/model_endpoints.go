package api

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/ethanfly/remote-agent/internal/server/agent"
	"github.com/ethanfly/remote-agent/internal/server/auth"
	"github.com/ethanfly/remote-agent/internal/store"
)

func validModelURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""
}

// Legacy profiles have independent encrypted keys. Group only exact matches, never masked keys.
func (s *Server) groupEndpoints(list []store.ModelProfile) {
	type identity struct{ provider, base, key string }
	groups := map[identity]string{}
	used := map[identity]map[string]bool{}
	for i := range list {
		m := &list[i]
		if m.EndpointID != "" {
			continue
		}
		key, err := auth.DecryptSecret(s.cfg.SecretKey, m.APIKeyEnc)
		if err != nil && m.APIKeyEnc != "" {
			m.EndpointID = m.ID
			continue
		}
		k := identity{m.Provider, strings.TrimRight(m.BaseURL, "/"), key}
		if groups[k] == "" {
			groups[k] = m.ID
			used[k] = map[string]bool{}
		}
		if used[k][m.Model] {
			m.EndpointID = m.ID
			continue
		}
		used[k][m.Model] = true
		m.EndpointID = groups[k]
	}
}

type endpointRequest struct {
	ID       string               `json:"endpoint_id"`
	Name     string               `json:"endpoint_name"`
	Provider string               `json:"provider"`
	BaseURL  string               `json:"base_url"`
	APIKey   string               `json:"api_key"`
	ClearKey bool                 `json:"clear_api_key"`
	Previous map[string]int64     `json:"previous"`
	Remove   []string             `json:"remove"`
	Models   []store.ModelProfile `json:"models"`
}

func (s *Server) handleSaveEndpoint(w http.ResponseWriter, r *http.Request) {
	if currentUser(r).Role != "admin" {
		writeError(w, 403, "仅管理员可管理端点")
		return
	}
	var req endpointRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	req.BaseURL = strings.TrimRight(strings.TrimSpace(req.BaseURL), "/")
	req.Provider, req.Name, req.APIKey = strings.TrimSpace(req.Provider), strings.TrimSpace(req.Name), strings.TrimSpace(req.APIKey)
	if !validModelURL(req.BaseURL) || req.Provider == "" || len(req.Name) > 200 || len(req.Models) == 0 || len(req.Models) > 500 || (req.ClearKey && req.APIKey != "") {
		writeError(w, 400, "请检查端点地址、类型和模型数量（1 至 500 个）")
		return
	}
	list, err := s.store.ListModelProfiles(r.Context())
	if err != nil {
		writeError(w, 500, "无法读取模型列表")
		return
	}
	s.groupEndpoints(list)
	var before []store.ModelProfile
	old := map[string]store.ModelProfile{}
	conflict := func() { writeError(w, 409, "端点配置已变更，请刷新后重试") }
	for _, m := range list {
		if m.EndpointID != req.ID {
			continue
		}
		if req.Previous[m.ID] != m.UpdatedAt {
			conflict()
			return
		}
		before = append(before, m)
		old[m.ID] = m
	}
	if len(before) != len(req.Previous) || req.ID != "" && len(before) == 0 {
		conflict()
		return
	}
	var encrypted string
	if len(before) > 0 {
		m := before[0]
		if !req.ClearKey && req.APIKey == "" && m.APIKeyEnc != "" {
			if strings.TrimRight(m.BaseURL, "/") != req.BaseURL {
				writeError(w, 400, "地址变更后需重新输入密钥或明确清除")
				return
			}
			encrypted = m.APIKeyEnc
		}
		if req.ID == m.ID {
			req.ID = auth.NewID("ep")
		}
	} else {
		req.ID = auth.NewID("ep")
	}
	if req.APIKey != "" {
		encrypted, err = auth.EncryptSecret(s.cfg.SecretKey, req.APIKey)
		if err != nil {
			writeError(w, 500, "无法保存密钥")
			return
		}
	}
	seen := map[string]bool{}
	hasDefault := false
	for i := range req.Models {
		m := &req.Models[i]
		m.Model, m.Name = strings.TrimSpace(m.Model), strings.TrimSpace(m.Name)
		if m.ReasoningEffort == "" {
			m.ReasoningEffort = "auto"
		}
		if m.Model == "" || len(m.Model) > 512 || strings.ContainsAny(m.Model, "\r\n\x00") || seen[m.Model] || m.Temperature < 0 || m.Temperature > 2 || m.MaxTokens < 0 || m.MaxTokens > 131072 || !agent.ValidEffort(m.ReasoningEffort) || m.ReasoningHint != "" && !agent.ValidEffort(m.ReasoningHint) || hasDefault && m.IsDefault {
			writeError(w, 400, "请检查重复的模型 ID、默认模型、思考等级与参数")
			return
		}
		seen[m.Model] = true
		hasDefault = hasDefault || m.IsDefault
		if m.ID != "" {
			prev, ok := old[m.ID]
			if !ok || prev.Model != m.Model {
				conflict()
				return
			}
			m.CreatedBy, m.CreatedAt = prev.CreatedBy, prev.CreatedAt
			delete(old, m.ID)
		} else {
			m.ID, m.CreatedBy = auth.NewID("mdl"), currentUser(r).ID
		}
		if m.Name == "" {
			m.Name = m.Model
		}
		m.EndpointID, m.EndpointName, m.Provider, m.BaseURL, m.APIKeyEnc = req.ID, req.Name, req.Provider, req.BaseURL, encrypted
	}
	for _, id := range req.Remove {
		if _, ok := old[id]; !ok {
			conflict()
			return
		}
		delete(old, id)
	}
	if len(old) != 0 {
		writeError(w, 400, "请明确确认移除的模型")
		return
	}
	if !hasDefault {
		for _, m := range before {
			if m.IsDefault {
				writeError(w, 400, "请为该端点选择新的默认模型")
				return
			}
		}
	}
	if err := s.store.SaveModelEndpoint(r.Context(), before, req.Models); err != nil {
		if errors.Is(err, store.ErrConflict) {
			conflict()
		} else {
			writeError(w, 500, "端点保存失败，未应用修改")
		}
		return
	}
	writeJSON(w, 200, map[string]any{"endpoint_id": req.ID, "count": len(req.Models)})
}

type catalogModel struct {
	ID        string   `json:"id"`
	OwnedBy   string   `json:"owned_by,omitempty"`
	Supported []string `json:"supported_parameters,omitempty"`
	Levels    []string `json:"supported_reasoning_efforts,omitempty"`
	Default   string   `json:"default_reasoning_effort,omitempty"`
	Hint      string   `json:"reasoning_hint,omitempty"`
	Auto      string   `json:"auto_effort,omitempty"`
}

func (m catalogModel) recommendation() string {
	if agent.ValidEffort(m.Default) && m.Default != "auto" && (len(m.Levels) == 0 || containsEffort(m.Levels, m.Default)) {
		return m.Default
	}
	if len(m.Levels) > 0 {
		for _, v := range []string{"medium", "high", "low", "minimal", "xhigh", "max", "none"} {
			if containsEffort(m.Levels, v) {
				return v
			}
		}
		return "default"
	}
	if len(m.Supported) > 0 {
		if !containsEffort(m.Supported, "reasoning_effort") && !containsEffort(m.Supported, "reasoning") {
			return "default"
		}
		if agent.AutoEffort(m.ID, "") == "" {
			return "medium"
		}
	}
	return ""
}

func containsEffort(values []string, v string) bool {
	for _, s := range values {
		if s == v {
			return true
		}
	}
	return false
}
