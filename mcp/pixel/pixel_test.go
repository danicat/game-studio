// Copyright 2026 Daniela Petruzalek
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package pixel

import (
	"encoding/json"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// synthesizeFractionalUpscale renders a native pixel-art sprite onto a fractional-pitch grid
// with optional sub-pixel phase shift and simulated 1px seam-edge blur/fringe.
func synthesizeFractionalUpscale(native *image.NRGBA, stepX, stepY, phaseX, phaseY float64, blurSeams bool) *image.NRGBA {
	gw, gh := native.Bounds().Dx(), native.Bounds().Dy()
	outW := int(math.Round(float64(gw) * stepX))
	outH := int(math.Round(float64(gh) * stepY))
	out := image.NewNRGBA(image.Rect(0, 0, outW, outH))

	for y := 0; y < outH; y++ {
		fy := (float64(y) - phaseY) / stepY
		vy := int(math.Floor(fy))
		fracY := fy - float64(vy)
		vyClamped := clampInt(vy, 0, gh-1)

		for x := 0; x < outW; x++ {
			fx := (float64(x) - phaseX) / stepX
			vx := int(math.Floor(fx))
			fracX := fx - float64(vx)
			vxClamped := clampInt(vx, 0, gw-1)

			c := native.NRGBAAt(vxClamped, vyClamped)
			if blurSeams && (fracX < 0.14 || fracX > 0.86 || fracY < 0.14 || fracY > 0.86) {
				// Blend slightly with neighbor across the seam to simulate JPEG/AI edge blur.
				nx := vxClamped
				if fracX < 0.14 && vxClamped > 0 {
					nx = vxClamped - 1
				} else if fracX > 0.86 && vxClamped < gw-1 {
					nx = vxClamped + 1
				}
				ny := vyClamped
				if fracY < 0.14 && vyClamped > 0 {
					ny = vyClamped - 1
				} else if fracY > 0.86 && vyClamped < gh-1 {
					ny = vyClamped + 1
				}
				nb := native.NRGBAAt(nx, ny)
				c = color.NRGBA{
					R: uint8((int(c.R)*2 + int(nb.R)) / 3),
					G: uint8((int(c.G)*2 + int(nb.G)) / 3),
					B: uint8((int(c.B)*2 + int(nb.B)) / 3),
					A: 255,
				}
			}
			out.SetNRGBA(x, y, c)
		}
	}
	return out
}

func makeSyntheticSprite32() *image.NRGBA {
	const size = 32
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	magenta := color.NRGBA{R: 255, G: 0, B: 255, A: 255}
	outline := color.NRGBA{R: 18, G: 18, B: 22, A: 255}
	skin := color.NRGBA{R: 245, G: 205, B: 170, A: 255}
	tunic := color.NRGBA{R: 48, G: 130, B: 215, A: 255}
	belt := color.NRGBA{R: 180, G: 95, B: 45, A: 255}
	boots := color.NRGBA{R: 75, G: 50, B: 38, A: 255}

	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			img.SetNRGBA(x, y, magenta)
		}
	}

	fillRect := func(x0, y0, x1, y1 int, c color.NRGBA) {
		for y := y0; y <= y1; y++ {
			for x := x0; x <= x1; x++ {
				img.SetNRGBA(x, y, c)
			}
		}
	}

	// Head (outline + skin)
	fillRect(10, 4, 21, 13, outline)
	fillRect(11, 5, 20, 12, skin)
	// Eyes
	img.SetNRGBA(13, 8, outline)
	img.SetNRGBA(18, 8, outline)
	// Torso (outline + tunic + belt)
	fillRect(9, 14, 22, 22, outline)
	fillRect(10, 15, 21, 21, tunic)
	fillRect(10, 20, 21, 20, belt)
	// Legs with an enclosed pure-magenta hole between them (closed at bottom by shadow bar)
	fillRect(10, 23, 21, 28, outline)
	fillRect(11, 23, 13, 27, boots)
	fillRect(18, 23, 20, 27, boots)
	// Enclosed pure-magenta pocket inside leg gap: x=15..16, y=24..26
	fillRect(15, 24, 16, 26, magenta)

	return img
}

