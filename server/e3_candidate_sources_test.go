package server

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
)

// 후보 근거에서 확정 단계 후보 입력의 메서드·시도 ID만 꺼낸다. 관찰이 없거나 여럿이거나 호출 참조가 다르거나 보내지 않은 요청이면
// 넣지 않는다(지어내지 않는다).
func TestE3CandidateSourceFromEvidence(t *testing.T) {
	make := func(callRef string, obs ...e2proxy.HTTPObservation) db.DiagnosticCandidate {
		var ev struct {
			Trusted struct {
				Call e2proxy.CallResult `json:"call"`
			} `json:"trusted"`
		}
		ev.Trusted.Call = e2proxy.CallResult{CallRef: callRef, Observations: obs}
		raw, _ := json.Marshal(ev)
		return db.DiagnosticCandidate{ID: 5, TaskID: 9, IntentID: 2, RunRef: "run-1", CallRef: "call-1", VulnClass: "idor", Name: "n",
			Verification: "manual_review_required", EvidenceVersion: 1, ObservedAt: time.Now(), Evidence: string(raw),
			EvidenceDigest: db.DiagnosticEvidenceDigest(string(raw))}
	}
	ok := e2proxy.HTTPObservation{AttemptRef: strings.Repeat("a", 32), Method: "GET", ForwardAttempted: true}
	if s, good := e3CandidateSource(make("call-1", ok)); !good || s.ID != 5 || s.Method != "GET" || s.AttemptRef != ok.AttemptRef || s.VulnClass != "idor" {
		t.Fatalf("source: %+v %v", s, good)
	}
	// 후보 도구의 종류 칸을 그대로 싣고, 종류는 칸이 먼저다(결정안 access-review-followup-decision §2): 유형 이름이 한국어여도
	// 칸이 객체 수준이면 객체 수준이고, 유형이 idor여도 칸이 그 밖이면 접근통제 후보가 아니다.
	for _, tc := range []struct{ kind, vulnClass, want string }{
		{"", "idor", AccessPolicyObject},
		{db.CandidateAccessKindObject, "다른 사용자 메모 열람", AccessPolicyObject},
		{db.CandidateAccessKindFunction, "idor", AccessPolicyFunction},
		{db.CandidateAccessKindNone, "idor", ""},
	} {
		c := make("call-1", ok)
		c.AccessKind, c.VulnClass = tc.kind, tc.vulnClass
		if s, good := e3CandidateSource(c); !good || s.AccessKind != tc.kind || s.Kind() != tc.want {
			t.Fatalf("종류 칸 %q 유형 %q: 실린 칸 %q 종류 %q, 기대 %q (%v)", tc.kind, tc.vulnClass, s.AccessKind, s.Kind(), tc.want, good)
		}
	}
	notSent := ok
	notSent.ForwardAttempted = false
	for name, c := range map[string]db.DiagnosticCandidate{
		"other call": make("call-2", ok),
		"two obs":    make("call-1", ok, ok),
		"no obs":     make("call-1"),
		"not sent":   make("call-1", notSent),
		"bad digest": func() db.DiagnosticCandidate {
			c := make("call-1", ok)
			c.EvidenceDigest = strings.Repeat("0", 64)
			return c
		}(),
		"no attempt": make("call-1", e2proxy.HTTPObservation{Method: "GET", ForwardAttempted: true}),
	} {
		if _, good := e3CandidateSource(c); good {
			t.Errorf("%s: accepted", name)
		}
	}
}
