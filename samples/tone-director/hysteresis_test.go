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
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestHysteresisConfigNormalize(t *testing.T) {
	defaults := (HysteresisConfig{}).Normalize()
	if defaults.MinFaceProb != DefaultMinFaceProb {
		t.Fatalf("MinFaceProb = %v, want %v", defaults.MinFaceProb, DefaultMinFaceProb)
	}
	if defaults.MinConfidence != DefaultMinConfidence {
		t.Fatalf("MinConfidence = %v, want %v", defaults.MinConfidence, DefaultMinConfidence)
	}
	if defaults.ConsecutiveK != DefaultConsecutiveK {
		t.Fatalf("ConsecutiveK = %d, want %d", defaults.ConsecutiveK, DefaultConsecutiveK)
	}
	if defaults.CooldownMs != DefaultCooldownMs {
		t.Fatalf("CooldownMs = %d, want %d", defaults.CooldownMs, DefaultCooldownMs)
	}

	clamped := (HysteresisConfig{
		MinFaceProb:   1.5,
		MinConfidence: math.NaN(),
		ConsecutiveK:  99,
		CooldownMs:    -100,
	}).Normalize()
	if clamped.MinFaceProb != 1 {
		t.Fatalf("clamped MinFaceProb = %v, want 1", clamped.MinFaceProb)
	}
	if clamped.MinConfidence != DefaultMinConfidence {
		t.Fatalf("NaN MinConfidence = %v, want %v", clamped.MinConfidence, DefaultMinConfidence)
	}
	if clamped.ConsecutiveK != MaxConsecutiveK {
		t.Fatalf("clamped ConsecutiveK = %d, want %d", clamped.ConsecutiveK, MaxConsecutiveK)
	}
	if clamped.CooldownMs != MinCooldownMs {
		t.Fatalf("clamped CooldownMs = %d, want %d", clamped.CooldownMs, MinCooldownMs)
	}

	low := (HysteresisConfig{ConsecutiveK: -3, CooldownMs: 999999}).Normalize()
	if low.ConsecutiveK != MinConsecutiveK {
		t.Fatalf("low ConsecutiveK = %d, want %d", low.ConsecutiveK, MinConsecutiveK)
	}
	if low.CooldownMs != MaxCooldownMs {
		t.Fatalf("high CooldownMs = %d, want %d", low.CooldownMs, MaxCooldownMs)
	}
}

func TestHysteresisFaceAbsentAndLowConfidenceGating(t *testing.T) {
	store := NewMoodStore()
	cfg := DefaultHysteresisConfig()
	base := time.Unix(1_700_000_000, 0)

	// First frame starts a streak for calm_neutral.
	res := store.Observe("s1", base, MoodObservation{
		FaceVisible:          0.95,
		Expression:           ExpressionCalmNeutral,
		ExpressionConfidence: 0.90,
	}, cfg)
	if res.SuppressedReason != SuppressedHysteresisPending || res.PendingStreak != 1 {
		t.Fatalf("frame 1 = %+v, want hysteresis_pending streak=1", res)
	}

	// Face-absent frame gates and clears pending streak.
	res = store.Observe("s1", base.Add(time.Second), MoodObservation{
		FaceVisible:          0.40,
		Expression:           ExpressionCalmNeutral,
		ExpressionConfidence: 0.95,
	}, cfg)
	if res.SuppressedReason != SuppressedLowFaceProb || res.Changed || res.ShouldEmitHud {
		t.Fatalf("face-absent = %+v, want low_face_prob without emit", res)
	}
	if res.PendingStreak != 0 || res.PendingCandidate != "" {
		t.Fatalf("face-absent did not reset pending streak: %+v", res)
	}

	// Confirm calm_neutral across 2 frames.
	store.Observe("s1", base.Add(2*time.Second), MoodObservation{
		FaceVisible:          0.95,
		Expression:           ExpressionCalmNeutral,
		ExpressionConfidence: 0.90,
	}, cfg)
	res = store.Observe("s1", base.Add(3*time.Second), MoodObservation{
		FaceVisible:          0.95,
		Expression:           ExpressionCalmNeutral,
		ExpressionConfidence: 0.90,
	}, cfg)
	if !res.Changed || !res.ShouldEmitHud || res.ActiveState != ExpressionCalmNeutral {
		t.Fatalf("confirm calm_neutral = %+v, want changed emit", res)
	}

	// Low confidence frame does not disturb active state.
	res = store.Observe("s1", base.Add(15*time.Second), MoodObservation{
		FaceVisible:          0.95,
		Expression:           ExpressionTenseFrustrated,
		ExpressionConfidence: 0.55,
	}, cfg)
	if res.SuppressedReason != SuppressedLowConfidence || res.ActiveState != ExpressionCalmNeutral || res.Changed {
		t.Fatalf("low-confidence = %+v, want low_confidence keeping calm_neutral", res)
	}

	// Empty expression also triggers low_confidence.
	res = store.Observe("s1", base.Add(16*time.Second), MoodObservation{
		FaceVisible:          0.95,
		Expression:           "   ",
		ExpressionConfidence: 0.99,
	}, cfg)
	if res.SuppressedReason != SuppressedLowConfidence {
		t.Fatalf("empty expression = %+v, want low_confidence", res)
	}
}

