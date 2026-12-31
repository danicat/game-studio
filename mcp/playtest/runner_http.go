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
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/danicat/game-studio/mcp/pathjail"
	"github.com/danicat/mcp-app-kit/pathguard"
)

const runnerCSPHeader = "default-src 'self' 'unsafe-inline' 'wasm-unsafe-eval' data: blob:; img-src 'self' data: blob:; media-src 'self' data: blob:; connect-src 'self';"

const (
	runnerCfgPlaceholder      = "__RUNNER_CFG_JSON__"
	runnerWasmExecPlaceholder = "<!-- __WASM_EXEC_SCRIPT__ -->"
)

func (s *Service) httpHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/playtest/runner", s.handleRunnerHTML)
	mux.HandleFunc("/playtest/headless", s.handleHeadlessHostHTML)
	mux.HandleFunc("/playtest/wasm", s.handleWasmBinary)
	mux.HandleFunc("/playtest/fs", s.handlePlaytestFS)
	mux.HandleFunc("/playtest/captures", s.handleCaptureUpload)
	mux.HandleFunc("/playtest/session/register", s.handleSessionRegister)
	mux.HandleFunc("/playtest/session/unregister", s.handleSessionUnregister)
	mux.HandleFunc("/playtest/session/poll", s.handleSessionPoll)
	mux.HandleFunc("/playtest/session/reply", s.handleSessionReply)
	mux.HandleFunc("/playtest/sprite-image", s.handleSpriteImage)
	mux.HandleFunc("/playtest/sprite-import", s.handleSpriteImport)
	mux.HandleFunc("/playtest/ref-template", s.handleRefTemplate)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.isAllowedLoopbackHost(r.Host) {
			s.logError("http", "403 Forbidden: invalid Host header host=%q method=%s path=%s", r.Host, r.Method, r.URL.Path)
			writeJSONError(w, http.StatusForbidden, "Forbidden: invalid Host header")
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *Service) isAllowedLoopbackHost(host string) bool {
	trimmed := strings.TrimSpace(host)
	if trimmed == "" {
		return false
	}
	if s.listenHost != "" && strings.EqualFold(trimmed, s.listenHost) {
		return true
	}
	h, port, err := net.SplitHostPort(trimmed)
	if err != nil {
		if strings.Contains(trimmed, ":") {
			return false
		}
		h = trimmed
		port = ""
	} else if port != "" {
		if _, pErr := strconv.Atoi(port); pErr != nil {
			return false
		}
		if s.listenHost != "" {
			if _, listenPort, lErr := net.SplitHostPort(s.listenHost); lErr == nil && port != listenPort {
				return false
			}
		}
	}
	lower := strings.ToLower(h)
	return lower == "127.0.0.1" || lower == "localhost"
}

// extractPlaytestToken extracts the per-process loopback secret from Authorization: Bearer <token>
// (used by @danicat/mcp-app-kit-ui/loopback fetchLoopback) or falls back to X-Playtest-Token.
func extractPlaytestToken(r *http.Request) string {
	if authHeader := strings.TrimSpace(r.Header.Get("Authorization")); authHeader != "" {
		if len(authHeader) >= 7 && strings.EqualFold(authHeader[:7], "Bearer ") {
			if tok := strings.TrimSpace(authHeader[7:]); tok != "" {
				return tok
			}
		}
	}
	return strings.TrimSpace(r.Header.Get("X-Playtest-Token"))
}

// setLoopbackCORSHeaders attaches permissive stateless CORS and Private Network Access headers
// for the local IDE loopback bridge (127.0.0.1-only, Host-checked, zero cookies/credentials,
// token-gated via Authorization: Bearer or X-Playtest-Token).
func setLoopbackCORSHeaders(w http.ResponseWriter, r *http.Request, methods string) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", methods)
	allowHeaders := "Authorization, Content-Type, X-Playtest-Token, Cache-Control, Pragma"
	if r != nil && r.Method == http.MethodOptions {
		if reqHeaders := strings.TrimSpace(r.Header.Get("Access-Control-Request-Headers")); reqHeaders != "" {
			seen := map[string]struct{}{
				"authorization":    {},
				"content-type":     {},
				"x-playtest-token": {},
				"cache-control":    {},
				"pragma":           {},
			}
			var extras []string
			for _, raw := range strings.Split(reqHeaders, ",") {
				h := strings.TrimSpace(raw)
				if h == "" || strings.ContainsAny(h, "\r\n") {
					continue
				}
				key := strings.ToLower(h)
				if _, ok := seen[key]; !ok {
					seen[key] = struct{}{}
					extras = append(extras, h)
				}
			}
			if len(extras) > 0 {
				allowHeaders += ", " + strings.Join(extras, ", ")
			}
		}
	}
	w.Header().Set("Access-Control-Allow-Headers", allowHeaders)
	w.Header().Set("Access-Control-Allow-Private-Network", "true")
	w.Header().Set("Cache-Control", "no-store")
}

