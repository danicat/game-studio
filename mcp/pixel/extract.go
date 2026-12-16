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

// Package pixel implements clean-room, stdlib-only pixel-art extraction,
// palette quantization, ordered dithering, CLUT palette-cycle animation baking,
// and Pixel Craft QA auditing.
package pixel

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"
)

// PitchResult holds the detected virtual pixel pitch along X and Y.
type PitchResult struct {
	StepX       float64 `json:"stepX"`
	StepY       float64 `json:"stepY"`
	ConfidenceX float64 `json:"confidenceX"`
	ConfidenceY float64 `json:"confidenceY"`
	NominalX    float64 `json:"nominalX"`
	NominalY    float64 `json:"nominalY"`
}

// ExtractOptions configures native-pitch virtual-grid extraction and chroma cleanup.
type ExtractOptions struct {
	SlotCols         int     // Number of grid columns (default 1)
	SlotRows         int     // Number of grid rows (default 1)
	TargetCellW      int     // Optional target output cell width in virtual pixels (0 = auto)
	TargetCellH      int     // Optional target output cell height in virtual pixels (0 = auto)
	NominalPitchX    float64 // Optional nominal virtual pixel pitch along X
	NominalPitchY    float64 // Optional nominal virtual pixel pitch along Y
	StepXOverride    float64 // Optional exact X pitch override (skips X autocorrelation when > 0)
	StepYOverride    float64 // Optional exact Y pitch override (skips Y autocorrelation when > 0)
	ChromaKey        string  // "", "auto", "none", or explicit "#RRGGBB"
	KeyTolerance     int     // Euclidean RGB distance tolerance for BFS chroma key (default 55)
	HasKeyTolerance  bool
	PruneEdgeSlivers bool // Remove small (<12% area) foreground slivers touching cut seams
	HasPruneSlivers  bool
	DespillOutlines  bool // Despill chroma tint on outer dark/warm outline pixels
	HasDespill       bool
}

// SlotReport captures per-slot phase alignment, variance, and cleanup stats.
type SlotReport struct {
	Col                 int     `json:"col"`
	Row                 int     `json:"row"`
	PhaseX              float64 `json:"phaseX"`
	PhaseY              float64 `json:"phaseY"`
	IntraBlockVariance  float64 `json:"intraBlockVariance"`
	PrunedSliverPixels  int     `json:"prunedSliverPixels"`
	CleanedHolePixels   int     `json:"cleanedHolePixels"`
	DespilledPixels     int     `json:"despilledPixels"`
	ExtractedGridWidth  int     `json:"extractedGridWidth"`
	ExtractedGridHeight int     `json:"extractedGridHeight"`
}

// ExtractResult holds the extracted pixel-art image, pitch metadata, and per-slot diagnostics.
type ExtractResult struct {
	Image       *image.NRGBA
	Pitch       PitchResult
	Slots       []SlotReport
	DetectedKey string
	HasKey      bool
	KeyColor    color.NRGBA
	MixelScore  float64
	CellW       int
	CellH       int
}

// ToNRGBA normalizes any image.Image to a zero-origin *image.NRGBA copy.
func ToNRGBA(src image.Image) (*image.NRGBA, error) {
	if src == nil {
		return nil, fmt.Errorf("input image is nil")
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil, fmt.Errorf("input image has invalid dimensions %dx%d", w, h)
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.NRGBAModel.Convert(src.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
			dst.SetNRGBA(x, y, c)
		}
	}
	return dst, nil
}

// ParseHexColor parses "#RRGGBB" or "RRGGBB" (or 3-digit "#RGB") into color.NRGBA with A=255.
func ParseHexColor(s string) (color.NRGBA, error) {
	raw := strings.TrimSpace(s)
	raw = strings.TrimPrefix(raw, "#")
	if len(raw) == 3 {
		raw = string([]byte{raw[0], raw[0], raw[1], raw[1], raw[2], raw[2]})
	}
	if len(raw) != 6 {
		return color.NRGBA{}, fmt.Errorf("invalid hex color %q: expected #RRGGBB", s)
	}
	val, err := strconv.ParseUint(raw, 16, 32)
	if err != nil {
		return color.NRGBA{}, fmt.Errorf("invalid hex color %q: %w", s, err)
	}
	return color.NRGBA{
		R: uint8((val >> 16) & 0xFF),
		G: uint8((val >> 8) & 0xFF),
		B: uint8(val & 0xFF),
		A: 255,
	}, nil
}

// FormatHexColor formats an RGB color as uppercase "#RRGGBB".
func FormatHexColor(c color.NRGBA) string {
	return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B)
}

func rgbDist(a, b color.NRGBA) float64 {
	dr := float64(a.R) - float64(b.R)
	dg := float64(a.G) - float64(b.G)
	db := float64(a.B) - float64(b.B)
	return math.Sqrt(dr*dr + dg*dg + db*db)
}

func pixelLuma(c color.NRGBA) float64 {
	return 0.299*float64(c.R) + 0.587*float64(c.G) + 0.114*float64(c.B)
}