func TestDetectNativePitchAndExtractFractionalGrid(t *testing.T) {
	native := makeSyntheticSprite32()
	trueStepX := 11.35
	trueStepY := 10.75
	upscaled := synthesizeFractionalUpscale(native, trueStepX, trueStepY, 2.6, 1.8, true)

	// Pass intentionally imprecise nominal pitch within 0.75..1.30 window.
	pitch, err := DetectNativePitch(upscaled, 12.0, 10.0)
	if err != nil {
		t.Fatalf("DetectNativePitch failed: %v", err)
	}
	if math.Abs(pitch.StepX-trueStepX) > 0.08 {
		t.Fatalf("expected StepX near %.2f, got %.4f (conf=%.3f)", trueStepX, pitch.StepX, pitch.ConfidenceX)
	}
	if math.Abs(pitch.StepY-trueStepY) > 0.08 {
		t.Fatalf("expected StepY near %.2f, got %.4f (conf=%.3f)", trueStepY, pitch.StepY, pitch.ConfidenceY)
	}
	if pitch.ConfidenceX < 0.25 || pitch.ConfidenceY < 0.25 {
		t.Fatalf("expected strong pitch confidence, got confX=%.3f confY=%.3f", pitch.ConfidenceX, pitch.ConfidenceY)
	}

	ext, err := ExtractGrid(upscaled, ExtractOptions{
		SlotCols:      1,
		SlotRows:      1,
		TargetCellW:   32,
		TargetCellH:   32,
		NominalPitchX: 12.0,
		NominalPitchY: 10.0,
		ChromaKey:     "auto",
	})
	if err != nil {
		t.Fatalf("ExtractGrid failed: %v", err)
	}
	if ext.DetectedKey != "#FF00FF" {
		t.Fatalf("expected auto-detected key #FF00FF, got %q", ext.DetectedKey)
	}
	if ext.Image.Bounds().Dx() != 32 || ext.Image.Bounds().Dy() != 32 {
		t.Fatalf("expected 32x32 extracted cell, got %dx%d", ext.Image.Bounds().Dx(), ext.Image.Bounds().Dy())
	}

	// Verify inner-core median sampling rejected seam blur -> near-zero intra-block variance.
	if ext.MixelScore > 5.0 {
		t.Fatalf("expected near-zero mixel score on inner-core sampling, got %.3f", ext.MixelScore)
	}

	// Verify enclosed pure-magenta leg-gap hole was cleaned (total cleaned holes >= 4).
	if len(ext.Slots) != 1 || ext.Slots[0].CleanedHolePixels == 0 {
		t.Fatalf("expected enclosed pure-magenta hole cleanup, got slots=%+v", ext.Slots)
	}

	// Verify QA reports zero chroma leak and exact opaque foreground presence.
	kc := ext.KeyColor
	qa, err := AuditPixelCraft(ext.Image, AuditOptions{
		PrecomputedMixelScore: &ext.MixelScore,
		KeyColor:              &kc,
	})
	if err != nil {
		t.Fatalf("AuditPixelCraft failed: %v", err)
	}
	if qa.ChromaLeakPct != 0 {
		t.Fatalf("expected 0%% chroma leak, got %.3f%%", qa.ChromaLeakPct)
	}
	if qa.OpaquePixels < 150 {
		t.Fatalf("expected substantial extracted foreground, got %d opaque pixels", qa.OpaquePixels)
	}
}

