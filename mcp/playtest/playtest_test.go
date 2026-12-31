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
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/danicat/mcp-app-kit/auth"
	"github.com/danicat/mcp-app-kit/auth/gemini"
	"github.com/danicat/mcp-app-kit/bind"
	"github.com/danicat/mcp-app-kit/settings"
	"google.golang.org/genai"
)

func isolatePlaytestTestEnv(t *testing.T) string {
	t.Helper()
	cleanHome := t.TempDir()
	for _, key := range []string{
		"GEMINI_API_KEY",
		"GOOGLE_API_KEY",
		"GOOGLE_CLOUD_PROJECT",
		"GCP_PROJECT",
		"GOOGLE_CLOUD_LOCATION",
		"GOOGLE_CLOUD_REGION",
		"GOOGLE_GENAI_USE_ENTERPRISE",
		"GOOGLE_GENAI_USE_VERTEXAI",
		"GOOGLE_APPLICATION_CREDENTIALS",
		"GOOGLE_GEMINI_BASE_URL",
		"GOOGLE_VERTEX_BASE_URL",
		"PLUGIN_DATA",
		"PLUGIN_ROOT",
		"AGY_GAME_STUDIO_ALLOWED_ROOTS",
		"AGY_PLAYTEST_APP_HTML",
	} {
		t.Setenv(key, "")
	}
	t.Setenv("HOME", cleanHome)
	t.Setenv("USERPROFILE", cleanHome)
	t.Setenv("GOTELEMETRY", "off")
	telemetryDir := filepath.Join(cleanHome, "Library", "Application Support", "go", "telemetry")
	_ = os.MkdirAll(telemetryDir, 0o755)
	_ = os.WriteFile(filepath.Join(telemetryDir, "mode"), []byte("off\n"), 0o644)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(cleanHome, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(cleanHome, ".cache"))
	t.Setenv("APPDATA", filepath.Join(cleanHome, "AppData", "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(cleanHome, "AppData", "Local"))
	t.Setenv("CLOUDSDK_CONFIG", filepath.Join(cleanHome, ".config", "gcloud"))
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", filepath.Join(cleanHome, "nonexistent_adc.json"))
	return cleanHome
}

func TestWorkspaceAndPackageDiscovery(t *testing.T) {
	tmp := t.TempDir()
	ws := filepath.Join(tmp, "mygame")
	cmdGame := filepath.Join(ws, "cmd", "game")
	if err := os.MkdirAll(cmdGame, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "go.mod"), []byte("module example.com/mygame\n\ngo 1.26\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cmdGame, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	fileURI := "file://" + filepath.ToSlash(ws)
	if runtime.GOOS == "windows" {
		fileURI = "file:///" + filepath.ToSlash(ws)
	}
	norm, err := NormalizeWorkspacePath(fileURI)
	if err != nil {
		t.Fatalf("NormalizeWorkspacePath(file://): %v", err)
	}
	if norm != filepath.Clean(ws) {
		t.Fatalf("expected %q, got %q", ws, norm)
	}

	pkg, err := DiscoverMainPackage(ws, "")
	if err != nil {
		t.Fatalf("DiscoverMainPackage failed: %v", err)
	}
	if pkg != "." {
		t.Fatalf("expected root '.', got %q", pkg)
	}
	explicitPkg, err := DiscoverMainPackage(ws, "cmd/game")
	if err != nil || explicitPkg != "./cmd/game" {
		t.Fatalf("expected explicit ./cmd/game, got (%q, %v)", explicitPkg, err)
	}

	// Traversal & absolute package rejection
	for _, bad := range []string{"../escape", "/etc", "cmd/../../etc"} {
		if _, err := DiscoverMainPackage(ws, bad); err == nil {
			t.Fatalf("expected error for bad package %q", bad)
		}
	}

	// Symlink escape rejection
	outside := filepath.Join(tmp, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(ws, "evil-link")
	if err := os.Symlink(outside, linkPath); err == nil {
		if _, err := DiscoverMainPackage(ws, "evil-link"); err == nil {
			t.Fatalf("expected symlink escape error for evil-link")
		}
	}
}

func TestStateAndCapturesAndHTTPBridge(t *testing.T) {
	isolatePlaytestTestEnv(t)
	dataDir := filepath.Join(t.TempDir(), "data")
	svc, err := NewService(Config{
		DataDir:      dataDir,
		BuildTimeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer func() { _ = svc.Close() }()

	if !strings.HasPrefix(svc.Origin(), "http://127.0.0.1:") {
		t.Fatalf("expected loopback origin, got %q", svc.Origin())
	}

	// Settings persistence & DVR duration clamping roundtrip via canonical settings.json
	initSnap, err := svc.LoadTwoTierSettings("")
	if err != nil {
		t.Fatalf("LoadTwoTierSettings failed: %v", err)
	}
	if got := initSnap.Effective["dvrDurationSec"]; got != DefaultDvrDurationSec && got != float64(DefaultDvrDurationSec) {
		t.Fatalf("expected default DvrDurationSec=%d, got %v", DefaultDvrDurationSec, got)
	}
	if ClampDvrDurationSec(0) != DefaultDvrDurationSec ||
		ClampDvrDurationSec(-5) != DefaultDvrDurationSec ||
		ClampDvrDurationSec(2) != MinDvrDurationSec ||
		ClampDvrDurationSec(300) != MaxDvrDurationSec ||
		ClampDvrDurationSec(60) != 60 {
		t.Fatalf("ClampDvrDurationSec returned unexpected values")
	}

	snap, err := svc.SaveTwoTierSettings(settings.ScopeGlobal, "", map[string]any{
		"muted":          true,
		"dvrDurationSec": 60,
		"theme":          "light",
	})
	if err != nil {
		t.Fatalf("SaveTwoTierSettings failed: %v", err)
	}
	if snap.Effective["muted"] != true || (snap.Effective["dvrDurationSec"] != 60 && snap.Effective["dvrDurationSec"] != float64(60)) || snap.Effective["theme"] != "light" {
		t.Fatalf("unexpected persisted settings: %+v", snap)
	}

	// Reload from disk to verify dvrDurationSec and theme persistence in settings.json (no preferences.json)
	reloadedSnap, err := svc.LoadTwoTierSettings("")
	if err != nil {
		t.Fatalf("LoadTwoTierSettings reload failed: %v", err)
	}
	if (reloadedSnap.Effective["dvrDurationSec"] != 60 && reloadedSnap.Effective["dvrDurationSec"] != float64(60)) || reloadedSnap.Effective["theme"] != "light" {
		t.Fatalf("expected persisted DvrDurationSec=60 and Theme=light after reload, got %+v", reloadedSnap.Effective)
	}

	// Verify clamping in SaveTwoTierSettings (<5 -> 5, >120 -> 120, 0 -> 30, invalid theme -> host)
	if stLow, err := svc.SaveTwoTierSettings(settings.ScopeGlobal, "", map[string]any{"dvrDurationSec": 2, "theme": "neon"}); err != nil || (stLow.Effective["dvrDurationSec"] != MinDvrDurationSec && stLow.Effective["dvrDurationSec"] != float64(MinDvrDurationSec)) || stLow.Effective["theme"] != DefaultTheme {
		t.Fatalf("expected clamped low DvrDurationSec=%d and Theme=%q, got %+v (err=%v)", MinDvrDurationSec, DefaultTheme, stLow, err)
	}
	if stHigh, err := svc.SaveTwoTierSettings(settings.ScopeGlobal, "", map[string]any{"dvrDurationSec": 240}); err != nil || (stHigh.Effective["dvrDurationSec"] != MaxDvrDurationSec && stHigh.Effective["dvrDurationSec"] != float64(MaxDvrDurationSec)) {
		t.Fatalf("expected clamped high DvrDurationSec=%d, got %+v (err=%v)", MaxDvrDurationSec, stHigh, err)
	}
	if stZero, err := svc.SaveTwoTierSettings(settings.ScopeGlobal, "", map[string]any{"dvrDurationSec": 0}); err != nil || (stZero.Effective["dvrDurationSec"] != DefaultDvrDurationSec && stZero.Effective["dvrDurationSec"] != float64(DefaultDvrDurationSec)) {
		t.Fatalf("expected zero DvrDurationSec to normalize to %d, got %+v (err=%v)", DefaultDvrDurationSec, stZero, err)
	}

	// Verify Go toolchain inspection reports WASM readiness in test environment
	goVer, wasmReady := InspectGoToolchain(context.Background())
	if !wasmReady || goVer == "" {
		t.Fatalf("expected wasmReady=true and non-empty goVer in Go test environment, got (%q, %v)", goVer, wasmReady)
	}

	// Save & read capture
	pngStub := []byte("\x89PNG\r\n\x1a\nstub")
	saved, err := svc.SaveCaptureBytes("bug_frame_1.png", "image/png", pngStub)
	if err != nil {
		t.Fatalf("SaveCaptureBytes failed: %v", err)
	}
	if !strings.HasPrefix(saved.ResourceURI, "playtest://captures/") {
		t.Fatalf("unexpected resourceUri: %q", saved.ResourceURI)
	}
	readBytes, mimeType, err := svc.ReadCapture(saved.CaptureID, saved.Filename)
	if err != nil {
		t.Fatalf("ReadCapture failed: %v", err)
	}
	if mimeType != "image/png" || string(readBytes) != string(pngStub) {
		t.Fatalf("ReadCapture mismatch: mime=%q len=%d", mimeType, len(readBytes))
	}

	// Reject bad capture filenames
	if _, err := svc.SaveCaptureBytes("../bad.png", "image/png", pngStub); err == nil {
		t.Fatalf("expected error for traversal capture filename")
	}

	// HTTP security & CSP headers on runner endpoint
	handler := svc.httpHandler()
	newLoopbackReq := func(method, target string, body *strings.Reader) *http.Request {
		var r *http.Request
		if body == nil {
			r = httptest.NewRequest(method, svc.Origin()+target, nil)
		} else {
			r = httptest.NewRequest(method, svc.Origin()+target, body)
		}
		return r
	}
	reqBad := newLoopbackReq(http.MethodGet, "/playtest/runner?demo=1&token=wrong", nil)
	recBad := httptest.NewRecorder()
	handler.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on bad token, got %d", recBad.Code)
	}

	reqOK := newLoopbackReq(http.MethodGet, "/playtest/runner?demo=1&dvrDurationSec=60&token="+svc.Token(), nil)
	recOK := httptest.NewRecorder()
	handler.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 on demo runner, got %d (%s)", recOK.Code, recOK.Body.String())
	}
	csp := recOK.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "'wasm-unsafe-eval'") || strings.Contains(strings.ToLower(csp), "frame-ancestors") {
		t.Fatalf("unexpected runner CSP header: %q", csp)
	}
	body := recOK.Body.String()
	if !strings.Contains(body, `id="playtest-runner-config"`) || !strings.Contains(body, "DVR_SYNC") || !strings.Contains(body, "createImageBitmap") {
		t.Fatalf("expected typed runner bootstrap config and cross-origin ImageBitmap DVR_SYNC bridge in runner HTML")
	}
	if !strings.Contains(body, "VideoEncoder") || !strings.Contains(body, "X-Playtest-Token") || !strings.Contains(body, `"dvrDurationSec":60`) {
		t.Fatalf("expected live hardware VideoEncoder DVR, X-Playtest-Token auth, and dvrDurationSec=60 in runner HTML")
	}
	if strings.Contains(body, "const maxW = 640") || strings.Contains(body, "convertToBlob") {
		t.Fatalf("runner HTML must not contain legacy 640px downscale or CPU WebP convertToBlob DVR loop")
	}

	// Compile real minimal Go WASM package (not Ebitengine, pure stdlib)
	gameDir := filepath.Join(t.TempDir(), "wasm_game")
	if err := os.MkdirAll(gameDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gameDir, "go.mod"), []byte("module example.com/wasm_game\n\ngo 1.26\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gameDir, "main.go"), []byte("package main\nimport \"fmt\"\nfunc main() { fmt.Println(\"hi wasm\") }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	buildRes, err := svc.CompileGoWasm(context.Background(), gameDir, ".")
	if err != nil {
		t.Fatalf("CompileGoWasm failed: %v", err)
	}
	if !buildRes.OK || buildRes.WasmBytes <= 0 || !strings.HasPrefix(buildRes.RunnerURL, svc.Origin()) {
		t.Fatalf("unexpected build result: %+v", buildRes)
	}

	// End-to-end non-demo WASM runner check: verify /playtest/runner injects wasmToken + wasmBinaryUrl
	// and that those exact values authorize GET /playtest/wasm with X-Playtest-Token.
	reqRealRunner := newLoopbackReq(http.MethodGet, "/playtest/runner?buildId="+buildRes.BuildID+"&token="+svc.Token(), nil)
	recRealRunner := httptest.NewRecorder()
	handler.ServeHTTP(recRealRunner, reqRealRunner)
	if recRealRunner.Code != http.StatusOK {
		t.Fatalf("expected 200 on non-demo /playtest/runner, got %d (%s)", recRealRunner.Code, recRealRunner.Body.String())
	}
	realBody := recRealRunner.Body.String()
	const cfgStartTag = `<script id="playtest-runner-config" type="application/json">`
	startIdx := strings.Index(realBody, cfgStartTag)
	if startIdx < 0 {
		t.Fatalf("non-demo runner HTML missing #playtest-runner-config script tag")
	}
	afterStart := realBody[startIdx+len(cfgStartTag):]
	endIdx := strings.Index(afterStart, "</script>")
	if endIdx < 0 {
		t.Fatalf("non-demo runner HTML missing closing </script> for #playtest-runner-config")
	}
	var parsedCfg struct {
		DemoMode      bool   `json:"demoMode"`
		WasmBinaryURL string `json:"wasmBinaryUrl"`
		WasmToken     string `json:"wasmToken"`
	}
	if err := json.Unmarshal([]byte(afterStart[:endIdx]), &parsedCfg); err != nil {
		t.Fatalf("unmarshal runner bootstrap config JSON: %v", err)
	}
	if parsedCfg.DemoMode || parsedCfg.WasmBinaryURL != "/playtest/wasm?buildId="+buildRes.BuildID || parsedCfg.WasmToken != svc.Token() {
		t.Fatalf("non-demo runner bootstrap config missing wasmBinaryUrl or wasmToken: %+v", parsedCfg)
	}
	if !strings.Contains(realBody, "globalThis.Go") && !strings.Contains(realBody, "window.Go") {
		t.Fatalf("expected inlined wasm_exec.js runtime in non-demo runner HTML")
	}

	reqWasmNoTok := newLoopbackReq(http.MethodGet, parsedCfg.WasmBinaryURL, nil)
	recWasmNoTok := httptest.NewRecorder()
	handler.ServeHTTP(recWasmNoTok, reqWasmNoTok)
	if recWasmNoTok.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on /playtest/wasm without X-Playtest-Token header, got %d", recWasmNoTok.Code)
	}

	reqWasm := newLoopbackReq(http.MethodGet, parsedCfg.WasmBinaryURL, nil)
	reqWasm.Header.Set("X-Playtest-Token", parsedCfg.WasmToken)
	recWasm := httptest.NewRecorder()
	handler.ServeHTTP(recWasm, reqWasm)
	if recWasm.Code != http.StatusOK || recWasm.Header().Get("Content-Type") != "application/wasm" {
		t.Fatalf("unexpected /playtest/wasm response: code=%d ct=%q", recWasm.Code, recWasm.Header().Get("Content-Type"))
	}
	if recWasm.Body.Len() < 4 || string(recWasm.Body.Bytes()[:4]) != "\x00asm" {
		t.Fatalf("expected valid WASM magic header from /playtest/wasm, got %d bytes", recWasm.Body.Len())
	}

	// Verify /playtest/wasm rejects missing buildId (no global latestBuildID fallback)
	reqWasmMissing := newLoopbackReq(http.MethodGet, "/playtest/wasm", nil)
	reqWasmMissing.Header.Set("X-Playtest-Token", svc.Token())
	recWasmMissing := httptest.NewRecorder()
	handler.ServeHTTP(recWasmMissing, reqWasmMissing)
	if recWasmMissing.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on /playtest/wasm without buildId, got %d (%s)", recWasmMissing.Code, recWasmMissing.Body.String())
	}

	// Verify removed /playtest/wasm_exec.js endpoint returns 404
	reqLegacyExec := newLoopbackReq(http.MethodGet, "/playtest/wasm_exec.js?token="+svc.Token(), nil)
	recLegacyExec := httptest.NewRecorder()
	handler.ServeHTTP(recLegacyExec, reqLegacyExec)
	if recLegacyExec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on removed /playtest/wasm_exec.js endpoint, got %d", recLegacyExec.Code)
	}

	// Verify HTTP binary capture upload endpoint supports stateless CORS preflight (ACAO: *, no credentials),
	// X-Playtest-Token header auth, and raw MP4 POST from any sandbox iframe Origin.
	reqPreflight := newLoopbackReq(http.MethodOptions, "/playtest/captures", nil)
	reqPreflight.Header.Set("Origin", "https://sandbox-abc123.antigravity.local")
	recPreflight := httptest.NewRecorder()
	handler.ServeHTTP(recPreflight, reqPreflight)
	if recPreflight.Code != http.StatusNoContent ||
		recPreflight.Header().Get("Access-Control-Allow-Origin") != "*" ||
		recPreflight.Header().Get("Access-Control-Allow-Credentials") != "" ||
		recPreflight.Header().Get("Cache-Control") != "no-store" ||
		!strings.Contains(recPreflight.Header().Get("Access-Control-Allow-Headers"), "X-Playtest-Token") {
		t.Fatalf("unexpected OPTIONS /playtest/captures response: code=%d headers=%+v", recPreflight.Code, recPreflight.Header())
	}

	// Query-string-only token must be rejected on /playtest/captures (header auth required)
	reqUploadQueryOnly := newLoopbackReq(http.MethodPost, "/playtest/captures?filename=clip.mp4&token="+svc.Token(), strings.NewReader("bad"))
	recUploadQueryOnly := httptest.NewRecorder()
	handler.ServeHTTP(recUploadQueryOnly, reqUploadQueryOnly)
	if recUploadQueryOnly.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on query-only capture upload token, got %d", recUploadQueryOnly.Code)
	}

	reqUploadBadTok := newLoopbackReq(http.MethodPost, "/playtest/captures?filename=clip.mp4", strings.NewReader("bad"))
	reqUploadBadTok.Header.Set("X-Playtest-Token", "wrong")
	recUploadBadTok := httptest.NewRecorder()
	handler.ServeHTTP(recUploadBadTok, reqUploadBadTok)
	if recUploadBadTok.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on bad capture upload token, got %d", recUploadBadTok.Code)
	}

	mp4HttpStub := []byte("\x00\x00\x00\x18ftypisom\x00\x00\x02\x00isomavc1")
	reqUpload := newLoopbackReq(
		http.MethodPost,
		"/playtest/captures?filename=http-clip.mp4",
		strings.NewReader(string(mp4HttpStub)),
	)
	reqUpload.Header.Set("Content-Type", "video/mp4")
	reqUpload.Header.Set("Origin", "https://sandbox-abc123.antigravity.local")
	reqUpload.Header.Set("X-Playtest-Token", svc.Token())
	recUpload := httptest.NewRecorder()
	handler.ServeHTTP(recUpload, reqUpload)
	if recUpload.Code != http.StatusOK || recUpload.Header().Get("Access-Control-Allow-Origin") != "*" || recUpload.Header().Get("Access-Control-Allow-Credentials") != "" {
		t.Fatalf("expected 200 + stateless CORS on POST /playtest/captures, got %d headers=%+v (%s)", recUpload.Code, recUpload.Header(), recUpload.Body.String())
	}
	var uploadOut SaveCaptureOutput
	if err := json.Unmarshal(recUpload.Body.Bytes(), &uploadOut); err != nil {
		t.Fatalf("unmarshal upload response: %v", err)
	}
	if uploadOut.MimeType != "video/mp4" || !strings.HasPrefix(uploadOut.ResourceURI, "playtest://captures/") || uploadOut.BytesWritten != len(mp4HttpStub) {
		t.Fatalf("unexpected uploadOut: %+v", uploadOut)
	}
	readBack, readBackMime, err := svc.ReadCapture(uploadOut.CaptureID, uploadOut.Filename)
	if err != nil || readBackMime != "video/mp4" || string(readBack) != string(mp4HttpStub) {
		t.Fatalf("ReadCapture after HTTP upload failed: err=%v mime=%q", err, readBackMime)
	}
}

