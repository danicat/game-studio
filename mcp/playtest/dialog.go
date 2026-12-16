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
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// OpenDialogOptions configures a native OS Open File dialog.
type OpenDialogOptions struct {
	Title      string
	DefaultDir string
	Extensions []string
}

// SaveDialogOptions configures a native OS Save File dialog.
type SaveDialogOptions struct {
	Title       string
	DefaultDir  string
	DefaultName string
	Extensions  []string
}

// PickDirectoryOptions configures a native OS Choose Folder dialog.
type PickDirectoryOptions struct {
	Title      string
	DefaultDir string
}

// DialogResult holds the path chosen by the user or Cancelled=true when dismissed.
type DialogResult struct {
	Path      string `json:"path,omitempty"`
	Cancelled bool   `json:"cancelled"`
}

func isExistingDir(p string) bool {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return false
	}
	info, err := os.Stat(trimmed)
	return err == nil && info.IsDir()
}

func existingDirOrParent(p string) string {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return ""
	}
	clean := filepath.Clean(trimmed)
	if info, err := os.Stat(clean); err == nil {
		if info.IsDir() {
			return clean
		}
		return filepath.Dir(clean)
	}
	parent := filepath.Dir(clean)
	if parent != clean && isExistingDir(parent) {
		return parent
	}
	return ""
}

// ResolveDialogStartDir picks a deterministic, existing starting folder shared by both
// Save and Open dialogs so Open always starts in the exact same directory where Save saved.
//
// Resolution order:
//  1. preferredDir (e.g. directory of the currently open/saved project)
//  2. filepath.Dir(lastProjectPath) (persisted last saved/opened project)
//  3. <workspace>/assets/raw/<charSlug> (created automatically when ensureDefault is true)
//  4. <workspace>/assets/raw
//  5. <workspace>
//  6. user home directory
func ResolveDialogStartDir(preferredDir, lastProjectPath, workspace, charSlug string, ensureDefault bool) string {
	if d := existingDirOrParent(preferredDir); d != "" {
		return d
	}
	if lp := strings.TrimSpace(lastProjectPath); lp != "" {
		if d := existingDirOrParent(filepath.Dir(lp)); d != "" {
			return d
		}
	}
	ws := strings.TrimSpace(workspace)
	if ws != "" && isExistingDir(ws) {
		slug := SanitizeCharacterSlug(charSlug, "hero")
		charDir := filepath.Join(ws, "assets", "raw", slug)
		if isExistingDir(charDir) {
			return charDir
		}
		if ensureDefault {
			if err := os.MkdirAll(charDir, 0o755); err == nil {
				return charDir
			}
		}
		rawDir := filepath.Join(ws, "assets", "raw")
		if isExistingDir(rawDir) {
			return rawDir
		}
		return ws
	}
	if home, err := os.UserHomeDir(); err == nil && isExistingDir(home) {
		return home
	}
	return "."
}

// ResolveExportStartDir picks the starting folder for sprite export Save dialogs
// (<workspace>/internal/assets by default, or preferredDir if already chosen).
func ResolveExportStartDir(preferredDir, workspace string, ensureDefault bool) string {
	if d := existingDirOrParent(preferredDir); d != "" {
		return d
	}
	ws := strings.TrimSpace(workspace)
	if ws != "" && isExistingDir(ws) {
		assetsDir := filepath.Join(ws, "internal", "assets")
		if isExistingDir(assetsDir) {
			return assetsDir
		}
		if ensureDefault {
			if err := os.MkdirAll(assetsDir, 0o755); err == nil {
				return assetsDir
			}
		}
		return ws
	}
	if home, err := os.UserHomeDir(); err == nil && isExistingDir(home) {
		return home
	}
	return "."
}

// PickOpenFile displays a native OS Open File dialog starting in opts.DefaultDir.
func PickOpenFile(ctx context.Context, opts OpenDialogOptions) (DialogResult, error) {
	opts.DefaultDir = existingDirOrParent(opts.DefaultDir)
	switch runtime.GOOS {
	case "darwin":
		return pickOpenFileDarwin(ctx, opts)
	case "linux":
		return pickOpenFileLinux(ctx, opts)
	case "windows":
		return pickOpenFileWindows(ctx, opts)
	default:
		return DialogResult{}, fmt.Errorf("native open file dialog is not supported on %s", runtime.GOOS)
	}
}

