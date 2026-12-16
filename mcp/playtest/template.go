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

package playtest

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"sync"
)

var (
	refTemplateOnce  sync.Once
	refTemplateBytes []byte
)

// CharacterReferenceTemplatePNG returns a clean 1920x1080 character turnaround template PNG
// with 4 aligned view slots (Front, Right Side Profile, 3/4 View, Back), horizontal proportion
// guidelines (head, shoulders, waist, foot baseline), and 6 palette swatch boxes.
func CharacterReferenceTemplatePNG() []byte {
	refTemplateOnce.Do(func() {
		refTemplateBytes = buildCharacterRefTemplatePNG()
	})
	out := make([]byte, len(refTemplateBytes))
	copy(out, refTemplateBytes)
	return out
}

func buildCharacterRefTemplatePNG() []byte {
	const (
		w = 1920
		h = 1080
	)
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	bg := color.RGBA{R: 244, G: 246, B: 250, A: 255}
	draw.Draw(img, img.Bounds(), &image.Uniform{bg}, image.Point{}, draw.Src)

	panelBg := color.RGBA{R: 255, G: 255, B: 255, A: 255}
	borderCol := color.RGBA{R: 186, G: 196, B: 214, A: 255}
	guideCol := color.RGBA{R: 204, G: 216, B: 236, A: 255}
	centerCol := color.RGBA{R: 174, G: 196, B: 235, A: 255}
	footCol := color.RGBA{R: 235, G: 102, B: 102, A: 255}
	labelCol := color.RGBA{R: 72, G: 84, B: 106, A: 255}
	accentCol := color.RGBA{R: 62, G: 120, B: 224, A: 255}

	// 4 turnaround view panels across top area
	const (
		padX   = 60
		gapX   = 32
		topY   = 76
		panelH = 776
		cols   = 4
	)
	panelW := (w - 2*padX - (cols-1)*gapX) / cols
	labels := []string{"FRONT", "SIDE RIGHT", "3/4 VIEW", "BACK"}

	// Horizontal anatomy guide Y positions inside panels
	headY := topY + 115
	shoulderY := topY + 280
	waistY := topY + 465
	footY := topY + panelH - 58

	for i := 0; i < cols; i++ {
		x0 := padX + i*(panelW+gapX)
		y0 := topY
		x1 := x0 + panelW
		y1 := y0 + panelH
		draw.Draw(img, image.Rect(x0, y0, x1, y1), &image.Uniform{panelBg}, image.Point{}, draw.Src)
		strokeRect(img, x0, y0, x1, y1, 2, borderCol)

		// Highlight SIDE RIGHT panel softly (primary sprite anchor pose)
		if i == 1 {
			strokeRect(img, x0, y0, x1, y1, 3, accentCol)
		}

		// Vertical center spine (dashed)
		cx := (x0 + x1) / 2
		drawDashedVLine(img, cx, y0+54, footY, centerCol)

		// Horizontal proportion guides (dashed)
		drawDashedHLine(img, x0+24, x1-24, headY, guideCol)
		drawDashedHLine(img, x0+24, x1-24, shoulderY, guideCol)
		drawDashedHLine(img, x0+24, x1-24, waistY, guideCol)

		// Solid red foot baseline
		drawThickHLine(img, x0+24, x1-24, footY, 2, footCol)

		// Header label centered inside top of panel
		col := labelCol
		if i == 1 {
			col = accentCol
		}
		drawBitmapTextCentered(img, cx, y0+22, labels[i], 3, col)
	}

	// Title header at top left
	drawBitmapText(img, padX, 24, "CHARACTER REFERENCE TEMPLATE  1920X1080", 3, labelCol)

	// Bottom Palette Swatches bar
	swatchTop := topY + panelH + 46
	swatchH := 118
	draw.Draw(img, image.Rect(padX, swatchTop, w-padX, swatchTop+swatchH), &image.Uniform{panelBg}, image.Point{}, draw.Src)
	strokeRect(img, padX, swatchTop, w-padX, swatchTop+swatchH, 2, borderCol)
	drawBitmapText(img, padX+28, swatchTop+48, "COLOR PALETTE", 3, labelCol)

	swatchStartX := padX + 360
	swatchW := 180
	swatchGap := 28
	for s := 0; s < 6; s++ {
		sx0 := swatchStartX + s*(swatchW+swatchGap)
		sy0 := swatchTop + 24
		sx1 := sx0 + swatchW
		sy1 := swatchTop + swatchH - 24
		draw.Draw(img, image.Rect(sx0, sy0, sx1, sy1), &image.Uniform{bg}, image.Point{}, draw.Src)
		strokeRect(img, sx0, sy0, sx1, sy1, 2, borderCol)
	}

	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func strokeRect(img *image.RGBA, x0, y0, x1, y1, thickness int, c color.RGBA) {
	for t := 0; t < thickness; t++ {
		for x := x0; x < x1; x++ {
			img.SetRGBA(x, y0+t, c)
			img.SetRGBA(x, y1-1-t, c)
		}
		for y := y0; y < y1; y++ {
			img.SetRGBA(x0+t, y, c)
			img.SetRGBA(x1-1-t, y, c)
		}
	}
}

func drawThickHLine(img *image.RGBA, x0, x1, y, thickness int, c color.RGBA) {
	for t := 0; t < thickness; t++ {
		for x := x0; x <= x1; x++ {
			img.SetRGBA(x, y+t, c)
		}
	}
}

func drawDashedHLine(img *image.RGBA, x0, x1, y int, c color.RGBA) {
	for x := x0; x <= x1; x++ {
		if ((x - x0) / 10) % 2 == 0 {
			img.SetRGBA(x, y, c)
			img.SetRGBA(x, y+1, c)
		}
	}
}

func drawDashedVLine(img *image.RGBA, x, y0, y1 int, c color.RGBA) {
	for y := y0; y <= y1; y++ {
		if ((y - y0) / 10) % 2 == 0 {
			img.SetRGBA(x, y, c)
			img.SetRGBA(x+1, y, c)
		}
	}
}

// Minimal 5x7 uppercase bitmap font for clean template labels with zero external font dependencies.
var tinyFont5x7 = map[rune][7]string{
	'A': {"01110", "10001", "10001", "11111", "10001", "10001", "10001"},
	'B': {"11110", "10001", "10001", "11110", "10001", "10001", "11110"},
	'C': {"01111", "10000", "10000", "10000", "10000", "10000", "01111"},
	'D': {"11110", "10001", "10001", "10001", "10001", "10001", "11110"},
	'E': {"11111", "10000", "10000", "11110", "10000", "10000", "11111"},
	'F': {"11111", "10000", "10000", "11110", "10000", "10000", "10000"},
	'G': {"01111", "10000", "10000", "10111", "10001", "10001", "01111"},
	'H': {"10001", "10001", "10001", "11111", "10001", "10001", "10001"},
	'I': {"11111", "00100", "00100", "00100", "00100", "00100", "11111"},
	'K': {"10001", "10010", "10100", "11000", "10100", "10010", "10001"},
	'L': {"10000", "10000", "10000", "10000", "10000", "10000", "11111"},
	'M': {"10001", "11011", "10101", "10001", "10001", "10001", "10001"},
	'N': {"10001", "11001", "10101", "10011", "10001", "10001", "10001"},
	'O': {"01110", "10001", "10001", "10001", "10001", "10001", "01110"},
	'P': {"11110", "10001", "10001", "11110", "10000", "10000", "10000"},
	'R': {"11110", "10001", "10001", "11110", "10100", "10010", "10001"},
	'S': {"01111", "10000", "10000", "01110", "00001", "00001", "11110"},
	'T': {"11111", "00100", "00100", "00100", "00100", "00100", "00100"},
	'V': {"10001", "10001", "10001", "10001", "10001", "01010", "00100"},
	'W': {"10001", "10001", "10001", "10001", "10101", "11011", "10001"},
	'X': {"10001", "10001", "01010", "00100", "01010", "10001", "10001"},
	'0': {"01110", "10011", "10101", "10101", "11001", "10001", "01110"},
	'1': {"00100", "01100", "00100", "00100", "00100", "00100", "01110"},
	'2': {"01110", "10001", "00001", "00110", "01000", "10000", "11111"},
	'3': {"11110", "00001", "00001", "01110", "00001", "00001", "11110"},
	'4': {"00010", "00110", "01010", "10010", "11111", "00010", "00010"},
	'8': {"01110", "10001", "10001", "01110", "10001", "10001", "01110"},
	'9': {"01110", "10001", "10001", "01111", "00001", "00001", "01110"},
	'/': {"00001", "00010", "00010", "00100", "01000", "01000", "10000"},
	' ': {"00000", "00000", "00000", "00000", "00000", "00000", "00000"},
}

func drawBitmapText(img *image.RGBA, x, y int, text string, scale int, c color.RGBA) {
	cx := x
	for _, r := range text {
		glyph, ok := tinyFont5x7[r]
		if !ok {
			cx += 6 * scale
			continue
		}
		for row := 0; row < 7; row++ {
			for col := 0; col < 5; col++ {
				if glyph[row][col] == '1' {
					for dy := 0; dy < scale; dy++ {
						for dx := 0; dx < scale; dx++ {
							img.SetRGBA(cx+col*scale+dx, y+row*scale+dy, c)
						}
					}
				}
			}
		}
		cx += 6 * scale
	}
}

func drawBitmapTextCentered(img *image.RGBA, centerX, y int, text string, scale int, c color.RGBA) {
	w := len(text) * 6 * scale
	drawBitmapText(img, centerX-w/2, y, text, scale, c)
}
