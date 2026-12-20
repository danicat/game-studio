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
}

// Service manages WASM builds, ephemeral HTTP runner serving, capture storage, and persisted UI preferences.
type Service struct {
	dataDir             string
	appHTMLOverridePath string
	buildTimeout        time.Duration
	token               string

	state     *stateStore
	authStore *auth.Store
	binds     *bind.Store[BindResult]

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

	authStore := cfg.AuthStore
	if authStore == nil {
		authStore, err = NewAuthStore(absDataDir)
		if err != nil {
			return nil, fmt.Errorf("initialize auth store: %w", err)
		}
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
		binds: bind.NewStore[BindResult](bind.Options{
			TTL:        bind.DefaultTTL,
			MaxEntries: bind.DefaultMaxEntries,
		}),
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
// to ${PLUGIN_DATA}/preferences.json.
func (s *Service) UpdatePreferences(muted *bool, dvrDurationSec *int, theme *string) (PersistedState, error) {
	return s.state.Update(func(st *PersistedState) {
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
