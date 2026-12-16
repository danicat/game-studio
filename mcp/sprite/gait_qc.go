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
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"sort"
	"strings"
)

const gaitForegroundAlpha uint8 = 16

// GaitQCReport summarizes honest frame-to-frame motion stability, grounding, and silhouette integrity
// measured across a sprite animation strip.
type GaitQCReport struct {
	Passed            bool     `json:"passed"`
	FrameCount        int      `json:"frameCount"`
	HeadPixelBoilPct  float64  `json:"headPixelBoilPct"`
	HatTipWobblePx    float64  `json:"hatTipWobblePx"`
	HeadWidthJitterPx float64  `json:"headWidthJitterPx"`
	TorsoCxWobblePx   float64  `json:"torsoCxWobblePx"`
	NeckShearSpanPx   float64  `json:"neckShearSpanPx"`
	FloatingFootAlert bool     `json:"floatingFootAlert"`
	MinFootSpanPx     int      `json:"minFootSpanPx"`
	BobSpanPx         int      `json:"bobSpanPx"`
	ClipFrames        int      `json:"clipFrames"`
	EmptyFrames       int      `json:"emptyFrames"`
	Issues            []string `json:"issues"`
}

// StabilizeOptions configures 2D integer core-band template alignment and optional head locking.
type StabilizeOptions struct {
	MaxShiftX     int     `json:"maxShiftX,omitempty"`
	MaxShiftY     int     `json:"maxShiftY,omitempty"`
	CoreBandStart float64 `json:"coreBandStart,omitempty"` // default 0.35 (35% from sprite top)
	CoreBandEnd   float64 `json:"coreBandEnd,omitempty"`   // default 0.72 (72% from sprite top)
	PreserveBob   bool    `json:"preserveBob,omitempty"`   // when true, aligns X only and preserves vertical bob
	LockHead      bool    `json:"lockHead,omitempty"`      // default false; opt-in head freeze above auto-detected neck pinch
	HeadRatio     float64 `json:"headRatio,omitempty"`     // optional head height ratio hint (default 0.42)
}

// StabilizeResult reports integer pixel shifts, detected neck pinch row, and before/after GaitQC metrics.
type StabilizeResult struct {
	Shifts     []image.Point `json:"shifts"`
	NeckPinchY int           `json:"neckPinchY,omitempty"`
	BeforeQC   GaitQCReport  `json:"beforeQc"`
	AfterQC    GaitQCReport  `json:"afterQc"`
}

// AssembledSheet holds a multi-direction packed RGBA sprite sheet with auto-mirrored directions,
// standard Aseprite frameTags + JSON manifest metadata, and per-direction GaitQC reports.
type AssembledSheet struct {
	Perspective   string                  `json:"perspective"`
	FrameWidth    int                     `json:"frameWidth"`
	FrameHeight   int                     `json:"frameHeight"`
	Cols          int                     `json:"cols"`
	Rows          int                     `json:"rows"`
	CanonicalDirs []string                `json:"canonicalDirs"`
	MirroredDirs  []string                `json:"mirroredDirs"`
	RowOrder      []string                `json:"rowOrder"`
	FrameTags     []CompiledTag           `json:"frameTags"`
	Manifest      AsepriteSheetJSON       `json:"manifest"`
	DirectionQC   map[string]GaitQCReport `json:"directionQc"`
	Sheet         *image.RGBA             `json:"-"`
}

type mirrorPerspectiveSpec struct {
	canonical []string
	rowOrder  []string
	mirrorOf  map[string]string
}

var mirrorPerspectives = map[string]mirrorPerspectiveSpec{
	"side2": {
		canonical: []string{"R"},
		rowOrder:  []string{"R", "L"},
		mirrorOf:  map[string]string{"L": "R"},
	},
	"topdown4": {
		canonical: []string{"S", "E", "N"},
		rowOrder:  []string{"S", "E", "N", "W"},
		mirrorOf:  map[string]string{"W": "E"},
	},
	"iso8": {
		canonical: []string{"S", "SE", "E", "NE", "N"},
		rowOrder:  []string{"S", "SE", "E", "NE", "N", "NW", "W", "SW"},
		mirrorOf: map[string]string{
			"NW": "NE",
			"W":  "E",
			"SW": "SE",
		},
	},
	"action2": {
		canonical: []string{"R"},
		rowOrder:  []string{"R", "L"},
		mirrorOf:  map[string]string{"L": "R"},
	},
	"action4": {
		canonical: []string{"S", "E", "N"},
		rowOrder:  []string{"S", "E", "N", "W"},
		mirrorOf:  map[string]string{"W": "E"},
	},
}

