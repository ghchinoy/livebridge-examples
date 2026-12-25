// Copyright 2026 Google LLC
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
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
)

// ErrSessionForbidden is returned when a caller attempts to observe or reset a
// MoodStore session ID owned by another authenticated identity.
var ErrSessionForbidden = errors.New("mood session owned by another caller")

// Supported expression labels matching the Gemini Decisions 2 choice schema
// and the frontend ExpressionLabel union.
const (
	ExpressionCalmNeutral        = "calm_neutral"
	ExpressionEngagedUpbeat      = "engaged_upbeat"
	ExpressionPuzzledHesitant    = "puzzled_hesitant"
	ExpressionTenseFrustrated    = "tense_frustrated"
	ExpressionFatiguedDistracted = "fatigued_distracted"
)

// SuppressedReason values emitted by TransitionResult when a frame does not
// fire a new HUD cue. An empty string indicates a transition was emitted.
const (
	SuppressedLowFaceProb       = "low_face_prob"
	SuppressedLowConfidence     = "low_confidence"
	SuppressedHysteresisPending = "hysteresis_pending"
	SuppressedCooldownActive    = "cooldown_active"
	SuppressedUnchanged         = "unchanged"
)

// Default and clamping bounds for HysteresisConfig and MoodStore.
const (
	DefaultMinFaceProb   = 0.75
	DefaultMinConfidence = 0.70
	DefaultConsecutiveK  = 2
	MinConsecutiveK      = 1
	MaxConsecutiveK      = 5
	DefaultCooldownMs    = 10000
	MinCooldownMs        = 0
	MaxCooldownMs        = 120000

	defaultMaxSessions = 256
	defaultSessionTTL  = 30 * time.Minute
)

// MoodObservation captures a single post-hoc expression evaluation fed into
// the hysteresis state machine. Defined here so hysteresis.go compiles
// standalone without depending on decisions.go.
type MoodObservation struct {
	FaceVisible          float64 `json:"faceVisible"`
	Expression           string  `json:"expression"`
	ExpressionConfidence float64 `json:"expressionConfidence"`
	Engagement           float64 `json:"engagement"`
	NeedsPaceSlowdown    float64 `json:"needsPaceSlowdown"`
}

// HysteresisConfig tunes face-presence gating, confidence thresholds,
// consecutive-frame confirmation, and post-transition cooldown.
type HysteresisConfig struct {
	MinFaceProb   float64 `json:"minFaceProb"`
	MinConfidence float64 `json:"minConfidence"`
	ConsecutiveK  int     `json:"consecutiveK"`
	CooldownMs    int     `json:"cooldownMs"`
}

// DefaultHysteresisConfig returns the recommended production defaults.
func DefaultHysteresisConfig() HysteresisConfig {
	return HysteresisConfig{
		MinFaceProb:   DefaultMinFaceProb,
		MinConfidence: DefaultMinConfidence,
		ConsecutiveK:  DefaultConsecutiveK,
		CooldownMs:    DefaultCooldownMs,
	}
}

// Normalize applies defaults for zero/unset values and clamps out-of-range
// fields. Negative CooldownMs clamps to 0 (disabling cooldown), whereas 0
// defaults to DefaultCooldownMs (10000 ms).
func (c HysteresisConfig) Normalize() HysteresisConfig {
	if math.IsNaN(c.MinFaceProb) || c.MinFaceProb <= 0 {
		c.MinFaceProb = DefaultMinFaceProb
	} else if c.MinFaceProb > 1 {
		c.MinFaceProb = 1
	}

	if math.IsNaN(c.MinConfidence) || c.MinConfidence <= 0 {
		c.MinConfidence = DefaultMinConfidence
	} else if c.MinConfidence > 1 {
		c.MinConfidence = 1
	}

	switch {
	case c.ConsecutiveK == 0:
		c.ConsecutiveK = DefaultConsecutiveK
	case c.ConsecutiveK < MinConsecutiveK:
		c.ConsecutiveK = MinConsecutiveK
	case c.ConsecutiveK > MaxConsecutiveK:
		c.ConsecutiveK = MaxConsecutiveK
	}

	switch {
	case c.CooldownMs == 0:
		c.CooldownMs = DefaultCooldownMs
	case c.CooldownMs < MinCooldownMs:
		c.CooldownMs = MinCooldownMs
	case c.CooldownMs > MaxCooldownMs:
		c.CooldownMs = MaxCooldownMs
	}

	return c
}

