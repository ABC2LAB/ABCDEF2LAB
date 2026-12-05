package agent

import (
	"strings"
	"testing"
)

// 라운드 입력 머리말·바닥 규칙(docs/loop-restore-decision.md §4 의도 0개 규칙). 원본(비진단) 입력은 바이트 그대로이고, 진단
// Planner는 원본 머리말 구조를 쓰되 '새 의도 0개'를 진행 중 의도·목표 달성·승인/정책/예산 막힘으로만 연다.
func TestPlannerRoundInputBranches(t *testing.T) {
	const situational, todo = "\n[situation]", "\n[todo]"
	for _, tc := range []struct {
		name             string
		e2               bool
		changed, stalled bool
		lead, rule       string
	}{
		{"original-changed", false, true, false, plannerChangedLead, plannerRoundRule},
		{"original-heartbeat", false, false, false, plannerHeartbeatLead, plannerRoundRule},
		{"original-stalled", false, false, true, plannerStalledLead, plannerRoundRule},
		{"e2-changed", true, true, false, plannerChangedLead, e2HTTPPlannerRoundRule},
		{"e2-heartbeat", true, false, false, plannerHeartbeatLead, e2HTTPPlannerRoundRule},
		{"e2-stalled", true, false, true, e2HTTPPlannerStalledLead, e2HTTPPlannerRoundRule},
		// 구체 변화가 있는 라운드는 의도가 없어도 변화 머리말이다(원본과 같음). 바닥 규칙이 새 의도를 요구한다.
		{"e2-changed-ignores-stalled", true, true, true, plannerChangedLead, e2HTTPPlannerRoundRule},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := plannerRoundInput(tc.e2, tc.changed, tc.stalled, situational, todo)
			if want := tc.lead + situational + tc.rule + todo; got != want {
				t.Fatalf("input=%q\nwant=%q", got, want)
			}
		})
	}
}

// 원본 입력 문장은 바꾸지 않는다(가져온 그대로의 바이트).
func TestPlannerRoundInputOriginalTextUnchanged(t *testing.T) {
	if !strings.Contains(plannerStalledLead, "(zero intents is not allowed)") || !strings.HasPrefix(plannerRoundRule, "\n\nFrom the situation above, judge the goals.") ||
		!strings.HasSuffix(plannerRoundRule, "You may produce no new intents only when open or running intents are advancing or the goal is met.**") {
		t.Fatal("original planner round text changed")
	}
}

// 진단 바닥 규칙: 열린·도는 의도 없이 목표가 남으면 새 의도가 하나 이상 필요하고, 0개 예외는 세 가지뿐이며 증거 부족은 사유가
// 아니다. 예전 문장("Zero new intents is valid when policy, evidence, or the remaining budget prevents useful work")은 없다.
func TestE2HTTPPlannerRoundRuleNarrowsZeroIntents(t *testing.T) {
	for _, want := range []string{
		"you must produce at least one new intent moving toward the goal this round",
		"Zero new intents is allowed only when (a) open or running intents are still advancing",
		"a Worker request waiting for operator approval counts as running",
		"(b) every goal is met",
		"(c) the existing approval, the scope policy, or the remaining budget leaves no request that any new direction could send",
		"state which approval, policy rule, or budget limit blocks it",
		"Missing evidence or an unproductive earlier round is not a reason for zero new intents",
		"A new intent does not reset call, retry, approval, expiry, revocation, or task limits.",
	} {
		if !strings.Contains(e2HTTPPlannerRoundRule, want) {
			t.Errorf("e2 round rule missing %q", want)
		}
	}
	if strings.Contains(e2HTTPPlannerRoundRule, "evidence, or the remaining budget prevents useful work") {
		t.Fatal("old zero-intents allowance still present")
	}
	if strings.Contains(e2HTTPPlannerStalledLead, "(zero intents is not allowed)") || !strings.Contains(e2HTTPPlannerStalledLead, "zero intents is allowed only for the approval, policy, or budget block defined below") ||
		strings.Replace(e2HTTPPlannerStalledLead, "(zero intents is allowed only for the approval, policy, or budget block defined below)", "(zero intents is not allowed)", 1) != plannerStalledLead {
		t.Fatal("e2 stalled lead differs from the original beyond the zero-intents parenthesis")
	}
	for _, s := range []string{e2HTTPPlannerRoundRule, e2HTTPPlannerStalledLead} {
		for _, r := range s {
			if r >= 0xAC00 && r <= 0xD7A3 {
				t.Fatal("planner input contains Korean text")
			}
		}
	}
}
