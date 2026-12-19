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
	"strings"

	"github.com/danicat/game-studio/mcp/media"
	"golang.org/x/term"
)

type setupAuthDeps struct {
	stdinFd      int
	stdout       io.Writer
	stderr       io.Writer
	isTerminal   func(fd int) bool
	readPassword func(fd int) ([]byte, error)
}

func defaultSetupAuthDeps() setupAuthDeps {
	return setupAuthDeps{
		stdinFd:      int(os.Stdin.Fd()),
		stdout:       os.Stdout,
		stderr:       os.Stderr,
		isTerminal:   term.IsTerminal,
		readPassword: term.ReadPassword,
	}
}

func printSetupUsage(w io.Writer) {
	_, _ = fmt.Fprintln(w, "Usage: game-studio-mcp setup auth [flags]")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Configure AI credentials stored in ${PLUGIN_DATA}/.env without placing secrets in chat or command history.")
	_, _ = fmt.Fprintln(w, "")
	_, _ = fmt.Fprintln(w, "Flags:")
	_, _ = fmt.Fprintln(w, "  --data-dir <dir>         Plugin data directory (default: $PLUGIN_DATA or ~/.gemini/antigravity/plugin_data/game-studio)")
	_, _ = fmt.Fprintln(w, "  --path                   Print the resolved .env file path and exit")
	_, _ = fmt.Fprintln(w, "  --check                  Print secret-free AI auth and Go toolchain status (exits 0 if configured, 1 otherwise)")
	_, _ = fmt.Fprintln(w, "  --init                   Create a commented .env template (mode 0600) if missing")
	_, _ = fmt.Fprintln(w, "  --enterprise <project>   Configure Vertex AI / Gemini Enterprise with the given GCP project ID")
	_, _ = fmt.Fprintln(w, "  --location <loc>         Vertex AI location for --enterprise (default: global)")
	_, _ = fmt.Fprintln(w, "  --set-secret <KEY>       Read a secret from an interactive TTY without echo and upsert it into .env")
}

func runSetupAuth(args []string) int {
	return runSetupAuthWithDeps(args, defaultSetupAuthDeps())
}

