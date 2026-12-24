package queue

import (
	"fmt"
	"strings"
	"testing"

	"github.com/torwin-job/musik/player/internal/config"
	"github.com/torwin-job/musik/player/internal/db"
	"github.com/torwin-job/musik/player/internal/index"
)

// repeatIndex builds a library where one artist family dominates the taste:
// tracks 1-8 are "Near", 9-16 "Far", 17-24 "Mid". All Near tracks share one
// embedding, so taste {1,0} ranks them on top.
func repeatIndex(t *testing.T) *index.Index {
	t.Helper()
	idx := index.New(config.Config{NewTrackDays: 30, NewBoostTauDays: 14})
	rows := make([]db.TrackRow, 0, 24)
	for id := int64(1); id <= 8; id++ {
		rows = append(rows, db.TrackRow{
			ID: id, Artist: "Near", Title: fmt.Sprintf("Near Track %d", id), Album: "Album One",
			Path: fmt.Sprintf("/x%d.flac", id), Duration: 180,
			Embedding: index.Float32Bytes([]float32{1, 0}), Dim: 2,
		})
	}
	for id := int64(9); id <= 16; id++ {
		rows = append(rows, db.TrackRow{
			ID: id, Artist: "Far", Title: fmt.Sprintf("Far Track %d", id), Album: "Other",
			Path: fmt.Sprintf("/y%d.flac", id), Duration: 180,
			Embedding: index.Float32Bytes([]float32{0, 1}), Dim: 2,
		})
	}
	for id := int64(17); id <= 24; id++ {
		rows = append(rows, db.TrackRow{
			ID: id, Artist: "Mid", Title: fmt.Sprintf("Mid Track %d", id), Album: "Other",
			Path: fmt.Sprintf("/m%d.flac", id), Duration: 180,
			Embedding: index.Float32Bytes([]float32{0.9, 0.1}), Dim: 2,
		})
	}
	if err := idx.Load(rows); err != nil {
		t.Fatal(err)
	}
	return idx
}

func countArtist(t *testing.T, idx *index.Index, items []Item, artist string) int {
	t.Helper()
	n := 0
	for _, item := range items {
		row, ok := idx.RowOf(item.TrackID)
		if !ok {
			t.Fatalf("track %d missing from index", item.TrackID)
		}
		if idx.MetaAt(row).Artist == artist {
			n++
		}
	}
	return n
}

// The currently playing track counts toward the artist cap: a queue built
// while an artist track is current may add at most one more of that artist,
// so the listener never hears three of the same artist in a row.
func TestBuildCoreCountsCurrentArtistTowardRepeatLimit(t *testing.T) {
	idx := repeatIndex(t)
	b := NewBuilder(idx, config.Config{QueueSize: 6})
	// Size 2: the two other families fill the queue without the relaxation
	// pass, so the assertion isolates the cap.
	items := b.BuildCore(CoreOpts{CurrentID: 1, Taste: []float32{1, 0}, Size: 2})
	if len(items) == 0 {
		t.Fatal("empty queue")
	}
	if n := countArtist(t, idx, items, "Near"); n > 1 {
		t.Fatalf("queue adds %d more Near tracks while a Near track is current: %+v", n, items)
	}
}

// "Near" and "Near feat. Guest" are one artist for the caps: a credited
// variant must not open a second allowance.
func TestBuildCoreCreditedVariantSharesArtistCap(t *testing.T) {
	idx := index.New(config.Config{NewTrackDays: 30, NewBoostTauDays: 14})
	rows := make([]db.TrackRow, 0, 16)
	for id := int64(1); id <= 4; id++ {
		rows = append(rows, db.TrackRow{
			ID: id, Artist: "Near", Title: fmt.Sprintf("Near Track %d", id), Album: "One",
			Path: fmt.Sprintf("/a%d.flac", id), Duration: 180,
			Embedding: index.Float32Bytes([]float32{1, 0}), Dim: 2,
		})
	}
	for id := int64(5); id <= 8; id++ {
		rows = append(rows, db.TrackRow{
			ID: id, Artist: "Near feat. Guest", Title: fmt.Sprintf("Near Guest Track %d", id), Album: "Two",
			Path: fmt.Sprintf("/b%d.flac", id), Duration: 180,
			Embedding: index.Float32Bytes([]float32{1, 0}), Dim: 2,
		})
	}
	for id := int64(9); id <= 16; id++ {
		rows = append(rows, db.TrackRow{
			ID: id, Artist: "Far", Title: fmt.Sprintf("Far Track %d", id), Album: "Other",
			Path: fmt.Sprintf("/y%d.flac", id), Duration: 180,
			Embedding: index.Float32Bytes([]float32{0, 1}), Dim: 2,
		})
	}
	if err := idx.Load(rows); err != nil {
		t.Fatal(err)
	}
	b := NewBuilder(idx, config.Config{QueueSize: 6})
	items := b.BuildCore(CoreOpts{CurrentID: 1, Taste: []float32{1, 0}, Size: 2})
	if len(items) == 0 {
		t.Fatal("empty queue")
	}
	near := countArtist(t, idx, items, "Near") + countArtist(t, idx, items, "Near feat. Guest")
	if near > 1 {
		t.Fatalf("credited variants opened a second allowance: %d Near-family tracks: %+v", near, items)
	}
}

