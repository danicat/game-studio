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
	"encoding/json"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func makeSyntheticSpriteSheet(t *testing.T) *CompiledSprite {
	t.Helper()
	raw := image.NewRGBA(image.Rect(0, 0, 64, 32))
	bg1 := color.RGBA{R: 240, G: 240, B: 240, A: 255}
	bg2 := color.RGBA{R: 228, G: 228, B: 228, A: 255}
	for y := range 32 {
		for x := range 64 {
			if ((x/4)+(y/4))%2 == 0 {
				raw.SetRGBA(x, y, bg1)
			} else {
				raw.SetRGBA(x, y, bg2)
			}
		}
	}

	cols := []color.RGBA{
		{R: 30, G: 40, B: 90, A: 255},
		{R: 60, G: 110, B: 190, A: 255},
		{R: 130, G: 200, B: 250, A: 255},
		{R: 230, G: 248, B: 255, A: 255},
	}
	for _, xOff := range []int{6, 48} {
		for y := 8; y < 26; y++ {
			for x := xOff; x < xOff+10; x++ {
				step := (y - 8) * 4 / 18
				raw.SetRGBA(x, y, cols[step])
			}
		}
	}

	cs, err := NormalizeMultiSpriteSheets([]image.Image{raw}, NormalizeOptions{
		Title:          "Synthetic Knight",
		FrameWidth:     32,
		FrameHeight:    32,
		ColorTolerance: 20,
		AutoCenterX:    true,
		GroundBottom:   true,
		BottomPadding:  2,
		Tags: []CompiledTag{
			{Name: "idle", FromFrame: 0, ToFrame: 1, Frames: 2, DurationMs: 120, Loop: "forward"},
		},
	})
	if err != nil {
		t.Fatalf("NormalizeMultiSpriteSheets failed: %v", err)
	}
	return cs
}

func TestPremultiplyAndValidateRGBA(t *testing.T) {
	c := PremultiplyRGBA(200, 100, 50, 128)
	if c.A != 128 || c.R > c.A || c.G > c.A || c.B > c.A {
		t.Fatalf("PremultiplyRGBA violated R,G,B <= A: %+v", c)
	}
	zero := PremultiplyRGBA(255, 255, 255, 0)
	if zero != (color.RGBA{0, 0, 0, 0}) {
		t.Fatalf("expected transparent zero pixel, got %+v", zero)
	}

	badImg := image.NewRGBA(image.Rect(0, 0, 2, 2))
	badImg.SetRGBA(0, 0, color.RGBA{R: 255, G: 0, B: 0, A: 100})
	if err := ValidatePremultipliedRGBA(badImg); err == nil {
		t.Fatal("expected ValidatePremultipliedRGBA to reject R > A pixel")
	}

	goodImg := image.NewRGBA(image.Rect(0, 0, 2, 2))
	goodImg.SetRGBA(0, 0, PremultiplyRGBA(255, 0, 0, 100))
	if err := ValidatePremultipliedRGBA(goodImg); err != nil {
		t.Fatalf("unexpected ValidatePremultipliedRGBA error: %v", err)
	}
}

func TestNormalizeSpriteSheet(t *testing.T) {
	cs := makeSyntheticSpriteSheet(t)
	if len(cs.Frames) != 2 {
		t.Fatalf("expected 2 normalized frames, got %d", len(cs.Frames))
	}
	if c := cs.Frames[0].RGBAAt(0, 0); c.A != 0 {
		t.Fatalf("expected transparent corner after background strip, got %+v", c)
	}
	rep := ValidateSprite(cs)
	if !rep.Passed {
		t.Fatalf("normalized sprite failed ValidateSprite: %v", rep.Issues)
	}
	if math.Abs(rep.CenterOfMassX-16.0) > 1.5 {
		t.Fatalf("expected auto-centered CenterOfMassX near 16.0, got %.2f", rep.CenterOfMassX)
	}
}

func TestAsepriteBinaryExportAndRoundTrip(t *testing.T) {
	cs := makeSyntheticSpriteSheet(t)
	tmp := t.TempDir()
	asePath := filepath.Join(tmp, "knight.aseprite")

	if err := ExportAseprite(asePath, cs); err != nil {
		t.Fatalf("ExportAseprite failed: %v", err)
	}
	imported, err := ImportAseprite(asePath)
	if err != nil {
		t.Fatalf("ImportAseprite failed: %v", err)
	}
	if imported.FrameW != cs.FrameW || imported.FrameH != cs.FrameH {
		t.Fatalf("imported frame size %dx%d != %dx%d", imported.FrameW, imported.FrameH, cs.FrameW, cs.FrameH)
	}
	if len(imported.Frames) != len(cs.Frames) {
		t.Fatalf("imported frame count %d != %d", len(imported.Frames), len(cs.Frames))
	}
	if len(imported.Tags) != len(cs.Tags) || imported.Tags[0].Name != "idle" {
		t.Fatalf("imported tags mismatch: %+v", imported.Tags)
	}
}

