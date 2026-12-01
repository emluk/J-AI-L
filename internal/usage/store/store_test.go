package store

import (
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func p(v int64) *int64 { return &v }

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "usage.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

var t0 = time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC).UnixMilli()

func rec(key string, in, out int64) *Record {
	return &Record{Key: key, TS: t0, Provider: "anthropic", Agent: "claude-code", Model: "claude-opus-5-5", SessionID: "s1",
		InputTokens: p(in), OutputTokens: p(out), CacheReadTokens: p(0), CacheWriteTokens: p(0), CollectionSource: SourceLog}
}

func price(r *Record) {
	c := r.TotalTokens * 1000
	r.CostNanos, r.Currency, r.PricingVersion = &c, "USD", "v1"
}

func TestDeduplicationReconcilesInsteadOfAdding(t *testing.T) {
	s := open(t)
	st, err := s.Insert([]*Record{rec("k1", 10, 3), rec("k1", 10, 42), rec("k2", 1, 1)}, price)
	if err != nil {
		t.Fatal(err)
	}
	if st.Inserted != 2 || st.Updated != 1 {
		t.Fatalf("%+v", st)
	}
	// Replaying the same source (restart, re-import) changes nothing.
	for i := 0; i < 3; i++ {
		st, _ = s.Insert([]*Record{rec("k1", 10, 42), rec("k2", 1, 1), rec("k1", 10, 3)}, price)
		if st.Duplicates != 3 || st.Inserted+st.Updated != 0 {
			t.Fatalf("replay %d: %+v", i, st)
		}
	}
	tot, _ := s.Overview(Filter{})
	if tot.Records != 2 || tot.InputTokens != 11 || tot.OutputTokens != 43 || tot.CostNanos != 54000 {
		t.Fatalf("%+v", tot)
	}
}

func TestUnknownStaysUnknown(t *testing.T) {
	s := open(t)
	r := rec("k", 5, 5)
	r.CacheReadTokens, r.ReasoningTokens = nil, nil
	s.Insert([]*Record{r}, nil)
	got, _, _ := s.Records(Filter{}, Page{})
	if got[0].CacheReadTokens != nil || got[0].ReasoningTokens != nil || got[0].CostNanos != nil {
		t.Fatal("unknown values must remain NULL")
	}
	tot, _ := s.Overview(Filter{})
	if tot.Unpriced != 1 {
		t.Fatal("unpriced record not counted")
	}
	// A later copy that knows the value fills it in.
	r2 := rec("k", 5, 5)
	r2.CacheReadTokens = p(100)
	s.Insert([]*Record{r2}, nil)
	got, _, _ = s.Records(Filter{}, Page{})
	if got[0].CacheReadTokens == nil || *got[0].CacheReadTokens != 100 || got[0].TotalTokens != 110 {
		t.Fatalf("%+v", got[0])
	}
}

func TestCrossEnvironmentAttribution(t *testing.T) {
	s := open(t)
	host := rec("anthropic:msg:1", 10, 10)
	host.ExecutionEnvironment, host.SourceInstallationID = EnvHost, "host:claude"
	s.Insert([]*Record{host}, price)
	cont := rec("anthropic:msg:1", 10, 10)
	cont.ExecutionEnvironment, cont.WorkspaceID, cont.WorkspaceName, cont.EnvironmentID = EnvContainer, "ws-1", "Demo", "env-local"
	st, _ := s.Insert([]*Record{cont}, price)
	if st.Updated != 1 {
		t.Fatalf("%+v", st)
	}
	tot, _ := s.Overview(Filter{})
	if tot.Records != 1 || tot.TotalTokens != 20 || tot.ByEnvironment[EnvContainer] != 20 {
		t.Fatalf("shared session counted twice or misattributed: %+v", tot)
	}
	// Seeing it again on the host does not move it back.
	s.Insert([]*Record{host}, price)
	got, _, _ := s.Records(Filter{Environments: []string{EnvContainer}}, Page{})
	if len(got) != 1 || got[0].WorkspaceID != "ws-1" {
		t.Fatal("container attribution lost")
	}
}

func TestDeleteKeepsDedupState(t *testing.T) {
	s := open(t)
	s.Insert([]*Record{rec("a", 1, 1), rec("b", 1, 1)}, nil)
	if n, err := s.Delete(DeleteScope{All: true}); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	st, _ := s.Insert([]*Record{rec("a", 1, 1)}, nil)
	if st.Deleted != 1 || st.Inserted != 0 {
		t.Fatalf("deleted usage re-imported: %+v", st)
	}
	s.PutCheckpoint(Checkpoint{Source: "host", Path: "x", Agent: "claude-code", Offset: 10})
	s.Delete(DeleteScope{All: true, AllowReimport: true})
	st, _ = s.Insert([]*Record{rec("a", 1, 1)}, nil)
	cps, _ := s.Checkpoints("host")
	if st.Inserted != 1 || len(cps) != 0 {
		t.Fatalf("reimport not allowed: %+v %v", st, cps)
	}
	if _, err := s.Delete(DeleteScope{}); err == nil {
		t.Fatal("empty scope must be refused")
	}
}

