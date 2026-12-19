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

// Package media implements Google Gen AI image and music generation tools for
// Nano Banana and Lyria models using both Interactions and Models APIs.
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

	"cloud.google.com/go/auth"
	"cloud.google.com/go/auth/credentials"
	"github.com/danicat/game-studio/mcp/pathjail"
	"google.golang.org/genai"
	"google.golang.org/genai/interactions/models/apierrors"
	"google.golang.org/genai/interactions/models/interactions"
)

const authRemediationMessage = `Authentication guidance:
  Open Configure AI support in Game Studio Settings (⌘,) or run "game-studio-mcp setup auth" in your terminal:
  Option 1: Gemini Developer API (API Key):
    GOOGLE_GENAI_USE_ENTERPRISE="false"
    GEMINI_API_KEY="your-api-key"
  Option 2: Vertex AI / Gemini Enterprise (Application Default Credentials):
    Run "gcloud auth application-default login" in your terminal, then set:
    GOOGLE_GENAI_USE_ENTERPRISE="true"
    GOOGLE_CLOUD_PROJECT="your-gcp-project-id"
    GOOGLE_CLOUD_LOCATION="global"
CRITICAL FOR AGENTS: Fail fast. Never ask the user to paste raw API keys into chat. Do NOT attempt unauthorized workarounds, fallback media generators, or procedural placeholder files.`

var supportedImageMIMETypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".webp": "image/webp",
	".heic": "image/heic",
	".heif": "image/heif",
}

// AuthOptions configures Layer 1 Vertex AI / Gemini Enterprise or Gemini Developer API authentication.
// Credentials resolve strictly from explicit process env (for CLI/CI overrides) and ${PLUGIN_DATA}/.env (mode 0600).
// Layer 1 auth is never overridden from the iframe or Settings dialog.
type AuthOptions struct {
	Enterprise    bool
	EnvFilePath   string
	UseV1Beta     bool
	RequireGlobal bool
	Timeout       time.Duration
}

type inputImageData struct {
	mimeType      string
	data          []byte
	referenceType string // "", "BASE_IMAGE", or "MASK"
}

func isTruthyEnv(val string) bool {
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "true", "1", "yes":
		return true
	default:
		return false
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// AuthStatus describes read-only runtime AI credential status resolved through the exact same
// path as NewClient (never returning secret API key values).
type AuthStatus struct {
	Mode       string
	Backend    string
	BackendID  string // "gemini_enterprise", "gemini_api", or "none"
	Source     string
	Project    string
	Location   string
	EnvPath    string
	EnvExists  bool
	Configured bool
	Detail     string
}

type resolvedAuth struct {
	useEnterprise bool
	source        string
	envPath       string
	envExists     bool
	apiKey        string
	project       string
	location      string
	creds         *auth.Credentials
	err           error
}

func lookupLayer1Var(fileEnv map[string]string, envPath string, reloaded bool, keys ...string) (val string, source string) {
	fileSource := ".env"
	if envPath != "" {
		fileSource = envPath
	}
	if reloaded {
		for _, k := range keys {
			if v := strings.TrimSpace(fileEnv[k]); !IsUnsetValue(v) {
				return v, fileSource
			}
		}
		return "", "None"
	}
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); !IsUnsetValue(v) {
			if fv := strings.TrimSpace(fileEnv[k]); !IsUnsetValue(fv) && fv == v {
				return v, fileSource
			}
			return v, "Process environment"
		}
	}
	for _, k := range keys {
		if v := strings.TrimSpace(fileEnv[k]); !IsUnsetValue(v) {
			return v, fileSource
		}
	}
	return "", "None"
}

