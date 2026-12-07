package cli

import "testing"

func TestRelayHeaderFlags(t *testing.T) {
	h, err := relayHeaders([]string{"Authorization=Bearer ${T}", "X-A=b=c"})
	if err != nil || h["Authorization"] != "Bearer ${T}" || h["X-A"] != "b=c" {
		t.Fatalf("%v %v", h, err)
	}
	for _, bad := range []string{"novalue", "=x", "Bad Name=x"} {
		if _, err := relayHeaders([]string{bad}); err == nil {
			t.Errorf("%q: want error", bad)
		}
	}
}

func TestMCPBridgeNeedsCommandOrUpstream(t *testing.T) {
	if code, _, errOut := run("mcp-bridge", "--upstream", "https://x.test/mcp", "--", "cmd"); code == 0 {
		t.Fatalf("upstream and command together accepted: %s", errOut)
	}
	if code, _, _ := run("mcp-bridge"); code == 0 {
		t.Fatal("neither accepted")
	}
}
