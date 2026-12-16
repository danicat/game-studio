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
	"image/draw"
	"os"
	"path/filepath"
	"strings"

	"github.com/danicat/agy-game-studio/mcp/pathjail"
)

// NormalizeExtendedOptions extends NormalizeOptionsInput with optional core-band stabilization,
// honest Gait QC measurement, and auto-mirrored multi-direction sheet assembly.
type NormalizeExtendedOptions struct {
	NormalizeOptionsInput
	Stabilize       bool
	LockHead        bool
	HeadRatio       float64
	GaitQC          bool
	Perspective     string
	DirectionStrips map[string]string
}

// NormalizeExtendedResult bundles the standard SynthReport with optional Gait QC,
// stabilization shifts, and multi-direction auto-mirroring metadata.
type NormalizeExtendedResult struct {
	Report          SynthReport
	GaitQC          *GaitQCReport
	StabilizeResult *StabilizeResult
	Directions      []string
	MirroredFrom    map[string]string
}

type validatedNormalizeOutputs struct {
	baseDir    string
	outPng     string
	outJson    string
	outSprite  string
	outAse     string
	outPreview string
	outGifDir  string
}

func validateNormalizeOutputs(opts NormalizeOptionsInput) (validatedNormalizeOutputs, error) {
	baseDir := strings.TrimSpace(opts.BaseDir)
	if baseDir != "" {
		var err error
		baseDir, err = pathjail.ValidatePath(baseDir, "")
		if err != nil {
			return validatedNormalizeOutputs{}, fmt.Errorf("baseDir %q: %w", opts.BaseDir, err)
		}
	}

	validateOptOut := func(p, label string) (string, error) {
		if strings.TrimSpace(p) == "" {
			return "", nil
		}
		res, vErr := pathjail.ValidatePath(p, baseDir)
		if vErr != nil {
			return "", fmt.Errorf("%s %q: %w", label, p, vErr)
		}
		return res, nil
	}

	outPng, err := validateOptOut(opts.OutPngPath, "outPngPath")
	if err != nil {
		return validatedNormalizeOutputs{}, err
	}
	outJson, err := validateOptOut(opts.OutJsonPath, "outJsonPath")
	if err != nil {
		return validatedNormalizeOutputs{}, err
	}
	outSprite, err := validateOptOut(opts.OutSpritePath, "outSpritePath")
	if err != nil {
		return validatedNormalizeOutputs{}, err
	}
	outAse, err := validateOptOut(opts.OutAsepritePath, "outAsepritePath")
	if err != nil {
		return validatedNormalizeOutputs{}, err
	}
	outPreview, err := validateOptOut(opts.OutPreviewPath, "outPreviewPath")
	if err != nil {
		return validatedNormalizeOutputs{}, err
	}
	outGifDir, err := validateOptOut(opts.OutGifDir, "outGifDir")
	if err != nil {
		return validatedNormalizeOutputs{}, err
	}
	if _, err := pathjail.SafeFilenamePrefix(opts.GifPrefix); err != nil {
		return validatedNormalizeOutputs{}, err
	}

	return validatedNormalizeOutputs{
		baseDir:    baseDir,
		outPng:     outPng,
		outJson:    outJson,
		outSprite:  outSprite,
		outAse:     outAse,
		outPreview: outPreview,
		outGifDir:  outGifDir,
	}, nil
}

