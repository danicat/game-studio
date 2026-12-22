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

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/png"
	"os"
	"path/filepath"
	"strings"

	"github.com/danicat/game-studio/mcp/media"
	"github.com/danicat/game-studio/mcp/pathjail"
	"github.com/danicat/game-studio/mcp/playtest"
	"github.com/danicat/game-studio/mcp/sprite"
	"github.com/danicat/mcp-app-kit/mcpui"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// SpriteAnimateInput runs the recommended NB3 + Gemini Omni 1.2 Flash motion-first sprite pipeline:
// Reference -> 1280x720 Flat-Chroma Anchor Pose (NB3, cached per character) -> 3s 720p Motion Clip (Omni 1.2)
// -> Automatic Best-Stride Frame Extraction -> Layer 2 Editable Chroma Sheet -> Layer 3 Normalized Transparent Sprite.
type SpriteAnimateInput struct {
	RefPath          string `json:"refPath" jsonschema:"Absolute path to the Layer 1 character reference image or turnaround sheet"`
	AnchorPosePath   string `json:"anchorPosePath,omitempty" jsonschema:"Optional pre-existing 1280x720 flat-chroma single-pose anchor PNG (reused across actions for identical scale; generated and cached automatically when omitted)"`
	Action           string `json:"action" jsonschema:"Animation action name (e.g. run, idle, jump, attack, hit, death, or custom)"`
	Frames           int    `json:"frames,omitempty" jsonschema:"Number of extracted animation frames (3..12; defaults to 10 for run/walk, 6 for idle/jump/attack/death, 4 for hit)"`
	Style            string `json:"style,omitempty" jsonschema:"Art style preset: 2d-hd (default, 256px frames) or pixel-art (64px frames)"`
	ChromaKey        string `json:"chromaKey,omitempty" jsonschema:"Optional explicit chroma key hex (#00FF00 or #FF00FF); auto-selected from reference when omitted"`
	DurationMs       int    `json:"durationMs,omitempty" jsonschema:"Optional frame duration in ms for the Aseprite JSON manifest (auto-tuned per action when omitted)"`
	Note             string `json:"note,omitempty" jsonschema:"Optional motion direction note (e.g. heavy two-handed sword slash, cape whipping in wind)"`
	OutChromaPngPath string `json:"outChromaPngPath,omitempty" jsonschema:"Optional output path for the Layer 2 editable opaque chroma sheet PNG"`
	OutVideoPath     string `json:"outVideoPath,omitempty" jsonschema:"Optional output path to save the intermediate 3s Omni 1.2 MP4 clip"`
	OutPngPath       string `json:"outPngPath" jsonschema:"Output path for the normalized Layer 3 transparent sprite sheet PNG"`
	OutJsonPath      string `json:"outJsonPath,omitempty" jsonschema:"Optional output path for the standard Aseprite JSON manifest (defaults to outPngPath with .json extension)"`
	Model            string `json:"model,omitempty" jsonschema:"Optional image model ID for anchor pose generation (defaults to effective imageModel setting)"`
	Enterprise       bool   `json:"enterprise,omitempty" jsonschema:"Force Vertex AI / Gemini Enterprise ADC authentication"`
}

// SpriteAnimateOutput summarizes all generated layers from the NB3 + Omni 1.2 Flash sprite pipeline.
type SpriteAnimateOutput struct {
	Action         string `json:"action"`
	Model          string `json:"model"`
	AnchorPosePath string `json:"anchorPosePath"`
	VideoPath      string `json:"videoPath"`
	ChromaPngPath  string `json:"chromaPngPath"`
	ChromaKey      string `json:"chromaKey"`
	Cols           int    `json:"cols"`
	Rows           int    `json:"rows"`
	OutPngPath     string `json:"outPngPath"`
	OutJsonPath    string `json:"outJsonPath"`
	FrameCount     int    `json:"frameCount"`
	FrameWidth     int    `json:"frameWidth"`
	FrameHeight    int    `json:"frameHeight"`
	SampledIndices []int  `json:"sampledIndices"`
}

type omniSpriteRunParams struct {
	BaseDir          string
	CharacterSlug    string
	Action           string
	ActionSlug       string
	RefPath          string
	AnchorPosePath   string
	Frames           int
	Style            string
	ChromaKey        string
	DurationMs       int
	Note             string
	OutChromaPngPath string
	OutVideoPath     string
	OutPngPath       string
	OutJsonPath      string
	ImageModel       string
	Auth             media.AuthOptions
	OnProgress       func(step, total float64, msg string)
}

type omniSpriteRunResult struct {
	AnchorPosePath string
	VideoPath      string
	ChromaPngPath  string
	ChromaKey      string
	Cols           int
	Rows           int
	SampledIndices []int
	Sprite         playtest.SpriteSheetData
}

func defaultFramesForAction(actionSlug string) int {
	switch strings.ToLower(strings.TrimSpace(actionSlug)) {
	case "run", "walk":
		return 10
	case "hit", "hurt":
		return 4
	default:
		return 6
	}
}

func normalizeSpriteFrameCount(frames int, actionSlug string) int {
	if frames <= 0 {
		frames = defaultFramesForAction(actionSlug)
	}
	if frames < 3 {
		return 3
	}
	if frames > 12 {
		return 12
	}
	// Map 11 -> 12 so every supported frame count packs into an exact cols*rows == frames grid
	// with zero empty trailing cells and stays cleanly inside NB3 binary-mask bounds.
	if frames == 11 {
		return 12
	}
	return frames
}

