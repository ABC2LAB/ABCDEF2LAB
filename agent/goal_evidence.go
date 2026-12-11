package agent

import (
	"context"
	"encoding/json"
)

// GoalClassIDOR는 제품 진단 고정 목표 가운데 IDOR 목표의 유형 값이다(준비 단계 urlDiagnosisGoalSpecs). prove_goal은 이 유형과
// 접근통제 유형의 목표에 실행 기록 근거를 요구한다(접근통제는 D9, 2026-12-11).
const GoalClassIDOR = "IDOR"

// GoalClassAccessControl은 제품 진단 고정 목표 가운데 접근통제 목표의 유형 값이다(준비 단계 urlDiagnosisGoalSpecs).
const GoalClassAccessControl = "Broken Access Control"

// E2HTTPIDORGoalRecordsUnavailable은 실행 기록을 읽지 못해 IDOR 목표 근거를 확인할 수 없을 때 모델에 돌려주는 거절 문장이다.
const E2HTTPIDORGoalRecordsUnavailable = "prove_goal refused for the IDOR goal: this run's E2 request records could not be read, so the cross-account requests cannot be checked."

// E2HTTPAccessControlGoalRecordsUnavailable은 실행 기록을 읽지 못해 접근통제 목표 근거를 확인할 수 없을 때 모델에 돌려주는 거절 문장이다.
const E2HTTPAccessControlGoalRecordsUnavailable = "prove_goal refused for the broken access control goal: this run's E2 request records could not be read, so the test account and no-session requests cannot be checked."

// E2HTTPGoalEvidence는 진단 Planner의 prove_goal이 목표 유형별 실행 기록 근거를 묻는 함수다. 근거가 있으면 빈 값, 없으면 모델에
// 돌려줄 거절 문장(영어)을 돌려준다. 모델이 고른 사실 노드의 글은 근거로 보지 않는다(사용자 결정 2026-12-03: 12/3 최종 체인에서
// IDOR 목표가 교차 계정 요청 없이 약한 사실로 met이 됨).
type E2HTTPGoalEvidence func(vulnClass string) (refusal string)

type e2HTTPGoalEvidenceKey struct{}

// WithE2HTTPGoalEvidence는 진단 Planner 문맥에 목표 근거 확인 함수를 싣는다. 없으면 prove_goal은 원본대로 동작한다.
func WithE2HTTPGoalEvidence(ctx context.Context, check E2HTTPGoalEvidence) context.Context {
	return context.WithValue(ctx, e2HTTPGoalEvidenceKey{}, check)
}

// E2HTTPGoalEvidenceFrom은 진단 Planner 문맥의 목표 근거 확인 함수다. 진단 Planner인데 함수가 없으면(준비 단계 첫 계획처럼
// 실행 기록이 아직 없는 문맥) IDOR·접근통제 목표를 거절한다. 진단 Planner가 아니면 nil이라 prove_goal은 원본대로 동작한다.
func E2HTTPGoalEvidenceFrom(ctx context.Context) E2HTTPGoalEvidence {
	if !isE2HTTPPlanning(ctx) {
		return nil
	}
	if check, _ := ctx.Value(e2HTTPGoalEvidenceKey{}).(E2HTTPGoalEvidence); check != nil {
		return check
	}
	return func(vulnClass string) string {
		switch vulnClass {
		case GoalClassIDOR:
			return E2HTTPIDORGoalRecordsUnavailable
		case GoalClassAccessControl:
			return E2HTTPAccessControlGoalRecordsUnavailable
		}
		return ""
	}
}

func goalVulnClass(payload json.RawMessage) string {
	var p struct {
		VulnClass string `json:"vulnclass"`
	}
	_ = json.Unmarshal(payload, &p)
	return p.VulnClass
}