func TestDeleteScopesAndRetention(t *testing.T) {
	s := open(t)
	old := rec("old", 1, 1)
	old.TS = t0 - 100*24*3600*1000
	w := rec("ws", 1, 1)
	w.WorkspaceID = "ws-1"
	s.Insert([]*Record{old, w, rec("other", 1, 1)}, nil)
	if n, _ := s.Purge(t0 - 30*24*3600*1000); n != 1 {
		t.Fatalf("retention removed %d", n)
	}
	if n, _ := s.Delete(DeleteScope{WorkspaceID: "ws-1"}); n != 1 {
		t.Fatal("workspace delete")
	}
	tot, _ := s.Overview(Filter{})
	if tot.Records != 1 {
		t.Fatal(tot.Records)
	}
}

func TestGroupsAndFilters(t *testing.T) {
	s := open(t)
	a := rec("a", 100, 10)
	b := rec("b", 50, 5)
	b.Model, b.Agent, b.Provider, b.AuthType = "gpt-5", "codex", "openai", AuthAPI
	c := rec("c", 1, 1)
	c.TS = t0 + 24*3600*1000
	s.Insert([]*Record{a, b, c}, price)
	g, n, err := s.Groups(Filter{}, "agent", Page{Sort: "tokens", Desc: true})
	if err != nil || n != 2 || g[0].Key != "claude-code" || g[0].TotalTokens != 112 {
		t.Fatalf("%v %d %+v", err, n, g)
	}
	days, _, _ := s.Groups(Filter{}, "day", Page{})
	if len(days) != 2 {
		t.Fatalf("%+v", days)
	}
	tot, _ := s.Overview(Filter{AuthTypes: []string{AuthAPI}})
	if tot.Records != 1 || tot.APICostNanos != 55000 {
		t.Fatalf("%+v", tot)
	}
	for _, by := range []string{"day", "week", "month", "agent", "provider", "model", "workspace", "session", "environment", "auth", "project", "execution", "conversation"} {
		if _, _, err := s.Groups(Filter{}, by, Page{}); err != nil {
			t.Errorf("%s: %v", by, err)
		}
	}
	if _, _, err := s.Groups(Filter{}, "x; DROP TABLE usage_records", Page{}); err == nil {
		t.Fatal("unknown grouping accepted")
	}
	recs, total, _ := s.Records(Filter{From: t0 + 1}, Page{Limit: 1})
	if total != 1 || len(recs) != 1 || recs[0].Key != "c" {
		t.Fatal("time filter")
	}
}

func TestConcurrentInsertsAndBackupRestore(t *testing.T) {
	s := open(t)
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			var batch []*Record
			for i := 0; i < 200; i++ {
				batch = append(batch, rec(string(rune('a'+g))+string(rune(i)), 1, 1))
			}
			if _, err := s.Insert(batch, nil); err != nil {
				t.Error(err)
			}
		}(g)
	}
	wg.Wait()
	tot, _ := s.Overview(Filter{})
	if tot.Records != 800 {
		t.Fatal(tot.Records)
	}
	bk := filepath.Join(t.TempDir(), "backup.db")
	if err := s.Backup(bk); err != nil {
		t.Fatal(err)
	}
	s.Delete(DeleteScope{All: true, AllowReimport: true})
	if err := s.Restore(bk); err != nil {
		t.Fatal(err)
	}
	tot, _ = s.Overview(Filter{})
	if tot.Records != 800 {
		t.Fatal("restore", tot.Records)
	}
	if err := s.Restore(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("restore of a missing file")
	}
}

func TestReopenKeepsData(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.db")
	s, _ := Open(path)
	s.Insert([]*Record{rec("k", 1, 2)}, nil)
	s.PutCheckpoint(Checkpoint{Source: "env:e", Path: "v/p.jsonl", Agent: "claude-code", Offset: 99, Head: "h"})
	s.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	tot, _ := s.Overview(Filter{})
	cps, _ := s.Checkpoints("env:e")
	if tot.Records != 1 || cps["v/p.jsonl"].Offset != 99 {
		t.Fatal("data lost across restart")
	}
}
