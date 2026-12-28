package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"golang.org/x/image/draw"

	"github.com/ethanfly/remote-agent/internal/agent/guard"
	"github.com/ethanfly/remote-agent/internal/store"
	"github.com/ethanfly/remote-agent/proto"
)

// ScreenPreview describes the latest screen.capture stored for a device.
// Only the most recent frame per device is kept (overwritten in place), so
// auto-refresh never grows server storage.
type ScreenPreview struct {
	DeviceID     string `json:"device_id"`
	DeviceName   string `json:"device_name"`
	Width        int    `json:"width"`      // native screen width in px
	Height       int    `json:"height"`     // native screen height in px
	OutWidth     int    `json:"out_width"`  // stored JPEG width
	OutHeight    int    `json:"out_height"` // stored JPEG height
	Monitors     int    `json:"monitors"`
	Bytes        int    `json:"bytes"`
	CapturedAt   int64  `json:"captured_at"`
	CapturedBy   string `json:"captured_by"`
	DurationMS   int64  `json:"duration_ms,omitempty"`
	CallID       string `json:"call_id,omitempty"`
	URL          string `json:"url"`
	ThumbURL     string `json:"thumb_url,omitempty"`
	MonitorIndex int    `json:"monitor_index,omitempty"`
	OriginX      int    `json:"origin_x"`
	OriginY      int    `json:"origin_y"`
	Unchanged    bool   `json:"unchanged,omitempty"`
	FrameID      string `json:"frame_id,omitempty"`
}

const (
	screenCaptureTimeout = 25 * time.Second
	screenThumbMaxDim    = 480
	maxScreenPayload     = 8 * 1024 * 1024
)

func (s *Server) screenRootDir() string {
	// sibling of uploads: <data>/screenshots/<device_id>/latest.jpg
	return filepath.Join(filepath.Dir(s.uploadRootDir()), "screenshots")
}

func (s *Server) screenDir(deviceID string) (string, error) {
	if deviceID == "" || len(deviceID) > 128 {
		return "", errors.New("invalid device id")
	}
	for _, c := range deviceID {
		if !(c == '_' || c == '-' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')) {
			return "", errors.New("invalid device id")
		}
	}
	return filepath.Join(s.screenRootDir(), deviceID), nil
}

// persistToolOutput implements coord.OutputSink. It strips the bulky base64 JPEG
// from screen.capture results, stores the frame on disk, and returns a compact
// JSON summary that becomes the audit row output and the SSE payload.
func (s *Server) persistToolOutput(user *store.User, device *store.Device, sessionID, tool string, output json.RawMessage) (string, error) {
	if device == nil {
		return "", nil
	}
	if tool == proto.ToolFSReadBase64 {
		var rr proto.FSReadBase64Result
		if err := json.Unmarshal(output, &rr); err != nil {
			return "", nil
		}
		summary := map[string]any{
			"path": rr.Path, "size": rr.Size, "offset": rr.Offset, "bytes": rr.Bytes,
			"eof": rr.EOF, "binary_preview": true,
		}
		b, _ := json.Marshal(summary)
		return string(b), nil
	}
	if tool != proto.ToolScreenCapture {
		return "", nil
	}
	var res proto.ScreenCaptureResult
	if err := json.Unmarshal(output, &res); err != nil {
		return "", err
	}
	if res.Unchanged {
		pv, err := s.loadScreenPreview(device)
		if err != nil {
			return "", errors.New("no previous screen preview to reuse for unchanged frame")
		}
		pv.Unchanged = true
		if user != nil {
			pv.CapturedBy = user.DisplayName
			if pv.CapturedBy == "" {
				pv.CapturedBy = user.Username
			}
		}
		b, _ := json.Marshal(pv.withURLs())
		return string(b), nil
	}
	raw, err := decodeBase64Flexible(res.DataBase64)
	if err != nil {
		return "", err
	}
	if len(raw) == 0 {
		return "", errors.New("empty screen capture payload")
	}
	if len(raw) > maxScreenPayload {
		return "", errors.New("screen capture payload too large")
	}
	by := ""
	if user != nil {
		by = user.Username
		if user.DisplayName != "" {
			by = user.DisplayName
		}
	}
	pv, err := s.saveScreenPreview(device, by, raw, &res)
	if err != nil {
		return "", err
	}
	b, _ := json.Marshal(pv)
	return string(b), nil
}