func resolveVertexAuth(ctx context.Context, configuredProject, location, source, envPath string, envExists bool) resolvedAuth {
	creds, err := credentials.DetectDefault(&credentials.DetectOptions{
		Scopes: []string{"https://www.googleapis.com/auth/cloud-platform"},
	})
	if err != nil {
		return resolvedAuth{
			useEnterprise: true,
			source:        source,
			envPath:       envPath,
			envExists:     envExists,
			project:       configuredProject,
			location:      location,
			err:           fmt.Errorf("failed to load Google Cloud Application Default Credentials for Vertex AI / Gemini Enterprise: %w\n\n%s", err, authRemediationMessage),
		}
	}
	project := configuredProject
	if project == "" {
		if adcProject, projErr := creds.ProjectID(ctx); projErr == nil && strings.TrimSpace(adcProject) != "" {
			project = strings.TrimSpace(adcProject)
		} else if quotaProject, quotaErr := creds.QuotaProjectID(ctx); quotaErr == nil && strings.TrimSpace(quotaProject) != "" {
			project = strings.TrimSpace(quotaProject)
		}
	}
	if project == "" {
		return resolvedAuth{
			useEnterprise: true,
			source:        source,
			envPath:       envPath,
			envExists:     envExists,
			location:      location,
			creds:         creds,
			err:           fmt.Errorf("no GCP Project ID found for Vertex AI / Gemini Enterprise (set GOOGLE_CLOUD_PROJECT in %s or process environment)\n\n%s", firstNonEmpty(envPath, ".env"), authRemediationMessage),
		}
	}
	return resolvedAuth{
		useEnterprise: true,
		source:        source,
		envPath:       envPath,
		envExists:     envExists,
		project:       project,
		location:      location,
		creds:         creds,
	}
}

func resolveRuntimeAuth(ctx context.Context, opts AuthOptions) resolvedAuth {
	envPath := cleanEnvPath(opts.EnvFilePath)
	var (
		fileEnv   map[string]string
		envExists bool
		reloaded  bool
	)
	if cachedEnv, cachedExists, ok := lookupReloadedDotEnv(envPath); ok {
		fileEnv = cachedEnv
		envExists = cachedExists
		reloaded = true
	} else {
		var parseErr error
		fileEnv, envExists, parseErr = ParseEnvFile(envPath)
		if parseErr != nil {
			return resolvedAuth{
				source:    envPath,
				envPath:   envPath,
				envExists: envExists,
				err:       fmt.Errorf("failed to load AI credentials from %s: %w\n\n%s", envPath, parseErr, authRemediationMessage),
			}
		}
	}

	apiKey, apiKeySource := lookupLayer1Var(fileEnv, envPath, reloaded, "GEMINI_API_KEY", "GOOGLE_API_KEY")
	configuredProject, projectSource := lookupLayer1Var(fileEnv, envPath, reloaded, "GOOGLE_CLOUD_PROJECT", "GCP_PROJECT")
	location, locSource := lookupLayer1Var(fileEnv, envPath, reloaded, "GOOGLE_CLOUD_LOCATION", "GOOGLE_CLOUD_REGION")
	if location == "" {
		location = "global"
	}
	enterpriseVal, enterpriseSource := lookupLayer1Var(fileEnv, envPath, reloaded, "GOOGLE_GENAI_USE_ENTERPRISE", "GOOGLE_GENAI_USE_VERTEXAI")
	explicitEnterprise := opts.Enterprise || isTruthyEnv(enterpriseVal)

	vertexSource := firstNonEmpty(
		nonNone(projectSource),
		nonNone(enterpriseSource),
		nonNone(locSource),
		"Application Default Credentials",
	)

	if explicitEnterprise {
		return resolveVertexAuth(ctx, configuredProject, location, vertexSource, envPath, envExists)
	}

	if apiKey != "" {
		return resolvedAuth{
			source:    apiKeySource,
			envPath:   envPath,
			envExists: envExists,
			apiKey:    apiKey,
		}
	}

	// Never silently auto-detect hidden cross-plugin files or unconfigured ADC that could bill the wrong account.
	return resolvedAuth{
		source:    "None",
		envPath:   envPath,
		envExists: envExists,
		err:       fmt.Errorf("AI credentials are not configured (set GEMINI_API_KEY or GOOGLE_GENAI_USE_ENTERPRISE + GOOGLE_CLOUD_PROJECT in %s or process environment)\n\n%s", firstNonEmpty(envPath, "~/.gemini/antigravity/plugin_data/game-studio/.env"), authRemediationMessage),
	}
}

