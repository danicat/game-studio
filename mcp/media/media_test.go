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
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"google.golang.org/genai"
)

func clearAuthEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"GEMINI_API_KEY",
		"GOOGLE_API_KEY",
		"GOOGLE_CLOUD_PROJECT",
		"GCP_PROJECT",
		"GOOGLE_CLOUD_LOCATION",
		"GOOGLE_CLOUD_REGION",
		"GOOGLE_GENAI_USE_ENTERPRISE",
		"GOOGLE_GENAI_USE_VERTEXAI",
		"GOOGLE_APPLICATION_CREDENTIALS",
		"GOOGLE_GEMINI_BASE_URL",
		"GOOGLE_VERTEX_BASE_URL",
	} {
		t.Setenv(key, "")
	}
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", filepath.Join(t.TempDir(), "nonexistent_adc.json"))
}

func makeValidWAV(t *testing.T, sampleRate uint32, channels, bitsPerSample uint16, dataBytes int) []byte {
	t.Helper()
	var buf bytes.Buffer
	blockAlign := channels * (bitsPerSample / 8)
	byteRate := sampleRate * uint32(blockAlign)
	riffSize := uint32(36 + dataBytes)
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, riffSize)
	buf.WriteString("WAVE")
	buf.WriteString("fmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1)) // PCM
	_ = binary.Write(&buf, binary.LittleEndian, channels)
	_ = binary.Write(&buf, binary.LittleEndian, sampleRate)
	_ = binary.Write(&buf, binary.LittleEndian, byteRate)
	_ = binary.Write(&buf, binary.LittleEndian, blockAlign)
	_ = binary.Write(&buf, binary.LittleEndian, bitsPerSample)
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(dataBytes))
	buf.Write(make([]byte, dataBytes))
	return buf.Bytes()
}

func makeTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 255, G: 0, B: 128, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode test PNG: %v", err)
	}
	return buf.Bytes()
}

func TestImageModelResolutionAndValidation(t *testing.T) {
	validModels := map[string]string{
		"":                     modelNanoBanana3,
		"nano-banana-3":        modelNanoBanana3,
		"gemini-nano-banana-3": modelNanoBanana3,
	}
	for input, want := range validModels {
		got, err := resolveImageModel(input)
		if err != nil {
			t.Fatalf("resolveImageModel(%q) unexpected error: %v", input, err)
		}
		if got != want {
			t.Fatalf("resolveImageModel(%q) = %q, want %q", input, got, want)
		}
	}

	for _, imagen := range []string{"imagen-4.0-generate-001", "imagen-3.0-generate-002"} {
		_, err := resolveImageModel(imagen)
		if err == nil || !strings.Contains(err.Error(), "August 17, 2026") {
			t.Fatalf("expected Imagen shutdown error for %q, got %v", imagen, err)
		}
	}

	for _, retired := range []string{
		"nano-banana",
		"nano-banana-2",
		"nano-banana-2.1",
		"nano-banana-2-1",
		"nano-banana-2-lite",
		"nano-banana-lite",
		"nano-banana-pro",
		"gemini-2.5-flash-image",
		"gemini-nano-banana-2.1",
		"gemini-3.1-flash-image",
		"gemini-3.1-flash-lite-image",
		"gemini-3-pro-image",
		"gemini-3-pro-image-preview",
	} {
		_, err := resolveImageModel(retired)
		if err == nil || !strings.Contains(err.Error(), "nano-banana-3") {
			t.Fatalf("expected previous/retired model error pointing to nano-banana-3 for %q, got %v", retired, err)
		}
	}

	if _, err := resolveImageModel("unknown-banana"); err == nil {
		t.Fatal("expected error for unknown image model")
	}
}

