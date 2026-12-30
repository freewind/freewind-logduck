package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"os"
	"path"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Server struct {
	store       *Store
	web         fs.FS
	openapiYAML []byte
	openapiJSON []byte
	startedAt   time.Time

	settingsMu  sync.Mutex
	settings    CleanupSettings
	lastCleanup *CleanupResult
	cleanupMu   sync.Mutex
	reloadCh    chan struct{}
}

func NewServer(store *Store, web fs.FS, openapiYAML, openapiJSON []byte, startedAt time.Time) *Server {
	return &Server{
		store:       store,
		web:         web,
		openapiYAML: openapiYAML,
		openapiJSON: openapiJSON,
		startedAt:   startedAt,
		settings: CleanupSettings{
			RetainInfoDays:         14,
			RetainErrorDays:        90,
			CleanupIntervalMinutes: 60,
		},
		reloadCh: make(chan struct{}, 1),
	}
}

func (s *Server) SetInitialCleanupSettings(cfg CleanupSettings) {
	s.settingsMu.Lock()
	s.settings = cfg
	s.settingsMu.Unlock()
}

func (s *Server) GetCleanupSettings() CleanupSettings {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	return s.settings
}

func (s *Server) RunCleanupOnce() (CleanupResult, error) {
	s.cleanupMu.Lock()
	defer s.cleanupMu.Unlock()
	cfg := s.GetCleanupSettings()
	now := time.Now().UnixMilli()
	infoN, errN, orphanN, err := s.store.Cleanup(now, cfg.RetainInfoDays, cfg.RetainErrorDays)
	if err != nil {
		return CleanupResult{}, err
	}
	res := CleanupResult{
		InfoDeleted:         infoN,
		ErrorDeleted:        errN,
		OrphanImagesDeleted: orphanN,
		RanAt:               now,
	}
	s.settingsMu.Lock()
	s.lastCleanup = &res
	s.settingsMu.Unlock()
	if infoN+errN+orphanN > 0 {
		log.Printf("cleanup removed %d debug/info logs (>%dd), %d warn/error logs (>%dd), %d orphan images",
			infoN, cfg.RetainInfoDays, errN, cfg.RetainErrorDays, orphanN)
	}
	return res, nil
}

func (s *Server) StartCleanupLoop(stop <-chan struct{}) {
	go func() {
		if _, err := s.RunCleanupOnce(); err != nil {
			log.Printf("cleanup failed: %v", err)
		}
		for {
			interval := time.Duration(s.GetCleanupSettings().CleanupIntervalMinutes) * time.Minute
			if interval < time.Minute {
				interval = time.Minute
			}
			timer := time.NewTimer(interval)
			select {
			case <-timer.C:
				if _, err := s.RunCleanupOnce(); err != nil {
					log.Printf("cleanup failed: %v", err)
				}
			case <-s.reloadCh:
				timer.Stop()
			case <-stop:
				timer.Stop()
				return
			}
		}
	}()
}

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/settings", s.handleGetSettings)
	mux.HandleFunc("PUT /api/settings", s.handlePutSettings)
	mux.HandleFunc("POST /api/cleanup", s.handlePostCleanup)
	mux.HandleFunc("POST /api/logs", s.handlePostLogs)
	mux.HandleFunc("GET /api/logs", s.handleListLogs)
	mux.HandleFunc("DELETE /api/logs", s.handleDeleteLogsByFilter)
	mux.HandleFunc("DELETE /api/logs/{id}", s.handleDeleteLog)
	mux.HandleFunc("POST /api/images", s.handlePostImage)
	mux.HandleFunc("GET /api/images/{id}", s.handleGetImage)
	mux.HandleFunc("POST /api/heartbeat", s.handlePostHeartbeat)
	mux.HandleFunc("GET /api/heartbeats", s.handleListHeartbeats)
	mux.HandleFunc("DELETE /api/heartbeats/{app}/{instanceId}", s.handleDeleteHeartbeat)
	mux.HandleFunc("GET /api/overview", s.handleOverview)
	mux.HandleFunc("GET /api/stats", s.handleStats)
	mux.HandleFunc("GET /api/meta", s.handleMeta)
	mux.HandleFunc("GET /openapi.yaml", s.handleOpenAPIYAML)
	mux.HandleFunc("GET /openapi.json", s.handleOpenAPIJSON)
	mux.HandleFunc("/", s.handleStatic)
	return s.withCORS(s.recoverPanic(s.logRequests(mux)))
}

