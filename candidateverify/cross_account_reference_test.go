package candidateverify

import (
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
)

// 사용자 결정 2026-12-09(crAPI 후보 49): 객체 수준 후보의 호출에 다른 계정 객체를 가리킨 요청이 없으면 근거 시도를 못 고른
// 까닭을 따로 남긴다. 모르는 경우는 '없음'이라 하지 않는다.
func TestCrossAccountReferenceAbsent(t *testing.T) {
	get := func(attempt string) e2proxy.HTTPObservation {
		return e2proxy.HTTPObservation{AttemptRef: attempt, Method: "GET", RequestPath: "/identity/api/v2/user/dashboard", RequestAccountRef: "rev-b",
			RequestURLDigest: "digest-" + attempt, ForwardAttempted: true, ResponseComplete: true, StatusCode: 200}
	}
	login := e2proxy.HTTPObservation{AttemptRef: "login", Method: "POST", RequestPath: "/identity/api/auth/login",
		LoginAttempt: &e2proxy.LoginAttemptObservation{Outcome: "success"}, ForwardAttempted: true}
	candidate := db.DiagnosticCandidate{ID: 49, CallRef: "call-1"}
	objectLevel := func(db.DiagnosticCandidate) bool { return true }
	for name, tc := range map[string]struct {
		observations []e2proxy.HTTPObservation
		edit         func(*e2runner.TrustedResult, *db.DiagnosticCandidate, *map[string]EvidencePick, *func(db.DiagnosticCandidate) bool)
		shared       bool
		want         bool
	}{
		"plain gets with own session": {observations: []e2proxy.HTTPObservation{get("a1"), get("a2")}, want: true},
		"login is not an object read": {observations: []e2proxy.HTTPObservation{login, get("a1"), get("a2")}, want: true},
		"only login requests":         {observations: []e2proxy.HTTPObservation{login, login}, want: false},
		"single request is stored":    {observations: []e2proxy.HTTPObservation{get("a1")}, want: false},
		"value of another account":    {observations: []e2proxy.HTTPObservation{get("a1"), func() e2proxy.HTTPObservation { o := get("a2"); o.URLValueAccountRefs = []string{"rev-a"}; return o }()}, want: false},
		"query value":                 {observations: []e2proxy.HTTPObservation{get("a1"), func() e2proxy.HTTPObservation { o := get("a2"); o.RequestQueryKeys = []string{"report_id"}; return o }()}, want: false},
		"body may carry a value":      {observations: []e2proxy.HTTPObservation{get("a1"), func() e2proxy.HTTPObservation { o := get("a2"); o.Method = "PUT"; return o }()}, want: false},
		"attributed but not sent":     {observations: []e2proxy.HTTPObservation{get("a1"), func() e2proxy.HTTPObservation { o := get("a2"); o.ForwardAttempted = false; return o }()}, want: false},
		"attributed but URL withheld": {observations: []e2proxy.HTTPObservation{get("a1"), func() e2proxy.HTTPObservation { o := get("a2"); o.RequestURLDigest = ""; return o }()}, want: false},
		// 귀속되지 않은 요청(위조 토큰·세션 없음)은 URL 값을 대조하지 않는다. 경로에 등록 계정의 값이 실려 있어도 지금은 '없음'이다
		// (사유의 한계 — 등록 시험 계정 세션으로 실은 값만 본다). 이 동작이 바뀌면 이 경우가 먼저 깨진다.
		"unattributed request with a path value": {observations: []e2proxy.HTTPObservation{get("a1"), func() e2proxy.HTTPObservation {
			o := get("a2")
			o.RequestAccountRef, o.RequestURLDigest, o.RequestPath = "", "", "/users/v1/rh_tester_a"
			return o
		}()}, want: true},
		"evidence picked": {observations: []e2proxy.HTTPObservation{get("a1"), get("a2")},
			edit: func(_ *e2runner.TrustedResult, _ *db.DiagnosticCandidate, picks *map[string]EvidencePick, _ *func(db.DiagnosticCandidate) bool) {
				*picks = map[string]EvidencePick{"call-1": {AttemptRef: "a1", By: EvidencePickPair, CandidateID: 49}}
			}, want: false},
		"same request shared": {observations: []e2proxy.HTTPObservation{get("a1"), get("a2")}, shared: true, want: false},
		"observations truncated": {observations: []e2proxy.HTTPObservation{get("a1"), get("a2")},
			edit: func(r *e2runner.TrustedResult, _ *db.DiagnosticCandidate, _ *map[string]EvidencePick, _ *func(db.DiagnosticCandidate) bool) {
				r.Call.ObservationsTruncated = true
			}, want: false},
		"not object level": {observations: []e2proxy.HTTPObservation{get("a1"), get("a2")},
			edit: func(_ *e2runner.TrustedResult, _ *db.DiagnosticCandidate, _ *map[string]EvidencePick, level *func(db.DiagnosticCandidate) bool) {
				*level = func(db.DiagnosticCandidate) bool { return false }
			}, want: false},
		"other call": {observations: []e2proxy.HTTPObservation{get("a1"), get("a2")},
			edit: func(_ *e2runner.TrustedResult, c *db.DiagnosticCandidate, _ *map[string]EvidencePick, _ *func(db.DiagnosticCandidate) bool) {
				c.CallRef = "call-2"
			}, want: false},
	} {
		t.Run(name, func(t *testing.T) {
			call := e2runner.TrustedResult{Call: e2proxy.CallResult{CallRef: "call-1", Observations: tc.observations}}
			c, picks, level := candidate, map[string]EvidencePick{}, objectLevel
			if tc.edit != nil {
				tc.edit(&call, &c, &picks, &level)
			}
			all := picksOf(picks)
			if tc.shared {
				all.Shared[c.ID] = true
			}
			got := CrossAccountReferenceAbsent([]db.DiagnosticCandidate{c}, []e2runner.TrustedResult{call}, all, level)
			if got[c.ID] != tc.want || len(got) > 1 {
				t.Fatalf("결과 %v, 기대 후보 %d=%v", got, c.ID, tc.want)
			}
		})
	}
}