func TestMultiSlotSliverPruningAndOutlineDespill(t *testing.T) {
	// Build a 2-slot horizontal sheet (each slot 16x16 native, upscaled 4x -> 128x64).
	native := image.NewNRGBA(image.Rect(0, 0, 32, 16))
	magenta := color.NRGBA{R: 255, G: 0, B: 255, A: 255}
	darkSpill := color.NRGBA{R: 70, G: 18, B: 74, A: 255}  // magenta-tainted dark outline
	warmSpill := color.NRGBA{R: 150, G: 60, B: 110, A: 255} // magenta-tainted warm outline
	interiorPurple := color.NRGBA{R: 140, G: 40, B: 160, A: 255}
	body := color.NRGBA{R: 80, G: 160, B: 220, A: 255}

	for y := 0; y < 16; y++ {
		for x := 0; x < 32; x++ {
			native.SetNRGBA(x, y, magenta)
		}
	}

	// Slot 0 main character at x=3..11, y=3..12 (9x10 = 90 px).
	for y := 3; y <= 12; y++ {
		for x := 3; x <= 11; x++ {
			if x == 3 || x == 11 || y == 3 || y == 12 {
				if y < 8 {
					native.SetNRGBA(x, y, darkSpill)
				} else {
					native.SetNRGBA(x, y, warmSpill)
				}
			} else if x == 7 && y == 7 {
				native.SetNRGBA(x, y, interiorPurple)
			} else {
				native.SetNRGBA(x, y, body)
			}
		}
	}
	// Detached edge sliver touching the cut seam x=15 in slot 0 (area = 4 px < 12% of 94 px).
	native.SetNRGBA(15, 6, body)
	native.SetNRGBA(15, 7, body)
	native.SetNRGBA(14, 6, body)
	native.SetNRGBA(14, 7, body)

	// Slot 1 main character at x=20..28, y=3..12.
	for y := 3; y <= 12; y++ {
		for x := 20; x <= 28; x++ {
			native.SetNRGBA(x, y, body)
		}
	}

	upscaled := synthesizeFractionalUpscale(native, 4.0, 4.0, 0, 0, false)
	ext, err := ExtractGrid(upscaled, ExtractOptions{
		SlotCols:      2,
		SlotRows:      1,
		TargetCellW:   16,
		TargetCellH:   16,
		StepXOverride: 4.0,
		StepYOverride: 4.0,
		ChromaKey:     "#FF00FF",
	})
	if err != nil {
		t.Fatalf("ExtractGrid 2-slot failed: %v", err)
	}
	if len(ext.Slots) != 2 {
		t.Fatalf("expected 2 slots, got %d", len(ext.Slots))
	}
	if ext.Slots[0].PrunedSliverPixels != 4 {
		t.Fatalf("expected 4 pruned sliver pixels in slot 0, got %d", ext.Slots[0].PrunedSliverPixels)
	}
	if ext.Image.NRGBAAt(15, 6).A != 0 || ext.Image.NRGBAAt(14, 7).A != 0 {
		t.Fatalf("expected edge sliver at slot 0 cut seam to be cleared")
	}
	if ext.Slots[0].DespilledPixels == 0 {
		t.Fatalf("expected outer outline pixels in slot 0 to be despilled")
	}

	// Dark outer outline pixel (3,4) must have reduced magenta spill (B reduced near G).
	outDark := ext.Image.NRGBAAt(3, 4)
	if outDark.B >= darkSpill.B {
		t.Fatalf("expected despilled dark outline B < %d, got %+v", darkSpill.B, outDark)
	}
	// Warm outer outline pixel (3,9) must have blue magenta spill suppressed.
	outWarm := ext.Image.NRGBAAt(3, 9)
	if outWarm.B >= warmSpill.B {
		t.Fatalf("expected despilled warm outline B < %d, got %+v", warmSpill.B, outWarm)
	}
	// Interior purple pixel (7,7) must stay untouched.
	if got := ext.Image.NRGBAAt(7, 7); got != interiorPurple {
		t.Fatalf("expected interior pixel to stay untouched (%+v), got %+v", interiorPurple, got)
	}
}