// chromaGridSpecForFrames maps exact frame counts (3..10, 12) to a grid layout whose pixel dimensions
// satisfy Nano Banana 3's 250k..4.2M px area, <=2048px axis, and <=8:1 aspect ratio constraints
// so Layer 2 binary-mask cell edits always run at native 1:1 resolution.
func chromaGridSpecForFrames(frames int) (cols, rows, cellSize int, resolution string) {
	switch frames {
	case 3:
		return 3, 1, 512, "1536x512"
	case 4:
		return 4, 1, 512, "2048x512"
	case 5:
		return 5, 1, 384, "1920x384"
	case 6:
		return 3, 2, 512, "1536x1024"
	case 7:
		return 7, 1, 288, "2016x288"
	case 8:
		return 4, 2, 512, "2048x1024"
	case 9:
		return 3, 3, 512, "1536x1536"
	case 10:
		return 5, 2, 384, "1920x768"
	case 12:
		return 6, 2, 320, "1920x640"
	default:
		c := max(3, min(6, (frames+1)/2))
		r := max(1, (frames+c-1)/c)
		cs := 384
		if c*cs > 2048 {
			cs = 320
		}
		return c, r, cs, fmt.Sprintf("%dx%d", c*cs, r*cs)
	}
}

func isLoopingSpriteAction(actionSlug string) bool {
	switch strings.ToLower(strings.TrimSpace(actionSlug)) {
	case "idle", "run", "walk", "fly", "swim", "climb", "hover", "march", "patrol":
		return true
	default:
		return false
	}
}

func isReturningOneShotAction(actionSlug string) bool {
	switch strings.ToLower(strings.TrimSpace(actionSlug)) {
	case "jump", "attack", "hit", "hurt", "cast", "dash", "block", "parry", "roll", "dodge":
		return true
	default:
		return false
	}
}

func defaultDurationMsForAction(actionSlug string, isOmni bool) int {
	switch strings.ToLower(strings.TrimSpace(actionSlug)) {
	case "run", "walk":
		if isOmni {
			return 83 // 12 fps native Omni stride cadence
		}
		return 90
	case "idle":
		return 120
	case "jump":
		return 95
	case "attack":
		return 80
	case "hit", "hurt":
		return 90
	case "death":
		return 110
	default:
		return 95
	}
}

func omniMotionPrompt(action, actionSlug, styleCue, chromaKey, note string, looping, returning bool) string {
	var actionDetail string
	if trimmedNote := strings.TrimSpace(note); trimmedNote != "" {
		actionDetail = fmt.Sprintf("performing the %q action: %s", strings.TrimSpace(action), trimmedNote)
	} else {
		switch actionSlug {
		case "run", "walk":
			actionDetail = "running briskly in place on a treadmill facing right in strict side profile, with clear alternating left-and-right leg strides, counter-swinging arms, natural torso lean, and secondary motion on clothing, hair, wings, or tail"
		case "idle":
			actionDetail = "standing in a relaxed combat-ready idle stance facing right in strict side profile, with gentle rhythmic breathing, subtle chest rise and fall, relaxed weapon sway, and soft breeze rippling clothing or accessories"
		case "jump":
			actionDetail = "performing a crisp side-view arcade jump in place facing right: anticipation crouch, upward spring launch, mid-air tuck at apex, and braced landing returning cleanly to neutral stance"
		case "attack":
			actionDetail = "executing a snappy, dynamic side-view combat attack facing right: clear anticipation windup, decisive forward strike with full follow-through arc, and crisp recovery back to guard stance"
		case "hit", "hurt":
			actionDetail = "reacting to an impact hit in side profile facing right: sharp backward flinch recoil, brief stagger, and quick recovery back to balanced guard stance"
		case "death":
			actionDetail = "staggering backward from a decisive blow, knees buckling, and collapsing cleanly down onto the ground plane in side profile facing right, remaining still on the ground at the end"
		default:
			actionDetail = fmt.Sprintf("performing a crisp, readable side-view %s game animation facing right in place with clear silhouettes and smooth follow-through", strings.TrimSpace(action))
		}
	}

	binding := "Use the input image as the exact starting frame."
	if looping {
		binding = "Use the first image as the starting frame and the second image as the final frame, looping seamlessly in place."
	} else if returning {
		binding = "Use the first image as the starting frame and the second image as the final frame, performing one complete action arc that returns cleanly to the starting guard pose."
	}

	parts := []string{
		binding,
		fmt.Sprintf("Smooth 2D game animation (%s) of the exact character %s.", styleCue, actionDetail),
		"CRITICAL: Single continuous unbroken shot on a locked static orthographic 2D side-view camera with ZERO camera pan, ZERO zoom, ZERO camera shake, and ZERO scene cuts.",
		fmt.Sprintf("Keep the ENTIRE background uniformly %s with ZERO cast shadows, ZERO floor line, ZERO gradients, and ZERO background lighting changes.", chromaKeyLabel(chromaKey)),
		"Strictly preserve the exact character design, proportions, weapons, hand placement, ink outlines, and cel shading from the reference frame. Silent video with no dialogue or sound effects.",
	}
	return strings.Join(parts, " ")
}

func hashedAnchorPosePath(dir, refPath, styleCue, chromaKey string) string {
	h := sha256.New()
	_, _ = h.Write([]byte(strings.TrimSpace(styleCue)))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(strings.ToUpper(strings.TrimSpace(chromaKey))))
	_, _ = h.Write([]byte{0})
	if raw, err := os.ReadFile(refPath); err == nil {
		_, _ = h.Write(raw)
	} else {
		_, _ = h.Write([]byte(filepath.Clean(refPath)))
	}
	sum := hex.EncodeToString(h.Sum(nil))[:12]
	return filepath.Join(dir, fmt.Sprintf("anchor_pose_%s.png", sum))
}

