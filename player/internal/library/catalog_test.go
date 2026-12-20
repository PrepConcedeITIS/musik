package library

import (
	"strings"
	"testing"

	"github.com/torwin-job/musik/player/internal/config"
	"github.com/torwin-job/musik/player/internal/db"
	"github.com/torwin-job/musik/player/internal/index"
)

func testIndex(t *testing.T, rows []db.TrackRow) *index.Index {
	t.Helper()
	idx := index.New(config.Config{})
	if err := idx.Load(rows); err != nil {
		t.Fatal(err)
	}
	return idx
}

func vec(id int64) []byte {
	return index.Float32Bytes([]float32{1, float32(id)})
}

func artistTracks(groups []ArtistGroup, name string) int {
	for _, g := range groups {
		if strings.EqualFold(g.Artist, name) {
			return g.Tracks
		}
	}
	return 0
}

func TestMatchArtistAlbum(t *testing.T) {
	// A compilation track matches its album credit as well as its own artist.
	if !MatchArtistAlbum("Foxmelody", nil, "Разные артисты", "Силовая тренировка", "разные артисты", "Силовая тренировка") {
		t.Fatal("compilation track must match its album artist")
	}
	if !MatchArtistAlbum("Foxmelody", nil, "Разные артисты", "Силовая тренировка", "Foxmelody", "") {
		t.Fatal("compilation track must still match its own artist")
	}
	if !MatchArtistAlbum("Massive Attack", nil, "", "Mezzanine", " massive attack ", "") {
		t.Fatal("artist match should be case-insensitive")
	}
	if MatchArtistAlbum("Massive Attack", nil, "", "Protection", "Massive Attack", "mezzanine") {
		t.Fatal("album mismatch should fail")
	}
	if !MatchArtistAlbum("Portishead", nil, "", "Dummy", "", "") {
		t.Fatal("empty filters should match")
	}
	// A stored collaborator segment matches its performer.
	if !MatchArtistAlbum("Thomas/БИ-2/Сплин", []string{"Thomas", "БИ-2", "Сплин"}, "", "Fellini 2001 Tour", "Сплин", "") {
		t.Fatal("collaboration should match a stored segment")
	}
	// A band name is stored whole and must not match a separator part.
	if MatchArtistAlbum("Король и Шут", []string{"Король и Шут"}, "", "Ангел-Демон", "Король", "") {
		t.Fatal("band name should not match on a part")
	}
	if !MatchArtistAlbum("Король и Шут", []string{"Король и Шут"}, "", "Ангел-Демон", "Король и Шут", "") {
		t.Fatal("band name should match as a whole")
	}
	// Rows without a stored split fall back to the scanner's separator rule:
	// "A; B" answers to "B" as well as to the whole label…
	if !MatchArtistAlbum("PHARAOH; Destroy Lonely", nil, "", "", "Destroy Lonely", "") {
		t.Fatal("unsplit multi-name credit should match its second name")
	}
	if !MatchArtistAlbum("PHARAOH; Destroy Lonely", nil, "", "", "PHARAOH", "") {
		t.Fatal("unsplit multi-name credit should match its first name")
	}
	if MatchArtistAlbum("PHARAOH; Destroy Lonely", nil, "", "", "Lonely", "") {
		t.Fatal("matching stays on whole names, not substrings")
	}
	// …but "&" and «и» never split, and a stored split wins over guessing.
	if MatchArtistAlbum("Simon & Garfunkel", nil, "", "", "Simon", "") {
		t.Fatal("& is not a separator")
	}
	if MatchArtistAlbum("A/Гамма", []string{"A"}, "", "", "Гамма", "") {
		t.Fatal("a stored split should not be re-guessed from the raw label")
	}
}

