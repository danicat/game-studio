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

package sprite

import (
	"image"
	"image/color"
	"testing"
)

// drawSynthFigure draws a deterministic character with hat, round head, narrow neck,
// torso, and two grounded legs inside a cellW x cellH cell.
type synthFigureParams struct {
	dx, dy         int // whole-figure integer shift
	hatDx          int // independent hat-tip horizontal offset
	headExtraHalfW int // widens/narrows head
	headBoil       bool
	torsoDx        int // independent torso horizontal shift (for neck shear / wobble)
	footLiftY      int // lifts feet upward (positive moves feet up off ground)
	footStrideX    int // horizontal foot swing offset
}

func drawRectFill(img *image.RGBA, x0, y0, x1, y1 int, c color.RGBA) {
	b := img.Bounds()
	for y := y0; y <= y1; y++ {
		if y < b.Min.Y || y >= b.Max.Y {
			continue
		}
		for x := x0; x <= x1; x++ {
			if x < b.Min.X || x >= b.Max.X {
				continue
			}
			img.SetRGBA(x, y, c)
		}
	}
}

func drawSynthFigureCell(cellW, cellH int, p synthFigureParams) *image.RGBA {
	cell := image.NewRGBA(image.Rect(0, 0, cellW, cellH))
	cx := cellW/2 + p.dx
	topY := 6 + p.dy
	groundY := cellH - 3 + p.dy - p.footLiftY

	colHat := color.RGBA{R: 180, G: 70, B: 90, A: 255}
	colHead := color.RGBA{R: 220, G: 200, B: 180, A: 255}
	colBoil := color.RGBA{R: 40, G: 210, B: 190, A: 255}
	colNeck := color.RGBA{R: 160, G: 140, B: 130, A: 255}
	colTorso := color.RGBA{R: 90, G: 130, B: 200, A: 255}
	colLeg := color.RGBA{R: 70, G: 80, B: 100, A: 255}

	// Hat tip (top rows)
	drawRectFill(cell, cx-3+p.hatDx, topY, cx+3+p.hatDx, topY+3, colHat)

	// Head (wide: width = 13 + 2*headExtraHalfW)
	hw := 6 + p.headExtraHalfW
	headCol := colHead
	if p.headBoil {
		headCol = colBoil
	}
	drawRectFill(cell, cx-hw, topY+4, cx+hw, topY+15, headCol)

	// Narrow neck pinch (width = 5, clearly narrower than head=13 and torso=13)
	neckY := topY + 16
	drawRectFill(cell, cx-2+p.torsoDx/2, neckY, cx+2+p.torsoDx/2, neckY+1, colNeck)

	// Upper torso (width = 13)
	torsoX := cx + p.torsoDx
	drawRectFill(cell, torsoX-6, neckY+2, torsoX+6, neckY+13, colTorso)

	// Legs & feet reaching down to groundY
	legTop := neckY + 14
	if legTop <= groundY {
		drawRectFill(cell, torsoX-5-p.footStrideX, legTop, torsoX-2-p.footStrideX, groundY, colLeg)
		drawRectFill(cell, torsoX+2+p.footStrideX, legTop, torsoX+5+p.footStrideX, groundY, colLeg)
	}
	return cell
}

func makeStripFromCells(cells []*image.RGBA) *image.RGBA {
	if len(cells) == 0 {
		return nil
	}
	cw, ch := cells[0].Bounds().Dx(), cells[0].Bounds().Dy()
	strip := image.NewRGBA(image.Rect(0, 0, len(cells)*cw, ch))
	for i, c := range cells {
		for y := 0; y < ch; y++ {
			for x := 0; x < cw; x++ {
				if px := c.RGBAAt(x, y); px.A > 0 {
					strip.SetRGBA(i*cw+x, y, px)
				}
			}
		}
	}
	return strip
}

