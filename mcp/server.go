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
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/danicat/game-studio/mcp/media"
	"github.com/danicat/game-studio/mcp/pathjail"
	"github.com/danicat/game-studio/mcp/pixel"
	"github.com/danicat/game-studio/mcp/playtest"
	"github.com/danicat/game-studio/mcp/sprite"
	"github.com/danicat/mcp-app-kit/auth"
	"github.com/danicat/mcp-app-kit/auth/gemini"
	"github.com/danicat/mcp-app-kit/bind"
	"github.com/danicat/mcp-app-kit/mcpui"
	"github.com/danicat/mcp-app-kit/pathguard"
	"github.com/danicat/mcp-app-kit/settings"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	playtestAppURI         = "ui://playtest/app.html"
	playtestCapturePattern = "playtest://captures/{captureId}/{filename}"
)

var version = "0.12.0"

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

// OpenPlaytestInput defines optional arguments for opening or updating the Playtest UI pane.
type OpenPlaytestInput struct {
	Workspace string `json:"workspace,omitempty" jsonschema:"Optional Go Ebitengine project workspace directory path or file:// URI"`
	Pkg       string `json:"pkg,omitempty" jsonschema:"Optional relative Go main package path inside workspace (such as . or ./cmd/game)"`
	AutoBuild bool   `json:"autoBuild,omitempty" jsonschema:"Compile and launch the game automatically when opening the Playtest view"`
	BindToken string `json:"bind_token,omitempty" jsonschema:"Optional single-use workspace-binding token provided by a [Game Studio · Connect Workspace] message"`
	BindError string `json:"bind_error,omitempty" jsonschema:"Optional plain-English rejection reason when replying to [Game Studio · Connect Workspace] with no active workspace attached"`
}

// OpenPlaytestOutput provides non-secret initial Playtest state to the MCP App iframe.
// Loopback upload tokens are never returned here so they never enter model trajectories;
// the iframe fetches them via the app-only playtest_get_state tool (gated on io.modelcontextprotocol/ui).
type OpenPlaytestOutput struct {
	Workspace               string                     `json:"workspace"`
	NeedsWorkspace          bool                       `json:"needsWorkspace,omitempty"`
	BindError               string                     `json:"bindError,omitempty"`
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
	TwoTierSettings         *settings.Snapshot         `json:"twoTierSettings,omitempty"`
}

// PlaytestAwaitBindInput defines arguments for the app-only playtest_await_bind tool.
type PlaytestAwaitBindInput struct {
	BindToken string `json:"bind_token" jsonschema:"Single-use workspace-binding token generated by the requesting Game Studio tab"`
	TimeoutMs int    `json:"timeout_ms,omitempty" jsonschema:"Optional wait duration in milliseconds (clamped to server max wait)"`
}

// PlaytestAwaitBindOutput returns whether open_playtest fulfilled or explicitly rejected the matching
// single-use bind_token, along with the resolved OpenPlaytestOutput payload when bound.
type PlaytestAwaitBindOutput struct {
	Bound    bool   `json:"bound"`
	Rejected bool   `json:"rejected,omitempty"`
	Reason   string `json:"reason,omitempty"`
	OpenPlaytestOutput
}

// PlaytestGetStateInput defines arguments for the app-only playtest_get_state tool.
type PlaytestGetStateInput struct {
	Workspace string `json:"workspace,omitempty" jsonschema:"Optional explicit bound Go project workspace path to inspect"`
	Pkg       string `json:"pkg,omitempty" jsonschema:"Optional explicit relative Go main package path inside workspace"`
}

// PlaytestStateOutput delivers current Playtest state, MCP configuration (non-secret), settings diagnostics, and loopback capture upload credentials strictly to MCP Apps UI clients.
type PlaytestStateOutput struct {
	OpenPlaytestOutput
	CaptureUploadURL string               `json:"captureUploadUrl"`
	UploadToken      string               `json:"uploadToken"`
	Settings         auth.SettingsPayload `json:"settings"`
	GoToolchain      string               `json:"goToolchain"`
	WasmReady        bool                 `json:"wasmReady"`
}

// PlaytestBuildInput defines arguments for the app-only playtest_build tool.
type PlaytestBuildInput struct {
	Workspace string `json:"workspace" jsonschema:"Go project workspace directory path"`
	Pkg       string `json:"pkg,omitempty" jsonschema:"Optional relative Go main package path"`
	Preview   bool   `json:"preview,omitempty" jsonschema:"When true, compile a local Go/Ebitengine game directory under $HOME in read-only preview mode"`
}

// PlaytestInspectWorkspaceInput defines arguments for the app-only playtest_inspect_workspace tool.
type PlaytestInspectWorkspaceInput struct {
	Workspace string `json:"workspace" jsonschema:"Local Go/Ebitengine game workspace directory path (e.g. ~/projects/mygame or absolute path)"`
	Pkg       string `json:"pkg,omitempty" jsonschema:"Optional relative Go main package path inside workspace"`
	Preview   bool   `json:"preview,omitempty" jsonschema:"When true, enforce $HOME read-only standalone preview validation via pathguard.ResolveStandaloneRead"`
}

// PlaytestInspectWorkspaceOutput summarizes a Go workspace inspected for bound execution or unbound read-only preview.
type PlaytestInspectWorkspaceOutput struct {
	playtest.WorkspaceInfo
	WorkspaceSpriteProjects []SpriteProjectListItem `json:"workspaceSpriteProjects,omitempty"`
	ReadOnlyPreview         bool                    `json:"readOnlyPreview,omitempty"`
}

// PlaytestGetSettingsInput defines arguments for the app-only playtest_get_settings tool.
type PlaytestGetSettingsInput struct {
	Workspace string `json:"workspace,omitempty" jsonschema:"Optional bound Go workspace directory path to include workspace-local setting overrides"`
}

// PlaytestSaveSettingsInput defines arguments for the app-only playtest_save_settings tool.
type PlaytestSaveSettingsInput struct {
	Scope          string         `json:"scope,omitempty" jsonschema:"Settings tier to write: global (default) or workspace"`
	Workspace      string         `json:"workspace,omitempty" jsonschema:"Bound Go workspace directory path (required when scope is workspace or resetting workspace overrides)"`
	Patch          map[string]any `json:"patch,omitempty" jsonschema:"Key-value preference patch to merge into the target tier (set a key to null to delete it)"`
	ResetKey       string         `json:"resetKey,omitempty" jsonschema:"Optional single key override to remove from workspace settings"`
	ResetWorkspace bool           `json:"resetWorkspace,omitempty" jsonschema:"When true, clear all workspace-local setting overrides"`
}

// PlaytestSaveLooseAssetInput defines arguments for the app-only playtest_save_loose_asset tool.
type PlaytestSaveLooseAssetInput struct {
	SourcePath       string `json:"sourcePath" jsonschema:"Source asset path inside the active workspace, scratch session, or plugin data dir (or special keyword \"ref-template\" for the built-in 1920x1080 character reference template PNG)"`
	DestinationPath  string `json:"destinationPath" jsonschema:"Destination file path under $HOME (e.g. ~/Downloads/hero.png, Downloads/hero.png, or an absolute path inside $HOME)"`
	Workspace        string `json:"workspace,omitempty" jsonschema:"Optional bound Go workspace directory path"`
	ScratchSessionID string `json:"scratchSessionId,omitempty" jsonschema:"Optional unbound scratch session ID"`
}

// PlaytestSaveLooseAssetOutput confirms a standalone file written safely under $HOME.
type PlaytestSaveLooseAssetOutput struct {
	SavedPath    string `json:"savedPath"`
	BytesWritten int    `json:"bytesWritten"`
}

// DirectoryListingEntry represents a single directory or file entry matching
// @danicat/mcp-app-kit-ui/file-picker's FilePickerDirectoryListing contract.
type DirectoryListingEntry struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	Kind       string `json:"kind"` // "directory" or "file"
	Size       int64  `json:"size,omitempty"`
	ModifiedAt string `json:"modifiedAt,omitempty"`
}

// PlaytestListDirectoryInput defines arguments for the app-only playtest_list_directory tool.
type PlaytestListDirectoryInput struct {
	DirPath      string `json:"dirPath,omitempty" jsonschema:"Optional directory path to list (defaults to bound workspace root or $HOME when unbound)"`
	Workspace    string `json:"workspace,omitempty" jsonschema:"Optional bound Go workspace directory path (lists under $HOME when omitted)"`
	IncludeFiles *bool  `json:"includeFiles,omitempty" jsonschema:"Include regular files in listing (default true; overridden to false when dirsOnly is true)"`
	DirsOnly     bool   `json:"dirsOnly,omitempty" jsonschema:"When true, list only subdirectories (for folder picker browsing)"`
}

// PlaytestListDirectoryOutput returns a confined directory listing for the shared file/folder picker.
type PlaytestListDirectoryOutput struct {
	CurrentDir string                  `json:"currentDir"`
	ParentDir  string                  `json:"parentDir,omitempty"`
	RootLabel  string                  `json:"rootLabel"`
	Entries    []DirectoryListingEntry `json:"entries"`
}

// PlaytestTestModelInput defines arguments for the app-only playtest_test_model tool.
type PlaytestTestModelInput struct {
	ModelID string `json:"modelId" jsonschema:"Gemini or Vertex AI model ID to test live with the currently configured credentials"`
}

// PlaytestWorkspaceInput defines arguments for the model-visible playtest_workspace tool.
type PlaytestWorkspaceInput struct {
	Action    string `json:"action" jsonschema:"Action to perform: inspect (discover runnable Go packages, git worktree, and sprite projects), build (compile a Go Ebitengine package to WebAssembly and return structured compiler diagnostics), or list_captures (list saved Playtest screenshot and DVR clip resources)"`
	Workspace string `json:"workspace,omitempty" jsonschema:"Go/Ebitengine game workspace directory path (required for inspect and build)"`
	Pkg       string `json:"pkg,omitempty" jsonschema:"Optional relative Go main package path inside workspace (e.g. . or ./cmd/game)"`
	Limit     int    `json:"limit,omitempty" jsonschema:"Optional maximum number of captures to return for list_captures (default 30, max 100)"`
}

