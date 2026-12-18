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
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	DefaultDvrDurationSec = 30
	MinDvrDurationSec     = 5
	MaxDvrDurationSec     = 120
	DefaultTheme          = "host"
)

// ClampDvrDurationSec normalizes a DVR buffer duration in seconds into [MinDvrDurationSec, MaxDvrDurationSec], defaulting non-positive values to DefaultDvrDurationSec.
func ClampDvrDurationSec(sec int) int {
	if sec <= 0 {
		return DefaultDvrDurationSec
	}
	if sec < MinDvrDurationSec {
		return MinDvrDurationSec
	}
	if sec > MaxDvrDurationSec {
		return MaxDvrDurationSec
	}
	return sec
}

// NormalizeTheme normalizes the UI appearance preference into "host", "light", or "dark".
func NormalizeTheme(theme string) string {
	switch strings.ToLower(strings.TrimSpace(theme)) {
	case "light":
		return "light"
	case "dark":
		return "dark"
	default:
		return DefaultTheme
	}
}

// EnvStatus summarizes read-only credential and Go toolchain status for the Settings AI Authentication card.
// Secret values (such as API keys) are never populated or returned.
type EnvStatus struct {
	GenAIMode       string `json:"genAiMode"`
	GenAIBackend    string `json:"genAiBackend"`
	GenAIBackendID  string `json:"genAiBackendId"`
	GenAISource     string `json:"genAiSource"`
	GenAIProject    string `json:"genAiProject"`
	GenAILocation   string `json:"genAiLocation"`
	GenAIEnvPath    string `json:"genAiEnvPath"`
	GenAIEnvExists  bool   `json:"genAiEnvExists"`
	GenAIConfigured bool   `json:"genAiConfigured"`
	GenAIDetail     string `json:"genAiDetail"`
	GoToolchain     string `json:"goToolchain"`
	WasmReady       bool   `json:"wasmReady"`
}

// InspectGoToolchain verifies Go WASM compiler readiness for the read-only Settings status card.
func InspectGoToolchain(ctx context.Context) (goToolchain string, wasmReady bool) {
	goCtx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()

	goBin, err := exec.LookPath("go")
	if err != nil {
		return "Go not found", false
	}

	out, err := exec.CommandContext(goCtx, goBin, "env", "GOVERSION", "GOROOT").Output()
	if err != nil {
		return "Go check failed", false
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	goVer := "Go"
	goRoot := ""
	if len(lines) >= 1 && strings.TrimSpace(lines[0]) != "" {
		goVer = strings.TrimSpace(lines[0])
	}
	if len(lines) >= 2 {
		goRoot = strings.TrimSpace(lines[1])
	}

	if goRoot != "" {
		for _, candidate := range []string{
			filepath.Join(goRoot, "lib", "wasm", "wasm_exec.js"),
			filepath.Join(goRoot, "misc", "wasm", "wasm_exec.js"),
		} {
			if st, statErr := os.Stat(candidate); statErr == nil && !st.IsDir() {
				return goVer, true
			}
		}
	}
	return fmt.Sprintf("%s (missing WebAssembly runtime)", goVer), false
}

// PersistedState holds eagerly persisted Layer 3 UI ergonomics stored in ${PLUGIN_DATA}/preferences.json.
// Layer 1 AI credentials live strictly in ${PLUGIN_DATA}/.env (mode 0600) or process env and are never stored here.
// Workspace binding is strictly per-request / per-view and never persisted globally across conversations.
type PersistedState struct {
	WorkspaceSpriteProjects map[string]string `json:"workspaceSpriteProjects,omitempty"`
	Muted                   bool              `json:"muted"`
	DvrDurationSec          int               `json:"dvrDurationSec,omitempty"`
	Theme                   string            `json:"theme,omitempty"`
}

// PersistedStateView is the sanitized projection of PersistedState safe to return over MCP.
type PersistedStateView struct {
	Muted          bool   `json:"muted"`
	DvrDurationSec int    `json:"dvrDurationSec,omitempty"`
	Theme          string `json:"theme,omitempty"`
}

// Sanitized returns a secret-free copy of PersistedState for MCP tool responses.
func (st PersistedState) Sanitized() PersistedStateView {
	return PersistedStateView{
		Muted:          st.Muted,
		DvrDurationSec: ClampDvrDurationSec(st.DvrDurationSec),
		Theme:          NormalizeTheme(st.Theme),
	}
}

func defaultPersistedState() PersistedState {
	return PersistedState{
		DvrDurationSec: DefaultDvrDurationSec,
		Theme:          DefaultTheme,
	}
}

func normalizePersistedState(st *PersistedState) {
	st.DvrDurationSec = ClampDvrDurationSec(st.DvrDurationSec)
	st.Theme = NormalizeTheme(st.Theme)
	if st.WorkspaceSpriteProjects == nil {
		st.WorkspaceSpriteProjects = make(map[string]string)
	}
}

type stateStore struct {
	mu       sync.RWMutex
	filePath string
	state    PersistedState
}

func readPersistedStateFile(fp string) (PersistedState, error) {
	st := defaultPersistedState()
	raw, err := os.ReadFile(fp)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return st, nil
		}
		return PersistedState{}, fmt.Errorf("read preferences %q: %w", fp, err)
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &st); err != nil {
			return PersistedState{}, fmt.Errorf("decode corrupt preferences %q: %w", fp, err)
		}
	}
	normalizePersistedState(&st)
	return st, nil
}

func newStateStore(dataDir string) (*stateStore, error) {
	if dataDir == "" {
		return nil, fmt.Errorf("dataDir is required for playtest preferences store")
	}
	fp := filepath.Join(dataDir, "preferences.json")
	st, err := readPersistedStateFile(fp)
	if err != nil {
		return nil, err
	}
	return &stateStore{filePath: fp, state: st}, nil
}

func (s *stateStore) Get() PersistedState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.state
}

func (s *stateStore) Reload() (PersistedState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	st, err := readPersistedStateFile(s.filePath)
	if err != nil {
		return PersistedState{}, err
	}
	s.state = st
	return s.state, nil
}

func (s *stateStore) Update(fn func(st *PersistedState)) (PersistedState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	next := s.state
	fn(&next)
	normalizePersistedState(&next)

	if err := os.MkdirAll(filepath.Dir(s.filePath), 0o700); err != nil {
		return PersistedState{}, fmt.Errorf("create preferences dir: %w", err)
	}
	payload, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return PersistedState{}, fmt.Errorf("marshal preferences: %w", err)
	}

	tmpFile, err := os.CreateTemp(filepath.Dir(s.filePath), ".preferences-*.tmp")
	if err != nil {
		return PersistedState{}, fmt.Errorf("create temp preferences file: %w", err)
	}
	tmpPath := tmpFile.Name()
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return PersistedState{}, fmt.Errorf("chmod temp preferences file: %w", err)
	}
	if _, err := tmpFile.Write(payload); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return PersistedState{}, fmt.Errorf("write temp preferences file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return PersistedState{}, fmt.Errorf("close temp preferences file: %w", err)
	}
	if err := os.Rename(tmpPath, s.filePath); err != nil {
		_ = os.Remove(tmpPath)
		return PersistedState{}, fmt.Errorf("rename temp preferences file: %w", err)
	}

	s.state = next
	return s.state, nil
}
