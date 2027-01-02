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
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLineStreamingWriterStreamsChunksAndBuffersCompleteOutput(t *testing.T) {
	var (
		mu       sync.Mutex
		streamed []string
	)
	w := newLineStreamingWriter(func(line string) {
		mu.Lock()
		streamed = append(streamed, line)
		mu.Unlock()
	})

	chunks := []string{
		"# example.com/my",
		"game\r\n\n  ./main.go:12:4: undef",
		"ined: playerSpeed\n./main.go:18:2: undefined: jumpHeight",
	}
	for _, c := range chunks {
		n, err := w.Write([]byte(c))
		if err != nil {
			t.Fatalf("Write(%q) failed: %v", c, err)
		}
		if n != len(c) {
			t.Fatalf("Write(%q) returned %d, want %d", c, n, len(c))
		}
	}

	// First two complete lines must have been streamed before Flush().
	mu.Lock()
	beforeFlush := append([]string(nil), streamed...)
	mu.Unlock()
	if len(beforeFlush) != 2 ||
		beforeFlush[0] != "# example.com/mygame" ||
		beforeFlush[1] != "./main.go:12:4: undefined: playerSpeed" {
		t.Fatalf("expected 2 streamed lines before Flush, got %#v", beforeFlush)
	}

	w.Flush()
	mu.Lock()
	afterFlush := append([]string(nil), streamed...)
	mu.Unlock()
	if len(afterFlush) != 3 || afterFlush[2] != "./main.go:18:2: undefined: jumpHeight" {
		t.Fatalf("expected trailing line after Flush, got %#v", afterFlush)
	}

	wantFull := strings.Join(chunks, "")
	if got := w.String(); got != wantFull {
		t.Fatalf("buffered output mismatch:\ngot:  %q\nwant: %q", got, wantFull)
	}

	// Nil callback must still buffer complete output cleanly.
	nilWriter := newLineStreamingWriter(nil)
	_, _ = nilWriter.Write([]byte("line1\nline2"))
	nilWriter.Flush()
	if got := nilWriter.String(); got != "line1\nline2" {
		t.Fatalf("nil callback writer mismatch: got %q", got)
	}
}

func TestCompileGoWasmWithProgressStreamsLiveStderrAndCapturesFullCompilerOutput(t *testing.T) {
	isolatePlaytestTestEnv(t)
	svc, err := NewService(Config{
		DataDir:      filepath.Join(t.TempDir(), "data"),
		BuildTimeout: 30 * time.Second,
	})
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	gameDir := filepath.Join(t.TempDir(), "broken_wasm_game")
	if err := os.MkdirAll(gameDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gameDir, "go.mod"), []byte("module example.com/broken_wasm_game\n\ngo 1.26\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	brokenSrc := `package main

func main() {
	_ = missingPlayerSpeed
	_ = missingJumpHeight
}
`
	if err := os.WriteFile(filepath.Join(gameDir, "main.go"), []byte(brokenSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	var (
		mu       sync.Mutex
		streamed []string
	)
	res, err := svc.CompileGoWasmWithProgress(context.Background(), gameDir, ".", func(line string) {
		mu.Lock()
		streamed = append(streamed, line)
		mu.Unlock()
	})
	if err != nil {
		t.Fatalf("CompileGoWasmWithProgress returned unexpected error: %v", err)
	}
	if res.OK || res.Status != 422 || res.ExitCode == 0 {
		t.Fatalf("expected structured 422 compile failure, got %+v", res)
	}

	mu.Lock()
	gotStreamed := append([]string(nil), streamed...)
	mu.Unlock()

	if len(gotStreamed) == 0 {
		t.Fatalf("expected live stderr lines to be streamed during compile failure")
	}
	joinedStreamed := strings.Join(gotStreamed, "\n")
	for _, want := range []string{"missingPlayerSpeed", "missingJumpHeight"} {
		if !strings.Contains(joinedStreamed, want) {
			t.Fatalf("expected streamed stderr to include %q, got lines: %#v", want, gotStreamed)
		}
		if !strings.Contains(res.CompilerOutput, want) {
			t.Fatalf("expected full BuildResult.CompilerOutput to include %q, got %q", want, res.CompilerOutput)
		}
	}

	// Verify every streamed line is preserved inside BuildResult.CompilerOutput.
	for _, line := range gotStreamed {
		if !strings.Contains(res.CompilerOutput, line) {
			t.Fatalf("streamed line %q missing from complete BuildResult.CompilerOutput %q", line, res.CompilerOutput)
		}
	}

	// Verify backward-compatible CompileGoWasm produces the same complete CompilerOutput.
	compatRes, err := svc.CompileGoWasm(context.Background(), gameDir, ".")
	if err != nil {
		t.Fatalf("CompileGoWasm returned unexpected error: %v", err)
	}
	if compatRes.OK || compatRes.Status != 422 {
		t.Fatalf("expected 422 failure from CompileGoWasm, got %+v", compatRes)
	}
	if compatRes.CompilerOutput != res.CompilerOutput {
		t.Fatalf("CompileGoWasm CompilerOutput mismatch:\ncompat: %q\nstream: %q", compatRes.CompilerOutput, res.CompilerOutput)
	}
}
