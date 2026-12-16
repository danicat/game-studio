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

	"github.com/danicat/agy-game-studio/mcp/media"
	"github.com/danicat/agy-game-studio/mcp/playtest"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func defaultPluginDataDir() string {
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return filepath.Join(home, ".gemini", "antigravity", "plugin_data", "agy-game-studio")
}

func main() {
	dataDir := flag.String("data-dir", "", "Persistent plugin data directory for Playtest preferences, .env, WASM cache, and captures")
	setupCheck := flag.Bool("setup-check", false, "Print secret-free Layer 1 AI credential and Go toolchain status and exit")
	flag.Parse()

	resolvedDataDir := strings.TrimSpace(*dataDir)
	if resolvedDataDir == "" {
		resolvedDataDir = defaultPluginDataDir()
	}

	if *setupCheck {
		st := inspectEnvStatus(context.Background(), media.EnvFilePath(resolvedDataDir))
		fmt.Printf("AI Backend:   %s\n", st.GenAIBackend)
		fmt.Printf("Status:       %s\n", st.GenAIMode)
		fmt.Printf("Source:       %s\n", st.GenAISource)
		fmt.Printf("Env File:     %s (exists: %v)\n", st.GenAIEnvPath, st.GenAIEnvExists)
		fmt.Printf("Detail:       %s\n", st.GenAIDetail)
		fmt.Printf("Go Compiler:  %s (wasm ready: %v)\n", st.GoToolchain, st.WasmReady)
		if !st.GenAIConfigured {
			os.Exit(1)
		}
		return
	}

	playtestSvc, err := playtest.NewService(playtest.Config{
		DataDir:             resolvedDataDir,
		AppHTMLOverridePath: os.Getenv("AGY_PLAYTEST_APP_HTML"),
		EnvInspector:        inspectEnvStatus,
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
