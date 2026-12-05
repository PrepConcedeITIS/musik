package api

import (
	"encoding/json"
	"net/http"

	"github.com/torwin-job/musik/player/internal/playback"
	"github.com/torwin-job/musik/player/internal/playlist"
)

// handleSessionEnqueue adds tracks, an album, or a playlist to the listening
// queue of a session. Position "next" puts them right after the currently
// playing track; "end" appends them after everything already queued. In a
// fixed session (playlist/album) the tracks join the fixed list in place, so
// the queue view stays consistent.
func (s *Server) handleSessionEnqueue(w http.ResponseWriter, r *http.Request) {
	var req struct {
		SessionID  string  `json:"session_id"`
		TrackID    int64   `json:"track_id"`
		TrackIDs   []int64 `json:"track_ids"`
		Artist     string  `json:"artist"`
		Album      string  `json:"album"`
		PlaylistID int64   `json:"playlist_id"`
		Position   string  `json:"position"`
		Name       string  `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, "bad_json", "bad json")
		return
	}
	if req.Position == "" {
		req.Position = "end"
	}
	if req.Position != "next" && req.Position != "end" {
		writeErr(w, 400, "bad_position", `position must be "next" or "end"`)
		return
	}
	sess := s.requireSession(w, r, req.SessionID)
	if sess == nil {
		return
	}
	var ids []int64
	switch {
	case req.PlaylistID != 0:
		pl, err := s.Store.GetUserPlaylist(req.PlaylistID)
		if err != nil || pl == nil {
			writeErr(w, 404, "not_found", "playlist not found")
			return
		}
		// Smart playlists carry rules instead of rows; materialize them the
		// same way /api/playlists/{id}/play does before reading the tracks.
		if pl.Type == "smart" && pl.RuleJSON != "" {
			if err := playlist.Materialize(r.Context(), s.Store, pl.ID, pl.RuleJSON); err != nil {
				writeErr(w, 500, "playlist", err.Error())
				return
			}
			pl, err = s.Store.GetUserPlaylist(req.PlaylistID)
			if err != nil {
				writeErr(w, 500, "db", err.Error())
				return
			}
			if pl == nil {
				writeErr(w, 404, "not_found", "playlist not found")
				return
			}
		}
		ids = resolvedTrackIDs(pl)
		if len(ids) == 0 {
			writeErr(w, 404, "play", playback.ErrNoTracks.Error())
			return
		}
	case req.TrackID != 0 || len(req.TrackIDs) > 0 || req.Artist != "" || req.Album != "":
		resolved, _, err := s.Play.ResolvePlayIDs(playback.PlaySpec{
			TrackID: req.TrackID, TrackIDs: req.TrackIDs,
			Artist: req.Artist, Album: req.Album, Name: req.Name,
		})
		if err != nil {
			writeErr(w, playHTTPStatus(err), "play", err.Error())
			return
		}
		ids = resolved
	default:
		writeErr(w, 400, "nothing_to_enqueue", "pass track_ids, artist/album, or playlist_id")
		return
	}
	sess.Lock()
	defer sess.Unlock()
	added := s.Play.EnqueueTracks(sess, ids, req.Position == "next")
	if added == 0 {
		writeErr(w, 422, "nothing_added", "no playable tracks to enqueue")
		return
	}
	out := s.playResponse(sess)
	out["ok"] = true
	out["added"] = added
	out["position"] = req.Position
	writeJSON(w, out)
}
