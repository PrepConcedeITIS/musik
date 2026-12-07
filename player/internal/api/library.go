package api

import (
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/torwin-job/musik/player/internal/library"
)

// libraryRow is one track of the flat /api/library listing. Both the database
// catalog path and the in-memory index path fill the same shape.
type libraryRow struct {
	ID      int64    `json:"id"`
	Artist  string   `json:"artist"`
	Artists []string `json:"artists,omitempty"`
	// AlbumArtist lists a compilation track under its album credit.
	AlbumArtist  string  `json:"album_artist,omitempty"`
	Title        string  `json:"title"`
	Album        string  `json:"album"`
	Duration     float64 `json:"duration"`
	Cluster      int     `json:"cluster_id"`
	Artwork      string  `json:"artwork,omitempty"`
	Ready        bool    `json:"ready"`
	Status       string  `json:"status,omitempty"`
	Plays        int     `json:"plays"`
	EarlySkips   int     `json:"early_skips"`
	LastPlayedAt string  `json:"last_played_at,omitempty"`
}

// sortLibraryRows orders a matched listing. sortKey matches the web client's
// catalog sorts: artist (the default catalog sort), title, album, plays,
// stale, never, or random — a seeded shuffle, so one seed is one stable
// browsing session. An unknown or empty key keeps the natural id order.
func sortLibraryRows(rows []libraryRow, sortKey string, seed int64) {
	switch sortKey {
	case "", "artist":
		if sortKey == "" {
			return
		}
		sort.SliceStable(rows, func(i, j int) bool {
			a, b := &rows[i], &rows[j]
			if lowerFold(a.Artist) != lowerFold(b.Artist) {
				return lowerFold(a.Artist) < lowerFold(b.Artist)
			}
			if lowerFold(a.Album) != lowerFold(b.Album) {
				return lowerFold(a.Album) < lowerFold(b.Album)
			}
			return lowerFold(a.Title) < lowerFold(b.Title)
		})
	case "random":
		shuffleSeeded(rows, seed)
	case "title":
		sort.SliceStable(rows, func(i, j int) bool {
			a, b := &rows[i], &rows[j]
			if lowerFold(a.Title) != lowerFold(b.Title) {
				return lowerFold(a.Title) < lowerFold(b.Title)
			}
			return lowerFold(a.Artist) < lowerFold(b.Artist)
		})
	case "album":
		sort.SliceStable(rows, func(i, j int) bool {
			a, b := &rows[i], &rows[j]
			if lowerFold(a.Album) != lowerFold(b.Album) {
				return lowerFold(a.Album) < lowerFold(b.Album)
			}
			if lowerFold(a.Artist) != lowerFold(b.Artist) {
				return lowerFold(a.Artist) < lowerFold(b.Artist)
			}
			return lowerFold(a.Title) < lowerFold(b.Title)
		})
	case "plays":
		sort.SliceStable(rows, func(i, j int) bool {
			a, b := &rows[i], &rows[j]
			if a.Plays != b.Plays {
				return a.Plays > b.Plays
			}
			return lowerFold(a.Artist) < lowerFold(b.Artist)
		})
	case "stale":
		sort.SliceStable(rows, func(i, j int) bool {
			a, b := &rows[i], &rows[j]
			// Never played sinks to the bottom, then oldest last-play first.
			if (a.LastPlayedAt == "") != (b.LastPlayedAt == "") {
				return a.LastPlayedAt != ""
			}
			if a.LastPlayedAt != b.LastPlayedAt {
				return a.LastPlayedAt < b.LastPlayedAt
			}
			return lowerFold(a.Title) < lowerFold(b.Title)
		})
	case "never":
		sort.SliceStable(rows, func(i, j int) bool {
			a, b := &rows[i], &rows[j]
			if (a.Plays == 0) != (b.Plays == 0) {
				return a.Plays == 0
			}
			return lowerFold(a.Artist) < lowerFold(b.Artist)
		})
	default:
		return
	}
}

