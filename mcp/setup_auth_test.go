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
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/danicat/game-studio/mcp/media"
)

func clearSetupAuthEnv(t *testing.T) {
	t.Helper()
	for _, key := range append(append([]string{}, media.ManagedAuthEnvVars...), "GOOGLE_APPLICATION_CREDENTIALS") {
		t.Setenv(key, "")
	}
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", filepath.Join(t.TempDir(), "nonexistent_adc.json"))
}

func TestSetupAuthCLI(t *testing.T) {
	clearSetupAuthEnv(t)
	dataDir := t.TempDir()
	wantEnvPath := filepath.Join(dataDir, ".env")

	// 1. --path prints resolved .env path and exits 0.
	var stdout, stderr bytes.Buffer
	code := runSetupAuthWithDeps([]string{"--data-dir", dataDir, "--path"}, setupAuthDeps{
		stdout:     &stdout,
		stderr:     &stderr,
		isTerminal: func(int) bool { return false },
	})
	if code != 0 || strings.TrimSpace(stdout.String()) != wantEnvPath {
		t.Fatalf("--path: code=%d stdout=%q stderr=%q want=%q", code, stdout.String(), stderr.String(), wantEnvPath)
	}

	// 2. --check when unconfigured prints status and exits 1.
	stdout.Reset()
	stderr.Reset()
	code = runSetupAuthWithDeps([]string{"--data-dir", dataDir, "--check"}, setupAuthDeps{
		stdout:     &stdout,
		stderr:     &stderr,
		isTerminal: func(int) bool { return false },
	})
	if code != 1 {
		t.Fatalf("--check unconfigured: expected exit 1, got %d (stdout=%q stderr=%q)", code, stdout.String(), stderr.String())
	}
	for _, want := range []string{"Backend:", "Status:", "Source:", "Project:", "Location:", "Env File:", "Go Compiler:"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("--check output missing %q:\n%s", want, stdout.String())
		}
	}

	// 3. --init creates mode 0600 template and exits 0.
	stdout.Reset()
	stderr.Reset()
	code = runSetupAuthWithDeps([]string{"--data-dir", dataDir, "--init"}, setupAuthDeps{
		stdout:     &stdout,
		stderr:     &stderr,
		isTerminal: func(int) bool { return false },
	})
	if code != 0 || !strings.Contains(stdout.String(), wantEnvPath) {
		t.Fatalf("--init: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	if info, err := os.Stat(wantEnvPath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("--init expected mode 0600 .env, got err=%v mode=%v", err, info.Mode().Perm())
	}

	// 4. --enterprise writes Vertex AI config with default location "global" and exits 0.
	stdout.Reset()
	stderr.Reset()
	code = runSetupAuthWithDeps([]string{"--data-dir", dataDir, "--enterprise", "demo-gcp-proj"}, setupAuthDeps{
		stdout:     &stdout,
		stderr:     &stderr,
		isTerminal: func(int) bool { return false },
	})
	if code != 0 {
		t.Fatalf("--enterprise: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	vals, exists, err := media.ParseEnvFile(wantEnvPath)
	if err != nil || !exists {
		t.Fatalf("ParseEnvFile after --enterprise failed: exists=%v err=%v", exists, err)
	}
	if vals["GOOGLE_GENAI_USE_ENTERPRISE"] != "true" || vals["GOOGLE_CLOUD_PROJECT"] != "demo-gcp-proj" || vals["GOOGLE_CLOUD_LOCATION"] != "global" {
		t.Fatalf("unexpected enterprise .env values: %+v", vals)
	}

	// With valid ADC file, --check exits 0 and shows project/location.
	adcPath := filepath.Join(t.TempDir(), "adc.json")
	if err := os.WriteFile(adcPath, []byte(`{"client_id":"c","client_secret":"s","refresh_token":"r","type":"authorized_user"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", adcPath)
	stdout.Reset()
	stderr.Reset()
	code = runSetupAuthWithDeps([]string{"--data-dir", dataDir, "--check"}, setupAuthDeps{
		stdout:     &stdout,
		stderr:     &stderr,
		isTerminal: func(int) bool { return false },
	})
	if code != 0 || !strings.Contains(stdout.String(), "demo-gcp-proj") || !strings.Contains(stdout.String(), "global") {
		t.Fatalf("--check configured enterprise: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}

	// 5. --set-secret fails fast with exit code 2 when stdin is not a TTY.
	stdout.Reset()
	stderr.Reset()
	code = runSetupAuthWithDeps([]string{"--data-dir", dataDir, "--set-secret", "GEMINI_API_KEY"}, setupAuthDeps{
		stdout:     &stdout,
		stderr:     &stderr,
		isTerminal: func(int) bool { return false },
	})
	if code != 2 {
		t.Fatalf("--set-secret non-TTY: expected exit code 2, got %d (stderr=%q)", code, stderr.String())
	}

	// 6. --set-secret on TTY reads hidden password, zeroes raw buffer, upserts key + GOOGLE_GENAI_USE_ENTERPRISE=false, and never prints secret.
	rawSecret := []byte("AIzaSyHiddenTTYSecretKey777777")
	stdout.Reset()
	stderr.Reset()
	code = runSetupAuthWithDeps([]string{"--data-dir", dataDir, "--set-secret", "GEMINI_API_KEY"}, setupAuthDeps{
		stdout:     &stdout,
		stderr:     &stderr,
		isTerminal: func(int) bool { return true },
		readPassword: func(int) ([]byte, error) {
			return rawSecret, nil
		},
	})
	if code != 0 {
		t.Fatalf("--set-secret TTY: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	for i, b := range rawSecret {
		if b != 0 {
			t.Fatalf("raw password byte %d was not zeroed (got %d)", i, b)
		}
	}
	if strings.Contains(stdout.String(), "AIzaSy") || strings.Contains(stderr.String(), "AIzaSy") {
		t.Fatalf("--set-secret leaked secret to stdout/stderr: out=%q err=%q", stdout.String(), stderr.String())
	}
	vals, _, err = media.ParseEnvFile(wantEnvPath)
	if err != nil {
		t.Fatalf("ParseEnvFile after --set-secret: %v", err)
	}
	if vals["GEMINI_API_KEY"] != "AIzaSyHiddenTTYSecretKey777777" || vals["GOOGLE_GENAI_USE_ENTERPRISE"] != "false" {
		t.Fatalf("expected GEMINI_API_KEY and GOOGLE_GENAI_USE_ENTERPRISE=false, got %+v", vals)
	}

	// --check now exits 0 for gemini_api without leaking key.
	stdout.Reset()
	stderr.Reset()
	code = runSetupAuthWithDeps([]string{"--data-dir", dataDir, "--check"}, setupAuthDeps{
		stdout:     &stdout,
		stderr:     &stderr,
		isTerminal: func(int) bool { return false },
	})
	if code != 0 || !strings.Contains(stdout.String(), "gemini_api") || strings.Contains(stdout.String(), "AIzaSy") {
		t.Fatalf("--check after --set-secret: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}

	// 7. --set-secret rejects blank input with exit code 1.
	stdout.Reset()
	stderr.Reset()
	code = runSetupAuthWithDeps([]string{"--data-dir", dataDir, "--set-secret", "GEMINI_API_KEY"}, setupAuthDeps{
		stdout:     &stdout,
		stderr:     &stderr,
		isTerminal: func(int) bool { return true },
		readPassword: func(int) ([]byte, error) {
			return []byte("   "), nil
		},
	})
	if code != 1 {
		t.Fatalf("--set-secret blank value: expected exit code 1, got %d", code)
	}
}

func TestSetupAuthRejectsUnexpandedPlaceholderDataDir(t *testing.T) {
	clearSetupAuthEnv(t)
	wantDefaultDir := defaultPluginDataDir()
	wantDefaultEnvPath := media.EnvFilePath(wantDefaultDir)

	// 1. Explicit --data-dir='${PLUGIN_DATA}' falls back to defaultPluginDataDir().
	t.Setenv("PLUGIN_DATA", "")
	var stdout, stderr bytes.Buffer
	code := runSetupAuthWithDeps([]string{"--data-dir=${PLUGIN_DATA}", "--path"}, setupAuthDeps{
		stdout:     &stdout,
		stderr:     &stderr,
		isTerminal: func(int) bool { return false },
	})
	if code != 0 || strings.TrimSpace(stdout.String()) != wantDefaultEnvPath {
		t.Fatalf("--data-dir=${PLUGIN_DATA} --path: code=%d stdout=%q stderr=%q want=%q", code, stdout.String(), stderr.String(), wantDefaultEnvPath)
	}
	if strings.Contains(stdout.String(), "${PLUGIN_DATA}") {
		t.Fatalf("--path must never emit unexpanded ${PLUGIN_DATA}: %q", stdout.String())
	}

	// 2. Unexpanded PLUGIN_DATA env var falls back to defaultPluginDataDir().
	t.Setenv("PLUGIN_DATA", "${PLUGIN_DATA}")
	stdout.Reset()
	stderr.Reset()
	code = runSetupAuthWithDeps([]string{"--path"}, setupAuthDeps{
		stdout:     &stdout,
		stderr:     &stderr,
		isTerminal: func(int) bool { return false },
	})
	if code != 0 || strings.TrimSpace(stdout.String()) != wantDefaultEnvPath {
		t.Fatalf("PLUGIN_DATA=${PLUGIN_DATA} --path: code=%d stdout=%q stderr=%q want=%q", code, stdout.String(), stderr.String(), wantDefaultEnvPath)
	}

	// 3. main.go resolvePluginDataDir also rejects unexpanded ${...} placeholders in flag and env.
	if got := resolvePluginDataDir("${PLUGIN_DATA}"); got != wantDefaultDir {
		t.Fatalf("resolvePluginDataDir(${PLUGIN_DATA}) = %q, want %q", got, wantDefaultDir)
	}
	validDir := t.TempDir()
	t.Setenv("PLUGIN_DATA", validDir)
	if got := resolvePluginDataDir("${PLUGIN_DATA}"); got != validDir {
		t.Fatalf("resolvePluginDataDir(${PLUGIN_DATA}) with valid PLUGIN_DATA = %q, want %q", got, validDir)
	}
}
