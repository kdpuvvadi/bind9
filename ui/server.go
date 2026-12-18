package main

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/kdpuvvadi/bind9/ui/internal/zones"
)

type server struct {
	cfg   config
	zones *zones.Store
}

func newServer(cfg config) (*server, error) {
	return &server{
		cfg:   cfg,
		zones: zones.NewStore(cfg.BindConfig, cfg.DNSAddr, 30*time.Second),
	}, nil
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /api/zones", s.apiZones)
	mux.HandleFunc("GET /api/zones/{name}", s.apiZone)
	return logRequests(mux)
}

func (s *server) apiZones(w http.ResponseWriter, r *http.Request) {
	list, err := s.zones.List(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *server) apiZone(w http.ResponseWriter, r *http.Request) {
	z, err := s.zones.Get(r.Context(), r.PathValue("name"))
	switch {
	case errors.Is(err, zones.ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
	case err != nil:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
	default:
		writeJSON(w, http.StatusOK, z)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		slog.Warn("encode json", "err", err)
	}
}

func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r)
		if r.URL.Path != "/healthz" {
			slog.Debug("request", "method", r.Method, "path", r.URL.Path)
		}
	})
}
