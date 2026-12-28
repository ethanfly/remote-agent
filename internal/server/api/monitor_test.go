package api

import (
	"encoding/json"
	"github.com/ethanfly/remote-agent/internal/server/agent"
	"github.com/ethanfly/remote-agent/internal/store"
	"testing"
)

func TestMonitorRetriesAndMissingUsage(t *testing.T) {
	var trace agent.ModelTrace
	if err := json.Unmarshal([]byte(`{"PrepareMS":2,"TotalMS":80,"FirstMS":50,"Attempts":[
 {"Model":"a","State":"模型首响应超时","MS":30},
 {"Model":"a","State":"熔断中"},
 {"Model":"b","State":"取消","Usage":{"total_tokens":9}},
 {"Model":"b","State":"成功","Usage":{"prompt_tokens":20,"completion_tokens":3}},
 {"Model":"b","State":"恢复探测 · 成功","Usage":{"prompt_tokens":10,"completion_tokens":2,"prompt_tokens_details":{"cached_tokens":3}}}]}`), &trace); err != nil {
		t.Fatal(err)
	}
	groups := map[string]*metrics{}
	aggregate(groups, trace, map[string]store.Price{"b": {Input: 2, Cache: 1, Output: 4}})
	a, b := groups["a"], groups["b"]
	if a.Count != 1 || a.Timeout != 1 || a.First.Known != 0 || a.Tokens.Known != 0 || a.Call.Sum != 30 {
		t.Fatal(a)
	}
	if b.Count != 3 || b.Success != 2 || b.First.Sum != 50 || b.Prepare.Sum != 2 || b.Total.Sum != 80 || b.Tokens.Sum != 44 || b.Cache.Known != 1 || b.Priced != 1 || b.Cost != 0.000025 {
		t.Fatal(b)
	}
}
