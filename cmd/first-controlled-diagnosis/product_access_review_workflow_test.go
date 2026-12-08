package main

import (
	"slices"
	"testing"

	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/server"
)

// 사전 승인 범위 원본은 모든 계획을, 사용자 승인 모드 원본은 읽기 계획만 연다(사용자 결정 2026-12-07). 사용자 승인 원본의
// 표식 확정(쓰기)과 요청마다 확인 방식, 알 수 없는 값은 고정 사유로 거부한다(#1089 리뷰 2026-12-05).
func TestAccessReviewApprovalRefusal(t *testing.T) {
	cases := []struct {
		mode     e2proxy.ApprovalMode
		readOnly bool
		want     string
	}{
		{e2proxy.ApprovalPreauthorizedScope, false, ""},
		{e2proxy.ApprovalPreauthorizedScope, true, ""},
		{e2proxy.ApprovalWorkbenchV1, true, ""},
		{e2proxy.ApprovalWorkbenchV1, false, server.AccessReviewReasonApprovalModeUnsupported},
		{e2proxy.ApprovalConfirmEveryRequest, true, server.AccessReviewReasonApprovalModeUnsupported},
		{e2proxy.ApprovalConfirmEveryRequest, false, server.AccessReviewReasonApprovalModeUnsupported},
		{"", true, server.AccessReviewReasonApprovalModeUnsupported},
		{"other", true, server.AccessReviewReasonApprovalModeUnsupported},
	}
	for _, c := range cases {
		if got := accessReviewApprovalRefusal(c.mode, c.readOnly); got != c.want {
			t.Errorf("%q readOnly=%v: %q, want %q", c.mode, c.readOnly, got, c.want)
		}
	}
}

// 읽기 계획은 기능 수준 비교(D1)와 기존 객체 읽기 비교(R1)뿐이다. 표식을 만드는 수평 확정(객체 없음)과 계획 없음은 아니다.
func TestAccessReviewReadOnly(t *testing.T) {
	function := &accessReviewPlan{kind: accessPolicyFunction}
	objectRead := &accessReviewPlan{kind: accessPolicyObject, object: e3contract.ObjectSpec{Ref: "candidate-1"}}
	marker := &accessReviewPlan{kind: accessPolicyObject}
	unknown := &accessReviewPlan{kind: "other", object: e3contract.ObjectSpec{Ref: "candidate-1"}}
	if !accessReviewReadOnly(function) || !accessReviewReadOnly(objectRead) {
		t.Fatal("read plans not read-only")
	}
	if accessReviewReadOnly(marker) || accessReviewReadOnly(unknown) || accessReviewReadOnly(nil) {
		t.Fatal("marker, unknown, or nil plan counted as read-only")
	}
}

