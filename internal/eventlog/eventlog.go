// Package eventlog sequences, persists and replays protocol events.
package eventlog

import (
	"bufio"
	"encoding/json"
	"os"
	"sync"
	"time"

	"agentws/internal/ids"
	"agentws/pkg/protocol"
)

// Emitter publishes events; implemented by *Log.
type Emitter interface {
	Emit(ws, sess string, t protocol.EventType, payload any) protocol.Event
}

// Log assigns sequence numbers, keeps recent events in memory for replay
// after reconnects and appends them to a JSONL file so replay survives worker
// restarts.
type Log struct {
	mu      sync.Mutex
	seq     uint64
	ring    []protocol.Event
	max     int
	f       *os.File
	path    string
	written int
	subs    map[int]func(*protocol.Event)
	nextSub int
}

func Open(path string, max int) (*Log, error) {
	l := &Log{max: max, path: path, subs: map[int]func(*protocol.Event){}}
	if f, err := os.Open(path); err == nil {
		sc := bufio.NewScanner(f)
		sc.Buffer(make([]byte, 0, 64<<10), protocol.MaxPayloadBytes+64<<10)
		for sc.Scan() {
			var e protocol.Event
			if json.Unmarshal(sc.Bytes(), &e) == nil && e.Seq > l.seq {
				l.seq = e.Seq
				l.push(e)
			}
		}
		f.Close()
	}
	// Compact on open so the file does not grow without bound.
	if err := l.rewrite(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *Log) push(e protocol.Event) {
	l.ring = append(l.ring, e)
	if len(l.ring) > l.max {
		l.ring = append([]protocol.Event(nil), l.ring[len(l.ring)-l.max:]...)
	}
}

func (l *Log) rewrite() error {
	tmp := l.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	for _, e := range l.ring {
		b, _ := json.Marshal(e)
		w.Write(append(b, '\n'))
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return err
	}
	f.Close()
	if err := os.Rename(tmp, l.path); err != nil {
		return err
	}
	if l.f != nil {
		l.f.Close()
	}
	l.f, err = os.OpenFile(l.path, os.O_APPEND|os.O_WRONLY, 0o600)
	l.written = len(l.ring)
	return err
}

// Emit creates, stores and broadcasts an event.
func (l *Log) Emit(ws, sess string, t protocol.EventType, payload any) protocol.Event {
	raw, err := json.Marshal(payload)
	if err != nil || len(raw) == 0 || raw[0] != '{' {
		raw = json.RawMessage(`{}`)
	}
	l.mu.Lock()
	l.seq++
	e := protocol.Event{V: protocol.Version, ID: ids.New(), WorkspaceID: ws, SessionID: sess,
		Seq: l.seq, TS: time.Now().UTC(), Type: t, Payload: raw}
	l.push(e)
	if l.f != nil {
		b, _ := json.Marshal(e)
		l.f.Write(append(b, '\n'))
		l.written++
		if l.written > 2*l.max {
			l.rewrite()
		}
	}
	subs := make([]func(*protocol.Event), 0, len(l.subs))
	for _, s := range l.subs {
		subs = append(subs, s)
	}
	l.mu.Unlock()
	for _, s := range subs {
		s(&e)
	}
	return e
}

func (l *Log) Subscribe(fn func(*protocol.Event)) (cancel func()) {
	l.mu.Lock()
	id := l.nextSub
	l.nextSub++
	l.subs[id] = fn
	l.mu.Unlock()
	return func() {
		l.mu.Lock()
		delete(l.subs, id)
		l.mu.Unlock()
	}
}

func (l *Log) LastSeq() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.seq
}

// Replay returns events with seq > after. Truncated is true when events
// between `after` and the oldest retained event were dropped.
func (l *Log) Replay(after uint64, limit int) protocol.ReplayResult {
	l.mu.Lock()
	defer l.mu.Unlock()
	if limit <= 0 || limit > 5000 {
		limit = 5000
	}
	res := protocol.ReplayResult{LastSeq: l.seq, Events: []protocol.Event{}}
	if len(l.ring) > 0 && after+1 < l.ring[0].Seq && after < l.seq {
		res.Truncated = true
	}
	for _, e := range l.ring {
		if e.Seq > after {
			res.Events = append(res.Events, e)
			if len(res.Events) >= limit {
				break // caller pages with the last returned seq
			}
		}
	}
	return res
}

func (l *Log) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f != nil {
		return l.f.Close()
	}
	return nil
}
