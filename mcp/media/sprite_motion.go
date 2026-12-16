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

package media

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"strconv"
	"strings"

	xdraw "golang.org/x/image/draw"
)

// SelectBestSpriteFrames chooses targetCount crisp frames from an Omni 1.2 Flash video decode.
//
// For looping actions (idle, run, walk), it searches contiguous windows inside the active
// steady-state portion of the clip (skipping initial ramp-up from the static anchor frame)
// and picks the cycle with genuine motion energy whose closing frame wraps most smoothly
// back into its starting frame.
//
// For one-shot actions (jump, attack, hit, death), it trims leading/trailing static frames
// and samples targetCount evenly spaced keyframes across the active motion arc.
func SelectBestSpriteFrames(frames []*image.RGBA, targetCount int, chromaKey string, looping bool) ([]*image.RGBA, []int, error) {
	if len(frames) == 0 {
		return nil, nil, fmt.Errorf("no video frames available to sample")
	}
	if targetCount <= 0 {
		return nil, nil, fmt.Errorf("targetCount must be positive (got %d)", targetCount)
	}
	if len(frames) <= targetCount {
		idx := make([]int, len(frames))
		out := make([]*image.RGBA, len(frames))
		for i, f := range frames {
			idx[i] = i
			out[i] = f
		}
		return out, idx, nil
	}

	keyCol := parseChromaColorOrDefault(chromaKey)
	unionBox := computeUnionForegroundBox(frames, keyCol)

	const thumbSize = 48
	thumbs := make([][]float64, len(frames))
	for i, f := range frames {
		thumbs[i] = buildMotionThumb(f, unionBox, keyCol, thumbSize)
	}

	// Measure per-step motion energy between consecutive frames.
	stepDiffs := make([]float64, len(frames)-1)
	maxStep := 0.0
	for i := 0; i < len(frames)-1; i++ {
		d := thumbRMSE(thumbs[i], thumbs[i+1])
		stepDiffs[i] = d
		if d > maxStep {
			maxStep = d
		}
	}

	if looping {
		// Skip the initial static ramp-up (~15-20% of the 3s clip) when plenty of frames exist,
		// and leave at least 2 frames before the end so we capture steady-state looping motion.
		minStart := 0
		if len(frames) >= targetCount+8 {
			minStart = len(frames) / 5
		}
		maxStart := len(frames) - targetCount
		if len(frames) >= targetCount+10 {
			maxStart = len(frames) - targetCount - 2
		}
		if maxStart < minStart {
			minStart = 0
			maxStart = len(frames) - targetCount
		}

		// Compute mean step motion across all candidate windows so we reject near-frozen segments.
		bestStart := minStart
		bestScore := math.Inf(1)
		motionFloor := maxStep * 0.25

		for start := minStart; start <= maxStart; start++ {
			end := start + targetCount - 1
			sumStep := 0.0
			for j := start; j < end; j++ {
				sumStep += stepDiffs[j]
			}
			avgStep := sumStep / float64(max(1, targetCount-1))
			if avgStep < motionFloor && maxStep > 1.0 {
				continue
			}

			// Ideal loop wrap: frame after end (end+1 if available) should closely match start,
			// AND end -> start step should be similar in magnitude to avgStep (neither a jump nor a duplicate).
			wrapNext := thumbRMSE(thumbs[end], thumbs[start])
			if end+1 < len(frames) {
				nextMatch := thumbRMSE(thumbs[end+1], thumbs[start])
				wrapNext = 0.65*nextMatch + 0.35*wrapNext
			}
			ratio := wrapNext / math.Max(avgStep, 0.5)
			// Mild preference for higher motion energy so a rich two-leg stride beats a half-hearted shuffle.
			energyBonus := 1.0
			if maxStep > 0 {
				energyBonus = 1.0 + 0.20*(1.0-math.Min(1.0, avgStep/maxStep))
			}
			score := ratio * energyBonus
			if score < bestScore {
				bestScore = score
				bestStart = start
			}
		}

		indices := make([]int, targetCount)
		selected := make([]*image.RGBA, targetCount)
		for i := 0; i < targetCount; i++ {
			idx := bestStart + i
			indices[i] = idx
			selected[i] = frames[idx]
		}
		return selected, indices, nil
	}

	// One-shot action: find the active motion span where the character actually moves,
	// then sample targetCount evenly spaced keyframes across that span.
	activeStart := 0
	activeEnd := len(frames) - 1
	thresh := maxStep * 0.18
	if thresh > 0.5 {
		for i := 0; i < len(stepDiffs); i++ {
			if stepDiffs[i] >= thresh {
				activeStart = i
				break
			}
		}
		for i := len(stepDiffs) - 1; i >= activeStart; i-- {
			if stepDiffs[i] >= thresh {
				activeEnd = i + 1
				break
			}
		}
	}
	if activeEnd-activeStart+1 < targetCount {
		activeStart = 0
		activeEnd = len(frames) - 1
	}

	indices := make([]int, targetCount)
	selected := make([]*image.RGBA, targetCount)
	span := float64(activeEnd - activeStart)
	for i := 0; i < targetCount; i++ {
		pos := activeStart
		if targetCount > 1 {
			pos = activeStart + int(math.Round(float64(i)*span/float64(targetCount-1)))
		}
		if pos < 0 {
			pos = 0
		}
		if pos >= len(frames) {
			pos = len(frames) - 1
		}
		indices[i] = pos
		selected[i] = frames[pos]
	}
	return selected, indices, nil
}

