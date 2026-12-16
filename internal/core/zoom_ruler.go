package core

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	_ "image/png"
	"math"
)

var bitmapFont5x7 = map[byte][7]uint8{
	'0': {0x0E, 0x11, 0x13, 0x15, 0x19, 0x11, 0x0E},
	'1': {0x04, 0x0C, 0x04, 0x04, 0x04, 0x04, 0x0E},
	'2': {0x0E, 0x11, 0x01, 0x06, 0x08, 0x10, 0x1F},
	'3': {0x1F, 0x02, 0x04, 0x06, 0x01, 0x11, 0x0E},
	'4': {0x02, 0x06, 0x0A, 0x12, 0x1F, 0x02, 0x02},
	'5': {0x1F, 0x10, 0x1E, 0x01, 0x01, 0x11, 0x0E},
	'6': {0x06, 0x08, 0x10, 0x1E, 0x11, 0x11, 0x0E},
	'7': {0x1F, 0x01, 0x02, 0x04, 0x08, 0x08, 0x08},
	'8': {0x0E, 0x11, 0x11, 0x0E, 0x11, 0x11, 0x0E},
	'9': {0x0E, 0x11, 0x11, 0x0F, 0x01, 0x02, 0x0C},
	'X': {0x11, 0x11, 0x0A, 0x04, 0x0A, 0x11, 0x11},
	'Y': {0x11, 0x11, 0x0A, 0x04, 0x04, 0x04, 0x04},
	':': {0x00, 0x04, 0x04, 0x00, 0x04, 0x04, 0x00},
	'-': {0x00, 0x00, 0x00, 0x1F, 0x00, 0x00, 0x00},
}

func StampZoomRuler(rawImg []byte, nx1, ny1, nx2, ny2 NormCoord) ([]byte, error) {
	if len(rawImg) == 0 {
		return nil, fmt.Errorf("empty zoom image payload")
	}
	cX1 := ClampNorm(int(nx1))
	cY1 := ClampNorm(int(ny1))
	cX2 := ClampNorm(int(nx2))
	cY2 := ClampNorm(int(ny2))
	if cX1 > cX2 {
		cX1, cX2 = cX2, cX1
	}
	if cY1 > cY2 {
		cY1, cY2 = cY2, cY1
	}

	src, _, err := image.Decode(bytes.NewReader(rawImg))
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("invalid zoom image dimensions %dx%d", w, h)
	}

	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)

	cyan := color.RGBA{R: 0, G: 229, B: 255, A: 255}
	magenta := color.RGBA{R: 255, G: 46, B: 196, A: 255}
	pillBg := color.RGBA{R: 10, G: 14, B: 22, A: 216}

	drawRectOutline(dst, 0, 0, w-1, h-1, cyan)
	if w >= 4 && h >= 4 {
		drawRectOutline(dst, 1, 1, w-2, h-2, magenta)
	}

	const divisions = 4
	tickLen := 8
	if w < 64 || h < 64 {
		tickLen = 4
	}

	for i := 1; i < divisions; i++ {
		ix := int(math.Round(float64(i) * float64(w-1) / float64(divisions)))
		iy := int(math.Round(float64(i) * float64(h-1) / float64(divisions)))

		for y := 2; y < h-2; y++ {
			if y < 2+tickLen || y >= h-2-tickLen {
				dst.SetRGBA(ix, y, cyan)
			} else if y%6 == 0 {
				blendPixel(dst, ix, y, cyan, 120)
			}
		}
		for x := 2; x < w-2; x++ {
			if x < 2+tickLen || x >= w-2-tickLen {
				dst.SetRGBA(x, iy, magenta)
			} else if x%6 == 0 {
				blendPixel(dst, x, iy, magenta, 120)
			}
		}
	}

	for i := 1; i < divisions; i++ {
		ix := int(math.Round(float64(i) * float64(w-1) / float64(divisions)))
		for j := 1; j < divisions; j++ {
			iy := int(math.Round(float64(j) * float64(h-1) / float64(divisions)))
			for d := -3; d <= 3; d++ {
				setClamped(dst, ix+d, iy, cyan)
				setClamped(dst, ix, iy+d, magenta)
			}
		}
	}

	if w < 40 || h < 30 {
		return encodeJPEGQ75(dst)
	}

	scale := 1
	if w >= 280 && h >= 180 {
		scale = 2
	}
	pillH := 7*scale + 4*scale

	for i := 0; i <= divisions; i++ {
		t := float64(i) / float64(divisions)
		ix := int(math.Round(t * float64(w-1)))
		nx := int(math.Round(float64(cX1) + t*float64(cX2-cX1)))
		label := fmt.Sprintf("X%d", nx)
		lw, _ := measureBitmapLabel(label, scale)
		pillW := lw + 4*scale
		px := ix - pillW/2
		if i == 0 {
			px = 3
		} else if i == divisions {
			px = w - pillW - 3
		}
		px = clampInt(px, 3, maxInt(3, w-pillW-3))
		drawBitmapLabelPill(dst, px, 3, label, scale, cyan, pillBg)
	}

	topLeftYStart := 3 + pillH + 2
	for i := 0; i <= divisions; i++ {
		t := float64(i) / float64(divisions)
		iy := int(math.Round(t * float64(h-1)))
		ny := int(math.Round(float64(cY1) + t*float64(cY2-cY1)))
		label := fmt.Sprintf("Y%d", ny)
		py := iy - pillH/2
		if i == 0 {
			py = topLeftYStart
		} else if i == divisions {
			py = h - pillH - 3
		}
		py = clampInt(py, topLeftYStart, maxInt(topLeftYStart, h-pillH-3))
		if py+pillH <= h-2 {
			drawBitmapLabelPill(dst, 3, py, label, scale, magenta, pillBg)
		}
	}

	return encodeJPEGQ75(dst)
}

