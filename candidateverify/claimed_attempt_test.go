package candidateverify

import (
	"net/http"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
)

// 후보가 시도 하나를 지목하면(ClaimedAttemptRef, 작업 72) 회차 끝 근거 고르기는 대체로 그 시도만 본다.
//   - 같은 경로에 URL이 여럿이라 어느 객체인지 몰라 못 고르던 호출도 지목한 시도를 고른다(선언 틀 조건은 그대로).
//   - 지목한 시도가 E② 교차 계정 짝의 B 쪽 요청이면 짝 고르기다.
//   - 지목한 시도가 짝이 아니고 선언 틀에도 안 맞으면 같은 호출의 다른 짝을 빌려 붙이지 않는다(12/10 NodeGoat 후보 23 모양:
//     주장은 추측한 다른 ID, 짝은 다른 요청).
//   - 지목한 시도와 주장 메서드·경로가 어긋난 기록은 고르지 않는다.
//   - 세션 없는 완료 2xx를 지목한 객체 후보만 같은 호출의 기존 짝·선언 경로 규칙으로 귀속 원본을 고른다.
func TestSelectedEvidenceClaimedAttempt(t *testing.T) {
	pick := func(c db.DiagnosticCandidate, call e2runner.TrustedResult, declared func(string) bool) (EvidencePick, bool) {
		got, ok := pickAt(SelectedEvidenceAttempts([]db.DiagnosticCandidate{c}, []e2runner.TrustedResult{call}, evidenceObjectLevel, FunctionLevelCandidate, declared), call.Call.CallRef)
		return got, ok
	}
	// 같은 경로·다른 URL의 귀속 2xx 요청 둘(42는 A, 44는 B). 시도를 지목하지 않으면 어느 객체인지 몰라 고르지 않는다.
	evidencePathOverride(t, evidenceOtherURL, evidenceBookPath)
	twoURLs := []evidenceRequest{
		{sequence: 39, method: "POST", status: 200, url: evidenceLoginURL, login: true},
		{sequence: 42, method: "GET", status: 200, account: evidenceAccountA, url: evidenceOtherURL},
		{sequence: 44, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL},
	}
	c, call := evidenceCall(t, "call-two-urls", "IDOR/BOLA (Broken Object Level Authorization)", twoURLs)
	if got, ok := pick(c, call, evidenceDeclaredObject); ok {
		t.Fatalf("지목 없이 같은 경로 다른 URL에서 고름: %+v", got)
	}
	c.ClaimedAttemptRef = "attempt-44"
	if err := c.Validate(); err != nil {
		t.Fatalf("지목 후보가 유효하지 않음: %v", err)
	}
	if got, ok := pick(c, call, evidenceDeclaredObject); !ok || got.By != EvidencePickClaim || got.AttemptRef != "attempt-44" || got.CandidateID != c.ID {
		t.Fatalf("지목한 시도를 고르지 않음: %+v %v", got, ok)
	}
	if got, ok := pick(c, call, nil); ok {
		t.Fatalf("선언 틀 없이 짝 아닌 지목 시도를 고름: %+v", got)
	}
	duplicate := call
	duplicate.Call = e2proxy.CloneCallResult(call.Call)
	duplicate.Call.Observations = append(duplicate.Call.Observations, duplicate.Call.Observations[2])
	if got, ok := pick(c, duplicate, evidenceDeclaredObject); ok {
		t.Fatalf("한 호출에 같은 시도 참조가 둘인데 고름: %+v", got)
	}
	for name, change := range map[string]func(*e2proxy.HTTPObservation){
		"응답 403": func(o *e2proxy.HTTPObservation) { o.StatusCode = http.StatusForbidden },
		"응답 미완료": func(o *e2proxy.HTTPObservation) { o.ResponseComplete = false },
	} {
		badCall := call
		badCall.Call = e2proxy.CloneCallResult(call.Call)
		change(&badCall.Call.Observations[2])
		if got, ok := pick(c, badCall, evidenceDeclaredObject); ok {
			t.Errorf("%s: 선언 틀만으로 귀속 2xx가 아닌 지목 시도를 고름: %+v", name, got)
		}
	}
	noSession := call
	noSession.Call = e2proxy.CloneCallResult(call.Call)
	noSession.Call.Observations[2].RequestAccountRef = ""
	if got, ok := pick(c, noSession, evidenceDeclaredObject); !ok || got.AttemptRef != "attempt-42" || got.By != EvidencePickAnonymousClaimRequest {
		t.Fatalf("세션 없는 2xx 지목의 귀속 원본: %+v %v", got, ok)
	}
	rows := storedAttempts(t, c, []e2runner.TrustedResult{call}, c)
	if row, ok := rows["call-two-urls"]; !ok || row.Source.Observation.AttemptRef != "attempt-44" || !CandidateOwnsStoredObservation(c, row, true) {
		t.Fatalf("지목한 시도가 저장되지 않음: %+v %v", row, ok)
	}

	// NodeGoat 후보 23 모양(합성): A·B 짝(2)이 있고, 후보는 짝이 아닌 다른 객체 요청(3)을 지목했다. 선언 틀이 없으면 고르지 않고
	// 짝을 빌려 붙이지 않는다. 짝 요청을 지목하면 선언 없이 짝 고르기다.
	paired := []evidenceRequest{
		{sequence: 1, method: "GET", status: 200, account: evidenceAccountA, url: evidenceBookURL},
		{sequence: 2, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL, valueOwner: evidenceAccountA},
		{sequence: 3, method: "GET", status: 200, account: evidenceAccountA, url: evidenceMeURL},
	}
	guessed, guessedCall := evidenceCall(t, "call-paired", "IDOR/BOLA (Broken Object Level Authorization)", paired)
	guessed.ClaimedPath, guessed.ClaimedAttemptRef = "/me", "attempt-3"
	if got, ok := pick(guessed, guessedCall, nil); ok {
		t.Fatalf("짝 아닌 지목 시도에 짝을 빌려 붙임: %+v", got)
	}
	pair := guessed
	pair.ClaimedPath, pair.ClaimedAttemptRef = evidenceBookPath, "attempt-2"
	if got, ok := pick(pair, guessedCall, nil); !ok || got.By != EvidencePickPair || got.AttemptRef != "attempt-2" {
		t.Fatalf("짝 요청 지목을 짝 고르기로 고르지 않음: %+v %v", got, ok)
	}
	owner := pair
	owner.ClaimedAttemptRef = "attempt-1"
	if got, ok := pick(owner, guessedCall, nil); ok {
		t.Fatalf("짝의 A 쪽 요청을 B 쪽 짝으로 고름: %+v", got)
	}
	if got, ok := pick(owner, guessedCall, evidenceDeclaredObject); !ok || got.By != EvidencePickClaim || got.AttemptRef != "attempt-1" {
		t.Fatalf("짝의 A 쪽 요청은 선언 틀을 만족할 때만 주장 요청으로 골라야 함: %+v %v", got, ok)
	}

	// 지목 기록이 어긋나면(시도 없음, 메서드·경로 다름) 고르지 않는다.
	for name, edit := range map[string]func(*db.DiagnosticCandidate){
		"없는 시도":  func(c *db.DiagnosticCandidate) { c.ClaimedAttemptRef = "attempt-99" },
		"경로 다름":  func(c *db.DiagnosticCandidate) { c.ClaimedPath = evidenceOtherPath },
		"메서드 다름": func(c *db.DiagnosticCandidate) { c.ClaimedMethod = "POST" },
	} {
		bad := pair
		edit(&bad)
		if got, ok := pick(bad, guessedCall, evidenceDeclaredObject); ok {
			t.Errorf("%s: 어긋난 지목으로 고름 %+v", name, got)
		}
	}
}

