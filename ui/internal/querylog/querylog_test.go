package querylog

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	cases := []struct {
		line string
		want Query
	}{
		{
			line: "18-Dec-2026 21:20:00.123 client @0x7f8b1c00a000 10.10.20.5#53211 (app.puvvadi.net): query: app.puvvadi.net IN A +E(0)K (10.10.10.10)",
			want: Query{Client: "10.10.20.5", Port: 53211, Name: "app.puvvadi.net", Class: "IN", Type: "A", Flags: "+E(0)K", Server: "10.10.10.10"},
		},
		{
			line: "18-Dec-2026 21:20:01.999 queries: info: client @0x7f00 fd7a:115c::1#4444 (x.ha.puvvadi.net): view _default: query: x.ha.puvvadi.net IN AAAA -T (100.64.0.1)",
			want: Query{Client: "fd7a:115c::1", Port: 4444, Name: "x.ha.puvvadi.net", Class: "IN", Type: "AAAA", Flags: "-T", Server: "100.64.0.1"},
		},
		{
			line: "18-Dec-2026 21:20:02 client 192.168.0.9#1000 (google.com): query: google.com IN HTTPS +E(0) (127.0.0.1)",
			want: Query{Client: "192.168.0.9", Port: 1000, Name: "google.com", Class: "IN", Type: "HTTPS", Flags: "+E(0)", Server: "127.0.0.1"},
		},
	}
	for _, c := range cases {
		got, ok := Parse(c.line)
		if !ok {
			t.Errorf("no match: %s", c.line)
			continue
		}
		if got.Time.IsZero() {
			t.Errorf("zero time: %s", c.line)
		}
		got.Time = time.Time{}
		if got != c.want {
			t.Errorf("Parse(%q)\n got %+v\nwant %+v", c.line, got, c.want)
		}
	}

	if q, _ := Parse(cases[1].line); !q.TCP() || q.Recursive() {
		t.Errorf("flags: tcp=%v recursive=%v", q.TCP(), q.Recursive())
	}
	if _, ok := Parse("18-Dec-2026 21:20:00.123 general: info: zone loaded"); ok {
		t.Error("non-query line matched")
	}
}

func TestFilterHidesSelfTransfers(t *testing.T) {
	self := Query{Client: "127.0.0.1", Type: "AXFR"}
	remote := Query{Client: "10.0.0.5", Type: "AXFR"}
	normal := Query{Client: "127.0.0.1", Type: "A"}
	if (Filter{}).Match(self) {
		t.Error("loopback AXFR should be hidden by default")
	}
	if !(Filter{}).Match(remote) || !(Filter{}).Match(normal) {
		t.Error("remote AXFR and loopback A queries should be shown")
	}
	if !(Filter{Type: "axfr"}).Match(self) {
		t.Error("explicit AXFR filter should show loopback transfers")
	}
}

func line(i int, client, qtype string) string {
	return fmt.Sprintf("18-Dec-2026 21:20:%02d.000 client @0x1 %s#1 (h%d.test): query: h%d.test IN %s +E(0) (10.0.0.1)\n", i%60, client, i, i, qtype)
}

func TestRecent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queries.log")
	f, _ := os.Create(path)
	for i := range 50 {
		client, qtype := "10.0.0.1", "A"
		if i%2 == 0 {
			client, qtype = "10.0.0.2", "AAAA"
		}
		f.WriteString(line(i, client, qtype))
		f.WriteString("garbage line\n")
	}
	f.Close()

	r := Reader{Path: path}
	got, err := r.Recent(Filter{}, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 || got[0].Name != "h49.test" || got[4].Name != "h45.test" {
		t.Fatalf("Recent newest-first wrong: %+v", got)
	}

	got, _ = r.Recent(Filter{Client: "10.0.0.2", Type: "aaaa"}, 100)
	if len(got) != 25 {
		t.Fatalf("filtered count = %d, want 25", len(got))
	}

	if _, err := (Reader{Path: path + ".missing"}).Recent(Filter{}, 1); err == nil {
		t.Error("expected error for missing file")
	}
}

func TestFollowRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queries.log")
	os.WriteFile(path, []byte(line(0, "10.0.0.1", "A")), 0o644)

	var mu sync.Mutex
	var seen []string
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		Reader{Path: path}.Follow(ctx, 10*time.Millisecond, func(q Query) {
			mu.Lock()
			seen = append(seen, q.Name)
			mu.Unlock()
		})
		close(done)
	}()

	appendLine := func(s string) {
		f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o644)
		f.WriteString(s)
		f.Close()
	}
	wait := func(n int) {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			l := len(seen)
			mu.Unlock()
			if l >= n {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %d queries, have %v", n, seen)
	}

	time.Sleep(50 * time.Millisecond)
	appendLine(line(1, "10.0.0.1", "A"))
	wait(1)

	// Partial line is held until its newline arrives.
	full := line(2, "10.0.0.1", "A")
	appendLine(full[:20])
	time.Sleep(50 * time.Millisecond)
	appendLine(full[20:])
	wait(2)

	// Rotate the way BIND does: rename and start a fresh file.
	os.Rename(path, path+".0")
	appendLine(line(3, "10.0.0.1", "A"))
	wait(3)

	cancel()
	<-done
	want := []string{"h1.test", "h2.test", "h3.test"}
	if fmt.Sprint(seen) != fmt.Sprint(want) {
		t.Errorf("seen %v, want %v (h0 existed before Follow and must be skipped)", seen, want)
	}
}