// 사용자 승인 원본의 읽기 후속 검토는 워크플로를 떼고(제외 경로 이어받기) 사전 승인으로 바뀐다. 자동 모드 쓰기 동의가 없는 대상이면
// 대상 경로 규칙은 AI 자동 원본처럼 GET·HEAD만 남고, 목적이 붙은 설정 로그인 규칙은 그대로다. 거부되는 조합은 정책을 건드리지
// 않는다(거부 기록 뒤 쓰지 않지만 반쯤 바뀐 정책을 남기지 않는다).
func TestOpenAccessReviewApproval(t *testing.T) {
	rules := func() []server.E2HTTPFileRule {
		return []server.E2HTTPFileRule{
			{Ref: "target-path-a", PathPrefix: "/books", Methods: []string{"GET", "HEAD", "POST", "PUT"}},
			{Ref: "target-path-b", PathPrefix: "/upload", Methods: []string{"POST"}},
			{Ref: "auth-login", PathPrefix: "/users/v1/login", Methods: []string{"POST"}, Purpose: e2proxy.PurposeAuthPrep},
		}
	}
	manual := func() server.E2HTTPFilePolicy {
		return server.E2HTTPFilePolicy{ApprovalMode: e2proxy.ApprovalWorkbenchV1, Rules: rules(), Workflow: &server.E2HTTPWorkflowPolicy{
			Format: diagnosisflow.Version, Mode: diagnosisflow.Manual, ExcludedPaths: []string{"/logout"}}}
	}
	opened := manual()
	excluded, reason := openAccessReviewApproval(&opened, true, false)
	if reason != "" || opened.ApprovalMode != e2proxy.ApprovalPreauthorizedScope || opened.Workflow != nil ||
		!slices.Equal(excluded, []string{"/logout"}) || !slices.Equal(opened.ExcludedPathList(), excluded) {
		t.Fatalf("manual read review not opened: %q %+v %v", reason, opened, excluded)
	}
	if len(opened.Rules) != 2 || opened.Rules[0].Ref != "target-path-a" || !slices.Equal(opened.Rules[0].Methods, []string{"GET", "HEAD"}) ||
		opened.Rules[1].Ref != "auth-login" || !slices.Equal(opened.Rules[1].Methods, []string{"POST"}) {
		t.Fatalf("manual rules without auto write consent not narrowed like an auto original: %+v", opened.Rules)
	}
	consented := manual()
	if _, reason = openAccessReviewApproval(&consented, true, true); reason != "" || len(consented.Rules) != 3 ||
		!slices.Equal(consented.Rules[0].Methods, []string{"GET", "HEAD", "POST", "PUT"}) {
		t.Fatalf("manual rules with auto write consent changed: %q %+v", reason, consented.Rules)
	}
	refused := manual()
	excluded, reason = openAccessReviewApproval(&refused, false, false)
	if reason != server.AccessReviewReasonApprovalModeUnsupported || excluded != nil ||
		refused.ApprovalMode != e2proxy.ApprovalWorkbenchV1 || refused.Workflow == nil || refused.ExcludedPaths != nil ||
		len(refused.Rules) != 3 || !slices.Equal(refused.Rules[0].Methods, []string{"GET", "HEAD", "POST", "PUT"}) {
		t.Fatalf("manual marker review not refused untouched: %q %+v %v", reason, refused, excluded)
	}
	// AI 자동 원본은 원래 정책 그대로 쓴다(대상 경로 규칙은 발급 때 이미 쓰기 동의대로 정해짐).
	auto := server.E2HTTPFilePolicy{ApprovalMode: e2proxy.ApprovalPreauthorizedScope, Rules: rules(), Workflow: &server.E2HTTPWorkflowPolicy{
		Format: diagnosisflow.Version, Mode: diagnosisflow.Auto}}
	if excluded, reason = openAccessReviewApproval(&auto, false, false); reason != "" || len(excluded) != 0 || auto.Workflow != nil ||
		auto.ApprovalMode != e2proxy.ApprovalPreauthorizedScope || len(auto.Rules) != 3 {
		t.Fatalf("auto marker review not opened: %q %+v %v", reason, auto, excluded)
	}
}

