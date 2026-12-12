package apitest

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"testing"

	"github.com/torwin-job/musik/player/internal/api"
)

type enqueueResp struct {
	OK        bool `json:"ok"`
	Added     int  `json:"added"`
	SessionID string `json:"session_id"`
	Queue     []struct {
		TrackID int64 `json:"track_id"`
	} `json:"queue"`
	Tracks []struct {
		ID      int64 `json:"id"`
		Current bool  `json:"current"`
	} `json:"tracks"`
}

type startResp struct {
	SessionID string `json:"session_id"`
	Current   struct {
		ID int64 `json:"id"`
	} `json:"current"`
}

func decodeJSON(t *testing.T, rec *httptest.ResponseRecorder, out any) {
	t.Helper()
	if rec.Code != 200 {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
		t.Fatal(err)
	}
}

func startSession(t *testing.T, server *api.Server, body string) startResp {
	t.Helper()
	var out startResp
	decodeJSON(t, serve(server, jsonReq("POST", "/api/radio/start", body)), &out)
	return out
}

func enqueue(t *testing.T, server *api.Server, body string) enqueueResp {
	t.Helper()
	var out enqueueResp
	decodeJSON(t, serve(server, jsonReq("POST", "/api/session/queue", body)), &out)
	return out
}

func queueIDs(q []struct {
	TrackID int64 `json:"track_id"`
}) []int64 {
	ids := make([]int64, 0, len(q))
	for _, item := range q {
		ids = append(ids, item.TrackID)
	}
	return ids
}

func equalIDs(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// The listening queue: "end" appends, "next" jumps ahead of everything added
// earlier, and the manual list plays before the generated radio queue.
func TestEnqueueRadioListeningQueue(t *testing.T) {
	server := openTestServer(t)
	start := startSession(t, server, `{}`)
	if start.SessionID == "" || start.Current.ID == 0 {
		t.Fatalf("bad radio start: %v", start)
	}

	out := enqueue(t, server, fmt.Sprintf(
		`{"session_id":%q,"track_ids":[22],"position":"end"}`, start.SessionID))
	if !out.OK || out.Added != 1 {
		t.Fatalf("enqueue end: %+v", out)
	}

	out = enqueue(t, server, fmt.Sprintf(
		`{"session_id":%q,"track_ids":[33],"position":"next"}`, start.SessionID))
	if !out.OK || out.Added != 1 {
		t.Fatalf("enqueue next: %+v", out)
	}
	ids := queueIDs(out.Queue)
	if len(ids) < 2 || ids[0] != 33 || ids[1] != 22 {
		t.Fatalf("queue head = %v, want [33 22 ...]", ids)
	}

	// /api/now exposes the same merged queue.
	var now struct {
		Queue []struct {
			TrackID int64 `json:"track_id"`
		} `json:"queue"`
	}
	decodeJSON(t, serve(server, jsonReq("GET", "/api/now?session_id="+start.SessionID, "")), &now)
	if ids := queueIDs(now.Queue); len(ids) < 2 || ids[0] != 33 || ids[1] != 22 {
		t.Fatalf("now queue head = %v, want [33 22 ...]", ids)
	}

	// track_end consumes the manual queue before the generated one.
	var end struct {
		NextID int64 `json:"next_id"`
	}
	decodeJSON(t, serve(server, jsonReq("POST", "/api/events", fmt.Sprintf(
		`{"type":"track_end","session_id":%q,"track_id":%d}`, start.SessionID, start.Current.ID))), &end)
	if end.NextID != 33 {
		t.Fatalf("next after track_end = %d, want 33", end.NextID)
	}
}

// In a fixed session the enqueued tracks join the fixed list in place, so the
// playlist view and Advance stay consistent.
func TestEnqueueFixedSessionList(t *testing.T) {
	server := openTestServer(t)
	var out enqueueResp
	decodeJSON(t, serve(server, jsonReq("POST", "/api/play", `{"track_ids":[11,22]}`)), &out)
	if out.SessionID == "" {
		t.Fatal("no session")
	}

	out = enqueue(t, server, fmt.Sprintf(
		`{"session_id":%q,"track_ids":[33],"position":"next"}`, out.SessionID))
	got := make([]int64, 0, len(out.Tracks))
	for _, tr := range out.Tracks {
		got = append(got, tr.ID)
	}
	if !equalIDs(got, []int64{11, 33, 22}) {
		t.Fatalf("fixed list after next = %v, want [11 33 22]", got)
	}

	out = enqueue(t, server, fmt.Sprintf(
		`{"session_id":%q,"track_ids":[11],"position":"end"}`, out.SessionID))
	got = got[:0]
	for _, tr := range out.Tracks {
		got = append(got, tr.ID)
	}
	if !equalIDs(got, []int64{11, 33, 22, 11}) {
		t.Fatalf("fixed list after end = %v, want [11 33 22 11]", got)
	}
}

// Regression: enqueuing several tracks with position "next" while the current
// track is the LAST one of a fixed session panicked the player
// (index out of range in EnqueueTracks) because only one slot was reserved.
func TestEnqueueFixedSessionNextAtLastTrack(t *testing.T) {
	server := openTestServer(t)
	var out enqueueResp
	decodeJSON(t, serve(server, jsonReq("POST", "/api/play", `{"track_ids":[11,22]}`)), &out)
	if out.SessionID == "" {
		t.Fatal("no session")
	}

	// Advance to the last track (22).
	decodeJSON(t, serve(server, jsonReq("POST", "/api/events", fmt.Sprintf(
		`{"type":"track_end","session_id":%q,"track_id":11}`, out.SessionID))), &out)

	// Two tracks with "next" at the end of the list used to panic here.
	out = enqueue(t, server, fmt.Sprintf(
		`{"session_id":%q,"track_ids":[33,11],"position":"next"}`, out.SessionID))
	if !out.OK || out.Added != 2 {
		t.Fatalf("enqueue at end: %+v", out)
	}
	got := make([]int64, 0, len(out.Tracks))
	for _, tr := range out.Tracks {
		got = append(got, tr.ID)
	}
	if !equalIDs(got, []int64{11, 22, 33, 11}) {
		t.Fatalf("fixed list after next-at-end = %v, want [11 22 33 11]", got)
	}
}

func TestEnqueuePlaylistIntoQueue(t *testing.T) {
	server := openTestServer(t)
	var pl struct {
		ID int64 `json:"id"`
	}
	decodeJSON(t, serve(server, jsonReq("POST", "/api/playlists", `{"name":"Очередь"}`)), &pl)
	if pl.ID == 0 {
		t.Fatal("playlist not created")
	}
	if rec := serve(server, jsonReq("POST", fmt.Sprintf("/api/playlists/%d/tracks", pl.ID),
		`{"track_ids":[11,22]}`)); rec.Code != 200 {
		t.Fatalf("add tracks: %d %s", rec.Code, rec.Body.String())
	}

	start := startSession(t, server, `{}`)
	out := enqueue(t, server, fmt.Sprintf(
		`{"session_id":%q,"playlist_id":%d,"position":"next"}`, start.SessionID, pl.ID))
	ids := queueIDs(out.Queue)
	if len(ids) < 2 || ids[0] != 11 || ids[1] != 22 {
		t.Fatalf("queue head = %v, want [11 22 ...]", ids)
	}
}

// The manual queue survives a process-style round trip: it is persisted with
// the session row and loaded back on hydrate.
func TestEnqueuePersistsManualQueue(t *testing.T) {
	server := openTestServer(t)
	start := startSession(t, server, `{}`)
	enqueue(t, server, fmt.Sprintf(
		`{"session_id":%q,"track_ids":[22],"position":"end"}`, start.SessionID))
	flush(server)
	row, ok, err := server.Store.LoadPlaySession(start.SessionID)
	if err != nil || !ok {
		t.Fatalf("load session: ok=%v err=%v", ok, err)
	}
	if row.ManualQueueJSON == "" {
		t.Fatal("manual queue was not persisted")
	}
	var items []struct {
		TrackID int64 `json:"track_id"`
	}
	if err := json.Unmarshal([]byte(row.ManualQueueJSON), &items); err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].TrackID != 22 {
		t.Fatalf("persisted manual queue = %+v, want [22]", items)
	}
}

