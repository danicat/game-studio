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
