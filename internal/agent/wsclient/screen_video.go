package wsclient

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
	"github.com/ethanfly/remote-agent/internal/agent/config"
	"github.com/ethanfly/remote-agent/internal/agent/executor"
	"github.com/ethanfly/remote-agent/internal/agent/guard"
	"github.com/ethanfly/remote-agent/proto"
)

func (c *Client) videoAllowed(r proto.VideoRequest) bool {
	return r.Valid() && r.DeviceID == c.cfg.DeviceID && !c.revoked.Load() &&
		guard.CanStreamScreen(c.guard.Policy()) && c.matchesInputGrant(r.UserID, r.ExpiresAt)
}

func (c *Client) handleScreenVideo(ctx context.Context, f proto.Frame) {
	var r proto.VideoRequest
	if len(f.ID) != 30 || json.Unmarshal(f.Payload, &r) != nil || !c.videoAllowed(r) || !c.videoBusy.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer c.videoBusy.Store(false)
		c.streamScreen(ctx, f.ID, r, executor.OpenScreenVideo)
	}()
}

func (c *Client) streamScreen(parent context.Context, id string, r proto.VideoRequest, open func(proto.VideoRequest) (executor.ScreenVideo, error)) {
	ctx, cancel := context.WithDeadline(parent, time.UnixMilli(r.ExpiresAt))
	defer cancel()
	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+c.token)
	headers.Set(proto.VideoSessionHeader, id)
	// Only the configured server can receive media. Never dial a URL from a frame.
	opening, stop := context.WithTimeout(ctx, 8*time.Second)
	defer stop()
	conn, _, _, err := c.dialAgentWebSocket(opening, config.NormalizeWSURL(c.cfg.ServerURL)+"/video", headers)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(8)
	kind, start, err := conn.Read(opening)
	stop()
	if err != nil || kind != websocket.MessageText || string(start) != "start" || !c.videoAllowed(r) {
		return
	}
	// Pause capture *before* encoding on a slow link. Dropping arbitrary P
	// frames after encoding would corrupt the decoder's reference chain.
	pending := make(chan struct{}, proto.VideoWindow)
	go func() {
		defer cancel()
		for {
			read, finish := context.WithTimeout(ctx, 5*time.Second)
			typ, p, err := conn.Read(read)
			finish()
			if err != nil || typ != websocket.MessageText || string(p) != "+" {
				return
			}
			select {
			case <-pending:
			default:
				return
			}
		}
	}()
	c.inputMu.Lock()
	by := c.inputBy
	c.inputMu.Unlock()
	if c.hooks.OnScreenCapture != nil {
		c.hooks.OnScreenCapture(proto.ToolCallPayload{Tool: proto.ScreenVideoCapability, RequestedBy: by, RequesterID: r.UserID})
	}
	if ctx.Err() != nil || !c.videoAllowed(r) {
		return
	}
	video, err := open(r)
	if err != nil {
		c.logger.Warn("screen video unavailable", "err", err)
		return
	}
	defer video.Close()
	if !c.videoAllowed(r) || wsjson.Write(ctx, conn, video.Info()) != nil {
		return
	}
	ticker := time.NewTicker(time.Second / proto.VideoFPS)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		if !c.videoAllowed(r) || ctx.Err() != nil {
			return
		}
		if len(pending) == cap(pending) {
			continue
		}
		data, err := video.Next()
		if err != nil {
			c.logger.Warn("screen video stopped", "err", err)
			return
		}
		if len(data) == 0 {
			continue
		}
		if len(data) > proto.VideoFrameLimit || !c.videoAllowed(r) || ctx.Err() != nil {
			return
		}
		pending <- struct{}{}
		write, finish := context.WithTimeout(ctx, time.Second)
		err = conn.Write(write, websocket.MessageBinary, data)
		finish()
		if err != nil {
			return
		}
	}
}
