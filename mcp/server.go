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
	"context"
	"errors"
	"fmt"
	"image"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/danicat/game-studio/mcp/media"
	"github.com/danicat/game-studio/mcp/music"
	"github.com/danicat/game-studio/mcp/pathjail"
	"github.com/danicat/game-studio/mcp/pixel"
	"github.com/danicat/game-studio/mcp/playtest"
	"github.com/danicat/game-studio/mcp/sfx"
	"github.com/danicat/game-studio/mcp/sprite"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	playtestAppURI         = "ui://playtest/app.html"
	playtestAppMime        = "text/html;profile=mcp-app"
	playtestCapturePattern = "playtest://captures/{captureId}/{filename}"
)

var version = "0.8.0"

// MusicSynthesizeInput defines arguments for the music_synthesize tool.
type MusicSynthesizeInput struct {
	DSL            string   `json:"dsl,omitempty" jsonschema:"Inline .music DSL text"`
	FilePath       string   `json:"filePath,omitempty" jsonschema:"Path to a .music file on disk used when dsl is omitted"`
	Apple          bool     `json:"apple,omitempty" jsonschema:"Render using macOS Apple CoreAudio real instruments"`
	SoloTracks     []string `json:"soloTracks,omitempty" jsonschema:"Optional list of track names to solo in the mixed output"`
	MuteTracks     []string `json:"muteTracks,omitempty" jsonschema:"Optional list of track names to mute in the mixed output"`
	OutWavPath     string   `json:"outWavPath,omitempty" jsonschema:"Optional output path to write the synthesized 16-bit 44.1 kHz stereo WAV file"`
	OutStemsPath   string   `json:"outStemsPath,omitempty" jsonschema:"Optional output path to write the packed binary per-track stems file"`
	MinChannels    int      `json:"minChannels,omitempty" jsonschema:"Optional minimum required channels for production BGM validation"`
	MinDurationSec float64  `json:"minDurationSec,omitempty" jsonschema:"Optional minimum required duration in seconds for production BGM validation"`
}

// SFXSynthesizeInput defines arguments for the sfx_synthesize tool.
type SFXSynthesizeInput struct {
	DSL        string `json:"dsl,omitempty" jsonschema:"Inline .sfx DSL text (single cue or multi-cue sfx \"<name>\" { ... } bank)"`
	FilePath   string `json:"filePath,omitempty" jsonschema:"Path to a .sfx file on disk used when dsl is omitted"`
	OutWavPath string `json:"outWavPath,omitempty" jsonschema:"Optional output path to write a single synthesized 16-bit 44.1 kHz stereo WAV file"`
	OutDir     string `json:"outDir,omitempty" jsonschema:"Optional output directory to write <name>.wav files for multi-cue sfx banks"`
}

// SpriteCompileInput defines arguments for the sprite_compile tool.
type SpriteCompileInput struct {
	DSL             string `json:"dsl,omitempty" jsonschema:"Inline .sprite DSL text"`
	FilePath        string `json:"filePath,omitempty" jsonschema:"Path to a .sprite file on disk or reference file providing base directory when dsl is inline"`
	BaseDir         string `json:"baseDir,omitempty" jsonschema:"Optional base directory for resolving relative sheet paths when dsl is inline"`
	OutPngPath      string `json:"outPngPath,omitempty" jsonschema:"Optional output path to write the packed PNG sprite sheet"`
	OutJsonPath     string `json:"outJsonPath,omitempty" jsonschema:"Optional output path to write an Aseprite-compatible JSON manifest"`
	OutAsepritePath string `json:"outAsepritePath,omitempty" jsonschema:"Optional output path to write a binary .aseprite file"`
	OutPreviewPath  string `json:"outPreviewPath,omitempty" jsonschema:"Optional output path to write a magnified nearest-neighbor preview PNG"`
	OutGifDir       string `json:"outGifDir,omitempty" jsonschema:"Optional output directory for per-tag animated GIF motion previews"`
	GifPrefix       string `json:"gifPrefix,omitempty" jsonschema:"Optional filename prefix for exported GIF previews"`
	Scale           int    `json:"scale,omitempty" jsonschema:"Magnification scale for preview and GIF exports (1 to 16)"`
}

// SpriteNormalizeInput defines arguments for the sprite_normalize tool.
type SpriteNormalizeInput struct {
	FilePath        string                       `json:"filePath,omitempty" jsonschema:"Single input sprite sheet PNG path"`
	FilePaths       []string                     `json:"filePaths,omitempty" jsonschema:"One or more uniform-grid input sprite sheet PNG paths to stitch and normalize"`
	Inputs          []sprite.NormalizeStripInput `json:"inputs,omitempty" jsonschema:"Heterogeneous per-action strip manifest [{path, cols, rows, tag, durationMs, loop}] to stitch into one Master Atlas"`
	FrameWidth      int                          `json:"frameWidth,omitempty" jsonschema:"Target frame width in pixels"`
	FrameHeight     int                          `json:"frameHeight,omitempty" jsonschema:"Target frame height in pixels"`
	Cols            int                          `json:"cols,omitempty" jsonschema:"Grid columns in each input image (when using filePath/filePaths)"`
	Rows            int                          `json:"rows,omitempty" jsonschema:"Grid rows in each input image (when using filePath/filePaths)"`
	Tolerance       *int                         `json:"tolerance,omitempty" jsonschema:"Background color key Manhattan tolerance (0 to 255, default 18)"`
	ChromaKey       string                       `json:"chromaKey,omitempty" jsonschema:"Optional explicit background chroma-key hex color (e.g. #00FF00, #FF00FF, #0000FF, #FF6600); omit for pre-transparent RGBA sheets"`
	AlphaThreshold  *int                         `json:"alphaThreshold,omitempty" jsonschema:"Optional low-alpha fringe cleanup cutoff (0 to 254, default 8) for pre-transparent RGBA sheets"`
	PixelArt        bool                         `json:"pixelArt,omitempty" jsonschema:"Enable contrast-preserving (eye-preserving) pixel-art downsampling"`
	Center          *bool                        `json:"center,omitempty" jsonschema:"Anchor each frame horizontally to core torso mass (default true)"`
	Ground          *bool                        `json:"ground,omitempty" jsonschema:"Ground each frame bottom edge to frameHeight minus pad (default false)"`
	Pad             *int                         `json:"pad,omitempty" jsonschema:"Bottom padding in pixels when ground is true (default 2)"`
	DurationMs      int                          `json:"durationMs,omitempty" jsonschema:"Default frame duration in milliseconds (default 100)"`
	Tags            []string                     `json:"tags,omitempty" jsonschema:"Animation tag specs formatted as name:from:to[:duration_ms[:loop]]"`
	OutPngPath      string                       `json:"outPngPath,omitempty" jsonschema:"Optional output path for the normalized PNG sprite sheet"`
	OutJsonPath     string                       `json:"outJsonPath,omitempty" jsonschema:"Optional output path for the standard Aseprite JSON manifest"`
	OutSpritePath   string                       `json:"outSpritePath,omitempty" jsonschema:"Optional output path for the generated .sprite container file"`
	OutAsepritePath string                       `json:"outAsepritePath,omitempty" jsonschema:"Optional output path for the binary .aseprite file"`
	OutPreviewPath  string                       `json:"outPreviewPath,omitempty" jsonschema:"Optional output path for a magnified QA preview PNG with red baseline and anchor crosshairs"`
	OutGifDir       string                       `json:"outGifDir,omitempty" jsonschema:"Optional output directory for per-tag animated GIF motion previews"`
	GifPrefix       string                       `json:"gifPrefix,omitempty" jsonschema:"Optional filename prefix for exported GIF previews"`
	Scale           int                          `json:"scale,omitempty" jsonschema:"Magnification scale for preview and GIF exports"`
	Stabilize       bool                         `json:"stabilize,omitempty" jsonschema:"Enable 2D integer core-band (35%..72%) template alignment on the normalized strip to remove frame wobble"`
	LockHead        bool                         `json:"lock_head,omitempty" jsonschema:"When stabilize is true, freeze the head region above the auto-detected chin/neck width pinch to Frame 1 (default false)"`
	HeadRatio       float64                      `json:"head_ratio,omitempty" jsonschema:"Optional head height ratio hint in (0, 1) for Gait QC and head locking (default 0.42)"`
	GaitQC          bool                         `json:"gait_qc,omitempty" jsonschema:"Run honest Gait QC stability, head boil, neck shear, and floating-foot checks on the output sheet"`
	Perspective     string                       `json:"perspective,omitempty" jsonschema:"Camera perspective for auto-mirrored multi-direction assembly: side2, topdown4, iso8, action2, or action4"`
	DirectionStrips map[string]string            `json:"direction_strips,omitempty" jsonschema:"Map of canonical direction keys (R; S/E/N; S/SE/E/NE/N) to horizontal strip PNG paths for auto-mirrored multi-direction assembly"`
}

// SpriteNormalizeOutput extends sprite.SynthReport with optional Gait QC, stabilization, and auto-mirroring fields.
type SpriteNormalizeOutput struct {
	sprite.SynthReport
	GaitQC          *sprite.GaitQCReport    `json:"gait_qc,omitempty"`
	StabilizeResult *sprite.StabilizeResult `json:"stabilize_result,omitempty"`
	Directions      []string                `json:"directions,omitempty"`
	MirroredFrom    map[string]string       `json:"mirrored_from,omitempty"`
}

// ImageGenerateInput defines arguments for the image_generate tool (Gemini Nano Banana 3).
type ImageGenerateInput struct {
	Prompt                string   `json:"prompt,omitempty" jsonschema:"Text prompt describing the image, sprite strip, tileset, layer decomposition, or edit (optional when task is upscale)"`
	Model                 string   `json:"model,omitempty" jsonschema:"Image model ID or alias: nano-banana-3 (default, gemini-nano-banana-3)"`
	AspectRatio           string   `json:"aspectRatio,omitempty" jsonschema:"Output aspect ratio (1:1, 1:4, 1:8, 2:3, 3:2, 3:4, 4:1, 4:3, 4:5, 5:4, 8:1, 9:16, 16:9, or 21:9); cannot be combined with custom WxH resolution"`
	Resolution            string   `json:"resolution,omitempty" jsonschema:"Output resolution tier (1K default, 2K, 4K, 8K) or custom pixel dimensions WxH (e.g. 1024x256, 1536x256, 512x512, 1024x1024)"`
	Background            string   `json:"background,omitempty" jsonschema:"Background transparency mode: auto (default), transparent (4-channel RGBA PNG), or opaque"`
	Task                  string   `json:"task,omitempty" jsonschema:"Optional specialized Nano Banana 3 task: upscale (2K/4K/8K composition-preserving upsampling) or svg_layering (editable SVG with live text + PNG preview)"`
	APIMode               string   `json:"apiMode,omitempty" jsonschema:"API transport mode (models by default, or interactions for stateful multi-turn sessions)"`
	InputImages           []string `json:"inputImages,omitempty" jsonschema:"Optional list of up to 14 local reference image paths (.png, .jpg, .jpeg, .webp, .heic, or .heif)"`
	BaseImage             string   `json:"baseImage,omitempty" jsonschema:"Optional base image path tagged as BASE_IMAGE for hard binary mask editing"`
	MaskImage             string   `json:"maskImage,omitempty" jsonschema:"Optional matching-resolution lossless .png binary mask (white=edit, black=preserve) tagged as MASK; requires baseImage"`
	ThinkingLevel         string   `json:"thinkingLevel,omitempty" jsonschema:"Optional thinking depth: minimal, medium (default), or high"`
	Search                bool     `json:"search,omitempty" jsonschema:"Enable Google Web Search grounding"`
	ImageSearch           bool     `json:"imageSearch,omitempty" jsonschema:"Enable Google Web and Image Search grounding"`
	PreviousInteractionID string   `json:"previousInteractionId,omitempty" jsonschema:"Optional previous interaction ID for stateful multi-turn editing in interactions mode"`
	OutPath               string   `json:"outPath,omitempty" jsonschema:"Output file path for generated image (at least one of outPath or outDir is required)"`
	OutDir                string   `json:"outDir,omitempty" jsonschema:"Optional output directory for multi-image outputs (raster layer decomposition, batch upscale, or svg_layering)"`
	Enterprise            bool     `json:"enterprise,omitempty" jsonschema:"Force Vertex AI or Gemini Enterprise Application Default Credentials (global endpoint)"`
}

