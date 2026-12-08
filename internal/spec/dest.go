package spec

import (
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/publicsuffix"
)

// Dest is one egress destination of a sandbox component (spec §7.2).
type Dest struct {
	Host string // lower case; "*.example.com" allowed (leftmost label only)
	Port int
	TCP  bool // true when the port was written explicitly ("db.internal:5432")
}

var labelRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)

// ParseDest parses an entry of network.egress, network.registries or mcp.<n>.network.
// "host" means HTTPS (CONNECT to port 443); "host:port" is also reachable as plain TCP.
func ParseDest(s string) (Dest, error) {
	bad := func(why string) (Dest, error) { return Dest{}, fmt.Errorf("%q: %s", s, why) }
	if s == "" {
		return bad("empty destination")
	}
	if strings.Contains(s, "://") || strings.ContainsAny(s, "/?#@ ") {
		return bad("write a host or host:port, without scheme or path")
	}
	host, port, tcp := s, 443, false
	if i := strings.LastIndexByte(s, ':'); i >= 0 {
		p, err := strconv.Atoi(s[i+1:])
		if err != nil || p < 1 || p > 65535 {
			return bad("port must be 1..65535")
		}
		host, port, tcp = s[:i], p, true
	}
	host = strings.ToLower(host)
	if net.ParseIP(host) != nil {
		return bad("IP addresses are not supported; use a host name")
	}
	labels := strings.Split(host, ".")
	for i, l := range labels {
		if l == "*" && i == 0 && len(labels) > 1 {
			if tcp {
				return bad("wildcard hosts cannot have a port")
			}
			continue
		}
		if !labelRe.MatchString(l) {
			return bad("invalid host name")
		}
	}
	if base, ok := strings.CutPrefix(host, "*."); ok && publicSuffix(base) {
		return bad(fmt.Sprintf("a wildcard over %s matches every domain registered under it; name the domain (*.example.%s)", base, base))
	}
	return Dest{Host: host, Port: port, TCP: tcp}, nil
}

// publicSuffix reports whether a host is a top-level domain or an entry of the Public Suffix
// List (co.uk, github.io, ngrok.io …), under which anyone can register a domain.
func publicSuffix(host string) bool {
	if !strings.Contains(host, ".") {
		return true
	}
	ps, _ := publicsuffix.PublicSuffix(host)
	return ps == host
}

var serviceRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`)

// MCPServiceName checks that an MCP name is a lower-case DNS label (used as service mcp-<name>).
func MCPServiceName(name string) (string, error) {
	if !serviceRe.MatchString(name) {
		return "", fmt.Errorf("MCP name %q must be a lower-case DNS label ([a-z0-9-], up to 40 characters)", name)
	}
	return name, nil
}
