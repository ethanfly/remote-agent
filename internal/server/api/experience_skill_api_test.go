package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ethanfly/remote-agent/internal/server/agent"
	"github.com/ethanfly/remote-agent/internal/server/api"
	srvcfg "github.com/ethanfly/remote-agent/internal/server/config"
	"github.com/ethanfly/remote-agent/internal/server/hub"
	"github.com/ethanfly/remote-agent/internal/server/sse"
	"github.com/ethanfly/remote-agent/internal/store"
)

func TestInstallExperienceSkillAPIAndInternalAuth(t *testing.T) {
	ctx := t.Context()
	st, err := store.Open(ctx, "sqlite://:memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := &srvcfg.Config{
		ListenAddr: "127.0.0.1:0", DatabaseURL: "sqlite://:memory:",
		SecretKey:         "test-secret-key-at-least-32-bytes-long-0123456789",
		AllowRegistration: true, SessionTTL: time.Hour,
	}
	broker := sse.NewBroker()
	h := hub.New(st, "test", nil)
	coord := agent.NewCoordinator(cfg, st, h, broker)
	srv := api.New(cfg, st, h, broker, coord, "test", nil, nil)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	hc := ts.Client()

	// Internal bridge endpoint requires bridge key (401 for user bearer too).
	if code, _ := doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/internal/freehand/ov-tool", "some-user-token", map[string]any{}); code != http.StatusUnauthorized {
		t.Fatalf("internal ov-tool without bridge key: %d", code)
	}
	// Unauthenticated install -> 401.
	if code, _ := doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/memory/install-experience-skill", "", nil); code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated install: %d", code)
	}

	// First user is admin.
	_, body := doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/auth/register", "", map[string]string{
		"username": "admin", "display_name": "Admin", "password": "password123",
	})
	var reg struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(body, &reg)
	adminTok := reg.Token
	if adminTok == "" {
		t.Fatalf("no admin token: %s", body)
	}

	// Second regular user -> 403 on install.
	_, body2 := doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/auth/register", adminTok, map[string]string{
		"username": "bob", "display_name": "Bob", "password": "password123",
	})
	_ = body2
	_, body3 := doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/auth/login", "", map[string]string{
		"username": "bob", "password": "password123",
	})
	var login2 struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(body3, &login2)
	if login2.Token != "" {
		if code, _ := doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/memory/install-experience-skill", login2.Token, nil); code != http.StatusForbidden {
			t.Fatalf("non-admin install: %d", code)
		}
	}

	// Admin installs -> 200, local skill enabled, remote push skipped since OpenViking unconfigured.
	code, body := doJSON(t, hc, http.MethodPost, ts.URL+"/api/v1/memory/install-experience-skill", adminTok, nil)
	if code != http.StatusOK {
		t.Fatalf("admin install failed: %d %s", code, body)
	}
	var resp struct {
		OK                  bool   `json:"ok"`
		OpenVikingInstalled bool   `json:"openviking_installed"`
		Warning             string `json:"warning"`
		Skill               struct {
			Name    string `json:"name"`
			Enabled bool   `json:"enabled"`
		} `json:"skill"`
	}
	_ = json.Unmarshal(body, &resp)
	if !resp.OK || resp.Skill.Name != "ov-experience-memory" || !resp.Skill.Enabled || resp.OpenVikingInstalled {
		t.Fatalf("unexpected install response: %+v", resp)
	}
}