func TestImageCapabilityGuards(t *testing.T) {
	// Legacy 512 / 512px rejected with guidance to use 512x512.
	for _, res := range []string{"512", "512px"} {
		if _, err := validateImageOptions(ImageOptions{
			Prompt:     "pixel art hero",
			OutPath:    "out.png",
			Resolution: res,
		}); err == nil || !strings.Contains(err.Error(), "512x512") {
			t.Fatalf("expected %q rejection pointing to 512x512, got %v", res, err)
		}
	}

	// Custom WxH pixel dimensions supported (without aspectRatio) and rejected when combined with aspectRatio.
	for _, custom := range []string{"512x512", "1024x256", "1536x256", "1024x1024", "2048x2048"} {
		cfg, err := validateImageOptions(ImageOptions{
			Prompt:     "4-frame sprite strip",
			OutPath:    "strip.png",
			Resolution: custom,
			Background: "transparent",
		})
		if err != nil {
			t.Fatalf("expected custom resolution %q to succeed: %v", custom, err)
		}
		if cfg.imageSize != custom || cfg.aspectRatio != "" || !cfg.isCustomSize || cfg.background != "transparent" {
			t.Fatalf("unexpected custom resolution cfg: %+v", cfg)
		}
	}
	if _, err := validateImageOptions(ImageOptions{
		Prompt:      "strip",
		OutPath:     "strip.png",
		Resolution:  "1024x256",
		AspectRatio: "4:1",
	}); err == nil || !strings.Contains(err.Error(), "cannot be combined") {
		t.Fatalf("expected aspectRatio + custom WxH rejection, got %v", err)
	}
	for _, badCustom := range []string{"100x100", "4096x4096", "2000x100"} {
		if _, err := validateImageOptions(ImageOptions{
			Prompt:     "strip",
			OutPath:    "strip.png",
			Resolution: badCustom,
		}); err == nil {
			t.Fatalf("expected out-of-range custom resolution %q to fail", badCustom)
		}
	}

	// 1K, 2K, 4K, 8K tiers + all 14 aspect ratios + search/imageSearch + thinking levels.
	for _, tier := range []string{"1K", "2K", "4K", "8K"} {
		if _, err := validateImageOptions(ImageOptions{
			Prompt:        "title art",
			OutPath:       "art.png",
			Resolution:    tier,
			AspectRatio:   "4:1",
			ThinkingLevel: "high",
			Search:        true,
			ImageSearch:   true,
		}); err != nil {
			t.Fatalf("expected nano-banana-3 to accept %q + 4:1 + high + search: %v", tier, err)
		}
	}

	// Binary mask validation: paired baseImage/maskImage, .png mask, opaque only, max 2K.
	if _, err := validateImageOptions(ImageOptions{
		Prompt:    "swap sword",
		OutPath:   "edited.png",
		MaskImage: "mask.png",
	}); err == nil || !strings.Contains(err.Error(), "baseImage") {
		t.Fatalf("expected maskImage without baseImage to fail, got %v", err)
	}
	if _, err := validateImageOptions(ImageOptions{
		Prompt:    "swap sword",
		OutPath:   "edited.png",
		BaseImage: "base.png",
	}); err == nil || !strings.Contains(err.Error(), "maskImage") {
		t.Fatalf("expected baseImage without maskImage to fail, got %v", err)
	}
	if _, err := validateImageOptions(ImageOptions{
		Prompt:     "swap sword",
		OutPath:    "edited.png",
		BaseImage:  "base.png",
		MaskImage:  "mask.png",
		Background: "transparent",
	}); err == nil || !strings.Contains(err.Error(), "opaque") {
		t.Fatalf("expected transparent background with maskImage to fail, got %v", err)
	}
	if _, err := validateImageOptions(ImageOptions{
		Prompt:     "swap sword",
		OutPath:    "edited.png",
		BaseImage:  "base.png",
		MaskImage:  "mask.png",
		Resolution: "4K",
	}); err == nil || !strings.Contains(err.Error(), "2K") {
		t.Fatalf("expected 4K resolution with maskImage to fail, got %v", err)
	}
	if _, err := validateImageOptions(ImageOptions{
		Prompt:    "swap sword",
		OutPath:   "edited.png",
		BaseImage: "base.png",
		MaskImage: "mask.jpg",
	}); err == nil || !strings.Contains(err.Error(), ".png") {
		t.Fatalf("expected non-PNG maskImage to fail, got %v", err)
	}
	if _, err := validateImageOptions(ImageOptions{
		Prompt:    "swap sword",
		OutPath:   "edited.png",
		BaseImage: "base.png",
		MaskImage: "mask.png",
	}); err != nil {
		t.Fatalf("expected valid baseImage + maskImage to pass: %v", err)
	}

	// Upscale task: defaults to 2K, allows empty prompt, rejects 1K / custom WxH, requires input.
	upCfg, err := validateImageOptions(ImageOptions{
		Task:        "upscale",
		InputImages: []string{"draft.png"},
		OutPath:     "upscaled.png",
	})
	if err != nil || upCfg.imageSize != "2K" || upCfg.aspectRatio != "" {
		t.Fatalf("expected upscale defaults (2K, empty aspectRatio), got %+v (err=%v)", upCfg, err)
	}
	if _, err := validateImageOptions(ImageOptions{
		Task:        "upscale",
		InputImages: []string{"draft.png"},
		Resolution:  "1K",
		OutPath:     "upscaled.png",
	}); err == nil {
		t.Fatal("expected upscale to reject 1K target")
	}
	if _, err := validateImageOptions(ImageOptions{
		Task:    "upscale",
		OutPath: "upscaled.png",
	}); err == nil {
		t.Fatal("expected upscale without input image or previousInteractionId to fail")
	}

	// SVG layering defaults to 2K and accepts outDir without outPath.
	svgCfg, err := validateImageOptions(ImageOptions{
		Prompt: "Game title logo",
		Task:   "svg_layering",
		OutDir: "ui_out",
	})
	if err != nil || svgCfg.imageSize != "2K" || svgCfg.task != "svg_layering" {
		t.Fatalf("expected svg_layering defaults (2K), got %+v (err=%v)", svgCfg, err)
	}

	// PreviousInteractionID defaults apiMode to interactions and rejects explicit models mode.
	prevCfg, err := validateImageOptions(ImageOptions{
		Prompt:                "make cape red",
		PreviousInteractionID: "inter-123",
		OutPath:               "turn2.png",
	})
	if err != nil || prevCfg.apiMode != "interactions" {
		t.Fatalf("expected previousInteractionId to select interactions mode, got %+v (err=%v)", prevCfg, err)
	}
	if _, err := validateImageOptions(ImageOptions{
		Prompt:                "make cape red",
		APIMode:               "models",
		PreviousInteractionID: "inter-123",
		OutPath:               "turn2.png",
	}); err == nil {
		t.Fatal("expected previousInteractionId with explicit models mode to fail")
	}

	if _, err := validateImageOptions(ImageOptions{
		Prompt:        "sprite sheet",
		OutPath:       "out.png",
		ThinkingLevel: "ultra",
	}); err == nil {
		t.Fatal("expected invalid thinkingLevel to fail")
	}

	// Max 14 input images & extension check.
	imgs14 := make([]string, 14)
	for i := range imgs14 {
		imgs14[i] = "ref.HEIF"
	}
	if _, err := validateImageOptions(ImageOptions{
		Prompt:      "edit",
		OutPath:     "out.png",
		InputImages: imgs14,
	}); err != nil {
		t.Fatalf("expected 14 valid input images to pass: %v", err)
	}
	imgs15 := append(imgs14, "extra.png")
	if _, err := validateImageOptions(ImageOptions{
		Prompt:      "edit",
		OutPath:     "out.png",
		InputImages: imgs15,
	}); err == nil || !strings.Contains(err.Error(), "14") {
		t.Fatalf("expected max 14 images error, got %v", err)
	}
	if _, err := validateImageOptions(ImageOptions{
		Prompt:      "edit",
		OutPath:     "out.png",
		InputImages: []string{"anim.gif"},
	}); err == nil || !strings.Contains(err.Error(), "unsupported input image format") {
		t.Fatalf("expected unsupported image format error, got %v", err)
	}
}

func TestMusicModelResolutionAndFormatValidation(t *testing.T) {
	validModels := map[string]string{
		"":                     modelLyria35,
		"lyria-3.5":            modelLyria35,
		"3.5":                  modelLyria35,
		"lyria-3-clip":         modelLyria3Clip,
		"lyria-3-clip-preview": modelLyria3Clip,
		"clip":                 modelLyria3Clip,
		"lyria-clip":           modelLyria3Clip,
		"lyria-3-pro":          modelLyria3Pro,
		"lyria-3-pro-preview":  modelLyria3Pro,
		"pro":                  modelLyria3Pro,
		"lyria-pro":            modelLyria3Pro,
	}
	for input, want := range validModels {
		got, err := resolveMusicModel(input)
		if err != nil {
			t.Fatalf("resolveMusicModel(%q) unexpected error: %v", input, err)
		}
		if got != want {
			t.Fatalf("resolveMusicModel(%q) = %q, want %q", input, got, want)
		}
	}

	for _, retired := range []string{"lyria-002", "lyria-realtime-exp"} {
		if _, err := resolveMusicModel(retired); err == nil || !strings.Contains(err.Error(), "retired model") {
			t.Fatalf("expected retired model error for %q, got %v", retired, err)
		}
	}

	// Format inference and constraints.
	if cfg, err := validateMusicOptions(MusicOptions{Prompt: "boss theme", OutPath: "boss.wav"}); err != nil || cfg.audioFormat != "wav" {
		t.Fatalf("expected inferred wav for lyria-3.5, got cfg=%+v err=%v", cfg, err)
	}
	if cfg, err := validateMusicOptions(MusicOptions{Prompt: "boss theme", OutPath: "boss.mp3"}); err != nil || cfg.audioFormat != "mp3" {
		t.Fatalf("expected inferred mp3 for .mp3, got cfg=%+v err=%v", cfg, err)
	}
	if _, err := validateMusicOptions(MusicOptions{Prompt: "boss theme", OutPath: "boss.ogg"}); err == nil {
		t.Fatalf("expected unsupported extension .ogg to fail")
	}

	badCases := []struct {
		name string
		opts MusicOptions
		want string
	}{
		{"missing prompt", MusicOptions{OutPath: "a.mp3"}, "prompt is required"},
		{"missing outPath", MusicOptions{Prompt: "synthwave"}, "outPath is required"},
		{"wav filename with mp3 format", MusicOptions{Prompt: "a", OutPath: "a.wav", Format: "mp3"}, "must end with '.mp3'"},
		{"mp3 filename with wav format", MusicOptions{Prompt: "a", OutPath: "a.mp3", Format: "wav"}, "must end with '.wav'"},
		{"wav on clip", MusicOptions{Prompt: "a", OutPath: "a.wav", Model: "lyria-3-clip"}, "lyria-3.5"},
		{"wav on pro", MusicOptions{Prompt: "a", OutPath: "a.wav", Model: "lyria-3-pro"}, "lyria-3.5"},
		{"wav on models apiMode", MusicOptions{Prompt: "a", OutPath: "a.wav", APIMode: "models"}, "interactions"},
		{"invalid format", MusicOptions{Prompt: "a", OutPath: "a.flac", Format: "flac"}, "unsupported format"},
		{"invalid apiMode", MusicOptions{Prompt: "a", OutPath: "a.mp3", APIMode: "grpc"}, "unsupported apiMode"},
		{"11 input images", MusicOptions{Prompt: "a", OutPath: "a.mp3", InputImages: make([]string, 11)}, "10"},
		{"bad image ext", MusicOptions{Prompt: "a", OutPath: "a.mp3", InputImages: []string{"bad.gif"}}, "unsupported input image format"},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := validateMusicOptions(tc.opts)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("validateMusicOptions(%+v) = %v, want substring %q", tc.opts, err, tc.want)
			}
		})
	}
}

