package api

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"github.com/ethanfly/remote-agent/internal/server/weixin"
	"github.com/ethanfly/remote-agent/internal/store"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type weixinService struct {
	client weixin.Client
	users  sync.Map
	ctx    context.Context
	stop   context.CancelFunc
	handle func(context.Context, WeixinInput, func(string) error) error
}
type WeixinInput struct{ Owner, Device, Bot, Sender, ID, Text, Binding string }
type wxLogin struct {
	chat wxChannel
	sync.Mutex
	qr, content, device string
	expires             time.Time
	state               atomic.Value
	cancel              context.CancelFunc
	done                chan struct{}
	bound               bool
}
type wxSession struct{ Device, Bot, Token, Cursor string }

func (s *Server) wxBox(owner string) cipher.AEAD {
	block, _ := aes.NewCipher(s.notificationKey(owner, "weixin"))
	box, _ := cipher.NewGCMWithRandomNonce(block)
	return box
}
func (s *Server) wxPayload(a store.WeixinAccount, session wxSession) string {
	raw, _ := json.Marshal(session)
	return base64.StdEncoding.EncodeToString(s.wxBox(a.Owner).Seal(nil, nil, raw, []byte(a.Binding+a.BotKey)))
}
func (s *Server) initWeixin() {
	s.wx.handle = s.weixinChat
	s.wx.ctx, s.wx.stop = context.WithCancel(context.Background())
	s.wx.client = weixin.Client{HTTP: &http.Client{Transport: noticeClient.Transport}}
	s.restoreWeixin()
}
func (s *Server) openWeixin(a store.WeixinAccount) (wxSession, bool) {
	data, _ := base64.StdEncoding.DecodeString(a.Payload)
	raw, err := s.wxBox(a.Owner).Open(nil, nil, data, []byte(a.Binding+a.BotKey))
	var session wxSession
	if err != nil || json.Unmarshal(raw, &session) != nil {
		return wxSession{}, false
	}
	return session, true
}
func (s *Server) restoreWeixin() {
	accounts, err := s.store.WeixinAccounts()
	if err != nil {
		s.logger.Error("微信账号恢复失败")
		return
	}
	for _, a := range accounts {
		login := &wxLogin{bound: true}
		if _, loaded := s.wx.users.LoadOrStore(a.Owner, login); loaded {
			continue
		}
		session, ok := s.openWeixin(a)
		if !ok {
			login.state.Store("decrypt_failed")
			continue
		}
		login.device = session.Device
		login.chat.binding = a.Binding
		if session.Token == "" {
			login.state.Store("expired")
			continue
		}
		s.startWeixin(login, a, session)
	}
}
func (s *Server) StopWeixin() {
	s.wx.stop()
	s.wx.users.Range(func(_, value any) bool {
		login := value.(*wxLogin)
		login.Lock()
		if login.done != nil {
			<-login.done
		}
		login.Unlock()
		return true
	})
}
func (s *Server) wxOwner(ctx context.Context, owner, device string) bool {
	d, err := s.store.GetDeviceByID(ctx, device)
	return err == nil && d != nil && d.OwnerID == owner && d.RevokedAt == 0 && d.Status != "revoked"
}
func (s *Server) wxCanBind(ctx context.Context, owner, device string) bool {
	d, err := s.store.GetDeviceByID(ctx, device)
	return err == nil && d != nil && d.OwnerID == owner && d.RevokedAt == 0 && d.Status != "revoked" && !d.Paused
}
func (s *Server) handleWeixinProjects(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner := currentUser(r).ID
	rows, err := s.store.ListProjectSessions(r.Context(), owner)
	if err != nil {
		writeError(w, 500, "读取项目会话失败")
		return
	}
	list := make([]store.ChatSession, 0, len(rows))
	for _, row := range rows {
		if row.Project == nil {
			continue
		}
		// Only send the fields needed to identify the workspace in settings.
		row.Project = &store.Project{Name: row.Project.Name, Root: row.Project.Root, Model: row.Project.Model}
		list = append(list, row)
	}
	writeJSON(w, 200, list)
}

