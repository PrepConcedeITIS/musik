package playback

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/torwin-job/musik/player/internal/db"
	"github.com/torwin-job/musik/player/internal/index"
)

// enqueueEngine is testEngine with six indexed tracks (11..66) so tests can
// enqueue ids that are not already in the session list.
func enqueueEngine(t *testing.T) *Engine {
	t.Helper()
	rows := make([]db.TrackRow, 0, 6)
	for _, id := range []int64{11, 22, 33, 44, 55, 66} {
		rows = append(rows, db.TrackRow{
			ID: id, Title: fmt.Sprintf("Track %d", id), Artist: "Artist", Album: "Album",
			Embedding: index.Float32Bytes([]float32{1, float32(id)}), Dim: 2,
		})
	}
	return newTestEngine(t, rows)
}

// Regression: enqueuing several tracks with position "next" while the current
// track is the LAST one of a fixed session panicked with "index out of range"
// because only a single slot was reserved in DailyIDs before writing.
func TestEnqueueTracksNextAtEndOfDailyList(t *testing.T) {
	engine := enqueueEngine(t)
	// Current track (index 4) is the last of the list.
	sess := engine.StartFixed([]int64{11, 22, 33, 44, 55}, "playlist", "List", "daily", 4, 0)
	sess.Lock()
	defer sess.Unlock()

	added := engine.EnqueueTracks(sess, []int64{66, 11}, true)
	if added != 2 {
		t.Fatalf("added=%d, want 2", added)
	}
	want := []int64{11, 22, 33, 44, 55, 66, 11}
	if !reflect.DeepEqual(sess.DailyIDs, want) {
		t.Fatalf("DailyIDs=%v, want %v", sess.DailyIDs, want)
	}
	if sess.DailyPos != 4 {
		t.Fatalf("DailyPos=%d, want 4 (insert after current does not move position)", sess.DailyPos)
	}
	// The rebuilt generated tail starts right after the inserted block.
	if len(sess.Queue) == 0 || sess.Queue[0].TrackID != 66 {
		t.Fatalf("queue head=%+v, want track 66 first", sess.Queue)
	}
}

func TestEnqueueTracksNextInsertsAfterCurrent(t *testing.T) {
	engine := enqueueEngine(t)
	sess := engine.StartFixed([]int64{11, 22, 33, 44}, "playlist", "List", "daily", 1, 0)
	sess.Lock()
	defer sess.Unlock()

	if added := engine.EnqueueTracks(sess, []int64{55, 66}, true); added != 2 {
		t.Fatalf("added=%d, want 2", added)
	}
	want := []int64{11, 22, 55, 66, 33, 44}
	if !reflect.DeepEqual(sess.DailyIDs, want) {
		t.Fatalf("DailyIDs=%v, want %v", sess.DailyIDs, want)
	}
}

func TestEnqueueTracksEndAppends(t *testing.T) {
	engine := enqueueEngine(t)
	sess := engine.StartFixed([]int64{11, 22}, "playlist", "List", "daily", 0, 0)
	sess.Lock()
	defer sess.Unlock()

	if added := engine.EnqueueTracks(sess, []int64{33, 44}, false); added != 2 {
		t.Fatalf("added=%d, want 2", added)
	}
	want := []int64{11, 22, 33, 44}
	if !reflect.DeepEqual(sess.DailyIDs, want) {
		t.Fatalf("DailyIDs=%v, want %v", sess.DailyIDs, want)
	}
}

// A DailyPos that drifted past the end of the list (stale persisted state)
// must not panic; the tracks simply land at the end.
func TestEnqueueTracksDailyPosBeyondEndAppends(t *testing.T) {
	engine := enqueueEngine(t)
	sess := engine.StartFixed([]int64{11, 22}, "playlist", "List", "daily", 0, 0)
	sess.Lock()
	sess.DailyPos = len(sess.DailyIDs) + 2
	sess.Unlock()

	if added := engine.EnqueueTracks(sess, []int64{33}, true); added != 1 {
		t.Fatalf("added=%d, want 1", added)
	}
	sess.Lock()
	defer sess.Unlock()
	want := []int64{11, 22, 33}
	if !reflect.DeepEqual(sess.DailyIDs, want) {
		t.Fatalf("DailyIDs=%v, want %v", sess.DailyIDs, want)
	}
}

// Radio sessions park enqueued tracks in the manual queue; zero, duplicate
// and unknown ids are dropped.
func TestEnqueueTracksRadioManualAndFiltering(t *testing.T) {
	engine := enqueueEngine(t)
	sess := engine.NewSession("radio")
	sess.Lock()
	defer sess.Unlock()

	added := engine.EnqueueTracks(sess, []int64{0, 22, 22, 999, 33}, true)
	if added != 2 {
		t.Fatalf("added=%d, want 2", added)
	}
	if len(sess.Manual) != 2 || sess.Manual[0].TrackID != 22 || sess.Manual[1].TrackID != 33 {
		t.Fatalf("manual=%+v, want [22 33]", sess.Manual)
	}
	if len(sess.DailyIDs) != 0 {
		t.Fatalf("radio session should not touch DailyIDs, got %v", sess.DailyIDs)
	}
}
