package sandbox

import (
	"fmt"

	"gopkg.in/yaml.v3"
)

type m = map[string]any

const (
	ProxyPort    = 3128
	mitmPort     = 8443
	typeHCM      = "type.googleapis.com/envoy.extensions.filters.network.http_connection_manager.v3.HttpConnectionManager"
	typeTCP      = "type.googleapis.com/envoy.extensions.filters.network.tcp_proxy.v3.TcpProxy"
	typeRouter   = "type.googleapis.com/envoy.extensions.filters.http.router.v3.Router"
	typeDFPHTTP  = "type.googleapis.com/envoy.extensions.filters.http.dynamic_forward_proxy.v3.FilterConfig"
	typeDFPClust = "type.googleapis.com/envoy.extensions.clusters.dynamic_forward_proxy.v3.ClusterConfig"
	typeStdout   = "type.googleapis.com/envoy.extensions.access_loggers.stream.v3.StdoutAccessLog"
	typeFileLog  = "type.googleapis.com/envoy.extensions.access_loggers.file.v3.FileAccessLog"
)

// ProxyLogDir is where every Envoy writes its JSON access log (bind of <repo>/.hac/logs/proxy).
const ProxyLogDir = "/var/log/hac"

// RequestHint ends every egress denial: the agent learns how to ask for access.
const RequestHint = "to request access, call the harness MCP tool request_change\n"

// accessLog logs to stdout and to <ProxyLogDir>/<container>.jsonl, read by hac logs.
func accessLog(svc, container string) []any {
	format := m{"json_format": m{
		"service": svc, "authority": "%REQ(:AUTHORITY):256%", "method": "%REQ(:METHOD)%",
		"upstream": "%UPSTREAM_HOST%", "code": "%RESPONSE_CODE%", "flags": "%RESPONSE_FLAGS%",
		"start_time": "%START_TIME%",
	}}
	return []any{
		m{"name": "envoy.access_loggers.stdout", "typed_config": m{"@type": typeStdout, "log_format": format}},
		m{"name": "envoy.access_loggers.file", "typed_config": m{"@type": typeFileLog,
			"path": ProxyLogDir + "/" + container + ".jsonl", "log_format": format}},
	}
}

func dnsCache() m { return m{"name": "egress", "dns_lookup_family": "V4_ONLY"} }

func connectRoute(cluster string) m {
	return m{"match": m{"connect_matcher": m{}}, "route": m{"cluster": cluster,
		"upgrade_configs": []any{m{"upgrade_type": "CONNECT", "connect_config": m{}}}}}
}

func deny(body string) m {
	return m{"status": 403, "body": m{"inline_string": body}}
}

func addr(host string, port int) m {
	return m{"socket_address": m{"address": host, "port_value": port}}
}

func strictDNS(name, host string, port int) m {
	return m{"name": name, "type": "STRICT_DNS", "dns_lookup_family": "V4_ONLY", "connect_timeout": "5s",
		"load_assignment": m{"cluster_name": name, "endpoints": []any{m{"lb_endpoints": []any{
			m{"endpoint": m{"address": addr(host, port)}}}}}}}
}

func tcpListener(name string, port int, cluster, svc, container string) m {
	return m{"name": name, "address": addr("0.0.0.0", port), "filter_chains": []any{m{"filters": []any{
		m{"name": "envoy.filters.network.tcp_proxy", "typed_config": m{
			"@type": typeTCP, "stat_prefix": name, "cluster": cluster, "access_log": accessLog(svc, container)}}}}}}
}

