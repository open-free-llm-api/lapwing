package main

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
)

// generateAppIcon512 renders a 512x512 PNG application icon with an isometric gateway cube.
func generateAppIcon512() []byte {
	const size = 512
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	s := float64(size)

	// macOS squircle bounds with 8% outer margin.
	margin := s * 0.08
	w := s - 2*margin
	h := s - 2*margin
	radius := w * 0.22

	// Gradient from #8b5cf6 (top-left) to #4f46e5 (bottom-right).
	c1R, c1G, c1B := 139.0, 92.0, 246.0
	c2R, c2G, c2B := 79.0, 70.0, 229.0

	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			fx := float64(x)
			fy := float64(y)

			dist := sdRoundBox(fx-(margin+w/2), fy-(margin+h/2), w/2, h/2, radius)
			if dist <= 1.0 {
				alpha := 1.0
				if dist > 0.0 {
					alpha = 1.0 - dist
				}

				t := (fx + fy) / (2 * s)
				if t < 0 {
					t = 0
				} else if t > 1 {
					t = 1
				}

				r := uint8((c1R*(1-t) + c2R*t) * alpha)
				g := uint8((c1G*(1-t) + c2G*t) * alpha)
				b := uint8((c1B*(1-t) + c2B*t) * alpha)
				a := uint8(255.0 * alpha)

				img.Set(x, y, color.RGBA{R: r, G: g, B: b, A: a})
			}
		}
	}

	// Isometric outer cube.
	cx := s / 2
	cy := s / 2
	scale := s * 0.46

	v0 := pt(cx, cy)
	v1 := pt(cx, cy-scale*0.5)
	v2 := pt(cx+scale*0.433, cy-scale*0.25)
	v3 := pt(cx+scale*0.433, cy+scale*0.25)
	v4 := pt(cx, cy+scale*0.5)
	v5 := pt(cx-scale*0.433, cy+scale*0.25)
	v6 := pt(cx-scale*0.433, cy-scale*0.25)

	fillQuad(img, v0, v6, v1, v2, color.RGBA{255, 255, 255, 245})
	fillQuad(img, v0, v2, v3, v4, color.RGBA{240, 240, 255, 205})
	fillQuad(img, v0, v4, v5, v6, color.RGBA{220, 220, 250, 165})

	// Isometric inner core.
	innerScale := scale * 0.42
	iv0 := pt(cx, cy-scale*0.06)
	iv1 := pt(cx, cy-scale*0.06-innerScale*0.5)
	iv2 := pt(cx+innerScale*0.433, cy-scale*0.06-innerScale*0.25)
	iv3 := pt(cx+innerScale*0.433, cy-scale*0.06+innerScale*0.25)
	iv4 := pt(cx, cy-scale*0.06+innerScale*0.5)
	iv5 := pt(cx-innerScale*0.433, cy-scale*0.06+innerScale*0.25)
	iv6 := pt(cx-innerScale*0.433, cy-scale*0.06-innerScale*0.25)

	coreColor := color.RGBA{109, 40, 217, 240}
	fillQuad(img, iv0, iv6, iv1, iv2, color.RGBA{147, 51, 234, 250})
	fillQuad(img, iv0, iv2, iv3, iv4, coreColor)
	fillQuad(img, iv0, iv4, iv5, iv6, color.RGBA{91, 33, 182, 240})

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil
	}
	return buf.Bytes()
}

type point struct {
	x, y float64
}

func pt(x, y float64) point {
	return point{x: x, y: y}
}

func sdRoundBox(px, py, bx, by, r float64) float64 {
	dx := math.Abs(px) - bx + r
	dy := math.Abs(py) - by + r
	return math.Sqrt(math.Max(dx, 0)*math.Max(dx, 0)+math.Max(dy, 0)*math.Max(dy, 0)) +
		math.Min(math.Max(dx, dy), 0) - r
}

func fillQuad(img *image.RGBA, p1, p2, p3, p4 point, c color.RGBA) {
	fillTriangle(img, p1, p2, p3, c)
	fillTriangle(img, p1, p3, p4, c)
}