// PlaytestWorkspaceBuildOutput returns structured Go WebAssembly build status without exposing internal loopback tokens.
type PlaytestWorkspaceBuildOutput struct {
	OK             bool   `json:"ok"`
	Status         int    `json:"status"`
	BuildID        string `json:"buildId,omitempty"`
	Workspace      string `json:"workspace"`
	Pkg            string `json:"pkg"`
	WasmBytes      int64  `json:"wasmBytes,omitempty"`
	DurationMs     int64  `json:"durationMs,omitempty"`
	Error          string `json:"error,omitempty"`
	CompilerOutput string `json:"compilerOutput,omitempty"`
	ExitCode       int    `json:"exitCode,omitempty"`
}

// PlaytestWorkspaceOutput returns structured workspace inspection, WASM build, or capture listing results.
type PlaytestWorkspaceOutput struct {
	Action                  string                        `json:"action"`
	Workspace               string                        `json:"workspace,omitempty"`
	Pkg                     string                        `json:"pkg,omitempty"`
	Packages                []string                      `json:"packages,omitempty"`
	HasGoMod                bool                          `json:"hasGoMod,omitempty"`
	Git                     *playtest.GitWorkspaceMeta    `json:"git,omitempty"`
	WorkspaceSpriteProjects []SpriteProjectListItem       `json:"workspaceSpriteProjects,omitempty"`
	Build                   *PlaytestWorkspaceBuildOutput `json:"build,omitempty"`
	Captures                []playtest.CaptureSummary     `json:"captures,omitempty"`
}

// GameStudioSettingsInput defines arguments for the model-visible game_studio_settings tool.
type GameStudioSettingsInput struct {
	Action         string         `json:"action" jsonschema:"Action to perform: get (load General and Workspace settings plus secret-free App AI readiness), update (persist non-secret settings to global or workspace tier), or reset_workspace (reset one key or all workspace overrides)"`
	Scope          string         `json:"scope,omitempty" jsonschema:"Settings tier for update: global (default) or workspace"`
	Workspace      string         `json:"workspace,omitempty" jsonschema:"Bound Go workspace directory path (optional for get; required when scope is workspace or action is reset_workspace)"`
	Key            string         `json:"key,omitempty" jsonschema:"Optional single setting key to reset when action is reset_workspace (omit to reset all workspace overrides)"`
	DefaultPkg     *string        `json:"defaultPkg,omitempty" jsonschema:"Default relative Go main package path (e.g. . or ./cmd/game)"`
	DvrDurationSec *int           `json:"dvrDurationSec,omitempty" jsonschema:"DVR replay buffer duration in seconds (5 to 120, default 30)"`
	Muted          *bool          `json:"muted,omitempty" jsonschema:"Start Playtest with audio muted"`
	Theme          *string        `json:"theme,omitempty" jsonschema:"UI theme preference: host, light, or dark"`
	ToolbarLayout  *string        `json:"toolbarLayout,omitempty" jsonschema:"Toolbar layout preference: wrap or scroll"`
	ImageModel     *string        `json:"imageModel,omitempty" jsonschema:"App AI image generation model ID (e.g. gemini-nano-banana-3)"`
	Patch          map[string]any `json:"patch,omitempty" jsonschema:"Optional key-value map of non-secret settings to merge (set a value to null to delete a key; secrets are rejected)"`
}

// GameStudioAuthReadiness reports secret-free App AI readiness for Host AI tool callers.
type GameStudioAuthReadiness struct {
	Configured bool   `json:"configured"`
	Backend    string `json:"backend"`
	Detail     string `json:"detail"`
}

// GameStudioSettingsOutput returns the resolved two-tier settings snapshot and secret-free App AI readiness.
type GameStudioSettingsOutput struct {
	Action         string                  `json:"action"`
	WorkspaceBound bool                    `json:"workspaceBound"`
	Global         map[string]any          `json:"global"`
	Workspace      map[string]any          `json:"workspace"`
	Effective      map[string]any          `json:"effective"`
	Overrides      []string                `json:"overrides,omitempty"`
	Auth           GameStudioAuthReadiness `json:"auth"`
}

// PlaytestSpriteGenerateRefInput generates or normalizes a Character Reference sheet with Nano Banana 3.
type PlaytestSpriteGenerateRefInput struct {
	Workspace        string `json:"workspace,omitempty" jsonschema:"Active Go workspace directory"`
	ScratchSessionID string `json:"scratchSessionId,omitempty" jsonschema:"Optional isolated scratch session ID when running App AI in unbound mode"`
	CharacterName    string `json:"characterName" jsonschema:"Short character slug (e.g. hero, knight, slime)"`
	Prompt           string `json:"prompt" jsonschema:"Character description (when generating from text) or conversion/normalization instruction (when sourceImagePath is provided, e.g. 'paprika in chibi form')"`
	SourceImagePath  string `json:"sourceImagePath,omitempty" jsonschema:"Optional imported source image/concept sheet to convert and normalize into the standardized 4-view right-facing turnaround template"`
	Style            string `json:"style,omitempty" jsonschema:"Art style preset: 2d-hd (default) or pixel-art"`
	Model            string `json:"model,omitempty" jsonschema:"Optional explicit image model ID override (defaults to effective imageModel setting)"`
}

// PlaytestSpriteGenerateRefOutput returns the generated Character Reference image metadata.
type PlaytestSpriteGenerateRefOutput struct {
	CharacterName    string `json:"characterName"`
	RefPath          string `json:"refPath"`
	ImageURL         string `json:"imageUrl"`
	Width            int    `json:"width"`
	Height           int    `json:"height"`
	ScratchSessionID string `json:"scratchSessionId,omitempty"`
}

// PlaytestSpriteGenerateActionOutput returns both the editable chroma-key sheet and the cascaded transparent sprite.
type PlaytestSpriteGenerateActionOutput struct {
	Action           string                   `json:"action"`
	Pipeline         string                   `json:"pipeline,omitempty"`
	AnchorPosePath   string                   `json:"anchorPosePath,omitempty"`
	VideoPath        string                   `json:"videoPath,omitempty"`
	SampledIndices   []int                    `json:"sampledIndices,omitempty"`
	ChromaPngPath    string                   `json:"chromaPngPath"`
	ChromaImageURL   string                   `json:"chromaImageUrl"`
	ChromaKey        string                   `json:"chromaKey"`
	Cols             int                      `json:"cols"`
	Rows             int                      `json:"rows"`
	Sprite           playtest.SpriteSheetData `json:"sprite"`
	GaitQC           *sprite.GaitQCReport     `json:"gait_qc,omitempty"`
	ScratchSessionID string                   `json:"scratchSessionId,omitempty"`
}

// PlaytestSpriteMaskEditInput runs a full-sheet Nano Banana 3 binary-mask edit directly on
// the opaque chroma-key sheet so neighboring frames preserve continuity, then cascades to the transparent sprite.
type PlaytestSpriteMaskEditInput struct {
	Workspace        string `json:"workspace,omitempty" jsonschema:"Active Go workspace directory"`
	ScratchSessionID string `json:"scratchSessionId,omitempty" jsonschema:"Optional isolated scratch session ID when running App AI in unbound mode"`
	CharacterName    string `json:"characterName,omitempty" jsonschema:"Character slug (e.g. hero)"`
	Action           string `json:"action,omitempty" jsonschema:"Animation action name (e.g. idle)"`
	ChromaPngPath    string `json:"chromaPngPath" jsonschema:"Path to the opaque chroma-key sheet PNG to edit"`
	OutPngPath       string `json:"outPngPath,omitempty" jsonschema:"Optional transparent sprite output PNG path"`
	Cols             int    `json:"cols" jsonschema:"Grid columns in the chroma sheet"`
	Rows             int    `json:"rows" jsonschema:"Grid rows in the chroma sheet"`
	ChromaKey        string `json:"chromaKey,omitempty" jsonschema:"Solid chroma-key hex color of the chroma sheet (e.g. #FF00FF)"`
	Style            string `json:"style,omitempty" jsonschema:"Art style preset: 2d-hd or pixel-art"`
	DurationMs       int    `json:"durationMs,omitempty" jsonschema:"Frame duration in ms for the cascaded sprite manifest"`
	FrameIndex       int    `json:"frameIndex" jsonschema:"0-based frame index to fix inside the chroma grid"`
	MaskPngBase64    string `json:"maskPngBase64" jsonschema:"Base64-encoded binary PNG mask for the selected cell (white=edit, black=preserve)"`
	Prompt           string `json:"prompt" jsonschema:"What to fix inside the painted mask region"`
	RefPath          string `json:"refPath,omitempty" jsonschema:"Optional character reference image path for identity consistency"`
	Model            string `json:"model,omitempty" jsonschema:"Optional explicit image model ID override (defaults to effective imageModel setting)"`
}

// PlaytestSpritePackActionSpec describes one chroma sheet to include in the unified Master Atlas.
type PlaytestSpritePackActionSpec struct {
	Path           string `json:"path" jsonschema:"Path to the chroma sheet PNG"`
	Cols           int    `json:"cols" jsonschema:"Columns in the chroma grid"`
	Rows           int    `json:"rows,omitempty" jsonschema:"Rows in the chroma grid (default 1)"`
	ChromaKey      string `json:"chromaKey,omitempty" jsonschema:"Optional chroma key hex color (e.g. #FF00FF)"`
	Tag            string `json:"tag" jsonschema:"Animation tag name"`
	DurationMs     int    `json:"durationMs,omitempty" jsonschema:"Frame duration in ms"`
	Loop           string `json:"loop,omitempty" jsonschema:"Loop direction (forward, reverse, pingpong)"`
	ExcludedFrames []int  `json:"excludedFrames,omitempty" jsonschema:"Optional 0-based frame indices to drop before packing"`
}

