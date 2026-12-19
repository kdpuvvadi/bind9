// Package zones loads zone contents, preferring a live AXFR from the running
// server and falling back to the zone file on disk.
package zones

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/kdpuvvadi/bind9/ui/internal/bindconf"
	"github.com/miekg/dns"
)

const (
	SourceLive = "live"
	SourceFile = "file"
)

var ErrNotFound = errors.New("zone not found")

type Record struct {
	Name  string `json:"name"`
	Label string `json:"label"`
	TTL   uint32 `json:"ttl"`
	Class string `json:"class"`
	Type  string `json:"type"`
	Data  string `json:"data"`
}

type Zone struct {
	bindconf.Zone
	Serial    uint32    `json:"serial"`
	Source    string    `json:"source"`
	Records   []Record  `json:"records,omitempty"`
	Count     int       `json:"record_count"`
	Warning   string    `json:"warning,omitempty"`
	FetchedAt time.Time `json:"fetched_at"`
}

// SerialFunc reports the serial BIND currently has loaded for each zone,
// keyed by lowercase name without the trailing dot.
type SerialFunc func(ctx context.Context) (map[string]int64, error)

type Store struct {
	confPath string
	dnsAddr  string
	ttl      time.Duration

	// Serials, when set, lets live zones stay cached until their serial
	// changes. Every AXFR shows up in BIND's query log, so avoiding
	// needless transfers keeps the log clean. Without it, entries expire
	// after ttl.
	Serials SerialFunc

	mu    sync.Mutex
	cache map[string]*Zone
}

func NewStore(confPath, dnsAddr string, ttl time.Duration) *Store {
	return &Store{confPath: confPath, dnsAddr: dnsAddr, ttl: ttl, cache: map[string]*Zone{}}
}

func (s *Store) serials(ctx context.Context) map[string]int64 {
	if s.Serials == nil {
		return nil
	}
	m, err := s.Serials(ctx)
	if err != nil {
		return nil
	}
	return m
}

