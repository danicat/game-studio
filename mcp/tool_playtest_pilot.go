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
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/danicat/game-studio/mcp/playtest"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// PlaytestInputAction defines a single keyboard, mouse/pointer, gamepad, or clear input event.
type PlaytestInputAction struct {
	Kind           string         `json:"kind" jsonschema:"Input device kind: key, mouse, gamepad, or clear"`
	Action         string         `json:"action,omitempty" jsonschema:"Action: key (press, hold, release), mouse (move, down, up, click, wheel), gamepad (set, press, release, reset)"`
	Frame          *int           `json:"frame,omitempty" jsonschema:"Optional 0-based relative frame offset during scripted stepping"`
	DurationFrames *int           `json:"durationFrames,omitempty" jsonschema:"Optional hold duration in frames (automatically releases after durationFrames)"`
	Code           string         `json:"code,omitempty" jsonschema:"KeyboardEvent.code (e.g. ArrowRight, Space, KeyD, Enter)"`
	Key            string         `json:"key,omitempty" jsonschema:"Optional KeyboardEvent.key override"`
	ShiftKey       bool           `json:"shiftKey,omitempty" jsonschema:"Hold Shift modifier"`
	CtrlKey        bool           `json:"ctrlKey,omitempty" jsonschema:"Hold Control modifier"`
	AltKey         bool           `json:"altKey,omitempty" jsonschema:"Hold Alt modifier"`
	MetaKey        bool           `json:"metaKey,omitempty" jsonschema:"Hold Meta modifier"`
	X              *float64       `json:"x,omitempty" jsonschema:"Mouse X coordinate in canvas pixels (or 0..1 when normalized is true)"`
	Y              *float64       `json:"y,omitempty" jsonschema:"Mouse Y coordinate in canvas pixels (or 0..1 when normalized is true)"`
	Normalized     bool           `json:"normalized,omitempty" jsonschema:"Interpret mouse x/y as normalized 0..1 viewport coordinates"`
	Button         any            `json:"button,omitempty" jsonschema:"Mouse button: left, middle, right, or numeric index 0..2"`
	DeltaX         *float64       `json:"deltaX,omitempty" jsonschema:"Mouse wheel horizontal delta"`
	DeltaY         *float64       `json:"deltaY,omitempty" jsonschema:"Mouse wheel vertical delta"`
	Buttons        map[string]any `json:"buttons,omitempty" jsonschema:"Gamepad buttons map by alias or index (e.g. a, b, x, y, up, down, left, right, start, lb, rb)"`
	Axes           any            `json:"axes,omitempty" jsonschema:"Gamepad axes array [leftX, leftY, rightX, rightY] or object {leftX, leftY, rightX, rightY} in [-1, 1]"`
}

// PlaytestTelemetryPayload mirrors the runner's live telemetry state.
type PlaytestTelemetryPayload struct {
	Running      bool                      `json:"running"`
	Paused       bool                      `json:"paused"`
	FrameIndex   int                       `json:"frameIndex"`
	SimTimeMs    float64                   `json:"simTimeMs"`
	PacingMode   string                    `json:"pacingMode"`
	Pace         float64                   `json:"pace"`
	ActiveInputs map[string]any            `json:"activeInputs,omitempty"`
	Snapshots    []PlaytestSnapshotSummary `json:"snapshots,omitempty"`
	DVR          map[string]any            `json:"dvr,omitempty"`
	Viewport     map[string]any            `json:"viewport,omitempty"`
}

// PlaytestSnapshotSummary describes a saved named branching snapshot.
type PlaytestSnapshotSummary struct {
	ID               string         `json:"id"`
	Name             string         `json:"name"`
	FrameIndex       int            `json:"frameIndex"`
	SimTimeMs        float64        `json:"simTimeMs"`
	CreatedAt        string         `json:"createdAt"`
	Notes            string         `json:"notes,omitempty"`
	Viewport         map[string]any `json:"viewport,omitempty"`
	HasStateHook     bool           `json:"hasStateHook"`
	ThumbnailDataUrl string         `json:"thumbnailDataUrl,omitempty"`
}

// PlaytestSessionInput manages starting, pausing, resuming, pacing, inspecting, and stopping Playtest sessions.
type PlaytestSessionInput struct {
	Action        string   `json:"action" jsonschema:"Action: start, status, pause, resume, set_pacing, or stop"`
	Mode          string   `json:"mode,omitempty" jsonschema:"Session target mode: headless (unthrottled headless browser) or copilot (live Playtest side panel)"`
	Workspace     string   `json:"workspace,omitempty" jsonschema:"Go/Ebitengine project workspace directory path (for action: start)"`
	Pkg           string   `json:"pkg,omitempty" jsonschema:"Optional relative Go main package path inside workspace (e.g. . or ./cmd/game)"`
	Demo          bool     `json:"demo,omitempty" jsonschema:"Launch the built-in 640x360 calibration scene instead of compiling a Go workspace"`
	InitialPaused *bool    `json:"initialPaused,omitempty" jsonschema:"Start paused for deterministic frame stepping (default true in headless mode, false in copilot mode)"`
	PacingMode    string   `json:"pacingMode,omitempty" jsonschema:"Simulation pacing mode: headless (unthrottled) or copilot (human-watchable live speed)"`
	Pace          *float64 `json:"pace,omitempty" jsonschema:"Playback speed multiplier in copilot mode (0.1 to 4.0, default 1.0; e.g. 0.5 for half speed)"`
}

