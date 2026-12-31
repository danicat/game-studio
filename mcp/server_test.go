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
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/danicat/game-studio/mcp/pixel"
	"github.com/danicat/game-studio/mcp/playtest"
	"github.com/danicat/mcp-app-kit/auth"
	"github.com/danicat/mcp-app-kit/auth/gemini"
	"github.com/danicat/mcp-app-kit/mcpui"
	"github.com/danicat/mcp-app-kit/settings"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/genai"
)

func isolateTestEnv(t *testing.T) string {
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
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(cleanHome, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(cleanHome, ".cache"))
	t.Setenv("APPDATA", filepath.Join(cleanHome, "AppData", "Roaming"))
	t.Setenv("LOCALAPPDATA", filepath.Join(cleanHome, "AppData", "Local"))
	t.Setenv("CLOUDSDK_CONFIG", filepath.Join(cleanHome, ".config", "gcloud"))
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", filepath.Join(cleanHome, "nonexistent_adc.json"))
	return cleanHome
}

func connectInMemoryMCPWithProvider(t *testing.T, advertiseUI bool, provider auth.Provider) (*mcp.ClientSession, *playtest.Service) {
	t.Helper()
	isolateTestEnv(t)
	ctx := context.Background()
	dataDir := t.TempDir()
	var authStore *auth.Store
	var geminiProv *gemini.Provider
	if provider != nil {
		if gp, ok := provider.(*gemini.Provider); ok {
			geminiProv = gp
		}
		var err error
		authStore, err = auth.NewStore(auth.StoreOptions{
			DataDir:     dataDir,
			Provider:    provider,
			EnvTemplate: playtest.EnvTemplate,
		})
		if err != nil {
			t.Fatalf("auth.NewStore failed: %v", err)
		}
	}
	svc, err := playtest.NewService(playtest.Config{
		DataDir:        dataDir,
		AuthStore:      authStore,
		GeminiProvider: geminiProv,
	})
	if err != nil {
		t.Fatalf("playtest.NewService failed: %v", err)
	}
	t.Cleanup(func() {
		_ = svc.Close()
	})

	server := NewServer(svc)
	var clientOpts *mcp.ClientOptions
	if advertiseUI {
		caps := &mcp.ClientCapabilities{}
		caps.AddExtension("io.modelcontextprotocol/ui", map[string]any{})
		clientOpts = &mcp.ClientOptions{Capabilities: caps}
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.1.0"}, clientOpts)

	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	if _, err := server.Connect(ctx, serverTransport, nil); err != nil {
		t.Fatalf("server.Connect failed: %v", err)
	}
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client.Connect failed: %v", err)
	}
	t.Cleanup(func() {
		_ = session.Close()
	})
	return session, svc
}

func connectInMemoryMCPWithCaps(t *testing.T, advertiseUI bool) (*mcp.ClientSession, *playtest.Service) {
	return connectInMemoryMCPWithProvider(t, advertiseUI, nil)
}

func connectInMemoryMCP(t *testing.T) (*mcp.ClientSession, *playtest.Service) {
	return connectInMemoryMCPWithCaps(t, true)
}

func decodeStructured[T any](t *testing.T, res *mcp.CallToolResult) T {
	t.Helper()
	if res.IsError {
		t.Fatalf("tool returned IsError=true: %s", callToolErrorText(t, res))
	}
	raw, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structuredContent: %v", err)
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal structuredContent: %v (raw=%s)", err, string(raw))
	}
	return out
}

func callToolErrorText(t *testing.T, res *mcp.CallToolResult) string {
	t.Helper()
	if !res.IsError {
		t.Fatalf("expected IsError=true, got IsError=false (structured=%+v)", res.StructuredContent)
	}
	var parts []string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func assertHasTextContent(t *testing.T, toolName string, res *mcp.CallToolResult) {
	t.Helper()
	if res == nil || len(res.Content) == 0 {
		t.Fatalf("%s returned empty Content; expected concise plain-text summary", toolName)
	}
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok && strings.TrimSpace(tc.Text) != "" {
			return
		}
	}
	t.Fatalf("%s Content missing non-empty TextContent: %+v", toolName, res.Content)
}

func makeMinimalPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	img.Set(0, 0, color.RGBA{R: 0, G: 255, B: 0, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode failed: %v", err)
	}
	return buf.Bytes()
}

func TestMCPServerDiscoveryAndTools(t *testing.T) {
	ctx := context.Background()
	session, svc := connectInMemoryMCP(t)

	if initRes := session.InitializeResult(); initRes == nil || initRes.ServerInfo == nil || initRes.ServerInfo.Version != version || version == "" {
		t.Fatalf("expected server version %q, got %+v", version, initRes)
	}
	if initRes := session.InitializeResult(); initRes.Capabilities == nil || initRes.Capabilities.Resources == nil {
		t.Fatalf("expected server Resources capability to be advertised, got %+v", initRes.Capabilities)
	}

	// 1. Verify strictly the 4 model-only Sprite Studio tools + open_playtest + app-only Playtest tools are registered
	toolsRes, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools failed: %v", err)
	}
	byName := make(map[string]*mcp.Tool, len(toolsRes.Tools))
	for _, tool := range toolsRes.Tools {
		byName[tool.Name] = tool
	}
	modelOnlyTools := []string{
		"sprite_normalize",
		"pixel_process",
		"sprite_animate",
		"image_generate",
	}
	modelAndAppTools := []string{
		"open_playtest",
		"playtest_workspace",
		"game_studio_settings",
	}
	appOnlyTools := []string{
		"playtest_get_state",
		"playtest_await_bind",
		"playtest_build",
		"playtest_inspect_workspace",
		"playtest_get_settings",
		"playtest_save_settings",
		"playtest_save_loose_asset",
		"playtest_list_directory",
		"playtest_test_model",
		"app_get_settings",
		"app_configure_enterprise_auth",
		"app_refresh_auth",
		"playtest_sprite_generate_ref",
		"playtest_sprite_generate_video",
		"playtest_sprite_extract_action",
		"playtest_sprite_mask_edit",
		"playtest_sprite_pack_atlas",
		"playtest_sprite_export",
		"playtest_sprite_project_save",
		"playtest_sprite_project_load",
		"playtest_pixel_process",
	}
	for _, removed := range []string{
		"playtest_resolve_workspace",
		"playtest_sprite_load",
		"playtest_set_preferences",
		"music_synthesize",
		"sfx_synthesize",
		"sprite_compile",
		"music_generate",
	} {
		if _, exists := byName[removed]; exists {
			t.Fatalf("removed tool %q must not be registered", removed)
		}
	}
	wantTools := append(append([]string{}, modelOnlyTools...), modelAndAppTools...)
	wantTools = append(wantTools, appOnlyTools...)
	if len(byName) != len(wantTools) {
		t.Fatalf("expected %d registered tools, got %d (%+v)", len(wantTools), len(byName), byName)
	}
	for _, name := range wantTools {
		tool, ok := byName[name]
		if !ok {
			t.Fatalf("missing expected MCP tool %q in %+v", name, byName)
		}
		if tool.InputSchema == nil {
			t.Fatalf("tool %q missing InputSchema", name)
		}
	}
	for _, name := range modelOnlyTools {
		metaBytes, err := json.Marshal(byName[name].Meta)
		if err != nil {
			t.Fatalf("marshal %s meta: %v", name, err)
		}
		if !strings.Contains(string(metaBytes), `"visibility":["model"]`) {
			t.Fatalf("tool %q must explicitly set _meta.ui.visibility=[\"model\"], got %s", name, string(metaBytes))
		}
	}
	for _, name := range modelAndAppTools {
		metaBytes, err := json.Marshal(byName[name].Meta)
		if err != nil {
			t.Fatalf("marshal %s meta: %v", name, err)
		}
		if !strings.Contains(string(metaBytes), `"visibility":["model","app"]`) {
			t.Fatalf("tool %q must explicitly set _meta.ui.visibility=[\"model\",\"app\"], got %s", name, string(metaBytes))
		}
	}
	for _, name := range appOnlyTools {
		metaBytes, err := json.Marshal(byName[name].Meta)
		if err != nil {
			t.Fatalf("marshal %s meta: %v", name, err)
		}
		if !strings.Contains(string(metaBytes), `"visibility":["app"]`) {
			t.Fatalf("tool %q must explicitly set _meta.ui.visibility=[\"app\"], got %s", name, string(metaBytes))
		}
	}

	if openMetaBytes, err := json.Marshal(byName["open_playtest"].Meta); err != nil || !strings.Contains(string(openMetaBytes), `"hideFloatingComposer":true`) {
		t.Fatalf("open_playtest aux_pane entrypoint must set hideFloatingComposer=true, got %s (err=%v)", string(openMetaBytes), err)
	}

	for _, mediaTool := range []string{"image_generate", "sprite_animate"} {
		tool := byName[mediaTool]
		schemaMap, ok := tool.InputSchema.(map[string]any)
		if !ok {
			t.Fatalf("%s InputSchema is not a map: %T", mediaTool, tool.InputSchema)
		}
		if props, ok := schemaMap["properties"].(map[string]any); ok {
			if _, hasProj := props["project"]; hasProj {
				t.Fatalf("%s must not expose LLM-writable 'project' property", mediaTool)
			}
			if _, hasLoc := props["location"]; hasLoc {
				t.Fatalf("%s must not expose LLM-writable 'location' property", mediaTool)
			}
			if mediaTool == "image_generate" {
				for _, nb3Prop := range []string{"background", "task", "baseImage", "maskImage", "outDir", "previousInteractionId"} {
					if _, exists := props[nb3Prop]; !exists {
						t.Fatalf("image_generate missing Nano Banana 3 property %q", nb3Prop)
					}
				}
			}
		}
		if tool.OutputSchema == nil {
			t.Fatalf("%s missing OutputSchema", mediaTool)
		}
	}

	tmpDir := t.TempDir()

	// 2. sprite_normalize
	normPng := filepath.Join(tmpDir, "normalized.png")
	normRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "sprite_normalize",
		Arguments: map[string]any{
			"filePath":   filepath.Join("..", "tests", "fixtures", "sprite", "black_cat_anime.png"),
			"cols":       4,
			"rows":       8,
			"outPngPath": normPng,
		},
	})
	if err != nil {
		t.Fatalf("sprite_normalize CallTool failed: %v", err)
	}
	if _, statErr := os.Stat(normPng); statErr != nil {
		t.Fatalf("expected normalized PNG output: %v", statErr)
	}
	normReport := decodeStructured[map[string]any](t, normRes)
	if normReport["totalFrames"] != float64(32) {
		t.Fatalf("expected 32 frames from black_cat_anime.png, got %v", normReport["totalFrames"])
	}
	assertHasTextContent(t, "sprite_normalize", normRes)

	// 3. image_generate fail-fast validation and auth errors
	// (connectInMemoryMCP already isolated HOME, gcloud config, ADC, and all auth env vars.)

	badImgRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "image_generate",
		Arguments: map[string]any{
			"prompt":  "pixel knight",
			"model":   "imagen-4.0-generate-001",
			"outPath": filepath.Join(tmpDir, "knight.png"),
		},
	})
	if err != nil {
		t.Fatalf("image_generate CallTool failed: %v", err)
	}
	if errTxt := callToolErrorText(t, badImgRes); !strings.Contains(errTxt, "August 17, 2026") {
		t.Fatalf("expected Imagen shutdown message, got %q", errTxt)
	}

	badImgRes2, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "image_generate",
		Arguments: map[string]any{
			"prompt":     "pixel knight",
			"model":      "nano-banana-2.1",
			"resolution": "1K",
			"outPath":    filepath.Join(tmpDir, "knight.png"),
		},
	})
	if err != nil {
		t.Fatalf("image_generate CallTool failed: %v", err)
	}
	if errTxt := callToolErrorText(t, badImgRes2); !strings.Contains(errTxt, "nano-banana-3") {
		t.Fatalf("expected retired nano-banana-2.1 error pointing to nano-banana-3, got %q", errTxt)
	}

	noAuthImgRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "image_generate",
		Arguments: map[string]any{
			"prompt":  "pixel knight",
			"outPath": filepath.Join(tmpDir, "knight.png"),
		},
	})
	if err != nil {
		t.Fatalf("image_generate CallTool failed: %v", err)
	}
	if errTxt := callToolErrorText(t, noAuthImgRes); !strings.Contains(errTxt, "Gemini API key") || !strings.Contains(errTxt, "Gemini Enterprise") {
		t.Fatalf("expected fail-fast auth error, got %q", errTxt)
	}

	// End-to-end MCP tool call roundtrip for image_generate
	pngData := makeMinimalPNG(t, 8, 6)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "generateContent") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []any{
					map[string]any{
						"content": map[string]any{
							"role": "model",
							"parts": []any{
								map[string]any{
									"inlineData": map[string]any{
										"mimeType": "image/png",
										"data":     base64.StdEncoding.EncodeToString(pngData),
									},
								},
							},
						},
					},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":     "mcp-img-1",
			"status": "completed",
			"steps": []any{
				map[string]any{
					"type": "model_output",
					"content": []any{
						map[string]any{"type": "image", "data": base64.StdEncoding.EncodeToString(pngData), "mime_type": "image/png"},
					},
				},
			},
		})
	}))
	defer srv.Close()

	if err := svc.AuthStore().WriteKeys(map[string]string{
		auth.EnvGeminiAPIKey: "test-mcp-key",
	}, nil); err != nil {
		t.Fatalf("AuthStore.WriteKeys failed: %v", err)
	}
	t.Setenv("GOOGLE_GEMINI_BASE_URL", srv.URL)

	imgOut := filepath.Join(tmpDir, "gen_sprite.png")
	imgCallRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "image_generate",
		Arguments: map[string]any{
			"prompt":  "16-bit slime sprite",
			"outPath": imgOut,
		},
	})
	if err != nil {
		t.Fatalf("image_generate CallTool failed: %v", err)
	}
	imgReport := decodeStructured[map[string]any](t, imgCallRes)
	if imgReport["width"] != float64(8) || imgReport["height"] != float64(6) {
		t.Fatalf("unexpected image dimensions in report: %+v", imgReport)
	}
	assertHasTextContent(t, "image_generate", imgCallRes)
	sourcesSlice, ok := imgReport["groundingSources"].([]any)
	if !ok || len(sourcesSlice) != 0 {
		t.Fatalf("expected non-nil empty groundingSources array, got %#v", imgReport["groundingSources"])
	}
}

