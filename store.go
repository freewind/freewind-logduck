package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	_ "modernc.org/sqlite"
)

const schema = `
CREATE TABLE IF NOT EXISTS logs (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  app TEXT NOT NULL,
  version TEXT NOT NULL DEFAULT '',
  platform TEXT NOT NULL DEFAULT '',
  device_id TEXT NOT NULL DEFAULT '',
  level TEXT NOT NULL,
  tag TEXT NOT NULL DEFAULT '',
  message TEXT NOT NULL,
  stack TEXT NOT NULL DEFAULT '',
  duration_ms INTEGER,
  trace_id TEXT NOT NULL DEFAULT '',
  extra TEXT NOT NULL DEFAULT '',
  timestamp INTEGER NOT NULL,
  received_at INTEGER NOT NULL
);

DROP INDEX IF EXISTS idx_logs_app;
DROP INDEX IF EXISTS idx_logs_timestamp;
DROP INDEX IF EXISTS idx_logs_received_at;
CREATE INDEX IF NOT EXISTS idx_logs_level ON logs(level);
CREATE INDEX IF NOT EXISTS idx_logs_version ON logs(version);
CREATE INDEX IF NOT EXISTS idx_logs_trace_id ON logs(trace_id);
CREATE INDEX IF NOT EXISTS idx_logs_received_at_level ON logs(received_at, level);
CREATE INDEX IF NOT EXISTS idx_logs_app_ts ON logs(app, timestamp DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_logs_app_level_ts ON logs(app, level, timestamp DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_logs_ts_level_app ON logs(timestamp, level, app);
CREATE INDEX IF NOT EXISTS idx_logs_app_ver_level_ts ON logs(app, version, level, timestamp);

CREATE VIRTUAL TABLE IF NOT EXISTS logs_fts USING fts5(message, stack, extra, tokenize='unicode61 remove_diacritics 2');

CREATE TRIGGER IF NOT EXISTS logs_ai AFTER INSERT ON logs BEGIN
  INSERT INTO logs_fts(rowid, message, stack, extra) VALUES (new.id, new.message, new.stack, new.extra);
END;

CREATE TRIGGER IF NOT EXISTS logs_ad AFTER DELETE ON logs BEGIN
  DELETE FROM logs_fts WHERE rowid = old.id;
END;

CREATE TABLE IF NOT EXISTS log_images (
  id TEXT PRIMARY KEY,
  log_id INTEGER,
  storage_path TEXT NOT NULL,
  mime_type TEXT NOT NULL,
  size_bytes INTEGER NOT NULL,
  created_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_log_images_log_id ON log_images(log_id);
CREATE INDEX IF NOT EXISTS idx_log_images_orphan ON log_images(created_at) WHERE log_id IS NULL;

CREATE TABLE IF NOT EXISTS heartbeats (
  app TEXT NOT NULL,
  instance_id TEXT NOT NULL DEFAULT 'default',
  version TEXT NOT NULL DEFAULT '',
  platform TEXT NOT NULL DEFAULT '',
  host TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'ok',
  interval_sec INTEGER NOT NULL DEFAULT 60,
  uptime_sec INTEGER,
  message TEXT NOT NULL DEFAULT '',
  metrics TEXT NOT NULL DEFAULT '',
  last_seen_at INTEGER NOT NULL,
  PRIMARY KEY (app, instance_id)
);

CREATE TABLE IF NOT EXISTS settings (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL
);
`

type Store struct {
	db          *sql.DB
	readDB      *sql.DB
	imagesDir   string
	writeErrors atomic.Int64
}

func (s *Store) RecordWriteError() {
	s.writeErrors.Add(1)
}

func (s *Store) WriteErrorsTotal() int64 {
	return s.writeErrors.Load()
}

func OpenStore(path, imagesDir string) (*Store, error) {
	if dir := filepath.Dir(path); dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create db dir: %w", err)
		}
	}
	if err := os.MkdirAll(imagesDir, 0o755); err != nil {
		return nil, fmt.Errorf("create images dir: %w", err)
	}
	writeDSN := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", writeDSN)
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// 写连接单连接串行化，避开 SQLite 写锁竞争。
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("init schema: %w", err)
	}
	// WAL 模式下分离只读连接池，避免慢查询阻塞写入与探活。
	readDSN := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=query_only(1)"
	readDB, err := sql.Open("sqlite", readDSN)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("open sqlite reader: %w", err)
	}
	readDB.SetMaxOpenConns(4)
	return &Store{db: db, readDB: readDB, imagesDir: imagesDir}, nil
}

