package protocol

import (
	"encoding/json"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func ev(t EventType, payload string) *Event {
	return &Event{V: Version, ID: "e1", WorkspaceID: "ws-1", SessionID: "s-1", Seq: 1, TS: time.Now(), Type: t, Payload: json.RawMessage(payload)}
}

func TestValidate(t *testing.T) {
	good := []*Event{
		ev(AssistantMessageDelta, `{"messageId":"m1","text":"hi"}`),
		ev(ToolStarted, `{"toolId":"t1","name":"Bash","input":{"command":"ls"}}`),
		ev(PermissionRequested, `{"requestId":"r1","toolName":"Bash"}`),
		ev(SessionCompleted, `{"reason":"turn"}`),
		ev(FileModified, `{"path":"src/a.go"}`),
	}
	for _, e := range good {
		if err := Validate(e); err != nil {
			t.Errorf("%s: %v", e.Type, err)
		}
	}
	bad := map[string]*Event{
		"version":  func() *Event { e := ev(Error, `{}`); e.V = 2; return e }(),
		"type":     ev("shell.exec", `{}`),
		"id":       func() *Event { e := ev(Error, `{}`); e.ID = "../../x"; return e }(),
		"ws":       func() *Event { e := ev(Error, `{}`); e.WorkspaceID = "a b"; return e }(),
		"seq":      func() *Event { e := ev(Error, `{}`); e.Seq = 0; return e }(),
		"json":     ev(Error, `{not json`),
		"array":    ev(Error, `[1,2]`),
		"delta":    ev(AssistantMessageDelta, `{"text":"x"}`),
		"perm":     ev(PermissionRequested, `{"requestId":"a b"}`),
		"toolType": ev(ToolStarted, `{"toolId":5}`),
		"big":      ev(Error, `{"m":"`+strings.Repeat("a", MaxPayloadBytes)+`"}`),
	}
	for name, e := range bad {
		if err := Validate(e); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestConnRoundTrip(t *testing.T) {
	a, b := net.Pipe()
	ca, cb := NewConn(a), NewConn(b)
	go func() {
		ca.Write(&Frame{T: FrameRequest, ID: 7, Method: MWorkerHello, Params: json.RawMessage(`{}`)})
		ca.Write(&Frame{T: FrameTerminal, Term: &TermChunk{TermID: "t", Data: []byte{0, 1, 2, '\n'}}})
		a.Close()
	}()
	f, err := cb.Read()
	if err != nil || f.ID != 7 || f.Method != MWorkerHello {
		t.Fatal(f, err)
	}
	f, err = cb.Read()
	if err != nil || string(f.Term.Data) != "\x00\x01\x02\n" {
		t.Fatal(f, err)
	}
	if _, err := cb.Read(); err != io.EOF && err != io.ErrClosedPipe {
		t.Fatal(err)
	}
}

func TestConnRejectsUnknownFrame(t *testing.T) {
	a, b := net.Pipe()
	go func() { a.Write([]byte(`{"t":"exec","method":"sh"}` + "\n")); a.Close() }()
	if _, err := NewConn(b).Read(); err == nil {
		t.Fatal("expected error")
	}
}
