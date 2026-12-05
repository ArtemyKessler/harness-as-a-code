package version

import (
	"strings"
	"testing"
)

func TestCompatible(t *testing.T) {
	if err := Compatible("v0.1.0", "v0.1.7"); err != nil {
		t.Errorf("patch diff: %v", err)
	}
	err := Compatible("v0.1.0", "v0.2.0")
	if err == nil || !strings.Contains(err.Error(), "v0.1.0") || !strings.Contains(err.Error(), "v0.2.0") {
		t.Errorf("minor diff: %v", err)
	}
	if err := Compatible("v0.1.0", "dev"); err != nil {
		t.Errorf("dev: %v", err)
	}
	if err := Compatible("garbage", "v0.1.0"); err == nil {
		t.Error("bad lock version accepted")
	}
}