func TestHysteresisNoiseCooldownAndReconfirmation(t *testing.T) {
	store := NewMoodStore()
	cfg := HysteresisConfig{
		MinFaceProb:   0.75,
		MinConfidence: 0.70,
		ConsecutiveK:  2,
		CooldownMs:    10000,
	}
	base := time.Unix(1_700_000_000, 0)

	// Confirm initial calm_neutral state at t=1s.
	store.Observe("s1", base, MoodObservation{FaceVisible: 0.9, Expression: ExpressionCalmNeutral, ExpressionConfidence: 0.9}, cfg)
	r := store.Observe("s1", base.Add(time.Second), MoodObservation{FaceVisible: 0.9, Expression: ExpressionCalmNeutral, ExpressionConfidence: 0.9}, cfg)
	if !r.Changed || !r.ShouldEmitHud || r.HudCue == nil || r.HudCue.Urgent {
		t.Fatalf("initial confirm = %+v", r)
	}

	// Repeated calm_neutral is suppressed as unchanged.
	r = store.Observe("s1", base.Add(2*time.Second), MoodObservation{FaceVisible: 0.9, Expression: ExpressionCalmNeutral, ExpressionConfidence: 0.9}, cfg)
	if r.SuppressedReason != SuppressedUnchanged || r.Changed || r.ShouldEmitHud {
		t.Fatalf("unchanged = %+v, want unchanged", r)
	}

	// Single-frame noise spike is suppressed as hysteresis_pending.
	r = store.Observe("s1", base.Add(3*time.Second), MoodObservation{FaceVisible: 0.9, Expression: ExpressionPuzzledHesitant, ExpressionConfidence: 0.9}, cfg)
	if r.SuppressedReason != SuppressedHysteresisPending || r.PendingCandidate != ExpressionPuzzledHesitant || r.PendingStreak != 1 {
		t.Fatalf("single spike = %+v, want pending streak=1", r)
	}

	// Return to calm_neutral clears the pending candidate.
	r = store.Observe("s1", base.Add(4*time.Second), MoodObservation{FaceVisible: 0.9, Expression: ExpressionCalmNeutral, ExpressionConfidence: 0.9}, cfg)
	if r.SuppressedReason != SuppressedUnchanged || r.PendingCandidate != "" || r.PendingStreak != 0 {
		t.Fatalf("return to active = %+v, want unchanged & cleared pending", r)
	}

	// Two consecutive tense_frustrated frames inside cooldown are gated by cooldown_active.
	r = store.Observe("s1", base.Add(5*time.Second), MoodObservation{FaceVisible: 0.9, Expression: ExpressionTenseFrustrated, ExpressionConfidence: 0.9, Engagement: 2.0, NeedsPaceSlowdown: 0.8}, cfg)
	if r.SuppressedReason != SuppressedHysteresisPending || r.PendingStreak != 1 {
		t.Fatalf("tense frame 1 = %+v, want pending streak=1", r)
	}
	r = store.Observe("s1", base.Add(6*time.Second), MoodObservation{FaceVisible: 0.9, Expression: ExpressionTenseFrustrated, ExpressionConfidence: 0.9, Engagement: 2.0, NeedsPaceSlowdown: 0.8}, cfg)
	if r.SuppressedReason != SuppressedCooldownActive || r.Changed || r.ShouldEmitHud || r.ActiveState != ExpressionCalmNeutral {
		t.Fatalf("tense inside cooldown = %+v, want cooldown_active", r)
	}
	if r.PendingCandidate != ExpressionTenseFrustrated || r.PendingStreak != 2 {
		t.Fatalf("cooldown should preserve pending streak: %+v", r)
	}

	// Re-confirmation after cooldown (t=11s >= t=1s + 10s) fires transition with Urgent=true.
	r = store.Observe("s1", base.Add(11*time.Second), MoodObservation{FaceVisible: 0.9, Expression: ExpressionTenseFrustrated, ExpressionConfidence: 0.92, Engagement: 2.0, NeedsPaceSlowdown: 0.85}, cfg)
	if !r.Changed || !r.ShouldEmitHud || r.SuppressedReason != "" || r.ActiveState != ExpressionTenseFrustrated {
		t.Fatalf("post-cooldown confirm = %+v, want tense_frustrated transition", r)
	}
	if r.HudCue == nil || !r.HudCue.Urgent {
		t.Fatalf("tense_frustrated cue = %+v, want Urgent=true", r.HudCue)
	}
	if !strings.Contains(r.HudCue.Detail, "slow down") {
		t.Fatalf("cue detail = %q, want pace slowdown note", r.HudCue.Detail)
	}
}

