package api

import (
	"encoding/json"
	"github.com/ethanfly/remote-agent/internal/server/agent"
	"github.com/ethanfly/remote-agent/internal/store"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type tally struct{ Sum, Known int64 }

func validToken(n *int64) bool { return n != nil && *n >= 0 && *n <= 1e12 }
func (t *tally) add(n *int64) {
	if validToken(n) {
		t.Sum += *n
		t.Known++
	}
}

type metrics struct {
	Count, Success, Timeout                                   int64
	First, Prepare, Call, Total, Input, Output, Tokens, Cache tally
	Cost                                                      float64
	Priced                                                    int64
	Price                                                     *store.Price
}

func aggregate(groups map[string]*metrics, t agent.ModelTrace, prices map[string]store.Price) {
	last := len(t.Attempts) - 1
	for last >= 0 && (t.Attempts[last] == nil || t.Attempts[last].State == "熔断中") {
		last--
	}
	for i, a := range t.Attempts {
		if a == nil || a.State == "熔断中" || a.Model == "" || scheduleSecret.MatchString(a.Model) {
			continue
		}
		g := groups[a.Model]
		if g == nil {
			g = &metrics{}
			groups[a.Model] = g
			if p, ok := prices[a.Model]; ok {
				g.Price = &p
			}
		}
		g.Count++
		state := strings.TrimPrefix(a.State, "恢复探测 · ")
		if state == "成功" {
			g.Success++
		} else if strings.Contains(state, "超时") {
			g.Timeout++
		}
		g.Call.add(&a.MS)
		if i == last {
			g.First.add(t.FirstMS)
			g.Prepare.add(&t.PrepareMS)
			g.Total.add(&t.TotalMS)
		}
		u := a.Usage
		if u == nil {
			continue
		}
		hit := u.Hit
		if hit == nil {
			hit = u.Details.Cached
		}
		if validToken(hit) && validToken(u.Input) && *hit > *u.Input {
			hit = nil
		}
		g.Input.add(u.Input)
		g.Output.add(u.Output)
		g.Cache.add(hit)
		if !validToken(u.Input) || !validToken(u.Output) {
			g.Tokens.add(u.Total)
			continue
		}
		total := *u.Input + *u.Output
		if u.Total != nil {
			g.Tokens.add(u.Total)
		} else {
			g.Tokens.add(&total)
		}
		p := g.Price
		if p == nil {
			continue
		}
		var cached int64
		if validToken(hit) {
			cached = *hit
		} else if p.Input != p.Cache && *u.Input != 0 {
			continue
		}
		g.Cost += (float64(*u.Input-cached)*p.Input + float64(cached)*p.Cache + float64(*u.Output)*p.Output) / 1e6
		g.Priced++
	}
}
func (s *Server) handleMonitor(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	owner := currentUser(r).ID
	ctx := r.Context()
	q, queryErr := url.ParseQuery(r.URL.RawQuery)
	if queryErr != nil || len(q) != 2 || len(q["from"]) != 1 || len(q["to"]) != 1 {
		writeError(w, 400, "请各提供一个开始日期和结束日期")
		return
	}
	from, e := time.Parse(time.DateOnly, q.Get("from"))
	end, err := time.Parse(time.DateOnly, q.Get("to"))
	to := end.AddDate(0, 0, 1)
	if e != nil || err != nil || !from.Before(to) || to.Sub(from) > 31*24*time.Hour {
		writeError(w, 400, "请选择 1 至 31 天")
		return
	}
	prices, e := s.store.Prices(ctx, owner)
	if e != nil {
		writeError(w, 500, "价格读取失败")
		return
	}
	groups := map[string]*metrics{}
	e = s.store.Monitor(ctx, owner, from.UnixMilli(), to.UnixMilli(), func(_ int64, data string) error {
		var t agent.ModelTrace
		if err := json.Unmarshal([]byte(data), &t); err != nil {
			return err
		}
		if t.Owner == owner {
			aggregate(groups, t, prices)
		}
		return nil
	})
	if e != nil {
		writeError(w, 500, "读取失败或超过五万条，请缩短日期范围")
		return
	}
	if r.Method == "POST" {
		var p struct {
			Model                string
			Input, Output, Cache *float64
		}
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
		d.DisallowUnknownFields()
		ok := func(x *float64) bool { return x != nil && *x >= 0 && *x <= 1e8 }
		if d.Decode(&p) != nil || d.Decode(new(any)) != io.EOF || len(p.Model) > 256 || groups[p.Model] == nil || !ok(p.Input) || !ok(p.Output) || !ok(p.Cache) {
			writeError(w, 400, "请选择本人已使用的模型，填写三项有效价格")
			return
		}
		if s.store.SetPrice(ctx, owner, p.Model, store.Price{Input: *p.Input, Output: *p.Output, Cache: *p.Cache}) != nil {
			writeError(w, 500, "未能保存价格")
			return
		}
		writeJSON(w, 200, true)
		return
	}
	writeJSON(w, 200, groups)
}