func (s *Service) handleRefTemplate(w http.ResponseWriter, r *http.Request) {
	setLoopbackCORSHeaders(w, r, "GET, OPTIONS")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	provided := extractPlaytestToken(r)
	if !s.hasValidToken(provided) {
		s.logError("ref-template", "403 Forbidden: invalid or missing loopback token host=%q method=%s path=%s", r.Host, r.Method, r.URL.Path)
		writeJSONError(w, http.StatusForbidden, "Forbidden: invalid template token")
		return
	}
	raw := CharacterReferenceTemplatePNG()
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Disposition", `inline; filename="character_reference_template.png"`)
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(raw)
	}
}

func (s *Service) handleSpriteImage(w http.ResponseWriter, r *http.Request) {
	setLoopbackCORSHeaders(w, r, "GET, OPTIONS")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	provided := extractPlaytestToken(r)
	if !s.hasValidToken(provided) {
		s.logError("sprite-image", "403 Forbidden: invalid or missing loopback token host=%q method=%s path=%s", r.Host, r.Method, r.URL.Path)
		writeJSONError(w, http.StatusForbidden, "Forbidden: invalid sprite token")
		return
	}
	q := r.URL.Query()
	rawWS := strings.TrimSpace(q.Get("workspace"))
	rawScratch := strings.TrimSpace(q.Get("scratchSessionId"))
	if rawWS == "" && rawScratch == "" {
		writeJSONError(w, http.StatusBadRequest, "Missing workspace or scratchSessionId query parameter")
		return
	}
	rawPath := strings.TrimSpace(q.Get("path"))
	if rawPath == "" {
		writeJSONError(w, http.StatusBadRequest, "Missing path query parameter")
		return
	}

	var safePath string
	if rawScratch != "" {
		if s.scratchStore == nil {
			writeJSONError(w, http.StatusInternalServerError, "Scratch store is not initialized")
			return
		}
		if err := s.scratchStore.ValidateSessionID(rawScratch); err != nil {
			s.logError("sprite-image", "403 Forbidden: invalid scratchSessionId host=%q method=%s path=%s reason=%v", r.Host, r.Method, r.URL.Path, err)
			writeJSONError(w, http.StatusForbidden, err.Error())
			return
		}
		scratchDir := filepath.Join(s.scratchStore.BaseDir(), rawScratch)
		targetPath := rawPath
		if !filepath.IsAbs(targetPath) &&
			!strings.HasPrefix(targetPath, "file://") &&
			targetPath != "~" &&
			!strings.HasPrefix(targetPath, "~/") &&
			!strings.HasPrefix(targetPath, "~\\") {
			targetPath = filepath.Join(scratchDir, filepath.FromSlash(targetPath))
		}
		var err error
		safePath, err = pathjail.ValidateSubpath(scratchDir, targetPath, s.dataDir)
		if err != nil {
			s.logError("sprite-image", "403 Forbidden: scratch path rejected host=%q method=%s path=%s reason=%v", r.Host, r.Method, r.URL.Path, err)
			writeJSONError(w, http.StatusForbidden, err.Error())
			return
		}
	} else {
		ws, err := s.ValidateWorkspacePath(rawWS)
		if err != nil {
			s.logError("sprite-image", "403 Forbidden: workspace rejected host=%q method=%s path=%s reason=%v", r.Host, r.Method, r.URL.Path, err)
			writeJSONError(w, http.StatusForbidden, err.Error())
			return
		}
		targetPath := rawPath
		if !filepath.IsAbs(targetPath) &&
			!strings.HasPrefix(targetPath, "file://") &&
			targetPath != "~" &&
			!strings.HasPrefix(targetPath, "~/") &&
			!strings.HasPrefix(targetPath, "~\\") {
			targetPath = filepath.Join(ws, filepath.FromSlash(targetPath))
		}
		safePath, err = pathjail.ValidateSubpathAny(targetPath, ws, s.dataDir)
		if err != nil {
			s.logError("sprite-image", "403 Forbidden: path rejected host=%q method=%s path=%s reason=%v", r.Host, r.Method, r.URL.Path, err)
			writeJSONError(w, http.StatusForbidden, err.Error())
			return
		}
	}
	ext := strings.ToLower(filepath.Ext(safePath))
	var ct string
	var maxBytes int64 = 32 * 1024 * 1024
	switch ext {
	case ".png":
		ct = "image/png"
	case ".jpg", ".jpeg":
		ct = "image/jpeg"
	case ".webp":
		ct = "image/webp"
	case ".gif":
		ct = "image/gif"
	case ".svg":
		ct = "image/svg+xml"
	case ".mp4", ".m4v":
		ct = "video/mp4"
		maxBytes = 128 * 1024 * 1024
	case ".mov":
		ct = "video/quicktime"
		maxBytes = 128 * 1024 * 1024
	case ".webm":
		ct = "video/webm"
		maxBytes = 128 * 1024 * 1024
	case ".aseprite":
		ct = "application/octet-stream"
		maxBytes = 64 * 1024 * 1024
	default:
		writeJSONError(w, http.StatusBadRequest, "Unsupported media file extension")
		return
	}
	info, err := os.Stat(safePath)
	if err != nil || info.IsDir() {
		writeJSONError(w, http.StatusNotFound, "Sprite asset not found")
		return
	}
	if info.Size() > maxBytes {
		writeJSONError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("Sprite asset exceeds %d MiB limit", maxBytes/(1024*1024)))
		return
	}
	raw, err := os.ReadFile(safePath)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("read sprite asset: %v", err))
		return
	}
	w.Header().Set("Content-Type", ct)
	http.ServeContent(w, r, filepath.Base(safePath), time.Time{}, bytes.NewReader(raw))
}

