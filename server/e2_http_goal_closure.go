package server

import (
	"context"
	"encoding/json"
	"log"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/artex/loginattempt"
	"github.com/Autumn-27/artex/report"
)

// 이룰 수 없는 목표 닫기(계약 docs/contracts/model-login-attempts.md §5-1, 사용자 결정 2026-12-06).
//
// 모델 직접 로그인 회차에서 등록 시험 계정이 잠기면(같은 아이디 연속 실패 상한 또는 등록 비밀번호 404·405 상한) 그 계정으로는
// 이번 회차에 더 로그인할 수 없다. 인증 가능한 계정이 모자라 증명할 수 없는 인가 목표가 open으로 남으면 Planner가 그 목표를
// 붙잡고 시간 상한까지 돈다(12/5 VAmPI 회차: 두 계정이 잠긴 뒤 10분 간격 공회전 53분). 프로그램이 그 목표를 abandoned +
// test_accounts_unavailable로 닫는다. 판단 불가(미결)이지 '취약점 없음'이 아니다(절대 규칙 5).
//
//   - 인증 가능 = 이번 실행에서 세션을 한 번이라도 얻은 계정 + 아직 안 잠긴 계정. 세션을 얻었던 계정은 나중에 잠기거나
//     세션이 끝나도 센다: 잠기기 전에 모은 교차 계정 짝으로 증명할 수 있는 목표를 닫으면 실제 발견을 잃는다.
//   - 인증 가능 2 미만이면 IDOR 목표를 닫는다. Worker가 가입으로 새 계정을 만들어도 닫는다: 가입한 계정은 등록 계정이
//     아니라 요청 계정 귀속(RequestAccountRef)이 없어 IDOR 근거(prove_goal 교차 계정 짝)가 될 수 없다.
//   - 인증 가능 0이면 접근통제 목표를 닫는다. 단 승인 범위(모델 요청 규칙)에 쓰기 메서드가 있으면 닫지 않는다: 가입으로 만든
//     세션으로도 권한 없는 세션의 접근을 시험할 수 있고, 접근통제 목표는 계정 귀속 근거를 요구하지 않는다.
//   - 그 밖의 유형 목표는 닫지 않는다. host 로그인 회차(판정기 없음)는 이번 범위 밖이다.
const unresolvedReasonTestAccounts = "test_accounts_unavailable"

// 진단 로그·보고서에 싣는 목표 유형 이름이다(목표 payload vulnclass에서 고정 어휘로 줄인다).
const (
	goalLogClassIDOR          = "idor"
	goalLogClassAccessControl = "access_control"
	goalLogClassOther         = agent.GoalLogClassOther
	// 세션·설정 고정 목표(작업 73 A4). other로 줄이면 그 밖 유형 목표와 같은 이름으로 겹친다.
	goalLogClassSessionConfig = agent.GoalLogClassSessionConfig
)

func goalLogClass(vulnClass string) string {
	switch vulnClass {
	case agent.GoalClassIDOR:
		return goalLogClassIDOR
	case agent.GoalClassAccessControl:
		return goalLogClassAccessControl
	case agent.GoalClassSessionConfig:
		return goalLogClassSessionConfig
	}
	return goalLogClassOther
}

// unresolvableGoalClasses는 계정 가용성으로 이룰 수 없게 된 목표 유형(payload vulnclass)이다.
func unresolvableGoalClasses(accounts []loginattempt.AccountAvailability, writeApproved bool) (classes []string, authenticatable int) {
	for _, a := range accounts {
		if a.Authenticatable() {
			authenticatable++
		}
	}
	if authenticatable < goalIDORMinAuthenticatable {
		classes = append(classes, agent.GoalClassIDOR)
	}
	if authenticatable == 0 && !writeApproved {
		classes = append(classes, agent.GoalClassAccessControl)
	}
	return classes, authenticatable
}

// IDOR은 같은 객체를 두 계정으로 비교해야 시험한 것이다(준비 단계 goalIDORMinAccounts와 같은 수).
const goalIDORMinAuthenticatable = 2