// 실행 경로가 원본 정책을 여는 자리는 읽기 계획 여부를 계획에서, 자동 모드 쓰기 동의를 대상 판에서 읽는다(#1164 민준 리뷰).
// 사용자 승인 원본의 표식 확정은 고정 사유로 닫히고 정책은 그대로다. 읽기 계획은 동의가 없으면 대상 경로 규칙이 GET·HEAD만
// 남고(되돌릴 수 있는 쓰기만 있고 자동 모드 동의 판이 아닌 대상 포함), 동의가 있으면 쓰기 메서드가 남는다.
func TestOpenAccessReviewFor(t *testing.T) {
	manual := func() server.E2HTTPFilePolicy {
		return server.E2HTTPFilePolicy{ApprovalMode: e2proxy.ApprovalWorkbenchV1, Rules: []server.E2HTTPFileRule{
			{Ref: "target-path-a", PathPrefix: "/books", Methods: []string{"GET", "HEAD", "POST", "PUT"}}},
			Workflow: &server.E2HTTPWorkflowPolicy{Format: diagnosisflow.Version, Mode: diagnosisflow.Manual}}
	}
	marker := &accessReviewPlan{kind: accessPolicyObject}
	objectRead := &accessReviewPlan{kind: accessPolicyObject, object: e3contract.ObjectSpec{Ref: "candidate-1"}}
	function := &accessReviewPlan{kind: accessPolicyFunction}
	noConsent := productTargetRecord{}
	otherConsent := productTargetRecord{ReversibleWrites: true, WriteConsent: "other"}
	consent := productTargetRecord{ReversibleWrites: true, WriteConsent: productWriteConsentAuto}

	refused := manual()
	if excluded, reason := openAccessReviewFor(&refused, marker, consent); reason != server.AccessReviewReasonApprovalModeUnsupported ||
		excluded != nil || refused.ApprovalMode != e2proxy.ApprovalWorkbenchV1 || refused.Workflow == nil ||
		!slices.Equal(refused.Rules[0].Methods, []string{"GET", "HEAD", "POST", "PUT"}) {
		t.Fatalf("manual marker plan not refused untouched: %q %+v", reason, refused)
	}
	for _, c := range []struct {
		name    string
		plan    *accessReviewPlan
		target  productTargetRecord
		methods []string
	}{
		{"object read without consent", objectRead, noConsent, []string{"GET", "HEAD"}},
		{"function without consent", function, noConsent, []string{"GET", "HEAD"}},
		{"reversible writes without auto consent", objectRead, otherConsent, []string{"GET", "HEAD"}},
		{"object read with consent", objectRead, consent, []string{"GET", "HEAD", "POST", "PUT"}},
	} {
		opened := manual()
		if _, reason := openAccessReviewFor(&opened, c.plan, c.target); reason != "" || opened.ApprovalMode != e2proxy.ApprovalPreauthorizedScope ||
			opened.Workflow != nil || len(opened.Rules) != 1 || !slices.Equal(opened.Rules[0].Methods, c.methods) {
			t.Errorf("%s: %q %+v", c.name, reason, opened)
		}
	}
}

// 작업 16 종단에서 발견: 원본 회차가 워크플로 모드면 후속 검토가 시작 전에 모두 실패했다. 후속 검토 정책은 워크플로 칸을 떼고
// 운영자 제외 경로만 최상위 칸으로 이어받는다(E②가 계속 송신마다 거부). 워크플로가 아닌 원본 회차는 그대로다.
func TestDetachFollowupWorkflowCarriesExcludedPaths(t *testing.T) {
	policy := server.E2HTTPFilePolicy{Workflow: &server.E2HTTPWorkflowPolicy{Format: diagnosisflow.Version, Mode: "ai_auto_v1",
		ExcludedPaths: []string{"/logout", "/users/v1/*/password"}}}
	excluded := detachFollowupWorkflow(&policy)
	if policy.Workflow != nil || !slices.Equal(policy.ExcludedPaths, []string{"/logout", "/users/v1/*/password"}) ||
		!slices.Equal(excluded, policy.ExcludedPaths) || !slices.Equal(policy.ExcludedPathList(), excluded) {
		t.Fatalf("workflow not detached with exclusions carried: %+v %v", policy, excluded)
	}
	// 돌려준 목록은 사본이다(정책 칸을 바꿔도 기대값이 바뀌지 않는다).
	policy.ExcludedPaths[0] = "/changed"
	if excluded[0] != "/logout" {
		t.Fatal("returned exclusions alias the policy field")
	}
	noExcluded := server.E2HTTPFilePolicy{Workflow: &server.E2HTTPWorkflowPolicy{Format: diagnosisflow.Version, Mode: "user_approval_v1"}}
	if got := detachFollowupWorkflow(&noExcluded); noExcluded.Workflow != nil || noExcluded.ExcludedPaths != nil || len(got) != 0 {
		t.Fatalf("workflow without exclusions: %+v %v", noExcluded, got)
	}
	plain := server.E2HTTPFilePolicy{}
	if got := detachFollowupWorkflow(&plain); plain.Workflow != nil || plain.ExcludedPaths != nil || len(got) != 0 {
		t.Fatalf("non-workflow policy changed: %+v %v", plain, got)
	}
}
