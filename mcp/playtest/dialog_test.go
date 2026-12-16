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
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveDialogStartDirSharedSaveAndOpen(t *testing.T) {
	ws := t.TempDir()
	customDir := filepath.Join(t.TempDir(), "custom-sprites")
	if err := os.MkdirAll(customDir, 0o755); err != nil {
		t.Fatalf("mkdir customDir: %v", err)
	}
	savedFile := filepath.Join(customDir, "paprika.spriteproj.json")
	if err := os.WriteFile(savedFile, []byte("{}"), 0o644); err != nil {
		t.Fatalf("write savedFile: %v", err)
	}

	// 1. Before any project exists: ensureDefault=true creates <ws>/assets/raw/<char>,
	//    so Save and subsequent Open start in that exact same folder.
	saveDir := ResolveDialogStartDir("", "", ws, "paprika", true)
	wantCharDir := filepath.Join(ws, "assets", "raw", "paprika")
	if saveDir != wantCharDir {
		t.Fatalf("expected initial save dir %q, got %q", wantCharDir, saveDir)
	}
	openDirAfter := ResolveDialogStartDir("", "", ws, "paprika", false)
	if openDirAfter != wantCharDir {
		t.Fatalf("expected open dir to match save dir %q, got %q", wantCharDir, openDirAfter)
	}

	// 2. After saving to a custom folder, lastProjectPath wins so Open starts in that exact folder.
	openFromLast := ResolveDialogStartDir("", savedFile, ws, "paprika", false)
	if openFromLast != customDir {
		t.Fatalf("expected open dir from lastProjectPath %q, got %q", customDir, openFromLast)
	}

	// 3. Explicit preferredDir takes highest priority.
	otherDir := t.TempDir()
	if got := ResolveDialogStartDir(otherDir, savedFile, ws, "paprika", false); got != otherDir {
		t.Fatalf("expected preferredDir %q, got %q", otherDir, got)
	}
}

func TestAppleScriptEscapingAndBuilders(t *testing.T) {
	openScript := buildAppleScriptOpen(OpenDialogOptions{
		Title:      `Open "Sprite" Project`,
		DefaultDir: `/Users/dev/My "Game"\Sprites`,
		Extensions: []string{"spriteproj.json"},
	})
	if !strings.Contains(openScript, `with prompt "Open \"Sprite\" Project"`) {
		t.Fatalf("expected escaped prompt in open script: %s", openScript)
	}
	if !strings.Contains(openScript, `default location POSIX file "/Users/dev/My \"Game\"\\Sprites"`) {
		t.Fatalf("expected escaped default location in open script: %s", openScript)
	}
	if !strings.Contains(openScript, `of type {"public.json", "json"}`) {
		t.Fatalf("expected json types in open script: %s", openScript)
	}

	saveScript := buildAppleScriptSave(SaveDialogOptions{
		Title:       "Save Sprite Project",
		DefaultDir:  "/tmp/sprites",
		DefaultName: "paprika.spriteproj.json",
	})
	if !strings.Contains(saveScript, `choose file name`) ||
		!strings.Contains(saveScript, `default name "paprika.spriteproj.json"`) ||
		!strings.Contains(saveScript, `default location POSIX file "/tmp/sprites"`) {
		t.Fatalf("unexpected save script: %s", saveScript)
	}

	if !isDarwinDialogCanceled("execution error: User canceled. (-128)") {
		t.Fatalf("expected -128 stderr to be treated as cancelled")
	}
	if isDarwinDialogCanceled("execution error: Can't make POSIX file into type alias.") {
		t.Fatalf("unexpected error should not be treated as cancelled")
	}
}
