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
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/danicat/game-studio/mcp/pathjail"
	_ "golang.org/x/image/webp"
)

const (
	maxSpriteImageDim    = 16384
	maxSpriteImagePixels = 64 * 1024 * 1024
)

// SynthReport is the structured QA and metadata report for normalized sprite sheets and Aseprite exports.
type SynthReport struct {
	Passed             bool          `json:"passed"`
	Error              string        `json:"error,omitempty"`
	Title              string        `json:"title"`
	Type               string        `json:"type"`
	Width              int           `json:"width"`
	Height             int           `json:"height"`
	SheetWidth         int           `json:"sheetWidth"`
	SheetHeight        int           `json:"sheetHeight"`
	SheetCols          int           `json:"sheetCols"`
	SheetRows          int           `json:"sheetRows"`
	Palette            string        `json:"palette"`
	TotalFrames        int           `json:"totalFrames"`
	FillRatioPct       float64       `json:"fillRatioPct"`
	OpaquePixelPct     float64       `json:"opaquePixelPct"`
	CenterOfMassX      float64       `json:"centerOfMassX"`
	CenterOfMassY      float64       `json:"centerOfMassY"`
	LuminanceSteps     int           `json:"luminanceSteps"`
	PremultipliedClean bool          `json:"premultipliedClean"`
	Tags               []CompiledTag `json:"tags"`
	Parts              []PartSummary `json:"parts"`
	PaletteColors      []string      `json:"paletteColors"`
	Issues             []string      `json:"issues"`
	PNGPath            string        `json:"pngPath,omitempty"`
	AsepritePath       string        `json:"asepritePath,omitempty"`
	GifPaths           []string      `json:"gifPaths,omitempty"`
}

// NormalizeStripInput describes one heterogeneous per-action sprite strip to stitch into a Master Atlas.
type NormalizeStripInput struct {
	Path       string `json:"path" jsonschema:"Path to the raw sprite strip PNG"`
	Cols       int    `json:"cols" jsonschema:"Grid columns in this strip"`
	Rows       int    `json:"rows" jsonschema:"Grid rows in this strip"`
	Tag        string `json:"tag,omitempty" jsonschema:"Optional animation tag name for this strip (e.g. idle, run, attack)"`
	DurationMs int    `json:"durationMs,omitempty" jsonschema:"Optional per-frame duration in milliseconds for this strip"`
	Loop       string `json:"loop,omitempty" jsonschema:"Optional loop direction (forward, reverse, pingpong)"`
}

// NormalizeOptionsInput configures AI sprite grid chroma-key normalization and alignment.
type NormalizeOptionsInput struct {
	FilePaths       []string
	Inputs          []NormalizeStripInput
	BaseDir         string
	FrameWidth      int
	FrameHeight     int
	Cols            int
	Rows            int
	Tolerance       int
	HasTolerance    bool
	ChromaKey       string
	AlphaThreshold  int
	HasAlphaThresh  bool
	PixelArt        bool
	Center          bool
	Ground          bool
	Pad             int
	HasPad          bool
	DurationMs      int
	Tags            []string
	OutPngPath      string
	OutJsonPath     string
	OutAsepritePath string
	OutPreviewPath  string
	OutGifDir       string
	GifPrefix       string
	Scale           int
}

func nonNilTags(in []CompiledTag) []CompiledTag {
	if in == nil {
		return []CompiledTag{}
	}
	return in
}

func nonNilParts(in []PartSummary) []PartSummary {
	if in == nil {
		return []PartSummary{}
	}
	return in
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func formatPaletteHexes(cols []color.RGBA, maxCount int) []string {
	if maxCount <= 0 {
		maxCount = 24
	}
	var picked []color.RGBA
	out := make([]string, 0, maxCount)
	seen := make(map[string]bool)
	for _, minDist := range []int{36, 18, 0} {
		for _, c := range cols {
			if c.A < 200 {
				continue
			}
			hex := fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B)
			if seen[hex] {
				continue
			}
			if minDist > 0 {
				tooClose := false
				for _, p := range picked {
					if colorDistManhattan(c, p) < minDist {
						tooClose = true
						break
					}
				}
				if tooClose {
					continue
				}
			}
			seen[hex] = true
			picked = append(picked, c)
			out = append(out, hex)
			if len(out) >= maxCount {
				return out
			}
		}
	}
	return out
}

func buildSynthReport(cs *CompiledSprite, valRep SpriteValidationReport, pngPath, asePath string, gifPaths []string) SynthReport {
	b := cs.SheetRGBA.Bounds()
	return SynthReport{
		Passed:             valRep.Passed,
		Title:              cs.Title,
		Type:               cs.Type,
		Width:              cs.FrameW,
		Height:             cs.FrameH,
		SheetWidth:         b.Dx(),
		SheetHeight:        b.Dy(),
		SheetCols:          cs.SheetCols,
		SheetRows:          cs.SheetRows,
		Palette:            cs.Palette,
		TotalFrames:        len(cs.Frames),
		FillRatioPct:       valRep.FillRatioPct,
		OpaquePixelPct:     valRep.OpaquePixelPct,
		CenterOfMassX:      valRep.CenterOfMassX,
		CenterOfMassY:      valRep.CenterOfMassY,
		LuminanceSteps:     valRep.LuminanceSteps,
		PremultipliedClean: valRep.PremultipliedClean,
		Tags:               nonNilTags(cs.Tags),
		Parts:              nonNilParts(cs.Parts),
		PaletteColors:      nonNilStrings(formatPaletteHexes(cs.PaletteColors, 32)),
		Issues:             nonNilStrings(valRep.Issues),
		PNGPath:            pngPath,
		AsepritePath:       asePath,
		GifPaths:           gifPaths,
	}
}

