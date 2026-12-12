package api

import (
	"encoding/json"
	"net/http"
	"time"

	"github.com/torwin-job/musik/player/internal/playback"
	"github.com/torwin-job/musik/player/internal/rules"
)

func (s *Server) handleMixes(w http.ResponseWriter, _ *http.Request) {
	today := playback.TodayWeekdayKind()
	blocks := s.globalBlocks()
	out := make([]map[string]any, 0, len(playback.Mixes))
	for _, m := range playback.Mixes {
		card := map[string]any{
			"kind": m.Kind, "title": m.Title, "subtitle": m.Subtitle,
			"highlight": m.Kind == "for_you" || m.Kind == "daily" || m.Kind == today,
			"today":     m.Kind == today,
		}
		switch m.Source {
		case playback.MixSourceLater:
			tracks, _ := s.Store.LaterList()
			card["tracks"] = len(tracks)
			card["ready"] = len(tracks) > 0
			card["playlist_id"] = nil
			card["special"] = playback.MixSourceLater
			if len(tracks) > 0 {
				card["cover_track_id"] = tracks[0].TrackID
			}
		case playback.MixSourceFavorites:
			tracks, _ := s.Store.FavoritesList()
			card["tracks"] = len(tracks)
			card["ready"] = len(tracks) > 0
			card["playlist_id"] = nil
			card["special"] = playback.MixSourceFavorites
			if len(tracks) > 0 {
				card["cover_track_id"] = tracks[0].TrackID
			}
		default:
			id, name, n, coverID, createdAt, err := s.mixMeta(m.Kind, blocks)
			if err != nil {
				writeErr(w, 500, "db", err.Error())
				return
			}
			card["playlist_id"] = nil
			card["name"] = name
			card["tracks"] = n
			card["ready"] = id != 0 && n > 0
			if id != 0 {
				card["playlist_id"] = id
				if coverID != 0 {
					card["cover_track_id"] = coverID
				}
				if createdAt != "" {
					card["generated_at"] = createdAt
					if generatedAt, err := time.Parse(time.RFC3339Nano, createdAt); err == nil {
						card["age_seconds"] = int64(time.Since(generatedAt).Seconds())
						card["stale"] = time.Since(generatedAt) > 36*time.Hour
					}
				}
			}
		}
		out = append(out, card)
	}
	writeJSON(w, map[string]any{
		"mixes":         out,
		"today_weekday": today,
		"hint":          "Полки пересобираются ночью; POST /api/jobs/mix_pack запускает обновление вручную",
	})
}

type mixResolveError struct {
	status int
	code   string
	msg    string
}

// resolveMix собирает список id треков подборки в порядке воспроизведения
// и возвращает отображаемое имя и режим. Общий для /api/mixes/{kind}/play
// и /api/mixes/{kind}/tracks, чтобы страница и запуск не расходились.
func (s *Server) resolveMix(kind string) (ids []int64, name string, mode string, merr *mixResolveError) {
	if mix, ok := playback.MixByKind(kind); ok {
		switch mix.Source {
		case playback.MixSourceLater:
			tracks, err := s.Store.LaterList()
			if err != nil {
				return nil, "", "", &mixResolveError{500, "db", err.Error()}
			}
			if len(tracks) == 0 {
				return nil, "", "", &mixResolveError{404, "empty", "Потом пусто — добавь треки кнопкой «Потом»"}
			}
			for _, t := range tracks {
				ids = append(ids, t.TrackID)
			}
			return ids, "Потом", "later", nil
		case playback.MixSourceFavorites:
			tracks, err := s.Store.FavoritesList()
			if err != nil {
				return nil, "", "", &mixResolveError{500, "db", err.Error()}
			}
			if len(tracks) == 0 {
				return nil, "", "", &mixResolveError{404, "empty", "Избранное пусто — жми ♥ на треке"}
			}
			for _, t := range tracks {
				ids = append(ids, t.TrackID)
			}
			return ids, "Избранное", "favorites", nil
		}
	}
	pl, err := s.Store.LatestPlaylist(kind)
	if err != nil {
		return nil, "", "", &mixResolveError{500, "db", err.Error()}
	}
	if pl == nil || len(pl.Tracks) == 0 {
		return nil, "", "", &mixResolveError{404, "empty", "плейлист не собран — нажми «Обновить миксы»"}
	}
	for _, t := range pl.Tracks {
		ids = append(ids, t.TrackID)
	}
	if blocks := s.globalBlocks(); blocks != nil {
		ids = blocks.FilterIDs(ids)
	}
	return ids, pl.Name, "playlist", nil
}

func (s *Server) handleMixPlay(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	if kind == "" {
		writeErr(w, 400, "kind_required", "kind required")
		return
	}

	var req struct {
		StartIndex   *int  `json:"start_index"`
		StartTrackID int64 `json:"start_track_id"`
		TrackID      int64 `json:"track_id"`
	}
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.StartTrackID == 0 && req.TrackID != 0 {
		req.StartTrackID = req.TrackID
	}

	ids, name, mode, merr := s.resolveMix(kind)
	if merr != nil {
		writeErr(w, merr.status, merr.code, merr.msg)
		return
	}
	if len(ids) == 0 {
		writeErr(w, 404, "empty", "в этом миксе не осталось треков")
		return
	}

	startIdx := 0
	if req.StartIndex != nil {
		startIdx = *req.StartIndex
	}
	sess := s.Play.StartFixed(ids, mode, name, kind, startIdx, req.StartTrackID)
	sess.Lock()
	defer sess.Unlock()
	writeJSON(w, s.playResponse(sess))
}

// handleMixTracks отдаёт список треков подборки — мобильный клиент открывает
// подборку как страницу (как альбом) вместо мгновенного запуска. Порядок и
// фильтрация (блокировки, «Потом»/«Избранное»/сгенерированные миксы) — те же,
// что у /api/mixes/{kind}/play.
func (s *Server) handleMixTracks(w http.ResponseWriter, r *http.Request) {
	kind := r.PathValue("kind")
	if kind == "" {
		writeErr(w, 400, "kind_required", "kind required")
		return
	}
	ids, name, _, merr := s.resolveMix(kind)
	if merr != nil {
		writeErr(w, merr.status, merr.code, merr.msg)
		return
	}
	tracks := make([]any, 0, len(ids))
	for _, id := range ids {
		if tj := s.trackJSON(id); tj != nil {
			tracks = append(tracks, tj)
		}
	}
	writeJSON(w, map[string]any{
		"kind": kind, "name": name, "tracks": tracks, "count": len(tracks),
	})
}

func (s *Server) mixMeta(kind string, blocks *rules.Evaluator) (id int64, name string, n int, coverID int64, createdAt string, err error) {
	if blocks == nil || !playback.GeneratedMixKind(kind) {
		return s.Store.PlaylistMeta(kind)
	}
	pl, err := s.Store.LatestPlaylist(kind)
	if err != nil || pl == nil {
		return 0, "", 0, 0, "", err
	}
	for _, track := range pl.Tracks {
		if blocks.HardBlocked(track.TrackID) {
			continue
		}
		if coverID == 0 {
			coverID = track.TrackID
		}
		n++
	}
	return pl.ID, pl.Name, n, coverID, pl.CreatedAt, nil
}
