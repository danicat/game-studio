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
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/danicat/mcp-app-kit/auth"
	"google.golang.org/genai/interactions/models/apierrors"
	"google.golang.org/genai/interactions/models/components"
	"google.golang.org/genai/interactions/models/interactions"
)

func TestClientHelpersAndAuthSnapshot(t *testing.T) {
	if got := firstNonEmpty("", "  ", " alpha ", "beta"); got != "alpha" {
		t.Fatalf("firstNonEmpty = %q, want alpha", got)
	}
	if got := firstNonEmpty("", " "); got != "" {
		t.Fatalf("firstNonEmpty empty = %q", got)
	}
	if got := cleanEnvVal("${UNEXPANDED_VAR}"); got != "" {
		t.Fatalf("cleanEnvVal placeholder = %q, want empty", got)
	}
	if got := cleanEnvVal("  real-val  "); got != "real-val" {
		t.Fatalf("cleanEnvVal = %q, want real-val", got)
	}

	clearAuthEnv(t)
	t.Setenv("GOOGLE_GENAI_USE_VERTEXAI", "true")
	t.Setenv("GCP_PROJECT", "fallback-proj")
	t.Setenv("GOOGLE_CLOUD_REGION", "global")
	t.Setenv("GOOGLE_API_KEY", "fallback-key")
	snap := resolveAuthSnapshot(AuthOptions{})
	if snap.Get(auth.EnvUseEnterprise) != "true" || snap.Get(auth.EnvCloudProject) != "fallback-proj" || snap.Get(auth.EnvCloudLocation) != "global" || snap.Get(auth.EnvGoogleAPIKey) != "fallback-key" {
		t.Fatalf("unexpected fallback snapshot values: keys=%v", snap.Keys())
	}

	// Enterprise: true overrides snapshot to enterprise mode.
	clearAuthEnv(t)
	t.Setenv("GEMINI_API_KEY", "dev-key")
	forced := resolveAuthSnapshot(AuthOptions{Enterprise: true})
	if forced.Get(auth.EnvUseEnterprise) != "true" {
		t.Fatalf("expected Enterprise: true to force %s=true", auth.EnvUseEnterprise)
	}

	// normalizeAPIMode & detectImageMIMEType & validateInputImagePaths.
	if m, err := normalizeAPIMode(""); err != nil || m != "interactions" {
		t.Fatalf("normalizeAPIMode('') = %q %v", m, err)
	}
	if m, err := normalizeAPIMode("models"); err != nil || m != "models" {
		t.Fatalf("normalizeAPIMode('models') = %q %v", m, err)
	}
	if _, err := normalizeAPIMode("grpc"); err == nil {
		t.Fatal("expected unsupported apiMode to fail")
	}
	for ext, want := range map[string]string{
		"a.png":  "image/png",
		"a.JPG":  "image/jpeg",
		"a.jpeg": "image/jpeg",
		"a.webp": "image/webp",
		"a.heic": "image/heic",
		"a.heif": "image/heif",
	} {
		if got, err := detectImageMIMEType(ext); err != nil || got != want {
			t.Fatalf("detectImageMIMEType(%q) = %q %v, want %q", ext, got, err, want)
		}
	}
	for _, bad := range []string{"", "   ", "noext", "bad.gif"} {
		if _, err := detectImageMIMEType(bad); err == nil {
			t.Fatalf("expected detectImageMIMEType(%q) to fail", bad)
		}
	}
	if _, err := validateInputImagePaths([]string{"a.png", "b.png"}, 1, "images"); err == nil {
		t.Fatal("expected exceeding maxCount to fail")
	}
}

