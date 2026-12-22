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
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/danicat/mcp-app-kit/auth"
	"github.com/danicat/mcp-app-kit/auth/gemini"
	"github.com/danicat/mcp-app-kit/bind"
	"github.com/danicat/mcp-app-kit/pathguard"
	"github.com/danicat/mcp-app-kit/scratch"
	"github.com/danicat/mcp-app-kit/settings"
)

// EnvTemplate is the documented ${PLUGIN_DATA}/.env template used when initializing
// Game Studio AI credentials via the setup CLI or side-pane Settings UI.
const EnvTemplate = `# Game Studio AI Credentials
# Never commit this file or paste raw API keys into chat.
#
# Option 1: Gemini Developer API (API Key)
# GOOGLE_GENAI_USE_ENTERPRISE="false"
# GEMINI_API_KEY="your-api-key"
#
# Option 2: Vertex AI / Gemini Enterprise (Application Default Credentials)
# Run "gcloud auth application-default login" in your terminal, then set:
# GOOGLE_GENAI_USE_ENTERPRISE="true"
# GOOGLE_CLOUD_PROJECT="your-gcp-project-id"
# GOOGLE_CLOUD_LOCATION="global"
`

// NewAuthStore constructs the isolated file-backed Gemini credential store for
// dataDir using Game Studio's standard .env template.
func NewAuthStore(dataDir string) (*auth.Store, error) {
	return auth.NewStore(auth.StoreOptions{
		DataDir:     dataDir,
		Provider:    gemini.NewProvider(),
		EnvTemplate: EnvTemplate,
	})
}

// BindResult carries the workspace coordinates delivered by open_playtest for a single-use bind_token.
type BindResult struct {
	Workspace string
	Pkg       string
	AutoBuild bool
}

// Config configures the Playtest backend service and its ephemeral loopback WASM runner.
type Config struct {
	DataDir             string
	AppHTMLOverridePath string
	BuildTimeout        time.Duration
	AuthStore           *auth.Store
	GeminiProvider      *gemini.Provider
}

// Service manages WASM builds, ephemeral HTTP runner serving, capture storage, and persisted UI preferences.
type Service struct {
	dataDir             string
	appHTMLOverridePath string
	buildTimeout        time.Duration
	token               string

	state          *stateStore
	authStore      *auth.Store
	geminiProvider *gemini.Provider
	settingsStore  *settings.Store
	scratchStore   *scratch.Store
	binds          *bind.Store[BindResult]

	toolchainMu sync.Mutex
	goToolchain string
	wasmReady   bool
	inspectGo   func(context.Context) (string, bool)

	buildsMu   sync.RWMutex
	builds     map[string]wasmBuildRecord
	buildOrder []string

	listener   net.Listener
	httpSrv    *http.Server
	listenHost string
	origin     string

	logMu sync.Mutex
}