func TestGroupArtistsAndAlbums(t *testing.T) {
	idx := testIndex(t, []db.TrackRow{
		{ID: 1, Title: "One", Artist: "Massive Attack", Album: "Mezzanine", Embedding: vec(1), Dim: 2, ArtworkPath: "/a.png"},
		{ID: 2, Title: "Two", Artist: "Massive Attack", Album: "Protection", Embedding: vec(2), Dim: 2},
		{ID: 3, Title: "Three", Artist: "Portishead", Album: "Dummy", Embedding: vec(3), Dim: 2},
		{ID: 4, Title: "Four", Artist: "", Album: "", Embedding: vec(4), Dim: 2},
		{ID: 5, Title: "Five", Artist: "Linkin Park", Album: "Meteora", Embedding: vec(5), Dim: 2},
		{ID: 6, Title: "Six", Artist: "Linkin Park & Jay-Z", ArtistSegments: []string{"Linkin Park & Jay-Z"}, Album: "Collision Course", Embedding: vec(6), Dim: 2},
		{ID: 7, Title: "Seven", Artist: "Thomas/БИ-2/Сплин", ArtistSegments: []string{"Thomas", "БИ-2", "Сплин"}, Album: "Fellini 2001 Tour", Embedding: vec(7), Dim: 2},
		{ID: 8, Title: "Eight", Artist: "Король и Шут", ArtistSegments: []string{"Король и Шут"}, Album: "Ангел-Демон", Embedding: vec(8), Dim: 2},
		{ID: 9, Title: "Nine", Artist: "БИ-2", Album: "Город золота", Embedding: vec(9), Dim: 2},
		{ID: 10, Title: "Ten", Artist: "Сплин", Album: "Гранатовый альбом", Embedding: vec(10), Dim: 2},
	})

	artists := GroupArtists(idx)
	// Massive Attack, Portishead, Unknown, Linkin Park, "Linkin Park & Jay-Z",
	// Thomas, БИ-2, Сплин and Король и Шут — every stored segment, and amp/band
	// names kept whole.
	want := []string{
		"Massive Attack", "Portishead", "Unknown", "Linkin Park", "Linkin Park & Jay-Z",
		"Thomas", "БИ-2", "Сплин", "Король и Шут",
	}
	if len(artists) != len(want) {
		t.Fatalf("artists=%d, want %d: %+v", len(artists), len(want), artists)
	}
	for _, name := range want {
		if artistTracks(artists, name) == 0 {
			t.Fatalf("missing artist group %q in %+v", name, artists)
		}
	}
	if n := artistTracks(artists, "Massive Attack"); n != 2 {
		t.Fatalf("Massive Attack tracks=%d, want 2", n)
	}
	if n := artistTracks(artists, "Linkin Park"); n != 1 {
		t.Fatalf("Linkin Park tracks=%d, want 1 (the & credit is not split)", n)
	}
	if artistTracks(artists, "Jay-Z") != 0 {
		t.Fatalf("Jay-Z should not appear: & is not a separator")
	}
	if n := artistTracks(artists, "БИ-2"); n != 2 || artistTracks(artists, "Сплин") != 2 {
		t.Fatalf("Би-2/Сплин groups wrong: %+v", artists)
	}
	if n := artistTracks(artists, "Король"); n != 0 {
		t.Fatalf("Король group=%d, want 0 (band name must stay whole)", n)
	}

	albums := GroupAlbums(idx)
	if len(albums) != 9 {
		t.Fatalf("albums=%d, want 9: %+v", len(albums), albums)
	}
	byAlbum := map[string]AlbumGroup{}
	for _, al := range albums {
		byAlbum[al.Album] = al
	}
	if g := byAlbum["Collision Course"]; g.Artist != "Linkin Park & Jay-Z" || g.Tracks != 1 {
		t.Fatalf("Collision Course grouped as %+v", g)
	}
	if g := byAlbum["Fellini 2001 Tour"]; g.Artist != "Thomas" || g.Tracks != 1 {
		t.Fatalf("Fellini 2001 Tour grouped as %+v", g)
	}
	if g := byAlbum["Ангел-Демон"]; g.Artist != "Король и Шут" {
		t.Fatalf("Ангел-Демон grouped as %+v", g)
	}
	covered := false
	for _, g := range artists {
		if g.HasArtwork && strings.EqualFold(g.Artist, "Massive Attack") {
			covered = true
		}
	}
	if !covered {
		t.Fatalf("Massive Attack group should carry the cover: %+v", artists)
	}
}

