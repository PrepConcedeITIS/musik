package db

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

var ErrAmbiguousImpression = errors.New("multiple pending impressions match session and track")

func NewID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		panic(fmt.Sprintf("generate random identity: %v", err))
	}
	return hex.EncodeToString(raw[:])
}

// TracksPlayedSince returns the distinct track ids heard at or after the
// cutoff. Unlike RecentTrackIDs it is uncapped: the radio same-day no-repeat
// rule needs every track heard today, not just the most recent ones.
func (s *Store) TracksPlayedSince(cutoff time.Time) ([]int64, error) {
	return QueryAll(s.DB, func(rows *sql.Rows, id *int64) error {
		return rows.Scan(id)
	}, `
SELECT DISTINCT track_id
FROM listening_history
WHERE profile_id = ? AND ts >= ?`,
		s.ProfileID, cutoff.UTC().Format(time.RFC3339Nano))
}

// RecentTrackIDs returns distinct track ids heard in the last hours (most recent first).
func (s *Store) RecentTrackIDs(hours int, limit int) ([]int64, error) {
	if hours < 1 {
		hours = 24
	}
	if limit < 1 {
		limit = 40
	}
	cutoff := time.Now().UTC().Add(-time.Duration(hours) * time.Hour).Format(time.RFC3339Nano)
	return QueryAll(s.DB, func(rows *sql.Rows, id *int64) error {
		return rows.Scan(id)
	}, `
SELECT track_id FROM (
  SELECT track_id, MAX(ts) AS last_ts
  FROM listening_history
  WHERE profile_id = ? AND ts >= ?
  GROUP BY track_id
  ORDER BY last_ts DESC
  LIMIT ?
) recent
`, s.ProfileID, cutoff, limit)
}

func (s *Store) InsertListen(trackID int64, action, source, sessionID, reason string,
	position, duration, listened *float64) (int64, error) {
	now := time.Now().UTC()
	var id int64
	err := s.DB.QueryRow(`
INSERT INTO listening_history(
  profile_id, track_id, ts, source, action, daypart, weekday,
  position_sec, duration_sec, listened_sec, session_id, reason
) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)
RETURNING id`,
		s.ProfileID, trackID, now.Format(time.RFC3339Nano), nullStr(source), action,
		dayPart(now.Hour()), mondayZeroWeekday(now.Weekday()),
		position, duration, listened, nullStr(sessionID), nullStr(reason),
	).Scan(&id)
	return id, err
}

func (s *Store) BumpTransition(fromID, toID int64, weight float64) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.DB.Exec(`
INSERT INTO transitions(from_id, to_id, weight, updated_at, profile_id) VALUES (?,?,?,?,?)
ON CONFLICT(profile_id,from_id, to_id) DO UPDATE SET
  weight = transitions.weight + excluded.weight,
  updated_at = excluded.updated_at`, fromID, toID, weight, now, s.ProfileID)
	return err
}

func (s *Store) BumpRecStats(trackID int64, shown, skipEarly, completed int) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.DB.Exec(`
INSERT INTO rec_stats(track_id, shown, skipped_early, completed, updated_at, profile_id)
VALUES (?,?,?,?,?,?)
ON CONFLICT(profile_id,track_id) DO UPDATE SET
  shown = rec_stats.shown + excluded.shown,
  skipped_early = rec_stats.skipped_early + excluded.skipped_early,
  completed = rec_stats.completed + excluded.completed,
  updated_at = excluded.updated_at`,
		trackID, shown, skipEarly, completed, now, s.ProfileID)
	return err
}

type RecommendationImpression struct {
	ImpressionID  string
	RequestID     string
	SessionID     string
	TrackID       int64
	Position      int
	Score         float64
	CosineTaste   float64
	CosineCurrent float64
	Explore       bool
	NewBoost      bool
	Maturity      string
	Mode          string
	Source        string
	FeaturesJSON  string
}

func boolFlag(value bool) int {
	if value {
		return 1
	}
	return 0
}

type RecommendationRequest struct {
	RequestID      string
	SessionID      string
	Reason         string
	PolicyVersion  string
	ModelVersion   string
	CandidateCount int
	LatencyMS      float64
	PolicyJSON     string
}

