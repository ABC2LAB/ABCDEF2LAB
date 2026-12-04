package server

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/Autumn-27/artex/candidateverify"
)

// 9칸-2a: 계정 붙은 후보(원래 관찰에 계정 참조)는 #950 계획 API 가 대상 로그인 방식(9칸) 조회 전에 409 고정 사유로 거부한다.
// 계정 참조 없는 원본은 막지 않는다(응답을 쓰지 않음).
func TestCandidateAccountBoundPlanRefused(t *testing.T) {
	var original candidateverify.StoredObservationV2
	original.Source.Observation.RequestAccountRef = "account-rev-tester-a"
	w := httptest.NewRecorder()
	if !refuseAccountBoundCandidatePlan(w, &original) || w.Code != 409 || candidateErrorCode(t, w) != CandidateAccountVerificationUnavailable {
		t.Fatalf("계정 붙은 원본의 계획이 고정 사유로 거부되지 않음: %d %s", w.Code, w.Body.String())
	}
	// 알 수 없는 헤더를 함께 실은 원본은 계정 참조가 비어도 계정 후보와 같은 사유로 거부한다(#1055 민준 리뷰 P3-5).
	var unknown candidateverify.StoredObservationV2
	unknown.Source.Observation.RequestAuthContext = "unknown"
	w = httptest.NewRecorder()
	if !refuseAccountBoundCandidatePlan(w, &unknown) || w.Code != 409 || candidateErrorCode(t, w) != CandidateAccountVerificationUnavailable {
		t.Fatalf("unknown 문맥 원본의 계획이 계정 후보 사유로 거부되지 않음: %d %s", w.Code, w.Body.String())
	}
	var anonymous candidateverify.StoredObservationV2
	anonymous.Source.Observation.RequestAuthContext = "none"
	for name, o := range map[string]*candidateverify.StoredObservationV2{"익명 원본": &anonymous, "문맥 없는 원본": {}, "원본 없음": nil} {
		w := httptest.NewRecorder()
		if refuseAccountBoundCandidatePlan(w, o) || w.Body.Len() != 0 {
			t.Fatalf("%s의 계획을 막음: %s", name, w.Body.String())
		}
	}
}

// 9칸-2a 전에 만든 계정 붙은 계획(계정 참조 또는 로그인 준비)은 승인 · 실행 다시 시작을 같은 이름으로 거부한다. 거부는 송신이
// 없어 받고, 익명 계획 승인은 막지 않는다.
func TestCandidateAccountBoundApprovalRefused(t *testing.T) {
	for name, plan := range map[string]CandidateLLMPlan{
		"계정 참조":  {AccountRef: "account-rev-tester-a"},
		"로그인 준비": {AuthPreparation: &CandidateLLMAuthPreparation{Method: "POST", ExactPath: "/login"}},
	} {
		w := httptest.NewRecorder()
		if !refuseAccountBoundCandidateApproval(w, plan, "approved") || w.Code != 409 || candidateErrorCode(t, w) != CandidateAccountVerificationUnavailable {
			t.Fatalf("%s 계획 승인이 고정 사유로 거부되지 않음: %d %s", name, w.Code, w.Body.String())
		}
		w = httptest.NewRecorder()
		if refuseAccountBoundCandidateApproval(w, plan, "rejected") || w.Body.Len() != 0 {
			t.Fatalf("%s 계획의 거부를 막음", name)
		}
	}
	w := httptest.NewRecorder()
	if refuseAccountBoundCandidateApproval(w, CandidateLLMPlan{}, "approved") || w.Body.Len() != 0 {
		t.Fatal("익명 계획 승인을 막음")
	}
}

// 닫힌 표: 계정 붙은 후보의 실행 종료는 승인 다음 단계(6)의 실패에서만 고정 사유를 받는다. 다른 단계 · 모르는 사유는 표 밖이다.
func TestCandidateLLMStepReasonTableAccountReason(t *testing.T) {
	for _, c := range []struct {
		step          int
		state, reason string
		rejected      bool
	}{
		{6, "failed", CandidateAccountVerificationUnavailable, false},
		{6, "failed", "candidate_execution_unavailable", false},
		{6, "running", "execution_started", false},
		{5, "approved", "user_approved", false},
		{7, "failed", CandidateAccountVerificationUnavailable, true},
		{5, "failed", CandidateAccountVerificationUnavailable, true},
		{6, "failed", "candidate_auth_preparation_unavailable", true},
		{0, "requested", "selected_by_user", true},
	} {
		if got := candidateLLMStepReasonRejected(c.step, c.state, c.reason); got != c.rejected {
			t.Fatalf("단계 %d %s/%s: 표 밖=%v, 기대 %v", c.step, c.state, c.reason, got, c.rejected)
		}
	}
}

func candidateErrorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	return body["error"]
}
