// Package memory provides the server-side OpenViking (v0.5+) memory and skill
// synchronization client.
package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Client struct {
	BaseURL string
	APIKey  string
	Account string
	HTTP    *http.Client
}

func NewClient(baseURL, apiKey, account string) *Client {
	return &Client{
		BaseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		APIKey:  strings.TrimSpace(apiKey),
		Account: strings.TrimSpace(account),
		HTTP:    &http.Client{Timeout: 15 * time.Second},
	}
}

type apiEnvelope struct {
	Status string          `json:"status"`
	Result json.RawMessage `json:"result"`
	Error  any             `json:"error"`
}

func (c *Client) doJSON(ctx context.Context, method, path string, body any) (json.RawMessage, error) {
	if c.BaseURL == "" {
		return nil, errors.New("openviking base_url is empty")
	}
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+path, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.APIKey != "" {
		req.Header.Set("X-API-Key", c.APIKey)
	}
	httpC := c.HTTP
	if httpC == nil {
		httpC = &http.Client{Timeout: 15 * time.Second}
	}
	resp, err := httpC.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return nil, err
	}
	var env apiEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		if resp.StatusCode >= 300 {
			return nil, fmt.Errorf("openviking HTTP %d: %s", resp.StatusCode, trimErr(string(raw)))
		}
		return nil, fmt.Errorf("decode openviking response: %w", err)
	}
	if resp.StatusCode >= 300 || (env.Status != "" && env.Status != "ok") {
		msg := fmt.Sprintf("HTTP %d", resp.StatusCode)
		if env.Error != nil {
			msg = fmt.Sprintf("HTTP %d: %v", resp.StatusCode, env.Error)
		} else if len(raw) > 0 {
			msg = fmt.Sprintf("HTTP %d: %s", resp.StatusCode, trimErr(string(raw)))
		}
		return nil, errors.New(msg)
	}
	return env.Result, nil
}

func trimErr(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 300 {
		return s[:300] + "..."
	}
	return s
}

type StatusResult struct {
	OK            bool           `json:"ok"`
	Initialized   bool           `json:"initialized"`
	User          string         `json:"user"`
	TotalMemories int            `json:"total_memories"`
	ByCategory    map[string]int `json:"by_category,omitempty"`
	LatencyMS     int64          `json:"latency_ms"`
	Error         string         `json:"error,omitempty"`
}

func (c *Client) Test(ctx context.Context) (*StatusResult, error) {
	start := time.Now()
	raw, err := c.doJSON(ctx, http.MethodGet, "/api/v1/system/status", nil)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		return &StatusResult{OK: false, LatencyMS: latency, Error: err.Error()}, err
	}
	var st struct {
		Initialized bool   `json:"initialized"`
		User        string `json:"user"`
	}
	_ = json.Unmarshal(raw, &st)
	res := &StatusResult{
		OK:          true,
		Initialized: st.Initialized,
		User:        st.User,
		LatencyMS:   latency,
	}
	if statsRaw, err := c.doJSON(ctx, http.MethodGet, "/api/v1/stats/memories", nil); err == nil {
		var stats struct {
			TotalMemories int            `json:"total_memories"`
			ByCategory    map[string]int `json:"by_category"`
		}
		if json.Unmarshal(statsRaw, &stats) == nil {
			res.TotalMemories = stats.TotalMemories
			res.ByCategory = stats.ByCategory
		}
	}
	return res, nil
}

type ContextEntry struct {
	URI      string  `json:"uri"`
	Category string  `json:"category"`
	Score    float64 `json:"score"`
	Detail   string  `json:"detail"`
	Text     string  `json:"text"`
	Origin   string  `json:"origin,omitempty"`
}

