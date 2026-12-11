package report

import (
	"strings"
	"testing"

	"github.com/Autumn-27/artex/diagnosis"
)

// 실행 결과 한 줄은 화면과 같은 문구이고, 기록이 없거나 틀리면 완료·발견 없음으로 바꾸지 않는다(계약 §4·§5-5).
func TestDiagnosticRunText(t *testing.T) {
	completed := func(r diagnosis.RunResult) *DiagnosticRun {
		return &DiagnosticRun{State: DiagnosticRunCompleted, Result: &r}
	}
	for _, tc := range []struct {
		name string
		run  *DiagnosticRun
		want string
	}{
		{"none", nil, "저장된 실행 종료 기록 없음(실행 결과를 확인하지 못함)"},
		{"complete", completed(diagnosis.RunResult{Outcome: diagnosis.OutcomeComplete, IntentOutcomes: diagnosis.IntentOutcomes{Done: 2}}), "계획한 작업 모두 마감"},
		{"complete-policy", completed(diagnosis.RunResult{Outcome: diagnosis.OutcomeComplete, IntentOutcomes: diagnosis.IntentOutcomes{Done: 1, PolicyLimited: 1}}), "계획한 작업 모두 마감 · 정책상 검증 안 됨 1"},
		// 목표 달성으로 작업이 끝나 멈춘 작업은 남은 작업이 아니라 complete에 따로 보인다(#875 발견 6).
		{"complete-goal-met", completed(diagnosis.RunResult{Outcome: diagnosis.OutcomeComplete, IntentOutcomes: diagnosis.IntentOutcomes{Done: 1, GoalMet: 2}}), "계획한 작업 모두 마감 · 목표 달성(계획자 판단)으로 중단 2"},
		{"partial", completed(diagnosis.RunResult{Outcome: diagnosis.OutcomePartial, IntentOutcomes: diagnosis.IntentOutcomes{Done: 1, Incomplete: 2, Stopped: 1, Unknown: 1}}), "일부 완료 · 남은 작업 3 · 결과 불명 1"},
		{"partial-unknown-only", completed(diagnosis.RunResult{Outcome: diagnosis.OutcomePartial, IntentOutcomes: diagnosis.IntentOutcomes{Done: 1, Unknown: 1}}), "일부 완료 · 결과 불명 1"},
		{"no-intents-budget", completed(diagnosis.RunResult{Outcome: diagnosis.OutcomeNoIntents, ClosingReason: diagnosis.ClosingBudgetLimited}), "시도한 계획 없음(검사 안 함) · 예산 상한에서 마감 · 찾은 후보는 보존"},
		{"completed-old-record", &DiagnosticRun{State: DiagnosticRunCompleted}, "완료(작업별 실행 결과 기록 없음)"},
		{"completed-inconsistent", completed(diagnosis.RunResult{Outcome: diagnosis.OutcomeComplete, IntentOutcomes: diagnosis.IntentOutcomes{Incomplete: 1}}), "실행 결과를 확인할 수 없음"},
		{"cancelled", &DiagnosticRun{State: DiagnosticRunCancelled, Result: &diagnosis.RunResult{IntentOutcomes: diagnosis.IntentOutcomes{Done: 1, PolicyLimited: 1, Incomplete: 1, Unknown: 1}}}, "중지됨 · 끝난 2 / 끊긴 2"},
		{"cancelled-goal-met", &DiagnosticRun{State: DiagnosticRunCancelled, Result: &diagnosis.RunResult{IntentOutcomes: diagnosis.IntentOutcomes{Done: 1, GoalMet: 2, Stopped: 4}}}, "중지됨 · 끝난 1 · 목표 달성(계획자 판단)으로 중단 2 / 끊긴 4"},
		{"cancelled-no-counts", &DiagnosticRun{State: DiagnosticRunCancelled}, "중지됨"},
		{"failed", &DiagnosticRun{State: DiagnosticRunFailed}, "실패(정상 마감되지 않음)"},
		{"closure-failed", &DiagnosticRun{State: DiagnosticRunClosureFailed}, "실행 마감 확인 실패(실행 결과를 확인하지 못함)"},
		{"unreadable", &DiagnosticRun{}, "실행 결과를 확인할 수 없음"},
	} {
		if got := DiagnosticRunText(tc.run); got != tc.want {
			t.Fatalf("%s: %q", tc.name, got)
		}
	}
}

