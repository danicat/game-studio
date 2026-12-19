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
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/danicat/game-studio/mcp/media"
	"github.com/danicat/game-studio/mcp/playtest"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func defaultPluginDataDir() string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".gemini", "antigravity", "plugin_data", "game-studio")
}

func resolvePluginDataDir(flagVal string) string {
	resolved := strings.TrimSpace(flagVal)
	if media.IsUnsetValue(resolved) {
		resolved = strings.TrimSpace(os.Getenv("PLUGIN_DATA"))
	}
	if media.IsUnsetValue(resolved) {
		resolved = defaultPluginDataDir()
	}
	return resolved
}

func main() {
	if len(os.Args) >= 2 && os.Args[1] == "setup" {
		if len(os.Args) >= 3 && os.Args[2] == "auth" {
			os.Exit(runSetupAuth(os.Args[3:]))
		}
		if len(os.Args) == 2 || os.Args[2] == "-h" || os.Args[2] == "--help" || os.Args[2] == "help" {
			printSetupUsage(os.Stdout)
			os.Exit(0)
		}
		_, _ = fmt.Fprintf(os.Stderr, "unknown setup subcommand %q\n\n", os.Args[2])
		printSetupUsage(os.Stderr)
		os.Exit(2)
	}

	dataDir := flag.String("data-dir", "", "Persistent plugin data directory for Playtest preferences, .env, WASM cache, and captures")
	setupCheck := flag.Bool("setup-check", false, "Print secret-free AI credential and Go toolchain status and exit")
	flag.Parse()

	resolvedDataDir := resolvePluginDataDir(*dataDir)

	if *setupCheck {
		os.Exit(runSetupAuth([]string{"--data-dir", resolvedDataDir, "--check"}))
	}

	playtestSvc, err := playtest.NewService(playtest.Config{
		DataDir:             resolvedDataDir,
		AppHTMLOverridePath: os.Getenv("AGY_PLAYTEST_APP_HTML"),
		SettingsInspector:   inspectAppSettings,
	})
	if err != nil {
		log.Fatalf("initialize playtest service: %v", err)
	}
	defer func() {
		_ = playtestSvc.Close()
	}()

	server := NewServer(playtestSvc)
	if err := server.Run(context.Background(), &mcp.StdioTransport{MaxLineLength: -1}); err != nil {
		log.Fatalf("game-studio mcp server failed: %v", err)
	}
}