func (s *Server) withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "*")
		w.Header().Set("Access-Control-Allow-Headers", "*")
		w.Header().Set("Access-Control-Max-Age", "86400")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) recoverPanic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				stack := string(debug.Stack())
				msg := fmt.Sprintf("http panic on %s %s: %v", r.Method, r.URL.Path, rec)
				log.Printf("%s\n%s", msg, stack)
				now := time.Now().UnixMilli()
				// 单次非递归写入自身错误，失败仅打 stderr，绝不二次入库。
				if _, err := s.store.InsertLogs([]logInsert{{
					App:       "logduck",
					Version:   buildVersion,
					Platform:  "linux",
					Level:     "error",
					Tag:       "panic",
					Message:   msg,
					Stack:     stack,
					Timestamp: now,
				}}, now); err != nil {
					s.store.RecordWriteError()
					log.Printf("self-log panic failed: %v", err)
				}
				writeErr(w, http.StatusInternalServerError, "internal server error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/openapi.") {
			dur := time.Since(start)
			if rec.status >= http.StatusBadRequest || dur >= 200*time.Millisecond {
				log.Printf("%s %s %d %s", r.Method, r.URL.RequestURI(), rec.status, dur.Round(time.Millisecond))
			}
		}
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		log.Printf("write json: %v", err)
	}
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func readBody(r *http.Request, limit int64) ([]byte, error) {
	defer r.Body.Close()
	body, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, limit))
	if err != nil {
		return nil, err
	}
	return body, nil
}

func (s *Server) handlePostLogs(w http.ResponseWriter, r *http.Request) {
	body, err := readBody(r, 32<<20)
	if err != nil {
		writeErr(w, http.StatusRequestEntityTooLarge, "request body too large or unreadable")
		return
	}
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		writeErr(w, http.StatusBadRequest, "body must be a JSON object or array")
		return
	}
	now := time.Now().UnixMilli()

	var rawItems []json.RawMessage
	switch trimmed[0] {
	case '[':
		if err := json.Unmarshal([]byte(trimmed), &rawItems); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON array: "+err.Error())
			return
		}
	case '{':
		rawItems = []json.RawMessage{json.RawMessage(trimmed)}
	default:
		writeErr(w, http.StatusBadRequest, "body must be a JSON object or array")
		return
	}

	items := make([]logInsert, 0, len(rawItems))
	for i, raw := range rawItems {
		item, err := parseLogInput(raw, now)
		if err != nil {
			if len(rawItems) == 1 {
				writeErr(w, http.StatusBadRequest, err.Error())
			} else {
				writeErr(w, http.StatusBadRequest, "invalid log at index "+strconv.Itoa(i)+": "+err.Error())
			}
			return
		}
		items = append(items, item)
	}
	inserted, err := s.store.InsertLogs(items, now)
	if err != nil {
		if errors.Is(err, errInvalidInput) {
			writeErr(w, http.StatusBadRequest, strings.TrimPrefix(err.Error(), errInvalidInput.Error()+": "))
			return
		}
		s.store.RecordWriteError()
		log.Printf("insert logs: %v", err)
		writeErr(w, http.StatusInternalServerError, "failed to write logs")
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"inserted": inserted})
}

func (s *Server) handlePostImage(w http.ResponseWriter, r *http.Request) {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/form-data" {
		writeErr(w, http.StatusBadRequest, "content-type must be multipart/form-data")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxImageBytes+(1<<20))
	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid multipart body: "+err.Error())
		return
	}
	var data []byte
	found := false
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				writeErr(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("image exceeds maximum size of %d MB", maxImageBytes>>20))
				return
			}
			writeErr(w, http.StatusBadRequest, "failed to read multipart body: "+err.Error())
			return
		}
		if part.FormName() != "file" {
			_ = part.Close()
			continue
		}
		found = true
		data, err = io.ReadAll(io.LimitReader(part, maxImageBytes+1))
		_ = part.Close()
		if err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				writeErr(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("image exceeds maximum size of %d MB", maxImageBytes>>20))
				return
			}
			writeErr(w, http.StatusBadRequest, "failed to read uploaded file")
			return
		}
		break
	}
	if !found {
		writeErr(w, http.StatusBadRequest, "multipart field 'file' is required")
		return
	}
	if len(data) == 0 {
		writeErr(w, http.StatusBadRequest, "uploaded image is empty")
		return
	}
	if len(data) > maxImageBytes {
		writeErr(w, http.StatusRequestEntityTooLarge, fmt.Sprintf("image exceeds maximum size of %d MB", maxImageBytes>>20))
		return
	}
	mimeType := http.DetectContentType(data)
	if _, ok := allowedImageExts[mimeType]; !ok {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("unsupported image type %q (allowed: png, jpeg, webp, gif)", mimeType))
		return
	}
	compressed, outMIME, err := compressImage(r.Context(), data, mimeType)
	if err != nil {
		s.store.RecordWriteError()
		log.Printf("compress image: %v", err)
		writeErr(w, http.StatusInternalServerError, "failed to compress image")
		return
	}
	img, err := s.store.SaveImage(compressed, outMIME, time.Now().UnixMilli())
	if err != nil {
		s.store.RecordWriteError()
		log.Printf("save image: %v", err)
		writeErr(w, http.StatusInternalServerError, "failed to save image")
		return
	}
	writeJSON(w, http.StatusOK, img)
}