// DetectNativePitch estimates the exact rendered virtual pixel block pitch (stepX, stepY)
// using 1D mean RGB gradient autocorrelation along X and Y, scanning nominalPitch*0.75..1.30.
func DetectNativePitch(src image.Image, nominalPitchX, nominalPitchY float64) (PitchResult, error) {
	img, err := ToNRGBA(src)
	if err != nil {
		return PitchResult{}, err
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if w < 4 || h < 4 {
		return PitchResult{}, fmt.Errorf("image dimensions %dx%d are too small for pitch detection (minimum 4x4)", w, h)
	}
	if nominalPitchX <= 0 && nominalPitchY > 0 {
		nominalPitchX = nominalPitchY
	}
	if nominalPitchY <= 0 && nominalPitchX > 0 {
		nominalPitchY = nominalPitchX
	}
	if nominalPitchX < 1.0 || nominalPitchY < 1.0 {
		return PitchResult{}, fmt.Errorf("nominal pitch must be >= 1.0 (got nominalX=%.3f, nominalY=%.3f)", nominalPitchX, nominalPitchY)
	}

	// Build 1D mean RGB+alpha gradient profiles along X and Y.
	gx := make([]float64, w-1)
	for x := 0; x < w-1; x++ {
		var sum float64
		for y := 0; y < h; y++ {
			o0 := y*img.Stride + x*4
			o1 := o0 + 4
			a0, a1 := img.Pix[o0+3], img.Pix[o1+3]
			if a0 == 0 && a1 == 0 {
				continue
			}
			dr := math.Abs(float64(img.Pix[o1]) - float64(img.Pix[o0]))
			dg := math.Abs(float64(img.Pix[o1+1]) - float64(img.Pix[o0+1]))
			db := math.Abs(float64(img.Pix[o1+2]) - float64(img.Pix[o0+2]))
			da := math.Abs(float64(a1) - float64(a0))
			sum += (dr + dg + db + da) / 3.0
		}
		gx[x] = sum / float64(h)
	}

	gy := make([]float64, h-1)
	for y := 0; y < h-1; y++ {
		var sum float64
		row0 := y * img.Stride
		row1 := (y + 1) * img.Stride
		for x := 0; x < w; x++ {
			o0 := row0 + x*4
			o1 := row1 + x*4
			a0, a1 := img.Pix[o0+3], img.Pix[o1+3]
			if a0 == 0 && a1 == 0 {
				continue
			}
			dr := math.Abs(float64(img.Pix[o1]) - float64(img.Pix[o0]))
			dg := math.Abs(float64(img.Pix[o1+1]) - float64(img.Pix[o0+1]))
			db := math.Abs(float64(img.Pix[o1+2]) - float64(img.Pix[o0+2]))
			da := math.Abs(float64(a1) - float64(a0))
			sum += (dr + dg + db + da) / 3.0
		}
		gy[y] = sum / float64(w)
	}

	stepX, confX := detectPitch1D(gx, nominalPitchX)
	stepY, confY := detectPitch1D(gy, nominalPitchY)

	return PitchResult{
		StepX:       stepX,
		StepY:       stepY,
		ConfidenceX: confX,
		ConfidenceY: confY,
		NominalX:    nominalPitchX,
		NominalY:    nominalPitchY,
	}, nil
}

func detectPitch1D(grad []float64, nominal float64) (float64, float64) {
	n := len(grad)
	if n < 3 {
		return nominal, 0
	}

	// Mild smoothing helps fractional-pitch spikes overlap across multi-lags
	// while avoiding blurring when nominal pitch is very small (<3.5px).
	prof := make([]float64, n)
	if nominal >= 3.5 {
		for i := 0; i < n; i++ {
			l := grad[i]
			if i > 0 {
				l = grad[i-1]
			}
			r := grad[i]
			if i+1 < n {
				r = grad[i+1]
			}
			prof[i] = 0.2*l + 0.6*grad[i] + 0.2*r
		}
	} else {
		copy(prof, grad)
	}

	var mean float64
	for _, v := range prof {
		mean += v
	}
	mean /= float64(n)

	var variance float64
	for i := range prof {
		prof[i] -= mean
		variance += prof[i] * prof[i]
	}
	variance /= float64(n)
	if variance < 1e-9 {
		return nominal, 0
	}

	minLag := math.Max(1.0, nominal*0.75)
	maxLag := math.Min(float64(n)*0.5, nominal*1.30)
	if maxLag <= minLag {
		return nominal, 0
	}

	evalScore := func(lag float64) float64 {
		// Multi-harmonic autocorrelation reinforces true fundamental pitch
		// and resolves fractional pitches to sub-0.02px precision.
		maxK := int(math.Floor(float64(n) * 0.65 / lag))
		if maxK > 6 {
			maxK = 6
		}
		if maxK < 1 {
			maxK = 1
		}
		var total float64
		var weightSum float64
		for k := 1; k <= maxK; k++ {
			klag := float64(k) * lag
			li := int(math.Floor(klag))
			frac := klag - float64(li)
			var limit int
			var dot float64
			if frac <= 1e-12 {
				limit = n - li
				if limit <= 2 {
					break
				}
				for i := 0; i < limit; i++ {
					dot += prof[i] * prof[i+li]
				}
			} else {
				limit = n - li - 1
				if limit <= 2 {
					break
				}
				inv := 1.0 - frac
				for i := 0; i < limit; i++ {
					interp := inv*prof[i+li] + frac*prof[i+li+1]
					dot += prof[i] * interp
				}
			}
			// Normalize by local overlapping energy so finite-width sprites flanked by flat chroma
			// don't artificially dilute autocorrelation at higher harmonics.
			var e0, e1 float64
			if frac <= 1e-12 {
				for i := 0; i < limit; i++ {
					e0 += prof[i] * prof[i]
					e1 += prof[i+li] * prof[i+li]
				}
			} else {
				inv := 1.0 - frac
				for i := 0; i < limit; i++ {
					e0 += prof[i] * prof[i]
					v := inv*prof[i+li] + frac*prof[i+li+1]
					e1 += v * v
				}
			}
			denom := math.Sqrt(e0 * e1)
			if denom < 1e-12 {
				continue
			}
			r := dot / denom
			wk := 1.0 / float64(k)
			total += wk * r
			weightSum += wk
		}
		if weightSum == 0 {
			return -1
		}
		return total / weightSum
	}

	bestLag := nominal
	bestScore := -math.MaxFloat64

	// Coarse scan at 0.05 px step, collecting (lag, score) pairs for peak-to-sidelobe confidence.
	type lagScore struct {
		lag   float64
		score float64
	}
	coarseScores := make([]lagScore, 0, int((maxLag-minLag)/0.05)+2)
	for lag := minLag; lag <= maxLag+1e-9; lag += 0.05 {
		if lag > maxLag {
			lag = maxLag
		}
		sc := evalScore(lag)
		coarseScores = append(coarseScores, lagScore{lag: lag, score: sc})
		if sc > bestScore {
			bestScore = sc
			bestLag = lag
		}
	}

	// Fine scan around coarse peak at 0.005 px step.
	fineMin := math.Max(minLag, bestLag-0.15)
	fineMax := math.Min(maxLag, bestLag+0.15)
	for lag := fineMin; lag <= fineMax+1e-9; lag += 0.005 {
		if lag > fineMax {
			lag = fineMax
		}
		sc := evalScore(lag)
		if sc > bestScore {
			bestScore = sc
			bestLag = lag
		}
	}

	// Compute peak confidence in [0..1] from peak-to-sidelobe z-score (excluding the main peak lobe
	// so peak width does not inflate the background noise estimate).
	conf := 0.0
	if bestScore > 0.02 && len(coarseScores) > 4 {
		excludeHalf := math.Max(1.5, 0.12*bestLag)
		var bgVals []float64
		for _, ls := range coarseScores {
			if math.Abs(ls.lag-bestLag) > excludeHalf {
				bgVals = append(bgVals, ls.score)
			}
		}
		if len(bgVals) >= 3 {
			var bgMean float64
			for _, s := range bgVals {
				bgMean += s
			}
			bgMean /= float64(len(bgVals))
			var bgVar float64
			for _, s := range bgVals {
				d := s - bgMean
				bgVar += d * d
			}
			bgStd := math.Sqrt(bgVar / float64(len(bgVals)))
			if bgStd > 1e-9 {
				z := (bestScore - bgMean) / bgStd
				if z > 1.0 {
					conf = 1.0 - math.Exp(-(z-1.0)/3.0)
				}
			}
		}
	}
	if conf < 0 {
		conf = 0
	}
	if conf > 1 {
		conf = 1
	}
	return bestLag, conf
}

var (
	chromaMagenta = color.NRGBA{R: 255, G: 0, B: 255, A: 255}
	chromaGreen   = color.NRGBA{R: 0, G: 255, B: 0, A: 255}
)

// ResolveChromaKey determines whether chroma-key removal is enabled and which RGB key to use.
// In auto mode ("", "auto"), it inspects border pixels for #FF00FF or #00FF00 (skipping if borders are already transparent).
func ResolveChromaKey(img *image.NRGBA, spec string) (color.NRGBA, bool, error) {
	trimmed := strings.TrimSpace(strings.ToLower(spec))
	if trimmed == "none" || trimmed == "off" || trimmed == "false" {
		return color.NRGBA{}, false, nil
	}
	if trimmed != "" && trimmed != "auto" {
		c, err := ParseHexColor(spec)
		if err != nil {
			return color.NRGBA{}, false, fmt.Errorf("invalid chromaKey: %w", err)
		}
		return c, true, nil
	}

	// Auto-detect on image perimeter.
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	var total, transparent, magHits, grnHits int
	check := func(x, y int) {
		c := img.NRGBAAt(x, y)
		total++
		if c.A < 128 {
			transparent++
			return
		}
		if rgbDist(c, chromaMagenta) <= 68 {
			magHits++
		}
		if rgbDist(c, chromaGreen) <= 68 {
			grnHits++
		}
	}
	for x := 0; x < w; x++ {
		check(x, 0)
		if h > 1 {
			check(x, h-1)
		}
	}
	for y := 1; y < h-1; y++ {
		check(0, y)
		if w > 1 {
			check(w-1, y)
		}
	}
	if total == 0 {
		return color.NRGBA{}, false, nil
	}
	if float64(transparent)/float64(total) >= 0.50 {
		// Already transparent RGBA sheet.
		return color.NRGBA{}, false, nil
	}
	magRatio := float64(magHits) / float64(total)
	grnRatio := float64(grnHits) / float64(total)
	if magRatio >= 0.30 && magRatio >= grnRatio {
		return chromaMagenta, true, nil
	}
	if grnRatio >= 0.30 {
		return chromaGreen, true, nil
	}
	return color.NRGBA{}, false, nil
}

// ExtractGrid extracts crisp native-pitch pixel art from an upscaled or AI-rendered image,
// performing pitch detection, per-slot sub-pixel phase search, 3x3 inner-core median sampling,
// strict per-slot clamping, border-seeded BFS chroma keying, enclosed pure-key hole cleanup,
// edge-sliver pruning, and outer outline chroma despill.
func ExtractGrid(src image.Image, opts ExtractOptions) (*ExtractResult, error) {
	img, err := ToNRGBA(src)
	if err != nil {
		return nil, err
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()

	slotCols := opts.SlotCols
	if slotCols <= 0 {
		slotCols = 1
	}
	slotRows := opts.SlotRows
	if slotRows <= 0 {
		slotRows = 1
	}
	if opts.TargetCellW < 0 || opts.TargetCellH < 0 {
		return nil, fmt.Errorf("targetCellW and targetCellH must be >= 0 (got %dx%d)", opts.TargetCellW, opts.TargetCellH)
	}
	if slotCols > w || slotRows > h {
		return nil, fmt.Errorf("slot grid %dx%d exceeds image dimensions %dx%d", slotCols, slotRows, w, h)
	}

	keyColor, hasKey, err := ResolveChromaKey(img, opts.ChromaKey)
	if err != nil {
		return nil, err
	}

	keyTol := 55
	if opts.HasKeyTolerance {
		if opts.KeyTolerance < 0 || opts.KeyTolerance > 442 {
			return nil, fmt.Errorf("keyTolerance must be in 0..442 (got %d)", opts.KeyTolerance)
		}
		keyTol = opts.KeyTolerance
	}
	pruneSlivers := hasKey
	if opts.HasPruneSlivers {
		pruneSlivers = opts.PruneEdgeSlivers
	}
	despill := hasKey
	if opts.HasDespill {
		despill = opts.DespillOutlines
	}

	// Determine nominal pitch.
	nomX := opts.NominalPitchX
	nomY := opts.NominalPitchY
	if nomX <= 0 && opts.TargetCellW > 0 {
		nomX = float64(w) / float64(slotCols*opts.TargetCellW)
	}
	if nomY <= 0 && opts.TargetCellH > 0 {
		nomY = float64(h) / float64(slotRows*opts.TargetCellH)
	}
	if nomX <= 0 && nomY > 0 {
		nomX = nomY
	}
	if nomY <= 0 && nomX > 0 {
		nomY = nomX
	}
	if opts.StepXOverride > 0 {
		nomX = opts.StepXOverride
	}
	if opts.StepYOverride > 0 {
		nomY = opts.StepYOverride
	}
	if nomX <= 0 || nomY <= 0 {
		return nil, fmt.Errorf("cannot determine nominal pitch: provide nominalPitch, targetCellW/targetCellH, or explicit step override")
	}

	var pitch PitchResult
	if opts.StepXOverride > 0 && opts.StepYOverride > 0 {
		pitch = PitchResult{
			StepX:       opts.StepXOverride,
			StepY:       opts.StepYOverride,
			ConfidenceX: 1,
			ConfidenceY: 1,
			NominalX:    nomX,
			NominalY:    nomY,
		}
	} else {
		pitch, err = DetectNativePitch(img, nomX, nomY)
		if err != nil {
			return nil, err
		}
		if opts.StepXOverride > 0 {
			pitch.StepX = opts.StepXOverride
			pitch.ConfidenceX = 1
		}
		if opts.StepYOverride > 0 {
			pitch.StepY = opts.StepYOverride
			pitch.ConfidenceY = 1
		}
	}

	stepX, stepY := pitch.StepX, pitch.StepY
	if stepX < 1.0 || stepY < 1.0 {
		return nil, fmt.Errorf("detected pitch %.3fx%.3f is below 1.0", stepX, stepY)
	}

	// Determine unified output cell dimensions across all slots.
	cellW := opts.TargetCellW
	cellH := opts.TargetCellH
	if cellW <= 0 {
		cellW = int(math.Round((float64(w) / float64(slotCols)) / stepX))
		if cellW < 1 {
			cellW = 1
		}
	}
	if cellH <= 0 {
		cellH = int(math.Round((float64(h) / float64(slotRows)) / stepY))
		if cellH < 1 {
			cellH = 1
		}
	}

	outImg := image.NewNRGBA(image.Rect(0, 0, cellW*slotCols, cellH*slotRows))
	slots := make([]SlotReport, 0, slotCols*slotRows)
	var totalVarSum float64

	for row := 0; row < slotRows; row++ {
		sy0 := int(math.Round(float64(row) * float64(h) / float64(slotRows)))
		sy1 := int(math.Round(float64(row+1) * float64(h) / float64(slotRows)))
		if sy1 <= sy0 {
			sy1 = sy0 + 1
		}
		for col := 0; col < slotCols; col++ {
			sx0 := int(math.Round(float64(col) * float64(w) / float64(slotCols)))
			sx1 := int(math.Round(float64(col+1) * float64(w) / float64(slotCols)))
			if sx1 <= sx0 {
				sx1 = sx0 + 1
			}

			slotW := sx1 - sx0
			slotH := sy1 - sy0
			gridW := int(math.Round(float64(slotW) / stepX))
			if gridW < 1 {
				gridW = 1
			}
			gridH := int(math.Round(float64(slotH) / stepY))
			if gridH < 1 {
				gridH = 1
			}

			phiX, phiY := searchSlotPhase(img, sx0, sy0, sx1, sy1, gridW, gridH, stepX, stepY, keyColor, hasKey, float64(keyTol))
			cellImg, intraVar := sampleSlotInnerCoreMedian(img, sx0, sy0, sx1, sy1, gridW, gridH, stepX, stepY, phiX, phiY)

			var cleanedHoles, prunedSlivers, despilled int
			if hasKey {
				ApplyChromaKeyBFS(cellImg, keyColor, float64(keyTol))
				cleanedHoles = CleanEnclosedPureKeyHoles(cellImg, keyColor, float64(keyTol))
				if pruneSlivers {
					prunedSlivers = PruneEdgeSlivers(cellImg, col, row, slotCols, slotRows, 0.12)
				}
				if despill {
					despilled = DespillOuterOutlines(cellImg, keyColor)
				}
			}

			fitted := fitCellToTarget(cellImg, cellW, cellH, hasKey)
			dstX0 := col * cellW
			dstY0 := row * cellH
			for y := 0; y < cellH; y++ {
				for x := 0; x < cellW; x++ {
					outImg.SetNRGBA(dstX0+x, dstY0+y, fitted.NRGBAAt(x, y))
				}
			}

			totalVarSum += intraVar
			slots = append(slots, SlotReport{
				Col:                 col,
				Row:                 row,
				PhaseX:              phiX,
				PhaseY:              phiY,
				IntraBlockVariance:  intraVar,
				PrunedSliverPixels:  prunedSlivers,
				CleanedHolePixels:   cleanedHoles,
				DespilledPixels:     despilled,
				ExtractedGridWidth:  gridW,
				ExtractedGridHeight: gridH,
			})
		}
	}

	mixelScore := 0.0
	if len(slots) > 0 {
		mixelScore = totalVarSum / float64(len(slots))
	}

	res := &ExtractResult{
		Image:      outImg,
		Pitch:      pitch,
		Slots:      slots,
		HasKey:     hasKey,
		KeyColor:   keyColor,
		MixelScore: mixelScore,
		CellW:      cellW,
		CellH:      cellH,
	}
	if hasKey {
		res.DetectedKey = FormatHexColor(keyColor)
	}
	return res, nil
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

// searchSlotPhase finds the sub-pixel phase (phiX, phiY) in [-0.5*step, +0.5*step)
// minimizing intra-cell 3x3 inner-core variance and chroma-fringe penalty inside [sx0,sx1)x[sy0,sy1).
func searchSlotPhase(img *image.NRGBA, sx0, sy0, sx1, sy1, gridW, gridH int, stepX, stepY float64, key color.NRGBA, hasKey bool, keyTol float64) (float64, float64) {
	if stepX <= 1.05 && stepY <= 1.05 {
		return 0, 0
	}

	fringeLo := keyTol * 0.35
	fringeHi := keyTol * 1.85

	// 1D separable horizontal phase scan: evaluates 3-point inner-core [0.40, 0.50, 0.60] variance along X.
	eval1DX := func(phiX float64) float64 {
		yStep := int(math.Max(1, math.Floor(stepY/2.0)))
		var totalCost float64
		var count int
		for y := sy0; y < sy1; y += yStep {
			rowOff := y * img.Stride
			for cx := 0; cx < gridW; cx++ {
				bx := float64(sx0) + phiX + float64(cx)*stepX
				p0 := clampInt(int(math.Floor(bx+0.40*stepX)), sx0, sx1-1)
				p1 := clampInt(int(math.Floor(bx+0.50*stepX)), sx0, sx1-1)
				p2 := clampInt(int(math.Floor(bx+0.60*stepX)), sx0, sx1-1)

				c0 := pixelAtOff(img.Pix, rowOff+p0*4)
				c1 := pixelAtOff(img.Pix, rowOff+p1*4)
				c2 := pixelAtOff(img.Pix, rowOff+p2*4)

				totalCost += var3RGB(c0, c1, c2)
				if hasKey {
					totalCost += fringeCost3(c0, c1, c2, key, fringeLo, fringeHi)
				}
				count++
			}
		}
		if count == 0 {
			return math.MaxFloat64
		}
		return totalCost / float64(count)
	}

	// 1D separable vertical phase scan: evaluates 3-point inner-core [0.40, 0.50, 0.60] variance along Y.
	eval1DY := func(phiY float64) float64 {
		xStep := int(math.Max(1, math.Floor(stepX/2.0)))
		var totalCost float64
		var count int
		for x := sx0; x < sx1; x += xStep {
			colOff := x * 4
			for cy := 0; cy < gridH; cy++ {
				by := float64(sy0) + phiY + float64(cy)*stepY
				p0 := clampInt(int(math.Floor(by+0.40*stepY)), sy0, sy1-1)
				p1 := clampInt(int(math.Floor(by+0.50*stepY)), sy0, sy1-1)
				p2 := clampInt(int(math.Floor(by+0.60*stepY)), sy0, sy1-1)

				c0 := pixelAtOff(img.Pix, p0*img.Stride+colOff)
				c1 := pixelAtOff(img.Pix, p1*img.Stride+colOff)
				c2 := pixelAtOff(img.Pix, p2*img.Stride+colOff)

				totalCost += var3RGB(c0, c1, c2)
				if hasKey {
					totalCost += fringeCost3(c0, c1, c2, key, fringeLo, fringeHi)
				}
				count++
			}
		}
		if count == 0 {
			return math.MaxFloat64
		}
		return totalCost / float64(count)
	}

	bestX := 0.0
	bestXCost := math.MaxFloat64
	stepsX := int(math.Max(20, math.Ceil(stepX*4)))
	for i := 0; i < stepsX; i++ {
		phi := -0.5*stepX + (float64(i)/float64(stepsX))*stepX
		c := eval1DX(phi)
		if c < bestXCost {
			bestXCost = c
			bestX = phi
		}
	}

	bestY := 0.0
	bestYCost := math.MaxFloat64
	stepsY := int(math.Max(20, math.Ceil(stepY*4)))
	for i := 0; i < stepsY; i++ {
		phi := -0.5*stepY + (float64(i)/float64(stepsY))*stepY
		c := eval1DY(phi)
		if c < bestYCost {
			bestYCost = c
			bestY = phi
		}
	}

	// Fine 2D local refinement around (bestX, bestY) minimizing exact 3x3 inner-core cost.
	eval2D := func(phiX, phiY float64) float64 {
		var sum float64
		var count int
		fracs := [3]float64{0.40, 0.50, 0.60}
		for cy := 0; cy < gridH; cy++ {
			by := float64(sy0) + phiY + float64(cy)*stepY
			var ys [3]int
			for i, fy := range fracs {
				ys[i] = clampInt(int(math.Floor(by+fy*stepY)), sy0, sy1-1)
			}
			for cx := 0; cx < gridW; cx++ {
				bx := float64(sx0) + phiX + float64(cx)*stepX
				var xs [3]int
				for i, fx := range fracs {
					xs[i] = clampInt(int(math.Floor(bx+fx*stepX)), sx0, sx1-1)
				}
				var samples [9]color.NRGBA
				idx := 0
				for _, py := range ys {
					rowOff := py * img.Stride
					for _, px := range xs {
						samples[idx] = pixelAtOff(img.Pix, rowOff+px*4)
						idx++
					}
				}
				v := var9RGB(samples)
				if hasKey {
					for _, s := range samples {
						d := rgbDist(s, key)
						if d > fringeLo && d < fringeHi {
							v += 250.0 / 9.0
						}
					}
				}
				sum += v
				count++
			}
		}
		if count == 0 {
			return math.MaxFloat64
		}
		return sum / float64(count)
	}

	refX, refY := bestX, bestY
	best2D := eval2D(refX, refY)
	for dy := -0.4; dy <= 0.401; dy += 0.1 {
		for dx := -0.4; dx <= 0.401; dx += 0.1 {
			px := bestX + dx
			py := bestY + dy
			if px < -0.5*stepX || px >= 0.5*stepX || py < -0.5*stepY || py >= 0.5*stepY {
				continue
			}
			c := eval2D(px, py)
			if c < best2D {
				best2D = c
				refX = px
				refY = py
			}
		}
	}

	return refX, refY
}

func pixelAtOff(pix []uint8, off int) color.NRGBA {
	return color.NRGBA{
		R: pix[off],
		G: pix[off+1],
		B: pix[off+2],
		A: pix[off+3],
	}
}

func var3RGB(a, b, c color.NRGBA) float64 {
	mr := (float64(a.R) + float64(b.R) + float64(c.R)) / 3.0
	mg := (float64(a.G) + float64(b.G) + float64(c.G)) / 3.0
	mb := (float64(a.B) + float64(b.B) + float64(c.B)) / 3.0
	vr := ((float64(a.R)-mr)*(float64(a.R)-mr) + (float64(b.R)-mr)*(float64(b.R)-mr) + (float64(c.R)-mr)*(float64(c.R)-mr)) / 3.0
	vg := ((float64(a.G)-mg)*(float64(a.G)-mg) + (float64(b.G)-mg)*(float64(b.G)-mg) + (float64(c.G)-mg)*(float64(c.G)-mg)) / 3.0
	vb := ((float64(a.B)-mb)*(float64(a.B)-mb) + (float64(b.B)-mb)*(float64(b.B)-mb) + (float64(c.B)-mb)*(float64(c.B)-mb)) / 3.0
	return (vr + vg + vb) / 3.0
}

func var9RGB(samples [9]color.NRGBA) float64 {
	var sr, sg, sb float64
	for _, s := range samples {
		sr += float64(s.R)
		sg += float64(s.G)
		sb += float64(s.B)
	}
	mr, mg, mb := sr/9.0, sg/9.0, sb/9.0
	var vr, vg, vb float64
	for _, s := range samples {
		dr := float64(s.R) - mr
		dg := float64(s.G) - mg
		db := float64(s.B) - mb
		vr += dr * dr
		vg += dg * dg
		vb += db * db
	}
	return (vr + vg + vb) / 27.0
}

func fringeCost3(a, b, c, key color.NRGBA, lo, hi float64) float64 {
	var pen float64
	if d := rgbDist(a, key); d > lo && d < hi {
		pen += 80.0
	}
	if d := rgbDist(b, key); d > lo && d < hi {
		pen += 80.0
	}
	if d := rgbDist(c, key); d > lo && d < hi {
		pen += 80.0
	}
	return pen
}

// sampleSlotInnerCoreMedian performs 3x3 median sampling over the 40%..60% inner core
// of each virtual block inside the strictly clamped slot bounds [sx0,sx1)x[sy0,sy1).
func sampleSlotInnerCoreMedian(img *image.NRGBA, sx0, sy0, sx1, sy1, gridW, gridH int, stepX, stepY, phiX, phiY float64) (*image.NRGBA, float64) {
	out := image.NewNRGBA(image.Rect(0, 0, gridW, gridH))
	fracs := [3]float64{0.40, 0.50, 0.60}

	var varSum float64
	totalCells := gridW * gridH

	for cy := 0; cy < gridH; cy++ {
		by := float64(sy0) + phiY + float64(cy)*stepY
		var ys [3]int
		for i, fy := range fracs {
			ys[i] = clampInt(int(math.Floor(by+fy*stepY)), sy0, sy1-1)
		}
		for cx := 0; cx < gridW; cx++ {
			bx := float64(sx0) + phiX + float64(cx)*stepX
			var xs [3]int
			for i, fx := range fracs {
				xs[i] = clampInt(int(math.Floor(bx+fx*stepX)), sx0, sx1-1)
			}
			var samples [9]color.NRGBA
			var rs, gs, bs, as [9]uint8
			idx := 0
			for _, py := range ys {
				rowOff := py * img.Stride
				for _, px := range xs {
					c := pixelAtOff(img.Pix, rowOff+px*4)
					samples[idx] = c
					rs[idx] = c.R
					gs[idx] = c.G
					bs[idx] = c.B
					as[idx] = c.A
					idx++
				}
			}
			varSum += var9RGB(samples)
			medA := median9(as)
			if medA == 0 {
				out.SetNRGBA(cx, cy, color.NRGBA{})
			} else {
				out.SetNRGBA(cx, cy, color.NRGBA{
					R: median9(rs),
					G: median9(gs),
					B: median9(bs),
					A: medA,
				})
			}
		}
	}

	meanVar := 0.0
	if totalCells > 0 {
		meanVar = varSum / float64(totalCells)
	}
	return out, meanVar
}

func median9(v [9]uint8) uint8 {
	// Insertion sort on 9 stack-allocated bytes.
	for i := 1; i < 9; i++ {
		key := v[i]
		j := i - 1
		for j >= 0 && v[j] > key {
			v[j+1] = v[j]
			j--
		}
		v[j+1] = key
	}
	return v[4]
}

// ApplyChromaKeyBFS clears background pixels matching key within tol using border-seeded 4-connected BFS.
func ApplyChromaKeyBFS(img *image.NRGBA, key color.NRGBA, tol float64) int {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if w == 0 || h == 0 {
		return 0
	}
	visited := make([]bool, w*h)
	queue := make([]int, 0, (w+h)*2)

	trySeed := func(x, y int) {
		idx := y*w + x
		if visited[idx] {
			return
		}
		c := img.NRGBAAt(x, y)
		if c.A == 0 || rgbDist(c, key) <= tol {
			visited[idx] = true
			queue = append(queue, idx)
		}
	}

	for x := 0; x < w; x++ {
		trySeed(x, 0)
		if h > 1 {
			trySeed(x, h-1)
		}
	}
	for y := 1; y < h-1; y++ {
		trySeed(0, y)
		if w > 1 {
			trySeed(w-1, y)
		}
	}

	cleared := 0
	dirs := [4][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}}
	for head := 0; head < len(queue); head++ {
		cur := queue[head]
		x, y := cur%w, cur/w
		if img.NRGBAAt(x, y).A > 0 {
			img.SetNRGBA(x, y, color.NRGBA{})
			cleared++
		}
		for _, d := range dirs {
			nx, ny := x+d[0], y+d[1]
			if nx < 0 || nx >= w || ny < 0 || ny >= h {
				continue
			}
			nidx := ny*w + nx
			if visited[nidx] {
				continue
			}
			nc := img.NRGBAAt(nx, ny)
			if nc.A == 0 || rgbDist(nc, key) <= tol {
				visited[nidx] = true
				queue = append(queue, nidx)
			}
		}
	}
	return cleared
}

// CleanEnclosedPureKeyHoles removes interior enclosed background pockets (e.g. between legs/arms)
// whose pixels strictly match the pure chroma key color.
func CleanEnclosedPureKeyHoles(img *image.NRGBA, key color.NRGBA, tol float64) int {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if w == 0 || h == 0 {
		return 0
	}
	pureTol := math.Min(tol*0.45, 24.0)
	if pureTol < 8.0 {
		pureTol = math.Min(tol, 8.0)
	}

	visited := make([]bool, w*h)
	dirs := [4][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}}
	cleaned := 0

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			idx := y*w + x
			if visited[idx] {
				continue
			}
			c := img.NRGBAAt(x, y)
			if c.A == 0 || rgbDist(c, key) > pureTol {
				continue
			}
			// Flood-fill pure-key connected component.
			comp := []int{idx}
			visited[idx] = true
			for head := 0; head < len(comp); head++ {
				cur := comp[head]
				cx, cy := cur%w, cur/w
				for _, d := range dirs {
					nx, ny := cx+d[0], cy+d[1]
					if nx < 0 || nx >= w || ny < 0 || ny >= h {
						continue
					}
					nidx := ny*w + nx
					if visited[nidx] {
						continue
					}
					nc := img.NRGBAAt(nx, ny)
					if nc.A > 0 && rgbDist(nc, key) <= pureTol {
						visited[nidx] = true
						comp = append(comp, nidx)
					}
				}
			}
			for _, pidx := range comp {
				px, py := pidx%w, pidx/w
				img.SetNRGBA(px, py, color.NRGBA{})
				cleaned++
			}
		}
	}
	return cleaned
}

