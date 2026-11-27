package transport

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"agentws/pkg/protocol"
)

func mkEvent(seq uint64) protocol.Event {
	return protocol.Event{V: 1, ID: "e" + string(rune('a'+seq)), WorkspaceID: "ws", Seq: seq, TS: time.Now(),
		Type: protocol.UsageUpdated, Payload: json.RawMessage(`{}`)}
}

// fakeWorker serves hello/replay and pushes events live; the first
// connection is dropped after two live events.
func fakeWorker(t *testing.T, sock string) {
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	all := []protocol.Event{mkEvent(1), mkEvent(2), mkEvent(3), mkEvent(4)}
	conns := 0
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			conns++
			first := conns == 1
			go func() {
				pc := protocol.NewConn(c)
				defer pc.Close()
				for {
					f, err := pc.Read()
					if err != nil {
						return
					}
					var res any
					switch f.Method {
					case protocol.MWorkerHello:
						res = protocol.Hello{ProtocolVersion: protocol.Version, LastSeq: 4}
					case protocol.MEventsReplay:
						var p protocol.ReplayParams
						json.Unmarshal(f.Params, &p)
						out := []protocol.Event{}
						if !first {
							for _, e := range all {
								if e.Seq > p.AfterSeq {
									out = append(out, e)
								}
							}
						}
						res = protocol.ReplayResult{Events: out, LastSeq: 4}
					}
					b, _ := json.Marshal(res)
					pc.Write(&protocol.Frame{T: protocol.FrameResponse, ID: f.ID, Result: b})
					if first && f.Method == protocol.MEventsReplay {
						for i := 0; i < 2; i++ {
							e := all[i]
							pc.Write(&protocol.Frame{T: protocol.FrameEvent, Event: &e})
						}
						// An invalid event is dropped by validation.
						bad := mkEvent(9)
						bad.Type = "shell.exec"
						pc.Write(&protocol.Frame{T: protocol.FrameEvent, Event: &bad})
						time.Sleep(50 * time.Millisecond)
						return // drop connection
					}
				}
			}()
		}
	}()
}

func TestReconnectAndReplay(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "w.sock")
	fakeWorker(t, sock)
	var mu sync.Mutex
	var got []uint64
	var states []State
	c := New(testDialer(sock), Handlers{
		OnEvent: func(e *protocol.Event) { mu.Lock(); got = append(got, e.Seq); mu.Unlock() },
		OnState: func(s State, _ *protocol.Hello, _ error) { mu.Lock(); states = append(states, s); mu.Unlock() },
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n >= 4 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("got %v states %v", got, states)
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	want := []uint64{1, 2, 3, 4}
	if len(got) != 4 {
		t.Fatalf("duplicates or invalid events delivered: %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order: %v", got)
		}
	}
	disconnected := false
	for _, s := range states {
		disconnected = disconnected || s == StateDisconnected
	}
	if !disconnected {
		t.Fatalf("expected a disconnect/reconnect cycle: %v", states)
	}
}

func TestCallWhenDisconnectedIsTransportError(t *testing.T) {
	c := New(testDialer("/nonexistent"), Handlers{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	err := c.Call(context.Background(), protocol.MWorkerHello, nil, nil)
	if _, ok := err.(*TransportError); !ok {
		t.Fatalf("expected TransportError, got %T %v", err, err)
	}
}

type testDialer string

func (d testDialer) Describe() string { return string(d) }
func (d testDialer) Dial(ctx context.Context) (*protocol.Conn, error) {
	var nd net.Dialer
	c, err := nd.DialContext(ctx, "unix", string(d))
	if err != nil {
		return nil, err
	}
	return protocol.NewConn(c), nil
}
