package apitest

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/torwin-job/musik/player/internal/db"
	"github.com/torwin-job/musik/player/internal/index"
)

// After a fixed queue (an album) runs dry, clients hand over to a radio
// seeded with the finished album (web: queueHandoffSeed, mobile:
// queueRadioHandoff). The hand-off must not resume the track that just
// ended: a bare track seed starts the radio FROM that very track, and the
// clients would not restart the already-loaded ended element — the radio
// would "open" silently. The album-seeded radio continues with other music.
func TestAlbumEndHandoffRadioContinuesWithOtherMusic(t *testing.T) {
	server := openTestServer(t)
	// Extend the 3-track fixture with a second album the radio can move to.
	rows := []db.TrackRow{
		{ID: 11, Title: "Track 11", Artist: "Artist", Album: "Album", Duration: 180, Embedding: index.Float32Bytes([]float32{1, 11}), Dim: 2},
		{ID: 22, Title: "Track 22", Artist: "Artist", Album: "Album", Duration: 180, Embedding: index.Float32Bytes([]float32{1, 22}), Dim: 2},
		{ID: 33, Title: "Track 33", Artist: "Artist", Album: "Album", Duration: 180, Embedding: index.Float32Bytes([]float32{1, 33}), Dim: 2},
		{ID: 44, Title: "Track 44", Artist: "Other", Album: "Other", Duration: 180, Embedding: index.Float32Bytes([]float32{-1, 44}), Dim: 2},
		{ID: 55, Title: "Track 55", Artist: "Other", Album: "Other", Duration: 180, Embedding: index.Float32Bytes([]float32{-1, 55}), Dim: 2},
	}
	for _, r := range rows {
		r.Path = filepath.Join(filepath.Dir(server.Cfg.DBPath), fmt.Sprintf("missing-%d.flac", r.ID))
	}
	loadIndex(t, server, rows)

	rec := serve(server, jsonReq("POST", "/api/play", `{"album":"Album","artist":"Artist"}`))
	if rec.Code != 200 {
		t.Fatalf("play status=%d body=%s", rec.Code, rec.Body.String())
	}
	var play struct {
		SessionID string `json:"session_id"`
		Count     int    `json:"count"`
		Current   *struct {
			ID int64 `json:"id"`
		} `json:"current"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &play); err != nil {
		t.Fatal(err)
	}
	if play.Count != 3 {
		t.Fatalf("fixed queue count=%d, want the 3-track album", play.Count)
	}
	session := play.SessionID
	cur := play.Current.ID

	// Play through the album exactly like a client does: track_start, then
	// track_end, following the server's next.
	started := map[int64]bool{}
	for i := 0; i < 6; i++ {
		if !started[cur] {
			body := fmt.Sprintf(`{"type":"track_start","session_id":%q,"track_id":%d,"event_id":"start-%d"}`, session, cur, cur)
			if rec := serve(server, jsonReq("POST", "/api/events", body)); rec.Code != 200 {
				t.Fatalf("track_start %d status=%d body=%s", cur, rec.Code, rec.Body.String())
			}
			started[cur] = true
		}
		body := fmt.Sprintf(`{"type":"track_end","session_id":%q,"track_id":%d,"reason":"completed","event_id":"end-%d"}`, session, cur, i)
		rec = serve(server, jsonReq("POST", "/api/events", body))
		if rec.Code != 200 {
			t.Fatalf("track_end %d status=%d body=%s", cur, rec.Code, rec.Body.String())
		}
		var ev struct {
			NextID int64 `json:"next_id"`
			Ended  bool  `json:"ended"`
			Next   *struct {
				ID int64 `json:"id"`
			} `json:"next"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &ev); err != nil {
			t.Fatal(err)
		}
		if ev.Ended {
			t.Logf("album ended after track %d", cur)
			break
		}
		if ev.NextID == 0 || ev.Next == nil {
			t.Fatalf("track_end %d: no next and not ended: %s", cur, rec.Body.String())
		}
		cur = ev.Next.ID
	}

	// Hand-off as the clients do it now: radio seeded with the finished
	// album (artist + album), not with the finished track id.
	rec = serve(server, jsonReq("POST", "/api/radio/start", `{"seed_artist":"Artist","seed_album":"Album"}`))
	if rec.Code != 200 {
		t.Fatalf("radio start status=%d body=%s", rec.Code, rec.Body.String())
	}
	var radio struct {
		Mode    string `json:"mode"`
		Current *struct {
			ID int64 `json:"id"`
		} `json:"current"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &radio); err != nil {
		t.Fatal(err)
	}
	if radio.Mode != "radio" {
		t.Fatalf("hand-off mode=%q, want radio (body=%s)", radio.Mode, rec.Body.String())
	}
	if radio.Current == nil {
		t.Fatal("hand-off radio returned no current track")
	}
	t.Logf("hand-off radio current=%d (finished album tracks: 11,22,33)", radio.Current.ID)
	if radio.Current.ID == 11 || radio.Current.ID == 22 || radio.Current.ID == 33 {
		t.Fatalf("hand-off radio resumed the finished album (current=%d); it must continue with other music", radio.Current.ID)
	}
}
