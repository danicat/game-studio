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
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	sessionClientStaleAfter = 60 * time.Second
	defaultCommandTimeout   = 60 * time.Second
	defaultHeadlessBootWait = 20 * time.Second
)

// SessionCommand is a single RPC dispatched from the Go MCP server to an attached
// Playtest browser client (either the live Playtest Studio UI or a headless Chromium host).
type SessionCommand struct {
	ID     string         `json:"id"`
	Action string         `json:"action"`
	Params map[string]any `json:"params,omitempty"`
}

// SessionReply is the response posted back by the attached Playtest browser client.
type SessionReply struct {
	ID     string          `json:"id"`
	OK     bool            `json:"ok"`
	Error  string          `json:"error,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
}

// SessionClientInfo describes a registered live UI or headless Playtest client.
type SessionClientInfo struct {
	ClientID     string    `json:"clientId"`
	ClientKind   string    `json:"clientKind"` // "ui" or "headless"
	Mode         string    `json:"mode"`       // "copilot" or "headless"
	Workspace    string    `json:"workspace,omitempty"`
	Pkg          string    `json:"pkg,omitempty"`
	BuildID      string    `json:"buildId,omitempty"`
	Demo         bool      `json:"demo,omitempty"`
	RegisteredAt time.Time `json:"registeredAt"`
	LastSeen     time.Time `json:"lastSeen"`
}

// HeadlessStartOptions configures launching a managed headless Chromium Playtest host.
type HeadlessStartOptions struct {
	BuildID       string
	Demo          bool
	Workspace     string
	Pkg           string
	InitialPaused bool
	PacingMode    string
	Pace          float64
}

type sessionClientSlot struct {
	info     SessionClientInfo
	queue    []SessionCommand
	notifyCh chan struct{}
}

type headlessProcess struct {
	clientID string
	cmd      *exec.Cmd
	cancel   context.CancelFunc
	tempDir  string
	doneCh   chan struct{}
	exitErr  error
	stderr   *boundedBuffer
}

type boundedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
	max int
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	rem := b.max - b.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			_, _ = b.buf.Write(p[:rem])
		} else {
			_, _ = b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *boundedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.TrimSpace(b.buf.String())
}

type pendingCommand struct {
	clientID string
	ch       chan SessionReply
}

// SessionBridge coordinates command routing between MCP tools and live/headless browser clients.
type SessionBridge struct {
	mu           sync.Mutex
	clients      map[string]*sessionClientSlot
	pending      map[string]pendingCommand
	waiters      map[string][]chan struct{}
	headlessProc *headlessProcess
}

// NewSessionBridge constructs an empty playtest session bridge.
func NewSessionBridge() *SessionBridge {
	return &SessionBridge{
		clients: make(map[string]*sessionClientSlot),
		pending: make(map[string]pendingCommand),
		waiters: make(map[string][]chan struct{}),
	}
}

func randomBridgeID(prefix string) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano())
	}
	return fmt.Sprintf("%s-%s", prefix, hex.EncodeToString(b[:]))
}

// Register records or refreshes a browser client connected to the session bridge.
func (b *SessionBridge) Register(info SessionClientInfo) SessionClientInfo {
	b.mu.Lock()
	defer b.mu.Unlock()

	now := time.Now().UTC()
	if strings.TrimSpace(info.ClientID) == "" {
		info.ClientID = randomBridgeID("client")
	}
	if info.ClientKind != "ui" && info.ClientKind != "headless" {
		info.ClientKind = "ui"
	}
	if info.Mode != "copilot" && info.Mode != "headless" {
		if info.ClientKind == "headless" {
			info.Mode = "headless"
		} else {
			info.Mode = "copilot"
		}
	}

	slot, exists := b.clients[info.ClientID]
	if !exists {
		info.RegisteredAt = now
		info.LastSeen = now
		slot = &sessionClientSlot{
			info:     info,
			notifyCh: make(chan struct{}, 1),
		}
		b.clients[info.ClientID] = slot
	} else {
		info.RegisteredAt = slot.info.RegisteredAt
		info.LastSeen = now
		slot.info = info
	}

	if chans, ok := b.waiters[info.ClientID]; ok {
		for _, ch := range chans {
			close(ch)
		}
		delete(b.waiters, info.ClientID)
	}

	return slot.info
}

// Unregister removes a client and fails all queued and already-dequeued in-flight commands for it.
func (b *SessionBridge) Unregister(clientID string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	delete(b.clients, clientID)
	for cmdID, p := range b.pending {
		if p.clientID != clientID {
			continue
		}
		delete(b.pending, cmdID)
		select {
		case p.ch <- SessionReply{ID: cmdID, OK: false, Error: "Playtest session client disconnected."}:
		default:
		}
	}
}

// ListClients returns all non-stale registered clients sorted newest-first.
func (b *SessionBridge) ListClients() []SessionClientInfo {
	b.mu.Lock()
	defer b.mu.Unlock()

	cutoff := time.Now().UTC().Add(-sessionClientStaleAfter)
	var out []SessionClientInfo
	for id, slot := range b.clients {
		if slot.info.LastSeen.Before(cutoff) {
			delete(b.clients, id)
			continue
		}
		out = append(out, slot.info)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].LastSeen.After(out[j].LastSeen)
	})
	return out
}

// ResolveClient picks the best active client for preferredMode ("copilot", "headless", or "").
// When preferredMode is empty, an active live side-panel UI ("ui") takes precedence so
// human-copilot mode works automatically when the Playtest pane is open.
func (b *SessionBridge) ResolveClient(preferredMode string) (SessionClientInfo, bool) {
	clients := b.ListClients()
	if len(clients) == 0 {
		return SessionClientInfo{}, false
	}

	pref := strings.ToLower(strings.TrimSpace(preferredMode))
	if pref == "copilot" || pref == "ui" {
		for _, c := range clients {
			if c.ClientKind == "ui" {
				return c, true
			}
		}
		return SessionClientInfo{}, false
	}
	if pref == "headless" {
		for _, c := range clients {
			if c.ClientKind == "headless" {
				return c, true
			}
		}
		return SessionClientInfo{}, false
	}

	for _, c := range clients {
		if c.ClientKind == "ui" {
			return c, true
		}
	}
	return clients[0], true
}

// WaitForClient blocks until clientID registers or ctx is cancelled.
func (b *SessionBridge) WaitForClient(ctx context.Context, clientID string) error {
	b.mu.Lock()
	if _, ok := b.clients[clientID]; ok {
		b.mu.Unlock()
		return nil
	}
	ch := make(chan struct{})
	b.waiters[clientID] = append(b.waiters[clientID], ch)
	b.mu.Unlock()

	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		b.mu.Lock()
		if list, ok := b.waiters[clientID]; ok {
			filtered := list[:0]
			for _, w := range list {
				if w != ch {
					filtered = append(filtered, w)
				}
			}
			if len(filtered) == 0 {
				delete(b.waiters, clientID)
			} else {
				b.waiters[clientID] = filtered
			}
		}
		b.mu.Unlock()
		return ctx.Err()
	}
}

// Poll dequeues the next command for clientID, waiting up to timeout if the queue is empty.
func (b *SessionBridge) Poll(ctx context.Context, clientID string, timeout time.Duration) (*SessionCommand, bool) {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	if timeout > 25*time.Second {
		timeout = 25 * time.Second
	}

	b.mu.Lock()
	slot, ok := b.clients[clientID]
	if !ok {
		b.mu.Unlock()
		return nil, false
	}
	slot.info.LastSeen = time.Now().UTC()
	if len(slot.queue) > 0 {
		cmd := slot.queue[0]
		slot.queue = slot.queue[1:]
		b.mu.Unlock()
		return &cmd, true
	}
	notifyCh := slot.notifyCh
	b.mu.Unlock()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case <-notifyCh:
		b.mu.Lock()
		defer b.mu.Unlock()
		slot, ok := b.clients[clientID]
		if !ok {
			return nil, false
		}
		slot.info.LastSeen = time.Now().UTC()
		if len(slot.queue) == 0 {
			return nil, true
		}
		cmd := slot.queue[0]
		slot.queue = slot.queue[1:]
		return &cmd, true
	case <-timer.C:
		b.mu.Lock()
		if slot, ok := b.clients[clientID]; ok {
			slot.info.LastSeen = time.Now().UTC()
		}
		b.mu.Unlock()
		return nil, true
	case <-ctx.Done():
		return nil, true
	}
}

// Reply resolves a pending command dispatched via Dispatch.
func (b *SessionBridge) Reply(reply SessionReply) bool {
	b.mu.Lock()
	p, ok := b.pending[reply.ID]
	if ok {
		delete(b.pending, reply.ID)
	}
	b.mu.Unlock()
	if !ok {
		return false
	}
	select {
	case p.ch <- reply:
	default:
	}
	return true
}

// Dispatch sends a command to clientID and waits for the client's reply.
func (b *SessionBridge) Dispatch(ctx context.Context, clientID, action string, params map[string]any) (SessionReply, error) {
	cmd := SessionCommand{
		ID:     randomBridgeID("cmd"),
		Action: action,
		Params: params,
	}
	replyCh := make(chan SessionReply, 1)

	b.mu.Lock()
	slot, ok := b.clients[clientID]
	if !ok {
		b.mu.Unlock()
		return SessionReply{}, fmt.Errorf("playtest session client %q is not connected", clientID)
	}
	b.pending[cmd.ID] = pendingCommand{clientID: clientID, ch: replyCh}
	slot.queue = append(slot.queue, cmd)
	select {
	case slot.notifyCh <- struct{}{}:
	default:
	}
	b.mu.Unlock()

	callCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		callCtx, cancel = context.WithTimeout(ctx, defaultCommandTimeout)
		defer cancel()
	}

	select {
	case rep := <-replyCh:
		return rep, nil
	case <-callCtx.Done():
		b.mu.Lock()
		delete(b.pending, cmd.ID)
		b.mu.Unlock()
		return SessionReply{}, fmt.Errorf("playtest command %q timed out or was cancelled: %w", action, callCtx.Err())
	}
}

// StopHeadless terminates any managed headless Chromium process and cleans up its temp profile.
func (b *SessionBridge) StopHeadless() {
	b.mu.Lock()
	proc := b.headlessProc
	b.headlessProc = nil
	b.mu.Unlock()

	if proc == nil {
		return
	}
	b.Unregister(proc.clientID)
	proc.cancel()
	if proc.cmd != nil && proc.cmd.Process != nil {
		_ = proc.cmd.Process.Kill()
	}
	select {
	case <-proc.doneCh:
	case <-time.After(2 * time.Second):
	}
	if proc.tempDir != "" {
		_ = os.RemoveAll(proc.tempDir)
	}
}

// FindHeadlessBrowserBinary locates a local Chromium or Chrome executable for headless Playtest sessions.
func FindHeadlessBrowserBinary() (string, bool, error) {
	if override := strings.TrimSpace(os.Getenv("PLAYTEST_CHROME_PATH")); override != "" {
		if info, err := os.Stat(override); err == nil && !info.IsDir() {
			return override, strings.Contains(strings.ToLower(filepath.Base(override)), "headless-shell"), nil
		}
		return "", false, fmt.Errorf("PLAYTEST_CHROME_PATH %q does not exist", override)
	}

	var candidates []string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		var cacheRoots []string
		switch runtime.GOOS {
		case "darwin":
			cacheRoots = append(cacheRoots, filepath.Join(home, "Library", "Caches", "ms-playwright"))
		default:
			cacheRoots = append(cacheRoots, filepath.Join(home, ".cache", "ms-playwright"))
		}
		for _, root := range cacheRoots {
			if matches, _ := filepath.Glob(filepath.Join(root, "chromium-*", "chrome-mac*", "Google Chrome for Testing.app", "Contents", "MacOS", "Google Chrome for Testing")); len(matches) > 0 {
				sort.Sort(sort.Reverse(sort.StringSlice(matches)))
				candidates = append(candidates, matches...)
			}
			if matches, _ := filepath.Glob(filepath.Join(root, "chromium-*", "chrome-linux*", "chrome")); len(matches) > 0 {
				sort.Sort(sort.Reverse(sort.StringSlice(matches)))
				candidates = append(candidates, matches...)
			}
			if matches, _ := filepath.Glob(filepath.Join(root, "chromium_headless_shell-*", "chrome-headless-shell-*", "chrome-headless-shell")); len(matches) > 0 {
				sort.Sort(sort.Reverse(sort.StringSlice(matches)))
				candidates = append(candidates, matches...)
			}
		}
	}

	if runtime.GOOS == "darwin" {
		candidates = append(candidates,
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
			"/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
		)
	}

	for _, name := range []string{"google-chrome", "chromium", "chromium-browser", "chrome"} {
		if p, err := exec.LookPath(name); err == nil && p != "" {
			candidates = append(candidates, p)
		}
	}

	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			isHeadlessShell := strings.Contains(strings.ToLower(filepath.Base(c)), "headless-shell")
			return c, isHeadlessShell, nil
		}
	}

	return "", false, fmt.Errorf("no Chromium or Chrome executable found for headless Playtest (set PLAYTEST_CHROME_PATH or install Playwright Chromium)")
}

// SessionBridge returns the playtest session bridge owned by this service.
func (s *Service) SessionBridge() *SessionBridge {
	return s.sessionBridge
}

// StartHeadlessSession launches a managed headless Chromium browser pointed at /playtest/headless
// and waits until the headless host registers on the session bridge.
func (s *Service) StartHeadlessSession(ctx context.Context, opts HeadlessStartOptions) (SessionClientInfo, error) {
	if s == nil || s.sessionBridge == nil {
		return SessionClientInfo{}, fmt.Errorf("playtest session bridge is not initialized")
	}
	if !opts.Demo && strings.TrimSpace(opts.BuildID) == "" {
		return SessionClientInfo{}, fmt.Errorf("headless playtest requires either demo=true or a compiled buildId")
	}

	binPath, isHeadlessShell, err := FindHeadlessBrowserBinary()
	if err != nil {
		return SessionClientInfo{}, err
	}

	s.sessionBridge.StopHeadless()

	clientID := randomBridgeID("headless")
	pacingMode := strings.TrimSpace(strings.ToLower(opts.PacingMode))
	if pacingMode != "copilot" && pacingMode != "headless" {
		pacingMode = "headless"
	}
	pace := opts.Pace
	if pace < 0.1 || pace > 4.0 {
		pace = 1.0
	}

	q := url.Values{}
	q.Set("headless", "1")
	q.Set("token", s.token)
	q.Set("clientId", clientID)
	q.Set("pacingMode", pacingMode)
	q.Set("pace", strconv.FormatFloat(pace, 'f', 2, 64))
	if opts.InitialPaused {
		q.Set("paused", "1")
	}
	if opts.Demo {
		q.Set("demo", "1")
	} else {
		q.Set("buildId", opts.BuildID)
	}
	if strings.TrimSpace(opts.Workspace) != "" {
		q.Set("workspace", opts.Workspace)
	}
	if strings.TrimSpace(opts.Pkg) != "" {
		q.Set("pkg", opts.Pkg)
	}
	targetURL := fmt.Sprintf("%s/playtest/headless?%s", s.origin, q.Encode())

	tempDir, err := os.MkdirTemp("", "game-studio-headless-*")
	if err != nil {
		return SessionClientInfo{}, fmt.Errorf("create headless profile dir: %w", err)
	}

	procCtx, cancel := context.WithCancel(context.Background())
	args := []string{
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-timer-throttling",
		"--disable-renderer-backgrounding",
		"--disable-backgrounding-occluded-windows",
		"--autoplay-policy=no-user-gesture-required",
		"--window-size=1280,720",
		"--user-data-dir=" + tempDir,
	}
	if isHeadlessShell {
		args = append(args, "--headless")
	} else {
		args = append(args, "--headless=new")
	}
	args = append(args, targetURL)

	cmd := exec.CommandContext(procCtx, binPath, args...)
	stderrBuf := &boundedBuffer{max: 4096}
	cmd.Stderr = stderrBuf
	if err := cmd.Start(); err != nil {
		cancel()
		_ = os.RemoveAll(tempDir)
		return SessionClientInfo{}, fmt.Errorf("launch headless browser %q: %w", binPath, err)
	}

	proc := &headlessProcess{
		clientID: clientID,
		cmd:      cmd,
		cancel:   cancel,
		tempDir:  tempDir,
		doneCh:   make(chan struct{}),
		stderr:   stderrBuf,
	}
	go func() {
		proc.exitErr = cmd.Wait()
		close(proc.doneCh)
	}()

	s.sessionBridge.mu.Lock()
	s.sessionBridge.headlessProc = proc
	s.sessionBridge.mu.Unlock()

	waitCtx, waitCancel := context.WithTimeout(ctx, defaultHeadlessBootWait)
	defer waitCancel()

	// Fail fast if headless Chromium exits before registering on the session bridge.
	exitedEarly := make(chan struct{}, 1)
	go func() {
		select {
		case <-proc.doneCh:
			select {
			case exitedEarly <- struct{}{}:
			default:
			}
			waitCancel()
		case <-waitCtx.Done():
		}
	}()

	if err := s.sessionBridge.WaitForClient(waitCtx, clientID); err != nil {
		s.sessionBridge.StopHeadless()
		select {
		case <-exitedEarly:
			detail := proc.stderr.String()
			if detail != "" {
				return SessionClientInfo{}, fmt.Errorf("headless playtest browser exited before registering (%v): %s", proc.exitErr, detail)
			}
			return SessionClientInfo{}, fmt.Errorf("headless playtest browser exited before registering (%v)", proc.exitErr)
		default:
		}
		return SessionClientInfo{}, fmt.Errorf("headless playtest browser failed to register within %s: %w", defaultHeadlessBootWait, err)
	}

	info, ok := s.sessionBridge.ResolveClient("headless")
	if !ok {
		return SessionClientInfo{}, fmt.Errorf("headless playtest client registered then disconnected")
	}
	return info, nil
}

// DispatchSessionCommand routes a command to the active Playtest client (UI or headless).
func (s *Service) DispatchSessionCommand(ctx context.Context, preferredMode, action string, params map[string]any) (SessionClientInfo, SessionReply, error) {
	if s == nil || s.sessionBridge == nil {
		return SessionClientInfo{}, SessionReply{}, fmt.Errorf("playtest session bridge is not initialized")
	}
	client, ok := s.sessionBridge.ResolveClient(preferredMode)
	if !ok {
		if strings.EqualFold(strings.TrimSpace(preferredMode), "copilot") {
			return SessionClientInfo{}, SessionReply{}, fmt.Errorf("no live Playtest side panel is connected; call open_playtest first or use mode \"headless\"")
		}
		return SessionClientInfo{}, SessionReply{}, fmt.Errorf("no active Playtest session; call playtest_session with action \"start\" or open_playtest first")
	}
	rep, err := s.sessionBridge.Dispatch(ctx, client.ClientID, action, params)
	return client, rep, err
}

// HTTP handlers for /playtest/headless and /playtest/session/*

func (s *Service) handleHeadlessHostHTML(w http.ResponseWriter, r *http.Request) {
	if !s.authorizeRunnerRequest(w, r) {
		return
	}
	htmlDoc, err := s.AppHTML()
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

func (s *Service) handleSessionRegister(w http.ResponseWriter, r *http.Request) {
	setLoopbackCORSHeaders(w, r, "POST, OPTIONS")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	if !s.hasValidToken(extractPlaytestToken(r)) {
		writeJSONError(w, http.StatusForbidden, "Forbidden: invalid session token")
		return
	}
	var req SessionClientInfo
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("invalid register payload: %v", err))
		return
	}
	registered := s.sessionBridge.Register(req)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(registered)
}

func (s *Service) handleSessionUnregister(w http.ResponseWriter, r *http.Request) {
	setLoopbackCORSHeaders(w, r, "POST, OPTIONS")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	if !s.hasValidToken(extractPlaytestToken(r)) {
		writeJSONError(w, http.StatusForbidden, "Forbidden: invalid session token")
		return
	}
	var req struct {
		ClientID string `json:"clientId"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("invalid unregister payload: %v", err))
		return
	}
	if strings.TrimSpace(req.ClientID) != "" {
		s.sessionBridge.Unregister(strings.TrimSpace(req.ClientID))
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true})
}