func ensureCharacterAnchorPose(ctx context.Context, baseDir, refPath, anchorTargetPath, styleCue, chromaKey, imageModel string, authOpts media.AuthOptions) (string, error) {
	if safeExisting, err := pathjail.ValidatePath(anchorTargetPath, baseDir); err == nil {
		if info, statErr := os.Stat(safeExisting); statErr == nil && !info.IsDir() && info.Size() > 0 {
			refInfo, refErr := os.Stat(refPath)
			staleRef := refErr == nil && refInfo.ModTime().After(info.ModTime())
			// Reuse cached anchor only when it is newer than refPath and its corner chroma key matches.
			detected := strings.ToUpper(strings.TrimSpace(playtest.DetectChromaKeyForFile(safeExisting)))
			if !staleRef && detected != "" && detected == strings.ToUpper(strings.TrimSpace(chromaKey)) {
				return safeExisting, nil
			}
		}
	}

	modelID := strings.TrimSpace(imageModel)
	if modelID == "" {
		modelID = playtest.DefaultImageModel
	}

	anchorPrompt := fmt.Sprintf(
		"Using the character from Image 1, render a SINGLE full-body neutral combat-ready side-profile pose facing RIGHT, centered horizontally and vertically inside a 16:9 1280x720 frame (character height roughly 65%% of frame height with generous margin on all sides for limbs, weapons, wings, capes, and jumping headroom). %s. Strictly match the exact character design, proportions, face, outfit, colors, weapons, and line weight from Image 1. Fill the ENTIRE background uniformly with %s. Render crisp unaliased edges with ZERO cast shadows, ZERO floor line, ZERO gradients, ZERO text, and ZERO turnaround layout.",
		styleCue,
		chromaKeyLabel(chromaKey),
	)

	rep, err := media.GenerateImage(ctx, media.ImageOptions{
		Prompt:        anchorPrompt,
		Model:         modelID,
		Resolution:    "1280x720",
		Background:    "opaque",
		ThinkingLevel: "high",
		InputImages:   []string{refPath},
		OutPath:       anchorTargetPath,
		BaseDir:       baseDir,
		Auth:          authOpts,
	})
	if err != nil {
		return "", fmt.Errorf("generate 1280x720 chroma anchor pose (%s): %w", modelID, err)
	}
	return rep.OutPath, nil
}

func runOmniMotionPipeline(ctx context.Context, svc *playtest.Service, p omniSpriteRunParams) (omniSpriteRunResult, error) {
	notify := func(step, total float64, msg string) {
		if p.OnProgress != nil {
			p.OnProgress(step, total, msg)
		}
	}

	frames := normalizeSpriteFrameCount(p.Frames, p.ActionSlug)
	cols, rows, cellSize, _ := chromaGridSpecForFrames(frames)
	styleCue, frameSize, isPixel := stylePromptCue(p.Style)

	chromaKey := strings.ToUpper(strings.TrimSpace(p.ChromaKey))
	if chromaKey == "" {
		chromaKey = playtest.PickSafeChromaKeyForFile(p.RefPath)
	}

	imgModel := strings.TrimSpace(p.ImageModel)
	if imgModel == "" {
		imgModel = svc.EffectiveImageModel(p.BaseDir)
	}

	// Step 1: Ensure 1280x720 flat-chroma single-pose anchor (generated once per character, then cached).
	notify(1, 5, fmt.Sprintf("Preparing 1280x720 chroma anchor pose (%s)...", imgModel))
	anchorPath, err := ensureCharacterAnchorPose(ctx, p.BaseDir, p.RefPath, p.AnchorPosePath, styleCue, chromaKey, imgModel, p.Auth)
	if err != nil {
		return omniSpriteRunResult{}, err
	}

	// Step 2: Generate 3s 720p motion clip via Gemini Omni 1.2 Flash.
	looping := isLoopingSpriteAction(p.ActionSlug)
	returning := isReturningOneShotAction(p.ActionSlug)
	lastFrame := ""
	if looping || returning {
		lastFrame = anchorPath
	}
	vidPrompt := omniMotionPrompt(p.Action, p.ActionSlug, styleCue, chromaKey, p.Note, looping, returning)

	notify(2, 5, fmt.Sprintf("Animating %s with Gemini Omni 1.2 Flash (3s 720p)...", p.ActionSlug))
	vidRep, err := media.GenerateVideo(ctx, media.VideoOptions{
		Prompt:      vidPrompt,
		Model:       "gemini-omni-1.2-flash",
		FirstFrame:  anchorPath,
		LastFrame:   lastFrame,
		AspectRatio: "16:9",
		Resolution:  "720p",
		DurationSec: 3,
		OutPath:     p.OutVideoPath,
		BaseDir:     p.BaseDir,
		Auth:        p.Auth,
	})
	if err != nil {
		return omniSpriteRunResult{}, err
	}

	// Step 3: Extract 12 fps frames from MP4 and automatically select the cleanest full stride / action arc.
	notify(3, 5, "Extracting video frames and finding cleanest motion cycle...")
	decodedFrames, err := media.ExtractVideoFrames(ctx, vidRep.OutPath, 12)
	if err != nil {
		return omniSpriteRunResult{}, err
	}
	selected, indices, err := media.SelectBestSpriteFrames(decodedFrames, frames, chromaKey, looping)
	if err != nil {
		return omniSpriteRunResult{}, err
	}

	// Step 4: Pack selected frames into Layer 2 editable opaque chroma-key grid PNG.
	notify(4, 5, fmt.Sprintf("Packing %dx%d Layer 2 chroma sheet...", cols, rows))
	chromaGrid, err := media.PackFramesToChromaGrid(selected, cols, rows, cellSize, cellSize, chromaKey)
	if err != nil {
		return omniSpriteRunResult{}, err
	}
	safeChromaOut, err := pathjail.ValidatePath(p.OutChromaPngPath, p.BaseDir)
	if err != nil {
		return omniSpriteRunResult{}, err
	}
	if err := os.MkdirAll(filepath.Dir(safeChromaOut), 0o755); err != nil {
		return omniSpriteRunResult{}, fmt.Errorf("create chroma output directory: %w", err)
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, chromaGrid); err != nil {
		return omniSpriteRunResult{}, fmt.Errorf("encode Layer 2 chroma sheet PNG: %w", err)
	}
	if err := os.WriteFile(safeChromaOut, pngBuf.Bytes(), 0o644); err != nil {
		return omniSpriteRunResult{}, fmt.Errorf("write Layer 2 chroma sheet PNG: %w", err)
	}

	// Step 5: Cascade Layer 2 chroma sheet -> Layer 3 normalized transparent animated sprite.
	notify(5, 5, "Cascading to Layer 3 transparent animated sprite...")
	durMs := p.DurationMs
	if durMs <= 0 {
		durMs = defaultDurationMsForAction(p.ActionSlug, true)
	}
	loadWS := strings.TrimSpace(p.BaseDir)
	if loadWS == "" {
		loadWS = filepath.Dir(p.OutPngPath)
	}
	loaded, err := cascadeChromaToTransparent(svc, loadWS, safeChromaOut, p.OutPngPath, p.OutJsonPath, p.ActionSlug, chromaKey, cols, rows, frameSize, durMs, isPixel)
	if err != nil {
		return omniSpriteRunResult{}, err
	}

	return omniSpriteRunResult{
		AnchorPosePath: anchorPath,
		VideoPath:      vidRep.OutPath,
		ChromaPngPath:  safeChromaOut,
		ChromaKey:      chromaKey,
		Cols:           cols,
		Rows:           rows,
		SampledIndices: indices,
		Sprite:         loaded,
	}, nil
}