func (s *Server) saveScreenPreview(device *store.Device, by string, raw []byte, res *proto.ScreenCaptureResult) (*ScreenPreview, error) {
	dir, err := s.screenDir(device.ID)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	_ = os.Chmod(s.screenRootDir(), 0o700)
	_ = os.Chmod(dir, 0o700)
	if err := writeFileAtomic(filepath.Join(dir, "latest.jpg"), raw, 0o600); err != nil {
		return nil, err
	}
	thumbPath := filepath.Join(dir, "latest_thumb.jpg")
	if thumb := resizeJPEG(raw, screenThumbMaxDim); len(thumb) > 0 {
		_ = writeFileAtomic(thumbPath, thumb, 0o600)
	} else {
		_ = os.Remove(thumbPath)
	}

	now := time.Now().UnixMilli()
	pv := &ScreenPreview{
		DeviceID:     device.ID,
		DeviceName:   device.Name,
		Width:        res.Width,
		Height:       res.Height,
		OutWidth:     res.OutWidth,
		OutHeight:    res.OutHeight,
		Monitors:     res.Monitors,
		MonitorIndex: res.MonitorIndex,
		OriginX:      res.OriginX,
		OriginY:      res.OriginY,
		Bytes:        len(raw),
		FrameID:      fmt.Sprintf("%x", sha256.Sum256(raw)),
		CapturedAt:   now,
		CapturedBy:   by,
	}
	b, _ := json.Marshal(pv)
	if err := writeFileAtomic(filepath.Join(dir, "latest.json"), b, 0o600); err != nil {
		return nil, err
	}
	return pv, nil
}

func (s *Server) loadScreenPreview(device *store.Device) (*ScreenPreview, error) {
	dir, err := s.screenDir(device.ID)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(dir, "latest.json"))
	if err != nil {
		return nil, err
	}
	var pv ScreenPreview
	if err := json.Unmarshal(b, &pv); err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(dir, "latest.jpg")); err != nil {
		return nil, err
	}
	// Tighten permissions on any pre-v1.4.0 files created with 0644.
	_ = os.Chmod(dir, 0o700)
	_ = os.Chmod(filepath.Join(dir, "latest.jpg"), 0o600)
	_ = os.Chmod(filepath.Join(dir, "latest_thumb.jpg"), 0o600)
	_ = os.Chmod(filepath.Join(dir, "latest.json"), 0o600)
	return &pv, nil
}

func (pv *ScreenPreview) withURLs() *ScreenPreview {
	pv.URL = fmt.Sprintf("/api/v1/devices/%s/screen-preview/image?v=%d", pv.DeviceID, pv.CapturedAt)
	pv.ThumbURL = pv.URL + "&thumb=1"
	return pv
}

func (s *Server) canPreviewDevice(w http.ResponseWriter, r *http.Request) (*store.Device, bool) {
	d, role, ok := s.loadDeviceWithRole(w, r, chi.URLParam(r, "id"))
	if !ok {
		return nil, false
	}
	if !role.CanOperate() {
		writeError(w, http.StatusForbidden, "需要 operator 及以上权限才能查看设备屏幕")
		return nil, false
	}
	user := currentUser(r)
	if d.Policy.BlockScreenCapture {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "截屏已被设备策略禁用（block_screen_capture 已开启），请在「策略与共享」中关闭「禁止截屏」后再试",
			"code":  "screen_blocked",
		})
		return nil, false
	}
	if d.Policy.ScreenCaptureOwnerOnly && user.ID != d.OwnerID && user.Role != "admin" {
		writeJSON(w, http.StatusForbidden, map[string]string{
			"error": "设备策略限制「仅设备所有者可截屏」（screen_capture_owner_only）",
			"code":  "owner_only",
		})
		return nil, false
	}
	return d, true
}