// CreateRecommendationRequest records a queue decision and its new pending
// impressions. Reused queue items are omitted; displaced pending items are
// closed as superseded in the same transaction.
func (s *Store) CreateRecommendationRequest(
	request RecommendationRequest,
	items []RecommendationImpression,
	superseded []string,
) error {
	if request.RequestID == "" {
		return errors.New("request_id is required")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	policyVersion := any(nil)
	policyJSON := any(nil)
	if request.PolicyJSON != "" {
		policyVersion = 1
		policyJSON = request.PolicyJSON
	}
	if _, err = tx.Exec(`
INSERT INTO recommendation_requests(
  request_id, session_id, reason, policy_version, model_version,
  candidate_count, latency_ms, created_at, policy_schema_version, policy_json, profile_id
) VALUES (?,?,?,?,?,?,?,?,?,?,?)`,
		request.RequestID, request.SessionID, request.Reason, request.PolicyVersion,
		nullStr(request.ModelVersion), request.CandidateCount, request.LatencyMS, now,
		policyVersion, policyJSON, s.ProfileID); err != nil {
		return err
	}
	for _, impressionID := range superseded {
		if impressionID == "" {
			continue
		}
		if _, err = tx.Exec(`
UPDATE recommendation_impressions
SET outcome='superseded', closed_at=?
WHERE profile_id=? AND impression_id=? AND outcome='pending' AND played_at IS NULL AND closed_at IS NULL`,
			now, s.ProfileID, impressionID); err != nil {
			return err
		}
	}
	stmt, err := tx.Prepare(`
INSERT INTO recommendation_impressions(
  impression_id, request_id, session_id, track_id, position, score,
  cosine_taste, cosine_current, explore, new_boost, maturity, mode,
  source, features_schema_version, features_json, queued_at, shown_at,
  outcome, legacy, profile_id
) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,'pending',0,?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, item := range items {
		featuresVersion := any(nil)
		featuresJSON := any(nil)
		if item.FeaturesJSON != "" {
			featuresVersion = 1
			featuresJSON = item.FeaturesJSON
		}
		if _, err = stmt.Exec(
			item.ImpressionID, request.RequestID, item.SessionID, item.TrackID,
			item.Position, item.Score, item.CosineTaste, item.CosineCurrent,
			boolFlag(item.Explore), boolFlag(item.NewBoost), item.Maturity, item.Mode, item.Source,
			featuresVersion, featuresJSON, now, now, s.ProfileID,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type ImpressionRef struct {
	ImpressionID string
	RequestID    string
	Source       string
	Played       bool
}

func (s *Store) ResolveImpression(
	impressionID, sessionID string,
	trackID int64,
) (ImpressionRef, error) {
	var ref ImpressionRef
	if impressionID != "" {
		err := s.DB.QueryRow(`
SELECT impression_id, COALESCE(request_id,''), source, played_at IS NOT NULL
FROM recommendation_impressions
WHERE profile_id=? AND impression_id=? AND session_id=? AND track_id=? AND legacy=0`,
			s.ProfileID, impressionID, sessionID, trackID,
		).Scan(&ref.ImpressionID, &ref.RequestID, &ref.Source, &ref.Played)
		return ref, err
	}
	rows, err := s.DB.Query(`
SELECT impression_id, COALESCE(request_id,''), source, played_at IS NOT NULL
FROM recommendation_impressions
WHERE profile_id=? AND session_id=? AND track_id=? AND outcome='pending'
  AND closed_at IS NULL AND legacy=0
ORDER BY queued_at DESC LIMIT 2`, s.ProfileID, sessionID, trackID)
	if err != nil {
		return ref, err
	}
	defer rows.Close()
	var refs []ImpressionRef
	for rows.Next() {
		var candidate ImpressionRef
		if err := rows.Scan(&candidate.ImpressionID, &candidate.RequestID, &candidate.Source, &candidate.Played); err != nil {
			return ref, err
		}
		refs = append(refs, candidate)
	}
	if err := rows.Err(); err != nil {
		return ref, err
	}
	if len(refs) == 0 {
		return ref, sql.ErrNoRows
	}
	if len(refs) > 1 {
		return ref, ErrAmbiguousImpression
	}
	return refs[0], nil
}

type LifecycleEvent struct {
	EventID       string
	Type          string
	TrackID       int64
	SessionID     string
	ImpressionID  string
	RequestID     string
	Source        string
	DeviceID      string
	ClientID      string
	Reason        string
	PositionSec   *float64
	DurationSec   *float64
	ListenedSec   *float64
	ListenedRatio float64
	Outcome       string
}

type LifecycleResult struct {
	Inserted         bool
	LifecycleChanged bool
	// AlreadyClosed is true when this event did not win the lifecycle
	// transition because the impression was already closed, or an earlier
	// track_end/skip for it is already stored.
	AlreadyClosed bool
}

// ApplyLifecycleEvent appends an event exactly once and conditionally advances
// the linked impression. Derived track_stats are changed only when the
// lifecycle transition itself wins, making browser retries harmless.
func (s *Store) ApplyLifecycleEvent(ev LifecycleEvent) (LifecycleResult, error) {
	if ev.EventID == "" {
		return LifecycleResult{}, errors.New("event_id is required")
	}
	now := time.Now().UTC()
	nowText := now.Format(time.RFC3339Nano)
	tx, err := s.DB.Begin()
	if err != nil {
		return LifecycleResult{}, err
	}
	defer func() { _ = tx.Rollback() }()
	result, err := tx.Exec(`
INSERT INTO listening_history(
  track_id, ts, source, action, daypart, weekday, position_sec,
  duration_sec, listened_sec, session_id, reason, event_id,
  event_schema_version, request_id, impression_id, device_id, client_id, profile_id
) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,1,?,?,?,?,?)
ON CONFLICT DO NOTHING`,
		ev.TrackID, nowText, ev.Source, ev.Type, dayPart(now.Hour()),
		mondayZeroWeekday(now.Weekday()), ev.PositionSec, ev.DurationSec,
		ev.ListenedSec, nullStr(ev.SessionID), nullStr(ev.Reason), ev.EventID,
		nullStr(ev.RequestID), nullStr(ev.ImpressionID), nullStr(ev.DeviceID),
		nullStr(ev.ClientID), s.ProfileID)
	if err != nil {
		return LifecycleResult{}, err
	}
	inserted, _ := result.RowsAffected()
	if inserted == 0 {
		return LifecycleResult{Inserted: false}, tx.Commit()
	}
	out := LifecycleResult{Inserted: true}
	switch ev.Type {
	case "track_start":
		result, err = tx.Exec(`
UPDATE recommendation_impressions
SET played_at=?
WHERE profile_id=? AND impression_id=? AND session_id=? AND track_id=? AND legacy=0
  AND outcome='pending' AND played_at IS NULL AND closed_at IS NULL`,
			nowText, s.ProfileID, ev.ImpressionID, ev.SessionID, ev.TrackID)
		if err == nil {
			out.LifecycleChanged, _ = changed(result)
		}
		if err == nil && out.LifecycleChanged {
			_, err = tx.Exec(`
INSERT INTO track_stats(track_id, plays, last_played_at, updated_at, profile_id)
VALUES (?,1,?,?,?)
ON CONFLICT(profile_id,track_id) DO UPDATE SET
  plays=track_stats.plays+1, last_played_at=excluded.last_played_at,
  updated_at=excluded.updated_at`, ev.TrackID, nowText, nowText, s.ProfileID)
		}
	case "track_end", "skip":
		if ev.ImpressionID != "" {
			result, err = tx.Exec(`
UPDATE recommendation_impressions
SET outcome=?, listened_ratio=?, closed_at=?
WHERE profile_id=? AND impression_id=? AND session_id=? AND track_id=? AND legacy=0
  AND outcome='pending' AND played_at IS NOT NULL AND closed_at IS NULL`,
				ev.Outcome, ev.ListenedRatio, nowText, s.ProfileID, ev.ImpressionID, ev.SessionID, ev.TrackID)
			if err == nil {
				out.LifecycleChanged, _ = changed(result)
			}
			if err == nil && !out.LifecycleChanged {
				out.AlreadyClosed, err = s.impressionAlreadyClosed(tx, ev)
			}
		} else if err == nil {
			var prior int
			err = tx.QueryRow(`
SELECT COUNT(*) FROM listening_history
WHERE profile_id=? AND session_id=? AND track_id=? AND action IN ('track_end','skip') AND event_id!=?`,
				s.ProfileID, ev.SessionID, ev.TrackID, ev.EventID).Scan(&prior)
			out.LifecycleChanged = err == nil && prior == 0
			out.AlreadyClosed = err == nil && prior > 0
		}
		if err == nil && out.LifecycleChanged {
			finish, partial, early := 0, 0, 0
			switch ev.Outcome {
			case "finished":
				finish = 1
			case "partial":
				partial = 1
			case "early_skip":
				early = 1
			}
			_, err = tx.Exec(`
INSERT INTO track_stats(
  track_id, finishes, partial, early_skips, last_finished_at, updated_at, profile_id
) VALUES (?,?,?,?,?,?,?)
ON CONFLICT(profile_id,track_id) DO UPDATE SET
  finishes=track_stats.finishes+excluded.finishes,
  partial=track_stats.partial+excluded.partial,
  early_skips=track_stats.early_skips+excluded.early_skips,
  last_finished_at=CASE WHEN excluded.finishes=1 THEN excluded.last_finished_at
                        ELSE track_stats.last_finished_at END,
  updated_at=excluded.updated_at`,
				ev.TrackID, finish, partial, early,
				func() any {
					if finish == 1 {
						return nowText
					}
					return nil
				}(), nowText, s.ProfileID)
		}
	case "like", "dislike":
		var prior int
		if ev.ImpressionID != "" {
			err = tx.QueryRow(`
SELECT COUNT(*) FROM listening_history
WHERE profile_id=? AND impression_id=? AND action=? AND event_id!=?`,
				s.ProfileID, ev.ImpressionID, ev.Type, ev.EventID).Scan(&prior)
		} else {
			err = tx.QueryRow(`
SELECT COUNT(*) FROM listening_history
WHERE profile_id=? AND session_id=? AND track_id=? AND action=? AND event_id!=?`,
				s.ProfileID, ev.SessionID, ev.TrackID, ev.Type, ev.EventID).Scan(&prior)
		}
		if err == nil && prior == 0 {
			likes, dislikes := 0, 0
			if ev.Type == "like" {
				likes = 1
			} else {
				dislikes = 1
			}
			_, err = tx.Exec(`
INSERT INTO track_stats(track_id, likes, dislikes, updated_at, profile_id)
VALUES (?,?,?,?,?)
ON CONFLICT(profile_id,track_id) DO UPDATE SET
  likes=track_stats.likes+excluded.likes,
  dislikes=track_stats.dislikes+excluded.dislikes,
  updated_at=excluded.updated_at`, ev.TrackID, likes, dislikes, nowText, s.ProfileID)
			out.LifecycleChanged = true
		}
	}
	if err != nil {
		return LifecycleResult{}, err
	}
	if err := tx.Commit(); err != nil {
		return LifecycleResult{}, err
	}
	return out, nil
}

// impressionAlreadyClosed reports whether this end/skip lost because the
// impression was already closed or an earlier end/skip for it is stored.
// The current event row is excluded: it was inserted in this transaction.
func (s *Store) impressionAlreadyClosed(tx *Tx, ev LifecycleEvent) (bool, error) {
	var closed int
	err := tx.QueryRow(`
SELECT CASE WHEN closed_at IS NOT NULL OR outcome != 'pending' THEN 1 ELSE 0 END
FROM recommendation_impressions
WHERE profile_id=? AND impression_id=? AND session_id=? AND track_id=? AND legacy=0`,
		s.ProfileID, ev.ImpressionID, ev.SessionID, ev.TrackID).Scan(&closed)
	if errors.Is(err, sql.ErrNoRows) {
		closed = 0
		err = nil
	}
	if err != nil {
		return false, err
	}
	var prior int
	if err := tx.QueryRow(`
SELECT COUNT(*) FROM listening_history
WHERE profile_id=? AND impression_id=? AND action IN ('track_end','skip') AND event_id!=?`,
		s.ProfileID, ev.ImpressionID, ev.EventID).Scan(&prior); err != nil {
		return false, err
	}
	return closed > 0 || prior > 0, nil
}

func changed(result sql.Result) (bool, error) {
	n, err := result.RowsAffected()
	return n > 0, err
}

func (s *Store) AbandonSessionImpressions(sessionID string) error {
	_, err := s.DB.Exec(`
UPDATE recommendation_impressions
SET outcome='abandoned', closed_at=?
WHERE profile_id=? AND session_id=? AND outcome='pending' AND played_at IS NULL AND closed_at IS NULL`,
		time.Now().UTC().Format(time.RFC3339Nano), s.ProfileID, sessionID)
	return err
}

// HistoryEvent is one listening_history row joined with the track's current
// identity. Ts is normalized to UTC RFC3339Nano on output, whatever text form
// the row was stored in ("Z", "+00:00" or the legacy space-separated form).
type HistoryEvent struct {
	ID          int64    `json:"id"`
	Ts          string   `json:"ts"`
	TrackID     int64    `json:"track_id"`
	Title       string   `json:"title"`
	Artist      string   `json:"artist"`
	Album       string   `json:"album"`
	Action      string   `json:"action"`
	Source      *string  `json:"source,omitempty"`
	Reason      *string  `json:"reason,omitempty"`
	PositionSec *float64 `json:"position_sec,omitempty"`
	DurationSec *float64 `json:"duration_sec,omitempty"`
	ListenedSec *float64 `json:"listened_sec,omitempty"`
}

// HistoryEvents returns listening events in the half-open range [from, to),
// newest first, without 'progress' heartbeats. Clients compute the range for
// the calendar days they render in the device timezone and send UTC instants;
// the server only filters and normalizes. Bounds compare as stored text on the
// second precision, which orders correctly against both "Z" and "+00:00"
// suffixes (same convention as the metrics cutoffs). limit is a safety cap:
// truncated reports that more rows exist beyond it.
func (s *Store) HistoryEvents(from, to time.Time, limit int) ([]HistoryEvent, bool, error) {
	if limit < 1 {
		limit = 2000
	}
	rows, err := QueryAll(s.DB, func(rows *sql.Rows, ev *HistoryEvent) error {
		var source, reason sql.NullString
		var position, duration, listened sql.NullFloat64
		if err := rows.Scan(&ev.ID, &ev.Ts, &ev.TrackID, &ev.Title, &ev.Artist, &ev.Album,
			&ev.Action, &source, &reason, &position, &duration, &listened); err != nil {
			return err
		}
		if source.Valid {
			ev.Source = &source.String
		}
		if reason.Valid {
			ev.Reason = &reason.String
		}
		if position.Valid {
			ev.PositionSec = &position.Float64
		}
		if duration.Valid {
			ev.DurationSec = &duration.Float64
		}
		if listened.Valid {
			ev.ListenedSec = &listened.Float64
		}
		if at, ok := parseTimestamp(ev.Ts); ok {
			ev.Ts = at.Format(time.RFC3339Nano)
		}
		return nil
	}, `
SELECT h.id, h.ts, h.track_id, COALESCE(t.title,''), COALESCE(t.artist,''), COALESCE(t.album,''),
       h.action, h.source, h.reason, h.position_sec, h.duration_sec, h.listened_sec
FROM listening_history h
LEFT JOIN tracks t ON t.id = h.track_id
WHERE h.profile_id = ? AND h.ts >= ? AND h.ts < ? AND h.action <> 'progress'
ORDER BY h.ts DESC, h.id DESC
LIMIT ?`, s.ProfileID,
		from.UTC().Format("2006-01-02T15:04:05"), to.UTC().Format("2006-01-02T15:04:05"), limit+1)
	if err != nil {
		return nil, false, err
	}
	truncated := len(rows) > limit
	if truncated {
		rows = rows[:limit]
	}
	return rows, truncated, nil
}
