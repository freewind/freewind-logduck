package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
)

const (
	maxImagesPerLog   = 10
	maxImageBytes     = 10 << 20
	maxImageDim       = 1080
	imageWebPQuality  = 80
	orphanImageMaxAge = time.Hour

	maxRetainDays             = 3650
	maxCleanupIntervalMinutes = 7 * 24 * 60
)

type CleanupSettings struct {
	RetainInfoDays         int `json:"retain_info_days"`
	RetainErrorDays        int `json:"retain_error_days"`
	CleanupIntervalMinutes int `json:"cleanup_interval_minutes"`
}

func validateCleanupSettings(s CleanupSettings) error {
	if s.RetainInfoDays < 1 || s.RetainInfoDays > maxRetainDays {
		return fmt.Errorf("retain_info_days must be between 1 and %d", maxRetainDays)
	}
	if s.RetainErrorDays < 1 || s.RetainErrorDays > maxRetainDays {
		return fmt.Errorf("retain_error_days must be between 1 and %d", maxRetainDays)
	}
	if s.CleanupIntervalMinutes < 1 || s.CleanupIntervalMinutes > maxCleanupIntervalMinutes {
		return fmt.Errorf("cleanup_interval_minutes must be between 1 and %d", maxCleanupIntervalMinutes)
	}
	return nil
}

type CleanupResult struct {
	InfoDeleted         int64 `json:"info_deleted"`
	ErrorDeleted        int64 `json:"error_deleted"`
	OrphanImagesDeleted int64 `json:"orphan_images_deleted"`
	RanAt               int64 `json:"ran_at"`
}

type SettingsResponse struct {
	CleanupSettings
	ImagesDir        string         `json:"images_dir"`
	ImagesDiskFreeGB float64        `json:"images_disk_free_gb"`
	ImagesCount      int64          `json:"images_count"`
	ImagesSizeMB     float64        `json:"images_size_mb"`
	LastCleanup      *CleanupResult `json:"last_cleanup"`
}

var allowedImageExts = map[string]string{
	"image/png":  ".png",
	"image/jpeg": ".jpg",
	"image/gif":  ".gif",
	"image/webp": ".webp",
}

var errInvalidInput = errors.New("invalid input")

func invalidInputf(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{errInvalidInput}, args...)...)
}

var levelOrder = []string{"debug", "info", "warn", "error"}

var levelRank = map[string]int{
	"debug": 0,
	"info":  1,
	"warn":  2,
	"error": 3,
}

type LogImage struct {
	ID        string `json:"id"`
	URL       string `json:"url"`
	MimeType  string `json:"mime_type"`
	SizeBytes int64  `json:"size_bytes"`
}

type Log struct {
	ID         int64           `json:"id"`
	App        string          `json:"app"`
	Version    string          `json:"version"`
	Platform   string          `json:"platform"`
	DeviceID   string          `json:"device_id"`
	Level      string          `json:"level"`
	Tag        string          `json:"tag"`
	Message    string          `json:"message"`
	Stack      string          `json:"stack"`
	DurationMS *int64          `json:"duration_ms,omitempty"`
	TraceID    string          `json:"trace_id"`
	Extra      json.RawMessage `json:"extra"`
	Images     []LogImage      `json:"images,omitempty"`
	Timestamp  int64           `json:"timestamp"`
	ReceivedAt int64           `json:"received_at"`
}

type LogInput struct {
	App        string          `json:"app"`
	Version    string          `json:"version"`
	Platform   string          `json:"platform"`
	DeviceID   string          `json:"device_id"`
	Level      string          `json:"level"`
	Tag        string          `json:"tag"`
	Message    string          `json:"message"`
	Stack      string          `json:"stack"`
	DurationMS *int64          `json:"duration_ms"`
	TraceID    string          `json:"trace_id"`
	Extra      json.RawMessage `json:"extra"`
	Images     []string        `json:"images"`
	Timestamp  *int64          `json:"timestamp"`
}

type logInsert struct {
	App        string
	Version    string
	Platform   string
	DeviceID   string
	Level      string
	Tag        string
	Message    string
	Stack      string
	DurationMS *int64
	TraceID    string
	Extra      string
	ImageIDs   []string
	Timestamp  int64
}

func parseLogInput(raw json.RawMessage, now int64) (logInsert, error) {
	var in LogInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return logInsert{}, fmt.Errorf("invalid JSON: %v", err)
	}
	app := strings.TrimSpace(in.App)
	if app == "" {
		return logInsert{}, errors.New("app is required")
	}
	if in.Message == "" {
		return logInsert{}, errors.New("message is required")
	}
	level := strings.TrimSpace(in.Level)
	if _, ok := levelRank[level]; !ok {
		return logInsert{}, errors.New("level must be one of debug|info|warn|error")
	}
	extra, err := normalizeJSONText(in.Extra)
	if err != nil {
		return logInsert{}, fmt.Errorf("extra: %v", err)
	}
	if len(in.Images) > maxImagesPerLog {
		return logInsert{}, fmt.Errorf("images cannot exceed %d items", maxImagesPerLog)
	}
	var imageIDs []string
	if len(in.Images) > 0 {
		imageIDs = make([]string, 0, len(in.Images))
		seen := make(map[string]struct{}, len(in.Images))
		for _, rawID := range in.Images {
			id := strings.TrimSpace(rawID)
			if id == "" {
				return logInsert{}, errors.New("images entries must be non-empty image ids")
			}
			if _, dup := seen[id]; dup {
				return logInsert{}, fmt.Errorf("duplicate image id %q", id)
			}
			seen[id] = struct{}{}
			imageIDs = append(imageIDs, id)
		}
	}
	ts := now
	if in.Timestamp != nil && *in.Timestamp > 0 {
		ts = *in.Timestamp
	}
	return logInsert{
		App:        app,
		Version:    strings.TrimSpace(in.Version),
		Platform:   strings.TrimSpace(in.Platform),
		DeviceID:   strings.TrimSpace(in.DeviceID),
		Level:      level,
		Tag:        strings.TrimSpace(in.Tag),
		Message:    in.Message,
		Stack:      in.Stack,
		DurationMS: in.DurationMS,
		TraceID:    strings.TrimSpace(in.TraceID),
		Extra:      extra,
		ImageIDs:   imageIDs,
		Timestamp:  ts,
	}, nil
}

