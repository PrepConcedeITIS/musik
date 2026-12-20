package api

import (
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/torwin-job/musik/player/internal/library"
)

func artworkURL(id int64, has bool) string {
	if !has {
		return ""
	}
	return "/api/artwork/" + strconv.FormatInt(id, 10)
}

func (s *Server) handleArtists(w http.ResponseWriter, r *http.Request) {
	groups := library.GroupArtists(s.Idx)
	search := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	if search != "" {
		filtered := make([]library.ArtistGroup, 0, len(groups))
		for _, g := range groups {
			if strings.Contains(strings.ToLower(g.Artist), search) {
				filtered = append(filtered, g)
			}
		}
		groups = filtered
	}
	switch strings.TrimSpace(r.URL.Query().Get("sort")) {
	case "name":
		sort.SliceStable(groups, func(i, j int) bool {
			return lowerFold(groups[i].Artist) < lowerFold(groups[j].Artist)
		})
	case "random":
		shuffleSeeded(groups, queryInt(r, "seed", 0))
		// anything else keeps the default "most tracks first" order
	}
	total := int64(len(groups))
	limit := queryLimit(r, 0, 1000)
	offset := queryInt(r, "offset", 0)
	start, end := paginate(total, offset, limit)
	groups = groups[start:end]
	type row struct {
		Artist       string `json:"artist"`
		Tracks       int    `json:"tracks"`
		CoverTrackID int64  `json:"cover_track_id,omitempty"`
		Artwork      string `json:"artwork,omitempty"`
	}
	out := make([]row, 0, len(groups))
	for _, g := range groups {
		out = append(out, row{
			Artist: g.Artist, Tracks: g.Tracks, CoverTrackID: g.CoverTrackID,
			Artwork: artworkURL(g.CoverTrackID, g.HasArtwork),
		})
	}
	writeJSON(w, map[string]any{"artists": out, "count": len(out), "total": total})
}

func (s *Server) handleAlbums(w http.ResponseWriter, r *http.Request) {
	// ?artist= narrows the shelf to what the artist page lists: by default the
	// artist's own albums (the artist is the album credit — the album_artist
	// tag, else the album's primary artist), ?kind=collections the albums they
	// appear on without owning them — the «Сборники» shelf of the artist card.
	artist := strings.TrimSpace(r.URL.Query().Get("artist"))
	var groups []library.AlbumGroup
	if artist != "" {
		owned, collections := library.GroupAlbumsForArtistSplit(s.Idx, artist)
		if strings.TrimSpace(r.URL.Query().Get("kind")) == "collections" {
			groups = collections
		} else {
			groups = owned
		}
	} else {
		groups = library.GroupAlbums(s.Idx)
	}
	if queryFlag(r, "game") {
		filtered := make([]library.AlbumGroup, 0, len(groups))
		for _, g := range groups {
			if g.Game {
				filtered = append(filtered, g)
			}
		}
		groups = filtered
	}
	search := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	if search != "" {
		filtered := make([]library.AlbumGroup, 0, len(groups))
		for _, g := range groups {
			if strings.Contains(strings.ToLower(g.Album), search) ||
				strings.Contains(strings.ToLower(g.Artist), search) {
				filtered = append(filtered, g)
			}
		}
		groups = filtered
	}
	switch strings.TrimSpace(r.URL.Query().Get("sort")) {
	case "album":
		sort.SliceStable(groups, func(i, j int) bool {
			if lowerFold(groups[i].Album) != lowerFold(groups[j].Album) {
				return lowerFold(groups[i].Album) < lowerFold(groups[j].Album)
			}
			return lowerFold(groups[i].Artist) < lowerFold(groups[j].Artist)
		})
	case "artist":
		sort.SliceStable(groups, func(i, j int) bool {
			if lowerFold(groups[i].Artist) != lowerFold(groups[j].Artist) {
				return lowerFold(groups[i].Artist) < lowerFold(groups[j].Artist)
			}
			return lowerFold(groups[i].Album) < lowerFold(groups[j].Album)
		})
	case "random":
		shuffleSeeded(groups, queryInt(r, "seed", 0))
		// anything else keeps the default "most tracks first" order
	}
	total := int64(len(groups))
	limit := queryLimit(r, 0, 1000)
	offset := queryInt(r, "offset", 0)
	start, end := paginate(total, offset, limit)
	groups = groups[start:end]
	type row struct {
		Artist       string `json:"artist"`
		Album        string `json:"album"`
		Tracks       int    `json:"tracks"`
		CoverTrackID int64  `json:"cover_track_id,omitempty"`
		Artwork      string `json:"artwork,omitempty"`
		Game         bool   `json:"game,omitempty"`
	}
	out := make([]row, 0, len(groups))
	for _, g := range groups {
		out = append(out, row{
			Artist: g.Artist, Album: g.Album, Tracks: g.Tracks, CoverTrackID: g.CoverTrackID,
			Artwork: artworkURL(g.CoverTrackID, g.HasArtwork),
			Game:    g.Game,
		})
	}
	writeJSON(w, map[string]any{"albums": out, "count": len(out), "total": total})
}

func (s *Server) handleTrack(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, 400, "bad_id", "bad id")
		return
	}
	tj := s.trackJSON(id)
	if tj == nil {
		writeErr(w, 404, "not_found", "track not found")
		return
	}
	if out, ok := tj.(map[string]any); ok {
		if p, err := s.Store.TrackPassport(id); err == nil && p != nil {
			out["passport"] = p
		}
	}
	writeJSON(w, tj)
}
