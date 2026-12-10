package candidateverify

import (
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
)

// 기능 수준 후보가 근거 시도를 못 고른 까닭 가운데 '주장 요청 없음'·'주장 요청이 성공하지 않음'만 따로 남긴다(12/9 crAPI 후보
// 47·106 모양). 모르는 경우는 '없음'·'성공 안 함'이라 하지 않는다.
func TestFunctionClaimUnavailable(t *testing.T) {
	const claimPath = "/workshop/api/mechanic/mechanic_report"
	req := func(attempt, method, path string, status int) e2proxy.HTTPObservation {
		return e2proxy.HTTPObservation{AttemptRef: attempt, Method: method, RequestPath: path, RequestComparePath: path, RequestAccountRef: "rev-b",
			RequestURLDigest: "digest-" + attempt, ForwardAttempted: true, ResponseComplete: true, StatusCode: status}
	}
	edit := func(o e2proxy.HTTPObservation, f func(*e2proxy.HTTPObservation)) e2proxy.HTTPObservation {
		f(&o)
		return o
	}
	login := e2proxy.HTTPObservation{AttemptRef: "login", Method: "POST", RequestPath: "/identity/api/auth/login", RequestComparePath: "/identity/api/auth/login",
		LoginAttempt: &e2proxy.LoginAttemptObservation{Outcome: "success"}, ForwardAttempted: true, ResponseComplete: true, StatusCode: 200}
	other := req("o1", "GET", "/workshop/api/shop/products", 200)
	candidate := db.DiagnosticCandidate{ID: 106, CallRef: "call-1", ClaimedMethod: "GET", ClaimedPath: claimPath}
	type fixture struct {
		call       *e2runner.TrustedResult
		candidates *[]db.DiagnosticCandidate
		picks      *map[string]EvidencePick
		object     *func(db.DiagnosticCandidate) bool
		function   *func(db.DiagnosticCandidate) bool
	}
	for name, tc := range map[string]struct {
		observations []e2proxy.HTTPObservation
		edit         func(fixture)
		want         string
		// others는 이 후보 말고 까닭을 받는 후보 수다(같은 호출에 더한 후보, 작업 73 D5).
		others int
	}{
		"claimed requests all 404":        {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", claimPath, 404), req("a2", "GET", claimPath, 404)}, want: FunctionClaimUnsuccessful},
		"unrelated login and claimed 403": {observations: []e2proxy.HTTPObservation{login, req("a1", "GET", claimPath, 403)}, want: FunctionClaimUnsuccessful},
		"same-method login on another path and claimed 403": {observations: []e2proxy.HTTPObservation{login, req("a1", "POST", claimPath, 403)}, edit: func(f fixture) {
			(*f.candidates)[0].ClaimedMethod = "POST"
		}, want: FunctionClaimUnsuccessful},
		"claimed request redirected":   {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", claimPath, 302)}, want: ""},
		"claimed request server error": {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", claimPath, 500)}, want: ""},
		"denied and unknown claimed requests": {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", claimPath, 403), edit(req("a2", "GET", claimPath, 401), func(o *e2proxy.HTTPObservation) {
			o.RequestAccountRef = ""
		})}, want: ""},
		"claimed request with query denied": {observations: []e2proxy.HTTPObservation{other, edit(req("a1", "GET", claimPath, 403), func(o *e2proxy.HTTPObservation) {
			o.RequestPath = ""
		})}, want: FunctionClaimUnsuccessful},
		"unattributed claimed request denied": {observations: []e2proxy.HTTPObservation{other, edit(req("a1", "GET", claimPath, 401), func(o *e2proxy.HTTPObservation) {
			o.RequestAccountRef = ""
		})}, want: ""},
		"no claimed request":                   {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", "/workshop/api/shop/orders", 200)}, want: FunctionClaimAbsent},
		"same path with another method only":   {observations: []e2proxy.HTTPObservation{other, req("a1", "POST", claimPath, 200)}, want: FunctionClaimAbsent},
		"login with claimed method elsewhere":  {observations: []e2proxy.HTTPObservation{login, other}, want: FunctionClaimAbsent},
		"claimed method path not recorded":     {observations: []e2proxy.HTTPObservation{other, edit(req("a1", "GET", "", 200), func(o *e2proxy.HTTPObservation) { o.RequestComparePath = "" })}, want: ""},
		"another method path not recorded":     {observations: []e2proxy.HTTPObservation{other, edit(req("a1", "PUT", "", 200), func(o *e2proxy.HTTPObservation) { o.RequestComparePath = "" })}, want: FunctionClaimAbsent},
		"claimed request not sent":             {observations: []e2proxy.HTTPObservation{other, edit(req("a1", "GET", claimPath, 403), func(o *e2proxy.HTTPObservation) { o.ForwardAttempted = false })}, want: ""},
		"claimed response not complete":        {observations: []e2proxy.HTTPObservation{other, edit(req("a1", "GET", claimPath, 404), func(o *e2proxy.HTTPObservation) { o.ResponseComplete = false })}, want: ""},
		"claimed request without status":       {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", claimPath, 0)}, want: ""},
		"one claimed request succeeded":        {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", claimPath, 404), req("a2", "GET", claimPath, 200)}, want: ""},
		"unattributed claimed request success": {observations: []e2proxy.HTTPObservation{other, edit(req("a1", "GET", claimPath, 200), func(o *e2proxy.HTTPObservation) { o.RequestAccountRef = "" })}, want: ""},
		"claimed path is a login attempt": {observations: []e2proxy.HTTPObservation{other, edit(req("a1", "GET", claimPath, 401), func(o *e2proxy.HTTPObservation) {
			o.LoginAttempt = &e2proxy.LoginAttemptObservation{Outcome: "failure"}
		})}, want: ""},
		"single request is stored": {observations: []e2proxy.HTTPObservation{req("a1", "GET", claimPath, 404)}, want: ""},
		"evidence picked": {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", claimPath, 404)}, edit: func(f fixture) {
			*f.picks = map[string]EvidencePick{"call-1": {AttemptRef: "a1", By: EvidencePickFunctionClaim, CandidateID: 106}}
		}, want: ""},
		"observations truncated": {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", claimPath, 404)}, edit: func(f fixture) {
			f.call.Call.ObservationsTruncated = true
		}, want: ""},
		"no claim": {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", claimPath, 404)}, edit: func(f fixture) {
			(*f.candidates)[0].ClaimedMethod, (*f.candidates)[0].ClaimedPath = "", ""
		}, want: ""},
		"candidate without id": {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", claimPath, 404)}, edit: func(f fixture) {
			(*f.candidates)[0].ID = 0
		}, want: ""},
		// 후보마다 따로 본다(작업 73 D5): 같은 호출의 다른 기능·객체 수준 후보가 있어도 이 후보의 까닭은 그대로다.
		"two function candidates on the call": {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", claimPath, 404)}, edit: func(f fixture) {
			*f.candidates = append(*f.candidates, db.DiagnosticCandidate{ID: 107, CallRef: "call-1", ClaimedMethod: "GET", ClaimedPath: claimPath})
		}, want: FunctionClaimUnsuccessful, others: 1},
		"object candidate on the call": {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", claimPath, 404)}, edit: func(f fixture) {
			*f.candidates = append(*f.candidates, db.DiagnosticCandidate{ID: 50, CallRef: "call-1"})
			*f.object = func(c db.DiagnosticCandidate) bool { return c.ID == 50 }
			*f.function = func(c db.DiagnosticCandidate) bool { return c.ID != 50 }
		}, want: FunctionClaimUnsuccessful},
		"other candidate picked on the call": {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", claimPath, 404)}, edit: func(f fixture) {
			*f.picks = map[string]EvidencePick{"call-1": {AttemptRef: "o1", By: EvidencePickFunctionClaim, CandidateID: 108}}
		}, want: FunctionClaimUnsuccessful},
		"not function level": {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", claimPath, 404)}, edit: func(f fixture) {
			*f.function = func(db.DiagnosticCandidate) bool { return false }
		}, want: ""},
		"object level wins over function level": {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", claimPath, 404)}, edit: func(f fixture) {
			*f.object = func(db.DiagnosticCandidate) bool { return true }
		}, want: ""},
		"no function level rule": {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", claimPath, 404)}, edit: func(f fixture) {
			*f.function = nil
		}, want: ""},
		"other call": {observations: []e2proxy.HTTPObservation{other, req("a1", "GET", claimPath, 404)}, edit: func(f fixture) {
			(*f.candidates)[0].CallRef = "call-2"
		}, want: ""},
	} {
		t.Run(name, func(t *testing.T) {
			call := e2runner.TrustedResult{Call: e2proxy.CallResult{CallRef: "call-1", Observations: tc.observations}}
			candidates := []db.DiagnosticCandidate{candidate}
			picks := map[string]EvidencePick{}
			object := func(db.DiagnosticCandidate) bool { return false }
			function := func(db.DiagnosticCandidate) bool { return true }
			if tc.edit != nil {
				tc.edit(fixture{call: &call, candidates: &candidates, picks: &picks, object: &object, function: &function})
			}
			got := FunctionClaimUnavailable(candidates, []e2runner.TrustedResult{call}, picksOf(picks), object, function)
			others := len(got)
			if _, ok := got[candidate.ID]; ok {
				others--
			}
			if got[candidate.ID] != tc.want || others != tc.others {
				t.Fatalf("결과 %v, 기대 후보 %d=%q", got, candidate.ID, tc.want)
			}
		})
	}
}

