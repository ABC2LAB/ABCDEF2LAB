package main

import (
	"slices"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/oracle"
	"github.com/Autumn-27/artex/report"
	"github.com/Autumn-27/artex/responseevidence"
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
	// 선언이 없으면 후보별 검토 명세 경로다(계약 §4-3): 명세·역할 진술이 없는 동안 계획 없이 기다린다.
	if w, plan := waitFor(obs, nil); plan != nil || !containsAll(w, accessWaitReviewSpec) || containsAll(w, accessWaitDeclarationMissing) {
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
		PolicyStatedAt: plan.declaration.DeclaredAt, ReadDirection: report.AccessReadDirectionDeclaration,
		OwnerAccountLabel: "tester-a", CrossAccountLabel: "tester-b"}) {
		t.Fatalf("declaration plan applied summary: %+v", plan.applied)
	}
	if !b.accessReviewPlanCurrent(job, obs, 7, plan) {
		t.Fatal("unchanged plan rejected")
	}
	// 선언 종류와 맞지 않는 후보는 검토 명세 경로로 기다린다(계약 §4-3, 선언 재사용 없음).
	if w, plan := waitFor(&candidateAccessObservationView{Method: "GET", Path: "/app/posts/5", Template: "/app/posts/{id}"}, nil); plan != nil || !containsAll(w, accessWaitReviewSpec) {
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
			PolicyStatedBy: owner.StatedBy, PolicyStatedAt: owner.StatedAt, ReadDirection: report.AccessReadDirectionDeclaration,
			OwnerAccountLabel: "tester-a", CrossAccountLabel: "tester-b"}) {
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

// 확정 단계 결과 요약(계약 §2): 고른 후보가 선언 종류 하나와 이어진 판정만 옮기고, 꺼짐·끊김·연결 없음은 판단 불가다. 이어진
// 판정은 E③ 결과(관찰·실제 송신·사유)를 완료 기록에 함께 싣는다(결정안 §5). 요청을 보냈지만 B 비교까지 가지 못한 시도는 e3_not_run이
// 아니라 판단 불가와 오라클 사유이고, 관찰 거짓이라 앞선 판정을 덮지 않는다.
func TestAccessReviewOutcome(t *testing.T) {
	ref := "candidate-7"
	linked := func(status e3contract.ConfirmationStatus, value oracle.VerdictValue, cc e3contract.CandidateConfirmation) e3contract.RunResult {
		done := status == e3contract.StatusCompleted
		return e3contract.RunResult{Status: status, Verdicts: []e3contract.Verdict{{ResourceType: "note", Value: value, TargetObserved: done, TargetSent: done}}, Candidates: []e3contract.CandidateConfirmation{cc}}
	}
	ok := e3contract.CandidateConfirmation{CandidateRef: ref, ResourceType: "note", Level: oracle.Confirmed}
	one := func(v e3contract.Verdict) e3contract.RunResult {
		v.ResourceType = "note"
		return e3contract.RunResult{Status: e3contract.StatusCompleted, Verdicts: []e3contract.Verdict{v}, Candidates: []e3contract.CandidateConfirmation{ok}}
	}
	for name, c := range map[string]struct {
		res             e3contract.RunResult
		verdict, reason string
		// result는 완료 기록에 E③ 결과를 싣는지, observed는 그 결과의 B 비교 관찰(결정 시도 자격)이다.
		result, observed bool
	}{
		"confirmed":   {linked(e3contract.StatusCompleted, oracle.Confirmed, ok), "confirmed", server.AccessReviewReasonConfirmed, true, true},
		"allowed":     {linked(e3contract.StatusCompleted, oracle.Allowed, ok), "negative", server.AccessReviewReasonAllowed, true, true},
		"undecidable": {linked(e3contract.StatusCompleted, oracle.Undecidable, ok), "insufficient", server.AccessReviewReasonUndecidable, true, true},
		"suspected":   {linked(e3contract.StatusCompleted, oracle.Suspected, ok), "insufficient", server.AccessReviewReasonUndecidable, true, true},
		// 생성 전에 멈춰 대상에 아무 요청도 보내지 못한 완료는 e3_not_run이다(송신 0).
		"completed without target request": {one(e3contract.Verdict{Value: oracle.Undecidable,
			ProductReasons: []e3contract.ProductReason{e3contract.ReasonWriteRecordUnavailable}}),
			"insufficient", server.AccessReviewReasonNotRun, true, false},
		// 소유 회원 객체 조회까지 보냈지만 소유 확인이 안 돼 B 조회를 보내지 않은 완료(12/7 VAmPI): 판단 불가와 오라클 사유다.
		"ownership unverified after requests": {one(e3contract.Verdict{Value: oracle.Undecidable, TargetSent: true,
			OracleReasons: []oracle.JudgeReason{oracle.ReasonReadRolesStatedVerified, oracle.ReasonObjectOwnershipUnverified}}),
			"insufficient", server.AccessReviewReasonUndecidable, true, false},
		"same product reason after target response": {one(e3contract.Verdict{Value: oracle.Undecidable, TargetObserved: true, TargetSent: true,
			ProductReasons: []e3contract.ProductReason{e3contract.ReasonRequestTimeout}}),
			"insufficient", server.AccessReviewReasonUndecidable, true, true},
		// B 거부 뒤 신원 재확인 실패(e3contract가 TargetObserved를 거짓으로 둠)는 재확인 사유로 남는다(#1103 리뷰 2026-12-05).
		"denial then recheck session expired": {one(e3contract.Verdict{Value: oracle.Undecidable, TargetSent: true,
			ProductReasons: []e3contract.ProductReason{e3contract.ReasonSessionExpired}}),
			"insufficient", server.AccessReviewReasonRecheckSessionExpired, true, false},
		"denial then recheck unverified": {one(e3contract.Verdict{Value: oracle.Undecidable, TargetSent: true,
			ProductReasons: []e3contract.ProductReason{e3contract.ReasonCrossDenialUnverified}}),
			"insufficient", server.AccessReviewReasonRecheckUnverified, true, false},
		"member denial then recheck unverified": {one(e3contract.Verdict{Value: oracle.Undecidable, TargetSent: true,
			ProductReasons: []e3contract.ProductReason{e3contract.ReasonUnprivilegedDenialUnverified}}),
			"insufficient", server.AccessReviewReasonRecheckUnverified, true, false},
		// B가 열린 뒤의 재확인 실패는 대상을 다시 본 것이라 판단 불가 결정 시도다.
		"opened then recheck session expired": {one(e3contract.Verdict{Value: oracle.Undecidable, TargetObserved: true, TargetSent: true,
			ProductReasons: []e3contract.ProductReason{e3contract.ReasonSessionExpired}}),
			"insufficient", server.AccessReviewReasonUndecidable, true, true},
		"not run": {linked(e3contract.StatusDisabled, oracle.Confirmed, ok), "insufficient", server.AccessReviewReasonNotRun, false, false},
		"other candidate": {linked(e3contract.StatusCompleted, oracle.Confirmed,
			e3contract.CandidateConfirmation{CandidateRef: "candidate-8", ResourceType: "note"}), "insufficient", server.AccessReviewReasonUnlinked, false, false},
		"ambiguous link": {linked(e3contract.StatusCompleted, oracle.Confirmed,
			e3contract.CandidateConfirmation{CandidateRef: ref, Reason: "link_ambiguous"}), "insufficient", server.AccessReviewReasonUnlinked, false, false},
		// 닫힌 어휘 밖 사유나 사유와 맞지 않는 결과(관찰 참인데 송신 근거 없음)는 싣지 않는다 — 저장소가 결과 없는 결정 시도 사유를
		// 받지 않아 완료 기록이 실패로 남는다.
		"unknown oracle reason": {one(e3contract.Verdict{Value: oracle.Undecidable, TargetSent: true,
			OracleReasons: []oracle.JudgeReason{"made_up_reason"}}),
			"insufficient", server.AccessReviewReasonUndecidable, false, false},
		"observed without sent evidence": {one(e3contract.Verdict{Value: oracle.Confirmed, TargetObserved: true}),
			"confirmed", server.AccessReviewReasonConfirmed, false, false},
	} {
		v, r, result := accessReviewOutcome(c.res, ref)
		if v != c.verdict || r != c.reason {
			t.Errorf("%s: %s/%s", name, v, r)
		}
		if (result != nil) != c.result || result != nil && (result.TargetObserved != c.observed || !result.ValidFor(r)) {
			t.Errorf("%s: result %+v", name, result)
		}
		if result != nil && report.AccessDecisive("completed", r, result) != c.observed {
			t.Errorf("%s: decisive mismatch", name)
		}
	}
	// 오라클·제품 사유는 그 판정 행의 코드 그대로 옮긴다(값·응답 원문 없음).
	_, _, result := accessReviewOutcome(one(e3contract.Verdict{Value: oracle.Undecidable, TargetSent: true,
		OracleReasons:  []oracle.JudgeReason{oracle.ReasonObjectOwnershipUnverified},
		ProductReasons: []e3contract.ProductReason{e3contract.ReasonRequestTimeout}}), ref)
	if result == nil || !slices.Equal(result.OracleReasons, []string{"object_ownership_unverified"}) ||
		!slices.Equal(result.ProductReasons, []string{"product_request_timeout"}) || result.OracleValue != "undecidable" || !result.TargetSent {
		t.Fatalf("reasons not carried: %+v", result)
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
	obs := &candidateAccessObservationView{Method: "GET", Path: "/app/admin/users", Template: "/app/admin/users", queryAbsent: true}
	waitFor := func(o *candidateAccessObservationView, journal *productAccessPolicy) ([]string, *accessReviewPlan) {
		t.Helper()
		return b.reviewReadiness(accessPolicyFunction, job, o, 11, journal)
	}
	if w, plan := waitFor(obs, nil); plan != nil || !containsAll(w, accessWaitReviewSpec, accessWaitAdminMissing, accessWaitAccountsUnconfirmed) {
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
		// 이전 시도 행과 값 없는 '?'는 쿼리 부재를 증명하지 못한다.
		{Method: "GET", Path: "/app/admin/users", Template: "/app/admin/users"},
		{Method: "GET", Path: "/app/admin/users", Template: "/app/admin/users", queryAbsent: true, queryKeys: []string{"scope"}},
		{Method: "GET", Path: "/app/admin/users", Template: "/app/admin/users", queryAbsent: true, query: "scope=all"},
		{Method: "POST", Path: "/app/admin/users", Template: "/app/admin/users"},
		{Method: "GET", Path: "/app/admin/%75sers", Template: "/app/admin/%75sers"},
		// 쿼리 키가 감사됐는데 원문이 없거나(이전 행) 정준 모양이 아니거나 키 목록이 다르면 같은 요청이라고 증명할 수 없다(R4).
		{Method: "GET", Path: "/app/admin/users", Template: "/app/admin/users", queryKeys: []string{"scope"}},
		{Method: "GET", Path: "/app/admin/users", Template: "/app/admin/users", query: "view=full&scope=all", queryKeys: []string{"scope", "view"}},
		{Method: "GET", Path: "/app/admin/users", Template: "/app/admin/users", query: "scope=all&view=full", queryKeys: []string{"scope"}},
		{Method: "GET", Path: "/app/admin/users", Template: "/app/admin/users", query: "scope=a&scope=b", queryKeys: []string{"scope"}},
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
			TargetObserved: true, TargetSent: true,
			OracleReasons: []oracle.JudgeReason{oracle.ReasonFunctionMemberDenied, oracle.ReasonRolesStatedVerified, oracle.ReasonFunctionAccessDenied}}},
		Candidates: []e3contract.CandidateConfirmation{{CandidateRef: ref, ResourceType: e3contract.FunctionResourceType, Level: oracle.Suspected}}}
	if v, r, _ := accessReviewOutcome(res, ref); v != "insufficient" || r != server.AccessReviewReasonAccessDenied {
		t.Fatalf("denied function: %s %s", v, r)
	}
	// 제품 사유(세션 만료 등)가 있으면 접근 거부로 적지 않는다.
	res.Verdicts[0].ProductReasons = []e3contract.ProductReason{e3contract.ReasonSessionExpired}
	if v, r, _ := accessReviewOutcome(res, ref); v != "insufficient" || r != server.AccessReviewReasonUndecidable {
		t.Fatalf("unverified denial: %s %s", v, r)
	}
	// 거부 뒤 재확인이 실패한 시도는 e3contract가 대상을 다시 본 것으로 치지 않는다: 비결정 사유로 남는다(#1103 리뷰 2026-12-05).
	res.Verdicts[0].TargetObserved = false
	if v, r, _ := accessReviewOutcome(res, ref); v != "insufficient" || r != server.AccessReviewReasonRecheckSessionExpired {
		t.Fatalf("recheck failure cannot replace prior verdict: %s %s", v, r)
	}
	res.Verdicts[0].ProductReasons = nil
	res.Verdicts[0].TargetSent = false
	if v, r, _ := accessReviewOutcome(res, ref); v != "insufficient" || r != server.AccessReviewReasonNotRun {
		t.Fatalf("no target response cannot replace prior verdict: %s %s", v, r)
	}
	res.Verdicts[0].TargetObserved = true
	res.Verdicts[0].TargetSent = true
	res.Verdicts[0].ProductReasons, res.Verdicts[0].Value = nil, oracle.Confirmed
	if v, r, _ := accessReviewOutcome(res, ref); v != "confirmed" || r != server.AccessReviewReasonConfirmed {
		t.Fatalf("confirmed function: %s %s", v, r)
	}
}