func TestMeasureGaitQC_CleanStrip(t *testing.T) {
	cells := []*image.RGBA{
		drawSynthFigureCell(48, 48, synthFigureParams{dy: 0, footStrideX: 2}),
		drawSynthFigureCell(48, 48, synthFigureParams{dy: -1, footLiftY: -1, footStrideX: 0}), // bob up 1px, stance foot stays planted at groundY
		drawSynthFigureCell(48, 48, synthFigureParams{dy: 0, footStrideX: 2}),
		drawSynthFigureCell(48, 48, synthFigureParams{dy: -1, footLiftY: -1, footStrideX: 0}),
	}
	strip := makeStripFromCells(cells)

	qc, err := MeasureGaitQC(strip, 48, 48, 0.42)
	if err != nil {
		t.Fatalf("MeasureGaitQC error: %v", err)
	}
	if !qc.Passed {
		t.Errorf("expected clean strip to pass GaitQC, issues=%v report=%+v", qc.Issues, qc)
	}
	if qc.FloatingFootAlert {
		t.Errorf("expected FloatingFootAlert=false on grounded strip")
	}
	if qc.HeadPixelBoilPct > 1.0 {
		t.Errorf("expected near-zero HeadPixelBoilPct, got %.2f", qc.HeadPixelBoilPct)
	}
	if qc.TorsoCxWobblePx != 0 || qc.NeckShearSpanPx != 0 {
		t.Errorf("expected 0 wobble/shear, got torso=%.2f shear=%.2f", qc.TorsoCxWobblePx, qc.NeckShearSpanPx)
	}
	if qc.BobSpanPx != 1 {
		t.Errorf("expected BobSpanPx=1, got %d", qc.BobSpanPx)
	}
	if qc.MinFootSpanPx < 8 {
		t.Errorf("expected MinFootSpanPx >= 8, got %d", qc.MinFootSpanPx)
	}
	if qc.ClipFrames != 0 || qc.EmptyFrames != 0 {
		t.Errorf("expected 0 clip/empty frames, got clip=%d empty=%d", qc.ClipFrames, qc.EmptyFrames)
	}
}

