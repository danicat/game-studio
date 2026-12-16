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
	"strings"
)

const envTemplateContent = `# Game Studio Layer 1 AI Credentials (mode 0600)
# Single default source of truth for Nano Banana 3, Gemini Omni 1.2, and Lyria.
# Explicit process environment variables override values in this file for CLI/CI runs.
# Never commit this file or paste raw API keys into chat.
#
# Option 1: Gemini Developer API (API Key)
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
	if clean == "" {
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
		if len(rawVal) >= 2 {
			if (rawVal[0] == '"' && rawVal[len(rawVal)-1] == '"') ||
				(rawVal[0] == '\'' && rawVal[len(rawVal)-1] == '\'') {
				rawVal = rawVal[1 : len(rawVal)-1]
			}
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
