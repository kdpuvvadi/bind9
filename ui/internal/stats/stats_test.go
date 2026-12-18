package stats

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

const serverJSON = `{
  "json-stats-version": "1.8",
  "boot-time": "2026-12-18T10:00:00.000Z",
  "config-time": "2026-12-18T10:00:01.000Z",
  "current-time": "2026-12-18T12:30:00.500Z",
  "version": "9.18.30-0ubuntu0.24.04.1-Ubuntu",
  "opcodes": {"QUERY": 1500, "IQUERY": 0, "UPDATE": 3},
  "rcodes": {"NOERROR": 1200, "NXDOMAIN": 250, "SERVFAIL": 50, "REFUSED": 0},
  "qtypes": {"A": 900, "AAAA": 400, "HTTPS": 150, "PTR": 50},
  "nsstats": {"Requestv4": 1400, "Requestv6": 103}
}`

const zonesJSON = `{
  "views": {
    "_default": {"zones": [
      {"name": "app.puvvadi.net", "class": "IN", "serial": 2811261451, "type": "primary", "loaded": "2026-12-18T10:00:00Z"},
      {"name": "localhost", "class": "IN", "serial": 0, "type": "builtin"}
    ]},
    "_bind": {"zones": [{"name": "authors.bind", "class": "CH", "serial": 0, "type": "builtin"}]}
  }
}`

func TestClient(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json/v1/server":
			w.Write([]byte(serverJSON))
		case "/json/v1/zones":
			w.Write([]byte(zonesJSON))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	c := New(ts.URL + "/")
	s, err := c.Server(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if s.Uptime() != 2*time.Hour+30*time.Minute {
		t.Errorf("uptime = %v", s.Uptime())
	}
	if s.TotalQueries() != 1500 {
		t.Errorf("total = %d", s.TotalQueries())
	}
	top := Top(s.Rcodes, 2)
	if len(top) != 2 || top[0].Key != "NOERROR" || top[1].Key != "NXDOMAIN" {
		t.Errorf("top rcodes = %+v", top)
	}
	if got := Top(s.Rcodes, 0); len(got) != 3 {
		t.Errorf("zero counts should be dropped: %+v", got)
	}

	zones, err := c.Zones(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(zones) != 1 || zones["app.puvvadi.net"].Serial != 2811261451 {
		t.Errorf("zones = %+v", zones)
	}

	if _, err := (&Client{BaseURL: ts.URL + "/nope", HTTP: http.DefaultClient}).Server(context.Background()); err == nil {
		t.Error("expected error for 404")
	}
}
