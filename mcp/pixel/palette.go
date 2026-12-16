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
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// rgb333Levels maps 3-bit Mega Drive channel levels (0..7) evenly onto 0..255.
var rgb333Levels = [8]uint8{0, 36, 73, 109, 146, 182, 219, 255}

// SnapChannelRGB333 snaps an 8-bit channel value to the nearest 3-bit (0..7) Mega Drive step.
func SnapChannelRGB333(v uint8) uint8 {
	lvl := int(math.Round(float64(v) * 7.0 / 255.0))
	if lvl < 0 {
		lvl = 0
	}
	if lvl > 7 {
		lvl = 7
	}
	return rgb333Levels[lvl]
}

// SnapRGB333 snaps an RGBA color's RGB channels to Mega Drive 3-bit-per-channel RGB333 steps.
func SnapRGB333(c color.NRGBA) color.NRGBA {
	return color.NRGBA{
		R: SnapChannelRGB333(c.R),
		G: SnapChannelRGB333(c.G),
		B: SnapChannelRGB333(c.B),
		A: c.A,
	}
}

// IsRGB333 reports whether all RGB channels of c lie on exact 3-bit RGB333 levels.
func IsRGB333(c color.NRGBA) bool {
	return SnapChannelRGB333(c.R) == c.R &&
		SnapChannelRGB333(c.G) == c.G &&
		SnapChannelRGB333(c.B) == c.B
}

// QuantizeOptions configures palette quantization and ordered Bayer dithering.
type QuantizeOptions struct {
	Palette            []string // Optional explicit HEX color list (preserves index order)
	MaxColors          int      // Optional median-cut color budget (ignored if Palette is provided)
	RGB333             bool     // Snap channels to retro Mega Drive 3-bit RGB333 steps
	Dither             string   // "none" (default), "bayer2", or "bayer4"
	DitherStrength     float64  // Dither strength in 0..1 (defaults to 0.5 when Dither != "none" and HasDitherStrength is false)
	HasDitherStrength  bool
	ProtectOutlines    bool // Skip dithering on dark 1px silhouettes and small high-contrast eye clusters (default true)
	HasProtectOutlines bool
}

// QuantizeResult holds the quantized RGBA image, indexed pixel map, and resolved palette.
type QuantizeResult struct {
	Image           *image.NRGBA
	Indices         []int         // Length W*H; -1 for transparent pixels, else 0..len(Palette)-1
	Palette         []color.NRGBA // Resolved opaque palette colors in index order
	PaletteHex      []string      // Uppercase "#RRGGBB" list matching Palette
	ProtectedPixels int           // Count of outline/eye pixels protected from dithering
}

// bayer2x2 and bayer4x4 store threshold values normalized to [-0.5, +0.5).
var (
	bayer2x2 = [2][2]float64{
		{(0.0 + 0.5)/4.0 - 0.5, (2.0 + 0.5)/4.0 - 0.5},
		{(3.0 + 0.5)/4.0 - 0.5, (1.0 + 0.5)/4.0 - 0.5},
	}
	bayer4x4 = [4][4]float64{
		{(0.0 + 0.5)/16.0 - 0.5, (8.0 + 0.5)/16.0 - 0.5, (2.0 + 0.5)/16.0 - 0.5, (10.0 + 0.5)/16.0 - 0.5},
		{(12.0 + 0.5)/16.0 - 0.5, (4.0 + 0.5)/16.0 - 0.5, (14.0 + 0.5)/16.0 - 0.5, (6.0 + 0.5)/16.0 - 0.5},
		{(3.0 + 0.5)/16.0 - 0.5, (11.0 + 0.5)/16.0 - 0.5, (1.0 + 0.5)/16.0 - 0.5, (9.0 + 0.5)/16.0 - 0.5},
		{(15.0 + 0.5)/16.0 - 0.5, (7.0 + 0.5)/16.0 - 0.5, (13.0 + 0.5)/16.0 - 0.5, (5.0 + 0.5)/16.0 - 0.5},
	}
)