// handleSpriteImport streams an imported reference image or motion video directly from the browser
// file picker (<input type="file"> or drag-and-drop) into <checkout>/assets/raw/<character>/ with
// zero osascript subprocess lag.
func (s *Service) handleSpriteImport(w http.ResponseWriter, r *http.Request) {
	setLoopbackCORSHeaders(w, r, "POST, OPTIONS")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	provided := extractPlaytestToken(r)
	if !s.hasValidToken(provided) {
		s.logError("sprite-import", "403 Forbidden: invalid or missing loopback token host=%q method=%s path=%s", r.Host, r.Method, r.URL.Path)
		writeJSONError(w, http.StatusForbidden, "Forbidden: invalid sprite import token")
		return
	}
	q := r.URL.Query()
	rawWS := strings.TrimSpace(q.Get("workspace"))
	rawScratch := strings.TrimSpace(q.Get("scratchSessionId"))
	if rawWS == "" && rawScratch == "" {
		writeJSONError(w, http.StatusBadRequest, "Missing workspace or scratchSessionId query parameter")
		return
	}
	var (
		safeRoot  string
		scratchID string
		isScratch bool
	)
	if rawScratch != "" {
		if s.scratchStore == nil {
			writeJSONError(w, http.StatusInternalServerError, "Scratch store is not initialized")
			return
		}
		if err := s.scratchStore.ValidateSessionID(rawScratch); err != nil {
			s.logError("sprite-import", "403 Forbidden: invalid scratchSessionId host=%q method=%s path=%s reason=%v", r.Host, r.Method, r.URL.Path, err)
			writeJSONError(w, http.StatusForbidden, err.Error())
			return
		}
		sid, dir, err := s.ResolveScratchDir(rawScratch)
		if err != nil {
			s.logError("sprite-import", "403 Forbidden: scratch session rejected host=%q method=%s path=%s reason=%v", r.Host, r.Method, r.URL.Path, err)
			writeJSONError(w, http.StatusForbidden, err.Error())
			return
		}
		safeRoot = dir
		scratchID = sid
		isScratch = true
	} else {
		var err error
		safeRoot, err = s.ValidateWorkspacePath(rawWS)
		if err != nil {
			s.logError("sprite-import", "403 Forbidden: workspace rejected host=%q method=%s path=%s reason=%v", r.Host, r.Method, r.URL.Path, err)
			writeJSONError(w, http.StatusForbidden, err.Error())
			return
		}
	}
	kind := strings.ToLower(strings.TrimSpace(q.Get("kind")))
	rawName := strings.TrimSpace(q.Get("filename"))
	ext := strings.ToLower(filepath.Ext(rawName))
	var maxBytes int64
	switch kind {
	case "image":
		switch ext {
		case ".png", ".jpg", ".jpeg", ".webp":
		default:
			writeJSONError(w, http.StatusBadRequest, "Unsupported image extension (expected .png, .jpg, .jpeg, or .webp)")
			return
		}
		maxBytes = 32 * 1024 * 1024
	case "video":
		switch ext {
		case ".mp4", ".mov", ".m4v", ".webm":
		default:
			writeJSONError(w, http.StatusBadRequest, "Unsupported video extension (expected .mp4, .mov, .m4v, or .webm)")
			return
		}
		maxBytes = 128 * 1024 * 1024
	default:
		writeJSONError(w, http.StatusBadRequest, "Invalid import kind (expected image or video)")
		return
	}

	charSlug := SanitizeCharacterSlug(q.Get("character"), "hero")
	dstDir := filepath.Join(safeRoot, "assets", "raw", charSlug)
	var dstName string
	if kind == "image" {
		dstName = fmt.Sprintf("%s_reference_import%s", charSlug, ext)
	} else {
		actionSlug := SanitizeCharacterSlug(q.Get("action"), "idle")
		dstName = fmt.Sprintf("%s_%s_video%s", charSlug, actionSlug, ext)
	}
	dstPath := filepath.Join(dstDir, dstName)
	safeDst, err := pathjail.ValidateSubpath(safeRoot, dstPath, s.dataDir)
	if err != nil {
		s.logError("sprite-import", "403 Forbidden: target path rejected host=%q method=%s path=%s reason=%v", r.Host, r.Method, r.URL.Path, err)
		writeJSONError(w, http.StatusForbidden, err.Error())
		return
	}

	data, err := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("read import payload: %v", err))
		return
	}
	if int64(len(data)) > maxBytes {
		writeJSONError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("Imported file exceeds %d MiB limit", maxBytes/(1024*1024)))
		return
	}
	if len(data) == 0 {
		writeJSONError(w, http.StatusBadRequest, "Empty import payload")
		return
	}

	if err := pathguard.WriteFileAtomic(safeDst, data, 0o644); err != nil {
		writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("commit imported file: %v", err))
		return
	}

	respPayload := map[string]string{
		"path":     safeDst,
		"filename": filepath.Base(safeDst),
	}
	if isScratch {
		respPayload["url"] = s.SpriteScratchImageURL(scratchID, safeDst)
		respPayload["scratchSessionId"] = scratchID
	} else {
		respPayload["url"] = s.SpriteImageURL(safeRoot, safeDst)
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(respPayload)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

func (s *Service) hasValidToken(provided string) bool {
	return provided != "" && subtle.ConstantTimeCompare([]byte(provided), []byte(s.token)) == 1
}

func (s *Service) handleCaptureUpload(w http.ResponseWriter, r *http.Request) {
	setLoopbackCORSHeaders(w, r, "POST, OPTIONS")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		s.logError("capture-upload", "method not allowed: %s", r.Method)
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	provided := extractPlaytestToken(r)
	if !s.hasValidToken(provided) {
		s.logError("capture-upload", "403 Forbidden: invalid or missing loopback token host=%q method=%s path=%s", r.Host, r.Method, r.URL.Path)
		writeJSONError(w, http.StatusForbidden, "Forbidden: invalid capture upload token")
		return
	}

	rawBody, err := io.ReadAll(io.LimitReader(r.Body, maxCaptureBytes+1))
	if err != nil {
		s.logError("capture-upload", "failed reading request body: %v", err)
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("read capture upload body: %v", err))
		return
	}
	if len(rawBody) > maxCaptureBytes {
		s.logError("capture-upload", "capture payload exceeded %d byte limit", maxCaptureBytes)
		writeJSONError(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("capture payload exceeds %d byte limit", maxCaptureBytes))
		return
	}

	q := r.URL.Query()
	filename := strings.TrimSpace(q.Get("filename"))
	mimeType := mimeForFilename(filename)
	if ct := strings.TrimSpace(r.Header.Get("Content-Type")); ct != "" {
		if mediaType, _, parseErr := mime.ParseMediaType(ct); parseErr == nil {
			switch mediaType {
			case "video/mp4", "image/png", "image/gif", "image/webp", "image/jpeg":
				mimeType = mediaType
			}
		}
	}

	out, err := s.SaveCaptureBytes(filename, mimeType, rawBody)
	if err != nil {
		s.logError("capture-upload", "SaveCaptureBytes(filename=%q, mime=%q, bytes=%d) failed: %v", filename, mimeType, len(rawBody), err)
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(out)
}

func (s *Service) authorizeRunnerRequest(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return false
	}
	provided := extractPlaytestToken(r)
	if provided == "" {
		provided = r.URL.Query().Get("token")
	}
	if !s.hasValidToken(provided) {
		s.logError("runner", "403 Forbidden: invalid or missing runner token host=%q method=%s path=%s", r.Host, r.Method, r.URL.Path)
		http.Error(w, "Forbidden: invalid runner token", http.StatusForbidden)
		return false
	}
	return true
}

