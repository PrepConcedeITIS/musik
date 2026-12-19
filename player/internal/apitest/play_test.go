package apitest

import (
	"encoding/json"
	"sync"
	"testing"
)

func TestFixedEdgeQueueIsEmptyArray(t *testing.T) {
	server := openTestServer(t)
	defer flush(server)

	// A single-track fixed session has nothing after the current track; the
	// queue must still serialize as [] and never as null (desktop clients
	// deserialize it as a sequence).
	rec := serve(server, jsonReq("POST", "/api/play", `{"track_id":11}`))
	if rec.Code != 200 {
		t.Fatalf("play status=%d body=%s", rec.Code, rec.Body.String())
	}
	var played struct {
		SessionID string            `json:"session_id"`
		Queue     json.RawMessage   `json:"queue"`
		Tracks    []json.RawMessage `json:"tracks"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &played); err != nil {
		t.Fatal(err)
	}
	if played.SessionID == "" || string(played.Queue) != "[]" {
		t.Fatalf("single-track play queue=%s, want [] (body=%s)", played.Queue, rec.Body.String())
	}
	if len(played.Tracks) != 1 {
		t.Fatalf("single-track play tracks=%d, want 1", len(played.Tracks))
	}

	// Finishing the only track empties the fixed queue; the event reply must
	// also carry [].
	rec = serve(server, jsonReq("POST", "/api/events",
		`{"type":"track_end","track_id":11,"session_id":"`+played.SessionID+
			`","duration_sec":180,"listened_sec":170,"reason":"completed"}`))
	if rec.Code != 200 {
		t.Fatalf("track_end status=%d body=%s", rec.Code, rec.Body.String())
	}
	var ended struct {
		Ended bool            `json:"ended"`
		Queue json.RawMessage `json:"queue"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &ended); err != nil {
		t.Fatal(err)
	}
	if !ended.Ended || string(ended.Queue) != "[]" {
		t.Fatalf("ended reply queue=%s ended=%v, want [] true (body=%s)", ended.Queue, ended.Ended, rec.Body.String())
	}

	// Jumping to the last track of a fixed list also leaves an empty queue.
	rec = serve(server, jsonReq("POST", "/api/play", `{"track_ids":[11,22]}`))
	if rec.Code != 200 {
		t.Fatalf("play list status=%d body=%s", rec.Code, rec.Body.String())
	}
	var list struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	rec = serve(server, jsonReq("POST", "/api/session/jump",
		`{"session_id":"`+list.SessionID+`","index":1}`))
	if rec.Code != 200 {
		t.Fatalf("jump status=%d body=%s", rec.Code, rec.Body.String())
	}
	var jumped struct {
		Queue json.RawMessage `json:"queue"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &jumped); err != nil {
		t.Fatal(err)
	}
	if string(jumped.Queue) != "[]" {
		t.Fatalf("jump to last track queue=%s, want [] (body=%s)", jumped.Queue, rec.Body.String())
	}
}

func TestIndependentRadioSessionsRunConcurrently(t *testing.T) {
	server := openTestServer(t)
	const clients = 8
	start := make(chan struct{})
	errs := make(chan string, clients)
	ids := make(chan string, clients)
	var wg sync.WaitGroup
	wg.Add(clients)
	for i := 0; i < clients; i++ {
		go func() {
			defer wg.Done()
			<-start
			rec := serve(server, jsonReq("POST", "/api/radio/start", `{}`))
			if rec.Code != 200 {
				errs <- rec.Body.String()
				return
			}
			var body struct {
				SessionID string `json:"session_id"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				errs <- err.Error()
				return
			}
			ids <- body.SessionID
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	close(ids)
	for err := range errs {
		t.Error(err)
	}
	seen := map[string]bool{}
	for id := range ids {
		if id == "" || seen[id] {
			t.Fatalf("bad or duplicate session id %q", id)
		}
		seen[id] = true
	}
	if len(seen) != clients {
		t.Fatalf("sessions=%d, want %d", len(seen), clients)
	}
	flush(server)
}