// Quantize snaps or quantizes src according to opts (explicit HEX palette, median-cut MaxColors,
// and/or Mega Drive RGB333), with optional ordered Bayer 2x2/4x4 dithering and outline/eye protection.
func Quantize(src image.Image, opts QuantizeOptions) (*QuantizeResult, error) {
	img, err := ToNRGBA(src)
	if err != nil {
		return nil, err
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()

	ditherMode := strings.TrimSpace(strings.ToLower(opts.Dither))
	if ditherMode == "" {
		ditherMode = "none"
	}
	switch ditherMode {
	case "none", "bayer2", "bayer4":
	default:
		return nil, fmt.Errorf("unsupported dither mode %q: expected none, bayer2, or bayer4", opts.Dither)
	}

	strength := 0.0
	if ditherMode != "none" {
		if opts.HasDitherStrength {
			if opts.DitherStrength < 0 || opts.DitherStrength > 1 {
				return nil, fmt.Errorf("ditherStrength must be in 0..1 (got %.3f)", opts.DitherStrength)
			}
			strength = opts.DitherStrength
		} else {
			strength = 0.5
		}
	} else if opts.HasDitherStrength && (opts.DitherStrength < 0 || opts.DitherStrength > 1) {
		return nil, fmt.Errorf("ditherStrength must be in 0..1 (got %.3f)", opts.DitherStrength)
	}

	if opts.MaxColors < 0 {
		return nil, fmt.Errorf("maxColors must be >= 0 (got %d)", opts.MaxColors)
	}

	protectOutlines := true
	if opts.HasProtectOutlines {
		protectOutlines = opts.ProtectOutlines
	}

	// Build target palette when explicit Palette or MaxColors is requested.
	var pal []color.NRGBA
	hasFixedPalette := false

	if len(opts.Palette) > 0 {
		pal = make([]color.NRGBA, 0, len(opts.Palette))
		for _, hexStr := range opts.Palette {
			c, pErr := ParseHexColor(hexStr)
			if pErr != nil {
				return nil, fmt.Errorf("palette entry %q: %w", hexStr, pErr)
			}
			if opts.RGB333 {
				c = SnapRGB333(c)
			}
			pal = append(pal, c)
		}
		hasFixedPalette = true
	} else if opts.MaxColors > 0 {
		pal = medianCutPalette(img, opts.MaxColors, opts.RGB333)
		hasFixedPalette = true
	}

	var protectMask []bool
	protectedCount := 0
	if ditherMode != "none" && strength > 0 && protectOutlines {
		protectMask = buildOutlineAndEyeProtectionMask(img)
		for _, p := range protectMask {
			if p {
				protectedCount++
			}
		}
	}

	// Compute dither channel spread.
	var ditherSpread float64
	if hasFixedPalette {
		// Adaptive spread scales inversely with cube-root of palette density, clamped to [28, 96].
		nPal := math.Max(2.0, float64(len(pal)))
		ditherSpread = 255.0 / math.Cbrt(nPal)
		if ditherSpread < 28.0 {
			ditherSpread = 28.0
		}
		if ditherSpread > 96.0 {
			ditherSpread = 96.0
		}
		ditherSpread *= strength
	} else if opts.RGB333 {
		// Exact step between adjacent 3-bit RGB333 levels is 255/7 (~36.43).
		ditherSpread = (255.0 / 7.0) * strength
	}

	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	indices := make([]int, w*h)

	// When operating in direct RGB333-only or passthrough mode (no fixed palette),
	// build the resulting palette dynamically in deterministic first-seen order.
	dynamicIndex := make(map[color.NRGBA]int)

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			off := y*w + x
			c := img.NRGBAAt(x, y)
			if c.A < 128 {
				out.SetNRGBA(x, y, color.NRGBA{})
				indices[off] = -1
				continue
			}

			r, g, b := float64(c.R), float64(c.G), float64(c.B)
			if ditherMode != "none" && strength > 0 && (protectMask == nil || !protectMask[off]) {
				var thresh float64
				if ditherMode == "bayer2" {
					thresh = bayer2x2[y&1][x&1]
				} else {
					thresh = bayer4x4[y&3][x&3]
				}
				delta := thresh * ditherSpread
				r = clampFloat(r+delta, 0, 255)
				g = clampFloat(g+delta, 0, 255)
				b = clampFloat(b+delta, 0, 255)
			}

			target := color.NRGBA{
				R: uint8(math.Round(r)),
				G: uint8(math.Round(g)),
				B: uint8(math.Round(b)),
				A: 255,
			}

			if hasFixedPalette {
				if len(pal) == 0 {
					out.SetNRGBA(x, y, color.NRGBA{})
					indices[off] = -1
					continue
				}
				bestIdx := nearestPaletteIndex(target, pal)
				chosen := pal[bestIdx]
				chosen.A = 255
				out.SetNRGBA(x, y, chosen)
				indices[off] = bestIdx
			} else {
				if opts.RGB333 {
					target = SnapRGB333(target)
				}
				target.A = 255
				out.SetNRGBA(x, y, target)
				idx, ok := dynamicIndex[target]
				if !ok {
					idx = len(pal)
					dynamicIndex[target] = idx
					pal = append(pal, target)
				}
				indices[off] = idx
			}
		}
	}

	palHex := make([]string, len(pal))
	for i, c := range pal {
		palHex[i] = FormatHexColor(c)
	}

	return &QuantizeResult{
		Image:           out,
		Indices:         indices,
		Palette:         pal,
		PaletteHex:      palHex,
		ProtectedPixels: protectedCount,
	}, nil
}