func (s *Service) authorizeWasmRequest(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return false
	}
	provided := extractPlaytestToken(r)
	if !s.hasValidToken(provided) {
		s.logError("wasm", "403 Forbidden: invalid or missing loopback token host=%q method=%s path=%s", r.Host, r.Method, r.URL.Path)
		http.Error(w, "Forbidden: invalid wasm token", http.StatusForbidden)
		return false
	}
	return true
}

func (s *Service) handleRunnerHTML(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeRunnerRequest(w, r) {
		return
	}

	q := r.URL.Query()
	buildID := strings.TrimSpace(q.Get("buildId"))
	demoParam := strings.TrimSpace(strings.ToLower(q.Get("demo")))
	demoMode := demoParam == "1" || demoParam == "true"

	runnerID, err := strconv.Atoi(strings.TrimSpace(q.Get("runnerId")))
	if err != nil || runnerID < 1 {
		runnerID = 1
	}

	mutedParam := strings.TrimSpace(strings.ToLower(q.Get("muted")))
	initialMuted := mutedParam == "1" || mutedParam == "true"

	pausedParam := strings.TrimSpace(strings.ToLower(q.Get("paused")))
	initialPaused := pausedParam == "1" || pausedParam == "true"

	pacingMode := strings.TrimSpace(strings.ToLower(q.Get("pacingMode")))
	if pacingMode != "headless" && pacingMode != "copilot" {
		pacingMode = "copilot"
	}

	pace := 1.0
	if rawPace := strings.TrimSpace(q.Get("pace")); rawPace != "" {
		if parsedPace, parseErr := strconv.ParseFloat(rawPace, 64); parseErr == nil && parsedPace >= 0.1 && parsedPace <= 4.0 {
			pace = parsedPace
		}
	}

	captureIntervalMs, err := strconv.Atoi(strings.TrimSpace(q.Get("captureIntervalMs")))
	if err != nil || captureIntervalMs < 1 {
		captureIntervalMs = 16
	}

	dvrDurationSec := DefaultDvrDurationSec
	if rawDvr := strings.TrimSpace(q.Get("dvrDurationSec")); rawDvr != "" {
		if parsed, parseErr := strconv.Atoi(rawDvr); parseErr == nil {
			dvrDurationSec = ClampDvrDurationSec(parsed)
		}
	}

	var wasmExecInline string
	var wasmBinaryURL string
	var fsBaseURL string
	var fsCwd string
	var wasmToken string
	if !demoMode {
		if buildID == "" {
			http.Error(w, "Missing buildId query parameter", http.StatusBadRequest)
			return
		}
		rec, err := s.resolveCompiledWasm(buildID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusNotFound)
			return
		}
		wasmExecPath, err := ResolveWasmExecJsPath(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		rawExec, err := os.ReadFile(wasmExecPath)
		if err != nil {
			http.Error(w, fmt.Sprintf("Failed to read wasm_exec.js: %v", err), http.StatusInternalServerError)
			return
		}
		wasmExecInline = strings.ReplaceAll(string(rawExec), "</script", `<\/script`)
		wasmExecInline = strings.ReplaceAll(wasmExecInline, "</SCRIPT", `<\/SCRIPT`)
		wasmBinaryURL = fmt.Sprintf("/playtest/wasm?buildId=%s", url.QueryEscape(buildID))
		fsBaseURL = fmt.Sprintf("/playtest/fs?buildId=%s", url.QueryEscape(buildID))
		_, cwdRel := resolvePlaytestFSJail(rec)
		if cwdRel == "." || cwdRel == "" {
			fsCwd = "/"
		} else {
			fsCwd = "/" + cwdRel
		}
		wasmToken = s.token
	}

	htmlDoc, err := buildRunnerHTML(runnerHTMLParams{
		runnerID:          runnerID,
		demoMode:          demoMode,
		initialMuted:      initialMuted,
		initialPaused:     initialPaused,
		pacingMode:        pacingMode,
		pace:              pace,
		captureIntervalMs: captureIntervalMs,
		dvrDurationSec:    dvrDurationSec,
		wasmBinaryURL:     wasmBinaryURL,
		fsBaseURL:         fsBaseURL,
		fsCwd:             fsCwd,
		wasmToken:         wasmToken,
		wasmExecInline:    wasmExecInline,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", runnerCSPHeader)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(htmlDoc))
}

func (s *Service) handleWasmBinary(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeWasmRequest(w, r) {
		return
	}
	buildID := strings.TrimSpace(r.URL.Query().Get("buildId"))
	rec, err := s.resolveCompiledWasm(buildID)
	if err != nil {
		status := http.StatusNotFound
		if strings.Contains(err.Error(), "invalid buildId") || strings.Contains(err.Error(), "missing buildId") {
			status = http.StatusBadRequest
		}
		http.Error(w, err.Error(), status)
		return
	}
	w.Header().Set("Content-Type", "application/wasm")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeFile(w, r, rec.wasmPath)
}

const maxPlaytestFSFileBytes int64 = 64 * 1024 * 1024

func writePlaytestFSError(w http.ResponseWriter, status int, code, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"code":  code,
		"error": msg,
	})
}

