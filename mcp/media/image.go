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
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/danicat/game-studio/mcp/pathjail"
	"github.com/danicat/mcp-app-kit/auth/gemini"
	_ "golang.org/x/image/webp"
	"google.golang.org/genai"
	"google.golang.org/genai/interactions/models/interactions"
	"google.golang.org/genai/interactions/models/operations"
)

const (
	defaultImageModelAlias = "nano-banana-3"
	modelNanoBanana3       = "gemini-nano-banana-3"
	maxImageInputImages    = 14
	minCustomPixelArea     = 250000  // ~512x512 (~0.26 MP)
	maxCustomPixelArea     = 4200000 // ~2048x2048 (~4.2 MP)
	maxCustomAspectRatio   = 8.0
	heavyImageTimeout      = 300 * time.Second
)

var imageModelMap = map[string]string{
	"nano-banana-3":        modelNanoBanana3,
	"gemini-nano-banana-3": modelNanoBanana3,
}

var retiredImageAliases = map[string]bool{
	"nano-banana":        true,
	"nano-banana-2":      true,
	"nano-banana-2.1":    true,
	"nano-banana-2-1":    true,
	"nano-banana-2-lite": true,
	"nano-banana-lite":   true,
	"nano-banana-pro":    true,
}

var validAspectRatios = map[string]bool{
	"1:1": true, "1:4": true, "1:8": true, "2:3": true, "3:2": true,
	"3:4": true, "4:1": true, "4:3": true, "4:5": true, "5:4": true,
	"8:1": true, "9:16": true, "16:9": true, "21:9": true,
}

// ImageOptions configures a Gemini Nano Banana 3 image generation, editing,
// masking, upsampling, layer decomposition, or SVG layering request.
type ImageOptions struct {
	Prompt                string
	Model                 string
	AspectRatio           string
	Resolution            string
	Background            string // "", "auto", "transparent", "opaque"
	Task                  string // "", "upscale", "svg_layering"
	APIMode               string // "models" (default) or "interactions"
	InputImages           []string
	BaseImage             string // Tagged as BASE_IMAGE for binary mask editing
	MaskImage             string // Tagged as MASK (lossless PNG) for binary mask editing
	ThinkingLevel         string // "", "minimal", "medium", "high"
	Search                bool
	ImageSearch           bool
	PreviousInteractionID string // Stateful multi-turn chaining in interactions mode
	OutPath               string
	OutDir                string // Multi-image output directory (layer decomposition, batch upscale, SVG+PNG)
	BaseDir               string
	Auth                  AuthOptions
}

// ImageGenerateReport is the structured result returned by image_generate.
type ImageGenerateReport struct {
	OutPath          string   `json:"outPath"`
	OutPaths         []string `json:"outPaths"`
	Model            string   `json:"model"`
	APIMode          string   `json:"apiMode"`
	MIMEType         string   `json:"mimeType"`
	BytesWritten     int      `json:"bytesWritten"`
	Width            int      `json:"width"`
	Height           int      `json:"height"`
	InteractionID    string   `json:"interactionId,omitempty"`
	Text             string   `json:"text,omitempty"`
	GroundingSources []string `json:"groundingSources"`
}

type generatedImagePart struct {
	data     []byte
	mimeType string
}

type validatedImageConfig struct {
	prompt                string
	modelID               string
	aspectRatio           string
	imageSize             string
	isCustomSize          bool
	background            string
	task                  string
	apiMode               string
	thinkingLevel         string
	previousInteractionID string
	inputMIMEs            []string
	baseImageMIME         string
	maskImageMIME         string
}

func resolveImageModel(modelArg string) (string, error) {
	normalized := strings.TrimSpace(modelArg)
	if normalized == "" {
		normalized = defaultImageModelAlias
	}
	if strings.HasPrefix(normalized, "imagen-") {
		return "", fmt.Errorf("retired Imagen model %q shut down on August 17, 2026; migrate to 'nano-banana-3' (gemini-nano-banana-3)", normalized)
	}
	if retiredImageAliases[normalized] {
		return "", fmt.Errorf("retired model alias %q is no longer supported; use 'nano-banana-3' (gemini-nano-banana-3) or pass a canonical Gemini model ID directly", normalized)
	}
	if canonical, ok := imageModelMap[normalized]; ok {
		return canonical, nil
	}
	validID, err := gemini.ValidateModelID(normalized)
	if err != nil {
		return "", fmt.Errorf("invalid image model ID %q: %w", modelArg, err)
	}
	return validID, nil
}

func modelRequiresGlobalEndpoint(modelID string) bool {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	return lower == modelNanoBanana3 ||
		strings.HasSuffix(lower, "/"+modelNanoBanana3) ||
		strings.Contains(lower, "nano-banana") ||
		strings.HasSuffix(lower, "-preview")
}

