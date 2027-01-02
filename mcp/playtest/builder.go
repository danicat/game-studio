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
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	defaultBuildTimeout = 60 * time.Second
	maxWasmBuilds       = 10
)

var buildIDRegex = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// BuildResult represents either a successful Go WASM build or a structured compilation error (status 422).
type BuildResult struct {
	OK             bool   `json:"ok"`
	Status         int    `json:"status"`
	BuildID        string `json:"buildId,omitempty"`
	Workspace      string `json:"workspace"`
	Pkg            string `json:"pkg"`
	WasmBytes      int64  `json:"wasmBytes,omitempty"`
	DurationMs     int64  `json:"durationMs,omitempty"`
	RunnerURL      string `json:"runnerUrl,omitempty"`
	WasmURL        string `json:"wasmUrl,omitempty"`
	Error          string `json:"error,omitempty"`
	CompilerOutput string `json:"compilerOutput,omitempty"`
	ExitCode       int    `json:"exitCode,omitempty"`
}

type wasmBuildRecord struct {
	buildID   string
	workspace string
	buildCwd  string
	pkg       string
	wasmPath  string
	wasmBytes int64
	createdAt time.Time
}

func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate random build ID: %w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b[:])
	return fmt.Sprintf("%s-%s-%s-%s-%s", h[0:8], h[8:12], h[12:16], h[16:20], h[20:32]), nil
}

// ResolveWasmExecJsPath locates Go's runtime wasm_exec.js via `go env GOROOT`.
func ResolveWasmExecJsPath(ctx context.Context) (string, error) {
	cmd := exec.CommandContext(ctx, "go", "env", "GOROOT")
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("execute \"go env GOROOT\": %w; ensure the Go toolchain is installed and in PATH", err)
	}
	goroot := strings.TrimSpace(string(out))
	if goroot == "" {
		return "", fmt.Errorf("\"go env GOROOT\" returned an empty path")
	}

	candidates := []string{
		filepath.Join(goroot, "lib", "wasm", "wasm_exec.js"),
		filepath.Join(goroot, "misc", "wasm", "wasm_exec.js"),
	}
	for _, candidate := range candidates {
		st, statErr := os.Stat(candidate)
		if statErr == nil && !st.IsDir() {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("Go WASM runtime file \"wasm_exec.js\" not found under GOROOT %q (checked %s)", goroot, strings.Join(candidates, ", "))
}

type lineStreamingWriter struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	pending []byte
	onLine  func(line string)
}

func newLineStreamingWriter(onLine func(line string)) *lineStreamingWriter {
	return &lineStreamingWriter{onLine: onLine}
}

func (w *lineStreamingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	_, _ = w.buf.Write(p)
	var lines []string
	if w.onLine != nil && len(p) > 0 {
		w.pending = append(w.pending, p...)
		for {
			idx := bytes.IndexByte(w.pending, '\n')
			if idx < 0 {
				break
			}
			line := strings.TrimSpace(string(w.pending[:idx]))
			if line != "" {
				lines = append(lines, line)
			}
			w.pending = w.pending[idx+1:]
		}
		if len(w.pending) == 0 {
			w.pending = w.pending[:0]
		} else if cap(w.pending) > 4096 && len(w.pending)*2 < cap(w.pending) {
			w.pending = append([]byte(nil), w.pending...)
		}
	}
	onLine := w.onLine
	w.mu.Unlock()

	for _, line := range lines {
		onLine(line)
	}
	return len(p), nil
}

func (w *lineStreamingWriter) Flush() {
	w.mu.Lock()
	var line string
	if w.onLine != nil && len(w.pending) > 0 {
		line = strings.TrimSpace(string(w.pending))
		w.pending = nil
	}
	onLine := w.onLine
	w.mu.Unlock()

	if onLine != nil && line != "" {
		onLine(line)
	}
}