// PackFramesToChromaGrid crops each selected video frame around the character's uniform
// bounding square and packs them into an opaque cols x rows Layer 2 chroma-key sprite sheet.
// Preserving a shared crop box across all frames keeps relative scale and vertical jump/bob
// motion rock-solid while leaving full compatibility with Nano Banana 3 binary-mask cell edits.
func PackFramesToChromaGrid(frames []*image.RGBA, cols, rows, cellW, cellH int, chromaKey string) (*image.RGBA, error) {
	if len(frames) == 0 {
		return nil, fmt.Errorf("no frames to pack into chroma grid")
	}
	cols = max(1, cols)
	rows = max(1, rows)
	cellW = max(64, cellW)
	cellH = max(64, cellH)

	keyCol := parseChromaColorOrDefault(chromaKey)
	unionBox := computeUnionForegroundBox(frames, keyCol)

	// Expand unionBox into a generous padded square centered on the character so every cell
	// retains clean chroma breathing room on all 4 sides.
	bw := max(1, unionBox.Dx())
	bh := max(1, unionBox.Dy())
	side := int(math.Ceil(float64(max(bw, bh)) * 1.18))
	cx := (unionBox.Min.X + unionBox.Max.X) / 2
	cy := (unionBox.Min.Y + unionBox.Max.Y) / 2
	cropRect := image.Rect(cx-side/2, cy-side/2, cx-side/2+side, cy-side/2+side)

	sheet := image.NewRGBA(image.Rect(0, 0, cols*cellW, rows*cellH))
	draw.Draw(sheet, sheet.Bounds(), &image.Uniform{keyCol}, image.Point{}, draw.Src)

	cellCanvas := image.NewRGBA(image.Rect(0, 0, side, side))
	for i, fr := range frames {
		if i >= cols*rows {
			break
		}
		// Fill temp square with pure chroma key, then copy overlapping pixels from fr.
		// Snap H.264-compressed chroma pockets (including enclosed loops like halos or bent arms)
		// back to exact pure keyCol before downscaling so Layer 2 stays clean and Layer 3 removes
		// 100% of interior chroma pockets with zero green/magenta residue.
		draw.Draw(cellCanvas, cellCanvas.Bounds(), &image.Uniform{keyCol}, image.Point{}, draw.Src)
		inter := cropRect.Intersect(fr.Bounds())
		if !inter.Empty() {
			dstPt := image.Pt(inter.Min.X-cropRect.Min.X, inter.Min.Y-cropRect.Min.Y)
			for y := inter.Min.Y; y < inter.Max.Y; y++ {
				dy := dstPt.Y + (y - inter.Min.Y)
				for x := inter.Min.X; x < inter.Max.X; x++ {
					dx := dstPt.X + (x - inter.Min.X)
					c := fr.RGBAAt(x, y)
					if isStrongChromaPixel(c, keyCol) {
						cellCanvas.SetRGBA(dx, dy, keyCol)
					} else {
						c.A = 255
						cellCanvas.SetRGBA(dx, dy, c)
					}
				}
			}
		}

		c := i % cols
		r := i / cols
		target := image.Rect(c*cellW, r*cellH, (c+1)*cellW, (r+1)*cellH)
		xdraw.CatmullRom.Scale(sheet, target, cellCanvas, cellCanvas.Bounds(), draw.Src, nil)
	}

	// Ensure 100% alpha opacity across Layer 2 so binary-mask editing never sees alpha pixels.
	for off := 3; off < len(sheet.Pix); off += 4 {
		sheet.Pix[off] = 255
	}
	return sheet, nil
}

func parseChromaColorOrDefault(hexStr string) color.RGBA {
	s := strings.TrimPrefix(strings.TrimSpace(hexStr), "#")
	if len(s) == 6 {
		if v, err := strconv.ParseUint(s, 16, 32); err == nil {
			return color.RGBA{
				R: uint8((v >> 16) & 0xFF),
				G: uint8((v >> 8) & 0xFF),
				B: uint8(v & 0xFF),
				A: 255,
			}
		}
	}
	return color.RGBA{R: 0, G: 255, B: 0, A: 255}
}

