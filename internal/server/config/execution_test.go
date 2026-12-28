package config

import "testing"

func TestExecutionLimits(t *testing.T) {
	t.Setenv("SECRET_KEY", "fixture")
	for _, tc := range []struct {
		turns, steps         string
		wantTurns, wantSteps int
	}{
		{"", "", 0, 16}, {"0", "0", 0, 0}, {"101", "32", 101, 32},
		{"-1", "16", -1, 0}, {"100", "-2", -1, 0}, {"1.5", "", -1, 0}, {"", "oops", -1, 0},
	} {
		t.Setenv("FREEHAND_MAX_TURNS", tc.turns)
		t.Setenv("AGENT_MAX_STEPS", tc.steps)
		cfg, err := LoadFromEnv()
		if tc.wantTurns < 0 {
			if err == nil {
				t.Errorf("accepted invalid limits %+v", tc)
			}
		} else if err != nil || cfg.FreeHandMaxTurns != tc.wantTurns || cfg.AgentMaxSteps != tc.wantSteps {
			t.Errorf("limits %+v: unexpected settings, err=%v", tc, err)
		}
	}
}
