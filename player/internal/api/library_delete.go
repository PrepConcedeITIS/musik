package api

import (
	"log"
	"net/http"
	"strings"

	"github.com/torwin-job/musik/player/internal/db"
	"github.com/torwin-job/musik/player/internal/index"
	"github.com/torwin-job/musik/player/internal/library"
)

// albumFileLeft names one album file the server could not remove.
type albumFileLeft struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// handleLibraryDeleteAlbum removes one album from the library: its files under
// MUSIK_LIBRARY and its catalog rows. The route is admin-only and the player
// asks for confirmation before it calls this.
//
//	DELETE /api/library/albums?artist=<credit>&album=<title>
//
// The album is the tile the interface shows: the title plus the credit it is
// listed under (the album artist, "Various Artists" for a compilation, else the
// first credited artist). An empty artist accepts the title under any credit.
func (s *Server) handleLibraryDeleteAlbum(w http.ResponseWriter, r *http.Request) {
	album := strings.TrimSpace(r.URL.Query().Get("album"))
	artist := strings.TrimSpace(r.URL.Query().Get("artist"))
	if album == "" && artist == "" {
		writeErr(w, 400, "album_required", "укажи ?album=")
		return
	}
	root := strings.TrimSpace(s.Cfg.Library)
	if root == "" {
		writeErr(w, 500, "no_library", "MUSIK_LIBRARY не задан")
		return
	}
	catalog, err := s.Store.ListCatalogTracks()
	if err != nil {
		writeErr(w, 500, "db", err.Error())
		return
	}
	rows := make([]db.CatalogTrack, 0, 8)
	ids := make([]int64, 0, 8)
	for _, row := range catalog {
		owner := index.AlbumOwner(row.AlbumArtist, row.Artists, row.Artist)
		if !library.MatchAlbum(owner, row.Album, artist, album) {
			continue
		}
		rows = append(rows, row)
		ids = append(ids, row.ID)
	}
	if len(rows) == 0 {
		writeErr(w, 404, "album_not_found", "альбом не найден")
		return
	}

	deleted, left := s.deleteAlbumFiles(root, rows)
	// The album leaves the catalog even when a file stayed behind: an active row
	// would keep the album in the library. Files that survived are reported, and
	// the next scan brings those tracks back.
	if _, err := s.Store.DeactivateTracks(ids); err != nil {
		writeErr(w, 500, "db", err.Error())
		return
	}
	if err := s.Store.ForgetAlbumTracks(ids); err != nil {
		// Personal lists keep their entries when this fails; the album is gone.
		log.Printf("album delete: kept references to %d track(s): %v", len(ids), err)
	}
	if err := s.Reload(); err != nil {
		log.Printf("album delete: reload failed: %v", err)
	}
	writeJSON(w, map[string]any{
		"ok": true, "artist": artist, "album": album,
		"tracks": len(rows), "deleted": deleted, "left": left,
	})
}

// deleteAlbumFiles removes the album's files from the library and reports the
// ones that stayed. Deletion is per file: one locked or foreign file does not
// stop the rest of the album.
func (s *Server) deleteAlbumFiles(root string, rows []db.CatalogTrack) (int, []albumFileLeft) {
	deleted := 0
	left := make([]albumFileLeft, 0)
	for _, row := range rows {
		abs, err := library.LibraryFile(root, row.Path)
		if err == nil {
			err = library.DeleteLibraryFile(root, abs)
		}
		if err != nil {
			left = append(left, albumFileLeft{Path: row.Path, Reason: err.Error()})
			continue
		}
		deleted++
	}
	return deleted, left
}
