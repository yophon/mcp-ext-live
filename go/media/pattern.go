package media

import (
	"fmt"
	"image"
	"image/color"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

// Barcode layout shared with the TypeScript decoder (ts/packages/client/src/barcode.ts).
//
// The barcode sits in the top-left corner, one row of square blocks starting
// one block from the left and one block from the top. Block size is
// width/BarcodeColumns pixels. Blocks: 2 start markers (white, black), 48 bits
// of the capture time in Unix milliseconds (most significant first), 8 bits of
// checksum (the sum of the 6 timestamp bytes, mod 256). White is 1.
const (
	BarcodeColumns  = 80
	barcodeDataBits = 48
	barcodeSumBits  = 8
)

// RenderPattern draws one test pattern frame into img: moving color bars, a
// large readable label, and a machine-readable barcode of the capture time.
func RenderPattern(img *image.RGBA, frame uint64, capture time.Time) {
	w, h := img.Rect.Dx(), img.Rect.Dy()
	// Background: vertical color bars that scroll one bar width every second.
	bars := []color.RGBA{
		{192, 192, 192, 255}, {192, 192, 0, 255}, {0, 192, 192, 255}, {0, 192, 0, 255},
		{192, 0, 192, 255}, {192, 0, 0, 255}, {0, 0, 192, 255},
	}
	barW := w / len(bars)
	if barW == 0 {
		barW = 1
	}
	shift := int(capture.UnixMilli()%1000) * barW / 1000
	row := make([]byte, w*4)
	for x := 0; x < w; x++ {
		c := bars[((x+shift)/barW)%len(bars)]
		row[x*4], row[x*4+1], row[x*4+2], row[x*4+3] = c.R, c.G, c.B, 255
	}
	for y := 0; y < h; y++ {
		copy(img.Pix[y*img.Stride:y*img.Stride+w*4], row)
	}
	// A white square that moves across the bottom, so motion is easy to see.
	sq := h / 8
	sx := int(frame*uint64(w/90+1)) % (w - sq)
	fillRect(img, sx, h-sq-sq/2, sq, sq, color.RGBA{255, 255, 255, 255})

	// Dark band behind the barcode and the label.
	block := w / BarcodeColumns
	if block < 2 {
		block = 2
	}
	fillRect(img, 0, 0, w, block*3+h/6, color.RGBA{24, 24, 24, 255})
	drawBarcode(img, float64(w)/BarcodeColumns, uint64(capture.UnixMilli()))

	label := fmt.Sprintf("frame %06d  %s UTC", frame, capture.UTC().Format("15:04:05.000"))
	drawLabel(img, label, block, block*3, h/6)
}

func drawBarcode(img *image.RGBA, block float64, ms uint64) {
	bits := []bool{true, false}
	var sum uint8
	for i := barcodeDataBits - 1; i >= 0; i-- {
		bits = append(bits, ms>>uint(i)&1 == 1)
	}
	for i := 0; i < 6; i++ {
		sum += uint8(ms >> uint(8*i))
	}
	for i := barcodeSumBits - 1; i >= 0; i-- {
		bits = append(bits, sum>>uint(i)&1 == 1)
	}
	for i, b := range bits {
		c := color.RGBA{0, 0, 0, 255}
		if b {
			c = color.RGBA{255, 255, 255, 255}
		}
		x0, x1 := int(block*float64(i+1)), int(block*float64(i+2))
		fillRect(img, x0, int(block), x1-x0, int(2*block)-int(block), c)
	}
}

// drawLabel renders text with the 7x13 bitmap font, scaled up with nearest
// neighbor so it stays crisp after video coding.
func drawLabel(img *image.RGBA, text string, x0, y0, height int) {
	face := basicfont.Face7x13
	small := image.NewRGBA(image.Rect(0, 0, 7*len(text), 13))
	d := font.Drawer{Dst: small, Src: image.White, Face: face, Dot: fixed.P(0, 11)}
	d.DrawString(text)
	scale := min(height*3/4/13, (img.Rect.Dx()-x0)/(7*len(text)+1))
	if scale < 1 {
		scale = 1
	}
	maxW := img.Rect.Dx() - x0
	for y := 0; y < 13; y++ {
		for x := 0; x < small.Rect.Dx(); x++ {
			if small.Pix[y*small.Stride+x*4+3] < 128 {
				continue
			}
			if (x+1)*scale > maxW {
				break
			}
			fillRect(img, x0+x*scale, y0+y*scale, scale, scale, color.RGBA{255, 255, 255, 255})
		}
	}
}

func fillRect(img *image.RGBA, x0, y0, w, h int, c color.RGBA) {
	b := img.Rect
	for y := max(y0, b.Min.Y); y < min(y0+h, b.Max.Y); y++ {
		off := y*img.Stride + max(x0, b.Min.X)*4
		for x := max(x0, b.Min.X); x < min(x0+w, b.Max.X); x++ {
			img.Pix[off], img.Pix[off+1], img.Pix[off+2], img.Pix[off+3] = c.R, c.G, c.B, c.A
			off += 4
		}
	}
}

// DecodeBarcode reads the capture time from a test pattern frame, scaled to
// any size. It returns false if the start markers or the checksum do not match.
func DecodeBarcode(img image.Image) (int64, bool) {
	b := img.Bounds()
	block := float64(b.Dx()) / BarcodeColumns
	bit := func(i int) bool {
		x := b.Min.X + int(block*float64(i+1)+block/2)
		y := b.Min.Y + int(block*1.5)
		r, g, bl, _ := img.At(x, y).RGBA()
		return (r+g+bl)/3 > 0x8000
	}
	if !bit(0) || bit(1) {
		return 0, false
	}
	var ms uint64
	for i := 0; i < barcodeDataBits; i++ {
		ms <<= 1
		if bit(2 + i) {
			ms |= 1
		}
	}
	var sum, want uint8
	for i := 0; i < 6; i++ {
		sum += uint8(ms >> uint(8*i))
	}
	for i := 0; i < barcodeSumBits; i++ {
		want <<= 1
		if bit(2 + barcodeDataBits + i) {
			want |= 1
		}
	}
	if sum != want {
		return 0, false
	}
	return int64(ms), true
}