func TestBuildInputsWrapErrorAndInteractionChecks(t *testing.T) {
	imgs := []inputImageData{
		{mimeType: "image/png", data: []byte{1, 2}, referenceType: "BASE_IMAGE"},
		{mimeType: "image/png", data: []byte{3, 4}, referenceType: "MASK"},
	}

	// Models contents ordering + reference types.
	cFirst := buildModelsContents("edit sword", imgs, true)
	if len(cFirst) != 1 || len(cFirst[0].Parts) != 3 || cFirst[0].Parts[0].Text != "edit sword" ||
		cFirst[0].Parts[1].ImageMetadata == nil || cFirst[0].Parts[2].ImageMetadata == nil {
		t.Fatalf("unexpected buildModelsContents(promptFirst=true): %+v", cFirst[0].Parts)
	}
	cLast := buildModelsContents("edit sword", imgs, false)
	if len(cLast[0].Parts) != 3 || cLast[0].Parts[2].Text != "edit sword" {
		t.Fatalf("unexpected buildModelsContents(promptFirst=false): %+v", cLast[0].Parts)
	}

	// Interactions input with and without images, and with whitespace-only prompt.
	if inText := buildInteractionsInput("hello", nil, true); inText.Str == nil || *inText.Str != "hello" {
		t.Fatalf("expected text-only InteractionsInput, got %+v", inText)
	}
	inMulti := buildInteractionsInput("edit", imgs, false)
	if len(inMulti.ArrayOfContent) != 3 {
		t.Fatalf("expected 3 content items, got %d", len(inMulti.ArrayOfContent))
	}
	if inPromptFirst := buildInteractionsInput("lead", imgs, true); len(inPromptFirst.ArrayOfContent) != 3 || inPromptFirst.ArrayOfContent[0].TextContent == nil || inPromptFirst.ArrayOfContent[0].TextContent.Text != "lead" {
		t.Fatalf("expected promptFirst text at index 0, got %+v", inPromptFirst.ArrayOfContent)
	}
	if inBlank := buildInteractionsInput("   ", imgs, true); len(inBlank.ArrayOfContent) != 2 {
		t.Fatalf("expected whitespace prompt omitted, got %d items", len(inBlank.ArrayOfContent))
	}
	if inBlankAfter := buildInteractionsInput("   ", imgs, false); len(inBlankAfter.ArrayOfContent) != 2 {
		t.Fatalf("expected trailing whitespace prompt omitted, got %d items", len(inBlankAfter.ArrayOfContent))
	}

	// writeOutputFile fails fast on blocked root path; loadInputImages fails on missing file.
	if runtime.GOOS != "windows" {
		if _, err := writeOutputFile("/blocked.png", []byte("x"), ""); err == nil {
			t.Fatal("expected writeOutputFile on blocked root to fail")
		}
	}
	if _, err := loadInputImages([]string{filepath.Join(t.TempDir(), "missing.png")}, []string{"image/png"}, ""); err == nil {
		t.Fatal("expected missing input image to fail loadInputImages")
	}

	// wrapAPIError handles nil, client/server/API errors, zero-status fallthrough, and hides upstream secrets.
	if wrapAPIError("op", "m", auth.BackendAPIKey, nil) != nil {
		t.Fatal("expected nil error to return nil")
	}
	clientErr := &apierrors.CreateInteractionClientError{
		HTTPMeta: components.HTTPMetadata{Response: &http.Response{StatusCode: 401}},
	}
	if got := wrapAPIError("image", "nb3", auth.BackendAPIKey, clientErr); got == nil || !strings.Contains(got.Error(), "401") {
		t.Fatalf("expected classified 401 error, got %v", got)
	}
	zeroClientErr := &apierrors.CreateInteractionClientError{}
	if got := wrapAPIError("image", "nb3", auth.BackendAPIKey, zeroClientErr); got == nil {
		t.Fatal("expected zero-status client error to still classify")
	}
	serverErr := &apierrors.CreateInteractionServerError{
		HTTPMeta: components.HTTPMetadata{Response: &http.Response{StatusCode: 503}},
	}
	if got := wrapAPIError("image", "nb3", auth.BackendAPIKey, serverErr); got == nil || !strings.Contains(got.Error(), "503") {
		t.Fatalf("expected classified 503 error, got %v", got)
	}
	rawAPIErr := &apierrors.APIError{StatusCode: 429, Body: "AIzaSySecretToken1234567890"}
	if got := wrapAPIError("image", "nb3", auth.BackendAPIKey, rawAPIErr); got == nil || !strings.Contains(got.Error(), "429") || strings.Contains(got.Error(), "AIzaSy") {
		t.Fatalf("expected secret-free 429 error, got %v", got)
	}
	if got := wrapAPIError("image", "nb3", auth.BackendAPIKey, &apierrors.APIError{StatusCode: 0}); got == nil {
		t.Fatal("expected zero-status APIError to classify")
	}
	if got := wrapAPIError("image", "nb3", auth.BackendAPIKey, errors.New("network timeout")); got == nil {
		t.Fatal("expected generic error classification")
	}

	// checkInteractionResponse covers nil, code+msg, msg-only, code-only, failed status, and ok.
	if err := checkInteractionResponse(nil); err == nil {
		t.Fatal("expected nil interaction to fail")
	}
	codeStr, msgStr := "INVALID_ARGUMENT", "bad prompt"
	if err := checkInteractionResponse(&interactions.Interaction{
		Status: interactions.InteractionStatusFailed,
		Errors: []interactions.Error{{Code: &codeStr, Message: &msgStr}},
	}); err == nil || !strings.Contains(err.Error(), "INVALID_ARGUMENT: bad prompt") {
		t.Fatalf("unexpected code+msg error: %v", err)
	}
	if err := checkInteractionResponse(&interactions.Interaction{
		Status: interactions.InteractionStatusFailed,
		Errors: []interactions.Error{{Message: &msgStr}},
	}); err == nil || !strings.Contains(err.Error(), "bad prompt") {
		t.Fatalf("unexpected msg-only error: %v", err)
	}
	if err := checkInteractionResponse(&interactions.Interaction{
		Status: interactions.InteractionStatusFailed,
		Errors: []interactions.Error{{Code: &codeStr}},
	}); err == nil || !strings.Contains(err.Error(), "INVALID_ARGUMENT") {
		t.Fatalf("unexpected code-only error: %v", err)
	}
	if err := checkInteractionResponse(&interactions.Interaction{Status: interactions.InteractionStatusFailed}); err == nil {
		t.Fatal("expected failed status without Errors slice to fail")
	}
	if err := checkInteractionResponse(&interactions.Interaction{Status: interactions.InteractionStatusCompleted}); err != nil {
		t.Fatalf("expected completed interaction to pass: %v", err)
	}

	// extractInteractionText handles nil, OutputText, and multi-step ModelOutputStep.
	if extractInteractionText(nil) != "" {
		t.Fatal("expected empty string for nil interaction")
	}
	outTxt := "direct output"
	if got := extractInteractionText(&interactions.Interaction{OutputText: &outTxt}); got != "direct output" {
		t.Fatalf("extractInteractionText OutputText = %q", got)
	}
	stepInter := &interactions.Interaction{
		Steps: []interactions.Step{
			{
				Type: interactions.StepTypeModelOutput,
				ModelOutputStep: &interactions.ModelOutputStep{
					Content: []interactions.Content{
						{Type: interactions.ContentTypeText, TextContent: &interactions.TextContent{Text: "line1"}},
						{Type: interactions.ContentTypeText, TextContent: &interactions.TextContent{Text: "line2"}},
					},
				},
			},
		},
	}
	if got := extractInteractionText(stepInter); got != "line1\nline2" {
		t.Fatalf("extractInteractionText steps = %q, want line1\\nline2", got)
	}
}