func encodeJPEGQ75(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 75}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func drawRectOutline(dst *image.RGBA, x1, y1, x2, y2 int, c color.RGBA) {
	for x := x1; x <= x2; x++ {
		setClamped(dst, x, y1, c)
		setClamped(dst, x, y2, c)
	}
	for y := y1; y <= y2; y++ {
		setClamped(dst, x1, y, c)
		setClamped(dst, x2, y, c)
	}
}

func setClamped(dst *image.RGBA, x, y int, c color.RGBA) {
	b := dst.Bounds()
	if x >= b.Min.X && x < b.Max.X && y >= b.Min.Y && y < b.Max.Y {
		dst.SetRGBA(x, y, c)
	}
}

func blendPixel(dst *image.RGBA, x, y int, c color.RGBA, alpha uint8) {
	b := dst.Bounds()
	if x < b.Min.X || x >= b.Max.X || y < b.Min.Y || y >= b.Max.Y {
		return
	}
	cur := dst.RGBAAt(x, y)
	a := uint16(alpha)
	inv := 255 - a
	dst.SetRGBA(x, y, color.RGBA{
		R: uint8((uint16(cur.R)*inv + uint16(c.R)*a) / 255),
		G: uint8((uint16(cur.G)*inv + uint16(c.G)*a) / 255),
		B: uint8((uint16(cur.B)*inv + uint16(c.B)*a) / 255),
		A: 255,
	})
}

func measureBitmapLabel(s string, scale int) (int, int) {
	if len(s) == 0 {
		return 0, 7 * scale
	}
	w := len(s)*5*scale + (len(s)-1)*scale
	return w, 7 * scale
}

func drawBitmapLabelPill(dst *image.RGBA, x, y int, text string, scale int, fg, bg color.RGBA) {
	tw, th := measureBitmapLabel(text, scale)
	pad := 2 * scale
	pw := tw + 2*pad
	ph := th + 2*pad

	for py := y; py < y+ph; py++ {
		for px := x; px < x+pw; px++ {
			blendPixel(dst, px, py, bg, bg.A)
		}
	}

	cx := x + pad
	cy := y + pad
	for i := 0; i < len(text); i++ {
		glyph, ok := bitmapFont5x7[text[i]]
		if ok {
			for row := 0; row < 7; row++ {
				bits := glyph[row]
				for col := 0; col < 5; col++ {
					if (bits>>(4-col))&1 == 1 {
						for sy := 0; sy < scale; sy++ {
							for sx := 0; sx < scale; sx++ {
								setClamped(dst, cx+col*scale+sx, cy+row*scale+sy, fg)
							}
						}
					}
				}
			}
		}
		cx += 6 * scale
	}
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
