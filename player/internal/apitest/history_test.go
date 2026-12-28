package apitest

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/torwin-job/musik/player/internal/db"
)

func TestHistoryEndpointFiltersRangeAndNormalizes(t *testing.T) {
	server := openTestServer(t)
	seed := func(track int64, ts, action string) {
		t.Helper()
		if _, err := server.Store.DB.Exec(`
INSERT INTO listening_history(profile_id, track_id, ts, action, duration_sec, listened_sec)
VALUES (?, ?, ?, ?, 180, 90)`, server.Store.ProfileID, track, ts, action); err != nil {
			t.Fatal(err)
		}
	}
	seed(11, "2026-06-01T00:00:00Z", "track_start")    // lower bound, inclusive
	seed(11, "2026-06-03T10:00:00+00:00", "track_end") // +00:00 storage form
	seed(22, "2026-06-05T08:30:00Z", "progress")       // heartbeat, excluded
	seed(22, "2026-06-07T23:00:00Z", "skip")           // newest inside
	seed(11, "2026-06-08T00:00:00Z", "track_start")    // upper bound, exclusive
	seed(33, "2026-05-20T00:00:00Z", "track_start")    // before the window

	rec := serve(server, jsonReq("GET", "/api/history?from=2026-06-01T00:00:00Z&to=2026-06-08T00:00:00Z", ""))
	if rec.Code != 200 {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		From      string            `json:"from"`
		To        string            `json:"to"`
		Truncated bool              `json:"truncated"`
		Events    []db.HistoryEvent `json:"events"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.From != "2026-06-01T00:00:00Z" || body.To != "2026-06-08T00:00:00Z" || body.Truncated {
		t.Fatalf("envelope = %+v", body)
	}
	if len(body.Events) != 3 {
		t.Fatalf("events=%d, want 3: %+v", len(body.Events), body.Events)
	}
	if body.Events[0].Action != "skip" || body.Events[0].TrackID != 22 {
		t.Fatalf("newest first broken: %+v", body.Events[0])
	}
	if body.Events[1].Ts != "2026-06-03T10:00:00Z" || body.Events[1].Title != "Track 11" {
		t.Fatalf("+00:00 row not normalized or track not joined: %+v", body.Events[1])
	}
	if body.Events[2].Ts != "2026-06-01T00:00:00Z" {
		t.Fatalf("lower bound missing: %+v", body.Events[2])
	}
	if body.Events[0].ListenedSec == nil || *body.Events[0].ListenedSec != 90 {
		t.Fatalf("listened_sec = %v", body.Events[0].ListenedSec)
	}
}

func TestHistoryEndpointDefaultsAndValidation(t *testing.T) {
	server := openTestServer(t)
	recent := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano)
	old := time.Now().UTC().AddDate(0, 0, -30).Format(time.RFC3339Nano)
	for _, ts := range []string{recent, old} {
		if _, err := server.Store.DB.Exec(`
INSERT INTO listening_history(profile_id, track_id, ts, action)
VALUES (?, 11, ?, 'track_start')`, server.Store.ProfileID, ts); err != nil {
			t.Fatal(err)
		}
	}

	// Default window: the last 7 days.
	rec := serve(server, jsonReq("GET", "/api/history", ""))
	if rec.Code != 200 {
		t.Fatalf("default status=%d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Events []db.HistoryEvent `json:"events"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Events) != 1 {
		t.Fatalf("default window events=%d, want 1 (only the recent row)", len(body.Events))
	}

	// Date-only bounds are accepted and echoed as UTC instants.
	rec = serve(server, jsonReq("GET", "/api/history?from=2020-01-01&to=2030-01-01", ""))
	if rec.Code != 200 {
		t.Fatalf("date-only status=%d", rec.Code)
	}
	body.Events = nil
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Events) != 2 {
		t.Fatalf("wide window events=%d, want 2", len(body.Events))
	}

	for _, query := range []string{
		"/api/history?from=not-a-date",
		"/api/history?to=not-a-date",
		"/api/history?from=2026-06-08T00:00:00Z&to=2026-06-01T00:00:00Z",
		"/api/history?from=2026-06-01&to=2026-06-01",
	} {
		rec = serve(server, jsonReq("GET", query, ""))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status=%d, want 400", query, rec.Code)
		}
		var apiErr struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &apiErr); err != nil {
			t.Fatal(err)
		}
		if apiErr.Code != "invalid_range" {
			t.Fatalf("%s code=%q, want invalid_range", query, apiErr.Code)
		}
	}

	for _, query := range []string{"/api/history?limit=0", "/api/history?limit=abc", "/api/history?limit=10001"} {
		rec = serve(server, jsonReq("GET", query, ""))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s status=%d, want 400", query, rec.Code)
		}
		var apiErr struct {
			Code string `json:"code"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &apiErr); err != nil {
			t.Fatal(err)
		}
		if apiErr.Code != "invalid_limit" {
			t.Fatalf("%s code=%q, want invalid_limit", query, apiErr.Code)
		}
	}
}

func TestHistoryEndpointTruncatedAndEmpty(t *testing.T) {
	server := openTestServer(t)
	for i := 0; i < 3; i++ {
		ts := time.Date(2026, 6, 1, 12+i, 0, 0, 0, time.UTC).Format(time.RFC3339Nano)
		if _, err := server.Store.DB.Exec(`
INSERT INTO listening_history(profile_id, track_id, ts, action)
VALUES (?, 11, ?, 'track_start')`, server.Store.ProfileID, ts); err != nil {
			t.Fatal(err)
		}
	}
	rec := serve(server, jsonReq("GET", "/api/history?from=2026-06-01&to=2026-06-02&limit=2", ""))
	if rec.Code != 200 {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var body struct {
		Truncated bool              `json:"truncated"`
		Events    []db.HistoryEvent `json:"events"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if !body.Truncated || len(body.Events) != 2 {
		t.Fatalf("truncated=%v len=%d, want true/2", body.Truncated, len(body.Events))
	}
	if body.Events[0].Ts < body.Events[1].Ts {
		t.Fatalf("not newest first: %q then %q", body.Events[0].Ts, body.Events[1].Ts)
	}

	// An empty window answers with an empty array, not null.
	rec = serve(server, jsonReq("GET", "/api/history?from=2020-01-01&to=2020-01-02", ""))
	if rec.Code != 200 {
		t.Fatalf("empty status=%d", rec.Code)
	}
	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	events, ok := raw["events"].([]any)
	if !ok || events == nil || len(events) != 0 {
		t.Fatalf("events=%#v, want an empty array", raw["events"])
	}
}
