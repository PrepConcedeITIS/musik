package apitest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/torwin-job/musik/player/internal/api"
)

// seedAlbumTrack puts one catalog row on a file, the way the scanner leaves it.
// An empty albumArtist means the tags carry no album credit.
func seedAlbumTrack(t *testing.T, server *api.Server, id int64, path, artist, albumArtist, album, title string) {
	t.Helper()
	if _, err := server.Store.DB.Exec(
		`INSERT INTO tracks(id, path, title, artist, album, album_artist, duration, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, NULLIF(?, ''), 180, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
		id, path, title, artist, album, albumArtist,
	); err != nil {
		t.Fatal(err)
	}
}

// writeLibraryFile puts a real file inside the test library and returns its path.
func writeLibraryFile(t *testing.T, lib, rel string) string {
	t.Helper()
	full := filepath.Join(lib, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte("audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	return full
}

// albumQuery builds the request the player button sends.
func albumQuery(values map[string]string) string {
	query := url.Values{}
	for name, value := range values {
		query.Set(name, value)
	}
	return "/api/library/albums?" + query.Encode()
}

// activeStates reports is_active for the given catalog rows, in order.
func activeStates(t *testing.T, server *api.Server, ids ...int64) []int {
	t.Helper()
	out := make([]int, 0, len(ids))
	for _, id := range ids {
		var active int
		if err := server.Store.DB.QueryRow(`SELECT is_active FROM tracks WHERE id = ?`, id).Scan(&active); err != nil {
			t.Fatal(err)
		}
		out = append(out, active)
	}
	return out
}

// TestLibraryDeleteAlbumRemovesFilesAndCatalog walks the endpoint the way the
// player button does: the album leaves the disk, the catalog, and the lists
// that pointed at it. Another album in the same library stays.
func TestLibraryDeleteAlbumRemovesFilesAndCatalog(t *testing.T) {
	server := openTestServer(t)
	lib := t.TempDir()
	server.Cfg.Library = lib

	one := writeLibraryFile(t, lib, "Artist/Delta/one.flac")
	two := writeLibraryFile(t, lib, "Artist/Delta/two.flac")
	keep := writeLibraryFile(t, lib, "Other/Keep/keep.flac")
	seedAlbumTrack(t, server, 101, one, "Artist", "", "Delta", "One")
	seedAlbumTrack(t, server, 102, two, "Artist", "", "Delta", "Two")
	seedAlbumTrack(t, server, 103, keep, "Other", "", "Keep", "Keep")

	// Personal lists point at the album: they must not outlive the files.
	for _, table := range []string{"favorites", "listen_later"} {
		if _, err := server.Store.DB.Exec(
			`INSERT INTO `+table+`(profile_id, track_id, added_at, position) VALUES (?, 101, '2026-01-01T00:00:00Z', 0)`,
			server.Store.ProfileID,
		); err != nil {
			t.Fatal(err)
		}
	}

	rec := serve(server, httptest.NewRequest(http.MethodDelete, albumQuery(map[string]string{
		"artist": "Artist", "album": "Delta",
	}), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		OK      bool              `json:"ok"`
		Tracks  int               `json:"tracks"`
		Deleted int               `json:"deleted"`
		Left    []json.RawMessage `json:"left"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.OK || out.Tracks != 2 || out.Deleted != 2 || len(out.Left) != 0 {
		t.Fatalf("unexpected result: %s", rec.Body.String())
	}

	for _, path := range []string{one, two} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("album file survived: %s (%v)", path, err)
		}
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("another album lost its file: %v", err)
	}

	// The catalog stopped serving the album, so the reloaded index dropped it.
	listed := serve(server, httptest.NewRequest(http.MethodGet, "/api/library?album=Delta", nil))
	if body := strings.TrimSpace(listed.Body.String()); body != "[]" {
		t.Fatalf("album still listed: %s", body)
	}
	var refs int
	if err := server.Store.DB.QueryRow(
		`SELECT (SELECT COUNT(*) FROM favorites WHERE track_id IN (101, 102))
             + (SELECT COUNT(*) FROM listen_later WHERE track_id IN (101, 102))`,
	).Scan(&refs); err != nil {
		t.Fatal(err)
	}
	if refs != 0 {
		t.Fatalf("%d list entry(ies) still point at deleted tracks", refs)
	}
	states := activeStates(t, server, 101, 102, 103)
	if states[0] != 0 || states[1] != 0 || states[2] != 1 {
		t.Fatalf("is_active=%v, want [0 0 1]", states)
	}
}

// TestLibraryDeleteAlbumCreditNarrowsTheMatch checks the safety property: two
// albums sharing a title are told apart by the credit, and a compilation is
// matched by its album artist rather than the track artist.
func TestLibraryDeleteAlbumCreditNarrowsTheMatch(t *testing.T) {
	server := openTestServer(t)
	lib := t.TempDir()
	server.Cfg.Library = lib

	first := writeLibraryFile(t, lib, "A/Same/one.flac")
	second := writeLibraryFile(t, lib, "B/Same/two.flac")
	compilation := writeLibraryFile(t, lib, "C/Same/three.flac")
	seedAlbumTrack(t, server, 301, first, "A", "", "Same", "One")
	seedAlbumTrack(t, server, 302, second, "B", "", "Same", "Two")
	seedAlbumTrack(t, server, 303, compilation, "C", "Various Artists", "Same", "Three")

	rec := serve(server, httptest.NewRequest(http.MethodDelete, albumQuery(map[string]string{
		"artist": "Various Artists", "album": "Same",
	}), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(compilation); !os.IsNotExist(err) {
		t.Fatalf("compilation file survived: %v", err)
	}
	for _, path := range []string{first, second} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("a same-title album lost its file: %v", err)
		}
	}
	states := activeStates(t, server, 301, 302, 303)
	if states[0] != 1 || states[1] != 1 || states[2] != 0 {
		t.Fatalf("is_active=%v, want [1 1 0]", states)
	}
}

// TestLibraryDeleteAlbumGuards covers the refusals: a file outside the library
// is reported instead of deleted, and a request that names no album does nothing.
func TestLibraryDeleteAlbumGuards(t *testing.T) {
	server := openTestServer(t)
	server.Cfg.Library = t.TempDir()

	outside := filepath.Join(t.TempDir(), "outside.flac")
	if err := os.WriteFile(outside, []byte("audio"), 0o644); err != nil {
		t.Fatal(err)
	}
	seedAlbumTrack(t, server, 201, outside, "Artist", "", "Echo", "Echo")

	rec := serve(server, httptest.NewRequest(http.MethodDelete, albumQuery(map[string]string{
		"artist": "Artist", "album": "Echo",
	}), nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Deleted int `json:"deleted"`
		Left    []struct {
			Path   string `json:"path"`
			Reason string `json:"reason"`
		} `json:"left"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Deleted != 0 || len(out.Left) != 1 || out.Left[0].Reason == "" {
		t.Fatalf("unexpected result: %s", rec.Body.String())
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("a file outside the library was deleted: %v", err)
	}

	bad := serve(server, httptest.NewRequest(http.MethodDelete, "/api/library/albums", nil))
	if bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), "album_required") {
		t.Fatalf("no album: %d %s", bad.Code, bad.Body.String())
	}
	missing := serve(server, httptest.NewRequest(http.MethodDelete, albumQuery(map[string]string{"album": "Nope"}), nil))
	if missing.Code != http.StatusNotFound || !strings.Contains(missing.Body.String(), "album_not_found") {
		t.Fatalf("unknown album: %d %s", missing.Code, missing.Body.String())
	}
}