func (s *Store) Close() error {
	return errors.Join(s.readDB.Close(), s.db.Close())
}

func (s *Store) Ping(ctx context.Context) error {
	var one int
	return s.readDB.QueryRowContext(ctx, "SELECT 1").Scan(&one)
}

func (s *Store) SaveImage(data []byte, mimeType string, now int64) (LogImage, error) {
	ext, ok := allowedImageExts[mimeType]
	if !ok {
		return LogImage{}, invalidInputf("unsupported image type %q", mimeType)
	}
	var rawID [16]byte
	if _, err := rand.Read(rawID[:]); err != nil {
		return LogImage{}, fmt.Errorf("generate image id: %w", err)
	}
	id := hex.EncodeToString(rawID[:])
	relPath := time.UnixMilli(now).UTC().Format("2006-01") + "/" + id + ext
	absPath := filepath.Join(s.imagesDir, filepath.FromSlash(relPath))
	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		return LogImage{}, fmt.Errorf("create image dir: %w", err)
	}
	if err := os.WriteFile(absPath, data, 0o644); err != nil {
		return LogImage{}, fmt.Errorf("write image file: %w", err)
	}
	sizeBytes := int64(len(data))
	if _, err := s.db.Exec(`INSERT INTO log_images (id, log_id, storage_path, mime_type, size_bytes, created_at)
		VALUES (?, NULL, ?, ?, ?, ?)`, id, relPath, mimeType, sizeBytes, now); err != nil {
		_ = os.Remove(absPath)
		return LogImage{}, err
	}
	return LogImage{
		ID:        id,
		URL:       "/api/images/" + id,
		MimeType:  mimeType,
		SizeBytes: sizeBytes,
	}, nil
}

func (s *Store) GetImageFile(id string) (absPath, mimeType string, err error) {
	var relPath string
	err = s.readDB.QueryRow(`SELECT storage_path, mime_type FROM log_images WHERE id = ?`, id).Scan(&relPath, &mimeType)
	if err != nil {
		return "", "", err
	}
	return filepath.Join(s.imagesDir, filepath.FromSlash(relPath)), mimeType, nil
}

func (s *Store) removeImageFiles(relPaths []string) {
	for _, relPath := range relPaths {
		if relPath == "" {
			continue
		}
		absPath := filepath.Join(s.imagesDir, filepath.FromSlash(relPath))
		if err := os.Remove(absPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			log.Printf("remove image file %s: %v", absPath, err)
		}
	}
}