// PlaytestSessionOutput reports session status, active client metadata, and live telemetry.
type PlaytestSessionOutput struct {
	Action     string                    `json:"action"`
	ClientID   string                    `json:"clientId,omitempty"`
	ClientKind string                    `json:"clientKind,omitempty"`
	Mode       string                    `json:"mode,omitempty"`
	BuildID    string                    `json:"buildId,omitempty"`
	Telemetry  *PlaytestTelemetryPayload `json:"telemetry,omitempty"`
}

// PlaytestInputRequest injects keyboard, mouse/pointer, or gamepad events.
type PlaytestInputRequest struct {
	Mode       string                `json:"mode,omitempty" jsonschema:"Optional target session mode: copilot or headless"`
	Events     []PlaytestInputAction `json:"events" jsonschema:"Ordered list of keyboard, mouse/pointer, gamepad, or clear input events"`
	StepFrames int                   `json:"stepFrames,omitempty" jsonschema:"Optional number of frames to advance while executing these events"`
}

// PlaytestInputOutput returns live telemetry after injecting inputs.
type PlaytestInputOutput struct {
	ClientKind string                    `json:"clientKind"`
	Telemetry  *PlaytestTelemetryPayload `json:"telemetry,omitempty"`
}

// PlaytestStepInput steps forward by 1 or N frames (with optional scripted inputs) or rewinds time.
type PlaytestStepInput struct {
	Action      string                `json:"action,omitempty" jsonschema:"Action: step (default) or rewind"`
	Mode        string                `json:"mode,omitempty" jsonschema:"Optional target session mode: copilot or headless"`
	Frames      int                   `json:"frames,omitempty" jsonschema:"Number of frames to step forward (default 1) or rewind backward"`
	TargetFrame *int                  `json:"targetFrame,omitempty" jsonschema:"Optional absolute 0-based target frame index when action is rewind"`
	Inputs      []PlaytestInputAction `json:"inputs,omitempty" jsonschema:"Optional scripted inputs scheduled by relative frame offset and durationFrames"`
	PacingMode  string                `json:"pacingMode,omitempty" jsonschema:"Optional per-call pacing override: headless (fast) or copilot (human-watchable)"`
	Pace        *float64              `json:"pace,omitempty" jsonschema:"Optional per-call speed multiplier in copilot mode (0.1 to 4.0)"`
}

// PlaytestStepOutput returns live telemetry after stepping or rewinding.
type PlaytestStepOutput struct {
	Action     string                    `json:"action"`
	ClientKind string                    `json:"clientKind"`
	Telemetry  *PlaytestTelemetryPayload `json:"telemetry,omitempty"`
}

// PlaytestSnapshotInput creates, lists, restores, or deletes named branching snapshots.
type PlaytestSnapshotInput struct {
	Action string `json:"action" jsonschema:"Action: save, list, restore, or delete"`
	Mode   string `json:"mode,omitempty" jsonschema:"Optional target session mode: copilot or headless"`
	Name   string `json:"name,omitempty" jsonschema:"Snapshot name or ID (required for save, restore, and delete)"`
	Notes  string `json:"notes,omitempty" jsonschema:"Optional notes describing the game moment when saving a snapshot"`
}

// PlaytestSnapshotOutput returns the affected snapshot, current snapshot list, and live telemetry.
type PlaytestSnapshotOutput struct {
	Action     string                    `json:"action"`
	ClientKind string                    `json:"clientKind"`
	Snapshot   *PlaytestSnapshotSummary  `json:"snapshot,omitempty"`
	Snapshots  []PlaytestSnapshotSummary `json:"snapshots,omitempty"`
	Telemetry  *PlaytestTelemetryPayload `json:"telemetry,omitempty"`
}

// PlaytestCaptureInput captures an on-demand PNG screenshot of the current frame.
type PlaytestCaptureInput struct {
	Mode     string `json:"mode,omitempty" jsonschema:"Optional target session mode: copilot or headless"`
	Filename string `json:"filename,omitempty" jsonschema:"Optional PNG filename (alphanumeric, dashes, underscores, ending in .png)"`
}

// PlaytestCaptureOutput returns the staged PNG capture pointer and live telemetry.
type PlaytestCaptureOutput struct {
	ClientKind string                      `json:"clientKind"`
	Capture    *playtest.SaveCaptureOutput `json:"capture"`
	Telemetry  *PlaytestTelemetryPayload   `json:"telemetry,omitempty"`
}