func TestFsDefaultsAndMp4Capture(t *testing.T) {
	fakeHome := isolatePlaytestTestEnv(t)

	safeProjectsDir := filepath.Join(fakeHome, "projects")
	if err := os.MkdirAll(safeProjectsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, secretDir := range []string{".ssh", ".gnupg", ".aws", ".kube", ".docker", filepath.Join(".config", "gcloud")} {
		if err := os.MkdirAll(filepath.Join(fakeHome, secretDir), 0o700); err != nil {
			t.Fatal(err)
		}
	}

	dataDir := filepath.Join(t.TempDir(), "data")

	svc, err := NewService(Config{
		DataDir: dataDir,
	})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer func() { _ = svc.Close() }()

	if svc.CaptureUploadURL() != svc.Origin()+"/playtest/captures" || strings.Contains(svc.CaptureUploadURL(), "token=") {
		t.Fatalf("expected token-free CaptureUploadURL, got %q", svc.CaptureUploadURL())
	}

	// Hardened FS jail: bare $HOME, system paths, and sensitive dot-directories must be rejected
	sysBlocked := "/etc"
	if runtime.GOOS == "windows" {
		sysBlocked = `C:\Windows`
	}
	for _, blocked := range []string{
		fakeHome,
		"~",
		filepath.Join(fakeHome, ".ssh"),
		"~/.ssh",
		filepath.Join(fakeHome, ".gnupg"),
		filepath.Join(fakeHome, ".aws"),
		filepath.Join(fakeHome, ".kube"),
		filepath.Join(fakeHome, ".docker"),
		filepath.Join(fakeHome, ".config", "gcloud"),
		sysBlocked,
	} {
		if _, err := svc.ValidateWorkspacePath(blocked); err == nil {
			t.Fatalf("expected FS jail to block ValidateWorkspacePath(%q), but it succeeded", blocked)
		}
	}

	// Verify loopback Host header validation rejects non-loopback and empty Host headers (DNS rebinding guard)
	for _, badHost := range []string{"", "   ", "evil.example.com", "127.0.0.1:1"} {
		badHostReq := httptest.NewRequest(http.MethodGet, svc.Origin()+"/playtest/ref-template", nil)
		badHostReq.Host = badHost
		badHostReq.Header.Set("X-Playtest-Token", svc.Token())
		badHostRec := httptest.NewRecorder()
		svc.httpHandler().ServeHTTP(badHostRec, badHostReq)
		if badHostRec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 Forbidden for Host %q, got %d", badHost, badHostRec.Code)
		}
	}

	// Verify external sandbox iframe Origins pass OPTIONS preflight and authenticated requests with ACAO: *
	// and never emit Access-Control-Allow-Credentials, while missing/bad X-Playtest-Token is strictly rejected.
	sandboxOrigins := []string{
		"https://sandbox-9f2a.antigravity.local",
		"vscode-webview://1234567890abcdef",
		"null",
		svc.Origin(),
		"",
	}
	for _, origin := range sandboxOrigins {
		preReq := httptest.NewRequest(http.MethodOptions, svc.Origin()+"/playtest/ref-template", nil)
		if origin != "" {
			preReq.Header.Set("Origin", origin)
		}
		preRec := httptest.NewRecorder()
		svc.httpHandler().ServeHTTP(preRec, preReq)
		if preRec.Code != http.StatusNoContent {
			t.Fatalf("Origin %q: expected 204 on OPTIONS /playtest/ref-template, got %d", origin, preRec.Code)
		}
		if preRec.Header().Get("Access-Control-Allow-Origin") != "*" || preRec.Header().Get("Access-Control-Allow-Credentials") != "" {
			t.Fatalf("Origin %q: unexpected CORS headers on OPTIONS: %+v", origin, preRec.Header())
		}

		req := httptest.NewRequest(http.MethodGet, svc.Origin()+"/playtest/ref-template", nil)
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		req.Header.Set("X-Playtest-Token", svc.Token())
		rec := httptest.NewRecorder()
		svc.httpHandler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for Origin %q with valid token, got %d (%s)", origin, rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Access-Control-Allow-Origin") != "*" || rec.Header().Get("Access-Control-Allow-Credentials") != "" {
			t.Fatalf("Origin %q: expected ACAO=* and no credentials header, got %+v", origin, rec.Header())
		}
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("Origin %q: expected Cache-Control: no-store, got %q", origin, rec.Header().Get("Cache-Control"))
		}
	}

	// Missing or wrong X-Playtest-Token must still return 403 Forbidden on every token-gated route even with an Origin header.
	for _, route := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/playtest/ref-template"},
		{http.MethodPost, "/playtest/captures?filename=unauth.png"},
		{http.MethodPost, "/playtest/sprite-import?workspace=" + url.QueryEscape(safeProjectsDir) + "&kind=image&filename=a.png"},
		{http.MethodGet, "/playtest/sprite-image?workspace=" + url.QueryEscape(safeProjectsDir) + "&path=a.png"},
		{http.MethodGet, "/playtest/runner?demo=1"},
		{http.MethodGet, "/playtest/wasm?buildId=abc"},
	} {
		for _, tok := range []string{"", "wrong-token"} {
			unauthReq := httptest.NewRequest(route.method, svc.Origin()+route.path, nil)
			unauthReq.Header.Set("Origin", "https://sandbox-9f2a.antigravity.local")
			if tok != "" {
				unauthReq.Header.Set("X-Playtest-Token", tok)
			}
			unauthRec := httptest.NewRecorder()
			svc.httpHandler().ServeHTTP(unauthRec, unauthReq)
			if unauthRec.Code != http.StatusForbidden {
				t.Fatalf("expected 403 Forbidden for token=%q on %s %s, got %d", tok, route.method, route.path, unauthRec.Code)
			}
		}
	}

	// Antigravity git worktrees and arbitrary project folders under $HOME work without hardcoded allowlist blocks
	worktreeDir := filepath.Join(fakeHome, ".gemini", "antigravity", "worktrees", "chibiten", "add_sega_cd_support")
	if err := os.MkdirAll(worktreeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(worktreeDir, "go.mod"), []byte("module example.com/chibiten\n\ngo 1.26\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(worktreeDir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	wtResolved, err := svc.ResolveWorkspace(worktreeDir, "")
	if err != nil {
		t.Fatalf("expected ResolveWorkspace on Antigravity worktree %q to succeed, got: %v", worktreeDir, err)
	}
	if !wtResolved.HasGoMod || wtResolved.Pkg != "." {
		t.Fatalf("unexpected worktree ResolveWorkspace result: %+v", wtResolved)
	}

	// SaveCaptureBytes stages video/mp4 captures and serves them via ReadCapture
	mp4Stub := []byte{
		0x00, 0x00, 0x00, 0x18, 'f', 't', 'y', 'p',
		'i', 's', 'o', 'm', 0x00, 0x00, 0x02, 0x00,
		'i', 's', 'o', 'm', 'a', 'v', 'c', '1',
	}

	chatMp4, err := svc.SaveCaptureBytes("dvr-clip-1.mp4", "video/mp4", mp4Stub)
	if err != nil {
		t.Fatalf("SaveCaptureBytes(mp4) failed: %v", err)
	}
	if chatMp4.MimeType != "video/mp4" || !strings.HasPrefix(chatMp4.ResourceURI, "playtest://captures/") {
		t.Fatalf("unexpected mp4 capture output: %+v", chatMp4)
	}
	readMp4, readMp4Mime, err := svc.ReadCapture(chatMp4.CaptureID, chatMp4.Filename)
	if err != nil || readMp4Mime != "video/mp4" || string(readMp4) != string(mp4Stub) {
		t.Fatalf("ReadCapture(mp4) mismatch: err=%v mime=%q len=%d", err, readMp4Mime, len(readMp4))
	}
}

func TestPreferencesPersistenceReloadAndAuthStore(t *testing.T) {
	isolatePlaytestTestEnv(t)
	dataDir := filepath.Join(t.TempDir(), "prefs-data")
	svc, err := NewService(Config{
		DataDir:      dataDir,
		BuildTimeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer func() { _ = svc.Close() }()

	if svc.AuthStore() == nil {
		t.Fatalf("expected NewService to initialize AuthStore")
	}
	if err := svc.AuthStore().WriteKeys(map[string]string{
		auth.EnvGeminiAPIKey: "test-playtest-key",
	}, nil); err != nil {
		t.Fatalf("AuthStore.WriteKeys failed: %v", err)
	}
	authSettings := svc.AuthStore().Settings()
	if !authSettings.Auth.Configured || authSettings.EnvPath != svc.AuthStore().EnvPath() || authSettings.Auth.Backend != auth.BackendAPIKey {
		t.Fatalf("unexpected AuthStore.Settings(): %+v", authSettings)
	}
	goVer, wasmReady := svc.GoToolchainStatus(context.Background())
	if goVer == "" || !wasmReady {
		t.Fatalf("expected GoToolchainStatus to report wasmReady=true, got (%q, %v)", goVer, wasmReady)
	}

	snap, err := svc.SaveTwoTierSettings(settings.ScopeGlobal, "", map[string]any{
		"muted":          true,
		"dvrDurationSec": 60,
		"theme":          "dark",
	})
	if err != nil {
		t.Fatalf("SaveTwoTierSettings(global) failed: %v", err)
	}
	if snap.Effective["muted"] != true || snap.Effective["dvrDurationSec"] != float64(60) && snap.Effective["dvrDurationSec"] != 60 || snap.Effective["theme"] != "dark" {
		t.Fatalf("unexpected settings snapshot: %+v", snap)
	}

	// Verify duplicate legacy preferences.json is never created and settings.json holds the canonical global store.
	legacyPrefsPath := filepath.Join(svc.DataDir(), "preferences.json")
	if _, statErr := os.Stat(legacyPrefsPath); !os.IsNotExist(statErr) {
		t.Fatalf("expected legacy preferences.json not to exist, got stat err=%v", statErr)
	}
	settingsPath := filepath.Join(svc.DataDir(), "settings.json")
	info, err := os.Stat(settingsPath)
	if err != nil {
		t.Fatalf("stat settings.json: %v", err)
	}
	if runtime.GOOS != "windows" {
		if perms := info.Mode().Perm(); perms&0o077 != 0 {
			t.Fatalf("expected settings.json owner-only perms, got %04o", perms)
		}
	}

	// Verify secret or unknown keys are rejected fast.
	for _, badKey := range []string{"GEMINI_API_KEY", "apiKey", "token", "unknownKey"} {
		if _, err := svc.SaveTwoTierSettings(settings.ScopeGlobal, "", map[string]any{badKey: "secret"}); err == nil {
			t.Fatalf("expected SaveTwoTierSettings to reject disallowed key %q", badKey)
		}
	}

	// Verify reloading from disk picks up on-disk edits to settings.json.
	rawFile, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(settingsPath, []byte(strings.Replace(string(rawFile), `"dark"`, `"light"`, 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	reloaded, err := svc.LoadTwoTierSettings("")
	if err != nil {
		t.Fatalf("LoadTwoTierSettings reload failed: %v", err)
	}
	if reloaded.Effective["theme"] != "light" {
		t.Fatalf("expected reloaded theme light, got %v", reloaded.Effective["theme"])
	}

	// Verify reloading fails fast on corrupt settings.json.
	if err := os.WriteFile(settingsPath, []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.LoadTwoTierSettings(""); err == nil {
		t.Fatalf("expected LoadTwoTierSettings to fail fast on corrupt JSON")
	}
}

func TestGoToolchainStatusDoesNotCacheFailuresAndCloseIsRaceFree(t *testing.T) {
	isolatePlaytestTestEnv(t)
	dataDir := filepath.Join(t.TempDir(), "toolchain-data")
	svc, err := NewService(Config{DataDir: dataDir})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer func() { _ = svc.Close() }()

	calls := 0
	svc.inspectGo = func(_ context.Context) (string, bool) {
		calls++
		if calls == 1 {
			return "Go check failed", false
		}
		return "go1.26.0", true
	}

	// 1. Transient failure must not poison the cache.
	ver, ready := svc.GoToolchainStatus(context.Background())
	if ready || ver != "Go check failed" || calls != 1 {
		t.Fatalf("first call: got (%q, %v, calls=%d), want (\"Go check failed\", false, 1)", ver, ready, calls)
	}

	// 2. Next call retries and caches the positive result.
	ver, ready = svc.GoToolchainStatus(context.Background())
	if !ready || ver != "go1.26.0" || calls != 2 {
		t.Fatalf("second call: got (%q, %v, calls=%d), want (\"go1.26.0\", true, 2)", ver, ready, calls)
	}

	// 3. Subsequent call hits the positive cache without re-inspecting.
	ver, ready = svc.GoToolchainStatus(context.Background())
	if !ready || ver != "go1.26.0" || calls != 2 {
		t.Fatalf("third call: got (%q, %v, calls=%d), want cached (\"go1.26.0\", true, 2)", ver, ready, calls)
	}

	// 4. Verify NewService initialized AuthStore with Game Studio's EnvTemplate.
	if err := svc.AuthStore().InitEnvFile(); err != nil {
		t.Fatalf("AuthStore.InitEnvFile failed: %v", err)
	}
	rawEnv, err := os.ReadFile(svc.AuthStore().EnvPath())
	if err != nil {
		t.Fatalf("read .env template: %v", err)
	}
	if !strings.Contains(string(rawEnv), "Game Studio AI Credentials") {
		t.Fatalf("expected NewService AuthStore to use Game Studio EnvTemplate, got:\n%s", string(rawEnv))
	}
}

func TestSpriteImportHTTPStreamsToCanonicalCheckoutDir(t *testing.T) {
	isolatePlaytestTestEnv(t)
	dataDir := filepath.Join(t.TempDir(), "import-data")
	wsDir := filepath.Join(t.TempDir(), "game-checkout")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(Config{DataDir: dataDir})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer func() { _ = svc.Close() }()

	handler := svc.httpHandler()
	pngStub := []byte("\x89PNG\r\n\x1a\nimport-bytes")
	target := fmt.Sprintf("%s/playtest/sprite-import?workspace=%s&kind=image&character=paprika&filename=ref.png", svc.Origin(), url.QueryEscape(wsDir))

	// Reject missing token
	reqNoTok := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(pngStub))
	recNoTok := httptest.NewRecorder()
	handler.ServeHTTP(recNoTok, reqNoTok)
	if recNoTok.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without X-Playtest-Token, got %d", recNoTok.Code)
	}

	// Stream valid PNG into <checkout>/assets/raw/paprika/paprika_reference_import.png
	reqOK := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(pngStub))
	reqOK.Header.Set("X-Playtest-Token", svc.Token())
	reqOK.Header.Set("Content-Type", "image/png")
	recOK := httptest.NewRecorder()
	handler.ServeHTTP(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 on sprite-import, got %d (%s)", recOK.Code, recOK.Body.String())
	}
	var out struct {
		Path     string `json:"path"`
		Filename string `json:"filename"`
		URL      string `json:"url"`
	}
	if err := json.Unmarshal(recOK.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode sprite-import response: %v", err)
	}
	wantPath := filepath.Join(wsDir, "assets", "raw", "paprika", "paprika_reference_import.png")
	if out.Path != wantPath || out.Filename != "paprika_reference_import.png" || !strings.Contains(out.URL, "/playtest/sprite-image?workspace=") {
		t.Fatalf("unexpected sprite-import output: %+v (want path %q)", out, wantPath)
	}
	diskBytes, err := os.ReadFile(wantPath)
	if err != nil || !bytes.Equal(diskBytes, pngStub) {
		t.Fatalf("imported bytes mismatch on disk: err=%v len=%d", err, len(diskBytes))
	}
}

func TestSpriteImageHTTPConfinementAndRejectsJSON(t *testing.T) {
	isolatePlaytestTestEnv(t)
	dataDir := filepath.Join(t.TempDir(), "img-data")
	wsDir := filepath.Join(t.TempDir(), "game-ws")
	outsideDir := filepath.Join(t.TempDir(), "outside")
	for _, d := range []string{wsDir, outsideDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	svc, err := NewService(Config{DataDir: dataDir})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer func() { _ = svc.Close() }()

	pngStub := []byte("\x89PNG\r\n\x1a\nsprite")
	wsPng := filepath.Join(wsDir, "hero.png")
	wsJson := filepath.Join(wsDir, "hero.json")
	dataPng := filepath.Join(dataDir, "cached.png")
	outsidePng := filepath.Join(outsideDir, "secret.png")
	for _, f := range []struct {
		p string
		b []byte
	}{
		{wsPng, pngStub},
		{wsJson, []byte(`{"secret":true}`)},
		{dataPng, pngStub},
		{outsidePng, pngStub},
	} {
		if err := os.WriteFile(f.p, f.b, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	handler := svc.httpHandler()
	doGet := func(rawURL string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, rawURL, nil)
		req.Header.Set("X-Playtest-Token", svc.Token())
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// 1. Missing workspace query param -> 400
	if rec := doGet(svc.Origin() + "/playtest/sprite-image?path=" + url.QueryEscape(wsPng)); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 without workspace param, got %d (%s)", rec.Code, rec.Body.String())
	}

	// 2. JSON file inside workspace -> 400 (never serve .json via sprite-image)
	if rec := doGet(svc.SpriteImageURL(wsDir, wsJson)); rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for .json file on /playtest/sprite-image, got %d (%s)", rec.Code, rec.Body.String())
	}

	// 3. PNG outside workspace and dataDir -> 403
	if rec := doGet(svc.SpriteImageURL(wsDir, outsidePng)); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for out-of-workspace PNG, got %d (%s)", rec.Code, rec.Body.String())
	}

	// 4. Relative traversal escaping workspace -> 403
	if rec := doGet(svc.SpriteImageURL(wsDir, "../outside/secret.png")); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for traversal path, got %d (%s)", rec.Code, rec.Body.String())
	}

	// 5. Valid PNG inside workspace -> 200 image/png
	if rec := doGet(svc.SpriteImageURL(wsDir, wsPng)); rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("expected 200 image/png for workspace PNG, got %d ct=%q (%s)", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}

	// 6. Valid PNG inside dataDir -> 200 image/png
	if rec := doGet(svc.SpriteImageURL(wsDir, dataPng)); rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("expected 200 image/png for dataDir PNG, got %d ct=%q (%s)", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
}

func TestLoopbackBearerAuthPNACORSAndScratchIsolation(t *testing.T) {
	isolatePlaytestTestEnv(t)
	dataDir := filepath.Join(t.TempDir(), "scratch-http-data")
	svc, err := NewService(Config{DataDir: dataDir})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer func() { _ = svc.Close() }()

	handler := svc.httpHandler()

	// 1. OPTIONS preflight returns Private Network Access header, Authorization in ACAH,
	// merges Access-Control-Request-Headers, and never emits Access-Control-Allow-Credentials.
	preReq := httptest.NewRequest(http.MethodOptions, svc.Origin()+"/playtest/sprite-import", nil)
	preReq.Header.Set("Origin", "https://sandbox-v2.antigravity.local")
	preReq.Header.Set("Access-Control-Request-Private-Network", "true")
	preReq.Header.Set("Access-Control-Request-Headers", "Authorization, X-Custom-Trace")
	preRec := httptest.NewRecorder()
	handler.ServeHTTP(preRec, preReq)
	if preRec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 on OPTIONS, got %d", preRec.Code)
	}
	if preRec.Header().Get("Access-Control-Allow-Origin") != "*" ||
		preRec.Header().Get("Access-Control-Allow-Private-Network") != "true" ||
		preRec.Header().Get("Access-Control-Allow-Credentials") != "" ||
		preRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("unexpected CORS/PNA headers: %+v", preRec.Header())
	}
	acah := preRec.Header().Get("Access-Control-Allow-Headers")
	for _, want := range []string{"Authorization", "Content-Type", "X-Playtest-Token", "Cache-Control", "Pragma", "X-Custom-Trace"} {
		if !strings.Contains(acah, want) {
			t.Fatalf("expected Access-Control-Allow-Headers %q to contain %q", acah, want)
		}
	}

	// 2. Create two scratch sessions; import PNG into session A using Authorization: Bearer <token>.
	sidA, dirA, err := svc.ResolveScratchDir("")
	if err != nil {
		t.Fatalf("ResolveScratchDir A failed: %v", err)
	}
	sidB, dirB, err := svc.ResolveScratchDir("")
	if err != nil {
		t.Fatalf("ResolveScratchDir B failed: %v", err)
	}
	pngStub := []byte("\x89PNG\r\n\x1a\nscratch-bearer-payload")
	importURL := fmt.Sprintf("%s/playtest/sprite-import?scratchSessionId=%s&kind=image&character=slime&filename=ref.png", svc.Origin(), url.QueryEscape(sidA))
	impReq := httptest.NewRequest(http.MethodPost, importURL, bytes.NewReader(pngStub))
	impReq.Header.Set("Authorization", "Bearer "+svc.Token())
	impReq.Header.Set("Content-Type", "image/png")
	impRec := httptest.NewRecorder()
	handler.ServeHTTP(impRec, impReq)
	if impRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on scratch sprite-import with Bearer auth, got %d (%s)", impRec.Code, impRec.Body.String())
	}
	var impOut struct {
		Path             string `json:"path"`
		Filename         string `json:"filename"`
		URL              string `json:"url"`
		ScratchSessionID string `json:"scratchSessionId"`
	}
	if err := json.Unmarshal(impRec.Body.Bytes(), &impOut); err != nil {
		t.Fatalf("decode scratch sprite-import response: %v", err)
	}
	if impOut.ScratchSessionID != sidA || !strings.HasPrefix(impOut.Path, dirA) || !strings.Contains(impOut.URL, "scratchSessionId="+url.QueryEscape(sidA)) {
		t.Fatalf("unexpected scratch sprite-import output: %+v (dirA=%q)", impOut, dirA)
	}

	// 3. Fetch imported PNG via /playtest/sprite-image?scratchSessionId=... using Authorization: Bearer.
	getReq := httptest.NewRequest(http.MethodGet, impOut.URL, nil)
	getReq.Header.Set("Authorization", "Bearer "+svc.Token())
	getRec := httptest.NewRecorder()
	handler.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK || !bytes.Equal(getRec.Body.Bytes(), pngStub) || getRec.Header().Get("Access-Control-Allow-Private-Network") != "true" {
		t.Fatalf("unexpected scratch sprite-image GET: code=%d len=%d headers=%+v", getRec.Code, getRec.Body.Len(), getRec.Header())
	}

	// 4. Cross-session isolation: session B cannot read session A's file, and invalid session IDs are rejected.
	crossReq := httptest.NewRequest(http.MethodGet, svc.SpriteScratchImageURL(sidB, impOut.Path), nil)
	crossReq.Header.Set("Authorization", "Bearer "+svc.Token())
	crossRec := httptest.NewRecorder()
	handler.ServeHTTP(crossRec, crossReq)
	if crossRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 reading session A file from session B (%s), got %d (%s)", dirB, crossRec.Code, crossRec.Body.String())
	}

	badSidReq := httptest.NewRequest(http.MethodGet, svc.Origin()+"/playtest/sprite-image?scratchSessionId=../escape&path=a.png", nil)
	badSidReq.Header.Set("Authorization", "Bearer "+svc.Token())
	badSidRec := httptest.NewRecorder()
	handler.ServeHTTP(badSidRec, badSidReq)
	if badSidRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for traversal scratchSessionId, got %d", badSidRec.Code)
	}

	// 5. Authorization: Bearer works on /playtest/ref-template and /playtest/captures too.
	refReq := httptest.NewRequest(http.MethodGet, svc.RefTemplateURL(), nil)
	refReq.Header.Set("Authorization", "Bearer "+svc.Token())
	refRec := httptest.NewRecorder()
	handler.ServeHTTP(refRec, refReq)
	if refRec.Code != http.StatusOK || refRec.Header().Get("Content-Type") != "image/png" {
		t.Fatalf("expected 200 image/png on /playtest/ref-template with Bearer token, got %d", refRec.Code)
	}
}