func TestMeasureGaitQC_DefectDetection(t *testing.T) {
	t.Run("torso_wobble_and_neck_shear", func(t *testing.T) {
		// Head stays fixed while torso slides +5px horizontally (frozen chicken-head detachment).
		cells := []*image.RGBA{
			drawSynthFigureCell(48, 48, synthFigureParams{torsoDx: 0}),
			drawSynthFigureCell(48, 48, synthFigureParams{torsoDx: 5}),
			drawSynthFigureCell(48, 48, synthFigureParams{torsoDx: 0}),
			drawSynthFigureCell(48, 48, synthFigureParams{torsoDx: -2}),
		}
		qc, err := MeasureGaitQC(makeStripFromCells(cells), 48, 48, 0.42)
		if err != nil {
			t.Fatalf("MeasureGaitQC error: %v", err)
		}
		if qc.Passed {
			t.Fatalf("expected wobble/shear defect to fail GaitQC")
		}
		if qc.TorsoCxWobblePx < 5.0 {
			t.Errorf("expected TorsoCxWobblePx >= 5.0, got %.2f", qc.TorsoCxWobblePx)
		}
		if qc.NeckShearSpanPx < 5.0 {
			t.Errorf("expected NeckShearSpanPx >= 5.0, got %.2f", qc.NeckShearSpanPx)
		}
	})

	t.Run("head_pixel_boil_hat_wobble_head_width_jitter", func(t *testing.T) {
		cells := []*image.RGBA{
			drawSynthFigureCell(48, 48, synthFigureParams{hatDx: 0, headExtraHalfW: 0, headBoil: false}),
			drawSynthFigureCell(48, 48, synthFigureParams{hatDx: 6, headExtraHalfW: 3, headBoil: true}),
			drawSynthFigureCell(48, 48, synthFigureParams{hatDx: -4, headExtraHalfW: -2, headBoil: true}),
			drawSynthFigureCell(48, 48, synthFigureParams{hatDx: 5, headExtraHalfW: 2, headBoil: true}),
		}
		qc, err := MeasureGaitQC(makeStripFromCells(cells), 48, 48, 0.42)
		if err != nil {
			t.Fatalf("MeasureGaitQC error: %v", err)
		}
		if qc.Passed {
			t.Fatalf("expected boil/hat/width defects to fail GaitQC")
		}
		if qc.HeadPixelBoilPct < 40.0 {
			t.Errorf("expected high HeadPixelBoilPct >= 40%%, got %.2f%%", qc.HeadPixelBoilPct)
		}
		if qc.HatTipWobblePx < 8.0 {
			t.Errorf("expected HatTipWobblePx >= 8.0, got %.2f", qc.HatTipWobblePx)
		}
		if qc.HeadWidthJitterPx < 6.0 {
			t.Errorf("expected HeadWidthJitterPx >= 6.0, got %.2f", qc.HeadWidthJitterPx)
		}
	})

	t.Run("floating_foot_heel_strike_and_levitation", func(t *testing.T) {
		// Lift heel-strike frame 0 by 5px while frame 1 stays planted at groundY.
		cells := []*image.RGBA{
			drawSynthFigureCell(48, 48, synthFigureParams{footLiftY: 5}),
			drawSynthFigureCell(48, 48, synthFigureParams{footLiftY: 0}),
			drawSynthFigureCell(48, 48, synthFigureParams{footLiftY: 5}),
			drawSynthFigureCell(48, 48, synthFigureParams{footLiftY: 0}),
		}
		qc, err := MeasureGaitQC(makeStripFromCells(cells), 48, 48, 0.42)
		if err != nil {
			t.Fatalf("MeasureGaitQC error: %v", err)
		}
		if !qc.FloatingFootAlert || qc.Passed {
			t.Errorf("expected FloatingFootAlert=true and Passed=false, got %+v", qc)
		}

		// Entire strip levitating high off cell bottom also triggers FloatingFootAlert.
		levitating := []*image.RGBA{
			drawSynthFigureCell(48, 48, synthFigureParams{footLiftY: 16}),
			drawSynthFigureCell(48, 48, synthFigureParams{footLiftY: 16}),
		}
		qcLev, err := MeasureGaitQC(makeStripFromCells(levitating), 48, 48, 0.42)
		if err != nil {
			t.Fatalf("MeasureGaitQC levitating error: %v", err)
		}
		if !qcLev.FloatingFootAlert {
			t.Errorf("expected FloatingFootAlert=true for levitating strip")
		}
	})

	t.Run("clip_and_empty_frames", func(t *testing.T) {
		clipped := drawSynthFigureCell(48, 48, synthFigureParams{})
		clipped.SetRGBA(0, 10, color.RGBA{255, 0, 0, 255}) // touches left border
		empty := image.NewRGBA(image.Rect(0, 0, 48, 48))

		qc, err := MeasureGaitQC(makeStripFromCells([]*image.RGBA{clipped, empty}), 48, 48, 0.42)
		if err != nil {
			t.Fatalf("MeasureGaitQC error: %v", err)
		}
		if qc.ClipFrames != 1 || qc.EmptyFrames != 1 || qc.Passed {
			t.Errorf("expected ClipFrames=1 EmptyFrames=1 Passed=false, got %+v", qc)
		}
	})
}