func parseCustomDimensions(raw string) (w, h int, ok bool, err error) {
	lower := strings.ToLower(strings.TrimSpace(raw))
	parts := strings.Split(lower, "x")
	if len(parts) != 2 {
		return 0, 0, false, nil
	}
	w, errW := strconv.Atoi(strings.TrimSpace(parts[0]))
	h, errH := strconv.Atoi(strings.TrimSpace(parts[1]))
	if errW != nil || errH != nil {
		return 0, 0, false, nil
	}
	if w <= 0 || h <= 0 {
		return 0, 0, true, fmt.Errorf("custom resolution %q must have positive width and height", raw)
	}
	area := w * h
	if area < minCustomPixelArea || area > maxCustomPixelArea {
		return 0, 0, true, fmt.Errorf("custom resolution %q (%d px) is outside Nano Banana 3 limits (~512x512 to ~2048x2048)", raw, area)
	}
	ratio := float64(w) / float64(h)
	if ratio < 1.0 {
		ratio = 1.0 / ratio
	}
	if ratio > maxCustomAspectRatio {
		return 0, 0, true, fmt.Errorf("custom resolution %q exceeds the 1:8 to 8:1 aspect ratio limit", raw)
	}
	return w, h, true, nil
}

func validateImageOptions(opts ImageOptions) (validatedImageConfig, error) {
	modelID, err := resolveImageModel(opts.Model)
	if err != nil {
		return validatedImageConfig{}, err
	}

	task := strings.ToLower(strings.TrimSpace(opts.Task))
	switch task {
	case "", "upscale", "svg_layering":
	default:
		return validatedImageConfig{}, fmt.Errorf("unsupported task %q (supported: upscale, svg_layering)", opts.Task)
	}

	prompt := strings.TrimSpace(opts.Prompt)
	if prompt == "" && task != "upscale" {
		return validatedImageConfig{}, fmt.Errorf("prompt is required (except when task is 'upscale')")
	}
	if strings.TrimSpace(opts.OutPath) == "" && strings.TrimSpace(opts.OutDir) == "" {
		return validatedImageConfig{}, fmt.Errorf("outPath or outDir is required")
	}

	prevID := strings.TrimSpace(opts.PreviousInteractionID)
	rawAPIMode := strings.TrimSpace(opts.APIMode)
	if rawAPIMode == "" {
		if prevID != "" {
			rawAPIMode = "interactions"
		} else {
			rawAPIMode = "models"
		}
	}
	apiMode, err := normalizeAPIMode(rawAPIMode)
	if err != nil {
		return validatedImageConfig{}, err
	}
	if prevID != "" && apiMode != "interactions" {
		return validatedImageConfig{}, fmt.Errorf("previousInteractionId requires apiMode 'interactions' (got %q)", apiMode)
	}

	background := strings.ToLower(strings.TrimSpace(opts.Background))
	switch background {
	case "", "auto", "transparent", "opaque":
	default:
		return validatedImageConfig{}, fmt.Errorf("unsupported background %q (supported: auto, transparent, opaque)", opts.Background)
	}

	rawRes := strings.TrimSpace(opts.Resolution)
	if rawRes == "" {
		if task == "upscale" || task == "svg_layering" {
			rawRes = "2K"
		} else {
			rawRes = "1K"
		}
	}
	if rawRes == "512" || strings.EqualFold(rawRes, "512px") {
		return validatedImageConfig{}, fmt.Errorf("legacy resolution %q is not supported on nano-banana-3; use custom dimensions like '512x512' or '1K', '2K', '4K', '8K'", rawRes)
	}

	imageSize := rawRes
	isCustomSize := false
	switch strings.ToUpper(rawRes) {
	case "1K", "2K", "4K", "8K":
		imageSize = strings.ToUpper(rawRes)
	default:
		w, h, matched, dimErr := parseCustomDimensions(rawRes)
		if !matched {
			return validatedImageConfig{}, fmt.Errorf("unsupported resolution %q (supported: 1K, 2K, 4K, 8K, or custom WxH such as 1024x256)", rawRes)
		}
		if dimErr != nil {
			return validatedImageConfig{}, dimErr
		}
		imageSize = fmt.Sprintf("%dx%d", w, h)
		isCustomSize = true
	}

	if task == "upscale" {
		if isCustomSize || imageSize == "1K" {
			return validatedImageConfig{}, fmt.Errorf("task 'upscale' supports target resolution 2K, 4K, or 8K (got %q)", rawRes)
		}
	}

	aspectRatio := strings.TrimSpace(opts.AspectRatio)
	if isCustomSize && aspectRatio != "" {
		return validatedImageConfig{}, fmt.Errorf("aspectRatio %q cannot be combined with custom WxH resolution %q", aspectRatio, imageSize)
	}
	if aspectRatio != "" && !validAspectRatios[aspectRatio] {
		return validatedImageConfig{}, fmt.Errorf("unsupported aspectRatio %q (supported: 1:1, 1:4, 1:8, 2:3, 3:2, 3:4, 4:1, 4:3, 4:5, 5:4, 8:1, 9:16, 16:9, 21:9)", aspectRatio)
	}
	if aspectRatio == "" && !isCustomSize && task != "upscale" && len(opts.InputImages) == 0 && strings.TrimSpace(opts.BaseImage) == "" {
		aspectRatio = "1:1"
	}

	thinking := strings.ToLower(strings.TrimSpace(opts.ThinkingLevel))
	if thinking != "" {
		switch thinking {
		case "minimal", "medium", "high":
		default:
			return validatedImageConfig{}, fmt.Errorf("unsupported thinkingLevel %q (valid choices: minimal, medium, high)", opts.ThinkingLevel)
		}
	}

	baseImgPath := strings.TrimSpace(opts.BaseImage)
	maskImgPath := strings.TrimSpace(opts.MaskImage)
	if maskImgPath != "" && baseImgPath == "" {
		return validatedImageConfig{}, fmt.Errorf("maskImage requires baseImage to be set")
	}
	if baseImgPath != "" && maskImgPath == "" {
		return validatedImageConfig{}, fmt.Errorf("baseImage requires maskImage to be set for binary mask editing")
	}
	if maskImgPath != "" {
		if background == "transparent" {
			return validatedImageConfig{}, fmt.Errorf("binary mask editing (baseImage + maskImage) requires an opaque base image; omit background or use 'opaque'")
		}
		if task != "" {
			return validatedImageConfig{}, fmt.Errorf("binary mask editing (baseImage + maskImage) cannot be combined with task %q", task)
		}
		if imageSize == "4K" || imageSize == "8K" {
			return validatedImageConfig{}, fmt.Errorf("binary mask editing (baseImage + maskImage) supports resolutions up to 2K (got %q)", imageSize)
		}
	}

	var baseImageMIME, maskImageMIME string
	extraImgCount := 0
	if baseImgPath != "" {
		m, err := detectImageMIMEType(baseImgPath)
		if err != nil {
			return validatedImageConfig{}, fmt.Errorf("baseImage: %w", err)
		}
		baseImageMIME = m
		extraImgCount++
	}
	if maskImgPath != "" {
		if !strings.EqualFold(filepath.Ext(maskImgPath), ".png") {
			return validatedImageConfig{}, fmt.Errorf("maskImage %q must be a lossless .png binary mask", maskImgPath)
		}
		maskImageMIME = "image/png"
		extraImgCount++
	}

	if len(opts.InputImages)+extraImgCount > maxImageInputImages {
		return validatedImageConfig{}, fmt.Errorf("maximum of %d total input images allowed (got %d)", maxImageInputImages, len(opts.InputImages)+extraImgCount)
	}
	inputMIMEs, err := validateInputImagePaths(opts.InputImages, maxImageInputImages, "input/reference images")
	if err != nil {
		return validatedImageConfig{}, err
	}
	if task == "upscale" && len(opts.InputImages)+extraImgCount == 0 && prevID == "" {
		return validatedImageConfig{}, fmt.Errorf("task 'upscale' requires at least one image in inputImages/baseImage or previousInteractionId")
	}

	return validatedImageConfig{
		prompt:                prompt,
		modelID:               modelID,
		aspectRatio:           aspectRatio,
		imageSize:             imageSize,
		isCustomSize:          isCustomSize,
		background:            background,
		task:                  task,
		apiMode:               apiMode,
		thinkingLevel:         thinking,
		previousInteractionID: prevID,
		inputMIMEs:            inputMIMEs,
		baseImageMIME:         baseImageMIME,
		maskImageMIME:         maskImageMIME,
	}, nil
}

