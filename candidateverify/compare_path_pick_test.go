package candidateverify

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
)

// 합성 URL digest: 책 하나 조회 경로에 질의가 붙은 요청 둘(…?view=1, …?view=2). 실제 회차 값이 아니다.
var (
	evidenceBookQuery1URL = strings.Repeat("8", 64)
	evidenceBookQuery2URL = strings.Repeat("9", 64)
)

// 근거 고르기는 시도 지목 칸이 없는 후보도 질의가 붙은 요청을 질의 뺀 비교용 경로(RequestComparePath)로 주장과 맞춘다(이슈 #1214).
// 짝 고르기·같은 요청 반복·주장 요청 고르기가 모두 같은 경로를 보고, 질의가 다른 요청(다른 URL)은 지금처럼 묶지 않는다.
func TestSelectedEvidenceComparePathWithoutAttemptRef(t *testing.T) {
	const bola = "IDOR/BOLA (Broken Object Level Authorization)"
	keys := []string{"report_id"}
	store := func(requests []evidenceRequest, claimPath string, edit func(*e2runner.TrustedResult)) (StoredObservationV2, bool) {
		t.Helper()
		c, call := evidenceCall(t, "call-query", bola, requests)
		c.ClaimedPath = claimPath
		if edit != nil {
			call.Call = e2proxy.CloneCallResult(call.Call)
			edit(&call)
		}
		row, ok := storedAttempts(t, c, []e2runner.TrustedResult{call}, c)["call-query"]
		if ok && !CandidateOwnsStoredObservation(c, row, true) {
			t.Fatalf("고른 행이 그 후보에 결속되지 않음: %+v", row)
		}
		return row, ok
	}

	// 질의 ID 객체(12/8 crAPI 정비 보고서 모양): A가 report1을 읽고, B가 A의 값을 실어 같은 URL을 읽었다. 짝은 하나다.
	pairOnce := []evidenceRequest{
		{sequence: 1, method: "POST", status: 200, url: evidenceLoginURL, login: true},
		{sequence: 2, method: "GET", status: 200, account: evidenceAccountA, url: evidenceReport1URL, queryKeys: keys},
		{sequence: 3, method: "GET", status: 200, account: evidenceAccountB, url: evidenceReport1URL, valueOwner: evidenceAccountA, queryKeys: keys},
	}
	row, ok := store(pairOnce, evidenceReportPath, nil)
	if !ok || row.EvidencePick != EvidencePickPair || row.Source.Observation.AttemptRef != "attempt-3" {
		t.Fatalf("질의 요청 짝을 비교용 경로로 고르지 않음: ok=%v row=%+v", ok, row)
	}
	// 비교용 경로는 고르기에만 쓰고 저장 행(후보 검증 모델 입력으로 감)에는 싣지 않는다(makeSource). 실제 경로 칸도 E②대로 비었다.
	if o := row.Source.Observation; o.RequestPath != "" || o.RequestComparePath != "" || o.Method != "GET" {
		t.Fatalf("저장 관찰의 경로 칸: request_path=%q compare=%q", o.RequestPath, o.RequestComparePath)
	}
	// 주장 경로가 비교용 경로와 다르면 고르지 않는다(주장 자원과 같은 요청만).
	if row, ok := store(pairOnce, "/app/reports/other", nil); ok {
		t.Fatalf("비교용 경로와 다른 주장으로 %+v가 저장됨", row)
	}
	// 비교용 경로 칸이 생기기 전 회차(또는 보호 값이 든 경로): 질의 요청에 경로 기록이 없어 지금처럼 고르지 않는다.
	noCompare := func(c *e2runner.TrustedResult) {
		for i := range c.Call.Observations {
			if c.Call.Observations[i].RequestPath == "" {
				c.Call.Observations[i].RequestComparePath = ""
			}
		}
	}
	if row, ok := store(pairOnce, evidenceReportPath, noCompare); ok {
		t.Fatalf("경로 기록 없는 질의 요청에서 %+v가 저장됨", row)
	}

	// 같은 질의 URL을 B가 두 번 보낸 짝은 같은 요청 반복으로 첫째를 고른다.
	repeat := append(append([]evidenceRequest(nil), pairOnce...),
		evidenceRequest{sequence: 4, method: "GET", status: 200, account: evidenceAccountB, url: evidenceReport1URL, valueOwner: evidenceAccountA, queryKeys: keys})
	if row, ok := store(repeat, evidenceReportPath, nil); !ok || row.EvidencePick != EvidencePickPairRepeat || row.Source.Observation.AttemptRef != "attempt-3" || row.EvidenceGroupSize != 2 {
		t.Fatalf("질의 요청 반복의 첫째: ok=%v row=%+v", ok, row)
	}

	// 짝이 없을 때: 경로 ID 객체(선언 틀에 맞는 책 경로)에 모델이 질의를 덧붙인 귀속 2xx 요청(12/9 crAPI 주문 모양)은 주장 요청으로
	// 고른다. 소유와 같은 객체 여부는 후속 검토 준비가 따로 본다(경로 ID 객체에 질의가 있으면 읽기 기반으로 묶지 않음).
	evidencePathOverride(t, evidenceBookQuery1URL, evidenceBookPath)
	evidencePathOverride(t, evidenceBookQuery2URL, evidenceBookPath)
	viewKeys := []string{"view"}
	claimOnce := []evidenceRequest{
		{sequence: 1, method: "POST", status: 200, url: evidenceLoginURL, login: true},
		{sequence: 2, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookQuery1URL, queryKeys: viewKeys},
		{sequence: 3, method: "GET", status: 200, account: evidenceAccountB, url: evidenceListURL},
	}
	if row, ok := store(claimOnce, evidenceBookPath, nil); !ok || row.EvidencePick != EvidencePickClaim || row.Source.Observation.AttemptRef != "attempt-2" {
		t.Fatalf("질의 붙은 주장 요청을 고르지 않음: ok=%v row=%+v", ok, row)
	}
	// 같은 주장 경로에 URL이 둘 이상이면(질의 값 다름, 또는 질의 없는 요청과 질의 붙은 요청) 어느 객체인지 몰라 고르지 않는다.
	for name, extra := range map[string]evidenceRequest{
		"질의 값 다름":  {sequence: 4, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookQuery2URL, queryKeys: viewKeys},
		"질의 없는 요청": {sequence: 4, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL},
	} {
		if row, ok := store(append(append([]evidenceRequest(nil), claimOnce...), extra), evidenceBookPath, nil); ok {
			t.Errorf("%s: URL 둘인 주장 경로에서 %+v가 저장됨", name, row)
		}
	}
	// 같은 질의 URL을 두 번 보냈으면 같은 객체라 가장 앞 시도를 고른다.
	same := append(append([]evidenceRequest(nil), claimOnce...),
		evidenceRequest{sequence: 4, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookQuery1URL, queryKeys: viewKeys})
	if row, ok := store(same, evidenceBookPath, nil); !ok || row.EvidencePick != EvidencePickClaim || row.Source.Observation.AttemptRef != "attempt-2" {
		t.Fatalf("같은 질의 URL 둘의 가장 앞 시도: ok=%v row=%+v", ok, row)
	}
	// 귀속 2xx가 아니면 비교용 경로가 맞아도 고르지 않는다.
	if row, ok := store(claimOnce, evidenceBookPath, func(c *e2runner.TrustedResult) { c.Call.Observations[1].StatusCode = http.StatusForbidden }); ok {
		t.Fatalf("403 질의 요청에서 %+v가 저장됨", row)
	}
}

