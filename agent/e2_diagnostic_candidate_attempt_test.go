package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
)

// 후보가 근거 호출의 시도 하나를 지목하면(claimed_attempt_ref, 작업 72) 주장 메서드·경로는 그 시도에서 옮긴다. 12/10 3회차에
// 주장 경로와 실제 요청이 어긋나거나 같은 경로의 URL이 여럿이라 근거를 못 고른 후보가 있었다. 시도를 못 쓰면 적은 메서드·경로를
// 지금처럼 본다(후보는 잃지 않는다).
func TestCandidateClaimFromAttemptRef(t *testing.T) {
	f := newClaimFixtureWithoutLog(t)
	const object = `,"access_kind":"object_level"`
	isErr, text := f.submit("IDOR one", `,"claimed_attempt_ref":"attempt-/books/v1/other-book"`+object)
	if isErr || strings.Contains(text, "claim_needed") || strings.Contains(text, "was not used") {
		t.Fatalf("시도 지목 후보가 저장되지 않음: %s", text)
	}
	c := f.saved(1)
	if c.ClaimedAttemptRef != "attempt-/books/v1/other-book" || c.ClaimedMethod != "GET" || c.ClaimedPath != "/books/v1/other-book" {
		t.Fatalf("시도에서 주장을 옮기지 않음: %+v", c)
	}
	// 적은 메서드·경로가 시도와 다르면 시도 쪽이 맞다.
	isErr, text = f.submit("IDOR two", `,"claimed_attempt_ref":"attempt-/books/v1/quartz-atlas","claimed_method":"POST","claimed_path":"/books/v1/typo"`+object)
	if isErr || !strings.Contains(text, "were taken from the request that claimed_attempt_ref names") {
		t.Fatalf("시도와 다른 주장 안내 없음: %s", text)
	}
	if c := f.saved(2); c.ClaimedAttemptRef != "attempt-/books/v1/quartz-atlas" || c.ClaimedMethod != "GET" || c.ClaimedPath != "/books/v1/quartz-atlas" {
		t.Fatalf("시도와 다른 주장을 그대로 저장함: %+v", c)
	}
	// 모델이 주장 칸을 하나만 적거나 형식이 틀려도 시도에서 채우고 그 사실을 알린다.
	isErr, text = f.submit("IDOR malformed", `,"claimed_attempt_ref":"attempt-/books/v1/quartz-atlas","claimed_path":7`+object)
	if isErr || !strings.Contains(text, "were taken from the request that claimed_attempt_ref names") {
		t.Fatalf("형식 틀린 주장 교체 안내 없음: %s", text)
	}
	if c := f.saved(3); c.ClaimedAttemptRef != "attempt-/books/v1/quartz-atlas" || c.ClaimedPath != "/books/v1/quartz-atlas" {
		t.Fatalf("형식 틀린 주장이 교체되지 않음: %+v", c)
	}
	// 호출에 없는 시도는 쓰지 않고, 적은 주장이 맞으면 그것으로 저장한다.
	isErr, text = f.submit("IDOR three", `,"claimed_attempt_ref":"attempt-unknown"`+claimFilled+object)
	if isErr || !strings.Contains(text, "claimed_attempt_ref was not used") {
		t.Fatalf("쓰지 않은 시도 안내 없음: %s", text)
	}
	if c := f.saved(4); c.ClaimedAttemptRef != "" || c.ClaimedPath != "/books/v1/quartz-atlas" {
		t.Fatalf("호출 밖 시도를 저장함: %+v", c)
	}
	// 쓸 수 없는 시도만 내고 적은 주장도 없으면 칸이 빈 객체 수준 후보처럼 한 번 붙잡는다(시도로 주장을 채우지 않는다).
	isErr, text = f.submit("IDOR four", `,"claimed_attempt_ref":"attempt-/books/v1/quartz-atlas-single"`+object)
	if !isErr || !strings.Contains(text, "claim_needed") {
		t.Fatalf("근거 밖 시도로 주장을 채움: err=%v %s", isErr, text)
	}
}