// 가변 경로·쿼리 기능과 관리자 전용 데이터 위치(R4): 관찰한 구체 경로·정준 쿼리 그대로, 데이터 위치는 원본 응답 구조에 있는 위치만
// 실행 계획에 동결된다. 다른 후보에서 다시 쓴 정책의 위치가 이 후보 응답 구조에 없으면 대기다.
func TestFunctionReviewReadinessExactPathQueryAndDataPath(t *testing.T) {
	r, root, target, _ := declarationTestTarget(t)
	for label, role := range map[string]string{"admin-a": diagnosisprep.AccountRoleAdmin, "tester-a": diagnosisprep.AccountRoleMember} {
		if _, err := r.registerAccount("ARTEX", target.ID, label); err != nil {
			t.Fatal(err)
		}
		if _, err := r.setAccountCredential("ARTEX", target.ID, label, diagnosisprep.AccountCredential{Username: "u-" + label, Password: "p-" + label}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.setAccountRole("ARTEX", target.ID, label, role); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.putDeclaration("ARTEX", target.ID, target.Revision, declarationTestInput()); err != nil {
		t.Fatal(err)
	}
	b := &urlPreparationRuntime{product: &productRuntime{targets: r}}
	job := &diagnosisprep.Job{ID: "job-x", TaskID: "9", Scope: &diagnosisprep.Scope{TargetRef: target.ID}}
	src := accessPolicySource{TaskID: "9", CandidateID: 11, EvidenceDigest: strings.Repeat("d", 64), CallRef: "call-1"}

	// 가변 경로 기능: 틀이 아니라 관찰한 구체 경로 하나만 비교한다.
	varScope := accessPolicyScope{Kind: accessPolicyFunction, Method: "GET", PathTemplate: "/app/admin/reports/{id}"}
	varPolicy, err := r.putAccessPolicy("ARTEX", target.ID, accessPolicyInput{Scope: varScope, Choice: "admin_only", ReadOnly: true, Source: src})
	if err != nil {
		t.Fatal(err)
	}
	varObs := &candidateAccessObservationView{Method: "GET", Path: "/app/admin/reports/7", Template: "/app/admin/reports/{id}", queryAbsent: true}
	w, plan := b.reviewReadiness(accessPolicyFunction, job, varObs, 11, &varPolicy)
	if len(w) != 0 || plan == nil || plan.function != (e3contract.FunctionSpec{Ref: "candidate-11", Path: "/app/admin/reports/7", DataPath: "."}) ||
		plan.candidate.PathPattern != "/app/admin/reports/7" {
		t.Fatalf("variable path function plan: %v %+v", w, plan)
	}

	// 쿼리 기능: 감사된 키 목록과 같은 정준 쿼리 원문 그대로.
	scope := accessPolicyScope{Kind: accessPolicyFunction, Method: "GET", PathTemplate: "/app/admin/users"}
	obs := &candidateAccessObservationView{Method: "GET", Path: "/app/admin/users", Template: "/app/admin/users",
		query: "scope=all&view=full", queryKeys: []string{"scope", "view"}, dataPaths: []string{"summary", "users"}}
	whole, err := r.putAccessPolicy("ARTEX", target.ID, accessPolicyInput{Scope: scope, Choice: "admin_only", ReadOnly: true, Source: src})
	if err != nil {
		t.Fatal(err)
	}
	w, plan = b.reviewReadiness(accessPolicyFunction, job, obs, 11, &whole)
	if len(w) != 0 || plan == nil || plan.function != (e3contract.FunctionSpec{Ref: "candidate-11", Path: "/app/admin/users", Query: "scope=all&view=full", DataPath: "."}) {
		t.Fatalf("query function plan: %v %+v", w, plan)
	}
	wholePlan := plan
	// 감사 목록에 키 중복이 있으면 쿼리의 다른 키를 감사했다고 간주할 수 없다.
	duplicateKeys := *obs
	duplicateKeys.queryKeys = []string{"scope", "scope"}
	if w, plan := b.reviewReadiness(accessPolicyFunction, job, &duplicateKeys, 11, &whole); plan != nil || !containsAll(w, accessWaitFunctionPath) {
		t.Fatalf("duplicate audit keys: %v %+v", w, plan)
	}

	// 데이터 위치: 기능 정책에만, 배열 원소·본문 전체 표기·잘못된 모양은 받지 않는다.
	for _, in := range []accessPolicyInput{
		{Scope: accessPolicyScope{Kind: accessPolicyObject, Method: "GET", PathTemplate: "/app/notes/{id}"}, Choice: "owner_only", DataPath: "users", Source: src},
		{Scope: scope, Choice: "admin_only", ReadOnly: true, DataPath: "users[]", Supersedes: whole.ID, Source: src},
		{Scope: scope, Choice: "admin_only", ReadOnly: true, DataPath: ".", Supersedes: whole.ID, Source: src},
		{Scope: scope, Choice: "admin_only", ReadOnly: true, DataPath: "users..email", Supersedes: whole.ID, Source: src},
		{Scope: scope, Choice: "admin_only", ReadOnly: true, DataPath: "{key}", Supersedes: whole.ID, Source: src},
	} {
		if _, err := r.putAccessPolicy("ARTEX", target.ID, in); err == nil {
			t.Fatalf("invalid data path accepted: %+v", in)
		}
	}
	located, err := r.putAccessPolicy("ARTEX", target.ID, accessPolicyInput{Scope: scope, Choice: "admin_only", ReadOnly: true, DataPath: "users",
		Supersedes: whole.ID, Source: src})
	if err != nil || located.ID == whole.ID || located.Digest == whole.Digest {
		t.Fatalf("data path not stored as a new version: %v", err)
	}
	if b.accessReviewPlanCurrent(job, obs, 11, wholePlan) {
		t.Fatal("data path changed during execution but old plan stayed current")
	}
	w, plan = b.reviewReadiness(accessPolicyFunction, job, obs, 11, &located)
	if len(w) != 0 || plan == nil || plan.function.DataPath != "users" || plan.policyDigest != located.Digest {
		t.Fatalf("data path plan: %v %+v", w, plan)
	}
	// 같은 범위 다른 후보(응답 구조에 그 위치 없음)에서 다시 쓰면 위치를 추측하지 않고 대기다.
	other := *obs
	other.dataPaths = []string{"summary"}
	if w, plan := b.reviewReadiness(accessPolicyFunction, job, &other, 12, &located); plan != nil || !containsAll(w, accessWaitFunctionDataPath) {
		t.Fatalf("unobserved data path: %v %+v", w, plan)
	}
	// 다시 열어도 위치와 digest가 그대로다(재생 검증).
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := newProductTargetRegistry(root, r.policy, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if p, ok, _ := reopened.currentAccessPolicy("ARTEX", target.ID, scope); !ok || p.DataPath != "users" || p.Digest != located.Digest {
		t.Fatalf("replayed data path: %+v %v", p, ok)
	}
}

// 비교 위치 후보는 끝까지 추출한 JSON 응답 구조에서 배열 원소·빈 값·bool·null·보호 칸을 뺀 객체 칸만이다(R4, 값 없음).
func TestFunctionDataPathsOf(t *testing.T) {
	ev := &candidateverify.SelectedResponseEvidence{Evidence: responseevidence.Evidence{State: responseevidence.StateComplete,
		JSON: &responseevidence.JSONStructure{Fields: []responseevidence.JSONField{
			{Path: "users", Type: "array"},
			{Path: "users[]", Type: "object"},
			{Path: "users[].email", Type: "string"},
			{Path: "summary", Type: "object"},
			{Path: "summary.total", Type: "number"},
			{Path: "success", Type: "bool"},
			{Path: "note", Type: "null"},
			{Path: "empty", Type: "string", Empty: true},
			{Path: "token", Type: "string", Protected: true},
			{Path: "{key}", Type: "string"},
		}}}}
	if got := functionDataPathsOf(ev); strings.Join(got, ",") != "summary,summary.total,users" {
		t.Fatalf("data paths: %v", got)
	}
	for name, bad := range map[string]*candidateverify.SelectedResponseEvidence{
		"none":      nil,
		"limited":   {Evidence: responseevidence.Evidence{State: responseevidence.StateLimited, JSON: ev.Evidence.JSON}},
		"error":     {Evidence: responseevidence.Evidence{State: responseevidence.StateComplete, JSON: &responseevidence.JSONStructure{ErrorShape: true, Fields: ev.Evidence.JSON.Fields}}},
		"duplicate": {Evidence: responseevidence.Evidence{State: responseevidence.StateComplete, JSON: &responseevidence.JSONStructure{DuplicateKeys: true, Fields: ev.Evidence.JSON.Fields}}},
	} {
		if got := functionDataPathsOf(bad); len(got) != 0 {
			t.Fatalf("%s: %v", name, got)
		}
	}
}
