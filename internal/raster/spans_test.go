package raster

import (
	"bytes"
	"fmt"
	"image"
	"testing"

	"github.com/egoist/mygo/internal/scene"
)

// referenceFills computes coverage for every pixel, without solid spans. Its
// scenes contain plain fills and clips, including fractional and curved edges.
func referenceFills(s *scene.Scene) *Image {
	dst := NewImage(s.Width, s.Height)
	r := renderer{dst: dst, s: s, area: image.Rect(0, 0, s.Width, s.Height)}
	r.clear(s.Clear)
	r.updateBounds()
	for i := range s.Ops {
		op := &s.Ops[i]
		switch op.Kind {
		case scene.OpPushClip:
			cs := scene.ClipShapeOf(op, s.Stops)
			c := clip{shape: newShape(cs.Rect, scene.Corners(cs.Rect, cs.Radii, cs.Continuous)), spans: -1}
			c.round = hasRadii(c.radii)
			c.transform = cs.Transform
			c.inverse, c.valid = cs.Transform.Inverse()
			if c.masked = cs.Masks(); c.masked {
				c.mask = newClipMasking(&cs)
			}
			r.clips = append(r.clips, c)
			r.updateBounds()
		case scene.OpPopClip:
			r.clips = r.clips[:len(r.clips)-1]
			r.updateBounds()
		case scene.OpFill:
			shape := newShape(op.Rect, scene.Corners(op.Rect, op.Radii, op.Continuous))
			ink := op.Color.Premul(1)
			x0, y0, x1, y1 := r.pixelBounds(op.Rect)
			for y := y0; y < y1; y++ {
				for x := x0; x < x1; x++ {
					cov := coverage(&shape, float32(x)+.5, float32(y)+.5) * r.clipCoverage(x, y)
					at := y*dst.Stride + 4*x
					blend(dst.Pix[at:at+4], ink, cov)
				}
			}
		}
	}
	return dst
}

func TestFillSpansMatchPerPixelCoverage(t *testing.T) {
	for _, size := range [][2]int{{83, 71}, {520, 600}} {
		for _, phase := range []float32{0, .125, .5, .875} {
			s := &scene.Scene{Width: size[0], Height: size[1], Clear: scene.Color{R: 19, G: 37, B: 53, A: 127}}
			outer := scene.Rect{X: 3 + phase, Y: 5 + phase, W: float32(size[0]) - 7.5, H: float32(size[1]) - 11.25}
			s.Ops = append(s.Ops, scene.Op{Kind: scene.OpPushClip, Rect: outer})
			// Popping one sibling must discard its cached rows before another
			// clip at the same depth reuses the scratch space.
			for j := range 4 {
				inner := scene.Rect{X: 9 - phase, Y: 7 + float32(j)*11 + phase, W: outer.W - 13.25, H: outer.H - 19.5}
				clipOp := scene.Op{Kind: scene.OpPushClip, Rect: inner}
				if j > 0 {
					clipOp.Radii = [4]float32{8, 4, 11, 3}
					clipOp.Continuous = j == 2
				}
				if j == 3 {
					clipOp.Transform = scene.Translation(6.25, -3.5).Mul(scene.Rotation(3))
				}
				s.Ops = append(s.Ops, clipOp)
				for k := range 5 {
					r := scene.Rect{X: float32(k*13) - .5 + phase, Y: float32(k) + phase, W: 24.5, H: float32(size[1])}
					// Opaque ink avoids the existing one-level difference between
					// integer span blending and floating-point edge blending.
					op := scene.Op{Kind: scene.OpFill, Rect: r, Color: scene.Color{R: byte(37 + 19*k), G: 99, B: 235, A: 255}}
					if k == 3 {
						op.Radii = [4]float32{3, 2, 1, 4}
					}
					s.Ops = append(s.Ops, op)
				}
				s.Ops = append(s.Ops, scene.Op{Kind: scene.OpPopClip})
			}
			s.Ops = append(s.Ops, scene.Op{Kind: scene.OpPopClip})
			want := referenceFills(s)
			var r Renderer
			for range 2 {
				r.Invalidate()
				r.Render(s)
				if !bytes.Equal(r.Image.Pix, want.Pix) {
					for i, v := range want.Pix {
						if r.Image.Pix[i] != v {
							t.Fatalf("size %v phase %g, byte %d: got %d, want %d", size, phase, i, r.Image.Pix[i], v)
						}
					}
				}
			}
			r.Release()
		}
	}
}

