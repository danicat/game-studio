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
	"fmt"
	"image"
	"image/color"
	"math"
)

// AuditOptions configures a Pixel Craft QA audit.
type AuditOptions struct {
	// PrecomputedMixelScore carries the intra-block variance measured during ExtractGrid.
	PrecomputedMixelScore *float64
	// Optional raw source image and virtual grid parameters to compute MixelScore directly
	// when PrecomputedMixelScore is nil.
	SourceImage image.Image
	StepX       float64
	StepY       float64
	PhaseX      float64
	PhaseY      float64
	// Optional chroma key color used to measure ChromaLeakPct on remaining opaque pixels.
	KeyColor *color.NRGBA
	// KeyLeakTolerance is the Euclidean RGB distance threshold for counting a chroma leak (default 55).
	KeyLeakTolerance float64
}

// QAReport captures quantitative Pixel Craft quality metrics for sprites, tiles, and parallax planes.
type QAReport struct {
	Width         int      `json:"width"`
	Height        int      `json:"height"`
	OpaquePixels  int      `json:"opaquePixels"`
	MixelScore    float64  `json:"mixelScore"`
	OrphanPixels  int      `json:"orphanPixels"`
	UniqueColors  int      `json:"uniqueColors"`
	ChromaLeakPct float64  `json:"chromaLeakPct"`
	WrapErrorX    float64  `json:"wrapErrorX"`
	WrapErrorY    float64  `json:"wrapErrorY"`
	Warnings      []string `json:"warnings"`
}

// MeasureMixelScore computes the mean intra-block RGB variance across all virtual blocks
// of size (stepX, stepY) shifted by (phaseX, phaseY) in src.
// A clean block-upscaled pixel image yields 0.0; blurred or mixel-contaminated images yield > 0.
func MeasureMixelScore(src image.Image, stepX, stepY, phaseX, phaseY float64) (float64, error) {
	img, err := ToNRGBA(src)
	if err != nil {
		return 0, err
	}
	if stepX <= 1.0 && stepY <= 1.0 {
		return 0, nil
	}
	if stepX < 1.0 {
		stepX = 1.0
	}
	if stepY < 1.0 {
		stepY = 1.0
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	gridW := int(math.Round(float64(w) / stepX))
	gridH := int(math.Round(float64(h) / stepY))
	if gridW < 1 {
		gridW = 1
	}
	if gridH < 1 {
		gridH = 1
	}
	_, intraVar := sampleSlotInnerCoreMedian(img, 0, 0, w, h, gridW, gridH, stepX, stepY, phaseX, phaseY)
	return intraVar, nil
}

// AuditPixelCraft runs the Pixel Craft QA Audit on a processed pixel-art image, reporting
// MixelScore, OrphanPixels, UniqueColors, ChromaLeakPct, WrapErrorX, and WrapErrorY.
func AuditPixelCraft(src image.Image, opts AuditOptions) (QAReport, error) {
	img, err := ToNRGBA(src)
	if err != nil {
		return QAReport{}, err
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()

	// 1. MixelScore (intra-block variance).
	mixelScore := 0.0
	if opts.PrecomputedMixelScore != nil {
		mixelScore = *opts.PrecomputedMixelScore
	} else if opts.SourceImage != nil && (opts.StepX > 1.0 || opts.StepY > 1.0) {
		ms, mErr := MeasureMixelScore(opts.SourceImage, opts.StepX, opts.StepY, opts.PhaseX, opts.PhaseY)
		if mErr != nil {
			return QAReport{}, mErr
		}
		mixelScore = ms
	}

	// 2. UniqueColors, OpaquePixels, and ChromaLeakPct.
	keyTol := opts.KeyLeakTolerance
	if keyTol <= 0 {
		keyTol = 55.0
	}

	unique := make(map[color.NRGBA]struct{})
	opaqueCount := 0
	transparentCount := 0
	chromaLeaks := 0

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := img.NRGBAAt(x, y)
			if c.A < 128 {
				transparentCount++
				continue
			}
			opaqueCount++
			rgbKey := color.NRGBA{R: c.R, G: c.G, B: c.B, A: 255}
			unique[rgbKey] = struct{}{}
			if opts.KeyColor != nil && rgbDist(c, *opts.KeyColor) <= keyTol {
				chromaLeaks++
			}
		}
	}

	chromaLeakPct := 0.0
	if opaqueCount > 0 && opts.KeyColor != nil {
		chromaLeakPct = (float64(chromaLeaks) / float64(opaqueCount)) * 100.0
	}

	// 3. OrphanPixels (isolated 1px foreground specks).
	orphanPixels := countOrphanPixels(img, transparentCount > 0)

	// 4. Seamless edge wrap errors along X (left vs right) and Y (top vs bottom).
	wrapX, wrapY := MeasureWrapError(img)

	warnings := make([]string, 0)
	if mixelScore > 25.0 {
		warnings = append(warnings, fmt.Sprintf("High intra-block variance (mixelScore=%.2f): source pixels are blurred or misaligned with the virtual grid.", mixelScore))
	}
	if orphanPixels > 0 {
		warnings = append(warnings, fmt.Sprintf("Detected %d isolated 1px orphan pixel speck(s).", orphanPixels))
	}
	if chromaLeakPct > 1.0 {
		warnings = append(warnings, fmt.Sprintf("Chroma-key leak detected on %.2f%% of opaque pixels; tighten key tolerance or despill outlines.", chromaLeakPct))
	}

	return QAReport{
		Width:         w,
		Height:        h,
		OpaquePixels:  opaqueCount,
		MixelScore:    round4(mixelScore),
		OrphanPixels:  orphanPixels,
		UniqueColors:  len(unique),
		ChromaLeakPct: round4(chromaLeakPct),
		WrapErrorX:    round4(wrapX),
		WrapErrorY:    round4(wrapY),
		Warnings:      warnings,
	}, nil
}

