package main

import (
	"testing"
	"time"

	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/report"
	"github.com/Autumn-27/artex/server"
)

// 읽기 기반 비교 입력: "인증 없이 열림" 확정에 필요한 정책 사실은 운영자가 그 경로에 직접 소유자 전용이라고 답한 적용 정책일 때만
// 참이다(결정안 docs/unauthenticated-owner-data-decision.md §3-4). 선언 진술 재사용이면 거짓이다.
func TestReadReviewInputPolicyOperatorStated(t *testing.T) {
	base := e3contract.Input{TargetRef: "target-1", AdmittedTypes: 1, RequestTimeout: 10 * time.Second,
		Owner: e3contract.Account{Label: "tester-a"}, Cross: e3contract.Account{Label: "tester-b"}}
	for name, tc := range map[string]struct {
		origin, choice string
		want           bool
	}{
		"운영자 소유자 전용": {report.AccessPolicyOriginOperator, "owner_only", true},
		"선언 재사용":     {report.AccessPolicyOriginDeclaration, "owner_only", false},
		"운영자 다른 답":   {report.AccessPolicyOriginOperator, "public", false},
		"출처 없음":      {"", "owner_only", false},
	} {
		plan := &accessReviewPlan{kind: accessPolicyObject, direction: e3contract.ReadDirectionDeclaration, owner: "tester-a", cross: "tester-b",
			object: e3contract.ObjectSpec{Ref: "candidate-1"}, applied: server.AccessReviewApplied{PolicyOrigin: tc.origin, PolicyChoice: tc.choice}}
		in := readReviewInput(base, plan)
		if in.PolicyOperatorStated != tc.want || in.Owner.Label != "tester-a" || in.Cross.Label != "tester-b" || in.RequestTimeout != base.RequestTimeout {
			t.Fatalf("%s: %+v", name, in)
		}
	}
	base.AdmittedTypes = 0
	if in := readReviewInput(base, &accessReviewPlan{owner: "tester-a", cross: "tester-b"}); in.RequestTimeout != 0 {
		t.Fatal("확정 몫이 없는데 시간 상한이 남음")
	}
}