func TestQuantizeRGB333Bayer4AndProtectOutlines(t *testing.T) {
	// 32x32 image: smooth blue sky gradient + bright face patch with dark 1px outline & 2x2 eye + catchlight.
	img := image.NewNRGBA(image.Rect(0, 0, 32, 32))
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			// Smooth sky gradient that sits between RGB333 levels.
			r := uint8(10 + (y * 2))
			g := uint8(55 + (y * 3))
			b := uint8(128 + (x * 2))
			img.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: 255})
		}
	}

	// Draw face patch (warm midtone) with 1px dark outline (#181820) and 2x2 dark eye + white catchlight.
	darkOutline := color.NRGBA{R: 24, G: 24, B: 32, A: 255}
	faceColor := color.NRGBA{R: 235, G: 195, B: 165, A: 255}
	eyeDark := color.NRGBA{R: 20, G: 20, B: 26, A: 255}
	catchlight := color.NRGBA{R: 250, G: 250, B: 250, A: 255}

	for y := 10; y <= 22; y++ {
		for x := 10; x <= 22; x++ {
			if x == 10 || x == 22 || y == 10 || y == 22 {
				img.SetNRGBA(x, y, darkOutline)
			} else {
				img.SetNRGBA(x, y, faceColor)
			}
		}
	}
	// Small 2x2 eye cluster + bright specular highlight.
	img.SetNRGBA(14, 15, eyeDark)
	img.SetNRGBA(15, 15, eyeDark)
	img.SetNRGBA(14, 16, eyeDark)
	img.SetNRGBA(15, 16, catchlight)

	qNoDither, err := Quantize(img, QuantizeOptions{
		RGB333: true,
		Dither: "none",
	})
	if err != nil {
		t.Fatalf("Quantize RGB333 (none) failed: %v", err)
	}

	qBayer4, err := Quantize(img, QuantizeOptions{
		RGB333:             true,
		Dither:             "bayer4",
		DitherStrength:     0.85,
		HasDitherStrength:  true,
		ProtectOutlines:    true,
		HasProtectOutlines: true,
	})
	if err != nil {
		t.Fatalf("Quantize RGB333 (bayer4) failed: %v", err)
	}

	// Every pixel must strictly lie on Mega Drive RGB333 3-bit levels.
	skyDiffs := 0
	for y := 0; y < 32; y++ {
		for x := 0; x < 32; x++ {
			c := qBayer4.Image.NRGBAAt(x, y)
			if !IsRGB333(c) {
				t.Fatalf("pixel (%d,%d) = %+v is not valid RGB333", x, y, c)
			}
			if y < 8 && c != qNoDither.Image.NRGBAAt(x, y) {
				skyDiffs++
			}
		}
	}
	if skyDiffs == 0 {
		t.Fatalf("expected Bayer4 dithering to introduce ordered transitions in the smooth sky gradient")
	}
	if qBayer4.ProtectedPixels == 0 {
		t.Fatalf("expected ProtectOutlines to protect dark outline and eye pixels")
	}

	// Verify dark eye pixels & catchlight matched exact undithered RGB333 snap.
	for _, pt := range [][2]int{{14, 15}, {15, 15}, {14, 16}, {15, 16}, {10, 14}, {22, 14}} {
		got := qBayer4.Image.NRGBAAt(pt[0], pt[1])
		want := qNoDither.Image.NRGBAAt(pt[0], pt[1])
		if got != want {
			t.Fatalf("protected pixel (%d,%d) was dirtied by dithering: got %+v, want %+v", pt[0], pt[1], got, want)
		}
	}

	// Also verify median-cut N-color budget + Bayer2.
	qMed, err := Quantize(img, QuantizeOptions{
		MaxColors:         6,
		Dither:            "bayer2",
		DitherStrength:    0.5,
		HasDitherStrength: true,
	})
	if err != nil {
		t.Fatalf("Quantize median-cut failed: %v", err)
	}
	if len(qMed.Palette) > 6 {
		t.Fatalf("expected <= 6 colors from median-cut, got %d", len(qMed.Palette))
	}
}

