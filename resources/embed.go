package resources

import (
	"bytes"
	_ "embed"
	"image"
	"image/png"
	"sync"
)

//go:embed icon32.rgba
var icon32RGBA []byte

//go:embed icon32-grey.rgba
var icon32GreyRGBA []byte

var (
	iconOnce  sync.Once
	activePNG []byte
	pausedPNG []byte
)

// TrayIconPNG returns the 32x32 tray/window icon encoded as PNG bytes.
func TrayIconPNG(paused bool) []byte {
	iconOnce.Do(func() {
		activePNG = rgbaToPNG(icon32RGBA, 32, 32)
		pausedPNG = rgbaToPNG(icon32GreyRGBA, 32, 32)
	})
	if paused {
		return pausedPNG
	}
	return activePNG
}

func rgbaToPNG(raw []byte, w, h int) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	if len(raw) >= len(img.Pix) {
		copy(img.Pix, raw[:len(img.Pix)])
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}
