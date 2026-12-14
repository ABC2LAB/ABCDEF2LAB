package candidateverify

import (
	"fmt"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
)

// 근거 시도를 못 고른 접근통제 후보의 까닭 네 가지(작업 73 A3)를 E② 기록·후보 목록으로만 가르고, 모르는 경우는 까닭을 붙이지
// 않는다(지금처럼 '관찰 없음'). 합성 경로·계정만 쓴다.
func TestPreparationGaps(t *testing.T) {
	const claimPath = "/synthetic/api/records/7"
	req := func(attempt, method, path string, status int) e2proxy.HTTPObservation {
		return e2proxy.HTTPObservation{AttemptRef: attempt, Method: method, RequestPath: path, RequestComparePath: path, RequestAccountRef: "acct-b",
			RequestURLDigest: "digest-" + attempt, ForwardAttempted: true, ResponseComplete: true, StatusCode: status}
	}
	edit := func(o e2proxy.HTTPObservation, f func(*e2proxy.HTTPObservation)) e2proxy.HTTPObservation {
		f(&o)
		return o
	}
	unattributed := func(o *e2proxy.HTTPObservation) { o.RequestAccountRef = "" }
	// E②가 응답 완료를 거짓으로 두는 두 경우: 본문 보류(withheld)와 본문을 읽다 끊김(unknown).
	withheld := func(o *e2proxy.HTTPObservation) { o.Reason, o.ResponseComplete = e2proxy.Withheld, false }
	interrupted := func(o *e2proxy.HTTPObservation) { o.Reason, o.ResponseComplete = e2proxy.Unknown, false }
	unsent := func(o *e2proxy.HTTPObservation) { o.ForwardAttempted = false }
	withClaim := func(c db.DiagnosticCandidate, method, path string) db.DiagnosticCandidate {
		c.ClaimedMethod, c.ClaimedPath = method, path
		return c
	}
	other := req("o1", "GET", "/synthetic/api/catalog", 200)
	object := func(c db.DiagnosticCandidate) bool { return c.VulnClass == "object" }
	function := func(c db.DiagnosticCandidate) bool { return c.VulnClass == "function" }
	cand := func(id int64, class string) db.DiagnosticCandidate {
		return db.DiagnosticCandidate{ID: id, CallRef: "call-1", VulnClass: class, ClaimedMethod: "GET", ClaimedPath: claimPath}
	}
	for name, tc := range map[string]struct {
		observations []e2proxy.HTTPObservation
		candidates   []db.DiagnosticCandidate
		truncated    bool
		picked       bool
		// shared는 SelectedEvidenceAttempts가 같은 시도로 모여 결속하지 못한 후보다(EvidencePicks.Shared, 작업 73 D5).
		shared []int64
		want   map[int64]string
	}{
		"candidates that picked the same request share it": {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", claimPath, 200)},
			candidates: []db.DiagnosticCandidate{cand(1, "object"), cand(2, "function")}, shared: []int64{1, 2},
			want: map[int64]string{1: PreparationGapCallShared, 2: PreparationGapCallShared}},
		"shared candidate stays shared when truncated": {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", claimPath, 200)}, truncated: true,
			candidates: []db.DiagnosticCandidate{cand(1, "object"), cand(2, "object")}, shared: []int64{1, 2},
			want: map[int64]string{1: PreparationGapCallShared, 2: PreparationGapCallShared}},
		// 후보마다 따로 본다: 같은 호출의 다른 후보가 있거나 골랐다는 것만으로 공유가 아니다.
		"candidates on one call get their own reasons": {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", claimPath, 502)},
			candidates: []db.DiagnosticCandidate{cand(1, "object"), cand(2, "object"), cand(3, "function")},
			want:       map[int64]string{1: PreparationGapResponseFailed, 2: PreparationGapResponseFailed, 3: PreparationGapResponseFailed}},
		"other candidate picked is not shared": {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", "/synthetic/api/records", 200)},
			candidates: []db.DiagnosticCandidate{cand(1, "object"), cand(2, "function")}, picked: true,
			want: map[int64]string{2: PreparationGapClaimAbsent}},
		"non-access candidate does not share": {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", claimPath, 500)},
			candidates: []db.DiagnosticCandidate{cand(1, "object"), cand(2, "injection")}, want: map[int64]string{1: PreparationGapResponseFailed}},
		"claimed request absent": {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", "/synthetic/api/records", 200)},
			candidates: []db.DiagnosticCandidate{cand(1, "object")}, want: map[int64]string{1: PreparationGapClaimAbsent}},
		"claimed method path not recorded": {observations: []e2proxy.HTTPObservation{other, edit(req("a1", "GET", "", 200), func(o *e2proxy.HTTPObservation) { o.RequestComparePath = "" })},
			candidates: []db.DiagnosticCandidate{cand(1, "object")}, want: map[int64]string{}},
		"claimed requests failed or server error": {observations: []e2proxy.HTTPObservation{other, edit(req("a1", "GET", claimPath, 0), func(o *e2proxy.HTTPObservation) { o.ResponseComplete = false }), req("a2", "GET", claimPath, 503)},
			candidates: []db.DiagnosticCandidate{cand(1, "object")}, want: map[int64]string{1: PreparationGapResponseFailed}},
		"claimed request not sent is unknown": {observations: []e2proxy.HTTPObservation{other, edit(req("a1", "GET", claimPath, 0), func(o *e2proxy.HTTPObservation) { o.ForwardAttempted, o.ResponseComplete = false, false })},
			candidates: []db.DiagnosticCandidate{cand(1, "object")}, want: map[int64]string{}},
		"failed and denied mixed is unknown": {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", claimPath, 502), req("a2", "GET", claimPath, 403)},
			candidates: []db.DiagnosticCandidate{cand(1, "object")}, want: map[int64]string{}},
		"success without account": {observations: []e2proxy.HTTPObservation{other, edit(req("a1", "GET", claimPath, 200), unattributed), req("a2", "GET", claimPath, 500)},
			candidates: []db.DiagnosticCandidate{cand(1, "function")}, want: map[int64]string{1: PreparationGapAccountUnattributed}},
		"attributed success not picked is unknown": {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", claimPath, 200), edit(req("a2", "GET", claimPath, 200), unattributed)},
			candidates: []db.DiagnosticCandidate{cand(1, "object")}, want: map[int64]string{}},
		"claimed login attempt is unknown": {observations: []e2proxy.HTTPObservation{other, edit(req("a1", "GET", claimPath, 500), func(o *e2proxy.HTTPObservation) {
			o.LoginAttempt = &e2proxy.LoginAttemptObservation{Outcome: "failure"}
		})}, candidates: []db.DiagnosticCandidate{cand(1, "object")}, want: map[int64]string{}},
		"truncated call is unknown": {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", "/synthetic/api/records", 200)}, truncated: true,
			candidates: []db.DiagnosticCandidate{cand(1, "object")}, want: map[int64]string{}},
		"picked call has no gap": {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", "/synthetic/api/records", 200)}, picked: true,
			candidates: []db.DiagnosticCandidate{cand(1, "object")}, want: map[int64]string{}},
		"single request call has no gap": {observations: []e2proxy.HTTPObservation{req("a1", "GET", "/synthetic/api/records", 200)},
			candidates: []db.DiagnosticCandidate{cand(1, "object")}, want: map[int64]string{}},
		"query request matched by compare path": {observations: []e2proxy.HTTPObservation{other, edit(req("a1", "GET", claimPath, 504), func(o *e2proxy.HTTPObservation) { o.RequestPath = "" })},
			candidates: []db.DiagnosticCandidate{cand(1, "function")}, want: map[int64]string{1: PreparationGapResponseFailed}},
		// 주장 칸은 후보 도구에서 선택 칸이다. 주장이 없으면 무엇이 주장 요청인지 모르므로 '주장 요청 없음'이 아니다.
		"candidate without claim is unknown": {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", claimPath, 500)},
			candidates: []db.DiagnosticCandidate{withClaim(cand(1, "object"), "", "")}, want: map[int64]string{}},
		"candidate without claimed path is unknown": {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", claimPath, 500)},
			candidates: []db.DiagnosticCandidate{withClaim(cand(1, "object"), "GET", "")}, want: map[int64]string{}},
		// 같은 경로라도 메서드가 다르면 주장 요청이 아니다. 귀속된 POST 2xx가 GET 5xx의 실패를 가리지 않는다.
		"other method on claimed path is not the claim": {observations: []e2proxy.HTTPObservation{other, req("a1", "POST", claimPath, 200), req("a2", "GET", claimPath, 500)},
			candidates: []db.DiagnosticCandidate{cand(1, "object")}, want: map[int64]string{1: PreparationGapResponseFailed}},
		// 3xx(로그인 리다이렉트 등)는 성공이 아니다. 귀속 없는 3xx만으로 '성공했지만 계정 확인 못 함'이라 하지 않는다.
		"unattributed redirect is unknown": {observations: []e2proxy.HTTPObservation{other, edit(req("a1", "GET", claimPath, 302), unattributed)},
			candidates: []db.DiagnosticCandidate{cand(1, "object")}, want: map[int64]string{}},
		// E②가 본문을 보류한 2xx(사유 withheld)는 대상이 성공으로 답한 것이다. 응답 실패·계정 귀속 없음 어느 쪽도 아니다(2026-12-11 결정).
		"withheld success is unknown": {observations: []e2proxy.HTTPObservation{other, edit(req("a1", "GET", claimPath, 200), withheld), req("a2", "GET", claimPath, 503)},
			candidates: []db.DiagnosticCandidate{cand(1, "object")}, want: map[int64]string{}},
		"withheld unattributed success is unknown": {observations: []e2proxy.HTTPObservation{other, edit(edit(req("a1", "GET", claimPath, 200), withheld), unattributed), req("a2", "GET", claimPath, 503)},
			candidates: []db.DiagnosticCandidate{cand(1, "function")}, want: map[int64]string{}},
		// 보내지 않은 요청 기록은 상태·사유 칸이 차 있어도 성공·보류로 세지 않는다(방어: E②는 응답을 받은 뒤에만 상태·보류를 적는다).
		"unsent record with success status is not a success": {observations: []e2proxy.HTTPObservation{other, edit(edit(req("a1", "GET", claimPath, 200), unattributed), unsent)},
			candidates: []db.DiagnosticCandidate{cand(1, "object")}, want: map[int64]string{}},
		"unsent withheld record does not hide an unattributed success": {observations: []e2proxy.HTTPObservation{other, edit(edit(req("a1", "GET", claimPath, 200), withheld), unsent), edit(req("a2", "GET", claimPath, 200), unattributed)},
			candidates: []db.DiagnosticCandidate{cand(1, "function")}, want: map[int64]string{1: PreparationGapAccountUnattributed}},
		// 보류는 2xx에만 모름이다. 본문이 보류된 5xx는 대상이 서버 오류로 답한 것이라 지금처럼 응답 실패다.
		"withheld server error is failed": {observations: []e2proxy.HTTPObservation{other, edit(req("a1", "GET", claimPath, 503), withheld)},
			candidates: []db.DiagnosticCandidate{cand(1, "object")}, want: map[int64]string{1: PreparationGapResponseFailed}},
		// 상태 줄을 받은 뒤 본문을 읽다 끊긴 2xx(사유 unknown)는 보류가 아니다. 응답을 끝까지 못 받았으니 응답 실패다.
		"interrupted success is failed": {observations: []e2proxy.HTTPObservation{other, edit(req("a1", "GET", claimPath, 200), interrupted)},
			candidates: []db.DiagnosticCandidate{cand(1, "object")}, want: map[int64]string{1: PreparationGapResponseFailed}},
		// 2xx가 아닌 응답을 끝까지 받지 못한 요청은 지금처럼 응답 실패로 센다.
		"incomplete non-success response is failed": {observations: []e2proxy.HTTPObservation{other, edit(req("a1", "GET", claimPath, 404), interrupted)},
			candidates: []db.DiagnosticCandidate{cand(1, "object")}, want: map[int64]string{1: PreparationGapResponseFailed}},
	} {
		t.Run(name, func(t *testing.T) {
			call := e2runner.TrustedResult{}
			call.Call.CallRef, call.Call.Observations, call.Call.ObservationsTruncated = "call-1", tc.observations, tc.truncated
			picks := map[string]EvidencePick{}
			if tc.picked {
				picks["call-1"] = EvidencePick{AttemptRef: "a1", By: EvidencePickClaim, CandidateID: 1}
			}
			all := picksOf(picks)
			for _, id := range tc.shared {
				all.Shared[id] = true
			}
			got := PreparationGaps(tc.candidates, []e2runner.TrustedResult{call}, all, object, function)
			if len(got) != len(tc.want) {
				t.Fatalf("gaps %v, want %v", got, tc.want)
			}
			for id, reason := range tc.want {
				if got[id] != reason || !ValidPreparationGap(got[id]) {
					t.Fatalf("gaps %v, want %v", got, tc.want)
				}
			}
		})
	}
}

