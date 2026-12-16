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
	"encoding/base64"
	"image"
	"image/color"
	"math"
	"strings"
	"testing"

	"google.golang.org/genai/interactions/models/interactions"
)

func TestValidateVideoOptions(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		cfg, err := validateVideoOptions(VideoOptions{
			Prompt:     "Smooth 2D run cycle",
			FirstFrame: "anchor.png",
			LastFrame:  "anchor.png",
			OutPath:    "out.mp4",
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if cfg.modelID != modelOmni12Flash {
			t.Fatalf("modelID = %q, want %q", cfg.modelID, modelOmni12Flash)
		}
		if cfg.aspectRatio != "16:9" || cfg.resolution != "720p" || cfg.durationSec != 3 {
			t.Fatalf("unexpected defaults: %+v", cfg)
		}
		if !cfg.isI2V || len(cfg.imagePaths) != 2 {
			t.Fatalf("expected i2v with 2 images, got %+v", cfg)
		}
	})

	t.Run("rejects lastFrame without firstFrame", func(t *testing.T) {
		_, err := validateVideoOptions(VideoOptions{
			Prompt:    "run",
			LastFrame: "end.png",
			OutPath:   "out.mp4",
		})
		if err == nil || !strings.Contains(err.Error(), "lastFrame requires firstFrame") {
			t.Fatalf("expected lastFrame error, got %v", err)
		}
	})

	t.Run("rejects invalid duration and resolution", func(t *testing.T) {
		if _, err := validateVideoOptions(VideoOptions{Prompt: "run", OutPath: "out.mp4", DurationSec: 2}); err == nil {
			t.Fatal("expected duration < 3 error")
		}
		if _, err := validateVideoOptions(VideoOptions{Prompt: "run", OutPath: "out.mp4", DurationSec: 15}); err == nil {
			t.Fatal("expected duration > 10 error")
		}
		if _, err := validateVideoOptions(VideoOptions{Prompt: "run", OutPath: "out.mp4", Resolution: "4k"}); err == nil {
			t.Fatal("expected unsupported resolution error")
		}
		if _, err := validateVideoOptions(VideoOptions{Prompt: "run", OutPath: "out.mp4", AspectRatio: "1:1"}); err == nil {
			t.Fatal("expected unsupported aspectRatio error")
		}
	})
}

func TestExtractInteractionVideo(t *testing.T) {
	payload := []byte("fake-mp4-bytes-ftypisom")
	b64 := base64.StdEncoding.EncodeToString(payload)
	mime := interactions.VideoContentMimeTypeVideoMp4

	inter := &interactions.Interaction{
		OutputVideo: &interactions.VideoContent{
			Data:     &b64,
			MimeType: &mime,
		},
	}
	got, gotMime, err := extractInteractionVideo(inter)
	if err != nil {
		t.Fatalf("extractInteractionVideo failed: %v", err)
	}
	if string(got) != string(payload) || gotMime != "video/mp4" {
		t.Fatalf("got (%q, %q), want (%q, video/mp4)", string(got), gotMime, string(payload))
	}

	if _, _, err := extractInteractionVideo(&interactions.Interaction{}); err == nil {
		t.Fatal("expected error when no inline video payload is present")
	}
}

func makeSyntheticSpriteFrame(w, h int, legOffset int, chroma color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, chroma)
		}
	}
	body := color.RGBA{R: 35, G: 40, B: 60, A: 255}
	leg := color.RGBA{R: 180, G: 195, B: 220, A: 255}
	cx, cy := w/2, h/2
	// Static torso
	for y := cy - 28; y <= cy+8; y++ {
		for x := cx - 14; x <= cx+14; x++ {
			img.SetRGBA(x, y, body)
		}
	}
	// Moving legs driven by legOffset
	for y := cy + 9; y <= cy+34; y++ {
		for dx := -5; dx <= 5; dx++ {
			lx1 := cx + legOffset + dx
			lx2 := cx - legOffset + dx
			if lx1 >= 0 && lx1 < w {
				img.SetRGBA(lx1, y, leg)
			}
			if lx2 >= 0 && lx2 < w {
				img.SetRGBA(lx2, y, leg)
			}
		}
	}
	return img
}

func TestSelectBestSpriteFramesAndPackChromaGrid(t *testing.T) {
	green := color.RGBA{R: 0, G: 255, B: 0, A: 255}
	// 36 frames: 6 static intro frames + 2.5 clean 10-frame stride cycles + 5 static outro frames.
	frames := make([]*image.RGBA, 0, 36)
	for i := 0; i < 36; i++ {
		offset := 0
		if i >= 6 && i < 31 {
			phase := float64(i-6) * 2.0 * math.Pi / 10.0
			offset = int(math.Round(18.0 * math.Sin(phase)))
		}
		frames = append(frames, makeSyntheticSpriteFrame(160, 120, offset, green))
	}

	selected, indices, err := SelectBestSpriteFrames(frames, 10, "#00FF00", true)
	if err != nil {
		t.Fatalf("SelectBestSpriteFrames looping failed: %v", err)
	}
	if len(selected) != 10 || len(indices) != 10 {
		t.Fatalf("expected 10 selected frames, got %d", len(selected))
	}
	// Must skip static intro frames (0..5) and pick an active contiguous 10-frame cycle.
	if indices[0] < 6 {
		t.Fatalf("expected looping selector to skip static intro frames, got indices=%v", indices)
	}
	for i := 1; i < len(indices); i++ {
		if indices[i] != indices[i-1]+1 {
			t.Fatalf("expected contiguous loop indices, got %v", indices)
		}
	}

	// Pack into Layer 2 5x2 opaque chroma sheet (1920x768)
	grid, err := PackFramesToChromaGrid(selected, 5, 2, 128, 128, "#00FF00")
	if err != nil {
		t.Fatalf("PackFramesToChromaGrid failed: %v", err)
	}
	if grid.Bounds().Dx() != 640 || grid.Bounds().Dy() != 256 {
		t.Fatalf("unexpected grid size: %v", grid.Bounds())
	}
	// Every pixel in Layer 2 must be 100% opaque (A==255) for NB3 binary-mask compatibility.
	for off := 3; off < len(grid.Pix); off += 4 {
		if grid.Pix[off] != 255 {
			t.Fatalf("found non-opaque pixel in Layer 2 chroma grid at alpha offset %d: A=%d", off, grid.Pix[off])
		}
	}
	// Corner must match pure chroma green.
	corner := grid.RGBAAt(0, 0)
	if corner != green {
		t.Fatalf("expected pure green chroma corner %+v, got %+v", green, corner)
	}

	// One-shot selection trims leading/trailing static frames and spans the active arc.
	oneShot, osIdx, err := SelectBestSpriteFrames(frames, 6, "#00FF00", false)
	if err != nil {
		t.Fatalf("SelectBestSpriteFrames one-shot failed: %v", err)
	}
	if len(oneShot) != 6 || osIdx[0] < 5 || osIdx[len(osIdx)-1] > 32 {
		t.Fatalf("expected one-shot indices inside active motion span, got %v", osIdx)
	}
}