// 질의가 붙은 요청은 request_path가 비어 경로 글자 맞추기로는 늘 못 골랐다(12/10 crAPI 정비 보고서 후보 모양). 시도를 지목하면
// 질의 뺀 비교용 경로로 주장과 맞추고, 짝 요청이면 짝 고르기다. 지목하지 않아도 짝 고르기가 같은 비교용 경로를 본다(이슈 #1214).
func TestSelectedEvidenceClaimedQueryAttempt(t *testing.T) {
	requests := []evidenceRequest{
		{sequence: 1, method: "GET", status: 200, account: evidenceAccountA, url: evidenceReport1URL, queryKeys: []string{"report_id"}},
		{sequence: 2, method: "GET", status: 200, account: evidenceAccountB, url: evidenceReport1URL, valueOwner: evidenceAccountA, queryKeys: []string{"report_id"}},
		{sequence: 3, method: "GET", status: 200, account: evidenceAccountB, url: evidenceReport2URL, queryKeys: []string{"report_id"}},
	}
	// evidenceCall은 E②처럼 질의 요청의 실제 경로를 비우고 비교용 경로만 남긴다.
	c, call := evidenceCall(t, "call-reports", "IDOR/BOLA (Broken Object Level Authorization)", requests)
	c.ClaimedPath, c.ClaimedAttemptRef = evidenceReportPath, "attempt-2"
	got, ok := pickAt(SelectedEvidenceAttempts([]db.DiagnosticCandidate{c}, []e2runner.TrustedResult{call}, evidenceObjectLevel, FunctionLevelCandidate, evidenceDeclaredObject), call.Call.CallRef)
	if !ok || got.By != EvidencePickPair || got.AttemptRef != "attempt-2" {
		t.Fatalf("질의 요청 짝 지목을 고르지 않음: %+v %v", got, ok)
	}
	wrong := c
	wrong.ClaimedPath = "/app/not-the-request"
	if got, ok := pickAt(SelectedEvidenceAttempts([]db.DiagnosticCandidate{wrong}, []e2runner.TrustedResult{call}, evidenceObjectLevel, FunctionLevelCandidate, evidenceDeclaredObject), call.Call.CallRef); ok {
		t.Fatalf("질의 요청의 비교용 경로와 다른 주장을 고름: %+v", got)
	}
	// 지목하지 않으면 주장과 비교용 경로가 같은 B 쪽 짝(정확히 하나, report1)을 고른다. 짝이 아닌 report2 요청은 빌리지 않는다.
	c.ClaimedAttemptRef = ""
	if got, ok := pickAt(SelectedEvidenceAttempts([]db.DiagnosticCandidate{c}, []e2runner.TrustedResult{call}, evidenceObjectLevel, FunctionLevelCandidate, evidenceDeclaredObject), call.Call.CallRef); !ok || got.By != EvidencePickPair || got.AttemptRef != "attempt-2" {
		t.Fatalf("지목 없이 질의 요청 짝을 고르지 않음: %+v %v", got, ok)
	}
}