func TestPlaytestMCPAppMetadataAndResources(t *testing.T) {
	ctx := context.Background()
	session, svc := connectInMemoryMCP(t)

	toolsRes, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools failed: %v", err)
	}
	var openTool *mcp.Tool
	for _, tool := range toolsRes.Tools {
		if tool.Name == "open_playtest" {
			openTool = tool
			break
		}
	}
	if openTool == nil {
		t.Fatalf("open_playtest tool missing")
	}

	metaBytes, err := json.Marshal(openTool.Meta)
	if err != nil {
		t.Fatalf("marshal open_playtest meta: %v", err)
	}
	metaStr := string(metaBytes)
	if strings.Contains(metaStr, `"_meta"`) {
		t.Fatalf("open_playtest Meta double-nested _meta: %s", metaStr)
	}
	if !strings.Contains(metaStr, `"resourceUri":"ui://playtest/app.html"`) ||
		!strings.Contains(metaStr, `"aux_pane"`) ||
		strings.Contains(metaStr, `"global"`) {
		t.Fatalf("open_playtest Meta must include resourceUri and aux_pane entrypoint without global: %s", metaStr)
	}

	// Verify ui://playtest/app.html resource & CSP frameDomains without double-nesting _meta
	resList, err := session.ListResources(ctx, nil)
	if err != nil {
		t.Fatalf("ListResources failed: %v", err)
	}
	var appRes *mcp.Resource
	for _, r := range resList.Resources {
		if r.URI == playtestAppURI {
			appRes = r
			break
		}
	}
	if appRes == nil || appRes.MIMEType != mcpui.AppResourceMIME {
		t.Fatalf("missing ui://playtest/app.html resource with MIME %q: %+v", mcpui.AppResourceMIME, appRes)
	}
	resMetaBytes, err := json.Marshal(appRes.Meta)
	if err != nil {
		t.Fatalf("marshal resource meta: %v", err)
	}
	if strings.Contains(string(resMetaBytes), `"_meta"`) ||
		!strings.Contains(string(resMetaBytes), svc.Origin()) ||
		!strings.Contains(string(resMetaBytes), `"frameDomains"`) ||
		!strings.Contains(string(resMetaBytes), `"connectDomains"`) {
		t.Fatalf("unexpected resource _meta (must include frameDomains + connectDomains with %q and no nested _meta): %s", svc.Origin(), string(resMetaBytes))
	}

	readRes, err := session.ReadResource(ctx, &mcp.ReadResourceParams{URI: playtestAppURI})
	if err != nil {
		t.Fatalf("ReadResource(ui://playtest/app.html) failed: %v", err)
	}
	if len(readRes.Contents) != 1 || readRes.Contents[0].MIMEType != mcpui.AppResourceMIME || strings.TrimSpace(readRes.Contents[0].Text) == "" {
		t.Fatalf("unexpected ReadResource contents for ui://playtest/app.html: %+v", readRes.Contents)
	}

	// Verify open_playtest works with empty {} arguments (for "+" menu launches)
	// and never leaks the loopback secret token into structuredContent.
	openRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "open_playtest",
		Arguments: map[string]any{},
	})
	if err != nil {
		t.Fatalf("open_playtest({}) failed: %v", err)
	}
	rawOpenJSON, err := json.Marshal(openRes.StructuredContent)
	if err != nil {
		t.Fatalf("marshal open_playtest structuredContent: %v", err)
	}
	if strings.Contains(string(rawOpenJSON), svc.Token()) || strings.Contains(string(rawOpenJSON), "captureUploadUrl") {
		t.Fatalf("open_playtest structuredContent must never leak loopback token or upload URL: %s", string(rawOpenJSON))
	}
	openOut := decodeStructured[OpenPlaytestOutput](t, openRes)
	if openOut.RunnerOrigin != svc.Origin() || openOut.Workspace != "" || openOut.Pkg != "" || !openOut.NeedsWorkspace {
		t.Fatalf("expected unbound open_playtest({}) output with needsWorkspace=true, got: %+v", openOut)
	}

	// Verify app-only playtest_get_state delivers token-free upload URL, UploadToken, Theme, and read-only Settings
	// resolved via auth.Store without leaking secret API keys.
	if err := svc.AuthStore().WriteKeys(map[string]string{
		auth.EnvGeminiAPIKey: "AIzaSy-SUPER-SECRET-TEST-KEY-99999",
	}, nil); err != nil {
		t.Fatalf("AuthStore.WriteKeys failed: %v", err)
	}
	stateRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "playtest_get_state",
		Arguments: map[string]any{},
	})
	if err != nil {
		t.Fatalf("playtest_get_state({}) failed: %v", err)
	}
	stateOut := decodeStructured[PlaytestStateOutput](t, stateRes)
	if stateOut.RunnerOrigin != svc.Origin() ||
		stateOut.CaptureUploadURL != svc.CaptureUploadURL() ||
		strings.Contains(stateOut.CaptureUploadURL, "token=") ||
		stateOut.UploadToken != svc.Token() ||
		stateOut.Theme != playtest.DefaultTheme ||
		!stateOut.Settings.Auth.Configured ||
		stateOut.Settings.Auth.Backend != auth.BackendAPIKey ||
		strings.Contains(stateOut.Settings.Auth.Detail, "SUPER-SECRET") ||
		strings.Contains(stateOut.Settings.Auth.Detail, "AIzaSy") ||
		stateOut.GoToolchain == "" ||
		!stateOut.WasmReady {
		t.Fatalf("unexpected playtest_get_state({}) output: %+v", stateOut)
	}

	// Verify game_studio_settings persists theme and DVR duration to settings.json and reflects in playtest_get_state
	prefRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "game_studio_settings",
		Arguments: map[string]any{
			"action":         "update",
			"scope":          "global",
			"theme":          "dark",
			"dvrDurationSec": 60,
		},
	})
	if err != nil {
		t.Fatalf("game_studio_settings(update) failed: %v", err)
	}
	prefOut := decodeStructured[GameStudioSettingsOutput](t, prefRes)
	if prefOut.Effective["theme"] != "dark" || prefOut.Effective["dvrDurationSec"] != float64(60) {
		t.Fatalf("unexpected game_studio_settings output: %+v", prefOut)
	}
	if _, statErr := os.Stat(filepath.Join(svc.DataDir(), "preferences.json")); !os.IsNotExist(statErr) {
		t.Fatalf("expected legacy preferences.json not to be created, got err=%v", statErr)
	}

	// Verify loopback HTTP capture upload via X-Playtest-Token header & binary resource template readback
	pngData := makeMinimalPNG(t, 4, 4)
	uploadReq, err := http.NewRequest(http.MethodPost, stateOut.CaptureUploadURL+"?filename=smoke-bug.png", bytes.NewReader(pngData))
	if err != nil {
		t.Fatalf("build capture upload request: %v", err)
	}
	uploadReq.Header.Set("Content-Type", "image/png")
	uploadReq.Header.Set("X-Playtest-Token", stateOut.UploadToken)
	uploadResp, err := http.DefaultClient.Do(uploadReq)
	if err != nil {
		t.Fatalf("POST capture upload failed: %v", err)
	}
	defer func() { _ = uploadResp.Body.Close() }()
	if uploadResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 from POST capture upload, got %d", uploadResp.StatusCode)
	}
	var saved playtest.SaveCaptureOutput
	if err := json.NewDecoder(uploadResp.Body).Decode(&saved); err != nil {
		t.Fatalf("decode capture upload response: %v", err)
	}

	capRead, err := session.ReadResource(ctx, &mcp.ReadResourceParams{URI: saved.ResourceURI})
	if err != nil {
		t.Fatalf("ReadResource(%q) failed: %v", saved.ResourceURI, err)
	}
	if len(capRead.Contents) != 1 || !bytes.Equal(capRead.Contents[0].Blob, pngData) || capRead.Contents[0].MIMEType != "image/png" {
		t.Fatalf("captured PNG mismatch via MCP resource read")
	}

	if _, err := session.ReadResource(ctx, &mcp.ReadResourceParams{URI: "playtest://captures/00000000000000000000000000000000/missing.png"}); err == nil {
		t.Fatalf("expected error reading missing capture resource")
	}
}

func TestOpenPlaytestWorkspaceDiscovery(t *testing.T) {
	ctx := context.Background()

	// 1. Explicit workspace resolution auto-discovers ./examples/demo (stateless per call)
	session, _ := connectInMemoryMCP(t)
	gameWS := filepath.Join(t.TempDir(), "my-game")
	demoPkgDir := filepath.Join(gameWS, "examples", "demo")
	if err := os.MkdirAll(demoPkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gameWS, "go.mod"), []byte("module example.com/mygame\n\ngo 1.26\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(demoPkgDir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	openRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "open_playtest",
		Arguments: map[string]any{
			"workspace": gameWS,
		},
	})
	if err != nil {
		t.Fatalf("open_playtest(workspace) failed: %v", err)
	}
	openOut := decodeStructured[OpenPlaytestOutput](t, openRes)
	if openOut.Workspace != gameWS || openOut.Pkg != "." || !openOut.HasGoMod || openOut.NeedsWorkspace {
		t.Fatalf("expected open_playtest(workspace) to default to root '.' with needsWorkspace=false, got %+v", openOut)
	}

	// 1a. Explicit relative pkg resolves cleanly without magic discovery.
	explicitRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "open_playtest",
		Arguments: map[string]any{
			"workspace": gameWS,
			"pkg":       "./examples/demo",
		},
	})
	if err != nil {
		t.Fatalf("open_playtest(workspace, pkg) failed: %v", err)
	}
	explicitOut := decodeStructured[OpenPlaytestOutput](t, explicitRes)
	if explicitOut.Workspace != gameWS || explicitOut.Pkg != "./examples/demo" || !explicitOut.HasGoMod || explicitOut.NeedsWorkspace {
		t.Fatalf("expected explicit open_playtest(workspace, ./examples/demo), got %+v", explicitOut)
	}

	// 1b. Explicit missing pkg must fail fast rather than silently falling back.
	badPkgRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "open_playtest",
		Arguments: map[string]any{
			"workspace": gameWS,
			"pkg":       "./cmd/deleted",
		},
	})
	if err == nil && (badPkgRes == nil || !badPkgRes.IsError) {
		t.Fatalf("expected open_playtest with missing pkg ./cmd/deleted to fail fast, got %+v", badPkgRes)
	}

	// 2. Subsequent open_playtest({}) MUST remain strictly stateless/unbound (zero global sessionWorkspace leak).
	emptyRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "open_playtest",
		Arguments: map[string]any{},
	})
	if err != nil {
		t.Fatalf("open_playtest({}) failed: %v", err)
	}
	emptyOut := decodeStructured[OpenPlaytestOutput](t, emptyRes)
	if emptyOut.Workspace != "" || !emptyOut.NeedsWorkspace {
		t.Fatalf("expected open_playtest({}) to stay strictly unbound with needsWorkspace=true, got %+v", emptyOut)
	}

	// 3. CLI clients that do not advertise io.modelcontextprotocol/ui MUST be denied EVERY app-only tool.
	cliSession, _ := connectInMemoryMCPWithCaps(t, false)
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{name: "playtest_get_state", args: map[string]any{}},
		{name: "playtest_await_bind", args: map[string]any{"bind_token": "tok-cli-denied-1234567890"}},
		{name: "playtest_build", args: map[string]any{"workspace": gameWS, "pkg": "./examples/demo"}},
		{name: "playtest_inspect_workspace", args: map[string]any{"workspace": gameWS}},
		{name: "playtest_get_settings", args: map[string]any{}},
		{name: "playtest_save_settings", args: map[string]any{"scope": "global", "patch": map[string]any{"theme": "dark"}}},
		{name: "playtest_save_loose_asset", args: map[string]any{"sourcePath": "ref-template", "destinationPath": "~/Downloads/tpl.png"}},
		{name: "app_get_settings", args: map[string]any{}},
		{name: "app_configure_enterprise_auth", args: map[string]any{"project": "cli-denied-proj"}},
		{name: "app_refresh_auth", args: map[string]any{}},
		{name: "playtest_sprite_generate_ref", args: map[string]any{"workspace": gameWS, "characterName": "hero", "prompt": "cat"}},
		{name: "playtest_sprite_mask_edit", args: map[string]any{"workspace": gameWS, "chromaPngPath": filepath.Join(gameWS, "c.png"), "cols": 1, "rows": 1, "frameIndex": 0, "maskPngBase64": "x", "prompt": "fix"}},
		{name: "playtest_sprite_generate_video", args: map[string]any{"workspace": gameWS, "characterName": "hero", "refPath": filepath.Join(gameWS, "r.png"), "action": "idle"}},
		{name: "playtest_sprite_extract_action", args: map[string]any{"workspace": gameWS, "characterName": "hero", "action": "idle", "videoPath": filepath.Join(gameWS, "v.mp4")}},
		{name: "playtest_sprite_export", args: map[string]any{"workspace": gameWS, "characterName": "hero", "spritePngPath": filepath.Join(gameWS, "s.png"), "format": "aseprite"}},
		{name: "playtest_sprite_project_save", args: map[string]any{"workspace": gameWS, "characterName": "hero", "actions": []map[string]any{{"name": "idle", "framesCount": 4, "fps": 8}}}},
		{name: "playtest_sprite_project_load", args: map[string]any{"workspace": gameWS, "projectPath": filepath.Join(gameWS, "hero.spriteproj.json")}},
		{name: "playtest_sprite_pack_atlas", args: map[string]any{"workspace": gameWS, "characterName": "hero", "actions": []map[string]any{{"path": filepath.Join(gameWS, "c.png"), "cols": 1, "tag": "idle"}}}},
		{name: "playtest_pixel_process", args: map[string]any{"workspace": gameWS, "filePath": filepath.Join(gameWS, "s.png")}},
	} {
		res, callErr := cliSession.CallTool(ctx, &mcp.CallToolParams{
			Name:      tc.name,
			Arguments: tc.args,
		})
		if callErr != nil {
			t.Fatalf("%s transport error: %v", tc.name, callErr)
		}
		errTxt := callToolErrorText(t, res)
		if !strings.Contains(errTxt, "io.modelcontextprotocol/ui") {
			t.Fatalf("expected %s to require io.modelcontextprotocol/ui, got %q", tc.name, errTxt)
		}
	}
}

func TestOpenPlaytestBindTokenRendezvous(t *testing.T) {
	ctx := context.Background()
	session, _ := connectInMemoryMCP(t)

	wsA := filepath.Join(t.TempDir(), "checkout-a")
	wsB := filepath.Join(t.TempDir(), "checkout-b")
	for _, ws := range []string{wsA, wsB} {
		if err := os.MkdirAll(ws, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ws, "go.mod"), []byte("module example.com/testgame\n\ngo 1.26\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ws, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Concurrent waiters on two distinct tokens receive only their own workspace (zero cross-contamination).
	type awaitOutcome struct {
		out PlaytestAwaitBindOutput
		err error
	}
	chA := make(chan awaitOutcome, 1)
	chB := make(chan awaitOutcome, 1)

	const (
		tokAlpha = "bind-token-alpha-11110000"
		tokBeta  = "bind-token-beta-222200000"
		tokEarly = "bind-token-early-33330000"
	)

	go func() {
		res, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name: "playtest_await_bind",
			Arguments: map[string]any{
				"bind_token": tokAlpha,
				"timeout_ms": 5000,
			},
		})
		if err != nil {
			chA <- awaitOutcome{err: err}
			return
		}
		chA <- awaitOutcome{out: decodeStructured[PlaytestAwaitBindOutput](t, res)}
	}()
	go func() {
		res, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name: "playtest_await_bind",
			Arguments: map[string]any{
				"bind_token": tokBeta,
				"timeout_ms": 5000,
			},
		})
		if err != nil {
			chB <- awaitOutcome{err: err}
			return
		}
		chB <- awaitOutcome{out: decodeStructured[PlaytestAwaitBindOutput](t, res)}
	}()

	// Fulfill B first, then A.
	if _, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "open_playtest",
		Arguments: map[string]any{
			"workspace":  wsB,
			"bind_token": tokBeta,
		},
	}); err != nil {
		t.Fatalf("open_playtest(wsB) failed: %v", err)
	}
	if _, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "open_playtest",
		Arguments: map[string]any{
			"workspace":  wsA,
			"bind_token": tokAlpha,
		},
	}); err != nil {
		t.Fatalf("open_playtest(wsA) failed: %v", err)
	}

	gotA := <-chA
	gotB := <-chB
	if gotA.err != nil || !gotA.out.Bound || gotA.out.Workspace != wsA {
		t.Fatalf("token A mismatch: %+v", gotA)
	}
	if gotB.err != nil || !gotB.out.Bound || gotB.out.Workspace != wsB {
		t.Fatalf("token B mismatch: %+v", gotB)
	}

	// 2. Tokens are strictly single-use: re-awaiting a consumed token times out unbound.
	replayRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_await_bind",
		Arguments: map[string]any{
			"bind_token": tokAlpha,
			"timeout_ms": 120,
		},
	})
	if err != nil {
		t.Fatalf("replay playtest_await_bind failed: %v", err)
	}
	replayOut := decodeStructured[PlaytestAwaitBindOutput](t, replayRes)
	if replayOut.Bound {
		t.Fatalf("expected consumed bind_token not to replay, got %+v", replayOut)
	}

	// 3. Fulfill-before-await race: open_playtest arrives first, waiter picks it up immediately.
	if _, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "open_playtest",
		Arguments: map[string]any{
			"workspace":  wsA,
			"bind_token": tokEarly,
		},
	}); err != nil {
		t.Fatalf("early open_playtest failed: %v", err)
	}
	earlyRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_await_bind",
		Arguments: map[string]any{
			"bind_token": tokEarly,
			"timeout_ms": 2000,
		},
	})
	if err != nil {
		t.Fatalf("early playtest_await_bind failed: %v", err)
	}
	earlyOut := decodeStructured[PlaytestAwaitBindOutput](t, earlyRes)
	if !earlyOut.Bound || earlyOut.Workspace != wsA {
		t.Fatalf("expected immediate pickup for early fulfill, got %+v", earlyOut)
	}
}

