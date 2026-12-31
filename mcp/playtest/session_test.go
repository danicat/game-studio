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

package playtest

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestSessionBridgeRoutingAndDispatch(t *testing.T) {
	bridge := NewSessionBridge()

	// Register headless first, then live UI
	bridge.Register(SessionClientInfo{
		ClientID:   "headless-1",
		ClientKind: "headless",
		Mode:       "headless",
	})
	bridge.Register(SessionClientInfo{
		ClientID:   "ui-1",
		ClientKind: "ui",
		Mode:       "copilot",
	})

	// Unspecified preferred mode prefers live side-panel UI
	resolved, ok := bridge.ResolveClient("")
	if !ok || resolved.ClientID != "ui-1" {
		t.Fatalf("expected live ui-1 when mode unset, got %+v (ok=%t)", resolved, ok)
	}

	// Explicit headless picks headless-1
	resolved, ok = bridge.ResolveClient("headless")
	if !ok || resolved.ClientID != "headless-1" {
		t.Fatalf("expected headless-1 for headless mode, got %+v (ok=%t)", resolved, ok)
	}

	// Dispatch + Poll + Reply round-trip
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	go func() {
		cmd, exists := bridge.Poll(ctx, "headless-1", 2*time.Second)
		if !exists || cmd == nil {
			return
		}
		bridge.Reply(SessionReply{
			ID:     cmd.ID,
			OK:     true,
			Result: json.RawMessage(`{"frame":42}`),
		})
	}()

	rep, err := bridge.Dispatch(ctx, "headless-1", "step_frames", map[string]any{"frames": 5})
	if err != nil {
		t.Fatalf("Dispatch failed: %v", err)
	}
	if !rep.OK || !strings.Contains(string(rep.Result), `"frame":42`) {
		t.Fatalf("unexpected reply: %+v", rep)
	}

	// Unregister removes client cleanly
	bridge.Unregister("ui-1")
	resolved, ok = bridge.ResolveClient("")
	if !ok || resolved.ClientID != "headless-1" {
		t.Fatalf("expected fallback to headless-1 after ui-1 unregistered, got %+v", resolved)
	}
}

func TestSessionBridgeUnregisterFailsDequeuedInFlightAndCleansWaiters(t *testing.T) {
	bridge := NewSessionBridge()
	bridge.Register(SessionClientInfo{
		ClientID:   "ui-inflight",
		ClientKind: "ui",
		Mode:       "copilot",
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// Start Dispatch in background; poll (dequeue) the command, then Unregister BEFORE replying.
	errCh := make(chan error, 1)
	repCh := make(chan SessionReply, 1)
	go func() {
		rep, err := bridge.Dispatch(ctx, "ui-inflight", "step_frames", map[string]any{"frames": 1})
		if err != nil {
			errCh <- err
			return
		}
		repCh <- rep
	}()

	cmd, exists := bridge.Poll(ctx, "ui-inflight", 2*time.Second)
	if !exists || cmd == nil {
		t.Fatalf("expected dequeued command, got exists=%t cmd=%v", exists, cmd)
	}

	// Disconnect while command is already dequeued and in-flight
	bridge.Unregister("ui-inflight")

	select {
	case err := <-errCh:
		t.Fatalf("unexpected Dispatch transport error: %v", err)
	case rep := <-repCh:
		if rep.OK || !strings.Contains(rep.Error, "disconnected") {
			t.Fatalf("expected disconnected failure reply for dequeued command, got %+v", rep)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("Dispatch hung instead of failing when client unregistered mid-command")
	}

	// Verify WaitForClient cleans up its waiter slice on timeout
	waitCtx, waitCancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer waitCancel()
	if err := bridge.WaitForClient(waitCtx, "never-registers"); err == nil {
		t.Fatalf("expected timeout error from WaitForClient")
	}
	bridge.mu.Lock()
	remaining := len(bridge.waiters["never-registers"])
	bridge.mu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected 0 leaked waiters after WaitForClient timeout, got %d", remaining)
	}
}

func TestSessionBridgeHTTPEndpointsAndRunnerBootstrapParams(t *testing.T) {
	svc, err := NewService(Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer func() { _ = svc.Close() }()

	// 1. Verify runner HTML forwards paused, pacingMode, and pace
	runnerURL := svc.Origin() + "/playtest/runner?demo=1&paused=1&pacingMode=headless&pace=0.5&token=" + svc.Token()
	resp, err := http.Get(runnerURL)
	if err != nil {
		t.Fatalf("GET runner failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for runner HTML, got %d", resp.StatusCode)
	}
	html := string(body)
	if !strings.Contains(html, `"initialPaused":true`) || !strings.Contains(html, `"pacingMode":"headless"`) || !strings.Contains(html, `"pace":0.5`) {
		t.Fatalf("runner HTML missing expected bootstrap config fields")
	}

	// 2. Verify /playtest/session/register rejects missing token
	badReq, _ := http.NewRequest(http.MethodPost, svc.Origin()+"/playtest/session/register", bytes.NewBufferString(`{"clientId":"c1"}`))
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatalf("unauthenticated register request failed: %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 without token, got %d", badResp.StatusCode)
	}

	// 3. Register + Poll (204 on empty queue) + Unregister with valid token
	regReq, _ := http.NewRequest(http.MethodPost, svc.Origin()+"/playtest/session/register", bytes.NewBufferString(`{"clientId":"c-http","clientKind":"ui","mode":"copilot"}`))
	regReq.Header.Set("Authorization", "Bearer "+svc.Token())
	regResp, err := http.DefaultClient.Do(regReq)
	if err != nil {
		t.Fatalf("register request failed: %v", err)
	}
	_ = regResp.Body.Close()
	if regResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from register, got %d", regResp.StatusCode)
	}

	pollReq, _ := http.NewRequest(http.MethodGet, svc.Origin()+"/playtest/session/poll?clientId=c-http&timeoutMs=150", nil)
	pollReq.Header.Set("X-Playtest-Token", svc.Token())
	pollResp, err := http.DefaultClient.Do(pollReq)
	if err != nil {
		t.Fatalf("poll request failed: %v", err)
	}
	_ = pollResp.Body.Close()
	if pollResp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 from empty poll, got %d", pollResp.StatusCode)
	}
}