// MusicGenerateInput defines arguments for the music_generate tool.
type MusicGenerateInput struct {
	Prompt        string   `json:"prompt" jsonschema:"Text prompt describing the music style, instruments, tempo, key, structure, and optional lyrics"`
	Model         string   `json:"model,omitempty" jsonschema:"Music model ID or alias such as lyria-3.5 (default), lyria-3-clip-preview, or lyria-3-pro-preview"`
	Format        string   `json:"format,omitempty" jsonschema:"Audio container format (mp3 or wav; inferred from outPath extension when omitted; wav requires lyria-3.5 and interactions mode)"`
	APIMode       string   `json:"apiMode,omitempty" jsonschema:"API transport mode (interactions by default, or models)"`
	InputImages   []string `json:"inputImages,omitempty" jsonschema:"Optional list of up to 10 local reference image paths for visual mood inspiration"`
	OutPath       string   `json:"outPath" jsonschema:"Output audio file path (.wav or .mp3) where the generated music will be written"`
	OutLyricsPath string   `json:"outLyricsPath,omitempty" jsonschema:"Optional file path to save generated lyrics and song structure text"`
	Enterprise    bool     `json:"enterprise,omitempty" jsonschema:"Force Vertex AI or Gemini Enterprise Application Default Credentials"`
}

// OpenPlaytestInput defines optional arguments for opening or updating the Playtest UI pane.
type OpenPlaytestInput struct {
	Workspace string `json:"workspace,omitempty" jsonschema:"Optional Go Ebitengine project workspace directory path or file:// URI"`
	Pkg       string `json:"pkg,omitempty" jsonschema:"Optional relative Go main package path inside workspace (such as . or ./cmd/game)"`
	AutoBuild bool   `json:"autoBuild,omitempty" jsonschema:"Compile and launch the game automatically when opening the Playtest view"`
	BindToken string `json:"bind_token,omitempty" jsonschema:"Optional single-use workspace-binding token provided by a [Game Studio · Connect Workspace] message"`
}

// OpenPlaytestOutput provides non-secret initial Playtest state to the MCP App iframe.
// Loopback upload tokens are never returned here so they never enter model trajectories;
// the iframe fetches them via the app-only playtest_get_state tool (gated on io.modelcontextprotocol/ui).
type OpenPlaytestOutput struct {
	Workspace               string                     `json:"workspace"`
	Pkg                     string                     `json:"pkg"`
	Packages                []string                   `json:"packages"`
	HasGoMod                bool                       `json:"hasGoMod"`
	Git                     *playtest.GitWorkspaceMeta `json:"git,omitempty"`
	WorkspaceSpriteProjects []SpriteProjectListItem    `json:"workspaceSpriteProjects,omitempty"`
	AutoBuild               bool                       `json:"autoBuild"`
	Muted                   bool                       `json:"muted"`
	DvrDurationSec          int                        `json:"dvrDurationSec"`
	Theme                   string                     `json:"theme"`
	RunnerOrigin            string                     `json:"runnerOrigin"`
}

// PlaytestAwaitBindInput defines arguments for the app-only playtest_await_bind tool.
type PlaytestAwaitBindInput struct {
	BindToken string `json:"bind_token" jsonschema:"Single-use workspace-binding token generated by the requesting Game Studio tab"`
	TimeoutMs int    `json:"timeoutMs,omitempty" jsonschema:"Optional wait duration in milliseconds (clamped between 100 and 45000)"`
}

// PlaytestAwaitBindOutput returns whether open_playtest fulfilled the matching single-use bind_token,
// along with the resolved OpenPlaytestOutput payload when bound.
type PlaytestAwaitBindOutput struct {
	Bound                   bool                       `json:"bound"`
	Workspace               string                     `json:"workspace,omitempty"`
	Pkg                     string                     `json:"pkg,omitempty"`
	Packages                []string                   `json:"packages,omitempty"`
	HasGoMod                bool                       `json:"hasGoMod,omitempty"`
	Git                     *playtest.GitWorkspaceMeta `json:"git,omitempty"`
	WorkspaceSpriteProjects []SpriteProjectListItem    `json:"workspaceSpriteProjects,omitempty"`
	AutoBuild               bool                       `json:"autoBuild,omitempty"`
	Muted                   bool                       `json:"muted,omitempty"`
	DvrDurationSec          int                        `json:"dvrDurationSec,omitempty"`
	Theme                   string                     `json:"theme,omitempty"`
	RunnerOrigin            string                     `json:"runnerOrigin,omitempty"`
}

// PlaytestGetStateInput defines arguments for the app-only playtest_get_state tool.
type PlaytestGetStateInput struct {
	Workspace string `json:"workspace,omitempty" jsonschema:"Optional explicit bound Go project workspace path to inspect"`
	Pkg       string `json:"pkg,omitempty" jsonschema:"Optional explicit relative Go main package path inside workspace"`
}

// PlaytestStateOutput delivers current Playtest state, MCP configuration (non-secret), env diagnostics, and loopback capture upload credentials strictly to MCP Apps UI clients.
type PlaytestStateOutput struct {
	Workspace               string                     `json:"workspace"`
	Pkg                     string                     `json:"pkg"`
	Packages                []string                   `json:"packages"`
	HasGoMod                bool                       `json:"hasGoMod"`
	Git                     *playtest.GitWorkspaceMeta `json:"git,omitempty"`
	WorkspaceSpriteProjects []SpriteProjectListItem    `json:"workspaceSpriteProjects,omitempty"`
	Muted                   bool                       `json:"muted"`
	DvrDurationSec          int                        `json:"dvrDurationSec"`
	Theme                   string                     `json:"theme"`
	PreferencesPath         string                     `json:"preferencesPath,omitempty"`
	RunnerOrigin            string                     `json:"runnerOrigin"`
	CaptureUploadURL        string                     `json:"captureUploadUrl"`
	RefTemplateURL          string                     `json:"refTemplateUrl"`
	UploadToken             string                     `json:"uploadToken"`
	EnvStatus               playtest.EnvStatus         `json:"envStatus"`
	ReloadedAt              string                     `json:"reloadedAt,omitempty"`
}

// PlaytestBuildInput defines arguments for the app-only playtest_build tool.
type PlaytestBuildInput struct {
	Workspace string `json:"workspace" jsonschema:"Go project workspace directory path"`
	Pkg       string `json:"pkg,omitempty" jsonschema:"Optional relative Go main package path"`
}

// PlaytestSetPreferencesInput defines arguments for the app-only playtest_set_preferences tool.
type PlaytestSetPreferencesInput struct {
	Muted          *bool   `json:"muted,omitempty" jsonschema:"Game audio mute preference"`
	DvrDurationSec *int    `json:"dvrDurationSec,omitempty" jsonschema:"DVR video buffer duration in seconds (5 to 120, default 30)"`
	Theme          *string `json:"theme,omitempty" jsonschema:"UI appearance preference (host, light, or dark)"`
}

// AppAuthStatus summarizes read-only AI authentication state for standardized app_* settings tools.
type AppAuthStatus struct {
	Configured bool   `json:"configured"`
	Backend    string `json:"backend"` // "gemini_enterprise" | "gemini_api" | "none"
	Source     string `json:"source"`
	Project    string `json:"project"`
	Location   string `json:"location"`
	Detail     string `json:"detail"`
}

// AppSettingsOutput is the standardized wire payload returned by app_get_settings,
// app_configure_enterprise_auth, and app_refresh_auth.
type AppSettingsOutput struct {
	EnvPath     string        `json:"env_path"`
	EnvExists   bool          `json:"env_exists"`
	Auth        AppAuthStatus `json:"auth"`
	GoToolchain string        `json:"go_toolchain,omitempty"`
	WasmReady   bool          `json:"wasm_ready"`
}

// AppGetSettingsInput defines arguments for the app-only app_get_settings tool.
type AppGetSettingsInput struct{}

// AppConfigureEnterpriseAuthInput defines arguments for the app-only app_configure_enterprise_auth tool.
type AppConfigureEnterpriseAuthInput struct {
	Project  string `json:"project" jsonschema:"Google Cloud Project ID for Vertex AI / Gemini Enterprise"`
	Location string `json:"location,omitempty" jsonschema:"Vertex AI location (defaults to global)"`
}

// AppRefreshAuthInput defines arguments for the app-only app_refresh_auth tool.
type AppRefreshAuthInput struct {
	ExpectedBackend string `json:"expected_backend,omitempty" jsonschema:"Optional expected backend id (gemini_enterprise or gemini_api)"`
}

// PlaytestSpriteLoadInput defines arguments for the app-only playtest_sprite_load tool.
type PlaytestSpriteLoadInput struct {
	Path string `json:"path" jsonschema:"Absolute path to a PNG sprite sheet or Aseprite JSON manifest"`
}

// PlaytestSpriteGenerateRefInput generates or normalizes a Character Reference sheet with Nano Banana 3.
type PlaytestSpriteGenerateRefInput struct {
	Workspace       string `json:"workspace,omitempty" jsonschema:"Active Go workspace directory"`
	CharacterName   string `json:"characterName" jsonschema:"Short character slug (e.g. hero, knight, slime)"`
	Prompt          string `json:"prompt" jsonschema:"Character description (when generating from text) or conversion/normalization instruction (when sourceImagePath is provided, e.g. 'paprika in chibi form')"`
	SourceImagePath string `json:"sourceImagePath,omitempty" jsonschema:"Optional imported source image/concept sheet to convert and normalize into the standardized 4-view right-facing turnaround template"`
	Style           string `json:"style,omitempty" jsonschema:"Art style preset: 2d-hd (default) or pixel-art"`
}

// PlaytestSpriteGenerateRefOutput returns the generated Character Reference image metadata.
type PlaytestSpriteGenerateRefOutput struct {
	CharacterName string `json:"characterName"`
	RefPath       string `json:"refPath"`
	ImageURL      string `json:"imageUrl"`
	Width         int    `json:"width"`
	Height        int    `json:"height"`
}

