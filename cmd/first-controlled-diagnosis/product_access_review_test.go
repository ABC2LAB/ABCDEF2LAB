package main

import (
	"strings"
	"testing"

	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/oracle"
	"github.com/Autumn-27/artex/report"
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
	// 보고서 D4: 객체 수평 확정은 BOLA·세부 IDOR, 정책 답이 없으면 선언의 소유자 전용 진술을 재사용한 판으로 남긴다.
	if plan.applied != (server.AccessReviewApplied{Class: report.AccessClassBOLA, DirectObjectReference: true, PolicyChoice: "owner_only",
		PolicyOrigin: report.AccessPolicyOriginDeclaration, PolicyReused: true, PolicyStatedBy: plan.declaration.DeclaredBy,
		PolicyStatedAt: plan.declaration.DeclaredAt}) {
		t.Fatalf("declaration plan applied summary: %+v", plan.applied)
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
	if w, plan := waitFor(obs, &owner); len(w) != 0 || plan == nil || plan.policyDigest != owner.Digest ||
		plan.applied != (server.AccessReviewApplied{Class: report.AccessClassBOLA, DirectObjectReference: true, PolicyChoice: "owner_only",
			PolicyOrigin: report.AccessPolicyOriginOperator, PolicyReused: owner.Source.TaskID != job.TaskID,
			PolicyStatedBy: owner.StatedBy, PolicyStatedAt: owner.StatedAt}) {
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

// 기능 수준 후보의 수직 비교(BFLA D1) 준비 조건(계약 selected-access-review §5): 정확한 GET 기능 하나, 관리자 전용 정책과 운영자의
// 조회 전용 진술, 관리자·일반 회원 역할 진술 계정, 유효 선언(신원 경로)이 다 있을 때만 실행 입력이 생긴다. 쓰기 동의는 보지 않는다.
func TestFunctionReviewReadiness(t *testing.T) {
	r, _, target, _ := declarationTestTarget(t)
	for _, label := range []string{"admin-a", "tester-a"} {
		if _, err := r.registerAccount("ARTEX", target.ID, label); err != nil {
			t.Fatal(err)
		}
		if _, err := r.setAccountCredential("ARTEX", target.ID, label, diagnosisprep.AccountCredential{Username: "u-" + label, Password: "p-" + label}); err != nil {
			t.Fatal(err)
		}
	}
	b := &urlPreparationRuntime{product: &productRuntime{targets: r}}
	job := &diagnosisprep.Job{ID: "job-x", TaskID: "9", Scope: &diagnosisprep.Scope{TargetRef: target.ID}}
	obs := &candidateAccessObservationView{Method: "GET", Path: "/app/admin/users", Template: "/app/admin/users"}
	waitFor := func(o *candidateAccessObservationView, journal *productAccessPolicy) ([]string, *accessReviewPlan) {
		t.Helper()
		return b.reviewReadiness(accessPolicyFunction, job, o, 11, journal)
	}
	if w, plan := waitFor(obs, nil); plan != nil || !containsAll(w, accessWaitDeclarationMissing, accessWaitAdminMissing, accessWaitAccountsUnconfirmed) {
		t.Fatalf("no declaration or roles: %v %v", w, plan)
	}
	if _, err := r.putDeclaration("ARTEX", target.ID, target.Revision, declarationTestInput()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.setAccountRole("ARTEX", target.ID, "admin-a", diagnosisprep.AccountRoleAdmin); err != nil {
		t.Fatal(err)
	}
	if _, err := r.setAccountRole("ARTEX", target.ID, "tester-a", diagnosisprep.AccountRoleMember); err != nil {
		t.Fatal(err)
	}
	// 정책 답이 없으면 실행 입력이 없다(정책 질문 policy_unresolved가 따로 보인다).
	if w, plan := waitFor(obs, nil); plan != nil || len(w) != 0 {
		t.Fatalf("no policy answer: %v %v", w, plan)
	}
	scope := accessPolicyScope{Kind: accessPolicyFunction, Method: "GET", PathTemplate: "/app/admin/users"}
	src := accessPolicySource{TaskID: "9", CandidateID: 11, EvidenceDigest: strings.Repeat("d", 64), CallRef: "call-1"}
	// 조회 전용 진술은 기능 수준 정책에만 붙는다.
	if _, err := r.putAccessPolicy("ARTEX", target.ID, accessPolicyInput{Scope: accessPolicyScope{Kind: accessPolicyObject, Method: "GET",
		PathTemplate: "/app/notes/{id}"}, Choice: "owner_only", ReadOnly: true, Source: src}); err == nil {
		t.Fatal("object policy accepted a read-only statement")
	}
	allowed, err := r.putAccessPolicy("ARTEX", target.ID, accessPolicyInput{Scope: scope, Choice: "any_authenticated", ReadOnly: true, Source: src})
	if err != nil {
		t.Fatal(err)
	}
	if w, plan := waitFor(obs, &allowed); plan != nil || !containsAll(w, accessWaitPolicyNotAdminOnly) {
		t.Fatalf("member allowed: %v", w)
	}
	adminOnly, err := r.putAccessPolicy("ARTEX", target.ID, accessPolicyInput{Scope: scope, Choice: "admin_only", Supersedes: allowed.ID, Source: src})
	if err != nil {
		t.Fatal(err)
	}
	// 메서드가 GET이어도 운영자 조회 전용 진술 없이는 비교하지 않는다(D1).
	if w, plan := waitFor(obs, &adminOnly); plan != nil || !containsAll(w, accessWaitFunctionNotReadOnly) {
		t.Fatalf("admin only without read-only statement: %v", w)
	}
	readOnly, err := r.putAccessPolicy("ARTEX", target.ID, accessPolicyInput{Scope: scope, Choice: "admin_only", ReadOnly: true, Supersedes: adminOnly.ID, Source: src})
	if err != nil || readOnly.ID == adminOnly.ID {
		t.Fatalf("read-only statement not stored as a new version: %v", err)
	}
	w, plan := waitFor(obs, &readOnly)
	if len(w) != 0 || plan == nil || plan.kind != accessPolicyFunction || plan.privileged != "admin-a" || plan.unprivileged != "tester-a" ||
		plan.function != (e3contract.FunctionSpec{Ref: "candidate-11", Path: "/app/admin/users", DataPath: "."}) ||
		plan.candidate.Ref != "candidate-11" || plan.candidate.Method != "GET" || plan.candidate.PathPattern != "/app/admin/users" ||
		len(plan.candidate.QueryKeys) != 0 || plan.policyDigest != readOnly.Digest || plan.declarationDigest == "" ||
		plan.vertical != (e3contract.VerticalPolicy{MemberAccess: oracle.AccessDeny, Exception: oracle.ResolvedNone, ReadOnly: true, Registered: true}) ||
		plan.applied != (server.AccessReviewApplied{Class: report.AccessClassBFLA, PolicyChoice: "admin_only", PolicyOrigin: report.AccessPolicyOriginOperator,
			PolicyReadOnly: true, PolicyReused: readOnly.Source.TaskID != job.TaskID || readOnly.Source.CandidateID != 11,
			PolicyStatedBy: readOnly.StatedBy, PolicyStatedAt: readOnly.StatedAt}) {
		t.Fatalf("ready function plan: %v %+v", w, plan)
	}
	if !b.accessReviewPlanCurrent(job, obs, 11, plan) {
		t.Fatal("unchanged function plan rejected")
	}
	for _, o := range []*candidateAccessObservationView{
		{Method: "POST", Path: "/app/admin/users", Template: "/app/admin/users"},
		{Method: "GET", Path: "/app/admin/users/5", Template: "/app/admin/users/{id}"},
		{Method: "GET", Path: "/app/admin/%75sers", Template: "/app/admin/%75sers"},
		{Method: "GET", Path: "/", Template: "/"},
		{Method: "GET"},
	} {
		if w, plan := waitFor(o, &readOnly); plan != nil || !containsAll(w, accessWaitFunctionPath) {
			t.Fatalf("unsupported function %+v: %v", o, w)
		}
	}
	// 관리자 진술을 철회·변경하면 실행 중이던 계획도 멈춘다(D5: 자격 교체는 진술을 넘겨받지 않는다).
	if _, err := r.setAccountCredential("ARTEX", target.ID, "admin-a", diagnosisprep.AccountCredential{Username: "u-new", Password: "p-new"}); err != nil {
		t.Fatal(err)
	}
	if w, plan := waitFor(obs, &readOnly); plan != nil || !containsAll(w, accessWaitAdminMissing) {
		t.Fatalf("replaced admin credential kept role: %v", w)
	}
	if b.accessReviewPlanCurrent(job, obs, 11, plan) {
		t.Fatal("admin credential changed during execution but plan stayed current")
	}
}

func TestAccessReviewOutcomeFunctionDenied(t *testing.T) {
	ref := "candidate-11"
	res := e3contract.RunResult{Status: e3contract.StatusCompleted,
		Verdicts: []e3contract.Verdict{{ResourceType: e3contract.FunctionResourceType, Value: oracle.Undecidable,
			OracleReasons: []oracle.JudgeReason{oracle.ReasonFunctionMemberDenied, oracle.ReasonRolesStatedVerified, oracle.ReasonFunctionAccessDenied}}},
		Candidates: []e3contract.CandidateConfirmation{{CandidateRef: ref, ResourceType: e3contract.FunctionResourceType, Level: oracle.Suspected}}}
	if v, r := accessReviewOutcome(res, ref); v != "insufficient" || r != server.AccessReviewReasonAccessDenied {
		t.Fatalf("denied function: %s %s", v, r)
	}
	// 제품 사유(세션 만료 등)가 있으면 접근 거부로 적지 않는다.
	res.Verdicts[0].ProductReasons = []e3contract.ProductReason{e3contract.ReasonSessionExpired}
	if v, r := accessReviewOutcome(res, ref); v != "insufficient" || r != server.AccessReviewReasonUndecidable {
		t.Fatalf("unverified denial: %s %s", v, r)
	}
	res.Verdicts[0].ProductReasons, res.Verdicts[0].Value = nil, oracle.Confirmed
	if v, r := accessReviewOutcome(res, ref); v != "confirmed" || r != server.AccessReviewReasonConfirmed {
		t.Fatalf("confirmed function: %s %s", v, r)
	}
}