func TestPlaytestBuildEmitsProgressNotifications(t *testing.T) {
	isolateTestEnv(t)
	ctx := context.Background()
	svc, err := playtest.NewService(playtest.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("playtest.NewService failed: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	var progressEvents []*mcp.ProgressNotificationParams
	server := NewServer(svc)
	progressCaps := &mcp.ClientCapabilities{}
	progressCaps.AddExtension("io.modelcontextprotocol/ui", map[string]any{})
	client := mcp.NewClient(&mcp.Implementation{Name: "progress-client", Version: "0.1.0"}, &mcp.ClientOptions{
		Capabilities: progressCaps,
		ProgressNotificationHandler: func(_ context.Context, req *mcp.ProgressNotificationClientRequest) {
			if req != nil && req.Params != nil {
				progressEvents = append(progressEvents, req.Params)
			}
		},
	})

	srvT, cliT := mcp.NewInMemoryTransports()
	if _, err := server.Connect(ctx, srvT, nil); err != nil {
		t.Fatalf("server.Connect failed: %v", err)
	}
	session, err := client.Connect(ctx, cliT, nil)
	if err != nil {
		t.Fatalf("client.Connect failed: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })

	gameDir := filepath.Join(t.TempDir(), "progress_game")
	if err := os.MkdirAll(gameDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gameDir, "go.mod"), []byte("module example.com/progress_game\n\ngo 1.26\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gameDir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	params := &mcp.CallToolParams{
		Name: "playtest_build",
		Arguments: map[string]any{
			"workspace": gameDir,
			"pkg":       ".",
		},
	}
	params.SetProgressToken("build-tok-1")

	res, err := session.CallTool(ctx, params)
	if err != nil {
		t.Fatalf("playtest_build with progress token failed: %v", err)
	}
	out := decodeStructured[playtest.BuildResult](t, res)
	if !out.OK {
		t.Fatalf("expected playtest_build OK=true, got %+v", out)
	}
	if len(progressEvents) < 2 {
		t.Fatalf("expected at least 2 progress notifications (start + finish), got %d (%+v)", len(progressEvents), progressEvents)
	}
	if progressEvents[0].ProgressToken != "build-tok-1" || progressEvents[len(progressEvents)-1].Progress != 100 {
		t.Fatalf("unexpected progress events: %+v", progressEvents)
	}
}

func TestMCPConfigSettingsAndReload(t *testing.T) {
	ctx := context.Background()
	isolateTestEnv(t)

	probeCalls := 0
	var probeErr error
	var lastProbeBackend genai.Backend
	provider := gemini.NewProvider(gemini.WithProbeFunc(func(_ context.Context, cli *genai.Client) error {
		probeCalls++
		lastProbeBackend = cli.ClientConfig().Backend
		return probeErr
	}))
	session, svc := connectInMemoryMCPWithProvider(t, true, provider)
	envPath := svc.AuthStore().EnvPath()

	// 1. app_get_settings reports unconfigured status before .env exists.
	initRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "app_get_settings",
		Arguments: map[string]any{},
	})
	if err != nil {
		t.Fatalf("app_get_settings failed: %v", err)
	}
	initSettings := decodeStructured[auth.SettingsPayload](t, initRes)
	if initSettings.EnvPath != envPath || initSettings.EnvExists || initSettings.Auth.Configured || initSettings.Auth.Backend != auth.BackendNone {
		t.Fatalf("unexpected initial app_get_settings output: %+v", initSettings)
	}

	// 2. app_refresh_auth fails fast when .env does not exist on disk.
	missingRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "app_refresh_auth",
		Arguments: map[string]any{},
	})
	if err != nil {
		t.Fatalf("app_refresh_auth transport error: %v", err)
	}
	if errTxt := callToolErrorText(t, missingRes); !strings.Contains(errTxt, "not found") {
		t.Fatalf("expected missing .env error, got %q", errTxt)
	}
	if probeCalls != 0 {
		t.Fatalf("probe must not run when .env is missing, got %d calls", probeCalls)
	}

	// 3. app_configure_enterprise_auth writes mode 0600 .env (defaulting location to global),
	//    hot-reloads snapshot, and NEVER runs Probe (save-only!).
	badEntRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "app_configure_enterprise_auth",
		Arguments: map[string]any{"project": "   "},
	})
	if err != nil {
		t.Fatalf("app_configure_enterprise_auth transport error: %v", err)
	}
	if errTxt := callToolErrorText(t, badEntRes); !strings.Contains(errTxt, "project ID") {
		t.Fatalf("expected empty project rejection, got %q", errTxt)
	}

	cfgEntRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "app_configure_enterprise_auth",
		Arguments: map[string]any{"project": "studio-vertex-proj"},
	})
	if err != nil {
		t.Fatalf("app_configure_enterprise_auth failed: %v", err)
	}
	cfgEnt := decodeStructured[auth.SettingsPayload](t, cfgEntRes)
	if !cfgEnt.EnvExists || cfgEnt.Auth.Backend != auth.BackendEnterprise || cfgEnt.Auth.Project != "studio-vertex-proj" || cfgEnt.Auth.Location != "global" {
		t.Fatalf("unexpected app_configure_enterprise_auth output: %+v", cfgEnt)
	}
	if probeCalls != 0 {
		t.Fatalf("app_configure_enterprise_auth must be save-only (0 probe calls), got %d", probeCalls)
	}
	if st, statErr := os.Stat(envPath); statErr != nil || (runtime.GOOS != "windows" && st.Mode().Perm() != 0o600) {
		t.Fatalf("expected mode 0600 .env file, got err=%v mode=%v", statErr, st.Mode().Perm())
	}

	// 4. app_refresh_auth fails fast on backend mismatch before probing.
	mismatchRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "app_refresh_auth",
		Arguments: map[string]any{"expected_backend": "gemini_api"},
	})
	if err != nil {
		t.Fatalf("app_refresh_auth mismatch transport error: %v", err)
	}
	if errTxt := callToolErrorText(t, mismatchRes); !strings.Contains(errTxt, "mismatch") || !strings.Contains(errTxt, "gemini_api") || !strings.Contains(errTxt, "gemini_enterprise") {
		t.Fatalf("expected backend mismatch error, got %q", errTxt)
	}
	if probeCalls != 0 {
		t.Fatalf("probe must not run on backend mismatch, got %d calls", probeCalls)
	}

	// 5. app_refresh_auth fails fast when enterprise ADC is not signed in.
	noADCRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "app_refresh_auth",
		Arguments: map[string]any{"expected_backend": "gemini_enterprise"},
	})
	if err != nil {
		t.Fatalf("app_refresh_auth no-ADC transport error: %v", err)
	}
	if errTxt := callToolErrorText(t, noADCRes); !strings.Contains(errTxt, "create Gemini Enterprise client failed") {
		t.Fatalf("expected enterprise client init error without ADC, got %q", errTxt)
	}
	if probeCalls != 0 {
		t.Fatalf("probe must not run when ADC client construction fails, got %d calls", probeCalls)
	}

	// 6. With valid ADC file, app_refresh_auth passes probe for gemini_enterprise.
	adcPath := filepath.Join(t.TempDir(), "adc.json")
	if err := os.WriteFile(adcPath, []byte(`{"client_id":"c","client_secret":"s","refresh_token":"r","type":"authorized_user"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", adcPath)
	entRefreshRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "app_refresh_auth",
		Arguments: map[string]any{"expected_backend": "gemini_enterprise"},
	})
	if err != nil {
		t.Fatalf("app_refresh_auth enterprise failed: %v", err)
	}
	entRefreshed := decodeStructured[auth.SettingsPayload](t, entRefreshRes)
	if !entRefreshed.Auth.Configured || entRefreshed.Auth.Backend != auth.BackendEnterprise || entRefreshed.Auth.Project != "studio-vertex-proj" {
		t.Fatalf("unexpected enterprise refresh output: %+v", entRefreshed)
	}
	if probeCalls != 1 || lastProbeBackend != genai.BackendVertexAI {
		t.Fatalf("expected 1 enterprise probe call, got calls=%d backend=%v", probeCalls, lastProbeBackend)
	}

	// 7. Switching to GEMINI_API_KEY in .env hot-reloads via app_refresh_auth, returns secret-free classified probe errors, and succeeds cleanly.
	const secretKey = "AIzaSyEnvFileSecretKey123456"
	if err := svc.AuthStore().WriteKeys(map[string]string{
		auth.EnvUseEnterprise: "false",
		auth.EnvGeminiAPIKey:  secretKey,
	}, nil); err != nil {
		t.Fatalf("AuthStore.WriteKeys failed: %v", err)
	}

	probeErr = genai.APIError{Code: http.StatusUnauthorized, Message: "invalid key " + secretKey}
	probeFailRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "app_refresh_auth",
		Arguments: map[string]any{"expected_backend": "gemini_api"},
	})
	if err != nil {
		t.Fatalf("app_refresh_auth probe fail transport error: %v", err)
	}
	failTxt := callToolErrorText(t, probeFailRes)
	if strings.Contains(failTxt, secretKey) || strings.Contains(failTxt, "AIzaSy") || !strings.Contains(failTxt, "401") {
		t.Fatalf("expected secret-free classified 401 probe error, got %q", failTxt)
	}

	probeErr = nil
	apiRefreshRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "app_refresh_auth",
		Arguments: map[string]any{"expected_backend": "gemini_api"},
	})
	if err != nil {
		t.Fatalf("app_refresh_auth gemini_api failed: %v", err)
	}
	rawRefreshJSON, _ := json.Marshal(apiRefreshRes)
	if strings.Contains(string(rawRefreshJSON), secretKey) {
		t.Fatalf("app_refresh_auth leaked raw GEMINI_API_KEY: %s", string(rawRefreshJSON))
	}
	apiRefreshed := decodeStructured[auth.SettingsPayload](t, apiRefreshRes)
	if !apiRefreshed.Auth.Configured || apiRefreshed.Auth.Backend != auth.BackendAPIKey || apiRefreshed.Auth.Source != auth.EnvGeminiAPIKey {
		t.Fatalf("expected gemini_api configured from .env, got %+v", apiRefreshed)
	}
	if lastProbeBackend != genai.BackendGeminiAPI {
		t.Fatalf("expected BackendGeminiAPI on gemini_api probe, got %v", lastProbeBackend)
	}

	// 8. Verify playtest_get_state and playtest_set_preferences never leak secrets and persist preferences.
	getRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "playtest_get_state",
		Arguments: map[string]any{},
	})
	if err != nil {
		t.Fatalf("playtest_get_state failed: %v", err)
	}
	if raw, _ := json.Marshal(getRes); strings.Contains(string(raw), secretKey) {
		t.Fatalf("playtest_get_state leaked raw GEMINI_API_KEY: %s", string(raw))
	}
	stateOut := decodeStructured[PlaytestStateOutput](t, getRes)
	if stateOut.Settings.Auth.Backend != auth.BackendAPIKey {
		t.Fatalf("expected playtest_get_state Settings.Auth.Backend=gemini_api, got %+v", stateOut.Settings)
	}

	prefRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "game_studio_settings",
		Arguments: map[string]any{
			"action": "update",
			"scope":  "global",
			"theme":  "dark",
		},
	})
	if err != nil {
		t.Fatalf("game_studio_settings(update) failed: %v", err)
	}
	if raw, _ := json.Marshal(prefRes); strings.Contains(string(raw), secretKey) {
		t.Fatalf("game_studio_settings leaked raw GEMINI_API_KEY: %s", string(raw))
	}
	prefState := decodeStructured[GameStudioSettingsOutput](t, prefRes)
	if prefState.Effective["theme"] != "dark" || !prefState.Auth.Configured || prefState.Auth.Backend != string(auth.BackendAPIKey) {
		t.Fatalf("unexpected GameStudioSettingsOutput: %+v", prefState)
	}

	// 9. Verify image_generate authenticates using hot-reloaded .env GEMINI_API_KEY.
	var sawAPIKeyHeader string
	pngBytes := makeMinimalPNG(t, 4, 4)
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAPIKeyHeader = r.Header.Get("x-goog-api-key")
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "generateContent") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []any{
					map[string]any{
						"content": map[string]any{
							"role": "model",
							"parts": []any{
								map[string]any{
									"inlineData": map[string]any{
										"mimeType": "image/png",
										"data":     base64.StdEncoding.EncodeToString(pngBytes),
									},
								},
							},
						},
					},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":     "inter-settings-key",
			"status": "completed",
			"steps": []any{
				map[string]any{
					"type": "model_output",
					"content": []any{
						map[string]any{
							"type":      "image",
							"data":      base64.StdEncoding.EncodeToString(pngBytes),
							"mime_type": "image/png",
						},
					},
				},
			},
		})
	}))
	defer apiSrv.Close()
	t.Setenv("GOOGLE_GEMINI_BASE_URL", apiSrv.URL)

	outImg := filepath.Join(t.TempDir(), "settings_auth.png")
	imgRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "image_generate",
		Arguments: map[string]any{
			"prompt":  "pixel sword",
			"outPath": outImg,
		},
	})
	if err != nil {
		t.Fatalf("image_generate with .env API key failed: %v", err)
	}
	if imgRes.IsError {
		t.Fatalf("expected image_generate success, got error: %s", callToolErrorText(t, imgRes))
	}
	if sawAPIKeyHeader != secretKey {
		t.Fatalf("expected x-goog-api-key=%q from .env, got %q", secretKey, sawAPIKeyHeader)
	}

	// 10. External edits to .env (e.g. from `setup auth` CLI) appear immediately in app_get_settings
	//     without invoking the live network Probe!
	probesBefore := probeCalls
	if err := os.WriteFile(envPath, []byte("GOOGLE_GENAI_USE_ENTERPRISE=\"true\"\nGOOGLE_CLOUD_PROJECT=\"external-cli-project\"\nGOOGLE_CLOUD_LOCATION=\"global\"\n"), 0o600); err != nil {
		t.Fatalf("write external .env edit failed: %v", err)
	}
	extGetRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "app_get_settings",
		Arguments: map[string]any{},
	})
	if err != nil {
		t.Fatalf("app_get_settings after external .env edit failed: %v", err)
	}
	extSettings := decodeStructured[auth.SettingsPayload](t, extGetRes)
	if extSettings.Auth.Backend != auth.BackendEnterprise || extSettings.Auth.Project != "external-cli-project" || !extSettings.Auth.Configured {
		t.Fatalf("expected app_get_settings to re-parse external .env edit immediately, got %+v", extSettings)
	}
	if probeCalls != probesBefore {
		t.Fatalf("app_get_settings must not run network Probe (before=%d after=%d)", probesBefore, probeCalls)
	}
}

func TestSetupAuthCLIDelegatesToKit(t *testing.T) {
	isolateTestEnv(t)
	ctx := context.Background()
	dataDir := t.TempDir()

	if code := runSetupAuth(ctx, []string{"--data-dir", dataDir, "--init"}); code != 0 {
		t.Fatalf("setup auth --init returned %d, want 0", code)
	}
	envPath := filepath.Join(dataDir, ".env")
	if info, err := os.Stat(envPath); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Fatalf("expected mode 0600 .env at %q after --init, got err=%v", envPath, err)
	}
}

func TestSpriteEditorMCPToolsAndHTTP(t *testing.T) {
	ctx := context.Background()
	session, svc := connectInMemoryMCP(t)

	wsDir := t.TempDir()
	assetsDir := filepath.Join(wsDir, "internal", "assets")
	if err := os.MkdirAll(assetsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Create a 128x32 (4x1 of 32x32) transparent RGBA sprite strip with non-empty colored blocks per cell.
	strip := image.NewRGBA(image.Rect(0, 0, 128, 32))
	for cell := 0; cell < 4; cell++ {
		for y := 6; y < 28; y++ {
			for x := cell*32 + 8; x < cell*32+24; x++ {
				strip.Set(x, y, color.RGBA{R: uint8(60 + cell*40), G: 180, B: 220, A: 255})
			}
		}
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, strip); err != nil {
		t.Fatal(err)
	}
	pngPath := filepath.Join(assetsDir, "hero.png")
	if err := os.WriteFile(pngPath, pngBuf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Load raw strip via Service.LoadSpriteSheet confined to wsDir (auto-detects 4x1 of 32x32)
	loaded, err := svc.LoadSpriteSheet(wsDir, pngPath)
	if err != nil {
		t.Fatalf("LoadSpriteSheet failed: %v", err)
	}
	if loaded.Cols != 4 || loaded.Rows != 1 || loaded.FrameWidth != 32 || len(loaded.Frames) != 4 || !strings.Contains(loaded.ImageURL, "workspace=") {
		t.Fatalf("unexpected LoadSpriteSheet geometry/url: %+v", loaded)
	}

	// 2. Verify loopback HTTP sprite image endpoint requires X-Playtest-Token
	reqUnauth, _ := http.NewRequest(http.MethodGet, loaded.ImageURL, nil)
	respUnauth, err := http.DefaultClient.Do(reqUnauth)
	if err != nil {
		t.Fatalf("GET unauth sprite-image failed: %v", err)
	}
	_ = respUnauth.Body.Close()
	if respUnauth.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 without token, got %d", respUnauth.StatusCode)
	}

	reqAuth, _ := http.NewRequest(http.MethodGet, loaded.ImageURL, nil)
	reqAuth.Header.Set("X-Playtest-Token", svc.Token())
	respAuth, err := http.DefaultClient.Do(reqAuth)
	if err != nil {
		t.Fatalf("GET auth sprite-image failed: %v", err)
	}
	_ = respAuth.Body.Close()
	if respAuth.StatusCode != http.StatusOK || respAuth.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("expected 200 image/png with token, got %d (%s)", respAuth.StatusCode, respAuth.Header.Get("Content-Type"))
	}

	// 3. End-to-end 3-layer cascading chroma pipeline:
	//    Layer 1 (Reference) -> Layer 2 (Opaque Chroma Sheet) -> Layer 3 (Transparent Sprite)
	//    plus full-sheet Layer 2 binary mask edit cascading to Layer 3 and Master Atlas packing!
	if err := svc.AuthStore().WriteKeys(map[string]string{
		auth.EnvGeminiAPIKey: "test-sprite-studio-key",
	}, nil); err != nil {
		t.Fatalf("AuthStore.WriteKeys failed: %v", err)
	}

	var mockCallIdx int
	refPng := makeMinimalPNG(t, 64, 64)

	// Layer 2: 2048x512 (4x1 of 512x512) 100% opaque magenta chroma sheet with 3-tone shaded sprites per cell
	makeChromaSheet := func(cols, rows, cellSz int, highlightBoost uint8) []byte {
		w, h := cols*cellSz, rows*cellSz
		sheet := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				sheet.SetRGBA(x, y, color.RGBA{R: 255, G: 0, B: 255, A: 255})
			}
		}
		for r := 0; r < rows; r++ {
			for c := 0; c < cols; c++ {
				x0 := c*cellSz + cellSz/4
				x1 := c*cellSz + (cellSz*3)/4
				y0 := r*cellSz + cellSz/6
				y1 := r*cellSz + (cellSz*5)/6
				for y := y0; y < y1; y++ {
					for x := x0; x < x1; x++ {
						col := color.RGBA{R: uint8(min(255, 90+c*20+int(highlightBoost))), G: 145, B: 215, A: 255}
						if y < y0+(y1-y0)/3 {
							col = color.RGBA{R: 240, G: 245, B: 255, A: 255}
						} else if y > y0+((y1-y0)*2)/3 {
							col = color.RGBA{R: 28, G: 36, B: 64, A: 255}
						}
						sheet.SetRGBA(x, y, col)
					}
				}
			}
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, sheet); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}

	chromaSheet4x1 := makeChromaSheet(4, 1, 512, 0)
	editedChromaSheet4x1 := makeChromaSheet(4, 1, 512, 35)

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mockCallIdx++
		payload := refPng
		if mockCallIdx == 2 {
			payload = chromaSheet4x1
		} else if mockCallIdx >= 3 {
			payload = editedChromaSheet4x1
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "generateContent") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []any{
					map[string]any{
						"content": map[string]any{
							"role": "model",
							"parts": []any{
								map[string]any{
									"inlineData": map[string]any{
										"mimeType": "image/png",
										"data":     base64.StdEncoding.EncodeToString(payload),
									},
								},
							},
						},
					},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":     "inter-sprite-studio",
			"status": "completed",
			"steps": []any{
				map[string]any{
					"type": "model_output",
					"content": []any{
						map[string]any{
							"type":      "image",
							"data":      base64.StdEncoding.EncodeToString(payload),
							"mime_type": "image/png",
						},
					},
				},
			},
		})
	}))
	defer apiSrv.Close()
	t.Setenv("GOOGLE_GEMINI_BASE_URL", apiSrv.URL)

	genRefRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_sprite_generate_ref",
		Arguments: map[string]any{
			"workspace":     wsDir,
			"characterName": "knight",
			"prompt":        "armored cat knight with glowing blue sword",
			"style":         "pixel-art",
		},
	})
	if err != nil {
		t.Fatalf("playtest_sprite_generate_ref failed: %v", err)
	}
	genRef := decodeStructured[PlaytestSpriteGenerateRefOutput](t, genRefRes)
	if genRef.CharacterName != "knight" || genRef.RefPath == "" {
		t.Fatalf("unexpected playtest_sprite_generate_ref output: %+v", genRef)
	}

	// Prepare a Layer 2 opaque chroma sheet on disk and apply a binary-mask edit directly on Layer 2
	idleChromaPath := filepath.Join(wsDir, "assets", "raw", "knight", "idle_chroma.png")
	idleOutPngPath := filepath.Join(wsDir, "assets", "raw", "knight", "idle.png")
	if err := os.WriteFile(idleChromaPath, makeChromaSheet(4, 1, 256, 0), 0o644); err != nil {
		t.Fatal(err)
	}

	// Paint a valid white-on-black binary mask for frame 1 and edit directly on Layer 2 Chroma Sheet
	maskImg := image.NewRGBA(image.Rect(0, 0, 128, 128))
	for y := 0; y < 128; y++ {
		for x := 0; x < 128; x++ {
			if x >= 32 && x < 96 && y >= 32 && y < 96 {
				maskImg.SetRGBA(x, y, color.RGBA{R: 255, G: 255, B: 255, A: 255})
			} else {
				maskImg.SetRGBA(x, y, color.RGBA{R: 0, G: 0, B: 0, A: 255})
			}
		}
	}
	var maskPngBuf bytes.Buffer
	if err := png.Encode(&maskPngBuf, maskImg); err != nil {
		t.Fatal(err)
	}
	maskEditRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_sprite_mask_edit",
		Arguments: map[string]any{
			"workspace":     wsDir,
			"characterName": "knight",
			"action":        "idle",
			"chromaPngPath": idleChromaPath,
			"outPngPath":    idleOutPngPath,
			"cols":          4,
			"rows":          1,
			"chromaKey":     "#FF00FF",
			"style":         "pixel-art",
			"frameIndex":    1,
			"maskPngBase64": "data:image/png;base64," + base64.StdEncoding.EncodeToString(maskPngBuf.Bytes()),
			"prompt":        "brighten helmet visor",
			"refPath":       genRef.RefPath,
		},
	})
	if err != nil {
		t.Fatalf("playtest_sprite_mask_edit failed: %v", err)
	}
	maskEdited := decodeStructured[PlaytestSpriteGenerateActionOutput](t, maskEditRes)
	if len(maskEdited.Sprite.Frames) != 4 || maskEdited.ChromaPngPath != idleChromaPath {
		t.Fatalf("unexpected playtest_sprite_mask_edit result: %+v", maskEdited)
	}

	// Pack Master Atlas from Layer 2 chroma sheets (dropping frame 2 of idle -> 3 frames)
	packRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_sprite_pack_atlas",
		Arguments: map[string]any{
			"workspace":     wsDir,
			"characterName": "knight",
			"style":         "pixel-art",
			"chromaKey":     maskEdited.ChromaKey,
			"actions": []map[string]any{
				{
					"path":           maskEdited.ChromaPngPath,
					"cols":           maskEdited.Cols,
					"rows":           maskEdited.Rows,
					"chromaKey":      maskEdited.ChromaKey,
					"tag":            "idle",
					"durationMs":     125,
					"loop":           "forward",
					"excludedFrames": []int{2},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("playtest_sprite_pack_atlas failed: %v", err)
	}
	packed := decodeStructured[PlaytestSpritePackAtlasOutput](t, packRes)
	if !packed.Report.Passed || packed.Report.TotalFrames != 3 || len(packed.Sprite.Tags) != 1 || packed.Sprite.Tags[0].Name != "idle" {
		t.Fatalf("unexpected playtest_sprite_pack_atlas output (expected 3 kept frames after dropping frame 2): %+v", packed)
	}
	if !strings.HasSuffix(packed.AtlasPngPath, filepath.Join("internal", "assets", "knight.png")) {
		t.Fatalf("expected atlas at internal/assets/knight.png, got %q", packed.AtlasPngPath)
	}

	// Step 4: Export Sprite to binary .aseprite, animated .gif, and png-json
	aseRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_sprite_export",
		Arguments: map[string]any{
			"workspace":     wsDir,
			"characterName": "knight",
			"spritePngPath": packed.AtlasPngPath,
			"format":        "aseprite",
		},
	})
	if err != nil {
		t.Fatalf("playtest_sprite_export aseprite failed: %v", err)
	}
	aseOut := decodeStructured[PlaytestSpriteExportOutput](t, aseRes)
	if aseOut.Format != "aseprite" || !strings.HasSuffix(aseOut.FilePath, ".aseprite") || aseOut.BytesWritten < 128 {
		t.Fatalf("unexpected aseprite export output: %+v", aseOut)
	}
	aseBytes, err := os.ReadFile(aseOut.FilePath)
	if err != nil {
		t.Fatalf("read exported .aseprite: %v", err)
	}
	// Verify standard Aseprite header magic 0xA5E0 (little-endian bytes 4..5)
	if len(aseBytes) < 128 || aseBytes[4] != 0xE0 || aseBytes[5] != 0xA5 {
		t.Fatalf("exported .aseprite missing valid 0xA5E0 header magic: got %x", aseBytes[:8])
	}

	gifRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_sprite_export",
		Arguments: map[string]any{
			"workspace":     wsDir,
			"characterName": "knight",
			"spritePngPath": packed.AtlasPngPath,
			"format":        "gif",
		},
	})
	if err != nil {
		t.Fatalf("playtest_sprite_export gif failed: %v", err)
	}
	gifOut := decodeStructured[PlaytestSpriteExportOutput](t, gifRes)
	if gifOut.Format != "gif" || !strings.HasSuffix(gifOut.FilePath, ".gif") || gifOut.BytesWritten < 32 {
		t.Fatalf("unexpected gif export output: %+v", gifOut)
	}

	// Verify built-in 1920x1080 Character Reference Template PNG + authenticated loopback upload route
	tplReq, _ := http.NewRequest(http.MethodGet, svc.RefTemplateURL(), nil)
	tplReq.Header.Set("X-Playtest-Token", svc.Token())
	tplResp, err := http.DefaultClient.Do(tplReq)
	if err != nil {
		t.Fatalf("GET /playtest/ref-template failed: %v", err)
	}
	defer func() { _ = tplResp.Body.Close() }()
	if tplResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /playtest/ref-template status = %d, want 200", tplResp.StatusCode)
	}
	tplCfg, _, err := image.DecodeConfig(tplResp.Body)
	if err != nil || tplCfg.Width != 1920 || tplCfg.Height != 1080 {
		t.Fatalf("expected 1920x1080 reference template PNG, got %dx%d (err=%v)", tplCfg.Width, tplCfg.Height, err)
	}

	// Step 5: Save & reopen .spriteproj.json (both via disk path and raw imported JSON)
	saveProjRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_sprite_project_save",
		Arguments: map[string]any{
			"workspace":     wsDir,
			"characterName": "knight",
			"style":         "pixel-art",
			"refPrompt":     "armored cat knight",
			"refPath":       genRef.RefPath,
			"atlasPngPath":  packed.AtlasPngPath,
			"atlasJsonPath": packed.AtlasJsonPath,
			"activeAction":  "idle",
			"actions": []map[string]any{
				{
					"name":           "idle",
					"prompt":         "Idle breathing animation facing right",
					"framesCount":    4,
					"fps":            8,
					"chromaPngPath":  maskEdited.ChromaPngPath,
					"chromaKey":      maskEdited.ChromaKey,
					"chromaCols":     maskEdited.Cols,
					"chromaRows":     maskEdited.Rows,
					"spritePngPath":  maskEdited.Sprite.PngPath,
					"excludedFrames": []int{2},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("playtest_sprite_project_save failed: %v", err)
	}
	savedProj := decodeStructured[PlaytestSpriteProjectSaveOutput](t, saveProjRes)
	if !strings.HasSuffix(savedProj.ProjectPath, "knight.spriteproj.json") || savedProj.Filename != "knight.spriteproj.json" {
		t.Fatalf("unexpected saved project output: %+v", savedProj)
	}
	if rawSaveJSON, _ := json.Marshal(saveProjRes.StructuredContent); strings.Contains(string(rawSaveJSON), "downloadUrl") {
		t.Fatalf("playtest_sprite_project_save must not emit downloadUrl for .spriteproj.json: %s", string(rawSaveJSON))
	}

	// Reopen via persisted disk path
	loadProjRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_sprite_project_load",
		Arguments: map[string]any{
			"workspace":   wsDir,
			"projectPath": savedProj.ProjectPath,
		},
	})
	if err != nil {
		t.Fatalf("playtest_sprite_project_load failed: %v", err)
	}
	loadedProj := decodeStructured[PlaytestSpriteProjectLoadOutput](t, loadProjRes)
	if loadedProj.CharacterName != "knight" || loadedProj.Style != "pixel-art" || loadedProj.RefPath != genRef.RefPath ||
		loadedProj.AtlasSprite == nil || len(loadedProj.Actions) != 1 || loadedProj.Actions[0].Sprite == nil ||
		len(loadedProj.Actions[0].ExcludedFrames) != 1 || loadedProj.Actions[0].ExcludedFrames[0] != 2 {
		t.Fatalf("unexpected hydrated sprite project: %+v", loadedProj)
	}

	// Reopen via raw JSON string (simulating native OS Open File Dialog)
	projBytes, err := os.ReadFile(savedProj.ProjectPath)
	if err != nil {
		t.Fatal(err)
	}
	loadRawRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_sprite_project_load",
		Arguments: map[string]any{
			"workspace":   wsDir,
			"projectJson": string(projBytes),
			"filename":    "knight.spriteproj.json",
		},
	})
	if err != nil {
		t.Fatalf("playtest_sprite_project_load from raw JSON failed: %v", err)
	}
	loadedRaw := decodeStructured[PlaytestSpriteProjectLoadOutput](t, loadRawRes)
	if loadedRaw.CharacterName != "knight" || loadedRaw.RefImageURL == "" || loadedRaw.Actions[0].Sprite == nil {
		t.Fatalf("unexpected raw-JSON hydrated sprite project: %+v", loadedRaw)
	}

	// Step 6: Verify image-guided reference normalization preserves source_reference.png & outputs reference.png
	srcConceptPath := filepath.Join(wsDir, "assets", "raw", "knight", "source_reference.png")
	if err := os.WriteFile(srcConceptPath, makeMinimalPNG(t, 128, 128), 0o644); err != nil {
		t.Fatal(err)
	}
	normRefRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_sprite_generate_ref",
		Arguments: map[string]any{
			"workspace":       wsDir,
			"characterName":   "knight",
			"prompt":          "generate reference sheet for paprika in chibi form",
			"sourceImagePath": srcConceptPath,
			"style":           "2d-hd",
		},
	})
	if err != nil {
		t.Fatalf("playtest_sprite_generate_ref (image-guided normalize) failed: %v", err)
	}
	normRef := decodeStructured[PlaytestSpriteGenerateRefOutput](t, normRefRes)
	if !strings.HasSuffix(normRef.RefPath, "reference.png") || normRef.RefPath == srcConceptPath {
		t.Fatalf("expected normalized reference.png distinct from source_reference.png, got %+v", normRef)
	}
}

func TestSpriteAnimateGridSpecsAndValidation(t *testing.T) {
	// Verify every supported frame count (3..12) packs cleanly into NB3 binary-mask bounds.
	for _, f := range []int{3, 4, 5, 6, 7, 8, 9, 10, 11, 12} {
		norm := normalizeSpriteFrameCount(f, "run")
		cols, rows, cellSize, res := chromaGridSpecForFrames(norm)
		if cols*rows != norm {
			t.Fatalf("frames=%d (norm=%d): cols*rows=%d != %d", f, norm, cols*rows, norm)
		}
		w, h := cols*cellSize, rows*cellSize
		area := w * h
		if w > 2048 || h > 2048 || area < 250000 || area > 4200000 {
			t.Fatalf("frames=%d -> %s (%dx%d, area=%d) outside NB3 binary mask bounds", norm, res, w, h, area)
		}
	}

	if def := defaultFramesForAction("run"); def != 10 {
		t.Fatalf("expected 10 default frames for run, got %d", def)
	}
	if !isLoopingSpriteAction("run") || !isLoopingSpriteAction("idle") || isLoopingSpriteAction("death") {
		t.Fatal("unexpected isLoopingSpriteAction classification")
	}

	ctx := context.Background()
	session, _ := connectInMemoryMCP(t)
	wsDir := t.TempDir()

	// Verify hashedAnchorPosePath invalidates cleanly when ref bytes, style, or chroma key change.
	refA := filepath.Join(wsDir, "ref_a.png")
	if err := os.WriteFile(refA, makeMinimalPNG(t, 32, 32), 0o644); err != nil {
		t.Fatal(err)
	}
	p1 := hashedAnchorPosePath(wsDir, refA, "2d-hd", "#FF00FF")
	p2 := hashedAnchorPosePath(wsDir, refA, "pixel-art", "#FF00FF")
	p3 := hashedAnchorPosePath(wsDir, refA, "2d-hd", "#00FF00")
	if p1 == p2 || p1 == p3 || p2 == p3 {
		t.Fatalf("expected distinct anchor cache keys for style/chroma changes: p1=%q p2=%q p3=%q", p1, p2, p3)
	}
	if err := os.WriteFile(refA, makeMinimalPNG(t, 48, 48), 0o644); err != nil {
		t.Fatal(err)
	}
	p4 := hashedAnchorPosePath(wsDir, refA, "2d-hd", "#FF00FF")
	if p4 == p1 {
		t.Fatalf("expected anchor cache key to change when reference image content changes: %q", p4)
	}

	// Reject missing refPath on sprite_animate cleanly.
	badAnimRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "sprite_animate",
		Arguments: map[string]any{
			"refPath":    "",
			"action":     "run",
			"outPngPath": filepath.Join(wsDir, "run.png"),
		},
	})
	if err != nil {
		t.Fatalf("CallTool transport error: %v", err)
	}
	if msg := callToolErrorText(t, badAnimRes); !strings.Contains(msg, "refPath is required") {
		t.Fatalf("expected refPath error, got: %s", msg)
	}
}

func TestWorkspaceConfinementAndCoEditingGuard(t *testing.T) {
	ctx := context.Background()
	session, _ := connectInMemoryMCP(t)

	wsDir := t.TempDir()
	outsideDir := t.TempDir()

	// Seed valid files inside wsDir and outsideDir.
	inSprite := filepath.Join(wsDir, "assets", "raw", "hero", "idle.png")
	inChroma := filepath.Join(wsDir, "assets", "raw", "hero", "idle_chroma.png")
	outSprite := filepath.Join(outsideDir, "escaped.png")
	if err := os.MkdirAll(filepath.Dir(inSprite), 0o755); err != nil {
		t.Fatal(err)
	}
	pngData := makeMinimalPNG(t, 32, 32)
	for _, p := range []string{inSprite, inChroma, outSprite} {
		if err := os.WriteFile(p, pngData, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 1. playtest_sprite_project_save: reject escaping path, accept relative and absolute paths inside wsDir.
	escSaveRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_sprite_project_save",
		Arguments: map[string]any{
			"workspace":     wsDir,
			"projectPath":   filepath.Join(outsideDir, "escape.spriteproj.json"),
			"characterName": "hero",
			"actions":       []map[string]any{{"name": "idle", "framesCount": 6, "fps": 8}},
		},
	})
	if err != nil {
		t.Fatalf("playtest_sprite_project_save transport error: %v", err)
	}
	if errTxt := callToolErrorText(t, escSaveRes); !strings.Contains(errTxt, "escapes base directory") {
		t.Fatalf("expected workspace escape error on project_save, got %q", errTxt)
	}

	relSaveRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_sprite_project_save",
		Arguments: map[string]any{
			"workspace":     wsDir,
			"projectPath":   "assets/raw/hero/rel_hero.spriteproj.json",
			"characterName": "hero",
			"style":         "2d-hd",
			"actions":       []map[string]any{{"name": "idle", "framesCount": 6, "fps": 8}},
		},
	})
	if err != nil {
		t.Fatalf("relative playtest_sprite_project_save failed: %v", err)
	}
	relSaved := decodeStructured[PlaytestSpriteProjectSaveOutput](t, relSaveRes)
	wantRel := filepath.Join(wsDir, "assets", "raw", "hero", "rel_hero.spriteproj.json")
	if relSaved.ProjectPath != wantRel {
		t.Fatalf("expected saved path %q, got %q", wantRel, relSaved.ProjectPath)
	}

	// Co-editing guard: re-saving identical content (even via absolute path inside wsDir) skips rewriting on disk.
	beforeInfo, err := os.Stat(wantRel)
	if err != nil {
		t.Fatal(err)
	}
	absSaveRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_sprite_project_save",
		Arguments: map[string]any{
			"workspace":     wsDir,
			"projectPath":   wantRel,
			"characterName": "hero",
			"style":         "2d-hd",
			"actions":       []map[string]any{{"name": "idle", "framesCount": 6, "fps": 8}},
		},
	})
	if err != nil {
		t.Fatalf("identical playtest_sprite_project_save failed: %v", err)
	}
	absSaved := decodeStructured[PlaytestSpriteProjectSaveOutput](t, absSaveRes)
	if absSaved.SavedAt != relSaved.SavedAt {
		t.Fatalf("expected co-editing guard to preserve SavedAt %q on identical save, got %q", relSaved.SavedAt, absSaved.SavedAt)
	}
	afterInfo, err := os.Stat(wantRel)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(beforeInfo, afterInfo) || !beforeInfo.ModTime().Equal(afterInfo.ModTime()) {
		t.Fatalf("expected co-editing guard to skip rewriting identical file (inode/mtime changed)")
	}

	// 2. playtest_sprite_export: reject escaping outPath and escaping spritePngPath.
	escExpOut, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_sprite_export",
		Arguments: map[string]any{
			"workspace":     wsDir,
			"characterName": "hero",
			"spritePngPath": inSprite,
			"format":        "png-json",
			"outPath":       filepath.Join(outsideDir, "escape.png"),
		},
	})
	if err != nil {
		t.Fatalf("playtest_sprite_export transport error: %v", err)
	}
	if errTxt := callToolErrorText(t, escExpOut); !strings.Contains(errTxt, "escapes base directory") {
		t.Fatalf("expected workspace escape error on export outPath, got %q", errTxt)
	}

	// Relative and absolute outPath inside wsDir succeed.
	okExpRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_sprite_export",
		Arguments: map[string]any{
			"workspace":     wsDir,
			"characterName": "hero",
			"spritePngPath": inSprite,
			"format":        "png-json",
			"outPath":       "internal/assets/hero_export.png",
		},
	})
	if err != nil {
		t.Fatalf("relative playtest_sprite_export failed: %v", err)
	}
	okExp := decodeStructured[PlaytestSpriteExportOutput](t, okExpRes)
	if okExp.FilePath != filepath.Join(wsDir, "internal", "assets", "hero_export.png") {
		t.Fatalf("unexpected export output: %+v", okExp)
	}

	// 3. playtest_sprite_mask_edit: reject escaping chromaPngPath, refPath, and outPngPath.
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{
			name: "chromaPngPath",
			args: map[string]any{"workspace": wsDir, "chromaPngPath": outSprite, "cols": 1, "rows": 1, "frameIndex": 0, "maskPngBase64": "x", "prompt": "fix"},
		},
		{
			name: "refPath",
			args: map[string]any{"workspace": wsDir, "chromaPngPath": inChroma, "refPath": outSprite, "cols": 1, "rows": 1, "frameIndex": 0, "maskPngBase64": "x", "prompt": "fix"},
		},
		{
			name: "outPngPath",
			args: map[string]any{"workspace": wsDir, "chromaPngPath": inChroma, "outPngPath": outSprite, "cols": 1, "rows": 1, "frameIndex": 0, "maskPngBase64": "x", "prompt": "fix"},
		},
	} {
		res, callErr := session.CallTool(ctx, &mcp.CallToolParams{Name: "playtest_sprite_mask_edit", Arguments: tc.args})
		if callErr != nil {
			t.Fatalf("mask_edit(%s) transport error: %v", tc.name, callErr)
		}
		if errTxt := callToolErrorText(t, res); !strings.Contains(errTxt, "escapes base directory") {
			t.Fatalf("expected workspace escape error on mask_edit %s, got %q", tc.name, errTxt)
		}
	}

	// 4. playtest_sprite_pack_atlas: reject escaping action path.
	escPackRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_sprite_pack_atlas",
		Arguments: map[string]any{
			"workspace":     wsDir,
			"characterName": "hero",
			"actions":       []map[string]any{{"path": outSprite, "cols": 1, "rows": 1, "tag": "idle"}},
		},
	})
	if err != nil {
		t.Fatalf("playtest_sprite_pack_atlas transport error: %v", err)
	}
	if errTxt := callToolErrorText(t, escPackRes); !strings.Contains(errTxt, "escapes base directory") {
		t.Fatalf("expected workspace escape error on pack_atlas, got %q", errTxt)
	}

	// 5. All remaining sprite tools MUST reject out-of-workspace paths:
	outVideo := filepath.Join(outsideDir, "escaped.mp4")
	if err := os.WriteFile(outVideo, []byte("ftypmp42"), 0o644); err != nil {
		t.Fatal(err)
	}
	outProj := filepath.Join(outsideDir, "escaped.spriteproj.json")
	if err := os.WriteFile(outProj, []byte(`{"version":1,"characterName":"hero","actions":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		label string
		tool  string
		args  map[string]any
	}{
		{
			label: "generate_ref sourceImagePath",
			tool:  "playtest_sprite_generate_ref",
			args:  map[string]any{"workspace": wsDir, "characterName": "hero", "prompt": "cat", "sourceImagePath": outSprite},
		},
		{
			label: "generate_video refPath",
			tool:  "playtest_sprite_generate_video",
			args:  map[string]any{"workspace": wsDir, "characterName": "hero", "action": "idle", "refPath": outSprite},
		},
		{
			label: "generate_video anchorPosePath",
			tool:  "playtest_sprite_generate_video",
			args:  map[string]any{"workspace": wsDir, "characterName": "hero", "action": "idle", "refPath": inSprite, "anchorPosePath": outSprite},
		},
		{
			label: "extract_action videoPath",
			tool:  "playtest_sprite_extract_action",
			args:  map[string]any{"workspace": wsDir, "characterName": "hero", "action": "idle", "videoPath": outVideo},
		},
		{
			label: "project_load projectPath",
			tool:  "playtest_sprite_project_load",
			args:  map[string]any{"workspace": wsDir, "projectPath": outProj},
		},
		{
			label: "project_load hydrated refPath",
			tool:  "playtest_sprite_project_load",
			args: map[string]any{
				"workspace":   wsDir,
				"projectJson": `{"version":1,"characterName":"hero","refPath":` + jsonQuote(t, outSprite) + `,"actions":[]}`,
			},
		},
		{
			label: "project_load hydrated atlasPngPath",
			tool:  "playtest_sprite_project_load",
			args: map[string]any{
				"workspace":   wsDir,
				"projectJson": `{"version":1,"characterName":"hero","atlasPngPath":` + jsonQuote(t, outSprite) + `,"actions":[]}`,
			},
		},
		{
			label: "project_load hydrated action videoPath",
			tool:  "playtest_sprite_project_load",
			args: map[string]any{
				"workspace":   wsDir,
				"projectJson": `{"version":1,"characterName":"hero","actions":[{"name":"idle","framesCount":4,"fps":8,"videoPath":` + jsonQuote(t, outVideo) + `}]}`,
			},
		},
		{
			label: "project_load hydrated action chromaPngPath",
			tool:  "playtest_sprite_project_load",
			args: map[string]any{
				"workspace":   wsDir,
				"projectJson": `{"version":1,"characterName":"hero","actions":[{"name":"idle","framesCount":4,"fps":8,"chromaPngPath":` + jsonQuote(t, outSprite) + `}]}`,
			},
		},
		{
			label: "pixel_process filePath",
			tool:  "playtest_pixel_process",
			args:  map[string]any{"workspace": wsDir, "filePath": outSprite},
		},
		{
			label: "pixel_process outPngPath",
			tool:  "playtest_pixel_process",
			args:  map[string]any{"workspace": wsDir, "filePath": inSprite, "outPngPath": filepath.Join(outsideDir, "out.png")},
		},
		{
			label: "pixel_process outJsonPath",
			tool:  "playtest_pixel_process",
			args:  map[string]any{"workspace": wsDir, "filePath": inSprite, "outJsonPath": filepath.Join(outsideDir, "out.json")},
		},
		{
			label: "sprite_export spritePngPath",
			tool:  "playtest_sprite_export",
			args:  map[string]any{"workspace": wsDir, "characterName": "hero", "spritePngPath": outSprite, "format": "png-json"},
		},
	} {
		res, callErr := session.CallTool(ctx, &mcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
		if callErr != nil {
			t.Fatalf("%s transport error: %v", tc.label, callErr)
		}
		errTxt := callToolErrorText(t, res)
		if !strings.Contains(errTxt, "outside the active workspace") && !strings.Contains(errTxt, "access denied") && !strings.Contains(errTxt, "escapes") {
			t.Fatalf("expected confinement error for %s, got %q", tc.label, errTxt)
		}
	}

	// Verify png-json export never emits jsonUrl.
	if rawExpJSON, _ := json.Marshal(okExpRes.StructuredContent); strings.Contains(string(rawExpJSON), "jsonUrl") {
		t.Fatalf("playtest_sprite_export must not emit jsonUrl: %s", string(rawExpJSON))
	}
}

func jsonQuote(t *testing.T, s string) string {
	t.Helper()
	b, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSpriteProjectLoadCrossWorkspaceResolvesAllAssets(t *testing.T) {
	ctx := context.Background()
	session, _ := connectInMemoryMCP(t)

	wsA := t.TempDir() // Active workspace in Playtest (e.g. aethervanguard)
	wsB := t.TempDir() // Workspace owning the sprite project (e.g. chibitenshi)
	heroDir := filepath.Join(wsB, "assets", "raw", "hero")
	if err := os.MkdirAll(heroDir, 0o755); err != nil {
		t.Fatalf("mkdir heroDir: %v", err)
	}

	pngBytes := makeMinimalPNG(t, 64, 64)
	refFile := filepath.Join(heroDir, "reference.png")
	srcFile := filepath.Join(heroDir, "source_reference.png")
	anchorFile := filepath.Join(heroDir, "anchor_pose_chroma.png")
	chromaFile := filepath.Join(heroDir, "idle_chroma.png")
	spriteFile := filepath.Join(heroDir, "idle.png")
	videoFile := filepath.Join(heroDir, "idle_omni.mp4")
	for _, f := range []string{refFile, srcFile, anchorFile, chromaFile, spriteFile} {
		if err := os.WriteFile(f, pngBytes, 0o644); err != nil {
			t.Fatalf("write %s: %v", f, err)
		}
	}
	if err := os.WriteFile(videoFile, []byte("ftypmp42"), 0o644); err != nil {
		t.Fatalf("write videoFile: %v", err)
	}

	// Write a legacy v1 .spriteproj.json WITHOUT workspaceRoot, using paths relative to wsB.
	projFile := filepath.Join(heroDir, "hero.spriteproj.json")
	projJSON := `{
  "version": 1,
  "characterName": "hero",
  "style": "2d-hd",
  "refPrompt": "normalise reference to chibi form",
  "sourceRefPath": "assets/raw/hero/source_reference.png",
  "refPath": "assets/raw/hero/reference.png",
  "anchorPosePath": "assets/raw/hero/anchor_pose_chroma.png",
  "activeAction": "idle",
  "actions": [
    {
      "name": "idle",
      "prompt": "idle breathing",
      "framesCount": 6,
      "fps": 8,
      "videoPath": "assets/raw/hero/idle_omni.mp4",
      "videoFilename": "idle_omni.mp4",
      "chromaPngPath": "assets/raw/hero/idle_chroma.png",
      "chromaKey": "#FF00FF",
      "chromaCols": 3,
      "chromaRows": 2,
      "spritePngPath": "assets/raw/hero/idle.png"
    }
  ]
}`
	if err := os.WriteFile(projFile, []byte(projJSON), 0o644); err != nil {
		t.Fatalf("write projFile: %v", err)
	}

	// Opening wsB's project while bound to wsA MUST be rejected (strict workspace confinement).
	crossRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_sprite_project_load",
		Arguments: map[string]any{
			"workspace":   wsA,
			"projectPath": projFile,
		},
	})
	if err != nil {
		t.Fatalf("cross-workspace playtest_sprite_project_load transport error: %v", err)
	}
	if errTxt := callToolErrorText(t, crossRes); !strings.Contains(errTxt, "outside the active workspace") && !strings.Contains(errTxt, "access denied") && !strings.Contains(errTxt, "escapes") {
		t.Fatalf("expected cross-workspace confinement error, got: %s", errTxt)
	}

	// Opening wsB's project while bound to wsB resolves all relative assets strictly inside wsB.
	loadRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_sprite_project_load",
		Arguments: map[string]any{
			"workspace":   wsB,
			"projectPath": projFile,
		},
	})
	if err != nil {
		t.Fatalf("playtest_sprite_project_load failed: %v", err)
	}
	loaded := decodeStructured[PlaytestSpriteProjectLoadOutput](t, loadRes)
	if len(loaded.MissingAssets) != 0 {
		t.Fatalf("expected 0 missing assets inside wsB, got: %v", loaded.MissingAssets)
	}
	if loaded.ProjectWorkspace != wsB {
		t.Fatalf("expected projectWorkspace %q, got %q", wsB, loaded.ProjectWorkspace)
	}
	if loaded.RefPath != refFile || !strings.Contains(loaded.RefImageURL, "workspace=") {
		t.Fatalf("expected resolved refPath %q with workspace-scoped URL, got path=%q url=%q", refFile, loaded.RefPath, loaded.RefImageURL)
	}
	if loaded.SourceRefPath != srcFile || loaded.AnchorPosePath != anchorFile {
		t.Fatalf("expected source/anchor paths resolved in wsB, got source=%q anchor=%q", loaded.SourceRefPath, loaded.AnchorPosePath)
	}
	if len(loaded.Actions) != 1 || loaded.Actions[0].VideoPath != videoFile || !strings.Contains(loaded.Actions[0].VideoURL, "workspace=") {
		t.Fatalf("expected action video resolved in wsB, got %+v", loaded.Actions)
	}
	if loaded.Actions[0].ChromaPngPath != chromaFile || loaded.Actions[0].Sprite == nil || loaded.Actions[0].Sprite.PngPath != spriteFile {
		t.Fatalf("expected action chroma and sprite resolved in wsB, got %+v", loaded.Actions[0])
	}

	// Verify opening an Aseprite manifest JSON produces an actionable error.
	aseManifest := filepath.Join(heroDir, "idle.json")
	if err := os.WriteFile(aseManifest, []byte(`{"frames":{},"meta":{"image":"idle.png"}}`), 0o644); err != nil {
		t.Fatalf("write aseManifest: %v", err)
	}
	badRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_sprite_project_load",
		Arguments: map[string]any{
			"workspace":   wsB,
			"projectPath": aseManifest,
		},
	})
	if err != nil {
		t.Fatalf("CallTool transport error: %v", err)
	}
	if msg := callToolErrorText(t, badRes); !strings.Contains(msg, "Aseprite sprite manifest") {
		t.Fatalf("expected actionable Aseprite manifest error, got: %s", msg)
	}
}

