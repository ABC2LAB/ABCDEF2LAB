package candidateverify

import (
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
)

// 후보 종류는 후보 도구의 종류 칸이 먼저다(결정안 docs/access-review-followup-decision.md §2). 칸 값은 유형 낱말로 뒤집지 않고,
// 칸 없는 후보(옛 기록·칸 누락)만 지금의 낱말 규칙을 따른다.
func TestCandidateAccessKindFieldFirst(t *testing.T) {
	for name, tc := range map[string]struct {
		kind, vulnClass, want string
		objectLevel           bool
	}{
		// 칸 값이 종류다. 유형 이름의 언어·낱말과 상관없다.
		"field object with korean class":     {db.CandidateAccessKindObject, "다른 사용자 책 열람", AccessKindObject, true},
		"field function with korean class":   {db.CandidateAccessKindFunction, "관리자 기능 사용", AccessKindFunction, false},
		"field object with ambiguous words":  {db.CandidateAccessKindObject, "IDOR / BFLA privilege", AccessKindObject, true},
		"field function with object words":   {db.CandidateAccessKindFunction, "IDOR/BOLA", AccessKindFunction, false},
		"field object with function words":   {db.CandidateAccessKindObject, "BFLA function-level", AccessKindObject, true},
		"field none with object words":       {db.CandidateAccessKindNone, "IDOR/BOLA", "", false},
		"field none with other class":        {db.CandidateAccessKindNone, "sql_injection", "", false},
		"field object with unrelated class":  {db.CandidateAccessKindObject, "information_disclosure", AccessKindObject, true},
		"no field object words":              {"", "IDOR/BOLA", AccessKindObject, true},
		"no field function words":            {"", "BFLA", AccessKindFunction, false},
		"no field ambiguous words":           {"", "IDOR / BFLA privilege", AccessKindAmbiguous, false},
		"no field korean class":              {"", "다른 사용자 책 열람", "", false},
		"no field other class":               {"", "sql_injection", "", false},
		"out of list value read as no field": {"OBJECT", "BFLA", AccessKindFunction, false},
	} {
		c := db.DiagnosticCandidate{VulnClass: tc.vulnClass, Name: "합성 후보", AccessKind: tc.kind}
		if got := CandidateAccessKind(c); got != tc.want {
			t.Errorf("%s: 종류 %q, 기대 %q", name, got, tc.want)
		}
		if got := ObjectLevelCandidate(c); got != tc.objectLevel {
			t.Errorf("%s: 객체 수준 %v, 기대 %v", name, got, tc.objectLevel)
		}
	}
}

// 칸과 값 주인 기록이 어긋난 후보를 센다(결정안 §2). 칸이 기능 수준·그 밖인데 그 후보가 가리킨 요청에 다른 계정의 값 주인 기록이
// 있을 때만이다. 종류는 칸 값 그대로다.
func TestAccessKindValueOwnerMismatches(t *testing.T) {
	const bookPath, otherPath = "/books/v1/quartz-atlas", "/books/v1/featured"
	accountA, accountB := "account-a", "account-b"
	owned := e2proxy.HTTPObservation{Method: "GET", RequestPath: bookPath, RequestAccountRef: accountB, URLValueAccountRefs: []string{accountA}}
	plain := e2proxy.HTTPObservation{Method: "GET", RequestPath: otherPath, RequestAccountRef: accountB}
	self := e2proxy.HTTPObservation{Method: "GET", RequestPath: bookPath, RequestAccountRef: accountA, URLValueAccountRefs: []string{accountA}}
	call := func(ref string, observations ...e2proxy.HTTPObservation) e2runner.TrustedResult {
		return e2runner.TrustedResult{Call: e2proxy.CallResult{CallRef: ref, Observations: observations}}
	}
	calls := []e2runner.TrustedResult{call("multi", owned, plain), call("single", owned), call("single-self", self), call("single-plain", plain)}
	candidate := func(id int64, kind, callRef, claimPath string) db.DiagnosticCandidate {
		c := db.DiagnosticCandidate{ID: id, CallRef: callRef, AccessKind: kind, VulnClass: "IDOR/BOLA"}
		if claimPath != "" {
			c.ClaimedMethod, c.ClaimedPath = "GET", claimPath
		}
		return c
	}
	candidates := []db.DiagnosticCandidate{
		candidate(1, db.CandidateAccessKindFunction, "multi", bookPath),        // 어긋남: 주장 요청에 값 주인 기록
		candidate(2, db.CandidateAccessKindNone, "single", ""),                 // 어긋남: 요청 한 건 호출의 그 요청
		candidate(3, db.CandidateAccessKindFunction, "multi", otherPath),       // 값 주인 기록은 호출의 다른 요청에만 있다
		candidate(4, db.CandidateAccessKindFunction, "multi", ""),              // 요청 여러 건 호출인데 주장이 없어 가리킨 요청을 모른다
		candidate(5, db.CandidateAccessKindObject, "multi", bookPath),          // 칸이 객체 수준이면 어긋남이 아니다
		candidate(6, "", "multi", bookPath),                                    // 칸 없는 후보는 세지 않는다
		candidate(7, db.CandidateAccessKindFunction, "single-self", ""),        // 값 주인이 요청 계정 자신이다
		candidate(8, db.CandidateAccessKindNone, "single-plain", ""),           // 값 주인 기록 없음
		candidate(9, db.CandidateAccessKindFunction, "missing-call", bookPath), // 호출 기록 없음
	}
	var got []int64
	for _, c := range AccessKindValueOwnerMismatches(candidates, calls) {
		got = append(got, c.ID)
	}
	if len(got) != 2 || got[0] != 1 || got[1] != 2 {
		t.Fatalf("어긋난 후보 %v, 기대 [1 2]", got)
	}
}