// PlaytestSpriteGenerateActionOutput returns both the editable Layer 2 chroma-key sheet and the cascaded Layer 3 transparent sprite.
type PlaytestSpriteGenerateActionOutput struct {
	Action         string                   `json:"action"`
	Pipeline       string                   `json:"pipeline,omitempty"`
	AnchorPosePath string                   `json:"anchorPosePath,omitempty"`
	VideoPath      string                   `json:"videoPath,omitempty"`
	SampledIndices []int                    `json:"sampledIndices,omitempty"`
	ChromaPngPath  string                   `json:"chromaPngPath"`
	ChromaImageURL string                   `json:"chromaImageUrl"`
	ChromaKey      string                   `json:"chromaKey"`
	Cols           int                      `json:"cols"`
	Rows           int                      `json:"rows"`
	Sprite         playtest.SpriteSheetData `json:"sprite"`
	GaitQC         *sprite.GaitQCReport     `json:"gait_qc,omitempty"`
}

// PlaytestSpriteMaskEditInput runs a full-sheet Nano Banana 3 binary-mask edit directly on Layer 2
// (the opaque chroma-key sheet) so neighboring frames preserve continuity, then cascades to Layer 3.
type PlaytestSpriteMaskEditInput struct {
	Workspace     string `json:"workspace,omitempty" jsonschema:"Active Go workspace directory"`
	CharacterName string `json:"characterName,omitempty" jsonschema:"Character slug (e.g. hero)"`
	Action        string `json:"action,omitempty" jsonschema:"Animation action name (e.g. idle)"`
	ChromaPngPath string `json:"chromaPngPath" jsonschema:"Path to the Layer 2 opaque chroma-key sheet PNG to edit"`
	OutPngPath    string `json:"outPngPath,omitempty" jsonschema:"Optional Layer 3 transparent sprite output PNG path"`
	Cols          int    `json:"cols" jsonschema:"Grid columns in the Layer 2 chroma sheet"`
	Rows          int    `json:"rows" jsonschema:"Grid rows in the Layer 2 chroma sheet"`
	ChromaKey     string `json:"chromaKey,omitempty" jsonschema:"Solid chroma-key hex color of the Layer 2 sheet (e.g. #FF00FF)"`
	Style         string `json:"style,omitempty" jsonschema:"Art style preset: 2d-hd or pixel-art"`
	DurationMs    int    `json:"durationMs,omitempty" jsonschema:"Frame duration in ms for the cascaded Layer 3 manifest"`
	FrameIndex    int    `json:"frameIndex" jsonschema:"0-based frame index to fix inside the Layer 2 grid"`
	MaskPngBase64 string `json:"maskPngBase64" jsonschema:"Base64-encoded binary PNG mask for the selected cell (white=edit, black=preserve)"`
	Prompt        string `json:"prompt" jsonschema:"What to fix inside the painted mask region"`
	RefPath       string `json:"refPath,omitempty" jsonschema:"Optional Layer 1 character reference image path for identity consistency"`
}

// PlaytestSpritePackActionSpec describes one Layer 2 chroma sheet to include in the unified Layer 3 Master Atlas.
type PlaytestSpritePackActionSpec struct {
	Path           string `json:"path" jsonschema:"Path to the Layer 2 chroma sheet PNG"`
	Cols           int    `json:"cols" jsonschema:"Columns in the Layer 2 grid"`
	Rows           int    `json:"rows,omitempty" jsonschema:"Rows in the Layer 2 grid (default 1)"`
	ChromaKey      string `json:"chromaKey,omitempty" jsonschema:"Optional chroma key hex color (e.g. #FF00FF)"`
	Tag            string `json:"tag" jsonschema:"Animation tag name"`
	DurationMs     int    `json:"durationMs,omitempty" jsonschema:"Frame duration in ms"`
	Loop           string `json:"loop,omitempty" jsonschema:"Loop direction (forward, reverse, pingpong)"`
	ExcludedFrames []int  `json:"excludedFrames,omitempty" jsonschema:"Optional 0-based frame indices to drop before packing"`
}

// PlaytestSpritePackAtlasInput packs all active Layer 2 chroma sheets into one uniform-scale Layer 3 Master Atlas.
type PlaytestSpritePackAtlasInput struct {
	Workspace     string                         `json:"workspace,omitempty" jsonschema:"Active Go workspace directory"`
	CharacterName string                         `json:"characterName" jsonschema:"Character slug used for internal/assets/<character>.png and .json"`
	Style         string                         `json:"style,omitempty" jsonschema:"Art style preset: 2d-hd (default, 256px) or pixel-art (64px)"`
	ChromaKey     string                         `json:"chromaKey,omitempty" jsonschema:"Optional explicit chroma key hex color shared across Layer 2 sheets"`
	FrameSize     int                            `json:"frameSize,omitempty" jsonschema:"Optional explicit square frame size override"`
	Actions       []PlaytestSpritePackActionSpec `json:"actions" jsonschema:"Ordered list of Layer 2 action sheets to cascade into the Master Atlas"`
}

// PlaytestSpritePackAtlasOutput returns the packed Master Atlas sprite data and QA report.
type PlaytestSpritePackAtlasOutput struct {
	AtlasPngPath  string                   `json:"atlasPngPath"`
	AtlasJsonPath string                   `json:"atlasJsonPath"`
	Sprite        playtest.SpriteSheetData `json:"sprite"`
	Report        sprite.SynthReport       `json:"report"`
	GaitQC        *sprite.GaitQCReport     `json:"gait_qc,omitempty"`
}

// PlaytestPixelProcessInput defines arguments for the app-only playtest_pixel_process wrapper.
type PlaytestPixelProcessInput struct {
	Workspace     string `json:"workspace,omitempty" jsonschema:"Active Go workspace directory"`
	CharacterName string `json:"characterName,omitempty" jsonschema:"Character slug (e.g. hero)"`
	Action        string `json:"action,omitempty" jsonschema:"Action name (e.g. idle, run)"`
	FilePath      string `json:"filePath" jsonschema:"Source sprite strip PNG path"`
	OutPngPath    string `json:"outPngPath,omitempty" jsonschema:"Optional output 1:1 pixel PNG path"`
	OutJsonPath   string `json:"outJsonPath,omitempty" jsonschema:"Optional output Aseprite JSON manifest path"`
	SlotCols      int    `json:"slotCols,omitempty" jsonschema:"Grid column count"`
	SlotRows      int    `json:"slotRows,omitempty" jsonschema:"Grid row count"`
	TargetCellW   int    `json:"targetCellW,omitempty" jsonschema:"Target virtual pixel width per slot"`
	TargetCellH   int    `json:"targetCellH,omitempty" jsonschema:"Target virtual pixel height per slot"`
	ChromaKey     string `json:"chromaKey,omitempty" jsonschema:"Chroma key mode: auto, none, or #RRGGBB"`
	RGB333        bool   `json:"rgb333,omitempty" jsonschema:"Snap color channels to Mega Drive 3-bit RGB333 steps"`
	Dither        string `json:"dither,omitempty" jsonschema:"Ordered dithering mode: none, bayer2, or bayer4"`
	MaxColors     int    `json:"maxColors,omitempty" jsonschema:"Optional median-cut N-color budget"`
	DurationMs    int    `json:"durationMs,omitempty" jsonschema:"Frame duration in ms"`
	Stabilize     bool   `json:"stabilize,omitempty" jsonschema:"Run 2D core-band stabilization after pixel extraction"`
}

// PlaytestPixelProcessOutput returns pixel_process metrics, reloaded SpriteSheetData, and Gait QC report.
type PlaytestPixelProcessOutput struct {
	Result          PixelProcessOutput       `json:"result"`
	Sprite          playtest.SpriteSheetData `json:"sprite"`
	GaitQC          *sprite.GaitQCReport     `json:"gait_qc,omitempty"`
	StabilizeResult *sprite.StabilizeResult  `json:"stabilize_result,omitempty"`
}

// ServerConfig configures optional hooks for NewServerWithConfig (such as deterministic auth probes in tests).
type ServerConfig struct {
	AuthProbe func(ctx context.Context, opts media.AuthOptions) error
}

// NewServer constructs the Game Studio MCP server and registers all audio, sprite, media, and Playtest MCP App tools/resources.
func NewServer(playtestSvc *playtest.Service) *mcp.Server {
	return NewServerWithConfig(playtestSvc, ServerConfig{})
}

