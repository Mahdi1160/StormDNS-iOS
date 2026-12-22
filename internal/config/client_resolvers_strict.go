// Strict resolver parsing for user-entered text. It reuses the syntax rules of
// LoadClientResolvers, but reports bad lines instead of skipping them.

package config

import (
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
)

const (
	// MaxStrictResolvers bounds the number of expanded endpoints.
	MaxStrictResolvers = 4096
	// MaxStrictResolverTextBytes bounds the input size.
	MaxStrictResolverTextBytes = 256 * 1024
	// A range may cover at most 2^12 addresses (IPv4 /20, IPv6 /116).
	maxStrictHostBits = 12
)

// ParseClientResolversText parses resolver lines and returns unique endpoints
// sorted by IP. Errors name the line number but never quote the line.
func ParseClientResolversText(text string) ([]ResolverAddress, error) {
	if len(text) > MaxStrictResolverTextBytes {
		return nil, fmt.Errorf("resolver input exceeds %d bytes", MaxStrictResolverTextBytes)
	}
	text = strings.TrimPrefix(text, "\ufeff")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")

	ports := make(map[string]int)
	var out []ResolverAddress
	var problems []error

	for index, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fail := func(reason string) {
			problems = append(problems, fmt.Errorf("resolver line %d: %s", index+1, reason))
		}
		if len(problems) >= 10 {
			break
		}

		target, port, err := parseResolverEntry(line)
		if err != nil {
			fail(err.Error())
			continue
		}

		var expanded []ResolverAddress
		if !target.isPrefix {
			expanded = []ResolverAddress{{IP: target.addr.String(), Port: port}}
		} else {
			// Checked from the prefix length directly: usableHostCount
			// reports 2 hosts for an IPv4 /1, which would expand 2^31.
			if target.prefix.Addr().Is4In6() {
				fail("IPv4-mapped ranges are not supported")
				continue
			}
			if target.prefix.Addr().BitLen()-target.prefix.Bits() > maxStrictHostBits {
				fail("range too large (use IPv4 /20 or longer, IPv6 /116 or longer)")
				continue
			}
			appendPrefixResolvers(&expanded, map[string]int{}, map[string]struct{}{}, target.prefix, port)
		}

		for _, endpoint := range expanded {
			if previous, ok := ports[endpoint.IP]; ok {
				if previous != endpoint.Port {
					// The client keys resolvers by IP and would silently drop one.
					fail("same IP address already listed with a different port")
					break
				}
				continue
			}
			if len(out) >= MaxStrictResolvers {
				return nil, fmt.Errorf("resolver line %d: more than %d resolvers in total", index+1, MaxStrictResolvers)
			}
			ports[endpoint.IP] = endpoint.Port
			out = append(out, endpoint)
		}
	}

	if len(problems) > 0 {
		return nil, errors.Join(problems...)
	}
	if len(out) == 0 {
		return nil, errors.New("no resolvers entered")
	}
	sort.Slice(out, func(i, j int) bool { return out[i].IP < out[j].IP })
	return out, nil
}

// FormatClientResolvers renders endpoints as "ip:port" lines.
func FormatClientResolvers(endpoints []ResolverAddress) string {
	var b strings.Builder
	for _, e := range endpoints {
		b.WriteString(net.JoinHostPort(e.IP, strconv.Itoa(e.Port)))
		b.WriteByte('\n')
	}
	return b.String()
}
