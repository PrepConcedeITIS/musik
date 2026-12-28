package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/torwin-job/musik/player/internal/db"
)

const (
	historyDefaultLimit = 2000
	historyMaxLimit     = 10000
	historyDefaultDays  = 7
)

// handleHistory serves GET /api/history: raw listening events for a time
// range. The range is computed by the client for the calendar days it renders
// in the device timezone (stored timestamps are UTC instants); the server only
// filters the range and normalizes output to RFC3339 UTC. Progress heartbeats
// are excluded so clients see one row per lifecycle event, not per heartbeat.
func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	to := time.Now().UTC()
	from := to.AddDate(0, 0, -historyDefaultDays)
	var err error
	if v := strings.TrimSpace(q.Get("to")); v != "" {
		if to, err = parseHistoryBound(v); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid_range", "to is not a valid timestamp")
			return
		}
	}
	if v := strings.TrimSpace(q.Get("from")); v != "" {
		if from, err = parseHistoryBound(v); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid_range", "from is not a valid timestamp")
			return
		}
	}
	if !from.Before(to) {
		writeErr(w, http.StatusBadRequest, "invalid_range", "from must be before to")
		return
	}
	limit := historyDefaultLimit
	if v := strings.TrimSpace(q.Get("limit")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > historyMaxLimit {
			writeErr(w, http.StatusBadRequest, "invalid_limit", "limit is invalid")
			return
		}
		limit = n
	}
	events, truncated, err := s.Store.HistoryEvents(from, to, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "db", err.Error())
		return
	}
	if events == nil {
		events = []db.HistoryEvent{}
	}
	writeJSON(w, map[string]any{
		"from":      from.Format(time.RFC3339),
		"to":        to.Format(time.RFC3339),
		"truncated": truncated,
		"events":    events,
	})
}

// parseHistoryBound reads a client-supplied instant: RFC3339 (with or without
// a zone suffix), a bare "YYYY-MM-DDTHH:MM:SS" or "YYYY-MM-DD HH:MM:SS", or a
// date-only "YYYY-MM-DD". Values without zone information are UTC.
func parseHistoryBound(value string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, value); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, errors.New("bad timestamp")
}