func (s *Server) handleLibrary(w http.ResponseWriter, r *http.Request) {
	artist := strings.TrimSpace(r.URL.Query().Get("artist"))
	album := strings.TrimSpace(r.URL.Query().Get("album"))
	search := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	sortKey := strings.TrimSpace(r.URL.Query().Get("sort"))
	favOnly := queryFlag(r, "fav")
	offset := queryInt(r, "offset", 0)
	seed := queryInt(r, "seed", 0)
	limit := queryLimit(r, 0, 2000)

	var favIDs map[int64]bool
	if favOnly {
		favs, err := s.Store.FavoritesList()
		if err != nil {
			writeErr(w, 500, "db", err.Error())
			return
		}
		favIDs = make(map[int64]bool, len(favs))
		for _, f := range favs {
			favIDs[f.TrackID] = true
		}
	}

	match := func(id int64, gotArtist string, gotSegments []string, gotAlbumArtist, gotAlbum, gotTitle string) bool {
		if !library.MatchArtistAlbum(gotArtist, gotSegments, gotAlbumArtist, gotAlbum, artist, album) {
			return false
		}
		if favOnly && !favIDs[id] {
			return false
		}
		if search != "" {
			fields := append([]string{gotArtist, gotTitle, gotAlbum, gotAlbumArtist}, gotSegments...)
			if !matchAnyQuery(search, fields...) {
				return false
			}
		}
		return true
	}

	// A limited scan is only safe for a plain top-N listing: sorting,
	// searching, favourites, random and paging all need every match. The
	// offset parameter counts as paging even when it is explicitly 0, so
	// the total stays knowable.
	needFull := artist != "" || album != "" || search != "" || favOnly || sortKey != "" ||
		strings.TrimSpace(r.URL.Query().Get("offset")) != ""
	scanLimit := 0
	if !needFull {
		scanLimit = limit
	}

	collect := func() ([]libraryRow, error) {
		out := []libraryRow{}
		catalog, err := s.Store.ListCatalogTracksLimit(scanLimit)
		if err != nil {
			return nil, err
		}
		if len(catalog) > 0 {
			for _, m := range catalog {
				if !match(m.ID, m.Artist, m.Artists, m.AlbumArtist, m.Album, m.Title) {
					continue
				}
				art := ""
				if m.Artwork != "" {
					art = "/api/artwork/" + strconv.FormatInt(m.ID, 10)
				}
				out = append(out, libraryRow{
					ID: m.ID, Artist: m.Artist, Artists: m.Artists, AlbumArtist: m.AlbumArtist, Title: m.Title, Album: m.Album,
					Duration: m.Duration, Cluster: m.Cluster, Artwork: art,
					Ready: m.Status == "ready", Status: m.Status,
					Plays: m.Plays, EarlySkips: m.EarlySkips, LastPlayedAt: m.LastPlayedAt,
				})
				if !needFull && limit > 0 && len(out) >= limit {
					break
				}
			}
			return out, nil
		}
		if s.Idx == nil {
			return out, nil
		}
		n := s.Idx.Size()
		for i := 0; i < n; i++ {
			m := s.Idx.MetaAt(i)
			if !match(m.ID, m.Artist, m.Artists, m.AlbumArtist, m.Album, m.Title) {
				continue
			}
			art := ""
			if m.ArtworkPath != "" {
				art = "/api/artwork/" + strconv.FormatInt(m.ID, 10)
			}
			last := ""
			if !m.LastPlayedAt.IsZero() {
				last = m.LastPlayedAt.UTC().Format(time.RFC3339Nano)
			}
			out = append(out, libraryRow{
				ID: m.ID, Artist: m.Artist, Artists: m.Artists, AlbumArtist: m.AlbumArtist, Title: m.Title, Album: m.Album,
				Duration: m.Duration, Cluster: m.ClusterID, Artwork: art,
				Ready: true, Status: "ready",
				Plays: m.Plays, EarlySkips: m.EarlySkips, LastPlayedAt: last,
			})
			if !needFull && limit > 0 && len(out) >= limit {
				break
			}
		}
		return out, nil
	}

	rows, err := collect()
	if err != nil {
		writeErr(w, 500, "db", err.Error())
		return
	}
	total := int64(len(rows))
	if needFull || limit == 0 {
		// The full match set is known: tell the client so it can page.
		w.Header().Set("X-Total-Count", strconv.FormatInt(total, 10))
	}
	sortLibraryRows(rows, sortKey, seed)
	if offset > 0 || (limit > 0 && needFull) {
		start, end := paginate(total, offset, limit)
		rows = rows[start:end]
	}
	writeJSON(w, rows)
}

func (s *Server) handleReload(w http.ResponseWriter, r *http.Request) {
	// Auth gate skips /api/reload so the worker can call it; still require
	// loopback or a valid session/Bearer when auth is enabled.
	if s.Auth != nil && s.Auth.Cfg.Enabled() && !s.Auth.Authorized(r) && !isLoopback(r) {
		writeErr(w, 401, "auth_required", "unauthorized")
		return
	}
	if err := s.Reload(); err != nil {
		writeErr(w, 500, "reload", err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "tracks": s.TrackCount()})
}

func isLoopback(r *http.Request) bool {
	host := r.RemoteAddr
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ip := net.ParseIP(host)
	return host == "localhost" || (ip != nil && ip.IsLoopback())
}

func (s *Server) Reload() error {
	if err := s.App.Reload(); err != nil {
		return err
	}
	return s.reloadProfiles()
}

// TrackCount is the shared catalog size. In single-user mode the playback
// index is that catalog plus this profile's counters, so its size matches.
func (s *Server) TrackCount() int {
	n, _ := s.catalogStats()
	return n
}

func (s *Server) catalogStats() (tracks, dim int) {
	if s.Idx != nil {
		return s.Idx.Size(), s.Idx.Dim()
	}
	if s.App == nil || s.App.Catalog == nil {
		return 0, 0
	}
	cat, err := s.App.Catalog.Current()
	if err != nil || cat == nil {
		return 0, 0
	}
	return cat.Size(), cat.Dim()
}
