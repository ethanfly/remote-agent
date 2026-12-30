package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/boombuler/barcode/qr"
	"github.com/ethanfly/remote-agent/internal/agent/localagents"
	"github.com/ethanfly/remote-agent/internal/server/agent"
	"github.com/ethanfly/remote-agent/internal/server/auth"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
	"image/png"
	"strconv"
	"strings"
	"sync"
	"time"
)

func wxImage(content string) string {
	if content == "" {
		return ""
	}
	code, err := qr.Encode(content, qr.M, qr.Auto)
	var b bytes.Buffer
	if err != nil || png.Encode(&b, code) != nil {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(b.Bytes())
}

type wxChannel struct {
	native *nativeRun
	sync.Mutex
	jobs                              sync.WaitGroup
	binding, code, pending, challenge string
	expires, issued                   time.Time
	attempts                          int
	running                           string
}
type wxNative struct {
	Pending  bool
	Provider localagents.Provider
	ID       string
}
type wxMapping struct {
	Sources  map[string]string
	Native   map[string]wxNative
	Sender   string
	Projects []string
	Sessions []string
	Current  int
	sealed   string
}

func (s *Server) wxRead(owner, binding string) (m wxMapping, ok bool) {
	data, err := s.store.WeixinChat(binding)
	if err != nil {
		return m, false
	}
	if data == "" {
		return m, true
	}
	buf, _ := base64.StdEncoding.DecodeString(data)
	raw, err := s.wxBox(owner).Open(nil, nil, buf, []byte("chat:"+binding))
	if err != nil || json.Unmarshal(raw, &m) != nil {
		return wxMapping{}, false
	}
	m.sealed = data
	return m, true
}
func (s *Server) wxWrite(owner, binding string, m *wxMapping) bool {
	raw, _ := json.Marshal(m)
	data := base64.StdEncoding.EncodeToString(s.wxBox(owner).Seal(nil, nil, raw, []byte("chat:"+binding)))
	if !s.store.SaveWeixinChat(binding, m.sealed, data) {
		return false
	}
	m.sealed = data
	return true
}
func (s *Server) wxView(owner string, c *wxChannel) map[string]any {
	c.Lock()
	defer c.Unlock()
	if c.binding == "" {
		return nil
	}
	m, ok := s.wxRead(owner, c.binding)
	if !ok {
		return nil
	}
	view := map[string]any{"sender": m.Sender, "projects": m.Projects}
	if time.Now().Before(c.expires) && m.Sender == "" {
		view["code"] = c.code
		view["pending"] = c.pending
	}
	return view
}
func (s *Server) wxProject(ctx context.Context, owner, id string) (*store.ChatSession, *store.Device, bool) {
	cs, err := s.store.GetChatSession(ctx, id)
	if err != nil || cs == nil || cs.UserID != owner || cs.Project == nil {
		return nil, nil, false
	}
	d, err := s.store.GetDeviceByID(ctx, cs.DeviceID)
	if err != nil || d == nil || d.OwnerID != owner || d.RevokedAt != 0 || d.Status == "revoked" || d.Paused || !cs.Project.Valid(d) {
		return nil, nil, false
	}
	u, err := s.store.GetUserByID(ctx, owner)
	if err != nil || u == nil {
		return nil, nil, false
	}
	role, ok := s.store.GetUserDeviceRole(ctx, u, d)
	return cs, d, ok && role.CanOperate()
}

// Recheck the original web grant for derived conversations.
func (s *Server) wxGranted(ctx context.Context, owner string, m wxMapping, id string) (*store.ChatSession, *store.Device, bool) {
	cs, d, ok := s.wxProject(ctx, owner, id)
	if !ok {
		return nil, nil, false
	}
	source := m.Sources[id]
	for _, grant := range m.Projects {
		if grant == id {
			return cs, d, true
		}
	}
	for _, grant := range m.Projects {
		if source != "" && grant != source {
			continue
		}
		// Legacy mappings lack a source. Require identical project settings.
		original, err := s.store.GetChatSession(ctx, grant)
		if err == nil && original != nil && original.UserID == owner && original.DeviceID == d.ID && original.Project != nil && *original.Project == *cs.Project {
			if m.Sources != nil {
				m.Sources[id] = grant
			}
			return cs, d, true
		}
	}
	return nil, nil, false
}

func (s *Server) wxProjectsValid(ctx context.Context, owner string, ids []string) bool {
	if len(ids) == 0 || len(ids) > 10 {
		return false
	}
	seen := make(map[string]bool)
	for _, id := range ids {
		if seen[id] {
			return false
		}
		seen[id] = true
		if _, _, ok := s.wxProject(ctx, owner, id); !ok {
			return false
		}
	}
	return true
}

// Keep the project list as the numbered prefix, followed by still-authorized derived sessions.
func (s *Server) wxUpdateProjects(ctx context.Context, l *wxLogin, owner string, ids []string) bool {
	c := &l.chat
	c.Lock()
	defer c.Unlock()
	if !l.bound || c.running != "" || !s.wxOwner(ctx, owner, l.device) || !s.wxProjectsValid(ctx, owner, ids) {
		return false
	}
	m, ok := s.wxRead(owner, c.binding)
	if !ok || m.Sender == "" || m.Current < 0 || m.Current >= len(m.Sessions) {
		return false
	}
	active := m.Sessions[m.Current]
	old := m.Sessions
	m.Projects, m.Sessions, m.Current = ids, append([]string(nil), ids...), 0
	keep := make(map[string]bool)
	for _, id := range ids {
		keep[id] = true
		// Explicitly granting a derived session makes it an independent project.
		delete(m.Sources, id)
	}
	for _, id := range old {
		if !keep[id] && keep[m.Sources[id]] {
			m.Sessions = append(m.Sessions, id)
		}
	}
	if len(m.Sessions) > 100 {
		return false
	}
	for i, id := range m.Sessions {
		keep[id] = true
		if id == active {
			m.Current = i
		}
	}
	for id := range m.Sources {
		if !keep[id] {
			delete(m.Sources, id)
		}
	}
	for id := range m.Native {
		if !keep[id] {
			delete(m.Native, id)
		}
	}
	if !s.wxWrite(owner, c.binding, &m) {
		return false
	}
	s.logger.Info("微信项目授权已修改", "owner", owner, "projects", len(ids))
	return true
}

func (s *Server) wxPair(ctx context.Context, l *wxLogin, owner, action, code string, ids []string) bool {
	c := &l.chat
	c.Lock()
	defer c.Unlock()
	if !l.bound || l.state.Load() != "connected" || !s.wxOwner(ctx, owner, l.device) {
		return false
	}
	m, ok := s.wxRead(owner, c.binding)
	if !ok || m.Sender != "" {
		return false
	}
	if action == "pair" {
		if time.Since(c.issued) < 30*time.Second {
			return false
		}
		c.issued = time.Now()
		c.expires = c.issued.Add(3 * time.Minute)
		c.attempts = 0
		c.code, c.pending, c.challenge = rand.Text()[:10], "", ""
		return true
	}
	if c.pending == "" || time.Now().After(c.expires) || len(ids) == 0 || len(ids) > 10 {
		return false
	}
	if code != c.challenge {
		c.attempts++
		if c.attempts >= 5 {
			c.pending = ""
		}
		return false
	}
	if !s.wxProjectsValid(ctx, owner, ids) {
		return false
	}
	m.Sender = c.pending
	m.Projects = ids
	m.Sessions = append([]string(nil), ids...)
	if !s.wxWrite(owner, c.binding, &m) {
		return false
	}
	c.pending, c.challenge = "", ""
	s.logger.Info("微信配对确认", "owner", owner, "projects", len(ids))
	return true
}
func (s *Server) weixinChat(ctx context.Context, in WeixinInput, reply func(string) error) error {
	v, ok := s.wx.users.Load(in.Owner)
	if !ok {
		return errWxUnavailable
	}
	c := &v.(*wxLogin).chat
	c.Lock()
	answer := s.wxDispatch(ctx, c, in, reply)
	c.Unlock()
	return wxSend(answer, reply)
}
func wxSend(text string, reply func(string) error) error {
	chars := []rune(text)
	for len(chars) > 0 {
		n := min(len(chars), 900)
		part := string(chars[:n])
		chars = chars[n:]
		if strings.TrimSpace(part) != "" {
			if err := reply(part); err != nil {
				return err
			}
		}
	}
	return nil
}
func (s *Server) wxDispatch(ctx context.Context, c *wxChannel, in WeixinInput, reply func(string) error) string {
	m, ok := s.wxRead(in.Owner, in.Binding)
	if !ok || in.Binding != c.binding {
		return "渠道不可用"
	}
	if m.Sender == "" {
		return c.acceptCode(in)
	}
	return s.wxCommand(ctx, c, in, reply, m)
}

func (c *wxChannel) acceptCode(in WeixinInput) string {
	if c.code == "" || time.Now().After(c.expires) || c.attempts >= 5 {
		return ""
	}
	c.attempts++
	if in.Text != c.code {
		if c.attempts == 5 {
			c.code = ""
			return "尝试次数已用完，请在网页重新生成配对码"
		}
		return "请发送网页上的配对码"
	}
	c.attempts = 0
	c.pending, c.code, c.challenge = in.Sender, "", rand.Text()[:10]
	return "请在网页核对并确认：" + c.challenge
}

func (s *Server) wxCommand(ctx context.Context, c *wxChannel, in WeixinInput, reply func(string) error, m wxMapping) string {
	if in.Sender != m.Sender {
		return ""
	}
	if len(m.Sessions) == 0 || m.Current < 0 || m.Current >= len(m.Sessions) {
		return "渠道不可用"
	}
	if m.Sources == nil {
		m.Sources = make(map[string]string)
	}
	if c.native != nil && in.Text == "状态" {
		s.native.Lock()
		defer s.native.Unlock()
		return c.native.Status
	}
	if in.Text == "停止" {
		if c.native != nil {
			c.native.cancel()
			return "已请求停止"
		}
		if c.running != "" && s.coord.StopTurn(c.running) {
			return "已请求停止，请核查已执行的操作"
		}
		return "没有正在执行的微信任务"
	}
	if in.Text == "帮助" {
		return "发送「设备」查看已授权的设备和项目，发送「切换 2」选择对应项目。「继续」接着执行当前任务，「继续 1」选择会话 1。会话列表 · 新建 · 状态 · 停止 · Agent列表 · 切换 codex/claude/pi/opencode/antigravity/valimart/remote。权限跟随当前设备，需要审批时请回网页或设备确认。"
	}
	const denied = "项目授权失效或设备已暂停，请回网页检查"
	const failed = "会话保存失败，请回网页核查"
	if in.Text == "设备" || in.Text == "设备列表" || in.Text == "会话列表" {
		var lines []string
		for i, id := range m.Sessions {
			cs, d, ok := s.wxGranted(ctx, in.Owner, m, id)
			if !ok {
				continue
			}
			if in.Text != "会话列表" && i >= len(m.Projects) {
				break
			}
			state := "离线"
			if d.Status == "online" {
				state = "在线"
			}
			if d.Policy.FullControl {
				state += " · 完全控制"
			}
			if i == m.Current || in.Text != "会话列表" && m.Sources[m.Sessions[m.Current]] == id {
				state += " · 当前"
			}
			lines = append(lines, fmt.Sprintf("%d %s / %s · %s（%s）", i+1, d.Name, cs.Project.Name, cs.Title, state))
		}
		if len(lines) == 0 {
			return denied
		}
		if in.Text != "会话列表" {
			lines = append(lines, "发送「切换 序号」选择设备和项目")
		}
		return strings.Join(lines, "\n")
	}
	if c.running != "" {
		return "正在执行，发送「停止」取消，审批请回网页或设备"
	}
	fields := strings.Fields(in.Text)
	if len(fields) == 0 {
		return "请输入文字"
	}
	if in.Text == "Agent列表" || in.Text == "代理列表" {
		_, d, ok := s.wxGranted(ctx, in.Owner, m, m.Sessions[m.Current])
		if !ok {
			return denied
		}
		if d.Policy.AgentCenterOwner != in.Owner || !s.hub.SupportsTool(d.ID, proto.AgentChat) {
			return "remote · 原生 Agent 未授权或执行端不可用"
		}
		return "remote · codex · claude · pi · opencode · antigravity · valimart（需本机安装和逐轮确认），发送「切换 codex」新建"
	}
	current := m.Native[m.Sessions[m.Current]]
	if len(fields) == 2 && fields[0] == "切换" {
		switch fields[1] {
		case "remote", "codex", "claude", "pi", "opencode", "antigravity", "valimart":
			current = wxNative{}
			if fields[1] != "remote" {
				current.Provider = localagents.Provider(fields[1])
			}
			in.Text = "新建"
			fields = []string{"新建"}
		}
	}
	// Bare 继续 is a prompt for the current task. 继续 <number> selects a session.
	if fields[0] == "切换" || (fields[0] == "继续" && len(fields) > 1) {
		if len(fields) != 2 {
			return "请发送「切换 设备序号」或「继续 会话序号」"
		}
		n, err := strconv.Atoi(fields[1])
		if err != nil || n < 1 || n > len(m.Sessions) || fields[0] == "切换" && n > len(m.Projects) {
			return "序号无效"
		}
		selected, device, ok := s.wxGranted(ctx, in.Owner, m, m.Sessions[n-1])
		if !ok {
			return denied
		}
		if m.Native[selected.ID].Provider != "" && !nativeAllowed(&store.User{ID: in.Owner}, device, selected.Project.Root) {
			return "原生 Agent 未授权"
		}
		m.Current = n - 1
		if !s.wxWrite(in.Owner, in.Binding, &m) {
			return failed
		}
		return fmt.Sprintf("已选择会话 %d · %s / %s", n, device.Name, selected.Project.Name)
	}
	cs, d, ok := s.wxGranted(ctx, in.Owner, m, m.Sessions[m.Current])
	if !ok {
		return denied
	}
	switch in.Text {
	case "状态":
		return fmt.Sprintf("空闲 · %s / %s · 会话 %d · %s", d.Name, cs.Project.Name, m.Current+1, cs.Title)
	case "新建":
		if current.Provider != "" && (!nativeAllowed(&store.User{ID: in.Owner}, d, cs.Project.Root) || !s.hub.SupportsTool(d.ID, proto.AgentChat)) {
			return "原生 Agent 未授权或执行端不可用"
		}
		if len(m.Sessions) >= 100 {
			return "会话已达上限，请继续已有会话"
		}
		next := &store.ChatSession{ID: auth.NewID("chat"), Project: cs.Project, DeviceID: d.ID, UserID: in.Owner, Title: fmt.Sprintf("微信对话 %d", len(m.Sessions)+1)}
		if current.Provider != "" {
			if m.Native == nil {
				m.Native = map[string]wxNative{}
			}
			m.Native[next.ID] = wxNative{Provider: current.Provider}
			next.Title = string(current.Provider) + " · " + next.Title
		}
		if s.store.CreateChatSession(ctx, next) != nil {
			return failed
		}
		source := m.Sources[cs.ID]
		if source == "" {
			source = cs.ID
		}
		m.Sources[next.ID] = source
		m.Current = len(m.Sessions)
		m.Sessions = append(m.Sessions, next.ID)
		if !s.wxWrite(in.Owner, in.Binding, &m) {
			return failed
		}
		return "已新建并切换到" + next.Title
	}
	if len(in.Text) > 8000 || strings.HasPrefix(in.Text, "/") || strings.HasPrefix(in.Text, "批准") || strings.Contains(in.Text, "全控") {
		return "仅支持普通文本（最多 8000 字节），审批请回网页或设备"
	}
	u, err := s.store.GetUserByID(ctx, in.Owner)
	if err != nil || u == nil {
		return denied
	}
	checkGrant := func(checkCtx context.Context) bool {
		latest, ok := s.wxRead(in.Owner, in.Binding)
		if !ok || latest.Sender != in.Sender || latest.Current < 0 || latest.Current >= len(latest.Sessions) || latest.Sessions[latest.Current] != cs.ID || !s.wxOwner(checkCtx, in.Owner, in.Device) {
			return false
		}
		project, device, ok := s.wxGranted(checkCtx, in.Owner, latest, cs.ID)
		return ok && device.ID == d.ID && *project.Project == *cs.Project
	}
	if current.Provider != "" {
		if current.Pending {
			return "上次新建结果未确认，请回网页检查历史或明确发送「新建」"
		}
		if current.ID == "" {
			current.Pending = true
			m.Native[cs.ID] = current
			if !s.wxWrite(in.Owner, in.Binding, &m) {
				return failed
			}
		}
		q := localagents.Chat{Device: d.ID, Root: cs.Project.Root, Provider: current.Provider, ID: current.ID, Prompt: in.Text}
		wxKey := fmt.Sprintf("wx-%x", sha256.Sum256([]byte(in.Binding+"/"+in.ID)))[:32]
		run := s.startNative(agent.WechatContext(ctx, checkGrant), u, d, q, wxKey)
		if run == nil {
			if current.Pending {
				current.Pending = false
				m.Native[cs.ID] = current
				if !s.wxWrite(in.Owner, in.Binding, &m) {
					return failed
				}
			}
			return "设备不可用、未授权或会话忙"
		}
		c.native = run
		c.running = cs.ID
		c.jobs.Add(1)
		go func() {
			defer c.jobs.Done()
			<-run.done
			c.Lock()
			c.native = nil
			c.running = ""
			answer := run.Status
			if c.binding != in.Binding || ctx.Err() != nil {
				c.Unlock()
				return
			}
			if run.ID != "" {
				current.Pending = false
				current.ID = run.ID
				m.Native[cs.ID] = current
				if s.wxWrite(in.Owner, in.Binding, &m) {
					answer = run.Text
				} else {
					answer = failed
				}
			}
			c.Unlock()
			if _, latest, ok := s.wxGranted(ctx, in.Owner, m, cs.ID); ok && nativeAllowed(u, latest, q.Root) && checkGrant(ctx) {
				if wxSend(answer, reply) != nil {
					s.logger.Warn("微信回复失败", "owner", in.Owner)
				}
			}
		}()
		return "已提交，请在设备确认。如有待审批请求，请在网页或设备处理。"
	}
	if s.coord.SessionAgentEngine(cs) == agent.EngineFreeHand && s.coord.SessionBashTarget(cs) == agent.TargetSandbox {
		return "微信仅支持远程设备，请在网页将此会话的执行位置切回远程设备。"
	}
	model, err := s.coord.ResolveModel(ctx, cs.Project.Model)
	if err != nil || model == nil || model.ProfileID != cs.Project.Model {
		return "项目模型不可用"
	}
	turn, finish := s.coord.BeginTurn(cs.ID)
	if turn == nil {
		return "会话忙，请稍后再试"
	}
	if !s.coord.StartRun(cs.ID, cs.UserID) {
		finish()
		return "会话忙，请稍后再试"
	}
	c.running = cs.ID
	c.jobs.Add(1)
	go func() {
		defer c.jobs.Done()
		turn, cancel := context.WithCancel(turn)
		defer cancel()
		stop := context.AfterFunc(ctx, cancel)
		defer stop()
		var answer string
		s.coord.RunAgentTurnWithAttachments(agent.WechatContext(turn, checkGrant), u, d, cs, in.Text, model.ProfileID, nil, agent.Route{Primary: model, Answer: &answer})
		if turn.Err() != nil {
			answer = "本轮已停止"
		} else if strings.TrimSpace(answer) == "" {
			answer = "执行失败或无文本回复，请回网页查看会话及审批记录"
		}
		c.Lock()
		stop()
		finish()
		c.running = ""
		c.Unlock()
		if ctx.Err() == nil && checkGrant(ctx) {
			if err := wxSend(answer, reply); err != nil {
				s.logger.Warn("微信回复失败", "owner", in.Owner)
			}
		}
	}()
	return ""
}