func TestBakePaletteCycleStripJSONAndGIF(t *testing.T) {
	// 8x8 tile using an explicit 6-color CLUT where indices 2..5 form a 4-color waterfall cycle.
	palHex := []string{
		"#101820", // 0: static dark rock
		"#405060", // 1: static light rock
		"#1040A0", // 2: waterfall deep blue
		"#2070D0", // 3: waterfall mid blue
		"#50B0F0", // 4: waterfall bright blue
		"#D0F4FF", // 5: waterfall foam
	}
	palColors := make([]color.NRGBA, len(palHex))
	for i, h := range palHex {
		c, err := ParseHexColor(h)
		if err != nil {
			t.Fatalf("parse %s: %v", h, err)
		}
		palColors[i] = c
	}

	img := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			if x < 2 || x >= 6 {
				img.SetNRGBA(x, y, palColors[x%2]) // static rock
			} else {
				img.SetNRGBA(x, y, palColors[2+(y%4)]) // waterfall indices 2,3,4,5
			}
		}
	}

	q, err := Quantize(img, QuantizeOptions{Palette: palHex})
	if err != nil {
		t.Fatalf("Quantize explicit palette failed: %v", err)
	}

	res, err := BakePaletteCycle(q, CycleBakeOptions{
		Cycles: []PaletteCycleSpec{
			{Name: "waterfall", From: 2, To: 5, Step: 1},
		},
		CycleFrames:     0, // auto LCM -> 4 frames
		FrameDurationMs: 120,
		StripImageName:  "waterfall_strip.png",
		GifScale:        2,
	})
	if err != nil {
		t.Fatalf("BakePaletteCycle failed: %v", err)
	}
	if res.Metadata.FrameCount != 4 {
		t.Fatalf("expected auto LCM 4 frames, got %d", res.Metadata.FrameCount)
	}
	if res.Strip.Bounds().Dx() != 32 || res.Strip.Bounds().Dy() != 8 {
		t.Fatalf("expected 32x8 strip, got %dx%d", res.Strip.Bounds().Dx(), res.Strip.Bounds().Dy())
	}

	// Verify static rock pixel (0,0) never changes while waterfall pixel (3,0) rotates through all 4 blues.
	seenWaterfall := make(map[color.NRGBA]bool)
	for f := 0; f < 4; f++ {
		if got := res.Strip.NRGBAAt(f*8+0, 0); got != palColors[0] {
			t.Fatalf("frame %d static pixel changed: got %+v, want %+v", f, got, palColors[0])
		}
		wf := res.Strip.NRGBAAt(f*8+3, 0)
		seenWaterfall[wf] = true
	}
	if len(seenWaterfall) != 4 {
		t.Fatalf("expected waterfall pixel to cycle through 4 distinct colors, saw %d", len(seenWaterfall))
	}

	// Write strip PNG, Aseprite JSON, and animated GIF to temp dir and decode them back.
	tmp := t.TempDir()
	stripPath := filepath.Join(tmp, "waterfall_strip.png")
	jsonPath := filepath.Join(tmp, "waterfall_strip.json")
	gifPath := filepath.Join(tmp, "waterfall.gif")

	if err := WritePNG(stripPath, res.Strip); err != nil {
		t.Fatalf("WritePNG: %v", err)
	}
	if err := WriteJSON(jsonPath, res.Manifest); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
	if err := WriteGIF(gifPath, res.GIF); err != nil {
		t.Fatalf("WriteGIF: %v", err)
	}

	// Round-trip decode PNG strip.
	pf, err := os.Open(stripPath)
	if err != nil {
		t.Fatalf("open strip: %v", err)
	}
	decodedStrip, err := png.Decode(pf)
	_ = pf.Close()
	if err != nil {
		t.Fatalf("decode strip PNG: %v", err)
	}
	if decodedStrip.Bounds().Dx() != 32 || decodedStrip.Bounds().Dy() != 8 {
		t.Fatalf("decoded strip size mismatch: %v", decodedStrip.Bounds())
	}

	// Round-trip decode animated GIF.
	gf, err := os.Open(gifPath)
	if err != nil {
		t.Fatalf("open gif: %v", err)
	}
	decodedGIF, err := gif.DecodeAll(gf)
	_ = gf.Close()
	if err != nil {
		t.Fatalf("decode GIF: %v", err)
	}
	if len(decodedGIF.Image) != 4 {
		t.Fatalf("expected 4 GIF frames, got %d", len(decodedGIF.Image))
	}
	if decodedGIF.Image[0].Bounds().Dx() != 16 || decodedGIF.Image[0].Bounds().Dy() != 16 {
		t.Fatalf("expected 2x scaled 16x16 GIF frames, got %v", decodedGIF.Image[0].Bounds())
	}

	// Round-trip decode Aseprite JSON manifest.
	rawJSON, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatalf("read JSON: %v", err)
	}
	var parsed AsepriteSheetJSON
	if err := json.Unmarshal(rawJSON, &parsed); err != nil {
		t.Fatalf("unmarshal Aseprite JSON: %v", err)
	}
	if len(parsed.Frames) != 4 || len(parsed.Meta.FrameTags) != 1 {
		t.Fatalf("unexpected manifest frames=%d tags=%d", len(parsed.Frames), len(parsed.Meta.FrameTags))
	}
	if parsed.Meta.FrameTags[0].From != 0 || parsed.Meta.FrameTags[0].To != 3 {
		t.Fatalf("unexpected frameTag range: %+v", parsed.Meta.FrameTags[0])
	}

	// Fail-fast error checks on invalid cycle specs.
	if _, err := BakePaletteCycle(q, CycleBakeOptions{
		Cycles: []PaletteCycleSpec{{From: 2, To: 99}},
	}); err == nil {
		t.Fatalf("expected error for out-of-range cycle")
	}
	if _, err := BakePaletteCycle(q, CycleBakeOptions{
		Cycles: []PaletteCycleSpec{{From: 3, To: 3}},
	}); err == nil {
		t.Fatalf("expected error for to <= from")
	}
	if _, err := BakePaletteCycle(q, CycleBakeOptions{
		Cycles: []PaletteCycleSpec{
			{From: 1, To: 3},
			{From: 3, To: 5},
		},
	}); err == nil {
		t.Fatalf("expected error for overlapping cycles")
	}
}

