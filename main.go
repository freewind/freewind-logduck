package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"
)

//go:embed web/dist
var webFiles embed.FS

//go:embed openapi.yaml
var openapiYAML []byte

//go:embed VERSION
var versionFile string

var buildVersion = "dev"

func resolveBuildVersion() string {
	if buildVersion != "" && buildVersion != "dev" {
		return buildVersion
	}
	base := strings.TrimSpace(versionFile)
	if base == "" {
		base = "0.0.0"
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" && len(s.Value) >= 7 {
				return base + "+" + s.Value[:7]
			}
		}
	}
	return base + "+dev"
}

type Config struct {
	Addr            string
	DBPath          string
	ImagesDir       string
	RetainInfoDays  int
	RetainErrorDays int
	CleanupInterval time.Duration
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func envIntOr(key string, def int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
		log.Printf("invalid %s=%q, using default %d", key, v, def)
	}
	return def
}

func envDurationOr(key string, def time.Duration) time.Duration {
	if v := os.Getenv(key); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
		if n, err := strconv.Atoi(v); err == nil {
			return time.Duration(n) * time.Second
		}
		log.Printf("invalid %s=%q, using default %s", key, v, def)
	}
	return def
}

func loadConfig() Config {
	cfg := Config{}
	flag.StringVar(&cfg.Addr, "addr", envOr("LOGDUCK_ADDR", "0.0.0.0:52740"), "listen address (env LOGDUCK_ADDR)")
	flag.StringVar(&cfg.DBPath, "db", envOr("LOGDUCK_DB", "logduck.db"), "sqlite database path (env LOGDUCK_DB)")
	flag.StringVar(&cfg.ImagesDir, "images-dir", envOr("LOGDUCK_IMAGES_DIR", ""), "image attachment storage dir (env LOGDUCK_IMAGES_DIR, default <db dir>/images)")
	flag.IntVar(&cfg.RetainInfoDays, "retain-days", envIntOr("LOGDUCK_RETAIN_DAYS", 14), "retention days for debug/info logs (env LOGDUCK_RETAIN_DAYS)")
	flag.IntVar(&cfg.RetainErrorDays, "retain-error-days", envIntOr("LOGDUCK_RETAIN_ERROR_DAYS", 90), "retention days for warn/error logs (env LOGDUCK_RETAIN_ERROR_DAYS)")
	flag.DurationVar(&cfg.CleanupInterval, "cleanup-interval", envDurationOr("LOGDUCK_CLEANUP_INTERVAL", time.Hour), "cleanup interval (env LOGDUCK_CLEANUP_INTERVAL)")
	flag.Parse()
	if cfg.ImagesDir == "" {
		cfg.ImagesDir = filepath.Join(filepath.Dir(cfg.DBPath), "images")
	}
	return cfg
}

func openapiJSONFromYAML(raw []byte) ([]byte, error) {
	var doc any
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("parse openapi.yaml: %w", err)
	}
	return json.Marshal(doc)
}

func runCleanup(store *Store, cfg Config) {
	now := time.Now().UnixMilli()
	infoN, errN, orphanN, err := store.Cleanup(now, cfg.RetainInfoDays, cfg.RetainErrorDays)
	if err != nil {
		log.Printf("cleanup failed: %v", err)
		return
	}
	if infoN+errN+orphanN > 0 {
		log.Printf("cleanup removed %d debug/info logs (>%dd), %d warn/error logs (>%dd), %d orphan images", infoN, cfg.RetainInfoDays, errN, cfg.RetainErrorDays, orphanN)
	}
}

func main() {
	buildVersion = resolveBuildVersion()
	cfg := loadConfig()

	store, err := OpenStore(cfg.DBPath, cfg.ImagesDir)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	defer store.Close()
	if err := store.FTSIndexHealthy(); err != nil {
		log.Fatalf("fts5 index unavailable: %v", err)
	}

	openapiJSON, err := openapiJSONFromYAML(openapiYAML)
	if err != nil {
		log.Fatalf("%v", err)
	}

	webRoot, err := fs.Sub(webFiles, "web/dist")
	if err != nil {
		log.Fatalf("embedded web assets missing: %v", err)
	}

	startedAt := time.Now()
	srv := NewServer(store, webRoot, openapiYAML, openapiJSON, startedAt)
	httpServer := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv.Routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	host, _ := os.Hostname()
	if host == "" {
		host = "router"
	}

	// 启动哨兵：直接写库，单次尝试，失败仅打 stderr，绝不走 HTTP 自调或重试。
	func() {
		now := startedAt.UnixMilli()
		extraBytes, _ := json.Marshal(map[string]any{
			"addr":              cfg.Addr,
			"db":                cfg.DBPath,
			"retain_info_days":  cfg.RetainInfoDays,
			"retain_error_days": cfg.RetainErrorDays,
			"go_version":        runtime.Version(),
		})
		if _, err := store.InsertLogs([]logInsert{{
			App:       "logduck",
			Version:   buildVersion,
			Platform:  runtime.GOOS,
			DeviceID:  host,
			Level:     "info",
			Tag:       "lifecycle",
			Message:   "app_started",
			Extra:     string(extraBytes),
			Timestamp: now,
		}}, now); err != nil {
			store.RecordWriteError()
			log.Printf("self startup log failed: %v", err)
		}
	}()

	writeSelfHeartbeat := func() {
		now := time.Now().UnixMilli()
		uptime := int64(time.Since(startedAt).Seconds())
		metricsBytes, _ := json.Marshal(store.CollectSelfMetrics(cfg.DBPath))
		if err := store.UpsertHeartbeat(heartbeatInsert{
			App:         "logduck",
			InstanceID:  host,
			Version:     buildVersion,
			Platform:    runtime.GOOS,
			Host:        host,
			Status:      "ok",
			IntervalSec: 60,
			UptimeSec:   &uptime,
			Message:     "self telemetry",
			Metrics:     string(metricsBytes),
		}, now); err != nil {
			store.RecordWriteError()
			log.Printf("self heartbeat failed: %v", err)
		}
	}

	stopBackground := make(chan struct{})
	go func() {
		runCleanup(store, cfg)
		interval := cfg.CleanupInterval
		if interval <= 0 {
			interval = time.Hour
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				runCleanup(store, cfg)
			case <-stopBackground:
				return
			}
		}
	}()

	go func() {
		writeSelfHeartbeat()
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				writeSelfHeartbeat()
			case <-stopBackground:
				return
			}
		}
	}()

	go func() {
		log.Printf("logduck listening on %s (version=%s, db=%s, images=%s, retain debug/info=%dd, warn/error=%dd)", cfg.Addr, buildVersion, cfg.DBPath, cfg.ImagesDir, cfg.RetainInfoDays, cfg.RetainErrorDays)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http server: %v", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh
	close(stopBackground)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(ctx); err != nil {
		log.Printf("shutdown: %v", err)
	}
}
