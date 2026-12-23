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
	"image"
	"image/color"
	"math"
	"testing"
)

func TestMeasureMixelScoreBoundaries(t *testing.T) {
	if _, err := MeasureMixelScore(nil, 4, 4, 0, 0); err == nil {
		t.Fatal("expected nil image to fail MeasureMixelScore")
	}

	// Clean 8x8 image made of 4x4 uniform blocks -> MixelScore == 0.
	clean := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	for y := range 8 {
		for x := range 8 {
			if x < 4 {
				clean.SetNRGBA(x, y, color.NRGBA{R: 20, G: 40, B: 60, A: 255})
			} else {
				clean.SetNRGBA(x, y, color.NRGBA{R: 200, G: 180, B: 160, A: 255})
			}
		}
	}
	if ms, err := MeasureMixelScore(clean, 1.0, 1.0, 0, 0); err != nil || ms != 0 {
		t.Fatalf("expected step<=1 to return 0, got %v err=%v", ms, err)
	}
	if ms, err := MeasureMixelScore(clean, 4.0, 4.0, 0, 0); err != nil || ms != 0 {
		t.Fatalf("expected clean block image MixelScore==0, got %v err=%v", ms, err)
	}

	// Checkerboard noise inside 4x4 blocks yields high intra-block variance (> 25).
	noisy := image.NewNRGBA(image.Rect(0, 0, 8, 8))
	for y := range 8 {
		for x := range 8 {
			if (x+y)%2 == 0 {
				noisy.SetNRGBA(x, y, color.NRGBA{R: 0, G: 0, B: 0, A: 255})
			} else {
				noisy.SetNRGBA(x, y, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
			}
		}
	}
	if ms, err := MeasureMixelScore(noisy, 4.0, 4.0, 0, 0); err != nil || ms <= 25.0 {
		t.Fatalf("expected noisy image MixelScore > 25, got %v err=%v", ms, err)
	}
	// Asymmetric step clamping (stepX < 1, stepY > 1) and oversized step clamping (gridW/gridH -> 1).
	if ms, err := MeasureMixelScore(noisy, 0.5, 4.0, 0, 0); err != nil || ms <= 0 {
		t.Fatalf("expected asymmetric step mixel score > 0, got %v err=%v", ms, err)
	}
	if ms, err := MeasureMixelScore(noisy, 4.0, 0.5, 0, 0); err != nil || ms <= 0 {
		t.Fatalf("expected asymmetric stepY mixel score > 0, got %v err=%v", ms, err)
	}
	if _, err := MeasureMixelScore(noisy, 100.0, 100.0, 0, 0); err != nil {
		t.Fatalf("expected oversized step clamping to succeed: %v", err)
	}
}

func TestMeasureWrapErrorAndEdgePixelDelta(t *testing.T) {
	if wx, wy := MeasureWrapError(nil); wx != 0 || wy != 0 {
		t.Fatalf("expected (0, 0) for nil image, got (%v, %v)", wx, wy)
	}
	one := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	if wx, wy := MeasureWrapError(one); wx != 0 || wy != 0 {
		t.Fatalf("expected (0, 0) for 1x1 image, got (%v, %v)", wx, wy)
	}

	// Exact RGB delta on equal alpha: (|10-40| + |20-50| + |30-60|)/3 = 30.
	if d := edgePixelDelta(color.NRGBA{10, 20, 30, 255}, color.NRGBA{40, 50, 60, 255}); math.Abs(d-30.0) > 1e-6 {
		t.Fatalf("edgePixelDelta opaque = %v, want 30", d)
	}
	// Exact RGBA delta on differing alpha: (0 + 0 + 0 + 200)/4 = 50.
	if d := edgePixelDelta(color.NRGBA{10, 20, 30, 200}, color.NRGBA{10, 20, 30, 0}); math.Abs(d-50.0) > 1e-6 {
		t.Fatalf("edgePixelDelta alpha diff = %v, want 50", d)
	}
	// Both transparent -> 0 regardless of hidden RGB.
	if d := edgePixelDelta(color.NRGBA{255, 0, 0, 0}, color.NRGBA{0, 255, 0, 0}); d != 0 {
		t.Fatalf("edgePixelDelta both transparent = %v, want 0", d)
	}

	// 2x1 horizontal mismatch: wrapX == 60, wrapY == 0.
	horiz := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	horiz.SetNRGBA(0, 0, color.NRGBA{0, 0, 0, 255})
	horiz.SetNRGBA(1, 0, color.NRGBA{60, 60, 60, 255})
	if wx, wy := MeasureWrapError(horiz); math.Abs(wx-60.0) > 1e-6 || wy != 0 {
		t.Fatalf("MeasureWrapError 2x1 = (%v, %v), want (60, 0)", wx, wy)
	}
	// 1x2 vertical mismatch: wrapX == 0, wrapY == 90.
	vert := image.NewNRGBA(image.Rect(0, 0, 1, 2))
	vert.SetNRGBA(0, 0, color.NRGBA{0, 0, 0, 255})
	vert.SetNRGBA(0, 1, color.NRGBA{90, 90, 90, 255})
	if wx, wy := MeasureWrapError(vert); wx != 0 || math.Abs(wy-90.0) > 1e-6 {
		t.Fatalf("MeasureWrapError 1x2 = (%v, %v), want (0, 90)", wx, wy)
	}
}

func TestAuditPixelCraftOrphansChromaLeaksAndWarnings(t *testing.T) {
	if _, err := AuditPixelCraft(nil, AuditOptions{}); err == nil {
		t.Fatal("expected nil image to fail AuditPixelCraft")
	}

	// 1. Transparent sprite with:
	// - a 2x2 connected opaque block (no orphans)
	// - 1 isolated opaque pixel at (5,5) (A=128 exact boundary -> 1 orphan!)
	// - 1 semi-transparent pixel at (0,5) (A=127 -> treated as transparent, not opaque/orphan)
	// - 1 green chroma-leak pixel inside the 2x2 block (1/5 = 20% > 1% -> triggers chroma leak warning!)
	img := image.NewNRGBA(image.Rect(0, 0, 6, 6))
	greenKey := color.NRGBA{R: 0, G: 255, B: 0, A: 255}
	img.SetNRGBA(1, 1, color.NRGBA{R: 10, G: 250, B: 10, A: 255}) // within default 55 tol of greenKey
	img.SetNRGBA(2, 1, color.NRGBA{R: 100, G: 50, B: 50, A: 255})
	img.SetNRGBA(1, 2, color.NRGBA{R: 100, G: 50, B: 50, A: 255})
	img.SetNRGBA(2, 2, color.NRGBA{R: 200, G: 100, B: 50, A: 255})
	img.SetNRGBA(5, 5, color.NRGBA{R: 200, G: 100, B: 50, A: 128}) // isolated orphan at A==128
	img.SetNRGBA(0, 5, color.NRGBA{R: 200, G: 100, B: 50, A: 127}) // transparent (<128)

	highMixel := 30.0
	rep, err := AuditPixelCraft(img, AuditOptions{
		PrecomputedMixelScore: &highMixel,
		KeyColor:              &greenKey,
	})
	if err != nil {
		t.Fatalf("AuditPixelCraft failed: %v", err)
	}
	if rep.Width != 6 || rep.Height != 6 || rep.OpaquePixels != 5 || rep.UniqueColors != 3 || rep.OrphanPixels != 1 || math.Abs(rep.ChromaLeakPct-20.0) > 1e-4 || rep.MixelScore != 30.0 {
		t.Fatalf("unexpected QAReport: %+v", rep)
	}
	// All 3 warnings (mixelScore > 25, orphanPixels > 0, chromaLeakPct > 1.0) must fire.
	if len(rep.Warnings) != 3 {
		t.Fatalf("expected 3 warnings, got %d: %v", len(rep.Warnings), rep.Warnings)
	}

	// Custom tight KeyLeakTolerance=1 drops chromaLeakPct to 0 and clears the chroma warning.
	lowMixel := 25.0 // exact boundary <= 25.0 -> no mixel warning
	rep2, err := AuditPixelCraft(img, AuditOptions{
		PrecomputedMixelScore: &lowMixel,
		KeyColor:              &greenKey,
		KeyLeakTolerance:      1.0,
	})
	if err != nil || rep2.ChromaLeakPct != 0 || len(rep2.Warnings) != 1 {
		t.Fatalf("expected only orphan warning at exact boundary, got %+v err=%v", rep2, err)
	}

	// 2. Fully opaque tile with exact boundary checks for interior orphans:
	// - center differs by >65 from uniform (<=12) 8-neighbors -> 1 orphan
	// - center differs by exactly 65 -> 0 orphans
	// - one neighbor differs from (x-1,y-1) by exactly 12 -> still uniform (1 orphan); by 13 -> non-uniform (0 orphans)
	opaque := image.NewNRGBA(image.Rect(0, 0, 5, 5))
	fillOpaque := func(c color.NRGBA) {
		for y := range 5 {
			for x := range 5 {
				opaque.SetNRGBA(x, y, c)
			}
		}
	}
	fillOpaque(color.NRGBA{R: 40, G: 40, B: 40, A: 255})
	opaque.SetNRGBA(2, 2, color.NRGBA{R: 106, G: 40, B: 40, A: 255}) // dist == 66 > 65 -> orphan
	if repOpaque, err := AuditPixelCraft(opaque, AuditOptions{}); err != nil || repOpaque.OrphanPixels != 1 {
		t.Fatalf("expected 1 opaque interior orphan at dist=66, got %+v err=%v", repOpaque, err)
	}
	opaque.SetNRGBA(2, 2, color.NRGBA{R: 105, G: 40, B: 40, A: 255}) // dist == 65 -> NOT orphan
	if repClean, err := AuditPixelCraft(opaque, AuditOptions{}); err != nil || repClean.OrphanPixels != 0 || len(repClean.Warnings) != 0 {
		t.Fatalf("expected 0 orphans at exact dist=65 boundary, got %+v err=%v", repClean, err)
	}
	// Uniformity boundary on neighbor (3,2): dist 12 vs 13 from ref (1,1).
	opaque.SetNRGBA(2, 2, color.NRGBA{R: 250, G: 40, B: 40, A: 255})
	opaque.SetNRGBA(3, 2, color.NRGBA{R: 52, G: 40, B: 40, A: 255}) // dist == 12 <= 12 -> still orphan
	if r, err := AuditPixelCraft(opaque, AuditOptions{}); err != nil || r.OrphanPixels != 1 {
		t.Fatalf("expected 1 orphan at neighbor dist=12, got %+v err=%v", r, err)
	}
	opaque.SetNRGBA(3, 2, color.NRGBA{R: 53, G: 40, B: 40, A: 255}) // dist == 13 > 12 -> non-uniform -> 0 orphans
	if r, err := AuditPixelCraft(opaque, AuditOptions{}); err != nil || r.OrphanPixels != 0 {
		t.Fatalf("expected 0 orphans at neighbor dist=13, got %+v err=%v", r, err)
	}

	// 3. Transparent sprite diagonal & cardinal 8-neighbor coverage + exact 1.0% chroma-leak boundary.
	spr := image.NewNRGBA(image.Rect(0, 0, 10, 10))
	for i := range 100 {
		spr.SetNRGBA(i%10, i/10, color.NRGBA{R: 80, G: 80, B: 80, A: 255})
	}
	spr.SetNRGBA(0, 0, greenKey) // exactly 1/100 = 1.0% -> NO chroma warning (> 1.0 required)
	repPct1, err := AuditPixelCraft(spr, AuditOptions{KeyColor: &greenKey, KeyLeakTolerance: 1.0})
	if err != nil || math.Abs(repPct1.ChromaLeakPct-1.0) > 1e-4 || len(repPct1.Warnings) != 0 {
		t.Fatalf("expected 1.0%% leak with 0 warnings, got %+v err=%v", repPct1, err)
	}
	// SourceImage mixel calculation branch (StepX > 1, StepY == 1) and error propagation.
	noisySrc := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	for y := range 4 {
		for x := range 4 {
			v := uint8(0)
			if (x+y)%2 == 1 {
				v = 255
			}
			noisySrc.SetNRGBA(x, y, color.NRGBA{R: v, G: v, B: v, A: 255})
		}
	}
	repSrc, err := AuditPixelCraft(spr, AuditOptions{SourceImage: noisySrc, StepX: 2.0, StepY: 1.0})
	if err != nil || repSrc.MixelScore <= 0 {
		t.Fatalf("expected SourceImage MixelScore > 0, got %+v err=%v", repSrc, err)
	}
	// Invalid empty SourceImage propagates MeasureMixelScore error.
	if _, err := AuditPixelCraft(spr, AuditOptions{SourceImage: image.NewNRGBA(image.Rect(0, 0, 0, 0)), StepX: 2.0, StepY: 2.0}); err == nil {
		t.Fatal("expected empty SourceImage to fail AuditPixelCraft")
	}
}