func (w *lineStreamingWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

// CompileGoWasm compiles the target Go package with GOOS=js GOARCH=wasm into dataDir/wasm-cache.
// Compiler errors return BuildResult{OK: false, Status: 422} with err == nil so callers can display the traceback.
func (s *Service) CompileGoWasm(ctx context.Context, workspace, pkg string) (BuildResult, error) {
	return s.CompileGoWasmWithProgress(ctx, workspace, pkg, nil)
}

// CompileGoWasmWithProgress compiles the target Go package with GOOS=js GOARCH=wasm into dataDir/wasm-cache
// and invokes onStderrLine for each non-empty compiler stderr line as `go build` writes it, while still
// buffering complete output for BuildResult.CompilerOutput.
func (s *Service) CompileGoWasmWithProgress(ctx context.Context, workspace, pkg string, onStderrLine func(line string)) (BuildResult, error) {
	resolvedWorkspace, err := s.ValidateWorkspacePath(workspace)
	if err != nil {
		return BuildResult{}, err
	}
	return s.compileGoWasmResolved(ctx, resolvedWorkspace, pkg, onStderrLine)
}

func (s *Service) compileGoWasmResolved(ctx context.Context, resolvedWorkspace, pkg string, onStderrLine func(line string)) (BuildResult, error) {
	resolvedPkg, err := DiscoverMainPackage(resolvedWorkspace, pkg)
	if err != nil {
		return BuildResult{}, err
	}

	buildCwd := resolvedWorkspace
	buildTargetPkg := resolvedPkg
	if resolvedPkg != "." {
		candidateDir := filepath.Join(resolvedWorkspace, filepath.FromSlash(resolvedPkg))
		for cur := candidateDir; ; cur = filepath.Dir(cur) {
			if _, subErr := os.Stat(filepath.Join(cur, "go.mod")); subErr == nil {
				if relPkg, relErr := filepath.Rel(cur, candidateDir); relErr == nil {
					buildCwd = cur
					relSlash := filepath.ToSlash(relPkg)
					if relSlash == "." {
						buildTargetPkg = "."
					} else {
						buildTargetPkg = "./" + relSlash
					}
				}
				break
			}
			if cur == resolvedWorkspace || filepath.Dir(cur) == cur {
				break
			}
		}
	}

	cacheDir := filepath.Join(s.dataDir, "wasm-cache")
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return BuildResult{}, fmt.Errorf("create wasm cache dir %q: %w", cacheDir, err)
	}

	buildID, err := newUUID()
	if err != nil {
		return BuildResult{}, err
	}
	outputWasmPath := filepath.Join(cacheDir, buildID+".wasm")

	timeout := s.buildTimeout
	if timeout <= 0 {
		timeout = defaultBuildTimeout
	}
	buildCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	startTime := time.Now()
	cmd := exec.CommandContext(buildCtx, "go", "build", "-o", outputWasmPath, buildTargetPkg)
	cmd.Dir = buildCwd
	cmd.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm")

	var stdout bytes.Buffer
	stderr := newLineStreamingWriter(onStderrLine)
	cmd.Stdout = &stdout
	cmd.Stderr = stderr

	runErr := cmd.Run()
	stderr.Flush()
	durationMs := time.Since(startTime).Milliseconds()

	if runErr != nil {
		_ = os.Remove(outputWasmPath)
		combined := strings.TrimSpace(stderr.String())
		if combined == "" {
			combined = strings.TrimSpace(stdout.String())
		}
		if buildCtx.Err() == context.DeadlineExceeded {
			return BuildResult{}, fmt.Errorf("Go WASM compilation timed out after %s in %q (%s): %s", timeout, resolvedWorkspace, resolvedPkg, combined)
		}
		if buildCtx.Err() == context.Canceled {
			return BuildResult{}, fmt.Errorf("Go WASM compilation canceled: %w", buildCtx.Err())
		}
		exitCode := 1
		if exitErr, ok := runErr.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			return BuildResult{}, fmt.Errorf("failed to execute \"go build\": %w", runErr)
		}
		if combined == "" {
			combined = fmt.Sprintf("go build exited with code %d", exitCode)
		}
		return BuildResult{
			OK:             false,
			Status:         422,
			Workspace:      resolvedWorkspace,
			Pkg:            resolvedPkg,
			Error:          "Go WASM compilation failed",
			CompilerOutput: combined,
			ExitCode:       exitCode,
		}, nil
	}

	st, err := os.Stat(outputWasmPath)
	if err != nil {
		return BuildResult{}, fmt.Errorf("go build exited 0 but output WASM file missing at %q: %w", outputWasmPath, err)
	}

	rec := wasmBuildRecord{
		buildID:   buildID,
		workspace: resolvedWorkspace,
		buildCwd:  buildCwd,
		pkg:       resolvedPkg,
		wasmPath:  outputWasmPath,
		wasmBytes: st.Size(),
		createdAt: time.Now(),
	}

	s.buildsMu.Lock()
	s.builds[buildID] = rec
	s.buildOrder = append(s.buildOrder, buildID)
	for len(s.buildOrder) > maxWasmBuilds {
		oldest := s.buildOrder[0]
		s.buildOrder = s.buildOrder[1:]
		if oldRec, exists := s.builds[oldest]; exists {
			delete(s.builds, oldest)
			if oldRec.wasmPath != "" {
				_ = os.Remove(oldRec.wasmPath)
			}
		}
	}
	s.buildsMu.Unlock()

	tok := url.QueryEscape(s.token)
	bid := url.QueryEscape(buildID)
	return BuildResult{
		OK:         true,
		Status:     200,
		BuildID:    buildID,
		Workspace:  resolvedWorkspace,
		Pkg:        resolvedPkg,
		WasmBytes:  st.Size(),
		DurationMs: durationMs,
		RunnerURL:  fmt.Sprintf("%s/playtest/runner?buildId=%s&token=%s", s.Origin(), bid, tok),
		WasmURL:    fmt.Sprintf("%s/playtest/wasm?buildId=%s", s.Origin(), bid),
	}, nil
}

func (s *Service) resolveCompiledWasm(buildID string) (wasmBuildRecord, error) {
	id := strings.TrimSpace(strings.ToLower(buildID))
	if id == "" {
		return wasmBuildRecord{}, fmt.Errorf("missing buildId query parameter")
	}
	if !buildIDRegex.MatchString(id) {
		return wasmBuildRecord{}, fmt.Errorf("invalid buildId %q: must be a valid UUID", buildID)
	}
	s.buildsMu.RLock()
	rec, ok := s.builds[id]
	s.buildsMu.RUnlock()
	if ok {
		if _, err := os.Stat(rec.wasmPath); err == nil {
			return rec, nil
		}
	}
	diskPath := filepath.Join(s.dataDir, "wasm-cache", id+".wasm")
	if st, err := os.Stat(diskPath); err == nil && !st.IsDir() {
		return wasmBuildRecord{
			buildID:   id,
			wasmPath:  diskPath,
			wasmBytes: st.Size(),
		}, nil
	}
	return wasmBuildRecord{}, fmt.Errorf("compiled WASM binary not found for buildId %q", buildID)
}
