package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testServer(t *testing.T) *httptest.Server {
	t.Helper()
	if _, err := os.Stat("../config/named.conf.reverse"); err != nil {
		t.Skip("reverse zones not generated; run generate_ptr.py")
	}
	statsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json/v1/server":
			io.WriteString(w, `{"version":"9.18.test","boot-time":"2026-12-18T10:00:00Z","current-time":"2026-12-19T12:05:00Z",
				"opcodes":{"QUERY":12345},"qtypes":{"A":10000,"AAAA":2345},"rcodes":{"NOERROR":12000,"NXDOMAIN":345}}`)
		case "/json/v1/zones":
			io.WriteString(w, `{"views":{"_default":{"zones":[{"name":"app.puvvadi.net","serial":1,"type":"primary"}]}}}`)
		}
	}))
	t.Cleanup(statsSrv.Close)

	logPath := filepath.Join(t.TempDir(), "queries.log")
	os.WriteFile(logPath, []byte(
		"18-Dec-2026 21:20:00.123 client @0x1 10.10.20.5#5 (app.puvvadi.net): query: app.puvvadi.net IN A +E(0) (10.10.10.10)\n"+
			"18-Dec-2026 21:20:01.123 client @0x1 10.10.20.6#5 (<script>.test): query: <script>.test IN TXT +E(0) (10.10.10.10)\n"), 0o644)

	srv, err := newServer(config{
		BindConfig: "../config/named.conf",
		QueryLog:   logPath,
		DNSAddr:    "127.0.0.1:1",
		StatsURL:   statsSrv.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.routes())
	t.Cleanup(ts.Close)
	return ts
}

func get(t *testing.T, url string, hx bool) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	if hx {
		req.Header.Set("HX-Request", "true")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestPages(t *testing.T) {
	ts := testServer(t)
	cases := []struct {
		path   string
		hx     bool
		status int
		want   []string
		reject []string
	}{
		{"/", false, 200, []string{"<html", "1d 2h 5m", "12,345", "NXDOMAIN", "app.puvvadi.net"}, nil},
		{"/", true, 200, []string{"12,345"}, []string{"<html"}},
		{"/zones", false, 200, []string{"app.puvvadi.net", "20.10.10.in-addr.arpa", "loaded 1", "badge warn"}, nil},
		{"/zones/app.puvvadi.net", false, 200, []string{"SOA", "10.10.20.20", `data-type="A"`}, nil},
		{"/zones/nope.example", false, 404, []string{"No zone named"}, nil},
		{"/queries?type=a", false, 200, []string{"<html", "10.10.20.5", "<option selected>A</option>"}, []string{"10.10.20.6"}},
		{"/queries", true, 200, []string{`id="query-rows"`, "&lt;script&gt;.test"}, []string{"<html", "<script>.test"}},
		{"/static/htmx.min.js", false, 200, []string{"htmx"}, nil},
		{"/static/app.css", false, 200, []string{"--accent"}, nil},
		{"/api/zones/app.puvvadi.net", false, 200, []string{`"records"`}, nil},
		{"/healthz", false, 200, []string{"ok"}, nil},
	}
	for _, c := range cases {
		status, body := get(t, ts.URL+c.path, c.hx)
		if status != c.status {
			t.Errorf("%s: status %d, want %d", c.path, status, c.status)
		}
		for _, w := range c.want {
			if !strings.Contains(body, w) {
				t.Errorf("%s (hx=%v): missing %q", c.path, c.hx, w)
			}
		}
		for _, r := range c.reject {
			if strings.Contains(body, r) {
				t.Errorf("%s (hx=%v): unexpected %q", c.path, c.hx, r)
			}
		}
	}
}