func TestStabilizeStrip_CoreBandAlignmentAndLockHead(t *testing.T) {
	// Shift frames 1..3 by known (dx, dy) while simultaneously swinging hat tips and feet
	// to prove alignment locks onto the 35%..72% core face+upper-torso band.
	cells := []*image.RGBA{
		drawSynthFigureCell(48, 48, synthFigureParams{dx: 0, dy: 0, hatDx: 0, footStrideX: 0}),
		drawSynthFigureCell(48, 48, synthFigureParams{dx: 3, dy: -2, hatDx: -7, footStrideX: 4}),
		drawSynthFigureCell(48, 48, synthFigureParams{dx: -4, dy: 1, hatDx: 8, footStrideX: -3}),
		drawSynthFigureCell(48, 48, synthFigureParams{dx: 2, dy: -1, hatDx: -6, footStrideX: 3}),
	}
	strip := makeStripFromCells(cells)

	stabilized, res, err := StabilizeStrip(strip, 48, 48, StabilizeOptions{
		LockHead: false,
	})
	if err != nil {
		t.Fatalf("StabilizeStrip error: %v", err)
	}
	if stabilized == nil {
		t.Fatalf("stabilized image is nil")
	}
	wantShifts := []image.Point{{0, 0}, {-3, 2}, {4, -1}, {-2, 1}}
	for i, want := range wantShifts {
		if res.Shifts[i] != want {
			t.Errorf("frame %d shift = %v, want %v", i, res.Shifts[i], want)
		}
	}
	if res.AfterQC.TorsoCxWobblePx >= res.BeforeQC.TorsoCxWobblePx {
		t.Errorf("expected TorsoCxWobblePx to improve: before=%.2f after=%.2f", res.BeforeQC.TorsoCxWobblePx, res.AfterQC.TorsoCxWobblePx)
	}
	if res.AfterQC.TorsoCxWobblePx > 0.5 {
		t.Errorf("expected stabilized TorsoCxWobblePx <= 0.5, got %.2f", res.AfterQC.TorsoCxWobblePx)
	}

	// Test opt-in LockHead with automatic chin/neck width-pinch detection.
	boilCells := []*image.RGBA{
		drawSynthFigureCell(48, 48, synthFigureParams{dx: 0, headBoil: false}),
		drawSynthFigureCell(48, 48, synthFigureParams{dx: 2, headBoil: true}),
		drawSynthFigureCell(48, 48, synthFigureParams{dx: -2, headBoil: true}),
		drawSynthFigureCell(48, 48, synthFigureParams{dx: 1, headBoil: true}),
	}
	_, lockRes, err := StabilizeStrip(makeStripFromCells(boilCells), 48, 48, StabilizeOptions{
		LockHead: true,
	})
	if err != nil {
		t.Fatalf("StabilizeStrip(LockHead=true) error: %v", err)
	}
	// In drawSynthFigureCell, neck pinch is at topY+16..topY+17 = rows 22..23.
	if lockRes.NeckPinchY < 21 || lockRes.NeckPinchY > 24 {
		t.Errorf("expected NeckPinchY near rows 22..23, got %d", lockRes.NeckPinchY)
	}
	if lockRes.AfterQC.HeadPixelBoilPct != 0 {
		t.Errorf("expected LockHead to eliminate head boil (0%%), got %.2f%%", lockRes.AfterQC.HeadPixelBoilPct)
	}
}

