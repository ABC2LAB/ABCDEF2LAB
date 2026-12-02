package main

import (
	"strings"
	"testing"

	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/oracle"
	"github.com/Autumn-27/artex/server"
)

// 후속 검토 준비 조건(계약 selected-access-review §2·§3): 선언·종류·계정 역할(D2·D5)·정책이 다 맞을 때만 실행 입력이 생기고, 하나라도
// 어긋나면 대기 사유만 낸다(송신 없음). 정책 저널이 없으면 선언의 owner_only를 재사용하고, 저널 답이 공유·공개면 충돌이다.
func TestAccessReviewReadiness(t *testing.T) {
	r, _, target, _ := declarationTestTarget(t)
	for _, label := range []string{"tester-a", "tester-b"} {
		if _, err := r.registerAccount("ARTEX", target.ID, label); err != nil {
			t.Fatal(err)
		}
		if _, err := r.setAccountCredential("ARTEX", target.ID, label, diagnosisprep.AccountCredential{Username: "u-" + label, Password: "p-" + label}); err != nil {
			t.Fatal(err)
		}
	}
	b := &urlPreparationRuntime{product: &productRuntime{targets: r}}
	job := &diagnosisprep.Job{ID: "job-x", TaskID: "9", Scope: &diagnosisprep.Scope{TargetRef: target.ID}}
	obs := &candidateAccessObservationView{Method: "GET", Path: "/app/notes/5", Template: "/app/notes/{id}"}
	waitFor := func(o *candidateAccessObservationView, journal *productAccessPolicy) ([]string, *accessReviewPlan) {
		t.Helper()
		return b.accessReviewReadiness(job, o, 7, journal)
	}
	if w, plan := waitFor(obs, nil); plan != nil || !containsAll(w, accessWaitDeclarationMissing) {
		t.Fatalf("no declaration: %v %v", w, plan)
	}
	if _, err := r.putDeclaration("ARTEX", target.ID, target.Revision, declarationTestInput()); err != nil {
		t.Fatal(err)
	}
	// 선언의 같은 등급 칸만으로는 받지 않는다: 두 계정이 지금 자격 판에 일반 회원으로 진술돼야 한다(D2·D5).
	if w, plan := waitFor(obs, nil); plan != nil || !containsAll(w, accessWaitAccountsUnconfirmed) {
		t.Fatalf("roles not stated: %v %v", w, plan)
	}
	for _, label := range []string{"tester-a", "tester-b"} {
		if _, err := r.setAccountRole("ARTEX", target.ID, label, diagnosisprep.AccountRoleMember); err != nil {
			t.Fatal(err)
		}
	}
	w, plan := waitFor(obs, nil)
	if len(w) != 0 || plan == nil || plan.candidate.Ref != "candidate-7" || plan.candidate.Method != "GET" ||
		plan.candidate.PathPattern != "/app/notes/{id}" || len(plan.candidate.QueryKeys) != 0 ||
		plan.declarationDigest == "" || plan.policyDigest != plan.declarationDigest || plan.record.Target.ID != target.ID {
		t.Fatalf("ready with declaration policy reuse: %v %+v", w, plan)
	}
	if !b.accessReviewPlanCurrent(job, obs, 7, plan) {
		t.Fatal("unchanged plan rejected")
	}
	if w, plan := waitFor(&candidateAccessObservationView{Method: "GET", Path: "/app/posts/5", Template: "/app/posts/{id}"}, nil); plan != nil || !containsAll(w, accessWaitDeclarationType) {
		t.Fatalf("unmatched type: %v", w)
	}
	if w, plan := waitFor(&candidateAccessObservationView{Method: "DELETE", Path: "/app/notes/5", Template: "/app/notes/{id}"}, nil); plan != nil || !containsAll(w, accessWaitDeclarationType) {
		t.Fatalf("non-read method: %v", w)
	}
	scope := accessPolicyScope{Kind: accessPolicyObject, Method: "GET", PathTemplate: "/app/notes/{id}"}
	src := accessPolicySource{TaskID: "9", CandidateID: 7, EvidenceDigest: strings.Repeat("d", 64), CallRef: "call-1"}
	public, err := r.putAccessPolicy("ARTEX", target.ID, accessPolicyInput{Scope: scope, Choice: "public", Source: src})
	if err != nil {
		t.Fatal(err)
	}
	if w, plan := waitFor(obs, &public); plan != nil || !containsAll(w, accessWaitPolicyConflict) {
		t.Fatalf("public answer vs owner_only declaration: %v", w)
	}
	if b.accessReviewPlanCurrent(job, obs, 7, plan) {
		t.Fatal("policy changed during execution but plan stayed current")
	}
	unknown, err := r.putAccessPolicy("ARTEX", target.ID, accessPolicyInput{Scope: scope, Choice: "unknown", Supersedes: public.ID, Source: src})
	if err != nil {
		t.Fatal(err)
	}
	if _, plan := waitFor(obs, &unknown); plan != nil {
		t.Fatal("unknown answer opened a follow-up")
	}
	owner, err := r.putAccessPolicy("ARTEX", target.ID, accessPolicyInput{Scope: scope, Choice: "owner_only", Supersedes: unknown.ID, Source: src})
	if err != nil {
		t.Fatal(err)
	}
	if w, plan := waitFor(obs, &owner); len(w) != 0 || plan == nil || plan.policyDigest != owner.Digest {
		t.Fatalf("journal owner_only: %v %+v", w, plan)
	}
	if b.accessReviewPlanCurrent(job, obs, 7, plan) {
		t.Fatal("new owner-only policy was treated as the previously frozen policy")
	}
	_, currentPlan := waitFor(obs, &owner)
	// 관리자로 진술한 계정이 끼면 수평 비교가 아니다.
	if _, err := r.setAccountRole("ARTEX", target.ID, "tester-b", diagnosisprep.AccountRoleAdmin); err != nil {
		t.Fatal(err)
	}
	if w, plan := waitFor(obs, &owner); plan != nil || !containsAll(w, accessWaitAccountsUnconfirmed) {
		t.Fatalf("admin cross account: %v", w)
	}
	if b.accessReviewPlanCurrent(job, obs, 7, currentPlan) {
		t.Fatal("role changed during execution but plan stayed current")
	}
	if _, err := r.setAccountRole("ARTEX", target.ID, "tester-b", diagnosisprep.AccountRoleMember); err != nil {
		t.Fatal(err)
	}
	// 자격 교체는 역할 확인을 넘겨받지 않는다(D5).
	if _, err := r.setAccountCredential("ARTEX", target.ID, "tester-b", diagnosisprep.AccountCredential{Username: "u-new", Password: "p-new"}); err != nil {
		t.Fatal(err)
	}
	if w, plan := waitFor(obs, &owner); plan != nil || !containsAll(w, accessWaitAccountsUnconfirmed) {
		t.Fatalf("replaced credential kept role: %v", w)
	}
	// 철회된 대상은 대기만.
	if _, err := r.revoke("ARTEX", target.ID); err != nil {
		t.Fatal(err)
	}
	if w, plan := waitFor(obs, &owner); plan != nil || !containsAll(w, accessWaitTargetNotApproved) {
		t.Fatalf("revoked target: %v", w)
	}
}

