package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

func makeTestPNGWithSize(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	var state uint32 = 0x12345678
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			state = state*1664525 + 1013904223
			n := uint8(state >> 24)
			img.Set(x, y, color.RGBA{R: uint8((x + int(n/3)) % 256), G: uint8((y + int(n/2)) % 256), B: n, A: 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func probeImageSize(t *testing.T, data []byte) (int, int) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "probe.webp")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatalf("write probe file: %v", err)
	}
	out, err := exec.Command("ffprobe", "-v", "error", "-select_streams", "v:0",
		"-show_entries", "stream=width,height", "-of", "csv=p=0", p).Output()
	if err != nil {
		t.Fatalf("ffprobe failed: %v", err)
	}
	parts := strings.Split(strings.TrimSpace(string(out)), ",")
	if len(parts) != 2 {
		t.Fatalf("unexpected ffprobe output: %q", string(out))
	}
	w, err1 := strconv.Atoi(parts[0])
	h, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil {
		t.Fatalf("parse ffprobe size %q: %v %v", string(out), err1, err2)
	}
	return w, h
}

func makeTestPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 255, G: 0, B: 0, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func newTestServer(t *testing.T) (*Server, *Store, string) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	imagesDir := filepath.Join(dir, "images")
	store, err := OpenStore(dbPath, imagesDir)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	openapiJSON, err := openapiJSONFromYAML(openapiYAML)
	if err != nil {
		t.Fatalf("openapi yaml parse: %v", err)
	}
	web := fstest.MapFS{"index.html": {Data: []byte("<html></html>")}}
	srv := NewServer(store, web, openapiYAML, openapiJSON, time.Now())
	return srv, store, imagesDir
}

