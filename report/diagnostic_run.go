package report

import (
	"fmt"
	"strings"

	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/diagnosis"
)

// 실행 종료 상태(저장된 실행 종료 기록). ClosureFailed는 실행 마감(drain·감사)을 확인하지 못한 경우다.
const (
	DiagnosticRunCompleted     = "completed"
	DiagnosticRunCancelled     = "cancelled"
	DiagnosticRunFailed        = "failed"
	DiagnosticRunClosureFailed = "closure_failed"
	DiagnosticRunRunning       = "running"
	// DiagnosticRunInterrupted는 종료 기록이 없고, 준비 서비스가 실행 도중 끝나 다음 점검이 그 작업을 마감 상태로
	// 돌리며 고정 사유 표지를 남긴 경우다(#927). 결과는 확인하지 못했다.
	DiagnosticRunInterrupted = "interrupted"
)

// DiagnosticRun은 저장된 실행 종료 기록의 상태와 실행 결과다(실행 결과 상태 값 계약 §5-5). 저장 보고서만 보는
// 사람이 일부 완료·검사 안 함을 "발견 없음"으로 읽지 않게 보고서 요약에 싣는다. 실행이 끝났다는 것은 취약점이
// 없다는 뜻이 아니다.
type DiagnosticRun struct {
	State  string
	RunRef string
	Result *diagnosis.RunResult
	// VerificationVersion은 수동적 독립 관찰 검증 이전의 저장 보고서에는 없다.
	VerificationVersion            string
	VerificationSourceUnavailable  bool
	VerificationObservationsStored bool
	VerificationObservationsCount  int
	VerificationObservationsDigest string
	CandidateAssessments           []CandidateAssessment
}

type CandidateAssessment struct {
	StoredReviewUnavailable bool
	CandidateID             int64
	EvidenceDigest          string
	Status                  string
	Reason                  string
	AttemptRefs             []string
	Sources                 []candidateverify.SourceV2
	// CrossAccountReferenceAbsent는 선택 검증 회차에서 객체 수준 후보의 그 호출에 다른 계정 객체를 가리킨 요청이 없어 근거
	// 시도를 고르지 못했다는 회차 끝 기록이다(candidateverify.CrossAccountReferenceAbsent). 이 기록 전 회차는 거짓이다.
	CrossAccountReferenceAbsent bool
	// FunctionClaimUnavailable은 선택 검증 회차에서 기능 수준 후보의 근거 시도를 고르지 못한 까닭이 '주장 요청 없음'(absent)이나
	// '주장 요청이 성공하지 않음'(unsuccessful)이라는 회차 끝 기록이다(candidateverify.FunctionClaimUnavailable). 그 밖과 이 기록 전
	// 회차는 비어 있다.
	FunctionClaimUnavailable string
	// PreparationGap은 선택 검증 회차에서 접근통제 후보의 근거 시도를 고르지 못한 그 밖 까닭(호출 공유·주장 요청 없음·응답 실패·
	// 계정 귀속 없음, candidateverify.PreparationGaps)이라는 회차 끝 기록이다. 그 밖과 이 기록 전 회차는 비어 있다.
	PreparationGap string
}