// 질의가 붙은 요청은 E②가 request_path를 비우고 질의 뺀 비교용 경로는 모델 입력에서 뺀다. 그래서 질의 ID 객체 요청은 모델이
// 주장 경로를 베낄 칸이 없었다(12/10 crAPI 정비 보고서 후보 모양). 시도를 지목하면 숨겨 둔 비교용 경로를 주장 경로로 옮기고,
// 그 칸은 여전히 후보 근거·모델 입력에 싣지 않는다.
func TestCandidateClaimFromQueryAttempt(t *testing.T) {
	f := newClaimFixtureWithoutLog(t)
	query := func(attempt string) e2proxy.HTTPObservation {
		return e2proxy.HTTPObservation{Sequence: 9, AttemptRef: attempt, Method: "GET", Endpoint: "/app/reports", RuleRef: "approved-rule", Decision: "allowed",
			StatusCode: 200, ResponseComplete: true, ForwardAttempted: true, AuditComplete: true, RequestComparePath: "/app/reports"}
	}
	f.state.observeDiagnostic(f.execution, f.binding.IntentID, "curl", e2runner.Result{ToolOutput: "reports", Trusted: e2runner.TrustedResult{
		Execution: f.execution.SnapshotForIntent(f.binding.IntentID), Classification: "completed",
		Call: e2proxy.CallResult{IntentID: f.binding.IntentID, CallRef: "query-call", Final: true, AuditComplete: true, Observations: []e2proxy.HTTPObservation{query("q-1"), query("q-2")}}}})
	input := `{"call_ref":"query-call","vulnclass":"IDOR report","name":"합성 후보","summary":"관찰","access_kind":"object_level","claimed_attempt_ref":"q-2"}`
	result, err := f.tool.Call(f.ctx, json.RawMessage(input), nil)
	if err != nil || result.IsError {
		t.Fatalf("질의 요청 시도 지목 후보가 저장되지 않음: %v %s", err, result.Flatten())
	}
	c := f.saved(1)
	if c.ClaimedAttemptRef != "q-2" || c.ClaimedMethod != "GET" || c.ClaimedPath != "/app/reports" {
		t.Fatalf("질의 요청 시도에서 주장을 옮기지 않음: %+v", c)
	}
	if strings.Contains(c.Evidence, "request_compare_path") {
		t.Fatal("비교용 경로가 후보 근거에 실림")
	}
}

// 도구 설명·스키마가 시도 지목 칸을 알린다(모델이 모르면 쓰지 않는다).
func TestCandidateAttemptRefDescribed(t *testing.T) {
	f := newClaimFixtureWithoutLog(t)
	if !strings.Contains(f.tool.Description(), "Prefer claimed_attempt_ref: copy observations[].attempt_ref") || !strings.Contains(candidateClaimAsk, "claimed_attempt_ref") {
		t.Fatal("시도 지목 안내 없음")
	}
	raw, err := json.Marshal(f.tool.InputSchema())
	if err != nil || !strings.Contains(string(raw), `"claimed_attempt_ref"`) {
		t.Fatalf("스키마에 시도 지목 칸 없음: %v", err)
	}
}

// 같은 메서드·경로의 서로 다른 시도를 늦게 지목해도 중복 저장은 첫 시도를 유지한다.
// 도구 응답도 그 차이를 알려야 모델이 두 번째 시도가 저장됐다고 오해하지 않는다.
func TestCandidateAttemptRefLateDuplicate(t *testing.T) {
	execution, _, binding := e2WorkerFixture(t)
	state := &e2HTTPToolState{}
	store := &dedupingCandidateStore{}
	requests := []e2proxy.HTTPObservation{
		{AttemptRef: "same-path-1", Method: "GET", RequestPath: "/books/42"},
		{AttemptRef: "same-path-2", Method: "GET", RequestPath: "/books/42"},
	}
	state.observeDiagnostic(execution, binding.IntentID, "curl", e2runner.Result{Trusted: e2runner.TrustedResult{
		Execution: execution.SnapshotForIntent(binding.IntentID), Classification: "completed",
		Call: e2proxy.CallResult{IntentID: binding.IntentID, CallRef: "same-path-call", Final: true, AuditComplete: true, Observations: requests}}})
	submit := func(ref string) string {
		t.Helper()
		tool := newE2DiagnosticCandidateTool(store, binding, state)
		input := `{"call_ref":"same-path-call","vulnclass":"sql_injection","name":"합성 후보","summary":"관찰","claimed_attempt_ref":"` + ref + `"}`
		result, err := tool.Call(t.Context(), json.RawMessage(input), nil)
		if err != nil || result.IsError {
			t.Fatalf("후보 저장 실패: %v %s", err, result.Flatten())
		}
		return result.Flatten()
	}
	if text := submit("same-path-1"); strings.Contains(text, "stored record was not changed") {
		t.Fatalf("첫 후보가 중복으로 나옴: %s", text)
	}
	if text := submit("same-path-2"); !strings.Contains(text, "stored record was not changed") {
		t.Fatalf("다른 시도의 늦은 주장을 알리지 않음: %s", text)
	}
	if len(store.candidates) != 1 || store.candidates[0].ClaimedAttemptRef != "same-path-1" {
		t.Fatalf("중복 저장이 첫 시도를 바꿈: %+v", store.candidates)
	}
}