func TestFailFastClientAuth(t *testing.T) {
	ctx := context.Background()
	clearAuthEnv(t)

	// 1. Neither API key nor Enterprise/Vertex configured.
	_, err := NewClient(ctx, AuthOptions{})
	if err == nil {
		t.Fatal("expected error when no credentials configured")
	}
	for _, want := range []string{"GEMINI_API_KEY", "GOOGLE_CLOUD_PROJECT", "global", "Fail fast"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("auth error missing %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "us-central1") {
		t.Fatalf("auth error must not recommend us-central1: %v", err)
	}

	// 2. Enterprise requested without ADC credentials file.
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", filepath.Join(t.TempDir(), "missing_adc.json"))
	_, err = NewClient(ctx, AuthOptions{Enterprise: true})
	if err == nil || !strings.Contains(err.Error(), "Application Default Credentials") {
		t.Fatalf("expected ADC error, got %v", err)
	}

	// 2b. Ambient ADC (even with ambient GOOGLE_CLOUD_PROJECT / GCP_PROJECT) must NEVER silently
	// auto-enable Enterprise billing without explicit GOOGLE_GENAI_USE_ENTERPRISE / GOOGLE_GENAI_USE_VERTEXAI.
	autoADCPath := filepath.Join(t.TempDir(), "auto_adc.json")
	if writeErr := os.WriteFile(autoADCPath, []byte(`{"client_id":"c","client_secret":"s","refresh_token":"r","type":"authorized_user","quota_project_id":"auto-detected-proj"}`), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", autoADCPath)
	if _, err := NewClient(ctx, AuthOptions{}); err == nil {
		t.Fatalf("expected fail-fast when only ambient ADC exists without explicit enterprise flag")
	}
	t.Setenv("GOOGLE_CLOUD_PROJECT", "ambient-gcp-project")
	t.Setenv("GCP_PROJECT", "ambient-gcp-project")
	if _, err := NewClient(ctx, AuthOptions{}); err == nil {
		t.Fatalf("expected fail-fast when only ambient GOOGLE_CLOUD_PROJECT + ADC exist without GOOGLE_GENAI_USE_ENTERPRISE=true")
	}
	stAmbientProj := InspectAuthStatusWithOptions(ctx, AuthOptions{})
	if stAmbientProj.Configured || stAmbientProj.BackendID != "none" {
		t.Fatalf("expected ambient GOOGLE_CLOUD_PROJECT without enterprise flag to stay unconfigured (BackendID=none), got %+v", stAmbientProj)
	}

	// 2c. Explicit GOOGLE_GENAI_USE_ENTERPRISE=false/0/no with GOOGLE_CLOUD_PROJECT and no GEMINI_API_KEY
	// stays unconfigured, while opts.Enterprise=true explicitly overrides.
	for _, falsy := range []string{"false", "0", "no"} {
		t.Setenv("GOOGLE_GENAI_USE_ENTERPRISE", falsy)
		if _, err := NewClient(ctx, AuthOptions{}); err == nil {
			t.Fatalf("expected fail-fast when GOOGLE_GENAI_USE_ENTERPRISE=%q and no GEMINI_API_KEY", falsy)
		}
		stFalsy := InspectAuthStatusWithOptions(ctx, AuthOptions{})
		if stFalsy.Configured || stFalsy.BackendID != "none" {
			t.Fatalf("expected BackendID=none when GOOGLE_GENAI_USE_ENTERPRISE=%q and no API key, got %+v", falsy, stFalsy)
		}
	}
	stOverride := InspectAuthStatusWithOptions(ctx, AuthOptions{Enterprise: true})
	if !stOverride.Configured || stOverride.BackendID != "gemini_enterprise" || stOverride.Mode != "Enterprise / ADC" {
		t.Fatalf("expected opts.Enterprise=true to override falsy env flag, got %+v", stOverride)
	}
	clearAuthEnv(t)

	// 3. Enterprise requested via env with GEMINI_API_KEY also set, but missing project.
	adcPath := filepath.Join(t.TempDir(), "adc.json")
	if writeErr := os.WriteFile(adcPath, []byte(`{"client_id":"c","client_secret":"s","refresh_token":"r","type":"authorized_user"}`), 0o600); writeErr != nil {
		t.Fatal(writeErr)
	}
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", adcPath)
	t.Setenv("GOOGLE_GENAI_USE_ENTERPRISE", "true")
	t.Setenv("GEMINI_API_KEY", "should-not-fallback")
	_, err = NewClient(ctx, AuthOptions{})
	if err == nil || !strings.Contains(err.Error(), "no GCP Project ID") {
		t.Fatalf("expected fail-fast missing GCP Project ID even when GEMINI_API_KEY is set, got %v", err)
	}

	// 4. Enterprise succeeds with project and defaults location to "global".
	t.Setenv("GOOGLE_CLOUD_PROJECT", "test-gcp-project")
	entClient, err := NewClient(ctx, AuthOptions{})
	if err != nil {
		t.Fatalf("expected enterprise client to initialize with ADC + project: %v", err)
	}
	if cfg := entClient.ClientConfig(); cfg.Project != "test-gcp-project" || cfg.Location != "global" || cfg.Backend != genai.BackendVertexAI {
		t.Fatalf("unexpected enterprise ClientConfig: %+v", cfg)
	}

	// 5. Gemini API key succeeds cleanly when enterprise flags/project are cleared.
	clearAuthEnv(t)
	t.Setenv("GEMINI_API_KEY", "test-api-key")
	apiClient, err := NewClient(ctx, AuthOptions{})
	if err != nil {
		t.Fatalf("expected Gemini API client to initialize: %v", err)
	}
	if cfg := apiClient.ClientConfig(); cfg.Backend != genai.BackendGeminiAPI || cfg.APIKey != "test-api-key" {
		t.Fatalf("unexpected Gemini API ClientConfig: %+v", cfg)
	}
}

func TestGenerateImageInteractionsAndModelsRoundTrip(t *testing.T) {
	ctx := context.Background()
	pngBytes := makeTestPNG(t, 16, 12)
	refPath := filepath.Join(t.TempDir(), "ref.png")
	if err := os.WriteFile(refPath, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	var lastPath string
	var lastReq map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastPath = r.URL.Path
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &lastReq)

		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/interactions") {
			resp := map[string]any{
				"id":     "inter-123",
				"status": "completed",
				"steps": []any{
					map[string]any{
						"type": "model_output",
						"content": []any{
							map[string]any{
								"type": "text",
								"text": "Generated sprite sheet",
								"annotations": []any{
									map[string]any{
										"type":  "url_citation",
										"url":   "https://example.com/pixel-art",
										"title": "Pixel Art Guide",
									},
								},
							},
							map[string]any{
								"type":      "image",
								"data":      base64.StdEncoding.EncodeToString(pngBytes),
								"mime_type": "image/png",
							},
						},
					},
				},
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}

		// Models API generateContent response with a skipped thought part.
		resp := map[string]any{
			"candidates": []any{
				map[string]any{
					"content": map[string]any{
						"role": "model",
						"parts": []any{
							map[string]any{
								"thought": true,
								"text":    "internal reasoning should be skipped",
							},
							map[string]any{
								"inlineData": map[string]any{
									"mimeType": "image/png",
									"data":     base64.StdEncoding.EncodeToString(pngBytes),
								},
							},
							map[string]any{
								"text": "Models output caption",
							},
						},
					},
					"groundingMetadata": map[string]any{
						"groundingChunks": []any{
							map[string]any{
								"web": map[string]any{
									"uri": "https://example.com/models-source",
								},
							},
						},
					},
				},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	clearAuthEnv(t)
	t.Setenv("GEMINI_API_KEY", "test-key")
	t.Setenv("GOOGLE_GEMINI_BASE_URL", srv.URL)

	outInteractions := filepath.Join(t.TempDir(), "nested", "hero.png")
	rep1, err := GenerateImage(ctx, ImageOptions{
		Prompt:        "Hero sprite",
		Model:         "nano-banana-3",
		APIMode:       "interactions",
		Resolution:    "1024x256",
		Background:    "transparent",
		ThinkingLevel: "high",
		ImageSearch:   true,
		InputImages:   []string{refPath},
		OutPath:       outInteractions,
	})
	if err != nil {
		t.Fatalf("GenerateImage(interactions) failed: %v", err)
	}
	if !strings.HasSuffix(lastPath, "/interactions") {
		t.Fatalf("expected /interactions path, got %q", lastPath)
	}
	rf, _ := lastReq["response_format"].(map[string]any)
	if rf["image_size"] != "1024x256" || rf["background"] != "transparent" || rf["mime_type"] != "image/png" {
		t.Fatalf("unexpected interactions response_format: %+v", rf)
	}
	if rep1.Model != modelNanoBanana3 || rep1.APIMode != "interactions" || rep1.Width != 16 || rep1.Height != 12 || rep1.InteractionID != "inter-123" {
		t.Fatalf("unexpected image report: %+v", rep1)
	}
	if rep1.Text != "Generated sprite sheet" || len(rep1.GroundingSources) != 1 || rep1.GroundingSources[0] != "https://example.com/pixel-art" {
		t.Fatalf("unexpected text/groundingSources: %+v", rep1)
	}
	if _, statErr := os.Stat(outInteractions); statErr != nil {
		t.Fatalf("expected image written at %q: %v", outInteractions, statErr)
	}

	outModels := filepath.Join(t.TempDir(), "models.png")
	rep2, err := GenerateImage(ctx, ImageOptions{
		Prompt:        "Hero portrait",
		Background:    "transparent",
		ThinkingLevel: "medium",
		Search:        true,
		OutPath:       outModels,
	})
	if err != nil {
		t.Fatalf("GenerateImage(models) failed: %v", err)
	}
	if !strings.Contains(lastPath, "generateContent") {
		t.Fatalf("expected generateContent path, got %q", lastPath)
	}
	if rep2.Model != modelNanoBanana3 || rep2.APIMode != "models" || rep2.Width != 16 || rep2.Height != 12 {
		t.Fatalf("unexpected models image report: %+v", rep2)
	}
	if rep2.Text != "Models output caption" || len(rep2.GroundingSources) != 1 || rep2.GroundingSources[0] != "https://example.com/models-source" {
		t.Fatalf("unexpected models text/groundingSources: %+v", rep2)
	}
}

func TestNanoBanana3MultiLayerSVGAndMaskingRoundTrip(t *testing.T) {
	ctx := context.Background()
	pngBytes := makeTestPNG(t, 8, 8)
	tmp := t.TempDir()
	basePath := filepath.Join(tmp, "base.png")
	maskPath := filepath.Join(tmp, "mask.png")

	// Build a valid 512x512 opaque base PNG and matching white-on-black binary mask PNG.
	opaqueBase := image.NewRGBA(image.Rect(0, 0, 512, 512))
	binMask := image.NewRGBA(image.Rect(0, 0, 512, 512))
	for y := 0; y < 512; y++ {
		for x := 0; x < 512; x++ {
			opaqueBase.SetRGBA(x, y, color.RGBA{R: 40, G: 80, B: 140, A: 255})
			if x >= 200 && x < 300 && y >= 200 && y < 300 {
				binMask.SetRGBA(x, y, color.RGBA{R: 255, G: 255, B: 255, A: 255})
			} else {
				binMask.SetRGBA(x, y, color.RGBA{R: 0, G: 0, B: 0, A: 255})
			}
		}
	}
	var baseBuf, maskBuf bytes.Buffer
	if err := png.Encode(&baseBuf, opaqueBase); err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(&maskBuf, binMask); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(basePath, baseBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(maskPath, maskBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	// Verify transparent base image fails fast before calling API.
	if err := validateBinaryMaskInputs(pngBytes, maskBuf.Bytes()); err == nil {
		t.Fatalf("expected mismatched/tiny transparent base image to fail binary mask validation")
	}

	svgPayload := []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 100 100"><text x="10" y="50">PLAY</text></svg>`)
	var lastReq map[string]any
	mode := "layers"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &lastReq)
		w.Header().Set("Content-Type", "application/json")
		if mode == "svg" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []any{
					map[string]any{
						"content": map[string]any{
							"role": "model",
							"parts": []any{
								map[string]any{"inlineData": map[string]any{"mimeType": "image/svg+xml", "data": base64.StdEncoding.EncodeToString(svgPayload)}},
								map[string]any{"inlineData": map[string]any{"mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(pngBytes)}},
							},
						},
					},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{
				map[string]any{
					"content": map[string]any{
						"role": "model",
						"parts": []any{
							map[string]any{"inlineData": map[string]any{"mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(pngBytes)}},
							map[string]any{"inlineData": map[string]any{"mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(pngBytes)}},
						},
					},
				},
			},
		})
	}))
	defer srv.Close()

	clearAuthEnv(t)
	t.Setenv("GEMINI_API_KEY", "test-key")
	t.Setenv("GOOGLE_GEMINI_BASE_URL", srv.URL)

	// 1. Multi-layer decomposition into outDir + binary mask metadata check
	layersDir := filepath.Join(tmp, "layers")
	repLayers, err := GenerateImage(ctx, ImageOptions{
		Prompt:    "Decompose scene back to front",
		BaseImage: basePath,
		MaskImage: maskPath,
		OutDir:    layersDir,
	})
	if err != nil {
		t.Fatalf("GenerateImage(layers+mask) failed: %v", err)
	}
	if len(repLayers.OutPaths) != 2 {
		t.Fatalf("expected 2 written layer paths, got %+v", repLayers.OutPaths)
	}
	for _, p := range repLayers.OutPaths {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected layer file %q on disk: %v", p, err)
		}
	}
	reqBytes, _ := json.Marshal(lastReq)
	if !strings.Contains(string(reqBytes), "BASE_IMAGE") || !strings.Contains(string(reqBytes), "MASK") {
		t.Fatalf("expected BASE_IMAGE and MASK imageMetadata in request, got %s", string(reqBytes))
	}

	// 2. Layered SVG writes both .svg and _preview.png
	mode = "svg"
	svgDir := filepath.Join(tmp, "svg_ui")
	repSVG, err := GenerateImage(ctx, ImageOptions{
		Prompt: "Title screen logo",
		Task:   "svg_layering",
		OutDir: svgDir,
	})
	if err != nil {
		t.Fatalf("GenerateImage(svg_layering) failed: %v", err)
	}
	if len(repSVG.OutPaths) != 2 || !strings.HasSuffix(repSVG.OutPaths[0], ".svg") || !strings.HasSuffix(repSVG.OutPaths[1], "_preview.png") {
		t.Fatalf("unexpected svg_layering OutPaths: %+v", repSVG.OutPaths)
	}
	rawSVG, err := os.ReadFile(repSVG.OutPaths[0])
	if err != nil || !strings.Contains(string(rawSVG), "<svg") {
		t.Fatalf("expected real SVG file on disk, got err=%v content=%q", err, string(rawSVG))
	}
}

func TestGenerateMusicInteractionsAndModelsRoundTrip(t *testing.T) {
	ctx := context.Background()
	pngBytes := makeTestPNG(t, 4, 4)
	refPath := filepath.Join(t.TempDir(), "cover.png")
	if err := os.WriteFile(refPath, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	fakeWav := makeValidWAV(t, 44100, 2, 16, 16)
	fakeMP3 := []byte("ID3\x03\x00\x00\x00\x00\x00\x00")
	var lastReq map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &lastReq)

		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/interactions") {
			resp := map[string]any{
				"id":     "inter-music-1",
				"status": "completed",
				"steps": []any{
					map[string]any{
						"type": "model_output",
						"content": []any{
							map[string]any{
								"type": "text",
								"text": "[Intro]\nSynthwave pulse",
							},
							map[string]any{
								"type":      "audio",
								"data":      base64.StdEncoding.EncodeToString(fakeWav),
								"mime_type": "audio/wav",
							},
						},
					},
				},
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}

		resp := map[string]any{
			"candidates": []any{
				map[string]any{
					"content": map[string]any{
						"role": "model",
						"parts": []any{
							map[string]any{
								"inlineData": map[string]any{
									"mimeType": "audio/mp3",
									"data":     base64.StdEncoding.EncodeToString(fakeMP3),
								},
							},
							map[string]any{
								"text": "[Chorus]\nArcade fire",
							},
						},
					},
				},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer srv.Close()

	clearAuthEnv(t)
	t.Setenv("GEMINI_API_KEY", "test-key")
	t.Setenv("GOOGLE_GEMINI_BASE_URL", srv.URL)

	tmpDir := t.TempDir()
	outWav := filepath.Join(tmpDir, "nested", "theme.wav")
	outLyrics := filepath.Join(tmpDir, "nested", "theme.txt")

	rep1, err := GenerateMusic(ctx, MusicOptions{
		Prompt:        "Synthwave boss theme",
		InputImages:   []string{refPath},
		OutPath:       outWav,
		OutLyricsPath: outLyrics,
	})
	if err != nil {
		t.Fatalf("GenerateMusic(interactions) failed: %v", err)
	}
	rf, _ := lastReq["response_format"].(map[string]any)
	if rf["type"] != "audio" || rf["mime_type"] != "audio/wav" {
		t.Fatalf("expected audio/wav response_format, got %+v", rf)
	}
	if storeVal, ok := lastReq["store"].(bool); !ok || storeVal {
		t.Fatalf("expected store=false on music interactions request, got %#v", lastReq["store"])
	}
	if rep1.Format != "wav" || rep1.MIMEType != "audio/wav" || rep1.BytesWritten != len(fakeWav) || rep1.OutLyricsPath != outLyrics {
		t.Fatalf("unexpected music report: %+v", rep1)
	}
	gotAudio, err := os.ReadFile(outWav)
	if err != nil || !bytes.Equal(gotAudio, fakeWav) {
		t.Fatalf("unexpected written audio: %v", err)
	}
	gotLyrics, err := os.ReadFile(outLyrics)
	if err != nil || string(gotLyrics) != "[Intro]\nSynthwave pulse" {
		t.Fatalf("unexpected written lyrics: %q (%v)", string(gotLyrics), err)
	}

	outMP3 := filepath.Join(tmpDir, "clip.mp3")
	rep2, err := GenerateMusic(ctx, MusicOptions{
		Prompt:  "Arcade loop",
		Model:   "lyria-3-clip",
		APIMode: "models",
		OutPath: outMP3,
	})
	if err != nil {
		t.Fatalf("GenerateMusic(models) failed: %v", err)
	}
	if rep2.Model != modelLyria3Clip || rep2.Format != "mp3" || rep2.MIMEType != "audio/mp3" || rep2.BytesWritten != len(fakeMP3) {
		t.Fatalf("unexpected models music report: %+v", rep2)
	}
}

func TestGenerateMediaWrapsAPIError(t *testing.T) {
	ctx := context.Background()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"code":"unauthorized","message":"invalid api key"}}`))
	}))
	defer srv.Close()

	clearAuthEnv(t)
	t.Setenv("GEMINI_API_KEY", "bad-key")
	t.Setenv("GOOGLE_GEMINI_BASE_URL", srv.URL)

	_, err := GenerateImage(ctx, ImageOptions{
		Prompt:  "test",
		OutPath: filepath.Join(t.TempDir(), "out.png"),
	})
	if err == nil || !strings.Contains(err.Error(), "GEMINI_API_KEY") {
		t.Fatalf("expected wrapped 401 API error with auth guidance, got %v", err)
	}

	// HTTP 429 rate limit must NOT append auth setup instructions.
	srv429 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"code":"resource_exhausted","message":"quota exceeded"}}`))
	}))
	defer srv429.Close()
	t.Setenv("GOOGLE_GEMINI_BASE_URL", srv429.URL)
	_, err = GenerateImage(ctx, ImageOptions{
		Prompt:  "test",
		OutPath: filepath.Join(t.TempDir(), "out429.png"),
	})
	if err == nil || strings.Contains(err.Error(), "GEMINI_API_KEY") {
		t.Fatalf("expected 429 error without auth remediation hint, got %v", err)
	}
}

func TestGenerateImageTranscodesJPEGToPNG(t *testing.T) {
	ctx := context.Background()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.Set(2, 2, color.RGBA{R: 200, G: 50, B: 20, A: 255})
	var jpgBuf bytes.Buffer
	if err := jpeg.Encode(&jpgBuf, img, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":     "inter-jpg",
			"status": "completed",
			"steps": []any{
				map[string]any{
					"type": "model_output",
					"content": []any{
						map[string]any{
							"type":      "image",
							"data":      base64.StdEncoding.EncodeToString(jpgBuf.Bytes()),
							"mime_type": "image/jpeg",
						},
					},
				},
			},
		})
	}))
	defer srv.Close()

	clearAuthEnv(t)
	t.Setenv("GEMINI_API_KEY", "test-key")
	t.Setenv("GOOGLE_GEMINI_BASE_URL", srv.URL)

	outPNG := filepath.Join(t.TempDir(), "transcoded.png")
	rep, err := GenerateImage(ctx, ImageOptions{
		Prompt:  "hero",
		APIMode: "interactions",
		OutPath: outPNG,
	})
	if err != nil {
		t.Fatalf("GenerateImage failed: %v", err)
	}
	if rep.MIMEType != "image/png" {
		t.Fatalf("expected transcoded image/png MIME, got %q", rep.MIMEType)
	}
	raw, err := os.ReadFile(outPNG)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(raw, []byte("\x89PNG\r\n\x1a\n")) {
		t.Fatalf("expected real PNG header on disk, got %x", raw[:8])
	}
}