// 같은 호출 참조가 둘이면 어느 결과의 요청인지 몰라 까닭을 남기지 않는다(SelectedEvidenceAttempts·저장 쪽과 같다).
func TestFunctionClaimUnavailableDuplicateCallRef(t *testing.T) {
	obs := []e2proxy.HTTPObservation{
		{AttemptRef: "o1", Method: "GET", RequestPath: "/a", RequestComparePath: "/a", ForwardAttempted: true, ResponseComplete: true, StatusCode: 200},
		{AttemptRef: "a1", Method: "GET", RequestPath: "/b", RequestComparePath: "/b", RequestAccountRef: "rev-b", ForwardAttempted: true, ResponseComplete: true, StatusCode: 404},
	}
	call := e2runner.TrustedResult{Call: e2proxy.CallResult{CallRef: "call-1", Observations: obs}}
	c := db.DiagnosticCandidate{ID: 106, CallRef: "call-1", ClaimedMethod: "GET", ClaimedPath: "/b"}
	function := func(db.DiagnosticCandidate) bool { return true }
	if got := FunctionClaimUnavailable([]db.DiagnosticCandidate{c}, []e2runner.TrustedResult{call}, EvidencePicks{}, nil, function); got[106] != FunctionClaimUnsuccessful {
		t.Fatalf("호출 하나 기준 결과 %v", got)
	}
	if got := FunctionClaimUnavailable([]db.DiagnosticCandidate{c}, []e2runner.TrustedResult{call, call}, EvidencePicks{}, nil, function); len(got) != 0 {
		t.Fatalf("호출 참조 중복인데 까닭 %v", got)
	}
}

