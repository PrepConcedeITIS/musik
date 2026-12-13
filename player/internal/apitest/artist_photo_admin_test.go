package apitest

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
)

func testPNG(t *testing.T, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func artistPhotoFormReq(t *testing.T, path, artist, fileName string, data []byte) *http.Request {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if artist != "" {
		if err := mw.WriteField("artist", artist); err != nil {
			t.Fatal(err)
		}
	}
	part, err := mw.CreateFormFile("file", fileName)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, path, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req
}

// An admin sets an artist photo (replacing whatever Deezer found), it shows
// up in the shared photo map and serves as an image, and deleting it removes
// both the row and the entry.
func TestAdminArtistPhotoSetServeAndDelete(t *testing.T) {
	server := openTestServer(t)

	rec := serve(server, artistPhotoFormReq(t, "/api/admin/artist-photos", "Artist  One", "photo.png",
		testPNG(t, color.RGBA{R: 200, A: 255})))
	if rec.Code != 200 {
		t.Fatalf("set status=%d body=%s", rec.Code, rec.Body.String())
	}
	var set struct {
		OK      bool   `json:"ok"`
		NameKey string `json:"name_key"`
		ID      int64  `json:"id"`
		URL     string `json:"url"`
		Source  string `json:"source"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &set); err != nil {
		t.Fatal(err)
	}
	// The name normalizes the same way the Python fetcher and app.js do.
	if !set.OK || set.NameKey != "artist one" || set.ID == 0 || set.URL == "" || set.Source != "admin" {
		t.Fatalf("set=%+v body=%s", set, rec.Body.String())
	}

	// listPhotos decodes the photo map into a FRESH map every time:
	// json.Unmarshal into a reused map keeps stale keys and would hide
	// deletions.
	listPhotos := func() map[string]string {
		t.Helper()
		rec := serve(server, jsonReq("GET", "/api/artist-photos", ""))
		var out struct {
			Photos map[string]string `json:"photos"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Photos
	}

	// The photo shows up in the shared map and serves as an image.
	photos := listPhotos()
	if photos["artist one"] != set.URL {
		t.Fatalf("photos=%v want %s", photos, set.URL)
	}
	rec = serve(server, jsonReq("GET", set.URL, ""))
	if rec.Code != 200 || rec.Body.Len() == 0 {
		t.Fatalf("serve status=%d len=%d", rec.Code, rec.Body.Len())
	}

	// Setting again (differently spelled name) overwrites the same row:
	// name_key is unique, the map must keep exactly one entry.
	rec = serve(server, artistPhotoFormReq(t, "/api/admin/artist-photos", "ARTIST   one", "again.png",
		testPNG(t, color.RGBA{B: 200, A: 255})))
	if rec.Code != 200 {
		t.Fatalf("re-set status=%d body=%s", rec.Code, rec.Body.String())
	}
	photos = listPhotos()
	if len(photos) != 1 || photos["artist one"] == "" {
		t.Fatalf("photos after re-set=%v, want one row", photos)
	}

	// Bad requests: no artist, no file, not an image.
	rec = serve(server, artistPhotoFormReq(t, "/api/admin/artist-photos", "", "x.png",
		testPNG(t, color.RGBA{A: 255})))
	if rec.Code != 400 {
		t.Fatalf("no-artist status=%d", rec.Code)
	}
	rec = serve(server, artistPhotoFormReq(t, "/api/admin/artist-photos", "Artist", "x.txt",
		[]byte("not an image")))
	if rec.Code != 400 {
		t.Fatalf("bad-image status=%d", rec.Code)
	}

	// Delete removes the row; a second delete is a 404.
	rec = serve(server, httptest.NewRequest(http.MethodDelete, "/api/admin/artist-photos?artist=Artist%20One", nil))
	if rec.Code != 200 {
		t.Fatalf("delete status=%d body=%s", rec.Code, rec.Body.String())
	}
	if after := listPhotos(); len(after) != 0 {
		t.Fatalf("photo still listed: %v", after)
	}
	rec = serve(server, httptest.NewRequest(http.MethodDelete, "/api/admin/artist-photos?artist=Artist%20One", nil))
	if rec.Code != 404 {
		t.Fatalf("second delete status=%d", rec.Code)
	}
}