// List returns every configured zone with its serial and record count.
// Records are omitted; use Get for those.
func (s *Store) List(ctx context.Context) ([]Zone, error) {
	confZones, err := bindconf.Load(s.confPath)
	if err != nil {
		return nil, err
	}
	serials := s.serials(ctx)
	out := make([]Zone, len(confZones))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i, cz := range confZones {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			z := s.get(ctx, cz, serials)
			z.Records = nil
			out[i] = z
		}()
	}
	wg.Wait()
	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := isReverse(out[i].Name), isReverse(out[j].Name)
		if ri != rj {
			return !ri
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// Get returns a single zone including its records.
func (s *Store) Get(ctx context.Context, name string) (Zone, error) {
	confZones, err := bindconf.Load(s.confPath)
	if err != nil {
		return Zone{}, err
	}
	name = strings.TrimSuffix(strings.ToLower(name), ".")
	for _, cz := range confZones {
		if strings.EqualFold(cz.Name, name) {
			return s.get(ctx, cz, s.serials(ctx)), nil
		}
	}
	return Zone{}, ErrNotFound
}

func (s *Store) get(ctx context.Context, cz bindconf.Zone, serials map[string]int64) Zone {
	key := strings.ToLower(cz.Name)
	s.mu.Lock()
	if c, ok := s.cache[key]; ok && s.fresh(c, serials[key]) {
		z := *c
		s.mu.Unlock()
		return z
	}
	s.mu.Unlock()

	z := s.fetch(ctx, cz)

	s.mu.Lock()
	s.cache[key] = &z
	s.mu.Unlock()
	return z
}

// fresh reports whether a cached zone can be served. loaded is BIND's current
// serial for the zone, or 0 if unknown.
func (s *Store) fresh(c *Zone, loaded int64) bool {
	if c.Source == SourceLive && loaded != 0 {
		return int64(c.Serial) == loaded
	}
	return time.Since(c.FetchedAt) < s.ttl
}

func (s *Store) fetch(ctx context.Context, cz bindconf.Zone) Zone {
	z := Zone{Zone: cz, FetchedAt: time.Now()}

	rrs, axfrErr := axfr(ctx, s.dnsAddr, cz.Name)
	if axfrErr == nil {
		z.Source = SourceLive
	} else {
		var fileErr error
		rrs, fileErr = parseFile(cz.Path, cz.Name)
		if fileErr != nil {
			z.Warning = fmt.Sprintf("axfr: %v; file: %v", axfrErr, fileErr)
			return z
		}
		z.Source = SourceFile
		z.Warning = fmt.Sprintf("live transfer failed (%v); showing zone file, which may miss dynamic updates", axfrErr)
	}

	z.Records = toRecords(rrs, cz.Name)
	z.Count = len(z.Records)
	for _, rr := range rrs {
		if soa, ok := rr.(*dns.SOA); ok {
			z.Serial = soa.Serial
			break
		}
	}
	return z
}

func axfr(ctx context.Context, addr, zone string) ([]dns.RR, error) {
	m := new(dns.Msg)
	m.SetAxfr(dns.Fqdn(zone))
	t := &dns.Transfer{DialTimeout: 2 * time.Second, ReadTimeout: 5 * time.Second}
	if dl, ok := ctx.Deadline(); ok {
		if d := time.Until(dl); d < t.ReadTimeout {
			t.ReadTimeout = d
		}
	}
	ch, err := t.In(m, addr)
	if err != nil {
		return nil, err
	}
	var rrs []dns.RR
	for env := range ch {
		if env.Error != nil {
			return nil, env.Error
		}
		rrs = append(rrs, env.RR...)
	}
	if len(rrs) == 0 {
		return nil, errors.New("empty transfer")
	}
	// AXFR repeats the SOA as the final record.
	if len(rrs) > 1 && rrs[len(rrs)-1].Header().Rrtype == dns.TypeSOA {
		rrs = rrs[:len(rrs)-1]
	}
	return rrs, nil
}

func parseFile(path, zone string) ([]dns.RR, error) {
	if path == "" {
		return nil, errors.New("no zone file configured")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	zp := dns.NewZoneParser(f, dns.Fqdn(zone), path)
	var rrs []dns.RR
	seen := map[string]bool{}
	for rr, ok := zp.Next(); ok; rr, ok = zp.Next() {
		// BIND silently merges identical records; mirror what it serves.
		key := strings.ToLower(rr.String())
		if seen[key] {
			continue
		}
		seen[key] = true
		rrs = append(rrs, rr)
	}
	if err := zp.Err(); err != nil {
		return nil, err
	}
	return rrs, nil
}

func toRecords(rrs []dns.RR, zone string) []Record {
	origin := dns.Fqdn(strings.ToLower(zone))
	out := make([]Record, 0, len(rrs))
	for _, rr := range rrs {
		h := rr.Header()
		name := strings.ToLower(h.Name)
		label := "@"
		if name != origin {
			label = strings.TrimSuffix(strings.TrimSuffix(name, origin), ".")
		}
		out = append(out, Record{
			Name:  name,
			Label: label,
			TTL:   h.Ttl,
			Class: dns.ClassToString[h.Class],
			Type:  dns.TypeToString[h.Rrtype],
			Data:  strings.TrimSpace(strings.TrimPrefix(rr.String(), h.String())),
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		pi, pj := typeRank(out[i].Type), typeRank(out[j].Type)
		if pi != pj {
			return pi < pj
		}
		if out[i].Label != out[j].Label {
			return labelLess(out[i].Label, out[j].Label)
		}
		return out[i].Type < out[j].Type
	})
	return out
}

func typeRank(t string) int {
	switch t {
	case "SOA":
		return 0
	case "NS":
		return 1
	}
	return 2
}

// labelLess orders "@" first, then names alphabetically.
func labelLess(a, b string) bool {
	if a == "@" || b == "@" {
		return a == "@" && b != "@"
	}
	return a < b
}

func isReverse(name string) bool {
	return strings.HasSuffix(strings.ToLower(name), ".arpa")
}