func makeSpriteAnimateHandler(svc *playtest.Service) mcp.ToolHandlerFor[SpriteAnimateInput, SpriteAnimateOutput] {
	return func(ctx context.Context, req *mcp.CallToolRequest, in SpriteAnimateInput) (*mcp.CallToolResult, SpriteAnimateOutput, error) {
		refPath := strings.TrimSpace(in.RefPath)
		if refPath == "" {
			return nil, SpriteAnimateOutput{}, fmt.Errorf("refPath is required for sprite_animate")
		}
		outPng := strings.TrimSpace(in.OutPngPath)
		if outPng == "" {
			return nil, SpriteAnimateOutput{}, fmt.Errorf("outPngPath is required for sprite_animate")
		}
		action := strings.TrimSpace(in.Action)
		if action == "" {
			action = "run"
		}
		actionSlug := playtest.SanitizeCharacterSlug(action, "run")

		outJson := strings.TrimSpace(in.OutJsonPath)
		if outJson == "" {
			outJson = strings.TrimSuffix(outPng, filepath.Ext(outPng)) + ".json"
		}
		outDir := filepath.Dir(outPng)
		stem := strings.TrimSuffix(filepath.Base(outPng), filepath.Ext(outPng))

		outChroma := strings.TrimSpace(in.OutChromaPngPath)
		if outChroma == "" {
			outChroma = filepath.Join(outDir, stem+"_chroma.png")
		}
		outVideo := strings.TrimSpace(in.OutVideoPath)
		if outVideo == "" {
			outVideo = filepath.Join(outDir, stem+"_omni.mp4")
		}
		anchorPath := strings.TrimSpace(in.AnchorPosePath)
		if anchorPath == "" {
			styleCue, _, _ := stylePromptCue(in.Style)
			ck := strings.ToUpper(strings.TrimSpace(in.ChromaKey))
			if ck == "" {
				ck = playtest.PickSafeChromaKeyForFile(refPath)
			}
			anchorPath = hashedAnchorPosePath(outDir, refPath, styleCue, ck)
		}

		res, err := runOmniMotionPipeline(ctx, svc, omniSpriteRunParams{
			BaseDir:          "",
			CharacterSlug:    stem,
			Action:           action,
			ActionSlug:       actionSlug,
			RefPath:          refPath,
			AnchorPosePath:   anchorPath,
			Frames:           in.Frames,
			Style:            in.Style,
			ChromaKey:        in.ChromaKey,
			DurationMs:       in.DurationMs,
			Note:             in.Note,
			OutChromaPngPath: outChroma,
			OutVideoPath:     outVideo,
			OutPngPath:       outPng,
			OutJsonPath:      outJson,
			ImageModel:       strings.TrimSpace(in.Model),
			Auth:             mcpAuthOptions(svc, in.Enterprise),
			OnProgress: func(step, total float64, msg string) {
				reportToolProgress(ctx, req, step, total, msg)
			},
		})
		if err != nil {
			return nil, SpriteAnimateOutput{}, err
		}

		out := SpriteAnimateOutput{
			Action:         actionSlug,
			Model:          "gemini-omni-1.2-flash",
			AnchorPosePath: res.AnchorPosePath,
			VideoPath:      res.VideoPath,
			ChromaPngPath:  res.ChromaPngPath,
			ChromaKey:      res.ChromaKey,
			Cols:           res.Cols,
			Rows:           res.Rows,
			OutPngPath:     res.Sprite.PngPath,
			OutJsonPath:    res.Sprite.JsonPath,
			FrameCount:     len(res.Sprite.Frames),
			FrameWidth:     res.Sprite.FrameWidth,
			FrameHeight:    res.Sprite.FrameHeight,
			SampledIndices: res.SampledIndices,
		}
		summary := fmt.Sprintf("Animated %q (%d frames, %dx%d, chroma %s) -> %s", out.Action, out.FrameCount, out.FrameWidth, out.FrameHeight, out.ChromaKey, out.OutPngPath)
		return mcpui.StructuredResult(summary, out)
	}
}

// PlaytestSpriteGenerateVideoInput runs Step 2a: generates a 3s 720p Omni 1.2 motion reference clip
// anchored to the character's cached 1280x720 flat-chroma pose (generated once per character via NB3).
type PlaytestSpriteGenerateVideoInput struct {
	Workspace        string `json:"workspace,omitempty" jsonschema:"Active Go workspace directory"`
	ScratchSessionID string `json:"scratchSessionId,omitempty" jsonschema:"Optional isolated scratch session ID when running App AI in unbound mode"`
	CharacterName    string `json:"characterName" jsonschema:"Character slug (e.g. hero)"`
	RefPath          string `json:"refPath" jsonschema:"Absolute path to the Layer 1 character reference image"`
	AnchorPosePath   string `json:"anchorPosePath,omitempty" jsonschema:"Optional cached 1280x720 flat-chroma single-pose anchor PNG"`
	Action           string `json:"action" jsonschema:"Action name (e.g. idle, run, jump, attack)"`
	Prompt           string `json:"prompt,omitempty" jsonschema:"Motion description for the Omni 1.2 video reference"`
	Style            string `json:"style,omitempty" jsonschema:"Art style preset: 2d-hd or pixel-art"`
	ChromaKey        string `json:"chromaKey,omitempty" jsonschema:"Optional explicit chroma key hex (#00FF00 or #FF00FF)"`
	Model            string `json:"model,omitempty" jsonschema:"Optional image model ID for anchor pose generation (defaults to effective imageModel setting)"`
}

