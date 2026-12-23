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

// Package media implements Google Gen AI image and video generation tools for
// Nano Banana and Gemini Omni models using both Interactions and Models APIs.
package media

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/danicat/game-studio/mcp/pathjail"
	"github.com/danicat/mcp-app-kit/auth"
	"github.com/danicat/mcp-app-kit/auth/gemini"
	"github.com/danicat/mcp-app-kit/stdio"
	"google.golang.org/genai"
	"google.golang.org/genai/interactions/models/apierrors"
	"google.golang.org/genai/interactions/models/interactions"
)

var supportedImageMIMETypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".webp": "image/webp",
	".heic": "image/heic",
	".heif": "image/heif",
}

// AuthOptions configures Vertex AI / Gemini Enterprise or Gemini Developer API authentication
// via mcp-app-kit/auth and mcp-app-kit/auth/gemini with zero process-global env mutation.
type AuthOptions struct {
	Enterprise    bool
	Store         *auth.Store
	UseV1Beta     bool
	RequireGlobal bool
	Timeout       time.Duration
}

type inputImageData struct {
	mimeType      string
	data          []byte
	referenceType string // "", "BASE_IMAGE", or "MASK"
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func cleanEnvVal(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || stdio.IsUnexpandedPlaceholder(trimmed) {
		return ""
	}
	return trimmed
}

func processEnvSnapshot() auth.Snapshot {
	vals := make(map[string]string)
	if v := firstNonEmpty(cleanEnvVal(os.Getenv(auth.EnvUseEnterprise)), cleanEnvVal(os.Getenv("GOOGLE_GENAI_USE_VERTEXAI"))); v != "" {
		vals[auth.EnvUseEnterprise] = v
	}
	if v := firstNonEmpty(cleanEnvVal(os.Getenv(auth.EnvCloudProject)), cleanEnvVal(os.Getenv("GCP_PROJECT"))); v != "" {
		vals[auth.EnvCloudProject] = v
	}
	if v := firstNonEmpty(cleanEnvVal(os.Getenv(auth.EnvCloudLocation)), cleanEnvVal(os.Getenv("GOOGLE_CLOUD_REGION"))); v != "" {
		vals[auth.EnvCloudLocation] = v
	}
	if v := cleanEnvVal(os.Getenv(auth.EnvGeminiAPIKey)); v != "" {
		vals[auth.EnvGeminiAPIKey] = v
	}
	if v := cleanEnvVal(os.Getenv(auth.EnvGoogleAPIKey)); v != "" {
		vals[auth.EnvGoogleAPIKey] = v
	}
	return auth.NewSnapshot(vals, gemini.NewProvider())
}

func resolveAuthSnapshot(opts AuthOptions) auth.Snapshot {
	var snap auth.Snapshot
	if opts.Store != nil {
		// Settings() re-parses .env on disk if externally modified without running a network probe.
		_ = opts.Store.Settings()
		snap = opts.Store.Snapshot()
	} else {
		snap = processEnvSnapshot()
	}

	if opts.Enterprise {
		vals := make(map[string]string, len(snap.Keys())+1)
		for _, k := range snap.Keys() {
			vals[k] = snap.Get(k)
		}
		vals[auth.EnvUseEnterprise] = "true"
		snap = auth.NewSnapshot(vals, gemini.NewProvider())
	}
	return snap
}

// NewClient initializes a Google Gen AI client using mcp-app-kit/auth/gemini from the
// resolved auth.Snapshot without mutating process environment variables, failing fast
// when credentials are missing or invalid.
func NewClient(ctx context.Context, opts AuthOptions) (*genai.Client, error) {
	snap := resolveAuthSnapshot(opts)
	status := auth.ClassifyGemini(snap)
	if !status.Configured {
		return nil, errors.New(status.Detail)
	}
	if status.Backend == auth.BackendEnterprise && opts.RequireGlobal && !strings.EqualFold(status.Location, "global") {
		return nil, fmt.Errorf("requested model requires the global Vertex AI endpoint (set GOOGLE_CLOUD_LOCATION=\"global\", got %q)", status.Location)
	}

	var provOpts []gemini.Option
	if opts.UseV1Beta && status.Backend == auth.BackendAPIKey {
		provOpts = append(provOpts, gemini.WithAPIVersion("v1beta"))
	}
	if opts.Timeout > 0 && status.Backend != auth.BackendEnterprise {
		provOpts = append(provOpts, gemini.WithHTTPClient(&http.Client{Timeout: opts.Timeout}))
	}

	return gemini.NewProvider(provOpts...).NewClient(ctx, snap)
}

func clientBackend(client *genai.Client) auth.Backend {
	if client != nil && client.ClientConfig().Backend == genai.BackendVertexAI {
		return auth.BackendEnterprise
	}
	return auth.BackendAPIKey
}

func normalizeAPIMode(mode string) (string, error) {
	trimmed := strings.TrimSpace(mode)
	if trimmed == "" {
		return "interactions", nil
	}
	switch trimmed {
	case "interactions", "models":
		return trimmed, nil
	default:
		return "", fmt.Errorf("unsupported apiMode %q (valid choices: interactions, models)", mode)
	}
}

func detectImageMIMEType(imgPath string) (string, error) {
	trimmed := strings.TrimSpace(imgPath)
	if trimmed == "" {
		return "", fmt.Errorf("input image path cannot be empty")
	}
	ext := strings.ToLower(filepath.Ext(trimmed))
	if mime, ok := supportedImageMIMETypes[ext]; ok {
		return mime, nil
	}
	if ext == "" {
		ext = "(none)"
	}
	return "", fmt.Errorf("unsupported input image format %q for %q (supported: .heic, .heif, .jpeg, .jpg, .png, .webp)", ext, imgPath)
}

func validateInputImagePaths(paths []string, maxCount int, maxLabel string) ([]string, error) {
	if len(paths) > maxCount {
		return nil, fmt.Errorf("maximum of %d %s allowed (got %d)", maxCount, maxLabel, len(paths))
	}
	mimes := make([]string, 0, len(paths))
	for _, p := range paths {
		mime, err := detectImageMIMEType(p)
		if err != nil {
			return nil, err
		}
		mimes = append(mimes, mime)
	}
	return mimes, nil
}

func loadInputImages(paths []string, mimes []string, baseDir string) ([]inputImageData, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	out := make([]inputImageData, 0, len(paths))
	for i, p := range paths {
		safePath, err := pathjail.ValidatePath(p, baseDir)
		if err != nil {
			return nil, fmt.Errorf("input image %q: %w", p, err)
		}
		raw, err := os.ReadFile(safePath)
		if err != nil {
			return nil, fmt.Errorf("read input image %q: %w", safePath, err)
		}
		out = append(out, inputImageData{
			mimeType: mimes[i],
			data:     raw,
		})
	}
	return out, nil
}

func buildInteractionsInput(prompt string, images []inputImageData, promptFirst bool) interactions.InteractionsInput {
	if len(images) == 0 {
		return interactions.NewInteractionsInput(prompt)
	}
	contents := make([]interactions.Content, 0, len(images)+1)
	if promptFirst && strings.TrimSpace(prompt) != "" {
		contents = append(contents, interactions.NewContent(interactions.TextContent{Text: prompt}))
	}
	for _, img := range images {
		b64 := base64.StdEncoding.EncodeToString(img.data)
		mime := interactions.ImageContentMimeType(img.mimeType)
		ic := interactions.ImageContent{
			Data:     &b64,
			MimeType: &mime,
		}
		switch img.referenceType {
		case "BASE_IMAGE":
			ic.Annotations = []interactions.ImageAnnotation{
				interactions.NewImageAnnotation(interactions.ImageMetadata{
					ReferenceType: interactions.ImageReferenceTypeBaseImage.ToPointer(),
				}),
			}
		case "MASK":
			ic.Annotations = []interactions.ImageAnnotation{
				interactions.NewImageAnnotation(interactions.ImageMetadata{
					ReferenceType: interactions.ImageReferenceTypeMask.ToPointer(),
				}),
			}
		}
		contents = append(contents, interactions.NewContent(ic))
	}
	if !promptFirst && strings.TrimSpace(prompt) != "" {
		contents = append(contents, interactions.NewContent(interactions.TextContent{Text: prompt}))
	}
	return interactions.NewInteractionsInput(contents)
}

func buildModelsContents(prompt string, images []inputImageData, promptFirst bool) []*genai.Content {
	parts := make([]*genai.Part, 0, len(images)+1)
	if promptFirst && strings.TrimSpace(prompt) != "" {
		parts = append(parts, genai.NewPartFromText(prompt))
	}
	for _, img := range images {
		p := genai.NewPartFromBytes(img.data, img.mimeType)
		switch img.referenceType {
		case "BASE_IMAGE":
			p.ImageMetadata = &genai.ImageMetadata{
				ReferenceType: genai.ImageReferenceTypeBaseImage,
			}
		case "MASK":
			p.ImageMetadata = &genai.ImageMetadata{
				ReferenceType: genai.ImageReferenceTypeMask,
			}
		}
		parts = append(parts, p)
	}
	if !promptFirst && strings.TrimSpace(prompt) != "" {
		parts = append(parts, genai.NewPartFromText(prompt))
	}
	return []*genai.Content{genai.NewContentFromParts(parts, genai.RoleUser)}
}

func writeOutputFile(outPath string, data []byte, baseDir string) (string, error) {
	safePath, err := pathjail.ValidatePath(outPath, baseDir)
	if err != nil {
		return "", fmt.Errorf("output path %q: %w", outPath, err)
	}
	if dir := filepath.Dir(safePath); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", fmt.Errorf("create output directory %q: %w", dir, err)
		}
	}
	if err := os.WriteFile(safePath, data, 0o644); err != nil {
		return "", fmt.Errorf("write output file %q: %w", safePath, err)
	}
	return safePath, nil
}