func TestExportPNGAndJSONManifest(t *testing.T) {
	cs := makeSyntheticSpriteSheet(t)
	tmp := t.TempDir()
	pngPath := filepath.Join(tmp, "knight.png")
	jsonPath := filepath.Join(tmp, "knight.json")

	if err := ExportPNGSheet(pngPath, jsonPath, cs); err != nil {
		t.Fatalf("ExportPNGSheet failed: %v", err)
	}
	raw, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatalf("read manifest JSON: %v", err)
	}
	var manifest AsepriteSheetJSON
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("unmarshal manifest JSON: %v", err)
	}
	if len(manifest.Frames) != len(cs.Frames) {
		t.Fatalf("expected %d JSON frames, got %d", len(cs.Frames), len(manifest.Frames))
	}
	if len(manifest.Meta.FrameTags) != len(cs.Tags) {
		t.Fatalf("expected %d JSON frameTags, got %d", len(cs.Tags), len(manifest.Meta.FrameTags))
	}
}

func TestPremultiplyHelpersAndLoopModes(t *testing.T) {
	// Exact premultiplied math: (200*128 + 127)/255 = 100, (100*128 + 127)/255 = 50, (50*128 + 127)/255 = 25.
	got := PremultiplyRGBA(200, 100, 50, 128)
	want := color.RGBA{R: 100, G: 50, B: 25, A: 128}
	if got != want {
		t.Fatalf("PremultiplyRGBA(200,100,50,128) = %+v, want %+v", got, want)
	}
	full := PremultiplyRGBA(10, 20, 30, 255)
	if full != (color.RGBA{R: 10, G: 20, B: 30, A: 255}) {
		t.Fatalf("PremultiplyRGBA opaque = %+v", full)
	}
	if hex := FormatHexColor(color.RGBA{R: 0x0A, G: 0xBC, B: 0x05, A: 0xFF}); hex != "#0ABC05" {
		t.Fatalf("FormatHexColor = %q, want #0ABC05", hex)
	}
	if clampUint8(-5) != 0 || clampUint8(0) != 0 || clampUint8(42) != 42 || clampUint8(255) != 255 || clampUint8(300) != 255 {
		t.Fatal("clampUint8 boundary failure")
	}
	for in, exp := range map[string]string{
		"reverse":   "reverse",
		"REVERSE":   "reverse",
		"pingpong":  "pingpong",
		"ping-pong": "pingpong",
		"forward":   "forward",
		"other":     "forward",
	} {
		if gotMode := FormatLoopMode(in); gotMode != exp {
			t.Fatalf("FormatLoopMode(%q) = %q, want %q", in, gotMode, exp)
		}
	}

	if err := ValidatePremultipliedRGBA(nil); err == nil {
		t.Fatal("expected nil image to fail ValidatePremultipliedRGBA")
	}
	// Check G > A and B > A violations and exact equality R==G==B==A acceptance.
	for _, bad := range []color.RGBA{
		{R: 50, G: 51, B: 50, A: 50},
		{R: 50, G: 50, B: 51, A: 50},
	} {
		img := image.NewRGBA(image.Rect(0, 0, 1, 1))
		img.SetRGBA(0, 0, bad)
		if err := ValidatePremultipliedRGBA(img); err == nil {
			t.Fatalf("expected un-premultiplied %+v to fail", bad)
		}
	}
	eqImg := image.NewRGBA(image.Rect(0, 0, 1, 1))
	eqImg.SetRGBA(0, 0, color.RGBA{R: 50, G: 50, B: 50, A: 50})
	if err := ValidatePremultipliedRGBA(eqImg); err != nil {
		t.Fatalf("expected R==G==B==A to pass: %v", err)
	}

	// PremultiplyRGBA exact rounding boundaries (+127/255):
	// (2*64+127)/255 = 1, (1*64+127)/255 = 0; (1*127+127)/255 = 0, (2*127+127)/255 = 1.
	if got := PremultiplyRGBA(2, 1, 2, 64); got != (color.RGBA{R: 1, G: 0, B: 1, A: 64}) {
		t.Fatalf("PremultiplyRGBA(2,1,2,64) = %+v, want {1 0 1 64}", got)
	}
	if got := PremultiplyRGBA(1, 2, 1, 127); got != (color.RGBA{R: 0, G: 1, B: 0, A: 127}) {
		t.Fatalf("PremultiplyRGBA(1,2,1,127) = %+v, want {0 1 0 127}", got)
	}
	if got := PremultiplyRGBA(10, 20, 30, 0); got != (color.RGBA{0, 0, 0, 0}) {
		t.Fatalf("PremultiplyRGBA(a=0) = %+v, want zero", got)
	}
	if got := PremultiplyRGBA(10, 20, 30, 255); got != (color.RGBA{10, 20, 30, 255}) {
		t.Fatalf("PremultiplyRGBA(a=255) = %+v, want {10 20 30 255}", got)
	}

	// collectUniqueColors always starts with transparent {0,0,0,0} and deduplicates pixels across bounds.
	cImg := image.NewRGBA(image.Rect(0, 0, 2, 2))
	c1 := color.RGBA{R: 10, G: 20, B: 30, A: 255}
	c2 := color.RGBA{R: 200, G: 100, B: 50, A: 255}
	cImg.SetRGBA(0, 0, c1)
	cImg.SetRGBA(1, 0, c1) // duplicate
	cImg.SetRGBA(1, 1, c2)
	uniq := collectUniqueColors(cImg)
	if len(uniq) != 3 || uniq[0] != (color.RGBA{0, 0, 0, 0}) || uniq[1] != c1 || uniq[2] != c2 {
		t.Fatalf("collectUniqueColors = %+v, want [trans, c1, c2]", uniq)
	}
}