// NewService initializes persistent storage and binds an ephemeral 127.0.0.1 HTTP server for WASM execution.
func NewService(cfg Config) (*Service, error) {
	dataDir := strings.TrimSpace(cfg.DataDir)
	if dataDir == "" {
		cacheDir, err := os.UserCacheDir()
		if err != nil || strings.TrimSpace(cacheDir) == "" {
			return nil, fmt.Errorf("resolve user cache directory for default dataDir: %w", err)
		}
		dataDir = filepath.Join(cacheDir, "game-studio")
	}
	absDataDir, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, fmt.Errorf("resolve dataDir %q: %w", dataDir, err)
	}
	if err := os.MkdirAll(absDataDir, 0o700); err != nil {
		return nil, fmt.Errorf("create dataDir %q: %w", absDataDir, err)
	}

	st, err := newStateStore(absDataDir)
	if err != nil {
		return nil, err
	}

	geminiProvider := cfg.GeminiProvider
	if geminiProvider == nil {
		geminiProvider = gemini.NewProvider()
	}

	authStore := cfg.AuthStore
	if authStore == nil {
		authStore, err = auth.NewStore(auth.StoreOptions{
			DataDir:     absDataDir,
			Provider:    geminiProvider,
			EnvTemplate: EnvTemplate,
		})
		if err != nil {
			return nil, fmt.Errorf("initialize auth store: %w", err)
		}
	}

	settingsStore, err := settings.NewStore(settings.Options{
		AppName:    "game-studio",
		DataDir:    absDataDir,
		PluginRoot: os.Getenv("PLUGIN_ROOT"),
		Defaults: map[string]any{
			"muted":          false,
			"dvrDurationSec": DefaultDvrDurationSec,
			"theme":          DefaultTheme,
			"defaultPkg":     "",
			"toolbarLayout":  DefaultToolbarLayout,
			"imageModel":     DefaultImageModel,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("initialize two-tier settings store: %w", err)
	}

	scratchStore, err := scratch.NewStore(scratch.Options{
		DataDir:   absDataDir,
		AppScheme: "game-studio-scratch",
		TTL:       scratch.DefaultTTL,
	})
	if err != nil {
		return nil, fmt.Errorf("initialize scratch store: %w", err)
	}

	var tokenBytes [32]byte
	if _, err := rand.Read(tokenBytes[:]); err != nil {
		return nil, fmt.Errorf("generate runner token: %w", err)
	}

	timeout := cfg.BuildTimeout
	if timeout <= 0 {
		timeout = defaultBuildTimeout
	}

	svc := &Service{
		dataDir:             absDataDir,
		appHTMLOverridePath: strings.TrimSpace(cfg.AppHTMLOverridePath),
		buildTimeout:        timeout,
		token:               hex.EncodeToString(tokenBytes[:]),
		state:               st,
		authStore:           authStore,
		geminiProvider:      geminiProvider,
		settingsStore:       settingsStore,
		scratchStore:        scratchStore,
		binds: bind.NewStoreWithValidator[BindResult](
			bind.Options{
				TTL:        bind.DefaultTTL,
				MaxEntries: bind.DefaultMaxEntries,
			},
			bind.RejectScratchWorkspace[BindResult](scratchStore.BaseDir(), func(r BindResult) string {
				return r.Workspace
			}),
		),
		builds: make(map[string]wasmBuildRecord),
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("bind ephemeral loopback listener: %w", err)
	}
	svc.listener = ln
	svc.listenHost = ln.Addr().String()
	svc.origin = fmt.Sprintf("http://%s", svc.listenHost)
	svc.httpSrv = &http.Server{
		Handler:           svc.httpHandler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		_ = svc.httpSrv.Serve(ln)
	}()

	return svc, nil
}

// Origin returns the loopback origin (e.g. http://127.0.0.1:54321) allowed in _meta.ui.csp.frameDomains and connectDomains.
func (s *Service) Origin() string {
	return s.origin
}

// CaptureUploadURL returns the token-free loopback HTTP POST URL for uploading binary captures from the MCP App UI.
// Callers must authenticate requests with the X-Playtest-Token header.
func (s *Service) CaptureUploadURL() string {
	if s.origin == "" {
		return ""
	}
	return fmt.Sprintf("%s/playtest/captures", s.origin)
}

// Token returns the per-process secret required on all HTTP runner requests.
func (s *Service) Token() string {
	return s.token
}

// DataDir returns the persistent data directory path.
func (s *Service) DataDir() string {
	return s.dataDir
}

// AuthStore returns the isolated file-backed credential store for this service.
func (s *Service) AuthStore() *auth.Store {
	if s == nil {
		return nil
	}
	return s.authStore
}

// ScratchStore returns the isolated ephemeral scratch store for unbound App AI mode.
func (s *Service) ScratchStore() *scratch.Store {
	if s == nil {
		return nil
	}
	return s.scratchStore
}

// ScratchBaseDir returns the root directory for isolated unbound scratch sessions
// (${PLUGIN_DATA}/scratch), or an empty string if the scratch store is uninitialized.
func (s *Service) ScratchBaseDir() string {
	if s == nil || s.scratchStore == nil {
		return ""
	}
	return s.scratchStore.BaseDir()
}

// EffectiveImageModel resolves the effective image generation model ID from
// the two-tier settings store (defaults <- global <- workspace), returning
// DefaultImageModel ("gemini-nano-banana-3") when unset or empty.
func (s *Service) EffectiveImageModel(workspace string) string {
	if s == nil || s.settingsStore == nil {
		return DefaultImageModel
	}
	ws := strings.TrimSpace(workspace)
	if ws != "" {
		if resolved, err := s.ValidateWorkspacePath(ws); err == nil {
			ws = resolved
		} else {
			// Unbound or scratch work root: fall back to global/default tier.
			ws = ""
		}
	}
	snap, err := s.settingsStore.Load(ws)
	if err != nil || snap == nil {
		return DefaultImageModel
	}
	if raw, ok := snap.Effective["imageModel"].(string); ok {
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			return trimmed
		}
	}
	return DefaultImageModel
}