// PruneEdgeSlivers removes detached foreground connected components touching a slot cut seam
// whose area is strictly less than maxAreaFraction (typically 0.12 = 12%) of total foreground pixels.
func PruneEdgeSlivers(img *image.NRGBA, col, row, slotCols, slotRows int, maxAreaFraction float64) int {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if w == 0 || h == 0 || maxAreaFraction <= 0 {
		return 0
	}

	totalFG := 0
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if img.NRGBAAt(x, y).A > 0 {
				totalFG++
			}
		}
	}
	if totalFG == 0 {
		return 0
	}

	// Determine which edges are cut seams for this slot.
	checkLeft := col > 0 || (slotCols == 1 && slotRows == 1)
	checkRight := col < slotCols-1 || (slotCols == 1 && slotRows == 1)
	checkTop := row > 0 || (slotCols == 1 && slotRows == 1)
	checkBottom := row < slotRows-1 || (slotCols == 1 && slotRows == 1)

	type component struct {
		pixels      []int
		touchesSeam bool
	}

	visited := make([]bool, w*h)
	dirs8 := [8][2]int{
		{-1, -1}, {0, -1}, {1, -1},
		{-1, 0}, {1, 0},
		{-1, 1}, {0, 1}, {1, 1},
	}

	var comps []component
	largestIdx := -1
	largestSize := 0

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			idx := y*w + x
			if visited[idx] || img.NRGBAAt(x, y).A == 0 {
				continue
			}
			visited[idx] = true
			comp := component{pixels: []int{idx}}
			for head := 0; head < len(comp.pixels); head++ {
				cur := comp.pixels[head]
				cx, cy := cur%w, cur/w
				if (checkLeft && cx == 0) || (checkRight && cx == w-1) ||
					(checkTop && cy == 0) || (checkBottom && cy == h-1) {
					comp.touchesSeam = true
				}
				for _, d := range dirs8 {
					nx, ny := cx+d[0], cy+d[1]
					if nx < 0 || nx >= w || ny < 0 || ny >= h {
						continue
					}
					nidx := ny*w + nx
					if visited[nidx] || img.NRGBAAt(nx, ny).A == 0 {
						continue
					}
					visited[nidx] = true
					comp.pixels = append(comp.pixels, nidx)
				}
			}
			if len(comp.pixels) > largestSize {
				largestSize = len(comp.pixels)
				largestIdx = len(comps)
			}
			comps = append(comps, comp)
		}
	}

	if len(comps) <= 1 {
		return 0
	}

	pruned := 0
	for i, comp := range comps {
		if i == largestIdx || !comp.touchesSeam {
			continue
		}
		if float64(len(comp.pixels))/float64(totalFG) < maxAreaFraction {
			for _, pidx := range comp.pixels {
				px, py := pidx%w, pidx/w
				img.SetNRGBA(px, py, color.NRGBA{})
				pruned++
			}
		}
	}
	return pruned
}