// HudCue matches the LiveBridge VisualHudChannel JSON contract.
type HudCue struct {
	Title  string `json:"title"`
	Text   string `json:"text"`
	Detail string `json:"detail"`
	Urgent bool   `json:"urgent"`
}

// TransitionResult describes the hysteresis outcome for a single observation.
type TransitionResult struct {
	ActiveState      string  `json:"activeState"`
	Changed          bool    `json:"changed"`
	ShouldEmitHud    bool    `json:"shouldEmitHud"`
	SuppressedReason string  `json:"suppressedReason,omitempty"`
	PendingCandidate string  `json:"pendingCandidate,omitempty"`
	PendingStreak    int     `json:"pendingStreak"`
	HudCue           *HudCue `json:"hudCue,omitempty"`
}

// MoodSnapshot is a point-in-time copy of a session's conditioned mood state,
// suitable for returning from the get_listener_state tool handler.
type MoodSnapshot struct {
	SessionID            string    `json:"sessionId"`
	ActiveState          string    `json:"activeState"`
	PendingCandidate     string    `json:"pendingCandidate,omitempty"`
	PendingStreak        int       `json:"pendingStreak"`
	FaceVisible          float64   `json:"faceVisible"`
	ExpressionConfidence float64   `json:"expressionConfidence"`
	Engagement           float64   `json:"engagement"`
	NeedsPaceSlowdown    float64   `json:"needsPaceSlowdown"`
	LastObservedAt       time.Time `json:"lastObservedAt"`
	LastTransitionAt     time.Time `json:"lastTransitionAt,omitempty"`
	Cue                  *HudCue   `json:"cue,omitempty"`
}

type sessionMoodState struct {
	owner            string
	activeState      string
	pendingCandidate string
	pendingStreak    int
	lastObs          MoodObservation
	lastSeen         time.Time
	lastTransitionAt time.Time
	lastCue          *HudCue
}

// MoodStore maintains bounded, thread-safe per-session hysteresis state.
type MoodStore struct {
	mu          sync.RWMutex
	maxSessions int
	idleTTL     time.Duration
	sessions    map[string]*sessionMoodState
}

// NewMoodStore returns a MoodStore bounded to 256 sessions with a 30-minute
// idle TTL.
func NewMoodStore() *MoodStore {
	return newMoodStoreWithLimits(defaultMaxSessions, defaultSessionTTL)
}

func newMoodStoreWithLimits(maxSessions int, idleTTL time.Duration) *MoodStore {
	if maxSessions <= 0 {
		maxSessions = defaultMaxSessions
	}
	if idleTTL <= 0 {
		idleTTL = defaultSessionTTL
	}
	return &MoodStore{
		maxSessions: maxSessions,
		idleTTL:     idleTTL,
		sessions:    make(map[string]*sessionMoodState),
	}
}

// Observe evaluates a single expression observation against sessionID's
// hysteresis state machine and returns the resulting transition decision.
func (s *MoodStore) Observe(sessionID string, now time.Time, obs MoodObservation, cfg HysteresisConfig) TransitionResult {
	res, _ := s.ObserveForOwner("", sessionID, now, obs, cfg)
	return res
}