func TestEnqueueValidation(t *testing.T) {
	server := openTestServer(t)
	start := startSession(t, server, `{}`)

	rec := serve(server, jsonReq("POST", "/api/session/queue", fmt.Sprintf(
		`{"session_id":%q,"track_ids":[22],"position":"sideways"}`, start.SessionID)))
	if rec.Code != 400 {
		t.Fatalf("bad position: status %d", rec.Code)
	}
	rec = serve(server, jsonReq("POST", "/api/session/queue", fmt.Sprintf(
		`{"session_id":%q}`, start.SessionID)))
	if rec.Code != 400 {
		t.Fatalf("empty request: status %d", rec.Code)
	}
	rec = serve(server, jsonReq("POST", "/api/session/queue", fmt.Sprintf(
		`{"session_id":%q,"playlist_id":999999}`, start.SessionID)))
	if rec.Code != 404 {
		t.Fatalf("missing playlist: status %d", rec.Code)
	}
}

// Swipe-to-remove in the player: a radio session drops the manual item from
// the queue as the client sees it; a fixed session owns its playlist list and
// refuses removal; an index past the end is 404.
func TestSessionQueueRemove(t *testing.T) {
	server := openTestServer(t)
	start := startSession(t, server, `{}`)
	if start.SessionID == "" {
		t.Fatalf("bad radio start: %v", start)
	}
	out := enqueue(t, server, fmt.Sprintf(
		`{"session_id":%q,"track_ids":[22],"position":"end"}`, start.SessionID))
	if !out.OK || out.Added != 1 {
		t.Fatalf("enqueue: %+v", out)
	}
	before := queueIDs(out.Queue)
	if len(before) == 0 || before[0] != 22 {
		t.Fatalf("queue head = %v, want 22 first", before)
	}

	var removed enqueueResp
	decodeJSON(t, serve(server, jsonReq("DELETE", "/api/session/queue",
		fmt.Sprintf(`{"session_id":%q,"index":0}`, start.SessionID))), &removed)
	if !removed.OK {
		t.Fatalf("remove: %+v", removed)
	}
	if after := queueIDs(removed.Queue); !equalIDs(after, before[1:]) {
		t.Fatalf("queue after remove = %v, want %v", after, before[1:])
	}

	rec := serve(server, jsonReq("DELETE", "/api/session/queue",
		fmt.Sprintf(`{"session_id":%q,"index":9999}`, start.SessionID)))
	if rec.Code != 404 {
		t.Fatalf("remove past the end: status %d: %s", rec.Code, rec.Body.String())
	}

	// A fixed session list is edited as a playlist: removal is refused (409).
	var played struct {
		SessionID string `json:"session_id"`
	}
	decodeJSON(t, serve(server, jsonReq("POST", "/api/play", `{"track_ids":[22,33]}`)), &played)
	rec = serve(server, jsonReq("DELETE", "/api/session/queue",
		fmt.Sprintf(`{"session_id":%q,"index":0}`, played.SessionID)))
	if rec.Code != 409 {
		t.Fatalf("fixed session remove: status %d: %s", rec.Code, rec.Body.String())
	}
}