func TestGroupAlbumsForArtistSplit(t *testing.T) {
	idx := testIndex(t, []db.TrackRow{
		{ID: 1, Title: "One", Artist: "Alpha", Album: "First", Embedding: vec(1), Dim: 2},
		{ID: 2, Title: "Two", Artist: "Alpha", Album: "Second", Embedding: vec(2), Dim: 2, ArtworkPath: "/a.png"},
		{ID: 3, Title: "Three", Artist: "Beta", Album: "Second", Embedding: vec(3), Dim: 2},
		{ID: 4, Title: "Four", Artist: "Thomas/Сплин", ArtistSegments: []string{"Thomas", "Сплин"}, Album: "Fellini", Embedding: vec(4), Dim: 2},
		{ID: 5, Title: "Five", Artist: "Foxmelody", AlbumArtist: "Разные артисты", Album: "Compilation", Embedding: vec(5), Dim: 2},
		{ID: 6, Title: "Six", Artist: "Jogger", AlbumArtist: "Разные артисты", Album: "Compilation", Path: "/music/Steam OST/Compilation/06.mp3", Embedding: vec(6), Dim: 2},
		// A multi-name credit the scan never split (no artist_segments): the
		// separator rule makes every name it carries an album artist.
		{ID: 7, Title: "Seven", Artist: "PHARAOH; Destroy Lonely", Album: "Коллекция", Embedding: vec(7), Dim: 2},
		// A multi-name album tag owns the album for every name it carries.
		{ID: 8, Title: "Eight", Artist: "Composer", AlbumArtist: "VA; Crew", Album: "Crew OST", Embedding: vec(8), Dim: 2},
	})
	// The album credit decides the «Альбомы» shelf: Alpha owns First and his
	// Second (grouping is by (owner, title) exactly as in GroupAlbums, so
	// "Second" is one album per credit: Alpha's tile carries his track only),
	// case-insensitively and trimmed. Equal counts order alphabetically.
	owned, collections := GroupAlbumsForArtistSplit(idx, " alpha ")
	if len(owned) != 2 || owned[0].Album != "First" || owned[0].Tracks != 1 ||
		owned[1].Album != "Second" || owned[1].Tracks != 1 || !owned[1].HasArtwork {
		t.Fatalf("alpha owned = %+v, want First(1 track)+Second(1 track, artwork)", owned)
	}
	if len(collections) != 0 {
		t.Fatalf("alpha collections = %+v, want none", collections)
	}
	// A collaboration album without an album_artist tag belongs to its owner
	// only; every other credited segment appears on the «Сборники» shelf.
	owned, collections = GroupAlbumsForArtistSplit(idx, "Thomas")
	if len(owned) != 1 || owned[0].Album != "Fellini" || owned[0].Artist != "Thomas" {
		t.Fatalf("Thomas owned = %+v, want the Fellini album", owned)
	}
	if len(collections) != 0 {
		t.Fatalf("Thomas collections = %+v, want none", collections)
	}
	owned, collections = GroupAlbumsForArtistSplit(idx, "Сплин")
	if len(owned) != 0 {
		t.Fatalf("Сплин owned = %+v, want none (Fellini is Thomas's album)", owned)
	}
	if len(collections) != 1 || collections[0].Album != "Fellini" || collections[0].Artist != "Thomas" {
		t.Fatalf("Сплин collections = %+v, want the Thomas-owned Fellini", collections)
	}
	// A compilation is one album of its album credit: the credit owns it,
	// every track artist only appears on it — even for a single track.
	owned, collections = GroupAlbumsForArtistSplit(idx, "разные артисты")
	if len(owned) != 1 || owned[0].Album != "Compilation" || owned[0].Tracks != 2 || !owned[0].Game {
		t.Fatalf("compilation owned = %+v, want one 2-track game album", owned)
	}
	if len(collections) != 0 {
		t.Fatalf("compilation collections = %+v, want none", collections)
	}
	for _, artist := range []string{"Foxmelody", "Jogger"} {
		owned, collections = GroupAlbumsForArtistSplit(idx, artist)
		if len(owned) != 0 || len(collections) != 1 || collections[0].Album != "Compilation" {
			t.Fatalf("%s = owned %+v collections %+v, want the compilation as a collection", artist, owned, collections)
		}
	}
	// Beta owns his own credit of "Second" (without an album_artist tag the
	// album credit falls back to the primary artist); grouping is by
	// (owner, title), so his track sits in his own tile and nothing about
	// "Second" lands on Beta's collections shelf.
	owned, collections = GroupAlbumsForArtistSplit(idx, "beta")
	if len(owned) != 1 || owned[0].Album != "Second" || owned[0].Artist != "Beta" {
		t.Fatalf("beta owned = %+v, want the Beta-owned Second", owned)
	}
	if len(collections) != 0 {
		t.Fatalf("beta collections = %+v, want none", collections)
	}
	// Unsplit multi-name credit: both names own the album.
	owned, collections = GroupAlbumsForArtistSplit(idx, "PHARAOH")
	if len(owned) != 1 || owned[0].Album != "Коллекция" || len(collections) != 0 {
		t.Fatalf("PHARAOH = owned %+v collections %+v, want Коллекция owned", owned, collections)
	}
	owned, collections = GroupAlbumsForArtistSplit(idx, "destroy lonely")
	if len(owned) != 1 || owned[0].Album != "Коллекция" || len(collections) != 0 {
		t.Fatalf("Destroy Lonely = owned %+v collections %+v, want Коллекция owned", owned, collections)
	}
	// A multi-name album tag: every name owns; the track artist only appears.
	owned, collections = GroupAlbumsForArtistSplit(idx, "VA")
	if len(owned) != 1 || owned[0].Album != "Crew OST" || len(collections) != 0 {
		t.Fatalf("VA = owned %+v collections %+v, want Crew OST owned", owned, collections)
	}
	owned, collections = GroupAlbumsForArtistSplit(idx, "Composer")
	if len(owned) != 0 || len(collections) != 1 || collections[0].Album != "Crew OST" {
		t.Fatalf("Composer = owned %+v collections %+v, want Crew OST as a collection", owned, collections)
	}
	if owned, collections = GroupAlbumsForArtistSplit(idx, "Nobody"); len(owned) != 0 || len(collections) != 0 {
		t.Fatalf("unknown artist = %+v/%+v, want nothing", owned, collections)
	}
	if owned, collections = GroupAlbumsForArtistSplit(idx, "  "); len(owned) != 0 || len(collections) != 0 {
		t.Fatalf("empty artist = %+v/%+v, want nothing", owned, collections)
	}
}

