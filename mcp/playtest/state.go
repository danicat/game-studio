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
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	DefaultDvrDurationSec = 30
	MinDvrDurationSec     = 5
	MaxDvrDurationSec     = 120
	DefaultTheme          = "host"
	DefaultToolbarLayout  = "wrap"
	DefaultImageModel     = "gemini-nano-banana-3"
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

// NormalizeToolbarLayout normalizes the toolbar layout preference into "wrap" or "scroll".
func NormalizeToolbarLayout(layout string) string {
	switch strings.ToLower(strings.TrimSpace(layout)) {
	case "scroll":
		return "scroll"
	default:
		return DefaultToolbarLayout
	}
}

// InspectGoToolchain verifies Go WASM compiler readiness for the Settings status card.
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
