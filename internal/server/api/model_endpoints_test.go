package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ethanfly/remote-agent/internal/store"
)

func TestModelEndpointCatalog(t *testing.T) {
	ts, _ := newReleaseServer(t)
	hc := ts.Client()
	token := registerUser(t, hc, ts.URL, "owner1")
	other := registerUser(t, hc, ts.URL, "another")
	base := ts.URL + "/api/v1/models"
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-long-secret-key" {
			t.Error("wrong upstream key")
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == "/v1/models" {
			w.Write([]byte(`{"data":[{"id":"gpt-5"},{"id":"gpt-5"},{"id":"  "},{"id":"custom","supported_reasoning_efforts":["high","low"]},{"id":"plain"}]}`))
			return
		}
		var b map[string]any
		json.NewDecoder(r.Body).Decode(&b)
		if b["model"] != "custom" || b["reasoning_effort"] != "high" {
			t.Error(b)
		}
		w.Write([]byte(`{"choices":[{"message":{"content":"OK"}}]}`))
	}))
	defer up.Close()
	call := func(path string, body any, want int) []byte {
		t.Helper()
		method := "POST"
		if body == nil {
			method = "GET"
		}
		code, raw := doJSON(t, hc, method, base+path, token, body)
		if code != want || strings.Contains(string(raw), "fixture-long-secret-key") {
			t.Fatalf("%s: status %d, expected %d", path, code, want)
		}
		return raw
	}
	list := func() []store.ModelProfile {
		var data struct{ Models []store.ModelProfile }
		if err := json.Unmarshal(call("", nil, 200), &data); err != nil {
			t.Fatal(err)
		}
		return data.Models
	}
	if code, _ := doJSON(t, hc, "POST", base+"/endpoint", other, map[string]any{}); code != 403 {
		t.Fatal(code)
	}
	for _, name := range []string{"gpt-5", "plain"} {
		call("", map[string]any{"model": name, "base_url": up.URL + "/v1", "provider": "custom", "api_key": "fixture-long-secret-key"}, 201)
	}
	rows := list()
	if len(rows) != 2 || rows[0].EndpointID != rows[1].EndpointID || rows[0].AutoEffort != "medium" {
		t.Fatal(rows)
	}
	call("/discover", map[string]any{"model_id": rows[0].ID, "base_url": up.URL + "/other"}, 400)
	call("/test", map[string]any{"model_id": rows[0].ID, "base_url": up.URL + "/other"}, 400)
	var catalog struct {
		Models []struct {
			ID   string
			Hint string `json:"reasoning_hint"`
		}
	}
	json.Unmarshal(call("/discover", map[string]string{"model_id": rows[0].ID}, 200), &catalog)
	if len(catalog.Models) != 3 || catalog.Models[1].Hint != "high" {
		t.Fatal(catalog)
	}
	prev := map[string]int64{rows[0].ID: rows[0].UpdatedAt, rows[1].ID: rows[1].UpdatedAt}
	keep := rows[0]
	keep.IsDefault = false
	keep.ReasoningEffort = "low"
	added := store.ModelProfile{Model: "custom", ReasoningHint: "high", IsDefault: true}
	input := map[string]any{"endpoint_id": keep.EndpointID, "endpoint_name": "Studio", "provider": "custom", "base_url": up.URL + "/v1", "previous": prev, "models": []store.ModelProfile{keep, added}}
	call("/endpoint", input, 400)
	input["remove"] = []string{rows[1].ID}
	input["models"] = []store.ModelProfile{keep, added, added}
	call("/endpoint", input, 400)
	if got := list(); len(got) != 2 || !got[0].IsDefault || got[0].ID != rows[0].ID {
		t.Fatal("partial write")
	}
	input["models"] = []store.ModelProfile{keep, added}
	call("/endpoint", input, 200)
	call("/endpoint", input, 409)
	got := list()
	if len(got) != 2 || got[1].ID != keep.ID || got[1].ReasoningEffort != "low" || got[0].Model != "custom" || got[0].AutoEffort != "high" || got[0].EndpointName != "Studio" || !got[0].IsDefault || got[1].IsDefault || got[0].EndpointID != got[1].EndpointID {
		t.Fatal(got)
	}
	call("/test", map[string]string{"model_id": got[0].ID}, 200)
	input["endpoint_id"] = got[0].EndpointID
	input["previous"] = map[string]int64{got[0].ID: got[0].UpdatedAt, got[1].ID: got[1].UpdatedAt}
	input["remove"] = []string{}
	input["models"] = got
	input["base_url"] = up.URL + "/other"
	call("/endpoint", input, 400)
	input["base_url"] = up.URL + "/v1"
	call("/endpoint", input, 200)
	call("/test", map[string]string{"model_id": got[0].ID}, 200)
	call("/endpoint", map[string]any{"provider": "custom", "base_url": up.URL, "models": []store.ModelProfile{{Model: "a"}, {Model: "b"}}}, 200)
	if got := list(); len(got) != 4 || got[0].Model != "custom" {
		t.Fatal(got)
	}
}