func isStrongChromaPixel(c, key color.RGBA) bool {
	if c.A < 24 {
		return true
	}
	if absInt(int(c.R)-int(key.R))+absInt(int(c.G)-int(key.G))+absInt(int(c.B)-int(key.B)) <= 75 {
		return true
	}
	if int(key.G) > 160 && int(key.G)-max(int(key.R), int(key.B)) > 80 {
		return int(c.G) > 110 && int(c.G)-max(int(c.R), int(c.B)) >= 55
	}
	if int(key.R) > 160 && int(key.B) > 160 && min(int(key.R), int(key.B))-int(key.G) > 80 {
		return min(int(c.R), int(c.B)) > 125 && min(int(c.R), int(c.B))-int(c.G) >= 60
	}
	if int(key.B) > 160 && int(key.B)-max(int(key.R), int(key.G)) > 80 {
		return int(c.B) > 110 && int(c.B)-max(int(c.R), int(c.G)) >= 60
	}
	return false
}

func isChromaBackgroundPixel(c, key color.RGBA) bool {
	if c.A < 24 {
		return true
	}
	dr := absInt(int(c.R) - int(key.R))
	dg := absInt(int(c.G) - int(key.G))
	db := absInt(int(c.B) - int(key.B))
	if dr+dg+db <= 90 {
		return true
	}
	// Dominant green chroma key check
	if int(key.G) > 160 && int(key.G)-max(int(key.R), int(key.B)) > 80 {
		return int(c.G) > 95 && int(c.G)-max(int(c.R), int(c.B)) >= 45
	}
	// Dominant magenta chroma key check
	if int(key.R) > 160 && int(key.B) > 160 && min(int(key.R), int(key.B))-int(key.G) > 80 {
		return min(int(c.R), int(c.B)) > 110 && min(int(c.R), int(c.B))-int(c.G) >= 45
	}
	// Dominant blue chroma key check
	if int(key.B) > 160 && int(key.B)-max(int(key.R), int(key.G)) > 80 {
		return int(c.B) > 95 && int(c.B)-max(int(c.R), int(c.G)) >= 45
	}
	return false
}

func computeUnionForegroundBox(frames []*image.RGBA, key color.RGBA) image.Rectangle {
	first := frames[0].Bounds()
	minX, minY := first.Max.X, first.Max.Y
	maxX, maxY := first.Min.X, first.Min.Y
	found := false

	for _, fr := range frames {
		b := fr.Bounds()
		step := max(1, min(b.Dx(), b.Dy())/200)
		for y := b.Min.Y; y < b.Max.Y; y += step {
			for x := b.Min.X; x < b.Max.X; x += step {
				if !isChromaBackgroundPixel(fr.RGBAAt(x, y), key) {
					if x < minX {
						minX = x
					}
					if y < minY {
						minY = y
					}
					if x > maxX {
						maxX = x
					}
					if y > maxY {
						maxY = y
					}
					found = true
				}
			}
		}
	}
	if !found || maxX <= minX || maxY <= minY {
		return first
	}
	// Pad slightly to compensate for stride sampling
	pad := max(8, min(first.Dx(), first.Dy())/40)
	return image.Rect(
		max(first.Min.X, minX-pad),
		max(first.Min.Y, minY-pad),
		min(first.Max.X, maxX+pad),
		min(first.Max.Y, maxY+pad),
	)
}

func buildMotionThumb(fr *image.RGBA, box image.Rectangle, key color.RGBA, size int) []float64 {
	vec := make([]float64, size*size)
	bw := max(1, box.Dx())
	bh := max(1, box.Dy())
	for ty := 0; ty < size; ty++ {
		sy := box.Min.Y + (ty*bh)/size
		for tx := 0; tx < size; tx++ {
			sx := box.Min.X + (tx*bw)/size
			c := fr.RGBAAt(sx, sy)
			if isChromaBackgroundPixel(c, key) {
				vec[ty*size+tx] = 0
			} else {
				// Foreground presence + luma signal (high contrast against 0 background)
				luma := 0.299*float64(c.R) + 0.587*float64(c.G) + 0.114*float64(c.B)
				vec[ty*size+tx] = 64.0 + luma*0.75
			}
		}
	}
	return vec
}

func thumbRMSE(a, b []float64) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var sum float64
	for i := range a {
		d := a[i] - b[i]
		sum += d * d
	}
	return math.Sqrt(sum / float64(len(a)))
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