func TestTwoTierSettingsAndFailBindServiceMethods(t *testing.T) {
	isolatePlaytestTestEnv(t)
	dataDir := filepath.Join(t.TempDir(), "settings-data")
	wsDir := filepath.Join(t.TempDir(), "bound-game")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(Config{DataDir: dataDir})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer func() { _ = svc.Close() }()

	// FailBind wakes waiter with *bind.RejectedError wrapping bind.ErrRejected.
	const tok = "reject-token-service-1234567890"
	if err := svc.FailBind(tok, "No folder open."); err != nil {
		t.Fatalf("FailBind failed: %v", err)
	}
	_, bound, err := svc.AwaitBind(context.Background(), tok, 200*time.Millisecond)
	if bound || !errors.Is(err, bind.ErrRejected) {
		t.Fatalf("expected bind.ErrRejected from AwaitBind after FailBind, got bound=%v err=%v", bound, err)
	}
	var rej *bind.RejectedError
	if !errors.As(err, &rej) || rej.Reason != "No folder open." {
		t.Fatalf("expected RejectedError reason %q, got %v", "No folder open.", err)
	}

	// Two-tier settings: global save writes settings.json (no preferences.json); workspace overrides overlay cleanly; reset restores global.
	snap, err := svc.SaveTwoTierSettings(settings.ScopeGlobal, "", map[string]any{
		"theme":          "dark",
		"dvrDurationSec": 90,
		"muted":          true,
	})
	if err != nil {
		t.Fatalf("SaveTwoTierSettings(global) failed: %v", err)
	}
	if snap.Effective["theme"] != "dark" || snap.Effective["muted"] != true {
		t.Fatalf("unexpected global settings snapshot: snap=%+v", snap)
	}
	if _, err := os.Stat(filepath.Join(svc.DataDir(), "preferences.json")); !os.IsNotExist(err) {
		t.Fatalf("expected legacy preferences.json not to be created, got err=%v", err)
	}

	// Workspace save fails fast when unbound.
	if _, err := svc.SaveTwoTierSettings(settings.ScopeWorkspace, "", map[string]any{"defaultPkg": "./cmd/game"}); err == nil {
		t.Fatalf("expected workspace-scoped save without workspace to fail fast")
	}

	wsSnap, err := svc.SaveTwoTierSettings(settings.ScopeWorkspace, wsDir, map[string]any{
		"theme":      "light",
		"defaultPkg": "./cmd/game",
	})
	if err != nil {
		t.Fatalf("SaveTwoTierSettings(workspace) failed: %v", err)
	}
	if !wsSnap.WorkspaceBound || wsSnap.Effective["theme"] != "light" || wsSnap.Effective["defaultPkg"] != "./cmd/game" || wsSnap.Global["theme"] != "dark" {
		t.Fatalf("unexpected workspace snapshot: %+v", wsSnap)
	}

	resetKeySnap, err := svc.ResetWorkspaceSettingsKey(wsDir, "theme")
	if err != nil {
		t.Fatalf("ResetWorkspaceSettingsKey failed: %v", err)
	}
	if resetKeySnap.Effective["theme"] != "dark" || resetKeySnap.Effective["defaultPkg"] != "./cmd/game" {
		t.Fatalf("unexpected snapshot after resetting theme key: %+v", resetKeySnap)
	}

	resetAllSnap, err := svc.ResetWorkspaceSettings(wsDir)
	if err != nil {
		t.Fatalf("ResetWorkspaceSettings failed: %v", err)
	}
	if len(resetAllSnap.Overrides) != 0 || resetAllSnap.Effective["defaultPkg"] != "" {
		t.Fatalf("unexpected snapshot after resetting workspace: %+v", resetAllSnap)
	}
}

