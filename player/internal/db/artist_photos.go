package db

import (
	"database/sql"
	"errors"
	"time"
)

// ArtistPhoto is a photo stored for an artist: found online by the Python
// side (source "deezer") or set by an administrator (source "admin").
// NameKey is the normalized name: spaces collapsed, lower case.
type ArtistPhoto struct {
	ID      int64
	NameKey string
	Path    string
	Source  string
}

func (s *Store) ListArtistPhotos() ([]ArtistPhoto, error) {
	return QueryAll(s.DB, func(rows *sql.Rows, p *ArtistPhoto) error {
		return rows.Scan(&p.ID, &p.NameKey, &p.Path, &p.Source)
	}, `
SELECT id, name_key, path, source FROM artist_photos
WHERE status = 'found' AND COALESCE(path, '') != ''`)
}

// ArtistPhotoRow returns the stored row for a normalized artist name,
// whatever its status.
func (s *Store) ArtistPhotoRow(nameKey string) (ArtistPhoto, bool, error) {
	var p ArtistPhoto
	// COALESCE: a "missing" lookup row stores a NULL path.
	err := s.DB.QueryRow(`
SELECT id, name_key, COALESCE(path, ''), source FROM artist_photos
WHERE name_key = ?`, nameKey).Scan(&p.ID, &p.NameKey, &p.Path, &p.Source)
	if errors.Is(err, sql.ErrNoRows) {
		return ArtistPhoto{}, false, nil
	}
	if err != nil {
		return ArtistPhoto{}, false, err
	}
	return p, true, nil
}

// SaveArtistPhoto upserts a found photo for the normalized artist name
// (name_key is unique) and returns the row id. source says who set it
// ("deezer", "admin").
func (s *Store) SaveArtistPhoto(nameKey, artist, path, source string) (int64, error) {
	var id int64
	err := s.DB.QueryRow(`
INSERT INTO artist_photos(name_key, artist, path, status, source, checked_at)
VALUES (?, ?, ?, 'found', ?, ?)
ON CONFLICT(name_key) DO UPDATE SET
  artist = excluded.artist, path = excluded.path, status = 'found',
  source = excluded.source, checked_at = excluded.checked_at
RETURNING id`,
		nameKey, artist, path, source, time.Now().UTC().Format(time.RFC3339Nano)).Scan(&id)
	if err != nil {
		return 0, err
	}
	return id, nil
}

// DeleteArtistPhoto removes the row for a normalized name; it reports
// whether a row was removed.
func (s *Store) DeleteArtistPhoto(nameKey string) (bool, error) {
	res, err := s.DB.Exec(`DELETE FROM artist_photos WHERE name_key = ?`, nameKey)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

func (s *Store) ArtistPhotoPath(id int64) (string, bool, error) {
	var path string
	err := s.DB.QueryRow(`
SELECT path FROM artist_photos
WHERE id = ? AND status = 'found' AND COALESCE(path, '') != ''`, id).Scan(&path)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return path, true, nil
}