func TestHysteresisSnapshotAndReset(t *testing.T) {
	store := NewMoodStore()
	cfg := HysteresisConfig{ConsecutiveK: 1, CooldownMs: -1}
	now := time.Unix(1_700_000_000, 0)

	if _, ok := store.Snapshot("missing"); ok {
		t.Fatal("expected Snapshot(missing) to return false")
	}

	store.Observe("sess-a", now, MoodObservation{
		FaceVisible:          0.92,
		Expression:           ExpressionEngagedUpbeat,
		ExpressionConfidence: 0.88,
		Engagement:           4.5,
		NeedsPaceSlowdown:    0.1,
	}, cfg)

	snap, ok := store.Snapshot("sess-a")
	if !ok {
		t.Fatal("expected Snapshot(sess-a) to return true")
	}
	if snap.SessionID != "sess-a" || snap.ActiveState != ExpressionEngagedUpbeat || snap.Cue == nil || snap.Cue.Urgent {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}

	// Mutating returned Cue must not affect stored state.
	snap.Cue.Title = "MUTATED"
	snap2, _ := store.Snapshot("sess-a")
	if snap2.Cue.Title == "MUTATED" {
		t.Fatal("Snapshot leaked mutable Cue pointer")
	}

	// Verify TransitionResult JSON contract uses expected camelCase field names.
	res := store.Observe("sess-a", now.Add(time.Second), MoodObservation{
		FaceVisible:          0.92,
		Expression:           ExpressionEngagedUpbeat,
		ExpressionConfidence: 0.88,
	}, cfg)
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal TransitionResult: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal TransitionResult: %v", err)
	}
	for _, key := range []string{"activeState", "changed", "shouldEmitHud", "suppressedReason", "pendingStreak"} {
		if _, exists := m[key]; !exists {
			t.Errorf("TransitionResult JSON missing key %q: %s", key, string(raw))
		}
	}

	store.Reset("sess-a")
	if _, ok := store.Snapshot("sess-a"); ok {
		t.Fatal("expected Snapshot(sess-a) to return false after Reset")
	}
}