func TestScratchPathMechanicalGuard(t *testing.T) {
	isolatePlaytestTestEnv(t)
	dataDir := filepath.Join(t.TempDir(), "scratch-guard-data")
	validWS := filepath.Join(t.TempDir(), "real-game")
	if err := os.MkdirAll(validWS, 0o755); err != nil {
		t.Fatal(err)
	}

	svc, err := NewService(Config{DataDir: dataDir})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer func() { _ = svc.Close() }()

	if svc.ScratchBaseDir() == "" || svc.ScratchBaseDir() != svc.ScratchStore().BaseDir() {
		t.Fatalf("expected ScratchBaseDir to match ScratchStore.BaseDir, got %q vs %q", svc.ScratchBaseDir(), svc.ScratchStore().BaseDir())
	}

	_, scratchSessionDir, err := svc.ResolveScratchDir("")
	if err != nil {
		t.Fatalf("ResolveScratchDir failed: %v", err)
	}

	// 1. ValidateWorkspacePath and ResolveWorkspace must reject both scratch root and session subdir.
	for _, forbidden := range []string{svc.ScratchBaseDir(), scratchSessionDir} {
		if _, err := svc.ValidateWorkspacePath(forbidden); !errors.Is(err, bind.ErrScratchWorkspace) {
			t.Fatalf("ValidateWorkspacePath(%q) = %v, want errors.Is(_, bind.ErrScratchWorkspace)", forbidden, err)
		}
		if _, err := svc.ResolveWorkspace(forbidden, ""); !errors.Is(err, bind.ErrScratchWorkspace) {
			t.Fatalf("ResolveWorkspace(%q) = %v, want errors.Is(_, bind.ErrScratchWorkspace)", forbidden, err)
		}
	}

	// 2. bind.Store validator mechanically refuses Fulfill with any scratch workspace path.
	const tokScratch = "scratch-guard-token-1111111111"
	if err := svc.binds.Fulfill(tokScratch, BindResult{Workspace: scratchSessionDir}); !errors.Is(err, bind.ErrScratchWorkspace) {
		t.Fatalf("binds.Fulfill(scratch) = %v, want bind.ErrScratchWorkspace", err)
	}
	if ok := svc.FulfillBind(tokScratch, BindResult{Workspace: scratchSessionDir}); ok {
		t.Fatalf("FulfillBind(scratch) returned true, want false")
	}

	// 3. Valid workspace still fulfills cleanly.
	const tokValid = "scratch-guard-token-2222222222"
	if ok := svc.FulfillBind(tokValid, BindResult{Workspace: validWS, Pkg: "."}); !ok {
		t.Fatalf("FulfillBind(validWS) returned false, want true")
	}
	res, bound, err := svc.AwaitBind(context.Background(), tokValid, 200*time.Millisecond)
	if err != nil || !bound || res.Workspace != validWS {
		t.Fatalf("AwaitBind(validWS) = (%+v, %v, %v), want bound=%v", res, bound, err, true)
	}
}

