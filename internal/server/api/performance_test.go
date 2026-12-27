package api_test

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"github.com/ethanfly/remote-agent/internal/server/agent"
	"github.com/ethanfly/remote-agent/internal/server/sse"
	"github.com/ethanfly/remote-agent/internal/store"
	"net/http"
	"sort"
	"strings"
	"testing"
	"time"
)

func measurePerformance(t *testing.T, hc *http.Client, endpoint, token string, st *store.Store, sid string, broker *sse.Broker, coord *agent.Coordinator, firstChunk <-chan time.Time) {
	samples := map[string][]time.Duration{}
	record := func(name string, d time.Duration) { samples[name] = append(samples[name], d) }
	open := func(cursor string) (*bufio.Scanner, func()) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		req, err := http.NewRequestWithContext(ctx, "GET", endpoint+"/events?after="+cursor, nil)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := hc.Do(req)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		return bufio.NewScanner(res.Body), func() { cancel(); res.Body.Close() }
	}
	read := func(scan *bufio.Scanner, want, content string) string {
		var id, kind string
		for scan.Scan() {
			line := scan.Text()
			switch {
			case strings.HasPrefix(line, "id: "):
				id = line[4:]
			case strings.HasPrefix(line, "event: "):
				kind = line[7:]
			case strings.HasPrefix(line, "data: ") && kind == want:
				if id == "" || !strings.Contains(line, content) {
					t.Fatal("invalid frame", kind)
				}
				return id
			}
		}
		t.Fatalf("missing %s %v", want, scan.Err())
		return ""
	}
	for i := 0; i < 20; i++ {
		stream, stop := open("")
		read(stream, "snapshot", "")
		start := time.Now()
		status, _ := doJSON(t, hc, "POST", endpoint+"/messages", token, map[string]string{"content": "perf15-probe"})
		if status != 202 {
			t.Fatal(status)
		}
		record("ack", time.Since(start))
		read(stream, "assistant_delta", "首段")
		received := time.Now()
		select {
		case sent := <-firstChunk:
			record("prepare", sent.Sub(start))
			record("forward", received.Sub(sent))
		default:
			t.Fatal("missing upstream timestamp")
		}
		read(stream, "agent_done", "")
		record("complete", time.Since(start))
		stop()
		for coord.TurnActive(sid) {
			if time.Since(start) > 5*time.Second {
				t.Fatal("turn still active")
			}
			time.Sleep(time.Millisecond)
		}
	}
	for i := 0; i < 2000; i++ {
		msg := store.Message{ID: fmt.Sprintf("perf-%04d", i), SessionID: sid, Role: "user", Content: strings.Repeat("测", 340), CreatedAt: time.Now().UnixMilli() + int64(i)}
		if err := st.AppendMessage(context.Background(), &msg); err != nil {
			t.Fatal(err)
		}
	}
	load := func(name, query string) {
		start := time.Now()
		status, data := doJSON(t, hc, "GET", endpoint+query, token, nil)
		var page struct{ Messages []store.Message }
		if status != 200 || json.Unmarshal(data, &page) != nil {
			t.Fatal("history", status)
		}
		record(name, time.Since(start))
		n := len(page.Messages)
		if query == "" && n < 2000 || query != "" && n != 50 || page.Messages[n-1].ID != "perf-1999" {
			t.Fatal("invalid history", n)
		}
	}
	for i := 0; i < 20; i++ {
		load("full", "")
		stream, stop := open("")
		cursor := read(stream, "snapshot", "")
		stop()
		broker.PublishSession(sid, "session_updated", i)
		start := time.Now()
		stream, stop = open(cursor)
		if read(stream, "session_updated", fmt.Sprint(i)) == cursor {
			t.Fatal("duplicate cursor")
		}
		record("replay", time.Since(start))
		stop()
		start = time.Now()
		stream, stop = open("expired")
		read(stream, "snapshot", "")
		load("page", "?limit=50")
		record("restore", time.Since(start))
		stop()
	}
	for name, v := range samples {
		sort.Slice(v, func(i, j int) bool { return v[i] < v[j] })
		t.Logf("%s n=%d p50=%v p95=%v max=%v", name, len(v), v[9], v[18], v[19])
		limit := map[string]time.Duration{"ack": 100, "prepare": 300, "forward": 100, "restore": 1000, "replay": 3000}[name] * time.Millisecond
		measured := v[19]
		if name == "prepare" {
			measured = v[18]
		}
		if limit > 0 && measured >= limit {
			t.Errorf("%s %v >= %v", name, measured, limit)
		}
	}
}