func nonNone(source string) string {
	if strings.EqualFold(strings.TrimSpace(source), "none") {
		return ""
	}
	return strings.TrimSpace(source)
}

// InspectAuthStatus resolves read-only AI credential readiness from process env without exposing raw API keys.
func InspectAuthStatus(ctx context.Context) AuthStatus {
	return InspectAuthStatusWithOptions(ctx, AuthOptions{})
}

// InspectAuthStatusWithOptions resolves AI credential readiness using the exact same resolver as
// image_generate, sprite_animate, and music_generate without exposing raw API keys.
func InspectAuthStatusWithOptions(ctx context.Context, opts AuthOptions) AuthStatus {
	res := resolveRuntimeAuth(ctx, opts)
	if res.useEnterprise {
		if res.err == nil && res.project != "" {
			return AuthStatus{
				Mode:       "Enterprise / ADC",
				Backend:    "Vertex AI / Gemini Enterprise",
				BackendID:  "gemini_enterprise",
				Source:     res.source,
				Project:    res.project,
				Location:   res.location,
				EnvPath:    res.envPath,
				EnvExists:  res.envExists,
				Configured: true,
				Detail:     fmt.Sprintf("Project %s (%s) via %s.", res.project, res.location, res.source),
			}
		}
		if res.creds != nil && res.project == "" {
			return AuthStatus{
				Mode:       "Missing project",
				Backend:    "Vertex AI / Gemini Enterprise",
				BackendID:  "gemini_enterprise",
				Source:     res.source,
				Project:    "",
				Location:   res.location,
				EnvPath:    res.envPath,
				EnvExists:  res.envExists,
				Configured: false,
				Detail:     "Google Cloud ADC found, but GOOGLE_CLOUD_PROJECT is not set.",
			}
		}
		return AuthStatus{
			Mode:       "Not signed in",
			Backend:    "Vertex AI / Gemini Enterprise",
			BackendID:  "gemini_enterprise",
			Source:     res.source,
			Project:    res.project,
			Location:   res.location,
			EnvPath:    res.envPath,
			EnvExists:  res.envExists,
			Configured: false,
			Detail:     "Run gcloud auth application-default login for Vertex AI, or switch to a Gemini API key in Configure AI support.",
		}
	}
	if res.err == nil && res.apiKey != "" {
		return AuthStatus{
			Mode:       "Gemini API",
			Backend:    "Gemini Developer API",
			BackendID:  "gemini_api",
			Source:     res.source,
			Project:    "",
			Location:   "",
			EnvPath:    res.envPath,
			EnvExists:  res.envExists,
			Configured: true,
			Detail:     fmt.Sprintf("Gemini API key loaded from %s.", res.source),
		}
	}
	return AuthStatus{
		Mode:       "Not configured",
		Backend:    "Not configured",
		BackendID:  "none",
		Source:     "None",
		Project:    "",
		Location:   "",
		EnvPath:    res.envPath,
		EnvExists:  res.envExists,
		Configured: false,
		Detail:     "Open Configure AI support in Settings (⌘,) or run game-studio-mcp setup auth to enable AI media generation.",
	}
}

// ProbeAuth verifies live AI credentials with a 15-second timeout by calling Models.List(PageSize: 1).
// Any returned error has secrets redacted.
func ProbeAuth(ctx context.Context, opts AuthOptions) error {
	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	var extraSecrets []string
	if fileEnv, _, parseErr := ParseEnvFile(opts.EnvFilePath); parseErr == nil {
		extraSecrets = append(extraSecrets, fileEnv["GEMINI_API_KEY"], fileEnv["GOOGLE_API_KEY"])
	}

	client, err := NewClient(probeCtx, opts)
	if err != nil {
		return errors.New(RedactSecrets(err.Error(), extraSecrets...))
	}
	if _, err := client.Models.List(probeCtx, &genai.ListModelsConfig{PageSize: 1}); err != nil {
		return errors.New(RedactSecrets(err.Error(), extraSecrets...))
	}
	return nil
}

