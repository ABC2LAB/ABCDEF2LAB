package agent

// Planner 한 라운드의 user 입력 머리말·바닥 규칙이다. 원본(비진단) 문장은 바이트 그대로 두고, 진단(E2HTTP) Planner는 같은
// 머리말 구조를 쓰되 '새 의도 0개'를 승인·정책·예산으로 막힌 경우로만 좁힌다(docs/loop-restore-decision.md §4 의도 0개 규칙).
// 예전 진단 입력은 머리말 없이 "정책·증거·남은 예산이 막으면 0개도 된다"는 문장 하나로 원본 머리말을 덮었다. 그래서 열린·도는
// 의도가 없고 예산이 남은 심장박동 라운드에서도 모델이 새 의도 없이 목표 판정만 되풀이했다(12/5 VAmPI 회차: 10분 간격 공회전
// 53분).

const (
	plannerChangedLead   = "There are concrete changes (see [Actual changes that triggered this round] below). Plan the next step from them: "
	plannerHeartbeatLead = "This round is a wake-up from a **scheduled check (heartbeat) with no concrete change signal**; the graph may have no new changes. Also review running intents: use steer_work to correct ones with no progress for a long time or that have drifted, and kill_work to stop ones whose direction is wrong. Then judge the goals and decide whether to add directions: "
	plannerStalledLead   = "This round is a **scheduled check (heartbeat)** wake-up and there are **no open or running intents**: no worker is running and no direction is queued, so exploration has stalled. You **must** produce one or more new intents this round that move toward the goal and **don't duplicate** existing intents in the graph (zero intents is not allowed). First judge from the situation below whether the goal is met; if it isn't, add directions immediately: "
	plannerRoundRule     = "\n\nFrom the situation above, judge the goals. When a goal is [truly met] (the target outcome is obtained or the target vulnerability is confirmed), mark it with prove_goal one by one. **Hard floor: if a goal is not met and there are no open or running intents (frontier_open=0 and running_intents empty), you must produce at least one intent moving toward the goal this round. With no running work to wait for and no queued direction, zero intents means the task stalls. You may produce no new intents only when open or running intents are advancing or the goal is met.**"

	// 진단 Planner의 멈춘 심장박동 머리말은 원본과 같고 괄호 하나만 다르다: 0개 예외를 아래 규칙의 막힘 (c)로만 연다.
	e2HTTPPlannerStalledLead = "This round is a **scheduled check (heartbeat)** wake-up and there are **no open or running intents**: no worker is running and no direction is queued, so exploration has stalled. You **must** produce one or more new intents this round that move toward the goal and **don't duplicate** existing intents in the graph (zero intents is allowed only for the approval, policy, or budget block defined below). First judge from the situation below whether the goal is met; if it isn't, add directions immediately: "
	// 진단 Planner 바닥 규칙. 0개는 (a) 열린·도는 의도가 진행 중(승인 대기 요청도 도는 의도다 — 운영자 승인은 Worker의 E②
	// 호출 안에서 기다린다), (b) 목표가 모두 달성, (c) 승인·범위 정책·남은 예산이 어떤 새 방향의 요청도 허락하지 않을 때만이다.
	// 증거 부족·지난 라운드 무성과는 0개 사유가 아니다. 예산이 다 떨어진 경우는 계획 준비 단계에서 프로그램이 라운드를 막으므로
	// (planning_request_budget) 여기까지 오지 않는다.
	e2HTTPPlannerRoundRule = "\n\nUse the current graph and trusted worker status to plan within the existing approval. Judge the goals; when a goal is [truly met] (the target outcome is obtained or the target vulnerability is confirmed), mark it with prove_goal one by one. **Hard floor: if a goal is not met, there are no open or running intents (frontier_open=0 and running_intents empty), and the approval, policy, or budget block (c) below does not apply, you must produce at least one new intent moving toward the goal this round.** Zero new intents is allowed only when (a) open or running intents are still advancing (a Worker request waiting for operator approval counts as running), (b) every goal is met, or (c) the existing approval, the scope policy, or the remaining budget leaves no request that any new direction could send; in case (c) state which approval, policy rule, or budget limit blocks it. Missing evidence or an unproductive earlier round is not a reason for zero new intents: choose a different direction instead. A new intent does not reset call, retry, approval, expiry, revocation, or task limits."
	// 진단 Planner system 입력 꼬리말. 원본 Planner 본문(plannerDefaultTmpl, 또는 운영자가 고쳐 DB agent_prompts에 저장한 본문)의
	// "Hard floor (highest priority)"에는 막힘 예외가 없어서, user 입력의 (c)와 부딪친다(#1138 이동찬 P2). 본문은 바꾸지 않고
	// (고친 프롬프트 보존) langDirective처럼 렌더된 본문 뒤에 코드가 붙인다. 비진단 Planner에는 붙이지 않는다.
	e2HTTPPlannerSystemZeroIntentRule = "\n\n**Diagnosis run: zero-intent exception (attached by the host; it amends the Hard floor above, and the prompt body can't override it)**: in this diagnosis run E2 decides which requests may be sent. The Hard floor above still applies, with one exception: when the existing approval, the scope policy, or the remaining budget leaves no request that any new direction could send, produce zero new intents and state which approval, policy rule, or budget limit blocks it. Missing evidence or an unproductive earlier round is not this exception: choose a different direction instead."
)

// plannerRoundInput은 라운드 입력(머리말 + 상황 + 바닥 규칙 + 계획 할 일)을 만든다. changed는 이번 라운드를 깨운 구체 변화가
// 있는지, stalled는 변화 없는 깨움인데 열린·도는 의도가 하나도 없는지(그래프 조회 실패면 거짓)다.
func plannerRoundInput(e2 bool, changed, stalled bool, situational, todoText string) string {
	lead := plannerChangedLead
	if !changed {
		lead = plannerHeartbeatLead
		if stalled {
			lead = plannerStalledLead
			if e2 {
				lead = e2HTTPPlannerStalledLead
			}
		}
	}
	rule := plannerRoundRule
	if e2 {
		rule = e2HTTPPlannerRoundRule
	}
	return lead + situational + rule + todoText
}