// PlaytestSpritePackAtlasInput packs all active chroma sheets into one uniform-scale Master Atlas.
type PlaytestSpritePackAtlasInput struct {
	Workspace        string                         `json:"workspace,omitempty" jsonschema:"Active Go workspace directory"`
	ScratchSessionID string                         `json:"scratchSessionId,omitempty" jsonschema:"Optional isolated scratch session ID when running App AI in unbound mode"`
	CharacterName    string                         `json:"characterName" jsonschema:"Character slug used for internal/assets/<character>.png and .json"`
	Style            string                         `json:"style,omitempty" jsonschema:"Art style preset: 2d-hd (default, 256px) or pixel-art (64px)"`
	ChromaKey        string                         `json:"chromaKey,omitempty" jsonschema:"Optional explicit chroma key hex color shared across action sheets"`
	FrameSize        int                            `json:"frameSize,omitempty" jsonschema:"Optional explicit square frame size override"`
	Actions          []PlaytestSpritePackActionSpec `json:"actions" jsonschema:"Ordered list of action sheets to cascade into the Master Atlas"`
}

// PlaytestSpritePackAtlasOutput returns the packed Master Atlas sprite data and QA report.
type PlaytestSpritePackAtlasOutput struct {
	AtlasPngPath     string                   `json:"atlasPngPath"`
	AtlasJsonPath    string                   `json:"atlasJsonPath"`
	Sprite           playtest.SpriteSheetData `json:"sprite"`
	Report           sprite.SynthReport       `json:"report"`
	GaitQC           *sprite.GaitQCReport     `json:"gait_qc,omitempty"`
	ScratchSessionID string                   `json:"scratchSessionId,omitempty"`
}

// PlaytestPixelProcessInput defines arguments for the app-only playtest_pixel_process wrapper.
type PlaytestPixelProcessInput struct {
	Workspace        string `json:"workspace,omitempty" jsonschema:"Active Go workspace directory"`
	ScratchSessionID string `json:"scratchSessionId,omitempty" jsonschema:"Optional isolated scratch session ID when running App AI in unbound mode"`
	CharacterName    string `json:"characterName,omitempty" jsonschema:"Character slug (e.g. hero)"`
	Action           string `json:"action,omitempty" jsonschema:"Action name (e.g. idle, run)"`
	FilePath         string `json:"filePath" jsonschema:"Source sprite strip PNG path"`
	OutPngPath       string `json:"outPngPath,omitempty" jsonschema:"Optional output 1:1 pixel PNG path"`
	OutJsonPath      string `json:"outJsonPath,omitempty" jsonschema:"Optional output Aseprite JSON manifest path"`
	SlotCols         int    `json:"slotCols,omitempty" jsonschema:"Grid column count"`
	SlotRows         int    `json:"slotRows,omitempty" jsonschema:"Grid row count"`
	TargetCellW      int    `json:"targetCellW,omitempty" jsonschema:"Target virtual pixel width per slot"`
	TargetCellH      int    `json:"targetCellH,omitempty" jsonschema:"Target virtual pixel height per slot"`
	ChromaKey        string `json:"chromaKey,omitempty" jsonschema:"Chroma key mode: auto, none, or #RRGGBB"`
	RGB333           bool   `json:"rgb333,omitempty" jsonschema:"Snap color channels to Mega Drive 3-bit RGB333 steps"`
	Dither           string `json:"dither,omitempty" jsonschema:"Ordered dithering mode: none, bayer2, or bayer4"`
	MaxColors        int    `json:"maxColors,omitempty" jsonschema:"Optional median-cut N-color budget"`
	DurationMs       int    `json:"durationMs,omitempty" jsonschema:"Frame duration in ms"`
	Stabilize        bool   `json:"stabilize,omitempty" jsonschema:"Run 2D core-band stabilization after pixel extraction"`
}

// PlaytestPixelProcessOutput returns pixel_process metrics, reloaded SpriteSheetData, and Gait QC report.
type PlaytestPixelProcessOutput struct {
	Result           PixelProcessOutput       `json:"result"`
	Sprite           playtest.SpriteSheetData `json:"sprite"`
	GaitQC           *sprite.GaitQCReport     `json:"gait_qc,omitempty"`
	StabilizeResult  *sprite.StabilizeResult  `json:"stabilize_result,omitempty"`
	ScratchSessionID string                   `json:"scratchSessionId,omitempty"`
}

// NewServer constructs the Game Studio MCP server and registers all audio, sprite, media, and Playtest MCP App tools/resources.
func NewServer(playtestSvc *playtest.Service) *mcp.Server {
	if playtestSvc == nil {
		panic("playtest.Service is required to construct Game Studio MCP server")
	}

	server := mcp.NewServer(&mcp.Implementation{
		Name:    "game-studio",
		Version: version,
	}, nil)

	modelOnlyMeta, err := mcpui.ToolMeta(mcpui.ToolMetaOptions{
		Visibility: []string{"model"},
	})
	if err != nil {
		panic(fmt.Sprintf("build modelOnlyMeta: %v", err))
	}
	modelAndAppMeta, err := mcpui.ToolMeta(mcpui.ToolMetaOptions{
		Visibility: []string{"model", "app"},
	})
	if err != nil {
		panic(fmt.Sprintf("build modelAndAppMeta: %v", err))
	}
	playtestEntryMeta, err := mcpui.ToolMeta(mcpui.ToolMetaOptions{
		ResourceURI: playtestAppURI,
		Visibility:  []string{"model", "app"},
		Entrypoints: []mcpui.Entrypoint{
			{
				Type:                 "aux_pane",
				Title:                "Game Studio",
				HideFloatingComposer: true,
			},
		},
	})
	if err != nil {
		panic(fmt.Sprintf("build playtestEntryMeta: %v", err))
	}

	if err := mcpui.AddUIResourceFunc(
		server,
		playtestAppURI,
		"Game Studio Playtest UI",
		func(_ context.Context) ([]byte, error) {
			htmlDoc, err := playtestSvc.AppHTML()
			if err != nil {
				return nil, err
			}
			return []byte(htmlDoc), nil
		},
		mcpui.ResourceMetaOptions{
			PrefersBorder: mcpui.Bool(false),
			CSP: &mcpui.CSPConfig{
				FrameDomains:   []string{playtestSvc.Origin()},
				ConnectDomains: []string{playtestSvc.Origin()},
			},
		},
	); err != nil {
		panic(fmt.Sprintf("register playtest UI resource: %v", err))
	}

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

	if scratchStore := playtestSvc.ScratchStore(); scratchStore != nil {
		if err := scratchStore.RegisterResourceTemplate(
			server,
			"Game Studio Scratch Asset",
			"Isolated ephemeral scratch asset generated in unbound App AI mode",
		); err != nil {
			panic(fmt.Sprintf("register scratch resource template: %v", err))
		}
	}

	mcp.AddTool(server, &mcp.Tool{
		Name:        "sprite_normalize",
		Description: "Normalize native-RGBA or chroma-key sprite sheets, clean low-alpha fringe, anchor torso/feet, optionally stabilize frames and run Gait QC, assemble auto-mirrored multi-direction sheets, stitch per-action strips, and export packed PNG, Aseprite JSON, .aseprite, preview, and GIF sheets",
		Meta:        modelOnlyMeta,
	}, handleSpriteNormalize)

	mcp.AddTool(server, &mcp.Tool{
		Name:        "pixel_process",
		Description: "Extract true 1x native-pitch pixel art from high-resolution virtual-pixel grids, apply chroma-key BFS and outline despill, quantize palettes (with optional Mega Drive RGB333 snap and outline-protected Bayer 2x2/4x4 dithering), bake CLUT palette-cycle strips and GIFs, and audit Pixel Craft QA metrics",
		Meta:        modelOnlyMeta,
	}, makePixelProcessHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "sprite_animate",
		Description: "Generate a smooth 2D character animation sprite sheet from a Character Reference using Nano Banana 3 (cached 1280x720 chroma anchor) + Gemini Omni 1.2 Flash (3s motion clip) with automatic best-stride slicing, opaque chroma sheet export, and normalized transparent PNG + Aseprite JSON",
		Meta:        modelOnlyMeta,
	}, makeSpriteAnimateHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "image_generate",
		Description: "Generate or edit 2D game sprites, tilesets, parallax layers, binary-masked edits, upscaled key art, and layered SVG UI using Google Gemini Nano Banana 3 (gemini-nano-banana-3)",
		Meta:        modelOnlyMeta,
	}, makeImageGenerateHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "open_playtest",
		Title:       "Game Studio",
		Description: "Open or update the Game Studio Ebitengine WebAssembly Playtest UI pane with optional project path and auto-build",
		Meta:        playtestEntryMeta,
	}, makeOpenPlaytestHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "playtest_workspace",
		Description: "Inspect a Go Ebitengine workspace (runnable packages, git worktree, sprite projects), compile a package to WebAssembly with structured compiler diagnostics, or list saved Playtest capture resources",
		Meta:        modelAndAppMeta,
	}, makePlaytestWorkspaceHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "game_studio_settings",
		Description: "Read, update, or reset non-secret Game Studio General and Workspace settings (defaultPkg, dvrDurationSec, muted, theme, toolbarLayout, imageModel) and inspect secret-free App AI readiness",
		Meta:        modelAndAppMeta,
	}, makeGameStudioSettingsHandler(playtestSvc))

	registerPlaytestPilotTools(server, playtestSvc, modelAndAppMeta)

	mcpui.AddAppTool(server, &mcp.Tool{
		Name:        "playtest_get_state",
		Description: "App-only: return current Playtest session state and loopback capture upload credentials",
	}, makePlaytestGetStateHandler(playtestSvc))

	mcpui.AddAppTool(server, &mcp.Tool{
		Name:        "playtest_await_bind",
		Description: "App-only: wait for open_playtest to fulfill a single-use bind_token for the requesting tab",
	}, makePlaytestAwaitBindHandler(playtestSvc))

	mcpui.AddAppTool(server, &mcp.Tool{
		Name:        "playtest_build",
		Description: "App-only: compile a Go Ebitengine workspace package to WASM for live Playtest execution",
	}, makePlaytestBuildHandler(playtestSvc))

	mcpui.AddAppTool(server, &mcp.Tool{
		Name:        "playtest_inspect_workspace",
		Description: "App-only: inspect a Go Ebitengine project workspace (bound or read-only preview under $HOME) and list runnable packages",
	}, makePlaytestInspectWorkspaceHandler(playtestSvc))

	mcpui.AddAppTool(server, &mcp.Tool{
		Name:        "playtest_get_settings",
		Description: "App-only: load the resolved two-tier preference snapshot (defaults <- global <- workspace)",
	}, makePlaytestGetSettingsHandler(playtestSvc))

	mcpui.AddAppTool(server, &mcp.Tool{
		Name:        "playtest_save_settings",
		Description: "App-only: persist preferences to the global or workspace tier, or reset workspace overrides",
	}, makePlaytestSaveSettingsHandler(playtestSvc))

	mcpui.AddAppTool(server, &mcp.Tool{
		Name:        "playtest_save_loose_asset",
		Description: "App-only: save a workspace, scratch, plugin data, or ref-template asset safely under $HOME via pathguard",
	}, makePlaytestSaveLooseAssetHandler(playtestSvc))

	mcpui.AddAppTool(server, &mcp.Tool{
		Name:        "playtest_list_directory",
		Description: "App-only: list directories and optional files strictly confined to the bound workspace or $HOME for the shared file/folder picker",
	}, makePlaytestListDirectoryHandler(playtestSvc))

	mcpui.AddAppTool(server, &mcp.Tool{
		Name:        "playtest_test_model",
		Description: "App-only: validate a Gemini or Vertex AI model ID and verify live accessibility with configured credentials (zero fallback)",
	}, makePlaytestTestModelHandler(playtestSvc))

	auth.RegisterAuthTools(server, playtestSvc.AuthStore())

	mcpui.AddAppTool(server, &mcp.Tool{
		Name:        "playtest_sprite_generate_ref",
		Description: "App-only: generate a Nano Banana 3 Character Reference turnaround sheet for the Sprite Studio",
	}, makePlaytestSpriteGenerateRefHandler(playtestSvc))

	mcpui.AddAppTool(server, &mcp.Tool{
		Name:        "playtest_sprite_mask_edit",
		Description: "App-only: apply a full-sheet Nano Banana 3 binary mask edit directly on the opaque chroma-key sheet and cascade automatically to the transparent sprite",
	}, makePlaytestSpriteMaskEditHandler(playtestSvc))

	mcpui.AddAppTool(server, &mcp.Tool{
		Name:        "playtest_sprite_generate_video",
		Description: "App-only: generate a 3s 720p Gemini Omni 1.2 Flash motion video reference for an action using a cached Nano Banana 3 chroma anchor pose",
	}, makePlaytestSpriteGenerateVideoHandler(playtestSvc))

	mcpui.AddAppTool(server, &mcp.Tool{
		Name:        "playtest_sprite_extract_action",
		Description: "App-only: extract a chosen number of frames from an Omni or imported motion video, pack an opaque chroma sheet, and cascade to a transparent sprite",
	}, makePlaytestSpriteExtractActionHandler(playtestSvc))

	mcpui.AddAppTool(server, &mcp.Tool{
		Name:        "playtest_sprite_export",
		Description: "App-only: export a Master Sprite Sheet or action sprite to native binary .aseprite, animated .gif, or PNG+JSON",
	}, makePlaytestSpriteExportHandler(playtestSvc))

	mcpui.AddAppTool(server, &mcp.Tool{
		Name:        "playtest_sprite_project_save",
		Description: "App-only: save the current Sprite Studio session (character reference, actions, prompts, videos, frame counts, and master sheet) to a .spriteproj.json project file",
	}, makePlaytestSpriteProjectSaveHandler(playtestSvc))

	mcpui.AddAppTool(server, &mcp.Tool{
		Name:        "playtest_sprite_project_load",
		Description: "App-only: open and hydrate a saved .spriteproj.json sprite project from disk or imported JSON text",
	}, makePlaytestSpriteProjectLoadHandler(playtestSvc))

	mcpui.AddAppTool(server, &mcp.Tool{
		Name:        "playtest_sprite_pack_atlas",
		Description: "App-only: cascade all active action chroma sheets into a single uniform-scale Master Atlas PNG and Aseprite JSON manifest",
	}, makePlaytestSpritePackAtlasHandler(playtestSvc))

	mcpui.AddAppTool(server, &mcp.Tool{
		Name:        "playtest_pixel_process",
		Description: "App-only: run native-pitch pixel extraction, optional Mega Drive RGB333 quantization and Bayer dithering, and Gait QC on a Sprite Studio action strip",
	}, makePlaytestPixelProcessHandler(playtestSvc))

	return server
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
	out := SpriteNormalizeOutput{
		SynthReport:     res.Report,
		GaitQC:          res.GaitQC,
		StabilizeResult: res.StabilizeResult,
		Directions:      res.Directions,
		MirroredFrom:    res.MirroredFrom,
	}
	summary := fmt.Sprintf("Normalized sprite (%dx%d, %d frames, %dx%d sheet)", out.Width, out.Height, out.TotalFrames, out.SheetWidth, out.SheetHeight)
	if out.PNGPath != "" {
		summary += fmt.Sprintf(" -> %s", out.PNGPath)
	}
	return mcpui.StructuredResult(summary, out)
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