// handleScreenCapture runs one screen.capture through the normal policy /
// approval / audit pipeline and returns the stored preview.
func (s *Server) handleScreenCapture(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	d, ok := s.canPreviewDevice(w, r)
	if !ok {
		return
	}
	if !s.hub.IsOnline(d.ID) {
		writeError(w, http.StatusConflict, "设备离线，无法截屏")
		return
	}
	if !s.hub.SupportsTool(d.ID, proto.ToolScreenCapture) {
		writeError(w, http.StatusConflict, "该设备的执行端不支持屏幕预览（支持屏幕预览的执行端：Windows v1.3.2+ / Linux v1.4.0+），请先推送更新")
		return
	}
	var req proto.ScreenCaptureArgs
	if r.ContentLength != 0 {
		if err := decodeJSONAllowEmpty(r, &req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
	}
	args, _ := json.Marshal(req)

	risk, reason := guard.ClassifyRisk(proto.ToolScreenCapture, args)
	if needsApproval, _ := guard.NeedsApproval(proto.ToolScreenCapture, risk, d.Policy); needsApproval {
		msg := "该设备策略要求逐次审批截屏（" + reason + "）"
		if d.Policy.ScreenCaptureApproval {
			msg = "已开启「每次截屏均需审批」（screen_capture_approval）：" + "截屏属于强制审批操作，完全控制也不会自动放行"
		}
		writeError(w, http.StatusConflict, msg)
		return
	}

	// Give first-time captures (and large 4K frames) enough time while still bounded.
	timeout := screenCaptureTimeout
	if req.MaxWidth > 2000 || req.AllMonitors || req.MonitorIndex == -1 {
		timeout = 45 * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	rec, err := s.coord.ExecuteTool(ctx, user, d, "", proto.ToolScreenCapture, args)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "截屏执行失败："+err.Error())
		return
	}
	switch rec.Status {
	case proto.CallStatusSucceeded:
		var pv ScreenPreview
		if err := json.Unmarshal([]byte(rec.OutputText), &pv); err != nil {
			writeError(w, http.StatusInternalServerError, "截屏结果解析失败")
			return
		}
		pv.CallID = rec.ID
		pv.DurationMS = rec.FinishedAt - rec.StartedAt
		writeJSON(w, http.StatusOK, pv.withURLs())
	case proto.CallStatusDenied:
		if strings.Contains(rec.ErrorText, "screen_locked") || strings.Contains(rec.ErrorText, "交互桌面") || strings.Contains(rec.ErrorText, "锁屏") {
			writeJSON(w, http.StatusConflict, map[string]string{"error": rec.ErrorText, "code": "screen_locked"})
			return
		}
		writeError(w, http.StatusForbidden, "设备拒绝了截屏请求："+rec.ErrorText)
	case proto.CallStatusCancelled, proto.CallStatusTimeout:
		writeError(w, http.StatusGatewayTimeout, "截屏超时或被取消："+rec.ErrorText)
	default:
		if strings.Contains(rec.ErrorText, "screen_locked") || strings.Contains(rec.ErrorText, "交互桌面") {
			writeJSON(w, http.StatusConflict, map[string]string{"error": rec.ErrorText, "code": "screen_locked"})
			return
		}
		writeError(w, http.StatusBadGateway, "设备截屏失败："+rec.ErrorText)
	}
}

// handleGetScreenPreview returns the most recent stored frame without touching
// the device (404 when none exists yet).
func (s *Server) handleGetScreenPreview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	d, ok := s.canPreviewDevice(w, r)
	if !ok {
		return
	}
	pv, err := s.loadScreenPreview(d)
	if err != nil {
		writeError(w, http.StatusNotFound, "暂无屏幕截图")
		return
	}
	writeJSON(w, http.StatusOK, pv.withURLs())
}

// handleScreenPreviewImage serves the stored JPEG (or its thumbnail).
func (s *Server) handleScreenPreviewImage(w http.ResponseWriter, r *http.Request) {
	// Device sharing and preview policy may change between requests.
	w.Header().Set("Cache-Control", "private, no-store")
	d, ok := s.canPreviewDevice(w, r)
	if !ok {
		return
	}
	dir, err := s.screenDir(d.ID)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	name := "latest.jpg"
	if r.URL.Query().Get("thumb") == "1" {
		if _, err := os.Stat(filepath.Join(dir, "latest_thumb.jpg")); err == nil {
			name = "latest_thumb.jpg"
		}
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "sandbox default-src 'none'; img-src 'self'; style-src 'unsafe-inline'")
	if name == "latest.jpg" && r.URL.Query().Get("delta") == "1" {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		s.frames.serve(w, d.ID, r.Header.Get("X-Frame-Base"), raw)
		return
	}
	http.ServeFile(w, r, filepath.Join(dir, name))
}

// resizeJPEG decodes a JPEG and returns a copy capped at maxDim on the long
// side, or nil when the source is already small enough / undecodable.
func resizeJPEG(raw []byte, maxDim int) []byte {
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil
	}
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= maxDim && h <= maxDim {
		return nil
	}
	var nw, nh int
	if w >= h {
		nw = maxDim
		nh = max(1, h*maxDim/w)
	} else {
		nh = maxDim
		nw = max(1, w*maxDim/h)
	}
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, b, draw.Over, nil)
	var out bytes.Buffer
	if err := jpeg.Encode(&out, dst, &jpeg.Options{Quality: 80}); err != nil {
		return nil
	}
	return out.Bytes()
}

// writeFileAtomic writes data to a temp file in the same directory and renames
// it into place so readers never observe a half-written frame or manifest.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".ra-write-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		_ = os.Remove(tmpName)
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmpName, perm); err != nil {
		return err
	}
	return os.Rename(tmpName, path)
}