// NewServerWithConfig constructs the Game Studio MCP server with explicit ServerConfig hooks.
func NewServerWithConfig(playtestSvc *playtest.Service, cfg ServerConfig) *mcp.Server {
	if playtestSvc == nil {
		panic("playtest.Service is required to construct Game Studio MCP server")
	}
	authProbe := cfg.AuthProbe
	if authProbe == nil {
		authProbe = media.ProbeAuth
	}

	server := mcp.NewServer(&mcp.Implementation{
		Name:    "game-studio",
		Version: version,
	}, nil)

	playtestSvc.SetEnvInspector(inspectEnvStatus)

	appUIMeta := mcp.Meta{
		"ui": map[string]any{
			"prefersBorder": false,
			"csp": map[string]any{
				"frameDomains":   []string{playtestSvc.Origin()},
				"connectDomains": []string{playtestSvc.Origin()},
			},
		},
	}
	appOnlyMeta := mcp.Meta{
		"ui": map[string]any{
			"visibility": []string{"app"},
		},
	}
	modelOnlyMeta := mcp.Meta{
		"ui": map[string]any{
			"visibility": []string{"model"},
		},
	}
	playtestEntryMeta := mcp.Meta{
		"ui/resourceUri": playtestAppURI,
		"ui": map[string]any{
			"resourceUri": playtestAppURI,
			"visibility":  []string{"model", "app"},
		},
		"com.google.antigravity/ui": map[string]any{
			"entrypoints": []map[string]any{
				{"type": "aux_pane", "title": "Game Studio", "hideFloatingComposer": true},
			},
		},
	}

	server.AddResource(&mcp.Resource{
		URI:         playtestAppURI,
		Name:        "Game Studio Playtest UI",
		Title:       "Game Studio Playtest",
		Description: "Interactive Ebitengine WebAssembly Playtest UI with configurable DVR scrubber and bug annotation canvas",
		MIMEType:    playtestAppMime,
		Meta:        appUIMeta,
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		htmlDoc, err := playtestSvc.AppHTML()
		if err != nil {
			return nil, err
		}
		return &mcp.ReadResourceResult{
			Contents: []*mcp.ResourceContents{
				{
					URI:      req.Params.URI,
					MIMEType: playtestAppMime,
					Text:     htmlDoc,
					Meta:     appUIMeta,
				},
			},
		}, nil
	})

	server.AddResourceTemplate(&mcp.ResourceTemplate{
		URITemplate: playtestCapturePattern,
		Name:        "Playtest Bug Capture",
		Title:       "Playtest Screenshot or Configurable DVR MP4 Capture",
		Description: "Annotated PNG frame or configurable DVR H.264 MP4 video saved from Game Studio Playtest",
	}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		parsed, err := url.Parse(req.Params.URI)
		if err != nil || parsed.Scheme != "playtest" || parsed.Host != "captures" {
			return nil, mcp.ResourceNotFoundError(req.Params.URI)
		}
		trimmedPath := strings.TrimPrefix(parsed.Path, "/")
		parts := strings.Split(trimmedPath, "/")
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			return nil, mcp.ResourceNotFoundError(req.Params.URI)
		}
		data, mimeType, err := playtestSvc.ReadCapture(parts[0], parts[1])
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, mcp.ResourceNotFoundError(req.Params.URI)
			}
			return nil, err
		}
		return &mcp.ReadResourceResult{
			Contents: []*mcp.ResourceContents{
				{
					URI:      req.Params.URI,
					MIMEType: mimeType,
					Blob:     data,
				},
			},
		}, nil
	})

	mcp.AddTool(server, &mcp.Tool{
		Name:        "music_synthesize",
		Description: "Synthesize, validate, and analyze a .music DSL score to sample-exact 16-bit 44.1 kHz stereo WAV and optional per-track binary stems",
		Meta:        modelOnlyMeta,
	}, handleMusicSynthesize)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "sfx_synthesize",
		Description: "Synthesize and validate a .sfx DSL sound effect cue or multi-cue sfx bank to 16-bit 44.1 kHz stereo WAV files",
		Meta:        modelOnlyMeta,
	}, handleSFXSynthesize)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "sprite_compile",
		Description: "Compile a .sprite DSL specification and optionally export packed PNG sheets, Aseprite binaries, standard Aseprite JSON manifests, previews, and GIFs",
		Meta:        modelOnlyMeta,
	}, handleSpriteCompile)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "sprite_normalize",
		Description: "Normalize native-RGBA or chroma-key sprite sheets, clean low-alpha fringe, anchor torso/feet, optionally stabilize frames and run Gait QC, assemble auto-mirrored multi-direction sheets, stitch per-action strips, and export packed PNG, Aseprite JSON, .sprite, .aseprite, preview, and GIF sheets",
		Meta:        modelOnlyMeta,
	}, handleSpriteNormalize)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "pixel_process",
		Description: "Extract true 1x native-pitch pixel art from high-resolution virtual-pixel grids, apply chroma-key BFS and outline despill, quantize palettes (with optional Mega Drive RGB333 snap and outline-protected Bayer 2x2/4x4 dithering), bake CLUT palette-cycle strips and GIFs, and audit Pixel Craft QA metrics",
		Meta:        modelOnlyMeta,
	}, makePixelProcessHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "sprite_animate",
		Description: "Generate a smooth 2D character animation sprite sheet from a Character Reference using Nano Banana 3 (cached 1280x720 chroma anchor) + Gemini Omni 1.2 Flash (3s motion clip) with automatic best-stride slicing, Layer 2 chroma sheet export, and Layer 3 normalized transparent PNG + Aseprite JSON",
		Meta:        modelOnlyMeta,
	}, makeSpriteAnimateHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "image_generate",
		Description: "Generate or edit 2D game sprites, tilesets, parallax layers, binary-masked edits, upscaled key art, and layered SVG UI using Google Gemini Nano Banana 3 (gemini-nano-banana-3)",
		Meta:        modelOnlyMeta,
	}, makeImageGenerateHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "music_generate",
		Description: "Generate 44.1 kHz stereo songs, instrumental tracks, and soundtracks using Google Lyria 3 models",
		Meta:        modelOnlyMeta,
	}, makeMusicGenerateHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "open_playtest",
		Title:       "Game Studio",
		Description: "Open or update the Game Studio Ebitengine WebAssembly Playtest UI pane with optional project path and auto-build",
		Meta:        playtestEntryMeta,
	}, makeOpenPlaytestHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "playtest_get_state",
		Description: "App-only: return current Playtest session state and loopback capture upload credentials",
		Meta:        appOnlyMeta,
	}, makePlaytestGetStateHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "playtest_await_bind",
		Description: "App-only: wait for open_playtest to fulfill a single-use bind_token for the requesting tab",
		Meta:        appOnlyMeta,
	}, makePlaytestAwaitBindHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "playtest_build",
		Description: "App-only: compile a Go Ebitengine workspace package to WASM for live Playtest execution",
		Meta:        appOnlyMeta,
	}, makePlaytestBuildHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "playtest_set_preferences",
		Description: "App-only: eagerly persist Layer 3 UI ergonomics (audio mute, DVR duration, theme) to preferences.json",
		Meta:        appOnlyMeta,
	}, makePlaytestSetPreferencesHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "app_get_settings",
		Description: "App-only: return secret-free AI authentication settings, .env path, and Go WebAssembly toolchain status",
		Meta:        appOnlyMeta,
	}, makeAppGetSettingsHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "app_configure_enterprise_auth",
		Description: "App-only: write Vertex AI / Gemini Enterprise project and location to .env and hot-reload process env without running a live network probe",
		Meta:        appOnlyMeta,
	}, makeAppConfigureEnterpriseAuthHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "app_refresh_auth",
		Description: "App-only: hot-reload .env credentials, verify the expected backend, and run a 15-second live credential probe",
		Meta:        appOnlyMeta,
	}, makeAppRefreshAuthHandler(playtestSvc, authProbe))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "playtest_fs_pick_file",
		Description: "App-only: open a native OS Open File dialog rooted at the shared project folder for Sprite Studio projects, images, or videos",
		Meta:        appOnlyMeta,
	}, makePlaytestFsPickFileHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "playtest_fs_save_file",
		Description: "App-only: open a native OS Save File dialog rooted at the shared project or export folder",
		Meta:        appOnlyMeta,
	}, makePlaytestFsSaveFileHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "playtest_resolve_workspace",
		Description: "App-only: inspect a single explicit Go project directory or linked git worktree, discovering runnable main packages, git metadata, and checkout sprite projects",
		Meta:        appOnlyMeta,
	}, makePlaytestResolveWorkspaceHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "playtest_sprite_load",
		Description: "App-only: load a sprite sheet's frame grid, animation tags, and loopback preview URL",
		Meta:        appOnlyMeta,
	}, makePlaytestSpriteLoadHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "playtest_sprite_generate_ref",
		Description: "App-only: generate a Nano Banana 3 Character Reference turnaround sheet for the Sprite Studio",
		Meta:        appOnlyMeta,
	}, makePlaytestSpriteGenerateRefHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "playtest_sprite_mask_edit",
		Description: "App-only: apply a full-sheet Nano Banana 3 binary mask edit directly on Layer 2 (opaque chroma-key sheet) and cascade automatically to Layer 3 transparent sprite",
		Meta:        appOnlyMeta,
	}, makePlaytestSpriteMaskEditHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "playtest_sprite_generate_video",
		Description: "App-only: generate a 3s 720p Gemini Omni 1.2 Flash motion video reference for an action using a cached Nano Banana 3 chroma anchor pose",
		Meta:        appOnlyMeta,
	}, makePlaytestSpriteGenerateVideoHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "playtest_sprite_extract_action",
		Description: "App-only: extract a chosen number of frames from an Omni or imported motion video, pack Layer 2 chroma sheet, and cascade to Layer 3 transparent sprite",
		Meta:        appOnlyMeta,
	}, makePlaytestSpriteExtractActionHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "playtest_sprite_export",
		Description: "App-only: export a Master Sprite Sheet or action sprite to native binary .aseprite, animated .gif, or PNG+JSON",
		Meta:        appOnlyMeta,
	}, makePlaytestSpriteExportHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "playtest_sprite_project_save",
		Description: "App-only: save the current Sprite Studio session (character reference, actions, prompts, videos, frame counts, and master sheet) to a .spriteproj.json project file",
		Meta:        appOnlyMeta,
	}, makePlaytestSpriteProjectSaveHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "playtest_sprite_project_load",
		Description: "App-only: open and hydrate a saved .spriteproj.json sprite project from disk or imported JSON text",
		Meta:        appOnlyMeta,
	}, makePlaytestSpriteProjectLoadHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "playtest_sprite_pack_atlas",
		Description: "App-only: cascade all active Layer 2 chroma sheets into a single uniform-scale Layer 3 Master Atlas PNG and Aseprite JSON manifest",
		Meta:        appOnlyMeta,
	}, makePlaytestSpritePackAtlasHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "playtest_pixel_process",
		Description: "App-only: run native-pitch pixel extraction, optional Mega Drive RGB333 quantization and Bayer dithering, and Gait QC on a Sprite Studio action strip",
		Meta:        appOnlyMeta,
	}, makePlaytestPixelProcessHandler(playtestSvc))

	return server
}

func handleMusicSynthesize(_ context.Context, _ *mcp.CallToolRequest, in MusicSynthesizeInput) (*mcp.CallToolResult, music.SynthReport, error) {
	rep := music.Synthesize(music.SynthesizeOptions{
		DSL:            in.DSL,
		FilePath:       in.FilePath,
		Apple:          in.Apple,
		SoloTracks:     in.SoloTracks,
		MuteTracks:     in.MuteTracks,
		OutWavPath:     in.OutWavPath,
		OutStemsPath:   in.OutStemsPath,
		MinChannels:    in.MinChannels,
		MinDurationSec: in.MinDurationSec,
	})
	if !rep.Passed {
		errMsg := rep.Error
		if errMsg == "" && len(rep.Issues) > 0 {
			errMsg = strings.Join(rep.Issues, "; ")
		}
		if errMsg == "" {
			errMsg = "music synthesis validation failed"
		}
		return &mcp.CallToolResult{
			IsError: true,
			Content: []mcp.Content{&mcp.TextContent{Text: errMsg}},
		}, rep, nil
	}
	return nil, rep, nil
}

func handleSFXSynthesize(_ context.Context, _ *mcp.CallToolRequest, in SFXSynthesizeInput) (*mcp.CallToolResult, sfx.SynthReport, error) {
	rep := sfx.Synthesize(sfx.SynthesizeOptions{
		DSL:        in.DSL,
		FilePath:   in.FilePath,
		OutWavPath: in.OutWavPath,
		OutDir:     in.OutDir,
	})
	if !rep.Passed {
		errMsg := rep.Error
		if errMsg == "" && len(rep.Issues) > 0 {
			errMsg = strings.Join(rep.Issues, "; ")
		}
		if errMsg == "" {
			errMsg = "SFX synthesis validation failed"
		}
		return &mcp.CallToolResult{
			IsError: true,
			Content: []mcp.Content{&mcp.TextContent{Text: errMsg}},
		}, rep, nil
	}
	return nil, rep, nil
}

func handleSpriteCompile(_ context.Context, _ *mcp.CallToolRequest, in SpriteCompileInput) (*mcp.CallToolResult, sprite.SynthReport, error) {
	rep, err := sprite.Compile(sprite.CompileOptions{
		DSL:             in.DSL,
		FilePath:        in.FilePath,
		BaseDir:         in.BaseDir,
		OutPngPath:      in.OutPngPath,
		OutJsonPath:     in.OutJsonPath,
		OutAsepritePath: in.OutAsepritePath,
		OutPreviewPath:  in.OutPreviewPath,
		OutGifDir:       in.OutGifDir,
		GifPrefix:       in.GifPrefix,
		Scale:           in.Scale,
	})
	if err != nil {
		return nil, sprite.SynthReport{}, err
	}
	return nil, rep, nil
}

