package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/kdpuvvadi/bind9/ui/internal/querylog"
	"github.com/kdpuvvadi/bind9/ui/internal/zones"
)

type server struct {
	cfg     config
	zones   *zones.Store
	queries querylog.Reader
}

func newServer(cfg config) (*server, error) {
	return &server{
		cfg:     cfg,
		zones:   zones.NewStore(cfg.BindConfig, cfg.DNSAddr, 30*time.Second),
		queries: querylog.Reader{Path: cfg.QueryLog},
	}, nil
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /api/zones", s.apiZones)
	mux.HandleFunc("GET /api/zones/{name}", s.apiZone)
	mux.HandleFunc("GET /api/queries", s.apiQueries)
	mux.HandleFunc("GET /queries/stream", s.queryStream)
	return logRequests(mux)
}

func queryFilter(r *http.Request) (querylog.Filter, int) {
	q := r.URL.Query()
	limit, err := strconv.Atoi(q.Get("limit"))
	if err != nil || limit <= 0 {
		limit = 200
	}
	return querylog.Filter{
		Client: strings.TrimSpace(q.Get("client")),
		Name:   strings.TrimSpace(q.Get("name")),
		Type:   strings.TrimSpace(q.Get("type")),
	}, min(limit, 5000)
}

func (s *server) apiQueries(w http.ResponseWriter, r *http.Request) {
	f, limit := queryFilter(r)
	list, err := s.queries.Recent(f, limit)
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
		return
	}
	if list == nil {
		list = []querylog.Query{}
	}
	writeJSON(w, http.StatusOK, list)
}

// queryStream pushes new query log entries as Server-Sent Events. Each event
// carries one rendered table row in its data field.
func (s *server) queryStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	fmt.Fprint(w, ": connected\n\n")
	flusher.Flush()

	f, _ := queryFilter(r)
	events := make(chan querylog.Query, 256)
	ctx := r.Context()
	go s.queries.Follow(ctx, time.Second, func(q querylog.Query) {
		if !f.Match(q) {
			return
		}
		select {
		case events <- q:
		default: // slow client; drop rather than block the follower
		}
	})

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			fmt.Fprint(w, ": ping\n\n")
		case q := <-events:
			data, err := s.renderQueryEvent(q)
			if err != nil {
				slog.Warn("render query event", "err", err)
				continue
			}
			fmt.Fprint(w, "event: query\n")
			for _, line := range strings.Split(data, "\n") {
				fmt.Fprintf(w, "data: %s\n", line)
			}
			fmt.Fprint(w, "\n")
		}
		flusher.Flush()
	}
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

func (s *server) renderQueryEvent(q querylog.Query) (string, error) {
	b, err := json.Marshal(q)
	return string(b), err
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