// Envoy renders the egress proxy bootstrap for one component (spec §7.2).
// CONNECT on :3128 is allowed only to the allowlist; registries go to the read-only
// interception listener; every host:port is also a plain TCP listener on its port.
func Envoy(c Component) []byte {
	// Plain (non-CONNECT) proxy requests are refused everywhere: egress is TLS or TCP only.
	plain := m{"match": m{"prefix": "/"}, "direct_response": deny("hac: plain HTTP through the egress proxy is not allowed\n")}
	var vhosts []any
	for i, d := range c.Egress {
		vhosts = append(vhosts, m{"name": fmt.Sprintf("allow-%d", i),
			"domains": []any{fmt.Sprintf("%s:%d", d.Host, d.Port)}, "routes": []any{connectRoute("dfp"), plain}})
	}
	for i, h := range c.Registries {
		vhosts = append(vhosts, m{"name": fmt.Sprintf("registry-%d", i),
			"domains": []any{h + ":443"}, "routes": []any{connectRoute("registry-mitm"), plain}})
	}
	vhosts = append(vhosts, m{"name": "deny", "domains": []any{"*"}, "routes": []any{
		m{"match": m{"connect_matcher": m{}}, "direct_response": deny("hac: not in the egress allowlist\n")}, plain,
	}})
	// The denial names the destination and the component (direct_response bodies are static).
	notAllowed := m{"filter": m{"and_filter": m{"filters": []any{
		m{"status_code_filter": m{"comparison": m{"op": "EQ", "value": m{"default_value": 403, "runtime_key": "hac_deny"}}}},
		m{"header_filter": m{"header": m{"name": ":method", "string_match": m{"exact": "CONNECT"}}}}}}},
		"body_format_override": m{"text_format": "hac: %REQ(:AUTHORITY):256% is not in the egress allowlist of " + c.Service + "\n" + RequestHint}}
	hcm := m{"@type": typeHCM, "stat_prefix": "connect", "access_log": accessLog(c.Service, "egress-"+c.Service),
		"local_reply_config": m{"mappers": []any{notAllowed}},
		"route_config":       m{"name": "egress", "virtual_hosts": vhosts},
		"upgrade_configs":    []any{m{"upgrade_type": "CONNECT"}},
		"http_filters": []any{
			m{"name": "envoy.filters.http.dynamic_forward_proxy", "typed_config": m{"@type": typeDFPHTTP, "dns_cache_config": dnsCache()}},
			m{"name": "envoy.filters.http.router", "typed_config": m{"@type": typeRouter}},
		}}
	listeners := []any{m{"name": "connect", "address": addr("0.0.0.0", ProxyPort),
		"filter_chains": []any{m{"filters": []any{m{"name": "envoy.filters.network.http_connection_manager", "typed_config": hcm}}}}}}
	clusters := []any{m{"name": "dfp", "lb_policy": "CLUSTER_PROVIDED", "connect_timeout": "5s",
		"cluster_type": m{"name": "envoy.clusters.dynamic_forward_proxy", "typed_config": m{"@type": typeDFPClust, "dns_cache_config": dnsCache()}}}}
	for _, d := range c.TCP() {
		name := fmt.Sprintf("tcp-%s-%d", d.Host, d.Port)
		listeners = append(listeners, tcpListener(name, d.Port, name, c.Service, "egress-"+c.Service))
		clusters = append(clusters, strictDNS(name, d.Host, d.Port))
	}
	if len(c.Registries) > 0 {
		clusters = append(clusters, strictDNS("registry-mitm", "127.0.0.1", mitmPort))
		l, cs := registryMITM(c)
		listeners = append(listeners, l)
		clusters = append(clusters, cs...)
	}
	return marshal(m{"static_resources": m{"listeners": listeners, "clusters": clusters}})
}

// EnvoyRelay renders the relay that owns the DNS aliases of TCP destinations and forwards
// each port to egress-<service>. Nil when the component has no TCP destinations.
func EnvoyRelay(c Component) []byte {
	tcp := c.TCP()
	if len(tcp) == 0 {
		return nil
	}
	var listeners, clusters []any
	for _, d := range tcp {
		name := fmt.Sprintf("relay-%d", d.Port)
		listeners = append(listeners, tcpListener(name, d.Port, name, c.Service, "tcp-"+c.Service))
		clusters = append(clusters, strictDNS(name, "egress-"+c.Service, d.Port))
	}
	return marshal(m{"static_resources": m{"listeners": listeners, "clusters": clusters}})
}