func mcpAuthOptions(svc *playtest.Service, enterprise bool) media.AuthOptions {
	if svc == nil {
		return media.AuthOptions{Enterprise: enterprise}
	}
	return media.AuthOptions{
		Enterprise: enterprise,
		Store:      svc.AuthStore(),
	}
}

func makeImageGenerateHandler(svc *playtest.Service) mcp.ToolHandlerFor[ImageGenerateInput, media.ImageGenerateReport] {
	return func(ctx context.Context, req *mcp.CallToolRequest, in ImageGenerateInput) (*mcp.CallToolResult, media.ImageGenerateReport, error) {
		imgModel := strings.TrimSpace(in.Model)
		if imgModel == "" {
			imgModel = svc.EffectiveImageModel("")
		}
		reportToolProgress(ctx, req, 0, 2, fmt.Sprintf("Generating image (%s)...", imgModel))
		rep, err := media.GenerateImage(ctx, media.ImageOptions{
			Prompt:                in.Prompt,
			Model:                 imgModel,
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
		summary := fmt.Sprintf("Generated %dx%d image (%s, %d bytes) -> %s", rep.Width, rep.Height, rep.Model, rep.BytesWritten, rep.OutPath)
		if len(rep.OutPaths) > 1 {
			summary = fmt.Sprintf("Generated %d images (%s, primary %dx%d) -> %s", len(rep.OutPaths), rep.Model, rep.Width, rep.Height, rep.OutPath)
		}
		return mcpui.StructuredResult(summary, rep)
	}
}

func applyTwoTierSettingsToOutput(out *OpenPlaytestOutput, snap *settings.Snapshot) {
	if out == nil || snap == nil {
		return
	}
	out.TwoTierSettings = snap
	applyLayer := func(layer map[string]any) {
		if len(layer) == 0 {
			return
		}
		if v, ok := layer["muted"]; ok {
			if b, ok := v.(bool); ok {
				out.Muted = b
			}
		}
		if v, ok := layer["dvrDurationSec"]; ok {
			switch n := v.(type) {
			case float64:
				out.DvrDurationSec = playtest.ClampDvrDurationSec(int(n))
			case int:
				out.DvrDurationSec = playtest.ClampDvrDurationSec(n)
			}
		}
		if v, ok := layer["theme"]; ok {
			if str, ok := v.(string); ok {
				out.Theme = playtest.NormalizeTheme(str)
			}
		}
	}
	applyLayer(snap.Global)
	applyLayer(snap.Workspace)
}

func makeOpenPlaytestHandler(svc *playtest.Service) mcp.ToolHandlerFor[OpenPlaytestInput, OpenPlaytestOutput] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in OpenPlaytestInput) (*mcp.CallToolResult, OpenPlaytestOutput, error) {
		reqWS := strings.TrimSpace(in.Workspace)
		reqPkg := strings.TrimSpace(in.Pkg)
		bindToken := strings.TrimSpace(in.BindToken)
		bindErr := strings.TrimSpace(in.BindError)

		out := OpenPlaytestOutput{
			AutoBuild:      in.AutoBuild,
			DvrDurationSec: playtest.DefaultDvrDurationSec,
			Theme:          playtest.DefaultTheme,
			RunnerOrigin:   svc.Origin(),
		}

		if bindErr != "" {
			if bindToken != "" {
				_ = svc.FailBind(bindToken, bindErr)
			}
			out.NeedsWorkspace = true
			out.BindError = bindErr
			if snap, err := svc.LoadTwoTierSettings(""); err == nil {
				applyTwoTierSettingsToOutput(&out, snap)
			}
			summary := fmt.Sprintf("Opened Game Studio Playtest UI in unbound mode (%s).", bindErr)
			return mcpui.StructuredResult(summary, out)
		}

		if reqWS != "" {
			wsCandidate := reqWS
			if norm, normErr := playtest.NormalizeWorkspacePath(reqWS); normErr == nil {
				wsCandidate = norm
			}
			if err := mcpui.ValidateWorkspaceBinding(wsCandidate, svc.ScratchBaseDir()); err != nil {
				if bindToken != "" {
					_ = svc.FailBind(bindToken, err.Error())
				}
				return nil, OpenPlaytestOutput{}, err
			}
			info, err := svc.ResolveWorkspace(reqWS, reqPkg)
			if err != nil {
				if bindToken != "" {
					_ = svc.FailBind(bindToken, err.Error())
				}
				return nil, OpenPlaytestOutput{}, err
			}
			if err := mcpui.ValidateWorkspaceBinding(info.Workspace, svc.ScratchBaseDir()); err != nil {
				if bindToken != "" {
					_ = svc.FailBind(bindToken, err.Error())
				}
				return nil, OpenPlaytestOutput{}, err
			}
			out.Workspace = info.Workspace
			out.Pkg = info.Pkg
			out.Packages = info.Packages
			out.HasGoMod = info.HasGoMod
			out.Git = info.Git
			out.WorkspaceSpriteProjects = DiscoverWorkspaceSpriteProjects(svc, info.Workspace)
			if bindToken != "" {
				svc.FulfillBind(bindToken, playtest.BindResult{
					Workspace: info.Workspace,
					Pkg:       info.Pkg,
					AutoBuild: in.AutoBuild,
				})
			}
		}

		if out.Workspace == "" {
			out.NeedsWorkspace = true
		}

		if snap, err := svc.LoadTwoTierSettings(out.Workspace); err == nil {
			applyTwoTierSettingsToOutput(&out, snap)
		}

		summary := "Opened Game Studio Playtest UI (unbound; ask the agent to call open_playtest with this conversation's workspace path)."
		if out.Workspace != "" {
			if out.Git != nil && out.Git.IsWorktree {
				summary = fmt.Sprintf("Opened Game Studio Playtest UI for %s (%s, worktree %s).", out.Workspace, out.Pkg, out.Git.Branch)
			} else {
				summary = fmt.Sprintf("Opened Game Studio Playtest UI for %s (%s).", out.Workspace, out.Pkg)
			}
		}

		return mcpui.StructuredResult(summary, out)
	}
}

