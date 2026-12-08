package incontainer

import (
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
)

// ForwardsEnv lists the agent's and exec's local port forwards to sandbox services:
// "<local>=<service>:<port>,..." (dev services design §4.1).
const ForwardsEnv = "HAC_FORWARDS"

// ForwardRule serves 127.0.0.1:Local by connecting to Target.
type ForwardRule struct {
	Local  int
	Target string // host:port
}

// ParseForwards parses the value of ForwardsEnv; empty means none.
func ParseForwards(v string) ([]ForwardRule, error) {
	var out []ForwardRule
	if strings.TrimSpace(v) == "" {
		return out, nil
	}
	for _, item := range strings.Split(v, ",") {
		l, target, ok := strings.Cut(item, "=")
		port, err := strconv.Atoi(l)
		if !ok || err != nil || port < 1 || port > 65535 {
			return nil, fmt.Errorf("%s: %q: want <local port>=<host>:<port>", ForwardsEnv, item)
		}
		if _, _, err := net.SplitHostPort(target); err != nil {
			return nil, fmt.Errorf("%s: %q: %v", ForwardsEnv, item, err)
		}
		out = append(out, ForwardRule{Local: port, Target: target})
	}
	return out, nil
}

// StartForwards listens on 127.0.0.1 for every rule and copies each connection to its target
// until ctx ends. A target that cannot be reached closes that connection only.
func StartForwards(ctx context.Context, rules []ForwardRule, logw io.Writer) error {
	var ls []net.Listener
	for _, r := range rules {
		l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(r.Local))
		if err != nil {
			for _, x := range ls {
				x.Close()
			}
			return fmt.Errorf("forward %d: %w", r.Local, err)
		}
		ls = append(ls, l)
	}
	for i, l := range ls {
		go func() { <-ctx.Done(); l.Close() }()
		go serveForward(l, rules[i].Target, logw)
	}
	return nil
}

func serveForward(l net.Listener, target string, logw io.Writer) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			u, err := net.Dial("tcp", target)
			if err != nil {
				fmt.Fprintf(logw, "hac forward %s: %v\n", target, err)
				return
			}
			defer u.Close()
			var wg sync.WaitGroup
			wg.Add(2)
			go func() { defer wg.Done(); io.Copy(u, c); closeWrite(u) }()
			go func() { defer wg.Done(); io.Copy(c, u); closeWrite(c) }()
			wg.Wait()
		}()
	}
}

func closeWrite(c net.Conn) {
	if tc, ok := c.(*net.TCPConn); ok {
		tc.CloseWrite()
	}
}