// 비교용 경로 칸이 생기기 전 회차는 실제 경로 칸만 있다. 그 기록도 지금처럼 실제 경로로 고른다(비교용 경로만 보지 않는다).
func TestSelectedEvidenceRequestPathWithoutComparePath(t *testing.T) {
	c, call := evidenceCall(t, "call-old", "IDOR/BOLA (Broken Object Level Authorization)", []evidenceRequest{
		{sequence: 1, method: "GET", status: 200, account: evidenceAccountA, url: evidenceBookURL},
		{sequence: 2, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL, valueOwner: evidenceAccountA},
	})
	call.Call = e2proxy.CloneCallResult(call.Call)
	for i := range call.Call.Observations {
		call.Call.Observations[i].RequestComparePath = ""
	}
	got, ok := pickAt(SelectedEvidenceAttempts([]db.DiagnosticCandidate{c}, []e2runner.TrustedResult{call}, evidenceObjectLevel, FunctionLevelCandidate, evidenceDeclaredObject), "call-old")
	if !ok || got.By != EvidencePickPair || got.AttemptRef != "attempt-2" {
		t.Fatalf("옛 기록의 실제 경로 짝을 고르지 않음: %+v %v", got, ok)
	}
	claim := []e2proxy.HTTPObservation{call.Call.Observations[1], call.Call.Observations[1]}
	claim[0].AttemptRef, claim[0].URLValueAccountRefs, claim[1].AttemptRef, claim[1].Method = "a1", nil, "a2", "POST"
	if attempt := claimedRequestAttempt(e2runner.TrustedResult{Call: e2proxy.CallResult{Observations: claim}}, "GET", evidenceBookPath); attempt != "a1" {
		t.Fatalf("옛 기록의 주장 요청: %q", attempt)
	}
}