// PickSaveFile displays a native OS Save File dialog starting in opts.DefaultDir.
func PickSaveFile(ctx context.Context, opts SaveDialogOptions) (DialogResult, error) {
	opts.DefaultDir = existingDirOrParent(opts.DefaultDir)
	switch runtime.GOOS {
	case "darwin":
		return pickSaveFileDarwin(ctx, opts)
	case "linux":
		return pickSaveFileLinux(ctx, opts)
	case "windows":
		return pickSaveFileWindows(ctx, opts)
	default:
		return DialogResult{}, fmt.Errorf("native save file dialog is not supported on %s", runtime.GOOS)
	}
}

// PickDirectory displays a native OS Choose Folder dialog starting in opts.DefaultDir.
func PickDirectory(ctx context.Context, opts PickDirectoryOptions) (DialogResult, error) {
	opts.DefaultDir = existingDirOrParent(opts.DefaultDir)
	switch runtime.GOOS {
	case "darwin":
		return runOsascriptDialog(ctx, buildAppleScriptChooseFolder(opts))
	case "linux":
		return pickDirectoryLinux(ctx, opts)
	case "windows":
		return pickDirectoryWindows(ctx, opts)
	default:
		return DialogResult{}, fmt.Errorf("native folder picker dialog is not supported on %s", runtime.GOOS)
	}
}