func (s *Server) handleGetImage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	absPath, mimeType, err := s.store.GetImageFile(id)
	if errors.Is(err, sql.ErrNoRows) {
		writeErr(w, http.StatusNotFound, "image not found")
		return
	}
	if err != nil {
		log.Printf("get image %s: %v", id, err)
		writeErr(w, http.StatusInternalServerError, "failed to load image")
		return
	}
	f, err := os.Open(absPath)
	if errors.Is(err, os.ErrNotExist) {
		writeErr(w, http.StatusNotFound, "image not found")
		return
	}
	if err != nil {
		log.Printf("open image %s: %v", absPath, err)
		writeErr(w, http.StatusInternalServerError, "failed to open image")
		return
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		log.Printf("stat image %s: %v", absPath, err)
		writeErr(w, http.StatusInternalServerError, "failed to stat image")
		return
	}
	w.Header().Set("Content-Type", mimeType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	http.ServeContent(w, r, id, stat.ModTime(), f)
}

func parseOptionalInt64(values map[string][]string, key string) (*int64, error) {
	raw := strings.TrimSpace(firstValue(values, key))
	if raw == "" {
		return nil, nil
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return nil, errors.New(key + " must be an integer")
	}
	return &v, nil
}

func firstValue(values map[string][]string, key string) string {
	if v, ok := values[key]; ok && len(v) > 0 {
		return v[0]
	}
	return ""
}

func parseLogFilter(q map[string][]string) (LogFilter, error) {
	f := LogFilter{
		App:      strings.TrimSpace(firstValue(q, "app")),
		Version:  strings.TrimSpace(firstValue(q, "version")),
		Platform: strings.TrimSpace(firstValue(q, "platform")),
		DeviceID: strings.TrimSpace(firstValue(q, "device_id")),
		Level:    strings.TrimSpace(firstValue(q, "level")),
		Tag:      strings.TrimSpace(firstValue(q, "tag")),
		TraceID:  strings.TrimSpace(firstValue(q, "trace_id")),
		Q:        strings.TrimSpace(firstValue(q, "q")),
	}
	if f.Level != "" {
		if _, ok := levelRank[f.Level]; !ok {
			return f, errors.New("level must be one of debug|info|warn|error")
		}
	}
	var err error
	if f.From, err = parseOptionalInt64(q, "from"); err != nil {
		return f, err
	}
	if f.To, err = parseOptionalInt64(q, "to"); err != nil {
		return f, err
	}
	if f.MinDurationMS, err = parseOptionalInt64(q, "min_duration_ms"); err != nil {
		return f, err
	}
	switch strings.ToLower(strings.TrimSpace(firstValue(q, "has_images"))) {
	case "", "0", "false":
	case "1", "true":
		f.HasImages = true
	default:
		return f, errors.New("has_images must be true or false")
	}
	sortBy := strings.TrimSpace(firstValue(q, "sort"))
	if sortBy != "" && sortBy != "time_desc" && sortBy != "duration_desc" {
		return f, errors.New("sort must be one of time_desc|duration_desc")
	}
	f.Sort = sortBy
	if raw := strings.TrimSpace(firstValue(q, "limit")); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 0 {
			return f, errors.New("limit must be a non-negative integer")
		}
		if limit > 500 {
			limit = 500
		}
		f.Limit = limit
	}
	if raw := strings.TrimSpace(firstValue(q, "offset")); raw != "" {
		offset, err := strconv.Atoi(raw)
		if err != nil || offset < 0 {
			return f, errors.New("offset must be a non-negative integer")
		}
		f.Offset = offset
	}
	return f, nil
}

type logListResponse struct {
	Items  []Log `json:"items"`
	Total  int   `json:"total"`
	Limit  int   `json:"limit"`
	Offset int   `json:"offset"`
}

