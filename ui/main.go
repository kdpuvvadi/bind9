package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

type config struct {
	ListenAddr string
	BindConfig string
	QueryLog   string
	DNSAddr    string
	StatsURL   string
}

func loadConfig() config {
	return config{
		ListenAddr: env("LISTEN_ADDR", ":5380"),
		BindConfig: env("BIND_CONFIG", "/etc/bind/named.conf"),
		QueryLog:   env("QUERY_LOG", "/var/log/bind/queries.log"),
		DNSAddr:    env("DNS_ADDR", "127.0.0.1:53"),
		StatsURL:   env("STATS_URL", "http://127.0.0.1:8080"),
	}
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	slog.SetDefault(log)

	cfg := loadConfig()
	srv, err := newServer(cfg)
	if err != nil {
		log.Error("init", "err", err)
		os.Exit(1)
	}
	if err := srv.queries.Check(); err != nil {
		log.Warn("query log not readable; query pages will be empty until this is fixed (check UI_UID/UI_GID against the log's owner)", "path", cfg.QueryLog, "err", err)
	}

	httpSrv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		log.Info("listening", "addr", cfg.ListenAddr, "named_conf", cfg.BindConfig, "query_log", cfg.QueryLog)
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("listen", "err", err)
			os.Exit(1)
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
}
