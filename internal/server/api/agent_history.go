package api

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/ethanfly/remote-agent/internal/agent/localagents"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
	"github.com/go-chi/chi/v5"
	"io"
	"net/http"
	"sort"
	"strings"
)

type historyMeta struct {
	Alias    string
	Pinned   bool
	Archived bool
}
type historyRow struct {
	localagents.Summary
	Meta historyMeta
}

func (s *Server) handleAgentHistory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	user := currentUser(r)
	d, _, ok := s.loadDeviceWithRole(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	authorized := func(device *store.Device) bool {
		return device != nil && device.OwnerID == user.ID && device.Policy.AgentCenterOwner == user.ID && !device.Paused && device.RevokedAt == 0
	}
	if !authorized(d) {
		writeError(w, 403, "仅已授权的设备本人可查看")
		return
	}
	var in struct {
		Provider                 localagents.Provider
		Root, ID, Search, Filter string
		Offset                   int
		Latest                   bool
		Meta                     *historyMeta
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
		writeError(w, 400, "请求格式错误")
		return
	}
	project := store.Project{Name: "history", Root: in.Root}
	validScope := func(dev *store.Device) bool {
		if in.Root == "*" {
			return len(dev.AllowedRoots) == 1 && dev.AllowedRoots[0] == "*"
		}
		return in.Root != "" && project.Valid(dev)
	}
	if _, err := localagents.Lookup(in.Provider); err != nil || !validScope(d) || in.Latest && (in.ID == "" || in.Offset != 0) || len(in.Search) > 256 || in.Offset < 0 || in.Offset > 1000000 || in.ID != "" && (len(in.ID) != 64 || !localagents.ValidSessionID(in.ID)) || in.Meta != nil && (in.ID == "" || len(in.Meta.Alias) > 160) {
		writeError(w, 400, "请检查授权项目和会话参数")
		return
	}
	if !s.hub.IsOnline(d.ID) || !s.hub.SupportsTool(d.ID, proto.AgentHistory) {
		writeError(w, 409, "请连接并更新执行端")
		return
	}
	q := localagents.HistoryQuery{Device: d.ID, Provider: in.Provider, Root: in.Root, ID: in.ID, Offset: in.Offset, Latest: in.Latest}
	args, _ := json.Marshal(q)
	rec, err := s.coord.AgentHistory(r.Context(), user, d, args)
	if err != nil || rec.Status != proto.CallStatusSucceeded {
		writeError(w, 409, "无法读取，请检查目录、会话、审批和设备连接")
		return
	}
	latest, err := s.store.GetDeviceByID(r.Context(), d.ID)
	if err != nil || !authorized(latest) || !validScope(latest) {
		writeError(w, 403, "授权已撤销")
		return
	}
	var page localagents.History
	if json.Unmarshal(rec.RawOutput, &page) != nil || len(page.Items) > 1000 || len(page.Messages) > 20 || in.ID != "" && (len(page.Items) != 1 || page.Items[0].ID != in.ID) {
		writeError(w, 502, "设备响应无效")
		return
	}
	var items []historyRow
	for _, item := range page.Items {
		if !localagents.ValidSessionID(item.ID) || len(item.ID) != 64 {
			writeError(w, 502, "会话标识无效")
			return
		}
		key := fmt.Sprintf("history.%x", sha256.Sum256([]byte(strings.Join([]string{user.ID, d.ID, string(in.Provider), item.ID}, "/"))))
		row := historyRow{Summary: item, Meta: historyMeta{Archived: item.Archived}}
		if in.Meta != nil {
			row.Meta = *in.Meta
			row.Meta.Alias = localagents.Clean(row.Meta.Alias, 160)
			err = s.store.SetSetting(r.Context(), key, row.Meta)
		} else {
			_, err = s.store.GetSetting(r.Context(), key, &row.Meta)
		}
		if err != nil {
			writeError(w, 500, "读取或保存会话标记失败")
			return
		}
		if in.ID == "" {
			if in.Filter == "active" && row.Meta.Archived || in.Filter == "archived" && !row.Meta.Archived {
				continue
			}
			if !strings.Contains(strings.ToLower(strings.Join([]string{row.Meta.Alias, item.Title, item.Project, item.Preview}, "\n")), strings.ToLower(in.Search)) {
				continue
			}
		}
		items = append(items, row)
	}
	if in.ID == "" {
		sort.SliceStable(items, func(i, j int) bool { return items[i].Meta.Pinned && !items[j].Meta.Pinned })
		items = items[min(in.Offset, len(items)):]
		page.More = len(items) > 20
		items = items[:min(len(items), 20)]
		page.Messages = nil
	}
	writeJSON(w, 200, map[string]any{"Items": items, "More": page.More, "Limited": page.Limited, "Messages": page.Messages, "Start": page.Start, "DefaultRoot": page.DefaultRoot})
}