// 지목한 시도(작업 72)가 있으면 그 시도 하나만 본다. 같은 경로의 다른 요청 결과를 빌려 까닭을 정하지 않고, 지목이 기록과
// 어긋나면 모른다.
func TestPreparationGapUsesClaimedAttempt(t *testing.T) {
	const claimPath = "/synthetic/api/records/7"
	ok := e2proxy.HTTPObservation{AttemptRef: "a1", Method: "GET", RequestPath: claimPath, RequestComparePath: claimPath, RequestAccountRef: "acct-b",
		RequestURLDigest: "d1", ForwardAttempted: true, ResponseComplete: true, StatusCode: 200}
	failed := ok
	failed.AttemptRef, failed.StatusCode = "a2", 500
	unattributed := ok
	unattributed.AttemptRef, unattributed.RequestAccountRef = "a3", ""
	function := func(c db.DiagnosticCandidate) bool { return true }
	for name, tc := range map[string]struct {
		attempt string
		want    string
	}{
		"named failed attempt beside a success":          {attempt: "a2", want: PreparationGapResponseFailed},
		"named unattributed attempt beside a success":    {attempt: "a3", want: PreparationGapAccountUnattributed},
		"named attempt missing from the call":            {attempt: "a9", want: ""},
		"named attributed success not picked is unknown": {attempt: "a1", want: ""},
	} {
		t.Run(name, func(t *testing.T) {
			call := e2runner.TrustedResult{}
			call.Call.CallRef, call.Call.Observations = "call-1", []e2proxy.HTTPObservation{ok, failed, unattributed}
			c := db.DiagnosticCandidate{ID: 5, CallRef: "call-1", ClaimedMethod: "GET", ClaimedPath: claimPath, ClaimedAttemptRef: tc.attempt}
			got := PreparationGaps([]db.DiagnosticCandidate{c}, []e2runner.TrustedResult{call}, EvidencePicks{}, nil, function)
			if got[5] != tc.want {
				t.Fatalf("gap %q, want %q", got[5], tc.want)
			}
		})
	}
}

