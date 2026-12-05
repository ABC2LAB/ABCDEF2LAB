package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/e2proxy"
)

// 화면용 시도 기록의 계정 귀속(계약 multi-account-authorization §3-1): 전달을 시도한 요청만 진단 관찰과 같은 인증 문맥·계정
// 판 참조를 싣는다. 보내지 않은 시도·모르는 문맥 값·형식 밖 참조는 싣지 않는다(지어내지 않는다).
func TestE2AttemptPatternLineAccountAttribution(t *testing.T) {
	ref := strings.Repeat("ab", 32)
	attempt := strings.Repeat("1", 32)
	row := func(forward bool, o e2proxy.AttemptObservation) E2AttemptPatternRow {
		t.Helper()
		o.EscapedPath = "/api/orders/7"
		line, ok := e2AttemptPatternLine(e2proxy.Receipt{AttemptID: attempt, ForwardAttempted: forward}, o, func(string) bool { return false })
		if !ok {
			t.Fatal("row not written")
		}
		var out E2AttemptPatternRow
		if err := json.Unmarshal(line, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	cases := []struct {
		name        string
		forward     bool
		in          e2proxy.AttemptObservation
		ctx, accRef string
	}{
		{"account session", true, e2proxy.AttemptObservation{AuthContext: "cookie", AccountRef: ref}, "cookie", ref},
		{"anonymous", true, e2proxy.AttemptObservation{AuthContext: "none"}, "none", ""},
		{"unattributed session", true, e2proxy.AttemptObservation{AuthContext: "authorization"}, "authorization", ""},
		{"not forwarded", false, e2proxy.AttemptObservation{AuthContext: "cookie", AccountRef: ref}, "", ""},
		{"unknown context value", true, e2proxy.AttemptObservation{AuthContext: "bearer", AccountRef: ref}, "", ""},
		{"malformed ref", true, e2proxy.AttemptObservation{AuthContext: "cookie", AccountRef: "tester-a"}, "cookie", ""},
	}
	for _, c := range cases {
		got := row(c.forward, c.in)
		if got.RequestAuthContext != c.ctx || got.RequestAccountRef != c.accRef || got.ObservedPath != "/api/orders/7" {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
}
