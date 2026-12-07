package agent

import (
	"encoding/json"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
)

// 주장 자원 칸(claimed_method·claimed_path, 사용자 결정 2026-12-07): 후보가 어느 요청에 관한 것인지 모델이 적는다. 없거나 형식이
// 틀려도 후보는 저장한다(거절하면 모델이 다시 내지 않을 때 원래 남던 후보를 잃는다). 주장 없이 저장된 객체 수준 후보는 원본 관찰이
// 없어 후속 검토로 이어지지 않는다는 것만 알려 준다. 내용이 맞는지는 도구가 보지 않는다(회차 마감이 E② 짝 기록과 맞춰 본다).
// 모델이 칸을 얼마나 채웠는지는 진단 로그(candidate_claim_checked)로 센다.
func TestE2DiagnosticCandidateClaimedResource(t *testing.T) {
	execution, _, binding := e2WorkerFixture(t)
	log, err := diagnosticlog.Create(t.TempDir(), "run", binding.TaskID, binding.RunRef)
	if err != nil {
		t.Fatal(err)
	}
	ctx := WithRunInfo(diagnosticlog.With(t.Context(), log), RunInfo{TaskID: binding.TaskID, IntentID: binding.IntentID})
	state := &e2HTTPToolState{}
	state.observeDiagnostic(execution, 22, "curl a; curl b", e2runner.Result{ToolOutput: "two responses", Trusted: e2runner.TrustedResult{
		Execution: execution.SnapshotForIntent(22), Classification: "completed",
		Call: e2proxy.CallResult{IntentID: 22, CallRef: "multi-call", Final: true, AuditComplete: true}}})
	store := &candidateMemoryStore{}
	tool := newE2DiagnosticCandidateTool(store, binding, state)
	var wantReasons []string
	// submit은 후보를 하나 내고, 저장된 후보와 도구가 돌려준 글을 준다. 어떤 경우에도 후보는 저장돼야 한다.
	submit := func(vulnClass, name, extra, wantReason string) (db.DiagnosticCandidate, string) {
		t.Helper()
		before := len(store.candidates)
		result, err := tool.Call(ctx, json.RawMessage(`{"call_ref":"multi-call","vulnclass":"`+vulnClass+`","name":"`+name+`","summary":"관찰"`+extra+`}`), nil)
		if err != nil || result.IsError || len(store.candidates) != before+1 {
			t.Fatalf("%s: 후보를 잃음 err=%v isError=%v text=%s", name, err, result.IsError, result.Flatten())
		}
		c := store.candidates[before]
		if c.Validate() != nil {
			t.Fatalf("%s: 저장된 후보가 유효하지 않음: %+v", name, c)
		}
		wantReasons = append(wantReasons, wantReason)
		return c, result.Flatten()
	}
	// 객체 수준 후보가 두 칸을 채움: 주장 자원이 남는다. 메서드는 대문자로 맞춘다.
	c, text := submit("IDOR/BOLA", "책 교차 계정 조회", `,"claimed_method":"get","claimed_path":"/books/v1/quartz-atlas"`, "candidate_claim_object_filled")
	if c.ClaimedMethod != "GET" || c.ClaimedPath != "/books/v1/quartz-atlas" || strings.Contains(text, "claimed_") {
		t.Fatalf("주장 자원이 저장되지 않음: %q %q text=%s", c.ClaimedMethod, c.ClaimedPath, text)
	}
	// 객체 수준 후보가 칸 없이 옴: 저장은 하고(주장 없음), 후속 검토로 못 이어진다고 알려 준다.
	c, text = submit("IDOR/BOLA", "칸 없는 교차 계정 조회", ``, "candidate_claim_object_missing")
	if c.ClaimedMethod != "" || c.ClaimedPath != "" || !strings.Contains(text, "cannot continue to follow-up review") {
		t.Fatalf("칸 없는 객체 수준 후보: %q %q text=%s", c.ClaimedMethod, c.ClaimedPath, text)
	}
	c, _ = submit("IDOR/BOLA", "null 칸", `,"claimed_method":null,"claimed_path":null`, "candidate_claim_object_missing")
	if c.ClaimedMethod != "" || c.ClaimedPath != "" {
		t.Fatalf("null 칸이 주장으로 남음: %+v", c)
	}
	// 형식이 틀린 칸: 후보는 저장하고 칸만 버린다(한쪽만 있어도 둘 다 버린다).
	for name, extra := range map[string]string{
		"메서드만":     `,"claimed_method":"GET"`,
		"경로만":      `,"claimed_path":"/books/v1/quartz-atlas"`,
		"숫자":       `,"claimed_method":"GET","claimed_path":7`,
		"빈 경로":     `,"claimed_method":"GET","claimed_path":""`,
		"상대 경로":    `,"claimed_method":"GET","claimed_path":"books/v1/quartz-atlas"`,
		"호스트 포함":   `,"claimed_method":"GET","claimed_path":"http://target/books/v1/quartz-atlas"`,
		"질의 포함":    `,"claimed_method":"GET","claimed_path":"/books/v1/quartz-atlas?x=1"`,
		"공백 든 경로":  `,"claimed_method":"GET","claimed_path":"/books/v1/quartz atlas"`,
		"메서드 아님":   `,"claimed_method":"GET /books","claimed_path":"/books/v1/quartz-atlas"`,
		"너무 긴 경로":  `,"claimed_method":"GET","claimed_path":"/` + strings.Repeat("a", db.MaxCandidateClaimPathBytes) + `"`,
		"너무 긴 메서드": `,"claimed_method":"` + strings.Repeat("A", 17) + `","claimed_path":"/books/v1/quartz-atlas"`,
	} {
		c, text := submit("IDOR/BOLA", "형식 틀린 칸 "+name, extra, "candidate_claim_object_invalid")
		if c.ClaimedMethod != "" || c.ClaimedPath != "" || !strings.Contains(text, "were not recorded") {
			t.Fatalf("%s: 형식 틀린 주장이 남았거나 알림이 없음: %q %q text=%s", name, c.ClaimedMethod, c.ClaimedPath, text)
		}
	}
	// 그 밖 유형: 칸이 없으면 아무 말 없이 저장하고, 있으면 남기고, 형식이 틀리면 칸만 버린다.
	if c, text := submit("sql_injection", "칸 없는 후보", ``, "candidate_claim_other_missing"); c.ClaimedMethod != "" || strings.Contains(text, "claimed_") {
		t.Fatalf("그 밖 유형 후보(칸 없음): %+v text=%s", c, text)
	}
	if c, _ := submit("sql_injection", "칸 있는 후보", `,"claimed_method":"POST","claimed_path":"/users/v1/login"`, "candidate_claim_other_filled"); c.ClaimedMethod != "POST" || c.ClaimedPath != "/users/v1/login" {
		t.Fatalf("그 밖 유형 후보의 주장 자원: %q %q", c.ClaimedMethod, c.ClaimedPath)
	}
	if c, text := submit("sql_injection", "칸 형식 틀린 후보", `,"claimed_method":"GET","claimed_path":"/users/v1/x?id=1"`, "candidate_claim_other_invalid"); c.ClaimedMethod != "" || !strings.Contains(text, "were not recorded") {
		t.Fatalf("그 밖 유형 후보(형식 틀림): %+v text=%s", c, text)
	}
	// 도구 스키마가 두 칸을 문자열로 알리고, 필수 목록에는 넣지 않는다. 객체 수준 후보는 꼭 채우라고 설명에 적는다.
	schema := tool.InputSchema()
	for _, key := range []string{"claimed_method", "claimed_path"} {
		property, ok := schema["properties"].(map[string]any)[key].(map[string]any)
		if !ok || property["type"] != "string" || !strings.Contains(property["description"].(string), "Always fill this in for IDOR/BOLA") ||
			!strings.Contains(property["description"].(string), "follow-up review") {
			t.Fatalf("스키마에 %s 칸이 없거나 안내가 없음: %+v", key, property)
		}
	}
	for _, required := range schema["required"].([]string) {
		if strings.HasPrefix(required, "claimed_") {
			t.Fatalf("주장 자원 칸이 스키마 필수 목록에 들어감: %v", schema["required"])
		}
	}
	if description := tool.Description(); !strings.Contains(description, "For IDOR/BOLA candidates always fill both in") {
		t.Fatalf("도구 설명에 안내가 없음: %s", description)
	}
	// 진단 로그: 후보 제출마다 candidate_claim_checked 한 줄, 사유 코드에 종류와 상태. 로그 자체는 불완전·오류로 표시되지 않는다.
	if err := log.Close(); err != nil || log.Err() != nil || log.Incomplete() {
		t.Fatalf("진단 로그 상태: close=%v err=%v incomplete=%v", err, log.Err(), log.Incomplete())
	}
	raw, err := os.ReadFile(log.Path())
	if err != nil {
		t.Fatal(err)
	}
	var gotReasons []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var e diagnosticlog.Event
		if json.Unmarshal([]byte(line), &e) != nil {
			t.Fatal("진단 로그 줄이 JSON이 아님")
		}
		if e.Event == "candidate_claim_checked" {
			// 호출 참조는 로그에 digest로 남는다(후보 단위로 묶어 셀 때 쓴다).
			if e.Status != "completed" || e.Stage != "candidate_storage" || e.CallRef == "" || e.CallRef == "multi-call" || e.Tool != "submit_diagnostic_candidate" {
				t.Fatalf("candidate_claim_checked 줄: %+v", e)
			}
			gotReasons = append(gotReasons, e.ReasonCode)
		}
	}
	sort.Strings(gotReasons)
	sort.Strings(wantReasons)
	if strings.Join(gotReasons, ",") != strings.Join(wantReasons, ",") {
		t.Fatalf("주장 칸 진단 로그 사유:\n got %v\nwant %v", gotReasons, wantReasons)
	}
}

func TestValidCandidateClaim(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		want         bool
	}{
		{"GET", "/books/v1/quartz-atlas", true}, {"DELETE", "/a", true}, {"GET", "/books/v1/Quartz%20Atlas", true}, {"GET", "/", true},
		{"", "/a", false}, {"GET", "", false}, {"get", "/a", false}, {"GET ", "/a", false}, {"G3T", "/a", false},
		{"GET", "a", false}, {"GET", "/a b", false}, {"GET", "/a?b=1", false}, {"GET", "/a#b", false}, {"GET", "/a\n", false},
		{"GET", "/a\x00", false}, {"GET", "/" + strings.Repeat("a", db.MaxCandidateClaimPathBytes), false},
	} {
		if got := db.ValidCandidateClaim(tc.method, tc.path); got != tc.want {
			t.Fatalf("ValidCandidateClaim(%q, %q) = %v, 기대 %v", tc.method, tc.path, got, tc.want)
		}
	}
}