// 호출 참조가 둘 이상인 호출과 후보 ID가 없는 후보는 모른다(까닭을 붙이지 않는다). 같은 참조의 호출 둘 가운데 어느 것이 후보의
// 호출인지 모르고, ID 없는 후보는 까닭을 붙일 자리가 없다. 두 경우 모두 방어가 없으면 '주장 요청 없음'이 붙는 모양으로 만든다.
func TestPreparationGapsSkipUnknownCallsAndCandidates(t *testing.T) {
	const claimPath = "/synthetic/api/records/7"
	obs := func(attempt, path string) e2proxy.HTTPObservation {
		return e2proxy.HTTPObservation{AttemptRef: attempt, Method: "GET", RequestPath: path, RequestComparePath: path, RequestAccountRef: "acct-b",
			RequestURLDigest: "digest-" + attempt, ForwardAttempted: true, ResponseComplete: true, StatusCode: 200}
	}
	call := func(paths ...string) e2runner.TrustedResult {
		c := e2runner.TrustedResult{}
		c.Call.CallRef = "call-1"
		for i, p := range paths {
			c.Call.Observations = append(c.Call.Observations, obs(fmt.Sprintf("a%d", i+1), p))
		}
		return c
	}
	object := func(c db.DiagnosticCandidate) bool { return c.VulnClass == "object" }
	cand := func(id int64) db.DiagnosticCandidate {
		return db.DiagnosticCandidate{ID: id, CallRef: "call-1", VulnClass: "object", ClaimedMethod: "GET", ClaimedPath: claimPath}
	}
	absent := call("/synthetic/api/catalog", "/synthetic/api/records")
	// 기준: 참조가 하나이고 ID가 있으면 '주장 요청 없음'이다. 아래 두 경우가 이 모양에서 방어 줄 하나만 다르다는 확인.
	if got := PreparationGaps([]db.DiagnosticCandidate{cand(1)}, []e2runner.TrustedResult{absent}, nil, object, nil); got[1] != PreparationGapClaimAbsent || len(got) != 1 {
		t.Fatalf("baseline gaps %v, want claim absent", got)
	}
	for name, tc := range map[string]struct {
		candidates []db.DiagnosticCandidate
		calls      []e2runner.TrustedResult
	}{
		// 두 번째 호출은 주장 요청을 담고 있어 어느 호출이냐에 따라 답이 갈린다.
		"duplicate call refs":                  {candidates: []db.DiagnosticCandidate{cand(1)}, calls: []e2runner.TrustedResult{absent, call("/synthetic/api/catalog", claimPath)}},
		"duplicate call refs in reverse order": {candidates: []db.DiagnosticCandidate{cand(1)}, calls: []e2runner.TrustedResult{call("/synthetic/api/catalog", claimPath), absent}},
		"candidate id zero":                    {candidates: []db.DiagnosticCandidate{cand(0)}, calls: []e2runner.TrustedResult{absent}},
		"candidate id negative":                {candidates: []db.DiagnosticCandidate{cand(-1)}, calls: []e2runner.TrustedResult{absent}},
	} {
		t.Run(name, func(t *testing.T) {
			if got := PreparationGaps(tc.candidates, tc.calls, nil, object, nil); len(got) != 0 {
				t.Fatalf("gaps %v, want none", got)
			}
		})
	}
}