func TestColdStartIsolationAndNativeDirectoryPicker(t *testing.T) {
	isolateTestEnv(t)
	ctx := context.Background()
	sharedDataDir := t.TempDir()

	wsA := filepath.Join(t.TempDir(), "game-a")
	wsB := filepath.Join(t.TempDir(), "game-b")
	for _, ws := range []string{wsA, wsB} {
		if err := os.MkdirAll(ws, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ws, "go.mod"), []byte("module example.com/game\n\ngo 1.26\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(ws, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Session 1: open wsA explicitly. Must NEVER persist global LastWorkspace or leak across calls.
	svc1, err := playtest.NewService(playtest.Config{DataDir: sharedDataDir})
	if err != nil {
		t.Fatal(err)
	}
	srv1 := NewServer(svc1)
	caps1 := &mcp.ClientCapabilities{}
	caps1.AddExtension("io.modelcontextprotocol/ui", map[string]any{})
	cli1 := mcp.NewClient(&mcp.Implementation{Name: "test-1", Version: "0.1.0"}, &mcp.ClientOptions{Capabilities: caps1})
	st1, ct1 := mcp.NewInMemoryTransports()
	if _, err := srv1.Connect(ctx, st1, nil); err != nil {
		t.Fatal(err)
	}
	sess1, err := cli1.Connect(ctx, ct1, nil)
	if err != nil {
		t.Fatal(err)
	}
	openA, err := sess1.CallTool(ctx, &mcp.CallToolParams{
		Name:      "open_playtest",
		Arguments: map[string]any{"workspace": wsA},
	})
	if err != nil {
		t.Fatal(err)
	}
	outA := decodeStructured[OpenPlaytestOutput](t, openA)
	if outA.Workspace != wsA {
		t.Fatalf("expected wsA %q, got %q", wsA, outA.Workspace)
	}

	// Same running server process: open_playtest({}) for another conversation MUST stay cleanly unbound!
	sameProcEmpty, err := sess1.CallTool(ctx, &mcp.CallToolParams{
		Name:      "open_playtest",
		Arguments: map[string]any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if sameProcOut := decodeStructured[OpenPlaytestOutput](t, sameProcEmpty); sameProcOut.Workspace != "" {
		t.Fatalf("expected same-process open_playtest({}) to stay unbound, got %q", sameProcOut.Workspace)
	}
	_ = sess1.Close()
	_ = svc1.Close()

	// Session 2 (fresh cold start on same DataDir): open_playtest({}) starts strictly unbound.
	svc2, err := playtest.NewService(playtest.Config{DataDir: sharedDataDir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc2.Close() })
	srv2 := NewServer(svc2)
	caps2 := &mcp.ClientCapabilities{}
	caps2.AddExtension("io.modelcontextprotocol/ui", map[string]any{})
	cli2 := mcp.NewClient(&mcp.Implementation{Name: "test-2", Version: "0.1.0"}, &mcp.ClientOptions{Capabilities: caps2})
	st2, ct2 := mcp.NewInMemoryTransports()
	if _, err := srv2.Connect(ctx, st2, nil); err != nil {
		t.Fatal(err)
	}
	sess2, err := cli2.Connect(ctx, ct2, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sess2.Close() })

	coldOpen, err := sess2.CallTool(ctx, &mcp.CallToolParams{
		Name:      "open_playtest",
		Arguments: map[string]any{},
	})
	if err != nil {
		t.Fatal(err)
	}
	coldOut := decodeStructured[OpenPlaytestOutput](t, coldOpen)
	if coldOut.Workspace != "" {
		t.Fatalf("expected cold open_playtest({}) to start clean without stale workspace, got %q", coldOut.Workspace)
	}

	// Verify stateless playtest_get_state(wsB) inspects wsB without mutating global server state.
	resB, err := sess2.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_get_state",
		Arguments: map[string]any{
			"workspace": wsB,
		},
	})
	if err != nil {
		t.Fatalf("playtest_get_state(wsB) failed: %v", err)
	}
	resBOut := decodeStructured[PlaytestStateOutput](t, resB)
	if resBOut.Workspace != wsB || !resBOut.HasGoMod {
		t.Fatalf("unexpected playtest_get_state(wsB) output: %+v", resBOut)
	}
	getStateEmpty, err := sess2.CallTool(ctx, &mcp.CallToolParams{
		Name:      "playtest_get_state",
		Arguments: map[string]any{},
	})
	if err != nil {
		t.Fatalf("playtest_get_state failed: %v", err)
	}
	if stOut := decodeStructured[PlaytestStateOutput](t, getStateEmpty); stOut.Workspace != "" {
		t.Fatalf("expected playtest_get_state({}) to remain stateless/unbound, got %q", stOut.Workspace)
	}
}

func makeWobblyTestStripPNG(t *testing.T, cellW, cellH, frames int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, cellW*frames, cellH))
	xOffsets := []int{0, 4, -4, 3}
	for f := 0; f < frames; f++ {
		dx := xOffsets[f%len(xOffsets)]
		xBase := f*cellW + cellW/2 + dx
		// Head block
		for y := 6; y < 18; y++ {
			for x := xBase - 5; x <= xBase+5; x++ {
				img.SetRGBA(x, y, color.RGBA{R: 220, G: 190, B: 170, A: 255})
			}
		}
		// Narrow neck pinch
		for y := 18; y < 20; y++ {
			for x := xBase - 2; x <= xBase+2; x++ {
				img.SetRGBA(x, y, color.RGBA{R: 180, G: 140, B: 120, A: 255})
			}
		}
		// Core torso block
		for y := 20; y < 38; y++ {
			for x := xBase - 6; x <= xBase+6; x++ {
				img.SetRGBA(x, y, color.RGBA{R: 50, G: 110, B: 200, A: 255})
			}
		}
		// Grounded feet touching bottom baseline (cellH - 3)
		for y := 38; y <= cellH-3; y++ {
			for x := xBase - 5; x <= xBase-2; x++ {
				img.SetRGBA(x, y, color.RGBA{R: 40, G: 40, B: 50, A: 255})
			}
			for x := xBase + 2; x <= xBase+5; x++ {
				img.SetRGBA(x, y, color.RGBA{R: 40, G: 40, B: 50, A: 255})
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode wobbly strip failed: %v", err)
	}
	return buf.Bytes()
}

func makeVirtualPixelChromaStripPNG(t *testing.T, cellW, cellH, frames, scale int) []byte {
	t.Helper()
	w := cellW * frames * scale
	h := cellH * scale
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	bg := color.RGBA{R: 255, G: 0, B: 255, A: 255}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, bg)
		}
	}
	fillBlock := func(vx, vy int, c color.RGBA) {
		for dy := 0; dy < scale; dy++ {
			for dx := 0; dx < scale; dx++ {
				img.SetRGBA(vx*scale+dx, vy*scale+dy, c)
			}
		}
	}
	for f := 0; f < frames; f++ {
		cx := f*cellW + cellW/2
		// Head
		for y := 4; y < 14; y++ {
			for x := cx - 4; x <= cx+4; x++ {
				fillBlock(x, y, color.RGBA{R: 220, G: 190, B: 170, A: 255})
			}
		}
		// Torso
		for y := 14; y < 24; y++ {
			for x := cx - 5; x <= cx+5; x++ {
				fillBlock(x, y, color.RGBA{R: 60, G: 120, B: 210, A: 255})
			}
		}
		// Grounded feet
		for y := 24; y < cellH-2; y++ {
			for x := cx - 4; x <= cx-1; x++ {
				fillBlock(x, y, color.RGBA{R: 40, G: 40, B: 55, A: 255})
			}
			for x := cx + 1; x <= cx+4; x++ {
				fillBlock(x, y, color.RGBA{R: 40, G: 40, B: 55, A: 255})
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode virtual pixel strip failed: %v", err)
	}
	return buf.Bytes()
}

func TestVisualCraftEnginesAndSpriteNormalizeEndToEnd(t *testing.T) {
	ctx := context.Background()
	session, _ := connectInMemoryMCP(t)
	tmpDir := t.TempDir()

	// 1. pixel_process: extract native 1x pixels from a 10x virtual-pixel chroma strip with RGB333 snap + Bayer4 dithering.
	hiResStrip := filepath.Join(tmpDir, "virtual_strip_10x.png")
	if err := os.WriteFile(hiResStrip, makeVirtualPixelChromaStripPNG(t, 32, 32, 4, 10), 0o644); err != nil {
		t.Fatal(err)
	}
	pxOutPng := filepath.Join(tmpDir, "extracted.png")
	pxOutJson := filepath.Join(tmpDir, "extracted.json")
	pxRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "pixel_process",
		Arguments: map[string]any{
			"filePath":    hiResStrip,
			"slotCols":    4,
			"slotRows":    1,
			"targetCellW": 32,
			"targetCellH": 32,
			"chromaKey":   "auto",
			"rgb333":      true,
			"dither":      "bayer4",
			"outPngPath":  pxOutPng,
			"outJsonPath": pxOutJson,
		},
	})
	if err != nil {
		t.Fatalf("pixel_process CallTool failed: %v", err)
	}
	pxOut := decodeStructured[PixelProcessOutput](t, pxRes)
	if pxOut.Width != 128 || pxOut.Height != 32 || pxOut.QA.OpaquePixels == 0 || len(pxOut.Palette) == 0 {
		t.Fatalf("unexpected pixel_process output: %+v", pxOut)
	}
	assertHasTextContent(t, "pixel_process", pxRes)
	for _, hexCol := range pxOut.Palette {
		c, parseErr := pixel.ParseHexColor(hexCol)
		if parseErr != nil || !pixel.IsRGB333(c) {
			t.Fatalf("expected RGB333 palette color, got %q (err=%v)", hexCol, parseErr)
		}
	}
	if _, err := os.Stat(pxOutPng); err != nil {
		t.Fatalf("expected pixel_process PNG at %q: %v", pxOutPng, err)
	}
	if _, err := os.Stat(pxOutJson); err != nil {
		t.Fatalf("expected pixel_process JSON at %q: %v", pxOutJson, err)
	}

	// 2. sprite_normalize with stabilize + lock_head + gait_qc.
	wobblyPath := filepath.Join(tmpDir, "wobbly.png")
	if err := os.WriteFile(wobblyPath, makeWobblyTestStripPNG(t, 48, 48, 4), 0o644); err != nil {
		t.Fatal(err)
	}
	stabPng := filepath.Join(tmpDir, "stabilized.png")
	stabRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "sprite_normalize",
		Arguments: map[string]any{
			"filePath":    wobblyPath,
			"cols":        4,
			"rows":        1,
			"frameWidth":  48,
			"frameHeight": 48,
			"center":      false,
			"stabilize":   true,
			"lock_head":   true,
			"head_ratio":  0.40,
			"gait_qc":     true,
			"outPngPath":  stabPng,
		},
	})
	if err != nil {
		t.Fatalf("sprite_normalize stabilize CallTool failed: %v", err)
	}
	stabOut := decodeStructured[SpriteNormalizeOutput](t, stabRes)
	if stabOut.GaitQC == nil || stabOut.StabilizeResult == nil {
		t.Fatalf("expected gait_qc and stabilize_result, got %+v", stabOut)
	}
	if stabOut.StabilizeResult.AfterQC.TorsoCxWobblePx >= stabOut.StabilizeResult.BeforeQC.TorsoCxWobblePx {
		t.Fatalf("expected stabilize to reduce torso wobble: before=%.2f after=%.2f",
			stabOut.StabilizeResult.BeforeQC.TorsoCxWobblePx, stabOut.StabilizeResult.AfterQC.TorsoCxWobblePx)
	}

	// 3. sprite_normalize with perspective + direction_strips auto-mirroring + fail-fast checks.
	mirroredPng := filepath.Join(tmpDir, "side2_mirrored.png")
	mirroredJson := filepath.Join(tmpDir, "side2_mirrored.json")
	mirrorRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "sprite_normalize",
		Arguments: map[string]any{
			"perspective": "side2",
			"direction_strips": map[string]string{
				"R": pxOutPng,
			},
			"frameWidth":  32,
			"frameHeight": 32,
			"gait_qc":     true,
			"outPngPath":  mirroredPng,
			"outJsonPath": mirroredJson,
		},
	})
	if err != nil {
		t.Fatalf("sprite_normalize direction_strips CallTool failed: %v", err)
	}
	mirrorOut := decodeStructured[SpriteNormalizeOutput](t, mirrorRes)
	if !slices.Equal(mirrorOut.Directions, []string{"R", "L"}) || mirrorOut.MirroredFrom["L"] != "R" {
		t.Fatalf("unexpected mirrored metadata: dirs=%v mirrored_from=%v", mirrorOut.Directions, mirrorOut.MirroredFrom)
	}
	if mirrorOut.SheetRows != 2 || mirrorOut.TotalFrames != 8 || mirrorOut.GaitQC == nil || !mirrorOut.GaitQC.Passed {
		t.Fatalf("unexpected mirrored sheet output: %+v", mirrorOut)
	}

	badPerspRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "sprite_normalize",
		Arguments: map[string]any{
			"perspective":      "invalid3d",
			"direction_strips": map[string]string{"R": pxOutPng},
		},
	})
	if err != nil {
		t.Fatalf("bad perspective CallTool failed: %v", err)
	}
	if errTxt := callToolErrorText(t, badPerspRes); !strings.Contains(errTxt, "unknown perspective") {
		t.Fatalf("expected unknown perspective error, got %q", errTxt)
	}

	// 4. App-only Sprite Studio wrapper: playtest_pixel_process (strictly confined to gameWS).
	gameWS := filepath.Join(tmpDir, "game-ws")
	wsStrip := filepath.Join(gameWS, "assets", "raw", "hero", "virtual_strip_10x.png")
	if err := os.MkdirAll(filepath.Dir(wsStrip), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gameWS, "go.mod"), []byte("module example.com/pixelgame\n\ngo 1.26\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wsStrip, makeVirtualPixelChromaStripPNG(t, 32, 32, 4, 10), 0o644); err != nil {
		t.Fatal(err)
	}

	ptPxRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_pixel_process",
		Arguments: map[string]any{
			"workspace":     gameWS,
			"characterName": "hero",
			"action":        "walk",
			"filePath":      wsStrip,
			"slotCols":      4,
			"slotRows":      1,
			"targetCellW":   32,
			"targetCellH":   32,
			"chromaKey":     "auto",
			"rgb333":        true,
			"dither":        "bayer2",
			"stabilize":     true,
		},
	})
	if err != nil {
		t.Fatalf("playtest_pixel_process CallTool failed: %v", err)
	}
	ptPxOut := decodeStructured[PlaytestPixelProcessOutput](t, ptPxRes)
	if ptPxOut.Sprite.FrameWidth != 32 || ptPxOut.Sprite.FrameHeight != 32 || ptPxOut.Result.QA.OpaquePixels == 0 || ptPxOut.GaitQC == nil {
		t.Fatalf("unexpected playtest_pixel_process output: %+v", ptPxOut)
	}
	for _, hexCol := range ptPxOut.Result.Palette {
		c, parseErr := pixel.ParseHexColor(hexCol)
		if parseErr != nil || !pixel.IsRGB333(c) {
			t.Fatalf("expected RGB333 palette color from playtest_pixel_process, got %q (err=%v)", hexCol, parseErr)
		}
	}
}