// DespillOuterOutlines suppresses chroma-key color bleed on outer dark and warm outline pixels
// (opaque pixels 4-adjacent to transparency) without altering interior sprite details.
func DespillOuterOutlines(img *image.NRGBA, key color.NRGBA) int {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	if w == 0 || h == 0 {
		return 0
	}
	isMagentaKey := key.R > 180 && key.B > 180 && key.G < 80
	isGreenKey := key.G > 180 && key.R < 80 && key.B < 80

	// Snapshot original pixels so neighbor checks stay independent of in-place edits.
	orig := make([]uint8, len(img.Pix))
	copy(orig, img.Pix)
	origAt := func(x, y int) color.NRGBA {
		o := y*img.Stride + x*4
		return color.NRGBA{R: orig[o], G: orig[o+1], B: orig[o+2], A: orig[o+3]}
	}

	dirs := [4][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}}
	despilled := 0

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := origAt(x, y)
			if c.A == 0 {
				continue
			}
			// Only touch outer silhouette pixels (4-adjacent to transparency or image boundary).
			isOuter := false
			for _, d := range dirs {
				nx, ny := x+d[0], y+d[1]
				if nx < 0 || nx >= w || ny < 0 || ny >= h || origAt(nx, ny).A == 0 {
					isOuter = true
					break
				}
			}
			if !isOuter {
				continue
			}

			luma := pixelLuma(c)
			updated := c

			switch {
			case isMagentaKey:
				// Magenta spill elevates both R and B above G.
				minRB := c.R
				if c.B < minRB {
					minRB = c.B
				}
				if minRB > c.G {
					spill := int(minRB) - int(c.G)
					isDark := luma < 115
					isWarm := c.R >= c.B
					if isDark && !isWarm {
						// Dark outline contaminated with magenta/purple: neutralize excess R and B toward G.
						nr := int(c.R) - (spill*3)/4
						nb := int(c.B) - spill
						updated.R = clampUint8(nr)
						updated.B = clampUint8(nb)
					} else if isDark || isWarm {
						// Warm or dark-warm outline: strip blue magenta component back toward G, soften slight R excess.
						nb := int(c.G) + (int(c.B)-int(c.G))/5
						nr := int(c.R)
						if isDark {
							nr = int(c.R) - spill/2
						}
						updated.R = clampUint8(nr)
						updated.B = clampUint8(nb)
					}
				}
			case isGreenKey:
				maxRB := c.R
				if c.B > maxRB {
					maxRB = c.B
				}
				if c.G > maxRB && (luma < 130 || c.R >= c.B) {
					updated.G = maxRB
				}
			default:
				// Generic key despill for outer dark/warm outlines: damp excess toward key channels.
				if rgbDist(c, key) < 120 && luma < 125 {
					updated.R = clampUint8(int(c.R) - (int(key.R)-int(c.R))/6)
					updated.G = clampUint8(int(c.G) - (int(key.G)-int(c.G))/6)
					updated.B = clampUint8(int(c.B) - (int(key.B)-int(c.B))/6)
				}
			}

			if updated != c {
				img.SetNRGBA(x, y, updated)
				despilled++
			}
		}
	}
	return despilled
}

