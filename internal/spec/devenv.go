package spec

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// GenRef matches a reference to a generated value: ${gen.<name>}.
var GenRef = regexp.MustCompile(`\$\{gen\.([a-z0-9_]+)\}`)

// ExpandGen fills ${gen.<name>} references from gen; unknown names stay as written.
func ExpandGen(tmpl string, gen map[string]string) string {
	return GenRef.ReplaceAllStringFunc(tmpl, func(m string) string {
		if v, ok := gen[GenRef.FindStringSubmatch(m)[1]]; ok {
			return v
		}
		return m
	})
}

// Forward is one services.<n>.forward entry: 127.0.0.1:Local → <service>:Port.
type Forward struct{ Local, Port int }

// ParseForward parses "<local port>:<service port>".
func ParseForward(s string) (Forward, error) {
	a, b, ok := strings.Cut(s, ":")
	if !ok {
		return Forward{}, fmt.Errorf("%q: want <local port>:<service port>", s)
	}
	l, err1 := strconv.Atoi(a)
	p, err2 := strconv.Atoi(b)
	if err1 != nil || err2 != nil || l < 1 || l > 65535 || p < 1 || p > 65535 {
		return Forward{}, fmt.Errorf("%q: ports must be 1..65535", s)
	}
	return Forward{Local: l, Port: p}, nil
}