// GenerateImage validates arguments, authenticates against Google Gen AI, generates
// or edits images via Gemini Nano Banana 3, writes output file(s), and returns a metadata report.
func GenerateImage(ctx context.Context, opts ImageOptions) (ImageGenerateReport, error) {
	cfg, err := validateImageOptions(opts)
	if err != nil {
		return ImageGenerateReport{}, err
	}

	if strings.TrimSpace(opts.OutPath) != "" {
		if _, err := pathjail.ValidatePath(opts.OutPath, opts.BaseDir); err != nil {
			return ImageGenerateReport{}, fmt.Errorf("output path %q: %w", opts.OutPath, err)
		}
	}
	if strings.TrimSpace(opts.OutDir) != "" {
		if _, err := pathjail.ValidatePath(opts.OutDir, opts.BaseDir); err != nil {
			return ImageGenerateReport{}, fmt.Errorf("output directory %q: %w", opts.OutDir, err)
		}
	}

	authOpts := opts.Auth
	authOpts.UseV1Beta = true
	authOpts.RequireGlobal = modelRequiresGlobalEndpoint(cfg.modelID)
	if cfg.imageSize == "8K" || cfg.task == "svg_layering" || strings.TrimSpace(opts.OutDir) != "" {
		if authOpts.Timeout < heavyImageTimeout {
			authOpts.Timeout = heavyImageTimeout
		}
	}

	if authOpts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, authOpts.Timeout)
		defer cancel()
	}

	client, err := NewClient(ctx, authOpts)
	if err != nil {
		return ImageGenerateReport{}, err
	}

	images, err := loadAllImageInputs(opts, cfg)
	if err != nil {
		return ImageGenerateReport{}, err
	}

	var outputs []generatedImagePart
	var text string
	var sources []string
	var interactionID string

	if cfg.apiMode == "interactions" {
		outputs, text, sources, interactionID, err = generateImageInteractions(ctx, client, cfg, opts, images)
	} else {
		outputs, text, sources, err = generateImageModels(ctx, client, cfg, opts, images)
	}
	if err != nil {
		return ImageGenerateReport{}, err
	}
	if sources == nil {
		sources = make([]string, 0)
	}
	if len(outputs) == 0 {
		return ImageGenerateReport{}, fmt.Errorf("no image returned from %s (%s API)", cfg.modelID, cfg.apiMode)
	}

	writtenPaths, primaryMIME, primaryBytes, primaryW, primaryH, err := writeGeneratedImageOutputs(opts, cfg, outputs)
	if err != nil {
		return ImageGenerateReport{}, err
	}

	primaryPath := ""
	if len(writtenPaths) > 0 {
		primaryPath = writtenPaths[0]
	}

	return ImageGenerateReport{
		OutPath:          primaryPath,
		OutPaths:         writtenPaths,
		Model:            cfg.modelID,
		APIMode:          cfg.apiMode,
		MIMEType:         primaryMIME,
		BytesWritten:     primaryBytes,
		Width:            primaryW,
		Height:           primaryH,
		InteractionID:    interactionID,
		Text:             text,
		GroundingSources: sources,
	}, nil
}

