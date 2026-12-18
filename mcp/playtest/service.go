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
)

// Config configures the Playtest backend service and its ephemeral loopback WASM runner.
type Config struct {
	DataDir             string
	AppHTMLOverridePath string
	BuildTimeout        time.Duration
	EnvInspector        func(ctx context.Context, envPath string) EnvStatus
}

// Service manages WASM builds, ephemeral HTTP runner serving, capture storage, and persisted UI preferences.
type Service struct {
	dataDir             string
	appHTMLOverridePath string
	buildTimeout        time.Duration
	token               string

	state *stateStore

	envMu        sync.RWMutex
	envInspector func(ctx context.Context, envPath string) EnvStatus
	envStatus    EnvStatus
	envReady     bool

	buildsMu      sync.RWMutex
	builds        map[string]wasmBuildRecord
	buildOrder    []string
	latestBuildID string

	bindMu       sync.Mutex
	pendingBinds map[string]*pendingBindSlot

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
		dataDir = filepath.Join(os.TempDir(), fmt.Sprintf("game-studio-data-%d", os.Getuid()))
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
		envInspector:        cfg.EnvInspector,
		builds:              make(map[string]wasmBuildRecord),
		pendingBinds:        make(map[string]*pendingBindSlot),
	}

	if svc.envInspector != nil {
		go svc.RefreshEnvStatus(context.Background())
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

// EnvFilePath returns the canonical Layer 1 .env path inside dataDir (${PLUGIN_DATA}/.env).
func (s *Service) EnvFilePath() string {
	if s == nil || strings.TrimSpace(s.dataDir) == "" {
		return ""
	}
	return filepath.Join(s.dataDir, ".env")
}

// PreferencesFilePath returns the Layer 3 UI ergonomics preferences path (${PLUGIN_DATA}/preferences.json).
func (s *Service) PreferencesFilePath() string {
	if s == nil || strings.TrimSpace(s.dataDir) == "" {
		return ""
	}
	return filepath.Join(s.dataDir, "preferences.json")
}

// SetEnvInspector registers the Layer 1 credential + toolchain probe and kicks off an async background warm-up
// so opening Settings never stalls on cloud metadata timeouts.
func (s *Service) SetEnvInspector(fn func(ctx context.Context, envPath string) EnvStatus) {
	s.envMu.Lock()
	s.envInspector = fn
	s.envReady = false
	s.envMu.Unlock()
	if fn != nil {
		go s.RefreshEnvStatus(context.Background())
	}
}

// RefreshEnvStatus runs the Layer 1 credential + toolchain probe synchronously and updates the cache.
func (s *Service) RefreshEnvStatus(ctx context.Context) EnvStatus {
	s.envMu.RLock()
	fn := s.envInspector
	s.envMu.RUnlock()

	if fn == nil {
		goVer, wasmReady := InspectGoToolchain(ctx)
		st := EnvStatus{
			GenAIMode:    "Not configured",
			GenAIBackend: "Not configured",
			GenAISource:  "None",
			GenAIEnvPath: s.EnvFilePath(),
			GoToolchain:  goVer,
			WasmReady:    wasmReady,
		}
		s.envMu.Lock()
		s.envStatus = st
		s.envReady = true
		s.envMu.Unlock()
		return st
	}

	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	st := fn(probeCtx, s.EnvFilePath())

	s.envMu.Lock()
	s.envStatus = st
	s.envReady = true
	s.envMu.Unlock()
	return st
}

// GetEnvStatus returns the pre-warmed Layer 1 credential + toolchain status without blocking when available,
// or refreshes synchronously when forceRefresh is true (e.g. after editing .env).
func (s *Service) GetEnvStatus(ctx context.Context, forceRefresh bool) EnvStatus {
	if !forceRefresh {
		s.envMu.RLock()
		ready := s.envReady
		st := s.envStatus
		s.envMu.RUnlock()
		if ready {
			return st
		}
	}
	return s.RefreshEnvStatus(ctx)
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

// SetWorkspaceSpriteProject records the last saved/opened .spriteproj.json strictly scoped to workspace.
func (s *Service) SetWorkspaceSpriteProject(workspace, projectPath string) error {
	cleanProj := strings.TrimSpace(projectPath)
	cleanWS := canonicalPath(workspace)
	_, err := s.state.Update(func(st *PersistedState) {
		if cleanWS != "" {
			if st.WorkspaceSpriteProjects == nil {
				st.WorkspaceSpriteProjects = make(map[string]string)
			}
			if cleanProj == "" {
				delete(st.WorkspaceSpriteProjects, cleanWS)
			} else {
				st.WorkspaceSpriteProjects[cleanWS] = cleanProj
			}
		}
	})
	return err
}

// GetWorkspaceSpriteProject returns the last saved/opened .spriteproj.json strictly for workspace (empty if none or missing).
func (s *Service) GetWorkspaceSpriteProject(workspace string) string {
	cleanWS := canonicalPath(workspace)
	if cleanWS == "" {
		return ""
	}
	st := s.state.Get()
	p := strings.TrimSpace(st.WorkspaceSpriteProjects[cleanWS])
	if p == "" {
		return ""
	}
	if info, err := os.Stat(p); err != nil || info.IsDir() {
		return ""
	}
	return p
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

// ReloadState reloads preferences.json fresh from disk into memory.
func (s *Service) ReloadState() (PersistedState, error) {
	st, err := s.state.Reload()
	if err != nil {
		s.logError("mcp", "failed to reload preferences from disk: %v", err)
		return PersistedState{}, err
	}
	return st, nil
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
