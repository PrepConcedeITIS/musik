package api

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"image"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"

	_ "golang.org/x/image/webp"
)

// Admin-set artist photos live in their own cache folder and file-name
// prefix, so a delete only ever removes a file this server wrote itself and
// a Deezer-fetched photo is never clobbered in place by a later upload.
const (
	artistPhotoSourceAdmin = "admin"
	artistPhotoMaxBytes    = 12 << 20 // 12 MiB per image
	artistPhotoMaxMemory   = 8 << 20
)

// artistNameKey normalizes an artist name exactly like the Python fetcher
// (src/musik/artwork/artists.py) and app.js artistKey: whitespace
// collapsed, lower case.
func artistNameKey(name string) string {
	return strings.ToLower(strings.Join(strings.Fields(name), " "))
}

func (s *Server) artistPhotoDir() string {
	return filepath.Join(s.Cfg.DataRoot(), "cache", "artwork", "artists")
}

func artistPhotoStem(nameKey string) string {
	sum := md5.Sum([]byte(nameKey))
	return "admin_" + hex.EncodeToString(sum[:])
}

// artistPhotoExt validates image bytes and returns the file extension to
// store them under. Decoding also rejects truncated or disguised files.
func artistPhotoExt(data []byte) (string, bool) {
	if len(data) == 0 || len(data) > artistPhotoMaxBytes {
		return "", false
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return "", false
	}
	switch http.DetectContentType(data) {
	case "image/jpeg":
		return ".jpg", true
	case "image/png":
		return ".png", true
	case "image/gif":
		return ".gif", true
	case "image/webp":
		return ".webp", true
	}
	return "", false
}

// handleArtistPhotoSet stores an admin-uploaded photo for an artist:
// multipart form with "artist" (the name) and "file" (the image). The row
// upserts on name_key, replacing a Deezer-fetched photo; the fetcher skips
// artists whose photo file already exists, so the manual photo sticks.
func (s *Server) handleArtistPhotoSet(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, artistPhotoMaxBytes+(1<<20))
	if err := r.ParseMultipartForm(artistPhotoMaxMemory); err != nil {
		writeErr(w, 400, "bad_multipart", "не удалось прочитать форму")
		return
	}
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	artist := ""
	if vals := r.MultipartForm.Value["artist"]; len(vals) > 0 {
		artist = strings.TrimSpace(vals[0])
	}
	if artist == "" {
		writeErr(w, 400, "no_artist", "укажите артиста")
		return
	}
	var hdr *multipart.FileHeader
	for _, name := range []string{"file", "image", "photo"} {
		if files := r.MultipartForm.File[name]; len(files) > 0 {
			hdr = files[0]
			break
		}
	}
	if hdr == nil {
		writeErr(w, 400, "no_file", "нет файла изображения")
		return
	}
	if hdr.Size > artistPhotoMaxBytes {
		writeErr(w, 413, "too_large", "изображение слишком большое")
		return
	}
	src, err := hdr.Open()
	if err != nil {
		writeErr(w, 400, "bad_file", "не удалось открыть файл")
		return
	}
	defer src.Close()
	data, err := io.ReadAll(io.LimitReader(src, artistPhotoMaxBytes+1))
	if err != nil {
		writeErr(w, 400, "read", "не удалось прочитать файл")
		return
	}
	ext, ok := artistPhotoExt(data)
	if !ok {
		writeErr(w, 400, "bad_image", "нужно изображение: JPEG, PNG, GIF или WebP")
		return
	}
	nameKey := artistNameKey(artist)
	dir := s.artistPhotoDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		writeErr(w, 500, "mkdir", "не удалось создать папку кэша")
		return
	}
	// Drop files from an earlier set that used a different extension.
	stem := artistPhotoStem(nameKey)
	if olds, err := filepath.Glob(filepath.Join(dir, stem+".*")); err == nil {
		for _, old := range olds {
			_ = os.Remove(old)
		}
	}
	path := filepath.Join(dir, stem+ext)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		writeErr(w, 500, "write", "не удалось сохранить изображение")
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		writeErr(w, 500, "write", "не удалось сохранить изображение")
		return
	}
	id, err := s.Store.SaveArtistPhoto(nameKey, artist, path, artistPhotoSourceAdmin)
	if err != nil {
		writeErr(w, 500, "db", err.Error())
		return
	}
	writeJSON(w, map[string]any{
		"ok":       true,
		"name_key": nameKey,
		"artist":   artist,
		"id":       id,
		"url":      "/api/artist-photos/" + strconv.FormatInt(id, 10),
		"source":   artistPhotoSourceAdmin,
	})
}

// handleArtistPhotoDelete removes the photo stored for an artist
// (?artist=<name>). The file is deleted from disk only when this server
// wrote it (source "admin" inside the photo cache); a Deezer-fetched row is
// simply dropped so the fetcher may look the artist up again.
func (s *Server) handleArtistPhotoDelete(w http.ResponseWriter, r *http.Request) {
	artist := strings.TrimSpace(r.URL.Query().Get("artist"))
	if artist == "" {
		writeErr(w, 400, "no_artist", "укажите артиста")
		return
	}
	nameKey := artistNameKey(artist)
	row, ok, err := s.Store.ArtistPhotoRow(nameKey)
	if err != nil {
		writeErr(w, 500, "db", err.Error())
		return
	}
	if !ok {
		writeErr(w, 404, "not_found", "фото нет")
		return
	}
	removed, err := s.Store.DeleteArtistPhoto(nameKey)
	if err != nil {
		writeErr(w, 500, "db", err.Error())
		return
	}
	if !removed {
		writeErr(w, 404, "not_found", "фото нет")
		return
	}
	if row.Source == artistPhotoSourceAdmin &&
		strings.HasPrefix(row.Path, s.artistPhotoDir()+string(os.PathSeparator)) {
		_ = os.Remove(row.Path)
	}
	writeJSON(w, map[string]any{"ok": true, "removed": true, "name_key": nameKey})
}