func TestHysteresisBoundsAndTTLPruning(t *testing.T) {
	store := newMoodStoreWithLimits(2, 30*time.Minute)
	cfg := HysteresisConfig{ConsecutiveK: 1, CooldownMs: -1}
	base := time.Unix(1_700_000_000, 0)

	store.Observe("s1", base, MoodObservation{FaceVisible: 0.9, Expression: ExpressionCalmNeutral, ExpressionConfidence: 0.9}, cfg)
	store.Observe("s2", base.Add(time.Minute), MoodObservation{FaceVisible: 0.9, Expression: ExpressionCalmNeutral, ExpressionConfidence: 0.9}, cfg)
	// Adding s3 evicts oldest (s1).
	store.Observe("s3", base.Add(2*time.Minute), MoodObservation{FaceVisible: 0.9, Expression: ExpressionCalmNeutral, ExpressionConfidence: 0.9}, cfg)

	if _, ok := store.Snapshot("s1"); ok {
		t.Fatal("expected s1 to be evicted at maxSessions=2")
	}
	if _, ok := store.Snapshot("s2"); !ok {
		t.Fatal("expected s2 to remain")
	}

	// Advancing past 30m idle TTL prunes s2 and s3.
	store.Observe("s4", base.Add(35*time.Minute), MoodObservation{FaceVisible: 0.9, Expression: ExpressionCalmNeutral, ExpressionConfidence: 0.9}, cfg)
	if _, ok := store.Snapshot("s2"); ok {
		t.Fatal("expected s2 to be pruned after idle TTL")
	}
	if _, ok := store.Snapshot("s3"); ok {
		t.Fatal("expected s3 to be pruned after idle TTL")
	}
	if _, ok := store.Snapshot("s4"); !ok {
		t.Fatal("expected s4 to remain")
	}
}

func TestHysteresisCueForAllExpressions(t *testing.T) {
	cases := []struct {
		expr       string
		wantUrgent bool
	}{
		{ExpressionCalmNeutral, false},
		{ExpressionEngagedUpbeat, false},
		{ExpressionPuzzledHesitant, false},
		{ExpressionTenseFrustrated, true},
		{ExpressionFatiguedDistracted, false},
		{"unknown_expr", false},
	}

	for _, tc := range cases {
		obs := MoodObservation{
			Expression:        tc.expr,
			Engagement:        3.5,
			NeedsPaceSlowdown: 0.25,
		}
		cue := CueForObservation(obs)
		if cue.Title == "" || cue.Text == "" || cue.Detail == "" {
			t.Errorf("CueForObservation(%q) has empty fields: %+v", tc.expr, cue)
		}
		if cue.Urgent != tc.wantUrgent {
			t.Errorf("CueForObservation(%q).Urgent = %v, want %v", tc.expr, cue.Urgent, tc.wantUrgent)
		}
	}
}

func TestHysteresisConcurrentSessionsRace(t *testing.T) {
	store := NewMoodStore()
	cfg := DefaultHysteresisConfig()
	base := time.Unix(1_700_000_000, 0)
	expressions := []string{
		ExpressionCalmNeutral,
		ExpressionEngagedUpbeat,
		ExpressionPuzzledHesitant,
		ExpressionTenseFrustrated,
		ExpressionFatiguedDistracted,
	}

	var wg sync.WaitGroup
	for g := range 16 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			sessionID := fmt.Sprintf("session-%d", id)
			for i := range 50 {
				ts := base.Add(time.Duration(i*3) * time.Second)
				expr := expressions[(id+i)%len(expressions)]
				store.Observe(sessionID, ts, MoodObservation{
					FaceVisible:          0.9,
					Expression:           expr,
					ExpressionConfidence: 0.85,
					Engagement:           3.0,
					NeedsPaceSlowdown:    0.3,
				}, cfg)
				_, _ = store.Snapshot(sessionID)
				if i == 25 {
					store.Reset(sessionID)
				}
			}
		}(g)
	}
	wg.Wait()
}
