package agent

import "context"

// GoalRefusalHook은 진단 Planner의 prove_goal이 그 밖 유형 목표를 시험 범위 기록으로 거절했을 때(GoalRefused)와 그 목표에
// 결론이 났을 때(GoalConcluded: met 또는 미결로 닫힘) 엔진에 알린다. 엔진은 거절 뒤 Planner를 다시 깨워, 정기 깨움
// (db.MinPlanHeartbeatSeconds)까지 쉬지 않게 한다(12/9 #1253 합성: 거절 뒤 600.9초 쉼). 결론이 나면 남은 지연 깨움을 거둔다.
//
// 그 밖 유형 목표의 시험 범위 거절만 알린다: 같은 거절이 이어지면 목표가 미결로 닫혀(coverageRefusalRepeatLimit) 깨움 수에
// 끝이 있다. IDOR 근거 거절·인자 오류·이미 닫힌 목표 거절은 닫히는 장치가 없어, 깨우면 정기 깨움 하한이 막는 과호출이 생긴다.
type GoalRefusalHook interface {
	// GoalRefused는 거절을 알린다. refusal은 모델에 돌려준 거절 문장 그대로다(영어, 프로그램이 만든 글).
	GoalRefused(goalID int64, refusal string)
	GoalConcluded(goalID int64)
}

type goalRefusalHookKey struct{}

// WithGoalRefusalHook은 Planner 라운드 문맥에 거절 알림 받는 곳을 싣는다. 없으면 prove_goal은 알리지 않는다.
func WithGoalRefusalHook(ctx context.Context, hook GoalRefusalHook) context.Context {
	return context.WithValue(ctx, goalRefusalHookKey{}, hook)
}

// GoalRefusalHookFrom은 문맥의 거절 알림 받는 곳이다. 없으면 nil.
func GoalRefusalHookFrom(ctx context.Context) GoalRefusalHook {
	hook, _ := ctx.Value(goalRefusalHookKey{}).(GoalRefusalHook)
	return hook
}

func goalRefused(ctx context.Context, goalID int64, refusal string) {
	if hook := GoalRefusalHookFrom(ctx); hook != nil {
		hook.GoalRefused(goalID, refusal)
	}
}

func goalConcluded(ctx context.Context, goalID int64) {
	if hook := GoalRefusalHookFrom(ctx); hook != nil {
		hook.GoalConcluded(goalID)
	}
}