func clampFloat(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// redmeanDistSq computes perceptual Redmean weighted RGB distance squared.
func redmeanDistSq(a, b color.NRGBA) float64 {
	rMean := (float64(a.R) + float64(b.R)) * 0.5
	dr := float64(a.R) - float64(b.R)
	dg := float64(a.G) - float64(b.G)
	db := float64(a.B) - float64(b.B)
	wr := 2.0 + rMean/256.0
	wg := 4.0
	wb := 2.0 + (255.0-rMean)/256.0
	return wr*dr*dr + wg*dg*dg + wb*db*db
}

func nearestPaletteIndex(target color.NRGBA, pal []color.NRGBA) int {
	bestIdx := 0
	bestDist := math.MaxFloat64
	for i, p := range pal {
		d := redmeanDistSq(target, p)
		if d < bestDist {
			bestDist = d
			bestIdx = i
			if d == 0 {
				break
			}
		}
	}
	return bestIdx
}

type colorCount struct {
	c     color.NRGBA
	count int
}

type colorBox struct {
	items []colorCount
	total int
	rMin  uint8
	rMax  uint8
	gMin  uint8
	gMax  uint8
	bMin  uint8
	bMax  uint8
}

func newColorBox(items []colorCount) colorBox {
	b := colorBox{
		items: items,
		rMin:  255, gMin: 255, bMin: 255,
	}
	for _, it := range items {
		b.total += it.count
		if it.c.R < b.rMin {
			b.rMin = it.c.R
		}
		if it.c.R > b.rMax {
			b.rMax = it.c.R
		}
		if it.c.G < b.gMin {
			b.gMin = it.c.G
		}
		if it.c.G > b.gMax {
			b.gMax = it.c.G
		}
		if it.c.B < b.bMin {
			b.bMin = it.c.B
		}
		if it.c.B > b.bMax {
			b.bMax = it.c.B
		}
	}
	return b
}

func (b colorBox) widestChannel() (axis int, span int) {
	dr := int(b.rMax) - int(b.rMin)
	dg := int(b.gMax) - int(b.gMin)
	db := int(b.bMax) - int(b.bMin)
	if dg >= dr && dg >= db {
		return 1, dg
	}
	if dr >= db {
		return 0, dr
	}
	return 2, db
}

func (b colorBox) centroid() color.NRGBA {
	if b.total == 0 {
		return color.NRGBA{A: 255}
	}
	var sr, sg, sb float64
	for _, it := range b.items {
		w := float64(it.count)
		sr += float64(it.c.R) * w
		sg += float64(it.c.G) * w
		sb += float64(it.c.B) * w
	}
	ft := float64(b.total)
	return color.NRGBA{
		R: uint8(math.Round(sr / ft)),
		G: uint8(math.Round(sg / ft)),
		B: uint8(math.Round(sb / ft)),
		A: 255,
	}
}

func medianCutPalette(img *image.NRGBA, maxColors int, snapRGB333 bool) []color.NRGBA {
	if maxColors <= 0 {
		return nil
	}
	hist := make(map[color.NRGBA]int)
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := img.NRGBAAt(x, y)
			if c.A < 128 {
				continue
			}
			c.A = 255
			if snapRGB333 {
				c = SnapRGB333(c)
			}
			hist[c]++
		}
	}
	if len(hist) == 0 {
		return nil
	}

	items := make([]colorCount, 0, len(hist))
	for c, cnt := range hist {
		items = append(items, colorCount{c: c, count: cnt})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].c.R != items[j].c.R {
			return items[i].c.R < items[j].c.R
		}
		if items[i].c.G != items[j].c.G {
			return items[i].c.G < items[j].c.G
		}
		return items[i].c.B < items[j].c.B
	})

	if len(items) <= maxColors {
		pal := make([]color.NRGBA, len(items))
		for i, it := range items {
			pal[i] = it.c
		}
		sortPaletteByLuma(pal)
		return pal
	}

	boxes := []colorBox{newColorBox(items)}
	for len(boxes) < maxColors {
		bestIdx := -1
		bestScore := -1.0
		bestAxis := 0
		for i, box := range boxes {
			if len(box.items) <= 1 {
				continue
			}
			axis, span := box.widestChannel()
			if span == 0 {
				continue
			}
			score := float64(span) * math.Sqrt(float64(box.total))
			if score > bestScore {
				bestScore = score
				bestIdx = i
				bestAxis = axis
			}
		}
		if bestIdx < 0 {
			break
		}

		box := boxes[bestIdx]
		sort.Slice(box.items, func(i, j int) bool {
			switch bestAxis {
			case 0:
				return box.items[i].c.R < box.items[j].c.R
			case 1:
				return box.items[i].c.G < box.items[j].c.G
			default:
				return box.items[i].c.B < box.items[j].c.B
			}
		})

		half := box.total / 2
		acc := 0
		split := 1
		for i := 0; i < len(box.items)-1; i++ {
			acc += box.items[i].count
			if acc >= half {
				split = i + 1
				break
			}
		}

		left := newColorBox(box.items[:split])
		right := newColorBox(box.items[split:])
		boxes[bestIdx] = left
		boxes = append(boxes, right)
	}

	seen := make(map[color.NRGBA]struct{}, len(boxes))
	pal := make([]color.NRGBA, 0, len(boxes))
	for _, box := range boxes {
		c := box.centroid()
		if snapRGB333 {
			c = SnapRGB333(c)
		}
		if _, dup := seen[c]; !dup {
			seen[c] = struct{}{}
			pal = append(pal, c)
		}
	}
	sortPaletteByLuma(pal)
	return pal
}