// 기능 수준 후보도 지목한 시도로 고르고, 못 고른 까닭은 지목한 시도 하나로 정한다.
func TestFunctionClaimedAttempt(t *testing.T) {
	const claimPath = "/workshop/api/mechanic/mechanic_report"
	req := func(attempt string, status int, account string) e2proxy.HTTPObservation {
		return e2proxy.HTTPObservation{AttemptRef: attempt, Method: "GET", RequestComparePath: claimPath, RequestAccountRef: account,
			RequestURLDigest: "digest-" + attempt, ForwardAttempted: true, ResponseComplete: true, StatusCode: status}
	}
	function := func(c db.DiagnosticCandidate) bool { return true }
	run := func(attempt string, observations ...e2proxy.HTTPObservation) (EvidencePicks, map[int64]string) {
		c := db.DiagnosticCandidate{ID: 7, CallRef: "call-f", ClaimedMethod: "GET", ClaimedPath: claimPath, ClaimedAttemptRef: attempt}
		calls := []e2runner.TrustedResult{{Call: e2proxy.CallResult{CallRef: "call-f", Observations: observations}}}
		picks := SelectedEvidenceAttempts([]db.DiagnosticCandidate{c}, calls, nil, function, nil)
		return picks, FunctionClaimUnavailable([]db.DiagnosticCandidate{c}, calls, picks, nil, function)
	}
	// 같은 경로 다른 URL의 귀속 2xx 둘: 지목하면 그 시도를 고른다.
	picks, _ := run("a2", req("a1", http.StatusOK, "rev-b"), req("a2", http.StatusOK, "rev-b"))
	if got := pickOf(picks, "call-f"); got.By != EvidencePickFunctionClaim || got.AttemptRef != "a2" {
		t.Fatalf("기능 후보 지목 시도를 고르지 않음: %+v", picks)
	}
	// 지목한 시도가 귀속 403이면 같은 경로에 다른 2xx가 있어도 '주장 요청이 성공하지 않음'이다.
	picks, reasons := run("a1", req("a1", http.StatusForbidden, "rev-b"), req("a2", http.StatusOK, "rev-b"))
	if pickCount(picks) != 0 || reasons[7] != FunctionClaimUnsuccessful {
		t.Fatalf("지목한 거절 시도의 까닭: picks=%+v reasons=%+v", picks, reasons)
	}
	// 실제 경로가 기록된 요청에서는 옛 경로 고르기가 다른 2xx를 찾을 수 있다. 지목한 403을 대신해서는 안 된다.
	denied, allowed := req("a1", http.StatusForbidden, "rev-b"), req("a2", http.StatusOK, "rev-b")
	denied.RequestPath, allowed.RequestPath = claimPath, claimPath
	picks, reasons = run("a1", denied, allowed)
	if pickCount(picks) != 0 || reasons[7] != FunctionClaimUnsuccessful {
		t.Fatalf("지목한 403 대신 같은 경로의 다른 2xx를 빌림: picks=%+v reasons=%+v", picks, reasons)
	}
	// 지목한 시도가 귀속 없는 2xx면 고르지 않고 까닭도 모름이다.
	picks, reasons = run("a1", req("a1", http.StatusOK, ""), req("a2", http.StatusNotFound, "rev-b"))
	if pickCount(picks) != 0 || reasons[7] != "" {
		t.Fatalf("귀속 없는 지목 시도: picks=%+v reasons=%+v", picks, reasons)
	}
	// 지목한 시도가 호출에 없으면 다른 4xx 요청으로 미시험 사유를 대신 정하지 않는다.
	picks, reasons = run("missing", req("a1", http.StatusForbidden, "rev-b"), req("a2", http.StatusNotFound, "rev-b"))
	if pickCount(picks) != 0 || reasons[7] != "" {
		t.Fatalf("없는 지목 시도에 다른 요청의 사유를 빌림: picks=%+v reasons=%+v", picks, reasons)
	}
}