// PlaytestSpriteGenerateVideoOutput returns the generated Omni 1.2 MP4 reference video metadata and loopback URL.
type PlaytestSpriteGenerateVideoOutput struct {
	Action           string `json:"action"`
	AnchorPosePath   string `json:"anchorPosePath"`
	VideoPath        string `json:"videoPath"`
	VideoURL         string `json:"videoUrl"`
	ChromaKey        string `json:"chromaKey"`
	BytesWritten     int    `json:"bytesWritten"`
	DurationSec      int    `json:"durationSec"`
	ScratchSessionID string `json:"scratchSessionId,omitempty"`
}

// PlaytestSpriteExtractActionInput runs Step 2b: extracts target frames from an Omni or imported video,
// packs Layer 2 editable chroma sheet, and cascades to Layer 3 transparent animated sprite.
type PlaytestSpriteExtractActionInput struct {
	Workspace        string `json:"workspace,omitempty" jsonschema:"Active Go workspace directory"`
	ScratchSessionID string `json:"scratchSessionId,omitempty" jsonschema:"Optional isolated scratch session ID when running App AI in unbound mode"`
	CharacterName    string `json:"characterName" jsonschema:"Character slug (e.g. hero)"`
	Action           string `json:"action" jsonschema:"Action name (e.g. idle, run, jump, attack)"`
	VideoPath        string `json:"videoPath" jsonschema:"Absolute path to the source MP4/MOV/WebM motion reference video"`
	Frames           int    `json:"frames,omitempty" jsonschema:"Number of frames to extract (3..12)"`
	Style            string `json:"style,omitempty" jsonschema:"Art style preset: 2d-hd (256px) or pixel-art (64px)"`
	ChromaKey        string `json:"chromaKey,omitempty" jsonschema:"Optional explicit chroma key hex; auto-detected from video corners when omitted"`
	DurationMs       int    `json:"durationMs,omitempty" jsonschema:"Optional frame duration in ms"`
	Looping          *bool  `json:"looping,omitempty" jsonschema:"Optional override for loop-closure cycle selection"`
}

// PlaytestSpriteExportInput runs Step 4: exports the packed Master Sheet (or active sprite) to .aseprite, .gif, or png+json.
type PlaytestSpriteExportInput struct {
	Workspace        string `json:"workspace,omitempty" jsonschema:"Active Go workspace directory"`
	ScratchSessionID string `json:"scratchSessionId,omitempty" jsonschema:"Optional isolated scratch session ID when running App AI in unbound mode"`
	CharacterName    string `json:"characterName" jsonschema:"Character slug (e.g. hero)"`
	SpritePngPath    string `json:"spritePngPath" jsonschema:"Absolute path to the Master Sprite Sheet or action PNG to export"`
	Format           string `json:"format" jsonschema:"Export format: aseprite, gif, or png-json"`
	OutPath          string `json:"outPath,omitempty" jsonschema:"Optional explicit output file path chosen from a native Save File dialog"`
}

// PlaytestSpriteExportOutput returns the saved workspace export file path and loopback download URL.
type PlaytestSpriteExportOutput struct {
	Format           string `json:"format"`
	FilePath         string `json:"filePath"`
	JsonPath         string `json:"jsonPath,omitempty"`
	Filename         string `json:"filename"`
	MimeType         string `json:"mimeType"`
	DownloadURL      string `json:"downloadUrl"`
	BytesWritten     int    `json:"bytesWritten"`
	ScratchSessionID string `json:"scratchSessionId,omitempty"`
}

func makePlaytestSpriteGenerateVideoHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestSpriteGenerateVideoInput, PlaytestSpriteGenerateVideoOutput] {
	return func(ctx context.Context, req *mcp.CallToolRequest, in PlaytestSpriteGenerateVideoInput) (*mcp.CallToolResult, PlaytestSpriteGenerateVideoOutput, error) {
		ws, scratchID, isScratch, err := resolveSpriteWorkRoot(svc, in.Workspace, in.ScratchSessionID)
		if err != nil {
			return nil, PlaytestSpriteGenerateVideoOutput{}, err
		}
		refPath := strings.TrimSpace(in.RefPath)
		if refPath == "" {
			return nil, PlaytestSpriteGenerateVideoOutput{}, fmt.Errorf("import or generate a Character Reference in Step 1 first")
		}
		safeRef, err := confineWorkRootPath(svc, ws, isScratch, refPath)
		if err != nil {
			return nil, PlaytestSpriteGenerateVideoOutput{}, fmt.Errorf("refPath %q: %w", refPath, err)
		}
		charSlug := playtest.SanitizeCharacterSlug(in.CharacterName, "hero")
		actionSlug := playtest.SanitizeCharacterSlug(in.Action, "idle")
		styleCue, _, _ := stylePromptCue(in.Style)

		chromaKey := strings.ToUpper(strings.TrimSpace(in.ChromaKey))
		if chromaKey == "" {
			chromaKey = playtest.PickSafeChromaKeyForFile(safeRef)
		}

		rawDir := filepath.Join(ws, "assets", "raw", charSlug)
		anchorTarget := strings.TrimSpace(in.AnchorPosePath)
		if anchorTarget == "" {
			anchorTarget = hashedAnchorPosePath(rawDir, safeRef, styleCue, chromaKey)
		} else {
			safeAnchor, anchorErr := confineWorkRootPath(svc, ws, isScratch, anchorTarget)
			if anchorErr != nil {
				return nil, PlaytestSpriteGenerateVideoOutput{}, fmt.Errorf("anchorPosePath %q: %w", anchorTarget, anchorErr)
			}
			anchorTarget = safeAnchor
		}
		videoOut := filepath.Join(rawDir, fmt.Sprintf("%s_omni.mp4", actionSlug))
		authOpts := mcpAuthOptions(svc, false)
		imgModel := strings.TrimSpace(in.Model)
		if imgModel == "" {
			modelWS := ""
			if !isScratch {
				modelWS = ws
			}
			imgModel = svc.EffectiveImageModel(modelWS)
		}

		reportToolProgress(ctx, req, 1, 3, fmt.Sprintf("Preparing 1280x720 chroma anchor pose (%s)...", imgModel))
		anchorPath, err := ensureCharacterAnchorPose(ctx, ws, safeRef, anchorTarget, styleCue, chromaKey, imgModel, authOpts)
		if err != nil {
			return nil, PlaytestSpriteGenerateVideoOutput{}, err
		}

		looping := isLoopingSpriteAction(actionSlug)
		returning := isReturningOneShotAction(actionSlug)
		lastFrame := ""
		if looping || returning {
			lastFrame = anchorPath
		}
		vidPrompt := omniMotionPrompt(in.Action, actionSlug, styleCue, chromaKey, in.Prompt, looping, returning)

		reportToolProgress(ctx, req, 2, 3, fmt.Sprintf("Generating %s motion video with Gemini Omni 1.2 Flash...", actionSlug))
		vidRep, err := media.GenerateVideo(ctx, media.VideoOptions{
			Prompt:      vidPrompt,
			Model:       "gemini-omni-1.2-flash",
			FirstFrame:  anchorPath,
			LastFrame:   lastFrame,
			AspectRatio: "16:9",
			Resolution:  "720p",
			DurationSec: 3,
			OutPath:     videoOut,
			BaseDir:     ws,
			Auth:        authOpts,
		})
		if err != nil {
			return nil, PlaytestSpriteGenerateVideoOutput{}, err
		}

		reportToolProgress(ctx, req, 3, 3, "Video reference ready")
		return nil, PlaytestSpriteGenerateVideoOutput{
			Action:           actionSlug,
			AnchorPosePath:   anchorPath,
			VideoPath:        vidRep.OutPath,
			VideoURL:         spriteAssetURL(svc, ws, scratchID, isScratch, vidRep.OutPath),
			ChromaKey:        chromaKey,
			BytesWritten:     vidRep.BytesWritten,
			DurationSec:      vidRep.DurationSec,
			ScratchSessionID: scratchID,
		}, nil
	}
}

func makePlaytestSpriteExtractActionHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestSpriteExtractActionInput, PlaytestSpriteGenerateActionOutput] {
	return func(ctx context.Context, req *mcp.CallToolRequest, in PlaytestSpriteExtractActionInput) (*mcp.CallToolResult, PlaytestSpriteGenerateActionOutput, error) {
		ws, scratchID, isScratch, err := resolveSpriteWorkRoot(svc, in.Workspace, in.ScratchSessionID)
		if err != nil {
			return nil, PlaytestSpriteGenerateActionOutput{}, err
		}
		safeVideo, err := confineWorkRootPath(svc, ws, isScratch, in.VideoPath)
		if err != nil {
			return nil, PlaytestSpriteGenerateActionOutput{}, fmt.Errorf("videoPath %q: %w", in.VideoPath, err)
		}
		charSlug := playtest.SanitizeCharacterSlug(in.CharacterName, "hero")
		actionSlug := playtest.SanitizeCharacterSlug(in.Action, "idle")
		frames := normalizeSpriteFrameCount(in.Frames, actionSlug)
		cols, rows, cellSize, _ := chromaGridSpecForFrames(frames)
		_, frameSize, isPixel := stylePromptCue(in.Style)

		reportToolProgress(ctx, req, 1, 3, "Decoding frames from motion video...")
		decodedFrames, err := media.ExtractVideoFrames(ctx, safeVideo, 12)
		if err != nil {
			return nil, PlaytestSpriteGenerateActionOutput{}, err
		}

		chromaKey := strings.ToUpper(strings.TrimSpace(in.ChromaKey))
		if chromaKey == "" && len(decodedFrames) > 0 {
			chromaKey = playtest.DetectChromaKeyFromImage(decodedFrames[0])
		}
		if chromaKey == "" {
			chromaKey = "#00FF00"
		}

		looping := isLoopingSpriteAction(actionSlug)
		if in.Looping != nil {
			looping = *in.Looping
		}

		reportToolProgress(ctx, req, 2, 3, fmt.Sprintf("Selecting best %d-frame motion cycle and packing chroma sheet...", frames))
		selected, indices, err := media.SelectBestSpriteFrames(decodedFrames, frames, chromaKey, looping)
		if err != nil {
			return nil, PlaytestSpriteGenerateActionOutput{}, err
		}
		chromaGrid, err := media.PackFramesToChromaGrid(selected, cols, rows, cellSize, cellSize, chromaKey)
		if err != nil {
			return nil, PlaytestSpriteGenerateActionOutput{}, err
		}

		rawDir := filepath.Join(ws, "assets", "raw", charSlug)
		chromaPath := filepath.Join(rawDir, fmt.Sprintf("%s_chroma.png", actionSlug))
		normPng := filepath.Join(rawDir, fmt.Sprintf("%s.png", actionSlug))
		normJson := filepath.Join(rawDir, fmt.Sprintf("%s.json", actionSlug))
		if err := os.MkdirAll(rawDir, 0o755); err != nil {
			return nil, PlaytestSpriteGenerateActionOutput{}, err
		}
		var pngBuf bytes.Buffer
		if err := png.Encode(&pngBuf, chromaGrid); err != nil {
			return nil, PlaytestSpriteGenerateActionOutput{}, fmt.Errorf("encode Layer 2 chroma sheet: %w", err)
		}
		if err := os.WriteFile(chromaPath, pngBuf.Bytes(), 0o644); err != nil {
			return nil, PlaytestSpriteGenerateActionOutput{}, fmt.Errorf("write Layer 2 chroma sheet: %w", err)
		}

		reportToolProgress(ctx, req, 3, 3, "Cascading to Layer 3 transparent animated sprite...")
		durMs := in.DurationMs
		if durMs <= 0 {
			durMs = defaultDurationMsForAction(actionSlug, true)
		}
		loaded, err := cascadeChromaToTransparent(svc, ws, chromaPath, normPng, normJson, actionSlug, chromaKey, cols, rows, frameSize, durMs, isPixel)
		if err != nil {
			return nil, PlaytestSpriteGenerateActionOutput{}, err
		}
		if isScratch {
			loaded.ImageURL = svc.SpriteScratchImageURL(scratchID, loaded.PngPath)
		}

		return nil, PlaytestSpriteGenerateActionOutput{
			Action:           actionSlug,
			Pipeline:         "omni",
			VideoPath:        safeVideo,
			SampledIndices:   indices,
			ChromaPngPath:    chromaPath,
			ChromaImageURL:   spriteAssetURL(svc, ws, scratchID, isScratch, chromaPath),
			ChromaKey:        chromaKey,
			Cols:             cols,
			Rows:             rows,
			Sprite:           loaded,
			ScratchSessionID: scratchID,
		}, nil
	}
}

func makePlaytestSpriteExportHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestSpriteExportInput, PlaytestSpriteExportOutput] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in PlaytestSpriteExportInput) (*mcp.CallToolResult, PlaytestSpriteExportOutput, error) {
		ws, scratchID, isScratch, err := resolveSpriteWorkRoot(svc, in.Workspace, in.ScratchSessionID)
		if err != nil {
			return nil, PlaytestSpriteExportOutput{}, err
		}
		pngPath := strings.TrimSpace(in.SpritePngPath)
		if pngPath == "" {
			return nil, PlaytestSpriteExportOutput{}, fmt.Errorf("generate a Master Sprite Sheet (Step 3) before exporting")
		}
		safePngPath, err := confineWorkRootPath(svc, ws, isScratch, pngPath)
		if err != nil {
			return nil, PlaytestSpriteExportOutput{}, fmt.Errorf("spritePngPath %q: %w", pngPath, err)
		}
		sheet, err := loadSpriteSheetForWorkRoot(svc, ws, scratchID, isScratch, safePngPath)
		if err != nil {
			return nil, PlaytestSpriteExportOutput{}, err
		}
		charSlug := playtest.SanitizeCharacterSlug(in.CharacterName, sheet.Name)
		format := strings.ToLower(strings.TrimSpace(in.Format))
		if format == "" {
			format = "aseprite"
		}

		switch format {
		case "png-json":
			destPng := sheet.PngPath
			destJson := sheet.JsonPath
			if customOut := strings.TrimSpace(in.OutPath); customOut != "" {
				if !strings.HasSuffix(strings.ToLower(customOut), ".png") {
					customOut += ".png"
				}
				safeOut, err := pathjail.ValidateSubpath(ws, customOut, svc.DataDir())
				if err != nil {
					return nil, PlaytestSpriteExportOutput{}, fmt.Errorf("outPath %q: %w", in.OutPath, err)
				}
				if err := copyFileAtomic(sheet.PngPath, safeOut); err != nil {
					return nil, PlaytestSpriteExportOutput{}, err
				}
				destPng = safeOut
				if sheet.HasJson && sheet.JsonPath != "" {
					safeJson := strings.TrimSuffix(safeOut, filepath.Ext(safeOut)) + ".json"
					if err := copyFileAtomic(sheet.JsonPath, safeJson); err != nil {
						return nil, PlaytestSpriteExportOutput{}, err
					}
					destJson = safeJson
				}
			}
			info, statErr := os.Stat(destPng)
			if statErr != nil {
				return nil, PlaytestSpriteExportOutput{}, statErr
			}
			out := PlaytestSpriteExportOutput{
				Format:           "png-json",
				FilePath:         destPng,
				Filename:         filepath.Base(destPng),
				MimeType:         "image/png",
				DownloadURL:      spriteAssetURL(svc, ws, scratchID, isScratch, destPng),
				BytesWritten:     int(info.Size()),
				ScratchSessionID: scratchID,
			}
			if sheet.HasJson && destJson != "" {
				out.JsonPath = destJson
			}
			return nil, out, nil

		case "aseprite", "gif":
			cs, err := compiledSpriteFromSheet(sheet)
			if err != nil {
				return nil, PlaytestSpriteExportOutput{}, err
			}
			outDir := filepath.Join(ws, "internal", "assets")
			if format == "aseprite" {
				outPath := filepath.Join(outDir, charSlug+".aseprite")
				if customOut := strings.TrimSpace(in.OutPath); customOut != "" {
					if !strings.HasSuffix(strings.ToLower(customOut), ".aseprite") {
						customOut += ".aseprite"
					}
					safeOut, err := pathjail.ValidateSubpath(ws, customOut, svc.DataDir())
					if err != nil {
						return nil, PlaytestSpriteExportOutput{}, fmt.Errorf("outPath %q: %w", in.OutPath, err)
					}
					outPath = safeOut
				}
				if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
					return nil, PlaytestSpriteExportOutput{}, err
				}
				if err := sprite.ExportAseprite(outPath, cs); err != nil {
					return nil, PlaytestSpriteExportOutput{}, err
				}
				info, err := os.Stat(outPath)
				if err != nil {
					return nil, PlaytestSpriteExportOutput{}, err
				}
				return nil, PlaytestSpriteExportOutput{
					Format:           "aseprite",
					FilePath:         outPath,
					Filename:         filepath.Base(outPath),
					MimeType:         "application/octet-stream",
					DownloadURL:      spriteAssetURL(svc, ws, scratchID, isScratch, outPath),
					BytesWritten:     int(info.Size()),
					ScratchSessionID: scratchID,
				}, nil
			}

			// Animated GIF export
			outPath := filepath.Join(outDir, charSlug+".gif")
			if customOut := strings.TrimSpace(in.OutPath); customOut != "" {
				if !strings.HasSuffix(strings.ToLower(customOut), ".gif") {
					customOut += ".gif"
				}
				safeOut, err := pathjail.ValidateSubpath(ws, customOut, svc.DataDir())
				if err != nil {
					return nil, PlaytestSpriteExportOutput{}, fmt.Errorf("outPath %q: %w", in.OutPath, err)
				}
				outPath = safeOut
			}
			if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
				return nil, PlaytestSpriteExportOutput{}, err
			}
			if err := writeAnimatedGIF(outPath, cs); err != nil {
				return nil, PlaytestSpriteExportOutput{}, err
			}
			info, err := os.Stat(outPath)
			if err != nil {
				return nil, PlaytestSpriteExportOutput{}, err
			}
			return nil, PlaytestSpriteExportOutput{
				Format:           "gif",
				FilePath:         outPath,
				Filename:         filepath.Base(outPath),
				MimeType:         "image/gif",
				DownloadURL:      spriteAssetURL(svc, ws, scratchID, isScratch, outPath),
				BytesWritten:     int(info.Size()),
				ScratchSessionID: scratchID,
			}, nil

		default:
			return nil, PlaytestSpriteExportOutput{}, fmt.Errorf("unsupported export format %q (supported: aseprite, gif, png-json)", in.Format)
		}
	}
}