func sortPaletteByLuma(pal []color.NRGBA) {
	sort.Slice(pal, func(i, j int) bool {
		li := pixelLuma(pal[i])
		lj := pixelLuma(pal[j])
		if math.Abs(li-lj) > 1e-6 {
			return li < lj
		}
		if pal[i].R != pal[j].R {
			return pal[i].R < pal[j].R
		}
		if pal[i].G != pal[j].G {
			return pal[i].G < pal[j].G
		}
		return pal[i].B < pal[j].B
	})
}

// buildOutlineAndEyeProtectionMask identifies dark 1px silhouettes/outlines and small
// high-contrast eye clusters (plus adjacent bright eye speculars) so ordered dithering
// enhances gradients/skies without dirtying crisp outlines or facial features.
func buildOutlineAndEyeProtectionMask(img *image.NRGBA) []bool {
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	mask := make([]bool, w*h)
	dirs4 := [4][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}}
	dirs8 := [8][2]int{
		{-1, -1}, {0, -1}, {1, -1},
		{-1, 0}, {1, 0},
		{-1, 1}, {0, 1}, {1, 1},
	}

	// Pass 1: Protect dark 1px outer silhouettes and thin dark interior outlines.
	darkHighContrast := make([]bool, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := img.NRGBAAt(x, y)
			if c.A < 128 {
				continue
			}
			luma := pixelLuma(c)
			if luma >= 75 {
				continue
			}
			touchesTransparent := false
			brighterNeighbors := 0
			maxNeighborLuma := luma
			for _, d := range dirs4 {
				nx, ny := x+d[0], y+d[1]
				if nx < 0 || nx >= w || ny < 0 || ny >= h {
					touchesTransparent = true
					continue
				}
				nc := img.NRGBAAt(nx, ny)
				if nc.A < 128 {
					touchesTransparent = true
					continue
				}
				nl := pixelLuma(nc)
				if nl > maxNeighborLuma {
					maxNeighborLuma = nl
				}
				if nl-luma > 38 {
					brighterNeighbors++
				}
			}
			idx := y*w + x
			if touchesTransparent && luma < 70 {
				mask[idx] = true
			} else if brighterNeighbors >= 2 && luma < 65 {
				// 1px dark interior outline (e.g. jawline, sleeve crease, brow line).
				mask[idx] = true
			}
			if maxNeighborLuma-luma > 55 {
				darkHighContrast[idx] = true
			}
		}
	}

	// Pass 2: Protect small high-contrast eye clusters (1..16 px connected components)
	// and any 1..4 px bright specular catchlights touching them.
	visited := make([]bool, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			idx := y*w + x
			if visited[idx] || !darkHighContrast[idx] {
				continue
			}
			visited[idx] = true
			comp := []int{idx}
			for head := 0; head < len(comp); head++ {
				cur := comp[head]
				cx, cy := cur%w, cur/w
				for _, d := range dirs8 {
					nx, ny := cx+d[0], cy+d[1]
					if nx < 0 || nx >= w || ny < 0 || ny >= h {
						continue
					}
					nidx := ny*w + nx
					if visited[nidx] || !darkHighContrast[nidx] {
						continue
					}
					visited[nidx] = true
					comp = append(comp, nidx)
				}
			}
			if len(comp) <= 16 {
				for _, pidx := range comp {
					mask[pidx] = true
					px, py := pidx%w, pidx/w
					// Protect adjacent bright eye specular pixels (catchlights).
					for _, d := range dirs8 {
						nx, ny := px+d[0], py+d[1]
						if nx < 0 || nx >= w || ny < 0 || ny >= h {
							continue
						}
						nc := img.NRGBAAt(nx, ny)
						if nc.A >= 128 && pixelLuma(nc) >= 200 {
							mask[ny*w+nx] = true
						}
					}
				}
			}
		}
	}

	return mask
}

