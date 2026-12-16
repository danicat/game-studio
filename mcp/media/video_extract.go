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
	"bytes"
	"context"
	"fmt"
	"image"
	"image/draw"
	_ "image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// ExtractVideoFrames decodes an MP4 clip into RGBA frames sampled at fps (default 12 fps).
// Uses ffmpeg when installed on PATH (or FFMPEG_PATH), or Apple's native AVFoundation on macOS.
// Fails fast with an actionable error if no native decoder or ffmpeg binary is available.
func ExtractVideoFrames(ctx context.Context, mp4Path string, fps int) ([]*image.RGBA, error) {
	trimmed := strings.TrimSpace(mp4Path)
	if trimmed == "" {
		return nil, fmt.Errorf("video path is required for frame extraction")
	}
	if _, err := os.Stat(trimmed); err != nil {
		return nil, fmt.Errorf("video file %q: %w", trimmed, err)
	}
	if fps <= 0 {
		fps = 12
	}
	if fps > 60 {
		fps = 60
	}

	if ffmpegBin := findFFmpegBinary(); ffmpegBin != "" {
		return extractFramesFFmpeg(ctx, ffmpegBin, trimmed, fps)
	}
	if nativeExtractorAvailable() {
		return extractFramesNative(ctx, trimmed, fps)
	}

	return nil, fmt.Errorf(
		"ffmpeg is required to extract sprite frames from Gemini Omni 1.2 Flash MP4 video on %s (not found on PATH or FFMPEG_PATH). Install ffmpeg and retry",
		runtime.GOOS,
	)
}

func findFFmpegBinary() string {
	if envBin := strings.TrimSpace(os.Getenv("FFMPEG_PATH")); envBin != "" {
		if info, err := os.Stat(envBin); err == nil && !info.IsDir() {
			return envBin
		}
	}
	if p, err := exec.LookPath("ffmpeg"); err == nil && p != "" {
		return p
	}
	candidates := []string{
		"/opt/homebrew/bin/ffmpeg",
		"/usr/local/bin/ffmpeg",
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, "homebrew", "bin", "ffmpeg"))
	}
	for _, cand := range candidates {
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	return ""
}

func extractFramesFFmpeg(ctx context.Context, ffmpegBin, mp4Path string, fps int) ([]*image.RGBA, error) {
	tmpDir, err := os.MkdirTemp("", "agy-omni-frames-*")
	if err != nil {
		return nil, fmt.Errorf("create temp frame dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	pattern := filepath.Join(tmpDir, "frame_%04d.png")
	cmd := exec.CommandContext(
		ctx,
		ffmpegBin,
		"-v", "error",
		"-y",
		"-i", mp4Path,
		"-vf", fmt.Sprintf("fps=%d", fps),
		pattern,
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg != "" {
			return nil, fmt.Errorf("ffmpeg frame extraction failed: %w (%s)", err, msg)
		}
		return nil, fmt.Errorf("ffmpeg frame extraction failed: %w", err)
	}

	return loadExtractedPNGDir(tmpDir)
}

func loadExtractedPNGDir(dir string) ([]*image.RGBA, error) {
	matches, err := filepath.Glob(filepath.Join(dir, "frame_*.png"))
	if err != nil {
		return nil, fmt.Errorf("scan extracted frames: %w", err)
	}
	sort.Strings(matches)
	if len(matches) == 0 {
		return nil, fmt.Errorf("no frames extracted from MP4 video")
	}

	frames := make([]*image.RGBA, 0, len(matches))
	for _, p := range matches {
		f, err := os.Open(p)
		if err != nil {
			return nil, fmt.Errorf("open extracted frame %q: %w", p, err)
		}
		img, _, decErr := image.Decode(f)
		_ = f.Close()
		if decErr != nil {
			return nil, fmt.Errorf("decode extracted frame %q: %w", p, decErr)
		}
		frames = append(frames, imageToRGBA(img))
	}
	return frames, nil
}

func imageToRGBA(src image.Image) *image.RGBA {
	if existing, ok := src.(*image.RGBA); ok && existing.Bounds().Min == (image.Point{}) {
		return existing
	}
	b := src.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Src)
	return dst
}