// HTML·DOCX 모두 요약 장에 실행 결과 한 줄을 싣는다.
func TestDiagnosticExportsCarryRunResult(t *testing.T) {
	in := diagnosticFixture()
	in.Run = &DiagnosticRun{State: DiagnosticRunCompleted, Result: &diagnosis.RunResult{Outcome: diagnosis.OutcomePartial, IntentOutcomes: diagnosis.IntentOutcomes{Done: 1, Incomplete: 1}}}
	want := "실행 결과: 일부 완료 · 남은 작업 1"
	html, err := DiagnosticHTML(in)
	if err != nil || !strings.Contains(string(html), want) {
		t.Fatalf("html err=%v", err)
	}
	docx, err := DiagnosticDOCX(in)
	if err != nil || !strings.Contains(string(readWord(t, docx)["word/document.xml"]), want) {
		t.Fatalf("docx err=%v", err)
	}
	in.Run = nil
	html, err = DiagnosticHTML(in)
	if err != nil || !strings.Contains(string(html), "실행 결과: 저장된 실행 종료 기록 없음") {
		t.Fatal("missing run record not stated", err)
	}
}

// 목표 결론 한 줄(계약 model-login-attempts §5-1): 달성·판단 불가·결론 없음 수와 판단 불가 목표의 유형·사유를 쓰고, 판단 불가가
// 취약점 없음이 아니라고 적는다. 목표가 없으면 줄을 싣지 않는다. HTML·DOCX 모두 싣는다.
func TestDiagnosticGoalText(t *testing.T) {
	if DiagnosticGoalText(nil) != "" || DiagnosticGoalText(&DiagnosticGoals{}) != "" {
		t.Fatal("목표 없이 줄을 씀")
	}
	got := DiagnosticGoalText(&DiagnosticGoals{Total: 3, Met: 1, Unresolved: 2, UnresolvedGoals: []DiagnosticUnresolvedGoal{{"idor", "test_accounts_unavailable"}, {"access_control", "unknown"}}})
	want := "목표 3개: 달성(계획자 판단) 1 · 판단 불가 2 · 결론 없음 0(IDOR: 인증 가능한 시험 계정 부족, 접근통제: 사유 확인 불가). 판단 불가는 시험하지 못했다는 뜻이며 취약점이 없다는 뜻이 아닙니다."
	if got != want {
		t.Fatalf("got %q", got)
	}
	got = DiagnosticGoalText(&DiagnosticGoals{Total: 2, Unresolved: 2, UnresolvedGoals: []DiagnosticUnresolvedGoal{{"other", "coverage_record_incomplete"}, {"other", "coverage_check_unavailable"}}})
	if !strings.Contains(got, "그 밖의 유형: 시험 범위 기록 미완(같은 거절 반복)") || !strings.Contains(got, "그 밖의 유형: 시험 범위 확인 불가(같은 거절 반복)") || !strings.Contains(got, "취약점이 없다는 뜻이 아닙니다") {
		t.Fatalf("시험 범위 미결 줄 %q", got)
	}
	if got := DiagnosticGoalText(&DiagnosticGoals{Total: 2, Met: 1, Open: 1}); got != "목표 2개: 달성(계획자 판단) 1 · 판단 불가 0 · 결론 없음 1." {
		t.Fatalf("미결 없는 줄 %q", got)
	}
	in := diagnosticFixture()
	in.Goals = &DiagnosticGoals{Total: 3, Met: 1, Unresolved: 2, UnresolvedGoals: []DiagnosticUnresolvedGoal{{"idor", "test_accounts_unavailable"}, {"access_control", "unknown"}}}
	html, err := DiagnosticHTML(in)
	if err != nil || !strings.Contains(string(html), "판단 불가 2 · 결론 없음 0(IDOR: 인증 가능한 시험 계정 부족") {
		t.Fatalf("html err=%v", err)
	}
	docx, err := DiagnosticDOCX(in)
	if err != nil || !strings.Contains(string(readWord(t, docx)["word/document.xml"]), "판단 불가 2 · 결론 없음 0(IDOR: 인증 가능한 시험 계정 부족") {
		t.Fatalf("docx err=%v", err)
	}
	in.Goals = nil
	html, err = DiagnosticHTML(in)
	if err != nil || strings.Contains(string(html), "달성(계획자 판단)") {
		t.Fatal("목표 없이 목표 줄을 씀", err)
	}
}

