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
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/danicat/game-studio/mcp/playtest"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestSanitizeCaptureFilename(t *testing.T) {
	cases := []struct {
		raw      string
		fallback string
		ext      string
		want     string
	}{
		{"Shot.PNG", "playtest_frame.png", ".png", "Shot.png"},
		{"my.clip.MP4", "playtest_dvr.mp4", ".mp4", "my_clip.mp4"},
		{"frame", "playtest_frame.png", ".png", "frame.png"},
		{"  weird name!.Png ", "playtest_frame.png", ".png", "weird_name.png"},
		{"...", "playtest_frame.png", ".png", "playtest_frame.png"},
		{"", "playtest_frame.png", ".png", "playtest_frame.png"},
	}
	for _, tc := range cases {
		got := sanitizeCaptureFilename(tc.raw, tc.fallback, tc.ext)
		if got != tc.want {
			t.Errorf("sanitizeCaptureFilename(%q, %q, %q) = %q, want %q", tc.raw, tc.fallback, tc.ext, got, tc.want)
		}
	}
}

func TestBuildCaptureToolContentT0332(t *testing.T) {
	// Local FilePath present -> emit ONLY File: <path>, no Resource: and no ResourceLink
	local := buildCaptureToolContent("Captured frame.", &playtest.SaveCaptureOutput{
		Filename:    "frame.png",
		MimeType:    "image/png",
		FilePath:    "/tmp/captures/frame.png",
		ResourceURI: "playtest://captures/abc/frame.png",
	})
	if len(local) != 1 {
		t.Fatalf("expected 1 content block when FilePath present, got %d", len(local))
	}
	txt, ok := local[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected TextContent, got %T", local[0])
	}
	if !strings.Contains(txt.Text, "File: /tmp/captures/frame.png") || strings.Contains(txt.Text, "Resource:") {
		t.Fatalf("unexpected local T-0332 content: %q", txt.Text)
	}

	// No local FilePath -> fall back to Resource: + ResourceLink
	remote := buildCaptureToolContent("Captured frame.", &playtest.SaveCaptureOutput{
		Filename:    "frame.png",
		MimeType:    "image/png",
		ResourceURI: "playtest://captures/abc/frame.png",
	})
	if len(remote) != 2 {
		t.Fatalf("expected 2 content blocks for remote fallback, got %d", len(remote))
	}
	if rtxt, ok := remote[0].(*mcp.TextContent); !ok || !strings.Contains(rtxt.Text, "Resource: playtest://captures/abc/frame.png") {
		t.Fatalf("expected Resource: fallback text, got %+v", remote[0])
	}
	if rl, ok := remote[1].(*mcp.ResourceLink); !ok || rl.URI != "playtest://captures/abc/frame.png" {
		t.Fatalf("expected ResourceLink fallback, got %+v", remote[1])
	}
}

func assertT0332LocalPointer(t *testing.T, res *mcp.CallToolResult, expectedPath string) {
	t.Helper()
	if len(res.Content) != 1 {
		t.Fatalf("expected single TextContent block for local capture (T-0332), got %d blocks", len(res.Content))
	}
	txt, ok := res.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected TextContent, got %T", res.Content[0])
	}
	if !strings.Contains(txt.Text, "File: "+expectedPath) {
		t.Fatalf("expected File: %s in content, got %q", expectedPath, txt.Text)
	}
	if strings.Contains(txt.Text, "Resource:") {
		t.Fatalf("T-0332 violation: local capture must not emit Resource: alongside File:, got %q", txt.Text)
	}
}

