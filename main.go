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
	"strconv"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"
)

//go:embed web/dist
var webFiles embed.FS

//go:embed openapi.yaml
var openapiYAML []byte

type Config struct {
	Addr            string
	DBPath          string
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
	flag.StringVar(&cfg.Addr, "addr", envOr("LOGDUCK_ADDR", "0.0.0.0:52742"), "listen address (env LOGDUCK_ADDR)")
	flag.StringVar(&cfg.DBPath, "db", envOr("LOGDUCK_DB", "logduck.db"), "sqlite database path (env LOGDUCK_DB)")
	flag.IntVar(&cfg.RetainInfoDays, "retain-days", envIntOr("LOGDUCK_RETAIN_DAYS", 14), "retention days for debug/info logs (env LOGDUCK_RETAIN_DAYS)")
	flag.IntVar(&cfg.RetainErrorDays, "retain-error-days", envIntOr("LOGDUCK_RETAIN_ERROR_DAYS", 90), "retention days for warn/error logs (env LOGDUCK_RETAIN_ERROR_DAYS)")
	flag.DurationVar(&cfg.CleanupInterval, "cleanup-interval", envDurationOr("LOGDUCK_CLEANUP_INTERVAL", time.Hour), "cleanup interval (env LOGDUCK_CLEANUP_INTERVAL)")
	flag.Parse()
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
	infoN, errN, err := store.Cleanup(now, cfg.RetainInfoDays, cfg.RetainErrorDays)
	if err != nil {
		log.Printf("cleanup failed: %v", err)
		return
	}
	if infoN+errN > 0 {
		log.Printf("cleanup removed %d debug/info logs (>%dd) and %d warn/error logs (>%dd)", infoN, cfg.RetainInfoDays, errN, cfg.RetainErrorDays)
	}
}

func main() {
	cfg := loadConfig()

	store, err := OpenStore(cfg.DBPath)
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

	srv := NewServer(store, webRoot, openapiYAML, openapiJSON)
	httpServer := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv.Routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	stopCleanup := make(chan struct{})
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
			case <-stopCleanup:
				return
			}
		}
	}()

	go func() {
		log.Printf("logduck listening on %s (db=%s, retain debug/info=%dd, warn/error=%dd)", cfg.Addr, cfg.DBPath, cfg.RetainInfoDays, cfg.RetainErrorDays)
		if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http server: %v", err)
		}
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	<-sigCh
	close(stopCleanup)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := httpServer.Shutdown(ctx); err != nil {
		log.Printf("shutdown: %v", err)
	}
}
