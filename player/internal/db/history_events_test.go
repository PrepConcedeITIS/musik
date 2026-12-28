package db

import (
	"testing"
	"time"
)

func TestHistoryEventsRangeBoundsAndNormalization(t *testing.T) {
	store, _ := openTestStore(t)
	if _, err := store.DB.Exec(
		`INSERT INTO tracks(id, path, title, artist, album, duration, created_at, updated_at)
		 VALUES (1, '/a.flac', 'Alpha', 'North', 'Album A', 180, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z'),
		        (2, '/b.flac', 'Beta', 'South', 'Album B', 200, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
	); err != nil {
		t.Fatal(err)
	}
	insert := func(track int64, ts, action, source, reason string) {
		t.Helper()
		if _, err := store.DB.Exec(`
INSERT INTO listening_history(profile_id, track_id, ts, action, source, reason, duration_sec, listened_sec)
VALUES (?,?,?,?,?,?,200,?)`,
			store.ProfileID, track, ts, action, nullStr(source), nullStr(reason), 120.0); err != nil {
			t.Fatal(err)
		}
	}
	// The window is [2026-06-01T00:00:00Z, 2026-06-08T00:00:00Z).
	insert(1, "2026-06-01T00:00:00Z", "track_start", "radio", "")             // lower bound, inclusive
	insert(1, "2026-06-03T10:00:00+00:00", "track_end", "radio", "completed") // +00:00 form, normalized out
	insert(2, "2026-06-07T23:59:59.500Z", "skip", "manual", "skipped")        // newest inside
	insert(1, "2026-06-05T08:00:00Z", "progress", "radio", "")                // heartbeat, excluded
	insert(1, "2026-06-08T00:00:00Z", "track_start", "radio", "")             // upper bound, exclusive
	insert(2, "2026-05-31T23:59:59Z", "track_start", "radio", "")             // before the window

	events, truncated, err := store.HistoryEvents(
		time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2026, 6, 8, 0, 0, 0, 0, time.UTC), 100)
	if err != nil {
		t.Fatal(err)
	}
	if truncated {
		t.Fatal("truncated with limit far above the row count")
	}
	if len(events) != 3 {
		t.Fatalf("events=%d, want 3: %+v", len(events), events)
	}
	// Newest first.
	if events[0].TrackID != 2 || events[0].Action != "skip" {
		t.Fatalf("first event = %+v, want the 2026-06-07 skip", events[0])
	}
	if events[1].Ts != "2026-06-03T10:00:00Z" {
		t.Fatalf("+00:00 row not normalized to Z: %q", events[1].Ts)
	}
	if events[1].Reason == nil || *events[1].Reason != "completed" {
		t.Fatalf("reason = %v", events[1].Reason)
	}
	if events[2].Ts != "2026-06-01T00:00:00Z" || events[2].Title != "Alpha" || events[2].Artist != "North" {
		t.Fatalf("lower-bound event = %+v", events[2])
	}
	if events[2].Source == nil || *events[2].Source != "radio" {
		t.Fatalf("source = %v", events[2].Source)
	}
	if events[0].ListenedSec == nil || *events[0].ListenedSec != 120 {
		t.Fatalf("listened_sec = %v", events[0].ListenedSec)
	}
}

func TestHistoryEventsTruncatedKeepsNewest(t *testing.T) {
	store, _ := openTestStore(t)
	if _, err := store.DB.Exec(
		`INSERT INTO tracks(id, path, title, artist, duration, created_at, updated_at)
		 VALUES (1, '/a.flac', 'Alpha', 'North', 180, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
	); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < 5; i++ {
		if _, err := store.DB.Exec(`
INSERT INTO listening_history(profile_id, track_id, ts, action)
VALUES (?,1,?,'track_start')`, store.ProfileID, base.Add(time.Duration(i)*time.Hour).Format(time.RFC3339Nano)); err != nil {
			t.Fatal(err)
		}
	}
	events, truncated, err := store.HistoryEvents(base.Add(-time.Hour), base.Add(6*time.Hour), 2)
	if err != nil {
		t.Fatal(err)
	}
	if !truncated || len(events) != 2 {
		t.Fatalf("truncated=%v len=%d, want true/2", truncated, len(events))
	}
	if events[0].Ts != base.Add(4*time.Hour).Format(time.RFC3339Nano) {
		t.Fatalf("kept newest first: %q", events[0].Ts)
	}
}