func exportCompiledSpriteOutputs(cs *CompiledSprite, stem string, opts NormalizeOptionsInput, outs validatedNormalizeOutputs) (SynthReport, error) {
	effScale := resolveEffectiveScale(opts.Scale, cs.FrameW, cs.FrameH)
	if outs.outPng != "" || outs.outJson != "" {
		if err := ExportPNGSheet(outs.outPng, outs.outJson, cs); err != nil {
			return SynthReport{}, err
		}
	}

	spriteOutPath := outs.outSprite
	if spriteOutPath == "" && outs.outPng != "" && !strings.HasPrefix(filepath.Clean(outs.outPng), filepath.Clean(os.TempDir())) {
		ext := filepath.Ext(outs.outPng)
		spriteOutPath = strings.TrimSuffix(outs.outPng, ext) + ".sprite"
	}
	if spriteOutPath != "" && outs.outPng != "" {
		if err := ExportSpriteContainer(spriteOutPath, filepath.Base(outs.outPng), cs); err != nil {
			return SynthReport{}, err
		}
	}
	if outs.outAse != "" {
		if err := ExportAseprite(outs.outAse, cs); err != nil {
			return SynthReport{}, err
		}
	}
	if outs.outPreview != "" {
		if err := ExportPreviewPNG(outs.outPreview, effScale, cs); err != nil {
			return SynthReport{}, err
		}
	}
	var gifPaths []string
	if outs.outGifDir != "" {
		prefix := opts.GifPrefix
		if prefix == "" {
			prefix = stem
		}
		var err error
		gifPaths, err = ExportTagGIFs(outs.outGifDir, prefix, effScale, cs)
		if err != nil {
			return SynthReport{}, err
		}
	}

	valRep := ValidateSprite(cs)
	return buildSynthReport(cs, valRep, outs.outPng, outs.outAse, gifPaths), nil
}

func resliceCompiledSpriteFrames(cs *CompiledSprite, sheet *image.RGBA) {
	premul := toPremultipliedRGBA(sheet)
	cs.SheetRGBA = premul
	frames := make([]*image.RGBA, 0, cs.SheetCols*cs.SheetRows)
	for r := 0; r < cs.SheetRows; r++ {
		for c := 0; c < cs.SheetCols; c++ {
			cell := image.NewRGBA(image.Rect(0, 0, cs.FrameW, cs.FrameH))
			draw.Draw(cell, cell.Bounds(), premul, image.Pt(c*cs.FrameW, r*cs.FrameH), draw.Src)
			frames = append(frames, cell)
		}
	}
	if len(cs.Frames) > 0 && len(cs.Frames) < len(frames) {
		frames = frames[:len(cs.Frames)]
	}
	cs.Frames = frames
	cs.PaletteColors = collectUniqueColors(premul)
}

// AggregateGaitQC combines per-direction GaitQCReports into a single honest summary report
// preserving worst-case drift metrics and direction-prefixed issue descriptions.
func AggregateGaitQC(order []string, perDir map[string]GaitQCReport) GaitQCReport {
	if len(order) == 1 {
		if rep, ok := perDir[order[0]]; ok {
			return rep
		}
	}
	agg := GaitQCReport{
		Passed: true,
		Issues: []string{},
	}
	firstFoot := true
	for _, dir := range order {
		rep, ok := perDir[dir]
		if !ok {
			continue
		}
		agg.FrameCount += rep.FrameCount
		if rep.HeadPixelBoilPct > agg.HeadPixelBoilPct {
			agg.HeadPixelBoilPct = rep.HeadPixelBoilPct
		}
		if rep.HatTipWobblePx > agg.HatTipWobblePx {
			agg.HatTipWobblePx = rep.HatTipWobblePx
		}
		if rep.HeadWidthJitterPx > agg.HeadWidthJitterPx {
			agg.HeadWidthJitterPx = rep.HeadWidthJitterPx
		}
		if rep.TorsoCxWobblePx > agg.TorsoCxWobblePx {
			agg.TorsoCxWobblePx = rep.TorsoCxWobblePx
		}
		if rep.NeckShearSpanPx > agg.NeckShearSpanPx {
			agg.NeckShearSpanPx = rep.NeckShearSpanPx
		}
		if rep.FloatingFootAlert {
			agg.FloatingFootAlert = true
		}
		if rep.MinFootSpanPx > 0 && (firstFoot || rep.MinFootSpanPx < agg.MinFootSpanPx) {
			agg.MinFootSpanPx = rep.MinFootSpanPx
			firstFoot = false
		}
		if rep.BobSpanPx > agg.BobSpanPx {
			agg.BobSpanPx = rep.BobSpanPx
		}
		agg.ClipFrames += rep.ClipFrames
		agg.EmptyFrames += rep.EmptyFrames
		if !rep.Passed {
			agg.Passed = false
		}
		for _, iss := range rep.Issues {
			agg.Issues = append(agg.Issues, fmt.Sprintf("[%s] %s", dir, iss))
		}
	}
	if len(agg.Issues) > 0 {
		agg.Passed = false
	}
	return agg
}

