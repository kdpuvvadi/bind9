// Package bindconf extracts zone declarations from named.conf, following
// include statements. It is not a full named.conf parser; it only understands
// enough grammar (statements, blocks, strings, comments) to find zones.
package bindconf

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type Zone struct {
	Name     string `json:"name"`
	Class    string `json:"class"`
	Type     string `json:"type"`
	File     string `json:"file"`
	Path     string `json:"-"`
	Dynamic  bool   `json:"dynamic"`
	Declared string `json:"declared_in"`
}

// statement is a parsed named.conf statement: leading words plus an optional
// block of nested statements.
type statement struct {
	words []string
	block []statement
}

// Load parses the named.conf at path and returns every zone it declares,
// including zones from included files.
//
// Paths inside the config are usually absolute container paths such as
// /etc/bind/x.zone. When such a path does not exist (e.g. running outside the
// container), it is resolved relative to the directory of the root config.
func Load(path string) ([]Zone, error) {
	l := &loader{root: filepath.Dir(path), seen: map[string]bool{}}
	if err := l.load(path); err != nil {
		return nil, err
	}
	return l.zones, nil
}

type loader struct {
	root  string
	seen  map[string]bool
	zones []Zone
}

func (l *loader) resolve(p string) string {
	if _, err := os.Stat(p); err == nil {
		return p
	}
	if filepath.IsAbs(p) {
		if alt := filepath.Join(l.root, filepath.Base(p)); fileExists(alt) {
			return alt
		}
		return p
	}
	return filepath.Join(l.root, p)
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func (l *loader) load(path string) error {
	if l.seen[path] {
		return nil
	}
	l.seen[path] = true

	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	stmts, err := parse(string(data))
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	for _, st := range stmts {
		if len(st.words) == 0 {
			continue
		}
		switch strings.ToLower(st.words[0]) {
		case "include":
			if len(st.words) < 2 {
				continue
			}
			if err := l.load(l.resolve(st.words[1])); err != nil {
				return err
			}
		case "zone":
			if z, ok := l.zone(st, path); ok {
				l.zones = append(l.zones, z)
			}
		case "view":
			for _, inner := range st.block {
				if len(inner.words) > 0 && strings.EqualFold(inner.words[0], "zone") {
					if z, ok := l.zone(inner, path); ok {
						l.zones = append(l.zones, z)
					}
				}
			}
		}
	}
	return nil
}

func (l *loader) zone(st statement, declared string) (Zone, bool) {
	if len(st.words) < 2 {
		return Zone{}, false
	}
	z := Zone{
		Name:     strings.TrimSuffix(st.words[1], "."),
		Class:    "IN",
		Declared: filepath.Base(declared),
	}
	if len(st.words) > 2 {
		z.Class = strings.ToUpper(st.words[2])
	}
	for _, opt := range st.block {
		if len(opt.words) == 0 {
			continue
		}
		switch strings.ToLower(opt.words[0]) {
		case "type":
			if len(opt.words) > 1 {
				z.Type = strings.ToLower(opt.words[1])
			}
		case "file":
			if len(opt.words) > 1 {
				z.File = opt.words[1]
				z.Path = l.resolve(opt.words[1])
			}
		case "update-policy", "allow-update":
			z.Dynamic = true
		}
	}
	return z, true
}

// parse turns named.conf source into a list of statements.
func parse(src string) ([]statement, error) {
	toks, err := tokenize(src)
	if err != nil {
		return nil, err
	}
	p := &parser{toks: toks}
	stmts, err := p.statements(false)
	if err != nil {
		return nil, err
	}
	return stmts, nil
}

type parser struct {
	toks []string
	pos  int
}

func (p *parser) statements(nested bool) ([]statement, error) {
	var out []statement
	var cur statement
	for p.pos < len(p.toks) {
		t := p.toks[p.pos]
		p.pos++
		switch t {
		case "{":
			block, err := p.statements(true)
			if err != nil {
				return nil, err
			}
			cur.block = append(cur.block, block...)
		case "}":
			if !nested {
				return nil, fmt.Errorf("unexpected '}'")
			}
			if len(cur.words) > 0 || cur.block != nil {
				out = append(out, cur)
			}
			return out, nil
		case ";":
			if len(cur.words) > 0 || cur.block != nil {
				out = append(out, cur)
			}
			cur = statement{}
		default:
			cur.words = append(cur.words, t)
		}
	}
	if nested {
		return nil, fmt.Errorf("unterminated block")
	}
	if len(cur.words) > 0 || cur.block != nil {
		out = append(out, cur)
	}
	return out, nil
}

// tokenize splits named.conf source into words, quoted strings (unquoted),
// and the punctuation tokens "{", "}" and ";". Comments are dropped.
func tokenize(src string) ([]string, error) {
	var toks []string
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			i++
		case c == '#' || (c == '/' && i+1 < len(src) && src[i+1] == '/'):
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			end := strings.Index(src[i+2:], "*/")
			if end < 0 {
				return nil, fmt.Errorf("unterminated comment")
			}
			i += end + 4
		case c == '{' || c == '}' || c == ';':
			toks = append(toks, string(c))
			i++
		case c == '"':
			end := strings.IndexByte(src[i+1:], '"')
			if end < 0 {
				return nil, fmt.Errorf("unterminated string")
			}
			toks = append(toks, src[i+1:i+1+end])
			i += end + 2
		default:
			j := i
			for j < len(src) && !strings.ContainsRune(" \t\r\n{};\"", rune(src[j])) {
				j++
			}
			toks = append(toks, src[i:j])
			i = j
		}
	}
	return toks, nil
}
