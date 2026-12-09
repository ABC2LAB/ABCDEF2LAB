package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/report"
	"github.com/Autumn-27/artex/server"
)

// reopenTestRuntime은 읽기 전용 종류(order, /app/orders/{id})를 선언하고 두 시험 계정을 일반 회원으로 진술한 대상과, 그 조회 틀의
// 정확한 객체 경로 GET 원본 관찰(tester-b 귀속)을 가진 준비 서비스다.
func reopenTestRuntime(t *testing.T) (*urlPreparationRuntime, *productTargetRegistry, *diagnosisprep.Job, *candidateverify.StoredObservationV2, string) {
	t.Helper()
	r, _, target, _ := declarationTestTarget(t)
	for _, label := range []string{"tester-a", "tester-b"} {
		if _, err := r.registerAccount("ARTEX", target.ID, label); err != nil {
			t.Fatal(err)
		}
		if _, err := r.setAccountCredential("ARTEX", target.ID, label, diagnosisprep.AccountCredential{Username: "u-" + label, Password: "p-" + label}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.setAccountRole("ARTEX", target.ID, label, diagnosisprep.AccountRoleMember); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.putDeclaration("ARTEX", target.ID, target.Revision, readTestInput()); err != nil {
		t.Fatal(err)
	}
	sha := strings.Repeat("b", 64)
	runsDir, _ := liveRunFixtureWith(t, nil, func(p *server.E2HTTPFilePolicy) {
		p.Auth.Accounts = []server.E2HTTPFileAuthAccount{{Label: "tester-b", Role: diagnosisprep.AccountRoleMember, Credential: server.E2HTTPFilePin{File: "b.json", SHA256: sha}}}
	})
	attempt := strings.Repeat("c", 32)
	row, _ := json.Marshal(server.E2AttemptPatternRow{AttemptID: attempt, ObservedPath: "/app/orders/41", QueryAbsent: true, DisplayVersion: server.E2AttemptObservedDisplayVersion,
		RequestAuthContext: "cookie", RequestAccountRef: server.CandidateAccountRevision("tester-b", sha)})
	writeState(t, filepath.Join(runsDir, liveJob, "state"), server.E2AttemptPatternsFile, append(row, '\n'))
	b := &urlPreparationRuntime{product: &productRuntime{targets: r}, config: urlPreparationInstallation{RunsDir: runsDir}}
	job := &diagnosisprep.Job{ID: liveJob, TaskID: "9", Scope: &diagnosisprep.Scope{TargetRef: target.ID}}
	original := &candidateverify.StoredObservationV2{Source: candidateverify.SourceV2{CallRef: "call-1",
		Observation: e2proxy.HTTPObservation{AttemptRef: attempt, Method: "GET", StatusCode: 200, RequestAuthContext: "cookie",
			RequestAccountRef: server.CandidateAccountRevision("tester-b", sha)}}}
	return b, r, job, original, target.ID
}

// 결정안 unauthenticated-owner-data-decision §3-4·§5: 선언 재사용으로 돈 후속 검토가 세션 없는 요청에도 열림으로 끝나면, 선언만으로
// 다시 고르지 않고 그 후보의 정책 질문을 다시 연다. 운영자 답(정책 저널)이 생기면 그 답으로 돈다.
func TestAccessPolicyReopensAfterDeclarationPublicResponse(t *testing.T) {
	b, r, job, original, targetID := reopenTestRuntime(t)
	candidate := db.DiagnosticCandidate{ID: 1, VulnClass: "idor", Name: "주문 조회", CallRef: "call-1", EvidenceDigest: strings.Repeat("d", 64)}
	read := server.CandidateAccessObservation{Candidate: candidate, Original: original}

	// 앞선 시도가 없으면 선언의 소유자 전용 진술을 재사용한다(질문 없이 준비됨).
	v, scope := b.candidateAccessView(job, read)
	if v.Status != accessStatusAvailable || v.Policy == nil || !strings.HasPrefix(v.Policy.ID, accessPolicyFromDeclarationPrefix) || !v.VerificationReady ||
		len(v.Missing) != 0 || scope == nil {
		t.Fatalf("선언 재사용: %+v", v)
	}
	if w, plan := b.accessReviewReadiness(job, v.Observation, 1, nil); len(w) != 0 || plan == nil || plan.applied.PolicyOrigin != report.AccessPolicyOriginDeclaration {
		t.Fatalf("선언 재사용 계획: %v %+v", w, plan)
	}

	// 선언 재사용 시도가 세션 없는 요청에도 열림으로 끝났다: 정책 질문이 다시 열리고 실행 계획은 없다.
	read.DeclarationPublicResponse = true
	v, scope = b.candidateAccessView(job, read)
	if v.Status != accessStatusNeeded || v.Policy != nil || v.VerificationReady || scope == nil ||
		!containsAll(v.Missing, accessMissingPolicy, accessWaitAnonymousOpenPolicy) {
		t.Fatalf("정책 질문 다시 엶: %+v", v)
	}
	w, plan := b.accessReviewReadiness(job, v.Observation, 1, nil)
	if plan != nil || len(w) != 1 || w[0] != accessWaitAnonymousOpenPolicy {
		t.Fatalf("선언만으로 다시 고름: %v %+v", w, plan)
	}
	if raw, err := json.Marshal(v.Observation); err != nil || strings.Contains(string(raw), "declaration") {
		t.Fatalf("화면 응답에 내부 칸: %s %v", raw, err)
	}

	src := accessPolicySource{TaskID: "9", CandidateID: 1, EvidenceDigest: candidate.EvidenceDigest, CallRef: "call-1"}
	// 운영자가 모른다고 답하면 질문(policy_unknown)이 그대로이고 다시 연 사유를 겹쳐 붙이지 않는다.
	unknown, err := r.putAccessPolicy("ARTEX", targetID, accessPolicyInput{Scope: *scope, Choice: "unknown", Source: src})
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := b.candidateAccessView(job, read); v.Status != accessStatusUnknown || v.VerificationReady || containsAll(v.Missing, accessWaitAnonymousOpenPolicy) {
		t.Fatalf("모름 답: %+v", v)
	}
	// 공개라고 답하면 선언(owner_only)과 충돌해 시작하지 않는다(정상 공개 — 확정 길 없음).
	public, err := r.putAccessPolicy("ARTEX", targetID, accessPolicyInput{Scope: *scope, Choice: "public", Supersedes: unknown.ID, Source: src})
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := b.candidateAccessView(job, read); v.VerificationReady || !containsAll(v.Missing, accessWaitPolicyConflict) || containsAll(v.Missing, accessWaitAnonymousOpenPolicy) {
		t.Fatalf("공개 답: %+v", v)
	}
	// 소유자만이라고 답하면 운영자 정책으로 준비된다(판정이 세션 없는 응답의 소유자·데이터를 보고 확정을 가름).
	owner, err := r.putAccessPolicy("ARTEX", targetID, accessPolicyInput{Scope: *scope, Choice: "owner_only", Supersedes: public.ID, Source: src})
	if err != nil {
		t.Fatal(err)
	}
	v, _ = b.candidateAccessView(job, read)
	if v.Status != accessStatusAvailable || v.Policy == nil || v.Policy.ID != owner.ID || !v.VerificationReady || len(v.Missing) != 0 {
		t.Fatalf("소유자만 답: %+v", v)
	}
	w, plan = b.accessReviewReadiness(job, v.Observation, 1, &owner)
	if len(w) != 0 || plan == nil || plan.applied.PolicyOrigin != report.AccessPolicyOriginOperator || plan.policyDigest != owner.Digest {
		t.Fatalf("운영자 정책 계획: %v %+v", w, plan)
	}
}