func resolveEffectiveScale(requested, fw, fh int) int {
	if requested > 0 {
		return requested
	}
	if fw >= 128 || fh >= 128 {
		return 1
	}
	if fw >= 64 || fh >= 64 {
		return 2
	}
	return 4
}

func loadImageFile(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	cfg, _, err := image.DecodeConfig(f)
	if err != nil {
		return nil, fmt.Errorf("decode image header %q: %w", path, err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxSpriteImageDim || cfg.Height > maxSpriteImageDim || int64(cfg.Width)*int64(cfg.Height) > maxSpriteImagePixels {
		return nil, fmt.Errorf("image %q dimensions %dx%d exceed maximum allowed limit (%dx%d / %d pixels)", path, cfg.Width, cfg.Height, maxSpriteImageDim, maxSpriteImageDim, maxSpriteImagePixels)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("rewind image %q: %w", path, err)
	}
	img, _, err := image.Decode(f)
	return img, err
}

// Normalize strips chroma-key backgrounds, aligns frames, and exports normalized sprite assets.
func Normalize(opts NormalizeOptionsInput) (SynthReport, error) {
	if len(opts.Inputs) == 0 && len(opts.FilePaths) == 0 {
		return SynthReport{}, fmt.Errorf("missing input raw sprite sheet image path(s) or inputs manifest")
	}

	baseDir := strings.TrimSpace(opts.BaseDir)
	if baseDir != "" {
		var err error
		baseDir, err = pathjail.ValidatePath(baseDir, "")
		if err != nil {
			return SynthReport{}, fmt.Errorf("baseDir %q: %w", opts.BaseDir, err)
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
	safeOutPng, err := validateOptOut(opts.OutPngPath, "outPngPath")
	if err != nil {
		return SynthReport{}, err
	}
	safeOutJson, err := validateOptOut(opts.OutJsonPath, "outJsonPath")
	if err != nil {
		return SynthReport{}, err
	}
	safeOutAse, err := validateOptOut(opts.OutAsepritePath, "outAsepritePath")
	if err != nil {
		return SynthReport{}, err
	}
	safeOutPreview, err := validateOptOut(opts.OutPreviewPath, "outPreviewPath")
	if err != nil {
		return SynthReport{}, err
	}
	safeOutGifDir, err := validateOptOut(opts.OutGifDir, "outGifDir")
	if err != nil {
		return SynthReport{}, err
	}
	if _, err := pathjail.SafeFilenamePrefix(opts.GifPrefix); err != nil {
		return SynthReport{}, err
	}

	durMs := opts.DurationMs
	if durMs <= 0 {
		durMs = 100
	}
	var parsedTags []CompiledTag
	for _, ts := range opts.Tags {
		ct, err := ParseNormalizeTagFlag(ts, durMs)
		if err != nil {
			return SynthReport{}, fmt.Errorf("parse tag %q: %w", ts, err)
		}
		parsedTags = append(parsedTags, ct)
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
			safeIn, err := pathjail.ValidatePath(inp.Path, baseDir)
			if err != nil {
				return SynthReport{}, fmt.Errorf("inputs[%d].path %q: %w", i, inp.Path, err)
			}
			img, err := loadImageFile(safeIn)
			if err != nil {
				return SynthReport{}, fmt.Errorf("read image %q: %w", safeIn, err)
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
		if safeOutPng != "" {
			stem = strings.TrimSuffix(filepath.Base(safeOutPng), filepath.Ext(safeOutPng))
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
			safeIn, err := pathjail.ValidatePath(p, baseDir)
			if err != nil {
				return SynthReport{}, fmt.Errorf("filePaths[%d] %q: %w", i, p, err)
			}
			img, err := loadImageFile(safeIn)
			if err != nil {
				return SynthReport{}, fmt.Errorf("read image %q: %w", safeIn, err)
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
		return SynthReport{}, err
	}

	effScale := resolveEffectiveScale(opts.Scale, cs.FrameW, cs.FrameH)
	if safeOutPng != "" || safeOutJson != "" {
		if err := ExportPNGSheet(safeOutPng, safeOutJson, cs); err != nil {
			return SynthReport{}, err
		}
	}

	if safeOutAse != "" {
		if err := ExportAseprite(safeOutAse, cs); err != nil {
			return SynthReport{}, err
		}
	}
	if safeOutPreview != "" {
		if err := ExportPreviewPNG(safeOutPreview, effScale, cs); err != nil {
			return SynthReport{}, err
		}
	}
	var gifPaths []string
	if safeOutGifDir != "" {
		prefix := opts.GifPrefix
		if prefix == "" {
			prefix = stem
		}
		gifPaths, err = ExportTagGIFs(safeOutGifDir, prefix, effScale, cs)
		if err != nil {
			return SynthReport{}, err
		}
	}

	valRep := ValidateSprite(cs)
	return buildSynthReport(cs, valRep, safeOutPng, safeOutAse, gifPaths), nil
}