// SSHRelayService publishes the agent's sshd on the host: Docker publishes no ports for a
// container that is only on internal networks, and the agent is.
const SSHRelayService = "ssh-relay"

// SSHRelay is the relay's Envoy config: TCP 2222 → agent:2222 over agent-egress.
func SSHRelay() []byte {
	return marshal(m{"static_resources": m{
		"listeners": []any{tcpListener("ssh", 2222, "agent-ssh", SSHRelayService, SSHRelayService)},
		"clusters":  []any{strictDNS("agent-ssh", "agent", 2222)},
	}})
}

// PKIDir is where egress-agent finds the registry leaf certificates.
const PKIDir = "/etc/envoy/pki"

// registryMITM terminates TLS for each registry host with its sandbox leaf and lets
// only GET and HEAD through to the real registry (spec §7.2, Q6).
func registryMITM(c Component) (m, []any) {
	var chains, clusters []any
	for _, h := range c.Registries {
		up := "upstream-" + h
		routes := []any{
			m{"match": m{"prefix": "/", "headers": []any{m{"name": ":method",
				"string_match": m{"safe_regex": m{"regex": "GET|HEAD"}}}}}, "route": m{"cluster": up, "timeout": "300s"}},
			m{"match": m{"prefix": "/"}, "direct_response": deny("hac: registry " + h + " is read-only in the sandbox (only GET and HEAD)\n" + RequestHint)},
		}
		hcm := m{"@type": typeHCM, "stat_prefix": "registry", "access_log": accessLog(c.Service, "egress-"+c.Service),
			"route_config": m{"name": "registry", "virtual_hosts": []any{m{"name": h, "domains": []any{"*"}, "routes": routes}}},
			"http_filters": []any{m{"name": "envoy.filters.http.router", "typed_config": m{"@type": typeRouter}}}}
		chains = append(chains, m{
			"filter_chain_match": m{"server_names": []any{h}},
			"transport_socket": m{"name": "envoy.transport_sockets.tls", "typed_config": m{
				"@type": "type.googleapis.com/envoy.extensions.transport_sockets.tls.v3.DownstreamTlsContext",
				"common_tls_context": m{"tls_certificates": []any{m{
					"certificate_chain": m{"filename": PKIDir + "/" + h + ".crt"},
					"private_key":       m{"filename": PKIDir + "/" + h + ".key"}}}}}},
			"filters": []any{m{"name": "envoy.filters.network.http_connection_manager", "typed_config": hcm}},
		})
		cl := strictDNS(up, h, 443)
		cl["type"] = "LOGICAL_DNS"
		cl["transport_socket"] = m{"name": "envoy.transport_sockets.tls", "typed_config": m{
			"@type": "type.googleapis.com/envoy.extensions.transport_sockets.tls.v3.UpstreamTlsContext",
			"sni":   h,
			"common_tls_context": m{"validation_context": m{
				"trusted_ca":                    m{"filename": "/etc/ssl/certs/ca-certificates.crt"},
				"match_typed_subject_alt_names": []any{m{"san_type": "DNS", "matcher": m{"exact": h}}}}}}}
		clusters = append(clusters, cl)
	}
	return m{"name": "registry-mitm", "address": addr("127.0.0.1", mitmPort),
		"listener_filters": []any{m{"name": "envoy.filters.listener.tls_inspector", "typed_config": m{
			"@type": "type.googleapis.com/envoy.extensions.filters.listener.tls_inspector.v3.TlsInspector"}}},
		"filter_chains": chains}, clusters
}

func marshal(v any) []byte {
	b, err := yaml.Marshal(v)
	if err != nil {
		panic(err)
	}
	return append([]byte("# generated by hac — do not edit\n"), b...)
}