func TestAssembleMirroredSheet_AllPerspectivesAndMirrorSymmetry(t *testing.T) {
	// Helper to build an asymmetric 4-frame directional strip with a distinct colored marker on the right side
	// so we can verify exact horizontal mirroring per cell.
	makeDirStrip := func(marker color.RGBA) *image.RGBA {
		cells := make([]*image.RGBA, 4)
		for f := 0; f < 4; f++ {
			c := drawSynthFigureCell(48, 48, synthFigureParams{footStrideX: f % 2})
			// Asymmetric right-side marker at x=36, y=14+f
			c.SetRGBA(36, 14+f, marker)
			cells[f] = c
		}
		return makeStripFromCells(cells)
	}

	cases := []struct {
		perspective string
		canonical   []string
		wantRows    int
		wantOrder   []string
		mirrorPairs [][2]string // {mirroredDir, srcDir}
	}{
		{
			perspective: "side2",
			canonical:   []string{"R"},
			wantRows:    2,
			wantOrder:   []string{"R", "L"},
			mirrorPairs: [][2]string{{"L", "R"}},
		},
		{
			perspective: "topdown4",
			canonical:   []string{"S", "E", "N"},
			wantRows:    4,
			wantOrder:   []string{"S", "E", "N", "W"},
			mirrorPairs: [][2]string{{"W", "E"}},
		},
		{
			perspective: "iso8",
			canonical:   []string{"S", "SE", "E", "NE", "N"},
			wantRows:    8,
			wantOrder:   []string{"S", "SE", "E", "NE", "N", "NW", "W", "SW"},
			mirrorPairs: [][2]string{{"NW", "NE"}, {"W", "E"}, {"SW", "SE"}},
		},
		{
			perspective: "action2",
			canonical:   []string{"R"},
			wantRows:    2,
			wantOrder:   []string{"R", "L"},
			mirrorPairs: [][2]string{{"L", "R"}},
		},
		{
			perspective: "action4",
			canonical:   []string{"S", "E", "N"},
			wantRows:    4,
			wantOrder:   []string{"S", "E", "N", "W"},
			mirrorPairs: [][2]string{{"W", "E"}},
		},
	}

	for _, tc := range cases {
		t.Run(tc.perspective, func(t *testing.T) {
			strips := make(map[string]image.Image, len(tc.canonical))
			for idx, d := range tc.canonical {
				strips[d] = makeDirStrip(color.RGBA{R: uint8(50 + idx*35), G: 220, B: 40, A: 255})
			}

			assembled, err := AssembleMirroredSheet(tc.perspective, 48, 48, strips)
			if err != nil {
				t.Fatalf("AssembleMirroredSheet(%s) error: %v", tc.perspective, err)
			}
			if assembled.Rows != tc.wantRows || assembled.Cols != 4 {
				t.Fatalf("got %dx%d grid, want 4x%d", assembled.Cols, assembled.Rows, tc.wantRows)
			}
			b := assembled.Sheet.Bounds()
			if b.Dx() != 4*48 || b.Dy() != tc.wantRows*48 {
				t.Fatalf("sheet size = %dx%d, want %dx%d", b.Dx(), b.Dy(), 4*48, tc.wantRows*48)
			}
			if len(assembled.FrameTags) != tc.wantRows {
				t.Fatalf("got %d frameTags, want %d", len(assembled.FrameTags), tc.wantRows)
			}
			if len(assembled.Manifest.Frames) != tc.wantRows*4 {
				t.Fatalf("got %d manifest frames, want %d", len(assembled.Manifest.Frames), tc.wantRows*4)
			}

			rowIndex := make(map[string]int, len(assembled.RowOrder))
			for r, dir := range assembled.RowOrder {
				rowIndex[dir] = r
				if dir != tc.wantOrder[r] {
					t.Errorf("row %d = %q, want %q", r, dir, tc.wantOrder[r])
				}
				tag := assembled.FrameTags[r]
				if tag.Name != dir || tag.FromFrame != r*4 || tag.ToFrame != r*4+3 {
					t.Errorf("tag %d = %+v, want %s [%d..%d]", r, tag, dir, r*4, r*4+3)
				}
				qc, ok := assembled.DirectionQC[dir]
				if !ok || qc.FrameCount != 4 {
					t.Errorf("missing or invalid DirectionQC for %q: %+v", dir, qc)
				}
			}

			// Verify exact pixel-level horizontal mirroring on every mirrored row.
			for _, pair := range tc.mirrorPairs {
				mRow := rowIndex[pair[0]]
				sRow := rowIndex[pair[1]]
				for f := 0; f < 4; f++ {
					for y := 0; y < 48; y++ {
						for x := 0; x < 48; x++ {
							srcPx := assembled.Sheet.RGBAAt(f*48+x, sRow*48+y)
							mirPx := assembled.Sheet.RGBAAt(f*48+(47-x), mRow*48+y)
							if srcPx != mirPx {
								t.Fatalf("%s mirror mismatch %s vs %s at frame %d (%d,%d): src=%+v mir=%+v",
									tc.perspective, pair[0], pair[1], f, x, y, srcPx, mirPx)
							}
						}
					}
				}
			}
		})
	}

	// Fail-fast error checks.
	if _, err := AssembleMirroredSheet("unknown8", 48, 48, map[string]image.Image{"R": makeDirStrip(color.RGBA{255, 0, 0, 255})}); err == nil {
		t.Errorf("expected error for unknown perspective")
	}
	if _, err := AssembleMirroredSheet("topdown4", 48, 48, map[string]image.Image{"S": makeDirStrip(color.RGBA{255, 0, 0, 255})}); err == nil {
		t.Errorf("expected error for missing canonical directions E and N")
	}
}