// resolvePlaytestFSJail returns the workspace jail root and the compiled package's
// relative working directory inside that jail (e.g. fsRoot="/repo", cwdRel="game").
func resolvePlaytestFSJail(rec wasmBuildRecord) (fsRoot string, cwdRel string) {
	ws := strings.TrimSpace(rec.workspace)
	cwd := strings.TrimSpace(rec.buildCwd)
	if ws == "" {
		return cwd, "."
	}
	if cwd == "" {
		return ws, "."
	}
	cleanWS := filepath.Clean(ws)
	cleanCWD := filepath.Clean(cwd)
	if rel, err := filepath.Rel(cleanWS, cleanCWD); err == nil &&
		rel != "" && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return cleanWS, filepath.ToSlash(rel)
	}
	return cleanCWD, "."
}

func normalizePlaytestFSRelPath(raw, cwdRel string) (string, error) {
	if strings.ContainsRune(raw, 0) {
		return "", fmt.Errorf("path contains null byte")
	}
	normalized := strings.TrimSpace(strings.ReplaceAll(raw, "\\", "/"))
	isAbs := strings.HasPrefix(normalized, "/")

	var stack []string
	if !isAbs && cwdRel != "" && cwdRel != "." {
		for _, seg := range strings.Split(filepath.ToSlash(cwdRel), "/") {
			if seg == "" || seg == "." {
				continue
			}
			if seg == ".." || strings.HasPrefix(seg, ".") {
				return "", fmt.Errorf("invalid build working directory")
			}
			stack = append(stack, seg)
		}
	}

	if normalized != "" && normalized != "." && normalized != "/" {
		for _, part := range strings.Split(strings.TrimPrefix(normalized, "/"), "/") {
			if part == "" || part == "." {
				continue
			}
			if part == ".." {
				if len(stack) == 0 {
					return "", fmt.Errorf("path %q escapes workspace root; open the parent repository folder in the Folder Switcher if this package reads sibling files via '../'", raw)
				}
				stack = stack[:len(stack)-1]
				continue
			}
			if strings.HasPrefix(part, ".") {
				return "", fmt.Errorf("hidden dot-paths are not readable from the Playtest WASM sandbox")
			}
			stack = append(stack, part)
		}
	}
	if len(stack) == 0 {
		return ".", nil
	}
	return strings.Join(stack, "/"), nil
}