// TestImageModel validates modelID, reloads the isolated auth snapshot, and
// runs a live model accessibility check via gemini.Provider.TestModel with zero
// fallback to another model.
func (s *Service) TestImageModel(ctx context.Context, modelID string) (gemini.ModelTestResult, error) {
	if s == nil || s.authStore == nil {
		return gemini.ModelTestResult{}, fmt.Errorf("auth store is not initialized")
	}
	validID, err := gemini.ValidateModelID(modelID)
	if err != nil {
		return gemini.ModelTestResult{}, err
	}
	snap, err := s.authStore.Reload()
	if err != nil {
		return gemini.ModelTestResult{}, err
	}
	status := snap.Status()
	if !status.Configured {
		return gemini.ModelTestResult{
			Model:   validID,
			Backend: status.Backend,
			Detail:  status.Detail,
		}, fmt.Errorf("%s", status.Detail)
	}
	provider := s.geminiProvider
	if provider == nil {
		provider = gemini.NewProvider()
	}
	testCtx, cancel := context.WithTimeout(ctx, auth.DefaultProbeTimeout)
	defer cancel()
	return provider.TestModel(testCtx, snap, validID)
}

// ResolveScratchDir returns the isolated scratch directory for sessionID under
// ${PLUGIN_DATA}/scratch/<session-id>/. When sessionID is empty, a new session is
// created automatically.
func (s *Service) ResolveScratchDir(sessionID string) (string, string, error) {
	if s == nil || s.scratchStore == nil {
		return "", "", fmt.Errorf("scratch store is not initialized")
	}
	id := strings.TrimSpace(sessionID)
	if id == "" {
		sess, err := s.scratchStore.NewSession()
		if err != nil {
			return "", "", err
		}
		return sess.ID, sess.Dir, nil
	}
	if err := s.scratchStore.ValidateSessionID(id); err != nil {
		return "", "", err
	}
	baseDir := s.scratchStore.BaseDir()
	if err := os.MkdirAll(baseDir, 0o700); err != nil {
		return "", "", fmt.Errorf("create scratch base directory: %w", err)
	}
	dir := filepath.Join(baseDir, id)
	if err := pathguard.EnsureConfined([]string{baseDir}, dir); err != nil {
		return "", "", fmt.Errorf("confine scratch session directory: %w", err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", fmt.Errorf("create scratch session directory: %w", err)
	}
	return id, dir, nil
}

// GoToolchainStatus returns the Go WASM compiler status, caching positive
// results while retrying on subsequent calls if Go was previously unavailable
// or timed out.
func (s *Service) GoToolchainStatus(ctx context.Context) (string, bool) {
	s.toolchainMu.Lock()
	defer s.toolchainMu.Unlock()

	if s.wasmReady {
		return s.goToolchain, true
	}

	inspect := s.inspectGo
	if inspect == nil {
		inspect = InspectGoToolchain
	}
	goVer, wasmReady := inspect(ctx)
	if wasmReady {
		s.goToolchain = goVer
		s.wasmReady = true
	}
	return goVer, wasmReady
}

// FulfillBind delivers a resolved workspace binding to the single-use bind_token slot and wakes any waiting tab.
// Invalid tokens or empty workspaces are ignored safely.
func (s *Service) FulfillBind(token string, res BindResult) bool {
	if s == nil || s.binds == nil || strings.TrimSpace(res.Workspace) == "" {
		return false
	}
	return s.binds.Fulfill(strings.TrimSpace(token), res) == nil
}

// FailBind explicitly rejects a pending single-use bind_token with a plain-English reason
// so any waiting tab unlocks immediately instead of spinning until timeout.
func (s *Service) FailBind(token, reason string) error {
	if s == nil || s.binds == nil {
		return fmt.Errorf("playtest service is not initialized")
	}
	return bind.FailBind(s.binds, strings.TrimSpace(token), reason)
}

// AwaitBind waits up to timeout for open_playtest to fulfill the matching single-use bind_token.
// Once fulfilled, the slot is deleted immediately so the token cannot be replayed or read by another tab.
func (s *Service) AwaitBind(ctx context.Context, token string, timeout time.Duration) (BindResult, bool, error) {
	if s == nil || s.binds == nil {
		return BindResult{}, false, fmt.Errorf("playtest service is not initialized")
	}
	return s.binds.Wait(ctx, strings.TrimSpace(token), timeout)
}

// LogFilePath returns the persistent Playtest diagnostic log path inside dataDir when configured.
func (s *Service) LogFilePath() string {
	if s == nil || strings.TrimSpace(s.dataDir) == "" {
		return ""
	}
	return filepath.Join(s.dataDir, "playtest.log")
}

func (s *Service) logError(component, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	line := fmt.Sprintf("[playtest/%s] %s", component, msg)
	log.Print(line)

	logPath := s.LogFilePath()
	if logPath == "" {
		return
	}

	s.logMu.Lock()
	defer s.logMu.Unlock()

	const maxLogBytes = 1024 * 1024
	if info, err := os.Stat(logPath); err == nil && info.Size() > maxLogBytes {
		_ = os.Remove(logPath)
	}

	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer func() { _ = f.Close() }()

	_, _ = fmt.Fprintf(f, "%s %s\n", time.Now().UTC().Format(time.RFC3339), line)
}

// GetState returns the current persisted Playtest preferences.
func (s *Service) GetState() PersistedState {
	return s.state.Get()
}

// UpdatePreferences eagerly persists Layer 3 UI ergonomics preferences (mute, DVR duration, and theme)
// to ${PLUGIN_DATA}/preferences.json and keeps the global tier of the two-tier settings store in sync.
func (s *Service) UpdatePreferences(muted *bool, dvrDurationSec *int, theme *string) (PersistedState, error) {
	st, err := s.state.Update(func(st *PersistedState) {
		if muted != nil {
			st.Muted = *muted
		}
		if dvrDurationSec != nil {
			st.DvrDurationSec = ClampDvrDurationSec(*dvrDurationSec)
		}
		if theme != nil {
			st.Theme = NormalizeTheme(*theme)
		}
	})
	if err != nil {
		return PersistedState{}, err
	}
	if s.settingsStore != nil {
		patch := make(map[string]any, 3)
		if muted != nil {
			patch["muted"] = st.Muted
		}
		if dvrDurationSec != nil {
			patch["dvrDurationSec"] = st.DvrDurationSec
		}
		if theme != nil {
			patch["theme"] = st.Theme
		}
		if len(patch) > 0 {
			if _, sErr := s.settingsStore.Save(settings.ScopeGlobal, "", patch); sErr != nil {
				return PersistedState{}, sErr
			}
		}
	}
	return st, nil
}

// LoadTwoTierSettings loads the resolved two-tier preference snapshot (defaults <- global <- workspace).
func (s *Service) LoadTwoTierSettings(workspace string) (*settings.Snapshot, error) {
	if s == nil || s.settingsStore == nil {
		return nil, fmt.Errorf("two-tier settings store is not initialized")
	}
	ws := strings.TrimSpace(workspace)
	if ws != "" {
		resolved, err := s.ValidateWorkspacePath(ws)
		if err != nil {
			return nil, err
		}
		ws = resolved
	}
	return s.settingsStore.Load(ws)
}

// SaveTwoTierSettings persists patch to the global or workspace preference tier and returns the updated Snapshot.
// Global changes to muted, dvrDurationSec, or theme are mirrored to PersistedState for backward compatibility.
func (s *Service) SaveTwoTierSettings(scope settings.Scope, workspace string, patch map[string]any) (*settings.Snapshot, error) {
	if s == nil || s.settingsStore == nil {
		return nil, fmt.Errorf("two-tier settings store is not initialized")
	}
	ws := strings.TrimSpace(workspace)
	if scope == settings.ScopeWorkspace && ws == "" {
		return nil, fmt.Errorf("workspace path is required for workspace-scoped settings")
	}
	if ws != "" {
		resolved, err := s.ValidateWorkspacePath(ws)
		if err != nil {
			return nil, err
		}
		ws = resolved
	}
	normPatch := normalizeSettingsPatch(patch)
	snap, err := s.settingsStore.Save(scope, ws, normPatch)
	if err != nil {
		return nil, err
	}
	if scope == settings.ScopeGlobal && s.state != nil {
		if syncErr := s.syncGlobalSnapshotToState(snap, normPatch); syncErr != nil {
			return nil, syncErr
		}
	}
	return snap, nil
}

// ResetWorkspaceSettingsKey removes a single key override from the bound workspace settings file.
func (s *Service) ResetWorkspaceSettingsKey(workspace, key string) (*settings.Snapshot, error) {
	if s == nil || s.settingsStore == nil {
		return nil, fmt.Errorf("two-tier settings store is not initialized")
	}
	ws := strings.TrimSpace(workspace)
	if ws == "" {
		return nil, fmt.Errorf("workspace path is required to reset a workspace setting")
	}
	resolved, err := s.ValidateWorkspacePath(ws)
	if err != nil {
		return nil, err
	}
	return s.settingsStore.ResetWorkspaceKey(resolved, key)
}

// ResetWorkspaceSettings clears all local overrides for the bound workspace.
func (s *Service) ResetWorkspaceSettings(workspace string) (*settings.Snapshot, error) {
	if s == nil || s.settingsStore == nil {
		return nil, fmt.Errorf("two-tier settings store is not initialized")
	}
	ws := strings.TrimSpace(workspace)
	if ws == "" {
		return nil, fmt.Errorf("workspace path is required to reset workspace settings")
	}
	resolved, err := s.ValidateWorkspacePath(ws)
	if err != nil {
		return nil, err
	}
	return s.settingsStore.ResetWorkspace(resolved)
}

func normalizeSettingsPatch(patch map[string]any) map[string]any {
	if len(patch) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(patch))
	for k, v := range patch {
		if v == nil {
			out[k] = nil
			continue
		}
		switch k {
		case "dvrDurationSec":
			switch n := v.(type) {
			case int:
				out[k] = ClampDvrDurationSec(n)
			case int64:
				out[k] = ClampDvrDurationSec(int(n))
			case float64:
				out[k] = ClampDvrDurationSec(int(n))
			default:
				out[k] = v
			}
		case "theme":
			if str, ok := v.(string); ok {
				out[k] = NormalizeTheme(str)
			} else {
				out[k] = v
			}
		case "toolbarLayout":
			if str, ok := v.(string); ok {
				out[k] = NormalizeToolbarLayout(str)
			} else {
				out[k] = v
			}
		case "imageModel":
			if str, ok := v.(string); ok {
				out[k] = strings.TrimSpace(str)
			} else {
				out[k] = v
			}
		default:
			out[k] = v
		}
	}
	return out
}

