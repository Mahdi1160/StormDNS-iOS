package config

import (
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// Addresses below are from the documentation ranges (RFC 5737, RFC 3849).

func TestParseClientResolversTextSyntax(t *testing.T) {
	in := "\ufeff# comment\r\n\r\n192.0.2.1\r\n192.0.2.2:5353\r\n2001:db8::1\r\n[2001:db8::2]:5300\r\n198.51.100.0/30\r\n203.0.113.0/31:54\r\n192.0.2.1:53\r\n"
	got, err := ParseClientResolversText(in)
	if err != nil {
		t.Fatal(err)
	}
	want := "192.0.2.1:53\n192.0.2.2:5353\n198.51.100.1:53\n198.51.100.2:53\n" +
		"[2001:db8::1]:53\n[2001:db8::2]:5300\n203.0.113.0:54\n203.0.113.1:54\n"
	lines := strings.Split(strings.TrimSpace(FormatClientResolvers(got)), "\n")
	wantLines := strings.Split(strings.TrimSpace(want), "\n")
	if len(lines) != len(wantLines) {
		t.Fatalf("got %v", lines)
	}
	seen := map[string]bool{}
	for _, l := range lines {
		seen[l] = true
	}
	for _, l := range wantLines {
		if !seen[l] {
			t.Errorf("missing %s in %v", l, lines)
		}
	}
}

func TestParseClientResolversTextMatchesFileLoader(t *testing.T) {
	strict, err := ParseClientResolversText("192.0.2.9\n198.51.100.0/29:5353\n2001:db8::/126\n")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "client_resolvers.txt")
	if err := os.WriteFile(path, []byte(FormatClientResolvers(strict)), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, _, err := LoadClientResolvers(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(strict, loaded) {
		t.Fatalf("strict %v != loaded %v", strict, loaded)
	}
}

func TestParseClientResolversTextErrors(t *testing.T) {
	cases := map[string]string{
		"":                              "no resolvers",
		"# only a comment":              "no resolvers",
		"192.0.2.1\nnot-an-ip":          "resolver line 2",
		"192.0.2.1:0":                   "line 1: resolver port",
		"192.0.2.1:65536":               "resolver port",
		"192.0.2.0/33":                  "resolver line 1",
		"10.0.0.0/19":                   "range too large",
		"0.0.0.0/1":                     "range too large",
		"0.0.0.0/0":                     "range too large",
		"2001:db8::/64":                 "range too large",
		"192.0.2.1\n192.0.2.1:5353":     "line 2: same IP address",
		"10.0.0.0/20\n10.0.16.0/29":     "resolvers in total",
		"192.0.2.1 # trailing comment":  "resolver line 1",
		strings.Repeat("#", 256*1024+1): "exceeds",
	}
	for in, want := range cases {
		_, err := ParseClientResolversText(in)
		if err == nil || !strings.Contains(err.Error(), want) {
			label := in
			if len(label) > 40 {
				label = label[:40]
			}
			t.Errorf("%q: got %v, want %q", label, err, want)
		}
	}
}

func TestParseClientResolversTextErrorOmitsContent(t *testing.T) {
	_, err := ParseClientResolversText("secret-host.invalid")
	if err == nil || strings.Contains(err.Error(), "secret-host") {
		t.Fatalf("error leaks input: %v", err)
	}
}

// Documents an upstream quirk in the lenient loader that the strict parser
// works around: a /1 passes its size cap.
func TestUsableHostCountSlashOneQuirk(t *testing.T) {
	n, ok := usableHostCount(netip.MustParsePrefix("0.0.0.0/1"))
	if !ok || n != 2 {
		t.Fatalf("upstream behaviour changed: n=%d ok=%v", n, ok)
	}
}