// NewClient initializes a Google Gen AI client using either Vertex AI / Gemini
// Enterprise Application Default Credentials (genai.BackendEnterprise) or a
// Gemini Developer API key (genai.BackendGeminiAPI), failing fast if missing.
func NewClient(ctx context.Context, opts AuthOptions) (*genai.Client, error) {
	res := resolveRuntimeAuth(ctx, opts)
	if res.err != nil {
		return nil, res.err
	}
	var httpOpts genai.HTTPOptions
	if opts.Timeout > 0 {
		t := opts.Timeout
		httpOpts.Timeout = &t
	}
	if res.useEnterprise {
		if opts.RequireGlobal && !strings.EqualFold(res.location, "global") {
			return nil, fmt.Errorf("requested model requires the global Vertex AI endpoint (set GOOGLE_CLOUD_LOCATION=\"global\" in %s or process environment, got %q)", firstNonEmpty(res.envPath, ".env"), res.location)
		}
		return genai.NewClient(ctx, &genai.ClientConfig{
			Backend:     genai.BackendEnterprise,
			Project:     res.project,
			Location:    res.location,
			Credentials: res.creds,
			HTTPOptions: httpOpts,
		})
	}
	if opts.UseV1Beta {
		httpOpts.APIVersion = "v1beta"
	}
	return genai.NewClient(ctx, &genai.ClientConfig{
		Backend:     genai.BackendGeminiAPI,
		APIKey:      res.apiKey,
		HTTPOptions: httpOpts,
	})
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

func isAuthHTTPStatus(code int) bool {
	return code == http.StatusUnauthorized || code == http.StatusForbidden
}

func wrapAPIError(op, modelID string, err error) error {
	if err == nil {
		return nil
	}
	var gErr genai.APIError
	if errors.As(err, &gErr) {
		if isAuthHTTPStatus(gErr.Code) {
			return fmt.Errorf("API auth error %s with %s: %w\n\n%s", op, modelID, err, authRemediationMessage)
		}
		return fmt.Errorf("API error %s with %s: %w", op, modelID, err)
	}
	var gErrPtr *genai.APIError
	if errors.As(err, &gErrPtr) && gErrPtr != nil {
		if isAuthHTTPStatus(gErrPtr.Code) {
			return fmt.Errorf("API auth error %s with %s: %w\n\n%s", op, modelID, err, authRemediationMessage)
		}
		return fmt.Errorf("API error %s with %s: %w", op, modelID, err)
	}
	var intClientErr *apierrors.CreateInteractionClientError
	if errors.As(err, &intClientErr) && intClientErr != nil {
		if intClientErr.HTTPMeta.Response != nil && isAuthHTTPStatus(intClientErr.HTTPMeta.Response.StatusCode) {
			return fmt.Errorf("API auth error %s with %s: %w\n\n%s", op, modelID, err, authRemediationMessage)
		}
		return fmt.Errorf("API error %s with %s: %w", op, modelID, err)
	}
	var intServerErr *apierrors.CreateInteractionServerError
	if errors.As(err, &intServerErr) && intServerErr != nil {
		return fmt.Errorf("API error %s with %s: %w", op, modelID, err)
	}
	var intAPIErr *apierrors.APIError
	if errors.As(err, &intAPIErr) && intAPIErr != nil {
		if isAuthHTTPStatus(intAPIErr.StatusCode) {
			return fmt.Errorf("API auth error %s with %s: %w\n\n%s", op, modelID, err, authRemediationMessage)
		}
		return fmt.Errorf("API error %s with %s: %w", op, modelID, err)
	}
	return fmt.Errorf("error %s with %s: %w", op, modelID, err)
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
