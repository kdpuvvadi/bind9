package bindconf

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseComments(t *testing.T) {
	src := `
// line comment
# hash comment
/* block
   comment */
zone "example.com" IN {
  type primary; // trailing
  file "/etc/bind/example.zone";
  allow-update { key "k"; };
};
`
	stmts, err := parse(src)
	if err != nil {
		t.Fatal(err)
	}
	if len(stmts) != 1 {
		t.Fatalf("got %d statements, want 1", len(stmts))
	}
	l := &loader{root: t.TempDir()}
	z, ok := l.zone(stmts[0], "named.conf")
	if !ok {
		t.Fatal("zone not parsed")
	}
	if z.Name != "example.com" || z.Type != "primary" || z.File != "/etc/bind/example.zone" || !z.Dynamic {
		t.Fatalf("unexpected zone: %+v", z)
	}
}

func TestParseErrors(t *testing.T) {
	for _, src := range []string{`zone "x" {`, `}`, `"unterminated`, `/* open`} {
		if _, err := parse(src); err == nil {
			t.Errorf("parse(%q): expected error", src)
		}
	}
}

func TestLoadIncludeRemap(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "named.conf"), `
options { directory "/var/cache/bind"; };
zone "a.test" { type master; file "/etc/bind/a.zone"; };
include "/etc/bind/extra.conf";
`)
	write(t, filepath.Join(dir, "extra.conf"), `zone "1.10.in-addr.arpa" { type master; file "/etc/bind/rev"; };`)
	write(t, filepath.Join(dir, "a.zone"), "")

	zones, err := Load(filepath.Join(dir, "named.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if len(zones) != 2 {
		t.Fatalf("got %d zones, want 2", len(zones))
	}
	if zones[0].Path != filepath.Join(dir, "a.zone") {
		t.Errorf("a.zone path not remapped: %s", zones[0].Path)
	}
	if zones[1].Name != "1.10.in-addr.arpa" || zones[1].Declared != "extra.conf" {
		t.Errorf("unexpected included zone: %+v", zones[1])
	}
}

func TestLoadRepoConfig(t *testing.T) {
	path := "../../../config/named.conf"
	if _, err := os.Stat("../../../config/named.conf.reverse"); err != nil {
		t.Skip("reverse zones not generated; run generate_ptr.py")
	}
	zones, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(zones) < 10 {
		t.Fatalf("got %d zones, expected the repo's forward and reverse zones", len(zones))
	}
	var reverse int
	for _, z := range zones {
		if z.File == "" || !fileExists(z.Path) {
			t.Errorf("zone %s: file %q not resolved (%s)", z.Name, z.File, z.Path)
		}
		if filepath.Ext(z.Name) == ".arpa" {
			reverse++
		}
	}
	if reverse == 0 {
		t.Error("no reverse zones loaded from include")
	}
}

func write(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}
