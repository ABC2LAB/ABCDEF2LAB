package server

import (
	"testing"
	"time"

	"github.com/Autumn-27/artex/report"
)

// 결정안 unauthenticated-owner-data-decision §3-4: 현재 판정 근거 시도가 선언 재사용 정책으로 돌아 세션 없는 요청에도 열림(판단 불가
// object_public_response)으로 끝났을 때만 정책 질문을 다시 연다. 운영자 정책으로 돈 시도·다른 사유·다른 값·결정 시도가 아닌 재시도는
// 그 판단을 바꾸지 않는다.
func TestCandidateAccessObservationDeclarationPublicResponsePostgres(t *testing.T) {
	c := seedAccessReview(t, "insufficient")
	pool := c.server.m.pg.DB
	reopened := func(stage string) bool {
		t.Helper()
		got, found, err := ReadCandidateAccessObservation(t.Context(), pool, c.taskID, c.candidate)
		if err != nil || !found {
			t.Fatalf("%s: found=%t err=%v", stage, found, err)
		}
		return got.DeclarationPublicResponse
	}
	at := time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)
	applied := func(origin string) AccessReviewApplied {
		a := AccessReviewApplied{Class: report.AccessClassBOLA, DirectObjectReference: true, PolicyChoice: "owner_only", PolicyOrigin: origin,
			PolicyStatedBy: "ARTEX", PolicyStatedAt: at, ReadDirection: report.AccessReadDirectionDeclaration, OwnerAccountLabel: "tester-a", CrossAccountLabel: "tester-b"}
		if origin == report.AccessPolicyOriginDeclaration {
			a.PolicyReused = true
		}
		return a
	}
	public := []string{"policy_deny_resolved", "read_subjects_member_verified", "object_public_response"}
	review := func(key, origin, value string, reasons []string) {
		t.Helper()
		id := c.selectReview(t, key)
		_, _, runRef := c.startExecutionApplied(t, id, applied(origin))
		result := &report.DiagnosticAccessResult{OracleValue: value, TargetSent: true, TargetObserved: true, OracleReasons: reasons, ProductReasons: []string{}}
		if err := FinishAccessReview(t.Context(), pool, id, runRef, "completed", "insufficient", AccessReviewReasonUndecidable, result); err != nil {
			t.Fatalf("%s: %v", key, err)
		}
	}

	if reopened("운영자 정책·근거 부족") {
		t.Fatal("운영자 정책으로 돈 판단 불가에 정책 질문을 다시 엶")
	}
	review("decl-other", report.AccessPolicyOriginDeclaration, "undecidable", []string{"data_unverifiable"})
	if reopened("선언 정책·다른 사유") {
		t.Fatal("세션 없는 열림이 아닌 판단 불가에 다시 엶")
	}
	review("decl-suspected", report.AccessPolicyOriginDeclaration, "suspected", public)
	if reopened("선언 정책·의심") {
		t.Fatal("판단 불가가 아닌 값에 다시 엶")
	}
	review("decl-public", report.AccessPolicyOriginDeclaration, "undecidable", public)
	if !reopened("선언 정책·세션 없는 열림") {
		t.Fatal("선언 정책으로 돈 세션 없는 열림에 정책 질문을 다시 열지 않음")
	}
	// 대상을 다시 보지 못한 재시도는 결정 시도가 아니라 판단을 바꾸지 않는다.
	retry := c.selectReview(t, "decl-public-retry")
	if err := FailAccessReviewBeforeStart(t.Context(), pool, retry, "reset_confirmation_missing"); err != nil {
		t.Fatal(err)
	}
	if !reopened("관찰 없는 재시도 뒤") {
		t.Fatal("결정 시도가 아닌 재시도가 다시 연 질문을 닫음")
	}
	// 운영자가 답한 뒤 다시 고른 시도가 결정 시도가 되면 또 묻지 않는다(같은 사유여도).
	review("operator-public", report.AccessPolicyOriginOperator, "undecidable", public)
	if reopened("운영자 정책·세션 없는 열림") {
		t.Fatal("운영자 정책으로 돈 시도 뒤에도 다시 엶")
	}
}