func loadAllImageInputs(opts ImageOptions, cfg validatedImageConfig) ([]inputImageData, error) {
	var all []inputImageData
	var baseRaw, maskRaw []byte
	if basePath := strings.TrimSpace(opts.BaseImage); basePath != "" {
		safePath, err := pathjail.ValidatePath(basePath, opts.BaseDir)
		if err != nil {
			return nil, fmt.Errorf("baseImage %q: %w", basePath, err)
		}
		raw, err := os.ReadFile(safePath)
		if err != nil {
			return nil, fmt.Errorf("read baseImage %q: %w", safePath, err)
		}
		baseRaw = raw
		all = append(all, inputImageData{
			mimeType:      cfg.baseImageMIME,
			data:          raw,
			referenceType: "BASE_IMAGE",
		})
	}
	if maskPath := strings.TrimSpace(opts.MaskImage); maskPath != "" {
		safePath, err := pathjail.ValidatePath(maskPath, opts.BaseDir)
		if err != nil {
			return nil, fmt.Errorf("maskImage %q: %w", maskPath, err)
		}
		raw, err := os.ReadFile(safePath)
		if err != nil {
			return nil, fmt.Errorf("read maskImage %q: %w", safePath, err)
		}
		maskRaw = raw
		all = append(all, inputImageData{
			mimeType:      cfg.maskImageMIME,
			data:          raw,
			referenceType: "MASK",
		})
	}
	if len(baseRaw) > 0 && len(maskRaw) > 0 {
		if err := validateBinaryMaskInputs(baseRaw, maskRaw); err != nil {
			return nil, err
		}
	}
	refs, err := loadInputImages(opts.InputImages, cfg.inputMIMEs, opts.BaseDir)
	if err != nil {
		return nil, err
	}
	all = append(all, refs...)
	return all, nil
}

