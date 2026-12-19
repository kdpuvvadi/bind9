package main

import (
	"bytes"
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/kdpuvvadi/bind9/ui/internal/stats"
	"github.com/kdpuvvadi/bind9/ui/internal/zones"
)

//go:embed web/templates/*.html
var templateFS embed.FS

//go:embed web/static
var staticFS embed.FS

func staticHandler() http.Handler {
	sub, err := fs.Sub(staticFS, "web/static")
	if err != nil {
		panic(err)
	}
	return http.StripPrefix("/static/", http.FileServerFS(sub))
}

var funcs = template.FuncMap{
	"fmtTime": func(t time.Time) string {
		now := time.Now()
		if t.Year() == now.Year() && t.YearDay() == now.YearDay() {
			return t.Format("15:04:05")
		}
		return t.Format("Jan 02 15:04:05")
	},
	"num": func(n int64) string {
		s := strconv.FormatInt(n, 10)
		var b []byte
		for i, c := range []byte(s) {
			if i > 0 && (len(s)-i)%3 == 0 && s[i-1] != '-' {
				b = append(b, ',')
			}
			b = append(b, c)
		}
		return string(b)
	},
	"maxCount": func(cs []stats.Count) int64 {
		var m int64
		for _, c := range cs {
			m = max(m, c.Value)
		}
		return m
	},
	"pct": func(v, maxV int64) string {
		if maxV <= 0 {
			return "0"
		}
		return fmt.Sprintf("%.1f", float64(v)*100/float64(maxV))
	},
	"sub": func(a, b int) int { return a - b },
	"recordTypes": func(rs []zones.Record) []string {
		seen := map[string]bool{}
		var out []string
		for _, r := range rs {
			if !seen[r.Type] {
				seen[r.Type] = true
				out = append(out, r.Type)
			}
		}
		sort.Strings(out)
		return out
	},
}

type pages map[string]*template.Template

func loadPages() (pages, error) {
	base, err := template.New("").Funcs(funcs).ParseFS(templateFS, "web/templates/layout.html")
	if err != nil {
		return nil, err
	}
	p := pages{"": base}
	for _, name := range []string{"dashboard", "zones", "zone", "queries", "notfound"} {
		t, err := template.Must(base.Clone()).ParseFS(templateFS, "web/templates/"+name+".html")
		if err != nil {
			return nil, err
		}
		p[name] = t
	}
	return p, nil
}

type pageData struct {
	Title string
	Nav   string
	Data  any
}

// render executes a template into a buffer first so a template error yields a
// clean 500 instead of a half-written page.
func (s *server) render(w http.ResponseWriter, status int, page, tmpl string, data any) {
	var buf bytes.Buffer
	if err := s.pages[page].ExecuteTemplate(&buf, tmpl, data); err != nil {
		slog.Error("render", "page", page, "template", tmpl, "err", err)
		http.Error(w, "template error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Vary", "HX-Request")
	w.WriteHeader(status)
	w.Write(buf.Bytes())
}

func (s *server) renderPage(w http.ResponseWriter, status int, page string, pd pageData) {
	s.render(w, status, page, "layout", pd)
}

// isPartial reports whether htmx asked for a fragment. History restores
// need the full page.
func isPartial(r *http.Request) bool {
	return r.Header.Get("HX-Request") == "true" && r.Header.Get("HX-History-Restore-Request") != "true"
}