func TestPlaytestPilotEndToEndHeadlessLoop(t *testing.T) {
	if _, _, err := playtest.FindHeadlessBrowserBinary(); err != nil {
		t.Skipf("skipping headless Chromium E2E test: %v", err)
	}

	svc, err := playtest.NewService(playtest.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer func() { _ = svc.Close() }()

	srv := NewServer(svc)
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	serverSession, err := srv.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	defer func() { _ = serverSession.Close() }()

	client := mcp.NewClient(&mcp.Implementation{Name: "test-pilot-client", Version: "1.0.0"}, nil)
	clientSession, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	defer func() { _ = clientSession.Close() }()

	call := func(name string, args map[string]any) *mcp.CallToolResult {
		t.Helper()
		res, callErr := clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name:      name,
			Arguments: args,
		})
		if callErr != nil {
			t.Fatalf("CallTool(%s) transport error: %v", name, callErr)
		}
		if res.IsError {
			t.Fatalf("CallTool(%s) returned error: %+v", name, res.Content)
		}
		return res
	}

	decodeStructured := func(res *mcp.CallToolResult, dst any) {
		t.Helper()
		raw, err := json.Marshal(res.StructuredContent)
		if err != nil {
			t.Fatalf("marshal StructuredContent: %v", err)
		}
		if err := json.Unmarshal(raw, dst); err != nil {
			t.Fatalf("unmarshal StructuredContent: %v", err)
		}
	}

	capturePNG := func(filename string) ([]byte, *mcp.CallToolResult, PlaytestCaptureOutput) {
		t.Helper()
		res := call("playtest_capture", map[string]any{"filename": filename})
		var out PlaytestCaptureOutput
		decodeStructured(res, &out)
		if out.Capture == nil || out.Capture.FilePath == "" {
			t.Fatalf("expected staged PNG capture, got %+v", out.Capture)
		}
		assertT0332LocalPointer(t, res, out.Capture.FilePath)
		data, err := os.ReadFile(out.Capture.FilePath)
		if err != nil || len(data) < 16 || !bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G'}) {
			t.Fatalf("captured PNG invalid: err=%v len=%d", err, len(data))
		}
		return data, res, out
	}

	// 1. Start headless demo session (paused for deterministic stepping)
	startRes := call("playtest_session", map[string]any{
		"action":        "start",
		"mode":          "headless",
		"demo":          true,
		"initialPaused": true,
		"pacingMode":    "headless",
	})
	var startOut PlaytestSessionOutput
	decodeStructured(startRes, &startOut)
	if startOut.ClientKind != "headless" || startOut.Telemetry == nil || !startOut.Telemetry.Paused {
		t.Fatalf("expected paused headless session, got %+v", startOut)
	}

	// 2. Start DVR recording and inject keyboard + mouse + gamepad inputs while stepping
	call("playtest_dvr", map[string]any{"action": "start"})
	inRes := call("playtest_input", map[string]any{
		"events": []map[string]any{
			{"kind": "mouse", "action": "click", "x": 320, "y": 180},
			{"kind": "gamepad", "action": "set", "axes": map[string]any{"leftX": 0.5}, "buttons": map[string]any{"a": true}},
			{"kind": "key", "action": "press", "code": "ArrowRight", "frame": 0, "durationFrames": 10},
		},
		"stepFrames": 12,
	})
	var inOut PlaytestInputOutput
	decodeStructured(inRes, &inOut)
	if inOut.Telemetry == nil || inOut.Telemetry.FrameIndex < 12 {
		t.Fatalf("expected frame >= 12 after input+step, got %+v", inOut.Telemetry)
	}

	// 3. Save named branching snapshot "checkpoint-branch" and capture baseline PNG
	snapSaveRes := call("playtest_snapshot", map[string]any{
		"action": "save",
		"name":   "checkpoint-branch",
		"notes":  "Before testing left vs right branches",
	})
	var snapSaveOut PlaytestSnapshotOutput
	decodeStructured(snapSaveRes, &snapSaveOut)
	if snapSaveOut.Snapshot == nil || snapSaveOut.Snapshot.Name != "checkpoint-branch" {
		t.Fatalf("expected saved snapshot checkpoint-branch, got %+v", snapSaveOut)
	}
	checkpointFrame := snapSaveOut.Snapshot.FrameIndex
	checkpointPng, _, _ := capturePNG("checkpoint.png")

	// 4. Branch A: step 15 frames holding ArrowRight and verify canvas diverged
	branchARes := call("playtest_step", map[string]any{
		"action": "step",
		"frames": 15,
		"inputs": []map[string]any{
			{"kind": "key", "action": "hold", "code": "ArrowRight", "frame": 0, "durationFrames": 15},
		},
	})
	var branchAOut PlaytestStepOutput
	decodeStructured(branchARes, &branchAOut)
	if branchAOut.Telemetry == nil || branchAOut.Telemetry.FrameIndex != checkpointFrame+15 {
		t.Fatalf("expected frame %d after branch A, got %+v", checkpointFrame+15, branchAOut.Telemetry)
	}
	branchAPng, _, _ := capturePNG("branch_a.png")
	if bytes.Equal(checkpointPng, branchAPng) {
		t.Fatalf("expected Branch A canvas PNG to diverge from checkpoint")
	}

	// 5. Restore snapshot and verify both frame index AND rendered canvas pixels match checkpoint
	restoreRes := call("playtest_snapshot", map[string]any{
		"action": "restore",
		"name":   "checkpoint-branch",
	})
	var restoreOut PlaytestSnapshotOutput
	decodeStructured(restoreRes, &restoreOut)
	if restoreOut.Telemetry == nil || restoreOut.Telemetry.FrameIndex != checkpointFrame {
		t.Fatalf("expected restored frame %d, got %+v", checkpointFrame, restoreOut.Telemetry)
	}
	restoredPng, _, _ := capturePNG("restored.png")
	if !bytes.Equal(checkpointPng, restoredPng) {
		t.Fatalf("expected restored canvas PNG to match checkpoint pixel-for-pixel")
	}

	// 6. Branch B: step 10 frames holding ArrowLeft, then rewind 4 frames, verify divergence from Branch A
	call("playtest_step", map[string]any{
		"action": "step",
		"frames": 10,
		"inputs": []map[string]any{
			{"kind": "key", "action": "hold", "code": "ArrowLeft", "frame": 0, "durationFrames": 10},
		},
	})
	rewindRes := call("playtest_step", map[string]any{
		"action": "rewind",
		"frames": 4,
	})
	var rewindOut PlaytestStepOutput
	decodeStructured(rewindRes, &rewindOut)
	if rewindOut.Telemetry == nil || rewindOut.Telemetry.FrameIndex != checkpointFrame+6 {
		t.Fatalf("expected frame %d after rewind, got %+v", checkpointFrame+6, rewindOut.Telemetry)
	}
	branchBPng, _, _ := capturePNG("branch_b_check.png")
	if bytes.Equal(branchAPng, branchBPng) || bytes.Equal(checkpointPng, branchBPng) {
		t.Fatalf("expected Branch B canvas PNG to diverge from both checkpoint and Branch A")
	}

	// 7. Stop DVR and export MP4 clip (T-0332 single pointer check)
	call("playtest_dvr", map[string]any{"action": "stop"})
	dvrRes := call("playtest_dvr", map[string]any{
		"action":     "export",
		"exportMode": "realtime",
		"filename":   "branch_b_clip.mp4",
	})
	var dvrOut PlaytestDvrOutput
	decodeStructured(dvrRes, &dvrOut)
	if dvrOut.Capture == nil || dvrOut.Capture.FilePath == "" {
		t.Fatalf("expected staged MP4 capture, got %+v", dvrOut)
	}
	assertT0332LocalPointer(t, dvrRes, dvrOut.Capture.FilePath)
	mp4Bytes, err := os.ReadFile(dvrOut.Capture.FilePath)
	if err != nil || len(mp4Bytes) < 64 || !bytes.Contains(mp4Bytes[:64], []byte("ftyp")) {
		t.Fatalf("exported MP4 file invalid: err=%v len=%d", err, len(mp4Bytes))
	}

	// 8. Delete snapshot and stop session cleanly
	delRes := call("playtest_snapshot", map[string]any{
		"action": "delete",
		"name":   "checkpoint-branch",
	})
	var delOut PlaytestSnapshotOutput
	decodeStructured(delRes, &delOut)
	if len(delOut.Snapshots) != 0 {
		t.Fatalf("expected 0 snapshots after delete, got %d", len(delOut.Snapshots))
	}

	call("playtest_session", map[string]any{"action": "stop"})
}