// gaitImageToRGBA normalizes any image.Image to a 0-based *image.RGBA.
func gaitImageToRGBA(src image.Image) *image.RGBA {
	b := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
	return dst
}

// sliceStripCells slices an RGBA sheet row-major into cellW x cellH frames.
func sliceStripCells(src image.Image, cellW, cellH int) ([]*image.RGBA, int, int, error) {
	if src == nil {
		return nil, 0, 0, fmt.Errorf("image is nil")
	}
	if cellW <= 0 || cellH <= 0 {
		return nil, 0, 0, fmt.Errorf("invalid cell dimensions %dx%d: must be positive", cellW, cellH)
	}
	rgba := gaitImageToRGBA(src)
	w, h := rgba.Bounds().Dx(), rgba.Bounds().Dy()
	if w < cellW || h < cellH || w%cellW != 0 || h%cellH != 0 {
		return nil, 0, 0, fmt.Errorf("image dimensions %dx%d are not an exact multiple of cell size %dx%d", w, h, cellW, cellH)
	}
	cols := w / cellW
	rows := h / cellH
	cells := make([]*image.RGBA, 0, cols*rows)
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			cell := image.NewRGBA(image.Rect(0, 0, cellW, cellH))
			draw.Draw(cell, cell.Bounds(), rgba, image.Pt(c*cellW, r*cellH), draw.Src)
			cells = append(cells, cell)
		}
	}
	return cells, cols, rows, nil
}

type cellMetrics struct {
	empty     bool
	clipped   bool
	minX      int
	maxX      int
	minY      int
	maxY      int
	hatCx     float64
	hasHat    bool
	headCx    float64
	hasHead   bool
	headWidth float64
	torsoCx   float64
	hasTorso  bool
	footSpan  int
	hasFoot   bool
}

func analyzeCell(cell *image.RGBA, headRatio float64) cellMetrics {
	w, h := cell.Bounds().Dx(), cell.Bounds().Dy()
	m := cellMetrics{
		minX: w,
		maxX: -1,
		minY: h,
		maxY: -1,
	}

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if cell.RGBAAt(x, y).A >= gaitForegroundAlpha {
				if x < m.minX {
					m.minX = x
				}
				if x > m.maxX {
					m.maxX = x
				}
				if y < m.minY {
					m.minY = y
				}
				if y > m.maxY {
					m.maxY = y
				}
			}
		}
	}
	if m.maxX < m.minX {
		m.empty = true
		return m
	}

	m.clipped = m.minX == 0 || m.maxX == w-1 || m.minY == 0 || m.maxY == h-1
	spriteH := m.maxY - m.minY + 1

	bandCx := func(y0, y1 int) (float64, bool) {
		if y0 < 0 {
			y0 = 0
		}
		if y1 >= h {
			y1 = h - 1
		}
		var sumX float64
		var count int
		for y := y0; y <= y1; y++ {
			for x := 0; x < w; x++ {
				if cell.RGBAAt(x, y).A >= gaitForegroundAlpha {
					sumX += float64(x)
					count++
				}
			}
		}
		if count == 0 {
			return 0, false
		}
		return sumX / float64(count), true
	}

	// Hat tip band: top 8% of sprite height (pure crown/hat tip, excluding forehead mass).
	hatEnd := m.minY + max(0, int(math.Round(0.08*float64(spriteH)))-1)
	m.hatCx, m.hasHat = bandCx(m.minY, hatEnd)

	// Head band: top [0 .. headRatio] of sprite height.
	headH := max(1, int(math.Round(headRatio*float64(spriteH))))
	headEnd := min(m.maxY, m.minY+headH-1)
	m.headCx, m.hasHead = bandCx(m.minY, headEnd)

	// Robust head width: 75th-percentile row span inside middle-to-lower head rows (excludes stray hat tip pixels).
	headSpanStart := m.minY + int(math.Round(0.20*float64(headH)))
	if headSpanStart > headEnd {
		headSpanStart = m.minY
	}
	var headWidths []int
	for y := headSpanStart; y <= headEnd; y++ {
		rMin, rMax := w, -1
		for x := 0; x < w; x++ {
			if cell.RGBAAt(x, y).A >= gaitForegroundAlpha {
				if x < rMin {
					rMin = x
				}
				if x > rMax {
					rMax = x
				}
			}
		}
		if rMax >= rMin {
			headWidths = append(headWidths, rMax-rMin+1)
		}
	}
	if len(headWidths) > 0 {
		sort.Ints(headWidths)
		idx := (len(headWidths) * 3) / 4
		if idx >= len(headWidths) {
			idx = len(headWidths) - 1
		}
		m.headWidth = float64(headWidths[idx])
	}

	// Torso band: [headRatio .. 0.75] of sprite height.
	torsoStart := min(m.maxY, headEnd+1)
	torsoEnd := min(m.maxY, m.minY+max(headH, int(math.Round(0.75*float64(spriteH)))))
	m.torsoCx, m.hasTorso = bandCx(torsoStart, torsoEnd)

	// Foot band: bottom 20% of sprite height.
	footStart := max(m.minY, m.minY+int(math.Round(0.80*float64(spriteH))))
	fMinX, fMaxX := w, -1
	for y := footStart; y <= m.maxY; y++ {
		for x := 0; x < w; x++ {
			if cell.RGBAAt(x, y).A >= gaitForegroundAlpha {
				if x < fMinX {
					fMinX = x
				}
				if x > fMaxX {
					fMaxX = x
				}
			}
		}
	}
	if fMaxX >= fMinX {
		m.footSpan = fMaxX - fMinX + 1
		m.hasFoot = true
	}

	return m
}

