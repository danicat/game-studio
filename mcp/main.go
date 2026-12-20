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
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/danicat/game-studio/mcp/playtest"
	"github.com/danicat/mcp-app-kit/auth"
	"github.com/danicat/mcp-app-kit/stdio"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func defaultPluginDataDir() string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".gemini", "antigravity", "plugin_data", "game-studio")
}

func printSetupUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: game-studio-mcp setup auth [--data-dir <dir>] [--path | --check | --init | --enterprise <project> [--location <loc>]]")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Configure AI credentials stored in ${PLUGIN_DATA}/.env without placing secrets in chat or command history.")
}

func extractDataDirFlag(args []string) (flagVal string, remaining []string, err error) {
	remaining = make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			remaining = append(remaining, args[i:]...)
			break
		}
		switch {
		case arg == "--data-dir" || arg == "-data-dir":
			if i+1 >= len(args) {
				return "", nil, errors.New("--data-dir requires a path value")
			}
			i++
			flagVal = strings.TrimSpace(args[i])
		case strings.HasPrefix(arg, "--data-dir=") || strings.HasPrefix(arg, "-data-dir="):
			_, raw, _ := strings.Cut(arg, "=")
			flagVal = strings.TrimSpace(raw)
		default:
			remaining = append(remaining, arg)
		}
	}
	return flagVal, remaining, nil
}

func runSetupAuth(ctx context.Context, args []string) int {
	flagDataDir, remaining, err := extractDataDirFlag(args)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 2
	}

	resolvedDataDir, err := stdio.ResolveDataDir(flagDataDir, os.Getenv("PLUGIN_DATA"))
	if err != nil {
		if errors.Is(err, stdio.ErrUnexpandedPlaceholder) {
			resolvedDataDir = ""
		} else {
			_, _ = fmt.Fprintf(os.Stderr, "error: %v\n", err)
			return 1
		}
	}
	if resolvedDataDir == "" {
		resolvedDataDir = defaultPluginDataDir()
	}
	if resolvedDataDir == "" {
		_, _ = fmt.Fprintln(os.Stderr, "error: could not resolve plugin data directory; pass --data-dir")
		return 1
	}

	authStore, err := playtest.NewAuthStore(resolvedDataDir)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}

	if err := auth.RunSetupCLI(ctx, remaining, auth.SetupCLIConfig{
		PluginName: "game-studio",
		Store:      authStore,
		Stdout:     os.Stdout,
		Stderr:     os.Stderr,
	}); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		_, _ = fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

func main() {
	ctx, cancel := stdio.SignalContext(context.Background())
	defer cancel()

	if len(os.Args) >= 2 && os.Args[1] == "setup" {
		if len(os.Args) >= 3 && os.Args[2] == "auth" {
			os.Exit(runSetupAuth(ctx, os.Args[3:]))
		}
		if len(os.Args) == 2 || os.Args[2] == "-h" || os.Args[2] == "--help" || os.Args[2] == "help" {
			printSetupUsage(os.Stdout)
			os.Exit(0)
		}
		_, _ = fmt.Fprintf(os.Stderr, "unknown setup subcommand %q\n\n", os.Args[2])
		printSetupUsage(os.Stderr)
		os.Exit(2)
	}

	rt, err := stdio.Parse(stdio.Config{
		Name:    "game-studio",
		Version: version,
	})
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "game-studio: %v\n", err)
		os.Exit(1)
	}
	if rt.VersionOnly {
		os.Exit(0)
	}

	resolvedDataDir := rt.DataDir
	if resolvedDataDir == "" {
		resolvedDataDir = defaultPluginDataDir()
	}

	if slices.Contains(rt.RemainingArgs, "--setup-check") || slices.Contains(rt.RemainingArgs, "-setup-check") {
		os.Exit(runSetupAuth(ctx, []string{"--data-dir", resolvedDataDir, "--check"}))
	}

	authStore, err := playtest.NewAuthStore(resolvedDataDir)
	if err != nil {
		rt.Logger.Error("initialize auth store failed", "err", err)
		os.Exit(1)
	}

	playtestSvc, err := playtest.NewService(playtest.Config{
		DataDir:             resolvedDataDir,
		AppHTMLOverridePath: os.Getenv("AGY_PLAYTEST_APP_HTML"),
		AuthStore:           authStore,
	})
	if err != nil {
		rt.Logger.Error("initialize playtest service failed", "err", err)
		os.Exit(1)
	}
	defer func() {
		_ = playtestSvc.Close()
	}()

	server := NewServer(playtestSvc)
	if err := server.Run(ctx, &mcp.StdioTransport{MaxLineLength: -1}); err != nil && !errors.Is(err, context.Canceled) {
		rt.Logger.Error("game-studio mcp server failed", "err", err)
		os.Exit(1)
	}
}