func compiledSpriteFromSheet(sheet playtest.SpriteSheetData) (*sprite.CompiledSprite, error) {
	f, err := os.Open(sheet.PngPath)
	if err != nil {
		return nil, fmt.Errorf("open sprite sheet %q: %w", sheet.PngPath, err)
	}
	srcImg, _, err := image.Decode(f)
	_ = f.Close()
	if err != nil {
		return nil, fmt.Errorf("decode sprite sheet %q: %w", sheet.PngPath, err)
	}
	if len(sheet.Frames) == 0 {
		return nil, fmt.Errorf("sprite sheet %q has no frames", sheet.PngPath)
	}

	fw := max(1, sheet.FrameWidth)
	fh := max(1, sheet.FrameHeight)
	frames := make([]*image.RGBA, 0, len(sheet.Frames))
	durations := make([]int, 0, len(sheet.Frames))
	seenColors := make(map[color.RGBA]struct{})
	palette := []color.RGBA{{0, 0, 0, 0}}

	for _, fr := range sheet.Frames {
		dst := image.NewRGBA(image.Rect(0, 0, fw, fh))
		draw.Draw(dst, dst.Bounds(), srcImg, image.Pt(fr.X, fr.Y), draw.Src)
		frames = append(frames, dst)
		dur := fr.DurationMs
		if dur <= 0 {
			dur = 100
		}
		durations = append(durations, dur)
		for y := 0; y < fh && len(palette) < 256; y += 2 {
			for x := 0; x < fw && len(palette) < 256; x += 2 {
				c := dst.RGBAAt(x, y)
				if c.A == 0 {
					continue
				}
				if _, ok := seenColors[c]; !ok {
					seenColors[c] = struct{}{}
					palette = append(palette, c)
				}
			}
		}
	}

	tags := make([]sprite.CompiledTag, 0, len(sheet.Tags))
	for _, t := range sheet.Tags {
		loop := t.Direction
		if loop == "" {
			loop = "forward"
		}
		tags = append(tags, sprite.CompiledTag{
			Name:      t.Name,
			FromFrame: t.From,
			ToFrame:   t.To,
			Frames:    max(1, t.To-t.From+1),
			Loop:      loop,
		})
	}

	return &sprite.CompiledSprite{
		Title:          sheet.Name,
		Type:           "sprite",
		FrameW:         fw,
		FrameH:         fh,
		Frames:         frames,
		FrameDurations: durations,
		Tags:           tags,
		PaletteColors:  palette,
	}, nil
}

func writeAnimatedGIF(outPath string, cs *sprite.CompiledSprite) error {
	if cs == nil || len(cs.Frames) == 0 {
		return fmt.Errorf("no frames to export to GIF")
	}
	pal := make(color.Palette, 0, 256)
	pal = append(pal, color.RGBA{0, 0, 0, 0})
	// Build a clean 6x6x6 web-safe cube + grays so arbitrary 2D HD art quantizes crisply.
	for r := 0; r < 6; r++ {
		for g := 0; g < 6; g++ {
			for b := 0; b < 6; b++ {
				pal = append(pal, color.RGBA{
					R: uint8(r * 51),
					G: uint8(g * 51),
					B: uint8(b * 51),
					A: 255,
				})
			}
		}
	}
	for _, c := range cs.PaletteColors {
		if len(pal) >= 256 {
			break
		}
		if c.A > 0 {
			pal = append(pal, c)
		}
	}

	outGif := &gif.GIF{
		LoopCount: 0,
		Config: image.Config{
			ColorModel: pal,
			Width:      cs.FrameW,
			Height:     cs.FrameH,
		},
	}
	for i, fr := range cs.Frames {
		pImg := image.NewPaletted(image.Rect(0, 0, cs.FrameW, cs.FrameH), pal)
		for y := 0; y < cs.FrameH; y++ {
			for x := 0; x < cs.FrameW; x++ {
				c := fr.RGBAAt(x, y)
				if c.A < 32 {
					pImg.SetColorIndex(x, y, 0)
				} else {
					pImg.SetColorIndex(x, y, uint8(pal.Index(color.RGBA{R: c.R, G: c.G, B: c.B, A: 255})))
				}
			}
		}
		durMs := 100
		if i < len(cs.FrameDurations) && cs.FrameDurations[i] > 0 {
			durMs = cs.FrameDurations[i]
		}
		delay := max(2, (durMs+5)/10)
		outGif.Image = append(outGif.Image, pImg)
		outGif.Delay = append(outGif.Delay, delay)
		outGif.Disposal = append(outGif.Disposal, gif.DisposalBackground)
	}

	var buf bytes.Buffer
	if err := gif.EncodeAll(&buf, outGif); err != nil {
		return fmt.Errorf("encode animated GIF: %w", err)
	}
	return os.WriteFile(outPath, buf.Bytes(), 0o644)
}