// 기능 수준 후보를 고른 호출은 늘 까닭이 없다: SelectedEvidenceAttempts가 고른 결과를 그대로 넣어 두 판정이 겹치지 않는지 본다.
func TestFunctionClaimUnavailableDisjointFromPick(t *testing.T) {
	const path = "/workshop/api/mechanic/mechanic_report"
	obs := []e2proxy.HTTPObservation{
		{AttemptRef: "o1", Method: "GET", RequestPath: "/x", RequestComparePath: "/x", RequestAccountRef: "rev-b", RequestURLDigest: "d-o1", ForwardAttempted: true, ResponseComplete: true, StatusCode: 200},
		{AttemptRef: "a1", Method: "GET", RequestPath: path, RequestComparePath: path, RequestAccountRef: "rev-b", RequestURLDigest: "d-a1", ForwardAttempted: true, ResponseComplete: true, StatusCode: 200},
	}
	calls := []e2runner.TrustedResult{{Call: e2proxy.CallResult{CallRef: "call-1", Observations: obs}}}
	candidates := []db.DiagnosticCandidate{{ID: 97, CallRef: "call-1", ClaimedMethod: "GET", ClaimedPath: path}}
	object := func(db.DiagnosticCandidate) bool { return false }
	function := func(db.DiagnosticCandidate) bool { return true }
	picks := SelectedEvidenceAttempts(candidates, calls, object, function, nil)
	if pickOf(picks, "call-1").By != EvidencePickFunctionClaim {
		t.Fatalf("고르기 전제가 깨짐: %+v", picks)
	}
	if got := FunctionClaimUnavailable(candidates, calls, picks, object, function); len(got) != 0 {
		t.Fatalf("고른 호출에 까닭 %v", got)
	}
}