func handleSpriteNormalize(_ context.Context, _ *mcp.CallToolRequest, in SpriteNormalizeInput) (*mcp.CallToolResult, SpriteNormalizeOutput, error) {
	filePaths := make([]string, 0, len(in.FilePaths)+1)
	for _, p := range in.FilePaths {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			filePaths = append(filePaths, trimmed)
		}
	}
	if len(filePaths) == 0 && strings.TrimSpace(in.FilePath) != "" {
		filePaths = append(filePaths, strings.TrimSpace(in.FilePath))
	}

	center := true
	if in.Center != nil {
		center = *in.Center
	}
	ground := false
	if in.Ground != nil {
		ground = *in.Ground
	}
	var tol int
	var hasTol bool
	if in.Tolerance != nil {
		tol = *in.Tolerance
		hasTol = true
	}
	var pad int
	var hasPad bool
	if in.Pad != nil {
		pad = *in.Pad
		hasPad = true
	}
	var alphaThresh int
	var hasAlphaThresh bool
	if in.AlphaThreshold != nil {
		alphaThresh = *in.AlphaThreshold
		hasAlphaThresh = true
	}

	res, err := sprite.NormalizeExtended(sprite.NormalizeExtendedOptions{
		NormalizeOptionsInput: sprite.NormalizeOptionsInput{
			FilePaths:       filePaths,
			Inputs:          in.Inputs,
			FrameWidth:      in.FrameWidth,
			FrameHeight:     in.FrameHeight,
			Cols:            in.Cols,
			Rows:            in.Rows,
			Tolerance:       tol,
			HasTolerance:    hasTol,
			ChromaKey:       in.ChromaKey,
			AlphaThreshold:  alphaThresh,
			HasAlphaThresh:  hasAlphaThresh,
			PixelArt:        in.PixelArt,
			Center:          center,
			Ground:          ground,
			Pad:             pad,
			HasPad:          hasPad,
			DurationMs:      in.DurationMs,
			Tags:            in.Tags,
			OutPngPath:      in.OutPngPath,
			OutJsonPath:     in.OutJsonPath,
			OutSpritePath:   in.OutSpritePath,
			OutAsepritePath: in.OutAsepritePath,
			OutPreviewPath:  in.OutPreviewPath,
			OutGifDir:       in.OutGifDir,
			GifPrefix:       in.GifPrefix,
			Scale:           in.Scale,
		},
		Stabilize:       in.Stabilize,
		LockHead:        in.LockHead,
		HeadRatio:       in.HeadRatio,
		GaitQC:          in.GaitQC,
		Perspective:     in.Perspective,
		DirectionStrips: in.DirectionStrips,
	})
	if err != nil {
		return nil, SpriteNormalizeOutput{}, err
	}
	return nil, SpriteNormalizeOutput{
		SynthReport:     res.Report,
		GaitQC:          res.GaitQC,
		StabilizeResult: res.StabilizeResult,
		Directions:      res.Directions,
		MirroredFrom:    res.MirroredFrom,
	}, nil
}

func reportToolProgress(ctx context.Context, req *mcp.CallToolRequest, progress, total float64, message string) {
	if req == nil || req.Session == nil || req.Params == nil {
		return
	}
	tok := req.Params.GetProgressToken()
	if tok == nil {
		return
	}
	_ = req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
		ProgressToken: tok,
		Progress:      progress,
		Total:         total,
		Message:       message,
	})
}

func inspectEnvStatus(ctx context.Context, envPath string) playtest.EnvStatus {
	authSt := media.InspectAuthStatusWithOptions(ctx, media.AuthOptions{
		EnvFilePath: envPath,
	})
	goToolchain, wasmReady := playtest.InspectGoToolchain(ctx)
	return playtest.EnvStatus{
		GenAIMode:       authSt.Mode,
		GenAIBackend:    authSt.Backend,
		GenAIBackendID:  authSt.BackendID,
		GenAISource:     authSt.Source,
		GenAIProject:    authSt.Project,
		GenAILocation:   authSt.Location,
		GenAIEnvPath:    authSt.EnvPath,
		GenAIEnvExists:  authSt.EnvExists,
		GenAIConfigured: authSt.Configured,
		GenAIDetail:     authSt.Detail,
		GoToolchain:     goToolchain,
		WasmReady:       wasmReady,
	}
}

func mcpAuthOptions(svc *playtest.Service, enterprise bool) media.AuthOptions {
	if svc == nil {
		return media.AuthOptions{Enterprise: enterprise}
	}
	return media.AuthOptions{
		Enterprise:  enterprise,
		EnvFilePath: svc.EnvFilePath(),
	}
}

func makeImageGenerateHandler(svc *playtest.Service) mcp.ToolHandlerFor[ImageGenerateInput, media.ImageGenerateReport] {
	return func(ctx context.Context, req *mcp.CallToolRequest, in ImageGenerateInput) (*mcp.CallToolResult, media.ImageGenerateReport, error) {
		reportToolProgress(ctx, req, 0, 2, "Generating image with Nano Banana 3...")
		rep, err := media.GenerateImage(ctx, media.ImageOptions{
			Prompt:                in.Prompt,
			Model:                 in.Model,
			AspectRatio:           in.AspectRatio,
			Resolution:            in.Resolution,
			Background:            in.Background,
			Task:                  in.Task,
			APIMode:               in.APIMode,
			InputImages:           in.InputImages,
			BaseImage:             in.BaseImage,
			MaskImage:             in.MaskImage,
			ThinkingLevel:         in.ThinkingLevel,
			Search:                in.Search,
			ImageSearch:           in.ImageSearch,
			PreviousInteractionID: in.PreviousInteractionID,
			OutPath:               in.OutPath,
			OutDir:                in.OutDir,
			Auth:                  mcpAuthOptions(svc, in.Enterprise),
		})
		if err != nil {
			return nil, media.ImageGenerateReport{
				OutPaths:         make([]string, 0),
				GroundingSources: make([]string, 0),
			}, err
		}
		reportToolProgress(ctx, req, 2, 2, "Image generation complete")
		return nil, rep, nil
	}
}

func makeMusicGenerateHandler(svc *playtest.Service) mcp.ToolHandlerFor[MusicGenerateInput, media.MusicGenerateReport] {
	return func(ctx context.Context, req *mcp.CallToolRequest, in MusicGenerateInput) (*mcp.CallToolResult, media.MusicGenerateReport, error) {
		reportToolProgress(ctx, req, 0, 2, "Generating music with Lyria...")
		rep, err := media.GenerateMusic(ctx, media.MusicOptions{
			Prompt:        in.Prompt,
			Model:         in.Model,
			Format:        in.Format,
			APIMode:       in.APIMode,
			InputImages:   in.InputImages,
			OutPath:       in.OutPath,
			OutLyricsPath: in.OutLyricsPath,
			Auth:          mcpAuthOptions(svc, in.Enterprise),
		})
		if err != nil {
			return nil, media.MusicGenerateReport{}, err
		}
		reportToolProgress(ctx, req, 2, 2, "Music generation complete")
		return nil, rep, nil
	}
}

// clientAdvertisesMCPUI checks whether the connected MCP client advertised the
// io.modelcontextprotocol/ui extension during initialize, protecting token-fetching
// app-only tools from CLI clients (such as agy) that ignore _meta.ui.visibility.
func clientAdvertisesMCPUI(req *mcp.CallToolRequest) bool {
	if req == nil || req.Session == nil {
		return false
	}
	initParams := req.Session.InitializeParams()
	if initParams == nil || initParams.Capabilities == nil {
		return false
	}
	if _, ok := initParams.Capabilities.Extensions["io.modelcontextprotocol/ui"]; ok {
		return true
	}
	if _, ok := initParams.Capabilities.Experimental["io.modelcontextprotocol/ui"]; ok {
		return true
	}
	return false
}

func makeOpenPlaytestHandler(svc *playtest.Service) mcp.ToolHandlerFor[OpenPlaytestInput, OpenPlaytestOutput] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in OpenPlaytestInput) (*mcp.CallToolResult, OpenPlaytestOutput, error) {
		st := svc.GetState()
		reqWS := strings.TrimSpace(in.Workspace)
		reqPkg := strings.TrimSpace(in.Pkg)

		out := OpenPlaytestOutput{
			AutoBuild:      in.AutoBuild,
			Muted:          st.Muted,
			DvrDurationSec: playtest.ClampDvrDurationSec(st.DvrDurationSec),
			Theme:          playtest.NormalizeTheme(st.Theme),
			RunnerOrigin:   svc.Origin(),
		}

		if reqWS != "" {
			info, err := svc.ResolveWorkspace(reqWS, reqPkg)
			if err != nil {
				return nil, OpenPlaytestOutput{}, err
			}
			out.Workspace = info.Workspace
			out.Pkg = info.Pkg
			out.Packages = info.Packages
			out.HasGoMod = info.HasGoMod
			out.Git = info.Git
			out.WorkspaceSpriteProjects = DiscoverWorkspaceSpriteProjects(svc, info.Workspace)
			if bindToken := strings.TrimSpace(in.BindToken); bindToken != "" {
				svc.FulfillBind(bindToken, playtest.BindResult{
					Workspace: info.Workspace,
					Pkg:       info.Pkg,
					AutoBuild: in.AutoBuild,
				})
			}
		}

		summary := "Opened Game Studio Playtest UI (unbound; ask the agent to call open_playtest with this conversation's workspace path)."
		if out.Workspace != "" {
			if out.Git != nil && out.Git.IsWorktree {
				summary = fmt.Sprintf("Opened Game Studio Playtest UI for %s (%s, worktree %s).", out.Workspace, out.Pkg, out.Git.Branch)
			} else {
				summary = fmt.Sprintf("Opened Game Studio Playtest UI for %s (%s).", out.Workspace, out.Pkg)
			}
		}

		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: summary},
			},
		}, out, nil
	}
}

func buildPlaytestStateOutput(ctx context.Context, svc *playtest.Service, st playtest.PersistedState, workspace, pkg, reloadedAt string, forceRefreshEnv bool) PlaytestStateOutput {
	envStatus := svc.GetEnvStatus(ctx, forceRefreshEnv)
	out := PlaytestStateOutput{
		Muted:            st.Muted,
		DvrDurationSec:   playtest.ClampDvrDurationSec(st.DvrDurationSec),
		Theme:            playtest.NormalizeTheme(st.Theme),
		PreferencesPath:  svc.PreferencesFilePath(),
		RunnerOrigin:     svc.Origin(),
		CaptureUploadURL: svc.CaptureUploadURL(),
		RefTemplateURL:   svc.RefTemplateURL(),
		UploadToken:      svc.Token(),
		EnvStatus:        envStatus,
		ReloadedAt:       reloadedAt,
	}

	if ws := strings.TrimSpace(workspace); ws != "" {
		if info, err := svc.ResolveWorkspace(ws, strings.TrimSpace(pkg)); err == nil {
			out.Workspace = info.Workspace
			out.Pkg = info.Pkg
			out.Packages = info.Packages
			out.HasGoMod = info.HasGoMod
			out.Git = info.Git
			out.WorkspaceSpriteProjects = DiscoverWorkspaceSpriteProjects(svc, info.Workspace)
		}
	}

	return out
}

func makePlaytestGetStateHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestGetStateInput, PlaytestStateOutput] {
	return func(ctx context.Context, req *mcp.CallToolRequest, in PlaytestGetStateInput) (*mcp.CallToolResult, PlaytestStateOutput, error) {
		if !clientAdvertisesMCPUI(req) {
			return nil, PlaytestStateOutput{}, fmt.Errorf("playtest_get_state requires an MCP Apps UI host advertising io.modelcontextprotocol/ui")
		}
		st := svc.GetState()
		return nil, buildPlaytestStateOutput(ctx, svc, st, in.Workspace, in.Pkg, "", false), nil
	}
}

func makePlaytestAwaitBindHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestAwaitBindInput, PlaytestAwaitBindOutput] {
	return func(ctx context.Context, req *mcp.CallToolRequest, in PlaytestAwaitBindInput) (*mcp.CallToolResult, PlaytestAwaitBindOutput, error) {
		if !clientAdvertisesMCPUI(req) {
			return nil, PlaytestAwaitBindOutput{}, fmt.Errorf("playtest_await_bind requires an MCP Apps UI host advertising io.modelcontextprotocol/ui")
		}
		wait := time.Duration(in.TimeoutMs) * time.Millisecond
		res, bound, err := svc.AwaitBind(ctx, in.BindToken, wait)
		if err != nil {
			return nil, PlaytestAwaitBindOutput{}, err
		}
		if !bound || strings.TrimSpace(res.Workspace) == "" {
			return nil, PlaytestAwaitBindOutput{Bound: false}, nil
		}
		info, err := svc.ResolveWorkspace(res.Workspace, res.Pkg)
		if err != nil {
			return nil, PlaytestAwaitBindOutput{}, err
		}
		st := svc.GetState()
		return nil, PlaytestAwaitBindOutput{
			Bound:                   true,
			Workspace:               info.Workspace,
			Pkg:                     info.Pkg,
			Packages:                info.Packages,
			HasGoMod:                info.HasGoMod,
			Git:                     info.Git,
			WorkspaceSpriteProjects: DiscoverWorkspaceSpriteProjects(svc, info.Workspace),
			AutoBuild:               res.AutoBuild,
			Muted:                   st.Muted,
			DvrDurationSec:          playtest.ClampDvrDurationSec(st.DvrDurationSec),
			Theme:                   playtest.NormalizeTheme(st.Theme),
			RunnerOrigin:            svc.Origin(),
		}, nil
	}
}

func makePlaytestBuildHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestBuildInput, playtest.BuildResult] {
	return func(ctx context.Context, req *mcp.CallToolRequest, in PlaytestBuildInput) (*mcp.CallToolResult, playtest.BuildResult, error) {
		reportToolProgress(ctx, req, 0, 100, "Compiling Go WASM (GOOS=js GOARCH=wasm)...")

		done := make(chan struct{})
		defer close(done)
		if req != nil && req.Session != nil && req.Params != nil && req.Params.GetProgressToken() != nil {
			go func() {
				ticker := time.NewTicker(2 * time.Second)
				defer ticker.Stop()
				step := 10.0
				for {
					select {
					case <-done:
						return
					case <-ctx.Done():
						return
					case <-ticker.C:
						if step < 90 {
							step += 10
						}
						reportToolProgress(ctx, req, step, 100, "Compiling Go WASM...")
					}
				}
			}()
		}

		res, err := svc.CompileGoWasm(ctx, in.Workspace, in.Pkg)
		if err != nil {
			return nil, playtest.BuildResult{}, err
		}
		if res.OK {
			reportToolProgress(ctx, req, 100, 100, "WASM build ready")
		} else {
			reportToolProgress(ctx, req, 100, 100, "WASM compilation failed")
		}
		return nil, res, nil
	}
}

func makePlaytestSetPreferencesHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestSetPreferencesInput, playtest.PersistedStateView] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in PlaytestSetPreferencesInput) (*mcp.CallToolResult, playtest.PersistedStateView, error) {
		st, err := svc.UpdatePreferences(in.Muted, in.DvrDurationSec, in.Theme)
		if err != nil {
			return nil, playtest.PersistedStateView{}, err
		}
		return nil, st.Sanitized(), nil
	}
}

func buildAppSettingsOutput(envStatus playtest.EnvStatus) AppSettingsOutput {
	backend := strings.TrimSpace(envStatus.GenAIBackendID)
	if backend == "" {
		backend = "none"
	}
	return AppSettingsOutput{
		EnvPath:   envStatus.GenAIEnvPath,
		EnvExists: envStatus.GenAIEnvExists,
		Auth: AppAuthStatus{
			Configured: envStatus.GenAIConfigured,
			Backend:    backend,
			Source:     envStatus.GenAISource,
			Project:    envStatus.GenAIProject,
			Location:   envStatus.GenAILocation,
			Detail:     envStatus.GenAIDetail,
		},
		GoToolchain: envStatus.GoToolchain,
		WasmReady:   envStatus.WasmReady,
	}
}

func makeAppGetSettingsHandler(svc *playtest.Service) mcp.ToolHandlerFor[AppGetSettingsInput, AppSettingsOutput] {
	return func(ctx context.Context, req *mcp.CallToolRequest, _ AppGetSettingsInput) (*mcp.CallToolResult, AppSettingsOutput, error) {
		if !clientAdvertisesMCPUI(req) {
			return nil, AppSettingsOutput{}, fmt.Errorf("app_get_settings requires an MCP Apps UI host advertising io.modelcontextprotocol/ui")
		}
		return nil, buildAppSettingsOutput(svc.GetEnvStatus(ctx, false)), nil
	}
}

func makeAppConfigureEnterpriseAuthHandler(svc *playtest.Service) mcp.ToolHandlerFor[AppConfigureEnterpriseAuthInput, AppSettingsOutput] {
	return func(ctx context.Context, req *mcp.CallToolRequest, in AppConfigureEnterpriseAuthInput) (*mcp.CallToolResult, AppSettingsOutput, error) {
		if !clientAdvertisesMCPUI(req) {
			return nil, AppSettingsOutput{}, fmt.Errorf("app_configure_enterprise_auth requires an MCP Apps UI host advertising io.modelcontextprotocol/ui")
		}
		project := strings.TrimSpace(in.Project)
		if project == "" {
			return nil, AppSettingsOutput{}, fmt.Errorf("Google Cloud Project ID is required")
		}
		location := strings.TrimSpace(in.Location)
		if location == "" {
			location = "global"
		}
		envPath := svc.EnvFilePath()
		if err := media.WriteEnterpriseEnv(envPath, project, location); err != nil {
			return nil, AppSettingsOutput{}, err
		}
		if err := media.ReloadDotEnv(envPath); err != nil {
			return nil, AppSettingsOutput{}, fmt.Errorf("reload credentials: %s", media.RedactSecrets(err.Error()))
		}
		return nil, buildAppSettingsOutput(svc.GetEnvStatus(ctx, true)), nil
	}
}

func makeAppRefreshAuthHandler(svc *playtest.Service, probe func(ctx context.Context, opts media.AuthOptions) error) mcp.ToolHandlerFor[AppRefreshAuthInput, AppSettingsOutput] {
	return func(ctx context.Context, req *mcp.CallToolRequest, in AppRefreshAuthInput) (*mcp.CallToolResult, AppSettingsOutput, error) {
		if !clientAdvertisesMCPUI(req) {
			return nil, AppSettingsOutput{}, fmt.Errorf("app_refresh_auth requires an MCP Apps UI host advertising io.modelcontextprotocol/ui")
		}
		envPath := svc.EnvFilePath()
		info, statErr := os.Stat(envPath)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				return nil, AppSettingsOutput{}, fmt.Errorf("credentials file %q does not exist yet; save your settings or create the file first", envPath)
			}
			return nil, AppSettingsOutput{}, fmt.Errorf("inspect credentials file %q: %w", envPath, statErr)
		}
		if info.IsDir() {
			return nil, AppSettingsOutput{}, fmt.Errorf("credentials path %q is a directory", envPath)
		}

		if err := media.ReloadDotEnv(envPath); err != nil {
			return nil, AppSettingsOutput{}, fmt.Errorf("reload credentials: %s", media.RedactSecrets(err.Error()))
		}
		if _, err := svc.ReloadState(); err != nil {
			return nil, AppSettingsOutput{}, err
		}
		out := buildAppSettingsOutput(svc.GetEnvStatus(ctx, true))

		if expected := strings.TrimSpace(in.ExpectedBackend); expected != "" && out.Auth.Backend != expected {
			return nil, AppSettingsOutput{}, fmt.Errorf("expected backend %q, but loaded %q", expected, out.Auth.Backend)
		}
		if !out.Auth.Configured {
			detail := media.RedactSecrets(strings.TrimSpace(out.Auth.Detail))
			if detail == "" {
				detail = "AI credentials are not configured"
			}
			return nil, AppSettingsOutput{}, errors.New(detail)
		}

		probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		if err := probe(probeCtx, media.AuthOptions{
			EnvFilePath: envPath,
			Enterprise:  out.Auth.Backend == "gemini_enterprise",
		}); err != nil {
			return nil, AppSettingsOutput{}, fmt.Errorf("AI credential test failed: %s", media.RedactSecrets(err.Error()))
		}
		return nil, out, nil
	}
}

func makePlaytestSpriteLoadHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestSpriteLoadInput, playtest.SpriteSheetData] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in PlaytestSpriteLoadInput) (*mcp.CallToolResult, playtest.SpriteSheetData, error) {
		res, err := svc.LoadSpriteSheet(in.Path)
		if err != nil {
			return nil, playtest.SpriteSheetData{}, err
		}
		return nil, res, nil
	}
}

func resolveActiveWorkspaceDir(svc *playtest.Service, rawWorkspace string) (string, error) {
	ws := strings.TrimSpace(rawWorkspace)
	if ws == "" {
		return "", fmt.Errorf("no workspace bound to this Game Studio view; connect this conversation's workspace first")
	}
	return svc.ValidateWorkspacePath(ws)
}

func stylePromptCue(style string) (cue string, frameSize int, isPixel bool) {
	if strings.EqualFold(strings.TrimSpace(style), "pixel-art") {
		return "Crisp 16-bit retro pixel art with sharp pixel clusters, clear silhouette, bright readable eyes, and cohesive limited color ramp", 64, true
	}
	return "Hand-drawn 2D HD arcade game art with clean linework, vibrant cel-shading, and crisp readable silhouette", 256, false
}

func actionMotionGuidance(action string, frames int) (string, int) {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "idle":
		return fmt.Sprintf("a smooth %d-frame looping side-view idle breathing cycle (Frame 1: relaxed neutral stance; Frame 2: gentle inhale with slight torso lift; Frame 3: peak breath with subtle cloth/hair sway; Frame 4: smooth exhale returning toward Frame 1)", frames), 140
	case "run", "walk":
		return fmt.Sprintf("a smooth %d-frame looping side-view running cycle progressing sequentially in motion order (Frame 1: right-foot forward contact; Frame 2: low squash passing stride; Frame 3: explosive push-off airborne extension; Frame 4: opposite-foot forward contact; Frame 5: opposite low passing stride; Frame 6: opposite push-off returning seamlessly to Frame 1)", frames), 90
	case "jump":
		return fmt.Sprintf("a continuous %d-frame side-view jump sequence (Frame 1: anticipation crouch; Frame 2: upward launch with body stretched; Frame 3: mid-air apex tuck; Frame 4: braced landing pose), keeping the character's lowest point aligned near the bottom of each cell", frames), 110
	case "attack":
		return fmt.Sprintf("a continuous %d-frame side-view combat attack arc (Frame 1: windup anticipation; Frame 2: forward lunge; Frame 3: peak strike extension; Frame 4: follow-through arc; Frame 5: crisp recovery back to guard stance)", frames), 80
	case "hit", "hurt":
		return fmt.Sprintf("a crisp %d-frame side-view hit-recoil sequence (Frame 1: impact flinch leaning back; Frame 2: peak stagger recoil; Frame 3: steady recovery stance)", frames), 95
	case "death":
		return fmt.Sprintf("a continuous %d-frame side-view defeat sequence (Frame 1: stagger backward; Frame 2: knees buckling; Frame 3: falling sideways; Frame 4: hitting the ground; Frame 5: resting flat on the bottom baseline)", frames), 120
	default:
		return fmt.Sprintf("a continuous %d-frame sequential side-view %s animation cycle progressing smoothly from pose 1 to pose %d", frames, strings.TrimSpace(action), frames), 100
	}
}