func inferDirectionStripCellSize(firstImg image.Image, reqW, reqH, reqCols int) (int, int, error) {
	if reqW > 0 && reqH > 0 {
		return reqW, reqH, nil
	}
	if (reqW > 0) != (reqH > 0) {
		return 0, 0, fmt.Errorf("frameWidth and frameHeight must both be positive when specifying explicit cell dimensions (got %dx%d)", reqW, reqH)
	}
	b := firstImg.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return 0, 0, fmt.Errorf("invalid direction strip dimensions %dx%d", w, h)
	}
	if reqCols > 0 {
		if w%reqCols != 0 {
			return 0, 0, fmt.Errorf("direction strip width %d is not evenly divisible by cols %d", w, reqCols)
		}
		return w / reqCols, h, nil
	}
	if w >= h && w%h == 0 {
		return h, h, nil
	}
	return 0, 0, fmt.Errorf("cannot infer square frame dimensions from %dx%d direction strip: specify frameWidth and frameHeight (or cols)", w, h)
}

// NormalizeExtended runs sprite normalization with optional multi-direction auto-mirroring
// (direction_strips + perspective), 2D core-band stabilization (stabilize + lock_head),
// and honest Gait QC reporting (gait_qc + head_ratio).
func NormalizeExtended(opts NormalizeExtendedOptions) (NormalizeExtendedResult, error) {
	if opts.HeadRatio < 0 || opts.HeadRatio >= 1.0 {
		return NormalizeExtendedResult{}, fmt.Errorf("invalid head_ratio %.3f: expected value in [0, 1)", opts.HeadRatio)
	}

	hasDirStrips := len(opts.DirectionStrips) > 0
	hasPersp := strings.TrimSpace(opts.Perspective) != ""

	// Fast path: unchanged standard Normalize when no extended features are requested.
	if !hasDirStrips && !hasPersp && !opts.Stabilize && !opts.GaitQC {
		rep, err := Normalize(opts.NormalizeOptionsInput)
		if err != nil {
			return NormalizeExtendedResult{}, err
		}
		return NormalizeExtendedResult{Report: rep}, nil
	}

	outs, err := validateNormalizeOutputs(opts.NormalizeOptionsInput)
	if err != nil {
		return NormalizeExtendedResult{}, err
	}

	durMs := opts.DurationMs
	if durMs <= 0 {
		durMs = 100
	}
	var parsedTags []CompiledTag
	for _, ts := range opts.Tags {
		ct, tagErr := ParseNormalizeTagFlag(ts, durMs)
		if tagErr != nil {
			return NormalizeExtendedResult{}, fmt.Errorf("parse tag %q: %w", ts, tagErr)
		}
		parsedTags = append(parsedTags, ct)
	}

	// Branch 1: Auto-mirrored multi-direction sheet assembly (direction_strips + perspective).
	if hasDirStrips || hasPersp {
		if !hasPersp {
			return NormalizeExtendedResult{}, fmt.Errorf("perspective is required when direction_strips is provided (expected one of side2, topdown4, iso8, action2, action4)")
		}
		if !hasDirStrips {
			return NormalizeExtendedResult{}, fmt.Errorf("direction_strips is required when perspective is provided")
		}
		perspKey := strings.ToLower(strings.TrimSpace(opts.Perspective))
		spec, ok := mirrorPerspectives[perspKey]
		if !ok {
			return NormalizeExtendedResult{}, fmt.Errorf("unknown perspective %q: expected one of side2, topdown4, iso8, action2, action4", opts.Perspective)
		}

		dirImages := make(map[string]image.Image, len(opts.DirectionStrips))
		var firstStripPath string
		for rawDir, rawPath := range opts.DirectionStrips {
			dirKey := strings.ToUpper(strings.TrimSpace(rawDir))
			if dirKey == "" {
				return NormalizeExtendedResult{}, fmt.Errorf("direction_strips contains an empty direction key")
			}
			if _, dup := dirImages[dirKey]; dup {
				return NormalizeExtendedResult{}, fmt.Errorf("direction_strips contains duplicate direction key %q", dirKey)
			}
			safePath, pErr := pathjail.ValidatePath(rawPath, outs.baseDir)
			if pErr != nil {
				return NormalizeExtendedResult{}, fmt.Errorf("direction_strips[%q] path %q: %w", rawDir, rawPath, pErr)
			}
			img, dErr := loadImageFile(safePath)
			if dErr != nil {
				return NormalizeExtendedResult{}, fmt.Errorf("decode direction_strips[%q] (%q): %w", rawDir, safePath, dErr)
			}
			dirImages[dirKey] = img
			if firstStripPath == "" {
				firstStripPath = safePath
			}
		}

		firstCanon := dirImages[spec.canonical[0]]
		if firstCanon == nil {
			return NormalizeExtendedResult{}, fmt.Errorf("missing canonical direction %q for perspective %q (required: [%s])", spec.canonical[0], perspKey, strings.Join(spec.canonical, ", "))
		}
		cellW, cellH, err := inferDirectionStripCellSize(firstCanon, opts.FrameWidth, opts.FrameHeight, opts.Cols)
		if err != nil {
			return NormalizeExtendedResult{}, err
		}

		// Optionally stabilize each canonical direction strip before mirroring so mirrored rows stay aligned.
		var stabResult *StabilizeResult
		if opts.Stabilize {
			beforeMap := make(map[string]GaitQCReport, len(spec.canonical))
			afterMap := make(map[string]GaitQCReport, len(spec.canonical))
			var allShifts []image.Point
			neckPinchY := 0
			for idx, cDir := range spec.canonical {
				stripImg, exists := dirImages[cDir]
				if !exists {
					return NormalizeExtendedResult{}, fmt.Errorf("missing canonical direction %q for perspective %q (required: [%s])", cDir, perspKey, strings.Join(spec.canonical, ", "))
				}
				stabImg, res, sErr := StabilizeStrip(stripImg, cellW, cellH, StabilizeOptions{
					LockHead:  opts.LockHead,
					HeadRatio: opts.HeadRatio,
				})
				if sErr != nil {
					return NormalizeExtendedResult{}, fmt.Errorf("stabilize direction %q: %w", cDir, sErr)
				}
				dirImages[cDir] = stabImg
				beforeMap[cDir] = res.BeforeQC
				afterMap[cDir] = res.AfterQC
				allShifts = append(allShifts, res.Shifts...)
				if idx == 0 {
					neckPinchY = res.NeckPinchY
				}
			}
			stabResult = &StabilizeResult{
				Shifts:     allShifts,
				NeckPinchY: neckPinchY,
				BeforeQC:   AggregateGaitQC(spec.canonical, beforeMap),
				AfterQC:    AggregateGaitQC(spec.canonical, afterMap),
			}
		}

		assembled, err := AssembleMirroredSheet(perspKey, cellW, cellH, dirImages)
		if err != nil {
			return NormalizeExtendedResult{}, err
		}

		stem := perspKey + "_sheet"
		if outs.outPng != "" {
			stem = strings.TrimSuffix(filepath.Base(outs.outPng), filepath.Ext(outs.outPng))
		} else if firstStripPath != "" {
			stem = strings.TrimSuffix(filepath.Base(firstStripPath), filepath.Ext(firstStripPath))
		}

		tags := make([]CompiledTag, len(assembled.FrameTags))
		copy(tags, assembled.FrameTags)
		for i := range tags {
			tags[i].DurationMs = durMs
		}
		if len(parsedTags) > 0 {
			tags = parsedTags
		}

		totalFrames := assembled.Cols * assembled.Rows
		durations := make([]int, totalFrames)
		for i := range durations {
			durations[i] = durMs
		}

		cs := &CompiledSprite{
			Title:          stem,
			Type:           "sprite",
			FrameW:         assembled.FrameWidth,
			FrameH:         assembled.FrameHeight,
			Palette:        "custom",
			FrameDurations: durations,
			Tags:           tags,
			SheetCols:      assembled.Cols,
			SheetRows:      assembled.Rows,
		}
		resliceCompiledSpriteFrames(cs, assembled.Sheet)

		rep, err := exportCompiledSpriteOutputs(cs, stem, opts.NormalizeOptionsInput, outs)
		if err != nil {
			return NormalizeExtendedResult{}, err
		}

		var gaitQC *GaitQCReport
		if opts.GaitQC || opts.Stabilize {
			rowQCs := make(map[string]GaitQCReport, len(assembled.RowOrder))
			for rowIdx, dir := range assembled.RowOrder {
				rowRect := image.Rect(0, rowIdx*cellH, assembled.Cols*cellW, (rowIdx+1)*cellH)
				rowStrip := image.NewRGBA(image.Rect(0, 0, rowRect.Dx(), rowRect.Dy()))
				draw.Draw(rowStrip, rowStrip.Bounds(), assembled.Sheet, rowRect.Min, draw.Src)
				qc, qErr := MeasureGaitQC(rowStrip, cellW, cellH, opts.HeadRatio)
				if qErr != nil {
					return NormalizeExtendedResult{}, fmt.Errorf("measure gait QC for direction %q: %w", dir, qErr)
				}
				rowQCs[dir] = qc
			}
			agg := AggregateGaitQC(assembled.RowOrder, rowQCs)
			gaitQC = &agg
		}

		mirroredFrom := make(map[string]string, len(spec.mirrorOf))
		for k, v := range spec.mirrorOf {
			mirroredFrom[k] = v
		}

		return NormalizeExtendedResult{
			Report:          rep,
			GaitQC:          gaitQC,
			StabilizeResult: stabResult,
			Directions:      append([]string(nil), assembled.RowOrder...),
			MirroredFrom:    mirroredFrom,
		}, nil
	}

	// Branch 2: Standard normalization + stabilize and/or gait_qc.
	if len(opts.Inputs) == 0 && len(opts.FilePaths) == 0 {
		return NormalizeExtendedResult{}, fmt.Errorf("missing input raw sprite sheet image path(s), inputs manifest, or direction_strips")
	}

	tol := 18
	if opts.HasTolerance {
		tol = max(0, min(opts.Tolerance, 255))
	}
	pad := 2
	if opts.HasPad {
		pad = max(0, opts.Pad)
	}
	alphaThresh := uint8(8)
	hasAlphaThresh := false
	if opts.HasAlphaThresh {
		alphaThresh = uint8(max(0, min(254, opts.AlphaThreshold)))
		hasAlphaThresh = true
	}

	var cs *CompiledSprite
	var stem string

	if len(opts.Inputs) > 0 {
		strips := make([]NormalizeStripSource, 0, len(opts.Inputs))
		for i, inp := range opts.Inputs {
			safeIn, pErr := pathjail.ValidatePath(inp.Path, outs.baseDir)
			if pErr != nil {
				return NormalizeExtendedResult{}, fmt.Errorf("inputs[%d].path %q: %w", i, inp.Path, pErr)
			}
			img, dErr := loadImageFile(safeIn)
			if dErr != nil {
				return NormalizeExtendedResult{}, fmt.Errorf("read image %q: %w", safeIn, dErr)
			}
			if i == 0 {
				stem = strings.TrimSuffix(filepath.Base(safeIn), filepath.Ext(safeIn))
			}
			strips = append(strips, NormalizeStripSource{
				Image:      img,
				Cols:       inp.Cols,
				Rows:       inp.Rows,
				Tag:        inp.Tag,
				DurationMs: inp.DurationMs,
				Loop:       inp.Loop,
			})
		}
		if outs.outPng != "" {
			stem = strings.TrimSuffix(filepath.Base(outs.outPng), filepath.Ext(outs.outPng))
		}
		cs, err = NormalizeStripSheets(strips, NormalizeOptions{
			Title:           stem,
			FrameWidth:      opts.FrameWidth,
			FrameHeight:     opts.FrameHeight,
			ColorTolerance:  uint8(tol),
			ChromaKey:       opts.ChromaKey,
			AlphaThreshold:  alphaThresh,
			HasAlphaThresh:  hasAlphaThresh,
			PixelArt:        opts.PixelArt,
			AutoCenterX:     opts.Center,
			GroundBottom:    opts.Ground,
			BottomPadding:   pad,
			DefaultDuration: durMs,
			Tags:            parsedTags,
		})
	} else {
		srcImgs := make([]image.Image, 0, len(opts.FilePaths))
		for i, p := range opts.FilePaths {
			safeIn, pErr := pathjail.ValidatePath(p, outs.baseDir)
			if pErr != nil {
				return NormalizeExtendedResult{}, fmt.Errorf("filePaths[%d] %q: %w", i, p, pErr)
			}
			img, dErr := loadImageFile(safeIn)
			if dErr != nil {
				return NormalizeExtendedResult{}, fmt.Errorf("read image %q: %w", safeIn, dErr)
			}
			if i == 0 {
				stem = strings.TrimSuffix(filepath.Base(safeIn), filepath.Ext(safeIn))
			}
			srcImgs = append(srcImgs, img)
		}

		fw, fh := opts.FrameWidth, opts.FrameHeight
		if opts.Cols <= 0 && opts.Rows <= 0 {
			if fw <= 0 {
				fw = 32
			}
			if fh <= 0 {
				fh = 32
			}
		}

		cs, err = NormalizeMultiSpriteSheets(srcImgs, NormalizeOptions{
			Title:           stem,
			FrameWidth:      fw,
			FrameHeight:     fh,
			GridCols:        opts.Cols,
			GridRows:        opts.Rows,
			ColorTolerance:  uint8(tol),
			ChromaKey:       opts.ChromaKey,
			AlphaThreshold:  alphaThresh,
			HasAlphaThresh:  hasAlphaThresh,
			PixelArt:        opts.PixelArt,
			AutoCenterX:     opts.Center,
			GroundBottom:    opts.Ground,
			BottomPadding:   pad,
			DefaultDuration: durMs,
			Tags:            parsedTags,
		})
	}
	if err != nil {
		return NormalizeExtendedResult{}, err
	}

	var stabResult *StabilizeResult
	var gaitQC *GaitQCReport

	if opts.Stabilize {
		stabImg, res, sErr := StabilizeStrip(cs.SheetRGBA, cs.FrameW, cs.FrameH, StabilizeOptions{
			LockHead:  opts.LockHead,
			HeadRatio: opts.HeadRatio,
		})
		if sErr != nil {
			return NormalizeExtendedResult{}, fmt.Errorf("stabilize strip: %w", sErr)
		}
		resliceCompiledSpriteFrames(cs, stabImg)
		stabResult = &res
		after := res.AfterQC
		gaitQC = &after
	} else if opts.GaitQC {
		qc, qErr := MeasureGaitQC(cs.SheetRGBA, cs.FrameW, cs.FrameH, opts.HeadRatio)
		if qErr != nil {
			return NormalizeExtendedResult{}, fmt.Errorf("measure gait QC: %w", qErr)
		}
		gaitQC = &qc
	}

	rep, err := exportCompiledSpriteOutputs(cs, stem, opts.NormalizeOptionsInput, outs)
	if err != nil {
		return NormalizeExtendedResult{}, err
	}

	return NormalizeExtendedResult{
		Report:          rep,
		GaitQC:          gaitQC,
		StabilizeResult: stabResult,
	}, nil
}