// validateBinaryMaskInputs enforces Nano Banana 3 binary mask requirements upfront
// (matching dimensions, ~512x512..2K area bounds, fully opaque baseImage, >=1 white mask pixel)
// so invalid inputs fail fast with actionable diagnostics instead of opaque HTTP 400 responses.
func validateBinaryMaskInputs(baseRaw, maskRaw []byte) error {
	baseImg, _, err := image.Decode(bytes.NewReader(baseRaw))
	if err != nil {
		return fmt.Errorf("decode baseImage: %w", err)
	}
	maskImg, _, err := image.Decode(bytes.NewReader(maskRaw))
	if err != nil {
		return fmt.Errorf("decode maskImage: %w", err)
	}
	bb := baseImg.Bounds()
	mb := maskImg.Bounds()
	bw, bh := bb.Dx(), bb.Dy()
	mw, mh := mb.Dx(), mb.Dy()
	if bw != mw || bh != mh {
		return fmt.Errorf("binary mask dimensions (%dx%d) must exactly match baseImage dimensions (%dx%d)", mw, mh, bw, bh)
	}
	area := bw * bh
	if area < minCustomPixelArea || area > maxCustomPixelArea {
		return fmt.Errorf("binary mask baseImage %dx%d (%d px) is outside supported bounds (%d..%d px, roughly 512x512 up to 2K)", bw, bh, area, minCustomPixelArea, maxCustomPixelArea)
	}
	for y := bb.Min.Y; y < bb.Max.Y; y++ {
		for x := bb.Min.X; x < bb.Max.X; x++ {
			_, _, _, a := baseImg.At(x, y).RGBA()
			if a < 0xFFFF {
				return fmt.Errorf("binary mask editing requires a fully opaque baseImage (found transparent pixel at %d,%d)", x-bb.Min.X, y-bb.Min.Y)
			}
		}
	}
	hasWhite := false
	for y := mb.Min.Y; y < mb.Max.Y && !hasWhite; y++ {
		for x := mb.Min.X; x < mb.Max.X; x++ {
			r, g, b, a := maskImg.At(x, y).RGBA()
			if a > 0x8000 && r > 0x8000 && g > 0x8000 && b > 0x8000 {
				hasWhite = true
				break
			}
		}
	}
	if !hasWhite {
		return fmt.Errorf("binary maskImage contains no white edit pixels; paint at least one region to edit")
	}
	return nil
}

func isSVGMIME(mimeType string, data []byte) bool {
	if strings.Contains(strings.ToLower(mimeType), "svg") {
		return true
	}
	trimmed := bytes.TrimSpace(data)
	return bytes.HasPrefix(trimmed, []byte("<svg")) || (bytes.HasPrefix(trimmed, []byte("<?xml")) && bytes.Contains(trimmed[:min(len(trimmed), 256)], []byte("<svg")))
}

func extForImageMIME(mimeType string, data []byte) string {
	if isSVGMIME(mimeType, data) {
		return ".svg"
	}
	switch strings.ToLower(strings.TrimSpace(mimeType)) {
	case "image/jpeg", "image/jpg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	default:
		return ".png"
	}
}

func prepareRasterBytes(outPath string, imgBytes []byte, mimeType string) ([]byte, string, int, int, error) {
	if isSVGMIME(mimeType, imgBytes) {
		return imgBytes, "image/svg+xml", 0, 0, nil
	}
	var width, height int
	var decodedFormat string
	if imgCfg, format, decErr := image.DecodeConfig(bytes.NewReader(imgBytes)); decErr == nil {
		width = imgCfg.Width
		height = imgCfg.Height
		decodedFormat = format
		if mimeType == "" && format != "" {
			mimeType = "image/" + format
		}
	}
	// Transcode JPEG/WebP/GIF responses to real PNG when target path ends in .png.
	if strings.EqualFold(filepath.Ext(outPath), ".png") && decodedFormat != "png" {
		img, _, decErr := image.Decode(bytes.NewReader(imgBytes))
		if decErr != nil {
			return nil, "", 0, 0, fmt.Errorf("decode %s image for PNG transcode: %w", decodedFormat, decErr)
		}
		var pngBuf bytes.Buffer
		if encErr := png.Encode(&pngBuf, img); encErr != nil {
			return nil, "", 0, 0, fmt.Errorf("encode image as PNG: %w", encErr)
		}
		imgBytes = pngBuf.Bytes()
		mimeType = "image/png"
		b := img.Bounds()
		width, height = b.Dx(), b.Dy()
	}
	if mimeType == "" {
		mimeType = http.DetectContentType(imgBytes)
	}
	return imgBytes, mimeType, width, height, nil
}