func buildPlaytestStateOutput(ctx context.Context, svc *playtest.Service, workspace, pkg string) PlaytestStateOutput {
	var authSettings auth.SettingsPayload
	if store := svc.AuthStore(); store != nil {
		authSettings = store.Settings()
	}
	goToolchain, wasmReady := svc.GoToolchainStatus(ctx)
	out := PlaytestStateOutput{
		OpenPlaytestOutput: OpenPlaytestOutput{
			DvrDurationSec: playtest.DefaultDvrDurationSec,
			Theme:          playtest.DefaultTheme,
			RunnerOrigin:   svc.Origin(),
		},
		CaptureUploadURL: svc.CaptureUploadURL(),
		UploadToken:      svc.Token(),
		Settings:         authSettings,
		GoToolchain:      goToolchain,
		WasmReady:        wasmReady,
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

	if snap, err := svc.LoadTwoTierSettings(out.Workspace); err == nil {
		applyTwoTierSettingsToOutput(&out.OpenPlaytestOutput, snap)
	}

	return out
}

func makePlaytestGetStateHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestGetStateInput, PlaytestStateOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in PlaytestGetStateInput) (*mcp.CallToolResult, PlaytestStateOutput, error) {
		return nil, buildPlaytestStateOutput(ctx, svc, in.Workspace, in.Pkg), nil
	}
}

func makePlaytestAwaitBindHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestAwaitBindInput, PlaytestAwaitBindOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in PlaytestAwaitBindInput) (*mcp.CallToolResult, PlaytestAwaitBindOutput, error) {
		wait := time.Duration(in.TimeoutMs) * time.Millisecond
		res, bound, err := svc.AwaitBind(ctx, in.BindToken, wait)
		if err != nil {
			if errors.Is(err, bind.ErrRejected) {
				reason := bind.DefaultRejectReason
				var rejErr *bind.RejectedError
				if errors.As(err, &rejErr) && strings.TrimSpace(rejErr.Reason) != "" {
					reason = rejErr.Reason
				}
				return nil, PlaytestAwaitBindOutput{
					Bound:    false,
					Rejected: true,
					Reason:   reason,
				}, nil
			}
			return nil, PlaytestAwaitBindOutput{}, err
		}
		if !bound || strings.TrimSpace(res.Workspace) == "" {
			return nil, PlaytestAwaitBindOutput{Bound: false}, nil
		}
		info, err := svc.ResolveWorkspace(res.Workspace, res.Pkg)
		if err != nil {
			return nil, PlaytestAwaitBindOutput{}, err
		}
		openOut := OpenPlaytestOutput{
			Workspace:               info.Workspace,
			Pkg:                     info.Pkg,
			Packages:                info.Packages,
			HasGoMod:                info.HasGoMod,
			Git:                     info.Git,
			WorkspaceSpriteProjects: DiscoverWorkspaceSpriteProjects(svc, info.Workspace),
			AutoBuild:               res.AutoBuild,
			DvrDurationSec:          playtest.DefaultDvrDurationSec,
			Theme:                   playtest.DefaultTheme,
			RunnerOrigin:            svc.Origin(),
		}
		if snap, sErr := svc.LoadTwoTierSettings(info.Workspace); sErr == nil {
			applyTwoTierSettingsToOutput(&openOut, snap)
		}
		return nil, PlaytestAwaitBindOutput{
			Bound:              true,
			OpenPlaytestOutput: openOut,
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

		var (
			res playtest.BuildResult
			err error
		)
		if in.Preview {
			res, err = svc.CompileGoWasmPreview(ctx, in.Workspace, in.Pkg)
		} else {
			res, err = svc.CompileGoWasm(ctx, in.Workspace, in.Pkg)
		}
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

func makePlaytestInspectWorkspaceHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestInspectWorkspaceInput, PlaytestInspectWorkspaceOutput] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in PlaytestInspectWorkspaceInput) (*mcp.CallToolResult, PlaytestInspectWorkspaceOutput, error) {
		var (
			info playtest.WorkspaceInfo
			err  error
		)
		if in.Preview {
			info, err = svc.ResolvePreviewWorkspace(in.Workspace, in.Pkg)
		} else {
			info, err = svc.ResolveWorkspace(in.Workspace, in.Pkg)
		}
		if err != nil {
			return nil, PlaytestInspectWorkspaceOutput{}, err
		}
		return nil, PlaytestInspectWorkspaceOutput{
			WorkspaceInfo:           info,
			WorkspaceSpriteProjects: DiscoverWorkspaceSpriteProjects(svc, info.Workspace),
			ReadOnlyPreview:         in.Preview,
		}, nil
	}
}

func makePlaytestGetSettingsHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestGetSettingsInput, settings.Snapshot] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in PlaytestGetSettingsInput) (*mcp.CallToolResult, settings.Snapshot, error) {
		snap, err := svc.LoadTwoTierSettings(in.Workspace)
		if err != nil {
			return nil, settings.Snapshot{}, err
		}
		return nil, *snap, nil
	}
}

func makePlaytestSaveSettingsHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestSaveSettingsInput, settings.Snapshot] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in PlaytestSaveSettingsInput) (*mcp.CallToolResult, settings.Snapshot, error) {
		var (
			snap *settings.Snapshot
			err  error
		)
		switch {
		case in.ResetWorkspace:
			snap, err = svc.ResetWorkspaceSettings(in.Workspace)
		case strings.TrimSpace(in.ResetKey) != "":
			snap, err = svc.ResetWorkspaceSettingsKey(in.Workspace, strings.TrimSpace(in.ResetKey))
		default:
			scope := settings.Scope(strings.ToLower(strings.TrimSpace(in.Scope)))
			if scope == "" {
				scope = settings.ScopeGlobal
			}
			if scope == settings.ScopeWorkspace && strings.TrimSpace(in.Workspace) == "" {
				return nil, settings.Snapshot{}, fmt.Errorf("workspace path is required when scope is \"workspace\"")
			}
			snap, err = svc.SaveTwoTierSettings(scope, in.Workspace, in.Patch)
		}
		if err != nil {
			return nil, settings.Snapshot{}, err
		}
		return nil, *snap, nil
	}
}

func makePlaytestSaveLooseAssetHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestSaveLooseAssetInput, PlaytestSaveLooseAssetOutput] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in PlaytestSaveLooseAssetInput) (*mcp.CallToolResult, PlaytestSaveLooseAssetOutput, error) {
		srcRaw := strings.TrimSpace(in.SourcePath)
		if srcRaw == "" {
			return nil, PlaytestSaveLooseAssetOutput{}, fmt.Errorf("sourcePath is required for playtest_save_loose_asset")
		}
		destRaw := strings.TrimSpace(in.DestinationPath)
		if destRaw == "" {
			return nil, PlaytestSaveLooseAssetOutput{}, fmt.Errorf("destinationPath is required for playtest_save_loose_asset")
		}

		var data []byte
		if strings.EqualFold(srcRaw, "ref-template") {
			data = playtest.CharacterReferenceTemplatePNG()
		} else {
			var roots []string
			var primaryRoot string
			if wsRaw := strings.TrimSpace(in.Workspace); wsRaw != "" {
				ws, err := svc.ValidateWorkspacePath(wsRaw)
				if err != nil {
					return nil, PlaytestSaveLooseAssetOutput{}, fmt.Errorf("workspace %q: %w", wsRaw, err)
				}
				roots = append(roots, ws)
				primaryRoot = ws
			}
			if sidRaw := strings.TrimSpace(in.ScratchSessionID); sidRaw != "" {
				_, scratchDir, err := svc.ResolveScratchDir(sidRaw)
				if err != nil {
					return nil, PlaytestSaveLooseAssetOutput{}, fmt.Errorf("scratchSessionId %q: %w", sidRaw, err)
				}
				roots = append(roots, scratchDir)
				if primaryRoot == "" {
					primaryRoot = scratchDir
				}
			}
			if dataDir := strings.TrimSpace(svc.DataDir()); dataDir != "" {
				roots = append(roots, dataDir)
				if primaryRoot == "" {
					primaryRoot = dataDir
				}
			}
			candidate := srcRaw
			if primaryRoot != "" && !filepath.IsAbs(candidate) &&
				!strings.HasPrefix(candidate, "file://") &&
				candidate != "~" &&
				!strings.HasPrefix(candidate, "~/") &&
				!strings.HasPrefix(candidate, "~\\") {
				candidate = filepath.Join(primaryRoot, filepath.FromSlash(candidate))
			}
			safeSrc, err := pathjail.ValidateSubpathAny(candidate, roots...)
			if err != nil {
				return nil, PlaytestSaveLooseAssetOutput{}, fmt.Errorf("sourcePath %q: %w", srcRaw, err)
			}
			info, statErr := os.Stat(safeSrc)
			if statErr != nil {
				return nil, PlaytestSaveLooseAssetOutput{}, fmt.Errorf("stat sourcePath %q: %w", srcRaw, statErr)
			}
			if info.IsDir() {
				return nil, PlaytestSaveLooseAssetOutput{}, fmt.Errorf("sourcePath %q must be a file, not a directory", srcRaw)
			}
			raw, readErr := os.ReadFile(safeSrc)
			if readErr != nil {
				return nil, PlaytestSaveLooseAssetOutput{}, fmt.Errorf("read sourcePath %q: %w", srcRaw, readErr)
			}
			data = raw
		}

		homeDir, err := os.UserHomeDir()
		if err != nil || strings.TrimSpace(homeDir) == "" {
			return nil, PlaytestSaveLooseAssetOutput{}, fmt.Errorf("resolve user home directory: %w", err)
		}
		guard, err := pathguard.New(pathguard.Config{
			PluginRoot: os.Getenv("PLUGIN_ROOT"),
		})
		if err != nil {
			return nil, PlaytestSaveLooseAssetOutput{}, fmt.Errorf("initialize pathguard: %w", err)
		}
		resolvedDest, err := guard.ResolveStandaloneWrite(homeDir, destRaw)
		if err != nil {
			return nil, PlaytestSaveLooseAssetOutput{}, fmt.Errorf("invalid destinationPath %q: %w", destRaw, err)
		}
		if resolvedHome, hErr := guard.ResolveRoot(homeDir); hErr == nil && resolvedDest == resolvedHome {
			return nil, PlaytestSaveLooseAssetOutput{}, fmt.Errorf("destinationPath %q must point to a file inside $HOME, not $HOME itself", destRaw)
		}
		if info, statErr := os.Stat(resolvedDest); statErr == nil && info.IsDir() {
			return nil, PlaytestSaveLooseAssetOutput{}, fmt.Errorf("destinationPath %q is a directory", destRaw)
		}
		if err := pathguard.WriteFileAtomic(resolvedDest, data, 0o644); err != nil {
			return nil, PlaytestSaveLooseAssetOutput{}, fmt.Errorf("write destinationPath %q: %w", resolvedDest, err)
		}
		return nil, PlaytestSaveLooseAssetOutput{
			SavedPath:    resolvedDest,
			BytesWritten: len(data),
		}, nil
	}
}

func makePlaytestWorkspaceHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestWorkspaceInput, PlaytestWorkspaceOutput] {
	return func(ctx context.Context, req *mcp.CallToolRequest, in PlaytestWorkspaceInput) (*mcp.CallToolResult, PlaytestWorkspaceOutput, error) {
		action := strings.ToLower(strings.TrimSpace(in.Action))
		switch action {
		case "inspect":
			if strings.TrimSpace(in.Workspace) == "" {
				return nil, PlaytestWorkspaceOutput{}, fmt.Errorf("workspace path is required for playtest_workspace action \"inspect\"")
			}
			info, err := svc.ResolveWorkspace(in.Workspace, in.Pkg)
			if err != nil {
				return nil, PlaytestWorkspaceOutput{}, err
			}
			projects := DiscoverWorkspaceSpriteProjects(svc, info.Workspace)
			out := PlaytestWorkspaceOutput{
				Action:                  "inspect",
				Workspace:               info.Workspace,
				Pkg:                     info.Pkg,
				Packages:                info.Packages,
				HasGoMod:                info.HasGoMod,
				Git:                     info.Git,
				WorkspaceSpriteProjects: projects,
			}
			summary := fmt.Sprintf("Inspected %s: default pkg %s (%d runnable package(s), %d sprite project(s)).", info.Workspace, info.Pkg, len(info.Packages), len(projects))
			return mcpui.StructuredResult(summary, out)

		case "build":
			if strings.TrimSpace(in.Workspace) == "" {
				return nil, PlaytestWorkspaceOutput{}, fmt.Errorf("workspace path is required for playtest_workspace action \"build\"")
			}
			reportToolProgress(ctx, req, 0, 100, "Compiling Go WebAssembly...")
			res, err := svc.CompileGoWasm(ctx, in.Workspace, in.Pkg)
			if err != nil {
				return nil, PlaytestWorkspaceOutput{}, err
			}
			buildOut := &PlaytestWorkspaceBuildOutput{
				OK:             res.OK,
				Status:         res.Status,
				BuildID:        res.BuildID,
				Workspace:      res.Workspace,
				Pkg:            res.Pkg,
				WasmBytes:      res.WasmBytes,
				DurationMs:     res.DurationMs,
				Error:          res.Error,
				CompilerOutput: res.CompilerOutput,
				ExitCode:       res.ExitCode,
			}
			out := PlaytestWorkspaceOutput{
				Action:    "build",
				Workspace: res.Workspace,
				Pkg:       res.Pkg,
				Build:     buildOut,
			}
			var summary string
			if res.OK {
				reportToolProgress(ctx, req, 100, 100, "WASM build ready")
				summary = fmt.Sprintf("Built Go WebAssembly for %s (%s): %d bytes in %dms.", res.Workspace, res.Pkg, res.WasmBytes, res.DurationMs)
			} else {
				reportToolProgress(ctx, req, 100, 100, "WASM compilation failed")
				summary = fmt.Sprintf("Go WebAssembly build failed for %s (%s) with exit code %d: %s", res.Workspace, res.Pkg, res.ExitCode, res.Error)
			}
			return mcpui.StructuredResult(summary, out)

		case "list_captures":
			captures, err := svc.ListCaptures(in.Limit)
			if err != nil {
				return nil, PlaytestWorkspaceOutput{}, err
			}
			out := PlaytestWorkspaceOutput{
				Action:   "list_captures",
				Captures: captures,
			}
			summary := fmt.Sprintf("Found %d saved Playtest capture(s).", len(captures))
			return mcpui.StructuredResult(summary, out)

		default:
			return nil, PlaytestWorkspaceOutput{}, fmt.Errorf("unsupported playtest_workspace action %q: expected \"inspect\", \"build\", or \"list_captures\"", in.Action)
		}
	}
}

func buildGameStudioSettingsOutput(svc *playtest.Service, action string, snap *settings.Snapshot) GameStudioSettingsOutput {
	readiness := GameStudioAuthReadiness{
		Configured: false,
		Backend:    string(auth.BackendNone),
		Detail:     "App AI credentials are not configured. Open Settings -> Configure App AI.",
	}
	if store := svc.AuthStore(); store != nil {
		st := store.Settings().Auth
		readiness = GameStudioAuthReadiness{
			Configured: st.Configured,
			Backend:    string(st.Backend),
			Detail:     st.Detail,
		}
	}
	out := GameStudioSettingsOutput{
		Action: action,
		Auth:   readiness,
	}
	if snap != nil {
		out.WorkspaceBound = snap.WorkspaceBound
		out.Global = snap.Global
		out.Workspace = snap.Workspace
		out.Effective = snap.Effective
		out.Overrides = snap.Overrides
	}
	return out
}

func makeGameStudioSettingsHandler(svc *playtest.Service) mcp.ToolHandlerFor[GameStudioSettingsInput, GameStudioSettingsOutput] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in GameStudioSettingsInput) (*mcp.CallToolResult, GameStudioSettingsOutput, error) {
		action := strings.ToLower(strings.TrimSpace(in.Action))
		switch action {
		case "get":
			snap, err := svc.LoadTwoTierSettings(in.Workspace)
			if err != nil {
				return nil, GameStudioSettingsOutput{}, err
			}
			out := buildGameStudioSettingsOutput(svc, "get", snap)
			summary := fmt.Sprintf("Loaded Game Studio settings (workspaceBound=%v, authConfigured=%v, backend=%s).", out.WorkspaceBound, out.Auth.Configured, out.Auth.Backend)
			return mcpui.StructuredResult(summary, out)

		case "update":
			scope := settings.Scope(strings.ToLower(strings.TrimSpace(in.Scope)))
			if scope == "" {
				scope = settings.ScopeGlobal
			}
			patch := make(map[string]any, len(in.Patch)+6)
			for k, v := range in.Patch {
				patch[k] = v
			}
			if in.DefaultPkg != nil {
				patch["defaultPkg"] = *in.DefaultPkg
			}
			if in.DvrDurationSec != nil {
				patch["dvrDurationSec"] = *in.DvrDurationSec
			}
			if in.Muted != nil {
				patch["muted"] = *in.Muted
			}
			if in.Theme != nil {
				patch["theme"] = *in.Theme
			}
			if in.ToolbarLayout != nil {
				patch["toolbarLayout"] = *in.ToolbarLayout
			}
			if in.ImageModel != nil {
				patch["imageModel"] = *in.ImageModel
			}
			if len(patch) == 0 {
				return nil, GameStudioSettingsOutput{}, fmt.Errorf("at least one setting field or patch key is required for game_studio_settings action \"update\"")
			}
			snap, err := svc.SaveTwoTierSettings(scope, in.Workspace, patch)
			if err != nil {
				return nil, GameStudioSettingsOutput{}, err
			}
			out := buildGameStudioSettingsOutput(svc, "update", snap)
			summary := fmt.Sprintf("Updated %d Game Studio %s setting(s).", len(patch), scope)
			return mcpui.StructuredResult(summary, out)

		case "reset_workspace":
			ws := strings.TrimSpace(in.Workspace)
			if ws == "" {
				return nil, GameStudioSettingsOutput{}, fmt.Errorf("workspace path is required for game_studio_settings action \"reset_workspace\"")
			}
			var (
				snap *settings.Snapshot
				err  error
			)
			if key := strings.TrimSpace(in.Key); key != "" {
				snap, err = svc.ResetWorkspaceSettingsKey(ws, key)
			} else {
				snap, err = svc.ResetWorkspaceSettings(ws)
			}
			if err != nil {
				return nil, GameStudioSettingsOutput{}, err
			}
			out := buildGameStudioSettingsOutput(svc, "reset_workspace", snap)
			summary := "Reset Game Studio workspace setting overrides."
			if key := strings.TrimSpace(in.Key); key != "" {
				summary = fmt.Sprintf("Reset Game Studio workspace override for %q.", key)
			}
			return mcpui.StructuredResult(summary, out)

		default:
			return nil, GameStudioSettingsOutput{}, fmt.Errorf("unsupported game_studio_settings action %q: expected \"get\", \"update\", or \"reset_workspace\"", in.Action)
		}
	}
}