func TestWideClipSpans(t *testing.T) {
	for _, radius := range []float32{0, 3e9} {
		s := &scene.Scene{Width: 8, Height: 8, Ops: []scene.Op{
			{Kind: scene.OpPushClip, Rect: scene.Rect{W: 8e9, H: 8e9}, Radii: [4]float32{radius, radius, radius, radius}},
			{Kind: scene.OpFill, Rect: scene.Rect{W: 8, H: 8}, Color: scene.Color{R: 255, A: 255}},
			{Kind: scene.OpFill, Rect: scene.Rect{W: 8, H: 8}, Color: scene.Color{R: 255, A: 255}},
			{Kind: scene.OpPopClip},
		}}
		want := referenceFills(s)
		got := NewImage(8, 8)
		Render(got, s)
		if !bytes.Equal(got.Pix, want.Pix) {
			t.Fatalf("clip radius %g changed pixels when reused", radius)
		}
	}
}

// referenceBorderedFills computes coverage and border blending for every pixel
// without solid spans or blendSpan, matching the per-pixel path of (*renderer).fill.
func referenceBorderedFills(s *scene.Scene) *Image {
	dst := NewImage(s.Width, s.Height)
	r := renderer{dst: dst, s: s, area: image.Rect(0, 0, s.Width, s.Height)}
	r.clear(s.Clear)
	r.updateBounds()
	for i := range s.Ops {
		op := &s.Ops[i]
		switch op.Kind {
		case scene.OpPushClip:
			cs := scene.ClipShapeOf(op, s.Stops)
			c := clip{shape: newShape(cs.Rect, scene.Corners(cs.Rect, cs.Radii, cs.Continuous)), spans: -1}
			c.round = hasRadii(c.radii)
			c.transform = cs.Transform
			c.inverse, c.valid = cs.Transform.Inverse()
			if c.masked = cs.Masks(); c.masked {
				c.mask = newClipMasking(&cs)
			}
			r.clips = append(r.clips, c)
			r.updateBounds()
		case scene.OpPopClip:
			r.clips = r.clips[:len(r.clips)-1]
			r.updateBounds()
		case scene.OpFill:
			if op.Rect.Empty() {
				continue
			}
			opacity := op.Opacity
			if opacity == 0 {
				opacity = 1
			}
			radii := scene.Corners(op.Rect, op.Radii, op.Continuous)
			outer := newShape(op.Rect, radii)
			pt, bp := borderPainter(op, opacity, s.Stops)
			border := op.BorderColor.Premul(opacity)
			bw := op.Border
			if op.BorderColor.A == 0 {
				bw = [4]float32{}
			}
			hasBorder := scene.HasBorder(bw)
			inner := outer
			if hasBorder {
				inner = newShape(scene.InnerRadii(op.Rect, radii, bw))
			}
			hasFill := pt.visible()
			x0, y0, x1, y1 := r.pixelBounds(op.Rect)
			for y := y0; y < y1; y++ {
				py := float32(y) + 0.5
				for x := x0; x < x1; x++ {
					clipCov := r.clipCoverage(x, y)
					if clipCov == 0 {
						continue
					}
					px := float32(x) + 0.5
					oc := coverage(&outer, px, py)
					if oc == 0 {
						continue
					}
					p := dst.Pix[y*dst.Stride+4*x : y*dst.Stride+4*x+4]
					var fc [4]float32
					if hasFill {
						fc = pt.at(px, py)
					}
					if !hasBorder {
						blend(p, fc, oc*clipCov)
						continue
					}
					ic := float32(0)
					if !inner.r.Empty() {
						ic = coverage(&inner, px, py)
					}
					bc := oc - ic
					if bc > 0 && op.Dashed {
						bc *= dash(op.Rect, bw, px, py)
					}
					var bcol [4]float32
					if bc > 0 {
						bcol = borderAt(bp, border, op.BorderColor, px, py)
					}
					blendFilled(p, fc, oc, bcol, max(bc, 0), clipCov)
				}
			}
		}
	}
	return dst
}

