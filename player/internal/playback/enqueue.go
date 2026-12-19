package playback

import (
	"time"

	"github.com/torwin-job/musik/player/internal/queue"
)

// EnqueueTracks adds tracks to the listening queue. In fixed sessions
// (playlist, album, "listen") the ids join the fixed list right after the
// current track (next=true) or at its end; in radio sessions they wait in
// sess.Manual and play before the generated queue. Hard-blocked and unknown
// tracks are dropped; it returns how many tracks were added.
func (e *Engine) EnqueueTracks(sess *Session, ids []int64, next bool) int {
	if sess == nil {
		return 0
	}
	seen := map[int64]bool{}
	unique := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id == 0 || seen[id] {
			continue
		}
		seen[id] = true
		unique = append(unique, id)
	}
	if eval := e.sessionRules(sess); eval != nil {
		unique = eval.FilterIDs(unique)
	}
	items := make([]queue.Item, 0, len(unique))
	for _, id := range unique {
		if _, ok := e.Idx.RowOf(id); ok {
			items = append(items, e.trackItem(id))
		}
	}
	if len(items) == 0 {
		return 0
	}
	if len(sess.DailyIDs) > 0 {
		pos := sess.DailyPos + 1
		// "end" always appends; "next" inserts right after the current track,
		// but when the current track is the last one that is the end too. The
		// clamp keeps pos valid even if DailyPos drifted past the list end.
		if !next || pos > len(sess.DailyIDs) {
			pos = len(sess.DailyIDs)
		}
		// Reserve one slot per item before shifting the tail right, otherwise
		// writing more than a single track overruns the slice.
		sess.DailyIDs = append(sess.DailyIDs, make([]int64, len(items))...)
		copy(sess.DailyIDs[pos+len(items):], sess.DailyIDs[pos:])
		for i, item := range items {
			sess.DailyIDs[pos+i] = item.TrackID
		}
		e.RebuildFixedQueue(sess)
		return len(items)
	}
	if next {
		sess.Manual = append(items, sess.Manual...)
	} else {
		sess.Manual = append(sess.Manual, items...)
	}
	sess.UpdatedAt = time.Now()
	e.persistLocked(sess)
	return len(items)
}

// Upcoming is the queue as clients see it: manually added tracks first, then
// the generated tail. The result is never nil so JSON replies always carry an
// array (`[]`) instead of `null` — clients parse it as a list.
func (s *Session) Upcoming() []queue.Item {
	if len(s.Manual) == 0 {
		if s.Queue == nil {
			return []queue.Item{}
		}
		return s.Queue
	}
	out := make([]queue.Item, 0, len(s.Manual)+len(s.Queue))
	out = append(out, s.Manual...)
	return append(out, s.Queue...)
}

// RemoveQueued drops one item from the listening queue as clients see it —
// an index into Upcoming(). Manual items leave sess.Manual, generated ones
// leave sess.Queue. Fixed/daily sessions (playlists, albums, mixes) own their
// DailyIDs list and are edited as playlists instead, so they refuse removal;
// taste is never touched — the track only leaves this session's upcoming list.
func (e *Engine) RemoveQueued(sess *Session, index int) bool {
	if sess == nil || len(sess.DailyIDs) > 0 {
		return false
	}
	if index < 0 || index >= len(sess.Manual)+len(sess.Queue) {
		return false
	}
	if index < len(sess.Manual) {
		sess.Manual = append(sess.Manual[:index], sess.Manual[index+1:]...)
	} else {
		qi := index - len(sess.Manual)
		if qi >= len(sess.Queue) {
			return false
		}
		sess.Queue = append(sess.Queue[:qi], sess.Queue[qi+1:]...)
	}
	sess.UpdatedAt = time.Now()
	e.persistLocked(sess)
	return true
}