func (s *Service) handleSessionPoll(w http.ResponseWriter, r *http.Request) {
	setLoopbackCORSHeaders(w, r, "GET, OPTIONS")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	if !s.hasValidToken(extractPlaytestToken(r)) {
		writeJSONError(w, http.StatusForbidden, "Forbidden: invalid session token")
		return
	}
	clientID := strings.TrimSpace(r.URL.Query().Get("clientId"))
	if clientID == "" {
		writeJSONError(w, http.StatusBadRequest, "Missing clientId query parameter")
		return
	}
	timeout := 15 * time.Second
	if raw := strings.TrimSpace(r.URL.Query().Get("timeoutMs")); raw != "" {
		if ms, err := strconv.Atoi(raw); err == nil && ms >= 100 && ms <= 25000 {
			timeout = time.Duration(ms) * time.Millisecond
		}
	}

	cmd, exists := s.sessionBridge.Poll(r.Context(), clientID, timeout)
	if !exists {
		writeJSONError(w, http.StatusNotFound, "Session client not registered")
		return
	}
	if cmd == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(cmd)
}

func (s *Service) handleSessionReply(w http.ResponseWriter, r *http.Request) {
	setLoopbackCORSHeaders(w, r, "POST, OPTIONS")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "Method Not Allowed")
		return
	}
	if !s.hasValidToken(extractPlaytestToken(r)) {
		writeJSONError(w, http.StatusForbidden, "Forbidden: invalid session token")
		return
	}
	var rep SessionReply
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024*1024)).Decode(&rep); err != nil {
		writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("invalid reply payload: %v", err))
		return
	}
	matched := s.sessionBridge.Reply(rep)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]bool{"ok": true, "matched": matched})
}