func TestTwoTierToolbarLayoutImageModelAndTestImageModel(t *testing.T) {
	isolatePlaytestTestEnv(t)
	dataDir := filepath.Join(t.TempDir(), "model-settings-data")
	wsDir := filepath.Join(t.TempDir(), "ws-game")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	var testedModels []string
	var failNext error
	provider := gemini.NewProvider(gemini.WithTestModelFunc(func(_ context.Context, _ *genai.Client, modelID string) error {
		testedModels = append(testedModels, modelID)
		return failNext
	}))

	svc, err := NewService(Config{
		DataDir:        dataDir,
		GeminiProvider: provider,
	})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer func() { _ = svc.Close() }()

	// 1. Defaults for toolbarLayout and imageModel.
	defSnap, err := svc.LoadTwoTierSettings("")
	if err != nil {
		t.Fatalf("LoadTwoTierSettings failed: %v", err)
	}
	if defSnap.Effective["toolbarLayout"] != DefaultToolbarLayout || defSnap.Effective["imageModel"] != DefaultImageModel {
		t.Fatalf("unexpected default toolbarLayout/imageModel: %+v", defSnap.Effective)
	}
	if got := svc.EffectiveImageModel(""); got != DefaultImageModel {
		t.Fatalf("EffectiveImageModel(\"\") = %q, want %q", got, DefaultImageModel)
	}

	// 2. Global save + workspace override + reset.
	globSnap, err := svc.SaveTwoTierSettings(settings.ScopeGlobal, "", map[string]any{
		"toolbarLayout": "scroll",
		"imageModel":    "gemini-nano-banana-2.1",
	})
	if err != nil {
		t.Fatalf("SaveTwoTierSettings(global) failed: %v", err)
	}
	if globSnap.Effective["toolbarLayout"] != "scroll" || globSnap.Effective["imageModel"] != "gemini-nano-banana-2.1" {
		t.Fatalf("unexpected global snapshot: %+v", globSnap.Effective)
	}
	if got := svc.EffectiveImageModel(""); got != "gemini-nano-banana-2.1" {
		t.Fatalf("EffectiveImageModel(\"\") = %q, want gemini-nano-banana-2.1", got)
	}

	wsSnap, err := svc.SaveTwoTierSettings(settings.ScopeWorkspace, wsDir, map[string]any{
		"toolbarLayout": "invalid-falls-back-to-wrap",
		"imageModel":    "gemini-3.1-flash-lite-image",
	})
	if err != nil {
		t.Fatalf("SaveTwoTierSettings(workspace) failed: %v", err)
	}
	if wsSnap.Effective["toolbarLayout"] != "wrap" || wsSnap.Effective["imageModel"] != "gemini-3.1-flash-lite-image" {
		t.Fatalf("unexpected workspace snapshot: %+v", wsSnap.Effective)
	}
	if got := svc.EffectiveImageModel(wsDir); got != "gemini-3.1-flash-lite-image" {
		t.Fatalf("EffectiveImageModel(wsDir) = %q, want gemini-3.1-flash-lite-image", got)
	}
	if got := svc.EffectiveImageModel(""); got != "gemini-nano-banana-2.1" {
		t.Fatalf("EffectiveImageModel(\"\") should still return global tier, got %q", got)
	}

	if _, err := svc.ResetWorkspaceSettingsKey(wsDir, "imageModel"); err != nil {
		t.Fatalf("ResetWorkspaceSettingsKey(imageModel) failed: %v", err)
	}
	if got := svc.EffectiveImageModel(wsDir); got != "gemini-nano-banana-2.1" {
		t.Fatalf("EffectiveImageModel(wsDir) after reset = %q, want gemini-nano-banana-2.1", got)
	}

	// 3. TestImageModel fail-fast validation & unconfigured auth.
	if _, err := svc.TestImageModel(context.Background(), ""); err == nil {
		t.Fatal("expected error for empty modelId")
	}
	if _, err := svc.TestImageModel(context.Background(), "bad model id"); err == nil {
		t.Fatal("expected error for invalid modelId with whitespace")
	}
	if _, err := svc.TestImageModel(context.Background(), "gemini-3.1-flash-lite-image"); err == nil {
		t.Fatal("expected error when auth is unconfigured")
	}

	// 4. Configured auth: live test passes exact modelID and maps provider errors cleanly.
	if err := svc.AuthStore().WriteKeys(map[string]string{auth.EnvGeminiAPIKey: "live-test-key"}, nil); err != nil {
		t.Fatalf("WriteKeys failed: %v", err)
	}
	res, err := svc.TestImageModel(context.Background(), "gemini-3.1-flash-lite-image")
	if err != nil {
		t.Fatalf("TestImageModel valid failed: %v", err)
	}
	if !res.Verified || res.Model != "gemini-3.1-flash-lite-image" || res.Backend != auth.BackendAPIKey {
		t.Fatalf("unexpected ModelTestResult: %+v", res)
	}
	if len(testedModels) != 1 || testedModels[0] != "gemini-3.1-flash-lite-image" {
		t.Fatalf("expected provider to test exact model ID, got %v", testedModels)
	}

	failNext = genai.APIError{Code: http.StatusNotFound, Status: "NOT_FOUND"}
	if _, err := svc.TestImageModel(context.Background(), "models/does-not-exist"); !errors.Is(err, gemini.ErrModelNotFound) {
		t.Fatalf("expected gemini.ErrModelNotFound, got %v", err)
	}
}