func TestVerifyWAVFormat(t *testing.T) {
	if err := verifyWAVFormat(makeValidWAV(t, 44100, 2, 16, 16)); err != nil {
		t.Fatalf("expected valid WAV to pass: %v", err)
	}
	if err := verifyWAVFormat(makeValidWAV(t, 48000, 2, 16, 16)); err == nil {
		t.Fatal("expected 48kHz WAV to fail")
	}
	if err := verifyWAVFormat(makeValidWAV(t, 44100, 2, 16, 14)); err == nil {
		t.Fatal("expected non-4-byte aligned WAV to fail")
	}
	if err := verifyWAVFormat([]byte("not a wav")); err == nil {
		t.Fatal("expected garbage bytes to fail")
	}
}

func TestResolveRuntimeAuthFromPluginDataEnvFile(t *testing.T) {
	ctx := context.Background()

	// 1. EnsureEnvTemplate creates a mode 0600 commented template without overwriting existing files.
	clearAuthEnv(t)
	envPath := EnvFilePath(t.TempDir())
	created, err := EnsureEnvTemplate(envPath)
	if err != nil || !created {
		t.Fatalf("EnsureEnvTemplate first call failed: created=%v err=%v", created, err)
	}
	info, err := os.Stat(envPath)
	if err != nil {
		t.Fatalf("stat .env template: %v", err)
	}
	if perms := info.Mode().Perm(); perms != 0o600 {
		t.Fatalf("expected .env mode 0600, got %04o", perms)
	}
	createdAgain, err := EnsureEnvTemplate(envPath)
	if err != nil || createdAgain {
		t.Fatalf("EnsureEnvTemplate must not overwrite existing .env: createdAgain=%v err=%v", createdAgain, err)
	}

	// Commented template has no active credentials (zero silent auto-detect).
	stEmpty := InspectAuthStatusWithOptions(ctx, AuthOptions{EnvFilePath: envPath})
	if stEmpty.Configured || stEmpty.Backend != "Not configured" || stEmpty.Source != "None" || !stEmpty.EnvExists {
		t.Fatalf("expected unconfigured status for commented template, got %+v", stEmpty)
	}

	// 2. Unexpanded ${...} placeholders in .env or process env are treated as unset.
	if err := os.WriteFile(envPath, []byte("GEMINI_API_KEY=\"${GEMINI_API_KEY}\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GEMINI_API_KEY", "${GEMINI_API_KEY}")
	stPlaceholder := InspectAuthStatusWithOptions(ctx, AuthOptions{EnvFilePath: envPath})
	if stPlaceholder.Configured {
		t.Fatalf("expected unexpanded ${...} placeholder to be treated as unset, got %+v", stPlaceholder)
	}

	// 3. Valid GEMINI_API_KEY in ${PLUGIN_DATA}/.env configures Gemini Developer API without leaking raw key.
	t.Setenv("GEMINI_API_KEY", "")
	if err := os.WriteFile(envPath, []byte("# plugin env\nGEMINI_API_KEY=\"envfile-secret-key-999\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stFile := InspectAuthStatusWithOptions(ctx, AuthOptions{EnvFilePath: envPath})
	if !stFile.Configured || stFile.Mode != "Gemini API" || stFile.Backend != "Gemini Developer API" || stFile.Source != envPath {
		t.Fatalf("expected configured .env Gemini Developer API (Mode='Gemini API'), got %+v", stFile)
	}
	if strings.Contains(stFile.Detail, "envfile-secret-key-999") {
		t.Fatalf("AuthStatus.Detail must never leak raw API key: %q", stFile.Detail)
	}

	// 4. Explicit process env overrides .env for CLI/CI runs.
	t.Setenv("GEMINI_API_KEY", "process-override-key")
	resOverride := resolveRuntimeAuth(ctx, AuthOptions{EnvFilePath: envPath})
	if resOverride.err != nil || resOverride.apiKey != "process-override-key" || resOverride.source != "Process environment" {
		t.Fatalf("expected process env to override .env, got %+v", resOverride)
	}

	// 5. Explicit Vertex AI variables in .env select Vertex AI / Gemini Enterprise.
	clearAuthEnv(t)
	adcPath := filepath.Join(t.TempDir(), "adc.json")
	if err := os.WriteFile(adcPath, []byte(`{"client_id":"c","client_secret":"s","refresh_token":"r","type":"authorized_user"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", adcPath)
	if err := os.WriteFile(envPath, []byte("GOOGLE_GENAI_USE_ENTERPRISE=\"true\"\nGOOGLE_CLOUD_PROJECT=\"envfile-gcp-proj\"\nGOOGLE_CLOUD_LOCATION=\"us-west1\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	resVertex := resolveRuntimeAuth(ctx, AuthOptions{EnvFilePath: envPath})
	if !resVertex.useEnterprise || resVertex.project != "envfile-gcp-proj" || resVertex.location != "us-west1" || resVertex.source != envPath {
		t.Fatalf("expected .env Vertex AI config, got %+v", resVertex)
	}
	stVertex := InspectAuthStatusWithOptions(ctx, AuthOptions{EnvFilePath: envPath})
	if !stVertex.Configured || stVertex.Mode != "Enterprise / ADC" || stVertex.BackendID != "gemini_enterprise" || stVertex.Project != "envfile-gcp-proj" || stVertex.Location != "us-west1" {
		t.Fatalf("expected Mode/BackendID/Project/Location populated on enterprise status, got %+v", stVertex)
	}

	// 6. GOOGLE_GENAI_USE_ENTERPRISE="false" + GOOGLE_CLOUD_PROJECT in .env without GEMINI_API_KEY stays unconfigured.
	if err := os.WriteFile(envPath, []byte("GOOGLE_GENAI_USE_ENTERPRISE=\"false\"\nGOOGLE_CLOUD_PROJECT=\"envfile-gcp-proj\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stFalsyFile := InspectAuthStatusWithOptions(ctx, AuthOptions{EnvFilePath: envPath})
	if stFalsyFile.Configured || stFalsyFile.BackendID != "none" {
		t.Fatalf("expected BackendID=none for GOOGLE_GENAI_USE_ENTERPRISE=false without GEMINI_API_KEY in .env, got %+v", stFalsyFile)
	}
}

func TestParseEnvFileInlineComments(t *testing.T) {
	envPath := filepath.Join(t.TempDir(), ".env")
	content := strings.Join([]string{
		"# full line comment",
		"UNQUOTED=my-project # trailing inline comment",
		"UNQUOTED_SINGLE_CHAR=x # single char with comment",
		`DOUBLE_QUOTED="value # not a comment"`,
		`SINGLE_QUOTED='another # not a comment'`,
		"HASH_NO_SPACE=foo#bar",
		"export EXPORTED_VAL=hello # exported inline comment",
	}, "\n") + "\n"
	if err := os.WriteFile(envPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	vals, exists, err := ParseEnvFile(envPath)
	if err != nil || !exists {
		t.Fatalf("ParseEnvFile failed: exists=%v err=%v", exists, err)
	}
	want := map[string]string{
		"UNQUOTED":             "my-project",
		"UNQUOTED_SINGLE_CHAR": "x",
		"DOUBLE_QUOTED":        "value # not a comment",
		"SINGLE_QUOTED":        "another # not a comment",
		"HASH_NO_SPACE":        "foo#bar",
		"EXPORTED_VAL":         "hello",
	}
	for k, wantVal := range want {
		if got := vals[k]; got != wantVal {
			t.Fatalf("ParseEnvFile[%q] = %q, want %q", k, got, wantVal)
		}
	}
}

func TestReloadDotEnvWriteEnterpriseUpsertSecretAndRedact(t *testing.T) {
	ctx := context.Background()
	clearAuthEnv(t)
	envPath := EnvFilePath(t.TempDir())

	// 1. Unconfigured detail and remediation message never leak old meta-commentary or removed flows.
	stUnconf := InspectAuthStatusWithOptions(ctx, AuthOptions{EnvFilePath: envPath})
	if stUnconf.BackendID != "none" || stUnconf.Configured {
		t.Fatalf("expected BackendID=none when unconfigured, got %+v", stUnconf)
	}
	for _, forbidden := range []string{"Open .env", "setup-ai", "Layer 1", "mode 0600"} {
		if strings.Contains(stUnconf.Detail, forbidden) {
			t.Fatalf("unconfigured Detail must not contain %q: %q", forbidden, stUnconf.Detail)
		}
		if strings.Contains(authRemediationMessage, forbidden) {
			t.Fatalf("authRemediationMessage must not contain %q: %q", forbidden, authRemediationMessage)
		}
	}

	// 2. UpsertEnvSecret writes mode 0600 and auto-upserts GOOGLE_GENAI_USE_ENTERPRISE="false" for GEMINI_API_KEY.
	if err := os.WriteFile(envPath, []byte("# keep comment\nCUSTOM_FLAG=\"keep\"\nGOOGLE_GENAI_USE_ENTERPRISE=\"true\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := UpsertEnvSecret(envPath, "GEMINI_API_KEY", "AIzaSyTestSecretKey123456"); err != nil {
		t.Fatalf("UpsertEnvSecret failed: %v", err)
	}
	info, err := os.Stat(envPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected mode 0600 after UpsertEnvSecret, got err=%v mode=%v", err, info.Mode().Perm())
	}
	vals, exists, err := ParseEnvFile(envPath)
	if err != nil || !exists {
		t.Fatalf("ParseEnvFile failed: exists=%v err=%v", exists, err)
	}
	if vals["GEMINI_API_KEY"] != "AIzaSyTestSecretKey123456" || vals["GOOGLE_GENAI_USE_ENTERPRISE"] != "false" || vals["CUSTOM_FLAG"] != "keep" {
		t.Fatalf("unexpected parsed .env after UpsertEnvSecret: %+v", vals)
	}

	// Validation errors on invalid key / blank / newline values.
	if err := UpsertEnvSecret(envPath, "bad-key", "val"); err == nil {
		t.Fatal("expected invalid env key to fail")
	}
	if err := UpsertEnvSecret(envPath, "GEMINI_API_KEY", "   "); err == nil {
		t.Fatal("expected blank secret to fail")
	}
	if err := UpsertEnvSecret(envPath, "GEMINI_API_KEY", "line1\nline2"); err == nil {
		t.Fatal("expected multiline secret to fail")
	}

	// 3. ReloadDotEnv loads .env into the mutex-guarded store without mutating process env.
	t.Setenv("GOOGLE_GENAI_USE_ENTERPRISE", "true")
	t.Setenv("GOOGLE_CLOUD_PROJECT", "stale-proj")
	if err := ReloadDotEnv(envPath); err != nil {
		t.Fatalf("ReloadDotEnv failed: %v", err)
	}
	if os.Getenv("GOOGLE_CLOUD_PROJECT") != "stale-proj" || os.Getenv("GOOGLE_GENAI_USE_ENTERPRISE") != "true" || os.Getenv("GEMINI_API_KEY") != "" {
		t.Fatalf("ReloadDotEnv must not mutate process env: proj=%q ent=%q key=%q", os.Getenv("GOOGLE_CLOUD_PROJECT"), os.Getenv("GOOGLE_GENAI_USE_ENTERPRISE"), os.Getenv("GEMINI_API_KEY"))
	}
	stAPI := InspectAuthStatusWithOptions(ctx, AuthOptions{EnvFilePath: envPath})
	if !stAPI.Configured || stAPI.BackendID != "gemini_api" || stAPI.Source != envPath || stAPI.Project != "" {
		t.Fatalf("expected gemini_api from %q after ReloadDotEnv, got %+v", envPath, stAPI)
	}
	// RedactSecrets also masks secrets stored in the reloaded .env store (not present in os.Getenv).
	if redactedStore := RedactSecrets("err using AIzaSyTestSecretKey123456"); strings.Contains(redactedStore, "AIzaSyTestSecretKey123456") || !strings.Contains(redactedStore, "[REDACTED]") {
		t.Fatalf("RedactSecrets must redact secrets from reloaded .env store: %q", redactedStore)
	}
	if err := UpsertEnvSecret(envPath, "GEMINI_API_KEY", "non-aiza-reloaded-store-secret"); err != nil {
		t.Fatalf("UpsertEnvSecret non-aiza failed: %v", err)
	}
	if err := ReloadDotEnv(envPath); err != nil {
		t.Fatalf("ReloadDotEnv non-aiza failed: %v", err)
	}
	if redactedNonAIza := RedactSecrets("leaked non-aiza-reloaded-store-secret here"); strings.Contains(redactedNonAIza, "non-aiza-reloaded-store-secret") || !strings.Contains(redactedNonAIza, "[REDACTED]") {
		t.Fatalf("RedactSecrets must redact non-AIza secrets from reloaded .env store: %q", redactedNonAIza)
	}

	// 4. WriteEnterpriseEnv replaces all managed auth keys, defaults location to global, and preserves unrelated vars.
	if err := WriteEnterpriseEnv(envPath, "my-vertex-project", ""); err != nil {
		t.Fatalf("WriteEnterpriseEnv failed: %v", err)
	}
	info, err = os.Stat(envPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected mode 0600 after WriteEnterpriseEnv, got err=%v mode=%v", err, info.Mode().Perm())
	}
	vals, _, err = ParseEnvFile(envPath)
	if err != nil {
		t.Fatalf("ParseEnvFile after WriteEnterpriseEnv: %v", err)
	}
	if vals["GOOGLE_GENAI_USE_ENTERPRISE"] != "true" ||
		vals["GOOGLE_CLOUD_PROJECT"] != "my-vertex-project" ||
		vals["GOOGLE_CLOUD_LOCATION"] != "global" ||
		vals["GEMINI_API_KEY"] != "" ||
		vals["CUSTOM_FLAG"] != "keep" {
		t.Fatalf("unexpected parsed .env after WriteEnterpriseEnv: %+v", vals)
	}
	if err := WriteEnterpriseEnv(envPath, "   ", "global"); err == nil {
		t.Fatal("expected empty project to fail WriteEnterpriseEnv")
	}

	// 5. ReloadDotEnv on updated and missing .env updates the active backend without touching os.Environ.
	if err := ReloadDotEnv(envPath); err != nil {
		t.Fatalf("ReloadDotEnv enterprise failed: %v", err)
	}
	if os.Getenv("GOOGLE_CLOUD_PROJECT") != "stale-proj" || os.Getenv("GOOGLE_GENAI_USE_ENTERPRISE") != "true" {
		t.Fatalf("ReloadDotEnv enterprise must not mutate process env")
	}
	stEnt := InspectAuthStatusWithOptions(ctx, AuthOptions{EnvFilePath: envPath})
	if stEnt.BackendID != "gemini_enterprise" || stEnt.Project != "my-vertex-project" || stEnt.Location != "global" || stEnt.Source != envPath {
		t.Fatalf("expected enterprise config from reloaded .env, got %+v", stEnt)
	}
	if err := os.Remove(envPath); err != nil {
		t.Fatal(err)
	}
	if err := ReloadDotEnv(envPath); err != nil {
		t.Fatalf("ReloadDotEnv on missing .env must return nil, got %v", err)
	}
	if os.Getenv("GOOGLE_CLOUD_PROJECT") != "stale-proj" || os.Getenv("GOOGLE_GENAI_USE_ENTERPRISE") != "true" {
		t.Fatalf("ReloadDotEnv on missing .env must not mutate process env")
	}
	stCleared := InspectAuthStatusWithOptions(ctx, AuthOptions{EnvFilePath: envPath})
	if stCleared.Configured || stCleared.BackendID != "none" || stCleared.EnvExists || stCleared.Source != "None" {
		t.Fatalf("ReloadDotEnv on missing .env must clear active backend, got %+v", stCleared)
	}

	// 6. RedactSecrets masks extraSecrets, active env keys, and AIza... tokens.
	t.Setenv("GEMINI_API_KEY", "custom-active-env-secret")
	redacted := RedactSecrets("err with custom-active-env-secret and extra-secret-xyz and AIzaSyAbCdEfGhIjKlMnOpQr", "extra-secret-xyz")
	if strings.Contains(redacted, "custom-active-env-secret") || strings.Contains(redacted, "extra-secret-xyz") || strings.Contains(redacted, "AIzaSy") {
		t.Fatalf("RedactSecrets leaked secret: %q", redacted)
	}
	if strings.Count(redacted, "[REDACTED]") != 3 {
		t.Fatalf("expected 3 redactions, got %q", redacted)
	}
}

func TestReloadDotEnvConcurrentRace(t *testing.T) {
	ctx := context.Background()
	clearAuthEnv(t)
	envPath := EnvFilePath(t.TempDir())
	if err := UpsertEnvSecret(envPath, "GEMINI_API_KEY", "concurrent-secret-key-01"); err != nil {
		t.Fatalf("UpsertEnvSecret failed: %v", err)
	}
	if err := ReloadDotEnv(envPath); err != nil {
		t.Fatalf("initial ReloadDotEnv failed: %v", err)
	}

	var wg sync.WaitGroup
	errCh := make(chan error, 8)

	// Writers concurrently reloading the same .env file.
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				if err := ReloadDotEnv(envPath); err != nil {
					errCh <- err
					return
				}
			}
		}()
	}

	// Readers concurrently inspecting auth status and redacting secrets.
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				st := InspectAuthStatusWithOptions(ctx, AuthOptions{EnvFilePath: envPath})
				if !st.Configured || st.BackendID != "gemini_api" || st.Source != envPath {
					errCh <- io.ErrUnexpectedEOF
					return
				}
				if got := RedactSecrets("token=concurrent-secret-key-01"); strings.Contains(got, "concurrent-secret-key-01") {
					errCh <- io.ErrShortWrite
					return
				}
			}
		}()
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent ReloadDotEnv/InspectAuthStatusWithOptions failed: %v", err)
	}
}

func TestProbeAuthSuccessAndRedactedFailure(t *testing.T) {
	ctx := context.Background()
	clearAuthEnv(t)

	// 1. Live HTTP 200 Models.List succeeds.
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"models":[{"name":"models/gemini-2.5-flash"}]}`))
	}))
	defer okSrv.Close()

	t.Setenv("GEMINI_API_KEY", "AIzaSyProbeSuccessKey987654")
	t.Setenv("GOOGLE_GEMINI_BASE_URL", okSrv.URL)
	if err := ProbeAuth(ctx, AuthOptions{}); err != nil {
		t.Fatalf("expected ProbeAuth to succeed against mock ListModels server, got %v", err)
	}

	// 2. HTTP 401 failure redacts echoed API key from error message.
	const leakedKey = "AIzaSyProbeFailureSecret999999"
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"code":401,"message":"API key invalid: ` + leakedKey + `"}}`))
	}))
	defer errSrv.Close()

	t.Setenv("GEMINI_API_KEY", leakedKey)
	t.Setenv("GOOGLE_GEMINI_BASE_URL", errSrv.URL)
	err := ProbeAuth(ctx, AuthOptions{})
	if err == nil {
		t.Fatal("expected ProbeAuth to fail on 401")
	}
	if strings.Contains(err.Error(), leakedKey) || strings.Contains(err.Error(), "AIzaSy") {
		t.Fatalf("ProbeAuth error leaked API key: %v", err)
	}
	if !strings.Contains(err.Error(), "[REDACTED]") {
		t.Fatalf("expected [REDACTED] in ProbeAuth error, got: %v", err)
	}
}