func clampUint8(v int) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

// fitCellToTarget places an extracted native-pitch cell into targetW x targetH using integer pixel coordinates
// (no resampling/blurring). When transparent foreground exists, it centers the foreground bounding box if needed
// so heads/feet are never clipped when gridW/gridH differs slightly from targetW/targetH.
func fitCellToTarget(cell *image.NRGBA, targetW, targetH int, hasTransparency bool) *image.NRGBA {
	gw, gh := cell.Bounds().Dx(), cell.Bounds().Dy()
	if gw == targetW && gh == targetH {
		return cell
	}
	dst := image.NewNRGBA(image.Rect(0, 0, targetW, targetH))

	offX := (targetW - gw) / 2
	offY := (targetH - gh) / 2

	if hasTransparency {
		minX, minY, maxX, maxY := gw, gh, -1, -1
		for y := 0; y < gh; y++ {
			for x := 0; x < gw; x++ {
				if cell.NRGBAAt(x, y).A > 0 {
					if x < minX {
						minX = x
					}
					if x > maxX {
						maxX = x
					}
					if y < minY {
						minY = y
					}
					if y > maxY {
						maxY = y
					}
				}
			}
		}
		if maxX >= minX && maxY >= minY {
			fgW := maxX - minX + 1
			fgH := maxY - minY + 1
			// Center foreground bounding box inside target cell while preserving 1:1 native pixels.
			offX = (targetW-fgW)/2 - minX
			offY = (targetH-fgH)/2 - minY
		}
	}

	for y := 0; y < gh; y++ {
		dy := y + offY
		if dy < 0 || dy >= targetH {
			continue
		}
		for x := 0; x < gw; x++ {
			dx := x + offX
			if dx < 0 || dx >= targetW {
				continue
			}
			dst.SetNRGBA(dx, dy, cell.NRGBAAt(x, y))
		}
	}
	return dst
}
