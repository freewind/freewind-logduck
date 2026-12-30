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
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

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

	// Valid PNG upload -> 200
	pngData := makeTestPNG(t)
	rec = uploadMultipart(t, h, "file", "shot.png", pngData)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for png upload, got %d: %s", rec.Code, rec.Body.String())
	}
	var img LogImage
	if err := json.Unmarshal(rec.Body.Bytes(), &img); err != nil {
		t.Fatalf("decode image response: %v", err)
	}
	if img.ID == "" || img.URL != "/api/images/"+img.ID || img.MimeType != "image/png" || img.SizeBytes != int64(len(pngData)) {
		t.Fatalf("unexpected image metadata: %+v", img)
	}

	// Fetch image back
	getReq := httptest.NewRequest(http.MethodGet, img.URL, nil)
	getRec := httptest.NewRecorder()
	h.ServeHTTP(getRec, getReq)
	if getRec.Code != http.StatusOK {
		t.Fatalf("expected 200 fetching image, got %d", getRec.Code)
	}
	if got := getRec.Header().Get("Content-Type"); got != "image/png" {
		t.Fatalf("expected Content-Type image/png, got %q", got)
	}
	if got := getRec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("expected nosniff header, got %q", got)
	}
	if !strings.Contains(getRec.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("expected immutable cache-control, got %q", getRec.Header().Get("Cache-Control"))
	}
	body, _ := io.ReadAll(getRec.Result().Body)
	if !bytes.Equal(body, pngData) {
		t.Fatalf("downloaded bytes mismatch")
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
