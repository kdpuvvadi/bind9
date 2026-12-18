package zones

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/miekg/dns"
)

const repoConf = "../../../config/named.conf"

func TestStoreFallsBackToFiles(t *testing.T) {
	if m, _ := filepath.Glob("../../../config/db.*.reverse"); len(m) == 0 {
		t.Skip("reverse zones not generated; run generate_ptr.py")
	}
	// Nothing listens on this address, so every zone must come from its file.
	s := NewStore(repoConf, "127.0.0.1:1", time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	list, err := s.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) == 0 {
		t.Fatal("no zones")
	}
	for _, z := range list {
		if z.Source != SourceFile {
			t.Errorf("%s: source %q (warning: %s)", z.Name, z.Source, z.Warning)
			continue
		}
		if z.Serial == 0 || z.Count == 0 {
			t.Errorf("%s: serial=%d count=%d", z.Name, z.Serial, z.Count)
		}
		if z.Records != nil {
			t.Errorf("%s: List should not include records", z.Name)
		}
	}

	z, err := s.Get(ctx, "app.puvvadi.net.")
	if err != nil {
		t.Fatal(err)
	}
	if z.Records[0].Type != "SOA" || z.Records[0].Label != "@" {
		t.Errorf("first record should be the apex SOA, got %+v", z.Records[0])
	}
	var wildcard bool
	for _, r := range z.Records {
		if r.Label == "*" && r.Type == "A" {
			wildcard = true
		}
	}
	if !wildcard {
		t.Error("expected wildcard A record in app.puvvadi.net")
	}

	if _, err := s.Get(ctx, "nope.example"); err != ErrNotFound {
		t.Errorf("Get unknown zone: err=%v", err)
	}
}

func TestAXFR(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	soa, _ := dns.NewRR("x.test. 300 IN SOA ns.x.test. admin.x.test. 42 3600 600 86400 300")
	a, _ := dns.NewRR("www.x.test. 300 IN A 10.0.0.1")
	srv := &dns.Server{Listener: ln, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, req *dns.Msg) {
		ch := make(chan *dns.Envelope, 1)
		tr := new(dns.Transfer)
		go func() {
			ch <- &dns.Envelope{RR: []dns.RR{soa, a, soa}}
			close(ch)
		}()
		_ = tr.Out(w, req, ch)
		w.Hijack()
	})}
	go srv.ActivateAndServe()
	defer srv.Shutdown()

	rrs, err := axfr(context.Background(), ln.Addr().String(), "x.test")
	if err != nil {
		t.Fatal(err)
	}
	if len(rrs) != 2 {
		t.Fatalf("got %d records, want 2 (trailing SOA dropped)", len(rrs))
	}
	recs := toRecords(rrs, "x.test")
	if recs[1].Label != "www" || recs[1].Data != "10.0.0.1" {
		t.Errorf("unexpected record: %+v", recs[1])
	}
}

func TestSerialCaching(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var transfers, serial atomic.Int64
	serial.Store(1)
	srv := &dns.Server{Listener: ln, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, req *dns.Msg) {
		transfers.Add(1)
		soa, _ := dns.NewRR(fmt.Sprintf("x.test. 300 IN SOA ns.x.test. admin.x.test. %d 3600 600 86400 300", serial.Load()))
		ch := make(chan *dns.Envelope, 1)
		go func() {
			ch <- &dns.Envelope{RR: []dns.RR{soa, soa}}
			close(ch)
		}()
		_ = new(dns.Transfer).Out(w, req, ch)
		w.Hijack()
	})}
	go srv.ActivateAndServe()
	defer srv.Shutdown()

	conf := filepath.Join(t.TempDir(), "named.conf")
	os.WriteFile(conf, []byte(`zone "x.test" { type primary; file "x.zone"; };`), 0o644)

	// ttl of 0 means only the serial check can keep entries cached.
	s := NewStore(conf, ln.Addr().String(), 0)
	s.Serials = func(context.Context) (map[string]int64, error) {
		return map[string]int64{"x.test": serial.Load()}, nil
	}
	ctx := context.Background()
	for range 3 {
		if _, err := s.List(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := transfers.Load(); n != 1 {
		t.Fatalf("transfers with unchanged serial = %d, want 1", n)
	}

	serial.Store(2)
	z, _ := s.Get(ctx, "x.test")
	if transfers.Load() != 2 || z.Serial != 2 {
		t.Fatalf("serial change: transfers=%d serial=%d", transfers.Load(), z.Serial)
	}

	s.Serials = func(context.Context) (map[string]int64, error) { return nil, errors.New("down") }
	s.List(ctx)
	if transfers.Load() != 3 {
		t.Fatalf("without serials, expired entries must be refetched (transfers=%d)", transfers.Load())
	}
}