// 시험 범위 반복 거절로 미결이 된 목표는 시험하지 못한 표면(메서드·경로·시험하지 않은 유형)과 잘린 수를 HTML·DOCX 보고서에
// 싣는다(작업 54, 최민준 #1240 조건 1). 확인하지 못한 거절은 원인을 싣는다. 시험 범위 하한(D11) 목록도 같은 모양으로 싣는다.
func TestDiagnosticCoverageGapSections(t *testing.T) {
	goals := &DiagnosticGoals{Total: 2, Unresolved: 2, UnresolvedGoals: []DiagnosticUnresolvedGoal{{"other", "coverage_record_incomplete"}, {"other", "coverage_check_unavailable"}},
		CoverageGaps: []DiagnosticCoverageGaps{
			{Class: "other", Reason: "coverage_record_incomplete", Repeats: 3,
				Uncovered: []DiagnosticCoverageGapSurface{{Method: "GET", Path: "/api/items/42", Missing: []string{"injection", "mass_assignment"}}}, UncoveredTotal: 205,
				Unsent: []DiagnosticCoverageGapSurface{{Method: "POST", Path: "/api/login"}}, UnsentTotal: 1,
				Unregistered: []DiagnosticCoverageGapSurface{{Method: "PUT", Path: "/api/orders/7"}, {Method: "POST"}}, UnregisteredTotal: 2,
				ObjectNoSession: []DiagnosticCoverageGapSurface{{Method: "GET", Path: "/api/items/{id}"}}, ObjectNoSessionTotal: 3,
				ObjectSingleProbe: []DiagnosticCoverageGapSurface{{Method: "GET", Path: "/api/orders/{id}"}}, ObjectSingleProbeTotal: 1,
				InjectionNoBaseline: []DiagnosticCoverageGapSurface{{Method: "POST", Path: "/api/coupon/validate"}}, InjectionNoBaselineTotal: 1},
			{Class: "other", Reason: "coverage_check_unavailable", Repeats: 3, Cause: "records_unreadable"},
		}}
	sections := DiagnosticCoverageGapSections(goals)
	if len(sections) != 7 || sections[0].Omitted != 204 || len(sections[0].Items) != 1 ||
		sections[0].Items[0] != "GET /api/items/42 — 시험하지 않은 유형: 주입(SQL·NoSQL·서버 측 코드·OS 명령), 대량 할당" ||
		!strings.Contains(sections[0].Title, "시험하지 않은 유형이 남은 표면 205개") || !strings.Contains(sections[1].Title, "이 회차에 닿은 진단 요청이 없는 표면(보내지 않았거나 모두 형식 거절) 1개") ||
		sections[2].Items[0] != "PUT /api/orders/7" || sections[2].Items[1] != "POST (경로를 남기지 않은 요청)" ||
		!strings.Contains(sections[3].Title, "객체 ID를 받는데 시험 계정 세션으로 보낸 진단 요청이 없는 표면 3개") || sections[3].Omitted != 2 || sections[3].Items[0] != "GET /api/items/{id}" ||
		!strings.Contains(sections[4].Title, "시험 계정 하나·URL 하나로만 요청한 표면 1개") || sections[4].Items[0] != "GET /api/orders/{id}" ||
		!strings.Contains(sections[5].Title, "정상 처리 응답(대조)이 없는 입력 표면 1개") || sections[5].Items[0] != "POST /api/coupon/validate" ||
		!strings.Contains(sections[6].Title, "시험 범위 기록 읽기 실패") || len(sections[6].Items) != 0 {
		t.Fatalf("sections %+v", sections)
	}
	if DiagnosticCoverageGapSections(nil) != nil || DiagnosticCoverageGapSections(&DiagnosticGoals{Total: 1, Met: 1}) != nil {
		t.Fatal("목록 없이 묶음을 만듦")
	}
	in := diagnosticFixture()
	in.Goals = goals
	html, err := DiagnosticHTML(in)
	if err != nil || !strings.Contains(string(html), "<li>GET /api/items/42 — 시험하지 않은 유형") || !strings.Contains(string(html), "이 밖에 204개는 기록 상한을 넘어") {
		t.Fatalf("html err=%v", err)
	}
	docx, err := DiagnosticDOCX(in)
	doc := string(readWord(t, docx)["word/document.xml"])
	if err != nil || !strings.Contains(doc, "- POST /api/login") || !strings.Contains(doc, "이 밖에 204개는 기록 상한을 넘어") {
		t.Fatalf("docx err=%v", err)
	}
}