func TestOpenPlaytestBindErrorAndAwaitBindRejection(t *testing.T) {
	ctx := context.Background()
	session, _ := connectInMemoryMCP(t)

	const (
		tokWaiterFirst = "bind-reject-waiter-first-1111"
		tokEarlyReject = "bind-reject-early-2222222222"
		reasonMsg      = "No active workspace is attached to this conversation. Open a project folder or continue in unbound mode."
	)

	// 1. Waiter blocks first, then agent replies with open_playtest({bind_token, bind_error}).
	type awaitOutcome struct {
		out PlaytestAwaitBindOutput
		err error
	}
	ch := make(chan awaitOutcome, 1)
	go func() {
		res, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name: "playtest_await_bind",
			Arguments: map[string]any{
				"bind_token": tokWaiterFirst,
				"timeout_ms": 5000,
			},
		})
		if err != nil {
			ch <- awaitOutcome{err: err}
			return
		}
		ch <- awaitOutcome{out: decodeStructured[PlaytestAwaitBindOutput](t, res)}
	}()

	openRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "open_playtest",
		Arguments: map[string]any{
			"bind_token": tokWaiterFirst,
			"bind_error": reasonMsg,
		},
	})
	if err != nil {
		t.Fatalf("open_playtest(bind_error) failed: %v", err)
	}
	openOut := decodeStructured[OpenPlaytestOutput](t, openRes)
	if !openOut.NeedsWorkspace || openOut.BindError != reasonMsg || openOut.Workspace != "" {
		t.Fatalf("unexpected open_playtest(bind_error) output: %+v", openOut)
	}

	got := <-ch
	if got.err != nil || got.out.Bound || !got.out.Rejected || got.out.Reason != reasonMsg {
		t.Fatalf("expected immediate rejection from playtest_await_bind, got %+v", got)
	}

	// 2. Reject-before-await race: open_playtest({bind_token, bind_error}) arrives first,
	// subsequent playtest_await_bind receives rejected=true immediately and consumes the token once.
	if _, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "open_playtest",
		Arguments: map[string]any{
			"bind_token": tokEarlyReject,
			"bind_error": "Unbound scratch chat",
		},
	}); err != nil {
		t.Fatalf("early open_playtest(bind_error) failed: %v", err)
	}
	earlyRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_await_bind",
		Arguments: map[string]any{
			"bind_token": tokEarlyReject,
			"timeout_ms": 2000,
		},
	})
	if err != nil {
		t.Fatalf("early playtest_await_bind failed: %v", err)
	}
	earlyOut := decodeStructured[PlaytestAwaitBindOutput](t, earlyRes)
	if earlyOut.Bound || !earlyOut.Rejected || earlyOut.Reason != "Unbound scratch chat" {
		t.Fatalf("expected early rejection pickup, got %+v", earlyOut)
	}
}