func makeShadedFrame(w, h, x0, y0, x1, y1 int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	shades := []color.RGBA{
		{R: 20, G: 20, B: 20, A: 255},
		{R: 120, G: 120, B: 120, A: 255},
		{R: 240, G: 240, B: 240, A: 255},
	}
	idx := 0
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			img.SetRGBA(x, y, shades[idx%len(shades)])
			idx++
		}
	}
	return img
}

func TestValidateSpriteBoundariesAndFailureModes(t *testing.T) {
	// 1. Nil / empty / invalid dimensions.
	if rep := ValidateSprite(nil); rep.Passed || rep.PremultipliedClean {
		t.Fatalf("expected nil CompiledSprite to fail: %+v", rep)
	}
	validFr := makeShadedFrame(10, 10, 2, 2, 8, 8)
	if rep := ValidateSprite(&CompiledSprite{FrameW: 0, FrameH: 10, Frames: []*image.RGBA{validFr}, SheetRGBA: validFr}); rep.Passed {
		t.Fatalf("expected 0-width sprite to fail: %+v", rep)
	}

	// 2. Exact metrics on a clean 10x10 sprite with 6x6 centered box (x=2..7, y=2..7):
	// fill=36%, opaque=36%, centerOfMass=(5.0, 5.0), luminanceSteps=3.
	clean := &CompiledSprite{
		Type:      "sprite",
		FrameW:    10,
		FrameH:    10,
		Frames:    []*image.RGBA{validFr},
		SheetRGBA: validFr,
		Tags:      []CompiledTag{{Name: "idle", FromFrame: 0, ToFrame: 0, Frames: 1, DurationMs: 100, Loop: "forward"}},
	}
	rep := ValidateSprite(clean)
	if !rep.Passed || rep.FillRatioPct != 36.0 || rep.OpaquePixelPct != 36.0 || rep.CenterOfMassX != 5.0 || rep.CenterOfMassY != 5.0 || rep.LuminanceSteps != 3 {
		t.Fatalf("unexpected clean ValidateSprite report: %+v", rep)
	}

	// 3. Un-premultiplied sheet & frame pixels fail.
	badSheet := image.NewRGBA(image.Rect(0, 0, 10, 10))
	badSheet.SetRGBA(5, 5, color.RGBA{R: 200, G: 0, B: 0, A: 10})
	if r := ValidateSprite(&CompiledSprite{Type: "sprite", FrameW: 10, FrameH: 10, Frames: []*image.RGBA{validFr}, SheetRGBA: badSheet, Tags: clean.Tags}); r.Passed || r.PremultipliedClean {
		t.Fatalf("expected un-premultiplied sheet to fail: %+v", r)
	}
	if r := ValidateSprite(&CompiledSprite{Type: "sprite", FrameW: 10, FrameH: 10, Frames: []*image.RGBA{badSheet}, SheetRGBA: validFr, Tags: clean.Tags}); r.Passed || r.PremultipliedClean {
		t.Fatalf("expected un-premultiplied frame to fail: %+v", r)
	}

	// 4. Empty frame, too-small fill (<8%), too-large fill (>92%), off-center CoM, low contrast (<3 lum steps).
	emptyFr := image.NewRGBA(image.Rect(0, 0, 10, 10))
	if r := ValidateSprite(&CompiledSprite{Type: "sprite", FrameW: 10, FrameH: 10, Frames: []*image.RGBA{emptyFr}, SheetRGBA: validFr, Tags: clean.Tags}); r.Passed {
		t.Fatalf("expected empty frame to fail: %+v", r)
	}
	tinyFr := makeShadedFrame(10, 10, 4, 4, 6, 6) // 4% fill < 8%
	if r := ValidateSprite(&CompiledSprite{Type: "sprite", FrameW: 10, FrameH: 10, Frames: []*image.RGBA{tinyFr}, SheetRGBA: tinyFr, Tags: clean.Tags}); r.Passed {
		t.Fatalf("expected <8%% fill sprite to fail: %+v", r)
	}
	fullFr := makeShadedFrame(10, 10, 0, 0, 10, 10) // 100% fill > 92%
	if r := ValidateSprite(&CompiledSprite{Type: "sprite", FrameW: 10, FrameH: 10, Frames: []*image.RGBA{fullFr}, SheetRGBA: fullFr, Tags: clean.Tags}); r.Passed {
		t.Fatalf("expected >92%% fill sprite to fail: %+v", r)
	}
	leftFr := makeShadedFrame(10, 10, 0, 0, 1, 9) // CoM X = 0.5 < 1.8
	if r := ValidateSprite(&CompiledSprite{Type: "sprite", FrameW: 10, FrameH: 10, Frames: []*image.RGBA{leftFr}, SheetRGBA: leftFr, Tags: clean.Tags}); r.Passed {
		t.Fatalf("expected off-center left sprite to fail: %+v", r)
	}
	rightFr := makeShadedFrame(10, 10, 9, 0, 10, 9) // CoM X = 9.5 > 8.2
	if r := ValidateSprite(&CompiledSprite{Type: "sprite", FrameW: 10, FrameH: 10, Frames: []*image.RGBA{rightFr}, SheetRGBA: rightFr, Tags: clean.Tags}); r.Passed {
		t.Fatalf("expected off-center right sprite to fail: %+v", r)
	}
	flatFr := image.NewRGBA(image.Rect(0, 0, 10, 10))
	for y := 2; y < 8; y++ {
		for x := 2; x < 8; x++ {
			flatFr.SetRGBA(x, y, color.RGBA{R: 100, G: 100, B: 100, A: 255})
		}
	}
	if r := ValidateSprite(&CompiledSprite{Type: "sprite", FrameW: 10, FrameH: 10, Frames: []*image.RGBA{flatFr}, SheetRGBA: flatFr, Tags: clean.Tags}); r.Passed {
		t.Fatalf("expected <3 luminance steps to fail: %+v", r)
	}

	// 5. Tileset fill boundary (<50% fails, >=50% passes).
	if r := ValidateSprite(&CompiledSprite{Type: "tileset", FrameW: 10, FrameH: 10, Frames: []*image.RGBA{validFr}, SheetRGBA: validFr, Tags: clean.Tags}); r.Passed {
		t.Fatalf("expected 36%% fill tileset to fail: %+v", r)
	}
	tileOK := makeShadedFrame(10, 10, 0, 0, 10, 5) // 50% fill
	if r := ValidateSprite(&CompiledSprite{Type: "tileset", FrameW: 10, FrameH: 10, Frames: []*image.RGBA{tileOK}, SheetRGBA: tileOK, Tags: clean.Tags}); !r.Passed {
		t.Fatalf("expected 50%% fill tileset to pass: %+v", r)
	}

	// 6. Missing tags, out-of-bounds tag range, and non-positive duration fail.
	if r := ValidateSprite(&CompiledSprite{Type: "sprite", FrameW: 10, FrameH: 10, Frames: []*image.RGBA{validFr}, SheetRGBA: validFr}); r.Passed {
		t.Fatalf("expected tagless sprite to fail: %+v", r)
	}
	for _, badTag := range []CompiledTag{
		{Name: "neg", FromFrame: -1, ToFrame: 0, DurationMs: 100},
		{Name: "inv", FromFrame: 1, ToFrame: 0, DurationMs: 100},
		{Name: "oob", FromFrame: 0, ToFrame: 2, DurationMs: 100},
		{Name: "zero_dur", FromFrame: 0, ToFrame: 0, DurationMs: 0},
	} {
		if r := ValidateSprite(&CompiledSprite{Type: "sprite", FrameW: 10, FrameH: 10, Frames: []*image.RGBA{validFr}, SheetRGBA: validFr, Tags: []CompiledTag{badTag}}); r.Passed {
			t.Fatalf("expected invalid tag %+v to fail: %+v", badTag, r)
		}
	}
}
