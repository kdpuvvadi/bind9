// Package stats reads BIND's JSON statistics channel (statistics-channels in
// named.conf).
package stats

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

type Server struct {
	Version     string           `json:"version"`
	BootTime    time.Time        `json:"boot-time"`
	ConfigTime  time.Time        `json:"config-time"`
	CurrentTime time.Time        `json:"current-time"`
	Opcodes     map[string]int64 `json:"opcodes"`
	Rcodes      map[string]int64 `json:"rcodes"`
	QTypes      map[string]int64 `json:"qtypes"`
	NSStats     map[string]int64 `json:"nsstats"`
}

func (s Server) Uptime() time.Duration {
	if s.BootTime.IsZero() || s.CurrentTime.IsZero() {
		return 0
	}
	return s.CurrentTime.Sub(s.BootTime).Truncate(time.Second)
}

// TotalQueries is the number of QUERY-opcode requests received since boot.
func (s Server) TotalQueries() int64 {
	if n, ok := s.Opcodes["QUERY"]; ok {
		return n
	}
	return s.NSStats["Requestv4"] + s.NSStats["Requestv6"]
}

type Count struct {
	Key   string `json:"key"`
	Value int64  `json:"value"`
}

// Top returns the n largest non-zero entries of m, largest first.
func Top(m map[string]int64, n int) []Count {
	out := make([]Count, 0, len(m))
	for k, v := range m {
		if v > 0 {
			out = append(out, Count{k, v})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Value != out[j].Value {
			return out[i].Value > out[j].Value
		}
		return out[i].Key < out[j].Key
	})
	if n > 0 && len(out) > n {
		out = out[:n]
	}
	return out
}

type ZoneStat struct {
	Name   string `json:"name"`
	Class  string `json:"class"`
	Serial int64  `json:"serial"`
	Type   string `json:"type"`
	Loaded string `json:"loaded"`
}

type Client struct {
	BaseURL string
	HTTP    *http.Client
}

func New(baseURL string) *Client {
	return &Client{
		BaseURL: strings.TrimRight(baseURL, "/"),
		HTTP:    &http.Client{Timeout: 5 * time.Second},
	}
}

func (c *Client) Server(ctx context.Context) (Server, error) {
	var s Server
	err := c.get(ctx, "/json/v1/server", &s)
	return s, err
}

// Zones returns the zones BIND has loaded, keyed by lowercase name without
// the trailing dot. Built-in zones are skipped.
func (c *Client) Zones(ctx context.Context) (map[string]ZoneStat, error) {
	var resp struct {
		Views map[string]struct {
			Zones []ZoneStat `json:"zones"`
		} `json:"views"`
	}
	if err := c.get(ctx, "/json/v1/zones", &resp); err != nil {
		return nil, err
	}
	out := map[string]ZoneStat{}
	for view, v := range resp.Views {
		if view == "_bind" {
			continue
		}
		for _, z := range v.Zones {
			if z.Type == "builtin" {
				continue
			}
			out[strings.ToLower(strings.TrimSuffix(z.Name, "."))] = z
		}
	}
	return out, nil
}

func (c *Client) get(ctx context.Context, path string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+path, nil)
	if err != nil {
		return err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", path, resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(v)
}