func (s *Service) syncGlobalSnapshotToState(snap *settings.Snapshot, patch map[string]any) error {
	if snap == nil {
		return nil
	}
	var (
		muted *bool
		dvr   *int
		theme *string
	)
	if v, ok := snap.Global["muted"]; ok {
		if b, ok := v.(bool); ok {
			muted = &b
		}
	} else if _, deleted := patch["muted"]; deleted {
		def := false
		muted = &def
	}
	if v, ok := snap.Global["dvrDurationSec"]; ok {
		switch n := v.(type) {
		case float64:
			d := ClampDvrDurationSec(int(n))
			dvr = &d
		case int:
			d := ClampDvrDurationSec(n)
			dvr = &d
		}
	} else if _, deleted := patch["dvrDurationSec"]; deleted {
		def := DefaultDvrDurationSec
		dvr = &def
	}
	if v, ok := snap.Global["theme"]; ok {
		if str, ok := v.(string); ok {
			norm := NormalizeTheme(str)
			theme = &norm
		}
	} else if _, deleted := patch["theme"]; deleted {
		def := DefaultTheme
		theme = &def
	}
	if muted == nil && dvr == nil && theme == nil {
		return nil
	}
	_, err := s.state.Update(func(st *PersistedState) {
		if muted != nil {
			st.Muted = *muted
		}
		if dvr != nil {
			st.DvrDurationSec = *dvr
		}
		if theme != nil {
			st.Theme = *theme
		}
	})
	return err
}

// Close shuts down the ephemeral HTTP bridge cleanly.
func (s *Service) Close() error {
	if s.httpSrv == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return s.httpSrv.Shutdown(ctx)
}
