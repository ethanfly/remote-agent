package api

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http/httptest"
	"testing"
)

func TestFrameRecovery(t *testing.T) {
	var c frameCache
	im := image.NewRGBA(image.Rect(0, 0, 320, 240))
	encode := func() []byte { var b bytes.Buffer; jpeg.Encode(&b, im, nil); return b.Bytes() }
	serve := func(device, base string, raw []byte) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c.serve(w, device, base, raw)
		return w
	}
	a := encode()
	id := serve("one", "", a).Header().Get("X-Frame-ID")
	if id == "" || serve("one", id, a).Code != 204 {
		t.Fatal("duplicate")
	}
	im.Set(104, 59, color.White)
	b := encode()
	if !bytes.Equal(serve("two", id, b).Body.Bytes(), b) {
		t.Fatal("device isolation")
	}
	w := serve("one", id, b)
	patch, err := png.Decode(w.Body)
	if err != nil || w.Header().Get("X-Frame-Offset") == "" || patch.Bounds().Dx() > 32 {
		t.Fatal("patch", err)
	}
	if !bytes.Equal(serve("one", "lost", b).Body.Bytes(), b) {
		t.Fatal("reconnect")
	}
	for _, bad := range [][]byte{nil, makeTestJPEG(t, 30, 40)} {
		if p, _ := changedRegion(a, bad); p != nil {
			t.Fatal("invalid base")
		}
	}
}