func headBoilAgainstRef(ref, cur *image.RGBA, refMinY, refHeadEnd, curMinY int) float64 {
	w, h := ref.Bounds().Dx(), ref.Bounds().Dy()
	// Search bob compensation dy centered around (curMinY - refMinY) within +/-4px.
	expectedDy := curMinY - refMinY
	bestPct := 100.0
	for delta := -4; delta <= 4; delta++ {
		dy := expectedDy + delta
		unionPx := 0
		diffPx := 0
		for y := refMinY; y <= refHeadEnd; y++ {
			cy := y + dy
			for x := 0; x < w; x++ {
				rc := ref.RGBAAt(x, y)
				rFg := rc.A >= gaitForegroundAlpha
				var cc color.RGBA
				var cFg bool
				if cy >= 0 && cy < h {
					cc = cur.RGBAAt(x, cy)
					cFg = cc.A >= gaitForegroundAlpha
				}
				if !rFg && !cFg {
					continue
				}
				unionPx++
				if rFg != cFg {
					diffPx++
					continue
				}
				dist := absInt(int(rc.R)-int(cc.R)) + absInt(int(rc.G)-int(cc.G)) + absInt(int(rc.B)-int(cc.B))
				if dist > 24 {
					diffPx++
				}
			}
		}
		if unionPx == 0 {
			continue
		}
		pct := 100.0 * float64(diffPx) / float64(unionPx)
		if pct < bestPct {
			bestPct = pct
		}
	}
	if bestPct == 100.0 {
		return 0
	}
	return bestPct
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func round2(v float64) float64 {
	return math.Round(v*100.0) / 100.0
}

// MeasureGaitQC computes honest frame-to-frame animation stability, head boil, wobble,
// neck shear, and heel-strike ground planting metrics for a sprite strip or sheet.
func MeasureGaitQC(img image.Image, cellW, cellH int, headRatio float64) (GaitQCReport, error) {
	if headRatio == 0 {
		headRatio = 0.42
	}
	if headRatio < 0 || headRatio >= 1.0 {
		return GaitQCReport{}, fmt.Errorf("invalid headRatio %.3f: expected (0, 1)", headRatio)
	}
	cells, _, _, err := sliceStripCells(img, cellW, cellH)
	if err != nil {
		return GaitQCReport{}, err
	}
	if len(cells) == 0 {
		return GaitQCReport{}, fmt.Errorf("strip contains zero cells")
	}

	report := GaitQCReport{
		FrameCount: len(cells),
		Issues:     []string{},
	}

	metrics := make([]cellMetrics, len(cells))
	firstNonEmpty := -1
	minTopY, maxTopY := cellH, -1
	groundY := -1
	minFootSpan := math.MaxInt

	var hatCxs, headWidths, torsoCxs, neckShears []float64
	var nonEmptyIndices []int
	var sumSpriteH float64

	for i, cell := range cells {
		m := analyzeCell(cell, headRatio)
		metrics[i] = m
		if m.empty {
			report.EmptyFrames++
			continue
		}
		if firstNonEmpty == -1 {
			firstNonEmpty = i
		}
		nonEmptyIndices = append(nonEmptyIndices, i)
		sumSpriteH += float64(m.maxY - m.minY + 1)

		if m.clipped {
			report.ClipFrames++
		}
		if m.minY < minTopY {
			minTopY = m.minY
		}
		if m.minY > maxTopY {
			maxTopY = m.minY
		}
		if m.maxY > groundY {
			groundY = m.maxY
		}
		if m.hasHat {
			hatCxs = append(hatCxs, m.hatCx)
		}
		if m.headWidth > 0 {
			headWidths = append(headWidths, m.headWidth)
		}
		if m.hasTorso {
			torsoCxs = append(torsoCxs, m.torsoCx)
		}
		if m.hasHead && m.hasTorso {
			neckShears = append(neckShears, m.headCx-m.torsoCx)
		}
		if m.hasFoot && m.footSpan < minFootSpan {
			minFootSpan = m.footSpan
		}
	}

	if len(nonEmptyIndices) == 0 {
		report.Passed = false
		report.Issues = append(report.Issues, fmt.Sprintf("all %d frames are empty", len(cells)))
		return report, nil
	}

	spanOf := func(vals []float64) float64 {
		if len(vals) < 2 {
			return 0
		}
		lo, hi := vals[0], vals[0]
		for _, v := range vals[1:] {
			if v < lo {
				lo = v
			}
			if v > hi {
				hi = v
			}
		}
		return hi - lo
	}

	report.HatTipWobblePx = round2(spanOf(hatCxs))
	report.HeadWidthJitterPx = round2(spanOf(headWidths))
	report.TorsoCxWobblePx = round2(spanOf(torsoCxs))
	report.NeckShearSpanPx = round2(spanOf(neckShears))
	report.BobSpanPx = maxTopY - minTopY
	if minFootSpan != math.MaxInt {
		report.MinFootSpanPx = minFootSpan
	}

	// HeadPixelBoilPct: bob-compensated head diff vs Frame 1 (first non-empty frame).
	refM := metrics[firstNonEmpty]
	refSpriteH := refM.maxY - refM.minY + 1
	refHeadEnd := min(refM.maxY, refM.minY+max(1, int(math.Round(headRatio*float64(refSpriteH))))-1)
	if len(nonEmptyIndices) > 1 {
		var boilSum float64
		var boilCount int
		for _, idx := range nonEmptyIndices {
			if idx == firstNonEmpty {
				continue
			}
			boilSum += headBoilAgainstRef(cells[firstNonEmpty], cells[idx], refM.minY, refHeadEnd, metrics[idx].minY)
			boilCount++
		}
		if boilCount > 0 {
			report.HeadPixelBoilPct = round2(boilSum / float64(boilCount))
		}
	}

	// FloatingFootAlert: heel-strike ground planting check.
	// 1) Whole strip must not float high above cell bottom (> max(6, cellH/5)).
	// 2) Heel-strike contact frames (0 and N/2 when N>=4) must plant within 1px of groundY.
	// 3) No frame may levitate above groundY by more than max(2px, 9% of mean sprite height).
	meanSpriteH := sumSpriteH / float64(len(nonEmptyIndices))
	maxBottomGap := max(6, cellH/5)
	if cellH-1-groundY > maxBottomGap {
		report.FloatingFootAlert = true
	}
	contactIndices := []int{0}
	if len(cells) >= 4 {
		contactIndices = append(contactIndices, len(cells)/2)
	}
	for _, ci := range contactIndices {
		if ci < len(metrics) && !metrics[ci].empty {
			if groundY-metrics[ci].maxY >= 2 {
				report.FloatingFootAlert = true
			}
		}
	}
	maxFrameLift := max(2, int(math.Round(0.09*meanSpriteH)))
	for _, idx := range nonEmptyIndices {
		if groundY-metrics[idx].maxY > maxFrameLift {
			report.FloatingFootAlert = true
			break
		}
	}

	// Populate clear, actionable issues.
	if report.EmptyFrames > 0 {
		report.Issues = append(report.Issues, fmt.Sprintf("%d empty frame(s) detected", report.EmptyFrames))
	}
	if report.ClipFrames > 0 {
		report.Issues = append(report.Issues, fmt.Sprintf("%d frame(s) clip against the cell boundary", report.ClipFrames))
	}
	if report.FloatingFootAlert {
		report.Issues = append(report.Issues, "floating foot alert: heel-strike contact frames do not plant cleanly on the ground plane")
	}
	if report.HeadPixelBoilPct > 18.0 {
		report.Issues = append(report.Issues, fmt.Sprintf("high head pixel boil (%.1f%% > 18%%)", report.HeadPixelBoilPct))
	}
	if report.TorsoCxWobblePx > 2.5 {
		report.Issues = append(report.Issues, fmt.Sprintf("excessive torso horizontal wobble (%.2fpx > 2.5px)", report.TorsoCxWobblePx))
	}
	if report.NeckShearSpanPx > 2.5 {
		report.Issues = append(report.Issues, fmt.Sprintf("neck shear detachment detected (%.2fpx > 2.5px)", report.NeckShearSpanPx))
	}
	if report.HatTipWobblePx > 4.0 {
		report.Issues = append(report.Issues, fmt.Sprintf("excessive hat-tip horizontal wobble (%.2fpx > 4.0px)", report.HatTipWobblePx))
	}
	if report.HeadWidthJitterPx > 3.0 {
		report.Issues = append(report.Issues, fmt.Sprintf("head width jitter detected (%.2fpx > 3.0px)", report.HeadWidthJitterPx))
	}

	report.Passed = len(report.Issues) == 0
	return report, nil
}

// detectNeckPinchY locates the chin/neck horizontal width pinch on the reference frame
// inside [25% .. 62%] of sprite height.
func detectNeckPinchY(cell *image.RGBA, minY, maxY int, headRatio float64) int {
	w := cell.Bounds().Dx()
	spriteH := maxY - minY + 1
	if spriteH < 6 {
		return minY + max(0, int(math.Round(headRatio*float64(spriteH))))
	}

	rowCounts := make([]int, maxY+1)
	for y := minY; y <= maxY; y++ {
		cnt := 0
		for x := 0; x < w; x++ {
			if cell.RGBAAt(x, y).A >= gaitForegroundAlpha {
				cnt++
			}
		}
		rowCounts[y] = cnt
	}

	zoneStart := minY + max(1, int(math.Round(0.25*float64(spriteH))))
	zoneEnd := min(maxY-1, minY+int(math.Round(0.62*float64(spriteH))))
	idealY := minY + int(math.Round(headRatio*float64(spriteH)))

	bestY := idealY
	bestWidth := math.MaxInt
	bestDist := math.MaxInt
	foundPinch := false

	for y := zoneStart; y <= zoneEnd; y++ {
		curW := rowCounts[y]
		if curW == 0 {
			continue
		}
		// Verify wider head mass above and wider torso/shoulder mass below.
		maxAbove := 0
		for ay := minY; ay < y; ay++ {
			if rowCounts[ay] > maxAbove {
				maxAbove = rowCounts[ay]
			}
		}
		maxBelow := 0
		for by := y + 1; by <= min(maxY, y+max(2, spriteH/4)); by++ {
			if rowCounts[by] > maxBelow {
				maxBelow = rowCounts[by]
			}
		}
		isPinch := maxAbove > curW && maxBelow > curW
		dist := absInt(y - idealY)

		if isPinch && (!foundPinch || curW < bestWidth || (curW == bestWidth && dist < bestDist)) {
			foundPinch = true
			bestY = y
			bestWidth = curW
			bestDist = dist
		} else if !foundPinch && (curW < bestWidth || (curW == bestWidth && dist < bestDist)) {
			bestY = y
			bestWidth = curW
			bestDist = dist
		}
	}

	return bestY
}

func shiftCellInteger(src *image.RGBA, dx, dy int) *image.RGBA {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		sy := y - dy
		if sy < 0 || sy >= h {
			continue
		}
		for x := 0; x < w; x++ {
			sx := x - dx
			if sx < 0 || sx >= w {
				continue
			}
			c := src.RGBAAt(sx, sy)
			if c.A > 0 {
				dst.SetRGBA(x, y, c)
			}
		}
	}
	return dst
}