func (s *Server) handleWeixin(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner := currentUser(r).ID
	value, _ := s.wx.users.LoadOrStore(owner, &wxLogin{})
	login := value.(*wxLogin)
	if !login.TryLock() {
		writeError(w, 409, "微信请求处理中")
		return
	}
	defer login.Unlock()
	if login.qr != "" && time.Now().After(login.expires) {
		login.qr, login.content = "", ""
		login.state.Store("expired")
	}
	if r.Method == "POST" {
		var change struct {
			Action   string `json:"action"`
			Projects []string
			Device   string `json:"device_id"`
			Code     string `json:"verify_code"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
		dec.DisallowUnknownFields()
		if dec.Decode(&change) != nil || dec.Decode(new(any)) != io.EOF || len(change.Code) > 32 || len(change.Device) > 128 {
			writeError(w, 400, "微信参数错误")
			return
		}
		ctx := r.Context()
		switch change.Action {
		case "projects":
			if !s.wxUpdateProjects(ctx, login, owner, change.Projects) {
				writeError(w, 409, "请先结束微信任务，并选择 1 至 10 个本人设备上的有效项目会话")
				return
			}
		case "pair", "confirm":
			if !s.wxPair(ctx, login, owner, change.Action, change.Code, change.Projects) {
				writeError(w, 409, "配对已失效、操作频繁或项目未授权，请检查后重试")
				return
			}
		case "logout":
			if login.cancel != nil {
				login.cancel()
				<-login.done
			}
			if s.store.RemoveWeixin(owner) != nil {
				login.state.Store("logout_failed")
				writeError(w, 500, "注销失败，请重试")
				return
			}
			login.cancel, login.done = nil, nil
			login.bound = false
			login.chat = wxChannel{}
			login.device, login.qr, login.content = "", "", ""
			login.state.Store("disabled")
			s.logger.Info("微信已解绑", "owner", owner)
		case "login":
			if !s.wxCanBind(ctx, owner, change.Device) {
				writeError(w, 403, "请选择本人未暂停、未吊销的设备")
				return
			}
			if login.bound {
				writeError(w, 409, "请先解绑微信")
				return
			}
			out, err := s.wx.client.Login(ctx)
			if err != nil {
				writeError(w, 502, "获取微信二维码失败")
				return
			}
			login.device, login.qr, login.content = change.Device, out.QR, out.Content
			login.expires = time.Now().Add(5 * time.Minute)
			login.state.Store("wait")
		case "poll":
			if login.qr == "" {
				writeError(w, 409, "请重新获取二维码")
				return
			}
			if !s.wxCanBind(ctx, owner, login.device) {
				writeError(w, 403, "设备授权已失效")
				return
			}
			out, err := s.wx.client.Poll(ctx, login.qr, change.Code)
			if err == weixin.ErrExpired {
				out.Status = "expired"
			} else if err != nil {
				writeError(w, 502, "微信状态查询失败")
				return
			}
			switch out.Status {
			case "wait", "scaned", "scanned", "verify_code", "need_verify_code":
				login.state.Store(out.Status)
			case "expired":
				login.qr, login.content = "", ""
				login.state.Store("expired")
			case "confirmed":
				if len(out.Bot) > 256 || out.Bot == "" || len(out.Token) > 4096 || strings.TrimSpace(out.Token) == "" || strings.ContainsAny(out.Token, "\r\n") {
					writeError(w, 502, "微信确认信息无效")
					return
				}
				if !s.wxCanBind(ctx, owner, login.device) {
					writeError(w, 403, "设备授权已失效")
					return
				}
				session := wxSession{Device: login.device, Bot: out.Bot, Token: out.Token}
				a := store.WeixinAccount{Owner: owner, Binding: rand.Text(), BotKey: base64.RawURLEncoding.EncodeToString(s.notificationKey(out.Bot, "weixin-bot"))}
				a.Payload = s.wxPayload(a, session)
				if s.store.BindWeixin(a) != nil {
					writeError(w, 409, "账号已绑定或保存失败")
					return
				}
				login.bound = true
				login.chat.binding = a.Binding
				login.qr, login.content = "", ""
				s.startWeixin(login, a, session)
				s.logger.Info("微信已启用", "owner", owner, "device", login.device)
			default:
				writeError(w, 502, "未知微信登录状态")
				return
			}
		default:
			writeError(w, 400, "未知微信操作")
			return
		}
	}
	state, _ := login.state.Load().(string)
	if state == "" {
		state = "disabled"
	}
	writeJSON(w, 200, map[string]any{"status": state, "bound": login.bound, "device_id": login.device, "qrcode_img_content": login.content, "image": wxImage(login.content), "chat": s.wxView(owner, &login.chat)})
}