func runSetupAuthWithDeps(args []string, deps setupAuthDeps) int {
	defaultDir := strings.TrimSpace(os.Getenv("PLUGIN_DATA"))
	if media.IsUnsetValue(defaultDir) {
		defaultDir = defaultPluginDataDir()
	}

	fs := flag.NewFlagSet("setup auth", flag.ContinueOnError)
	fs.SetOutput(deps.stderr)
	fs.Usage = func() {
		printSetupUsage(deps.stderr)
	}

	dataDir := fs.String("data-dir", defaultDir, "Plugin data directory")
	showPath := fs.Bool("path", false, "Print resolved .env path and exit")
	checkStatus := fs.Bool("check", false, "Print secret-free AI auth and Go toolchain status")
	initTemplate := fs.Bool("init", false, "Create a mode 0600 .env template if missing")
	enterpriseProject := fs.String("enterprise", "", "Configure Vertex AI / Gemini Enterprise with GCP project ID")
	location := fs.String("location", "global", "Vertex AI location for --enterprise")
	setSecretKey := fs.String("set-secret", "", "Read a secret from an interactive TTY and upsert it into .env")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	actions := 0
	if *showPath {
		actions++
	}
	if *checkStatus {
		actions++
	}
	if *initTemplate {
		actions++
	}
	if strings.TrimSpace(*enterpriseProject) != "" {
		actions++
	}
	if strings.TrimSpace(*setSecretKey) != "" {
		actions++
	}
	if actions == 0 {
		printSetupUsage(deps.stderr)
		return 2
	}
	if actions > 1 {
		_, _ = fmt.Fprintln(deps.stderr, "error: specify only one action flag (--path, --check, --init, --enterprise, or --set-secret)")
		return 2
	}

	resolvedDataDir := strings.TrimSpace(*dataDir)
	if media.IsUnsetValue(resolvedDataDir) {
		resolvedDataDir = defaultPluginDataDir()
	}
	envPath := media.EnvFilePath(resolvedDataDir)
	if envPath == "" {
		_, _ = fmt.Fprintln(deps.stderr, "error: could not resolve plugin data directory; pass --data-dir")
		return 1
	}

	if *showPath {
		_, _ = fmt.Fprintln(deps.stdout, envPath)
		return 0
	}

	if *initTemplate {
		created, err := media.EnsureEnvTemplate(envPath)
		if err != nil {
			_, _ = fmt.Fprintf(deps.stderr, "error: %v\n", err)
			return 1
		}
		if created {
			_, _ = fmt.Fprintf(deps.stdout, "Created %s\n", envPath)
		} else {
			_, _ = fmt.Fprintf(deps.stdout, "Exists %s\n", envPath)
		}
		return 0
	}

	if project := strings.TrimSpace(*enterpriseProject); project != "" {
		loc := strings.TrimSpace(*location)
		if loc == "" {
			loc = "global"
		}
		if err := media.WriteEnterpriseEnv(envPath, project, loc); err != nil {
			_, _ = fmt.Fprintf(deps.stderr, "error: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintf(deps.stdout, "Configured Vertex AI / Gemini Enterprise (project=%s, location=%s) in %s\n", project, loc, envPath)
		return 0
	}

	if key := strings.TrimSpace(*setSecretKey); key != "" {
		if !deps.isTerminal(deps.stdinFd) {
			_, _ = fmt.Fprintln(deps.stderr, "error: --set-secret requires an interactive terminal (TTY) so secrets are never passed via pipes or command history")
			return 2
		}
		_, _ = fmt.Fprintf(deps.stderr, "Enter %s: ", key)
		raw, err := deps.readPassword(deps.stdinFd)
		_, _ = fmt.Fprintln(deps.stderr)
		if err != nil {
			for i := range raw {
				raw[i] = 0
			}
			_, _ = fmt.Fprintf(deps.stderr, "error: read secret %s: %v\n", key, err)
			return 1
		}
		val := strings.TrimSpace(string(raw))
		for i := range raw {
			raw[i] = 0
		}
		if val == "" {
			_, _ = fmt.Fprintf(deps.stderr, "error: secret value for %s cannot be blank\n", key)
			return 1
		}
		if err := media.UpsertEnvSecret(envPath, key, val); err != nil {
			_, _ = fmt.Fprintf(deps.stderr, "error: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintf(deps.stdout, "Saved %s to %s\n", key, envPath)
		return 0
	}

	// --check
	st := inspectAppSettings(context.Background(), envPath)
	projectVal := st.Auth.Project
	if projectVal == "" {
		projectVal = "(none)"
	}
	locationVal := st.Auth.Location
	if locationVal == "" {
		locationVal = "(none)"
	}
	statusVal := "Not configured"
	if st.Auth.Configured {
		statusVal = "Configured"
	}
	_, _ = fmt.Fprintf(deps.stdout, "Backend:      %s\n", st.Auth.Backend)
	_, _ = fmt.Fprintf(deps.stdout, "Status:       %s\n", statusVal)
	_, _ = fmt.Fprintf(deps.stdout, "Source:       %s\n", st.Auth.Source)
	_, _ = fmt.Fprintf(deps.stdout, "Project:      %s\n", projectVal)
	_, _ = fmt.Fprintf(deps.stdout, "Location:     %s\n", locationVal)
	_, _ = fmt.Fprintf(deps.stdout, "Env File:     %s (exists: %v)\n", st.EnvPath, st.EnvExists)
	_, _ = fmt.Fprintf(deps.stdout, "Detail:       %s\n", st.Auth.Detail)
	_, _ = fmt.Fprintf(deps.stdout, "Go Compiler:  %s (wasm ready: %v)\n", st.GoToolchain, st.WasmReady)
	if !st.Auth.Configured {
		return 1
	}
	return 0
}
