package e2proxy

import (
	"bytes"
	"net/http"
	"testing"

	"github.com/Autumn-27/artex/oracle"
)

func TestFollowupInspectComparesOnlyWithinRun(t *testing.T) {
	key := bytes.Repeat([]byte{0x42}, 32)
	other := bytes.Repeat([]byte{0x43}, 32)
	resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}}}
	identity := []byte(`{"data":{"username":"account-a"}}`)
	first := InspectFollowupIdentity(resp, identity, "data.username", key)
	if first == "" || first != InspectFollowupIdentity(resp, identity, "data.username", key) || first == InspectFollowupIdentity(resp, identity, "data.username", other) ||
		first == InspectFollowupIdentity(resp, []byte(`{"data":{"username":"account-b"}}`), "data.username", key) {
		t.Fatal("identity digest did not bind value and execution key")
	}
	read := []byte(`{"status":"ok","data":{"secret":"synthetic-protected-field"}}`)
	normal, present, digest := InspectFollowupRead(resp, read, "data", "status", "ok", "secret", key)
	if normal != oracle.StateYes || !present || digest == "" || digest == first ||
		digest != func() string {
			_, _, d := InspectFollowupRead(resp, read, "data", "status", "ok", "secret", key)
			return d
		}() {
		t.Fatal("read digest did not bind exact protected field")
	}
	for _, input := range [][]byte{[]byte(`{"status":"ok","data":{}}`), []byte(`{"status":"ok","data":{"secret":12}}`), []byte(`{"status":"ok","data":{"secret":"x"}} trailing`)} {
		_, hasField, d := InspectFollowupRead(resp, input, "data", "status", "ok", "secret", key)
		if hasField || d != "" {
			t.Fatal("missing or invalid field produced comparable evidence")
		}
	}
	normal, _, _ = InspectFollowupRead(resp, []byte(`{"status":"blocked","data":{"secret":"x"}}`), "data", "status", "ok", "secret", key)
	if normal != oracle.StateNo {
		t.Fatal("declared non-normal status accepted")
	}
	resp.StatusCode = 403
	if normal, _, _ := InspectFollowupRead(resp, read, "data", "status", "ok", "secret", key); normal != oracle.StateNo {
		t.Fatal("denied response treated as normal")
	}
}