func uploadMultipart(t *testing.T, handler http.Handler, field, filename string, content []byte) *httptest.ResponseRecorder {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile(field, filename)
	if err != nil {
		t.Fatalf("create form file: %v", err)
	}
	if _, err := fw.Write(content); err != nil {
		t.Fatalf("write form file: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/images", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func postJSON(handler http.Handler, path string, payload any) *httptest.ResponseRecorder {
	b, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestImageUploadValidationAndFetch(t *testing.T) {
	srv, _, _ := newTestServer(t)
	h := srv.Routes()

	// Missing field -> 400
	rec := uploadMultipart(t, h, "wrong", "a.png", makeTestPNG(t))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing file field, got %d: %s", rec.Code, rec.Body.String())
	}

	// Unsupported type (SVG) -> 400
	rec = uploadMultipart(t, h, "file", "evil.svg", []byte("<svg xmlns='http://www.w3.org/2000/svg'><script>alert(1)</script></svg>"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for svg, got %d: %s", rec.Code, rec.Body.String())
	}

	// Empty file -> 400
	rec = uploadMultipart(t, h, "file", "empty.png", nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty file, got %d: %s", rec.Code, rec.Body.String())
	}

	// Valid PNG upload -> 200 (transcoded to WebP)
	pngData := makeTestPNG(t)
	rec = uploadMultipart(t, h, "file", "shot.png", pngData)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for png upload, got %d: %s", rec.Code, rec.Body.String())
	}
	var img LogImage
	if err := json.Unmarshal(rec.Body.Bytes(), &img); err != nil {
		t.Fatalf("decode image response: %v", err)
	}
	if img.ID == "" || img.URL != "/api/images/"+img.ID || img.MimeType != "image/webp" || img.SizeBytes <= 0 {
		t.Fatalf("unexpected image metadata: %+v", img)
	}

	// Fetch image back
	getReq := httptest.NewRequest(http.MethodGet, img.URL, nil)
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("expected 200 fetching image, got %d", getRec.Code)
	}
	if got := getRec.Header().Get("Content-Type"); got != "image/webp" {
		t.Fatalf("expected Content-Type image/webp, got %q", got)
	}
	if got := getRec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("expected nosniff header, got %q", got)
	}
	if !strings.Contains(getRec.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("expected immutable cache-control, got %q", getRec.Header().Get("Cache-Control"))
	}
	body, _ := io.ReadAll(getRec.Result().Body)
	if int64(len(body)) != img.SizeBytes {
		t.Fatalf("downloaded byte length mismatch: got %d want %d", len(body), img.SizeBytes)
	}
	if w, ht := probeImageSize(t, body); w != 2 || ht != 2 {
		t.Fatalf("expected small image not upscaled (2x2), got %dx%d", w, ht)
	}

	// Large landscape PNG -> scaled down to width 1080, aspect ratio preserved
	largeData := makeTestPNGWithSize(t, 2000, 1000)
	largeRec := uploadMultipart(t, h, "file", "large.png", largeData)
	if largeRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for large png upload, got %d: %s", largeRec.Code, largeRec.Body.String())
	}
	var largeImg LogImage
	if err := json.Unmarshal(largeRec.Body.Bytes(), &largeImg); err != nil {
		t.Fatalf("decode large image response: %v", err)
	}
	if largeImg.MimeType != "image/webp" || largeImg.SizeBytes >= int64(len(largeData)) {
		t.Fatalf("expected compressed webp smaller than %d bytes, got %+v", len(largeData), largeImg)
	}
	largeGet := httptest.NewRequest(http.MethodGet, largeImg.URL, nil)
	largeGetRec := httptest.NewRecorder()
	h.ServeHTTP(largeGetRec, largeGet)
	largeBody, _ := io.ReadAll(largeGetRec.Result().Body)
	if w, ht := probeImageSize(t, largeBody); w != 1080 || ht != 540 {
		t.Fatalf("expected resized image 1080x540, got %dx%d", w, ht)
	}

	// Large portrait PNG -> scaled down to height 1080, aspect ratio preserved
	portraitData := makeTestPNGWithSize(t, 1200, 2400)
	portraitRec := uploadMultipart(t, h, "file", "portrait.png", portraitData)
	if portraitRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for portrait png upload, got %d: %s", portraitRec.Code, portraitRec.Body.String())
	}
	var portraitImg LogImage
	if err := json.Unmarshal(portraitRec.Body.Bytes(), &portraitImg); err != nil {
		t.Fatalf("decode portrait image response: %v", err)
	}
	portraitGet := httptest.NewRequest(http.MethodGet, portraitImg.URL, nil)
	portraitGetRec := httptest.NewRecorder()
	h.ServeHTTP(portraitGetRec, portraitGet)
	portraitBody, _ := io.ReadAll(portraitGetRec.Result().Body)
	if w, ht := probeImageSize(t, portraitBody); w != 540 || ht != 1080 {
		t.Fatalf("expected resized portrait 540x1080, got %dx%d", w, ht)
	}

	// Missing image -> 404
	missReq := httptest.NewRequest(http.MethodGet, "/api/images/nonexistent", nil)
	missRec := httptest.NewRecorder()
	h.ServeHTTP(missRec, missReq)
	if missRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown image, got %d", missRec.Code)
	}
}

