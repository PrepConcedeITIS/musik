package playback

import (
	"fmt"
	"math/rand"
	"path/filepath"
	"strings"
	"testing"

	"github.com/torwin-job/musik/player/internal/config"
	"github.com/torwin-job/musik/player/internal/db"
	"github.com/torwin-job/musik/player/internal/index"
	"github.com/torwin-job/musik/player/internal/queue"
	"github.com/torwin-job/musik/player/internal/taste"
	"github.com/torwin-job/musik/player/internal/testdb"
)

// diversityLibrary is a broad synthetic library that behaves like a real one:
// genre clusters make unrelated artists somewhat similar, taste concentrates
// on a couple of favourite artists, and each artist has enough tracks that the
// same-day fence cannot exhaust them quickly.
type diversityLibrary struct {
	rows   []db.TrackRow
	artist map[int64]string
	album  map[int64]string
}

func buildDiversityLibrary() diversityLibrary {
	const dim = 24
	rng := rand.New(rand.NewSource(42))
	lib := diversityLibrary{artist: map[int64]string{}, album: map[int64]string{}}
	randomUnit := func() []float32 {
		v := make([]float32, dim)
		for d := range v {
			v[d] = float32(rng.NormFloat64())
		}
		index.Normalize(v)
		return v
	}
	id := int64(100)
	for g := 0; g < 2; g++ {
		genreDir := make([]float32, dim)
		genreDir[g*2] = 1 // two genres in dims 0 and 12
		for a := 0; a < 5; a++ {
			artistName := fmt.Sprintf("Artist%02d", g*5+a)
			artistDir := make([]float32, dim)
			artistDir[2+g*5+a] = 1 // artists orthogonal inside dims 2..11
			for al := 0; al < 2; al++ {
				albumName := fmt.Sprintf("Album%02d-%d", g*5+a, al)
				albumOff := randomUnit()
				for t := 0; t < 8; t++ {
					trackOff := randomUnit()
					vec := make([]float32, dim)
					for d := range vec {
						vec[d] = 0.55*genreDir[d] + 0.75*artistDir[d] + 0.35*albumOff[d] + 0.15*trackOff[d]
					}
					index.Normalize(vec)
					lib.rows = append(lib.rows, db.TrackRow{
						ID:        id,
						Path:      fmt.Sprintf("/music/%s/%s/track%d.flac", artistName, albumName, t),
						Title:     fmt.Sprintf("%s %s t%d", artistName, albumName, t),
						Artist:    artistName,
						Album:     albumName,
						Duration:  200,
						Embedding: index.Float32Bytes(vec),
						Dim:       dim,
					})
					lib.artist[id] = artistName
					lib.album[id] = albumName
					id++
				}
			}
		}
	}
	return lib
}