func fillTriangle(img *image.RGBA, p1, p2, p3 point, c color.RGBA) {
	minX := int(math.Floor(math.Min(p1.x, math.Min(p2.x, p3.x))))
	maxX := int(math.Ceil(math.Max(p1.x, math.Max(p2.x, p3.x))))
	minY := int(math.Floor(math.Min(p1.y, math.Min(p2.y, p3.y))))
	maxY := int(math.Ceil(math.Max(p1.y, math.Max(p2.y, p3.y))))

	bounds := img.Bounds()
	if minX < bounds.Min.X {
		minX = bounds.Min.X
	}
	if maxX >= bounds.Max.X {
		maxX = bounds.Max.X - 1
	}
	if minY < bounds.Min.Y {
		minY = bounds.Min.Y
	}
	if maxY >= bounds.Max.Y {
		maxY = bounds.Max.Y - 1
	}

	for y := minY; y <= maxY; y++ {
		for x := minX; x <= maxX; x++ {
			fx := float64(x) + 0.5
			fy := float64(y) + 0.5

			d1 := (fx-p2.x)*(p1.y-p2.y) - (p1.x-p2.x)*(fy-p2.y)
			d2 := (fx-p3.x)*(p2.y-p3.y) - (p2.x-p3.x)*(fy-p3.y)
			d3 := (fx-p1.x)*(p3.y-p1.y) - (p3.x-p1.x)*(fy-p1.y)

			hasNeg := (d1 < 0) || (d2 < 0) || (d3 < 0)
			hasPos := (d1 > 0) || (d2 > 0) || (d3 > 0)

			if !(hasNeg && hasPos) {
				orig := img.RGBAAt(x, y)
				alpha := float64(c.A) / 255.0
				invAlpha := 1.0 - alpha
				outR := uint8(float64(c.R)*alpha + float64(orig.R)*invAlpha)
				outG := uint8(float64(c.G)*alpha + float64(orig.G)*invAlpha)
				outB := uint8(float64(c.B)*alpha + float64(orig.B)*invAlpha)
				outA := uint8(math.Max(float64(orig.A), float64(c.A)))
				img.SetRGBA(x, y, color.RGBA{R: outR, G: outG, B: outB, A: outA})
			}
		}
	}
}

// generateTrayIcon renders a 32x32 PNG tray icon without external asset dependencies.
func generateTrayIcon() []byte {
	const size = 32
	img := image.NewRGBA(image.Rect(0, 0, size, size))

	draw.Draw(img, img.Bounds(), &image.Uniform{color.Transparent}, image.Point{}, draw.Src)

	primaryColor := color.RGBA{R: 124, G: 58, B: 237, A: 255}
	lightColor := color.RGBA{R: 255, G: 255, B: 255, A: 230}

	radius := 6
	left, top, right, bottom := 3, 3, 29, 29

	for y := top; y < bottom; y++ {
		for x := left; x < right; x++ {
			inCorner := false
			if x < left+radius && y < top+radius {
				dx := x - (left + radius)
				dy := y - (top + radius)
				if dx*dx+dy*dy > radius*radius {
					inCorner = true
				}
			} else if x >= right-radius && y < top+radius {
				dx := x - (right - radius - 1)
				dy := y - (top + radius)
				if dx*dx+dy*dy > radius*radius {
					inCorner = true
				}
			} else if x < left+radius && y >= bottom-radius {
				dx := x - (left + radius)
				dy := y - (bottom - radius - 1)
				if dx*dx+dy*dy > radius*radius {
					inCorner = true
				}
			} else if x >= right-radius && y >= bottom-radius {
				dx := x - (right - radius - 1)
				dy := y - (bottom - radius - 1)
				if dx*dx+dy*dy > radius*radius {
					inCorner = true
				}
			}

			if !inCorner {
				img.Set(x, y, primaryColor)
			}
		}
	}

	centerPoints := []struct{ x, y int }{
		{16, 8}, {15, 8},
		{17, 9}, {16, 9}, {15, 9}, {14, 9},
		{18, 10}, {17, 10}, {16, 10}, {15, 10}, {14, 10}, {13, 10},
		{16, 11}, {15, 11},
		{17, 12}, {16, 12}, {15, 12}, {14, 12},
		{18, 13}, {17, 13}, {16, 13}, {15, 13}, {14, 13}, {13, 13},
		{19, 14}, {18, 14}, {17, 14}, {16, 14}, {15, 14}, {14, 14}, {13, 14}, {12, 14},
		{18, 15}, {17, 15}, {16, 15}, {15, 15}, {14, 15}, {13, 15},
		{17, 16}, {16, 16}, {15, 16}, {14, 16},
		{16, 17}, {15, 17},
		{17, 18}, {16, 18}, {15, 18},
		{16, 19}, {15, 19},
		{16, 20}, {15, 20},
		{16, 21}, {15, 21},
		{16, 22},
	}

	for _, pt := range centerPoints {
		img.Set(pt.x, pt.y, lightColor)
	}

	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil
	}
	return buf.Bytes()
}

