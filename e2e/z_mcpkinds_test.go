//go:build e2e

package e2e

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ArtemyKessler/harness-as-a-code/internal/sandbox"
)

const initBody = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"e2e","version":"0"}}}`

// mcpPost posts JSON-RPC bodies to an MCP endpoint from the agent, keeping the session id between calls.
func mcpPost(url string, bodies ...string) (int, string, string) {
	script := "set -e; h=$(mktemp); sid=''\n"
	for _, b := range bodies {
		script += "curl -s -D $h -X POST -H 'Content-Type: application/json' -H 'Accept: application/json, text/event-stream' " +
			"${sid:+-H \"Mcp-Session-Id: $sid\"} -H 'MCP-Protocol-Version: 2025-06-18' -d '" + b + "' " + url + "; echo\n" +
			"cat $h\n" +
			"sid=${sid:-$(grep -i '^mcp-session-id:' $h | cut -d' ' -f2 | tr -d '\\r')}\n"
	}
	return e.agent(script)
}

// 26. A locked npm package MCP builds from its lockfiles and serves tools.
func TestPackageMCP(t *testing.T) {
	requireUp(t)
	for _, f := range []string{"package.json", "package-lock.json"} {
		if _, err := os.Stat(filepath.Join(e.repo, "harness", "locks", "mcp-pkg", f)); err != nil {
			t.Errorf("hac lock did not write %s: %v", f, err)
		}
	}
	code, out, errOut := mcpPost("http://mcp-pkg:8080/mcp", initBody,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if code != 0 || !strings.Contains(out, `"tools"`) || !strings.Contains(out, `"echo"`) {
		t.Errorf("tools/list: %d %q %q", code, out, errOut)
	}
}

// testCA makes a CA and a leaf for host; it returns the CA PEM, cert PEM and key PEM.
func testCA(t *testing.T, host string) (ca, cert, key []byte) {
	t.Helper()
	caKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	caTpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "hac e2e CA"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, caTpl, caTpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	leafKey, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leafTpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: host}, DNSNames: []string{host},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTpl, caTpl, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	kb, err := x509.MarshalPKCS8PrivateKey(leafKey)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb})
}

// 27. The header relay reaches its https upstream through its own proxy and adds the secret header; the
// secret stays out of the agent and out of the relay's configuration.
func TestHeaderRelay(t *testing.T) {
	requireUp(t)
	ca, cert, key := testCA(t, "mcp.test")
	dir := filepath.Join(e.work, "relayup")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, b := range map[string][]byte{"ca.pem": ca, "cert.pem": cert, "key.pem": key} {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil { // test-only key, read by envoy's user
			t.Fatal(err)
		}
	}
	name := e.project + "-relayup"
	up := filepath.Join(e.root, "e2e", "testdata", "relay-upstream.yaml")
	if c, o, eo := e.cmd("docker", "run", "-d", "--name", name, "--network", e.project+"_outside", "--network-alias", "mcp.test",
		"-v", up+":/etc/envoy/envoy.yaml:ro", "-v", dir+":/etc/up:ro", sandbox.EnvoyImage); c != 0 {
		t.Fatalf("relay upstream: %s%s", o, eo)
	}
	t.Cleanup(func() { e.cmd("docker", "rm", "-f", name) })
	// The relay trusts the system roots of its image; the test CA replaces them in this container only (Go
	// loads roots at the first TLS handshake, and the relay has made none yet).
	if c, o, eo := e.compose("cp", filepath.Join(dir, "ca.pem"), "mcp-relay:/etc/ssl/certs/ca-certificates.crt"); c != 0 {
		t.Fatalf("install test CA: %s%s", o, eo)
	}
	time.Sleep(2 * time.Second)
	code, out, errOut := mcpPost("http://mcp-relay:8080/mcp", initBody)
	if code != 0 || !strings.Contains(out, `"relayup"`) {
		t.Fatalf("initialize through relay: %d %q %q", code, out, errOut)
	}
	if !strings.Contains(strings.ToLower(out), "x-seen-token: "+echoToken) {
		t.Errorf("upstream did not get X-Token: %q", out)
	}
	if _, env, _ := e.agent("env"); strings.Contains(env, echoToken) {
		t.Error("the relay's secret is in the agent's env")
	}
	for _, svc := range []string{"agent", "mcp-relay"} {
		_, id, _ := e.compose("ps", "-q", svc)
		_, insp, _ := e.cmd("docker", "inspect", strings.TrimSpace(id))
		if strings.Contains(insp, echoToken) {
			t.Errorf("secret visible in docker inspect of %s", svc)
		}
	}
}

// 28. A host the package MCP's proxy denied comes back as a suggestion for that MCP's network.
func TestEgressSuggest(t *testing.T) {
	requireUp(t)
	if c, _, _ := e.compose("exec", "-T", "mcp-pkg", "curl", "-s", "-o", "/dev/null", "--max-time", "5", "https://denied.test/"); c == 0 {
		t.Fatal("mcp-pkg reached denied.test")
	}
	var out, errOut string
	for i := 0; i < 10; i++ { // Envoy flushes its access log in the background
		var code int
		code, out, errOut = e.hac("egress", "suggest")
		if code == 0 && strings.Contains(out, "mcp.pkg.network: denied.test") {
			return
		}
		time.Sleep(time.Second)
	}
	t.Errorf("egress suggest: %q %q", out, errOut)
}