// DiagnosticRunText는 실행 결과 한 줄이다. 화면(web urlOutcomeText)과 같은 문구를 쓴다. 기록이 없거나 형식이 맞지
// 않으면 결과를 확인하지 못했다고 쓰고, 완료·발견 없음으로 바꾸지 않는다.
func DiagnosticRunText(run *DiagnosticRun) string {
	if run == nil {
		return "저장된 실행 종료 기록 없음(실행 결과를 확인하지 못함)"
	}
	r := run.Result
	switch run.State {
	case DiagnosticRunRunning:
		return "진행 중(후보 검증 및 실행 종료 기록 없음)"
	case DiagnosticRunCancelled:
		if r == nil || !r.StoppedValid() {
			return "중지됨"
		}
		c := r.IntentOutcomes
		// 목표 달성으로 멈춘 작업은 검사를 끝낸 것도 끊긴 것도 아니라 따로 보인다(#875 발견 6, #894 경준 리뷰).
		if c.GoalMet > 0 {
			return fmt.Sprintf("중지됨 · 끝난 %d · 목표 달성(계획자 판단)으로 중단 %d / 끊긴 %d", c.Done+c.PolicyLimited, c.GoalMet, c.Incomplete+c.Stopped+c.Unknown)
		}
		return fmt.Sprintf("중지됨 · 끝난 %d / 끊긴 %d", c.Done+c.PolicyLimited, c.Incomplete+c.Stopped+c.Unknown)
	case DiagnosticRunFailed:
		return "실패(정상 마감되지 않음)"
	case DiagnosticRunClosureFailed:
		return "실행 마감 확인 실패(실행 결과를 확인하지 못함)"
	case DiagnosticRunInterrupted:
		return "준비 서비스 종료로 중단됨(실행 결과를 확인하지 못함)"
	case DiagnosticRunCompleted:
		if r == nil {
			return "완료(작업별 실행 결과 기록 없음)"
		}
		if !r.Valid() {
			break
		}
		c := r.IntentOutcomes
		remaining := c.Incomplete + c.Stopped
		var parts []string
		switch r.Outcome {
		case diagnosis.OutcomeNoIntents:
			parts = append(parts, "시도한 계획 없음(검사 안 함)")
		case diagnosis.OutcomePartial:
			if remaining > 0 {
				parts = append(parts, fmt.Sprintf("일부 완료 · 남은 작업 %d", remaining))
			} else {
				parts = append(parts, "일부 완료")
			}
		default:
			parts = append(parts, "계획한 작업 모두 마감")
		}
		// 결과 불명은 남은 작업과 따로 보인다(미실행·판단불가를 섞지 않는다).
		if c.Unknown > 0 {
			parts = append(parts, fmt.Sprintf("결과 불명 %d", c.Unknown))
		}
		if c.PolicyLimited > 0 {
			parts = append(parts, fmt.Sprintf("정책상 검증 안 됨 %d", c.PolicyLimited))
		}
		// 목표 달성으로 작업이 끝나 멈춘 작업은 남은 작업이 아니라 따로 보인다(#875 발견 6). 목표 달성은 계획자(모델) 판단이지
		// 프로그램이 검증한 사실이 아니라서 문구에 그렇게 적는다(#894 경준 리뷰, 절대 규칙 4).
		if c.GoalMet > 0 {
			parts = append(parts, fmt.Sprintf("목표 달성(계획자 판단)으로 중단 %d", c.GoalMet))
		}
		if r.ClosingReason == diagnosis.ClosingBudgetLimited {
			parts = append(parts, "예산 상한에서 마감 · 찾은 후보는 보존")
		}
		// 대상이 응답을 멈춰 E②가 송신을 멈춘 마감이다. 취약점이 없다는 뜻이 아니다.
		if r.ClosingReason == diagnosis.ClosingTargetUnresponsive {
			parts = append(parts, "대상 무응답으로 마감 · 찾은 후보는 보존")
		}
		return strings.Join(parts, " · ")
	}
	return "실행 결과를 확인할 수 없음"
}

// DiagnosticGoals는 작업 목표의 결론별 수다. 달성은 계획자(모델) 판단이고, 미결은 프로그램이 이룰 수 없다고 닫은 목표다
// (계약 docs/contracts/model-login-attempts.md §5-1). 열린 목표는 회차가 끝날 때 결론이 나지 않은 목표다.
type DiagnosticGoals struct {
	Total, Met, Unresolved, Open int
	UnresolvedGoals              []DiagnosticUnresolvedGoal
	// CoverageGaps는 시험 범위 확인이 같은 거절로 이어져 미결로 닫힌 목표의 "시험하지 못한 것" 목록이다(작업 54, 최민준 #1240).
	CoverageGaps []DiagnosticCoverageGaps
}