// PlaytestDvrInput controls autonomous DVR recording and MP4 export.
type PlaytestDvrInput struct {
	Action     string `json:"action" jsonschema:"Action: start, stop, export, or status"`
	Mode       string `json:"mode,omitempty" jsonschema:"Optional target session mode: copilot or headless"`
	ExportMode string `json:"exportMode,omitempty" jsonschema:"MP4 export mode: realtime (60 FPS, default) or inspection (24 FPS 2.5x slow-motion)"`
	Filename   string `json:"filename,omitempty" jsonschema:"Optional MP4 filename (ending in .mp4)"`
	StartFrame *int   `json:"startFrame,omitempty" jsonschema:"Optional 0-based start chunk/frame index for trimmed MP4 export"`
	EndFrame   *int   `json:"endFrame,omitempty" jsonschema:"Optional 0-based inclusive end chunk/frame index for trimmed MP4 export"`
}

// PlaytestDvrOutput returns DVR recording status or the exported MP4 staged file pointer.
type PlaytestDvrOutput struct {
	Action              string                      `json:"action"`
	ClientKind          string                      `json:"clientKind"`
	ExportMode          string                      `json:"exportMode,omitempty"`
	Capture             *playtest.SaveCaptureOutput `json:"capture,omitempty"`
	DurationSec         float64                     `json:"durationSec,omitempty"`
	RealtimeDurationSec float64                     `json:"realtimeDurationSec,omitempty"`
	FrameCount          int                         `json:"frameCount,omitempty"`
	Width               int                         `json:"width,omitempty"`
	Height              int                         `json:"height,omitempty"`
	Telemetry           *PlaytestTelemetryPayload   `json:"telemetry,omitempty"`
}

func registerPlaytestPilotTools(server *mcp.Server, playtestSvc *playtest.Service, meta mcp.Meta) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "playtest_session",
		Description: "Start, inspect, pause, resume, adjust pacing, or stop an active Playtest session in headless fast mode or human-copilot side-panel mode",
		Meta:        meta,
	}, makePlaytestSessionHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "playtest_input",
		Description: "Inject keyboard, mouse/pointer, and gamepad inputs (press, hold, release, click, move, wheel, axes, clear) into an active Playtest session",
		Meta:        meta,
	}, makePlaytestInputHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "playtest_step",
		Description: "Step an active Playtest session forward by 1 or N frames (with optional scripted per-frame inputs and pacing override) or rewind time to an earlier frame",
		Meta:        meta,
	}, makePlaytestStepHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "playtest_snapshot",
		Description: "Save, list, restore, or delete named Playtest snapshots to test alternate gameplay branches repeatedly from the exact same moment",
		Meta:        meta,
	}, makePlaytestSnapshotHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "playtest_capture",
		Description: "Capture an on-demand PNG screenshot of the current Playtest frame returned via the canonical staged file pointer standard alongside live telemetry",
		Meta:        meta,
	}, makePlaytestCaptureHandler(playtestSvc))

	mcp.AddTool(server, &mcp.Tool{
		Name:        "playtest_dvr",
		Description: "Start, stop, inspect, or export DVR H.264 MP4 videos (60 FPS real-time or 24 FPS slow-motion inspection) from an active Playtest session",
		Meta:        meta,
	}, makePlaytestDvrHandler(playtestSvc))
}

func decodeDataURLBytes(dataURL string) ([]byte, error) {
	trimmed := strings.TrimSpace(dataURL)
	idx := strings.Index(trimmed, ",")
	if idx < 0 {
		return nil, fmt.Errorf("invalid data URL: missing comma separator")
	}
	b64 := strings.TrimSpace(trimmed[idx+1:])
	decoded, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, fmt.Errorf("decode base64 data URL: %w", err)
	}
	return decoded, nil
}

func stripSnapshotThumbnails(tel *PlaytestTelemetryPayload) {
	if tel == nil {
		return
	}
	for i := range tel.Snapshots {
		tel.Snapshots[i].ThumbnailDataUrl = ""
	}
}

func sanitizeCaptureFilename(raw, fallback, ext string) string {
	name := strings.TrimSpace(raw)
	if name == "" {
		name = fallback
	}
	var b strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}
	clean := strings.Trim(b.String(), "._-")
	if clean == "" {
		clean = strings.TrimSuffix(fallback, ext)
	}
	if !strings.HasSuffix(strings.ToLower(clean), ext) {
		clean += ext
	}
	// Ensure no extra dots before extension so it matches captureFilenameRegex
	stem := strings.TrimSuffix(clean, ext)
	stem = strings.ReplaceAll(stem, ".", "_")
	if stem == "" {
		stem = "capture"
	}
	return stem + ext
}