func TestTwoTierSettingsMCPTools(t *testing.T) {
	ctx := context.Background()
	session, _ := connectInMemoryMCP(t)

	wsDir := filepath.Join(t.TempDir(), "settings-game")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "go.mod"), []byte("module example.com/sg\n\ngo 1.26\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Default snapshot via playtest_get_settings (unbound).
	getRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "playtest_get_settings",
		Arguments: map[string]any{},
	})
	if err != nil {
		t.Fatalf("playtest_get_settings failed: %v", err)
	}
	snap := decodeStructured[settings.Snapshot](t, getRes)
	if snap.WorkspaceBound || snap.Effective["theme"] != "host" || snap.Effective["dvrDurationSec"] != float64(30) {
		t.Fatalf("unexpected default settings snapshot: %+v", snap)
	}

	// 2. Save global tier via playtest_save_settings and verify open_playtest + playtest_get_state reflect it.
	saveGlobalRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_save_settings",
		Arguments: map[string]any{
			"scope": "global",
			"patch": map[string]any{
				"theme":          "dark",
				"dvrDurationSec": 75,
				"muted":          true,
			},
		},
	})
	if err != nil {
		t.Fatalf("playtest_save_settings(global) failed: %v", err)
	}
	globalSnap := decodeStructured[settings.Snapshot](t, saveGlobalRes)
	if globalSnap.Effective["theme"] != "dark" || globalSnap.Effective["dvrDurationSec"] != float64(75) || globalSnap.Effective["muted"] != true {
		t.Fatalf("unexpected global settings snapshot: %+v", globalSnap)
	}

	// 3. Reject scope="workspace" when unbound.
	badWsRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_save_settings",
		Arguments: map[string]any{
			"scope": "workspace",
			"patch": map[string]any{"theme": "light"},
		},
	})
	if err != nil {
		t.Fatalf("playtest_save_settings(unbound workspace) transport error: %v", err)
	}
	if errTxt := callToolErrorText(t, badWsRes); !strings.Contains(errTxt, "workspace") {
		t.Fatalf("expected workspace required error, got %q", errTxt)
	}

	// 4. Save workspace override and verify effective merge + open_playtest / playtest_get_state twoTierSettings.
	saveWsRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_save_settings",
		Arguments: map[string]any{
			"scope":     "workspace",
			"workspace": wsDir,
			"patch": map[string]any{
				"theme":      "light",
				"defaultPkg": "./cmd/game",
			},
		},
	})
	if err != nil {
		t.Fatalf("playtest_save_settings(workspace) failed: %v", err)
	}
	wsSnap := decodeStructured[settings.Snapshot](t, saveWsRes)
	if !wsSnap.WorkspaceBound || wsSnap.Effective["theme"] != "light" || wsSnap.Effective["defaultPkg"] != "./cmd/game" || wsSnap.Global["theme"] != "dark" {
		t.Fatalf("unexpected workspace settings snapshot: %+v", wsSnap)
	}

	stateRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "playtest_get_state",
		Arguments: map[string]any{"workspace": wsDir},
	})
	if err != nil {
		t.Fatalf("playtest_get_state(wsDir) failed: %v", err)
	}
	stateOut := decodeStructured[PlaytestStateOutput](t, stateRes)
	if stateOut.TwoTierSettings == nil || stateOut.Theme != "light" || stateOut.TwoTierSettings.Global["theme"] != "dark" {
		t.Fatalf("expected playtest_get_state to include merged TwoTierSettings, got %+v", stateOut)
	}

	// 5. Reset single workspace key ("theme") -> inherits global "dark" while preserving "defaultPkg".
	resetKeyRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_save_settings",
		Arguments: map[string]any{
			"workspace": wsDir,
			"resetKey":  "theme",
		},
	})
	if err != nil {
		t.Fatalf("playtest_save_settings(resetKey) failed: %v", err)
	}
	resetKeySnap := decodeStructured[settings.Snapshot](t, resetKeyRes)
	if resetKeySnap.Effective["theme"] != "dark" || resetKeySnap.Effective["defaultPkg"] != "./cmd/game" {
		t.Fatalf("unexpected snapshot after resetKey: %+v", resetKeySnap)
	}
}

