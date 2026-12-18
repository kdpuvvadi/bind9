package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kdpuvvadi/bind9/ui/internal/querylog"
	"github.com/kdpuvvadi/bind9/ui/internal/stats"
	"github.com/kdpuvvadi/bind9/ui/internal/zones"
)

type server struct {
	cfg     config
	zones   *zones.Store
	queries querylog.Reader
	stats   *stats.Client
	pages   pages
}

func newServer(cfg config) (*server, error) {
	p, err := loadPages()
	if err != nil {
		return nil, err
	}
	st := stats.New(cfg.StatsURL)
	zs := zones.NewStore(cfg.BindConfig, cfg.DNSAddr, 30*time.Second)
	zs.Serials = func(ctx context.Context) (map[string]int64, error) {
		loaded, err := st.Zones(ctx)
		if err != nil {
			return nil, err
		}
		m := make(map[string]int64, len(loaded))
		for name, z := range loaded {
			m[name] = z.Serial
		}
		return m, nil
	}
	return &server{
		cfg:     cfg,
		zones:   zs,
		queries: querylog.Reader{Path: cfg.QueryLog},
		stats:   st,
		pages:   p,
	}, nil
}

type dashboard struct {
	Server      *stats.Server    `json:"server,omitempty"`
	Uptime      string           `json:"uptime,omitempty"`
	Total       int64            `json:"total_queries"`
	TopQTypes   []stats.Count    `json:"top_qtypes"`
	TopRcodes   []stats.Count    `json:"top_rcodes"`
	StatsErr    string           `json:"stats_error,omitempty"`
	Zones       int              `json:"zones"`
	Reverse     int              `json:"reverse_zones"`
	Live        int              `json:"live_zones"`
	ZonesErr    string           `json:"zones_error,omitempty"`
	Recent      []querylog.Query `json:"recent_queries"`
	QueryLogErr string           `json:"query_log_error,omitempty"`
}

// buildDashboard gathers every data source; a failing source is reported in
// its *Err field rather than failing the whole page.
func (s *server) buildDashboard(ctx context.Context) dashboard {
	var d dashboard
	var wg sync.WaitGroup
	wg.Add(3)
	go func() {
		defer wg.Done()
		st, err := s.stats.Server(ctx)
		if err != nil {
			d.StatsErr = "Statistics channel unavailable (" + s.cfg.StatsURL + "): " + err.Error()
			return
		}
		d.Server = &st
		d.Uptime = formatDuration(st.Uptime())
		d.Total = st.TotalQueries()
		d.TopQTypes = stats.Top(st.QTypes, 8)
		d.TopRcodes = stats.Top(st.Rcodes, 8)
	}()
	go func() {
		defer wg.Done()
		list, err := s.zones.List(ctx)
		if err != nil {
			d.ZonesErr = "Could not read named.conf: " + err.Error()
			return
		}
		d.Zones = len(list)
		for _, z := range list {
			if strings.HasSuffix(z.Name, ".arpa") {
				d.Reverse++
			}
			if z.Source == zones.SourceLive {
				d.Live++
			}
		}
	}()
	go func() {
		defer wg.Done()
		recent, err := s.queries.Recent(querylog.Filter{}, 20)
		if err != nil {
			d.QueryLogErr = "Query log not readable: " + err.Error()
			return
		}
		d.Recent = recent
	}()
	wg.Wait()
	return d
}

func formatDuration(d time.Duration) string {
	days := int(d.Hours()) / 24
	d -= time.Duration(days) * 24 * time.Hour
	h, m := int(d.Hours()), int(d.Minutes())%60
	if days > 0 {
		return fmt.Sprintf("%dd %dh %dm", days, h, m)
	}
	return fmt.Sprintf("%dh %dm", h, m)
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok\n"))
	})
	mux.Handle("GET /static/", staticHandler())
	mux.HandleFunc("GET /{$}", s.pageDashboard)
	mux.HandleFunc("GET /zones", s.pageZones)
	mux.HandleFunc("GET /zones/{name}", s.pageZone)
	mux.HandleFunc("GET /queries", s.pageQueries)
	mux.HandleFunc("GET /api/zones", s.apiZones)
	mux.HandleFunc("GET /api/zones/{name}", s.apiZone)
	mux.HandleFunc("GET /api/queries", s.apiQueries)
	mux.HandleFunc("GET /api/stats", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, s.buildDashboard(r.Context()))
	})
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
