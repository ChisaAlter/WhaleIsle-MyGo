package petcare

import (
	"encoding/json"
	"testing"
	"time"
)

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return b
}

func TestSnapshotDefaultsDecayAndClamping(t *testing.T) {
	base := time.Unix(1_700_000_000, 0).UTC()

	// Empty / invalid JSON falls back to 70/70/0 and current timestamp.
	s := Snapshot(nil, base)
	if s.Satiety != 70 || s.Mood != 70 || s.Affection != 0 || s.LastTick != float64(base.UnixMilli()) {
		t.Fatalf("Snapshot(nil) = %+v, want 70/70/0 at now", s)
	}

	// Non-positive lastTick resets to now with no decay; out-of-range values clamp.
	raw := mustJSON(t, map[string]any{
		"satiety":   150.4,
		"mood":      -12.7,
		"affection": -5.2,
		"lastTick":  0,
	})
	s = Snapshot(raw, base)
	if s.Satiety != 100 || s.Mood != 0 || s.Affection != 0 || s.LastTick != float64(base.UnixMilli()) {
		t.Fatalf("Snapshot(clamped) = %+v, want 100/0/0 at now", s)
	}

	// Elapsed time: satiety decays 3/hr, mood drifts toward 62 at 8/hr, affection never decays.
	twoHoursLater := base.Add(2 * time.Hour)
	rawAbove := mustJSON(t, map[string]any{
		"satiety":   80,
		"mood":      90,
		"affection": 12.9,
		"lastTick":  base.UnixMilli(),
	})
	s = Snapshot(rawAbove, twoHoursLater)
	if s.Satiety != 74 || s.Mood != 74 || s.Affection != 12 || s.LastTick != float64(twoHoursLater.UnixMilli()) {
		t.Fatalf("Snapshot(+2h above 62) = %+v, want 74/74/12", s)
	}

	// Mood below 62 drifts upward toward 62 without overshooting.
	rawBelow := mustJSON(t, map[string]any{
		"satiety":   50,
		"mood":      58,
		"affection": 3,
		"lastTick":  base.UnixMilli(),
	})
	s = Snapshot(rawBelow, twoHoursLater)
	if s.Satiety != 44 || s.Mood != 62 || s.Affection != 3 {
		t.Fatalf("Snapshot(+2h below 62) = %+v, want 44/62/3", s)
	}

	// Decay is capped at 72 hours and satiety clamps at 0.
	tenDaysLater := base.Add(240 * time.Hour)
	rawLong := mustJSON(t, map[string]any{
		"satiety":   90,
		"mood":      100,
		"affection": 7,
		"lastTick":  base.UnixMilli(),
	})
	s = Snapshot(rawLong, tenDaysLater)
	if s.Satiety != 0 || s.Mood != 62 || s.Affection != 7 {
		t.Fatalf("Snapshot(+240h) = %+v, want 0/62/7", s)
	}
}