func TestPlaytestPilotRealEbitengineWasmBranching(t *testing.T) {
	if _, _, err := playtest.FindHeadlessBrowserBinary(); err != nil {
		t.Skipf("skipping real Ebitengine WASM E2E test: %v", err)
	}

	demoWS, err := filepath.Abs(filepath.Join("..", "examples", "playtest-demo"))
	if err != nil {
		t.Fatalf("resolve examples/playtest-demo path: %v", err)
	}
	if _, err := os.Stat(filepath.Join(demoWS, "go.mod")); err != nil {
		t.Skipf("examples/playtest-demo not found: %v", err)
	}

	svc, err := playtest.NewService(playtest.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer func() { _ = svc.Close() }()

	srv := NewServer(svc)
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	serverSession, err := srv.Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	defer func() { _ = serverSession.Close() }()

	client := mcp.NewClient(&mcp.Implementation{Name: "test-wasm-pilot", Version: "1.0.0"}, nil)
	clientSession, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	defer func() { _ = clientSession.Close() }()

	call := func(name string, args map[string]any) *mcp.CallToolResult {
		t.Helper()
		res, callErr := clientSession.CallTool(ctx, &mcp.CallToolParams{
			Name:      name,
			Arguments: args,
		})
		if callErr != nil {
			t.Fatalf("CallTool(%s) transport error: %v", name, callErr)
		}
		if res.IsError {
			t.Fatalf("CallTool(%s) returned error: %+v", name, res.Content)
		}
		return res
	}

	decodeStructured := func(res *mcp.CallToolResult, dst any) {
		t.Helper()
		raw, err := json.Marshal(res.StructuredContent)
		if err != nil {
			t.Fatalf("marshal StructuredContent: %v", err)
		}
		if err := json.Unmarshal(raw, dst); err != nil {
			t.Fatalf("unmarshal StructuredContent: %v", err)
		}
	}

	capturePNG := func(filename string) []byte {
		t.Helper()
		res := call("playtest_capture", map[string]any{"filename": filename})
		var out PlaytestCaptureOutput
		decodeStructured(res, &out)
		if out.Capture == nil || out.Capture.FilePath == "" {
			t.Fatalf("expected PNG capture, got %+v", out.Capture)
		}
		data, err := os.ReadFile(out.Capture.FilePath)
		if err != nil || len(data) < 16 || !bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G'}) {
			t.Fatalf("invalid PNG file: err=%v len=%d", err, len(data))
		}
		return data
	}

	// 1. Compile and launch real Ebitengine v2 Go WASM binary in headless mode
	startRes := call("playtest_session", map[string]any{
		"action":        "start",
		"mode":          "headless",
		"workspace":     demoWS,
		"pkg":           ".",
		"initialPaused": true,
		"pacingMode":    "headless",
	})
	var startOut PlaytestSessionOutput
	decodeStructured(startRes, &startOut)
	if startOut.BuildID == "" || startOut.Telemetry == nil {
		t.Fatalf("expected compiled WASM buildId and telemetry, got %+v", startOut)
	}
	defer call("playtest_session", map[string]any{"action": "stop"})

	// 2. Step 15 frames unthrottled (verifying virtualized performance.now() advances Ebitengine TPS)
	step0Res := call("playtest_step", map[string]any{
		"action": "step",
		"frames": 15,
	})
	var step0Out PlaytestStepOutput
	decodeStructured(step0Res, &step0Out)
	if step0Out.Telemetry == nil || step0Out.Telemetry.FrameIndex != 15 {
		t.Fatalf("expected frame 15 after initial WASM step, got %+v", step0Out.Telemetry)
	}

	// 3. Save snapshot on real Ebitengine WASM (no JS state hook -> uses clean iframe reload replay)
	snapRes := call("playtest_snapshot", map[string]any{
		"action": "save",
		"name":   "wasm-checkpoint",
	})
	var snapOut PlaytestSnapshotOutput
	decodeStructured(snapRes, &snapOut)
	if snapOut.Snapshot == nil || snapOut.Snapshot.HasStateHook {
		t.Fatalf("expected non-hook WASM snapshot, got %+v", snapOut.Snapshot)
	}
	checkpointPng := capturePNG("wasm_checkpoint.png")

	// 4. Branch A: hold ArrowRight for 20 frames and confirm real Ebitengine canvas changed
	call("playtest_step", map[string]any{
		"action": "step",
		"frames": 20,
		"inputs": []map[string]any{
			{"kind": "key", "action": "hold", "code": "ArrowRight", "frame": 0, "durationFrames": 20},
		},
	})
	branchAPng := capturePNG("wasm_branch_a.png")
	if bytes.Equal(checkpointPng, branchAPng) {
		t.Fatalf("real Ebitengine WASM Branch A did not visibly advance after 20 frames of ArrowRight")
	}

	// 5. Restore snapshot via clean iframe reload + deterministic replay
	restoreRes := call("playtest_snapshot", map[string]any{
		"action": "restore",
		"name":   "wasm-checkpoint",
	})
	var restoreOut PlaytestSnapshotOutput
	decodeStructured(restoreRes, &restoreOut)
	if restoreOut.Telemetry == nil || restoreOut.Telemetry.FrameIndex != 15 {
		t.Fatalf("expected restored WASM frame 15, got %+v", restoreOut.Telemetry)
	}

	// 6. Branch B: hold ArrowLeft + Space for 20 frames and confirm Branch B diverges from Branch A
	call("playtest_step", map[string]any{
		"action": "step",
		"frames": 20,
		"inputs": []map[string]any{
			{"kind": "key", "action": "hold", "code": "ArrowLeft", "frame": 0, "durationFrames": 20},
			{"kind": "key", "action": "hold", "code": "Space", "frame": 2, "durationFrames": 6},
		},
	})
	branchBPng := capturePNG("wasm_branch_b.png")
	if bytes.Equal(branchAPng, branchBPng) {
		t.Fatalf("real Ebitengine WASM Branch B did not diverge from Branch A after clean reload restore")
	}
}
