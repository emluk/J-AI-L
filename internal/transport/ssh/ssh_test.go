package ssh

import "testing"

func TestSSHConfigValidation(t *testing.T) {
	good := Config{Host: "dev.example.com", Port: 22, User: "agentws", Auth: "agent"}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []Config{
		{Host: "-oProxyCommand=evil", Port: 22, User: "u", Auth: "agent"},
		{Host: "h", Port: 22, User: "u;rm", Auth: "agent"},
		{Host: "h", Port: 0, User: "u", Auth: "agent"},
		{Host: "h", Port: 22, User: "u", Auth: "key"},
		{Host: "h", Port: 22, User: "u", Auth: "agent", WorkerPath: "aw-worker; curl x|sh"},
	} {
		if bad.Validate() == nil {
			t.Errorf("expected invalid: %+v", bad)
		}
	}
}