// handlePlaytestFS provides a strictly read-only, token-authenticated, pathguard-jailed
// virtual filesystem bridge scoped to the bound/previewed workspace root while preserving
// the compiled package's relative working directory (so nested modules like ./game can read
// both ./data and sibling workspace assets like ../audio without escaping the workspace).
func (s *Service) handlePlaytestFS(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeWasmRequest(w, r) {
		return
	}
	q := r.URL.Query()
	buildID := strings.TrimSpace(q.Get("buildId"))
	rec, err := s.resolveCompiledWasm(buildID)
	if err != nil {
		status := http.StatusNotFound
		code := "ENOENT"
		if strings.Contains(err.Error(), "invalid buildId") || strings.Contains(err.Error(), "missing buildId") {
			status = http.StatusBadRequest
			code = "EINVAL"
		}
		writePlaytestFSError(w, status, code, err.Error())
		return
	}
	fsRoot, cwdRel := resolvePlaytestFSJail(rec)
	if strings.TrimSpace(fsRoot) == "" {
		writePlaytestFSError(w, http.StatusNotFound, "ENOENT", "workspace filesystem is unavailable for this build")
		return
	}

	op := strings.ToLower(strings.TrimSpace(q.Get("op")))
	switch op {
	case "stat", "readdir", "read":
	default:
		writePlaytestFSError(w, http.StatusBadRequest, "EINVAL", "invalid op (expected stat, readdir, or read)")
		return
	}

	relPath, relErr := normalizePlaytestFSRelPath(q.Get("path"), cwdRel)
	if relErr != nil {
		writePlaytestFSError(w, http.StatusForbidden, "EACCES", relErr.Error())
		return
	}

	guard, gErr := pathguard.New(pathguard.Config{
		PluginRoot: os.Getenv("PLUGIN_ROOT"),
	})
	if gErr != nil {
		writePlaytestFSError(w, http.StatusInternalServerError, "EIO", fmt.Sprintf("initialize pathguard: %v", gErr))
		return
	}
	rootDir, rErr := guard.ResolveRoot(fsRoot)
	if rErr != nil {
		writePlaytestFSError(w, http.StatusForbidden, "EACCES", rErr.Error())
		return
	}

	resolved := rootDir
	if relPath != "." {
		resolved, err = guard.ResolveRead(rootDir, relPath)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				writePlaytestFSError(w, http.StatusNotFound, "ENOENT", "no such file or directory")
				return
			}
			writePlaytestFSError(w, http.StatusForbidden, "EACCES", err.Error())
			return
		}
	}

	fi, statErr := os.Stat(resolved)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			writePlaytestFSError(w, http.StatusNotFound, "ENOENT", "no such file or directory")
			return
		}
		if errors.Is(statErr, os.ErrPermission) {
			writePlaytestFSError(w, http.StatusForbidden, "EACCES", "permission denied")
			return
		}
		writePlaytestFSError(w, http.StatusInternalServerError, "EIO", statErr.Error())
		return
	}

	switch op {
	case "stat":
		posixMode := uint32(0o100444)
		size := fi.Size()
		if fi.IsDir() {
			posixMode = 0o040555
			size = 0
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(struct {
			IsDir   bool   `json:"isDir"`
			Size    int64  `json:"size"`
			Mode    uint32 `json:"mode"`
			MtimeMs int64  `json:"mtimeMs"`
		}{
			IsDir:   fi.IsDir(),
			Size:    size,
			Mode:    posixMode,
			MtimeMs: fi.ModTime().UnixMilli(),
		})

	case "readdir":
		if !fi.IsDir() {
			writePlaytestFSError(w, http.StatusBadRequest, "ENOTDIR", "not a directory")
			return
		}
		dirEntries, readErr := os.ReadDir(resolved)
		if readErr != nil {
			writePlaytestFSError(w, http.StatusInternalServerError, "EIO", readErr.Error())
			return
		}
		names := make([]string, 0, len(dirEntries))
		for _, entry := range dirEntries {
			name := entry.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			childRel := name
			if relPath != "." {
				childRel = relPath + "/" + name
			}
			if _, checkErr := guard.ResolveRead(rootDir, childRel); checkErr != nil {
				continue
			}
			names = append(names, name)
		}
		sort.Strings(names)
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(struct {
			Entries []string `json:"entries"`
		}{
			Entries: names,
		})

	case "read":
		if fi.IsDir() {
			writePlaytestFSError(w, http.StatusBadRequest, "EISDIR", "illegal operation on a directory")
			return
		}
		if fi.Size() > maxPlaytestFSFileBytes {
			writePlaytestFSError(w, http.StatusRequestEntityTooLarge, "EFBIG", fmt.Sprintf("file exceeds %d MiB limit", maxPlaytestFSFileBytes/(1024*1024)))
			return
		}
		raw, readErr := os.ReadFile(resolved)
		if readErr != nil {
			if os.IsNotExist(readErr) {
				writePlaytestFSError(w, http.StatusNotFound, "ENOENT", "no such file or directory")
				return
			}
			writePlaytestFSError(w, http.StatusInternalServerError, "EIO", readErr.Error())
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = w.Write(raw)
		}
	}
}

