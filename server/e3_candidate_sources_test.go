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
