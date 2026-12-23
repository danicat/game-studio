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
	"math"
	"strings"
)

// PremultiplyRGBA converts straight 8-bit R, G, B, A channels into an
// Ebitengine-compliant premultiplied color.RGBA where R, G, B <= A.
func PremultiplyRGBA(r, g, b, a uint8) color.RGBA {
	if a == 0 {
		return color.RGBA{0, 0, 0, 0}
	}
	if a == 255 {
		return color.RGBA{R: r, G: g, B: b, A: 255}
	}
	af := uint16(a)
	return color.RGBA{
		R: uint8((uint16(r)*af + 127) / 255),
		G: uint8((uint16(g)*af + 127) / 255),
		B: uint8((uint16(b)*af + 127) / 255),
		A: a,
	}
}

// ValidatePremultipliedRGBA checks that every pixel in an *image.RGBA buffer
// obeys Ebitengine's premultiplied alpha invariant (R <= A, G <= A, B <= A).
func ValidatePremultipliedRGBA(img *image.RGBA) error {
	if img == nil {
		return fmt.Errorf("validate premultiplied RGBA: image is nil")
	}
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			if c.R > c.A || c.G > c.A || c.B > c.A {
				return fmt.Errorf("invalid un-premultiplied pixel at (%d, %d): RGBA(%d, %d, %d, %d) violates R,G,B <= A",
					x, y, c.R, c.G, c.B, c.A)
			}
		}
	}
	return nil
}

// FormatHexColor formats a color.RGBA as "#RRGGBB".
func FormatHexColor(c color.RGBA) string {
	return fmt.Sprintf("#%02X%02X%02X", c.R, c.G, c.B)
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

// FormatLoopMode returns a canonical animation loop mode string.
func FormatLoopMode(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "reverse":
		return "reverse"
	case "pingpong", "ping-pong":
		return "pingpong"
	default:
		return "forward"
	}
}

// CompiledTag describes an animation tag's frame range and metadata in a CompiledSprite.
// Uses standard Aseprite JSON field names (from, to, direction).
type CompiledTag struct {
	Name          string `json:"name"`
	FromFrame     int    `json:"from"`
	LoopFromFrame int    `json:"loopFromFrame,omitempty"`
	ToFrame       int    `json:"to"`
	Frames        int    `json:"frames"`
	DurationMs    int    `json:"durationMs"`
	Loop          string `json:"direction"`
}

// PartSummary describes optional sprite part metadata for JSON reporting.
type PartSummary struct {
	Name           string `json:"name"`
	Ramp           string `json:"ramp"`
	Z              int    `json:"z"`
	PrimitiveCount int    `json:"primitiveCount"`
}

// CompiledSprite holds packed sprite frames, sheet pixels, and animation tags.
type CompiledSprite struct {
	Title          string
	Type           string
	FrameW         int
	FrameH         int
	Palette        string
	Frames         []*image.RGBA
	FrameDurations []int
	Tags           []CompiledTag
	Parts          []PartSummary
	PaletteColors  []color.RGBA
	SheetRGBA      *image.RGBA
	SheetCols      int
	SheetRows      int
}

func collectUniqueColors(img *image.RGBA) []color.RGBA {
	seen := make(map[color.RGBA]bool)
	var out []color.RGBA
	trans := color.RGBA{0, 0, 0, 0}
	seen[trans] = true
	out = append(out, trans)

	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			if !seen[c] {
				seen[c] = true
				out = append(out, c)
			}
		}
	}
	return out
}

// SpriteValidationReport summarizes automated visual QA checks for a CompiledSprite.
type SpriteValidationReport struct {
	Passed             bool     `json:"passed"`
	PremultipliedClean bool     `json:"premultipliedClean"`
	FillRatioPct       float64  `json:"fillRatioPct"`
	OpaquePixelPct     float64  `json:"opaquePixelPct"`
	CenterOfMassX      float64  `json:"centerOfMassX"`
	CenterOfMassY      float64  `json:"centerOfMassY"`
	LuminanceSteps     int      `json:"luminanceSteps"`
	ClippedEdges       int      `json:"clippedEdges"`
	Issues             []string `json:"issues"`
}