func TestSeamlessWrapQAAndOrphanDetection(t *testing.T) {
	// 1. Seamless tile where left==right and top==bottom.
	seamless := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			// Periodic cosine wave so x=0 matches x=15 and y=0 matches y=15 cleanly.
			vx := math.Cos(2.0 * math.Pi * float64(x) / 15.0)
			vy := math.Cos(2.0 * math.Pi * float64(y) / 15.0)
			v := uint8(120 + 60*vx*vy)
			seamless.SetNRGBA(x, y, color.NRGBA{R: v, G: v, B: uint8(180), A: 255})
		}
	}
	qaSeam, err := AuditPixelCraft(seamless, AuditOptions{})
	if err != nil {
		t.Fatalf("AuditPixelCraft seamless: %v", err)
	}
	if qaSeam.WrapErrorX != 0 || qaSeam.WrapErrorY != 0 {
		t.Fatalf("expected 0 wrap error on exact seamless tile, got wrapX=%.4f wrapY=%.4f", qaSeam.WrapErrorX, qaSeam.WrapErrorY)
	}

	// 2. Broken-seam tile (hard color jump between left/right and top/bottom).
	broken := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			broken.SetNRGBA(x, y, color.NRGBA{
				R: uint8(x * 16),
				G: uint8(y * 16),
				B: 40,
				A: 255,
			})
		}
	}
	qaBroken, err := AuditPixelCraft(broken, AuditOptions{})
	if err != nil {
		t.Fatalf("AuditPixelCraft broken: %v", err)
	}
	if qaBroken.WrapErrorX < 60 || qaBroken.WrapErrorY < 60 {
		t.Fatalf("expected high wrap error on non-seamless gradient, got wrapX=%.2f wrapY=%.2f", qaBroken.WrapErrorX, qaBroken.WrapErrorY)
	}

	// 3. Transparent sprite with 2 isolated 1px orphan specks and 1 chroma-leaked pixel.
	sprite := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	for y := 5; y <= 10; y++ {
		for x := 5; x <= 10; x++ {
			sprite.SetNRGBA(x, y, color.NRGBA{R: 50, G: 120, B: 200, A: 255})
		}
	}
	// Two isolated 1px orphan specks.
	sprite.SetNRGBA(1, 1, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
	sprite.SetNRGBA(14, 14, color.NRGBA{R: 255, G: 0, B: 255, A: 255}) // also a magenta chroma leak

	key := color.NRGBA{R: 255, G: 0, B: 255, A: 255}
	qaSprite, err := AuditPixelCraft(sprite, AuditOptions{KeyColor: &key})
	if err != nil {
		t.Fatalf("AuditPixelCraft sprite: %v", err)
	}
	if qaSprite.OrphanPixels != 2 {
		t.Fatalf("expected 2 orphan pixels, got %d", qaSprite.OrphanPixels)
	}
	if qaSprite.UniqueColors != 3 {
		t.Fatalf("expected 3 unique colors, got %d", qaSprite.UniqueColors)
	}
	if qaSprite.ChromaLeakPct <= 0 {
		t.Fatalf("expected > 0%% chroma leak, got %.4f%%", qaSprite.ChromaLeakPct)
	}
	if len(qaSprite.Warnings) == 0 {
		t.Fatalf("expected QA warnings for orphan pixels and chroma leak")
	}

	// 4. MeasureMixelScore: crisp upscaled grid yields 0, heavily blurred/mixel grid yields > 20.
	crisp := synthesizeFractionalUpscale(sprite, 4.0, 4.0, 0, 0, false)
	msCrisp, err := MeasureMixelScore(crisp, 4.0, 4.0, 0, 0)
	if err != nil {
		t.Fatalf("MeasureMixelScore crisp: %v", err)
	}
	if msCrisp != 0 {
		t.Fatalf("expected 0 mixel score on crisp 4x blocks, got %.4f", msCrisp)
	}
	// Inject checkerboard mixel noise inside every 4x4 block.
	mixelImg, _ := ToNRGBA(crisp)
	for y := 0; y < mixelImg.Bounds().Dy(); y++ {
		for x := 0; x < mixelImg.Bounds().Dx(); x++ {
			if (x+y)%2 == 0 {
				mixelImg.SetNRGBA(x, y, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
			} else {
				mixelImg.SetNRGBA(x, y, color.NRGBA{R: 0, G: 0, B: 0, A: 255})
			}
		}
	}
	msDirty, err := MeasureMixelScore(mixelImg, 4.0, 4.0, 0, 0)
	if err != nil {
		t.Fatalf("MeasureMixelScore dirty: %v", err)
	}
	if msDirty < 1000 {
		t.Fatalf("expected large mixel score on checkerboard noise inside 4x4 blocks, got %.2f", msDirty)
	}
}

func TestGreenChromaAutoDetectDespillAndFailFastValidation(t *testing.T) {
	// Green screen auto-detection + green outline despill.
	img := image.NewNRGBA(image.Rect(0, 0, 16, 16))
	green := color.NRGBA{R: 0, G: 255, B: 0, A: 255}
	greenSpillOutline := color.NRGBA{R: 35, G: 95, B: 30, A: 255}
	body := color.NRGBA{R: 200, G: 140, B: 90, A: 255}
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.SetNRGBA(x, y, green)
		}
	}
	for y := 4; y <= 11; y++ {
		for x := 4; x <= 11; x++ {
			if x == 4 || x == 11 || y == 4 || y == 11 {
				img.SetNRGBA(x, y, greenSpillOutline)
			} else {
				img.SetNRGBA(x, y, body)
			}
		}
	}

	upscaled := synthesizeFractionalUpscale(img, 4.0, 4.0, 0, 0, false)
	ext, err := ExtractGrid(upscaled, ExtractOptions{
		TargetCellW:   16,
		TargetCellH:   16,
		StepXOverride: 4.0,
		StepYOverride: 4.0,
		ChromaKey:     "auto",
	})
	if err != nil {
		t.Fatalf("ExtractGrid green auto failed: %v", err)
	}
	if ext.DetectedKey != "#00FF00" {
		t.Fatalf("expected auto-detected #00FF00 key, got %q", ext.DetectedKey)
	}
	if ext.Image.NRGBAAt(0, 0).A != 0 {
		t.Fatalf("expected green border to be keyed transparent")
	}
	outPx := ext.Image.NRGBAAt(4, 6)
	if outPx.G > outPx.R {
		t.Fatalf("expected green spill on outer outline to be clamped to max(R,B), got %+v", outPx)
	}

	// Fail-fast input validations.
	if _, err := DetectNativePitch(nil, 4, 4); err == nil {
		t.Fatalf("expected error on nil image")
	}
	if _, err := DetectNativePitch(img, 0.5, 4); err == nil {
		t.Fatalf("expected error on nominalPitch < 1.0")
	}
	if _, err := Quantize(img, QuantizeOptions{Dither: "floyd"}); err == nil {
		t.Fatalf("expected error on unsupported dither mode")
	}
	if _, err := Quantize(img, QuantizeOptions{Dither: "bayer4", DitherStrength: 1.5, HasDitherStrength: true}); err == nil {
		t.Fatalf("expected error on ditherStrength > 1.0")
	}
	if _, err := Quantize(img, QuantizeOptions{Palette: []string{"not-a-hex"}}); err == nil {
		t.Fatalf("expected error on invalid hex color")
	}
}