// DB 검증: 지목한 시도는 근거 호출의 관찰 하나여야 하고 메서드·경로가 그 관찰과 같아야 한다. 질의가 붙어 근거에 경로가 없는
// 시도는 메서드만 본다.
func TestCandidateClaimedAttemptValidate(t *testing.T) {
	requests := []evidenceRequest{
		{sequence: 42, method: "GET", status: 200, account: evidenceAccountA, url: evidenceBookURL},
		{sequence: 44, method: "GET", status: 200, account: evidenceAccountB, url: evidenceMeURL},
	}
	c, _ := evidenceCall(t, "call-validate", "bola", requests)
	c.ClaimedAttemptRef = "attempt-42"
	if err := c.Validate(); err != nil {
		t.Fatalf("맞는 지목이 거절됨: %v", err)
	}
	for name, edit := range map[string]func(*db.DiagnosticCandidate){
		"없는 시도":    func(c *db.DiagnosticCandidate) { c.ClaimedAttemptRef = "attempt-1" },
		"다른 요청 경로": func(c *db.DiagnosticCandidate) { c.ClaimedAttemptRef = "attempt-44" },
		"메서드 다름":   func(c *db.DiagnosticCandidate) { c.ClaimedMethod = "POST" },
		"주장 없음":    func(c *db.DiagnosticCandidate) { c.ClaimedMethod, c.ClaimedPath = "", "" },
		"공백 든 참조":  func(c *db.DiagnosticCandidate) { c.ClaimedAttemptRef = "attempt 42" },
	} {
		bad := c
		edit(&bad)
		if bad.Validate() == nil {
			t.Errorf("%s: 어긋난 지목이 통과함", name)
		}
	}
}
