package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/srwiley/oksvg"
)

func TestIconScales(t *testing.T) {
	icon, err := oksvg.ReadIcon(filepath.Join("..", "..", "web", "public", "icon.svg"), oksvg.StrictErrorMode)
	if err != nil {
		t.Fatal(err)
	}
	for _, size := range []int{16, 32, 256} {
		img := render(icon, size)
		// At 16px the antialiased curve just intersects the outermost pixel.
		if img.NRGBAAt(0, 0).A > 2 || img.NRGBAAt(size/2, size/2).A != 255 {
			t.Errorf("%dpx: expected transparent corners and opaque center", size)
		}
		// Measure the cursor stroke at a point away from the prompt and status dot.
		pixels := 0
		for y := size / 2; y < size; y++ {
			if img.NRGBAAt(size*80/128, y).G > 120 {
				pixels++
			}
		}
		if pixels < 1 || pixels < size*9/128-1 || pixels > size*9/128+1 {
			t.Errorf("%dpx: unexpected cursor thickness %d", size, pixels)
		}
	}
}

func TestWindowsResourcesMatchWebIcon(t *testing.T) {
	files, err := resources(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range files {
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s is stale or missing; run go run ./cmd/genicon from the repository root", path)
		}
	}
}