func TestImageOversizedRejected(t *testing.T) {
	srv, _, _ := newTestServer(t)
	h := srv.Routes()

	big := make([]byte, maxImageBytes+1)
	copy(big, makeTestPNG(t))
	rec := uploadMultipart(t, h, "file", "big.png", big)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized image, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestAttachQueryDeleteAndCleanupImages(t *testing.T) {
	srv, store, imagesDir := newTestServer(t)
	h := srv.Routes()
	pngData := makeTestPNG(t)

	upload := func() LogImage {
		t.Helper()
		rec := uploadMultipart(t, h, "file", "s.png", pngData)
		if rec.Code != http.StatusOK {
			t.Fatalf("upload failed: %d %s", rec.Code, rec.Body.String())
		}
		var img LogImage
		if err := json.Unmarshal(rec.Body.Bytes(), &img); err != nil {
			t.Fatalf("decode: %v", err)
		}
		return img
	}

	img1 := upload()
	img2 := upload()
	img3 := upload()

	// Non-existent image id -> 400
	rec := postJSON(h, "/api/logs", map[string]any{
		"app": "app1", "level": "error", "message": "bad img", "images": []string{"does-not-exist"},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for nonexistent image id, got %d: %s", rec.Code, rec.Body.String())
	}

	// Duplicate image id across batch -> 400 and atomic rollback (img1 stays unbound)
	rec = postJSON(h, "/api/logs", []map[string]any{
		{"app": "app1", "level": "info", "message": "first", "images": []string{img1.ID}},
		{"app": "app1", "level": "info", "message": "second", "images": []string{img1.ID}},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for duplicate batch image id, got %d: %s", rec.Code, rec.Body.String())
	}

	// Valid log with image + log without image
	rec = postJSON(h, "/api/logs", []map[string]any{
		{"app": "app1", "level": "error", "message": "with screenshot", "images": []string{img1.ID, img2.ID}},
		{"app": "app1", "level": "info", "message": "plain log"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 posting logs, got %d: %s", rec.Code, rec.Body.String())
	}

	// Re-attaching already bound image -> 400
	rec = postJSON(h, "/api/logs", map[string]any{
		"app": "app1", "level": "error", "message": "reuse", "images": []string{img1.ID},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for already bound image, got %d: %s", rec.Code, rec.Body.String())
	}

	// Query has_images=true returns only the screenshot log with both images
	qReq := httptest.NewRequest(http.MethodGet, "/api/logs?has_images=true", nil)
	qRec := httptest.NewRecorder()
	h.ServeHTTP(qRec, qReq)
	if qRec.Code != http.StatusOK {
		t.Fatalf("query failed: %d %s", qRec.Code, qRec.Body.String())
	}
	var list logListResponse
	if err := json.Unmarshal(qRec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if list.Total != 1 || len(list.Items) != 1 {
		t.Fatalf("expected 1 log with images, got total=%d len=%d", list.Total, len(list.Items))
	}
	if len(list.Items[0].Images) != 2 {
		t.Fatalf("expected 2 attached images, got %d", len(list.Items[0].Images))
	}
	if list.Items[0].Images[0].ID != img1.ID || list.Items[0].Images[1].ID != img2.ID {
		t.Fatalf("unexpected image order: %+v", list.Items[0].Images)
	}

	// Self metrics reports 3 images (2 bound + 1 orphan)
	metrics := store.CollectSelfMetrics(filepath.Join(filepath.Dir(imagesDir), "test.db"))
	if metrics.ImagesCount != 3 {
		t.Fatalf("expected images_count=3, got %d", metrics.ImagesCount)
	}

	// Remember disk paths before deletion
	p1, _, _ := store.GetImageFile(img1.ID)
	p2, _, _ := store.GetImageFile(img2.ID)
	p3, _, _ := store.GetImageFile(img3.ID)

	// Delete the log by ID removes attached files on disk
	delReq := httptest.NewRequest(http.MethodDelete, "/api/logs/"+strconv.FormatInt(list.Items[0].ID, 10), nil)
	delRec := httptest.NewRecorder()
	h.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("delete log failed: %d %s", delRec.Code, delRec.Body.String())
	}
	for _, p := range []string{p1, p2} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatalf("expected image file %s removed on delete, err=%v", p, err)
		}
	}

	// Cleanup removes stale orphan image (img3)
	future := time.Now().Add(2 * time.Hour).UnixMilli()
	_, _, orphanDeleted, err := store.Cleanup(future, 14, 90)
	if err != nil {
		t.Fatalf("cleanup failed: %v", err)
	}
	if orphanDeleted != 1 {
		t.Fatalf("expected 1 orphan image deleted, got %d", orphanDeleted)
	}
	if _, err := os.Stat(p3); !os.IsNotExist(err) {
		t.Fatalf("expected orphan file %s removed on cleanup, err=%v", p3, err)
	}

	// Cleanup also removes expired log images
	imgExpired := upload()
	pExpired, _, _ := store.GetImageFile(imgExpired.ID)
	oldTime := time.Now().Add(-20 * 24 * time.Hour).UnixMilli()
	if _, err := store.InsertLogs([]logInsert{{
		App: "app1", Level: "info", Message: "old", ImageIDs: []string{imgExpired.ID}, Timestamp: oldTime,
	}}, oldTime); err != nil {
		t.Fatalf("insert expired log: %v", err)
	}
	infoN, _, _, err := store.Cleanup(time.Now().UnixMilli(), 14, 90)
	if err != nil {
		t.Fatalf("cleanup expired failed: %v", err)
	}
	if infoN != 1 {
		t.Fatalf("expected 1 expired info log deleted, got %d", infoN)
	}
	if _, err := os.Stat(pExpired); !os.IsNotExist(err) {
		t.Fatalf("expected expired log image file %s removed, err=%v", pExpired, err)
	}
}

func TestSettingsAndManualCleanup(t *testing.T) {
	srv, store, imagesDir := newTestServer(t)
	h := srv.Routes()

	// Default settings
	req := httptest.NewRequest(http.MethodGet, "/api/settings", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("get settings failed: %d %s", rec.Code, rec.Body.String())
	}
	var got SettingsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode settings: %v", err)
	}
	if got.RetainInfoDays != 14 || got.RetainErrorDays != 90 || got.CleanupIntervalMinutes != 60 {
		t.Fatalf("unexpected defaults: %+v", got)
	}
	if got.ImagesDir != imagesDir {
		t.Fatalf("expected images_dir=%q, got %q", imagesDir, got.ImagesDir)
	}

	// Update settings with invalid value -> 400
	badBody := strings.NewReader(`{"retain_info_days":0,"retain_error_days":90,"cleanup_interval_minutes":60}`)
	badReq := httptest.NewRequest(http.MethodPut, "/api/settings", badBody)
	badReq.Header.Set("Content-Type", "application/json")
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid settings, got %d: %s", badRec.Code, badRec.Body.String())
	}

	// Valid PUT persists in SQLite
	putBody := strings.NewReader(`{"retain_info_days":7,"retain_error_days":30,"cleanup_interval_minutes":15}`)
	putReq := httptest.NewRequest(http.MethodPut, "/api/settings", putBody)
	putReq.Header.Set("Content-Type", "application/json")
	putRec := httptest.NewRecorder()
	h.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("put settings failed: %d %s", putRec.Code, putRec.Body.String())
	}
	loaded, err := store.LoadCleanupSettings(CleanupSettings{RetainInfoDays: 14, RetainErrorDays: 90, CleanupIntervalMinutes: 60})
	if err != nil {
		t.Fatalf("load persisted settings: %v", err)
	}
	if loaded.RetainInfoDays != 7 || loaded.RetainErrorDays != 30 || loaded.CleanupIntervalMinutes != 15 {
		t.Fatalf("unexpected persisted settings: %+v", loaded)
	}

	// Insert an 8-day-old info log and trigger POST /api/cleanup -> deleted under 7-day policy
	old := time.Now().Add(-8 * 24 * time.Hour).UnixMilli()
	if _, err := store.InsertLogs([]logInsert{{App: "app1", Level: "info", Message: "stale", Timestamp: old}}, old); err != nil {
		t.Fatalf("insert stale log: %v", err)
	}
	cleanReq := httptest.NewRequest(http.MethodPost, "/api/cleanup", nil)
	cleanRec := httptest.NewRecorder()
	h.ServeHTTP(cleanRec, cleanReq)
	if cleanRec.Code != http.StatusOK {
		t.Fatalf("manual cleanup failed: %d %s", cleanRec.Code, cleanRec.Body.String())
	}
	var cleanRes CleanupResult
	if err := json.Unmarshal(cleanRec.Body.Bytes(), &cleanRes); err != nil {
		t.Fatalf("decode cleanup result: %v", err)
	}
	if cleanRes.InfoDeleted != 1 {
		t.Fatalf("expected 1 info log deleted under 7d retention, got %+v", cleanRes)
	}
}

func TestCORSAllowAll(t *testing.T) {
	srv, _, _ := newTestServer(t)
	h := srv.Routes()

	for _, path := range []string{"/api/settings", "/openapi.yaml", "/any/path"} {
		req := httptest.NewRequest(http.MethodOptions, path, nil)
		req.Header.Set("Origin", "https://example.com")
		req.Header.Set("Access-Control-Request-Method", "PATCH")
		req.Header.Set("Access-Control-Request-Headers", "X-Custom-Header")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("%s OPTIONS expected 204, got %d", path, rec.Code)
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "*" {
			t.Fatalf("%s Allow-Origin expected *, got %q", path, got)
		}
		if got := rec.Header().Get("Access-Control-Allow-Methods"); got != "*" {
			t.Fatalf("%s Allow-Methods expected *, got %q", path, got)
		}
		if got := rec.Header().Get("Access-Control-Allow-Headers"); got != "*" {
			t.Fatalf("%s Allow-Headers expected *, got %q", path, got)
		}
	}
}