func TestBorderedFillSpansMatchPerPixelCoverage(t *testing.T) {
	cases := []struct {
		name  string
		exact bool
		build func(phase float32) *scene.Scene
	}{
		{
			name:  "opaque_uniform_square_round_continuous",
			exact: true,
			build: func(phase float32) *scene.Scene {
				s := &scene.Scene{Width: 120, Height: 96, Clear: scene.Color{R: 19, G: 37, B: 53, A: 255}}
				s.Ops = []scene.Op{
					{Kind: scene.OpFill, Rect: scene.Rect{X: 4 + phase, Y: 4 + phase, W: 32, H: 24}, Color: scene.Color{R: 37, G: 99, B: 235, A: 255}, Border: scene.Uniform(3), BorderColor: scene.Color{R: 17, G: 24, B: 39, A: 255}},
					{Kind: scene.OpFill, Rect: scene.Rect{X: 42 + phase, Y: 4 + phase, W: 34, H: 28}, Radii: [4]float32{8, 4, 10, 2}, Color: scene.Color{R: 220, G: 38, B: 38, A: 255}, Border: scene.Uniform(2), BorderColor: scene.Color{R: 250, G: 204, B: 21, A: 255}},
					{Kind: scene.OpFill, Rect: scene.Rect{X: 82 + phase, Y: 4 + phase, W: 34, H: 30}, Radii: [4]float32{9, 9, 9, 9}, Continuous: true, Color: scene.Color{R: 16, G: 185, B: 129, A: 255}, Border: scene.Uniform(2), BorderColor: scene.Color{R: 6, G: 78, B: 59, A: 255}},
					// Asymmetric continuous corners where one corner's extent c.e exceeds half the width.
					{Kind: scene.OpFill, Rect: scene.Rect{X: 8 + phase, Y: 40 + phase, W: 24, H: 46}, Radii: [4]float32{0, 18, 0, 14}, Continuous: true, Color: scene.Color{R: 99, G: 102, B: 241, A: 255}, Border: [4]float32{3, 2, 4, 2}, BorderColor: scene.Color{R: 255, G: 255, B: 255, A: 255}},
					// Per-side border widths including zero-width sides.
					{Kind: scene.OpFill, Rect: scene.Rect{X: 42 + phase, Y: 40 + phase, W: 34, H: 44}, Radii: [4]float32{6, 6, 6, 6}, Continuous: true, Color: scene.Color{R: 234, G: 88, B: 12, A: 255}, Border: [4]float32{4, 0, 2, 3}, BorderColor: scene.Color{R: 30, G: 41, B: 59, A: 255}},
					// Thick border where inner.r is empty.
					{Kind: scene.OpFill, Rect: scene.Rect{X: 84 + phase, Y: 44 + phase, W: 22, H: 18}, Radii: [4]float32{5, 5, 5, 5}, Continuous: true, Color: scene.Color{R: 255, G: 0, B: 0, A: 255}, Border: scene.Uniform(12), BorderColor: scene.Color{R: 124, G: 58, B: 237, A: 255}},
				}
				return s
			},
		},
		{
			name:  "opaque_border_over_gradient_and_transparent_fill",
			exact: true,
			build: func(phase float32) *scene.Scene {
				s := &scene.Scene{Width: 100, Height: 64, Clear: scene.Color{R: 240, G: 244, B: 248, A: 255}}
				s.Ops = []scene.Op{
					{Kind: scene.OpFill, Rect: scene.Rect{X: 4 + phase, Y: 4 + phase, W: 42, H: 52}, Radii: [4]float32{8, 8, 8, 8}, Color: scene.Color{R: 220, G: 38, B: 38, A: 255}, Color2: scene.Color{R: 250, G: 204, B: 21, A: 255}, Paint: scene.PaintLinear, Gradient: [4]float32{4, 4, 46, 56}, Border: [4]float32{2, 3, 4, 1}, BorderColor: scene.Color{R: 15, G: 23, B: 42, A: 255}},
					{Kind: scene.OpFill, Rect: scene.Rect{X: 52 + phase, Y: 6 + phase, W: 40, H: 48}, Radii: [4]float32{6, 6, 6, 6}, Continuous: true, Color: scene.Color{}, Border: scene.Uniform(3), BorderColor: scene.Color{R: 37, G: 99, B: 235, A: 255}},
				}
				return s
			},
		},
		{
			name:  "translucent_borders_and_opacity",
			exact: false,
			build: func(phase float32) *scene.Scene {
				s := &scene.Scene{Width: 120, Height: 90, Clear: scene.Color{R: 30, G: 60, B: 90, A: 180}}
				s.Ops = []scene.Op{
					// Translucent border over opaque solid fill (BenchmarkRenderFullFrame pattern).
					{Kind: scene.OpFill, Rect: scene.Rect{X: 4 + phase, Y: 4 + phase, W: 32, H: 36}, Radii: [4]float32{8, 8, 8, 8}, Color: scene.Color{R: 37, G: 99, B: 235, A: 255}, Border: scene.Uniform(2), BorderColor: scene.Color{R: 0, G: 0, B: 0, A: 40}},
					// Translucent border over translucent solid fill.
					{Kind: scene.OpFill, Rect: scene.Rect{X: 42 + phase, Y: 4 + phase, W: 32, H: 36}, Radii: [4]float32{7, 7, 7, 7}, Continuous: true, Color: scene.Color{R: 220, G: 38, B: 38, A: 140}, Border: [4]float32{2, 3, 2, 1}, BorderColor: scene.Color{R: 255, G: 255, B: 255, A: 110}},
					// Translucent border over transparent fill.
					{Kind: scene.OpFill, Rect: scene.Rect{X: 80 + phase, Y: 4 + phase, W: 32, H: 36}, Radii: [4]float32{4, 8, 4, 8}, Color: scene.Color{}, Border: scene.Uniform(3), BorderColor: scene.Color{R: 16, G: 185, B: 129, A: 128}},
					// Translucent border over gradient fill (must fall back to per-pixel).
					{Kind: scene.OpFill, Rect: scene.Rect{X: 4 + phase, Y: 46 + phase, W: 48, H: 36}, Radii: [4]float32{6, 6, 6, 6}, Color: scene.Color{R: 37, G: 99, B: 235, A: 200}, Color2: scene.Color{R: 236, G: 72, B: 153, A: 200}, Paint: scene.PaintLinear, Gradient: [4]float32{4, 46, 52, 82}, Border: scene.Uniform(3), BorderColor: scene.Color{R: 0, G: 0, B: 0, A: 90}},
					// Non-unit Op.Opacity with opaque colors.
					{Kind: scene.OpFill, Rect: scene.Rect{X: 60 + phase, Y: 46 + phase, W: 50, H: 36}, Radii: [4]float32{8, 8, 8, 8}, Continuous: true, Color: scene.Color{R: 250, G: 204, B: 21, A: 255}, Border: scene.Uniform(2), BorderColor: scene.Color{R: 17, G: 24, B: 39, A: 255}, Opacity: 0.5},
				}
				return s
			},
		},
		{
			name:  "dashed_and_gradient_borders",
			exact: false,
			build: func(phase float32) *scene.Scene {
				s := &scene.Scene{Width: 110, Height: 64, Clear: scene.Color{R: 245, G: 245, B: 245, A: 255}}
				s.Ops = []scene.Op{
					{Kind: scene.OpFill, Rect: scene.Rect{X: 4 + phase, Y: 4 + phase, W: 46, H: 52}, Radii: [4]float32{8, 8, 8, 8}, Color: scene.Color{R: 37, G: 99, B: 235, A: 255}, Border: scene.Uniform(3), BorderColor: scene.Color{R: 17, G: 24, B: 39, A: 255}, Dashed: true},
					{Kind: scene.OpFill, Rect: scene.Rect{X: 56 + phase, Y: 4 + phase, W: 46, H: 52}, Radii: [4]float32{10, 10, 10, 10}, Continuous: true, Color: scene.Color{R: 255, G: 255, B: 255, A: 255}, Color2: scene.Color{R: 220, G: 38, B: 38, A: 255}, Paint: scene.PaintLinear, Gradient: [4]float32{56, 4, 102, 56}, Border: scene.Uniform(4), BorderColor: scene.Color{R: 255, G: 255, B: 255, A: 255}, BorderPaint: true},
				}
				return s
			},
		},
		{
			name:  "clipped_bordered_fills",
			exact: false,
			build: func(phase float32) *scene.Scene {
				s := &scene.Scene{Width: 120, Height: 90, Clear: scene.Color{R: 24, G: 24, B: 27, A: 255}}
				// Square, rounded, continuous, transformed, and masked clips over bordered boxes.
				clips := []scene.Op{
					{Kind: scene.OpPushClip, Rect: scene.Rect{X: 6 + phase, Y: 6 + phase, W: 48.5, H: 34.5}},
					{Kind: scene.OpPushClip, Rect: scene.Rect{X: 62 - phase, Y: 6 + phase, W: 50, H: 36}, Radii: [4]float32{10, 6, 12, 4}},
					{Kind: scene.OpPushClip, Rect: scene.Rect{X: 6 + phase, Y: 46 + phase, W: 48, H: 38}, Radii: [4]float32{9, 9, 9, 9}, Continuous: true, Transform: scene.Translation(3.25, -1.5).Mul(scene.Rotation(2.5))},
					{Kind: scene.OpPushClip, Rect: scene.Rect{X: 62 + phase, Y: 46 + phase, W: 48, H: 38}, Paint: scene.PaintLinear, Gradient: [4]float32{62, 46, 110, 84}, Color: scene.Color{A: 255}, Color2: scene.Color{A: 0}},
				}
				for i, c := range clips {
					s.Ops = append(s.Ops,
						c,
						scene.Op{Kind: scene.OpFill, Rect: scene.Rect{X: c.Rect.X - 4, Y: c.Rect.Y - 4, W: c.Rect.W + 8, H: c.Rect.H + 8}, Radii: [4]float32{6, 6, 6, 6}, Continuous: i%2 == 1, Color: scene.Color{R: 37, G: 99, B: 235, A: 255}, Border: [4]float32{3, 4, 2, 5}, BorderColor: scene.Color{R: 250, G: 204, B: 21, A: 180}},
						scene.Op{Kind: scene.OpPopClip},
					)
				}
				return s
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, phase := range []float32{0, 0.25, 0.5, 0.75} {
				s := tc.build(phase)
				want := referenceBorderedFills(s)
				var r Renderer
				r.Render(s)
				maxDiff := 1
				if tc.exact {
					maxDiff = 0
				}
				for i, w := range want.Pix {
					g := r.Image.Pix[i]
					d := int(g) - int(w)
					if d < -maxDiff || d > maxDiff {
						px := (i / 4) % s.Width
						py := (i / 4) / s.Width
						t.Fatalf("phase %g pixel (%d,%d) chan %d: got %d, want %d (maxDiff %d)", phase, px, py, i%4, g, w, maxDiff)
					}
				}
				r.Release()
			}
		})
	}
}