func chromaKeyLabel(hex string) string {
	switch strings.ToUpper(strings.TrimSpace(hex)) {
	case "#00FF00":
		return "solid flat pure neon green (#00FF00)"
	case "#0000FF":
		return "solid flat pure blue (#0000FF)"
	default:
		return "solid flat pure bright magenta (#FF00FF)"
	}
}

func cascadeChromaToTransparent(svc *playtest.Service, chromaPngPath, outPngPath, outJsonPath, actionSlug, chromaKey string, cols, rows, frameSize, durationMs int, isPixel bool) (playtest.SpriteSheetData, error) {
	if durationMs <= 0 {
		durationMs = 100
	}
	_, err := sprite.Normalize(sprite.NormalizeOptionsInput{
		Inputs: []sprite.NormalizeStripInput{
			{
				Path:       chromaPngPath,
				Cols:       cols,
				Rows:       rows,
				Tag:        actionSlug,
				DurationMs: durationMs,
				Loop:       "forward",
			},
		},
		FrameWidth:     frameSize,
		FrameHeight:    frameSize,
		ChromaKey:      chromaKey,
		AlphaThreshold: 8,
		HasAlphaThresh: true,
		PixelArt:       isPixel,
		Center:         true,
		Ground:         true,
		Pad:            2,
		HasPad:         true,
		DurationMs:     durationMs,
		OutPngPath:     outPngPath,
		OutJsonPath:    outJsonPath,
	})
	if err != nil {
		return playtest.SpriteSheetData{}, fmt.Errorf("cascade chroma sheet %q to transparent sprite: %w", chromaPngPath, err)
	}
	return svc.LoadSpriteSheet(outPngPath)
}

func makePlaytestSpriteGenerateRefHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestSpriteGenerateRefInput, PlaytestSpriteGenerateRefOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in PlaytestSpriteGenerateRefInput) (*mcp.CallToolResult, PlaytestSpriteGenerateRefOutput, error) {
		ws, err := resolveActiveWorkspaceDir(svc, in.Workspace)
		if err != nil {
			return nil, PlaytestSpriteGenerateRefOutput{}, err
		}
		desc := strings.TrimSpace(in.Prompt)
		srcImg := strings.TrimSpace(in.SourceImagePath)
		if desc == "" && srcImg == "" {
			return nil, PlaytestSpriteGenerateRefOutput{}, fmt.Errorf("describe the character or import a source image before generating a reference sheet")
		}
		charSlug := playtest.SanitizeCharacterSlug(in.CharacterName, "hero")
		styleCue, _, _ := stylePromptCue(in.Style)

		// Pass the built-in 1920x1080 turnaround template as a geometry-only layout guide so
		// Nano Banana 3 aligns Front, Right Side Profile, 3/4 View, Back, and Color Swatches cleanly.
		tmpDir, err := os.MkdirTemp(svc.DataDir(), "ref-template-*")
		if err != nil {
			return nil, PlaytestSpriteGenerateRefOutput{}, err
		}
		defer func() { _ = os.RemoveAll(tmpDir) }()
		tplPath := filepath.Join(tmpDir, "character_reference_template.png")
		if err := os.WriteFile(tplPath, playtest.CharacterReferenceTemplatePNG(), 0o644); err != nil {
			return nil, PlaytestSpriteGenerateRefOutput{}, err
		}

		inputImages := []string{tplPath}
		var fullPrompt string
		if srcImg != "" {
			safeSrc, srcErr := pathjail.ValidatePath(srcImg, "")
			if srcErr != nil {
				return nil, PlaytestSpriteGenerateRefOutput{}, fmt.Errorf("sourceImagePath %q: %w", srcImg, srcErr)
			}
			inputImages = append(inputImages, safeSrc)
			instruction := desc
			if instruction == "" {
				instruction = "convert the character from Image 2 into a clean standardized 4-view turnaround sheet"
			}
			fullPrompt = fmt.Sprintf(
				"Image 1 is a GEOMETRY-ONLY layout template showing 4 aligned full-body turnaround panels (Front, Right-Facing Side Profile, 3/4 View, and Back) with horizontal head/shoulder/waist/foot guidelines and a bottom Color Palette bar. Image 2 is the source character reference art or multi-form design sheet. Convert and normalize the character from Image 2 into Image 1's exact standardized turnaround format following this instruction: %s. Render ONLY the requested character/form cleanly inside Image 1's 4 aligned slots (strictly facing RIGHT in the Side Profile panel so it is ready for side-scrolling animation). %s. Faithfully preserve the character's identity, face, hair/fur, eyes, outfit, wings, halo, and exact colors from Image 2, keep head height, torso size, and foot baseline strictly identical across all 4 views, fill the 6 bottom swatches with the character's main colors, and replace all guide lines, template labels, and original sheet layout elements with a clean neutral studio background. Do not draw an animation grid, extra forms, or text labels.",
				instruction,
				styleCue,
			)
		} else {
			fullPrompt = fmt.Sprintf(
				"Image 1 is a GEOMETRY-ONLY layout template showing 4 aligned full-body turnaround panels (Front, Right-Facing Side Profile, 3/4 View, and Back) with horizontal head/shoulder/waist/foot guidelines and a bottom Color Palette bar. Create a 2D game character reference sheet of %s following Image 1's exact 4-view alignment and proportion guides. %s. Keep the character's head height, torso size, and foot baseline strictly identical across all 4 views, fill the 6 bottom swatches with the character's main colors, and replace all guide lines and template borders with a clean neutral studio background. Do not draw an animation grid or extra text labels.",
				desc,
				styleCue,
			)
		}

		outPath := filepath.Join(ws, "assets", "raw", charSlug, "reference.png")
		rep, err := media.GenerateImage(ctx, media.ImageOptions{
			Prompt:        fullPrompt,
			Model:         "nano-banana-3",
			Resolution:    "2K",
			AspectRatio:   "16:9",
			Background:    "opaque",
			ThinkingLevel: "high",
			InputImages:   inputImages,
			OutPath:       outPath,
			BaseDir:       ws,
			Auth:          mcpAuthOptions(svc, false),
		})
		if err != nil {
			return nil, PlaytestSpriteGenerateRefOutput{}, err
		}

		return nil, PlaytestSpriteGenerateRefOutput{
			CharacterName: charSlug,
			RefPath:       rep.OutPath,
			ImageURL:      svc.SpriteImageURL(rep.OutPath),
			Width:         rep.Width,
			Height:        rep.Height,
		}, nil
	}
}

func makePlaytestSpriteMaskEditHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestSpriteMaskEditInput, PlaytestSpriteGenerateActionOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in PlaytestSpriteMaskEditInput) (*mcp.CallToolResult, PlaytestSpriteGenerateActionOutput, error) {
		prompt := strings.TrimSpace(in.Prompt)
		if prompt == "" {
			return nil, PlaytestSpriteGenerateActionOutput{}, fmt.Errorf("describe what to fix inside the painted area")
		}
		safeChroma, err := pathjail.ValidatePath(strings.TrimSpace(in.ChromaPngPath), "")
		if err != nil {
			return nil, PlaytestSpriteGenerateActionOutput{}, err
		}
		cols := max(1, in.Cols)
		rows := max(1, in.Rows)

		tmpDir, err := os.MkdirTemp(svc.DataDir(), "sprite-mask-edit-*")
		if err != nil {
			return nil, PlaytestSpriteGenerateActionOutput{}, err
		}
		defer func() { _ = os.RemoveAll(tmpDir) }()

		// Layer 2 full-sheet binary mask edit: Nano Banana 3 sees all neighboring frames locked in black!
		preparedBase, fullMaskPath, cellRect, _, err := svc.BuildFullSheetBinaryMask(safeChroma, cols, rows, in.FrameIndex, in.MaskPngBase64, tmpDir)
		if err != nil {
			return nil, PlaytestSpriteGenerateActionOutput{}, err
		}

		chromaKey := strings.ToUpper(strings.TrimSpace(in.ChromaKey))
		if chromaKey == "" {
			chromaKey = playtest.DetectChromaKeyForFile(safeChroma)
		}

		var refInputs []string
		if ref := strings.TrimSpace(in.RefPath); ref != "" {
			refInputs = []string{ref}
		}

		bgDesc := "the flat solid background color"
		if chromaKey != "" {
			bgDesc = chromaKeyLabel(chromaKey)
		}

		editOut := filepath.Join(tmpDir, "sheet_edited.png")
		editPrompt := fmt.Sprintf(
			"Edit ONLY the white masked region inside frame %d of this %dx%d sprite sheet: %s. Match the exact character size, proportions, line weight, shading, palette, and pose continuity of the neighboring unmasked frames, and preserve %s with crisp edges and zero drop shadow.",
			in.FrameIndex+1,
			cols,
			rows,
			prompt,
			bgDesc,
		)

		_, err = media.GenerateImage(ctx, media.ImageOptions{
			Prompt:        editPrompt,
			Model:         "nano-banana-3",
			Background:    "opaque",
			ThinkingLevel: "medium",
			BaseImage:     preparedBase,
			MaskImage:     fullMaskPath,
			InputImages:   refInputs,
			OutPath:       editOut,
			Auth:          mcpAuthOptions(svc, false),
		})
		if err != nil {
			return nil, PlaytestSpriteGenerateActionOutput{}, err
		}

		// Copy ONLY the edited cell back into Layer 2 so untouched frames stay bit-for-bit identical.
		if err := svc.SpliceChromaSheetCell(safeChroma, cellRect, editOut); err != nil {
			return nil, PlaytestSpriteGenerateActionOutput{}, err
		}

		// Cascade updated Layer 2 chroma sheet -> Layer 3 transparent animated sprite!
		actionSlug := playtest.SanitizeCharacterSlug(in.Action, "idle")
		outPng := strings.TrimSpace(in.OutPngPath)
		if outPng == "" {
			ws, wsErr := resolveActiveWorkspaceDir(svc, in.Workspace)
			if wsErr == nil {
				charSlug := playtest.SanitizeCharacterSlug(in.CharacterName, "hero")
				outPng = filepath.Join(ws, "assets", "raw", charSlug, fmt.Sprintf("%s.png", actionSlug))
			} else {
				outPng = strings.TrimSuffix(safeChroma, "_chroma.png") + ".png"
				if outPng == safeChroma {
					outPng = strings.TrimSuffix(safeChroma, filepath.Ext(safeChroma)) + "_sprite.png"
				}
			}
		}
		outJson := strings.TrimSuffix(outPng, filepath.Ext(outPng)) + ".json"
		_, frameSize, isPixel := stylePromptCue(in.Style)
		dur := in.DurationMs
		if dur <= 0 {
			_, dur = actionMotionGuidance(actionSlug, cols*rows)
		}

		loaded, err := cascadeChromaToTransparent(svc, safeChroma, outPng, outJson, actionSlug, chromaKey, cols, rows, frameSize, dur, isPixel)
		if err != nil {
			return nil, PlaytestSpriteGenerateActionOutput{}, err
		}
		gaitQC, qcErr := measureSpriteFileGaitQC(loaded.PngPath, loaded.FrameWidth, loaded.FrameHeight, 0)
		if qcErr != nil {
			return nil, PlaytestSpriteGenerateActionOutput{}, qcErr
		}

		return nil, PlaytestSpriteGenerateActionOutput{
			Action:         actionSlug,
			ChromaPngPath:  safeChroma,
			ChromaImageURL: svc.SpriteImageURL(safeChroma),
			ChromaKey:      chromaKey,
			Cols:           cols,
			Rows:           rows,
			Sprite:         loaded,
			GaitQC:         gaitQC,
		}, nil
	}
}

func makePlaytestSpritePackAtlasHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestSpritePackAtlasInput, PlaytestSpritePackAtlasOutput] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in PlaytestSpritePackAtlasInput) (*mcp.CallToolResult, PlaytestSpritePackAtlasOutput, error) {
		ws, err := resolveActiveWorkspaceDir(svc, in.Workspace)
		if err != nil {
			return nil, PlaytestSpritePackAtlasOutput{}, err
		}
		if len(in.Actions) == 0 {
			return nil, PlaytestSpritePackAtlasOutput{}, fmt.Errorf("generate at least one animation action before packing the Master Atlas")
		}

		charSlug := playtest.SanitizeCharacterSlug(in.CharacterName, "hero")
		_, defaultSize, isPixel := stylePromptCue(in.Style)
		frameSize := in.FrameSize
		if frameSize <= 0 {
			frameSize = defaultSize
		}

		tmpDir, err := os.MkdirTemp(svc.DataDir(), "sprite-pack-*")
		if err != nil {
			return nil, PlaytestSpritePackAtlasOutput{}, err
		}
		defer func() { _ = os.RemoveAll(tmpDir) }()

		chromaKey := strings.ToUpper(strings.TrimSpace(in.ChromaKey))
		inputs := make([]sprite.NormalizeStripInput, 0, len(in.Actions))
		for i, act := range in.Actions {
			cols := max(1, act.Cols)
			rows := max(1, act.Rows)
			srcPath := strings.TrimSpace(act.Path)
			if chromaKey == "" {
				if k := strings.ToUpper(strings.TrimSpace(act.ChromaKey)); k != "" {
					chromaKey = k
				} else if detected := playtest.DetectChromaKeyForFile(srcPath); detected != "" {
					chromaKey = detected
				}
			}
			if len(act.ExcludedFrames) > 0 {
				compactPath := filepath.Join(tmpDir, fmt.Sprintf("strip_%02d.png", i))
				keptCols, compErr := playtest.CompactStripExcludingFrames(srcPath, cols, rows, act.ExcludedFrames, compactPath)
				if compErr != nil {
					return nil, PlaytestSpritePackAtlasOutput{}, compErr
				}
				srcPath = compactPath
				cols = keptCols
				rows = 1
			}
			dur := act.DurationMs
			if dur <= 0 {
				dur = 100
			}
			loop := strings.TrimSpace(act.Loop)
			if loop == "" {
				loop = "forward"
			}
			inputs = append(inputs, sprite.NormalizeStripInput{
				Path:       srcPath,
				Cols:       cols,
				Rows:       rows,
				Tag:        playtest.SanitizeCharacterSlug(act.Tag, fmt.Sprintf("anim_%d", i+1)),
				DurationMs: dur,
				Loop:       loop,
			})
		}

		atlasPng := filepath.Join(ws, "internal", "assets", charSlug+".png")
		atlasJson := filepath.Join(ws, "internal", "assets", charSlug+".json")
		qaPreview := filepath.Join(ws, "assets", "raw", charSlug, charSlug+"_qa.png")

		rep, err := sprite.Normalize(sprite.NormalizeOptionsInput{
			Inputs:         inputs,
			FrameWidth:     frameSize,
			FrameHeight:    frameSize,
			ChromaKey:      chromaKey,
			AlphaThreshold: 8,
			HasAlphaThresh: true,
			PixelArt:       isPixel,
			Center:         true,
			Ground:         true,
			Pad:            2,
			HasPad:         true,
			OutPngPath:     atlasPng,
			OutJsonPath:    atlasJson,
			OutPreviewPath: qaPreview,
		})
		if err != nil {
			return nil, PlaytestSpritePackAtlasOutput{}, err
		}

		loaded, err := svc.LoadSpriteSheet(atlasPng)
		if err != nil {
			return nil, PlaytestSpritePackAtlasOutput{}, err
		}
		gaitQC, qcErr := measureSpriteFileGaitQC(loaded.PngPath, loaded.FrameWidth, loaded.FrameHeight, 0)
		if qcErr != nil {
			return nil, PlaytestSpritePackAtlasOutput{}, qcErr
		}

		return nil, PlaytestSpritePackAtlasOutput{
			AtlasPngPath:  atlasPng,
			AtlasJsonPath: atlasJson,
			Sprite:        loaded,
			Report:        rep,
			GaitQC:        gaitQC,
		}, nil
	}
}

func measureSpriteFileGaitQC(pngPath string, frameW, frameH int, headRatio float64) (*sprite.GaitQCReport, error) {
	if strings.TrimSpace(pngPath) == "" || frameW <= 0 || frameH <= 0 {
		return nil, nil
	}
	f, err := os.Open(pngPath)
	if err != nil {
		return nil, fmt.Errorf("open sprite sheet for Gait QC %q: %w", pngPath, err)
	}
	img, _, decErr := image.Decode(f)
	_ = f.Close()
	if decErr != nil {
		return nil, fmt.Errorf("decode sprite sheet for Gait QC %q: %w", pngPath, decErr)
	}
	qc, err := sprite.MeasureGaitQC(img, frameW, frameH, headRatio)
	if err != nil {
		return nil, fmt.Errorf("measure Gait QC on %q: %w", pngPath, err)
	}
	return &qc, nil
}

func makePlaytestPixelProcessHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestPixelProcessInput, PlaytestPixelProcessOutput] {
	baseHandler := makePixelProcessHandler(svc)
	return func(ctx context.Context, req *mcp.CallToolRequest, in PlaytestPixelProcessInput) (*mcp.CallToolResult, PlaytestPixelProcessOutput, error) {
		if strings.TrimSpace(in.FilePath) == "" {
			return nil, PlaytestPixelProcessOutput{}, fmt.Errorf("filePath is required for playtest_pixel_process")
		}
		var baseDir string
		if strings.TrimSpace(in.Workspace) != "" {
			ws, err := resolveActiveWorkspaceDir(svc, in.Workspace)
			if err != nil {
				return nil, PlaytestPixelProcessOutput{}, err
			}
			baseDir = ws
		}

		safeIn, err := pathjail.ValidatePath(in.FilePath, baseDir)
		if err != nil {
			return nil, PlaytestPixelProcessOutput{}, fmt.Errorf("invalid filePath: %w", err)
		}

		outPng := strings.TrimSpace(in.OutPngPath)
		if outPng == "" {
			if baseDir != "" {
				charSlug := playtest.SanitizeCharacterSlug(in.CharacterName, "hero")
				actionSlug := playtest.SanitizeCharacterSlug(in.Action, "idle")
				outPng = filepath.Join(baseDir, "assets", "raw", charSlug, fmt.Sprintf("%s.png", actionSlug))
			} else {
				ext := filepath.Ext(safeIn)
				outPng = strings.TrimSuffix(safeIn, ext) + "_pixel.png"
			}
		}
		outJson := strings.TrimSpace(in.OutJsonPath)
		if outJson == "" {
			ext := filepath.Ext(outPng)
			outJson = strings.TrimSuffix(outPng, ext) + ".json"
		}

		slotCols := in.SlotCols
		if slotCols <= 0 {
			slotCols = 1
		}
		slotRows := in.SlotRows
		if slotRows <= 0 {
			slotRows = 1
		}

		extractFlag := in.TargetCellW > 0 || in.TargetCellH > 0 || slotCols > 1 || slotRows > 1
		_, pxOut, err := baseHandler(ctx, req, PixelProcessInput{
			FilePath:        safeIn,
			BaseDir:         baseDir,
			Extract:         &extractFlag,
			SlotCols:        slotCols,
			SlotRows:        slotRows,
			TargetCellW:     in.TargetCellW,
			TargetCellH:     in.TargetCellH,
			ChromaKey:       in.ChromaKey,
			RGB333:          in.RGB333,
			Dither:          in.Dither,
			MaxColors:       in.MaxColors,
			FrameDurationMs: in.DurationMs,
			OutPngPath:      outPng,
			OutJsonPath:     outJson,
		})
		if err != nil {
			return nil, PlaytestPixelProcessOutput{}, err
		}

		cellW := pxOut.Width / max(1, pxOut.SlotCols)
		cellH := pxOut.Height / max(1, pxOut.SlotRows)

		var gaitQC *sprite.GaitQCReport
		var stabRes *sprite.StabilizeResult

		if cellW > 0 && cellH > 0 {
			f, openErr := os.Open(pxOut.OutPngPath)
			if openErr != nil {
				return nil, PlaytestPixelProcessOutput{}, fmt.Errorf("open processed pixel PNG: %w", openErr)
			}
			img, _, decErr := image.Decode(f)
			_ = f.Close()
			if decErr != nil {
				return nil, PlaytestPixelProcessOutput{}, fmt.Errorf("decode processed pixel PNG: %w", decErr)
			}
			if in.Stabilize {
				stabImg, res, sErr := sprite.StabilizeStrip(img, cellW, cellH, sprite.StabilizeOptions{})
				if sErr != nil {
					return nil, PlaytestPixelProcessOutput{}, fmt.Errorf("stabilize processed strip: %w", sErr)
				}
				nrgba, convErr := pixel.ToNRGBA(stabImg)
				if convErr != nil {
					return nil, PlaytestPixelProcessOutput{}, convErr
				}
				if wErr := pixel.WritePNG(pxOut.OutPngPath, nrgba); wErr != nil {
					return nil, PlaytestPixelProcessOutput{}, wErr
				}
				stabRes = &res
				after := res.AfterQC
				gaitQC = &after
			} else {
				qc, qErr := sprite.MeasureGaitQC(img, cellW, cellH, 0)
				if qErr != nil {
					return nil, PlaytestPixelProcessOutput{}, fmt.Errorf("measure gait QC on processed strip: %w", qErr)
				}
				gaitQC = &qc
			}
		}

		loaded, err := svc.LoadSpriteSheet(pxOut.OutPngPath)
		if err != nil {
			return nil, PlaytestPixelProcessOutput{}, err
		}

		return nil, PlaytestPixelProcessOutput{
			Result:          pxOut,
			Sprite:          loaded,
			GaitQC:          gaitQC,
			StabilizeResult: stabRes,
		}, nil
	}
}
