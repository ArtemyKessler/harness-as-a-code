// Package incontainer holds the hac commands that run inside sandbox containers.
package incontainer

import (
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"
)

// Probe checks an http:// URL (2xx) or a tcp://host:port endpoint within 2 seconds.
func Probe(target string) error {
	switch {
	case strings.HasPrefix(target, "http://"):
		c := http.Client{Timeout: 2 * time.Second}
		resp, err := c.Get(target)
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode/100 != 2 {
			return fmt.Errorf("%s: status %d", target, resp.StatusCode)
		}
		return nil
	case strings.HasPrefix(target, "tcp://"):
		conn, err := net.DialTimeout("tcp", strings.TrimPrefix(target, "tcp://"), 2*time.Second)
		if err != nil {
			return err
		}
		return conn.Close()
	}
	return fmt.Errorf("probe target must start with http:// or tcp://")
}