// closeUnresolvableGoals는 이룰 수 없게 된 open 목표를 닫는다. 하나라도 닫았으면 true다. 판정기가 없는 회차(host 로그인·
// 계정 없는 회차, 실행을 아직 잡지 않은 계획)는 아무것도 하지 않는다. 닫으면 엔진을 깨워, 남은 목표가 없을 때 엔진의 목표
// 없음 분기가 도는 의도를 기다렸다 작업을 끝내게 한다. 같은 목표를 동시에 닫아도 DB가 한 번만 바꾼다(AbandonOpenGoal).
func (r *E2HTTPRuntime) closeUnresolvableGoals(ctx context.Context, t *e2HTTPRuntimeTask) bool {
	r.accountAuthMu.Lock()
	tracker := r.loginAttempts
	r.accountAuthMu.Unlock()
	if tracker == nil || t == nil || t.store == nil {
		return false
	}
	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()
	if closed {
		return false
	}
	classes, authenticatable := unresolvableGoalClasses(tracker.AccountAvailability(), r.options.ModelWriteApproved)
	if len(classes) == 0 {
		return false
	}
	goals, err := t.store.ListByKind(db.KindGoal, 1000)
	if err != nil {
		log.Printf("[e2-http] task %s 목표 목록을 읽지 못해 이룰 수 없는 목표를 닫지 못함: %v", t.id, err)
		return false
	}
	changed := false
	for _, g := range goals {
		if g.State != "open" {
			continue
		}
		var payload struct {
			VulnClass string `json:"vulnclass"`
		}
		_ = json.Unmarshal(g.Payload, &payload)
		match := false
		for _, class := range classes {
			match = match || payload.VulnClass == class
		}
		if !match {
			continue
		}
		won, err := t.store.AbandonOpenGoal(g.ID, unresolvedReasonTestAccounts)
		if err != nil {
			log.Printf("[e2-http] task %s 목표 %d를 미결로 닫지 못함: %v", t.id, g.ID, err)
			continue
		}
		if !won {
			continue
		}
		changed = true
		log.Printf("[e2-http] task %s 목표 %d(%s)를 미결로 닫음: 인증 가능한 시험 계정 %d개", t.id, g.ID, goalLogClass(payload.VulnClass), authenticatable)
		_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "server", Event: "goal_closed", TaskID: t.number, RunRef: r.options.Expected.RunRef, Stage: "planning", Status: "blocked",
			ReasonCode: unresolvedReasonTestAccounts, GoalClass: goalLogClass(payload.VulnClass), Count: authenticatable})
	}
	if changed && t.notify != nil {
		t.notify()
	}
	return changed
}

// taskGoalConclusion은 작업 목표 하나의 결론이다(진단 로그 run_summary·보고서가 같은 값으로 센다).
type taskGoalConclusion struct {
	state, class, reason string
	// gaps는 시험 범위 반복 거절로 미결이 된 목표의 "시험하지 못한 것" 목록이다(작업 54). 없거나 판이 다르면 nil이다.
	gaps *agent.CoverageGapRecord
}

// unresolvedGoalReasons는 프로그램이 목표를 미결로 닫는 사유 어휘다. 계정 부족(이 파일), 그 밖 유형 목표의 시험 범위 확인
// 반복 거절(agent prove_goal, 작업 54), 진단 Planner가 의도 0개로 멈춤(planner_stall.go, 작업 63)이다. 진단 로그 사유
// 어휘·보고서 문구와 같은 값이다.
var unresolvedGoalReasons = map[string]bool{
	unresolvedReasonTestAccounts:            true,
	agent.GoalUnresolvedCoverageIncomplete:  true,
	agent.GoalUnresolvedCoverageUnavailable: true,
	unresolvedReasonPlannerNoDirection:      true,
}

