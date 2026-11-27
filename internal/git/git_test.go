package git

import (
	"testing"

	"agentws/pkg/protocol"
)

func TestStatusParsing(t *testing.T) {
	out := "# branch.oid abc\x00# branch.head main\x00# branch.upstream origin/main\x00# branch.ab +2 -1\x00" +
		"1 M. N... 100644 100644 100644 a b src/a.go\x001 .M N... 100644 100644 100644 a b src/b.go\x00" +
		"2 R. N... 100644 100644 100644 a b R100 new name.go\x00old.go\x00? untracked file.txt\x00"
	var st protocol.GitStatus
	parseStatus(out, &st)
	if st.Branch != "main" || st.Ahead != 2 || st.Behind != 1 || len(st.Staged) != 2 || len(st.Modified) != 1 || len(st.Untracked) != 1 {
		t.Fatalf("%+v", st)
	}
	if st.Staged[1].Path != "new name.go" || st.Untracked[0].Path != "untracked file.txt" {
		t.Fatalf("paths: %+v", st)
	}
}