func escapeAppleScriptString(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case 0, '\r', '\n':
			b.WriteRune(' ')
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func appleScriptTypes(exts []string) []string {
	var out []string
	seen := make(map[string]struct{})
	add := func(v string) {
		v = strings.TrimSpace(strings.TrimPrefix(strings.ToLower(v), "."))
		if v == "" {
			return
		}
		if _, ok := seen[v]; ok {
			return
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	for _, ext := range exts {
		clean := strings.TrimSpace(strings.TrimPrefix(strings.ToLower(ext), "."))
		switch clean {
		case "json", "spriteproj.json":
			add("public.json")
			add("json")
		case "png":
			add("public.png")
			add("png")
		case "jpg", "jpeg":
			add("public.jpeg")
			add("jpg")
			add("jpeg")
		case "webp":
			add("org.webmproject.webp")
			add("public.webp")
			add("webp")
		case "mp4":
			add("public.mpeg-4")
			add("mp4")
		case "mov":
			add("com.apple.quicktime-movie")
			add("mov")
		case "m4v":
			add("com.apple.m4v-video")
			add("m4v")
		case "webm":
			add("org.webmproject.webm")
			add("webm")
		default:
			add(clean)
		}
	}
	return out
}

func buildAppleScriptOpen(opts OpenDialogOptions) string {
	var parts []string
	parts = append(parts, "choose file")
	if title := strings.TrimSpace(opts.Title); title != "" {
		parts = append(parts, fmt.Sprintf(`with prompt "%s"`, escapeAppleScriptString(title)))
	}
	if types := appleScriptTypes(opts.Extensions); len(types) > 0 {
		quoted := make([]string, len(types))
		for i, t := range types {
			quoted[i] = fmt.Sprintf(`"%s"`, escapeAppleScriptString(t))
		}
		parts = append(parts, fmt.Sprintf(`of type {%s}`, strings.Join(quoted, ", ")))
	}
	if opts.DefaultDir != "" {
		parts = append(parts, fmt.Sprintf(`default location POSIX file "%s"`, escapeAppleScriptString(opts.DefaultDir)))
	}
	return "activate\nPOSIX path of (" + strings.Join(parts, " ") + ")"
}

func buildAppleScriptSave(opts SaveDialogOptions) string {
	var parts []string
	parts = append(parts, "choose file name")
	if title := strings.TrimSpace(opts.Title); title != "" {
		parts = append(parts, fmt.Sprintf(`with prompt "%s"`, escapeAppleScriptString(title)))
	}
	if name := strings.TrimSpace(opts.DefaultName); name != "" {
		parts = append(parts, fmt.Sprintf(`default name "%s"`, escapeAppleScriptString(name)))
	}
	if opts.DefaultDir != "" {
		parts = append(parts, fmt.Sprintf(`default location POSIX file "%s"`, escapeAppleScriptString(opts.DefaultDir)))
	}
	return "activate\nPOSIX path of (" + strings.Join(parts, " ") + ")"
}

func buildAppleScriptChooseFolder(opts PickDirectoryOptions) string {
	var parts []string
	parts = append(parts, "choose folder")
	if title := strings.TrimSpace(opts.Title); title != "" {
		parts = append(parts, fmt.Sprintf(`with prompt "%s"`, escapeAppleScriptString(title)))
	}
	if opts.DefaultDir != "" {
		parts = append(parts, fmt.Sprintf(`default location POSIX file "%s"`, escapeAppleScriptString(opts.DefaultDir)))
	}
	return "activate\nPOSIX path of (" + strings.Join(parts, " ") + ")"
}

func isDarwinDialogCanceled(stderr string) bool {
	lower := strings.ToLower(stderr)
	return strings.Contains(lower, "-128") || strings.Contains(lower, "user canceled") || strings.Contains(lower, "user cancelled")
}

func runOsascriptDialog(ctx context.Context, script string) (DialogResult, error) {
	cmd := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		if isDarwinDialogCanceled(stderr.String()) {
			return DialogResult{Cancelled: true}, nil
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return DialogResult{Cancelled: true}, nil
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return DialogResult{}, fmt.Errorf("native macOS file dialog failed: %s", msg)
	}
	chosen := strings.TrimSpace(stdout.String())
	if chosen == "" {
		return DialogResult{Cancelled: true}, nil
	}
	return DialogResult{Path: filepath.Clean(chosen), Cancelled: false}, nil
}

func pickOpenFileDarwin(ctx context.Context, opts OpenDialogOptions) (DialogResult, error) {
	return runOsascriptDialog(ctx, buildAppleScriptOpen(opts))
}

func pickSaveFileDarwin(ctx context.Context, opts SaveDialogOptions) (DialogResult, error) {
	return runOsascriptDialog(ctx, buildAppleScriptSave(opts))
}

func pickOpenFileLinux(ctx context.Context, opts OpenDialogOptions) (DialogResult, error) {
	if zenity, err := exec.LookPath("zenity"); err == nil {
		args := []string{"--file-selection"}
		if opts.Title != "" {
			args = append(args, "--title="+opts.Title)
		}
		if opts.DefaultDir != "" {
			args = append(args, "--filename="+opts.DefaultDir+string(filepath.Separator))
		}
		if len(opts.Extensions) > 0 {
			patterns := make([]string, 0, len(opts.Extensions))
			for _, ext := range opts.Extensions {
				clean := strings.TrimPrefix(strings.TrimSpace(ext), ".")
				if clean != "" {
					patterns = append(patterns, "*."+clean)
				}
			}
			if len(patterns) > 0 {
				args = append(args, "--file-filter="+strings.Join(patterns, " "))
			}
		}
		return runLinuxDialog(ctx, zenity, args)
	}
	if kdialog, err := exec.LookPath("kdialog"); err == nil {
		start := opts.DefaultDir
		if start == "" {
			start = "."
		}
		args := []string{"--getopenfilename", start}
		if opts.Title != "" {
			args = append(args, "--title", opts.Title)
		}
		return runLinuxDialog(ctx, kdialog, args)
	}
	return DialogResult{}, fmt.Errorf("native file dialog requires zenity or kdialog on Linux")
}

func pickSaveFileLinux(ctx context.Context, opts SaveDialogOptions) (DialogResult, error) {
	initial := opts.DefaultDir
	if initial != "" && opts.DefaultName != "" {
		initial = filepath.Join(initial, opts.DefaultName)
	} else if initial != "" {
		initial += string(filepath.Separator)
	} else if opts.DefaultName != "" {
		initial = opts.DefaultName
	}

	if zenity, err := exec.LookPath("zenity"); err == nil {
		args := []string{"--file-selection", "--save", "--confirm-overwrite"}
		if opts.Title != "" {
			args = append(args, "--title="+opts.Title)
		}
		if initial != "" {
			args = append(args, "--filename="+initial)
		}
		return runLinuxDialog(ctx, zenity, args)
	}
	if kdialog, err := exec.LookPath("kdialog"); err == nil {
		if initial == "" {
			initial = "."
		}
		args := []string{"--getsavefilename", initial}
		if opts.Title != "" {
			args = append(args, "--title", opts.Title)
		}
		return runLinuxDialog(ctx, kdialog, args)
	}
	return DialogResult{}, fmt.Errorf("native save file dialog requires zenity or kdialog on Linux")
}

func runLinuxDialog(ctx context.Context, bin string, args []string) (DialogResult, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return DialogResult{Cancelled: true}, nil
		}
		return DialogResult{}, fmt.Errorf("native file dialog failed: %s", strings.TrimSpace(stderr.String()))
	}
	chosen := strings.TrimSpace(stdout.String())
	if chosen == "" {
		return DialogResult{Cancelled: true}, nil
	}
	return DialogResult{Path: filepath.Clean(chosen)}, nil
}

func escapePowerShellSingleQuoted(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " "), "'", "''")
}