// StabilizeStrip performs 2D integer template alignment on the 35%..72% core face+upper-torso band
// (immune to oversized hats and swinging feet), with optional LockHead (false by default) using
// automatic chin/neck width-pinch detection.
func StabilizeStrip(img image.Image, cellW, cellH int, opts StabilizeOptions) (*image.RGBA, StabilizeResult, error) {
	headRatio := opts.HeadRatio
	if headRatio == 0 {
		headRatio = 0.42
	}
	if headRatio < 0 || headRatio >= 1.0 {
		return nil, StabilizeResult{}, fmt.Errorf("invalid headRatio %.3f: expected (0, 1)", headRatio)
	}
	coreStart := opts.CoreBandStart
	if coreStart == 0 {
		coreStart = 0.35
	}
	coreEnd := opts.CoreBandEnd
	if coreEnd == 0 {
		coreEnd = 0.72
	}
	if coreStart < 0 || coreEnd > 1.0 || coreStart >= coreEnd {
		return nil, StabilizeResult{}, fmt.Errorf("invalid core band [%.2f, %.2f]: expected 0 <= start < end <= 1", coreStart, coreEnd)
	}

	cells, cols, rows, err := sliceStripCells(img, cellW, cellH)
	if err != nil {
		return nil, StabilizeResult{}, err
	}
	beforeQC, err := MeasureGaitQC(img, cellW, cellH, headRatio)
	if err != nil {
		return nil, StabilizeResult{}, err
	}

	maxShiftX := opts.MaxShiftX
	if maxShiftX <= 0 {
		maxShiftX = max(4, cellW/8)
	}
	maxShiftY := opts.MaxShiftY
	if maxShiftY <= 0 {
		maxShiftY = max(4, cellH/8)
	}
	if opts.PreserveBob {
		maxShiftY = 0
	}

	// Pick first non-empty frame as alignment template reference.
	refIdx := -1
	var refM cellMetrics
	for i, c := range cells {
		m := analyzeCell(c, headRatio)
		if !m.empty {
			refIdx = i
			refM = m
			break
		}
	}
	if refIdx == -1 {
		return nil, StabilizeResult{}, fmt.Errorf("cannot stabilize strip: all %d frames are empty", len(cells))
	}

	ref := cells[refIdx]
	refH := refM.maxY - refM.minY + 1
	bandY0 := max(0, refM.minY+int(math.Round(coreStart*float64(refH))))
	bandY1 := min(cellH-1, refM.minY+int(math.Round(coreEnd*float64(refH))))
	if bandY1 <= bandY0 {
		bandY0 = refM.minY
		bandY1 = refM.maxY
	}

	shifts := make([]image.Point, len(cells))
	aligned := make([]*image.RGBA, len(cells))
	aligned[refIdx] = ref

	for i, cell := range cells {
		if i == refIdx {
			continue
		}
		if analyzeCell(cell, headRatio).empty {
			aligned[i] = cell
			continue
		}

		bestCost := math.MaxFloat64
		var bestDx, bestDy int

		for dy := -maxShiftY; dy <= maxShiftY; dy++ {
			for dx := -maxShiftX; dx <= maxShiftX; dx++ {
				var cost float64
				for y := bandY0; y <= bandY1; y++ {
					sy := y - dy
					for x := 0; x < cellW; x++ {
						rc := ref.RGBAAt(x, y)
						rFg := rc.A >= gaitForegroundAlpha
						sx := x - dx
						var cc color.RGBA
						var cFg bool
						if sx >= 0 && sx < cellW && sy >= 0 && sy < cellH {
							cc = cell.RGBAAt(sx, sy)
							cFg = cc.A >= gaitForegroundAlpha
						}
						if !rFg && !cFg {
							continue
						}
						if rFg != cFg {
							// Strong silhouette mismatch penalty.
							cost += 384.0
							continue
						}
						cost += float64(absInt(int(rc.R)-int(cc.R)) + absInt(int(rc.G)-int(cc.G)) + absInt(int(rc.B)-int(cc.B)))
					}
				}
				// Tiny tie-breaker prefers minimal shift when costs match.
				cost += 0.05 * float64(absInt(dx)+absInt(dy))
				if cost < bestCost {
					bestCost = cost
					bestDx = dx
					bestDy = dy
				}
			}
		}

		shifts[i] = image.Pt(bestDx, bestDy)
		aligned[i] = shiftCellInteger(cell, bestDx, bestDy)
	}

	neckPinchY := 0
	if opts.LockHead {
		neckPinchY = detectNeckPinchY(ref, refM.minY, refM.maxY, headRatio)
		for i, cell := range aligned {
			if i == refIdx || analyzeCell(cell, headRatio).empty {
				continue
			}
			locked := image.NewRGBA(image.Rect(0, 0, cellW, cellH))
			draw.Draw(locked, locked.Bounds(), cell, image.Point{}, draw.Src)
			// Replace head region [0 .. neckPinchY] cleanly with reference head.
			for y := 0; y <= neckPinchY && y < cellH; y++ {
				for x := 0; x < cellW; x++ {
					locked.SetRGBA(x, y, ref.RGBAAt(x, y))
				}
			}
			aligned[i] = locked
		}
	}

	out := image.NewRGBA(image.Rect(0, 0, cols*cellW, rows*cellH))
	for i, cell := range aligned {
		c := i % cols
		r := i / cols
		draw.Draw(out, image.Rect(c*cellW, r*cellH, (c+1)*cellW, (r+1)*cellH), cell, image.Point{}, draw.Src)
	}

	afterQC, err := MeasureGaitQC(out, cellW, cellH, headRatio)
	if err != nil {
		return nil, StabilizeResult{}, err
	}

	return out, StabilizeResult{
		Shifts:     shifts,
		NeckPinchY: neckPinchY,
		BeforeQC:   beforeQC,
		AfterQC:    afterQC,
	}, nil
}