func writeGeneratedImageOutputs(opts ImageOptions, cfg validatedImageConfig, parts []generatedImagePart) ([]string, string, int, int, int, error) {
	outPath := strings.TrimSpace(opts.OutPath)
	outDir := strings.TrimSpace(opts.OutDir)

	writtenPaths := make([]string, 0, len(parts))
	var primaryMIME string
	var primaryBytes, primaryW, primaryH int

	for idx, part := range parts {
		targetPath := ""
		isSVG := isSVGMIME(part.mimeType, part.data)

		if outDir != "" {
			stem := "layer"
			if cfg.task == "upscale" {
				stem = "upscaled"
			} else if cfg.task == "svg_layering" {
				stem = "layered"
			}
			if outPath != "" {
				base := filepath.Base(outPath)
				if s := strings.TrimSuffix(base, filepath.Ext(base)); s != "" {
					stem = s
				}
			}
			if cfg.task == "svg_layering" {
				if isSVG {
					targetPath = filepath.Join(outDir, stem+".svg")
				} else {
					targetPath = filepath.Join(outDir, stem+"_preview.png")
				}
			} else if len(parts) == 1 && outPath != "" {
				targetPath = outPath
			} else {
				ext := ".png"
				if isSVG {
					ext = ".svg"
				}
				targetPath = filepath.Join(outDir, fmt.Sprintf("%s_%02d%s", stem, idx, ext))
			}
		} else {
			if cfg.task == "svg_layering" {
				ext := filepath.Ext(outPath)
				stem := strings.TrimSuffix(outPath, ext)
				if isSVG {
					targetPath = stem + ".svg"
				} else {
					targetPath = stem + "_preview.png"
				}
			} else if idx == 0 {
				targetPath = outPath
			} else {
				ext := filepath.Ext(outPath)
				if ext == "" {
					ext = extForImageMIME(part.mimeType, part.data)
				}
				stem := strings.TrimSuffix(outPath, ext)
				targetPath = fmt.Sprintf("%s_%d%s", stem, idx, ext)
			}
		}

		data, mimeType, w, h, err := prepareRasterBytes(targetPath, part.data, part.mimeType)
		if err != nil {
			return nil, "", 0, 0, 0, err
		}
		written, err := writeOutputFile(targetPath, data, opts.BaseDir)
		if err != nil {
			return nil, "", 0, 0, 0, err
		}
		writtenPaths = append(writtenPaths, written)
		if idx == 0 {
			primaryMIME = mimeType
			primaryBytes = len(data)
			primaryW = w
			primaryH = h
		}
	}

	return writtenPaths, primaryMIME, primaryBytes, primaryW, primaryH, nil
}

func generateImageInteractions(ctx context.Context, client *genai.Client, cfg validatedImageConfig, opts ImageOptions, images []inputImageData) ([]generatedImagePart, string, []string, string, error) {
	input := buildInteractionsInput(cfg.prompt, images, false)

	isBinaryMask := cfg.maskImageMIME != ""
	imgRF := interactions.ImageResponseFormat{}
	if !isBinaryMask {
		if cfg.aspectRatio != "" {
			ar := interactions.ImageResponseFormatAspectRatio(cfg.aspectRatio)
			imgRF.AspectRatio = &ar
		}
		if cfg.imageSize != "" {
			sz := interactions.ImageResponseFormatImageSize(cfg.imageSize)
			imgRF.ImageSize = &sz
		}
	}
	if isBinaryMask {
		bg := interactions.ImageBackgroundOpaque
		imgRF.Background = &bg
	} else if cfg.background != "" {
		bg := interactions.ImageBackground(cfg.background)
		imgRF.Background = &bg
	}
	if cfg.background == "transparent" || strings.EqualFold(filepath.Ext(opts.OutPath), ".png") || strings.TrimSpace(opts.OutDir) != "" {
		if cfg.task != "svg_layering" {
			pngMime := interactions.ImageResponseFormatMimeTypeImagePng
			imgRF.MimeType = &pngMime
		}
	}
	rf := interactions.NewCreateModelInteractionResponseFormat(
		interactions.NewResponseFormat(imgRF),
	)

	var tools []interactions.Tool
	if opts.ImageSearch {
		tools = append(tools, interactions.NewTool(interactions.GoogleSearch{
			SearchTypes: []interactions.GoogleSearchSearchType{
				interactions.GoogleSearchSearchTypeWebSearch,
				interactions.GoogleSearchSearchTypeImageSearch,
			},
		}))
	} else if opts.Search {
		tools = append(tools, interactions.NewTool(interactions.GoogleSearch{}))
	}

	var genCfg *interactions.GenerationConfig
	if cfg.thinkingLevel != "" || cfg.task != "" {
		genCfg = &interactions.GenerationConfig{}
		if cfg.thinkingLevel != "" {
			tl := interactions.ThinkingLevel(cfg.thinkingLevel)
			genCfg.ThinkingLevel = &tl
		}
		if cfg.task != "" {
			taskVal := interactions.ImageConfigTask(cfg.task)
			genCfg.ImageConfig = &interactions.ImageConfig{
				Task: &taskVal,
			}
		}
	}

	reqBody := interactions.CreateModelInteraction{
		Model:            interactions.Model(cfg.modelID),
		Input:            &input,
		ResponseFormat:   &rf,
		Tools:            tools,
		GenerationConfig: genCfg,
	}
	if cfg.task == "svg_layering" {
		reqBody.ResponseModalities = []interactions.ResponseModality{
			interactions.ResponseModalityText,
			interactions.ResponseModalityImage,
		}
	}
	if cfg.previousInteractionID != "" {
		prev := cfg.previousInteractionID
		reqBody.PreviousInteractionID = &prev
	}

	res, err := client.Interactions.Create(ctx, operations.CreateInteractionRequest{
		Body: operations.NewCreateInteractionRequestBody(reqBody),
	})
	if err != nil {
		return nil, "", nil, "", wrapAPIError("generating image", cfg.modelID, clientBackend(client), err)
	}
	if err := checkInteractionResponse(res.Interaction); err != nil {
		return nil, "", nil, "", err
	}

	inter := res.Interaction
	outputs, err := extractInteractionImages(inter)
	if err != nil {
		return nil, "", nil, "", err
	}

	text := extractInteractionText(inter)
	sources := extractInteractionGroundingSources(inter)
	interID := ""
	if inter.ID != nil {
		interID = strings.TrimSpace(*inter.ID)
	}
	return outputs, text, sources, interID, nil
}

