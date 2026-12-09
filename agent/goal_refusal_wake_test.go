package agent

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/Autumn-27/artex/db"
)

type refusalHookCall struct {
	kind    string
	goal    int64
	refusal string
}

type refusalHookRecorder struct {
	mu    sync.Mutex
	calls []refusalHookCall
}

func (r *refusalHookRecorder) GoalRefused(goal int64, refusal string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, refusalHookCall{"refused", goal, refusal})
}

func (r *refusalHookRecorder) GoalConcluded(goal int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, refusalHookCall{kind: "concluded", goal: goal})
}

func (r *refusalHookRecorder) take() []refusalHookCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.calls
	r.calls = nil
	return out
}

// 거절 깨움으로 깨운 라운드는 '구체 변화' 머리말을 쓰고(정기 점검 머리말 아님), 앞 라운드의 거절 문장을 그대로 보인다.
func TestGoalRefusedTriggerRendered(t *testing.T) {
	refusal := "prove_goal refused for the other-vulnerability-types goal: 2 of 2 endpoint assets have no coverage record."
	out := renderTriggers(&db.ExplorationStore{}, []TriggerEvent{{Kind: "goal_refused", GoalID: 12, Detail: refusal}})
	if !strings.Contains(out, "\n- Goal #12 is still open: "+refusal) || !strings.Contains(out, "[Actual changes that triggered this round") {
		t.Fatalf("goal_refused trigger: %q", out)
	}
	if strings.Contains(out, "worker of intent") {
		t.Fatalf("goal_refused rendered as a finished intent: %q", out)
	}
	if input := plannerRoundInput(true, true, false, out, ""); !strings.HasPrefix(input, plannerChangedLead) {
		t.Fatalf("lead: %q", input[:80])
	}
}

// 실제 PostgreSQL에서: 그 밖 유형 목표의 시험 범위 거절은 거절 문장과 함께 알리고, 같은 거절이 상한에 닿아 미결로 닫는
// 호출은 거절이 아니라 결론으로 알린다. IDOR 근거 거절(닫히는 장치 없음)·이미 닫힌 목표 거절은 알리지 않는다. 받아들인
// prove_goal은 결론으로 알린다. 알림 받는 곳이 없으면 그대로 동작한다.
func TestProveGoalReportsCoverageRefusals(t *testing.T) {
	pg := coveragePG(t)
	hook := &refusalHookRecorder{}
	ctx := WithGoalRefusalHook(context.Background(), hook)
	f := newCoverageGoalFixture(t, pg, ctx)
	f.tools.goalEvidence = func(class string) string {
		if class == GoalClassIDOR {
			return E2HTTPIDORGoalRecordsUnavailable
		}
		return ""
	}
	if isErr, _ := f.prove(t, ctx, f.idor); !isErr {
		t.Fatal("IDOR goal not refused")
	}
	if got := hook.take(); len(got) != 0 {
		t.Fatalf("IDOR refusal reported: %+v", got)
	}
	for i := 1; i < coverageRefusalRepeatLimit; i++ {
		isErr, text := f.prove(t, ctx, f.other)
		got := hook.take()
		if !isErr || len(got) != 1 || got[0].kind != "refused" || got[0].goal != f.other || !strings.Contains(text, got[0].refusal) ||
			!strings.HasPrefix(got[0].refusal, "prove_goal refused for the other-vulnerability-types goal: ") {
			t.Fatalf("refusal %d: %v %+v %s", i, isErr, got, text)
		}
	}
	if isErr, text := f.prove(t, ctx, f.other); isErr {
		t.Fatalf("goal not closed: %s", text)
	}
	if got := hook.take(); len(got) != 1 || got[0] != (refusalHookCall{kind: "concluded", goal: f.other}) {
		t.Fatalf("close reported as %+v", got)
	}
	if isErr, _ := f.prove(t, ctx, f.other); !isErr {
		t.Fatal("closed goal proved again")
	}
	if got := hook.take(); len(got) != 0 {
		t.Fatalf("closed-goal refusal reported: %+v", got)
	}
	f.tools.goalEvidence = func(string) string { return "" }
	if isErr, text := f.prove(t, ctx, f.idor); isErr {
		t.Fatalf("IDOR goal: %s", text)
	}
	if got := hook.take(); len(got) != 1 || got[0] != (refusalHookCall{kind: "concluded", goal: f.idor}) {
		t.Fatalf("accepted prove_goal reported as %+v", got)
	}
}