// RecallContext uses OpenViking's context search mode (note: max_tokens, NOT max_chars).
func (c *Client) RecallContext(ctx context.Context, query string, limit, maxTokens int) ([]ContextEntry, error) {
	if strings.TrimSpace(query) == "" {
		return nil, nil
	}
	if limit <= 0 {
		limit = 5
	}
	if maxTokens <= 0 {
		maxTokens = 1500
	}
	body := map[string]any{
		"query":        query,
		"mode":         "context",
		"context_type": "memory",
		"limit":        limit,
		"max_tokens":   maxTokens,
	}
	raw, err := c.doJSON(ctx, http.MethodPost, "/api/v1/search/search", body)
	if err != nil {
		return nil, err
	}
	var out struct {
		Entries []ContextEntry `json:"entries"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out.Entries, nil
}

func FormatContextMarkdown(entries []ContextEntry) string {
	if len(entries) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Recalled Long-Term Memory (OpenViking)\n")
	b.WriteString("Use the following relevant facts and preferences as background reference (verify against live tool output when making changes):\n\n")
	for _, e := range entries {
		cat := e.Category
		if cat == "" {
			cat = "memory"
		}
		fmt.Fprintf(&b, "### [%s] (score %.2f) `%s`\n%s\n\n", cat, e.Score, e.URI, strings.TrimSpace(e.Text))
	}
	return strings.TrimSpace(b.String())
}

type SearchHit struct {
	ContextType string  `json:"context_type"`
	URI         string  `json:"uri"`
	Level       int     `json:"level"`
	Score       float64 `json:"score"`
	Abstract    string  `json:"abstract"`
}

func (c *Client) Search(ctx context.Context, query, contextType string, limit int) ([]SearchHit, error) {
	return c.Find(ctx, query, "", contextType, limit)
}

// Find searches OpenViking via /api/v1/search/find, optionally scoped to targetURI
// (for example viking://~/memories/experiences for Experience memory).
func (c *Client) Find(ctx context.Context, query, targetURI, contextType string, limit int) ([]SearchHit, error) {
	if limit <= 0 {
		limit = 8
	}
	body := map[string]any{
		"query": query,
		"limit": limit,
	}
	if strings.TrimSpace(targetURI) != "" {
		body["target_uri"] = strings.TrimSpace(targetURI)
	}
	if contextType != "" {
		body["context_type"] = contextType
	}
	raw, err := c.doJSON(ctx, http.MethodPost, "/api/v1/search/find", body)
	if err != nil {
		return nil, err
	}
	var out struct {
		Memories  []SearchHit `json:"memories"`
		Resources []SearchHit `json:"resources"`
		Skills    []SearchHit `json:"skills"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	hits := append(out.Memories, out.Resources...)
	hits = append(hits, out.Skills...)
	return hits, nil
}

type RemoteSkill struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	URI         string `json:"uri"`
	SkillMDURI  string `json:"skill_md_uri"`
	Abstract    string `json:"abstract"`
}

func (c *Client) ListSkills(ctx context.Context) ([]RemoteSkill, error) {
	raw, err := c.doJSON(ctx, http.MethodGet, "/api/v1/skills", nil)
	if err != nil {
		return nil, err
	}
	var out struct {
		Skills []RemoteSkill `json:"skills"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	return out.Skills, nil
}

// AddSkill installs a skill into OpenViking from inline SKILL.md content or a Git URL
// (POST /api/v1/skills), equivalent to adding a skill package to OpenViking's skill library.
// Ingestion is queued by OpenViking (wait=false) so it never blocks on embedding models.
func (c *Client) AddSkill(ctx context.Context, data string) error {
	_, err := c.doJSON(ctx, http.MethodPost, "/api/v1/skills", map[string]any{
		"data": data,
		"wait": false,
	})
	return err
}

func (c *Client) ReadContent(ctx context.Context, uri string) (string, error) {
	path := "/api/v1/content/read?uri=" + url.QueryEscape(uri)
	raw, err := c.doJSON(ctx, http.MethodGet, path, nil)
	if err != nil {
		return "", err
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return string(raw), nil
	}
	return text, nil
}

// SaveTurn ensures an OpenViking session exists, appends the user/assistant turn,
// and commits it so OpenViking extracts long-term memories asynchronously.
func (c *Client) SaveTurn(ctx context.Context, sessionID, userText, assistantText string) error {
	ovSID := "ra-" + sessionID
	msgPath := "/api/v1/sessions/" + url.PathEscape(ovSID) + "/messages"

	postMsg := func(role, content string) error {
		_, err := c.doJSON(ctx, http.MethodPost, msgPath, map[string]any{
			"role":    role,
			"content": content,
		})
		return err
	}

	if err := postMsg("user", userText); err != nil {
		if strings.Contains(err.Error(), "404") || strings.Contains(strings.ToLower(err.Error()), "not found") {
			if _, cerr := c.doJSON(ctx, http.MethodPost, "/api/v1/sessions", map[string]any{
				"session_id": ovSID,
			}); cerr != nil {
				return fmt.Errorf("create openviking session: %w", cerr)
			}
			if err2 := postMsg("user", userText); err2 != nil {
				return err2
			}
		} else {
			return err
		}
	}
	if strings.TrimSpace(assistantText) != "" {
		if err := postMsg("assistant", assistantText); err != nil {
			return err
		}
	}
	_, err := c.doJSON(ctx, http.MethodPost, "/api/v1/sessions/"+url.PathEscape(ovSID)+"/commit", map[string]any{
		"keep_recent_count": 10,
	})
	return err
}
