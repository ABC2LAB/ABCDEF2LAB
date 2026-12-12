package agent

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
)

// 세션 처리·요청 위조·보안 설정·데이터 노출(작업 73 A4)은 시험 범위 장부의 유형이고, 기록 도구 설명이 각 유형을 적는다(모델이
// 유형 이름만 보고 뜻을 짐작하지 않게).
func TestCoverageKindsIncludeSessionAndConfiguration(t *testing.T) {
	for _, kind := range []string{"session_handling", "request_forgery", "security_config", "data_exposure"} {
		if !slices.Contains(coverageKinds, kind) {
			t.Fatalf("coverage kinds lack %q", kind)
		}
	}
	for _, kind := range coverageKinds {
		if !strings.Contains(coverageToolDescription, kind+" (") {
			t.Fatalf("record_coverage description does not explain %q", kind)
		}
	}
	if !strings.Contains(coverageToolDescription, "the session, request forgery, configuration and data exposure goal can be proved only after") {
		t.Fatal("record_coverage description does not name the session and configuration goal")
	}
	// 세션 처리는 받은 응답으로만 본다: 계정 세션을 여러 Worker가 같이 써서 로그아웃·새 로그인이 다른 Worker를 끊을 수 있다
	// (윤재상 #1298 P2).
	if !strings.Contains(coverageToolDescription, "without sending logout or extra login requests") ||
		strings.Contains(coverageToolDescription, "after logout") ||
		strings.Contains(coverageToolDescription, "value change at login") ||
		strings.Contains(coverageToolDescription, "value changing at login") {
		t.Fatal("record_coverage description asks for extra session-changing tests")
	}
}

// prove_goal의 장부 확인은 그 밖 유형 목표와 세션·설정 목표 둘에만 걸린다(IDOR·접근통제는 다른 확인).
func TestCoverageGoalClasses(t *testing.T) {
	for class, want := range map[string]bool{GoalClassOtherTypes: true, GoalClassSessionConfig: true, GoalClassIDOR: false, GoalClassAccessControl: false, "": false} {
		if coverageGoalClass(class) != want {
			t.Fatalf("coverageGoalClass(%q) = %v", class, !want)
		}
	}
}

// 실제 PostgreSQL에서: 세션·설정 목표도 같은 장부로 확인한다. 기록이 없으면 거절하고(그 밖 유형 목표와 같은 거절), 모든 유형을
// 기록하고 시도함 자산에 요청이 생기면 받는다.
func TestProveGoalChecksCoverageForSessionConfigGoal(t *testing.T) {
	pg := coveragePG(t)
	ctx := context.Background()
	f := newCoverageGoalFixture(t, pg, ctx, GoalSpec{VulnClass: GoalClassSessionConfig, Text: "Test session handling and configuration."})
	if f.session == 0 {
		t.Fatal("session and configuration goal not stored")
	}
	intentID, err := f.store.AddIntent(map[string]any{"summary": "Test session handling and input"}, 5, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	isErr, text := f.prove(t, ctx, f.session)
	if state, _ := f.goal(t, f.session); !isErr || !strings.Contains(text, "prove_goal refused for this coverage goal: ") || !strings.Contains(text, "session_handling") || state != "open" {
		t.Fatalf("uncovered session goal: %v %s %s", isErr, state, text)
	}
	f.recordFromIntent(t, intentID, []map[string]any{
		{"asset_ids": []int64{f.read}, "tried": []string{"session_handling", "injection"}, "not_applicable": allKindsExcept("session_handling", "injection")},
		{"asset_ids": []int64{f.static}, "tried": []string{}, "not_applicable": allKindsExcept()},
	})
	f.requests = []E2HTTPSentRequest{{Method: "GET", Path: "/api/items/42", Status: 200, IntentID: intentID}}
	if isErr, text := f.prove(t, ctx, f.session); isErr {
		t.Fatalf("covered session goal refused: %s", text)
	}
	if state, _ := f.goal(t, f.session); state != "met" {
		t.Fatalf("covered session goal state %s", state)
	}
	if isErr, text := f.prove(t, ctx, f.other); isErr {
		t.Fatalf("same record did not cover other-types goal: %s", text)
	}
	if state, _ := f.goal(t, f.other); state != "met" {
		t.Fatalf("covered other-types goal state %s", state)
	}
}

func TestCoverageRefusalStreaksArePerGoal(t *testing.T) {
	var streaks coverageRefusalStreaks
	v := coverageVerdict{refusal: "coverage incomplete", signature: "same records"}
	for i := 1; i <= coverageRefusalRepeatLimit; i++ {
		if got := decideCoverageGoal(&streaks, 11, v); got.repeats != i || (got.unresolved != "") != (i == coverageRefusalRepeatLimit) {
			t.Fatalf("first goal refusal %d: %+v", i, got)
		}
	}
	if got := decideCoverageGoal(&streaks, 12, v); got.repeats != 1 || got.unresolved != "" {
		t.Fatalf("second goal inherited first goal's refusals: %+v", got)
	}
}

// 세션·설정 목표의 진단 로그 유형은 그 밖 유형 목표와 다르다(미결 목록·보고서에서 겹치지 않게).
func TestCoverageGoalLogClass(t *testing.T) {
	if coverageGoalLogClass(GoalClassSessionConfig) != GoalLogClassSessionConfig || coverageGoalLogClass(GoalClassOtherTypes) != GoalLogClassOther ||
		GoalLogClassSessionConfig == GoalLogClassOther {
		t.Fatal("coverage goal log classes collide")
	}
}

// 실제 PostgreSQL에서: 세션·설정 목표도 같은 거절이 상한만큼 이어지면 미결로 닫고, 진단 로그 goal_closed에 그 밖 유형 목표와
// 다른 유형(session_config)을 남긴다.
func TestSessionConfigGoalClosesWithItsOwnLogClass(t *testing.T) {
	pg := coveragePG(t)
	logger, err := diagnosticlog.Create(t.TempDir(), "run", 7, "run")
	if err != nil {
		t.Fatal(err)
	}
	ctx := diagnosticlog.With(context.Background(), logger)
	f := newCoverageGoalFixture(t, pg, ctx, GoalSpec{VulnClass: GoalClassSessionConfig, Text: "Test session handling and configuration."})
	for i := 1; i < coverageRefusalRepeatLimit; i++ {
		if isErr, _ := f.prove(t, ctx, f.session); !isErr {
			t.Fatalf("refusal %d closed the goal", i)
		}
	}
	if isErr, text := f.prove(t, ctx, f.session); isErr {
		t.Fatalf("goal not closed unresolved: %s", text)
	}
	if state, reason := f.goal(t, f.session); state != db.GoalStateAbandoned || reason != GoalUnresolvedCoverageIncomplete {
		t.Fatalf("session goal state %s %s", state, reason)
	}
	if state, _ := f.goal(t, f.other); state != "open" {
		t.Fatalf("other-types goal state %s", state)
	}
	if err := logger.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(logger.Path())
	if err != nil {
		t.Fatal(err)
	}
	var classes []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var e diagnosticlog.Event
		if json.Unmarshal([]byte(line), &e) != nil {
			t.Fatal("invalid event")
		}
		if e.Event == "goal_closed" {
			classes = append(classes, e.GoalClass)
		}
	}
	if !slices.Equal(classes, []string{GoalLogClassSessionConfig}) {
		t.Fatalf("goal_closed classes %v", classes)
	}
}