func windowsFilterString(exts []string) string {
	if len(exts) == 0 {
		return "All files (*.*)|*.*"
	}
	pats := make([]string, 0, len(exts))
	for _, ext := range exts {
		clean := strings.TrimPrefix(strings.TrimSpace(ext), ".")
		if clean != "" {
			pats = append(pats, "*."+clean)
		}
	}
	if len(pats) == 0 {
		return "All files (*.*)|*.*"
	}
	joined := strings.Join(pats, ";")
	return fmt.Sprintf("Supported files (%s)|%s|All files (*.*)|*.*", joined, joined)
}

func pickOpenFileWindows(ctx context.Context, opts OpenDialogOptions) (DialogResult, error) {
	script := fmt.Sprintf(
		`Add-Type -AssemblyName System.Windows.Forms; $d = New-Object System.Windows.Forms.OpenFileDialog; $d.Title = '%s'; $d.InitialDirectory = '%s'; $d.Filter = '%s'; if ($d.ShowDialog() -eq [System.Windows.Forms.DialogResult]::OK) { [Console]::Out.Write($d.FileName) }`,
		escapePowerShellSingleQuoted(opts.Title),
		escapePowerShellSingleQuoted(opts.DefaultDir),
		escapePowerShellSingleQuoted(windowsFilterString(opts.Extensions)),
	)
	return runPowerShellDialog(ctx, script)
}

func pickSaveFileWindows(ctx context.Context, opts SaveDialogOptions) (DialogResult, error) {
	script := fmt.Sprintf(
		`Add-Type -AssemblyName System.Windows.Forms; $d = New-Object System.Windows.Forms.SaveFileDialog; $d.Title = '%s'; $d.InitialDirectory = '%s'; $d.FileName = '%s'; $d.Filter = '%s'; if ($d.ShowDialog() -eq [System.Windows.Forms.DialogResult]::OK) { [Console]::Out.Write($d.FileName) }`,
		escapePowerShellSingleQuoted(opts.Title),
		escapePowerShellSingleQuoted(opts.DefaultDir),
		escapePowerShellSingleQuoted(opts.DefaultName),
		escapePowerShellSingleQuoted(windowsFilterString(opts.Extensions)),
	)
	return runPowerShellDialog(ctx, script)
}

func pickDirectoryLinux(ctx context.Context, opts PickDirectoryOptions) (DialogResult, error) {
	if zenity, err := exec.LookPath("zenity"); err == nil {
		args := []string{"--file-selection", "--directory"}
		if opts.Title != "" {
			args = append(args, "--title="+opts.Title)
		}
		if opts.DefaultDir != "" {
			args = append(args, "--filename="+opts.DefaultDir+string(filepath.Separator))
		}
		return runLinuxDialog(ctx, zenity, args)
	}
	if kdialog, err := exec.LookPath("kdialog"); err == nil {
		start := opts.DefaultDir
		if start == "" {
			start = "."
		}
		args := []string{"--getexistingdirectory", start}
		if opts.Title != "" {
			args = append(args, "--title", opts.Title)
		}
		return runLinuxDialog(ctx, kdialog, args)
	}
	return DialogResult{}, fmt.Errorf("native folder picker dialog requires zenity or kdialog on Linux")
}

func pickDirectoryWindows(ctx context.Context, opts PickDirectoryOptions) (DialogResult, error) {
	script := fmt.Sprintf(
		`Add-Type -AssemblyName System.Windows.Forms; $d = New-Object System.Windows.Forms.FolderBrowserDialog; $d.Description = '%s'; $d.SelectedPath = '%s'; if ($d.ShowDialog() -eq [System.Windows.Forms.DialogResult]::OK) { [Console]::Out.Write($d.SelectedPath) }`,
		escapePowerShellSingleQuoted(opts.Title),
		escapePowerShellSingleQuoted(opts.DefaultDir),
	)
	return runPowerShellDialog(ctx, script)
}

func runPowerShellDialog(ctx context.Context, script string) (DialogResult, error) {
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-STA", "-Command", script)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return DialogResult{}, fmt.Errorf("native Windows file dialog failed: %s", strings.TrimSpace(stderr.String()))
	}
	chosen := strings.TrimSpace(stdout.String())
	if chosen == "" {
		return DialogResult{Cancelled: true}, nil
	}
	return DialogResult{Path: filepath.Clean(chosen)}, nil
}
