package main

import (
	"bytes"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/kdpuvvadi/bind9/ui/internal/querylog"
	"github.com/kdpuvvadi/bind9/ui/internal/stats"
	"github.com/kdpuvvadi/bind9/ui/internal/zones"
)

func (s *server) pageDashboard(w http.ResponseWriter, r *http.Request) {
	d := s.buildDashboard(r.Context())
	if isPartial(r) {
		s.render(w, http.StatusOK, "dashboard", "dashboardBody", d)
		return
	}
	s.renderPage(w, http.StatusOK, "dashboard", pageData{Title: "Dashboard", Nav: "dashboard", Data: d})
}

type zoneRow struct {
	zones.Zone
	LoadedSerial int64
	Stale        bool
}

type zonesPage struct {
	Zones    []zoneRow
	Err      string
	StatsErr string
}

func (s *server) pageZones(w http.ResponseWriter, r *http.Request) {
	var (
		list     []zones.Zone
		loaded   map[string]stats.ZoneStat
		err      error
		statsErr error
		wg       sync.WaitGroup
	)
	wg.Add(2)
	go func() { defer wg.Done(); list, err = s.zones.List(r.Context()) }()
	go func() { defer wg.Done(); loaded, statsErr = s.stats.Zones(r.Context()) }()
	wg.Wait()

	p := zonesPage{}
	if err != nil {
		p.Err = "Could not read named.conf: " + err.Error()
	}
	// Loaded serials only matter when we fell back to zone files; a missing
	// stats channel is already reported on the dashboard.
	if statsErr != nil && slices.ContainsFunc(list, func(z zones.Zone) bool { return z.Source != zones.SourceLive }) {
		p.StatsErr = "Statistics channel unavailable, so loaded serials can't be compared: " + statsErr.Error()
	}
	for _, z := range list {
		row := zoneRow{Zone: z}
		if ls, ok := loaded[strings.ToLower(z.Name)]; ok {
			row.LoadedSerial = ls.Serial
			row.Stale = z.Serial != 0 && ls.Serial != int64(z.Serial)
		}
		p.Zones = append(p.Zones, row)
	}
	s.renderPage(w, http.StatusOK, "zones", pageData{Title: "Zones", Nav: "zones", Data: p})
}

func (s *server) pageZone(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	z, err := s.zones.Get(r.Context(), name)
	switch {
	case errors.Is(err, zones.ErrNotFound):
		s.renderPage(w, http.StatusNotFound, "notfound", pageData{Title: "Not found", Nav: "zones", Data: "No zone named " + name + " in named.conf."})
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	default:
		s.renderPage(w, http.StatusOK, "zone", pageData{Title: z.Name, Nav: "zones", Data: z})
	}
}

var (
	queryTypes  = []string{"A", "AAAA", "ANY", "CNAME", "DS", "DNSKEY", "HTTPS", "MX", "NS", "PTR", "SOA", "SRV", "SVCB", "TXT"}
	queryLimits = []int{50, 200, 500, 1000}
)

type queriesPage struct {
	Filter  querylog.Filter
	Limit   int
	Limits  []int
	Types   []string
	Queries []querylog.Query
	Err     string
}

func (s *server) pageQueries(w http.ResponseWriter, r *http.Request) {
	f, limit := queryFilter(r)
	p := queriesPage{Filter: f, Limit: limit, Limits: queryLimits, Types: queryTypes}
	if !slices.Contains(p.Limits, limit) {
		p.Limits = append(slices.Clone(p.Limits), limit)
		slices.Sort(p.Limits)
	}
	if f.Type != "" && !slices.Contains(p.Types, strings.ToUpper(f.Type)) {
		p.Types = append(slices.Clone(p.Types), strings.ToUpper(f.Type))
	}
	p.Filter.Type = strings.ToUpper(f.Type)

	q, err := s.queries.Recent(f, limit)
	if err != nil {
		p.Err = "Query log not readable: " + err.Error() + ". Check that QUERY_LOG points at BIND's queries.log and that UI_UID/UI_GID can read it."
	}
	p.Queries = q

	if isPartial(r) {
		s.render(w, http.StatusOK, "queries", "queryRows", p)
		return
	}
	s.renderPage(w, http.StatusOK, "queries", pageData{Title: "Query log", Nav: "queries", Data: p})
}

func (s *server) renderQueryEvent(q querylog.Query) (string, error) {
	var buf bytes.Buffer
	err := s.pages[""].ExecuteTemplate(&buf, "queryRow", q)
	return buf.String(), err
}