// 확정 단계 결과 요약(계약 §2): 고른 후보가 선언 종류 하나와 이어진 판정만 옮기고, 꺼짐·끊김·연결 없음은 판단 불가다.
func TestAccessReviewOutcome(t *testing.T) {
	ref := "candidate-7"
	linked := func(status e3contract.ConfirmationStatus, value oracle.VerdictValue, cc e3contract.CandidateConfirmation) e3contract.RunResult {
		return e3contract.RunResult{Status: status, Verdicts: []e3contract.Verdict{{ResourceType: "note", Value: value}}, Candidates: []e3contract.CandidateConfirmation{cc}}
	}
	ok := e3contract.CandidateConfirmation{CandidateRef: ref, ResourceType: "note", Level: oracle.Confirmed}
	for name, c := range map[string]struct {
		res             e3contract.RunResult
		verdict, reason string
	}{
		"confirmed":   {linked(e3contract.StatusCompleted, oracle.Confirmed, ok), "confirmed", server.AccessReviewReasonConfirmed},
		"allowed":     {linked(e3contract.StatusCompleted, oracle.Allowed, ok), "negative", server.AccessReviewReasonAllowed},
		"undecidable": {linked(e3contract.StatusCompleted, oracle.Undecidable, ok), "insufficient", server.AccessReviewReasonUndecidable},
		"not run":     {linked(e3contract.StatusDisabled, oracle.Confirmed, ok), "insufficient", server.AccessReviewReasonNotRun},
		"other candidate": {linked(e3contract.StatusCompleted, oracle.Confirmed,
			e3contract.CandidateConfirmation{CandidateRef: "candidate-8", ResourceType: "note"}), "insufficient", server.AccessReviewReasonUnlinked},
		"ambiguous link": {linked(e3contract.StatusCompleted, oracle.Confirmed,
			e3contract.CandidateConfirmation{CandidateRef: ref, Reason: "link_ambiguous"}), "insufficient", server.AccessReviewReasonUnlinked},
	} {
		if v, r := accessReviewOutcome(c.res, ref); v != c.verdict || r != c.reason {
			t.Errorf("%s: %s/%s", name, v, r)
		}
	}
}
