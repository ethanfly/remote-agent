package api

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"golang.org/x/image/draw"
	"image"
	"image/jpeg"
	"image/png"
	"net/http"
	"sync"
)

type frameBase struct {
	id   string
	data []byte
}
type frameCache struct {
	sync.Mutex
	frames map[string]frameBase
}

// Only compare against a base the viewer actually rendered. Eviction, competing
// viewers and reconnects can always fall back to a complete JPEG.
func (c *frameCache) serve(w http.ResponseWriter, device, base string, raw []byte) {
	id := fmt.Sprintf("%x", sha256.Sum256(raw))
	c.Lock()
	old := c.frames[device]
	if c.frames == nil || len(c.frames) >= 8 && old.id == "" {
		c.frames = make(map[string]frameBase)
	}
	if len(raw) <= 4<<20 {
		c.frames[device] = frameBase{id, raw}
	}
	c.Unlock()
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Frame-ID", id)
	if base == id {
		w.WriteHeader(204)
		return
	}
	if base != "" && base == old.id {
		if patch, r := changedRegion(old.data, raw); len(patch) > 0 && len(patch) < len(raw) {
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("X-Frame-Offset", fmt.Sprintf("%d,%d", r.Min.X, r.Min.Y))
			w.Write(patch)
			return
		}
	}
	w.Header().Set("Content-Type", "image/jpeg")
	w.Write(raw)
}
func changedRegion(a, b []byte) ([]byte, image.Rectangle) {
	empty := image.Rectangle{}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(a))
	if err != nil || int64(cfg.Width)*int64(cfg.Height) > 9000000 {
		return nil, empty
	}
	next, err := jpeg.DecodeConfig(bytes.NewReader(b))
	if err != nil || cfg.Width != next.Width || cfg.Height != next.Height {
		return nil, empty
	}
	decode := func(raw []byte) *image.RGBA {
		im, err := jpeg.Decode(bytes.NewReader(raw))
		if err != nil {
			return nil
		}
		dst := image.NewRGBA(im.Bounds())
		draw.Draw(dst, dst.Bounds(), im, image.Point{}, draw.Src)
		return dst
	}
	x, y := decode(a), decode(b)
	if x == nil || y == nil {
		return nil, empty
	}
	var r image.Rectangle
	for j := 0; j < cfg.Height; j++ {
		start := j * x.Stride
		end := start + x.Stride
		if bytes.Equal(x.Pix[start:end], y.Pix[start:end]) {
			continue
		}
		l, h := start, end-1
		for x.Pix[l] == y.Pix[l] {
			l++
		}
		for x.Pix[h] == y.Pix[h] {
			h--
		}
		r = r.Union(image.Rect((l-start)/4, j, (h-start)/4+1, j+1))
		if r.Dx()*r.Dy() > cfg.Width*cfg.Height/2 {
			return nil, empty
		}
	}
	if r.Empty() {
		return nil, empty
	}
	var out bytes.Buffer
	if png.Encode(&out, y.SubImage(r)) != nil {
		return nil, empty
	}
	return out.Bytes(), r
}
