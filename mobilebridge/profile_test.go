package mobilebridge

import (
	"encoding/base64"
	"strings"
	"testing"
)

// Dummy values only.
const (
	testDomain = "v.example.test"
	testKey    = "dummy-test-key-not-a-secret"
)

func profileJSON(schema, version, domain, key, method string) string {
	return `{"schema":"` + schema + `","version":` + version + `,"profile":{"name":"Test","server":{"domain":"` +
		domain + `","encryption_key":"` + key + `","encryption_method":` + method + `}}}`
}

func uriFor(doc string) string {
	return "stormdns://" + base64.RawURLEncoding.EncodeToString([]byte(doc))
}

func validURI() string {
	return uriFor(profileJSON("whitedns.profile", "1", testDomain, testKey, "3"))
}

func TestParseProfileAccepts(t *testing.T) {
	doc := profileJSON("whitedns.profile", "1", testDomain+".", testKey, "3")
	for name, uri := range map[string]string{
		"unpadded":   uriFor(doc),
		"padded":     "stormdns://" + base64.URLEncoding.EncodeToString([]byte(doc+" ")),
		"whitespace": "  " + uriFor(doc) + "\n",
	} {
		p, err := parseProfile(uri)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if p.Domain != testDomain || p.EncryptionKey != testKey || p.EncryptionMethod != 3 {
			t.Fatalf("%s: wrong fields", name)
		}
	}
}

func TestParseProfileRejectsWithoutLeaking(t *testing.T) {
	ok := func(schema, version, domain, key, method string) string {
		return uriFor(profileJSON(schema, version, domain, key, method))
	}
	cases := map[string]string{
		"empty":          "",
		"scheme":         "https://example.test",
		"base64":         "stormdns://!!!!",
		"bad padding":    validURI() + "=====",
		"utf8":           "stormdns://" + base64.RawURLEncoding.EncodeToString([]byte{0xff, 0xfe}),
		"json":           uriFor("{" + testKey),
		"trailing":       uriFor(profileJSON("whitedns.profile", "1", testDomain, testKey, "3") + "{}"),
		"schema":         ok("other", "1", testDomain, testKey, "3"),
		"version":        ok("whitedns.profile", "2", testDomain, testKey, "3"),
		"domain":         ok("whitedns.profile", "1", "", testKey, "3"),
		"domain chars":   ok("whitedns.profile", "1", "bad domain", testKey, "3"),
		"key":            ok("whitedns.profile", "1", testDomain, "  ", "3"),
		"method range":   ok("whitedns.profile", "1", testDomain, testKey, "6"),
		"method missing": uriFor(`{"schema":"whitedns.profile","version":1,"profile":{"server":{"domain":"v.example.test","encryption_key":"` + testKey + `"}}}`),
	}
	for name, uri := range cases {
		_, err := parseProfile(uri)
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if strings.Contains(err.Error(), testKey) || (len(uri) > 20 && strings.Contains(err.Error(), uri[11:])) {
			t.Errorf("%s: error leaks input", name)
		}
	}
}
