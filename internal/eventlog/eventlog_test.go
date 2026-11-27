package eventlog

import (
	"path/filepath"
	"testing"

	"agentws/pkg/protocol"
)

func TestEventLogReplayAcrossRestart(t *testing.T) {
	p := filepath.Join(t.TempDir(), "ev.jsonl")
	l, _ := Open(p, 5)
	for i := 0; i < 8; i++ {
		l.Emit("ws", "s", protocol.UsageUpdated, protocol.Usage{InputTokens: int64(i)})
	}
	l.Close()
	l2, err := Open(p, 5)
	if err != nil {
		t.Fatal(err)
	}
	if l2.LastSeq() != 8 {
		t.Fatalf("seq not restored: %d", l2.LastSeq())
	}
	r := l2.Replay(6, 0)
	if len(r.Events) != 2 || r.Events[0].Seq != 7 || r.Truncated {
		t.Fatalf("replay: %+v", r)
	}
	if r := l2.Replay(1, 0); !r.Truncated || r.Events[0].Seq != 4 {
		t.Fatalf("expected truncated replay from 4, got %+v", r)
	}
	e := l2.Emit("ws", "s", protocol.Error, protocol.ErrorPayload{Code: "x", Message: "y"})
	if e.Seq != 9 || protocol.Validate(&e) != nil {
		t.Fatalf("new event invalid: %+v %v", e, protocol.Validate(&e))
	}
}
