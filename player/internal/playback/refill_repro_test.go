package playback

import (
	"fmt"
	"testing"

	"github.com/torwin-job/musik/player/internal/config"
	"github.com/torwin-job/musik/player/internal/db"
	"github.com/torwin-job/musik/player/internal/index"
	"github.com/torwin-job/musik/player/internal/queue"
	"github.com/torwin-job/musik/player/internal/taste"
	"github.com/torwin-job/musik/player/internal/testdb"
)

// wideEngine builds a radio engine with QueueSize tracks plus extra so a full
// queue plus a refill can be observed. Every track gets a distinct embedding
// so the queue does not collapse onto repeats.
func wideEngine(t *testing.T, n int) *Engine {
	t.Helper()
	dbPath := t.TempDir() + "/wide-test.db"
	databaseURL, dbPath := testdb.Target(t, dbPath)
	store, err := db.OpenDatabase(databaseURL, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	cfg := config.Config{QueueSize: 6, ProfileFormingAt: 3, ProfileReadyAt: 8, ExploreRatio: 0}
	idx := index.New(cfg)
	rows := make([]db.TrackRow, 0, n)
	for i := 1; i <= n; i++ {
		id := int64(i * 10)
		rows = append(rows, db.TrackRow{
			ID: id, Title: fmt.Sprintf("Track %d", i), Artist: fmt.Sprintf("Artist %d", i),
			Album: "Album", Embedding: index.Float32Bytes([]float32{float32(i), float32(n - i)}), Dim: 2,
		})
	}
	if err := idx.Load(rows); err != nil {
		t.Fatal(err)
	}
	engine := New(cfg, store, idx, taste.New(), queue.NewBuilder(idx, cfg))
	for _, row := range rows {
		if _, err := engine.Store.DB.Exec(
			`INSERT INTO tracks(id, path, title, artist, duration, created_at, updated_at) VALUES (?,?,?,?,?, '2026-01-01T00:00:00Z', '2026-01-01T00:00:00Z')`,
			row.ID, fmt.Sprintf("/wide-%d.flac", row.ID), row.Title, row.Artist, 180,
		); err != nil {
			t.Fatal(err)
		}
	}
	return engine
}

// TestRefillPreservesQueuedTracks reproduces the reported bug: a batch of
// tracks is queued, the first few play, and when the queue runs low the refill
// used to replace the whole queue, discarding the tracks that had not played
// yet. The refill must now keep the queued tracks at the front and only append
// fresh recommendations behind them.
func TestRefillPreservesQueuedTracks(t *testing.T) {
	engine := wideEngine(t, 12)
	session := engine.Start("radio", nil, nil)
	session.Lock()
	defer session.Unlock()

	if len(session.Queue) == 0 {
		t.Fatal("radio started with an empty queue")
	}

	var before, after []int64
	refilled := false
	for i := 0; i < 10 && !refilled; i++ {
		before = queueIDs(session.Queue)
		engine.Advance(session)
		after = queueIDs(session.Queue)
		// An advance only shrinks the queue by the one track that became
		// current; a refill tops it back up, so the queue grows.
		if len(after) > len(before) {
			refilled = true
		}
	}
	if !refilled {
		t.Fatal("no refill was triggered within 10 advances")
	}
	t.Logf("refill: before=%v after=%v", before, after)

	// Everything that was still queued (all but the track that just became
	// current) must survive the refill, at the front, in the same order.
	preserved := before[1:]
	if len(preserved) == 0 {
		t.Fatal("refill happened with nothing left queued to preserve")
	}
	for i, id := range preserved {
		if i >= len(after) || after[i] != id {
			t.Fatalf("refill dropped/reordered queued track %d: want it at queue position %d, before=%v after=%v",
				id, i, before, after)
		}
	}
	// The queue must be topped back up to the configured size.
	if len(after) != engine.Cfg.QueueSize {
		t.Fatalf("queue size after refill = %d, want %d (after=%v)", len(after), engine.Cfg.QueueSize, after)
	}
	// No duplicates: the preserved head and the fresh tail must not overlap.
	seen := map[int64]bool{}
	for _, id := range after {
		if seen[id] {
			t.Fatalf("refill produced a duplicate track %d in queue %v", id, after)
		}
		seen[id] = true
	}
}

func queueIDs(items []queue.Item) []int64 {
	out := make([]int64, 0, len(items))
	for _, it := range items {
		out = append(out, it.TrackID)
	}
	return out
}