// wrapAPIError maps Google GenAI Models and Interactions SDK errors into secret-free
// category errors via gemini.ClassifyError without echoing raw upstream error bodies.
func wrapAPIError(op, modelID string, backend auth.Backend, err error) error {
	if err == nil {
		return nil
	}
	label := fmt.Sprintf("%s (%s)", op, modelID)

	var intClientErr *apierrors.CreateInteractionClientError
	if errors.As(err, &intClientErr) && intClientErr != nil && intClientErr.HTTPMeta.Response != nil && intClientErr.HTTPMeta.Response.StatusCode > 0 {
		return gemini.ClassifyError(label, backend, genai.APIError{Code: intClientErr.HTTPMeta.Response.StatusCode})
	}
	var intServerErr *apierrors.CreateInteractionServerError
	if errors.As(err, &intServerErr) && intServerErr != nil && intServerErr.HTTPMeta.Response != nil && intServerErr.HTTPMeta.Response.StatusCode > 0 {
		return gemini.ClassifyError(label, backend, genai.APIError{Code: intServerErr.HTTPMeta.Response.StatusCode})
	}
	var intAPIErr *apierrors.APIError
	if errors.As(err, &intAPIErr) && intAPIErr != nil && intAPIErr.StatusCode > 0 {
		return gemini.ClassifyError(label, backend, genai.APIError{Code: intAPIErr.StatusCode})
	}
	return gemini.ClassifyError(label, backend, err)
}

