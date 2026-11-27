package workspace

import "testing"

func TestClassify(t *testing.T) {
	cases := map[string]string{"postgres:16": "database", "redis:7": "database", "nginx": "infrastructure", "myapp:dev": "application"}
	for img, want := range cases {
		if got := Classify(img, nil); got != want {
			t.Errorf("%s: %s", img, got)
		}
	}
	if Classify("redis", map[string]string{LabelRole: "application"}) != "application" {
		t.Error("non-agent role labels are honoured")
	}
	// An agent-controlled label cannot impersonate the agent container.
	if RoleOf("ws1", "/evil", "postgres", map[string]string{LabelRole: "agent"}) != "database" {
		t.Error("agent role must not come from labels")
	}
	if RoleOf("ws1", "/aw-ws1-agent", "agentws/base:0.1.0", nil) != "agent" {
		t.Error("worker-created agent container not recognised")
	}
}