type bridgeTelemetryEnvelope struct {
	Telemetry         *PlaytestTelemetryPayload `json:"telemetry,omitempty"`
	Snapshot          *PlaytestSnapshotSummary  `json:"snapshot,omitempty"`
	Snapshots         []PlaytestSnapshotSummary `json:"snapshots,omitempty"`
	ScreenshotDataURL string                    `json:"screenshotDataUrl,omitempty"`
	Capture           *playtest.SaveCaptureOutput `json:"capture,omitempty"`
	ExportMode        string                    `json:"exportMode,omitempty"`
	DurationSec       float64                   `json:"durationSec,omitempty"`
	RealtimeDurationSec float64                 `json:"realtimeDurationSec,omitempty"`
	FrameCount        int                       `json:"frameCount,omitempty"`
	Width             int                       `json:"width,omitempty"`
	Height            int                       `json:"height,omitempty"`
}

func decodeBridgeEnvelope(raw json.RawMessage) (bridgeTelemetryEnvelope, error) {
	var env bridgeTelemetryEnvelope
	if len(raw) == 0 {
		return env, nil
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return env, fmt.Errorf("decode playtest client reply: %w", err)
	}
	stripSnapshotThumbnails(env.Telemetry)
	if env.Snapshot != nil {
		env.Snapshot.ThumbnailDataUrl = ""
	}
	for i := range env.Snapshots {
		env.Snapshots[i].ThumbnailDataUrl = ""
	}
	return env, nil
}

func makePlaytestSessionHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestSessionInput, PlaytestSessionOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in PlaytestSessionInput) (*mcp.CallToolResult, PlaytestSessionOutput, error) {
		action := strings.ToLower(strings.TrimSpace(in.Action))
		if action == "" {
			action = "status"
		}

		switch action {
		case "start":
			mode := strings.ToLower(strings.TrimSpace(in.Mode))
			if mode == "" {
				if _, hasUI := svc.SessionBridge().ResolveClient("copilot"); hasUI {
					mode = "copilot"
				} else {
					mode = "headless"
				}
			}

			var buildID, runnerURL, resolvedWS, resolvedPkg string
			if !in.Demo {
				if strings.TrimSpace(in.Workspace) == "" {
					return nil, PlaytestSessionOutput{}, fmt.Errorf("workspace is required for playtest_session start unless demo=true")
				}
				buildRes, buildErr := svc.CompileGoWasm(ctx, in.Workspace, in.Pkg)
				if buildErr != nil {
					return nil, PlaytestSessionOutput{}, buildErr
				}
				if !buildRes.OK {
					return nil, PlaytestSessionOutput{}, fmt.Errorf("WASM build failed: %s\n%s", buildRes.Error, buildRes.CompilerOutput)
				}
				buildID = buildRes.BuildID
				runnerURL = buildRes.RunnerURL
				resolvedWS = buildRes.Workspace
				resolvedPkg = buildRes.Pkg
			}

			pacingMode := strings.ToLower(strings.TrimSpace(in.PacingMode))
			if pacingMode != "headless" && pacingMode != "copilot" {
				pacingMode = mode
			}
			pace := 1.0
			if in.Pace != nil && *in.Pace >= 0.1 && *in.Pace <= 4.0 {
				pace = *in.Pace
			}
			initialPaused := mode == "headless"
			if in.InitialPaused != nil {
				initialPaused = *in.InitialPaused
			}

			if mode == "copilot" {
				client, rep, err := svc.DispatchSessionCommand(ctx, "copilot", "launch_session", map[string]any{
					"demo":          in.Demo,
					"buildId":       buildID,
					"runnerUrl":     runnerURL,
					"workspace":     resolvedWS,
					"pkg":           resolvedPkg,
					"initialPaused": initialPaused,
					"pacingMode":    pacingMode,
					"pace":          pace,
				})
				if err != nil {
					return nil, PlaytestSessionOutput{}, err
				}
				if !rep.OK {
					return nil, PlaytestSessionOutput{}, fmt.Errorf("copilot session launch failed: %s", rep.Error)
				}
				env, err := decodeBridgeEnvelope(rep.Result)
				if err != nil {
					return nil, PlaytestSessionOutput{}, err
				}
				out := PlaytestSessionOutput{
					Action:     "start",
					ClientID:   client.ClientID,
					ClientKind: client.ClientKind,
					Mode:       "copilot",
					BuildID:    buildID,
					Telemetry:  env.Telemetry,
				}
				return &mcp.CallToolResult{
					Content: []mcp.Content{
						&mcp.TextContent{Text: fmt.Sprintf("Started copilot Playtest session in live side panel (pacing: %s %.2fx).", pacingMode, pace)},
					},
				}, out, nil
			}

			// Headless mode: launch managed Chromium host
			client, err := svc.StartHeadlessSession(ctx, playtest.HeadlessStartOptions{
				BuildID:       buildID,
				Demo:          in.Demo,
				Workspace:     resolvedWS,
				Pkg:           resolvedPkg,
				InitialPaused: initialPaused,
				PacingMode:    pacingMode,
				Pace:          pace,
			})
			if err != nil {
				return nil, PlaytestSessionOutput{}, err
			}
			_, rep, err := svc.DispatchSessionCommand(ctx, "headless", "get_telemetry", nil)
			if err != nil {
				return nil, PlaytestSessionOutput{}, err
			}
			if !rep.OK {
				return nil, PlaytestSessionOutput{}, fmt.Errorf("headless session telemetry failed: %s", rep.Error)
			}
			env, err := decodeBridgeEnvelope(rep.Result)
			if err != nil {
				return nil, PlaytestSessionOutput{}, err
			}
			out := PlaytestSessionOutput{
				Action:     "start",
				ClientID:   client.ClientID,
				ClientKind: client.ClientKind,
				Mode:       "headless",
				BuildID:    buildID,
				Telemetry:  env.Telemetry,
			}
			return &mcp.CallToolResult{
				Content: []mcp.Content{
					&mcp.TextContent{Text: fmt.Sprintf("Started headless Playtest session (client: %s, pacing: %s).", client.ClientID, pacingMode)},
				},
			}, out, nil

		case "stop":
			svc.SessionBridge().StopHeadless()
			out := PlaytestSessionOutput{
				Action: "stop",
				Mode:   strings.TrimSpace(in.Mode),
			}
			return &mcp.CallToolResult{
				Content: []mcp.Content{
					&mcp.TextContent{Text: "Stopped headless Playtest session."},
				},
			}, out, nil

		case "status":
			client, rep, err := svc.DispatchSessionCommand(ctx, in.Mode, "get_telemetry", nil)
			if err != nil {
				return nil, PlaytestSessionOutput{}, err
			}
			if !rep.OK {
				return nil, PlaytestSessionOutput{}, fmt.Errorf("status failed: %s", rep.Error)
			}
			env, err := decodeBridgeEnvelope(rep.Result)
			if err != nil {
				return nil, PlaytestSessionOutput{}, err
			}
			out := PlaytestSessionOutput{
				Action:     "status",
				ClientID:   client.ClientID,
				ClientKind: client.ClientKind,
				Mode:       client.Mode,
				BuildID:    client.BuildID,
				Telemetry:  env.Telemetry,
			}
			frame := 0
			paused := false
			if env.Telemetry != nil {
				frame = env.Telemetry.FrameIndex
				paused = env.Telemetry.Paused
			}
			return &mcp.CallToolResult{
				Content: []mcp.Content{
					&mcp.TextContent{Text: fmt.Sprintf("Playtest session active (%s, frame %d, paused=%t).", client.ClientKind, frame, paused)},
				},
			}, out, nil

		case "pause", "resume":
			paused := action == "pause"
			client, rep, err := svc.DispatchSessionCommand(ctx, in.Mode, "set_paused", map[string]any{
				"paused": paused,
			})
			if err != nil {
				return nil, PlaytestSessionOutput{}, err
			}
			if !rep.OK {
				return nil, PlaytestSessionOutput{}, fmt.Errorf("%s failed: %s", action, rep.Error)
			}
			env, err := decodeBridgeEnvelope(rep.Result)
			if err != nil {
				return nil, PlaytestSessionOutput{}, err
			}
			out := PlaytestSessionOutput{
				Action:     action,
				ClientID:   client.ClientID,
				ClientKind: client.ClientKind,
				Mode:       client.Mode,
				Telemetry:  env.Telemetry,
			}
			return &mcp.CallToolResult{
				Content: []mcp.Content{
					&mcp.TextContent{Text: fmt.Sprintf("Playtest session %sd.", action)},
				},
			}, out, nil

		case "set_pacing":
			params := map[string]any{}
			if pm := strings.ToLower(strings.TrimSpace(in.PacingMode)); pm == "headless" || pm == "copilot" {
				params["pacingMode"] = pm
			}
			if in.Pace != nil {
				params["pace"] = *in.Pace
			}
			client, rep, err := svc.DispatchSessionCommand(ctx, in.Mode, "set_pacing", params)
			if err != nil {
				return nil, PlaytestSessionOutput{}, err
			}
			if !rep.OK {
				return nil, PlaytestSessionOutput{}, fmt.Errorf("set_pacing failed: %s", rep.Error)
			}
			env, err := decodeBridgeEnvelope(rep.Result)
			if err != nil {
				return nil, PlaytestSessionOutput{}, err
			}
			out := PlaytestSessionOutput{
				Action:     "set_pacing",
				ClientID:   client.ClientID,
				ClientKind: client.ClientKind,
				Mode:       client.Mode,
				Telemetry:  env.Telemetry,
			}
			return &mcp.CallToolResult{
				Content: []mcp.Content{
					&mcp.TextContent{Text: "Updated Playtest pacing configuration."},
				},
			}, out, nil

		default:
			return nil, PlaytestSessionOutput{}, fmt.Errorf("unsupported playtest_session action %q (expected start, status, pause, resume, set_pacing, or stop)", in.Action)
		}
	}
}

func makePlaytestInputHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestInputRequest, PlaytestInputOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in PlaytestInputRequest) (*mcp.CallToolResult, PlaytestInputOutput, error) {
		if len(in.Events) == 0 {
			return nil, PlaytestInputOutput{}, fmt.Errorf("playtest_input requires at least one input event")
		}
		client, rep, err := svc.DispatchSessionCommand(ctx, in.Mode, "inject_input", map[string]any{
			"events":     in.Events,
			"stepFrames": in.StepFrames,
		})
		if err != nil {
			return nil, PlaytestInputOutput{}, err
		}
		if !rep.OK {
			return nil, PlaytestInputOutput{}, fmt.Errorf("inject_input failed: %s", rep.Error)
		}
		env, err := decodeBridgeEnvelope(rep.Result)
		if err != nil {
			return nil, PlaytestInputOutput{}, err
		}
		out := PlaytestInputOutput{
			ClientKind: client.ClientKind,
			Telemetry:  env.Telemetry,
		}
		frame := 0
		if env.Telemetry != nil {
			frame = env.Telemetry.FrameIndex
		}
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: fmt.Sprintf("Injected %d input event(s) (frame %d).", len(in.Events), frame)},
			},
		}, out, nil
	}
}

func makePlaytestStepHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestStepInput, PlaytestStepOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in PlaytestStepInput) (*mcp.CallToolResult, PlaytestStepOutput, error) {
		action := strings.ToLower(strings.TrimSpace(in.Action))
		if action == "" {
			action = "step"
		}

		switch action {
		case "step":
			frames := in.Frames
			if frames <= 0 {
				frames = 1
			}
			params := map[string]any{
				"frames": frames,
			}
			if len(in.Inputs) > 0 {
				params["inputs"] = in.Inputs
			}
			if pm := strings.ToLower(strings.TrimSpace(in.PacingMode)); pm == "headless" || pm == "copilot" {
				params["pacingMode"] = pm
			}
			if in.Pace != nil {
				params["pace"] = *in.Pace
			}
			client, rep, err := svc.DispatchSessionCommand(ctx, in.Mode, "step_frames", params)
			if err != nil {
				return nil, PlaytestStepOutput{}, err
			}
			if !rep.OK {
				return nil, PlaytestStepOutput{}, fmt.Errorf("step_frames failed: %s", rep.Error)
			}
			env, err := decodeBridgeEnvelope(rep.Result)
			if err != nil {
				return nil, PlaytestStepOutput{}, err
			}
			out := PlaytestStepOutput{
				Action:     "step",
				ClientKind: client.ClientKind,
				Telemetry:  env.Telemetry,
			}
			frame := 0
			if env.Telemetry != nil {
				frame = env.Telemetry.FrameIndex
			}
			return &mcp.CallToolResult{
				Content: []mcp.Content{
					&mcp.TextContent{Text: fmt.Sprintf("Stepped %d frame(s) to frame %d.", frames, frame)},
				},
			}, out, nil

		case "rewind":
			params := map[string]any{}
			if in.TargetFrame != nil {
				params["targetFrame"] = *in.TargetFrame
			} else {
				frames := in.Frames
				if frames <= 0 {
					frames = 1
				}
				params["frames"] = frames
			}
			client, rep, err := svc.DispatchSessionCommand(ctx, in.Mode, "rewind_frames", params)
			if err != nil {
				return nil, PlaytestStepOutput{}, err
			}
			if !rep.OK {
				return nil, PlaytestStepOutput{}, fmt.Errorf("rewind_frames failed: %s", rep.Error)
			}
			env, err := decodeBridgeEnvelope(rep.Result)
			if err != nil {
				return nil, PlaytestStepOutput{}, err
			}
			out := PlaytestStepOutput{
				Action:     "rewind",
				ClientKind: client.ClientKind,
				Telemetry:  env.Telemetry,
			}
			frame := 0
			if env.Telemetry != nil {
				frame = env.Telemetry.FrameIndex
			}
			return &mcp.CallToolResult{
				Content: []mcp.Content{
					&mcp.TextContent{Text: fmt.Sprintf("Rewound Playtest session to frame %d.", frame)},
				},
			}, out, nil

		default:
			return nil, PlaytestStepOutput{}, fmt.Errorf("unsupported playtest_step action %q (expected step or rewind)", in.Action)
		}
	}
}

func makePlaytestSnapshotHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestSnapshotInput, PlaytestSnapshotOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in PlaytestSnapshotInput) (*mcp.CallToolResult, PlaytestSnapshotOutput, error) {
		action := strings.ToLower(strings.TrimSpace(in.Action))
		var bridgeAction string
		params := map[string]any{}

		switch action {
		case "save":
			if strings.TrimSpace(in.Name) == "" {
				return nil, PlaytestSnapshotOutput{}, fmt.Errorf("snapshot name is required for action \"save\"")
			}
			bridgeAction = "snapshot_save"
			params["name"] = strings.TrimSpace(in.Name)
			if strings.TrimSpace(in.Notes) != "" {
				params["notes"] = strings.TrimSpace(in.Notes)
			}
		case "list":
			bridgeAction = "snapshot_list"
		case "restore":
			if strings.TrimSpace(in.Name) == "" {
				return nil, PlaytestSnapshotOutput{}, fmt.Errorf("snapshot name or ID is required for action \"restore\"")
			}
			bridgeAction = "snapshot_restore"
			params["nameOrId"] = strings.TrimSpace(in.Name)
		case "delete":
			if strings.TrimSpace(in.Name) == "" {
				return nil, PlaytestSnapshotOutput{}, fmt.Errorf("snapshot name or ID is required for action \"delete\"")
			}
			bridgeAction = "snapshot_delete"
			params["nameOrId"] = strings.TrimSpace(in.Name)
		default:
			return nil, PlaytestSnapshotOutput{}, fmt.Errorf("unsupported playtest_snapshot action %q (expected save, list, restore, or delete)", in.Action)
		}

		client, rep, err := svc.DispatchSessionCommand(ctx, in.Mode, bridgeAction, params)
		if err != nil {
			return nil, PlaytestSnapshotOutput{}, err
		}
		if !rep.OK {
			return nil, PlaytestSnapshotOutput{}, fmt.Errorf("%s failed: %s", bridgeAction, rep.Error)
		}
		env, err := decodeBridgeEnvelope(rep.Result)
		if err != nil {
			return nil, PlaytestSnapshotOutput{}, err
		}
		snapshots := env.Snapshots
		if snapshots == nil && env.Telemetry != nil {
			snapshots = env.Telemetry.Snapshots
		}
		out := PlaytestSnapshotOutput{
			Action:     action,
			ClientKind: client.ClientKind,
			Snapshot:   env.Snapshot,
			Snapshots:  snapshots,
			Telemetry:  env.Telemetry,
		}
		var summary string
		switch action {
		case "save":
			frame := 0
			if env.Snapshot != nil {
				frame = env.Snapshot.FrameIndex
			}
			summary = fmt.Sprintf("Saved snapshot %q at frame %d.", strings.TrimSpace(in.Name), frame)
		case "restore":
			frame := 0
			if env.Telemetry != nil {
				frame = env.Telemetry.FrameIndex
			}
			summary = fmt.Sprintf("Restored snapshot %q (now at frame %d).", strings.TrimSpace(in.Name), frame)
		case "delete":
			summary = fmt.Sprintf("Deleted snapshot %q (%d remaining).", strings.TrimSpace(in.Name), len(snapshots))
		default:
			summary = fmt.Sprintf("Found %d saved snapshot(s).", len(snapshots))
		}
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: summary},
			},
		}, out, nil
	}
}

func makePlaytestCaptureHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestCaptureInput, PlaytestCaptureOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in PlaytestCaptureInput) (*mcp.CallToolResult, PlaytestCaptureOutput, error) {
		client, rep, err := svc.DispatchSessionCommand(ctx, in.Mode, "capture_screenshot", nil)
		if err != nil {
			return nil, PlaytestCaptureOutput{}, err
		}
		if !rep.OK {
			return nil, PlaytestCaptureOutput{}, fmt.Errorf("capture_screenshot failed: %s", rep.Error)
		}
		env, err := decodeBridgeEnvelope(rep.Result)
		if err != nil {
			return nil, PlaytestCaptureOutput{}, err
		}
		if strings.TrimSpace(env.ScreenshotDataURL) == "" {
			return nil, PlaytestCaptureOutput{}, fmt.Errorf("playtest client returned empty screenshot payload")
		}
		pngBytes, err := decodeDataURLBytes(env.ScreenshotDataURL)
		if err != nil {
			return nil, PlaytestCaptureOutput{}, err
		}
		frameIdx := 0
		if env.Telemetry != nil {
			frameIdx = env.Telemetry.FrameIndex
		}
		filename := sanitizeCaptureFilename(in.Filename, fmt.Sprintf("playtest_frame_%d.png", frameIdx), ".png")
		saved, err := svc.SaveCaptureBytes(filename, "image/png", pngBytes)
		if err != nil {
			return nil, PlaytestCaptureOutput{}, err
		}

		out := PlaytestCaptureOutput{
			ClientKind: client.ClientKind,
			Capture:    &saved,
			Telemetry:  env.Telemetry,
		}
		text := fmt.Sprintf("Captured Playtest screenshot at frame %d.\nFile: %s\nResource: %s", frameIdx, saved.FilePath, saved.ResourceURI)
		return &mcp.CallToolResult{
			Content: []mcp.Content{
				&mcp.TextContent{Text: text},
				&mcp.ResourceLink{
					URI:      saved.ResourceURI,
					Name:     saved.Filename,
					MIMEType: saved.MimeType,
				},
			},
		}, out, nil
	}
}

