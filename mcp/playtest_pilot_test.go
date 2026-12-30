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
	"strings"
	"testing"
	"time"

	"github.com/danicat/game-studio/mcp/playtest"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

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

	// 3. Save named branching snapshot "checkpoint-branch"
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

	// 4. Branch A: step 15 frames holding ArrowRight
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

	// 5. Restore snapshot and verify frame jumped back to checkpointFrame
	restoreRes := call("playtest_snapshot", map[string]any{
		"action": "restore",
		"name":   "checkpoint-branch",
	})
	var restoreOut PlaytestSnapshotOutput
	decodeStructured(restoreRes, &restoreOut)
	if restoreOut.Telemetry == nil || restoreOut.Telemetry.FrameIndex != checkpointFrame {
		t.Fatalf("expected restored frame %d, got %+v", checkpointFrame, restoreOut.Telemetry)
	}

	// 6. Branch B: step 10 frames holding ArrowLeft, then rewind 4 frames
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

	// 7. Capture on-demand PNG screenshot via canonical staged file pointer standard
	capRes := call("playtest_capture", map[string]any{
		"filename": "branch_b_check.png",
	})
	var capOut PlaytestCaptureOutput
	decodeStructured(capRes, &capOut)
	if capOut.Capture == nil || !strings.HasPrefix(capOut.Capture.ResourceURI, "playtest://captures/") {
		t.Fatalf("expected canonical playtest://captures/ URI, got %+v", capOut.Capture)
	}
	pngBytes, err := os.ReadFile(capOut.Capture.FilePath)
	if err != nil || len(pngBytes) < 16 || !bytes.HasPrefix(pngBytes, []byte{0x89, 'P', 'N', 'G'}) {
		t.Fatalf("captured PNG file invalid: err=%v len=%d", err, len(pngBytes))
	}
	var sawResourceLink bool
	for _, block := range capRes.Content {
		if rl, ok := block.(*mcp.ResourceLink); ok && rl.URI == capOut.Capture.ResourceURI {
			sawResourceLink = true
		}
	}
	if !sawResourceLink {
		t.Fatalf("expected ResourceLink for %s in playtest_capture response", capOut.Capture.ResourceURI)
	}

	// 8. Stop DVR and export MP4 clip
	call("playtest_dvr", map[string]any{"action": "stop"})
	dvrRes := call("playtest_dvr", map[string]any{
		"action":     "export",
		"exportMode": "realtime",
		"filename":   "branch_b_clip.mp4",
	})
	var dvrOut PlaytestDvrOutput
	decodeStructured(dvrRes, &dvrOut)
	if dvrOut.Capture == nil || !strings.HasPrefix(dvrOut.Capture.ResourceURI, "playtest://captures/") {
		t.Fatalf("expected staged MP4 capture, got %+v", dvrOut)
	}
	mp4Bytes, err := os.ReadFile(dvrOut.Capture.FilePath)
	if err != nil || len(mp4Bytes) < 64 || !bytes.Contains(mp4Bytes[:64], []byte("ftyp")) {
		t.Fatalf("exported MP4 file invalid: err=%v len=%d", err, len(mp4Bytes))
	}

	// 9. Delete snapshot and stop session cleanly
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