func TestUnboundScratchAppAIReadOnlyPreviewAndSaveLooseAsset(t *testing.T) {
	ctx := context.Background()
	session, svc := connectInMemoryMCP(t)
	fakeHome := os.Getenv("HOME")
	if err := os.MkdirAll(filepath.Join(fakeHome, ".ssh"), 0o700); err != nil {
		t.Fatal(err)
	}

	// 1. Read-only preview under $HOME: playtest_inspect_workspace & playtest_build with preview=true.
	previewGame := filepath.Join(fakeHome, "Games", "preview-shooter")
	if err := os.MkdirAll(previewGame, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(previewGame, "go.mod"), []byte("module example.com/preview\n\ngo 1.26\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(previewGame, "main.go"), []byte("package main\nimport \"fmt\"\nfunc main() { fmt.Println(\"preview\") }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	inspRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_inspect_workspace",
		Arguments: map[string]any{
			"workspace": "~/Games/preview-shooter",
			"preview":   true,
		},
	})
	if err != nil {
		t.Fatalf("playtest_inspect_workspace(preview) failed: %v", err)
	}
	inspOut := decodeStructured[PlaytestInspectWorkspaceOutput](t, inspRes)
	if !inspOut.ReadOnlyPreview || !inspOut.HasGoMod || inspOut.Pkg != "." {
		t.Fatalf("unexpected preview inspect output: %+v", inspOut)
	}

	buildRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_build",
		Arguments: map[string]any{
			"workspace": "~/Games/preview-shooter",
			"preview":   true,
		},
	})
	if err != nil {
		t.Fatalf("playtest_build(preview) failed: %v", err)
	}
	buildOut := decodeStructured[playtest.BuildResult](t, buildRes)
	if !buildOut.OK || buildOut.WasmBytes <= 0 {
		t.Fatalf("unexpected preview build output: %+v", buildOut)
	}

	// Preview rejects paths outside $HOME and sensitive dirs.
	outsidePreview := filepath.Join(t.TempDir(), "outside-home-game")
	if err := os.MkdirAll(outsidePreview, 0o755); err != nil {
		t.Fatal(err)
	}
	badPrevRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_inspect_workspace",
		Arguments: map[string]any{
			"workspace": outsidePreview,
			"preview":   true,
		},
	})
	if err != nil {
		t.Fatalf("playtest_inspect_workspace(outside) transport error: %v", err)
	}
	if errTxt := callToolErrorText(t, badPrevRes); !strings.Contains(errTxt, "escapes home") {
		t.Fatalf("expected home escape error on outside preview, got %q", errTxt)
	}

	// 2. Unbound App AI scratch workflow: generate ref with empty workspace -> writes inside ${PLUGIN_DATA}/scratch/<id>/.
	pngData := makeMinimalPNG(t, 64, 64)
	mockGemini := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{
				map[string]any{
					"content": map[string]any{
						"role": "model",
						"parts": []any{
							map[string]any{
								"inlineData": map[string]any{
									"mimeType": "image/png",
									"data":     base64.StdEncoding.EncodeToString(pngData),
								},
							},
						},
					},
				},
			},
		})
	}))
	defer mockGemini.Close()
	if err := svc.AuthStore().WriteKeys(map[string]string{auth.EnvGeminiAPIKey: "scratch-test-key"}, nil); err != nil {
		t.Fatalf("AuthStore.WriteKeys failed: %v", err)
	}
	t.Setenv("GOOGLE_GEMINI_BASE_URL", mockGemini.URL)

	refRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_sprite_generate_ref",
		Arguments: map[string]any{
			"characterName": "slime",
			"prompt":        "cute bouncy slime",
		},
	})
	if err != nil {
		t.Fatalf("unbound playtest_sprite_generate_ref failed: %v", err)
	}
	refOut := decodeStructured[PlaytestSpriteGenerateRefOutput](t, refRes)
	if refOut.ScratchSessionID == "" ||
		!strings.HasPrefix(refOut.RefPath, svc.ScratchStore().BaseDir()) ||
		!strings.Contains(refOut.ImageURL, "scratchSessionId="+refOut.ScratchSessionID) {
		t.Fatalf("unexpected unbound scratch generate_ref output: %+v", refOut)
	}

	// Verify ScratchStore reads back the nested generated file and the registered MCP resource template serves scratch blobs.
	nestedBytes, _, err := svc.ScratchStore().ReadFile(refOut.ScratchSessionID, "assets/raw/slime/reference.png")
	if err != nil || len(nestedBytes) == 0 {
		t.Fatalf("ScratchStore.ReadFile(nested reference.png) failed: err=%v len=%d", err, len(nestedBytes))
	}
	rootMeta, err := svc.ScratchStore().WriteFile(refOut.ScratchSessionID, "slime_ref.png", nestedBytes, "image/png")
	if err != nil {
		t.Fatalf("ScratchStore.WriteFile failed: %v", err)
	}
	readScratch, err := session.ReadResource(ctx, &mcp.ReadResourceParams{URI: rootMeta.URI})
	if err != nil {
		t.Fatalf("ReadResource(%q) failed: %v", rootMeta.URI, err)
	}
	if len(readScratch.Contents) != 1 || !bytes.Equal(readScratch.Contents[0].Blob, nestedBytes) || readScratch.Contents[0].MIMEType != "image/png" {
		t.Fatalf("expected matching PNG blob from scratch resource %q", rootMeta.URI)
	}

	// 3. playtest_save_loose_asset: save scratch asset & ref-template safely under $HOME.
	saveScratchRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_save_loose_asset",
		Arguments: map[string]any{
			"sourcePath":       refOut.RefPath,
			"destinationPath":  "~/Downloads/slime_ref.png",
			"scratchSessionId": refOut.ScratchSessionID,
		},
	})
	if err != nil {
		t.Fatalf("playtest_save_loose_asset(scratch) failed: %v", err)
	}
	saveOut := decodeStructured[PlaytestSaveLooseAssetOutput](t, saveScratchRes)
	if saveOut.BytesWritten <= 0 || !strings.HasSuffix(saveOut.SavedPath, filepath.Join("Downloads", "slime_ref.png")) {
		t.Fatalf("unexpected save_loose_asset output: %+v", saveOut)
	}
	if _, statErr := os.Stat(saveOut.SavedPath); statErr != nil {
		t.Fatalf("expected saved file at %q: %v", saveOut.SavedPath, statErr)
	}

	// Built-in ref-template save without <a download>.
	saveTplRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_save_loose_asset",
		Arguments: map[string]any{
			"sourcePath":      "ref-template",
			"destinationPath": "Desktop/character_reference_template.png",
		},
	})
	if err != nil {
		t.Fatalf("playtest_save_loose_asset(ref-template) failed: %v", err)
	}
	tplOut := decodeStructured[PlaytestSaveLooseAssetOutput](t, saveTplRes)
	if tplOut.BytesWritten != len(playtest.CharacterReferenceTemplatePNG()) {
		t.Fatalf("expected ref-template bytes=%d, got %+v", len(playtest.CharacterReferenceTemplatePNG()), tplOut)
	}

	// Reject destination outside $HOME and sensitive ~/.ssh directory.
	for _, badDest := range []string{
		filepath.Join(t.TempDir(), "escape.png"),
		"~/.ssh/authorized_keys",
		filepath.Join(fakeHome, ".ssh", "evil.png"),
		"~",
	} {
		badSaveRes, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name: "playtest_save_loose_asset",
			Arguments: map[string]any{
				"sourcePath":      "ref-template",
				"destinationPath": badDest,
			},
		})
		if err != nil {
			t.Fatalf("playtest_save_loose_asset(%q) transport error: %v", badDest, err)
		}
		if errTxt := callToolErrorText(t, badSaveRes); errTxt == "" {
			t.Fatalf("expected error for forbidden destinationPath %q", badDest)
		}
	}
}

func TestOpenPlaytestRejectsScratchWorkspaceAndFailsBindToken(t *testing.T) {
	ctx := context.Background()
	session, svc := connectInMemoryMCP(t)

	_, scratchSessionDir, err := svc.ResolveScratchDir("")
	if err != nil {
		t.Fatalf("ResolveScratchDir failed: %v", err)
	}

	// 1. Direct open_playtest with scratch root or scratch session directory fails fast.
	for _, badWS := range []string{svc.ScratchBaseDir(), scratchSessionDir} {
		res, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name: "open_playtest",
			Arguments: map[string]any{
				"workspace": badWS,
			},
		})
		if err != nil {
			t.Fatalf("open_playtest(%q) transport error: %v", badWS, err)
		}
		if errTxt := callToolErrorText(t, res); !strings.Contains(strings.ToLower(errTxt), "scratch") {
			t.Fatalf("expected scratch rejection error for %q, got %q", badWS, errTxt)
		}
	}

	// 2. Supplying bind_token with a scratch workspace fails open_playtest AND rejects the pending bind token immediately.
	const tok = "reject-scratch-bind-token-1234"
	type awaitOutcome struct {
		out PlaytestAwaitBindOutput
		err error
	}
	ch := make(chan awaitOutcome, 1)
	go func() {
		res, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name: "playtest_await_bind",
			Arguments: map[string]any{
				"bind_token": tok,
				"timeout_ms": 5000,
			},
		})
		if err != nil {
			ch <- awaitOutcome{err: err}
			return
		}
		ch <- awaitOutcome{out: decodeStructured[PlaytestAwaitBindOutput](t, res)}
	}()

	openRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "open_playtest",
		Arguments: map[string]any{
			"workspace":  scratchSessionDir,
			"bind_token": tok,
		},
	})
	if err != nil {
		t.Fatalf("open_playtest(scratch+token) transport error: %v", err)
	}
	if errTxt := callToolErrorText(t, openRes); !strings.Contains(strings.ToLower(errTxt), "scratch") {
		t.Fatalf("expected scratch rejection error, got %q", errTxt)
	}

	got := <-ch
	if got.err != nil || got.out.Bound || !got.out.Rejected || !strings.Contains(strings.ToLower(got.out.Reason), "scratch") {
		t.Fatalf("expected playtest_await_bind to receive immediate scratch rejection, got %+v", got)
	}
}

func TestPlaytestListDirectoryTool(t *testing.T) {
	ctx := context.Background()
	session, svc := connectInMemoryMCP(t)
	fakeHome := os.Getenv("HOME")

	// Populate $HOME with normal dirs/files + hidden credential dirs.
	for _, d := range []string{
		filepath.Join(fakeHome, "BetaGames"),
		filepath.Join(fakeHome, "alpha-games", "nested"),
		filepath.Join(fakeHome, ".ssh"),
		filepath.Join(fakeHome, ".aws"),
		filepath.Join(fakeHome, ".git"),
		filepath.Join(fakeHome, ".config", "gcloud"),
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{
		filepath.Join(fakeHome, "zebra.txt"),
		filepath.Join(fakeHome, "Alpha.png"),
		filepath.Join(fakeHome, "alpha-games", "hero.png"),
		filepath.Join(fakeHome, ".ssh", "id_rsa"),
	} {
		if err := os.WriteFile(f, []byte("test-data"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	wsDir := filepath.Join(fakeHome, "alpha-games")

	// 1. Unbound ($HOME) root listing: dirs first (case-insensitive), then files; ParentDir empty; .ssh/.aws/.git omitted.
	homeRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "playtest_list_directory",
		Arguments: map[string]any{},
	})
	if err != nil {
		t.Fatalf("playtest_list_directory(home) failed: %v", err)
	}
	homeOut := decodeStructured[PlaytestListDirectoryOutput](t, homeRes)
	if homeOut.RootLabel != "Home ($HOME)" || homeOut.ParentDir != "" {
		t.Fatalf("unexpected unbound root listing metadata: %+v", homeOut)
	}
	var names []string
	for _, e := range homeOut.Entries {
		names = append(names, e.Kind+":"+e.Name)
		if e.Name == ".ssh" || e.Name == ".aws" || e.Name == ".git" {
			t.Fatalf("sensitive hidden dir %q must be omitted from listing: %+v", e.Name, homeOut.Entries)
		}
	}
	// Expect directories before files, case-insensitive alphabetical.
	idxAlphaDir := slices.Index(names, "directory:alpha-games")
	idxBetaDir := slices.Index(names, "directory:BetaGames")
	idxAlphaFile := slices.Index(names, "file:Alpha.png")
	idxZebraFile := slices.Index(names, "file:zebra.txt")
	if idxAlphaDir < 0 || idxBetaDir < 0 || idxAlphaFile < 0 || idxZebraFile < 0 ||
		!(idxAlphaDir < idxBetaDir && idxBetaDir < idxAlphaFile && idxAlphaFile < idxZebraFile) {
		t.Fatalf("unexpected sort order in unbound listing: %v", names)
	}

	// 2. dirsOnly: true omits files.
	dirsOnlyRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "playtest_list_directory",
		Arguments: map[string]any{"dirsOnly": true},
	})
	if err != nil {
		t.Fatalf("playtest_list_directory(dirsOnly) failed: %v", err)
	}
	dirsOnlyOut := decodeStructured[PlaytestListDirectoryOutput](t, dirsOnlyRes)
	for _, e := range dirsOnlyOut.Entries {
		if e.Kind != "directory" {
			t.Fatalf("expected only directories when dirsOnly=true, got %+v", e)
		}
	}

	// 3. Subdirectory listing under $HOME sets ParentDir to home root.
	subHomeRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "playtest_list_directory",
		Arguments: map[string]any{"dirPath": "~/alpha-games"},
	})
	if err != nil {
		t.Fatalf("playtest_list_directory(~/alpha-games) failed: %v", err)
	}
	subHomeOut := decodeStructured[PlaytestListDirectoryOutput](t, subHomeRes)
	if subHomeOut.ParentDir != homeOut.CurrentDir {
		t.Fatalf("expected ParentDir=%q, got %q", homeOut.CurrentDir, subHomeOut.ParentDir)
	}

	// 4. Traversal and denied credential directory checks in unbound mode.
	outsideDir := t.TempDir()
	for _, badDir := range []string{"../escape", ".ssh", "~/.ssh", ".config/gcloud", outsideDir} {
		badRes, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name:      "playtest_list_directory",
			Arguments: map[string]any{"dirPath": badDir},
		})
		if err != nil {
			t.Fatalf("playtest_list_directory(%q) transport error: %v", badDir, err)
		}
		if errTxt := callToolErrorText(t, badRes); errTxt == "" {
			t.Fatalf("expected access denied for dirPath %q", badDir)
		}
	}

	// 5. Bound workspace listing: RootLabel="Workspace", ParentDir="" at root, ParentDir=root inside nested.
	wsRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "playtest_list_directory",
		Arguments: map[string]any{"workspace": wsDir},
	})
	if err != nil {
		t.Fatalf("playtest_list_directory(workspace) failed: %v", err)
	}
	wsOut := decodeStructured[PlaytestListDirectoryOutput](t, wsRes)
	if wsOut.RootLabel != "Workspace" || wsOut.ParentDir != "" {
		t.Fatalf("unexpected bound workspace listing: %+v", wsOut)
	}

	nestedRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_list_directory",
		Arguments: map[string]any{
			"workspace": wsDir,
			"dirPath":   filepath.Join(wsOut.CurrentDir, "nested"),
		},
	})
	if err != nil {
		t.Fatalf("playtest_list_directory(workspace/nested) failed: %v", err)
	}
	nestedOut := decodeStructured[PlaytestListDirectoryOutput](t, nestedRes)
	if nestedOut.ParentDir != wsOut.CurrentDir {
		t.Fatalf("expected nested ParentDir=%q, got %q", wsOut.CurrentDir, nestedOut.ParentDir)
	}

	// Bound mode rejects traversal, home-relative paths, outside paths, and scratch workspace.
	_, scratchDir, err := svc.ResolveScratchDir("")
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range []map[string]any{
		{"workspace": wsDir, "dirPath": "../BetaGames"},
		{"workspace": wsDir, "dirPath": "~/BetaGames"},
		{"workspace": wsDir, "dirPath": filepath.Join(fakeHome, "BetaGames")},
		{"workspace": scratchDir},
	} {
		badRes, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name:      "playtest_list_directory",
			Arguments: args,
		})
		if err != nil {
			t.Fatalf("playtest_list_directory(%+v) transport error: %v", args, err)
		}
		if errTxt := callToolErrorText(t, badRes); errTxt == "" {
			t.Fatalf("expected error for bound args %+v", args)
		}
	}
}

