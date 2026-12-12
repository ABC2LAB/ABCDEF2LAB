package agent

import (
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

// 형식 거절만 받은 시도함 자산은 요청 없는 자산과 다른 거절이다(같은 요청 수여도 signature가 다르다). 미결 기록에는 둘 다
// '닿은 요청 없는 시도함 표면'으로 남는다. Worker 지침은 형식 거절을 부정 결과로 보지 말고 고쳐 다시 보내라고 한다(작업 68 R7).
func TestCoverageRejectedOnlyIsNotReached(t *testing.T) {
	withoutCoverageProvenance(t)
	record := coverageRecord{Version: coverageRecordVersion, Entries: []coverageEntry{
		{AssetIDs: []int64{11}, Tried: []string{"injection"}, NotApplicable: allKindsExcept("injection")},
		{AssetIDs: []int64{12}, Tried: []string{"injection"}, NotApplicable: allKindsExcept("injection")},
		{AssetIDs: []int64{13}, NotApplicable: allKindsExcept()},
	}}
	store := &fakeCoverageStore{endpoints: coverageTestEndpoints(), facts: []*db.Node{coverageFact(t, record)}}
	ok := E2HTTPSentRequest{Method: "GET", Path: "/api/items/7", Status: 200}
	unsent := coverageGoalCheck(store, 7, sentRequests(ok, E2HTTPSentRequest{Method: "POST", Path: "/api/other", Status: 200}))
	rejected := coverageGoalCheck(store, 7, sentRequests(ok, E2HTTPSentRequest{Method: "POST", Path: "/api/login", Status: 422}))
	if !strings.Contains(unsent.refusal, "show no diagnostic request to them: asset 12") || strings.Contains(unsent.refusal, "rejected as malformed") {
		t.Fatalf("no-request refusal: %s", unsent.refusal)
	}
	if !strings.Contains(rejected.refusal, "rejected as malformed (HTTP 400, 415 or 422), so the tests did not reach what they target: asset 12") || strings.Contains(rejected.refusal, "show no diagnostic request") {
		t.Fatalf("rejected-only refusal: %s", rejected.refusal)
	}
	if unsent.signature == "" || unsent.signature == rejected.signature {
		t.Fatal("rejected-only and no-request refusals must not count as the same refusal")
	}
	// 요청 수가 같아도 형식 거절만 받은 자산 목록이 다르면 다른 거절이다(같은 거절 셈이 미결로 잘못 닫지 않게).
	both := coverageGoalCheck(store, 7, sentRequests(E2HTTPSentRequest{Method: "GET", Path: "/api/items/7", Status: 400}, E2HTTPSentRequest{Method: "POST", Path: "/api/login", Status: 422}))
	if !strings.Contains(both.refusal, "2 endpoint assets are recorded as tried, but every diagnostic request") || both.signature == rejected.signature {
		t.Fatalf("rejected list must drive the signature: %s", both.refusal)
	}
	gaps := coverageGapRecordOf(rejected, GoalUnresolvedCoverageIncomplete, coverageRefusalRepeatLimit)
	if gaps.UnsentTotal != 1 || len(gaps.Unsent) != 1 || gaps.Unsent[0].AssetID != 12 {
		t.Fatalf("rejected-only surface must stay in the unresolved list: %+v", gaps)
	}
	for _, want := range []string{"means the test never reached the logic it targets, so it is not a negative result", "send it again", "record the kind as untested"} {
		if !strings.Contains(e2HTTPDiagnosticPrompt, want) {
			t.Fatalf("진단 지침에 %q 없음", want)
		}
	}
	if !strings.Contains(coverageToolDescription, "rejected as malformed (HTTP 400, 415 or 422)") {
		t.Fatal("record_coverage 설명에 형식 거절 규칙 없음")
	}
}
