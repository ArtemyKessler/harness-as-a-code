package spec

import "testing"

func TestParseDest(t *testing.T) {
	ok := map[string]Dest{
		"api.github.com":   {Host: "api.github.com", Port: 443},
		"API.GitHub.com":   {Host: "api.github.com", Port: 443},
		"db.internal:5432": {Host: "db.internal", Port: 5432, TCP: true},
		"*.example.com":    {Host: "*.example.com", Port: 443},
		"localhost-db:1":   {Host: "localhost-db", Port: 1, TCP: true},
		"*.foo.github.io":  {Host: "*.foo.github.io", Port: 443},
		"*.corp.internal":  {Host: "*.corp.internal", Port: 443},
	}
	for in, want := range ok {
		got, err := ParseDest(in)
		if err != nil || got != want {
			t.Errorf("ParseDest(%q) = %+v, %v; want %+v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "https://x.com", "x.com/path", "x.com:0", "x.com:65536", "x.com:abc",
		"10.0.0.1", "10.0.0.1:5432", "*.x.com:5432", "a.*.com", "*", "x..com", "-x.com", "x.com:",
		// wildcards over a public suffix match every domain anyone can register there
		"*.com", "*.co.uk", "*.io", "*.github.io", "*.ngrok.io", "*.internal"} {
		if _, err := ParseDest(in); err == nil {
			t.Errorf("ParseDest(%q): want error", in)
		}
	}
}

func TestMCPServiceName(t *testing.T) {
	for in, want := range map[string]string{"github": "github", "pg-mcp": "pg-mcp", "a1": "a1"} {
		if got, err := MCPServiceName(in); err != nil || got != want {
			t.Errorf("MCPServiceName(%q) = %q, %v", in, got, err)
		}
	}
	for _, in := range []string{"GitHub", "", "-x", "x-", "a_b", "a.b", "abcdefghijabcdefghijabcdefghijabcdefghijX"} {
		if _, err := MCPServiceName(in); err == nil {
			t.Errorf("MCPServiceName(%q): want error", in)
		}
	}
}
