// Package querylog reads and follows BIND's query log (the "queries" logging
// category written with print-time yes).
package querylog

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Query struct {
	Time   time.Time `json:"time"`
	Client string    `json:"client"`
	Port   int       `json:"port"`
	Name   string    `json:"name"`
	Class  string    `json:"class"`
	Type   string    `json:"type"`
	Flags  string    `json:"flags"`
	Server string    `json:"server"`
}

// Recursive reports whether the client set the RD bit.
func (q Query) Recursive() bool { return strings.HasPrefix(q.Flags, "+") }

// TCP reports whether the query arrived over TCP.
func (q Query) TCP() bool { return strings.Contains(q.Flags, "T") }

func (q Query) selfTransfer() bool {
	if q.Type != "AXFR" && q.Type != "IXFR" {
		return false
	}
	ip := net.ParseIP(q.Client)
	return ip != nil && ip.IsLoopback()
}

// Example:
// 18-Dec-2026 21:20:00.123 client @0x7f8b1c00a000 10.10.20.5#53211 (example.com): query: example.com IN A +E(0)K (10.10.10.10)
var lineRE = regexp.MustCompile(
	`^(\d{2}-\w{3}-\d{4} \d{2}:\d{2}:\d{2}(?:\.\d+)?) ` +
		`(?:\S+: )*` + // optional print-category / print-severity prefixes
		`client (?:@0x[0-9a-fA-F]+ )?([0-9a-fA-F:.]+)#(\d+) ` +
		`\([^)]*\):(?: view [^:]+:)? ` +
		`query: (\S+) (\S+) (\S+) (\S+) \(([^)]+)\)`)

const timeLayout = "02-Jan-2006 15:04:05.000"

// Parse parses a single query log line.
func Parse(line string) (Query, bool) {
	m := lineRE.FindStringSubmatch(line)
	if m == nil {
		return Query{}, false
	}
	ts := m[1]
	if !strings.Contains(ts, ".") {
		ts += ".000"
	}
	t, err := time.ParseInLocation(timeLayout, ts, time.Local)
	if err != nil {
		return Query{}, false
	}
	port, _ := strconv.Atoi(m[3])
	return Query{
		Time:   t,
		Client: m[2],
		Port:   port,
		Name:   strings.TrimSuffix(m[4], "."),
		Class:  m[5],
		Type:   m[6],
		Flags:  m[7],
		Server: m[8],
	}, true
}

type Filter struct {
	Client string
	Name   string
	Type   string
}

// Match applies the filter. Zone transfers from loopback (the companion UI's
// own AXFRs) are hidden unless the filter asks for that type explicitly.
func (f Filter) Match(q Query) bool {
	if f.Type == "" && q.selfTransfer() {
		return false
	}
	if f.Client != "" && !strings.Contains(q.Client, f.Client) {
		return false
	}
	if f.Name != "" && !strings.Contains(strings.ToLower(q.Name), strings.ToLower(f.Name)) {
		return false
	}
	if f.Type != "" && !strings.EqualFold(q.Type, f.Type) {
		return false
	}
	return true
}

type Reader struct {
	Path string
}

// maxScan bounds how much of the log tail Recent reads. BIND rotates the
// log at 5 MB in this setup, so this covers most or all of the current file.
const maxScan = 4 << 20

// Check returns an error if the log cannot be opened for reading.
func (r Reader) Check() error {
	f, err := os.Open(r.Path)
	if err != nil {
		return err
	}
	return f.Close()
}

// Recent returns up to limit matching queries, newest first.
func (r Reader) Recent(f Filter, limit int) ([]Query, error) {
	file, err := os.Open(r.Path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	st, err := file.Stat()
	if err != nil {
		return nil, err
	}
	start := st.Size() - maxScan
	if start < 0 {
		start = 0
	}
	buf := make([]byte, st.Size()-start)
	if _, err := file.ReadAt(buf, start); err != nil && err != io.EOF {
		return nil, err
	}
	if start > 0 {
		if i := bytes.IndexByte(buf, '\n'); i >= 0 {
			buf = buf[i+1:]
		}
	}

	var out []Query
	for end := len(buf); end > 0 && len(out) < limit; {
		begin := bytes.LastIndexByte(buf[:end], '\n') + 1
		if q, ok := Parse(string(buf[begin:end])); ok && f.Match(q) {
			out = append(out, q)
		}
		end = begin - 1
	}
	return out, nil
}

// Follow calls fn for every query appended to the log after Follow starts,
// until ctx is cancelled. It survives log rotation and the file being
// temporarily missing.
func (r Reader) Follow(ctx context.Context, interval time.Duration, fn func(Query)) error {
	var (
		file    *os.File
		info    os.FileInfo
		offset  int64
		partial []byte
	)
	defer func() {
		if file != nil {
			file.Close()
		}
	}()

	open := func(fromEnd bool) {
		f, err := os.Open(r.Path)
		if err != nil {
			return
		}
		st, err := f.Stat()
		if err != nil {
			f.Close()
			return
		}
		file, info, partial = f, st, nil
		offset = 0
		if fromEnd {
			offset = st.Size()
		}
	}
	open(true)

	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}

		if file == nil {
			open(false)
			if file == nil {
				continue
			}
		}

		// Rotated (path now points at a new file) or truncated in place.
		if cur, err := os.Stat(r.Path); err == nil && (!os.SameFile(cur, info) || cur.Size() < offset) {
			file.Close()
			file = nil
			open(false)
			if file == nil {
				continue
			}
		}

		if _, err := file.Seek(offset, io.SeekStart); err != nil {
			continue
		}
		br := bufio.NewReader(file)
		for {
			chunk, err := br.ReadBytes('\n')
			offset += int64(len(chunk))
			if err != nil {
				partial = append(partial, chunk...)
				break
			}
			line := chunk
			if len(partial) > 0 {
				line = append(partial, chunk...)
				partial = nil
			}
			if q, ok := Parse(strings.TrimRight(string(line), "\r\n")); ok {
				fn(q)
			}
		}
	}
}