// PaletteCycleSpec defines a CLUT palette index range to rotate per animation frame.
type PaletteCycleSpec struct {
	Name string `json:"name,omitempty" jsonschema:"Optional descriptive cycle label (e.g. waterfall, lava, shimmer)"`
	From int    `json:"from" jsonschema:"Inclusive start palette index"`
	To   int    `json:"to" jsonschema:"Inclusive end palette index (must be > from)"`
	Step int    `json:"step,omitempty" jsonschema:"Palette rotation step per frame (default 1; negative reverses flow)"`
}

// AsepriteSheetJSON matches standard Aseprite sprite-sheet JSON metadata.
type AsepriteSheetJSON struct {
	Frames []AsepriteFrameEntry `json:"frames"`
	Meta   AsepriteMetaJSON     `json:"meta"`
}

// AsepriteRectJSON represents a rectangle in the Aseprite manifest.
type AsepriteRectJSON struct {
	X int `json:"x"`
	Y int `json:"y"`
	W int `json:"w"`
	H int `json:"h"`
}

// AsepriteSizeJSON represents dimensions in the Aseprite manifest.
type AsepriteSizeJSON struct {
	W int `json:"w"`
	H int `json:"h"`
}

// AsepriteFrameEntry describes one frame in the horizontal strip.
type AsepriteFrameEntry struct {
	Filename         string           `json:"filename"`
	Frame            AsepriteRectJSON `json:"frame"`
	Rotated          bool             `json:"rotated"`
	Trimmed          bool             `json:"trimmed"`
	SpriteSourceSize AsepriteRectJSON `json:"spriteSourceSize"`
	SourceSize       AsepriteSizeJSON `json:"sourceSize"`
	Duration         int              `json:"duration"`
}

// AsepriteFrameTag describes a named animation tag in Aseprite JSON.
type AsepriteFrameTag struct {
	Name      string `json:"name"`
	From      int    `json:"from"`
	To        int    `json:"to"`
	Direction string `json:"direction"`
}

// AsepriteMetaJSON describes strip dimensions and frameTags.
type AsepriteMetaJSON struct {
	App         string             `json:"app"`
	Version     string             `json:"version"`
	Image       string             `json:"image"`
	Format      string             `json:"format"`
	Size        AsepriteSizeJSON   `json:"size"`
	FrameWidth  int                `json:"frameWidth"`
	FrameHeight int                `json:"frameHeight"`
	Cols        int                `json:"cols"`
	Rows        int                `json:"rows"`
	Scale       string             `json:"scale"`
	FrameTags   []AsepriteFrameTag `json:"frameTags"`
}

// CycleMetadata describes the baked CLUT animation cycles and base palette.
type CycleMetadata struct {
	FrameWidth      int                `json:"frameWidth"`
	FrameHeight     int                `json:"frameHeight"`
	FrameCount      int                `json:"frameCount"`
	FrameDurationMs int                `json:"frameDurationMs"`
	BasePalette     []string           `json:"basePalette"`
	Cycles          []PaletteCycleSpec `json:"cycles"`
	FramePalettes   [][]string         `json:"framePalettes"`
}