func TestPlaytestTestModelAndImageModelWiring(t *testing.T) {
	ctx := context.Background()

	var seenModelIDs []string
	var nextErr error
	provider := gemini.NewProvider(gemini.WithTestModelFunc(func(_ context.Context, _ *genai.Client, modelID string) error {
		seenModelIDs = append(seenModelIDs, modelID)
		return nextErr
	}))
	session, svc := connectInMemoryMCPWithProvider(t, true, provider)

	// 1. Invalid / empty modelId fails fast.
	for _, badID := range []string{"", "   ", "bad model id", "model?k=v", "../escape"} {
		res, err := session.CallTool(ctx, &mcp.CallToolParams{
			Name:      "playtest_test_model",
			Arguments: map[string]any{"modelId": badID},
		})
		if err != nil {
			t.Fatalf("playtest_test_model(%q) transport error: %v", badID, err)
		}
		if errTxt := callToolErrorText(t, res); errTxt == "" {
			t.Fatalf("expected error for invalid modelId %q", badID)
		}
	}

	// 2. Unconfigured auth fails fast.
	unauthRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "playtest_test_model",
		Arguments: map[string]any{"modelId": "gemini-3.1-flash-lite-image"},
	})
	if err != nil {
		t.Fatalf("playtest_test_model(unauth) transport error: %v", err)
	}
	if errTxt := callToolErrorText(t, unauthRes); !strings.Contains(errTxt, "not configured") {
		t.Fatalf("expected unconfigured auth error, got %q", errTxt)
	}

	// 3. Configured API key + valid model passes with exact model ID (zero fallback).
	if err := svc.AuthStore().WriteKeys(map[string]string{auth.EnvGeminiAPIKey: "test-model-key"}, nil); err != nil {
		t.Fatalf("WriteKeys failed: %v", err)
	}
	okRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "playtest_test_model",
		Arguments: map[string]any{"modelId": "gemini-3.1-flash-lite-image"},
	})
	if err != nil {
		t.Fatalf("playtest_test_model(valid) failed: %v", err)
	}
	testOut := decodeStructured[gemini.ModelTestResult](t, okRes)
	if !testOut.Verified || testOut.Model != "gemini-3.1-flash-lite-image" || testOut.Backend != auth.BackendAPIKey {
		t.Fatalf("unexpected playtest_test_model output: %+v", testOut)
	}
	if len(seenModelIDs) != 1 || seenModelIDs[0] != "gemini-3.1-flash-lite-image" {
		t.Fatalf("expected exact model ID tested, got %v", seenModelIDs)
	}

	// 4. Provider error (404) fails fast with actionable message mentioning the exact model.
	nextErr = genai.APIError{Code: http.StatusNotFound, Status: "NOT_FOUND"}
	errRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "playtest_test_model",
		Arguments: map[string]any{"modelId": "models/missing-custom-image"},
	})
	if err != nil {
		t.Fatalf("playtest_test_model(404) transport error: %v", err)
	}
	if errTxt := callToolErrorText(t, errRes); !strings.Contains(errTxt, "models/missing-custom-image") {
		t.Fatalf("expected 404 error naming exact model ID, got %q", errTxt)
	}

	// 5. Two-tier toolbarLayout + imageModel settings + wiring into playtest_sprite_generate_ref.
	wsDir := filepath.Join(t.TempDir(), "custom-model-ws")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	saveRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_save_settings",
		Arguments: map[string]any{
			"scope":     "workspace",
			"workspace": wsDir,
			"patch": map[string]any{
				"toolbarLayout": "scroll",
				"imageModel":    "gemini-3.1-flash-lite-image",
			},
		},
	})
	if err != nil {
		t.Fatalf("playtest_save_settings failed: %v", err)
	}
	wsSnap := decodeStructured[settings.Snapshot](t, saveRes)
	if wsSnap.Effective["toolbarLayout"] != "scroll" || wsSnap.Effective["imageModel"] != "gemini-3.1-flash-lite-image" {
		t.Fatalf("unexpected saved toolbarLayout/imageModel snapshot: %+v", wsSnap.Effective)
	}

	pngData := makeMinimalPNG(t, 64, 64)
	var seenGenPath string
	mockGemini := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenGenPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []any{
				map[string]any{
					"content": map[string]any{
						"role": "model",
						"parts": []any{
							map[string]any{
								"inlineData": map[string]any{
									"mimeType": "image/png",
									"data":     base64.StdEncoding.EncodeToString(pngData),
								},
							},
						},
					},
				},
			},
		})
	}))
	defer mockGemini.Close()
	t.Setenv("GOOGLE_GEMINI_BASE_URL", mockGemini.URL)

	refRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_sprite_generate_ref",
		Arguments: map[string]any{
			"workspace":     wsDir,
			"characterName": "hero",
			"prompt":        "pixel knight",
		},
	})
	if err != nil {
		t.Fatalf("playtest_sprite_generate_ref failed: %v", err)
	}
	_ = decodeStructured[PlaytestSpriteGenerateRefOutput](t, refRes)
	if !strings.Contains(seenGenPath, "gemini-3.1-flash-lite-image") {
		t.Fatalf("expected playtest_sprite_generate_ref to use workspace imageModel setting, got request path %q", seenGenPath)
	}
}

func TestPlaytestWorkspaceAndGameStudioSettingsTools(t *testing.T) {
	ctx := context.Background()
	// Connect as a non-UI CLI / Host AI client (supportsUI=false) to prove both tools are model-visible without UI caps.
	cliSession, svc := connectInMemoryMCPWithCaps(t, false)
	fakeHome, err := os.UserHomeDir()
	if err != nil {
		t.Fatalf("UserHomeDir failed: %v", err)
	}

	secretKey := "AIzaSy-MODEL-SETTINGS-SECRET-TEST"
	if err := svc.AuthStore().WriteKeys(map[string]string{auth.EnvGeminiAPIKey: secretKey}, nil); err != nil {
		t.Fatalf("WriteKeys failed: %v", err)
	}

	wsDir := filepath.Join(fakeHome, "host_ai_game")
	cmdDir := filepath.Join(wsDir, "cmd", "game")
	badPkgDir := filepath.Join(wsDir, "cmd", "broken")
	for _, d := range []string{cmdDir, badPkgDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(wsDir, "go.mod"), []byte("module example.com/hostgame\n\ngo 1.22\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cmdDir, "main.go"), []byte("package main\nfunc main() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(badPkgDir, "main.go"), []byte("package main\nfunc main() { undefinedSymbol() }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. playtest_workspace(inspect) discovers runnable packages and enforces path confinement.
	inspectRes, err := cliSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_workspace",
		Arguments: map[string]any{
			"action":    "inspect",
			"workspace": wsDir,
		},
	})
	if err != nil {
		t.Fatalf("playtest_workspace(inspect) failed: %v", err)
	}
	inspectOut := decodeStructured[PlaytestWorkspaceOutput](t, inspectRes)
	if inspectOut.Action != "inspect" || !inspectOut.HasGoMod || inspectOut.Pkg != "." || len(inspectOut.Packages) != 1 || inspectOut.Packages[0] != "." {
		t.Fatalf("unexpected playtest_workspace(inspect) output: %+v", inspectOut)
	}
	blockedRes, err := cliSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_workspace",
		Arguments: map[string]any{
			"action":    "inspect",
			"workspace": fakeHome,
		},
	})
	if err != nil {
		t.Fatalf("playtest_workspace(inspect blocked) transport err: %v", err)
	}
	_ = callToolErrorText(t, blockedRes)

	// 2. playtest_workspace(build) compiles clean Go WASM without leaking loopback URLs/tokens,
	//    and returns structured compiler diagnostics on broken code.
	buildRes, err := cliSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_workspace",
		Arguments: map[string]any{
			"action":    "build",
			"workspace": wsDir,
			"pkg":       "./cmd/game",
		},
	})
	if err != nil {
		t.Fatalf("playtest_workspace(build) failed: %v", err)
	}
	if raw, _ := json.Marshal(buildRes); strings.Contains(string(raw), svc.Token()) || strings.Contains(string(raw), "runnerUrl") {
		t.Fatalf("playtest_workspace(build) must not leak loopback tokens or runnerUrl: %s", string(raw))
	}
	buildOut := decodeStructured[PlaytestWorkspaceOutput](t, buildRes)
	if buildOut.Build == nil || !buildOut.Build.OK || buildOut.Build.WasmBytes <= 0 || buildOut.Build.Pkg != "./cmd/game" {
		t.Fatalf("unexpected playtest_workspace(build) success output: %+v", buildOut)
	}

	brokenRes, err := cliSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_workspace",
		Arguments: map[string]any{
			"action":    "build",
			"workspace": wsDir,
			"pkg":       "./cmd/broken",
		},
	})
	if err != nil {
		t.Fatalf("playtest_workspace(build broken) failed: %v", err)
	}
	brokenOut := decodeStructured[PlaytestWorkspaceOutput](t, brokenRes)
	if brokenOut.Build == nil || brokenOut.Build.OK || brokenOut.Build.ExitCode == 0 || !strings.Contains(brokenOut.Build.CompilerOutput, "undefinedSymbol") {
		t.Fatalf("expected structured compiler error from playtest_workspace(build), got %+v", brokenOut)
	}

	// 3. playtest_workspace(list_captures) returns saved capture resources newest-first.
	if _, err := svc.SaveCaptureBytes("bug-frame.png", "image/png", makeMinimalPNG(t, 2, 2)); err != nil {
		t.Fatalf("SaveCaptureBytes failed: %v", err)
	}
	capRes, err := cliSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "playtest_workspace",
		Arguments: map[string]any{
			"action": "list_captures",
			"limit":  5,
		},
	})
	if err != nil {
		t.Fatalf("playtest_workspace(list_captures) failed: %v", err)
	}
	capOut := decodeStructured[PlaytestWorkspaceOutput](t, capRes)
	if capOut.Action != "list_captures" || len(capOut.Captures) != 1 || capOut.Captures[0].Filename != "bug-frame.png" || !strings.HasPrefix(capOut.Captures[0].ResourceURI, "playtest://captures/") {
		t.Fatalf("unexpected playtest_workspace(list_captures) output: %+v", capOut)
	}

	badActionRes, err := cliSession.CallTool(ctx, &mcp.CallToolParams{
		Name:      "playtest_workspace",
		Arguments: map[string]any{"action": "bogus"},
	})
	if err != nil {
		t.Fatalf("playtest_workspace(bogus) transport err: %v", err)
	}
	_ = callToolErrorText(t, badActionRes)

	// 4. game_studio_settings manages General + Workspace settings, exposes secret-free auth readiness,
	//    rejects secrets/unknown keys, and never writes legacy preferences.json.
	getRes, err := cliSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "game_studio_settings",
		Arguments: map[string]any{
			"action":    "get",
			"workspace": wsDir,
		},
	})
	if err != nil {
		t.Fatalf("game_studio_settings(get) failed: %v", err)
	}
	if raw, _ := json.Marshal(getRes); strings.Contains(string(raw), secretKey) {
		t.Fatalf("game_studio_settings(get) leaked raw API key: %s", string(raw))
	}
	getOut := decodeStructured[GameStudioSettingsOutput](t, getRes)
	if !getOut.WorkspaceBound || !getOut.Auth.Configured || getOut.Auth.Backend != string(auth.BackendAPIKey) {
		t.Fatalf("unexpected game_studio_settings(get) output: %+v", getOut)
	}

	updGlobalRes, err := cliSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "game_studio_settings",
		Arguments: map[string]any{
			"action":         "update",
			"scope":          "global",
			"theme":          "dark",
			"dvrDurationSec": 999,
			"muted":          true,
			"toolbarLayout":  "scroll",
		},
	})
	if err != nil {
		t.Fatalf("game_studio_settings(update global) failed: %v", err)
	}
	updGlobal := decodeStructured[GameStudioSettingsOutput](t, updGlobalRes)
	if updGlobal.Effective["theme"] != "dark" || updGlobal.Effective["dvrDurationSec"] != float64(playtest.MaxDvrDurationSec) || updGlobal.Effective["muted"] != true || updGlobal.Effective["toolbarLayout"] != "scroll" {
		t.Fatalf("unexpected global settings update: %+v", updGlobal)
	}

	updWSRes, err := cliSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "game_studio_settings",
		Arguments: map[string]any{
			"action":     "update",
			"scope":      "workspace",
			"workspace":  wsDir,
			"theme":      "light",
			"defaultPkg": "./cmd/game",
		},
	})
	if err != nil {
		t.Fatalf("game_studio_settings(update workspace) failed: %v", err)
	}
	updWS := decodeStructured[GameStudioSettingsOutput](t, updWSRes)
	if updWS.Effective["theme"] != "light" || updWS.Effective["defaultPkg"] != "./cmd/game" || updWS.Global["theme"] != "dark" {
		t.Fatalf("unexpected workspace settings update: %+v", updWS)
	}

	// Secret key injection into settings patch must be rejected.
	secretPatchRes, err := cliSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "game_studio_settings",
		Arguments: map[string]any{
			"action": "update",
			"scope":  "global",
			"patch":  map[string]any{"GEMINI_API_KEY": "must-fail"},
		},
	})
	if err != nil {
		t.Fatalf("game_studio_settings(secret patch) transport err: %v", err)
	}
	_ = callToolErrorText(t, secretPatchRes)

	// Reset single workspace key, then reset all workspace overrides.
	resetOneRes, err := cliSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "game_studio_settings",
		Arguments: map[string]any{
			"action":    "reset_workspace",
			"workspace": wsDir,
			"key":       "theme",
		},
	})
	if err != nil {
		t.Fatalf("game_studio_settings(reset_workspace key) failed: %v", err)
	}
	resetOne := decodeStructured[GameStudioSettingsOutput](t, resetOneRes)
	if resetOne.Effective["theme"] != "dark" || resetOne.Effective["defaultPkg"] != "./cmd/game" {
		t.Fatalf("unexpected reset_workspace(key) result: %+v", resetOne)
	}

	resetAllRes, err := cliSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "game_studio_settings",
		Arguments: map[string]any{
			"action":    "reset_workspace",
			"workspace": wsDir,
		},
	})
	if err != nil {
		t.Fatalf("game_studio_settings(reset_workspace all) failed: %v", err)
	}
	resetAll := decodeStructured[GameStudioSettingsOutput](t, resetAllRes)
	if len(resetAll.Overrides) != 0 || resetAll.Effective["theme"] != "dark" {
		t.Fatalf("expected all workspace overrides cleared, got %+v", resetAll)
	}

	if _, statErr := os.Stat(filepath.Join(svc.DataDir(), "preferences.json")); !os.IsNotExist(statErr) {
		t.Fatalf("expected legacy preferences.json not to be created, got err=%v", statErr)
	}
}