func TestGameSoundtrackAlbums(t *testing.T) {
	idx := testIndex(t, []db.TrackRow{
		{ID: 1, Title: "Theme", Artist: "Composer A", Album: "Space Game", Path: "/music/Steam OST/Space Game/01.mp3", Embedding: vec(1), Dim: 2},
		{ID: 2, Title: "Song", Artist: "Band B", Album: "Studio Album", Path: "/music/Band B/Studio Album/01.mp3", Embedding: vec(2), Dim: 2},
		{ID: 3, Title: "Battle", Artist: "Composer C", Album: "Fantasy Game", Path: "/music/gog ost/Fantasy Game/01.flac", Embedding: vec(3), Dim: 2},
	})
	games := map[string]bool{}
	for _, al := range GroupAlbums(idx) {
		games[al.Album] = al.Game
	}
	if !games["Space Game"] || !games["Fantasy Game"] || games["Studio Album"] {
		t.Fatalf("game flags = %v", games)
	}
	if IsGameSoundtrackPath("/music/Steam OSTs/x.mp3") {
		t.Fatal("only whole folder names count")
	}
}

func TestCompilationIsOneAlbumOfItsAlbumArtist(t *testing.T) {
	const album = "Силовая тренировка & Бег"
	idx := testIndex(t, []db.TrackRow{
		{ID: 1, Title: "Be Junior", Artist: "Foxmelody", AlbumArtist: "Разные артисты", Album: album, Embedding: vec(1), Dim: 2},
		{ID: 2, Title: "Run", Artist: "Jogger", AlbumArtist: "Разные артисты", Album: album, Embedding: vec(2), Dim: 2},
		{ID: 3, Title: "Lift", Artist: "Ironmen", AlbumArtist: "Разные артисты", Album: album, Embedding: vec(3), Dim: 2},
		{ID: 4, Title: "Solo", Artist: "Foxmelody", Album: "Own Record", Embedding: vec(4), Dim: 2},
	})
	var compilation []AlbumGroup
	for _, g := range GroupAlbums(idx) {
		if g.Album == album {
			compilation = append(compilation, g)
		}
	}
	if len(compilation) != 1 || compilation[0].Artist != "Разные артисты" || compilation[0].Tracks != 3 {
		t.Fatalf("compilation groups=%+v, want one album of 3 tracks", compilation)
	}
	if rows := idx.RowsForAlbum("Разные артисты", album); len(rows) != 3 {
		t.Fatalf("rows for compilation=%v", rows)
	}
	// Track artists keep their own entries and albums.
	if rows := idx.RowsForArtist("Foxmelody"); len(rows) != 2 {
		t.Fatalf("Foxmelody rows=%v, want both tracks", rows)
	}
	if rows := idx.RowsForAlbum("Foxmelody", "Own Record"); len(rows) != 1 {
		t.Fatalf("own album rows=%v", rows)
	}
}
