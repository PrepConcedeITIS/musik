package library

import (
	"path/filepath"
	"regexp"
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

// creditSepRe mirrors the scanner's _SEP_RE (src/musik/scanner/collaborators.py):
// only explicit separators split a credit — a slash or semicolon between
// names, or a feat./ft. marker with surrounding spaces. "&" and the Russian
// "и" are deliberately NOT separators: they belong to many band names
// ("Simon & Garfunkel", "Король и Шут").
var creditSepRe = regexp.MustCompile(`(?i)\s*[/;]\s*|\s+(?:feat\.?|ft\.?)\s+`)

// splitCredit splits a raw artist credit into names the way the scanner's
// split_collaborators does. The scan stores that split in artist_segments and
// the read path trusts the stored segments, but older rows and imports may
// carry none — for those the separator rule is the fallback instead of
// substring guessing. A label without an explicit separator stays whole.
func splitCredit(credit string) []string {
	whole := strings.TrimSpace(credit)
	if whole == "" {
		return nil
	}
	parts := creditSepRe.Split(whole, -1)
	out := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		key := strings.ToLower(part)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, part)
	}
	if len(out) < 2 {
		return []string{whole}
	}
	return out
}

// creditContains reports whether want names any of the given credit names.
func creditContains(names []string, want string) bool {
	for _, name := range names {
		if strings.EqualFold(name, want) {
			return true
		}
	}
	return false
}

// PrimaryCreditName is the artist identity used for grouping: the first
// stored credit segment, or — when the row carries no stored split — the
// first name of the raw credit under the scanner's separator rule.
// Lowercased and trimmed; empty when no credit is known.
func PrimaryCreditName(artist string, segments []string) string {
	names := CreditNames(artist, segments)
	if len(names) == 0 {
		return ""
	}
	return names[0]
}

// CreditNames lists every artist credited on a track, lowercased: the stored
// segments when the scan stored them, otherwise the raw credit split by the
// scanner's separator rule. The radio repeat limits count a track under each
// of its credits, so a feature credit ("9mice; Kai Angel") is not a way to
// slip the same artist back into a queue.
func CreditNames(artist string, segments []string) []string {
	raw := segments
	if len(raw) == 0 {
		raw = splitCredit(artist)
	}
	out := make([]string, 0, len(raw))
	seen := map[string]bool{}
	for _, name := range raw {
		name = strings.ToLower(strings.TrimSpace(name))
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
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
		if !matched && len(gotSegments) == 0 {
			// No stored split: apply the scanner's separator rule to the raw
			// credit (the same fallback the clients do), so "A; B" answers to
			// "B" as well as to the whole label.
			matched = creditContains(splitCredit(gotArtist), want)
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

// GroupAlbumsForArtistSplit returns the album tiles an artist page lists,
// split into the two shelves the artist card shows:
//
//   - owned: albums whose album credit is the artist — the album_artist tag
//     when the tags carry one, else the album's primary artist (the same
//     AlbumOwner rule the album tiles are grouped by). A credit that names
//     several artists (a multi-name tag, or a raw label the scan never split
//     into segments) owns the album for every name it carries. These are the
//     artist's own albums, the «Альбомы» shelf;
//   - collections: albums the artist is not the album credit of but appears
//     on at least one track of — compilations, guest credits and
//     collaboration segments. These are the «Сборники» shelf.
//
// Grouping, counts and the game flag are identical to GroupAlbums, so a tile
// behaves the same here as everywhere else. An empty artist matches nothing.
func GroupAlbumsForArtistSplit(idx *index.Index, artist string) (owned, collections []AlbumGroup) {
	if idx == nil {
		return nil, nil
	}
	want := strings.TrimSpace(artist)
	if want == "" {
		return nil, nil
	}
	type agg struct {
		group    AlbumGroup
		featured bool // a track credits the artist without the album being theirs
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
		// A track credit counts as an appearance only when the album is not
		// the artist's own; MatchArtistAlbum's album-credit branch can never
		// fire here because a group's tag, when present, is its owner.
		if !strings.EqualFold(owner, want) &&
			MatchArtistAlbum(m.Artist, m.Artists, m.AlbumArtist, m.Album, want, "") {
			g.featured = true
		}
	}
	ownedOut := make([]AlbumGroup, 0, len(by))
	collOut := make([]AlbumGroup, 0, len(by))
	for _, g := range by {
		if creditContains(splitCredit(g.group.Artist), want) {
			ownedOut = append(ownedOut, g.group)
		} else if g.featured {
			collOut = append(collOut, g.group)
		}
	}
	sortArtistAlbumShelf(ownedOut)
	sortArtistAlbumShelf(collOut)
	return ownedOut, collOut
}

// sortArtistAlbumShelf orders one artist-page shelf: most tracks first (the
// GroupAlbums order), with an extra credit tie-break so two albums of one
// title stay deterministic.
func sortArtistAlbumShelf(groups []AlbumGroup) {
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Tracks != groups[j].Tracks {
			return groups[i].Tracks > groups[j].Tracks
		}
		if groups[i].Album != groups[j].Album {
			return groups[i].Album < groups[j].Album
		}
		return groups[i].Artist < groups[j].Artist
	})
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
