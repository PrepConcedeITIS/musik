package api

import (
	"math/rand"
	"net/http"
	"strconv"
	"strings"
)

// Shared helpers for the paginated library listings: /api/library (tracks),
// /api/artists and /api/albums. The web library view pages through them with
// limit/offset, server-side sort, an optional search term and a seeded
// "random" order; the parameters are all optional so older callers keep the
// natural order and the full list.

// queryInt reads a non-negative integer parameter (offset, seed, …).
func queryInt(r *http.Request, name string, fallback int64) int64 {
	raw := strings.TrimSpace(r.URL.Query().Get(name))
	if raw == "" {
		return fallback
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		return fallback
	}
	return n
}

// queryFlag reads a boolean-ish parameter (fav, game): "1" or "true".
func queryFlag(r *http.Request, name string) bool {
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get(name))) {
	case "1", "true", "yes":
		return true
	}
	return false
}

// lowerFold is the case-insensitive text compare the listings sort with:
// code-point order of the lowered strings, matching the web client's
// localeCompare("ru") closely enough for catalog names.
func lowerFold(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// matchAnyQuery reports whether any of fields contains the search term.
func matchAnyQuery(term string, fields ...string) bool {
	if term == "" {
		return true
	}
	for _, f := range fields {
		if strings.Contains(strings.ToLower(f), term) {
			return true
		}
	}
	return false
}

// shuffleSeeded randomises a slice with a fixed seed, so one seed describes
// one stable "random" session: every page of the listing stays consistent and
// the same seed replays the same order. The base order must be deterministic
// (id order), otherwise pages would not line up.
func shuffleSeeded[T any](items []T, seed int64) {
	rnd := rand.New(rand.NewSource(seed))
	rnd.Shuffle(len(items), func(i, j int) { items[i], items[j] = items[j], items[i] })
}

// paginate slices a sorted list for one page. offset beyond the end yields
// an empty page, which is how the client learns it reached the last one.
// limit <= 0 means "the rest of the list".
func paginate(total, offset int64, limit int) (start, end int) {
	if offset > total {
		offset = total
	}
	start = int(offset)
	if limit <= 0 {
		return start, int(total)
	}
	end64 := offset + int64(limit)
	if end64 > total {
		end64 = total
	}
	return start, int(end64)
}
