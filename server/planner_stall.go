package server

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
)

// 진단 Planner 멈춤 처리(E① 종료·재계획, 작업 63 R9).
//
// 진단 Planner가 라운드를 마쳤는데 새 의도도, 열린·도는 의도도 없고 목표는 남아 있으면 회차는 아무 일도 하지 않는다. 원본
// 루프는 그 상태로 정기 깨움(600초 하한)을 기다리고, 그 라운드도 의도 0개면 또 기다려 시간 상한까지 간다(12/9 흐름 확인 체인
// NodeGoat: IDOR 증명 거절 10번 뒤 13:59 의도 0개, 14:09·14:20 '멈춤' 머리말 라운드도 0개, 14:23 시간 상한 — 24분 공회전.
// 12/5 VAmPI 53분 공회전은 계정 잠김이라 closeUnresolvableGoals가 따로 닫는다).
//
//   - 그런 라운드 뒤에는 600초를 기다리지 않고 바로 한 라운드를 더 돌린다. 새 트리거가 없으면 그 라운드는 '멈춤' 머리말
//     (e2HTTPPlannerStalledLead: 새 의도를 꼭 내라, 승인·정책·예산 막힘만 예외)로 돈다.
//   - '멈춤' 머리말 라운드가 연달아 plannerStallRoundLimit번 의도 0개로 끝나면 남은 열린 목표를 미결(abandoned,
//     planner_no_direction)로 닫는다. 판단 불가이지 '취약점 없음'이 아니다(절대 규칙 5). 닫으면 목표 없음 분기가 작업을 끝낸다.
//     실제 변화가 들어오면 연속 셈을 지우고, 예약된 prove_goal 거절 깨움은 전달될 때까지 기다린다.
//   - 의도가 생기거나(도는 의도가 있음) 목표가 모두 결론 나면 셈을 지운다. 승인 대기 요청은 도는 의도라 멈춤이 아니다. 예산이
//     다 떨어진 회차는 계획 준비(PreparePlanning)가 라운드 전에 막으므로 여기 오지 않는다.
//   - 진단 회차(e2HTTP)에만 건다. 원본 ARTEX 루프는 그대로 정기 깨움을 기다린다.
const (
	// plannerStallRoundLimit는 열린 목표를 닫기 전, 의도 0개로 끝난 '멈춤' 머리말 라운드 수다. 한 번은 모델이 규칙을 놓친
	// 것일 수 있어 한 번 더 본다.
	plannerStallRoundLimit = 2
	// plannerStallRecheckDelay는 의도 0개 라운드 뒤 다음 라운드까지의 간격이다. 기다릴 진행 중 일이 없으므로 바로 본다(라운드
	// 안 debounce는 그대로).
	plannerStallRecheckDelay = time.Millisecond
	// unresolvedReasonPlannerNoDirection은 Planner가 더 보낼 방향 없이 멈춰 닫은 목표의 미결 사유다.
	unresolvedReasonPlannerNoDirection = "planner_no_direction"
)

// plannerStall은 Planner 루프 하나의 멈춤 셈이다.
type plannerStall struct {
	idleStalledRounds int
}

// plannerRoundResult는 Plan까지 간 라운드 하나의 결과다. stalledLead는 그 라운드가 '멈춤' 머리말로 돌았는지다(agent
// planner.go와 같은 식: 트리거 없음 + 열린·도는 의도 없음).
type plannerRoundResult struct {
	err         error
	met         bool
	stalledLead bool
	produced    bool
}

// plannerIdle은 라운드 뒤 회차 상태다. ok가 거짓이면 그래프를 읽지 못한 것이다.
type plannerIdle struct {
	ok, active, openGoal, pending bool
}

// plannerStallStep은 다음 깨움을 당길지(recheck)와 열린 목표를 닫을지(close)를 정한다. 그래프를 읽지 못했거나 이미 다음
// 라운드를 부를 트리거가 쌓여 있거나 거절 깨움이 예약되어 있으면 셈을 바꾸지 않는다.
func (s *plannerStall) step(r plannerRoundResult, idle plannerIdle) (recheck, close bool) {
	if r.err != nil || !idle.ok {
		return false, false
	}
	if r.met || r.produced || idle.active || !idle.openGoal {
		s.idleStalledRounds = 0
		return false, false
	}
	if idle.pending {
		return false, false // 쌓인 트리거가 곧 '구체 변화' 라운드를 부른다
	}
	if !r.stalledLead {
		s.idleStalledRounds = 0 // 실제 변화가 들어온 라운드는 앞의 연속 멈춤을 끊는다
		return true, false
	}
	s.idleStalledRounds++
	if s.idleStalledRounds < plannerStallRoundLimit {
		return true, false
	}
	s.idleStalledRounds = 0
	return false, true
}

