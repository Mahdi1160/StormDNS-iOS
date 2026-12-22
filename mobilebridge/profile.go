package mobilebridge

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

const (
	uriPrefix      = "stormdns://"
	profileSchema  = "whitedns.profile"
	profileVersion = 1
	maxURIBytes    = 16 * 1024
)

type profile struct {
	Domain           string
	EncryptionKey    string
	EncryptionMethod int
}

// parseProfile decodes stormdns://<base64url JSON>. Its errors are fixed
// strings so that no part of the URI or key can reach a log.
func parseProfile(uri string) (profile, error) {
	uri = strings.TrimSpace(uri)
	if len(uri) > maxURIBytes {
		return profile{}, errors.New("profile: URI is too long")
	}
	encoded, ok := strings.CutPrefix(uri, uriPrefix)
	if !ok {
		return profile{}, errors.New("profile: URI must start with stormdns://")
	}

	encoding := base64.RawURLEncoding
	if strings.Contains(encoded, "=") {
		encoding = base64.URLEncoding // padding present, so it must be correct
	}
	data, err := encoding.DecodeString(encoded)
	if err != nil || len(data) == 0 {
		return profile{}, errors.New("profile: not valid Base64URL")
	}
	if !utf8.Valid(data) {
		return profile{}, errors.New("profile: not valid UTF-8")
	}

	var doc struct {
		Schema  string `json:"schema"`
		Version int    `json:"version"`
		Profile struct {
			Server struct {
				Domain string `json:"domain"`
				Key    string `json:"encryption_key"`
				Method *int   `json:"encryption_method"`
			} `json:"server"`
		} `json:"profile"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&doc); err != nil || decoder.More() {
		return profile{}, errors.New("profile: not a valid profile JSON document")
	}

	if doc.Schema != profileSchema {
		return profile{}, errors.New("profile: unsupported schema")
	}
	if doc.Version != profileVersion {
		return profile{}, errors.New("profile: unsupported version")
	}

	server := doc.Profile.Server
	domain := strings.TrimSuffix(strings.TrimSpace(server.Domain), ".")
	if !validDomain(domain) {
		return profile{}, errors.New("profile: missing or invalid server domain")
	}
	if strings.TrimSpace(server.Key) == "" {
		return profile{}, errors.New("profile: missing encryption key")
	}
	// Same range that internal/config and internal/security accept.
	if server.Method == nil || *server.Method < 0 || *server.Method > 5 {
		return profile{}, fmt.Errorf("profile: encryption method must be 0 to 5")
	}

	return profile{Domain: domain, EncryptionKey: server.Key, EncryptionMethod: *server.Method}, nil
}

func validDomain(domain string) bool {
	if domain == "" || len(domain) > 253 {
		return false
	}
	for _, label := range strings.Split(domain, ".") {
		if label == "" || len(label) > 63 {
			return false
		}
		for _, r := range label {
			switch {
			case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			default:
				return false
			}
		}
	}
	return true
}
