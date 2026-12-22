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
	"errors"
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
	"testing"

	"github.com/danicat/mcp-app-kit/auth"
	"github.com/danicat/mcp-app-kit/auth/gemini"
	"google.golang.org/genai"
)

func clearAuthEnv(t *testing.T) {
	t.Helper()
	cleanHome := t.TempDir()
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
		"PLUGIN_DATA",
		"PLUGIN_ROOT",
		"AGY_GAME_STUDIO_ALLOWED_ROOTS",
	} {
		t.Setenv(key, "")
	}
	t.Setenv("HOME", cleanHome)
	t.Setenv("USERPROFILE", cleanHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(cleanHome, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(cleanHome, ".cache"))
	t.Setenv("APPDATA", filepath.Join(cleanHome, "AppData", "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(cleanHome, "AppData", "Local"))
	t.Setenv("CLOUDSDK_CONFIG", filepath.Join(cleanHome, ".config", "gcloud"))
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", filepath.Join(cleanHome, "nonexistent_adc.json"))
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
		"":                                          modelNanoBanana3,
		"nano-banana-3":                             modelNanoBanana3,
		"gemini-nano-banana-3":                      modelNanoBanana3,
		"gemini-nano-banana-2.1":                    "gemini-nano-banana-2.1",
		"gemini-3.1-flash-lite-image":               "gemini-3.1-flash-lite-image",
		"models/gemini-nano-banana-3":               "models/gemini-nano-banana-3",
		"publishers/google/models/custom-image-v1":  "publishers/google/models/custom-image-v1",
		"my-custom-tuned-image-model":               "my-custom-tuned-image-model",
		"gemini-3-pro-image-preview":                "gemini-3-pro-image-preview",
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

	for _, retiredAlias := range []string{
		"nano-banana",
		"nano-banana-2",
		"nano-banana-2.1",
		"nano-banana-2-1",
		"nano-banana-2-lite",
		"nano-banana-lite",
		"nano-banana-pro",
	} {
		_, err := resolveImageModel(retiredAlias)
		if err == nil || !strings.Contains(err.Error(), "nano-banana-3") {
			t.Fatalf("expected retired alias error pointing to nano-banana-3 for %q, got %v", retiredAlias, err)
		}
	}

	for _, malformed := range []string{
		"model with spaces",
		"model?api_key=leak",
		"model#fragment",
		"../escape-model",
	} {
		if _, err := resolveImageModel(malformed); err == nil {
			t.Fatalf("expected error for malformed image model %q", malformed)
		}
	}

	if !modelRequiresGlobalEndpoint("gemini-nano-banana-3") ||
		!modelRequiresGlobalEndpoint("gemini-nano-banana-2.1") ||
		!modelRequiresGlobalEndpoint("gemini-3-pro-image-preview") {
		t.Fatal("expected Nano Banana and -preview models to require global endpoint")
	}
	if modelRequiresGlobalEndpoint("gemini-3.1-flash-lite-image") ||
		modelRequiresGlobalEndpoint("publishers/google/models/custom-image-v1") {
		t.Fatal("expected non-preview custom models not to force RequireGlobal")
	}
}

func TestGenerateImageCustomModelPassThroughZeroFallback(t *testing.T) {
	ctx := context.Background()
	pngBytes := makeTestPNG(t, 12, 12)

	var seenPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPaths = append(seenPaths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{
				map[string]any{
					"content": map[string]any{
						"role": "model",
						"parts": []any{
							map[string]any{
								"inlineData": map[string]any{
									"mimeType": "image/png",
									"data":     base64.StdEncoding.EncodeToString(pngBytes),
								},
							},
						},
					},
				},
			},
		})
	}))
	defer srv.Close()

	clearAuthEnv(t)
	t.Setenv("GEMINI_API_KEY", "test-custom-model-key")
	t.Setenv("GOOGLE_GEMINI_BASE_URL", srv.URL)

	outPath := filepath.Join(t.TempDir(), "custom.png")
	const customModel = "gemini-3.1-flash-lite-image"
	rep, err := GenerateImage(ctx, ImageOptions{
		Prompt:  "retro slime sprite",
		Model:   customModel,
		OutPath: outPath,
	})
	if err != nil {
		t.Fatalf("GenerateImage(%q) failed: %v", customModel, err)
	}
	if rep.Model != customModel {
		t.Fatalf("expected exact model %q in report (zero fallback), got %q", customModel, rep.Model)
	}
	if len(seenPaths) != 1 || !strings.Contains(seenPaths[0], customModel) {
		t.Fatalf("expected request path to target %q verbatim, got %v", customModel, seenPaths)
	}

	// Verify Nano Banana 3 still rejects regional Vertex AI locations while custom non-preview models do not fail RequireGlobal.
	clearAuthEnv(t)
	adcPath := filepath.Join(t.TempDir(), "adc.json")
	if err := os.WriteFile(adcPath, []byte(`{"client_id":"c","client_secret":"s","refresh_token":"r","type":"authorized_user"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", adcPath)
	t.Setenv("GOOGLE_GENAI_USE_ENTERPRISE", "true")
	t.Setenv("GOOGLE_CLOUD_PROJECT", "test-proj")
	t.Setenv("GOOGLE_CLOUD_LOCATION", "us-west1")

	_, nb3Err := GenerateImage(ctx, ImageOptions{
		Prompt:  "hero",
		Model:   "gemini-nano-banana-3",
		OutPath: filepath.Join(t.TempDir(), "nb3.png"),
	})
	if nb3Err == nil || !strings.Contains(nb3Err.Error(), "global") {
		t.Fatalf("expected Nano Banana 3 to reject regional location us-west1, got %v", nb3Err)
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
	if !strings.Contains(err.Error(), "Gemini Enterprise") || !strings.Contains(err.Error(), "Gemini API key") {
		t.Fatalf("auth error missing actionable guidance: %v", err)
	}
	if strings.Contains(err.Error(), "us-central1") {
		t.Fatalf("auth error must not recommend us-central1: %v", err)
	}

	// 2. Ambient ADC + ambient GOOGLE_CLOUD_PROJECT must NEVER silently auto-enable Enterprise
	// without explicit GOOGLE_GENAI_USE_ENTERPRISE=true.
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

	// 2c. Explicit GOOGLE_GENAI_USE_ENTERPRISE=false/0/no with GOOGLE_CLOUD_PROJECT and no GEMINI_API_KEY
	// stays unconfigured, while opts.Enterprise=true explicitly overrides.
	for _, falsy := range []string{"false", "0", "no"} {
		t.Setenv("GOOGLE_GENAI_USE_ENTERPRISE", falsy)
		if _, err := NewClient(ctx, AuthOptions{}); err == nil {
			t.Fatalf("expected fail-fast when GOOGLE_GENAI_USE_ENTERPRISE=%q and no GEMINI_API_KEY", falsy)
		}
	}
	overrideClient, err := NewClient(ctx, AuthOptions{Enterprise: true})
	if err != nil {
		t.Fatalf("expected opts.Enterprise=true to override falsy env flag, got %v", err)
	}
	if cfg := overrideClient.ClientConfig(); cfg.Backend != genai.BackendVertexAI || cfg.Project != "ambient-gcp-project" {
		t.Fatalf("unexpected override enterprise ClientConfig: %+v", cfg)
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
	if err == nil || !strings.Contains(err.Error(), "GOOGLE_CLOUD_PROJECT") {
		t.Fatalf("expected fail-fast missing GOOGLE_CLOUD_PROJECT even when GEMINI_API_KEY is set, got %v", err)
	}

	// 4. Enterprise succeeds with project and defaults location to "global", and RequireGlobal rejects regional locations.
	t.Setenv("GOOGLE_CLOUD_PROJECT", "test-gcp-project")
	entClient, err := NewClient(ctx, AuthOptions{RequireGlobal: true})
	if err != nil {
		t.Fatalf("expected enterprise client to initialize with ADC + project: %v", err)
	}
	if cfg := entClient.ClientConfig(); cfg.Project != "test-gcp-project" || cfg.Location != "global" || cfg.Backend != genai.BackendVertexAI {
		t.Fatalf("unexpected enterprise ClientConfig: %+v", cfg)
	}
	t.Setenv("GOOGLE_CLOUD_LOCATION", "us-west1")
	if _, err := NewClient(ctx, AuthOptions{RequireGlobal: true}); err == nil || !strings.Contains(err.Error(), "global") {
		t.Fatalf("expected RequireGlobal to reject regional location us-west1, got %v", err)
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
	const leakedSecret = "AIzaSyEchoedUpstreamSecret999999"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":{"code":"unauthorized","message":"invalid api key: ` + leakedSecret + `"}}`))
	}))
	defer srv.Close()

	clearAuthEnv(t)
	t.Setenv("GEMINI_API_KEY", leakedSecret)
	t.Setenv("GOOGLE_GEMINI_BASE_URL", srv.URL)

	_, err := GenerateImage(ctx, ImageOptions{
		Prompt:  "test",
		OutPath: filepath.Join(t.TempDir(), "out.png"),
	})
	if err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "API key was rejected") {
		t.Fatalf("expected classified 401 API error, got %v", err)
	}
	if strings.Contains(err.Error(), leakedSecret) || strings.Contains(err.Error(), "AIzaSy") {
		t.Fatalf("classified error must never echo upstream secret: %v", err)
	}

	// HTTP 429 rate limit wraps gemini.ErrRateLimited without leaking upstream body.
	srv429 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"code":"resource_exhausted","message":"quota exceeded for ` + leakedSecret + `"}}`))
	}))
	defer srv429.Close()
	t.Setenv("GOOGLE_GEMINI_BASE_URL", srv429.URL)
	_, err = GenerateImage(ctx, ImageOptions{
		Prompt:  "test",
		OutPath: filepath.Join(t.TempDir(), "out429.png"),
	})
	if err == nil || !errors.Is(err, gemini.ErrRateLimited) {
		t.Fatalf("expected 429 error wrapping gemini.ErrRateLimited, got %v", err)
	}
	if strings.Contains(err.Error(), leakedSecret) {
		t.Fatalf("429 error must never echo upstream secret: %v", err)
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

func TestNewClientFromAuthStore(t *testing.T) {
	ctx := context.Background()
	clearAuthEnv(t)

	// 1. AuthOptions.Store loads strictly from <DataDir>/.env without reading os.Environ.
	dataDir := t.TempDir()
	store, err := auth.NewStore(auth.StoreOptions{
		DataDir:  dataDir,
		Provider: gemini.NewProvider(),
	})
	if err != nil {
		t.Fatalf("auth.NewStore failed: %v", err)
	}
	t.Setenv("GEMINI_API_KEY", "ambient-process-key-must-be-ignored")
	if _, err := NewClient(ctx, AuthOptions{Store: store}); err == nil {
		t.Fatalf("expected NewClient(Store) to ignore ambient os.Environ when .env is empty")
	}

	if err := store.WriteKeys(map[string]string{
		auth.EnvGeminiAPIKey: "store-api-key-123",
	}, nil); err != nil {
		t.Fatalf("store.WriteKeys failed: %v", err)
	}
	cli, err := NewClient(ctx, AuthOptions{Store: store, UseV1Beta: true})
	if err != nil {
		t.Fatalf("NewClient(Store) with GEMINI_API_KEY failed: %v", err)
	}
	if cfg := cli.ClientConfig(); cfg.Backend != genai.BackendGeminiAPI || cfg.APIKey != "store-api-key-123" || cfg.HTTPOptions.APIVersion != "v1beta" {
		t.Fatalf("unexpected Store ClientConfig: %+v", cfg)
	}

	// 2. A fresh auth.Store pointed at the same dataDir reloads persisted credentials.
	reloadedStore, err := auth.NewStore(auth.StoreOptions{
		DataDir:  dataDir,
		Provider: gemini.NewProvider(),
	})
	if err != nil {
		t.Fatalf("reloaded auth.NewStore failed: %v", err)
	}
	reloadedCli, err := NewClient(ctx, AuthOptions{Store: reloadedStore})
	if err != nil {
		t.Fatalf("NewClient(reloadedStore) failed: %v", err)
	}
	if cfg := reloadedCli.ClientConfig(); cfg.Backend != genai.BackendGeminiAPI || cfg.APIKey != "store-api-key-123" {
		t.Fatalf("unexpected reloaded Store ClientConfig: %+v", cfg)
	}

	// 3. Enterprise RequireGlobal rejects regional location and accepts global.
	adcPath := filepath.Join(t.TempDir(), "adc.json")
	if err := os.WriteFile(adcPath, []byte(`{"client_id":"c","client_secret":"s","refresh_token":"r","type":"authorized_user"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", adcPath)
	if _, err := store.ConfigureEnterprise("envfile-gcp-proj", "us-west1"); err != nil {
		t.Fatalf("ConfigureEnterprise regional failed: %v", err)
	}
	if _, err := NewClient(ctx, AuthOptions{Store: store, RequireGlobal: true}); err == nil || !strings.Contains(err.Error(), "global") {
		t.Fatalf("expected RequireGlobal to reject us-west1, got %v", err)
	}
	if _, err := store.ConfigureEnterprise("envfile-gcp-proj", "global"); err != nil {
		t.Fatalf("ConfigureEnterprise global failed: %v", err)
	}
	entCli, err := NewClient(ctx, AuthOptions{Store: store, UseV1Beta: true, RequireGlobal: true})
	if err != nil {
		t.Fatalf("NewClient(Store) enterprise global failed: %v", err)
	}
	if cfg := entCli.ClientConfig(); cfg.Backend != genai.BackendVertexAI || cfg.Project != "envfile-gcp-proj" || cfg.Location != "global" {
		t.Fatalf("unexpected Enterprise ClientConfig: %+v", cfg)
	}
}