// A feature credit counts toward the featured artist: while a Solo track is
// current, no track crediting Solo may join the queue, even when the credit
// names someone else first.
func TestBuildCoreFeatureCreditCountsTowardFeaturedArtist(t *testing.T) {
	idx := index.New(config.Config{NewTrackDays: 30, NewBoostTauDays: 14})
	rows := []db.TrackRow{
		{ID: 1, Artist: "Solo", Title: "Solo Track", Album: "A", Path: "/s1.flac", Duration: 180,
			Embedding: index.Float32Bytes([]float32{1, 0}), Dim: 2},
		{ID: 2, Artist: "Duo feat. Solo", Title: "Duo Track", Album: "B", Path: "/d1.flac", Duration: 180,
			Embedding: index.Float32Bytes([]float32{1, 0}), Dim: 2},
		{ID: 3, Artist: "Trio feat. Solo", Title: "Trio Track", Album: "C", Path: "/t1.flac", Duration: 180,
			Embedding: index.Float32Bytes([]float32{1, 0}), Dim: 2},
	}
	for id := int64(4); id <= 11; id++ {
		rows = append(rows, db.TrackRow{
			ID: id, Artist: "Far", Title: fmt.Sprintf("Far Track %d", id), Album: "Other",
			Path: fmt.Sprintf("/y%d.flac", id), Duration: 180,
			Embedding: index.Float32Bytes([]float32{0, 1}), Dim: 2,
		})
	}
	if err := idx.Load(rows); err != nil {
		t.Fatal(err)
	}
	b := NewBuilder(idx, config.Config{QueueSize: 6})
	items := b.BuildCore(CoreOpts{CurrentID: 1, Taste: []float32{1, 0}, Size: 3})
	if len(items) == 0 {
		t.Fatal("empty queue")
	}
	solo := 0
	for _, item := range items {
		if strings.Contains(strings.ToLower(item.Artist), "solo") {
			solo++
		}
	}
	if solo != 0 {
		t.Fatalf("%d tracks credit Solo while a Solo track is current: %+v", solo, items)
	}
}

// Ordinary radio plays each credited artist at most once per queue: a second
// track of the same artist may not join even when it tops the taste.
func TestBuildCorePlaysOneTrackPerArtistPerQueue(t *testing.T) {
	idx := repeatIndex(t)
	b := NewBuilder(idx, config.Config{QueueSize: 6})
	items := b.BuildCore(CoreOpts{CurrentID: 9, Taste: []float32{1, 0}, Size: 2})
	if n := countArtist(t, idx, items, "Near"); n != 1 {
		t.Fatalf("queue holds %d Near tracks, want exactly 1: %+v", n, items)
	}
}

// A recent-play streak carries across queue rebuilds: after two tracks of one
// artist in a row, the next build may not add a third.
func TestBuildCoreArtistStreakBlocksFurtherRepeats(t *testing.T) {
	idx := repeatIndex(t)
	b := NewBuilder(idx, config.Config{QueueSize: 6})
	items := b.BuildCore(CoreOpts{
		CurrentID:    1, // a Near track: the streak belongs to the same artist
		Taste:        []float32{1, 0},
		Size:         2,
		ArtistStreak: map[string]int{"near": 2},
	})
	if n := countArtist(t, idx, items, "Near"); n != 0 {
		t.Fatalf("streak of 2 Near tracks did not block the build: %d Near tracks: %+v", n, items)
	}
	if len(items) == 0 {
		t.Fatal("empty queue")
	}
}

// An artist station is exempt from the streak: its anchor artist stays
// playable right after being heard.
func TestBuildCoreFreeArtistIgnoresStreak(t *testing.T) {
	idx := repeatIndex(t)
	b := NewBuilder(idx, config.Config{QueueSize: 6})
	items := b.BuildCore(CoreOpts{
		CurrentID:        9,
		Taste:            []float32{1, 0},
		Size:             3,
		ArtistStreak:     map[string]int{"near": 2},
		RepeatFreeArtist: "near",
	})
	if len(items) == 0 {
		t.Fatal("empty queue")
	}
	// The exemption must not crash the caps either: at most ArtistLimit
	// anchor tracks in one queue.
	if n := countArtist(t, idx, items, "Near"); n > 2 {
		t.Fatalf("exempt artist exceeded the per-queue cap: %d", n)
	}
}
