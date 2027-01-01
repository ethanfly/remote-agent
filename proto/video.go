package proto

// Private screen stream, never a callable tool. The authenticated control
// connection delivers the single-use ID, the second socket carries only video.
const (
	ScreenVideoCapability = "screen.video.h264"
	FrameScreenVideo      = "screen_video"
	VideoSessionHeader    = "X-Screen-Session"
	VideoFrameLimit       = 2 << 20
	VideoFPS              = 40 // leave margin for browser vsync and network jitter
	VideoWindow           = 8  // maximum unacknowledged access units end-to-end
)

type VideoRequest struct {
	DeviceID  string `json:"device_id"`
	UserID    string `json:"user_id"`
	ExpiresAt int64  `json:"expires_at"`
	Monitor   int    `json:"monitor"`
	MaxWidth  int    `json:"max_width"`
}

func (r VideoRequest) Valid() bool {
	return r.DeviceID != "" && r.UserID != "" && r.ExpiresAt > 0 &&
		(r.Monitor == -1 || r.Monitor >= 1 && r.Monitor <= 64) && (r.MaxWidth == 1280 || r.MaxWidth == 1920)
}

// One JSON geometry message followed by one Annex B access unit per binary
// message. Coordinate conversion always uses the native size, even when scaled.
type VideoInfo struct {
	Width     int `json:"width"`
	Height    int `json:"height"`
	OriginX   int `json:"origin_x"`
	OriginY   int `json:"origin_y"`
	Monitors  int `json:"monitors"`
	Monitor   int `json:"monitor"`
	OutWidth  int `json:"out_width"`
	OutHeight int `json:"out_height"`
}

func (v VideoInfo) Valid(r VideoRequest) bool {
	return v.Monitor == r.Monitor && v.Monitors >= 1 && v.Monitors <= 64 && v.Monitor <= v.Monitors &&
		v.Width > 0 && v.Width <= 65536 && v.Height > 0 && v.Height <= 65536 &&
		v.OriginX >= -65536 && v.OriginX <= 65536 && v.OriginY >= -65536 && v.OriginY <= 65536 &&
		v.OutWidth >= 64 && v.OutWidth <= min(v.Width, r.MaxWidth) && v.OutWidth%2 == 0 &&
		v.OutHeight >= 64 && v.OutHeight <= min(v.Height, r.MaxWidth*9/16) && v.OutHeight%2 == 0
}
