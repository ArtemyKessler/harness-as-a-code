package mcpbridge

import (
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// RelayConfig describes a remote MCP server relayed at /mcp (import design §4.2).
type RelayConfig struct {
	Upstream  string            // https URL of the remote server
	Headers   map[string]string // added to every request; values may hold ${NAME} from Secrets
	Secrets   map[string]string
	Transport http.RoundTripper // nil: proxy from the environment, default TLS
}

var placeholderRe = regexp.MustCompile(`\$\{([^}]*)\}`)

// NewRelay returns the handler for /mcp and /healthz. Header values are expanded once, so a
// missing secret fails at start, never as an empty token. Redirects are passed back, not followed.
func NewRelay(cfg RelayConfig) (http.Handler, error) {
	up, err := url.Parse(cfg.Upstream)
	if err != nil || up.Host == "" {
		return nil, fmt.Errorf("relay upstream %q: not an absolute URL", cfg.Upstream)
	}
	headers := map[string]string{}
	var missing []string
	for k, v := range cfg.Headers {
		headers[http.CanonicalHeaderKey(k)] = placeholderRe.ReplaceAllStringFunc(v, func(m string) string {
			name := m[2 : len(m)-1]
			s, ok := cfg.Secrets[name]
			if !ok {
				missing = append(missing, name)
			}
			return s
		})
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return nil, fmt.Errorf("relay headers use secrets that are not provided: %s", strings.Join(slices.Compact(missing), ", "))
	}
	tr := cfg.Transport
	if tr == nil {
		t := http.DefaultTransport.(*http.Transport).Clone()
		t.Proxy = http.ProxyFromEnvironment
		tr = t
	}
	rp := &httputil.ReverseProxy{
		Transport:     tr,
		FlushInterval: -1,
		Rewrite: func(pr *httputil.ProxyRequest) {
			in := pr.In.URL
			pr.Out.URL.Scheme, pr.Out.URL.Host = up.Scheme, up.Host
			pr.Out.URL.Path = up.Path + strings.TrimPrefix(in.Path, "/mcp")
			pr.Out.URL.RawPath = ""
			q := up.RawQuery
			if in.RawQuery != "" {
				if q != "" {
					q += "&"
				}
				q += in.RawQuery
			}
			pr.Out.URL.RawQuery = q
			pr.Out.Host = up.Host
			for k, v := range headers {
				pr.Out.Header.Set(k, v)
			}
		},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.Handle("/mcp", rp)
	mux.Handle("/mcp/", confined(rp))
	return mux, nil
}

// confined refuses paths with dot segments, so the injected credential is used only under the upstream's path.
func confined(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, seg := range strings.Split(r.URL.Path, "/") {
			if seg == "." || seg == ".." {
				http.Error(w, "hac relay: path outside the MCP endpoint", http.StatusBadRequest)
				return
			}
		}
		h.ServeHTTP(w, r)
	})
}