func TestExtractVideoFramesAndFFmpegBoundaries(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()

	if _, err := ExtractVideoFrames(ctx, "   ", 12); err == nil {
		t.Fatal("expected empty video path to fail")
	}
	if _, err := ExtractVideoFrames(ctx, filepath.Join(tmp, "missing.mp4"), 12); err == nil {
		t.Fatal("expected missing video file to fail")
	}

	mp4 := filepath.Join(tmp, "clip.mp4")
	if err := os.WriteFile(mp4, []byte("ftypisom"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Verify imageToRGBA handles both direct RGBA and non-RGBA inputs.
	nrgba := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	nrgba.SetNRGBA(0, 0, color.NRGBA{R: 255, G: 0, B: 0, A: 255})
	conv := imageToRGBA(nrgba)
	if conv.Bounds().Dx() != 2 || conv.RGBAAt(0, 0).R != 255 {
		t.Fatalf("imageToRGBA conversion failed: %+v", conv.RGBAAt(0, 0))
	}
	direct := image.NewRGBA(image.Rect(0, 0, 2, 2))
	if imageToRGBA(direct) != direct {
		t.Fatal("expected 0-origin *image.RGBA to be returned directly")
	}

	// loadExtractedPNGDir fails on empty dir and invalid PNG, succeeds on sorted valid PNGs.
	emptyOut := t.TempDir()
	if _, err := loadExtractedPNGDir(emptyOut); err == nil {
		t.Fatal("expected empty frame dir to fail")
	}
	pngBytes := makeTestPNG(t, 4, 4)
	if err := os.WriteFile(filepath.Join(emptyOut, "frame_0001.png"), pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(emptyOut, "frame_0002.png"), pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	frames, err := loadExtractedPNGDir(emptyOut)
	if err != nil || len(frames) != 2 {
		t.Fatalf("loadExtractedPNGDir failed: len=%d err=%v", len(frames), err)
	}
	badOut := t.TempDir()
	if err := os.WriteFile(filepath.Join(badOut, "frame_0001.png"), []byte("not-a-png"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadExtractedPNGDir(badOut); err == nil {
		t.Fatal("expected corrupted frame PNG to fail")
	}

	if runtime.GOOS == "windows" {
		return
	}

	// Fake ffmpeg binary verifying fps clamping (<=0 -> 12, >60 -> 60) and error handling.
	fixturePNG := filepath.Join(tmp, "fixture.png")
	if err := os.WriteFile(fixturePNG, pngBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	argsLog := filepath.Join(tmp, "args.log")
	fakeFFmpeg := filepath.Join(tmp, "fake-ffmpeg")
	script := fmt.Sprintf(`#!/bin/sh
echo "$@" >> %q
out=""
for arg in "$@"; do out="$arg"; done
dir=$(dirname "$out")
cp %q "$dir/frame_0001.png"
`, argsLog, fixturePNG)
	if err := os.WriteFile(fakeFFmpeg, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FFMPEG_PATH", fakeFFmpeg)

	gotDefault, err := ExtractVideoFrames(ctx, mp4, 0)
	if err != nil || len(gotDefault) != 1 {
		t.Fatalf("ExtractVideoFrames(fps=0) failed: len=%d err=%v", len(gotDefault), err)
	}
	gotClamped, err := ExtractVideoFrames(ctx, mp4, 120)
	if err != nil || len(gotClamped) != 1 {
		t.Fatalf("ExtractVideoFrames(fps=120) failed: len=%d err=%v", len(gotClamped), err)
	}
	logged, err := os.ReadFile(argsLog)
	if err != nil || !strings.Contains(string(logged), "fps=12") || !strings.Contains(string(logged), "fps=60") {
		t.Fatalf("expected fps=12 and fps=60 in ffmpeg args, got %q", string(logged))
	}

	// Failing ffmpeg reports stderr detail.
	failFFmpeg := filepath.Join(tmp, "fail-ffmpeg")
	if err := os.WriteFile(failFFmpeg, []byte("#!/bin/sh\necho 'codec boom' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FFMPEG_PATH", failFFmpeg)
	if _, err := ExtractVideoFrames(ctx, mp4, 12); err == nil || !strings.Contains(err.Error(), "codec boom") {
		t.Fatalf("expected ffmpeg stderr error, got %v", err)
	}
}