// mirrorStripHorizontal flips each cellW x cellH cell horizontally while preserving frame order.
func mirrorStripHorizontal(strip *image.RGBA, cellW, cellH, frameCount int) *image.RGBA {
	out := image.NewRGBA(image.Rect(0, 0, frameCount*cellW, cellH))
	for f := 0; f < frameCount; f++ {
		xOff := f * cellW
		for y := 0; y < cellH; y++ {
			for x := 0; x < cellW; x++ {
				c := strip.RGBAAt(xOff+x, y)
				if c.A > 0 {
					out.SetRGBA(xOff+(cellW-1-x), y, c)
				}
			}
		}
	}
	return out
}

// AssembleMirroredSheet stitches canonical directional strips and auto-mirrors remaining directions
// for perspectives side2, topdown4, iso8, action2, and action4, returning a packed RGBA sheet,
// standard Aseprite frameTags + JSON manifest metadata, and per-direction GaitQCReport.
func AssembleMirroredSheet(perspective string, cellW, cellH int, dirStrips map[string]image.Image) (*AssembledSheet, error) {
	perspKey := strings.ToLower(strings.TrimSpace(perspective))
	spec, ok := mirrorPerspectives[perspKey]
	if !ok {
		return nil, fmt.Errorf("unknown perspective %q: expected one of side2, topdown4, iso8, action2, action4", perspective)
	}
	if cellW <= 0 || cellH <= 0 {
		return nil, fmt.Errorf("invalid cell dimensions %dx%d: must be positive", cellW, cellH)
	}
	if len(dirStrips) == 0 {
		return nil, fmt.Errorf("dirStrips is empty: expected canonical directions [%s]", strings.Join(spec.canonical, ", "))
	}

	// Normalize input keys to uppercase and reject ambiguous duplicates.
	normalized := make(map[string]*image.RGBA, len(dirStrips))
	for rawKey, img := range dirStrips {
		k := strings.ToUpper(strings.TrimSpace(rawKey))
		if k == "" {
			return nil, fmt.Errorf("dirStrips contains an empty direction key")
		}
		if img == nil {
			return nil, fmt.Errorf("dirStrips[%q] image is nil", rawKey)
		}
		normalized[k] = gaitImageToRGBA(img)
	}

	// Validate all required canonical directions and verify identical horizontal strip dimensions.
	framesPerDir := 0
	for _, dir := range spec.canonical {
		strip, exists := normalized[dir]
		if !exists {
			return nil, fmt.Errorf("missing canonical direction %q for perspective %q (required: [%s])", dir, perspKey, strings.Join(spec.canonical, ", "))
		}
		b := strip.Bounds()
		if b.Dy() != cellH || b.Dx() < cellW || b.Dx()%cellW != 0 {
			return nil, fmt.Errorf("canonical direction %q strip dimensions %dx%d do not match cell height %d and exact cellW %d columns", dir, b.Dx(), b.Dy(), cellH, cellW)
		}
		cols := b.Dx() / cellW
		if framesPerDir == 0 {
			framesPerDir = cols
		} else if cols != framesPerDir {
			return nil, fmt.Errorf("canonical direction %q has %d frames, expected %d to match other directions", dir, cols, framesPerDir)
		}
	}

	// Build every row (canonical or auto-mirrored) in deterministic row order.
	rows := len(spec.rowOrder)
	sheetW := framesPerDir * cellW
	sheetH := rows * cellH
	sheet := image.NewRGBA(image.Rect(0, 0, sheetW, sheetH))

	rowStrips := make(map[string]*image.RGBA, rows)
	dirQC := make(map[string]GaitQCReport, rows)
	tags := make([]CompiledTag, 0, rows)
	frameEntries := make([]AsepriteFrameEntry, 0, rows*framesPerDir)
	var mirroredDirs []string

	const defaultDurMs = 100
	frameIdx := 0
	for rowIdx, dir := range spec.rowOrder {
		var rowImg *image.RGBA
		if srcDir, isMirrored := spec.mirrorOf[dir]; isMirrored {
			rowImg = mirrorStripHorizontal(normalized[srcDir], cellW, cellH, framesPerDir)
			mirroredDirs = append(mirroredDirs, dir)
		} else {
			rowImg = normalized[dir]
		}
		rowStrips[dir] = rowImg

		draw.Draw(sheet, image.Rect(0, rowIdx*cellH, sheetW, (rowIdx+1)*cellH), rowImg, image.Point{}, draw.Src)

		qc, err := MeasureGaitQC(rowImg, cellW, cellH, 0.42)
		if err != nil {
			return nil, fmt.Errorf("measure gait QC for direction %q: %w", dir, err)
		}
		dirQC[dir] = qc

		fromFrame := frameIdx
		toFrame := frameIdx + framesPerDir - 1
		tags = append(tags, CompiledTag{
			Name:       dir,
			FromFrame:  fromFrame,
			ToFrame:    toFrame,
			Frames:     framesPerDir,
			DurationMs: defaultDurMs,
			Loop:       "forward",
		})
		for colIdx := 0; colIdx < framesPerDir; colIdx++ {
			frameEntries = append(frameEntries, AsepriteFrameEntry{
				Filename: fmt.Sprintf("%s_%d", dir, colIdx),
				Frame: AsepriteRectJSON{
					X: colIdx * cellW,
					Y: rowIdx * cellH,
					W: cellW,
					H: cellH,
				},
				Rotated: false,
				Trimmed: false,
				SpriteSourceSize: AsepriteRectJSON{
					X: 0,
					Y: 0,
					W: cellW,
					H: cellH,
				},
				SourceSize: AsepriteSizeJSON{
					W: cellW,
					H: cellH,
				},
				Duration: defaultDurMs,
			})
			frameIdx++
		}
	}

	manifest := AsepriteSheetJSON{
		Frames: frameEntries,
		Meta: AsepriteMetaJSON{
			App:         "agy-game-studio",
			Version:     "1.0",
			Image:       perspKey + "_sheet.png",
			Format:      "RGBA8888",
			Size:        AsepriteSizeJSON{W: sheetW, H: sheetH},
			FrameWidth:  cellW,
			FrameHeight: cellH,
			Cols:        framesPerDir,
			Rows:        rows,
			Scale:       "1",
			FrameTags:   tags,
		},
	}

	return &AssembledSheet{
		Perspective:   perspKey,
		FrameWidth:    cellW,
		FrameHeight:   cellH,
		Cols:          framesPerDir,
		Rows:          rows,
		CanonicalDirs: append([]string(nil), spec.canonical...),
		MirroredDirs:  mirroredDirs,
		RowOrder:      append([]string(nil), spec.rowOrder...),
		FrameTags:     tags,
		Manifest:      manifest,
		DirectionQC:   dirQC,
		Sheet:         sheet,
	}, nil
}
