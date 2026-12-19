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

package main

import (
	"context"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"

	"github.com/danicat/game-studio/mcp/pathjail"
	"github.com/danicat/game-studio/mcp/pixel"
	"github.com/danicat/game-studio/mcp/playtest"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// PixelProcessInput defines arguments for the pixel_process MCP tool.
type PixelProcessInput struct {
	FilePath         string                   `json:"filePath" jsonschema:"Input image path (.png, .jpg, .gif) to extract, quantize, cycle, or audit"`
	BaseDir          string                   `json:"baseDir,omitempty" jsonschema:"Optional base directory for resolving relative input/output paths"`
	Extract          *bool                    `json:"extract,omitempty" jsonschema:"Enable native-pitch virtual-grid extraction (auto-enabled when pitch, targetCellW/H, or slotCols/Rows are provided)"`
	SlotCols         int                      `json:"slotCols,omitempty" jsonschema:"Optional grid column count for strict per-slot extraction (default 1)"`
	SlotRows         int                      `json:"slotRows,omitempty" jsonschema:"Optional grid row count for strict per-slot extraction (default 1)"`
	TargetCellW      int                      `json:"targetCellW,omitempty" jsonschema:"Optional target virtual pixel width per slot"`
	TargetCellH      int                      `json:"targetCellH,omitempty" jsonschema:"Optional target virtual pixel height per slot"`
	NominalPitch     float64                  `json:"nominalPitch,omitempty" jsonschema:"Optional uniform nominal virtual pixel block pitch in source pixels"`
	NominalPitchX    float64                  `json:"nominalPitchX,omitempty" jsonschema:"Optional X-axis nominal virtual pixel block pitch in source pixels"`
	NominalPitchY    float64                  `json:"nominalPitchY,omitempty" jsonschema:"Optional Y-axis nominal virtual pixel block pitch in source pixels"`
	StepX            float64                  `json:"stepX,omitempty" jsonschema:"Optional exact X pitch override (skips X autocorrelation when > 0)"`
	StepY            float64                  `json:"stepY,omitempty" jsonschema:"Optional exact Y pitch override (skips Y autocorrelation when > 0)"`
	ChromaKey        string                   `json:"chromaKey,omitempty" jsonschema:"Background chroma key: auto (default, detects #FF00FF or #00FF00), none, or explicit #RRGGBB"`
	KeyTolerance     *int                     `json:"keyTolerance,omitempty" jsonschema:"Optional Euclidean RGB distance tolerance for border-seeded BFS chroma keying (0..442, default 55)"`
	PruneEdgeSlivers *bool                    `json:"pruneEdgeSlivers,omitempty" jsonschema:"Remove small (<12% area) foreground slivers touching slot cut seams (default true when keying)"`
	DespillOutlines  *bool                    `json:"despillOutlines,omitempty" jsonschema:"Suppress chroma tint on outer dark and warm outline pixels (default true when keying)"`
	Palette          []string                 `json:"palette,omitempty" jsonschema:"Optional explicit ordered list of #RRGGBB colors to snap/quantize against"`
	MaxColors        int                      `json:"maxColors,omitempty" jsonschema:"Optional median-cut N-color budget (used when palette is omitted)"`
	RGB333           bool                     `json:"rgb333,omitempty" jsonschema:"Snap color channels to retro Mega Drive 3-bit RGB333 steps (0..7 per channel)"`
	Dither           string                   `json:"dither,omitempty" jsonschema:"Ordered dithering mode: none (default), bayer2, or bayer4"`
	DitherStrength   *float64                 `json:"ditherStrength,omitempty" jsonschema:"Ordered dithering strength from 0.0 to 1.0 (default 0.5 when dither != none)"`
	ProtectOutlines  *bool                    `json:"protectOutlines,omitempty" jsonschema:"Skip dithering on dark 1px silhouettes and small high-contrast eye clusters (default true)"`
	Cycles           []pixel.PaletteCycleSpec `json:"cycles,omitempty" jsonschema:"Optional CLUT palette-cycle specs [{name, from, to, step}] to bake animated strip/GIF"`
	CycleFrames      int                      `json:"cycleFrames,omitempty" jsonschema:"Number of frames to bake for palette cycling (0 = automatic LCM of cycle lengths)"`
	FrameDurationMs  int                      `json:"frameDurationMs,omitempty" jsonschema:"Frame duration in milliseconds for Aseprite JSON and animated GIF (default 100)"`
	Scale            int                      `json:"scale,omitempty" jsonschema:"Nearest-neighbor integer magnification scale (1..16) for preview PNG and animated GIF"`
	OutPngPath       string                   `json:"outPngPath,omitempty" jsonschema:"Optional output path to write the processed 1:1 PNG image"`
	OutStripPath     string                   `json:"outStripPath,omitempty" jsonschema:"Optional output path to write the palette-cycled horizontal PNG strip (requires cycles)"`
	OutJsonPath      string                   `json:"outJsonPath,omitempty" jsonschema:"Optional output path to write a standard Aseprite JSON manifest"`
	OutGifPath       string                   `json:"outGifPath,omitempty" jsonschema:"Optional output path to write the palette-cycled animated GIF (requires cycles)"`
	OutCycleMetaPath string                   `json:"outCycleMetaPath,omitempty" jsonschema:"Optional output path to write palette-cycle metadata JSON (requires cycles)"`
	OutPreviewPath   string                   `json:"outPreviewPath,omitempty" jsonschema:"Optional output path to write a nearest-neighbor magnified preview PNG"`
}

// PixelProcessOutput reports extracted dimensions, detected pitch, palette, Pixel Craft QA metrics,
// optional CLUT cycle metadata, and written output paths.
type PixelProcessOutput struct {
	InputPath        string               `json:"inputPath"`
	Width            int                  `json:"width"`
	Height           int                  `json:"height"`
	SlotCols         int                  `json:"slotCols"`
	SlotRows         int                  `json:"slotRows"`
	Pitch            *pixel.PitchResult   `json:"pitch,omitempty"`
	Slots            []pixel.SlotReport   `json:"slots,omitempty"`
	DetectedKey      string               `json:"detectedKey,omitempty"`
	Palette          []string             `json:"palette,omitempty"`
	ProtectedPixels  int                  `json:"protectedPixels,omitempty"`
	QA               pixel.QAReport       `json:"qa"`
	CycleMeta        *pixel.CycleMetadata `json:"cycleMeta,omitempty"`
	OutPngPath       string               `json:"outPngPath,omitempty"`
	OutStripPath     string               `json:"outStripPath,omitempty"`
	OutJsonPath      string               `json:"outJsonPath,omitempty"`
	OutGifPath       string               `json:"outGifPath,omitempty"`
	OutCycleMetaPath string               `json:"outCycleMetaPath,omitempty"`
	OutPreviewPath   string               `json:"outPreviewPath,omitempty"`
}

func makePixelProcessHandler(svc *playtest.Service) mcp.ToolHandlerFor[PixelProcessInput, PixelProcessOutput] {
	return func(ctx context.Context, req *mcp.CallToolRequest, in PixelProcessInput) (*mcp.CallToolResult, PixelProcessOutput, error) {
		if strings.TrimSpace(in.FilePath) == "" {
			return nil, PixelProcessOutput{}, fmt.Errorf("filePath is required")
		}

		// Resolve optional explicit baseDir (stateless per request).
		baseDir := strings.TrimSpace(in.BaseDir)
		if baseDir != "" {
			validBase, err := pathjail.ValidatePath(baseDir, "")
			if err != nil {
				return nil, PixelProcessOutput{}, fmt.Errorf("invalid baseDir: %w", err)
			}
			baseDir = validBase
		}

		safeIn, err := pathjail.ValidatePath(in.FilePath, baseDir)
		if err != nil {
			return nil, PixelProcessOutput{}, fmt.Errorf("invalid filePath: %w", err)
		}

		validateOut := func(raw, field string) (string, error) {
			if strings.TrimSpace(raw) == "" {
				return "", nil
			}
			p, vErr := pathjail.ValidatePath(raw, baseDir)
			if vErr != nil {
				return "", fmt.Errorf("invalid %s: %w", field, vErr)
			}
			return p, nil
		}

		outPng, err := validateOut(in.OutPngPath, "outPngPath")
		if err != nil {
			return nil, PixelProcessOutput{}, err
		}
		outStrip, err := validateOut(in.OutStripPath, "outStripPath")
		if err != nil {
			return nil, PixelProcessOutput{}, err
		}
		outJson, err := validateOut(in.OutJsonPath, "outJsonPath")
		if err != nil {
			return nil, PixelProcessOutput{}, err
		}
		outGif, err := validateOut(in.OutGifPath, "outGifPath")
		if err != nil {
			return nil, PixelProcessOutput{}, err
		}
		outCycleMeta, err := validateOut(in.OutCycleMetaPath, "outCycleMetaPath")
		if err != nil {
			return nil, PixelProcessOutput{}, err
		}
		outPreview, err := validateOut(in.OutPreviewPath, "outPreviewPath")
		if err != nil {
			return nil, PixelProcessOutput{}, err
		}

		if len(in.Cycles) == 0 && (outStrip != "" || outGif != "" || outCycleMeta != "") {
			return nil, PixelProcessOutput{}, fmt.Errorf("outStripPath, outGifPath, and outCycleMetaPath require non-empty cycles")
		}
		if in.Scale < 0 || in.Scale > 16 {
			return nil, PixelProcessOutput{}, fmt.Errorf("scale must be in 0..16 (got %d)", in.Scale)
		}

		reportToolProgress(ctx, req, 0, 3, "Loading input image for pixel processing...")

		f, err := os.Open(safeIn)
		if err != nil {
			return nil, PixelProcessOutput{}, fmt.Errorf("open input image %q: %w", safeIn, err)
		}
		decoded, _, decErr := image.Decode(f)
		_ = f.Close()
		if decErr != nil {
			return nil, PixelProcessOutput{}, fmt.Errorf("decode input image %q: %w", safeIn, decErr)
		}

		workingImg, err := pixel.ToNRGBA(decoded)
		if err != nil {
			return nil, PixelProcessOutput{}, err
		}

		slotCols := in.SlotCols
		if slotCols <= 0 {
			slotCols = 1
		}
		slotRows := in.SlotRows
		if slotRows <= 0 {
			slotRows = 1
		}

		shouldExtract := false
		if in.Extract != nil {
			shouldExtract = *in.Extract
		} else if in.NominalPitch > 0 || in.NominalPitchX > 0 || in.NominalPitchY > 0 ||
			in.StepX > 0 || in.StepY > 0 ||
			in.TargetCellW > 0 || in.TargetCellH > 0 ||
			in.SlotCols > 1 || in.SlotRows > 1 {
			shouldExtract = true
		}

		var (
			pitchResult *pixel.PitchResult
			slotReports []pixel.SlotReport
			detectedKey string
			hasKey      bool
			keyColor    color.NRGBA
			mixelScore  *float64
			cellW       int
			cellH       int
		)

		if shouldExtract {
			nomX := in.NominalPitchX
			if nomX <= 0 {
				nomX = in.NominalPitch
			}
			nomY := in.NominalPitchY
			if nomY <= 0 {
				nomY = in.NominalPitch
			}

			extOpts := pixel.ExtractOptions{
				SlotCols:      slotCols,
				SlotRows:      slotRows,
				TargetCellW:   in.TargetCellW,
				TargetCellH:   in.TargetCellH,
				NominalPitchX: nomX,
				NominalPitchY: nomY,
				StepXOverride: in.StepX,
				StepYOverride: in.StepY,
				ChromaKey:     in.ChromaKey,
			}
			if in.KeyTolerance != nil {
				extOpts.KeyTolerance = *in.KeyTolerance
				extOpts.HasKeyTolerance = true
			}
			if in.PruneEdgeSlivers != nil {
				extOpts.PruneEdgeSlivers = *in.PruneEdgeSlivers
				extOpts.HasPruneSlivers = true
			}
			if in.DespillOutlines != nil {
				extOpts.DespillOutlines = *in.DespillOutlines
				extOpts.HasDespill = true
			}

			extRes, extErr := pixel.ExtractGrid(workingImg, extOpts)
			if extErr != nil {
				return nil, PixelProcessOutput{}, fmt.Errorf("virtual-grid extraction failed: %w", extErr)
			}
			workingImg = extRes.Image
			pCopy := extRes.Pitch
			pitchResult = &pCopy
			slotReports = extRes.Slots
			detectedKey = extRes.DetectedKey
			hasKey = extRes.HasKey
			keyColor = extRes.KeyColor
			ms := extRes.MixelScore
			mixelScore = &ms
			cellW = extRes.CellW
			cellH = extRes.CellH
		} else {
			// Direct 1:1 path: optionally apply chroma key cleanup when requested or auto-detected.
			if strings.TrimSpace(in.ChromaKey) != "" {
				kc, hk, kErr := pixel.ResolveChromaKey(workingImg, in.ChromaKey)
				if kErr != nil {
					return nil, PixelProcessOutput{}, kErr
				}
				if hk {
					hasKey = true
					keyColor = kc
					detectedKey = pixel.FormatHexColor(kc)
					tol := 55
					if in.KeyTolerance != nil {
						if *in.KeyTolerance < 0 || *in.KeyTolerance > 442 {
							return nil, PixelProcessOutput{}, fmt.Errorf("keyTolerance must be in 0..442 (got %d)", *in.KeyTolerance)
						}
						tol = *in.KeyTolerance
					}
					pixel.ApplyChromaKeyBFS(workingImg, kc, float64(tol))
					pixel.CleanEnclosedPureKeyHoles(workingImg, kc, float64(tol))
					prune := true
					if in.PruneEdgeSlivers != nil {
						prune = *in.PruneEdgeSlivers
					}
					if prune {
						pixel.PruneEdgeSlivers(workingImg, 0, 0, 1, 1, 0.12)
					}
					despill := true
					if in.DespillOutlines != nil {
						despill = *in.DespillOutlines
					}
					if despill {
						pixel.DespillOuterOutlines(workingImg, kc)
					}
				}
			}
			cellW = workingImg.Bounds().Dx() / slotCols
			cellH = workingImg.Bounds().Dy() / slotRows
		}

		reportToolProgress(ctx, req, 1, 3, "Quantizing palette and running Pixel Craft QA...")

		ditherNorm := strings.TrimSpace(strings.ToLower(in.Dither))
		needQuantize := len(in.Palette) > 0 || in.MaxColors > 0 || in.RGB333 ||
			(ditherNorm != "" && ditherNorm != "none") || len(in.Cycles) > 0

		var (
			qRes            *pixel.QuantizeResult
			paletteHex      []string
			protectedPixels int
		)
		if needQuantize {
			qOpts := pixel.QuantizeOptions{
				Palette:   in.Palette,
				MaxColors: in.MaxColors,
				RGB333:    in.RGB333,
				Dither:    in.Dither,
			}
			if in.DitherStrength != nil {
				qOpts.DitherStrength = *in.DitherStrength
				qOpts.HasDitherStrength = true
			}
			if in.ProtectOutlines != nil {
				qOpts.ProtectOutlines = *in.ProtectOutlines
				qOpts.HasProtectOutlines = true
			}
			var qErr error
			qRes, qErr = pixel.Quantize(workingImg, qOpts)
			if qErr != nil {
				return nil, PixelProcessOutput{}, fmt.Errorf("palette quantization failed: %w", qErr)
			}
			workingImg = qRes.Image
			paletteHex = qRes.PaletteHex
			protectedPixels = qRes.ProtectedPixels
		}

		// Bake palette-cycle animation when cycles are specified.
		var cycleMeta *pixel.CycleMetadata
		if len(in.Cycles) > 0 {
			gifScale := in.Scale
			if gifScale <= 0 {
				gifScale = 1
			}
			stripName := "cycle_strip.png"
			if outStrip != "" {
				stripName = filepath.Base(outStrip)
			}
			bakeRes, bErr := pixel.BakePaletteCycle(qRes, pixel.CycleBakeOptions{
				Cycles:          in.Cycles,
				CycleFrames:     in.CycleFrames,
				FrameDurationMs: in.FrameDurationMs,
				StripImageName:  stripName,
				GifScale:        gifScale,
			})
			if bErr != nil {
				return nil, PixelProcessOutput{}, fmt.Errorf("palette-cycle bake failed: %w", bErr)
			}
			metaCopy := bakeRes.Metadata
			cycleMeta = &metaCopy

			if outStrip != "" {
				if err := pixel.WritePNG(outStrip, bakeRes.Strip); err != nil {
					return nil, PixelProcessOutput{}, err
				}
			}
			if outGif != "" {
				if err := pixel.WriteGIF(outGif, bakeRes.GIF); err != nil {
					return nil, PixelProcessOutput{}, err
				}
			}
			if outJson != "" {
				if err := pixel.WriteJSON(outJson, bakeRes.Manifest); err != nil {
					return nil, PixelProcessOutput{}, err
				}
			}
			if outCycleMeta != "" {
				if err := pixel.WriteJSON(outCycleMeta, bakeRes.Metadata); err != nil {
					return nil, PixelProcessOutput{}, err
				}
			}
		}

		// Run Pixel Craft QA audit on the final processed pixel image.
		auditOpts := pixel.AuditOptions{
			PrecomputedMixelScore: mixelScore,
		}
		if hasKey {
			kc := keyColor
			auditOpts.KeyColor = &kc
		}
		qaRep, qaErr := pixel.AuditPixelCraft(workingImg, auditOpts)
		if qaErr != nil {
			return nil, PixelProcessOutput{}, fmt.Errorf("pixel QA audit failed: %w", qaErr)
		}

		reportToolProgress(ctx, req, 2, 3, "Writing pixel output artifacts...")

		if outPng != "" {
			if err := pixel.WritePNG(outPng, workingImg); err != nil {
				return nil, PixelProcessOutput{}, err
			}
		}
		if outJson != "" && len(in.Cycles) == 0 {
			imgName := filepath.Base(safeIn)
			if outPng != "" {
				imgName = filepath.Base(outPng)
			}
			manifest := pixel.BuildGridManifest(imgName, cellW, cellH, slotCols, slotRows, in.FrameDurationMs)
			if err := pixel.WriteJSON(outJson, manifest); err != nil {
				return nil, PixelProcessOutput{}, err
			}
		}
		if outPreview != "" {
			prevScale := in.Scale
			if prevScale <= 0 {
				prevScale = 4
			}
			scaled, sErr := pixel.ScaleNearest(workingImg, prevScale)
			if sErr != nil {
				return nil, PixelProcessOutput{}, sErr
			}
			if err := pixel.WritePNG(outPreview, scaled); err != nil {
				return nil, PixelProcessOutput{}, err
			}
		}

		reportToolProgress(ctx, req, 3, 3, "Pixel processing complete")

		out := PixelProcessOutput{
			InputPath:        safeIn,
			Width:            workingImg.Bounds().Dx(),
			Height:           workingImg.Bounds().Dy(),
			SlotCols:         slotCols,
			SlotRows:         slotRows,
			Pitch:            pitchResult,
			Slots:            slotReports,
			DetectedKey:      detectedKey,
			Palette:          paletteHex,
			ProtectedPixels:  protectedPixels,
			QA:               qaRep,
			CycleMeta:        cycleMeta,
			OutPngPath:       outPng,
			OutStripPath:     outStrip,
			OutJsonPath:      outJson,
			OutGifPath:       outGif,
			OutCycleMetaPath: outCycleMeta,
			OutPreviewPath:   outPreview,
		}
		summary := fmt.Sprintf("Processed pixel art (%dx%d, %dx%d slots, %d opaque px)", out.Width, out.Height, out.SlotCols, out.SlotRows, out.QA.OpaquePixels)
		if out.OutPngPath != "" {
			summary += fmt.Sprintf(" -> %s", out.OutPngPath)
		} else if out.OutStripPath != "" {
			summary += fmt.Sprintf(" -> %s", out.OutStripPath)
		}
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: summary}},
		}, out, nil
	}
}