func diversityEngine(t *testing.T, lib diversityLibrary) *Engine {
	t.Helper()
	databaseURL, path := testdb.Target(t, filepath.Join(t.TempDir(), "diversity.db"))
	store, err := db.OpenDatabase(databaseURL, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	cfg := config.Config{QueueSize: 6, ProfileFormingAt: 3, ProfileReadyAt: 8, ExploreRatio: 0.15, TasteAlpha: 0.22}
	idx := index.New(cfg)
	if err := idx.Load(lib.rows); err != nil {
		t.Fatal(err)
	}
	tp := taste.New()
	// A mature taste concentrated on two favourite artists, like a real user.
	fav := append([]float32(nil), idx.Centroid()...)
	for _, artist := range []string{"Artist02", "Artist07"} {
		rows := idx.RowsForArtist(artist)
		c := idx.CentroidOf(rows)
		for d := range fav {
			fav[d] += c[d]
		}
	}
	tp.SetWithMeta(fav, 20, 0, "test")
	// listening_history.track_id is a foreign key onto tracks.
	for _, row := range lib.rows {
		if _, err := store.DB.Exec(
			`INSERT INTO tracks(id, path, title, artist, album, duration, created_at, updated_at) VALUES (?,?,?,?,?,?, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
			row.ID, row.Path, row.Title, row.Artist, row.Album, row.Duration,
		); err != nil {
			t.Fatal(err)
		}
	}
	return New(cfg, store, idx, tp, queue.NewBuilder(idx, cfg))
}

// playRadioThrough finishes n tracks through the real event pipeline so the
// taste feedback loop and queue refills behave exactly like production.
func playRadioThrough(t *testing.T, engine *Engine, sess *Session, n int) []int64 {
	t.Helper()
	played := make([]int64, 0, n)
	sess.Lock()
	defer sess.Unlock()
	for len(played) < n {
		cur := sess.Current
		if cur == 0 {
			break
		}
		played = append(played, cur)
		var dur float64 = 200
		if row, ok := engine.Idx.RowOf(cur); ok {
			dur = engine.Idx.MetaAt(row).Duration
		}
		listened := dur
		start := Event{Type: "track_start", TrackID: cur, ImpressionID: sess.CurrentItem.ImpressionID}
		if res := engine.ApplyEvent(sess, start); !res.OK {
			t.Fatalf("track_start %d: %+v", cur, res)
		}
		end := Event{
			Type: "track_end", TrackID: cur, ImpressionID: sess.CurrentItem.ImpressionID,
			Reason: "completed", DurationSec: &dur, ListenedSec: &listened,
		}
		if res := engine.ApplyEvent(sess, end); !res.OK {
			t.Fatalf("track_end %d: %+v", cur, res)
		}
	}
	return played
}

func runsOf(lib diversityLibrary, played []int64, pick func(int64) string) ([]string, int) {
	seq := make([]string, 0, len(played))
	for _, id := range played {
		seq = append(seq, pick(id))
	}
	best, run := 0, 0
	for i, name := range seq {
		if i > 0 && seq[i-1] == name {
			run++
		} else {
			run = 1
		}
		if run > best {
			best = run
		}
	}
	return seq, best
}

func dumpSequence(t *testing.T, label string, seq []string) {
	t.Helper()
	t.Logf("%s: %s", label, strings.Join(seq, " → "))
}

// Ordinary radio over a broad library must not lock onto one artist or one
// album: consecutive runs stay small even when taste favours a few artists.
func TestRadioPlainStaysDiverse(t *testing.T) {
	lib := buildDiversityLibrary()
	engine := diversityEngine(t, lib)
	sess := engine.Start("radio", nil, nil)
	played := playRadioThrough(t, engine, sess, 60)

	artists, artistRun := runsOf(lib, played, func(id int64) string { return lib.artist[id] })
	albums, albumRun := runsOf(lib, played, func(id int64) string { return lib.album[id] })
	dumpSequence(t, "artists", artists)
	dumpSequence(t, "albums", albums)
	if artistRun > 1 {
		t.Fatalf("plain radio played %d tracks of one artist in a row: %s", artistRun, strings.Join(artists, " → "))
	}
	if albumRun > 2 {
		t.Fatalf("plain radio played %d tracks of one album in a row: %s", albumRun, strings.Join(albums, " → "))
	}
}

// Radio seeded from a track keeps hugging the seed artist, but the station
// must still move: the same album must not replay in an endless block.
func TestRadioFromTrackBreaksAlbumBlock(t *testing.T) {
	lib := buildDiversityLibrary()
	engine := diversityEngine(t, lib)
	seed := int64(100) // Artist00 / Album00-0 / track 0
	sess := engine.Start("radio", &seed, nil)
	played := playRadioThrough(t, engine, sess, 60)

	albums, albumRun := runsOf(lib, played, func(id int64) string { return lib.album[id] })
	artists, artistRun := runsOf(lib, played, func(id int64) string { return lib.artist[id] })
	dumpSequence(t, "albums", albums)
	dumpSequence(t, "artists", artists)
	if albumRun > 2 {
		t.Fatalf("track radio played %d tracks of one album in a row: %s", albumRun, strings.Join(albums, " → "))
	}
	if artistRun > 1 {
		t.Fatalf("track radio played %d tracks of one artist in a row: %s", artistRun, strings.Join(artists, " → "))
	}
}

// A taste concentrated on one favourite artist is the worst case: every
// rebuild sees that artist on top. Consecutive runs must still stay bounded.
func TestRadioStrongTasteDoesNotLoop(t *testing.T) {
	lib := buildDiversityLibrary()
	engine := diversityEngine(t, lib)
	// Override the taste: one artist only, mature profile.
	rows := engine.Idx.RowsForArtist("Artist02")
	engine.Taste.SetWithMeta(engine.Idx.CentroidOf(rows), 20, 0, "test")
	sess := engine.Start("radio", nil, nil)
	played := playRadioThrough(t, engine, sess, 60)

	artists, artistRun := runsOf(lib, played, func(id int64) string { return lib.artist[id] })
	albums, albumRun := runsOf(lib, played, func(id int64) string { return lib.album[id] })
	dumpSequence(t, "artists", artists)
	dumpSequence(t, "albums", albums)
	if artistRun > 1 {
		t.Fatalf("radio with strong taste played %d tracks of one artist in a row: %s", artistRun, strings.Join(artists, " → "))
	}
	if albumRun > 2 {
		t.Fatalf("radio with strong taste played %d tracks of one album in a row: %s", albumRun, strings.Join(albums, " → "))
	}
}

func TestRecordPlayDedupesAndTrims(t *testing.T) {
	engine := testEngine(t)
	sess := engine.NewSession("radio")
	engine.recordPlay(sess, 11)
	engine.recordPlay(sess, 11) // a track_start after Advance must not double-count
	engine.recordPlay(sess, 22)
	if len(sess.RecentPlays) != 2 || sess.RecentPlays[0] != 11 || sess.RecentPlays[1] != 22 {
		t.Fatalf("RecentPlays=%v", sess.RecentPlays)
	}
	for i := 0; i < 20; i++ {
		engine.recordPlay(sess, int64(100+i))
	}
	if len(sess.RecentPlays) != recentPlaysKeep {
		t.Fatalf("RecentPlays len=%d, want %d", len(sess.RecentPlays), recentPlaysKeep)
	}
	if want := int64(100 + 20 - recentPlaysKeep); sess.RecentPlays[0] != want {
		t.Fatalf("RecentPlays tail=%v, want it to keep the last %d", sess.RecentPlays, recentPlaysKeep)
	}
}

func TestRepeatStreaksCountsTheRunBeforeCurrent(t *testing.T) {
	lib := buildDiversityLibrary()
	engine := diversityEngine(t, lib)
	sess := engine.NewSession("radio")
	key02 := queue.RepeatKey("Artist02", nil)
	key01 := queue.RepeatKey("Artist01", nil)

	// Two Artist02 tracks, then Artist01: the current Artist01 track only
	// carries a run of one.
	engine.recordPlay(sess, 132) // Artist02
	engine.recordPlay(sess, 133) // Artist02
	engine.recordPlay(sess, 116) // Artist01
	engine.recordPlay(sess, 117) // Artist01, current
	streak := engine.repeatStreaks(sess, 117)
	if streak[key01] != 1 || streak[key02] != 0 {
		t.Fatalf("streak=%v, want artist01=1", streak)
	}

	// A pure Artist02 run: current track excluded, the two before it count.
	sess.RecentPlays = nil
	engine.recordPlay(sess, 132)
	engine.recordPlay(sess, 133)
	engine.recordPlay(sess, 134)
	streak = engine.repeatStreaks(sess, 134)
	if streak[key02] != 2 {
		t.Fatalf("streak=%v, want artist02=2", streak)
	}
}

// A feature credit feeds the streak of the featured artist: after a solo and
// then a "Duo feat. Solo" track, both Solo and Duo carry a streak.
func TestRepeatStreaksCountsFeatureCredits(t *testing.T) {
	engine := newTestEngine(t, []db.TrackRow{
		{ID: 100, Artist: "Solo", Title: "One", Album: "A", Embedding: index.Float32Bytes([]float32{1, 0}), Dim: 2},
		{ID: 101, Artist: "Duo feat. Solo", Title: "Two", Album: "B", Embedding: index.Float32Bytes([]float32{0.9, 0.1}), Dim: 2},
		{ID: 102, Artist: "Other", Title: "Three", Album: "C", Embedding: index.Float32Bytes([]float32{0, 1}), Dim: 2},
	})
	sess := engine.NewSession("radio")
	engine.recordPlay(sess, 100)
	engine.recordPlay(sess, 101)
	streak := engine.repeatStreaks(sess, 102)
	if streak[queue.RepeatKey("Solo", nil)] != 2 {
		t.Fatalf("streak=%v, want solo=2 (the feature credit counts)", streak)
	}
	if streak[queue.RepeatKey("Duo", nil)] != 1 {
		t.Fatalf("streak=%v, want duo=1", streak)
	}
}

// After two tracks of one artist in a row, the next radio build must not add
// a third — even when that artist tops the taste.
func TestRadioBuildAfterStreakSkipsArtist(t *testing.T) {
	lib := buildDiversityLibrary()
	engine := diversityEngine(t, lib)
	sess := engine.NewSession("radio")
	sess.Current = 134 // Artist02 / Album02-0
	sess.RecentPlays = []int64{132, 133, 134}
	sess.Lock()
	engine.RefreshQueue(sess, 134, "test")
	sess.Unlock()
	for _, item := range sess.Queue {
		if lib.artist[item.TrackID] == "Artist02" {
			t.Fatalf("streak of 2 Artist02 tracks did not block %d: %+v", item.TrackID, sess.Queue)
		}
	}
	if len(sess.Queue) == 0 {
		t.Fatal("empty queue")
	}
}

func TestSessionRecentPlaysSurvivePersist(t *testing.T) {
	lib := buildDiversityLibrary()
	engine := diversityEngine(t, lib)
	sess := engine.NewSession("radio")
	engine.recordPlay(sess, 132)
	engine.recordPlay(sess, 133)
	engine.persistLocked(sess)
	engine.flush()
	row, ok, err := engine.Store.LoadPlaySession(sess.ID)
	if err != nil || !ok {
		t.Fatalf("load session ok=%v err=%v", ok, err)
	}
	restored := hydrate(row)
	if len(restored.RecentPlays) != 2 || restored.RecentPlays[0] != 132 || restored.RecentPlays[1] != 133 {
		t.Fatalf("restored RecentPlays=%v", restored.RecentPlays)
	}
}

// The reported case: two artists whose tracks are mostly collaborations, with
// the credit sometimes naming the other one first ("9mice; Kai Angel"). A
// queue built from one of them must not stack up appearances of the other
// through feature credits.
func TestRadioCapsFeatureCreditAppearances(t *testing.T) {
	engine := newTestEngine(t, collabRows())
	engine.Taste.SetWithMeta([]float32{0.7, 0.7, 0, 0}, 20, 0, "test")
	seed := int64(100) // a Kai Angel solo track
	sess := engine.Start("radio", &seed, nil)
	sess.Lock()
	defer sess.Unlock()
	if sess.Current != seed {
		t.Fatalf("current=%d, want the seed", sess.Current)
	}
	appearances := 1 // the current track credits Kai Angel
	for _, item := range sess.Queue {
		if strings.Contains(strings.ToLower(item.Artist), "kai angel") {
			appearances++
		}
	}
	if appearances > 1 {
		t.Fatalf("%d queue tracks credit Kai Angel: %+v", appearances, sess.Queue)
	}
	if len(sess.Queue) == 0 {
		t.Fatal("empty queue")
	}
}

func collabRows() []db.TrackRow {
	const dim = 4
	kai := []float32{1, 0, 0, 0}
	mice := []float32{0, 1, 0, 0}
	duet := []float32{0.7, 0.7, 0, 0}
	ken := []float32{0, 0, 1, 0}
	rows := make([]db.TrackRow, 0, 18)
	add := func(id int64, artist, title, album string, vec []float32) {
		rows = append(rows, db.TrackRow{
			ID: id, Artist: artist, Title: title, Album: album,
			Path: fmt.Sprintf("/c%d.flac", id), Duration: 180,
			Embedding: index.Float32Bytes(vec), Dim: dim,
		})
	}
	for i := 0; i < 4; i++ {
		add(int64(100+i), "Kai Angel", fmt.Sprintf("Kai Track %d", i), "K", kai)
		add(int64(110+i), "9mice", fmt.Sprintf("Mice Track %d", i), "M", mice)
		add(int64(120+i), "Kai Angel; 9mice", fmt.Sprintf("Collab A %d", i), "C", duet)
		add(int64(130+i), "9mice; Kai Angel", fmt.Sprintf("Collab B %d", i), "C", duet)
	}
	for i := 0; i < 4; i++ {
		add(int64(140+i), "Ken Carson", fmt.Sprintf("Ken Track %d", i), "N", ken)
	}
	return rows
}

// An artist station exists to play that artist: the streak cap must not
// strangle it, the anchor artist stays dominant.
func TestRadioArtistStationStaysAnchored(t *testing.T) {
	lib := buildDiversityLibrary()
	engine := diversityEngine(t, lib)
	sess := engine.Start("radio", nil, nil, RadioStart{Artist: "Artist03"})
	played := playRadioThrough(t, engine, sess, 30)

	artists, _ := runsOf(lib, played, func(id int64) string { return lib.artist[id] })
	dumpSequence(t, "artists", artists)
	share := 0
	for _, a := range artists {
		if a == "Artist03" {
			share++
		}
	}
	// The anchor must stay clearly dominant: a plain radio in this library
	// gives any single artist roughly a tenth of the queue.
	if share*5 < len(artists)*2 {
		t.Fatalf("artist station played only %d/%d anchor tracks", share, len(artists))
	}
}