// DiagnosticCoverageGaps는 미결 목표 하나의 시험하지 못한 표면 목록이다. 목록마다 저장 상한까지의 항목과 전체 수다. Cause는
// 프로그램이 확인하지 못한 거절의 원인이다(그때 목록은 비어 있다).
type DiagnosticCoverageGaps struct {
	Class, Reason, Cause string
	Repeats              int
	Uncovered            []DiagnosticCoverageGapSurface
	UncoveredTotal       int
	Unsent               []DiagnosticCoverageGapSurface
	UnsentTotal          int
	Unregistered         []DiagnosticCoverageGapSurface
	UnregisteredTotal    int
	// ObjectNoSession은 객체 ID를 받는데 시험 계정 세션 요청이 닿지 않은 표면이다(D11 폭 하한).
	ObjectNoSession      []DiagnosticCoverageGapSurface
	ObjectNoSessionTotal int
	// ObjectSingleProbe·InjectionNoBaseline은 D11 깊이 하한을 못 채운 표면이다.
	ObjectSingleProbe        []DiagnosticCoverageGapSurface
	ObjectSingleProbeTotal   int
	InjectionNoBaseline      []DiagnosticCoverageGapSurface
	InjectionNoBaselineTotal int
}

// DiagnosticCoverageGapSurface는 표면(메서드·경로) 하나와 시험하지 않은 유형이다. 기록이 없는 유형과 untested로 적힌 유형을 같이 담는다.
type DiagnosticCoverageGapSurface struct {
	Method, Path string
	Missing      []string
}

// DiagnosticGapSection은 보고서에 싣는 목록 한 묶음이다. Omitted는 저장 상한을 넘어 이름을 남기지 않은 수다.
type DiagnosticGapSection struct {
	Title   string
	Items   []string
	Omitted int
}

var coverageKindText = map[string]string{
	"injection": "주입(SQL·NoSQL·서버 측 코드·OS 명령)", "stored_script": "저장형 스크립트", "ssrf_redirect": "SSRF·열린 리다이렉트",
	"path_traversal": "경로 조작", "user_enumeration": "사용자 열거", "mass_assignment": "대량 할당",
	"numeric_and_replay": "수치 경계·반복 실행", "token_handling": "토큰 처리", "known_versions": "알려진 취약 버전",
	"session_handling": "세션 처리", "request_forgery": "요청 위조(CSRF)", "security_config": "보안 설정", "data_exposure": "데이터 노출",
}

var coverageCauseText = map[string]string{
	"unwired": "확인 연결 없음", "endpoints_unreadable": "endpoint 자산 읽기 실패", "endpoints_over_limit": "endpoint 자산 상한 초과",
	"records_unreadable": "시험 범위 기록 읽기 실패", "records_over_limit": "시험 범위 기록 상한 초과", "requests_unreadable": "진단 요청 기록 읽기 실패",
	"inventory_incomplete": "탐색 끝점 자산 등록 미완료",
}