// ObserveForOwner evaluates an expression observation bound to owner, returning
// ErrSessionForbidden if sessionID already belongs to a different owner.
func (s *MoodStore) ObserveForOwner(owner, sessionID string, now time.Time, obs MoodObservation, cfg HysteresisConfig) (TransitionResult, error) {
	cfg = cfg.Normalize()
	if now.IsZero() {
		now = time.Now()
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.ensureInitLocked()
	s.pruneLocked(now)

	st, ok := s.sessions[sessionID]
	if !ok {
		if len(s.sessions) >= s.maxSessions {
			s.evictOldestLocked()
		}
		st = &sessionMoodState{owner: owner}
		s.sessions[sessionID] = st
	} else if st.owner != "" && owner != "" && st.owner != owner {
		return TransitionResult{}, ErrSessionForbidden
	} else if st.owner == "" && owner != "" {
		st.owner = owner
	}

	st.lastSeen = now
	st.lastObs = obs

	if math.IsNaN(obs.FaceVisible) || obs.FaceVisible < cfg.MinFaceProb {
		st.pendingCandidate = ""
		st.pendingStreak = 0
		return TransitionResult{
			ActiveState:      st.activeState,
			SuppressedReason: SuppressedLowFaceProb,
		}, nil
	}

	candidate := strings.TrimSpace(obs.Expression)
	if candidate == "" || math.IsNaN(obs.ExpressionConfidence) || obs.ExpressionConfidence < cfg.MinConfidence {
		st.pendingCandidate = ""
		st.pendingStreak = 0
		return TransitionResult{
			ActiveState:      st.activeState,
			SuppressedReason: SuppressedLowConfidence,
		}, nil
	}

	if candidate == st.activeState {
		st.pendingCandidate = ""
		st.pendingStreak = 0
		return TransitionResult{
			ActiveState:      st.activeState,
			SuppressedReason: SuppressedUnchanged,
		}, nil
	}

	if st.pendingCandidate == candidate {
		st.pendingStreak++
	} else {
		st.pendingCandidate = candidate
		st.pendingStreak = 1
	}

	if st.pendingStreak < cfg.ConsecutiveK {
		return TransitionResult{
			ActiveState:      st.activeState,
			SuppressedReason: SuppressedHysteresisPending,
			PendingCandidate: st.pendingCandidate,
			PendingStreak:    st.pendingStreak,
		}, nil
	}

	if !st.lastTransitionAt.IsZero() && cfg.CooldownMs > 0 {
		cooldown := time.Duration(cfg.CooldownMs) * time.Millisecond
		if now.Sub(st.lastTransitionAt) < cooldown {
			return TransitionResult{
				ActiveState:      st.activeState,
				SuppressedReason: SuppressedCooldownActive,
				PendingCandidate: st.pendingCandidate,
				PendingStreak:    st.pendingStreak,
			}, nil
		}
	}

	cue := CueForObservation(obs)
	st.activeState = candidate
	st.pendingCandidate = ""
	st.pendingStreak = 0
	st.lastTransitionAt = now
	st.lastCue = cloneCue(&cue)

	return TransitionResult{
		ActiveState:   st.activeState,
		Changed:       true,
		ShouldEmitHud: true,
		HudCue:        cloneCue(&cue),
	}, nil
}

// Snapshot returns a copy of the latest conditioned mood state for sessionID.
func (s *MoodStore) Snapshot(sessionID string) (MoodSnapshot, bool) {
	return s.SnapshotForOwner("", sessionID)
}

// SnapshotForOwner returns the mood snapshot for sessionID only if it is owned
// by owner (or unowned when owner is empty).
func (s *MoodStore) SnapshotForOwner(owner, sessionID string) (MoodSnapshot, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.sessions == nil {
		return MoodSnapshot{}, false
	}
	st, ok := s.sessions[sessionID]
	if !ok {
		return MoodSnapshot{}, false
	}
	if owner != "" && st.owner != owner {
		return MoodSnapshot{}, false
	}
	return snapshotFromState(sessionID, st), true
}

// LatestSnapshotForOwner returns the most recently observed mood session
// belonging strictly to owner (never leaking another caller's session).
func (s *MoodStore) LatestSnapshotForOwner(owner string) (MoodSnapshot, bool) {
	if s == nil {
		return MoodSnapshot{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	var (
		bestID string
		best   *sessionMoodState
	)
	for id, st := range s.sessions {
		if owner != "" && st.owner != owner {
			continue
		}
		if best == nil || st.lastSeen.After(best.lastSeen) || (st.lastSeen.Equal(best.lastSeen) && id > bestID) {
			bestID = id
			best = st
		}
	}
	if best == nil {
		return MoodSnapshot{}, false
	}
	return snapshotFromState(bestID, best), true
}

func snapshotFromState(sessionID string, st *sessionMoodState) MoodSnapshot {
	return MoodSnapshot{
		SessionID:            sessionID,
		ActiveState:          st.activeState,
		PendingCandidate:     st.pendingCandidate,
		PendingStreak:        st.pendingStreak,
		FaceVisible:          st.lastObs.FaceVisible,
		ExpressionConfidence: st.lastObs.ExpressionConfidence,
		Engagement:           st.lastObs.Engagement,
		NeedsPaceSlowdown:    st.lastObs.NeedsPaceSlowdown,
		LastObservedAt:       st.lastSeen,
		LastTransitionAt:     st.lastTransitionAt,
		Cue:                  cloneCue(st.lastCue),
	}
}

// Reset removes all hysteresis state for sessionID.
func (s *MoodStore) Reset(sessionID string) {
	_ = s.ResetForOwner("", sessionID)
}

// ResetForOwner deletes sessionID only when owned by owner, returning
// ErrSessionForbidden if owned by a different caller.
func (s *MoodStore) ResetForOwner(owner, sessionID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	st, ok := s.sessions[sessionID]
	if !ok {
		return nil
	}
	if owner != "" && st.owner != "" && st.owner != owner {
		return ErrSessionForbidden
	}
	delete(s.sessions, sessionID)
	return nil
}

func (s *MoodStore) ensureInitLocked() {
	if s.maxSessions <= 0 {
		s.maxSessions = defaultMaxSessions
	}
	if s.idleTTL <= 0 {
		s.idleTTL = defaultSessionTTL
	}
	if s.sessions == nil {
		s.sessions = make(map[string]*sessionMoodState)
	}
}

func (s *MoodStore) pruneLocked(now time.Time) {
	for id, st := range s.sessions {
		if !st.lastSeen.IsZero() && now.After(st.lastSeen) && now.Sub(st.lastSeen) > s.idleTTL {
			delete(s.sessions, id)
		}
	}
}

func (s *MoodStore) evictOldestLocked() {
	var oldestID string
	var oldestTime time.Time
	first := true
	for id, st := range s.sessions {
		if first || st.lastSeen.Before(oldestTime) || (st.lastSeen.Equal(oldestTime) && id < oldestID) {
			oldestID = id
			oldestTime = st.lastSeen
			first = false
		}
	}
	if !first {
		delete(s.sessions, oldestID)
	}
}

// CueForObservation deterministically maps a listener observation to a concise
// stage-direction HUD card. Only tense_frustrated sets Urgent to true.
func CueForObservation(obs MoodObservation) HudCue {
	detail := formatCueDetail(obs)
	switch strings.TrimSpace(obs.Expression) {
	case ExpressionCalmNeutral:
		return HudCue{
			Title:  "Tone: Steady",
			Text:   "Keep a relaxed, conversational pace and natural warmth.",
			Detail: detail,
			Urgent: false,
		}
	case ExpressionEngagedUpbeat:
		return HudCue{
			Title:  "Tone: Match Energy",
			Text:   "Match their upbeat energy; keep momentum brisk and curious.",
			Detail: detail,
			Urgent: false,
		}
	case ExpressionPuzzledHesitant:
		return HudCue{
			Title:  "Tone: Clarify Gently",
			Text:   "Slow down slightly, rephrase simply, and check understanding.",
			Detail: detail,
			Urgent: false,
		}
	case ExpressionTenseFrustrated:
		return HudCue{
			Title:  "Tone: De-escalate",
			Text:   "Lower vocal tension, acknowledge friction briefly, and offer a clear next step.",
			Detail: detail,
			Urgent: true,
		}
	case ExpressionFatiguedDistracted:
		return HudCue{
			Title:  "Tone: Re-engage Lightly",
			Text:   "Keep turns concise and low-effort; offer to pause or summarize.",
			Detail: detail,
			Urgent: false,
		}
	default:
		return HudCue{
			Title:  "Tone: Neutral",
			Text:   "Stay calm, clear, and concise.",
			Detail: detail,
			Urgent: false,
		}
	}
}

func formatCueDetail(obs MoodObservation) string {
	eng := obs.Engagement
	if math.IsNaN(eng) || eng < 0 {
		eng = 0
	} else if eng > 5 {
		eng = 5
	}
	slowdown := clampUnit(obs.NeedsPaceSlowdown)
	pace := "steady pace"
	if slowdown >= 0.5 {
		pace = "slow down"
	}
	return fmt.Sprintf("engagement %.1f/5 · pace %.0f%% (%s)", eng, slowdown*100, pace)
}

func clampUnit(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func cloneCue(c *HudCue) *HudCue {
	if c == nil {
		return nil
	}
	cp := *c
	return &cp
}
