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
	"fmt"
	"strings"
	"time"
)

const (
	bindTokenTTL         = 60 * time.Second
	maxPendingBindSlots  = 64
	defaultBindWait      = 15 * time.Second
	minBindWait          = 100 * time.Millisecond
	maxBindWait          = 45 * time.Second
	minBindTokenLen      = 8
	maxBindTokenLen      = 128
)

// BindResult carries the workspace coordinates delivered by open_playtest for a single-use bind_token.
type BindResult struct {
	Workspace string
	Pkg       string
	AutoBuild bool
}

type pendingBindSlot struct {
	done      chan struct{}
	ready     bool
	result    BindResult
	expiresAt time.Time
}

func normalizeBindToken(raw string) (string, error) {
	token := strings.TrimSpace(raw)
	if len(token) < minBindTokenLen || len(token) > maxBindTokenLen {
		return "", fmt.Errorf("bind_token must be between %d and %d characters", minBindTokenLen, maxBindTokenLen)
	}
	for i := 0; i < len(token); i++ {
		c := token[i]
		isAlphaNum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if !isAlphaNum && c != '-' && c != '_' && c != '.' {
			return "", fmt.Errorf("bind_token contains invalid character %q", c)
		}
	}
	return token, nil
}

func (s *Service) pruneExpiredBindsLocked(now time.Time) {
	for k, slot := range s.pendingBinds {
		if now.After(slot.expiresAt) {
			delete(s.pendingBinds, k)
		}
	}
	if len(s.pendingBinds) < maxPendingBindSlots {
		return
	}
	// Evict earliest-expiring entry when at capacity so memory stays strictly bounded.
	var oldestKey string
	var oldestExp time.Time
	for k, slot := range s.pendingBinds {
		if oldestKey == "" || slot.expiresAt.Before(oldestExp) {
			oldestKey = k
			oldestExp = slot.expiresAt
		}
	}
	if oldestKey != "" {
		delete(s.pendingBinds, oldestKey)
	}
}

// FulfillBind delivers a resolved workspace binding to the single-use bind_token slot and wakes any waiting tab.
// Invalid tokens or empty workspaces are ignored safely.
func (s *Service) FulfillBind(rawToken string, res BindResult) bool {
	if s == nil || strings.TrimSpace(res.Workspace) == "" {
		return false
	}
	token, err := normalizeBindToken(rawToken)
	if err != nil {
		return false
	}
	now := time.Now()

	s.bindMu.Lock()
	defer s.bindMu.Unlock()

	if s.pendingBinds == nil {
		s.pendingBinds = make(map[string]*pendingBindSlot)
	}
	s.pruneExpiredBindsLocked(now)

	slot, exists := s.pendingBinds[token]
	if !exists {
		done := make(chan struct{})
		close(done)
		s.pendingBinds[token] = &pendingBindSlot{
			done:      done,
			ready:     true,
			result:    res,
			expiresAt: now.Add(bindTokenTTL),
		}
		return true
	}

	slot.result = res
	slot.expiresAt = now.Add(bindTokenTTL)
	if !slot.ready {
		slot.ready = true
		close(slot.done)
	}
	return true
}

// AwaitBind waits up to wait for open_playtest to fulfill the matching single-use bind_token.
// Once fulfilled, the slot is deleted immediately so the token cannot be replayed or read by another tab.
func (s *Service) AwaitBind(ctx context.Context, rawToken string, wait time.Duration) (BindResult, bool, error) {
	if s == nil {
		return BindResult{}, false, fmt.Errorf("playtest service is not initialized")
	}
	token, err := normalizeBindToken(rawToken)
	if err != nil {
		return BindResult{}, false, err
	}
	if wait <= 0 {
		wait = defaultBindWait
	}
	if wait < minBindWait {
		wait = minBindWait
	}
	if wait > maxBindWait {
		wait = maxBindWait
	}

	now := time.Now()
	s.bindMu.Lock()
	if s.pendingBinds == nil {
		s.pendingBinds = make(map[string]*pendingBindSlot)
	}
	s.pruneExpiredBindsLocked(now)

	slot, exists := s.pendingBinds[token]
	if exists && slot.ready {
		res := slot.result
		delete(s.pendingBinds, token)
		s.bindMu.Unlock()
		return res, true, nil
	}
	if !exists {
		slot = &pendingBindSlot{
			done:      make(chan struct{}),
			expiresAt: now.Add(bindTokenTTL),
		}
		s.pendingBinds[token] = slot
	} else if slot.expiresAt.Before(now.Add(wait + 15*time.Second)) {
		slot.expiresAt = now.Add(bindTokenTTL)
	}
	doneCh := slot.done
	s.bindMu.Unlock()

	timer := time.NewTimer(wait)
	defer timer.Stop()

	select {
	case <-doneCh:
		s.bindMu.Lock()
		defer s.bindMu.Unlock()
		current, ok := s.pendingBinds[token]
		if !ok || !current.ready {
			return BindResult{}, false, nil
		}
		res := current.result
		delete(s.pendingBinds, token)
		return res, true, nil
	case <-timer.C:
		s.bindMu.Lock()
		s.pruneExpiredBindsLocked(time.Now())
		s.bindMu.Unlock()
		return BindResult{}, false, nil
	case <-ctx.Done():
		return BindResult{}, false, ctx.Err()
	}
}