func TestListCapturesNewestFirstAndSkipsInvalidEntries(t *testing.T) {
	isolatePlaytestTestEnv(t)
	svc, err := NewService(Config{DataDir: filepath.Join(t.TempDir(), "captures-data")})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer func() { _ = svc.Close() }()

	empty, err := svc.ListCaptures(0)
	if err != nil || len(empty) != 0 {
		t.Fatalf("expected empty capture list before writes, got %+v err=%v", empty, err)
	}

	first, err := svc.SaveCaptureBytes("first-frame.png", "image/png", []byte("png-1"))
	if err != nil {
		t.Fatalf("SaveCaptureBytes(first) failed: %v", err)
	}
	oldTime := time.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(first.FilePath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	second, err := svc.SaveCaptureBytes("second-clip.mp4", "video/mp4", []byte("mp4-22"))
	if err != nil {
		t.Fatalf("SaveCaptureBytes(second) failed: %v", err)
	}

	// Stray non-hex dir and disallowed file inside a capture dir must be ignored.
	capturesRoot := filepath.Join(svc.DataDir(), "captures")
	if err := os.MkdirAll(filepath.Join(capturesRoot, "not-a-hex-id"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(capturesRoot, "not-a-hex-id", "ignored.png"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(capturesRoot, first.CaptureID, "notes.txt"), []byte("ignored"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := svc.ListCaptures(10)
	if err != nil {
		t.Fatalf("ListCaptures failed: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 valid captures, got %d: %+v", len(got), got)
	}
	if got[0].ResourceURI != second.ResourceURI || got[0].MimeType != "video/mp4" || got[0].Bytes != 6 {
		t.Fatalf("expected newest capture first, got %+v", got[0])
	}
	if got[1].ResourceURI != first.ResourceURI || got[1].MimeType != "image/png" || got[1].Bytes != 5 {
		t.Fatalf("expected older capture second, got %+v", got[1])
	}

	limited, err := svc.ListCaptures(1)
	if err != nil || len(limited) != 1 || limited[0].ResourceURI != second.ResourceURI {
		t.Fatalf("expected limit=1 to return newest capture only, got %+v err=%v", limited, err)
	}
}

func TestNestedGameModuleDiscoveryAndPlaytestFSBridge(t *testing.T) {
	home := isolatePlaytestTestEnv(t)
	repoRoot := filepath.Join(home, "projects", "valis-port")
	gameDir := filepath.Join(repoRoot, "game")
	dataDir := filepath.Join(gameDir, "data")
	audioDir := filepath.Join(repoRoot, "extracted", "cdda")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(audioDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repoRoot, "tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gameDir, "go.mod"), []byte("module example.com/valis\n\ngo 1.26\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gameDir, "chibiten.toml"), []byte("title = \"VALIS III\"\ntarget = \"segacd\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gameDir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "HERO.CPK"), []byte("CPK-DATA-1234"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(audioDir, "t38.wav"), []byte("RIFF-WAV-DATA"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gameDir, ".env"), []byte("SECRET=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoRoot, ".env"), []byte("ROOT_SECRET=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Zero magic discovery: opening the parent repo root defaults strictly to ".",
	// while explicit pkg="./game" validates cleanly inside the workspace.
	pkgs := DiscoverRunnableGoPackages(repoRoot)
	if len(pkgs) != 1 || pkgs[0] != "." {
		t.Fatalf("expected [\".\"] with zero magic discovery, got %v", pkgs)
	}
	pkg, err := DiscoverMainPackage(repoRoot, "")
	if err != nil || pkg != "." {
		t.Fatalf("DiscoverMainPackage(repoRoot, \"\") = (%q, %v), want (\".\", nil)", pkg, err)
	}
	explicitGamePkg, err := DiscoverMainPackage(repoRoot, "./game")
	if err != nil || explicitGamePkg != "./game" {
		t.Fatalf("DiscoverMainPackage(repoRoot, \"./game\") = (%q, %v), want (\"./game\", nil)", explicitGamePkg, err)
	}

	svc, err := NewService(Config{DataDir: filepath.Join(t.TempDir(), "fs-data")})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer func() { _ = svc.Close() }()

	// Register a synthetic build record whose workspace is repoRoot and buildCwd is gameDir.
	buildID := "11111111-2222-4333-8444-555555555555"
	wasmStub := filepath.Join(svc.DataDir(), "wasm-cache", buildID+".wasm")
	if err := os.MkdirAll(filepath.Dir(wasmStub), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wasmStub, []byte{0x00, 0x61, 0x73, 0x6d}, 0o644); err != nil {
		t.Fatal(err)
	}
	svc.buildsMu.Lock()
	svc.builds[buildID] = wasmBuildRecord{
		buildID:   buildID,
		workspace: repoRoot,
		buildCwd:  gameDir,
		pkg:       "./game",
		wasmPath:  wasmStub,
		wasmBytes: 4,
		createdAt: time.Now(),
	}
	svc.buildsMu.Unlock()

	handler := svc.httpHandler()
	doFS := func(query string, withToken bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, svc.Origin()+"/playtest/fs?"+query, nil)
		if withToken {
			req.Header.Set("X-Playtest-Token", svc.Token())
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	// Runner HTML must embed fsCwd="/game" for nested ./game builds.
	runnerReq := httptest.NewRequest(http.MethodGet, svc.Origin()+"/playtest/runner?buildId="+buildID+"&token="+svc.Token(), nil)
	runnerRec := httptest.NewRecorder()
	handler.ServeHTTP(runnerRec, runnerReq)
	if runnerRec.Code != http.StatusOK || !strings.Contains(runnerRec.Body.String(), `"fsCwd":"/game"`) {
		t.Fatalf("expected 200 runner HTML with fsCwd \"/game\", got %d", runnerRec.Code)
	}

	// Missing token -> 403
	if rec := doFS("buildId="+buildID+"&op=stat&path=data/HERO.CPK", false); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without token, got %d", rec.Code)
	}

	// Stat existing file relative to package cwd -> 200
	recStat := doFS("buildId="+buildID+"&op=stat&path=data/HERO.CPK", true)
	if recStat.Code != http.StatusOK {
		t.Fatalf("expected 200 on stat, got %d: %s", recStat.Code, recStat.Body.String())
	}
	var st struct {
		IsDir bool  `json:"isDir"`
		Size  int64 `json:"size"`
	}
	if err := json.Unmarshal(recStat.Body.Bytes(), &st); err != nil || st.IsDir || st.Size != 13 {
		t.Fatalf("unexpected stat payload: %+v err=%v", st, err)
	}

	// Read sibling asset inside bound workspace via ../ from ./game -> 200
	recSibling := doFS("buildId="+buildID+"&op=read&path=../extracted/cdda/t38.wav", true)
	if recSibling.Code != http.StatusOK || recSibling.Body.String() != "RIFF-WAV-DATA" {
		t.Fatalf("expected 200 on sibling workspace asset, got %d: %s", recSibling.Code, recSibling.Body.String())
	}

	// Virtual workspace-absolute path also works -> 200
	recAbsSibling := doFS("buildId="+buildID+"&op=read&path=/extracted/cdda/t38.wav", true)
	if recAbsSibling.Code != http.StatusOK || recAbsSibling.Body.String() != "RIFF-WAV-DATA" {
		t.Fatalf("expected 200 on workspace-absolute sibling path, got %d: %s", recAbsSibling.Code, recAbsSibling.Body.String())
	}

	// Stat missing file -> 404 with ENOENT
	recMissing := doFS("buildId="+buildID+"&op=stat&path=data/MISSING.CPK", true)
	if recMissing.Code != http.StatusNotFound || !strings.Contains(recMissing.Body.String(), `"ENOENT"`) {
		t.Fatalf("expected 404 ENOENT for missing file, got %d: %s", recMissing.Code, recMissing.Body.String())
	}

	// Readdir package cwd hides dotfiles (.env) and lists data/
	recDir := doFS("buildId="+buildID+"&op=readdir&path=.", true)
	if recDir.Code != http.StatusOK {
		t.Fatalf("expected 200 on readdir, got %d: %s", recDir.Code, recDir.Body.String())
	}
	var dirOut struct {
		Entries []string `json:"entries"`
	}
	if err := json.Unmarshal(recDir.Body.Bytes(), &dirOut); err != nil {
		t.Fatalf("unmarshal readdir: %v", err)
	}
	for _, name := range dirOut.Entries {
		if name == ".env" {
			t.Fatalf("readdir must not expose hidden .env file: %v", dirOut.Entries)
		}
	}

	// Read existing data file -> 200 exact bytes
	recRead := doFS("buildId="+buildID+"&op=read&path=data/HERO.CPK", true)
	if recRead.Code != http.StatusOK || recRead.Body.String() != "CPK-DATA-1234" {
		t.Fatalf("expected exact file bytes, got %d %q", recRead.Code, recRead.Body.String())
	}

	// Escape above bound workspace root -> 403 with actionable message
	recEscape := doFS("buildId="+buildID+"&op=read&path=../../outside.txt", true)
	if recEscape.Code != http.StatusForbidden || !strings.Contains(recEscape.Body.String(), "escapes workspace root") {
		t.Fatalf("expected 403 workspace escape error, got %d: %s", recEscape.Code, recEscape.Body.String())
	}
	if rec := doFS("buildId="+buildID+"&op=read&path=.env", true); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on .env read, got %d: %s", rec.Code, rec.Body.String())
	}
	if rec := doFS("buildId="+buildID+"&op=read&path=../.env", true); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on ../.env read, got %d: %s", rec.Code, rec.Body.String())
	}
}
