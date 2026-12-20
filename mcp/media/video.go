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
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"google.golang.org/genai/interactions/models/interactions"
	"google.golang.org/genai/interactions/models/operations"
)

const (
	modelOmni12Flash   = "gemini-omni-1.2-flash"
	videoTimeout       = 300 * time.Second
	defaultVideoDurSec = 3
	minVideoDurSec     = 3
	maxVideoDurSec     = 10
)

var videoModelMap = map[string]string{
	"omni-1.2-flash":        modelOmni12Flash,
	"gemini-omni-1.2-flash": modelOmni12Flash,
	"omni":                  modelOmni12Flash,
}

// VideoOptions configures a Gemini Omni 1.2 Flash video generation request via the Interactions API.
type VideoOptions struct {
	Prompt      string
	Model       string
	FirstFrame  string   // Optional starting keyframe image path
	LastFrame   string   // Optional ending keyframe image path (requires FirstFrame; pass same path for seamless loops)
	InputImages []string // Optional additional reference image paths (up to 6 total)
	AspectRatio string   // "16:9" (default) or "9:16"
	Resolution  string   // "360p", "720p" (default), or "1080p"
	DurationSec int      // 3..10 seconds (default 3)
	Seed        *int
	OutPath     string
	BaseDir     string
	Auth        AuthOptions
}

// VideoGenerateReport summarizes a generated Gemini Omni 1.2 Flash MP4 clip.
type VideoGenerateReport struct {
	Model         string `json:"model"`
	InteractionID string `json:"interactionId,omitempty"`
	OutPath       string `json:"outPath"`
	MimeType      string `json:"mimeType"`
	BytesWritten  int    `json:"bytesWritten"`
	AspectRatio   string `json:"aspectRatio"`
	Resolution    string `json:"resolution"`
	DurationSec   int    `json:"durationSec"`
	TextResponse  string `json:"textResponse,omitempty"`
}

type validatedVideoConfig struct {
	prompt      string
	modelID     string
	aspectRatio string
	resolution  string
	durationSec int
	imagePaths  []string
	imageMIMEs  []string
	isI2V       bool
}

func resolveVideoModel(name string) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(name))
	if trimmed == "" {
		return modelOmni12Flash, nil
	}
	if id, ok := videoModelMap[trimmed]; ok {
		return id, nil
	}
	return "", fmt.Errorf("unsupported video model %q (supported: gemini-omni-1.2-flash)", name)
}

func validateVideoOptions(opts VideoOptions) (validatedVideoConfig, error) {
	prompt := strings.TrimSpace(opts.Prompt)
	if prompt == "" {
		return validatedVideoConfig{}, fmt.Errorf("prompt is required for video generation")
	}
	if strings.TrimSpace(opts.OutPath) == "" {
		return validatedVideoConfig{}, fmt.Errorf("outPath is required to save the generated MP4 video")
	}
	modelID, err := resolveVideoModel(opts.Model)
	if err != nil {
		return validatedVideoConfig{}, err
	}

	aspect := strings.TrimSpace(opts.AspectRatio)
	if aspect == "" {
		aspect = "16:9"
	}
	if aspect != "16:9" && aspect != "9:16" {
		return validatedVideoConfig{}, fmt.Errorf("unsupported video aspectRatio %q (valid choices: 16:9, 9:16)", aspect)
	}

	res := strings.ToLower(strings.TrimSpace(opts.Resolution))
	if res == "" {
		res = "720p"
	}
	switch res {
	case "360p", "720p", "1080p":
	default:
		return validatedVideoConfig{}, fmt.Errorf("unsupported video resolution %q (valid choices: 360p, 720p, 1080p)", opts.Resolution)
	}

	dur := opts.DurationSec
	if dur == 0 {
		dur = defaultVideoDurSec
	}
	if dur < minVideoDurSec || dur > maxVideoDurSec {
		return validatedVideoConfig{}, fmt.Errorf("video durationSec %d out of range (%d..%d seconds)", dur, minVideoDurSec, maxVideoDurSec)
	}

	firstFrame := strings.TrimSpace(opts.FirstFrame)
	lastFrame := strings.TrimSpace(opts.LastFrame)
	if lastFrame != "" && firstFrame == "" {
		return validatedVideoConfig{}, fmt.Errorf("lastFrame requires firstFrame to also be set")
	}

	var imagePaths []string
	if firstFrame != "" {
		imagePaths = append(imagePaths, firstFrame)
	}
	if lastFrame != "" {
		imagePaths = append(imagePaths, lastFrame)
	}
	for _, p := range opts.InputImages {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			imagePaths = append(imagePaths, trimmed)
		}
	}
	mimes, err := validateInputImagePaths(imagePaths, 6, "video input images")
	if err != nil {
		return validatedVideoConfig{}, err
	}

	return validatedVideoConfig{
		prompt:      prompt,
		modelID:     modelID,
		aspectRatio: aspect,
		resolution:  res,
		durationSec: dur,
		imagePaths:  imagePaths,
		imageMIMEs:  mimes,
		isI2V:       firstFrame != "",
	}, nil
}