// CycleBakeOptions configures CLUT palette-cycle animation baking.
type CycleBakeOptions struct {
	Cycles          []PaletteCycleSpec
	CycleFrames     int // 0 = auto LCM of cycle lengths
	FrameDurationMs int // Default 100ms
	StripImageName  string
	GifScale        int // 1..16 (default 1)
}

// CycleBakeResult contains the baked horizontal PNG strip, Aseprite JSON manifest, animated GIF, and cycle metadata.
type CycleBakeResult struct {
	Strip    *image.NRGBA
	Frames   []*image.NRGBA
	GIF      *gif.GIF
	Manifest AsepriteSheetJSON
	Metadata CycleMetadata
}

func gcdInt(a, b int) int {
	if a < 0 {
		a = -a
	}
	if b < 0 {
		b = -b
	}
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

func lcmInt(a, b int) int {
	if a == 0 || b == 0 {
		return 0
	}
	return (a / gcdInt(a, b)) * b
}

// BakePaletteCycle rotates palette index ranges per frame on an indexed QuantizeResult,
// producing a horizontal PNG strip, standard Aseprite JSON manifest, animated GIF, and cycle metadata.
func BakePaletteCycle(q *QuantizeResult, opts CycleBakeOptions) (*CycleBakeResult, error) {
	if q == nil || q.Image == nil {
		return nil, fmt.Errorf("quantize result is nil")
	}
	if len(opts.Cycles) == 0 {
		return nil, fmt.Errorf("at least one palette cycle spec is required")
	}
	w, h := q.Image.Bounds().Dx(), q.Image.Bounds().Dy()
	if len(q.Indices) != w*h {
		return nil, fmt.Errorf("quantize indices length %d does not match image size %dx%d", len(q.Indices), w, h)
	}
	palLen := len(q.Palette)
	if palLen == 0 {
		return nil, fmt.Errorf("palette is empty; cannot bake palette cycle")
	}

	// Validate cycles and reject out-of-range or overlapping ranges.
	used := make([]bool, palLen)
	resolvedCycles := make([]PaletteCycleSpec, len(opts.Cycles))
	autoFrames := 1
	for i, c := range opts.Cycles {
		if c.From < 0 || c.To < 0 || c.From >= palLen || c.To >= palLen {
			return nil, fmt.Errorf("cycle[%d] range [%d..%d] is out of palette bounds [0..%d]", i, c.From, c.To, palLen-1)
		}
		if c.To <= c.From {
			return nil, fmt.Errorf("cycle[%d] range [%d..%d] must have to > from", i, c.From, c.To)
		}
		step := c.Step
		if step == 0 {
			step = 1
		}
		for idx := c.From; idx <= c.To; idx++ {
			if used[idx] {
				return nil, fmt.Errorf("cycle[%d] overlaps another cycle at palette index %d", i, idx)
			}
			used[idx] = true
		}
		c.Step = step
		resolvedCycles[i] = c

		span := c.To - c.From + 1
		period := span / gcdInt(span, step)
		autoFrames = lcmInt(autoFrames, period)
		if autoFrames > 256 {
			autoFrames = 256
		}
	}

	frameCount := opts.CycleFrames
	if frameCount < 0 {
		return nil, fmt.Errorf("cycleFrames must be >= 0 (got %d)", frameCount)
	}
	if frameCount == 0 {
		frameCount = autoFrames
	}
	if frameCount > 256 {
		return nil, fmt.Errorf("cycleFrames %d exceeds maximum supported limit (256)", frameCount)
	}

	durationMs := opts.FrameDurationMs
	if durationMs <= 0 {
		durationMs = 100
	}
	gifScale := opts.GifScale
	if gifScale <= 0 {
		gifScale = 1
	}
	if gifScale > 16 {
		return nil, fmt.Errorf("gif scale must be in 1..16 (got %d)", gifScale)
	}

	hasTransparent := false
	for _, idx := range q.Indices {
		if idx < 0 {
			hasTransparent = true
			break
		}
	}
	maxGIFColors := 256
	if hasTransparent {
		maxGIFColors = 255
	}
	if palLen > maxGIFColors {
		return nil, fmt.Errorf("palette has %d colors, exceeding GIF limit of %d (use maxColors <= %d before palette cycling)", palLen, maxGIFColors, maxGIFColors)
	}

	strip := image.NewNRGBA(image.Rect(0, 0, w*frameCount, h))
	frames := make([]*image.NRGBA, frameCount)
	framePalettesHex := make([][]string, frameCount)
	aseFrames := make([]AsepriteFrameEntry, frameCount)

	anim := &gif.GIF{
		LoopCount: 0,
	}

	delayTicks := durationMs / 10
	if delayTicks < 1 {
		delayTicks = 1
	}

	for f := 0; f < frameCount; f++ {
		framePal := make([]color.NRGBA, palLen)
		copy(framePal, q.Palette)

		for _, c := range resolvedCycles {
			span := c.To - c.From + 1
			for i := 0; i < span; i++ {
				srcOffset := ((i - f*c.Step) % span + span) % span
				framePal[c.From+i] = q.Palette[c.From+srcOffset]
			}
		}

		hexSnap := make([]string, palLen)
		for i, c := range framePal {
			hexSnap[i] = FormatHexColor(c)
		}
		framePalettesHex[f] = hexSnap

		frameImg := image.NewNRGBA(image.Rect(0, 0, w, h))
		gifPal := make(color.Palette, 0, palLen+1)
		palOffset := 0
		if hasTransparent {
			gifPal = append(gifPal, color.NRGBA{0, 0, 0, 0})
			palOffset = 1
		}
		for _, c := range framePal {
			gifPal = append(gifPal, color.NRGBA{R: c.R, G: c.G, B: c.B, A: 255})
		}

		palImg := image.NewPaletted(image.Rect(0, 0, w*gifScale, h*gifScale), gifPal)
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				idx := q.Indices[y*w+x]
				var px color.NRGBA
				var gifIdx uint8
				if idx < 0 {
					px = color.NRGBA{}
					gifIdx = 0
				} else {
					px = framePal[idx]
					px.A = 255
					gifIdx = uint8(idx + palOffset)
				}
				frameImg.SetNRGBA(x, y, px)
				strip.SetNRGBA(f*w+x, y, px)

				if gifScale == 1 {
					palImg.SetColorIndex(x, y, gifIdx)
				} else {
					for sy := 0; sy < gifScale; sy++ {
						for sx := 0; sx < gifScale; sx++ {
							palImg.SetColorIndex(x*gifScale+sx, y*gifScale+sy, gifIdx)
						}
					}
				}
			}
		}

		frames[f] = frameImg
		anim.Image = append(anim.Image, palImg)
		anim.Delay = append(anim.Delay, delayTicks)
		if hasTransparent {
			anim.Disposal = append(anim.Disposal, gif.DisposalBackground)
		} else {
			anim.Disposal = append(anim.Disposal, gif.DisposalNone)
		}

		aseFrames[f] = AsepriteFrameEntry{
			Filename:         fmt.Sprintf("cycle_%d", f),
			Frame:            AsepriteRectJSON{X: f * w, Y: 0, W: w, H: h},
			Rotated:          false,
			Trimmed:          false,
			SpriteSourceSize: AsepriteRectJSON{X: 0, Y: 0, W: w, H: h},
			SourceSize:       AsepriteSizeJSON{W: w, H: h},
			Duration:         durationMs,
		}
	}

	imageName := strings.TrimSpace(opts.StripImageName)
	if imageName == "" {
		imageName = "cycle_strip.png"
	}

	manifest := AsepriteSheetJSON{
		Frames: aseFrames,
		Meta: AsepriteMetaJSON{
			App:         "agy-game-studio",
			Version:     "1.0",
			Image:       imageName,
			Format:      "RGBA8888",
			Size:        AsepriteSizeJSON{W: w * frameCount, H: h},
			FrameWidth:  w,
			FrameHeight: h,
			Cols:        frameCount,
			Rows:        1,
			Scale:       "1",
			FrameTags: []AsepriteFrameTag{
				{
					Name:      "cycle",
					From:      0,
					To:        frameCount - 1,
					Direction: "forward",
				},
			},
		},
	}

	baseHex := make([]string, palLen)
	for i, c := range q.Palette {
		baseHex[i] = FormatHexColor(c)
	}

	meta := CycleMetadata{
		FrameWidth:      w,
		FrameHeight:     h,
		FrameCount:      frameCount,
		FrameDurationMs: durationMs,
		BasePalette:     baseHex,
		Cycles:          resolvedCycles,
		FramePalettes:   framePalettesHex,
	}

	return &CycleBakeResult{
		Strip:    strip,
		Frames:   frames,
		GIF:      anim,
		Manifest: manifest,
		Metadata: meta,
	}, nil
}