func checkInteractionResponse(inter *interactions.Interaction) error {
	if inter == nil {
		return fmt.Errorf("empty interaction response returned by API")
	}
	if len(inter.Errors) > 0 {
		msgs := make([]string, 0, len(inter.Errors))
		for _, e := range inter.Errors {
			code := ""
			if e.Code != nil {
				code = *e.Code
			}
			msg := ""
			if e.Message != nil {
				msg = *e.Message
			}
			if code != "" && msg != "" {
				msgs = append(msgs, fmt.Sprintf("%s: %s", code, msg))
			} else if msg != "" {
				msgs = append(msgs, msg)
			} else if code != "" {
				msgs = append(msgs, code)
			}
		}
		if len(msgs) > 0 {
			return fmt.Errorf("interaction failed (%s): %s", inter.Status, strings.Join(msgs, "; "))
		}
	}
	if inter.Status == interactions.InteractionStatusFailed {
		return fmt.Errorf("interaction failed with status %q", inter.Status)
	}
	return nil
}

func extractInteractionText(inter *interactions.Interaction) string {
	if inter == nil {
		return ""
	}
	if inter.OutputText != nil && strings.TrimSpace(*inter.OutputText) != "" {
		return *inter.OutputText
	}
	var parts []string
	for _, step := range inter.Steps {
		if step.Type != interactions.StepTypeModelOutput || step.ModelOutputStep == nil {
			continue
		}
		for _, block := range step.ModelOutputStep.Content {
			if block.Type == interactions.ContentTypeText && block.TextContent != nil && block.TextContent.Text != "" {
				parts = append(parts, block.TextContent.Text)
			}
		}
	}
	return strings.Join(parts, "\n")
}
