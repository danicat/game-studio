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
	SettingsInspector   func(ctx context.Context, envPath string) AppSettingsOutput
}

// Service manages WASM builds, ephemeral HTTP runner serving, capture storage, and persisted UI preferences.
type Service struct {
	dataDir             string
	appHTMLOverridePath string
	buildTimeout        time.Duration
	token               string

	state *stateStore

	settingsMu        sync.RWMutex
	settingsInspector func(ctx context.Context, envPath string) AppSettingsOutput
	settings          AppSettingsOutput
	settingsReady     bool

	buildsMu   sync.RWMutex
	builds     map[string]wasmBuildRecord
	buildOrder []string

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
		settingsInspector:   cfg.SettingsInspector,
		builds:              make(map[string]wasmBuildRecord),
		pendingBinds:        make(map[string]*pendingBindSlot),
	}

	if svc.settingsInspector != nil {
		go svc.RefreshAppSettings(context.Background())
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

// SetSettingsInspectorIfUnset registers the Layer 1 credential + toolchain probe only when
// no SettingsInspector was already configured in NewService, avoiding duplicate startup probes.
func (s *Service) SetSettingsInspectorIfUnset(fn func(ctx context.Context, envPath string) AppSettingsOutput) {
	if fn == nil {
		return
	}
	s.settingsMu.Lock()
	if s.settingsInspector != nil {
		s.settingsMu.Unlock()
		return
	}
	s.settingsInspector = fn
	s.settingsReady = false
	s.settingsMu.Unlock()
	go s.RefreshAppSettings(context.Background())
}

// RefreshAppSettings runs the Layer 1 credential + toolchain probe synchronously and updates the cache.
func (s *Service) RefreshAppSettings(ctx context.Context) AppSettingsOutput {
	s.settingsMu.RLock()
	fn := s.settingsInspector
	s.settingsMu.RUnlock()

	if fn == nil {
		goVer, wasmReady := InspectGoToolchain(ctx)
		envPath := s.EnvFilePath()
		_, statErr := os.Stat(envPath)
		st := AppSettingsOutput{
			EnvPath:   envPath,
			EnvExists: statErr == nil,
			Auth: AppAuthStatus{
				Configured: false,
				Backend:    "none",
				Source:     "None",
			},
			GoToolchain: goVer,
			WasmReady:   wasmReady,
		}
		s.settingsMu.Lock()
		s.settings = st
		s.settingsReady = true
		s.settingsMu.Unlock()
		return st
	}

	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	st := fn(probeCtx, s.EnvFilePath())

	s.settingsMu.Lock()
	s.settings = st
	s.settingsReady = true
	s.settingsMu.Unlock()
	return st
}

// GetAppSettings returns the pre-warmed Layer 1 credential + toolchain status without blocking when available,
// or refreshes synchronously when forceRefresh is true (e.g. to reflect external .env edits).
func (s *Service) GetAppSettings(ctx context.Context, forceRefresh bool) AppSettingsOutput {
	if !forceRefresh {
		s.settingsMu.RLock()
		ready := s.settingsReady
		st := s.settings
		s.settingsMu.RUnlock()
		if ready {
			return st
		}
	}
	return s.RefreshAppSettings(ctx)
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