// BuildGridManifest builds a standard Aseprite JSON manifest for a grid sprite sheet.
func BuildGridManifest(imageName string, cellW, cellH, cols, rows, durationMs int) AsepriteSheetJSON {
	if cols <= 0 {
		cols = 1
	}
	if rows <= 0 {
		rows = 1
	}
	if durationMs <= 0 {
		durationMs = 100
	}
	if strings.TrimSpace(imageName) == "" {
		imageName = "sheet.png"
	}
	total := cols * rows
	frames := make([]AsepriteFrameEntry, 0, total)
	idx := 0
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			frames = append(frames, AsepriteFrameEntry{
				Filename:         fmt.Sprintf("frame_%d", idx),
				Frame:            AsepriteRectJSON{X: c * cellW, Y: r * cellH, W: cellW, H: cellH},
				Rotated:          false,
				Trimmed:          false,
				SpriteSourceSize: AsepriteRectJSON{X: 0, Y: 0, W: cellW, H: cellH},
				SourceSize:       AsepriteSizeJSON{W: cellW, H: cellH},
				Duration:         durationMs,
			})
			idx++
		}
	}
	return AsepriteSheetJSON{
		Frames: frames,
		Meta: AsepriteMetaJSON{
			App:         "agy-game-studio",
			Version:     "1.0",
			Image:       imageName,
			Format:      "RGBA8888",
			Size:        AsepriteSizeJSON{W: cellW * cols, H: cellH * rows},
			FrameWidth:  cellW,
			FrameHeight: cellH,
			Cols:        cols,
			Rows:        rows,
			Scale:       "1",
			FrameTags: []AsepriteFrameTag{
				{
					Name:      "default",
					From:      0,
					To:        total - 1,
					Direction: "forward",
				},
			},
		},
	}
}