func makePlaytestDvrHandler(svc *playtest.Service) mcp.ToolHandlerFor[PlaytestDvrInput, PlaytestDvrOutput] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, in PlaytestDvrInput) (*mcp.CallToolResult, PlaytestDvrOutput, error) {
		action := strings.ToLower(strings.TrimSpace(in.Action))
		if action == "" {
			action = "status"
		}

		switch action {
		case "start":
			client, rep, err := svc.DispatchSessionCommand(ctx, in.Mode, "dvr_start", nil)
			if err != nil {
				return nil, PlaytestDvrOutput{}, err
			}
			if !rep.OK {
				return nil, PlaytestDvrOutput{}, fmt.Errorf("dvr_start failed: %s", rep.Error)
			}
			env, err := decodeBridgeEnvelope(rep.Result)
			if err != nil {
				return nil, PlaytestDvrOutput{}, err
			}
			out := PlaytestDvrOutput{
				Action:     "start",
				ClientKind: client.ClientKind,
				Telemetry:  env.Telemetry,
			}
			return &mcp.CallToolResult{
				Content: []mcp.Content{
					&mcp.TextContent{Text: "Started Playtest DVR recording."},
				},
			}, out, nil

		case "stop":
			client, rep, err := svc.DispatchSessionCommand(ctx, in.Mode, "dvr_stop", nil)
			if err != nil {
				return nil, PlaytestDvrOutput{}, err
			}
			if !rep.OK {
				return nil, PlaytestDvrOutput{}, fmt.Errorf("dvr_stop failed: %s", rep.Error)
			}
			env, err := decodeBridgeEnvelope(rep.Result)
			if err != nil {
				return nil, PlaytestDvrOutput{}, err
			}
			out := PlaytestDvrOutput{
				Action:     "stop",
				ClientKind: client.ClientKind,
				Telemetry:  env.Telemetry,
			}
			return &mcp.CallToolResult{
				Content: []mcp.Content{
					&mcp.TextContent{Text: "Stopped Playtest DVR recording."},
				},
			}, out, nil

		case "status":
			client, rep, err := svc.DispatchSessionCommand(ctx, in.Mode, "get_telemetry", nil)
			if err != nil {
				return nil, PlaytestDvrOutput{}, err
			}
			if !rep.OK {
				return nil, PlaytestDvrOutput{}, fmt.Errorf("dvr status failed: %s", rep.Error)
			}
			env, err := decodeBridgeEnvelope(rep.Result)
			if err != nil {
				return nil, PlaytestDvrOutput{}, err
			}
			out := PlaytestDvrOutput{
				Action:     "status",
				ClientKind: client.ClientKind,
				Telemetry:  env.Telemetry,
			}
			return &mcp.CallToolResult{
				Content: []mcp.Content{
					&mcp.TextContent{Text: "Fetched Playtest DVR status."},
				},
			}, out, nil

		case "export":
			exportMode := strings.ToLower(strings.TrimSpace(in.ExportMode))
			if exportMode != "inspection" {
				exportMode = "realtime"
			}
			filename := sanitizeCaptureFilename(in.Filename, fmt.Sprintf("playtest_dvr_%s.mp4", exportMode), ".mp4")
			params := map[string]any{
				"exportMode": exportMode,
				"filename":   filename,
			}
			if in.StartFrame != nil {
				params["startFrame"] = *in.StartFrame
			}
			if in.EndFrame != nil {
				params["endFrame"] = *in.EndFrame
			}
			client, rep, err := svc.DispatchSessionCommand(ctx, in.Mode, "dvr_export", params)
			if err != nil {
				return nil, PlaytestDvrOutput{}, err
			}
			if !rep.OK {
				return nil, PlaytestDvrOutput{}, fmt.Errorf("dvr_export failed: %s", rep.Error)
			}
			env, err := decodeBridgeEnvelope(rep.Result)
			if err != nil {
				return nil, PlaytestDvrOutput{}, err
			}
			if env.Capture == nil {
				return nil, PlaytestDvrOutput{}, fmt.Errorf("dvr_export succeeded without staged capture metadata")
			}
			out := PlaytestDvrOutput{
				Action:              "export",
				ClientKind:          client.ClientKind,
				ExportMode:          exportMode,
				Capture:             env.Capture,
				DurationSec:         env.DurationSec,
				RealtimeDurationSec: env.RealtimeDurationSec,
				FrameCount:          env.FrameCount,
				Width:               env.Width,
				Height:              env.Height,
				Telemetry:           env.Telemetry,
			}
			text := fmt.Sprintf(
				"Exported Playtest DVR MP4 (%s, %d frames, %.2fs).\nFile: %s\nResource: %s",
				exportMode,
				env.FrameCount,
				env.DurationSec,
				env.Capture.FilePath,
				env.Capture.ResourceURI,
			)
			return &mcp.CallToolResult{
				Content: []mcp.Content{
					&mcp.TextContent{Text: text},
					&mcp.ResourceLink{
						URI:      env.Capture.ResourceURI,
						Name:     env.Capture.Filename,
						MIMEType: env.Capture.MimeType,
					},
				},
			}, out, nil

		default:
			return nil, PlaytestDvrOutput{}, fmt.Errorf("unsupported playtest_dvr action %q (expected start, stop, export, or status)", in.Action)
		}
	}
}