// readPlannerIdle은 라운드 뒤 열린·도는 의도, 열린 목표, 쌓인 깨움을 읽는다.
func readPlannerIdle(t *Task, refusals *plannerRefusalWaker) plannerIdle {
	active, activeErr := t.Store.HasActiveIntent()
	open, openErr := t.Store.HasOpenGoal()
	if activeErr != nil || openErr != nil {
		log.Printf("[planner] task %s 멈춤 확인 실패(의도 %v, 목표 %v), 정기 깨움을 기다림", t.ID, activeErr, openErr)
		return plannerIdle{}
	}
	return plannerIdle{ok: true, active: active, openGoal: open, pending: refusals.hasPending() || len(t.notify) > 0}
}

// settlePlannerStall은 진단 라운드 뒤 멈춤을 본다. 다음 깨움을 바로 부를지 돌려준다.
func (e *Engine) settlePlannerStall(ctx context.Context, t *Task, refusals *plannerRefusalWaker, stall *plannerStall, r plannerRoundResult) bool {
	if ctx.Err() != nil || e.IsPaused(t.ID) || e.IsDeleting(t.ID) || e.isSettling(t.ID) || isTerminalStatus(t.lifecycleSnapshot().Status) {
		return false
	}
	recheck, close := stall.step(r, readPlannerIdle(t, refusals))
	if !close {
		return recheck
	}
	return e.closeStalledGoals(ctx, t) > 0 // 닫았으면 바로 깨워 목표 없음 분기가 마감한다
}

// closeStalledGoals는 열린 목표를 planner_no_direction 미결로 닫고 닫은 수를 돌려준다. 같은 목표를 동시에 닫아도 DB가 한
// 번만 바꾼다(AbandonOpenGoal).
func (e *Engine) closeStalledGoals(ctx context.Context, t *Task) int {
	goals, err := t.Store.ListByKind(db.KindGoal, maxStallGoals)
	if err != nil {
		log.Printf("[planner] task %s 목표 목록을 읽지 못해 멈춘 목표를 닫지 못함: %v", t.ID, err)
		return 0
	}
	runRef := ""
	if e.e2HTTP != nil {
		runRef = e.e2HTTP.options.Expected.RunRef
	}
	closed := 0
	for _, g := range goals {
		if g.State != "open" {
			continue
		}
		won, err := t.Store.AbandonOpenGoal(g.ID, unresolvedReasonPlannerNoDirection)
		if err != nil {
			log.Printf("[planner] task %s 목표 %d를 미결로 닫지 못함: %v", t.ID, g.ID, err)
			continue
		}
		if !won {
			continue
		}
		closed++
		var payload struct {
			VulnClass string `json:"vulnclass"`
		}
		_ = json.Unmarshal(g.Payload, &payload)
		log.Printf("[planner] task %s 목표 %d(%s)를 미결로 닫음: 의도 0개 멈춤 라운드 %d번", t.ID, g.ID, goalLogClass(payload.VulnClass), plannerStallRoundLimit)
		_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "server", Event: "goal_closed", TaskID: mustFirstDiagnosisTaskNumber(t.ID), RunRef: runRef, Stage: "planning", Status: "blocked",
			ReasonCode: unresolvedReasonPlannerNoDirection, GoalClass: goalLogClass(payload.VulnClass), Count: plannerStallRoundLimit})
	}
	if closed > 0 {
		e.emitActivity(t, db.Activity{Worker: "system", Kind: "text", Summary: stalledGoalsClosedText(closed)})
	}
	return closed
}

// stalledGoalsClosedTextFmt는 멈춘 목표를 닫았을 때 대시보드 전사에 남기는 활동 요약이다(사람이 읽는 글, 모델 입력 아님).
const stalledGoalsClosedTextFmt = "계획자가 새 진단 방향 없이 %d라운드 연달아 멈춰, 남은 목표 %d개를 판단 불가로 닫습니다. 판단 불가는 시험하지 못했다는 뜻이며 취약점이 없다는 뜻이 아닙니다"

func stalledGoalsClosedText(closed int) string {
	return fmt.Sprintf(stalledGoalsClosedTextFmt, plannerStallRoundLimit, closed)
}

// maxStallGoals는 멈춤 닫기가 읽는 목표 수 상한이다(closeUnresolvableGoals·settleGoals와 같은 값).
const maxStallGoals = 1000