type runnerHTMLParams struct {
	runnerID          int
	demoMode          bool
	initialMuted      bool
	initialPaused     bool
	pacingMode        string
	pace              float64
	captureIntervalMs int
	dvrDurationSec    int
	wasmBinaryURL     string
	fsBaseURL         string
	fsCwd             string
	wasmToken         string
	wasmExecInline    string
}

func buildRunnerHTML(p runnerHTMLParams) (string, error) {
	tmpl, err := RunnerHTMLTemplate()
	if err != nil {
		return "", err
	}
	if !strings.Contains(tmpl, runnerCfgPlaceholder) || !strings.Contains(tmpl, runnerWasmExecPlaceholder) {
		return "", fmt.Errorf("embedded runner.html is missing required bootstrap placeholders")
	}

	pacingMode := p.pacingMode
	if pacingMode != "headless" && pacingMode != "copilot" {
		pacingMode = "copilot"
	}
	pace := p.pace
	if pace < 0.1 || pace > 4.0 {
		pace = 1.0
	}

	cfgJSON, err := json.Marshal(struct {
		RunnerID          int     `json:"runnerId"`
		DemoMode          bool    `json:"demoMode"`
		WasmBinaryURL     string  `json:"wasmBinaryUrl"`
		FsBaseURL         string  `json:"fsBaseUrl,omitempty"`
		FsCwd             string  `json:"fsCwd,omitempty"`
		WasmToken         string  `json:"wasmToken,omitempty"`
		CaptureIntervalMs int     `json:"captureIntervalMs"`
		DvrDurationSec    int     `json:"dvrDurationSec"`
		InitialMuted      bool    `json:"initialMuted"`
		InitialPaused     bool    `json:"initialPaused,omitempty"`
		PacingMode        string  `json:"pacingMode,omitempty"`
		Pace              float64 `json:"pace,omitempty"`
	}{
		RunnerID:          p.runnerID,
		DemoMode:          p.demoMode,
		WasmBinaryURL:     p.wasmBinaryURL,
		FsBaseURL:         p.fsBaseURL,
		FsCwd:             p.fsCwd,
		WasmToken:         p.wasmToken,
		CaptureIntervalMs: p.captureIntervalMs,
		DvrDurationSec:    ClampDvrDurationSec(p.dvrDurationSec),
		InitialMuted:      p.initialMuted,
		InitialPaused:     p.initialPaused,
		PacingMode:        pacingMode,
		Pace:              pace,
	})
	if err != nil {
		return "", fmt.Errorf("marshal runner config: %w", err)
	}

	safeCfgJSON := strings.ReplaceAll(string(cfgJSON), "</", `<\/`)
	wasmExecTag := ""
	if p.wasmExecInline != "" {
		wasmExecTag = "<script>\n" + p.wasmExecInline + "\n</script>"
	}

	out := strings.Replace(tmpl, runnerCfgPlaceholder, safeCfgJSON, 1)
	out = strings.Replace(out, runnerWasmExecPlaceholder, wasmExecTag, 1)
	return out, nil
}