func (s *Store) InsertLogs(items []logInsert, now int64) (int, error) {
	if len(items) == 0 {
		return 0, nil
	}
	seenImages := map[string]struct{}{}
	for _, it := range items {
		for _, imgID := range it.ImageIDs {
			if _, dup := seenImages[imgID]; dup {
				return 0, invalidInputf("duplicate image id %q in batch", imgID)
			}
			seenImages[imgID] = struct{}{}
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT INTO logs
		(app, version, platform, device_id, level, tag, message, stack, duration_ms, trace_id, extra, timestamp, received_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return 0, err
	}
	defer stmt.Close()
	for _, it := range items {
		var duration any
		if it.DurationMS != nil {
			duration = *it.DurationMS
		}
		res, err := stmt.Exec(it.App, it.Version, it.Platform, it.DeviceID, it.Level, it.Tag, it.Message, it.Stack, duration, it.TraceID, it.Extra, it.Timestamp, now)
		if err != nil {
			return 0, err
		}
		if len(it.ImageIDs) == 0 {
			continue
		}
		logID, err := res.LastInsertId()
		if err != nil {
			return 0, err
		}
		for _, imgID := range it.ImageIDs {
			var existingLogID sql.NullInt64
			err := tx.QueryRow(`SELECT log_id FROM log_images WHERE id = ?`, imgID).Scan(&existingLogID)
			if errors.Is(err, sql.ErrNoRows) {
				return 0, invalidInputf("image %q not found", imgID)
			}
			if err != nil {
				return 0, err
			}
			if existingLogID.Valid {
				return 0, invalidInputf("image %q is already attached to another log", imgID)
			}
			if _, err := tx.Exec(`UPDATE log_images SET log_id = ? WHERE id = ?`, logID, imgID); err != nil {
				return 0, err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return len(items), nil
}

type LogFilter struct {
	App           string
	Version       string
	Platform      string
	DeviceID      string
	Level         string
	Tag           string
	TraceID       string
	Q             string
	From          *int64
	To            *int64
	MinDurationMS *int64
	HasImages     bool
	Sort          string
	Limit         int
	Offset        int
}

func (f LogFilter) HasCondition() bool {
	return f.App != "" || f.Version != "" || f.Platform != "" || f.DeviceID != "" ||
		f.Level != "" || f.Tag != "" || f.TraceID != "" || f.Q != "" || f.From != nil || f.To != nil || f.MinDurationMS != nil || f.HasImages
}

func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}

func buildFTSQuery(q string) string {
	var terms []string
	for _, field := range strings.Fields(q) {
		field = strings.Trim(field, `"`)
		if field == "" {
			continue
		}
		field = strings.ReplaceAll(field, `"`, `""`)
		terms = append(terms, `"`+field+`"`)
	}
	return strings.Join(terms, " AND ")
}

func buildLogWhere(f LogFilter) (string, []any, error) {
	var conds []string
	var args []any
	add := func(cond string, val any) {
		conds = append(conds, cond)
		args = append(args, val)
	}
	if f.App != "" {
		add("app = ?", f.App)
	}
	if f.Version != "" {
		add("version = ?", f.Version)
	}
	if f.Platform != "" {
		add("platform = ?", f.Platform)
	}
	if f.DeviceID != "" {
		add("device_id = ?", f.DeviceID)
	}
	if f.Level != "" {
		rank, ok := levelRank[f.Level]
		if !ok {
			return "", nil, errors.New("level must be one of debug|info|warn|error")
		}
		levels := levelOrder[rank:]
		placeholders := make([]string, len(levels))
		for i, lv := range levels {
			placeholders[i] = "?"
			args = append(args, lv)
		}
		conds = append(conds, "level IN ("+strings.Join(placeholders, ",")+")")
	}
	if f.Tag != "" {
		add("tag = ?", f.Tag)
	}
	if f.TraceID != "" {
		add("trace_id = ?", f.TraceID)
	}
	if f.Q != "" {
		if containsCJK(f.Q) {
			// unicode61 不切分中日韩文本，中文关键词退回 LIKE 子串匹配。
			like := "%" + escapeLike(f.Q) + "%"
			conds = append(conds, `(message LIKE ? ESCAPE '\' OR stack LIKE ? ESCAPE '\' OR extra LIKE ? ESCAPE '\')`)
			args = append(args, like, like, like)
		} else if fts := buildFTSQuery(f.Q); fts != "" {
			conds = append(conds, "id IN (SELECT rowid FROM logs_fts WHERE logs_fts MATCH ?)")
			args = append(args, fts)
		}
	}
	if f.From != nil {
		add("timestamp >= ?", *f.From)
	}
	if f.To != nil {
		add("timestamp <= ?", *f.To)
	}
	if f.MinDurationMS != nil {
		add("duration_ms >= ?", *f.MinDurationMS)
	}
	if f.HasImages {
		conds = append(conds, "EXISTS (SELECT 1 FROM log_images WHERE log_id = logs.id)")
	}
	if len(conds) == 0 {
		return "", args, nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args, nil
}

const logColumns = `id, app, version, platform, device_id, level, tag, message, stack, duration_ms, trace_id, extra, timestamp, received_at`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanLog(row rowScanner) (Log, error) {
	var l Log
	var duration sql.NullInt64
	var extra string
	err := row.Scan(&l.ID, &l.App, &l.Version, &l.Platform, &l.DeviceID, &l.Level, &l.Tag, &l.Message, &l.Stack, &duration, &l.TraceID, &extra, &l.Timestamp, &l.ReceivedAt)
	if err != nil {
		return Log{}, err
	}
	if duration.Valid {
		v := duration.Int64
		l.DurationMS = &v
	}
	l.Extra = rawFromDB(extra)
	return l, nil
}

func (s *Store) QueryLogs(f LogFilter) ([]Log, int, error) {
	where, args, err := buildLogWhere(f)
	if err != nil {
		return nil, 0, err
	}
	var total int
	if err := s.readDB.QueryRow("SELECT COUNT(*) FROM logs"+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	offset := f.Offset
	if offset < 0 {
		offset = 0
	}
	orderBy := " ORDER BY timestamp DESC, id DESC"
	if f.Sort == "duration_desc" {
		orderBy = " ORDER BY duration_ms DESC, timestamp DESC, id DESC"
	}
	queryArgs := append(append([]any{}, args...), limit, offset)
	rows, err := s.readDB.Query("SELECT "+logColumns+" FROM logs"+where+orderBy+" LIMIT ? OFFSET ?", queryArgs...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	items := []Log{}
	for rows.Next() {
		l, err := scanLog(rows)
		if err != nil {
			return nil, 0, err
		}
		items = append(items, l)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}
	if err := s.attachLogImages(items); err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func (s *Store) attachLogImages(items []Log) error {
	if len(items) == 0 {
		return nil
	}
	indexByID := make(map[int64]int, len(items))
	placeholders := make([]string, len(items))
	args := make([]any, len(items))
	for i := range items {
		indexByID[items[i].ID] = i
		placeholders[i] = "?"
		args[i] = items[i].ID
	}
	rows, err := s.readDB.Query(`SELECT id, log_id, mime_type, size_bytes
		FROM log_images
		WHERE log_id IN (`+strings.Join(placeholders, ",")+`)
		ORDER BY created_at ASC, id ASC`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var img LogImage
		var logID int64
		if err := rows.Scan(&img.ID, &logID, &img.MimeType, &img.SizeBytes); err != nil {
			return err
		}
		img.URL = "/api/images/" + img.ID
		if idx, ok := indexByID[logID]; ok {
			items[idx].Images = append(items[idx].Images, img)
		}
	}
	return rows.Err()
}

func collectStoragePaths(tx *sql.Tx, query string, args ...any) ([]string, error) {
	rows, err := tx.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var paths []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		paths = append(paths, p)
	}
	return paths, rows.Err()
}

func (s *Store) DeleteLog(id int64) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	paths, err := collectStoragePaths(tx, `SELECT storage_path FROM log_images WHERE log_id = ?`, id)
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`DELETE FROM log_images WHERE log_id = ?`, id); err != nil {
		return 0, err
	}
	res, err := tx.Exec("DELETE FROM logs WHERE id = ?", id)
	if err != nil {
		return 0, err
	}
	deleted, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	s.removeImageFiles(paths)
	return deleted, nil
}

func (s *Store) DeleteLogsByFilter(f LogFilter) (int64, error) {
	where, args, err := buildLogWhere(f)
	if err != nil {
		return 0, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	paths, err := collectStoragePaths(tx, `SELECT storage_path FROM log_images WHERE log_id IN (SELECT id FROM logs`+where+`)`, args...)
	if err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`DELETE FROM log_images WHERE log_id IN (SELECT id FROM logs`+where+`)`, args...); err != nil {
		return 0, err
	}
	res, err := tx.Exec("DELETE FROM logs"+where, args...)
	if err != nil {
		return 0, err
	}
	deleted, err := res.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	s.removeImageFiles(paths)
	return deleted, nil
}

func (s *Store) UpsertHeartbeat(h heartbeatInsert, now int64) error {
	_, err := s.db.Exec(`INSERT INTO heartbeats
		(app, instance_id, version, platform, host, status, interval_sec, uptime_sec, message, metrics, last_seen_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(app, instance_id) DO UPDATE SET
			version = excluded.version,
			platform = excluded.platform,
			host = excluded.host,
			status = excluded.status,
			interval_sec = excluded.interval_sec,
			uptime_sec = excluded.uptime_sec,
			message = excluded.message,
			metrics = excluded.metrics,
			last_seen_at = excluded.last_seen_at`,
		h.App, h.InstanceID, h.Version, h.Platform, h.Host, h.Status, h.IntervalSec, h.UptimeSec, h.Message, h.Metrics, now)
	return err
}

func (s *Store) ListHeartbeats(app, liveness, health string, now int64) ([]Heartbeat, error) {
	var conds []string
	var args []any
	if app != "" {
		conds = append(conds, "app = ?")
		args = append(args, app)
	}
	if health != "" {
		conds = append(conds, "status = ?")
		args = append(args, health)
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	rows, err := s.readDB.Query(`SELECT app, instance_id, version, platform, host, status, interval_sec, uptime_sec, message, metrics, last_seen_at
		FROM heartbeats`+where+` ORDER BY app ASC, instance_id ASC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Heartbeat{}
	for rows.Next() {
		var hb Heartbeat
		var uptime sql.NullInt64
		var metrics string
		if err := rows.Scan(&hb.App, &hb.InstanceID, &hb.Version, &hb.Platform, &hb.Host, &hb.Status, &hb.IntervalSec, &uptime, &hb.Message, &metrics, &hb.LastSeenAt); err != nil {
			return nil, err
		}
		if uptime.Valid {
			v := uptime.Int64
			hb.UptimeSec = &v
		}
		hb.Metrics = rawFromDB(metrics)
		hb.Liveness, hb.SilentMS = heartbeatLiveness(hb.LastSeenAt, int64(hb.IntervalSec), now)
		if liveness != "" && hb.Liveness != liveness {
			continue
		}
		items = append(items, hb)
	}
	return items, rows.Err()
}

func (s *Store) DeleteHeartbeat(app, instanceID string) (int64, error) {
	res, err := s.db.Exec("DELETE FROM heartbeats WHERE app = ? AND instance_id = ?", app, instanceID)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

type LastErrorSummary struct {
	ID        int64  `json:"id"`
	Message   string `json:"message"`
	Tag       string `json:"tag"`
	Version   string `json:"version"`
	Platform  string `json:"platform"`
	TraceID   string `json:"trace_id"`
	Timestamp int64  `json:"timestamp"`
}

type AppOverview struct {
	App                   string            `json:"app"`
	InstancesTotal        int               `json:"instances_total"`
	InstancesOnline       int               `json:"instances_online"`
	Errors1h              int               `json:"errors_1h"`
	Warns1h               int               `json:"warns_1h"`
	Errors24h             int               `json:"errors_24h"`
	Warns24h              int               `json:"warns_24h"`
	LatestVersion         string            `json:"latest_version"`
	LatestVersionError24h int               `json:"latest_version_error_24h"`
	LastLogAt             *int64            `json:"last_log_at"`
	LastError             *LastErrorSummary `json:"last_error"`
}

func (s *Store) Overview(now int64) ([]AppOverview, error) {
	// 借助 idx_logs_app_ts 做松散跳扫，按应用数做 B-tree seek，避免全量扫 logs。
	apps, err := s.metaValues(`WITH RECURSIVE apps(app) AS (
		SELECT MIN(app) FROM logs WHERE app <> ''
		UNION ALL
		SELECT (SELECT MIN(app) FROM logs WHERE app > apps.app)
		FROM apps WHERE apps.app IS NOT NULL
	)
	SELECT app FROM apps WHERE app IS NOT NULL
	UNION
	SELECT app FROM heartbeats WHERE app <> ''
	ORDER BY 1`)
	if err != nil {
		return nil, err
	}
	result := make([]AppOverview, 0, len(apps))
	index := map[string]*AppOverview{}
	for _, app := range apps {
		result = append(result, AppOverview{App: app})
	}
	for i := range result {
		index[result[i].App] = &result[i]
	}

	heartbeats, err := s.ListHeartbeats("", "", "", now)
	if err != nil {
		return nil, err
	}
	for _, hb := range heartbeats {
		o := index[hb.App]
		if o == nil {
			continue
		}
		o.InstancesTotal++
		if hb.Liveness == "online" {
			o.InstancesOnline++
		}
	}

	since1h := now - int64(time.Hour/time.Millisecond)
	since24h := now - int64(24*time.Hour/time.Millisecond)
	// 强制命中覆盖索引 idx_logs_ts_level_app，避免 SQLite 误选 idx_logs_level 回表扫全量 warn/error。
	rows, err := s.readDB.Query(`SELECT app, level,
		SUM(CASE WHEN timestamp >= ? THEN 1 ELSE 0 END) AS c1h,
		COUNT(*) AS c24h
		FROM logs INDEXED BY idx_logs_ts_level_app
		WHERE timestamp >= ? AND level IN ('warn', 'error')
		GROUP BY app, level`, since1h, since24h)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var app, level string
		var c1h, c24h int
		if err := rows.Scan(&app, &level, &c1h, &c24h); err != nil {
			return nil, err
		}
		o := index[app]
		if o == nil {
			continue
		}
		if level == "error" {
			o.Errors1h = c1h
			o.Errors24h = c24h
		} else {
			o.Warns1h = c1h
			o.Warns24h = c24h
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for i := range result {
		o := &result[i]
		var lastAt int64
		err := s.readDB.QueryRow(`SELECT timestamp FROM logs WHERE app = ? ORDER BY timestamp DESC, id DESC LIMIT 1`, o.App).Scan(&lastAt)
		if err == nil {
			o.LastLogAt = &lastAt
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		var version string
		err = s.readDB.QueryRow(`SELECT version FROM logs WHERE app = ? AND version <> '' ORDER BY timestamp DESC, id DESC LIMIT 1`, o.App).Scan(&version)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if version == "" {
			var hbVersion string
			err := s.readDB.QueryRow(`SELECT version FROM heartbeats WHERE app = ? AND version <> '' ORDER BY last_seen_at DESC LIMIT 1`, o.App).Scan(&hbVersion)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			version = hbVersion
		}
		o.LatestVersion = version
		if version != "" {
			if err := s.readDB.QueryRow(`SELECT COUNT(*) FROM logs WHERE app = ? AND version = ? AND level = 'error' AND timestamp >= ?`, o.App, version, since24h).Scan(&o.LatestVersionError24h); err != nil {
				return nil, err
			}
		}

		var le LastErrorSummary
		err = s.readDB.QueryRow(`SELECT id, message, tag, version, platform, trace_id, timestamp FROM logs
			WHERE app = ? AND level = 'error' ORDER BY timestamp DESC, id DESC LIMIT 1`, o.App).
			Scan(&le.ID, &le.Message, &le.Tag, &le.Version, &le.Platform, &le.TraceID, &le.Timestamp)
		if err == nil {
			o.LastError = &le
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	return result, nil
}

type Meta struct {
	Apps      []string `json:"apps"`
	Versions  []string `json:"versions"`
	Platforms []string `json:"platforms"`
	Tags      []string `json:"tags"`
}

func (s *Store) metaValues(query string) ([]string, error) {
	rows, err := s.readDB.Query(query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	values := []string{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		values = append(values, v)
	}
	return values, rows.Err()
}

func (s *Store) Meta() (Meta, error) {
	var m Meta
	var err error
	if m.Apps, err = s.metaValues(`SELECT app FROM logs WHERE app <> '' UNION SELECT app FROM heartbeats WHERE app <> '' ORDER BY 1`); err != nil {
		return m, err
	}
	if m.Versions, err = s.metaValues(`SELECT DISTINCT version FROM logs WHERE version <> '' ORDER BY 1`); err != nil {
		return m, err
	}
	if m.Platforms, err = s.metaValues(`SELECT DISTINCT platform FROM logs WHERE platform <> '' ORDER BY 1`); err != nil {
		return m, err
	}
	if m.Tags, err = s.metaValues(`SELECT DISTINCT tag FROM logs WHERE tag <> '' ORDER BY 1`); err != nil {
		return m, err
	}
	return m, nil
}

// Cleanup 按保留天数分批删除过期日志，并同步清理关联及超时未绑定的图片文件。
// 分批删每批 1000 行，避免首次 14 天到期时单事务长锁写并撑爆 WAL。
func (s *Store) Cleanup(now int64, retainInfoDays, retainErrorDays int) (infoDeleted, errorDeleted, orphanImagesDeleted int64, err error) {
	if retainInfoDays < 1 {
		retainInfoDays = 1
	}
	if retainErrorDays < 1 {
		retainErrorDays = 1
	}
	infoCutoff := now - int64(retainInfoDays)*int64(24*time.Hour/time.Millisecond)
	errorCutoff := now - int64(retainErrorDays)*int64(24*time.Hour/time.Millisecond)
	infoDeleted, err = s.deleteExpiredBatched(infoCutoff, "'debug', 'info'")
	if err != nil {
		return infoDeleted, 0, 0, err
	}
	errorDeleted, err = s.deleteExpiredBatched(errorCutoff, "'warn', 'error'")
	if err != nil {
		return infoDeleted, errorDeleted, 0, err
	}
	orphanImagesDeleted, err = s.cleanupOrphanImages(now - orphanImageMaxAge.Milliseconds())
	return infoDeleted, errorDeleted, orphanImagesDeleted, err
}

func (s *Store) deleteExpiredBatched(cutoff int64, levelsSQL string) (int64, error) {
	const batchSize = 1000
	selectIDs := `SELECT id FROM logs INDEXED BY idx_logs_received_at_level
		WHERE received_at < ? AND level IN (` + levelsSQL + `)
		LIMIT ?`
	var total int64
	for {
		tx, err := s.db.Begin()
		if err != nil {
			return total, err
		}
		paths, err := collectStoragePaths(tx, `SELECT storage_path FROM log_images WHERE log_id IN (`+selectIDs+`)`, cutoff, batchSize)
		if err != nil {
			_ = tx.Rollback()
			return total, err
		}
		if _, err := tx.Exec(`DELETE FROM log_images WHERE log_id IN (`+selectIDs+`)`, cutoff, batchSize); err != nil {
			_ = tx.Rollback()
			return total, err
		}
		res, err := tx.Exec(`DELETE FROM logs WHERE id IN (`+selectIDs+`)`, cutoff, batchSize)
		if err != nil {
			_ = tx.Rollback()
			return total, err
		}
		n, _ := res.RowsAffected()
		if err := tx.Commit(); err != nil {
			return total, err
		}
		s.removeImageFiles(paths)
		total += n
		if n < batchSize {
			return total, nil
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (s *Store) cleanupOrphanImages(cutoff int64) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	paths, err := collectStoragePaths(tx, `SELECT storage_path FROM log_images WHERE log_id IS NULL AND created_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	if len(paths) == 0 {
		return 0, nil
	}
	res, err := tx.Exec(`DELETE FROM log_images WHERE log_id IS NULL AND created_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	deleted, _ := res.RowsAffected()
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	s.removeImageFiles(paths)
	return deleted, nil
}

// FTSIndexHealthy 供启动日志确认 FTS5 虚表可用。
func (s *Store) FTSIndexHealthy() error {
	var n int
	return s.readDB.QueryRow(`SELECT COUNT(*) FROM logs_fts`).Scan(&n)
}

type StatsFilter struct {
	App     string
	Version string
	Tag     string
	Hours   int
	Sort    string
	Limit   int
}

type StatItem struct {
	App        string   `json:"app"`
	Version    string   `json:"version"`
	Tag        string   `json:"tag"`
	Message    string   `json:"message"`
	Count      int64    `json:"count"`
	ErrorCount int64    `json:"error_count"`
	WarnCount  int64    `json:"warn_count"`
	TimedCount int64    `json:"timed_count"`
	AvgMS      *float64 `json:"avg_ms"`
	MaxMS      *int64   `json:"max_ms"`
}

func (s *Store) QueryStats(f StatsFilter, now int64) ([]StatItem, error) {
	hours := f.Hours
	if hours <= 0 {
		hours = 24
	}
	since := now - int64(hours)*int64(time.Hour/time.Millisecond)
	conds := []string{"timestamp >= ?"}
	args := []any{since}
	if f.App != "" {
		conds = append(conds, "app = ?")
		args = append(args, f.App)
	}
	if f.Version != "" {
		conds = append(conds, "version = ?")
		args = append(args, f.Version)
	}
	if f.Tag != "" {
		conds = append(conds, "tag = ?")
		args = append(args, f.Tag)
	}
	orderBy := "count DESC, max_ms DESC"
	switch f.Sort {
	case "avg_ms_desc":
		orderBy = "avg_ms DESC, count DESC"
	case "max_ms_desc":
		orderBy = "max_ms DESC, count DESC"
	case "error_desc":
		orderBy = "error_count DESC, warn_count DESC, count DESC"
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	args = append(args, limit)
	// 显式按时间或应用索引裁剪窗口，避免 SQLite 误用 idx_logs_app_ver_level_ts 全扫整表。
	indexHint := "INDEXED BY idx_logs_ts_level_app"
	if f.App != "" {
		indexHint = "INDEXED BY idx_logs_app_ts"
	}
	query := `SELECT app, version, tag, message,
		COUNT(*) AS count,
		SUM(CASE WHEN level = 'error' THEN 1 ELSE 0 END) AS error_count,
		SUM(CASE WHEN level = 'warn' THEN 1 ELSE 0 END) AS warn_count,
		COUNT(duration_ms) AS timed_count,
		AVG(duration_ms) AS avg_ms,
		MAX(duration_ms) AS max_ms
		FROM logs ` + indexHint + ` WHERE ` + strings.Join(conds, " AND ") + `
		GROUP BY app, version, tag, message
		ORDER BY ` + orderBy + ` LIMIT ?`
	rows, err := s.readDB.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []StatItem{}
	for rows.Next() {
		var it StatItem
		var avgMS sql.NullFloat64
		var maxMS sql.NullInt64
		if err := rows.Scan(&it.App, &it.Version, &it.Tag, &it.Message, &it.Count, &it.ErrorCount, &it.WarnCount, &it.TimedCount, &avgMS, &maxMS); err != nil {
			return nil, err
		}
		if avgMS.Valid {
			v := math.Round(avgMS.Float64*10) / 10
			it.AvgMS = &v
		}
		if maxMS.Valid {
			v := maxMS.Int64
			it.MaxMS = &v
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

type SelfMetrics struct {
	DBSizeMB         float64 `json:"db_size_mb"`
	TotalLogs        int64   `json:"total_logs"`
	ImagesCount      int64   `json:"images_count"`
	ImagesSizeMB     float64 `json:"images_size_mb"`
	DiskFreeGB       float64 `json:"disk_free_gb"`
	MemMB            float64 `json:"mem_mb"`
	Goroutines       int     `json:"goroutines"`
	WriteErrorsTotal int64   `json:"write_errors_total"`
}

func (s *Store) CollectSelfMetrics(dbPath string) SelfMetrics {
	var m SelfMetrics
	m.Goroutines = runtime.NumGoroutine()
	m.WriteErrorsTotal = s.WriteErrorsTotal()

	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	m.MemMB = math.Round(float64(mem.Alloc)/(1024*1024)*10) / 10

	var dbBytes int64
	for _, p := range []string{dbPath, dbPath + "-wal"} {
		if info, err := os.Stat(p); err == nil {
			dbBytes += info.Size()
		}
	}
	m.DBSizeMB = math.Round(float64(dbBytes)/(1024*1024)*100) / 100

	var total int64
	if err := s.readDB.QueryRow(`SELECT COUNT(*) FROM logs`).Scan(&total); err == nil {
		m.TotalLogs = total
	}
	var imgCount, imgBytes int64
	if err := s.readDB.QueryRow(`SELECT COUNT(*), COALESCE(SUM(size_bytes), 0) FROM log_images`).Scan(&imgCount, &imgBytes); err == nil {
		m.ImagesCount = imgCount
		m.ImagesSizeMB = math.Round(float64(imgBytes)/(1024*1024)*100) / 100
	}

	dir := filepath.Dir(dbPath)
	if dir == "" {
		dir = "."
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err == nil {
		freeBytes := float64(st.Bavail) * float64(st.Bsize)
		m.DiskFreeGB = math.Round(freeBytes/(1024*1024*1024)*100) / 100
	}
	return m
}

const (
	settingRetainInfoDays         = "retain_info_days"
	settingRetainErrorDays        = "retain_error_days"
	settingCleanupIntervalMinutes = "cleanup_interval_minutes"
)

func (s *Store) LoadCleanupSettings(defaults CleanupSettings) (CleanupSettings, error) {
	out := defaults
	rows, err := s.readDB.Query(`SELECT key, value FROM settings WHERE key IN (?, ?, ?)`,
		settingRetainInfoDays, settingRetainErrorDays, settingCleanupIntervalMinutes)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return out, err
		}
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || n < 1 {
			continue
		}
		switch k {
		case settingRetainInfoDays:
			out.RetainInfoDays = n
		case settingRetainErrorDays:
			out.RetainErrorDays = n
		case settingCleanupIntervalMinutes:
			out.CleanupIntervalMinutes = n
		}
	}
	return out, rows.Err()
}

func (s *Store) SaveCleanupSettings(cfg CleanupSettings) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.Prepare(`INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	pairs := [][2]string{
		{settingRetainInfoDays, strconv.Itoa(cfg.RetainInfoDays)},
		{settingRetainErrorDays, strconv.Itoa(cfg.RetainErrorDays)},
		{settingCleanupIntervalMinutes, strconv.Itoa(cfg.CleanupIntervalMinutes)},
	}
	for _, p := range pairs {
		if _, err := stmt.Exec(p[0], p[1]); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) ImagesStorageStats() (count int64, sizeMB, freeGB float64) {
	var imgBytes int64
	if err := s.readDB.QueryRow(`SELECT COUNT(*), COALESCE(SUM(size_bytes), 0) FROM log_images`).Scan(&count, &imgBytes); err == nil {
		sizeMB = math.Round(float64(imgBytes)/(1024*1024)*100) / 100
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(s.imagesDir, &st); err == nil {
		freeBytes := float64(st.Bavail) * float64(st.Bsize)
		freeGB = math.Round(freeBytes/(1024*1024*1024)*100) / 100
	}
	return count, sizeMB, freeGB
}