func (s *Server) handleListLogs(w http.ResponseWriter, r *http.Request) {
	f, err := parseLogFilter(r.URL.Query())
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	items, total, err := s.store.QueryLogs(f)
	if err != nil {
		log.Printf("query logs: %v", err)
		writeErr(w, http.StatusInternalServerError, "failed to query logs")
		return
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	writeJSON(w, http.StatusOK, logListResponse{Items: items, Total: total, Limit: limit, Offset: f.Offset})
}

func (s *Server) handleDeleteLog(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "id must be a positive integer")
		return
	}
	deleted, err := s.store.DeleteLog(id)
	if err != nil {
		log.Printf("delete log: %v", err)
		writeErr(w, http.StatusInternalServerError, "failed to delete log")
		return
	}
	if deleted == 0 {
		writeErr(w, http.StatusNotFound, "log not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"deleted": deleted})
}

func (s *Server) handleDeleteLogsByFilter(w http.ResponseWriter, r *http.Request) {
	f, err := parseLogFilter(r.URL.Query())
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if !f.HasCondition() {
		writeErr(w, http.StatusBadRequest, "at least one filter condition is required")
		return
	}
	deleted, err := s.store.DeleteLogsByFilter(f)
	if err != nil {
		log.Printf("delete logs: %v", err)
		writeErr(w, http.StatusInternalServerError, "failed to delete logs")
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"deleted": deleted})
}

func (s *Server) handlePostHeartbeat(w http.ResponseWriter, r *http.Request) {
	body, err := readBody(r, 1<<20)
	if err != nil {
		writeErr(w, http.StatusRequestEntityTooLarge, "request body too large or unreadable")
		return
	}
	hb, err := parseHeartbeatInput(body)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	now := time.Now().UnixMilli()
	if err := s.store.UpsertHeartbeat(hb, now); err != nil {
		s.store.RecordWriteError()
		log.Printf("upsert heartbeat: %v", err)
		writeErr(w, http.StatusInternalServerError, "failed to store heartbeat")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"app":          hb.App,
		"instance_id":  hb.InstanceID,
		"last_seen_at": now,
	})
}

type heartbeatListResponse struct {
	Items       []Heartbeat `json:"items"`
	Total       int         `json:"total"`
	GeneratedAt int64       `json:"generated_at"`
}

func (s *Server) handleListHeartbeats(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	app := strings.TrimSpace(firstValue(q, "app"))
	liveness := strings.TrimSpace(firstValue(q, "status"))
	if liveness != "" && liveness != "online" && liveness != "stale" && liveness != "offline" {
		writeErr(w, http.StatusBadRequest, "status must be one of online|stale|offline")
		return
	}
	health := strings.TrimSpace(firstValue(q, "health"))
	if health != "" && health != "ok" && health != "degraded" && health != "error" {
		writeErr(w, http.StatusBadRequest, "health must be one of ok|degraded|error")
		return
	}
	now := time.Now().UnixMilli()
	items, err := s.store.ListHeartbeats(app, liveness, health, now)
	if err != nil {
		log.Printf("list heartbeats: %v", err)
		writeErr(w, http.StatusInternalServerError, "failed to query heartbeats")
		return
	}
	writeJSON(w, http.StatusOK, heartbeatListResponse{Items: items, Total: len(items), GeneratedAt: now})
}

func (s *Server) handleDeleteHeartbeat(w http.ResponseWriter, r *http.Request) {
	app := r.PathValue("app")
	instanceID := r.PathValue("instanceId")
	deleted, err := s.store.DeleteHeartbeat(app, instanceID)
	if err != nil {
		log.Printf("delete heartbeat: %v", err)
		writeErr(w, http.StatusInternalServerError, "failed to delete heartbeat")
		return
	}
	if deleted == 0 {
		writeErr(w, http.StatusNotFound, "heartbeat not found")
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"deleted": deleted})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	now := time.Now()
	if err := s.store.Ping(ctx); err != nil {
		log.Printf("health ping: %v", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"ok":         false,
			"error":      "database unavailable",
			"checked_at": now.UnixMilli(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                 true,
		"version":            buildVersion,
		"uptime_sec":         int64(now.Sub(s.startedAt).Seconds()),
		"write_errors_total": s.store.WriteErrorsTotal(),
		"checked_at":         now.UnixMilli(),
	})
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	now := time.Now().UnixMilli()
	apps, err := s.store.Overview(now)
	if err != nil {
		log.Printf("overview: %v", err)
		writeErr(w, http.StatusInternalServerError, "failed to build overview")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"generated_at": now, "apps": apps})
}

