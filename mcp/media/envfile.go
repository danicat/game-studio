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

package media

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// ManagedAuthEnvVars lists every authentication environment variable managed by
// WriteEnterpriseEnv and the in-memory .env credential store so backend switches
// and key removals take effect immediately.
var ManagedAuthEnvVars = []string{
	"GOOGLE_GENAI_USE_ENTERPRISE",
	"GOOGLE_GENAI_USE_VERTEXAI",
	"GOOGLE_CLOUD_PROJECT",
	"GCP_PROJECT",
	"GOOGLE_CLOUD_LOCATION",
	"GOOGLE_CLOUD_REGION",
	"GEMINI_API_KEY",
	"GOOGLE_API_KEY",
}

type dotEnvEntry struct {
	values map[string]string
	exists bool
}

var (
	envKeyPattern       = regexp.MustCompile(`^[A-Z0-9_]+$`)
	googleAPIKeyPattern = regexp.MustCompile(`AIza[0-9A-Za-z_-]{10,}`)

	dotEnvMu    sync.RWMutex
	dotEnvStore = make(map[string]dotEnvEntry)
)

func cleanEnvPath(path string) string {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return ""
	}
	return filepath.Clean(trimmed)
}

const envTemplateContent = `# Game Studio AI Credentials
# Explicit process environment variables override values in this file for CLI/CI runs.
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

// EnvFilePath returns the canonical Layer 1 .env path inside the plugin data directory.
func EnvFilePath(dataDir string) string {
	clean := strings.TrimSpace(dataDir)
	if IsUnsetValue(clean) {
		return ""
	}
	return filepath.Join(clean, ".env")
}

// IsUnsetValue reports whether a configuration value is empty or an unexpanded ${...} placeholder.
func IsUnsetValue(val string) bool {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return true
	}
	if strings.HasPrefix(trimmed, "${") && strings.HasSuffix(trimmed, "}") && len(trimmed) > 3 {
		return true
	}
	return false
}

// ParseEnvFile parses KEY=VALUE entries from a .env file.
// Returns exists=false with a nil error when the file does not exist.
func ParseEnvFile(path string) (values map[string]string, exists bool, err error) {
	values = make(map[string]string)
	cleanPath := strings.TrimSpace(path)
	if cleanPath == "" {
		return values, false, nil
	}
	f, err := os.Open(cleanPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return values, false, nil
		}
		return nil, false, fmt.Errorf("read env file %q: %w", cleanPath, err)
	}
	defer func() { _ = f.Close() }()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}
		eqIdx := strings.IndexByte(line, '=')
		if eqIdx <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:eqIdx])
		rawVal := strings.TrimSpace(line[eqIdx+1:])
		if len(rawVal) >= 2 &&
			((rawVal[0] == '"' && rawVal[len(rawVal)-1] == '"') ||
				(rawVal[0] == '\'' && rawVal[len(rawVal)-1] == '\'')) {
			rawVal = rawVal[1 : len(rawVal)-1]
		} else if hashIdx := strings.Index(rawVal, " #"); hashIdx >= 0 {
			rawVal = strings.TrimSpace(rawVal[:hashIdx])
		}
		if !IsUnsetValue(rawVal) {
			values[key] = rawVal
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, true, fmt.Errorf("scan env file %q: %w", cleanPath, err)
	}
	return values, true, nil
}

// EnsureEnvTemplate creates a mode 0600 commented .env template at path if it does not already exist.
// Existing files are never overwritten.
func EnsureEnvTemplate(path string) (created bool, err error) {
	cleanPath := strings.TrimSpace(path)
	if cleanPath == "" {
		return false, fmt.Errorf("env file path is required")
	}
	if info, statErr := os.Stat(cleanPath); statErr == nil {
		if info.IsDir() {
			return false, fmt.Errorf("env path %q is a directory", cleanPath)
		}
		return false, nil
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return false, fmt.Errorf("stat env file %q: %w", cleanPath, statErr)
	}

	if err := os.MkdirAll(filepath.Dir(cleanPath), 0o700); err != nil {
		return false, fmt.Errorf("create plugin data dir for .env: %w", err)
	}
	f, err := os.OpenFile(cleanPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			return false, nil
		}
		return false, fmt.Errorf("create env template %q: %w", cleanPath, err)
	}
	if _, err := f.WriteString(envTemplateContent); err != nil {
		_ = f.Close()
		return false, fmt.Errorf("write env template %q: %w", cleanPath, err)
	}
	if err := f.Close(); err != nil {
		return false, fmt.Errorf("close env template %q: %w", cleanPath, err)
	}
	return true, nil
}

// ReloadDotEnv reloads key-value pairs from path into the mutex-guarded in-memory
// credential store without mutating the process environment. If path does not exist,
// an empty snapshot is recorded so removed keys take effect immediately.
func ReloadDotEnv(path string) error {
	cleanPath := cleanEnvPath(path)
	if cleanPath == "" {
		return nil
	}
	values, exists, err := ParseEnvFile(cleanPath)
	if err != nil {
		return err
	}
	snapshot := make(map[string]string, len(values))
	for k, v := range values {
		snapshot[k] = v
	}
	dotEnvMu.Lock()
	dotEnvStore[cleanPath] = dotEnvEntry{
		values: snapshot,
		exists: exists,
	}
	dotEnvMu.Unlock()
	return nil
}

// ResetDotEnvCache clears all in-memory reloaded .env snapshots.
func ResetDotEnvCache() {
	dotEnvMu.Lock()
	clear(dotEnvStore)
	dotEnvMu.Unlock()
}

func lookupReloadedDotEnv(path string) (values map[string]string, exists bool, reloaded bool) {
	cleanPath := cleanEnvPath(path)
	if cleanPath == "" {
		return nil, false, false
	}
	dotEnvMu.RLock()
	entry, ok := dotEnvStore[cleanPath]
	if !ok {
		dotEnvMu.RUnlock()
		return nil, false, false
	}
	copied := make(map[string]string, len(entry.values))
	for k, v := range entry.values {
		copied[k] = v
	}
	exists = entry.exists
	dotEnvMu.RUnlock()
	return copied, exists, true
}

func envLineKey(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return "", false
	}
	if strings.HasPrefix(trimmed, "export ") {
		trimmed = strings.TrimSpace(strings.TrimPrefix(trimmed, "export "))
	}
	eqIdx := strings.IndexByte(trimmed, '=')
	if eqIdx <= 0 {
		return "", false
	}
	return strings.TrimSpace(trimmed[:eqIdx]), true
}

func readEnvLines(path string) ([]string, error) {
	info, statErr := os.Stat(path)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("stat env file %q: %w", path, statErr)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("env path %q is a directory", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read env file %q: %w", path, err)
	}
	normalized := strings.ReplaceAll(string(raw), "\r\n", "\n")
	normalized = strings.TrimSuffix(normalized, "\n")
	if normalized == "" {
		return nil, nil
	}
	return strings.Split(normalized, "\n"), nil
}

func writeEnvAtomic(path string, lines []string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create plugin data dir for .env: %w", err)
	}
	tmpFile, err := os.CreateTemp(dir, ".env-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp env file: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanup := func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
	}
	if err := os.Chmod(tmpPath, 0o600); err != nil {
		cleanup()
		return fmt.Errorf("chmod temp env file: %w", err)
	}
	content := strings.Join(lines, "\n") + "\n"
	if _, err := tmpFile.WriteString(content); err != nil {
		cleanup()
		return fmt.Errorf("write temp env file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close temp env file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("replace env file %q: %w", path, err)
	}
	return nil
}

// WriteEnterpriseEnv writes Vertex AI / Gemini Enterprise configuration atomically (mode 0600)
// into path, replacing any existing managed auth variables while preserving unrelated lines.
func WriteEnterpriseEnv(path, project, location string) error {
	cleanPath := strings.TrimSpace(path)
	if cleanPath == "" {
		return fmt.Errorf("env file path is required")
	}
	if strings.ContainsAny(project, "\r\n") {
		return fmt.Errorf("project ID must not contain newlines")
	}
	cleanProject := strings.TrimSpace(project)
	if cleanProject == "" {
		return fmt.Errorf("Google Cloud Project ID is required")
	}
	if strings.ContainsAny(location, "\r\n") {
		return fmt.Errorf("location must not contain newlines")
	}
	cleanLocation := strings.TrimSpace(location)
	if cleanLocation == "" {
		cleanLocation = "global"
	}

	existing, err := readEnvLines(cleanPath)
	if err != nil {
		return err
	}

	removeSet := make(map[string]struct{}, len(ManagedAuthEnvVars))
	for _, k := range ManagedAuthEnvVars {
		removeSet[k] = struct{}{}
	}
	kept := make([]string, 0, len(existing)+3)
	for _, line := range existing {
		if k, ok := envLineKey(line); ok {
			if _, drop := removeSet[k]; drop {
				continue
			}
		}
		kept = append(kept, line)
	}
	kept = append(kept,
		fmt.Sprintf("GOOGLE_GENAI_USE_ENTERPRISE=%s", strconv.Quote("true")),
		fmt.Sprintf("GOOGLE_CLOUD_PROJECT=%s", strconv.Quote(cleanProject)),
		fmt.Sprintf("GOOGLE_CLOUD_LOCATION=%s", strconv.Quote(cleanLocation)),
	)
	return writeEnvAtomic(cleanPath, kept)
}

// UpsertEnvSecret validates key and value and atomically upserts KEY="value" into path (mode 0600).
// When setting GEMINI_API_KEY or GOOGLE_API_KEY, it also auto-upserts GOOGLE_GENAI_USE_ENTERPRISE="false".
func UpsertEnvSecret(path, key, value string) error {
	cleanPath := strings.TrimSpace(path)
	if cleanPath == "" {
		return fmt.Errorf("env file path is required")
	}
	cleanKey := strings.TrimSpace(key)
	if !envKeyPattern.MatchString(cleanKey) {
		return fmt.Errorf("invalid env variable name %q (must match [A-Z0-9_]+)", key)
	}
	if strings.ContainsAny(value, "\r\n") {
		return fmt.Errorf("secret value for %s must not contain newlines", cleanKey)
	}
	cleanVal := strings.TrimSpace(value)
	if IsUnsetValue(cleanVal) {
		return fmt.Errorf("secret value for %s cannot be blank", cleanKey)
	}

	existing, err := readEnvLines(cleanPath)
	if err != nil {
		return err
	}

	isGeminiAPIKey := cleanKey == "GEMINI_API_KEY" || cleanKey == "GOOGLE_API_KEY"
	dropSet := map[string]struct{}{
		cleanKey: {},
	}
	if isGeminiAPIKey {
		dropSet["GOOGLE_GENAI_USE_ENTERPRISE"] = struct{}{}
		dropSet["GOOGLE_GENAI_USE_VERTEXAI"] = struct{}{}
	}

	kept := make([]string, 0, len(existing)+2)
	for _, line := range existing {
		if k, ok := envLineKey(line); ok {
			if _, drop := dropSet[k]; drop {
				continue
			}
		}
		kept = append(kept, line)
	}
	if isGeminiAPIKey {
		kept = append(kept, fmt.Sprintf("GOOGLE_GENAI_USE_ENTERPRISE=%s", strconv.Quote("false")))
	}
	kept = append(kept, fmt.Sprintf("%s=%s", cleanKey, strconv.Quote(cleanVal)))
	return writeEnvAtomic(cleanPath, kept)
}

// RedactSecrets replaces any provided secret, active GEMINI_API_KEY / GOOGLE_API_KEY
// environment value, or Google API key token pattern (AIza...) with [REDACTED].
func RedactSecrets(msg string, extraSecrets ...string) string {
	if msg == "" {
		return ""
	}
	candidates := make([]string, 0, len(extraSecrets)+2)
	seen := make(map[string]struct{}, len(extraSecrets)+2)
	addCandidate := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if IsUnsetValue(trimmed) {
			return
		}
		if _, ok := seen[trimmed]; ok {
			return
		}
		seen[trimmed] = struct{}{}
		candidates = append(candidates, trimmed)
	}
	for _, s := range extraSecrets {
		addCandidate(s)
	}
	addCandidate(os.Getenv("GEMINI_API_KEY"))
	addCandidate(os.Getenv("GOOGLE_API_KEY"))
	dotEnvMu.RLock()
	for _, entry := range dotEnvStore {
		addCandidate(entry.values["GEMINI_API_KEY"])
		addCandidate(entry.values["GOOGLE_API_KEY"])
	}
	dotEnvMu.RUnlock()

	sort.Slice(candidates, func(i, j int) bool {
		return len(candidates[i]) > len(candidates[j])
	})

	out := msg
	for _, secret := range candidates {
		out = strings.ReplaceAll(out, secret, "[REDACTED]")
	}
	out = googleAPIKeyPattern.ReplaceAllString(out, "[REDACTED]")
	return out
}
