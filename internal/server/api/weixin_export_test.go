package api

import (
	"context"
	"github.com/ethanfly/remote-agent/internal/server/weixin"
	"net/http"
)

func (s *Server) MockWeixin(rt http.RoundTripper, handler func(context.Context, WeixinInput, func(string) error) error) {
	s.StopWeixin()
	if handler == nil {
		handler = s.weixinChat
	}
	s.wx = weixinService{client: weixin.Client{HTTP: &http.Client{Transport: rt}}, handle: handler}
	s.wx.ctx, s.wx.stop = context.WithCancel(context.Background())
	s.restoreWeixin()
}
