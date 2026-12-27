package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ethanfly/remote-agent/internal/server/config"
)

const firstEvent = "data: " + `{"choices":[{"delta":{"content":"片段"}}]}` + "\n\n"

func TestStreamFragments(t *testing.T) {
	input := firstEvent + `data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"b","function":{"name":"read","arguments":"{}"}},{"index":0,"id":"a","function":{"name":"li","arguments":"{\"x\":"}}]}}]}
data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"name":"st","arguments":"1}"}}]},"finish_reason":"tool_calls"}]}
data: [DONE]
`
	for _, tc := range []struct {
		body  string
		valid bool
	}{
		{input, true}, {firstEvent, false}, {strings.Replace(input, "1}", "1", 1), false}, {strings.Replace(input, "tool_calls\"}]}", "length\"}]}", 1), false},
	} {
		var result chatMsg
		var emitted string
		err := readStream(strings.NewReader(tc.body), &result, func(s string) { emitted += s }, func() {})
		if (err == nil) != tc.valid || emitted != "片段" || result.Content != emitted {
			t.Fatalf("%v %+v", err, result)
		}
		if tc.valid && (len(result.ToolCalls) != 2 || result.ToolCalls[0].Function.Name != "list" || result.ToolCalls[0].Function.Arguments != `{"x":1}` || result.ToolCalls[1].ID != "b") {
			t.Fatal(result)
		}
	}
}

func TestModelFallback(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body chatCompletionReq
		json.NewDecoder(r.Body).Decode(&body)
		if body.Stream {
			http.Error(w, "stream is not supported", 400)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"content":"完成"}}]}`)
	}))
	defer server.Close()
	c := NewCoordinator(&config.Config{}, nil, nil, nil)
	result, err := c.callLLM(context.Background(), &ResolvedLLM{BaseURL: server.URL}, nil, nil, func(string) {})
	if err != nil || result.Content != "完成" {
		t.Fatal(result, err)
	}
	if !errors.Is(modelError(429, []byte("image not supported")), errLimited) || !errors.Is(modelError(400, []byte("image not supported")), errVision) {
		t.Fatal("classification")
	}
}

func TestModelTimeouts(t *testing.T) {
	for _, stage := range []string{"连接", "首响应", "流空闲", "总时限"} {
		t.Run(stage, func(t *testing.T) {
			cfg := &config.Config{}
			limit := 100 * time.Millisecond
			switch stage {
			case "连接":
				cfg.LLMConnectTimeout = limit
			case "首响应":
				cfg.LLMFirstTimeout = limit
			case "流空闲":
				cfg.LLMIdleTimeout = limit
			case "总时限":
				cfg.LLMTotalTimeout = limit
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				json.NewDecoder(r.Body).Decode(&map[string]any{})
				w.Header().Set("Content-Type", "text/event-stream")
				if stage == "流空闲" {
					fmt.Fprint(w, firstEvent)
				}
				w.(http.Flusher).Flush()
				<-r.Context().Done()
			}))
			defer server.Close()
			c := NewCoordinator(cfg, nil, nil, nil)
			if stage == "连接" {
				c.httpC.Transport = &http.Transport{DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
					time.Sleep(250 * time.Millisecond)
					return nil, errors.New("dial")
				}}
			}
			result, err := c.callLLM(context.Background(), &ResolvedLLM{BaseURL: server.URL}, nil, nil, func(string) {})
			if err == nil || !strings.Contains(err.Error(), stage) || stage == "流空闲" && result.Content != "片段" {
				t.Fatal(result, err)
			}
		})
	}
}