func extractInteractionImages(inter *interactions.Interaction) ([]generatedImagePart, error) {
	var out []generatedImagePart

	for _, step := range inter.Steps {
		if step.Type != interactions.StepTypeModelOutput || step.ModelOutputStep == nil {
			continue
		}
		for _, block := range step.ModelOutputStep.Content {
			if block.Type == interactions.ContentTypeImage && block.ImageContent != nil && block.ImageContent.Data != nil && strings.TrimSpace(*block.ImageContent.Data) != "" {
				decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(*block.ImageContent.Data))
				if err != nil {
					return nil, fmt.Errorf("decode base64 image from Interactions API response: %w", err)
				}
				mimeType := ""
				if block.ImageContent.MimeType != nil {
					mimeType = string(*block.ImageContent.MimeType)
				}
				out = append(out, generatedImagePart{data: decoded, mimeType: mimeType})
			}
		}
	}

	if len(out) == 0 && inter.OutputImage != nil && inter.OutputImage.Data != nil && strings.TrimSpace(*inter.OutputImage.Data) != "" {
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(*inter.OutputImage.Data))
		if err != nil {
			return nil, fmt.Errorf("decode base64 image from Interactions API response: %w", err)
		}
		mimeType := ""
		if inter.OutputImage.MimeType != nil {
			mimeType = string(*inter.OutputImage.MimeType)
		}
		out = append(out, generatedImagePart{data: decoded, mimeType: mimeType})
	}

	if len(out) == 0 {
		return nil, fmt.Errorf("no image returned from Interactions API response")
	}
	return out, nil
}

func extractInteractionGroundingSources(inter *interactions.Interaction) []string {
	sources := make([]string, 0)
	seen := make(map[string]bool)
	addSource := func(src string) {
		trimmed := strings.TrimSpace(src)
		if trimmed != "" && !seen[trimmed] {
			seen[trimmed] = true
			sources = append(sources, trimmed)
		}
	}

	for _, step := range inter.Steps {
		if step.Type != interactions.StepTypeModelOutput || step.ModelOutputStep == nil {
			continue
		}
		for _, block := range step.ModelOutputStep.Content {
			if block.Type != interactions.ContentTypeText || block.TextContent == nil {
				continue
			}
			for _, ann := range block.TextContent.Annotations {
				switch ann.Type {
				case interactions.AnnotationTypeURLCitation:
					if ann.URLCitation != nil && ann.URLCitation.URL != nil {
						addSource(*ann.URLCitation.URL)
					}
				case interactions.AnnotationTypeFileCitation:
					if ann.FileCitation != nil && ann.FileCitation.DocumentURI != nil {
						addSource(*ann.FileCitation.DocumentURI)
					}
				case interactions.AnnotationTypePlaceCitation:
					if ann.PlaceCitation != nil && ann.PlaceCitation.URL != nil {
						addSource(*ann.PlaceCitation.URL)
					}
				}
			}
		}
	}
	return sources
}

func mapGenAIThinkingLevel(level string) genai.ThinkingLevel {
	switch level {
	case "minimal":
		return genai.ThinkingLevelMinimal
	case "medium":
		return genai.ThinkingLevelMedium
	case "high":
		return genai.ThinkingLevelHigh
	default:
		return genai.ThinkingLevelUnspecified
	}
}

func mapGenAIBackground(bg string) genai.Background {
	switch bg {
	case "auto":
		return genai.BackgroundAuto
	case "transparent":
		return genai.BackgroundTransparent
	case "opaque":
		return genai.BackgroundOpaque
	default:
		return ""
	}
}