type HeartbeatInput struct {
	App         string          `json:"app"`
	InstanceID  string          `json:"instance_id"`
	Version     string          `json:"version"`
	Platform    string          `json:"platform"`
	Host        string          `json:"host"`
	Status      string          `json:"status"`
	IntervalSec *int            `json:"interval_sec"`
	UptimeSec   *int64          `json:"uptime_sec"`
	Message     string          `json:"message"`
	Metrics     json.RawMessage `json:"metrics"`
}

type Heartbeat struct {
	App         string          `json:"app"`
	InstanceID  string          `json:"instance_id"`
	Version     string          `json:"version"`
	Platform    string          `json:"platform"`
	Host        string          `json:"host"`
	Status      string          `json:"status"`
	IntervalSec int             `json:"interval_sec"`
	UptimeSec   *int64          `json:"uptime_sec"`
	Message     string          `json:"message"`
	Metrics     json.RawMessage `json:"metrics"`
	LastSeenAt  int64           `json:"last_seen_at"`
	SilentMS    int64           `json:"silent_ms"`
	Liveness    string          `json:"state"`
}

type heartbeatInsert struct {
	App         string
	InstanceID  string
	Version     string
	Platform    string
	Host        string
	Status      string
	IntervalSec int
	UptimeSec   *int64
	Message     string
	Metrics     string
}

func parseHeartbeatInput(raw json.RawMessage) (heartbeatInsert, error) {
	trimmed := strings.TrimSpace(string(raw))
	if !strings.HasPrefix(trimmed, "{") {
		return heartbeatInsert{}, errors.New("body must be a JSON object")
	}
	var in HeartbeatInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return heartbeatInsert{}, fmt.Errorf("invalid JSON: %v", err)
	}
	app := strings.TrimSpace(in.App)
	if app == "" {
		return heartbeatInsert{}, errors.New("app is required")
	}
	instanceID := strings.TrimSpace(in.InstanceID)
	if instanceID == "" {
		instanceID = "default"
	}
	status := strings.TrimSpace(in.Status)
	if status == "" {
		status = "ok"
	}
	if status != "ok" && status != "degraded" && status != "error" {
		return heartbeatInsert{}, errors.New("status must be one of ok|degraded|error")
	}
	interval := 60
	if in.IntervalSec != nil {
		if *in.IntervalSec <= 0 {
			return heartbeatInsert{}, errors.New("interval_sec must be positive")
		}
		interval = *in.IntervalSec
	}
	metrics, err := normalizeJSONText(in.Metrics)
	if err != nil {
		return heartbeatInsert{}, fmt.Errorf("metrics: %v", err)
	}
	return heartbeatInsert{
		App:         app,
		InstanceID:  instanceID,
		Version:     strings.TrimSpace(in.Version),
		Platform:    strings.TrimSpace(in.Platform),
		Host:        strings.TrimSpace(in.Host),
		Status:      status,
		IntervalSec: interval,
		UptimeSec:   in.UptimeSec,
		Message:     in.Message,
		Metrics:     metrics,
	}, nil
}

// normalizeJSONText 把任意 JSON 值规整为紧凑 JSON 文本；空值与 null 返回空串。
// 字符串值若本身是合法 JSON 文本则按内容保存，方便调用方直接传转义字符串。
func normalizeJSONText(raw json.RawMessage) (string, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "", nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return "", errors.New("invalid JSON string")
		}
		s = strings.TrimSpace(s)
		if s == "" {
			return "", nil
		}
		if json.Valid([]byte(s)) {
			return compactJSON([]byte(s))
		}
		out, err := json.Marshal(s)
		if err != nil {
			return "", err
		}
		return string(out), nil
	}
	if !json.Valid(raw) {
		return "", errors.New("must be valid JSON")
	}
	return compactJSON(raw)
}

func compactJSON(b []byte) (string, error) {
	var buf bytes.Buffer
	if err := json.Compact(&buf, b); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func rawFromDB(s string) json.RawMessage {
	if s == "" {
		return nil
	}
	if !json.Valid([]byte(s)) {
		b, _ := json.Marshal(s)
		return b
	}
	return json.RawMessage(s)
}

// heartbeatLiveness 按客户端声明的上报周期推算在线状态：1.5x 内在线，3x 内 stale，超过即离线。
func heartbeatLiveness(lastSeenAt, intervalSec, now int64) (state string, silentMS int64) {
	if intervalSec <= 0 {
		intervalSec = 60
	}
	silentMS = now - lastSeenAt
	if silentMS < 0 {
		silentMS = 0
	}
	intervalMS := int64(intervalSec) * 1000
	switch {
	case silentMS <= intervalMS*3/2:
		return "online", silentMS
	case silentMS <= intervalMS*3:
		return "stale", silentMS
	default:
		return "offline", silentMS
	}
}

func containsCJK(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
			return true
		}
	}
	return false
}
