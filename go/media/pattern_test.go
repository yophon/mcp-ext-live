package media

import (
	"bytes"
	"image"
	"image/jpeg"
	"os"
	"testing"
	"time"

	"golang.org/x/image/draw"
)

func TestBarcodeRoundTrip(t *testing.T) {
	now := time.UnixMilli(1764500000123)
	for _, size := range [][2]int{{1280, 720}, {640, 360}, {320, 180}, {1000, 562}, {854, 480}} {
		img := image.NewRGBA(image.Rect(0, 0, size[0], size[1]))
		RenderPattern(img, 42, now)
		// Survive lossy coding and scaling, as a frame would after a video codec.
		var buf bytes.Buffer
		_ = jpeg.Encode(&buf, img, &jpeg.Options{Quality: 50})
		dec, _ := jpeg.Decode(&buf)
		half := image.NewRGBA(image.Rect(0, 0, size[0]/2, size[1]/2))
		draw.BiLinear.Scale(half, half.Rect, dec, dec.Bounds(), draw.Src, nil)
		for _, im := range []image.Image{dec, half} {
			got, ok := DecodeBarcode(im)
			if !ok || got != now.UnixMilli() {
				t.Errorf("%dx%d -> %v: got %d %v", size[0], size[1], im.Bounds().Size(), got, ok)
			}
		}
	}
}

// TestWriteFixture writes a raw RGBA test pattern frame that the TypeScript
// decoder's tests read, so both languages agree on the barcode layout. Run with
// LIVE_WRITE_FIXTURE=1 to regenerate.
func TestWriteFixture(t *testing.T) {
	if os.Getenv("LIVE_WRITE_FIXTURE") == "" {
		t.Skip("set LIVE_WRITE_FIXTURE=1 to regenerate")
	}
	img := image.NewRGBA(image.Rect(0, 0, 320, 180))
	RenderPattern(img, 7, time.UnixMilli(1764500000123))
	if err := os.WriteFile("../../ts/packages/client/test/fixtures/pattern-320x180-1764500000123.rgba", img.Pix, 0o644); err != nil {
		t.Fatal(err)
	}
}