func mapGenAIImageTask(task string) genai.ImageTask {
	switch task {
	case "upscale":
		return genai.ImageTaskUpscale
	case "svg_layering":
		return genai.ImageTaskSvgLayering
	default:
		return ""
	}
}

func generateImageModels(ctx context.Context, client *genai.Client, cfg validatedImageConfig, opts ImageOptions, images []inputImageData) ([]generatedImagePart, string, []string, error) {
	contents := buildModelsContents(cfg.prompt, images, false)
	isBinaryMask := cfg.maskImageMIME != ""
	var imgCfg *genai.ImageConfig
	if isBinaryMask {
		// Binary mask outputs automatically pin to BASE_IMAGE's dimensions; match official
		// Vertex AI schema by omitting aspectRatio, imageSize, and transparent background.
		imgCfg = &genai.ImageConfig{}
		if client.ClientConfig().Backend == genai.BackendVertexAI {
			imgCfg.ImageOutputOptions = &genai.ImageConfigImageOutputOptions{
				MIMEType: "image/png",
			}
		}
	} else {
		imgCfg = &genai.ImageConfig{
			AspectRatio: cfg.aspectRatio,
			ImageSize:   cfg.imageSize,
			Background:  mapGenAIBackground(cfg.background),
			Task:        mapGenAIImageTask(cfg.task),
		}
		if cfg.background == "transparent" && client.ClientConfig().Backend == genai.BackendVertexAI {
			imgCfg.ImageOutputOptions = &genai.ImageConfigImageOutputOptions{
				MIMEType: "image/png",
			}
		}
	}

	genCfg := &genai.GenerateContentConfig{
		ResponseModalities: []string{"TEXT", "IMAGE"},
		ImageConfig:        imgCfg,
	}
	if cfg.thinkingLevel != "" {
		genCfg.ThinkingConfig = &genai.ThinkingConfig{
			ThinkingLevel: mapGenAIThinkingLevel(cfg.thinkingLevel),
		}
	}
	if opts.ImageSearch {
		genCfg.Tools = []*genai.Tool{{
			GoogleSearch: &genai.GoogleSearch{
				SearchTypes: &genai.SearchTypes{
					WebSearch:   &genai.WebSearch{},
					ImageSearch: &genai.ImageSearch{},
				},
			},
		}}
	} else if opts.Search {
		genCfg.Tools = []*genai.Tool{{
			GoogleSearch: &genai.GoogleSearch{},
		}}
	}

	resp, err := client.Models.GenerateContent(ctx, cfg.modelID, contents, genCfg)
	if err != nil {
		return nil, "", nil, wrapAPIError("generating image", cfg.modelID, clientBackend(client), err)
	}

	var outputs []generatedImagePart
	var textParts []string
	sources := make([]string, 0)

	if resp != nil && len(resp.Candidates) > 0 && resp.Candidates[0] != nil {
		cand := resp.Candidates[0]
		if cand.Content != nil {
			for _, part := range cand.Content.Parts {
				if part == nil || part.Thought {
					continue
				}
				if part.InlineData != nil && len(part.InlineData.Data) > 0 {
					outputs = append(outputs, generatedImagePart{
						data:     part.InlineData.Data,
						mimeType: part.InlineData.MIMEType,
					})
				} else if part.Text != "" {
					textParts = append(textParts, part.Text)
				}
			}
		}
		sources = extractModelsGroundingSources(cand.GroundingMetadata)
	}

	if len(outputs) == 0 {
		return nil, "", nil, fmt.Errorf("no image data found in generate_content response candidates")
	}
	return outputs, strings.Join(textParts, "\n"), sources, nil
}

func extractModelsGroundingSources(gm *genai.GroundingMetadata) []string {
	sources := make([]string, 0)
	if gm == nil {
		return sources
	}
	seen := make(map[string]bool)
	addSource := func(src string) {
		trimmed := strings.TrimSpace(src)
		if trimmed != "" && !seen[trimmed] {
			seen[trimmed] = true
			sources = append(sources, trimmed)
		}
	}

	for _, chunk := range gm.GroundingChunks {
		if chunk == nil {
			continue
		}
		if chunk.Web != nil {
			addSource(chunk.Web.URI)
		}
		if chunk.Image != nil {
			if chunk.Image.SourceURI != "" {
				addSource(chunk.Image.SourceURI)
			} else {
				addSource(chunk.Image.ImageURI)
			}
		}
		if chunk.Maps != nil {
			addSource(chunk.Maps.URI)
		}
		if chunk.RetrievedContext != nil {
			addSource(chunk.RetrievedContext.URI)
		}
	}
	return sources
}