// GenerateVideo generates a motion clip using Gemini Omni 1.2 Flash via the Interactions API
// with inline MP4 delivery and saves the resulting video file to opts.OutPath.
func GenerateVideo(ctx context.Context, opts VideoOptions) (VideoGenerateReport, error) {
	cfg, err := validateVideoOptions(opts)
	if err != nil {
		return VideoGenerateReport{}, err
	}

	images, err := loadInputImages(cfg.imagePaths, cfg.imageMIMEs, opts.BaseDir)
	if err != nil {
		return VideoGenerateReport{}, err
	}

	authOpts := opts.Auth
	authOpts.UseV1Beta = true
	authOpts.RequireGlobal = true
	if authOpts.Timeout <= 0 {
		authOpts.Timeout = videoTimeout
	}

	if authOpts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, authOpts.Timeout)
		defer cancel()
	}

	client, err := NewClient(ctx, authOpts)
	if err != nil {
		return VideoGenerateReport{}, err
	}

	input := buildInteractionsInput(cfg.prompt, images, true)

	delivery := interactions.VideoResponseFormatDeliveryInline
	ar := interactions.VideoResponseFormatAspectRatio(cfg.aspectRatio)
	resVal := interactions.Resolution(cfg.resolution)
	durStr := fmt.Sprintf("%ds", cfg.durationSec)

	vidRF := interactions.VideoResponseFormat{
		Delivery:    &delivery,
		AspectRatio: &ar,
		Resolution:  &resVal,
		Duration:    &durStr,
	}
	rf := interactions.NewCreateModelInteractionResponseFormat(
		interactions.NewResponseFormat(vidRF),
	)

	var genCfg *interactions.GenerationConfig
	if cfg.isI2V || opts.Seed != nil {
		genCfg = &interactions.GenerationConfig{}
		if opts.Seed != nil {
			genCfg.Seed = opts.Seed
		}
		if cfg.isI2V {
			taskVal := interactions.Task("image_to_video")
			genCfg.VideoConfig = &interactions.VideoConfig{
				Task: &taskVal,
			}
		}
	}

	storeFalse := false
	reqBody := interactions.CreateModelInteraction{
		Model:            interactions.Model(cfg.modelID),
		Store:            &storeFalse,
		Input:            &input,
		ResponseFormat:   &rf,
		GenerationConfig: genCfg,
	}

	res, err := client.Interactions.Create(ctx, operations.CreateInteractionRequest{
		Body: operations.NewCreateInteractionRequestBody(reqBody),
	})
	if err != nil {
		return VideoGenerateReport{}, wrapAPIError("generating video", cfg.modelID, clientBackend(client), err)
	}
	if err := checkInteractionResponse(res.Interaction); err != nil {
		return VideoGenerateReport{}, err
	}

	videoData, mimeType, err := extractInteractionVideo(res.Interaction)
	if err != nil {
		return VideoGenerateReport{}, err
	}
	if mimeType == "" {
		mimeType = "video/mp4"
	}

	writtenPath, err := writeOutputFile(opts.OutPath, videoData, opts.BaseDir)
	if err != nil {
		return VideoGenerateReport{}, err
	}

	interID := ""
	if res.Interaction != nil && res.Interaction.ID != nil {
		interID = strings.TrimSpace(*res.Interaction.ID)
	}

	return VideoGenerateReport{
		Model:         cfg.modelID,
		InteractionID: interID,
		OutPath:       writtenPath,
		MimeType:      mimeType,
		BytesWritten:  len(videoData),
		AspectRatio:   cfg.aspectRatio,
		Resolution:    cfg.resolution,
		DurationSec:   cfg.durationSec,
		TextResponse:  extractInteractionText(res.Interaction),
	}, nil
}

func extractInteractionVideo(inter *interactions.Interaction) ([]byte, string, error) {
	if inter == nil {
		return nil, "", fmt.Errorf("empty interaction response returned by Omni 1.2 Flash")
	}

	for _, step := range inter.Steps {
		if step.Type != interactions.StepTypeModelOutput || step.ModelOutputStep == nil {
			continue
		}
		for _, block := range step.ModelOutputStep.Content {
			if block.Type == interactions.ContentTypeVideo && block.VideoContent != nil && block.VideoContent.Data != nil && strings.TrimSpace(*block.VideoContent.Data) != "" {
				decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(*block.VideoContent.Data))
				if err != nil {
					return nil, "", fmt.Errorf("decode base64 video from Omni 1.2 Flash response: %w", err)
				}
				mimeType := ""
				if block.VideoContent.MimeType != nil {
					mimeType = string(*block.VideoContent.MimeType)
				}
				return decoded, mimeType, nil
			}
		}
	}

	if inter.OutputVideo != nil && inter.OutputVideo.Data != nil && strings.TrimSpace(*inter.OutputVideo.Data) != "" {
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(*inter.OutputVideo.Data))
		if err != nil {
			return nil, "", fmt.Errorf("decode base64 output_video from Omni 1.2 Flash response: %w", err)
		}
		mimeType := ""
		if inter.OutputVideo.MimeType != nil {
			mimeType = string(*inter.OutputVideo.MimeType)
		}
		return decoded, mimeType, nil
	}

	return nil, "", fmt.Errorf("no inline video payload returned by %s", modelOmni12Flash)
}