func TestCareActionsAndCooldowns(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	baseState := map[string]any{
		"satiety":   50,
		"mood":      50,
		"affection": 10,
		"lastTick":  now.UnixMilli(),
	}

	// FeedFile: +2 satiety, +1 mood, no affection.
	got := FeedFile(mustJSON(t, baseState), now)
	if got.Satiety != 52 || got.Mood != 51 || got.Affection != 10 {
		t.Fatalf("FeedFile = %+v, want 52/51/10", got)
	}

	// FeedFile clamps at 100.
	full := mustJSON(t, map[string]any{"satiety": 99, "mood": 100, "affection": 1, "lastTick": now.UnixMilli()})
	got = FeedFile(full, now)
	if got.Satiety != 100 || got.Mood != 100 {
		t.Fatalf("FeedFile(clamp) = %+v, want 100/100", got)
	}

	// FeedToken: +45 satiety, +12 mood, +5 affection normally.
	got = FeedToken(mustJSON(t, baseState), now)
	if got.Satiety != 95 || got.Mood != 62 || got.Affection != 15 {
		t.Fatalf("FeedToken(no cooldown) = %+v, want 95/62/15", got)
	}

	// FeedToken within 10-minute cooldown grants floor(5*0.25)=1 affection.
	recentFeed := mustJSON(t, map[string]any{
		"satiety":   50,
		"mood":      50,
		"affection": 10,
		"lastTick":  now.UnixMilli(),
		"care":      map[string]any{"feedToken": now.Add(-5 * time.Minute).UnixMilli()},
	})
	got = FeedToken(recentFeed, now)
	if got.Affection != 11 {
		t.Fatalf("FeedToken(in cooldown) affection = %v, want 11", got.Affection)
	}

	// Cooldown expires at exactly 10 minutes (600000ms) and is keyed per care kind.
	expiredFeed := mustJSON(t, map[string]any{
		"satiety":   50,
		"mood":      50,
		"affection": 10,
		"lastTick":  now.UnixMilli(),
		"care": map[string]any{
			"feedToken": now.Add(-10 * time.Minute).UnixMilli(),
			"pat":       now.Add(-1 * time.Minute).UnixMilli(),
		},
	})
	got = FeedToken(expiredFeed, now)
	if got.Affection != 15 {
		t.Fatalf("FeedToken(at 10m boundary) affection = %v, want 15", got.Affection)
	}

	// Pat: +10 mood, +4 affection normally, +1 within 10-minute cooldown.
	got = Pat(mustJSON(t, baseState), now)
	if got.Satiety != 50 || got.Mood != 60 || got.Affection != 14 {
		t.Fatalf("Pat(no cooldown) = %+v, want 50/60/14", got)
	}
	got = Pat(expiredFeed, now)
	if got.Affection != 11 {
		t.Fatalf("Pat(in cooldown) affection = %v, want 11", got.Affection)
	}

	// Wake: -7 mood, clamped at 0.
	got = Wake(mustJSON(t, baseState), now)
	if got.Satiety != 50 || got.Mood != 43 || got.Affection != 10 {
		t.Fatalf("Wake = %+v, want 50/43/10", got)
	}
	lowMood := mustJSON(t, map[string]any{"satiety": 50, "mood": 4, "affection": 10, "lastTick": now.UnixMilli()})
	got = Wake(lowMood, now)
	if got.Mood != 0 {
		t.Fatalf("Wake(clamp) mood = %v, want 0", got.Mood)
	}
}

func TestPokeAndThrow(t *testing.T) {
	now := time.Unix(1_700_000_000, 0).UTC()
	base := mustJSON(t, map[string]any{
		"satiety":   60,
		"mood":      50,
		"affection": 5,
		"lastTick":  now.UnixMilli(),
	})

	// Poke: +2 mood, +1 affection.
	got := Poke(base, now)
	if got.Satiety != 60 || got.Mood != 52 || got.Affection != 6 {
		t.Fatalf("Poke = %+v, want 60/52/6", got)
	}

	// Poke within cooldown grants floor(1*0.25)=0 affection.
	pokeCooldown := mustJSON(t, map[string]any{
		"satiety":   60,
		"mood":      50,
		"affection": 5,
		"lastTick":  now.UnixMilli(),
		"care":      map[string]any{"poke": now.Add(-2 * time.Minute).UnixMilli()},
	})
	got = Poke(pokeCooldown, now)
	if got.Mood != 52 || got.Affection != 5 {
		t.Fatalf("Poke(cooldown) = %+v, want mood 52 affection 5", got)
	}

	// Throw: -9 mood, +1 affection.
	got = Throw(base, now)
	if got.Satiety != 60 || got.Mood != 41 || got.Affection != 6 {
		t.Fatalf("Throw = %+v, want 60/41/6", got)
	}

	// Throw within cooldown grants 0 affection and clamps mood at 0.
	throwCooldown := mustJSON(t, map[string]any{
		"satiety":   60,
		"mood":      5,
		"affection": 5,
		"lastTick":  now.UnixMilli(),
		"care":      map[string]any{"throw": now.Add(-2 * time.Minute).UnixMilli()},
	})
	got = Throw(throwCooldown, now)
	if got.Mood != 0 || got.Affection != 5 {
		t.Fatalf("Throw(cooldown) = %+v, want mood 0 affection 5", got)
	}
}