func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := StatsFilter{
		App:     strings.TrimSpace(firstValue(q, "app")),
		Version: strings.TrimSpace(firstValue(q, "version")),
		Tag:     strings.TrimSpace(firstValue(q, "tag")),
		Sort:    strings.TrimSpace(firstValue(q, "sort")),
		Hours:   24,
		Limit:   100,
	}
	if f.Sort != "" && f.Sort != "count_desc" && f.Sort != "avg_ms_desc" && f.Sort != "max_ms_desc" && f.Sort != "error_desc" {
		writeErr(w, http.StatusBadRequest, "sort must be one of count_desc|avg_ms_desc|max_ms_desc|error_desc")
		return
	}
	if raw := strings.TrimSpace(firstValue(q, "hours")); raw != "" {
		hours, err := strconv.Atoi(raw)
		if err != nil || hours <= 0 {
			writeErr(w, http.StatusBadRequest, "hours must be a positive integer")
			return
		}
		if hours > 720 {
			hours = 720
		}
		f.Hours = hours
	}
	if raw := strings.TrimSpace(firstValue(q, "limit")); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit <= 0 {
			writeErr(w, http.StatusBadRequest, "limit must be a positive integer")
			return
		}
		if limit > 500 {
			limit = 500
		}
		f.Limit = limit
	}
	now := time.Now().UnixMilli()
	items, err := s.store.QueryStats(f, now)
	if err != nil {
		log.Printf("query stats: %v", err)
		writeErr(w, http.StatusInternalServerError, "failed to query stats")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"generated_at": now,
		"hours":        f.Hours,
		"items":        items,
	})
}

func (s *Server) handleMeta(w http.ResponseWriter, r *http.Request) {
	meta, err := s.store.Meta()
	if err != nil {
		log.Printf("meta: %v", err)
		writeErr(w, http.StatusInternalServerError, "failed to load meta")
		return
	}
	writeJSON(w, http.StatusOK, meta)
}

func (s *Server) buildSettingsResponse() SettingsResponse {
	s.settingsMu.Lock()
	cfg := s.settings
	var last *CleanupResult
	if s.lastCleanup != nil {
		cp := *s.lastCleanup
		last = &cp
	}
	s.settingsMu.Unlock()
	count, sizeMB, freeGB := s.store.ImagesStorageStats()
	return SettingsResponse{
		CleanupSettings:  cfg,
		ImagesDir:        s.store.imagesDir,
		ImagesDiskFreeGB: freeGB,
		ImagesCount:      count,
		ImagesSizeMB:     sizeMB,
		LastCleanup:      last,
	}
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.buildSettingsResponse())
}

func (s *Server) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	body, err := readBody(r, 1<<16)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid request body")
		return
	}
	var cfg CleanupSettings
	if err := json.Unmarshal(body, &cfg); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if err := validateCleanupSettings(cfg); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.SaveCleanupSettings(cfg); err != nil {
		s.store.RecordWriteError()
		log.Printf("save settings: %v", err)
		writeErr(w, http.StatusInternalServerError, "failed to save settings")
		return
	}
	s.settingsMu.Lock()
	s.settings = cfg
	s.settingsMu.Unlock()
	select {
	case s.reloadCh <- struct{}{}:
	default:
	}
	writeJSON(w, http.StatusOK, s.buildSettingsResponse())
}

func (s *Server) handlePostCleanup(w http.ResponseWriter, r *http.Request) {
	res, err := s.RunCleanupOnce()
	if err != nil {
		log.Printf("manual cleanup failed: %v", err)
		writeErr(w, http.StatusInternalServerError, "cleanup failed")
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleOpenAPIYAML(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(s.openapiYAML)
}

func (s *Server) handleOpenAPIJSON(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(s.openapiJSON)
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/api/") {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	clean := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if clean == "" {
		clean = "index.html"
	}
	if info, err := fs.Stat(s.web, clean); err != nil || info.IsDir() {
		if strings.HasPrefix(clean, "assets/") {
			writeErr(w, http.StatusNotFound, "not found")
			return
		}
		// SPA 路由（如 /docs）回落到 index.html。
		clean = "index.html"
	}
	if strings.HasPrefix(clean, "assets/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	f, err := s.web.Open(clean)
	if err != nil {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	defer f.Close()
	if ctype := mime.TypeByExtension(path.Ext(clean)); ctype != "" {
		w.Header().Set("Content-Type", ctype)
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = io.Copy(w, f)
}
