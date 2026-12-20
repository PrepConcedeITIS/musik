package apitest

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"testing"

	"github.com/torwin-job/musik/player/internal/db"
	"github.com/torwin-job/musik/player/internal/index"
)

func itoa(n int) string { return strconv.Itoa(n) }

// insertCatalogTracks replaces the database catalog with a fixed set of rows.
func insertCatalogTracks(t *testing.T, store *db.DB, dir string, rows []db.TrackRow) {
	t.Helper()
	if _, err := store.Exec(`DELETE FROM tracks`); err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if _, err := store.Exec(
			`INSERT INTO tracks(id, path, title, artist, album, duration, created_at, updated_at) VALUES (?,?,?,?,?,?, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
			row.ID, row.Path, row.Title, row.Artist, row.Album, row.Duration,
		); err != nil {
			t.Fatal(err)
		}
	}
}

func libTestRows(t *testing.T, dir string) []db.TrackRow {
	t.Helper()
	return []db.TrackRow{
		{ID: 1, Path: filepath.Join(dir, "a.flac"), Title: "Zebra", Artist: "Massive Attack", Album: "Mezzanine", Duration: 180},
		{ID: 2, Path: filepath.Join(dir, "b.flac"), Title: "Apple", Artist: "Massive Attack", Album: "Protection", Duration: 180},
		{ID: 3, Path: filepath.Join(dir, "c.flac"), Title: "Mango", Artist: "Portishead", Album: "Dummy", Duration: 180},
		{ID: 4, Path: filepath.Join(dir, "d.flac"), Title: "Delta", Artist: "Boards of Canada", Album: "Geogaddi", Duration: 180},
		{ID: 5, Path: filepath.Join(dir, "e.flac"), Title: "Echo", Artist: "Boards of Canada", Album: "Geogaddi", Duration: 180},
	}
}

func libIDs(t *testing.T, rec *httptest.ResponseRecorder) []int64 {
	t.Helper()
	var rows []struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	return ids
}

func libIDsEqual(got, want []int64) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

func TestLibraryPagingAndTotal(t *testing.T) {
	server := openTestServer(t)
	insertCatalogTracks(t, server.Store.DB, t.TempDir(), libTestRows(t, t.TempDir()))

	tests := []struct {
		name      string
		query     string
		want      []int64
		wantTotal string // "" = header must not be set
	}{
		{name: "first page", query: "limit=2&offset=0", want: []int64{1, 2}, wantTotal: "5"},
		{name: "last page", query: "limit=2&offset=4", want: []int64{5}, wantTotal: "5"},
		{name: "past the end", query: "limit=2&offset=10", want: []int64{}, wantTotal: "5"},
		{name: "offset without limit", query: "offset=2", want: []int64{3, 4, 5}, wantTotal: "5"},
		{name: "plain top-n keeps natural order", query: "limit=3", want: []int64{1, 2, 3}},
		{name: "artist filter pages", query: "artist=Massive%20Attack&limit=1&offset=1", want: []int64{2}, wantTotal: "2"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			rec := serve(server, jsonReq("GET", "/api/library?"+test.query, ""))
			if rec.Code != 200 {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			if got := libIDs(t, rec); !libIDsEqual(got, test.want) {
				t.Fatalf("ids = %v, want %v", got, test.want)
			}
			total := rec.Header().Get("X-Total-Count")
			if total != test.wantTotal {
				t.Fatalf("X-Total-Count = %q, want %q", total, test.wantTotal)
			}
		})
	}
}

func TestLibrarySorts(t *testing.T) {
	server := openTestServer(t)
	dir := t.TempDir()
	insertCatalogTracks(t, server.Store.DB, dir, libTestRows(t, dir))
	for _, st := range []struct {
		id   int
		plays int
		last  string
	}{
		{3, 10, "2026-09-01T00:00:00Z"},
		{1, 5, "2026-10-01T00:00:00Z"},
	} {
		if _, err := server.Store.DB.Exec(
			`INSERT INTO track_stats(profile_id, track_id, plays, early_skips, last_played_at, updated_at) VALUES (?, ?, ?, 0, ?, '2026-01-01T00:00:00Z')`,
			server.Store.ProfileID, st.id, st.plays, st.last,
		); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		name  string
		query string
		want  []int64
	}{
		{name: "title", query: "sort=title", want: []int64{2, 4, 5, 3, 1}},
		{name: "title first page", query: "sort=title&limit=2", want: []int64{2, 4}},
		// Ties keep the artist credit as the tie-break, like the web client.
		{name: "plays", query: "sort=plays", want: []int64{3, 1, 4, 5, 2}},
		// Oldest listen first, never-played sinks to the bottom.
		{name: "stale", query: "sort=stale", want: []int64{3, 1, 2, 4, 5}},
		{name: "never", query: "sort=never", want: []int64{4, 5, 2, 1, 3}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			rec := serve(server, jsonReq("GET", "/api/library?"+test.query, ""))
			if rec.Code != 200 {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			if got := libIDs(t, rec); !libIDsEqual(got, test.want) {
				t.Fatalf("ids = %v, want %v", got, test.want)
			}
		})
	}
}

func TestLibrarySearchAndFavorites(t *testing.T) {
	server := openTestServer(t)
	dir := t.TempDir()
	insertCatalogTracks(t, server.Store.DB, dir, libTestRows(t, dir))
	for i, id := range []int64{2, 5} {
		if _, err := server.Store.DB.Exec(
			`INSERT INTO favorites(profile_id, track_id, added_at, position) VALUES (?, ?, '2026-01-01T00:00:00Z', ?)`,
			server.Store.ProfileID, id, i+1,
		); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		name      string
		query     string
		want      []int64
		wantTotal string
	}{
		{name: "search matches artist", query: "q=massive", want: []int64{1, 2}, wantTotal: "2"},
		{name: "search matches album", query: "q=geogaddi", want: []int64{4, 5}, wantTotal: "2"},
		{name: "search is case insensitive", query: "q=MANGO", want: []int64{3}, wantTotal: "1"},
		{name: "search pages", query: "q=boards&limit=1&offset=1", want: []int64{5}, wantTotal: "2"},
		{name: "favorites only", query: "fav=1", want: []int64{2, 5}, wantTotal: "2"},
		{name: "favorites with search", query: "fav=1&q=boards", want: []int64{5}, wantTotal: "1"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			rec := serve(server, jsonReq("GET", "/api/library?"+test.query, ""))
			if rec.Code != 200 {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			if got := libIDs(t, rec); !libIDsEqual(got, test.want) {
				t.Fatalf("ids = %v, want %v", got, test.want)
			}
			if total := rec.Header().Get("X-Total-Count"); total != test.wantTotal {
				t.Fatalf("X-Total-Count = %q, want %q", total, test.wantTotal)
			}
		})
	}
}

func TestLibraryRandomIsSeededAndStable(t *testing.T) {
	server := openTestServer(t)
	dir := t.TempDir()
	insertCatalogTracks(t, server.Store.DB, dir, libTestRows(t, dir))

	full := serve(server, jsonReq("GET", "/api/library?sort=random&seed=42&limit=0", ""))
	if full.Code != 200 {
		t.Fatalf("status = %d, want 200", full.Code)
	}
	base := libIDs(t, full)
	if len(base) != 5 {
		t.Fatalf("ids = %v, want 5 tracks", base)
	}

	// The same seed replays the same order.
	again := serve(server, jsonReq("GET", "/api/library?sort=random&seed=42&limit=0", ""))
	if got := libIDs(t, again); !libIDsEqual(got, base) {
		t.Fatalf("same seed changed order: %v vs %v", got, base)
	}

	// One seed is one session: pages must line up with the full listing.
	var paged []int64
	for offset := 0; offset < 5; offset += 2 {
		rec := serve(server, jsonReq("GET", "/api/library?sort=random&seed=42&limit=2&offset="+itoa(offset), ""))
		if rec.Code != 200 {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		paged = append(paged, libIDs(t, rec)...)
	}
	if !libIDsEqual(paged, base) {
		t.Fatalf("paged random = %v, want %v", paged, base)
	}

	// A different seed is a different order, but still the same catalog.
	other := serve(server, jsonReq("GET", "/api/library?sort=random&seed=7&limit=0", ""))
	otherIDs := libIDs(t, other)
	if len(otherIDs) != 5 {
		t.Fatalf("ids = %v, want 5 tracks", otherIDs)
	}
	sortedBase := append([]int64(nil), base...)
	sortedOther := append([]int64(nil), otherIDs...)
	sort.Slice(sortedBase, func(i, j int) bool { return sortedBase[i] < sortedBase[j] })
	sort.Slice(sortedOther, func(i, j int) bool { return sortedOther[i] < sortedOther[j] })
	if !libIDsEqual(sortedBase, sortedOther) {
		t.Fatalf("different seed changed the set: %v vs %v", otherIDs, base)
	}
}

func TestCatalogGroupsPaging(t *testing.T) {
	server := openTestServer(t)
	dir := t.TempDir()
	rows := make([]db.TrackRow, 0, 4)
	for _, row := range []db.TrackRow{
		{ID: 1, Title: "One", Artist: "Alpha", Album: "First", Duration: 180},
		{ID: 2, Title: "Two", Artist: "Beta", Album: "Second", Duration: 180},
		{ID: 3, Title: "Three", Artist: "Alpha", Album: "Second", Duration: 180},
		{ID: 4, Path: filepath.Join(dir, "Steam OST", "Third", "04.flac"), Title: "Four", Artist: "Gamma", Album: "Third", Duration: 180},
	} {
		if row.Path == "" {
			row.Path = filepath.Join(dir, strconv.Itoa(int(row.ID))+".flac")
		}
		row.Embedding = index.Float32Bytes([]float32{1, float32(row.ID)})
		row.Dim = 2
		rows = append(rows, row)
	}
	loadIndex(t, server, rows)

	type artistRow struct {
		Artist string `json:"artist"`
		Tracks int    `json:"tracks"`
	}
	type albumRow struct {
		Artist string `json:"artist"`
		Album  string `json:"album"`
		Game   bool   `json:"game"`
	}

	t.Run("artists default order and total", func(t *testing.T) {
		rec := serve(server, jsonReq("GET", "/api/artists", ""))
		if rec.Code != 200 {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var res struct {
			Artists []artistRow `json:"artists"`
			Count   int         `json:"count"`
			Total   int64       `json:"total"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		if res.Total != 3 || res.Count != 3 {
			t.Fatalf("total/count = %d/%d, want 3/3", res.Total, res.Count)
		}
		// Most tracks first.
		if res.Artists[0].Artist != "Alpha" || res.Artists[0].Tracks != 2 {
			t.Fatalf("first artist = %+v, want Alpha with 2 tracks", res.Artists[0])
		}
	})

	t.Run("artists page", func(t *testing.T) {
		rec := serve(server, jsonReq("GET", "/api/artists?limit=1&offset=1", ""))
		var res struct {
			Artists []artistRow `json:"artists"`
			Total   int64       `json:"total"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		if res.Total != 3 || len(res.Artists) != 1 || res.Artists[0].Artist == "Alpha" {
			t.Fatalf("page = %+v (total %d), want one non-Alpha artist", res.Artists, res.Total)
		}
	})

	t.Run("artists sort and search", func(t *testing.T) {
		rec := serve(server, jsonReq("GET", "/api/artists?sort=name", ""))
		var res struct {
			Artists []artistRow `json:"artists"`
			Total   int64       `json:"total"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		want := []string{"Alpha", "Beta", "Gamma"}
		for i := range want {
			if res.Artists[i].Artist != want[i] {
				t.Fatalf("sort=name order = %v, want %v", res.Artists, want)
			}
		}
		rec = serve(server, jsonReq("GET", "/api/artists?q=beta", ""))
		res.Artists = nil
		res.Total = 0
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		if res.Total != 1 || len(res.Artists) != 1 || res.Artists[0].Artist != "Beta" {
			t.Fatalf("q=beta = %+v (total %d), want Beta only", res.Artists, res.Total)
		}
	})

	t.Run("artists random stable", func(t *testing.T) {
		var first, second []artistRow
		for i, dst := range []*[]artistRow{&first, &second} {
			rec := serve(server, jsonReq("GET", "/api/artists?sort=random&seed=11", ""))
			var res struct {
				Artists []artistRow `json:"artists"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
				t.Fatal(err)
			}
			*dst = res.Artists
			if i == 0 && len(first) != 3 {
				t.Fatalf("artists = %v, want 3", first)
			}
		}
		for i := range first {
			if first[i].Artist != second[i].Artist {
				t.Fatalf("same seed changed order: %v vs %v", first, second)
			}
		}
	})

	t.Run("albums paging game flag and search", func(t *testing.T) {
		rec := serve(server, jsonReq("GET", "/api/albums?limit=2&offset=0", ""))
		if rec.Code != 200 {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var res struct {
			Albums []albumRow `json:"albums"`
			Total  int64      `json:"total"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		// Four albums: Alpha/First, Alpha/Second, Beta/Second and Gamma/Third —
		// the same title under two credits is two albums.
		if res.Total != 4 || len(res.Albums) != 2 {
			t.Fatalf("total/page = %d/%d, want 4/2", res.Total, len(res.Albums))
		}

		rec = serve(server, jsonReq("GET", "/api/albums?game=1", ""))
		res.Albums = nil
		res.Total = 0
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		if res.Total != 1 || len(res.Albums) != 1 || res.Albums[0].Album != "Third" || !res.Albums[0].Game {
			t.Fatalf("game=1 = %+v (total %d), want Third flagged as a game", res.Albums, res.Total)
		}

		rec = serve(server, jsonReq("GET", "/api/albums?q=second", ""))
		res.Albums = nil
		res.Total = 0
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		// "Second" is one album per album credit: Alpha/Second and Beta/Second.
		if res.Total != 2 || len(res.Albums) != 2 {
			t.Fatalf("q=second = %+v (total %d), want two albums", res.Albums, res.Total)
		}

		rec = serve(server, jsonReq("GET", "/api/albums?sort=album&limit=2&offset=2", ""))
		res.Albums = nil
		res.Total = 0
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		if res.Total != 4 || len(res.Albums) != 2 || res.Albums[0].Album != "Second" || res.Albums[1].Album != "Third" {
			t.Fatalf("sort=album page = %+v (total %d), want Second+Third", res.Albums, res.Total)
		}
	})
}

// TestAlbumsArtistFilter covers the artist page shelves: ?artist= lists the
// artist's own albums (the artist is the album credit — the album_artist tag
// or, without one, the album's primary artist), ?artist=&kind=collections
// the albums they appear on without owning them — compilations, guest and
// collaboration credits.
func TestAlbumsArtistFilter(t *testing.T) {
	server := openTestServer(t)
	dir := t.TempDir()
	rows := make([]db.TrackRow, 0, 7)
	for _, row := range []db.TrackRow{
		{ID: 1, Title: "One", Artist: "Alpha", Album: "First", Duration: 180},
		{ID: 2, Title: "Two", Artist: "Alpha", Album: "Second", Duration: 180},
		{ID: 3, Title: "Three", Artist: "Beta", Album: "Second", Duration: 180},
		{ID: 4, Path: filepath.Join(dir, "4.flac"), Title: "Four", Artist: "Alpha/Гамма", ArtistSegments: []string{"Alpha", "Гамма"}, Album: "Collab", Duration: 180},
		{ID: 5, Path: filepath.Join(dir, "Steam OST", "Game", "05.flac"), Title: "Five", Artist: "Composer", AlbumArtist: "Разные артисты", Album: "Game OST", Duration: 180},
		{ID: 6, Path: filepath.Join(dir, "6.flac"), Title: "Six", Artist: "Alpha feat. Guest", ArtistSegments: []string{"Alpha", "Guest"}, Album: "Feat", Duration: 180},
		// No stored segments: the multi-name credit falls back to the
		// scanner's separator rule when matched.
		{ID: 7, Path: filepath.Join(dir, "7.flac"), Title: "Seven", Artist: "PHARAOH; Destroy Lonely", Album: "Коллекция", Duration: 180},
	} {
		row.Embedding = index.Float32Bytes([]float32{1, float32(row.ID)})
		row.Dim = 2
		rows = append(rows, row)
	}
	loadIndex(t, server, rows)

	type albumRow struct {
		Artist string `json:"artist"`
		Album  string `json:"album"`
		Game   bool   `json:"game"`
	}
	get := func(artist, kind string) ([]albumRow, int64) {
		t.Helper()
		target := "/api/albums?artist=" + url.QueryEscape(artist)
		if kind != "" {
			target += "&kind=" + url.QueryEscape(kind)
		}
		rec := serve(server, jsonReq("GET", target, ""))
		if rec.Code != 200 {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var res struct {
			Albums []albumRow `json:"albums"`
			Total  int64      `json:"total"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		return res.Albums, res.Total
	}
	titles := func(albums []albumRow) []string {
		out := make([]string, 0, len(albums))
		for _, al := range albums {
			out = append(out, al.Album)
		}
		return out
	}

	// Alpha owns First, his credit of Second, the Collab album (its primary
	// artist) and Feat (the guest credit); he appears on no album he does
	// not own.
	albums, total := get("Alpha", "")
	if total != 4 || len(albums) != 4 {
		t.Fatalf("artist=Alpha = total %d %v, want First, Second, Collab, Feat", total, titles(albums))
	}
	if _, total = get("Alpha", "collections"); total != 0 {
		t.Fatalf("artist=Alpha&kind=collections total = %d, want 0", total)
	}
	// Beta owns his own credit of "Second" (no album_artist tag — the album
	// falls back to its primary artist); grouping is by (owner, title), so
	// his track sits in his own tile and no collection appears.
	albums, total = get("beta", "")
	if total != 1 || len(albums) != 1 || albums[0].Album != "Second" || albums[0].Artist != "Beta" {
		t.Fatalf("artist=beta = total %d %+v, want the Beta-owned Second", total, albums)
	}
	if _, total = get("beta", "collections"); total != 0 {
		t.Fatalf("artist=beta&kind=collections total = %d, want 0", total)
	}
	// The collaboration album is owned by its primary artist only; the other
	// credited segment sees it as a collection appearance.
	if _, total = get("Гамма", ""); total != 0 {
		t.Fatalf("artist=Гамма albums total = %d, want 0", total)
	}
	if albums, total = get("Гамма", "collections"); total != 1 || len(albums) != 1 || albums[0].Album != "Collab" {
		t.Fatalf("artist=Гамма&kind=collections = total %d %v, want Collab", total, titles(albums))
	}
	// The compilation answers to its album credit, flagged as a game OST;
	// its track artists appear on the collections shelf instead.
	albums, total = get("Разные артисты", "")
	if total != 1 || len(albums) != 1 || albums[0].Album != "Game OST" || !albums[0].Game || albums[0].Artist != "Разные артисты" {
		t.Fatalf("artist=Разные артисты = total %d %+v, want the game OST", total, albums)
	}
	if _, total = get("Разные артисты", "collections"); total != 0 {
		t.Fatalf("artist=Разные артисты&kind=collections total = %d, want 0", total)
	}
	if _, total = get("Composer", ""); total != 0 {
		t.Fatalf("artist=Composer albums total = %d, want 0", total)
	}
	if albums, total = get("Composer", "collections"); total != 1 || len(albums) != 1 || albums[0].Album != "Game OST" || !albums[0].Game {
		t.Fatalf("artist=Composer&kind=collections = total %d %+v, want the game OST", total, albums)
	}
	// A guest credit on someone else's album lands on the collections shelf.
	if _, total = get("Guest", ""); total != 0 {
		t.Fatalf("artist=Guest albums total = %d, want 0", total)
	}
	if albums, total = get("Guest", "collections"); total != 1 || len(albums) != 1 || albums[0].Album != "Feat" || albums[0].Artist != "Alpha" {
		t.Fatalf("artist=Guest&kind=collections = total %d %+v, want Alpha's Feat", total, albums)
	}
	// A multi-name credit without stored segments owns the album for every
	// name it carries.
	if albums, total = get("PHARAOH", ""); total != 1 || len(albums) != 1 || albums[0].Album != "Коллекция" {
		t.Fatalf("artist=PHARAOH = total %d %v, want Коллекция", total, titles(albums))
	}
	if _, total = get("PHARAOH", "collections"); total != 0 {
		t.Fatalf("artist=PHARAOH&kind=collections total = %d, want 0", total)
	}
	if albums, total = get("Destroy Lonely", ""); total != 1 || len(albums) != 1 || albums[0].Album != "Коллекция" {
		t.Fatalf("artist=Destroy Lonely = total %d %v, want Коллекция", total, titles(albums))
	}
	if _, total = get("Nobody", ""); total != 0 {
		t.Fatalf("unknown artist total = %d, want 0", total)
	}
	if _, total = get("Nobody", "collections"); total != 0 {
		t.Fatalf("unknown artist collections total = %d, want 0", total)
	}
}
