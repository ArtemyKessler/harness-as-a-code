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
)

func accessLog(svc string) []any {
	return []any{m{"name": "envoy.access_loggers.stdout", "typed_config": m{
		"@type": typeStdout,
		"log_format": m{"json_format": m{
			"service": svc, "authority": "%REQ(:AUTHORITY)%", "method": "%REQ(:METHOD)%",
			"upstream": "%UPSTREAM_HOST%", "code": "%RESPONSE_CODE%", "flags": "%RESPONSE_FLAGS%",
		}},
	}}}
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

func tcpListener(name string, port int, cluster, svc string) m {
	return m{"name": name, "address": addr("0.0.0.0", port), "filter_chains": []any{m{"filters": []any{
		m{"name": "envoy.filters.network.tcp_proxy", "typed_config": m{
			"@type": typeTCP, "stat_prefix": name, "cluster": cluster, "access_log": accessLog(svc)}}}}}}
}

// Envoy renders the egress proxy bootstrap for one component (spec §7.2).
// CONNECT on :3128 is allowed only to the allowlist; registries go to the read-only
// interception listener; every host:port is also a plain TCP listener on its port.
func Envoy(c Component) []byte {
	var vhosts []any
	for i, d := range c.Egress {
		vhosts = append(vhosts, m{"name": fmt.Sprintf("allow-%d", i),
			"domains": []any{fmt.Sprintf("%s:%d", d.Host, d.Port)}, "routes": []any{connectRoute("dfp")}})
	}
	for i, h := range c.Registries {
		vhosts = append(vhosts, m{"name": fmt.Sprintf("registry-%d", i),
			"domains": []any{h + ":443"}, "routes": []any{connectRoute("registry-mitm")}})
	}
	msg := "hac: %s is not in the egress allowlist of " + c.Service + "\n"
	vhosts = append(vhosts, m{"name": "deny", "domains": []any{"*"}, "routes": []any{
		m{"match": m{"connect_matcher": m{}}, "direct_response": deny(fmt.Sprintf(msg, "this destination"))},
		m{"match": m{"prefix": "/"}, "direct_response": deny(fmt.Sprintf(msg, "plain HTTP"))},
	}})
	hcm := m{"@type": typeHCM, "stat_prefix": "connect", "access_log": accessLog(c.Service),
		"route_config": m{"name": "egress", "virtual_hosts": vhosts},
		"upgrade_configs": []any{m{"upgrade_type": "CONNECT"}},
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
		listeners = append(listeners, tcpListener(name, d.Port, name, c.Service))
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
		listeners = append(listeners, tcpListener(name, d.Port, name, c.Service))
		clusters = append(clusters, strictDNS(name, "egress-"+c.Service, d.Port))
	}
	return marshal(m{"static_resources": m{"listeners": listeners, "clusters": clusters}})
}

// registryMITM is completed in plan 3 Task 3.
func registryMITM(c Component) (m, []any) { return m{"name": "registry-mitm", "address": addr("127.0.0.1", mitmPort)}, nil }

func marshal(v any) []byte {
	b, err := yaml.Marshal(v)
	if err != nil {
		panic(err)
	}
	return append([]byte("# generated by hac — do not edit\n"), b...)
}
