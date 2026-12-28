package api

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/ethanfly/remote-agent/internal/server/weixin"
	"github.com/ethanfly/remote-agent/internal/store"
	"time"
)

var errWxUnavailable = errors.New("微信消息处理暂不可用")

func (s *Server) startWeixin(login *wxLogin, a store.WeixinAccount, session wxSession) {
	ctx, cancel := context.WithCancel(s.wx.ctx)
	login.cancel = cancel
	login.done = make(chan struct{})
	login.state.Store("connected")
	go func() {
		defer close(login.done)
		defer login.chat.jobs.Wait()
		defer cancel()
		worker := rand.Text()
		defer s.store.ReleaseWeixin(a.Binding, worker)
		delay := time.Duration(0)
		for ctx.Err() == nil {
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			if !s.wxOwner(ctx, a.Owner, session.Device) {
				login.state.Store("unauthorized")
				delay = 30 * time.Second
				continue
			}
			if !s.store.LeaseWeixin(a.Binding, worker) {
				login.state.Store("standby")
				delay = 5 * time.Second
				continue
			}
			// Another instance may have advanced the cursor or invalidated the token.
			payload, err := s.store.WeixinPayload(a.Binding, worker)
			if err != nil {
				login.state.Store("retrying")
				delay = 5 * time.Second
				continue
			}
			if payload != a.Payload {
				a.Payload = payload
				current, ok := s.openWeixin(a)
				if !ok {
					login.state.Store("decrypt_failed")
					return
				}
				if current.Token == "" {
					login.state.Store("expired")
					return
				}
				session = current
			}
			page, err := s.wx.client.Updates(ctx, session.Token, session.Cursor)
			if ctx.Err() != nil {
				return
			}
			if err == nil {
				err = s.processWeixin(ctx, a, worker, session, page.Messages)
			}
			if errors.Is(err, weixin.ErrExpired) {
				session.Token = ""
				login.state.Store("expired")
				if !s.store.SaveWeixin(a.Binding, worker, s.wxPayload(a, session)) {
					s.logger.Error("微信失效状态保存失败", "owner", a.Owner)
				}
				return
			}
			if err == nil && page.Cursor != "" && page.Cursor != session.Cursor {
				next := session
				next.Cursor = page.Cursor
				sealed := s.wxPayload(a, next)
				if s.store.SaveWeixin(a.Binding, worker, sealed) {
					a.Payload = sealed
					session = next
				} else {
					err = errWxUnavailable
				}
			}
			if err != nil {
				login.state.Store("retrying")
				delay = min(30*time.Second, delay*2)
				if delay < time.Second {
					delay = time.Second
				}
			} else {
				login.state.Store("connected")
				delay = 250 * time.Millisecond
			}
		}
	}()
}
func (s *Server) processWeixin(ctx context.Context, a store.WeixinAccount, worker string, session wxSession, messages []weixin.Message) error {
	for _, m := range messages {
		text, ok := m.DirectText(session.Bot)
		if !ok || len(m.From) > 256 || len(m.ContextToken) > 8192 {
			continue
		}
		if s.wx.handle == nil || !s.wxOwner(ctx, a.Owner, session.Device) || !s.store.LeaseWeixin(a.Binding, worker) {
			return errWxUnavailable
		}
		key, _ := json.Marshal([]string{session.Bot, m.From, string(m.ID)})
		claimed, err := s.store.ClaimWeixin(base64.RawURLEncoding.EncodeToString(s.notificationKey(string(key), "weixin-message")))
		if err != nil {
			return err
		}
		if !claimed {
			continue
		}
		input := WeixinInput{Owner: a.Owner, Device: session.Device, Bot: session.Bot, Sender: m.From, ID: string(m.ID), Text: text, Binding: a.Binding}
		reply := func(answer string) error {
			msg, ok := m.Reply(session.Bot, rand.Text(), answer)
			if !ok || len(answer) > 32768 || !s.wxOwner(ctx, a.Owner, session.Device) || !s.store.LeaseWeixin(a.Binding, worker) {
				return errWxUnavailable
			}
			return s.wx.client.Send(ctx, session.Token, msg)
		}
		if err := s.wx.handle(ctx, input, reply); err != nil {
			return err
		}
	}
	return nil
}