var pickerOmittedDotNames = map[string]bool{
	".ssh":             true,
	".gnupg":           true,
	".aws":             true,
	".kube":            true,
	".docker":          true,
	".azure":           true,
	".gcp":             true,
	".git":             true,
	".git-credentials": true,
	".netrc":           true,
	".npmrc":           true,
}

func pathHasParentSegment(raw string) bool {
	norm := strings.ReplaceAll(raw, "\\", "/")
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func sameDirPath(a, b string) bool {
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	return ca == cb
}

func makePlaytestListDirectoryHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestListDirectoryInput, PlaytestListDirectoryOutput] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in PlaytestListDirectoryInput) (*mcp.CallToolResult, PlaytestListDirectoryOutput, error) {
		guard, err := pathguard.New(pathguard.Config{
			PluginRoot: os.Getenv("PLUGIN_ROOT"),
		})
		if err != nil {
			return nil, PlaytestListDirectoryOutput{}, fmt.Errorf("initialize pathguard: %w", err)
		}

		wsRaw := strings.TrimSpace(in.Workspace)
		dirRaw := strings.TrimSpace(in.DirPath)
		if strings.ContainsRune(dirRaw, 0) {
			return nil, PlaytestListDirectoryOutput{}, fmt.Errorf("access denied: dirPath contains null byte")
		}
		if dirRaw != "" && pathHasParentSegment(dirRaw) {
			return nil, PlaytestListDirectoryOutput{}, fmt.Errorf("access denied: dirPath %q contains parent traversal", dirRaw)
		}

		var (
			rootDir    string
			rootLabel  string
			currentDir string
		)

		if wsRaw != "" {
			ws, err := svc.ValidateWorkspacePath(wsRaw)
			if err != nil {
				return nil, PlaytestListDirectoryOutput{}, err
			}
			if err := mcpui.ValidateWorkspaceBinding(ws, svc.ScratchBaseDir()); err != nil {
				return nil, PlaytestListDirectoryOutput{}, err
			}
			rootDir, err = guard.ResolveRoot(ws)
			if err != nil {
				return nil, PlaytestListDirectoryOutput{}, fmt.Errorf("access denied: %w", err)
			}
			rootLabel = "Workspace"

			switch {
			case dirRaw == "" || dirRaw == ".":
				currentDir = rootDir
			case dirRaw == "~" || strings.HasPrefix(dirRaw, "~/") || strings.HasPrefix(dirRaw, "~\\"):
				return nil, PlaytestListDirectoryOutput{}, fmt.Errorf("access denied: home-relative path %q is not allowed while bound to workspace", dirRaw)
			case filepath.IsAbs(dirRaw):
				cleanAbs := filepath.Clean(dirRaw)
				var rel string
				var relErr error
				if sameDirPath(cleanAbs, rootDir) || sameDirPath(cleanAbs, ws) {
					currentDir = rootDir
				} else {
					rel, relErr = filepath.Rel(rootDir, cleanAbs)
					if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
						rel, relErr = filepath.Rel(ws, cleanAbs)
					}
					if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
						return nil, PlaytestListDirectoryOutput{}, fmt.Errorf("access denied: directory %q is outside workspace root", dirRaw)
					}
					if rel == "." {
						currentDir = rootDir
					} else {
						resolved, rErr := guard.ResolveRead(rootDir, filepath.ToSlash(rel))
						if rErr != nil {
							return nil, PlaytestListDirectoryOutput{}, fmt.Errorf("access denied: %w", rErr)
						}
						currentDir = resolved
					}
				}
			default:
				resolved, rErr := guard.ResolveRead(rootDir, dirRaw)
				if rErr != nil {
					return nil, PlaytestListDirectoryOutput{}, fmt.Errorf("access denied: %w", rErr)
				}
				currentDir = resolved
			}
		} else {
			homeDir, hErr := os.UserHomeDir()
			if hErr != nil || strings.TrimSpace(homeDir) == "" {
				return nil, PlaytestListDirectoryOutput{}, fmt.Errorf("resolve user home directory: %w", hErr)
			}
			rootDir, err = guard.ResolveRoot(homeDir)
			if err != nil {
				return nil, PlaytestListDirectoryOutput{}, fmt.Errorf("access denied: %w", err)
			}
			rootLabel = "Home ($HOME)"

			switch {
			case dirRaw == "" || dirRaw == "~" || dirRaw == ".":
				currentDir = rootDir
			default:
				resolved, rErr := guard.ResolveStandaloneRead(homeDir, dirRaw)
				if rErr != nil {
					return nil, PlaytestListDirectoryOutput{}, fmt.Errorf("access denied: %w", rErr)
				}
				currentDir = resolved
			}
		}

		stat, statErr := os.Stat(currentDir)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				return nil, PlaytestListDirectoryOutput{}, fmt.Errorf("directory does not exist: %q", currentDir)
			}
			return nil, PlaytestListDirectoryOutput{}, fmt.Errorf("stat directory %q: %w", currentDir, statErr)
		}
		if !stat.IsDir() {
			return nil, PlaytestListDirectoryOutput{}, fmt.Errorf("path is not a directory: %q", currentDir)
		}

		showFiles := true
		if in.IncludeFiles != nil {
			showFiles = *in.IncludeFiles
		}
		if in.DirsOnly {
			showFiles = false
		}

		dirEntries, readErr := os.ReadDir(currentDir)
		if readErr != nil {
			return nil, PlaytestListDirectoryOutput{}, fmt.Errorf("read directory %q: %w", currentDir, readErr)
		}

		relCurrent := ""
		if !sameDirPath(currentDir, rootDir) {
			if r, rErr := filepath.Rel(rootDir, currentDir); rErr == nil && r != "." {
				relCurrent = filepath.ToSlash(r)
			}
		}

		entries := make([]DirectoryListingEntry, 0, len(dirEntries))
		for _, de := range dirEntries {
			name := de.Name()
			lowerName := strings.ToLower(name)
			if pickerOmittedDotNames[lowerName] {
				continue
			}

			relEntry := name
			if relCurrent != "" {
				relEntry = relCurrent + "/" + name
			}
			if _, rErr := guard.ResolveRead(rootDir, relEntry); rErr != nil {
				// Omit denied subdirectories (e.g. .config/gcloud, Library/Keychains) and escaping symlinks.
				continue
			}

			entryPath := filepath.Join(currentDir, name)
			info, infoErr := de.Info()
			if infoErr != nil {
				continue
			}
			isDir := de.IsDir()
			if de.Type()&os.ModeSymlink != 0 {
				targetInfo, targetErr := os.Stat(entryPath)
				if targetErr != nil {
					continue
				}
				info = targetInfo
				isDir = targetInfo.IsDir()
			}
			if !isDir && !showFiles {
				continue
			}

			kind := "file"
			var size int64
			if isDir {
				kind = "directory"
			} else {
				size = info.Size()
			}
			entries = append(entries, DirectoryListingEntry{
				Name:       name,
				Path:       entryPath,
				Kind:       kind,
				Size:       size,
				ModifiedAt: info.ModTime().UTC().Format(time.RFC3339),
			})
		}

		sort.Slice(entries, func(i, j int) bool {
			if entries[i].Kind != entries[j].Kind {
				return entries[i].Kind == "directory"
			}
			li := strings.ToLower(entries[i].Name)
			lj := strings.ToLower(entries[j].Name)
			if li != lj {
				return li < lj
			}
			return entries[i].Name < entries[j].Name
		})

		parentDir := ""
		if !sameDirPath(currentDir, rootDir) {
			candidateParent := filepath.Dir(currentDir)
			if !sameDirPath(candidateParent, currentDir) {
				parentDir = candidateParent
			}
		}

		return nil, PlaytestListDirectoryOutput{
			CurrentDir: currentDir,
			ParentDir:  parentDir,
			RootLabel:  rootLabel,
			Entries:    entries,
		}, nil
	}
}

func makePlaytestTestModelHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestTestModelInput, gemini.ModelTestResult] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in PlaytestTestModelInput) (*mcp.CallToolResult, gemini.ModelTestResult, error) {
		validID, err := gemini.ValidateModelID(in.ModelID)
		if err != nil {
			return nil, gemini.ModelTestResult{}, err
		}
		res, err := svc.TestImageModel(ctx, validID)
		if err != nil {
			return nil, gemini.ModelTestResult{}, err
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

func resolveSpriteWorkRoot(svc *playtest.Service, rawWorkspace, rawScratchSessionID string) (rootDir string, scratchID string, isScratch bool, err error) {
	ws := strings.TrimSpace(rawWorkspace)
	if ws != "" {
		safeWS, err := svc.ValidateWorkspacePath(ws)
		if err != nil {
			return "", "", false, err
		}
		return safeWS, "", false, nil
	}
	sid, dir, err := svc.ResolveScratchDir(rawScratchSessionID)
	if err != nil {
		return "", "", false, err
	}
	return dir, sid, true, nil
}

func spriteAssetURL(svc *playtest.Service, rootDir, scratchID string, isScratch bool, assetPath string) string {
	if isScratch {
		return svc.SpriteScratchImageURL(scratchID, assetPath)
	}
	return svc.SpriteImageURL(rootDir, assetPath)
}

func confineWorkRootPath(svc *playtest.Service, rootDir string, isScratch bool, rawPath string) (string, error) {
	if isScratch {
		return pathjail.ValidateSubpath(rootDir, strings.TrimSpace(rawPath), svc.DataDir())
	}
	return confineWorkspacePath(svc, rootDir, rawPath)
}

func loadSpriteSheetForWorkRoot(svc *playtest.Service, rootDir, scratchID string, isScratch bool, pngPath string) (playtest.SpriteSheetData, error) {
	loaded, err := svc.LoadSpriteSheet(rootDir, pngPath)
	if err != nil {
		return playtest.SpriteSheetData{}, err
	}
	if isScratch {
		loaded.ImageURL = svc.SpriteScratchImageURL(scratchID, loaded.PngPath)
	}
	return loaded, nil
}

func stylePromptCue(style string) (cue string, frameSize int, isPixel bool) {
	if strings.EqualFold(strings.TrimSpace(style), "pixel-art") {
		return "Crisp 16-bit retro pixel art with sharp pixel clusters, clear silhouette, bright readable eyes, and cohesive limited color ramp", 64, true
	}
	return "Hand-drawn 2D HD arcade game art with clean linework, vibrant cel-shading, and crisp readable silhouette", 256, false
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

func cascadeChromaToTransparent(svc *playtest.Service, ws, chromaPngPath, outPngPath, outJsonPath, actionSlug, chromaKey string, cols, rows, frameSize, durationMs int, isPixel bool) (playtest.SpriteSheetData, error) {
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
	return svc.LoadSpriteSheet(ws, outPngPath)
}

func makePlaytestSpriteGenerateRefHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestSpriteGenerateRefInput, PlaytestSpriteGenerateRefOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in PlaytestSpriteGenerateRefInput) (*mcp.CallToolResult, PlaytestSpriteGenerateRefOutput, error) {
		ws, scratchID, isScratch, err := resolveSpriteWorkRoot(svc, in.Workspace, in.ScratchSessionID)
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
			safeSrc, srcErr := confineWorkRootPath(svc, ws, isScratch, srcImg)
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
		imgModel := strings.TrimSpace(in.Model)
		if imgModel == "" {
			modelWS := ""
			if !isScratch {
				modelWS = ws
			}
			imgModel = svc.EffectiveImageModel(modelWS)
		}
		rep, err := media.GenerateImage(ctx, media.ImageOptions{
			Prompt:        fullPrompt,
			Model:         imgModel,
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
			CharacterName:    charSlug,
			RefPath:          rep.OutPath,
			ImageURL:         spriteAssetURL(svc, ws, scratchID, isScratch, rep.OutPath),
			Width:            rep.Width,
			Height:           rep.Height,
			ScratchSessionID: scratchID,
		}, nil
	}
}

func makePlaytestSpriteMaskEditHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestSpriteMaskEditInput, PlaytestSpriteGenerateActionOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in PlaytestSpriteMaskEditInput) (*mcp.CallToolResult, PlaytestSpriteGenerateActionOutput, error) {
		ws, scratchID, isScratch, err := resolveSpriteWorkRoot(svc, in.Workspace, in.ScratchSessionID)
		if err != nil {
			return nil, PlaytestSpriteGenerateActionOutput{}, err
		}
		prompt := strings.TrimSpace(in.Prompt)
		if prompt == "" {
			return nil, PlaytestSpriteGenerateActionOutput{}, fmt.Errorf("describe what to fix inside the painted area")
		}
		safeChroma, err := pathjail.ValidateSubpath(ws, strings.TrimSpace(in.ChromaPngPath), svc.DataDir())
		if err != nil {
			return nil, PlaytestSpriteGenerateActionOutput{}, fmt.Errorf("chromaPngPath %q: %w", in.ChromaPngPath, err)
		}
		var refInputs []string
		if ref := strings.TrimSpace(in.RefPath); ref != "" {
			safeRef, refErr := pathjail.ValidateSubpath(ws, ref, svc.DataDir())
			if refErr != nil {
				return nil, PlaytestSpriteGenerateActionOutput{}, fmt.Errorf("refPath %q: %w", ref, refErr)
			}
			refInputs = []string{safeRef}
		}
		actionSlug := playtest.SanitizeCharacterSlug(in.Action, "idle")
		outPng := strings.TrimSpace(in.OutPngPath)
		if outPng == "" {
			charSlug := playtest.SanitizeCharacterSlug(in.CharacterName, "hero")
			outPng = filepath.Join(ws, "assets", "raw", charSlug, fmt.Sprintf("%s.png", actionSlug))
		}
		safeOutPng, err := pathjail.ValidateSubpath(ws, outPng, svc.DataDir())
		if err != nil {
			return nil, PlaytestSpriteGenerateActionOutput{}, fmt.Errorf("outPngPath %q: %w", outPng, err)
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

		imgModel := strings.TrimSpace(in.Model)
		if imgModel == "" {
			modelWS := ""
			if !isScratch {
				modelWS = ws
			}
			imgModel = svc.EffectiveImageModel(modelWS)
		}

		_, err = media.GenerateImage(ctx, media.ImageOptions{
			Prompt:        editPrompt,
			Model:         imgModel,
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
		outJson := strings.TrimSuffix(safeOutPng, filepath.Ext(safeOutPng)) + ".json"
		_, frameSize, isPixel := stylePromptCue(in.Style)
		dur := in.DurationMs
		if dur <= 0 {
			dur = defaultDurationMsForAction(actionSlug, false)
		}

		loaded, err := cascadeChromaToTransparent(svc, ws, safeChroma, safeOutPng, outJson, actionSlug, chromaKey, cols, rows, frameSize, dur, isPixel)
		if err != nil {
			return nil, PlaytestSpriteGenerateActionOutput{}, err
		}
		if isScratch {
			loaded.ImageURL = svc.SpriteScratchImageURL(scratchID, loaded.PngPath)
		}
		gaitQC, qcErr := measureSpriteFileGaitQC(loaded.PngPath, loaded.FrameWidth, loaded.FrameHeight, 0)
		if qcErr != nil {
			return nil, PlaytestSpriteGenerateActionOutput{}, qcErr
		}

		return nil, PlaytestSpriteGenerateActionOutput{
			Action:           actionSlug,
			ChromaPngPath:    safeChroma,
			ChromaImageURL:   spriteAssetURL(svc, ws, scratchID, isScratch, safeChroma),
			ChromaKey:        chromaKey,
			Cols:             cols,
			Rows:             rows,
			Sprite:           loaded,
			GaitQC:           gaitQC,
			ScratchSessionID: scratchID,
		}, nil
	}
}

func makePlaytestSpritePackAtlasHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestSpritePackAtlasInput, PlaytestSpritePackAtlasOutput] {
	return func(_ context.Context, _ *mcp.CallToolRequest, in PlaytestSpritePackAtlasInput) (*mcp.CallToolResult, PlaytestSpritePackAtlasOutput, error) {
		ws, scratchID, isScratch, err := resolveSpriteWorkRoot(svc, in.Workspace, in.ScratchSessionID)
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
			srcPath, pathErr := pathjail.ValidateSubpath(ws, strings.TrimSpace(act.Path), svc.DataDir())
			if pathErr != nil {
				return nil, PlaytestSpritePackAtlasOutput{}, fmt.Errorf("action %d path %q: %w", i, act.Path, pathErr)
			}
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

		loaded, err := loadSpriteSheetForWorkRoot(svc, ws, scratchID, isScratch, atlasPng)
		if err != nil {
			return nil, PlaytestSpritePackAtlasOutput{}, err
		}
		gaitQC, qcErr := measureSpriteFileGaitQC(loaded.PngPath, loaded.FrameWidth, loaded.FrameHeight, 0)
		if qcErr != nil {
			return nil, PlaytestSpritePackAtlasOutput{}, qcErr
		}

		return nil, PlaytestSpritePackAtlasOutput{
			AtlasPngPath:     atlasPng,
			AtlasJsonPath:    atlasJson,
			Sprite:           loaded,
			Report:           rep,
			GaitQC:           gaitQC,
			ScratchSessionID: scratchID,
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
		ws, scratchID, isScratch, err := resolveSpriteWorkRoot(svc, in.Workspace, in.ScratchSessionID)
		if err != nil {
			return nil, PlaytestPixelProcessOutput{}, err
		}

		safeIn, err := confineWorkRootPath(svc, ws, isScratch, in.FilePath)
		if err != nil {
			return nil, PlaytestPixelProcessOutput{}, fmt.Errorf("invalid filePath: %w", err)
		}

		outPng := strings.TrimSpace(in.OutPngPath)
		if outPng == "" {
			charSlug := playtest.SanitizeCharacterSlug(in.CharacterName, "hero")
			actionSlug := playtest.SanitizeCharacterSlug(in.Action, "idle")
			outPng = filepath.Join(ws, "assets", "raw", charSlug, fmt.Sprintf("%s.png", actionSlug))
		}
		safeOutPng, err := confineWorkRootPath(svc, ws, isScratch, outPng)
		if err != nil {
			return nil, PlaytestPixelProcessOutput{}, fmt.Errorf("invalid outPngPath: %w", err)
		}

		outJson := strings.TrimSpace(in.OutJsonPath)
		if outJson == "" {
			ext := filepath.Ext(safeOutPng)
			outJson = strings.TrimSuffix(safeOutPng, ext) + ".json"
		}
		safeOutJson, err := confineWorkRootPath(svc, ws, isScratch, outJson)
		if err != nil {
			return nil, PlaytestPixelProcessOutput{}, fmt.Errorf("invalid outJsonPath: %w", err)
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
			BaseDir:         ws,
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
			OutPngPath:      safeOutPng,
			OutJsonPath:     safeOutJson,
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

		loaded, err := loadSpriteSheetForWorkRoot(svc, ws, scratchID, isScratch, pxOut.OutPngPath)
		if err != nil {
			return nil, PlaytestPixelProcessOutput{}, err
		}

		return nil, PlaytestPixelProcessOutput{
			Result:           pxOut,
			Sprite:           loaded,
			GaitQC:           gaitQC,
			StabilizeResult:  stabRes,
			ScratchSessionID: scratchID,
		}, nil
	}
}
