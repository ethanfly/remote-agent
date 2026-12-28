package api_test

import (
	"encoding/json"
	"testing"

	"github.com/ethanfly/remote-agent/internal/server/agent"
)

func TestExecutionSettingsAPI(t *testing.T) {
	ts, cfg := newReleaseServer(t)
	cfg.AgentMaxSteps, cfg.FreeHandMaxTurns = 16, 100
	admin := registerUser(t, ts.Client(), ts.URL, "settingsadmin")
	user := registerUser(t, ts.Client(), ts.URL, "settingsuser")
	type view struct {
		Settings   agent.ExecutionSettings `json:"settings"`
		Overridden bool                    `json:"overridden"`
	}
	request := func(method, token string, input any, want int) view {
		t.Helper()
		code, raw := doJSON(t, ts.Client(), method, ts.URL+"/api/v1/system/execution", token, input)
		var v view
		if code != want || (code == 200 && json.Unmarshal(raw, &v) != nil) {
			t.Fatalf("%s: status %d: %s", method, code, raw)
		}
		return v
	}
	defaults := view{Settings: agent.ExecutionSettings{FreeHandMaxTurns: 100, ClassicMaxSteps: 16, AutoCompact: true, RepeatGuard: true}}
	override := view{Settings: agent.ExecutionSettings{ClassicMaxSteps: 42}, Overridden: true}
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		request(method, "", nil, 401)
		request(method, user, override.Settings, 403)
	}
	if got := request("GET", admin, nil, 200); got != defaults {
		t.Fatal(got)
	}
	if got := request("PUT", admin, override.Settings, 200); got != override {
		t.Fatal(got)
	}
	request("PUT", admin, map[string]any{"classic_max_steps": 0}, 400)
	request("PUT", admin, agent.ExecutionSettings{FreeHandMaxTurns: -1}, 400)
	request("PUT", admin, agent.ExecutionSettings{ClassicMaxSteps: -2}, 400)
	if got := request("GET", admin, nil, 200); got != override {
		t.Fatal(got)
	}
	if got := request("DELETE", admin, nil, 200); got != defaults {
		t.Fatal(got)
	}
	if got := request("GET", admin, nil, 200); got != defaults {
		t.Fatal(got)
	}
}