// readTaskGoalConclusions는 작업의 목표를 id 순으로 읽는다. 미결(abandoned) 사유가 비었거나 어휘 밖이면 unknown이다.
func readTaskGoalConclusions(ctx context.Context, q firstDiagnosisQuerier, task int64) ([]taskGoalConclusion, error) {
	rows, err := q.QueryContext(ctx, `SELECT n.state, COALESCE(n.blocked_reason,''), COALESCE(n.payload->>'vulnclass',''), COALESCE(n.payload->>$2,'') FROM tasks t
 JOIN exploration_nodes n ON n.exploration_id=t.exploration_id WHERE t.id=$1 AND n.kind='goal' ORDER BY n.id`, task, agent.CoverageGapPayloadKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []taskGoalConclusion
	for rows.Next() {
		var state, reason, vulnClass, gapsRaw string
		if err := rows.Scan(&state, &reason, &vulnClass, &gapsRaw); err != nil {
			return nil, err
		}
		if state == db.GoalStateAbandoned && !unresolvedGoalReasons[reason] {
			reason = "unknown"
		}
		c := taskGoalConclusion{state: state, class: goalLogClass(vulnClass), reason: reason}
		if state == db.GoalStateAbandoned && gapsRaw != "" {
			c.gaps = readCoverageGaps(task, reason, gapsRaw)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// readCoverageGaps는 미결 목표의 시험하지 못한 것 목록을 읽는다. 판이 다르거나 사유가 목표 사유와 다르면 버리고 서버 로그에
// 남긴다(보고서·회차 기록에는 목록 없이 사유만 남는다).
func readCoverageGaps(task int64, reason, raw string) *agent.CoverageGapRecord {
	var gaps agent.CoverageGapRecord
	if err := json.Unmarshal([]byte(raw), &gaps); err != nil || gaps.Version != agent.CoverageGapVersion || gaps.Reason != reason {
		log.Printf("[goals] task %d 미결 목표의 시험 범위 목록을 읽지 못해 뺌", task)
		return nil
	}
	return &gaps
}

// goalLogSummary는 목표 결론을 진단 로그 요약으로 센다. met·abandoned 밖(open)은 열린 목표다.
func goalLogSummary(goals []taskGoalConclusion) *diagnosticlog.GoalSummary {
	summary := &diagnosticlog.GoalSummary{Total: len(goals)}
	for _, g := range goals {
		switch g.state {
		case "met":
			summary.Met++
		case db.GoalStateAbandoned:
			summary.Unresolved++
			if len(summary.UnresolvedGoals) < diagnosticlog.MaxGoalSummaryGoals {
				summary.UnresolvedGoals = append(summary.UnresolvedGoals, diagnosticlog.UnresolvedGoal{Class: g.class, Reason: g.reason})
			}
		default:
			summary.Open++
		}
	}
	return summary
}

// reportGoals는 목표 결론을 보고서 요약으로 센다. 목표가 없으면 nil이다.
func reportGoals(goals []taskGoalConclusion) *report.DiagnosticGoals {
	if len(goals) == 0 {
		return nil
	}
	summary := goalLogSummary(goals)
	out := &report.DiagnosticGoals{Total: summary.Total, Met: summary.Met, Unresolved: summary.Unresolved, Open: summary.Open}
	for _, g := range goals {
		if g.state == db.GoalStateAbandoned {
			out.UnresolvedGoals = append(out.UnresolvedGoals, report.DiagnosticUnresolvedGoal{Class: g.class, Reason: g.reason})
			if g.gaps != nil {
				out.CoverageGaps = append(out.CoverageGaps, reportCoverageGaps(g.class, g.reason, g.gaps))
			}
		}
	}
	return out
}

// reportCoverageGaps는 미결 목표의 시험하지 못한 것 목록을 보고서 모양으로 옮긴다.
func reportCoverageGaps(class, reason string, g *agent.CoverageGapRecord) report.DiagnosticCoverageGaps {
	out := report.DiagnosticCoverageGaps{Class: class, Reason: reason, Cause: g.Cause, Repeats: g.Repeats,
		UncoveredTotal: g.UncoveredTotal, UnsentTotal: g.UnsentTotal, UnregisteredTotal: g.UnregisteredTotal}
	for _, s := range g.Uncovered {
		out.Uncovered = append(out.Uncovered, report.DiagnosticCoverageGapSurface{Method: s.Method, Path: s.Path, Missing: s.Missing})
	}
	for _, s := range g.Unsent {
		out.Unsent = append(out.Unsent, report.DiagnosticCoverageGapSurface{Method: s.Method, Path: s.Path})
	}
	for _, r := range g.Unregistered {
		out.Unregistered = append(out.Unregistered, report.DiagnosticCoverageGapSurface{Method: r.Method, Path: r.Path})
	}
	out.ObjectNoSession, out.ObjectNoSessionTotal = reportGapSurfaces(g.ObjectNoSession), g.ObjectNoSessionTotal
	out.ObjectSingleProbe, out.ObjectSingleProbeTotal = reportGapSurfaces(g.ObjectSingleProbe), g.ObjectSingleProbeTotal
	out.InjectionNoBaseline, out.InjectionNoBaselineTotal = reportGapSurfaces(g.InjectionNoBaseline), g.InjectionNoBaselineTotal
	return out
}

// reportGapSurfaces는 시험 범위 하한(D11) 목록을 보고서 모양으로 옮긴다(메서드·경로만).
func reportGapSurfaces(list []agent.CoverageGapSurface) []report.DiagnosticCoverageGapSurface {
	var out []report.DiagnosticCoverageGapSurface
	for _, s := range list {
		out = append(out, report.DiagnosticCoverageGapSurface{Method: s.Method, Path: s.Path})
	}
	return out
}