// ScaleNearest magnifies img by an integer scale factor using exact nearest-neighbor replication.
func ScaleNearest(img *image.NRGBA, scale int) (*image.NRGBA, error) {
	if img == nil {
		return nil, fmt.Errorf("input image is nil")
	}
	if scale < 1 || scale > 16 {
		return nil, fmt.Errorf("scale must be in 1..16 (got %d)", scale)
	}
	if scale == 1 {
		return ToNRGBA(img)
	}
	w, h := img.Bounds().Dx(), img.Bounds().Dy()
	out := image.NewNRGBA(image.Rect(0, 0, w*scale, h*scale))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := img.NRGBAAt(x, y)
			for sy := 0; sy < scale; sy++ {
				for sx := 0; sx < scale; sx++ {
					out.SetNRGBA(x*scale+sx, y*scale+sy, c)
				}
			}
		}
	}
	return out, nil
}

// WritePNG writes an image as a lossless PNG file, creating parent directories if needed.
func WritePNG(path string, img image.Image) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create output directory for %q: %w", path, err)
	}
	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("create PNG %q: %w", path, err)
	}
	if encErr := png.Encode(f, img); encErr != nil {
		_ = f.Close()
		return fmt.Errorf("encode PNG %q: %w", path, encErr)
	}
	if closeErr := f.Close(); closeErr != nil {
		return fmt.Errorf("close PNG %q: %w", path, closeErr)
	}
	return nil
}

// WriteGIF writes an animated GIF file, creating parent directories if needed.
func WriteGIF(path string, anim *gif.GIF) error {
	if anim == nil {
		return fmt.Errorf("animated GIF is nil")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create output directory for %q: %w", path, err)
	}
	f, err := os.Create(path)
	if err != nil {
		return fmt.Errorf("create GIF %q: %w", path, err)
	}
	if encErr := gif.EncodeAll(f, anim); encErr != nil {
		_ = f.Close()
		return fmt.Errorf("encode GIF %q: %w", path, encErr)
	}
	if closeErr := f.Close(); closeErr != nil {
		return fmt.Errorf("close GIF %q: %w", path, closeErr)
	}
	return nil
}

// WriteJSON writes a pretty-printed JSON document, creating parent directories if needed.
func WriteJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create output directory for %q: %w", path, err)
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal JSON for %q: %w", path, err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write JSON %q: %w", path, err)
	}
	return nil
}