// MeasureWrapError computes the mean RGB delta between left/right edges (wrapErrorX)
// and top/bottom edges (wrapErrorY) for seamless tile and parallax verification.
func MeasureWrapError(img *image.NRGBA) (wrapErrorX, wrapErrorY float64) {
	if img == nil {
		return 0, 0
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if w >= 2 && h >= 1 {
		var sumX float64
		for y := 0; y < h; y++ {
			a := img.NRGBAAt(0, y)
			b := img.NRGBAAt(w-1, y)
			sumX += edgePixelDelta(a, b)
		}
		wrapErrorX = sumX / float64(h)
	}
	if h >= 2 && w >= 1 {
		var sumY float64
		for x := 0; x < w; x++ {
			a := img.NRGBAAt(x, 0)
			b := img.NRGBAAt(x, h-1)
			sumY += edgePixelDelta(a, b)
		}
		wrapErrorY = sumY / float64(w)
	}
	return wrapErrorX, wrapErrorY
}

func edgePixelDelta(a, b color.NRGBA) float64 {
	if a.A == 0 && b.A == 0 {
		return 0
	}
	dr := math.Abs(float64(a.R) - float64(b.R))
	dg := math.Abs(float64(a.G) - float64(b.G))
	db := math.Abs(float64(a.B) - float64(b.B))
	da := math.Abs(float64(a.A) - float64(b.A))
	if a.A == b.A {
		return (dr + dg + db) / 3.0
	}
	return (dr + dg + db + da) / 4.0
}

func countOrphanPixels(img *image.NRGBA, hasTransparency bool) int {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	dirs8 := [8][2]int{
		{-1, -1}, {0, -1}, {1, -1},
		{-1, 0}, {1, 0},
		{-1, 1}, {0, 1}, {1, 1},
	}
	orphans := 0

	if hasTransparency {
		// On transparent sprites, an orphan pixel is any opaque pixel with 0 opaque 8-neighbors.
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				if img.NRGBAAt(x, y).A < 128 {
					continue
				}
				hasNeighbor := false
				for _, d := range dirs8 {
					nx, ny := x+d[0], y+d[1]
					if nx < 0 || nx >= w || ny < 0 || ny >= h {
						continue
					}
					if img.NRGBAAt(nx, ny).A >= 128 {
						hasNeighbor = true
						break
					}
				}
				if !hasNeighbor {
					orphans++
				}
			}
		}
		return orphans
	}

	// On fully opaque images (tiles/backgrounds), an orphan pixel is an interior 1px speck
	// whose 8 neighbors all agree within 12 RGB distance while the center differs by > 65 from every neighbor.
	for y := 1; y < h-1; y++ {
		for x := 1; x < w-1; x++ {
			center := img.NRGBAAt(x, y)
			ref := img.NRGBAAt(x-1, y-1)
			neighborsUniform := true
			minDistToCenter := math.MaxFloat64
			for _, d := range dirs8 {
				nc := img.NRGBAAt(x+d[0], y+d[1])
				if rgbDist(nc, ref) > 12.0 {
					neighborsUniform = false
					break
				}
				dc := rgbDist(center, nc)
				if dc < minDistToCenter {
					minDistToCenter = dc
				}
			}
			if neighborsUniform && minDistToCenter > 65.0 {
				orphans++
			}
		}
	}
	return orphans
}

func round4(v float64) float64 {
	return math.Round(v*10000.0) / 10000.0
}
