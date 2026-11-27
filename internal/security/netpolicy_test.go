package security

import (
	"strings"
	"testing"
)

func TestNFTablesRules(t *testing.T) {
	r := NFTablesRules(1234, false, false, []string{"160.79.104.0/23", "bogus"})
	for _, want := range []string{"meta skuid != 1234 accept", "ip daddr 160.79.104.0/23 accept", "@private4", "internet access disabled"} {
		if !strings.Contains(r, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(r, "bogus") {
		t.Error("invalid address included")
	}
}