// ValidateSprite performs automated visual QA checks on a CompiledSprite:
// 1. Premultiplied alpha invariant (R, G, B <= A) across all frames and SheetRGBA
// 2. Frame fill ratio (bounding box area / frame area in 8%..92% for sprites or 50%..100% for tilesets)
// 3. Center-of-mass / pivot stability across frames
// 4. Silhouette contrast (>= 3 distinct luminance levels)
// 5. Animation tag integrity
func ValidateSprite(cs *CompiledSprite) SpriteValidationReport {
	rep := SpriteValidationReport{
		Passed:             true,
		PremultipliedClean: true,
		Issues:             []string{},
	}
	if cs == nil || len(cs.Frames) == 0 || cs.SheetRGBA == nil {
		rep.Passed = false
		rep.PremultipliedClean = false
		rep.Issues = append(rep.Issues, "compiled sprite has no frames or nil SheetRGBA")
		return rep
	}

	if err := ValidatePremultipliedRGBA(cs.SheetRGBA); err != nil {
		rep.Passed = false
		rep.PremultipliedClean = false
		rep.Issues = append(rep.Issues, err.Error())
	}

	w, h := cs.FrameW, cs.FrameH
	frameArea := float64(w * h)
	if frameArea <= 0 {
		rep.Passed = false
		rep.Issues = append(rep.Issues, "invalid frame dimensions")
		return rep
	}

	var sumBBoxRatio, sumOpaqueRatio float64
	var sumComX, sumComY float64
	validComFrames := 0
	lumBuckets := make(map[int]bool)

	for fIdx, fr := range cs.Frames {
		if err := ValidatePremultipliedRGBA(fr); err != nil && rep.PremultipliedClean {
			rep.Passed = false
			rep.PremultipliedClean = false
			rep.Issues = append(rep.Issues, fmt.Sprintf("frame %d: %v", fIdx, err))
		}

		minX, minY := w, h
		maxX, maxY := -1, -1
		opaqueCount := 0
		var wx, wy float64

		for y := range h {
			for x := range w {
				c := fr.RGBAAt(x, y)
				if c.A > 0 {
					opaqueCount++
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
					wx += float64(x) + 0.5
					wy += float64(y) + 0.5

					lum := int((0.299*float64(c.R) + 0.587*float64(c.G) + 0.114*float64(c.B)) / 16.0)
					lumBuckets[lum] = true
				}
			}
		}

		if opaqueCount == 0 {
			rep.Passed = false
			rep.Issues = append(rep.Issues, fmt.Sprintf("frame %d is completely empty (0 opaque pixels)", fIdx))
			continue
		}

		bboxW := float64(maxX - minX + 1)
		bboxH := float64(maxY - minY + 1)
		sumBBoxRatio += (bboxW * bboxH) / frameArea
		sumOpaqueRatio += float64(opaqueCount) / frameArea

		sumComX += wx / float64(opaqueCount)
		sumComY += wy / float64(opaqueCount)
		validComFrames++
	}

	nFrames := float64(len(cs.Frames))
	rep.FillRatioPct = math.Round((sumBBoxRatio/nFrames)*10000.0) / 100.0
	rep.OpaquePixelPct = math.Round((sumOpaqueRatio/nFrames)*10000.0) / 100.0
	if validComFrames > 0 {
		rep.CenterOfMassX = math.Round((sumComX/float64(validComFrames))*100.0) / 100.0
		rep.CenterOfMassY = math.Round((sumComY/float64(validComFrames))*100.0) / 100.0
	}
	rep.LuminanceSteps = len(lumBuckets)

	if cs.Type == "tileset" {
		if rep.FillRatioPct < 50.0 {
			rep.Passed = false
			rep.Issues = append(rep.Issues, fmt.Sprintf("tileset fill ratio %.1f%% is below minimum 50.0%%", rep.FillRatioPct))
		}
	} else {
		if rep.FillRatioPct < 8.0 || rep.FillRatioPct > 92.0 {
			rep.Passed = false
			rep.Issues = append(rep.Issues, fmt.Sprintf("sprite bounding-box fill ratio %.1f%% is outside target range [8.0%%, 92.0%%]", rep.FillRatioPct))
		}
		if validComFrames > 0 {
			minComX := float64(w) * 0.18
			maxComX := float64(w) * 0.82
			if rep.CenterOfMassX < minComX || rep.CenterOfMassX > maxComX {
				rep.Passed = false
				rep.Issues = append(rep.Issues, fmt.Sprintf("horizontal center of mass %.2f is severely off-center for frame width %d (expected %.1f..%.1f)",
					rep.CenterOfMassX, w, minComX, maxComX))
			}
		}
	}

	if rep.LuminanceSteps < 3 {
		rep.Passed = false
		rep.Issues = append(rep.Issues, fmt.Sprintf("insufficient shading contrast: found %d distinct luminance steps (minimum 3 required)", rep.LuminanceSteps))
	}

	if len(cs.Tags) == 0 {
		rep.Passed = false
		rep.Issues = append(rep.Issues, "sprite has no animation tags")
	}
	for _, t := range cs.Tags {
		if t.FromFrame < 0 || t.ToFrame < t.FromFrame || t.ToFrame >= len(cs.Frames) {
			rep.Passed = false
			rep.Issues = append(rep.Issues, fmt.Sprintf("tag %q has out-of-bounds frame range [%d..%d]", t.Name, t.FromFrame, t.ToFrame))
		}
		if t.DurationMs <= 0 {
			rep.Passed = false
			rep.Issues = append(rep.Issues, fmt.Sprintf("tag %q has non-positive frame duration %dms", t.Name, t.DurationMs))
		}
	}

	return rep
}