// DiagnosticCoverageGapSections는 미결 목표의 시험하지 못한 것을 보고서 묶음으로 만든다. 미결은 시험하지 못한 것이지 취약점이
// 없다는 뜻이 아니다(절대 규칙 5).
func DiagnosticCoverageGapSections(g *DiagnosticGoals) []DiagnosticGapSection {
	if g == nil {
		return nil
	}
	var out []DiagnosticGapSection
	for _, c := range g.CoverageGaps {
		class, ok := goalClassText[c.Class]
		if !ok {
			class = "알 수 없는 유형"
		}
		head := fmt.Sprintf("%s 목표 판단 불가(같은 거절 %d번)", class, c.Repeats)
		if c.Cause != "" {
			cause, ok := coverageCauseText[c.Cause]
			if !ok {
				cause = "원인 확인 불가"
			}
			out = append(out, DiagnosticGapSection{Title: head + ": 시험 범위를 확인하지 못함(" + cause + ")"})
			continue
		}
		surfaces := func(title string, list []DiagnosticCoverageGapSurface, total int) {
			if total == 0 {
				return
			}
			sec := DiagnosticGapSection{Title: fmt.Sprintf("%s: %s %d개", head, title, total), Omitted: total - len(list)}
			for _, s := range list {
				path := s.Path
				if path == "" {
					// 보호 값 검사로 경로를 남기지 않은 송신이다.
					path = "(경로를 남기지 않은 요청)"
				}
				item := strings.TrimSpace(s.Method + " " + path)
				if len(s.Missing) > 0 {
					kinds := make([]string, 0, len(s.Missing))
					for _, k := range s.Missing {
						if t, ok := coverageKindText[k]; ok {
							kinds = append(kinds, t)
						} else {
							kinds = append(kinds, k)
						}
					}
					item += " — 시험하지 않은 유형: " + strings.Join(kinds, ", ")
				}
				sec.Items = append(sec.Items, item)
			}
			out = append(out, sec)
		}
		surfaces("시험하지 않은 유형이 남은 표면", c.Uncovered, c.UncoveredTotal)
		surfaces("시도함으로 기록했지만 이 회차에 닿은 진단 요청이 없는 표면(보내지 않았거나 모두 형식 거절)", c.Unsent, c.UnsentTotal)
		surfaces("endpoint 자산 없이 보낸 진단 요청", c.Unregistered, c.UnregisteredTotal)
		surfaces("객체 ID를 받는데 시험 계정 세션으로 보낸 진단 요청이 없는 표면", c.ObjectNoSession, c.ObjectNoSessionTotal)
		surfaces("객체 ID를 받는데 시험 계정 하나·경로 하나로만 요청한 표면", c.ObjectSingleProbe, c.ObjectSingleProbeTotal)
		surfaces("주입을 시도함으로 적었지만 정상 처리 응답(대조)이 없는 입력 표면", c.InjectionNoBaseline, c.InjectionNoBaselineTotal)
	}
	return out
}

// DiagnosticUnresolvedGoal은 미결 목표 하나의 유형(idor·access_control·other·session_config)과 사유다.
type DiagnosticUnresolvedGoal struct{ Class, Reason string }

var goalClassText = map[string]string{"idor": "IDOR", "access_control": "접근통제", "other": "그 밖의 유형", "session_config": "세션·요청 위조·설정·데이터 노출"}
var goalReasonText = map[string]string{
	"test_accounts_unavailable": "인증 가능한 시험 계정 부족",
	// 그 밖 유형 목표의 시험 범위 확인이 같은 거절로 이어져 닫힘(agent prove_goal, 작업 54).
	"coverage_record_incomplete": "시험 범위 기록 미완(같은 거절 반복)",
	"coverage_check_unavailable": "시험 범위 확인 불가(같은 거절 반복)",
	// 진단 Planner가 열린·도는 의도 없이 '멈춤' 라운드를 연달아 의도 0개로 끝내 남은 목표가 닫힘(server planner_stall.go, 작업 63).
	"planner_no_direction": "계획자가 새 진단 방향 없이 멈춤(시험하지 못함)",
}

// DiagnosticGoalText는 목표 결론 한 줄이다. 목표가 없으면 빈 값이다. 미결은 시험하지 못한 것이라 '취약점 없음'으로 읽지
// 않게 문구에 적는다(절대 규칙 5).
func DiagnosticGoalText(g *DiagnosticGoals) string {
	if g == nil || g.Total == 0 {
		return ""
	}
	text := fmt.Sprintf("목표 %d개: 달성(계획자 판단) %d · 판단 불가 %d · 결론 없음 %d", g.Total, g.Met, g.Unresolved, g.Open)
	var parts []string
	for _, u := range g.UnresolvedGoals {
		class, ok := goalClassText[u.Class]
		if !ok {
			class = "알 수 없는 유형"
		}
		reason, ok := goalReasonText[u.Reason]
		if !ok {
			reason = "사유 확인 불가"
		}
		parts = append(parts, class+": "+reason)
	}
	if len(parts) > 0 {
		text += "(" + strings.Join(parts, ", ") + ")"
	}
	if g.Unresolved > 0 {
		text += ". 판단 불가는 시험하지 못했다는 뜻이며 취약점이 없다는 뜻이 아닙니다."
	} else {
		text += "."
	}
	return text
}
