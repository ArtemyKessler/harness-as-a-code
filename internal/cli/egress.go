package cli

import (
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/ArtemyKessler/harness-as-a-code/internal/audit"
	"github.com/ArtemyKessler/harness-as-a-code/internal/mcpcatalog"
	"github.com/ArtemyKessler/harness-as-a-code/internal/spec"
)

// Suggestion is one host the proxy denied, and where in harness.yaml it would be allowed.
type Suggestion struct {
	Target string // "mcp.<name>.network" | "network.egress"
	Host   string // "host" for 443, else "host:port"
	Known  string // catalog key when the catalog lists the host for that server
	File   string // the layer that declares the target: harness.yaml or harness.local.yaml
}

// suggestEgress turns proxy denials into suggestions, in a stable order. Denials of services
// the declaration no longer has become notes.
func suggestEgress(lines []logLine, r *spec.Resolved) ([]Suggestion, []string) {
	e := r.Effective
	svcs := map[string]string{"agent": "network.egress"}
	names := map[string]string{}
	for n := range e.MCP {
		if s, err := spec.MCPServiceName(n); err == nil {
			svcs["mcp-"+s] = "mcp." + n + ".network"
			names["mcp-"+s] = n
		}
	}
	seen := map[string]bool{}
	var out []Suggestion
	var notes []string
	for _, l := range lines {
		a := l.e.Attributes
		if a["hac.event"] != audit.ProxyDenied {
			continue
		}
		svc, _ := a["hac.service"].(string)
		host := denialHost(fmt.Sprint(a["hac.authority"]))
		if host == "" {
			continue
		}
		target, ok := svcs[svc]
		if !ok {
			if n := "unknown service " + svc + " (" + host + "): not in harness.yaml any more"; !seen[n] {
				seen[n] = true
				notes = append(notes, n)
			}
			continue
		}
		if seen[target+" "+host] {
			continue
		}
		seen[target+" "+host] = true
		s := Suggestion{Target: target, Host: host, File: "harness.yaml"}
		if n := names[svc]; n != "" {
			if r.Origin["mcp."+n] == spec.LayerLocal {
				s.File = "harness.local.yaml"
			}
			if c, ok := mcpcatalog.ForMCP(e.MCP[n]); ok && slices.Contains(c.Hosts, host) {
				s.Known = c.Key
			}
		}
		out = append(out, s)
	}
	slices.SortFunc(out, func(x, y Suggestion) int {
		if c := strings.Compare(x.Target, y.Target); c != 0 {
			return c
		}
		return strings.Compare(x.Host, y.Host)
	})
	return out, notes
}

// denialHost is the egress entry for a denied authority; "" when it is not a valid one.
func denialHost(authority string) string {
	host, port, err := net.SplitHostPort(authority)
	if err != nil {
		host, port = authority, "443"
	}
	entry := host
	if port != "443" {
		entry = host + ":" + port
	}
	if _, err := spec.ParseDest(entry); err != nil {
		return ""
	}
	return entry
}

// applySuggestions adds the hosts to harness.yaml through its YAML nodes, keeping comments.
// Hosts already listed are skipped, so applying twice changes nothing.
func applySuggestions(doc []byte, sugs []Suggestion) ([]byte, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(doc, &root); err != nil {
		return nil, err
	}
	if len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode {
		return nil, fmt.Errorf("harness.yaml is not a mapping")
	}
	top := root.Content[0]
	for _, s := range sugs {
		var seq *yaml.Node
		if s.Target == "network.egress" {
			seq = seqAt(mapAt(top, "network"), "egress")
		} else {
			name := strings.TrimSuffix(strings.TrimPrefix(s.Target, "mcp."), ".network")
			mcp := mapAt(top, "mcp")
			if child(mcp, name) == nil {
				continue // the server is gone
			}
			seq = seqAt(mapAt(mcp, name), "network")
		}
		present := false
		for _, n := range seq.Content {
			if n.Value == s.Host {
				present = true
			}
		}
		if !present {
			seq.Content = append(seq.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: s.Host})
		}
	}
	var b strings.Builder
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := enc.Encode(&root); err != nil {
		return nil, err
	}
	return []byte(b.String()), nil
}

func child(m *yaml.Node, key string) *yaml.Node {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

func mapAt(m *yaml.Node, key string) *yaml.Node {
	if c := child(m, key); c != nil {
		if c.Kind != yaml.MappingNode { // e.g. "mcp:" with no value
			c.Kind, c.Tag, c.Value, c.Style = yaml.MappingNode, "!!map", "", 0
		}
		return c
	}
	n := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: key}, n)
	return n
}

func seqAt(m *yaml.Node, key string) *yaml.Node {
	if c := child(m, key); c != nil {
		if c.Kind != yaml.SequenceNode {
			c.Kind, c.Tag, c.Value, c.Style = yaml.SequenceNode, "!!seq", "", yaml.FlowStyle
		}
		return c
	}
	n := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: m.Style & yaml.FlowStyle}
	m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: key}, n)
	return n
}

func addEgress(root *cobra.Command, dir *string, d Deps, stdout, stderr io.Writer) {
	group := &cobra.Command{Use: "egress", Short: "Network access of the sandbox"}
	var since string
	var write bool
	suggest := &cobra.Command{
		Use:   "suggest",
		Short: "Suggest egress from the hosts the proxy denied",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			from, err := parseSince(since, d.now())
			if err != nil {
				return err
			}
			r, _, _, err := resolve(*dir)
			if err != nil {
				return err
			}
			lines, malformed, err := readJournal(*dir, from)
			if err != nil {
				return err
			}
			sugs, notes := suggestEgress(lines, r)
			for _, n := range notes {
				fmt.Fprintln(stderr, "note:", n)
			}
			if malformed > 0 {
				fmt.Fprintf(stderr, "%d malformed lines skipped\n", malformed)
			}
			if len(sugs) == 0 {
				fmt.Fprintln(stdout, "no denied hosts")
				return nil
			}
			for _, s := range sugs {
				line := s.Target + ": " + s.Host
				switch {
				case s.Known != "":
					line += " (catalog: " + s.Known + ")"
				case s.Target == "network.egress":
					line += " (widens the agent's egress)"
				}
				fmt.Fprintln(stdout, line)
			}
			if write {
				for _, file := range []string{"harness.yaml", "harness.local.yaml"} {
					var mine []Suggestion
					for _, s := range sugs {
						if s.File == file {
							mine = append(mine, s)
						}
					}
					if len(mine) == 0 {
						continue
					}
					p := filepath.Join(*dir, file)
					b, err := os.ReadFile(p)
					if err != nil {
						return err
					}
					out, err := applySuggestions(b, mine)
					if err != nil {
						return err
					}
					if err := writeAtomic(p, out); err != nil {
						return err
					}
					fmt.Fprintln(stdout, file+" updated")
				}
			}
			fmt.Fprintln(stdout, "review the change, then commit it; hac never opens egress by itself")
			return nil
		},
	}
	suggest.Flags().StringVar(&since, "since", "", "only denials after a duration ago (2h) or an RFC 3339 time")
	suggest.Flags().BoolVar(&write, "write", false, "add the hosts to harness.yaml")
	group.AddCommand(suggest)
	root.AddCommand(group)
}
