package library

import (
	"path/filepath"
	"sort"
	"strings"

	"github.com/torwin-job/musik/player/internal/index"
)

type ArtistGroup struct {
	Artist       string
	Tracks       int
	CoverTrackID int64
	HasArtwork   bool
}

type AlbumGroup struct {
	Artist       string
	Album        string
	Tracks       int
	CoverTrackID int64
	HasArtwork   bool
	// Game is true when the album's files live under a game-soundtrack folder
	// ("Steam OST", "GOG OST"): album titles like "Cyberpunk 2077" say nothing.
	Game bool
}

// gameSoundtrackDirs are library folders that hold game soundtracks (see the Steam/GOG importer).
var gameSoundtrackDirs = []string{"steam ost", "gog ost"}

// IsGameSoundtrackPath reports whether a track path lies in a game-soundtrack folder.
func IsGameSoundtrackPath(path string) bool {
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		part = strings.ToLower(strings.TrimSpace(part))
		for _, dir := range gameSoundtrackDirs {
			if part == dir {
				return true
			}
		}
	}
	return false
}

func MatchArtistAlbum(gotArtist string, gotSegments []string, gotAlbumArtist, gotAlbum, wantArtist, wantAlbum string) bool {
	if wantArtist != "" {
		want := strings.TrimSpace(wantArtist)
		// The raw label matches first so queries that carry a full
		// collaboration string keep working, then the album-level credit
		// (a compilation's album artist), then each stored segment.
		matched := strings.EqualFold(strings.TrimSpace(gotArtist), want) ||
			(gotAlbumArtist != "" && strings.EqualFold(strings.TrimSpace(gotAlbumArtist), want))
		if !matched {
			for _, segment := range gotSegments {
				if strings.EqualFold(strings.TrimSpace(segment), want) {
					matched = true
					break
				}
			}
		}
		if !matched {
			return false
		}
	}
	if wantAlbum != "" && !strings.EqualFold(strings.TrimSpace(gotAlbum), strings.TrimSpace(wantAlbum)) {
		return false
	}
	return true
}

func GroupArtists(idx *index.Index) []ArtistGroup {
	if idx == nil {
		return nil
	}
	by := map[string]*ArtistGroup{}
	n := idx.Size()
	for i := 0; i < n; i++ {
		m := idx.MetaAt(i)
		names := m.Artists
		if len(names) == 0 {
			names = []string{strings.TrimSpace(m.Artist)}
		}
		for _, name := range names {
			name = strings.TrimSpace(name)
			if name == "" {
				addArtistGroup(by, "Unknown", m)
				continue
			}
			addArtistGroup(by, name, m)
		}
	}
	out := make([]ArtistGroup, 0, len(by))
	for _, g := range by {
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Tracks != out[j].Tracks {
			return out[i].Tracks > out[j].Tracks
		}
		return out[i].Artist < out[j].Artist
	})
	return out
}

func addArtistGroup(by map[string]*ArtistGroup, name string, m index.Meta) {
	key := strings.ToLower(name)
	g := by[key]
	if g == nil {
		g = &ArtistGroup{Artist: name, CoverTrackID: m.ID, HasArtwork: m.ArtworkPath != ""}
		by[key] = g
	}
	g.Tracks++
}

func GroupAlbums(idx *index.Index) []AlbumGroup {
	if idx == nil {
		return nil
	}
	by := map[string]*AlbumGroup{}
	n := idx.Size()
	for i := 0; i < n; i++ {
		m := idx.MetaAt(i)
		album := strings.TrimSpace(m.Album)
		if album == "" {
			continue
		}
		// Group by the album artist (a compilation is one album), else the
		// primary collaborator segment, so a record credited to several
		// artists stays a single album entry instead of one per artist.
		artist := m.AlbumOwner()
		key := strings.ToLower(artist) + "\x00" + strings.ToLower(album)
		g := by[key]
		if g == nil {
			g = &AlbumGroup{
				Artist: artist, Album: album,
				CoverTrackID: m.ID, HasArtwork: m.ArtworkPath != "",
			}
			by[key] = g
		}
		g.Tracks++
		if IsGameSoundtrackPath(m.Path) {
			g.Game = true
		}
	}
	out := make([]AlbumGroup, 0, len(by))
	for _, g := range by {
		out = append(out, *g)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Tracks != out[j].Tracks {
			return out[i].Tracks > out[j].Tracks
		}
		return out[i].Album < out[j].Album
	})
	return out
}

// GroupAlbumsForArtist returns the album tiles an artist page lists: every
// album with at least one track crediting the artist — as the album owner, a
// collaboration segment or the album-level credit — mirroring how
// MatchArtistAlbum filters the track list on /api/library. Grouping, counts
// and the game flag are identical to GroupAlbums, so a tile behaves the same
// here as everywhere else. An empty artist matches nothing.
func GroupAlbumsForArtist(idx *index.Index, artist string) []AlbumGroup {
	if idx == nil {
		return nil
	}
	want := strings.TrimSpace(artist)
	if want == "" {
		return nil
	}
	type agg struct {
		group   AlbumGroup
		matched bool
	}
	by := map[string]*agg{}
	n := idx.Size()
	for i := 0; i < n; i++ {
		m := idx.MetaAt(i)
		album := strings.TrimSpace(m.Album)
		if album == "" {
			continue
		}
		owner := m.AlbumOwner()
		key := strings.ToLower(owner) + "\x00" + strings.ToLower(album)
		g := by[key]
		if g == nil {
			g = &agg{group: AlbumGroup{
				Artist: owner, Album: album,
				CoverTrackID: m.ID, HasArtwork: m.ArtworkPath != "",
			}}
			by[key] = g
		}
		g.group.Tracks++
		if IsGameSoundtrackPath(m.Path) {
			g.group.Game = true
		}
		if MatchArtistAlbum(m.Artist, m.Artists, m.AlbumArtist, m.Album, want, "") {
			g.matched = true
		}
	}
	out := make([]AlbumGroup, 0, len(by))
	for _, g := range by {
		if g.matched {
			out = append(out, g.group)
		}
	}
	// Same order as GroupAlbums (most tracks first), with an extra credit
	// tie-break so two albums of one title stay deterministic.
	sort.Slice(out, func(i, j int) bool {
		if out[i].Tracks != out[j].Tracks {
			return out[i].Tracks > out[j].Tracks
		}
		if out[i].Album != out[j].Album {
			return out[i].Album < out[j].Album
		}
		return out[i].Artist < out[j].Artist
	})
	return out
}

// MatchAlbum reports whether a track's credit and title are the album tile the
// interface shows. gotOwner comes from index.AlbumOwner, the same rule
// GroupAlbums groups by. An empty wantArtist accepts the title under any
// credit, which is how a title with no credit of its own is still reachable.
func MatchAlbum(gotOwner, gotAlbum, wantArtist, wantAlbum string) bool {
	if wantAlbum != "" && !strings.EqualFold(strings.TrimSpace(gotAlbum), strings.TrimSpace(wantAlbum)) {
		return false
	}
	if wantArtist != "" && !strings.EqualFold(strings.TrimSpace(gotOwner), strings.TrimSpace(wantArtist)) {
		return false
	}
	return true
}