// Many small clipped groups must not initialize full-height row caches.
func BenchmarkSmallClipGroups(b *testing.B) {
	s := &scene.Scene{Width: 1024, Height: 1024}
	for y := 0; y < s.Height; y += 16 {
		for x := 0; x < s.Width; x += 16 {
			rc := scene.Rect{X: float32(x), Y: float32(y), W: 16, H: 16}
			s.Ops = append(s.Ops,
				scene.Op{Kind: scene.OpPushClip, Rect: rc},
				scene.Op{Kind: scene.OpFill, Rect: rc, Color: scene.Color{R: 37, G: 99, B: 235, A: 255}},
				scene.Op{Kind: scene.OpPopClip})
		}
	}
	var r Renderer
	defer r.Release()
	r.Render(s)
	b.ReportAllocs()
	for b.Loop() {
		r.Invalidate()
		r.Render(s)
	}
}

func BenchmarkClippedFills(b *testing.B) {
	for _, count := range []int{32, 4096} {
		for _, kind := range []string{"square", "round", "continuous"} {
			b.Run(fmt.Sprintf("%s/%d", kind, count), func(b *testing.B) {
				s := &scene.Scene{Width: 1024, Height: 128}
				c := scene.Op{Kind: scene.OpPushClip, Rect: scene.Rect{X: .25, Y: .5, W: 1023.5, H: 127}}
				if kind != "square" {
					c.Radii = [4]float32{12, 12, 12, 12}
					c.Continuous = kind == "continuous"
				}
				s.Ops = append(s.Ops, c)
				for i := range count {
					s.Ops = append(s.Ops, scene.Op{Kind: scene.OpFill, Rect: scene.Rect{X: float32(i%1024) + .25, W: 2, H: 128}, Color: scene.Color{R: 37, G: 99, B: 235, A: 80}})
				}
				s.Ops = append(s.Ops, scene.Op{Kind: scene.OpPopClip})
				var r Renderer
				defer r.Release()
				r.Render(s)
				b.ReportAllocs()
				for b.Loop() {
					r.Invalidate()
					r.Render(s)
				}
			})
		}
	}
}