func TestSessionBridgeReplyRefreshesLastSeenPendingSkipsEvictionAndUnregisterWakesPoll(t *testing.T) {
	bridge := NewSessionBridge()
	bridge.Register(SessionClientInfo{
		ClientID:   "c-long",
		ClientKind: "ui",
		Mode:       "copilot",
	})

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	// Dispatch a command and dequeue it
	repCh := make(chan SessionReply, 1)
	go func() {
		rep, err := bridge.Dispatch(ctx, "c-long", "step_frames", map[string]any{"frames": 10})
		if err == nil {
			repCh <- rep
		}
	}()

	cmd, exists := bridge.Poll(ctx, "c-long", 2*time.Second)
	if !exists || cmd == nil {
		t.Fatalf("expected command, got exists=%t cmd=%v", exists, cmd)
	}

	// Age LastSeen past sessionClientStaleAfter while command is still pending
	staleTime := time.Now().UTC().Add(-sessionClientStaleAfter - 10*time.Second)
	bridge.mu.Lock()
	bridge.clients["c-long"].info.LastSeen = staleTime
	bridge.mu.Unlock()

	// ListClients must NOT evict c-long because it has an in-flight pending command
	clients := bridge.ListClients()
	if len(clients) != 1 || clients[0].ClientID != "c-long" {
		t.Fatalf("expected c-long with in-flight pending command to stay registered, got %+v", clients)
	}

	// Reply must refresh LastSeen so c-long remains healthy after completing the command
	if !bridge.Reply(SessionReply{ID: cmd.ID, OK: true}) {
		t.Fatalf("expected Reply to match pending command %s", cmd.ID)
	}
	<-repCh

	bridge.mu.Lock()
	refreshedLastSeen := bridge.clients["c-long"].info.LastSeen
	bridge.mu.Unlock()
	if !refreshedLastSeen.After(staleTime) {
		t.Fatalf("expected Reply to refresh LastSeen past %v, got %v", staleTime, refreshedLastSeen)
	}

	// Active long Poll (15s) must exit immediately when Unregister is called
	pollDone := make(chan bool, 1)
	go func() {
		c, ok := bridge.Poll(context.Background(), "c-long", 15*time.Second)
		pollDone <- (c == nil && !ok)
	}()

	// Wait briefly so Poll enters its select wait
	time.Sleep(30 * time.Millisecond)
	start := time.Now()
	bridge.Unregister("c-long")

	select {
	case exitedCleanly := <-pollDone:
		if !exitedCleanly {
			t.Fatalf("expected Poll to return (nil, false) after Unregister")
		}
		if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
			t.Fatalf("expected Unregister to wake Poll immediately, took %v", elapsed)
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("Poll hung instead of exiting immediately on Unregister")
	}
}