// 기능 수준 후보도 지목 없이 질의 붙은 주장 요청을 비교용 경로로 고른다(12/10 crAPI 관리자 계열 조회 모양).
func TestFunctionEvidenceComparePathWithoutAttemptRef(t *testing.T) {
	const claimPath = "/workshop/api/mechanic/mechanic_report"
	req := func(attempt, digest string, status int) e2proxy.HTTPObservation {
		return e2proxy.HTTPObservation{AttemptRef: attempt, Method: "GET", RequestComparePath: claimPath, RequestQueryKeys: []string{"report_id"},
			RequestAccountRef: "rev-b", RequestURLDigest: digest, ForwardAttempted: true, ResponseComplete: true, StatusCode: status}
	}
	other := e2proxy.HTTPObservation{AttemptRef: "o1", Method: "GET", RequestPath: "/x", RequestComparePath: "/x", RequestAccountRef: "rev-b",
		RequestURLDigest: "digest-o1", ForwardAttempted: true, ResponseComplete: true, StatusCode: http.StatusOK}
	function := func(db.DiagnosticCandidate) bool { return true }
	pick := func(observations ...e2proxy.HTTPObservation) (EvidencePick, bool) {
		c := db.DiagnosticCandidate{ID: 7, CallRef: "call-f", ClaimedMethod: "GET", ClaimedPath: claimPath}
		calls := []e2runner.TrustedResult{{Call: e2proxy.CallResult{CallRef: "call-f", Observations: observations}}}
		got, ok := pickAt(SelectedEvidenceAttempts([]db.DiagnosticCandidate{c}, calls, nil, function, nil), "call-f")
		return got, ok
	}
	if got, ok := pick(other, req("a1", "digest-a", http.StatusOK)); !ok || got.By != EvidencePickFunctionClaim || got.AttemptRef != "a1" {
		t.Fatalf("질의 붙은 기능 주장 요청을 고르지 않음: %+v %v", got, ok)
	}
	if got, ok := pick(other, req("a1", "digest-a", http.StatusOK), req("a2", "digest-b", http.StatusOK)); ok {
		t.Fatalf("질의 값이 다른 기능 주장 요청 둘에서 고름: %+v", got)
	}
}
