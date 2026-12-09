//go:build linux

package main

import (
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/learnedlogin"
	"github.com/Autumn-27/artex/server"
)

// siblingTarget은 일반 시험 계정 둘(tester-a·tester-b)과 검증 전용 관리자 계정(admin-v)이 있는 대상이다.
func siblingTarget(t *testing.T) (*productTargetRegistry, string, productTargetRecord) {
	t.Helper()
	r, root, rec := learnedAccountTarget(t)
	id := rec.Target.ID
	if _, err := r.registerAccount("ARTEX", id, "admin-v"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.setAccountCredential("ARTEX", id, "admin-v", diagnosisprep.AccountCredential{Username: "admin-user", Password: "admin-pass-1"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.setAccountVerificationOnly("ARTEX", id, "admin-v"); err != nil {
		t.Fatal(err)
	}
	return r, root, rec
}

// verifySibling은 label에 path 방법을 배운 뒤 그 방법의 verified를 남긴다(시각은 at, at+1분).
func verifySibling(t *testing.T, r *productTargetRegistry, id string, revision uint64, label, path, run string, at time.Time) {
	t.Helper()
	credential := credentialOf(r, id, label)
	if ok, err := r.recordLoginMethodLearned(id, label, revision, credential, learnedAt(path, run, at), productLoginEvidenceObserved); !ok || err != nil {
		t.Fatalf("learn %s %s: %v", label, path, err)
	}
	if ok, err := r.recordLoginMethodVerified(id, label, revision, credential, learnedMethod(path).Digest(), run, "confirmation-1", at.Add(time.Minute)); !ok || err != nil {
		t.Fatalf("verify %s %s: %v", label, path, err)
	}
}

// 형제 검증 방법은 검증 전용 계정만 빌리고, 형제 계정의 지금 verified 방법만 후보다. 해시가 다른 후보가 둘 이상이면 고르지 않는다.
func TestSiblingVerifiedLoginMethodSelection(t *testing.T) {
	r, _, rec := siblingTarget(t)
	id, revision := rec.Target.ID, rec.Target.Revision
	admin := credentialOf(r, id, "admin-v")
	when := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	pick := func(label string, rev uint64, credential string) (string, string, learnedlogin.Reason) {
		t.Helper()
		m, from, reason := r.siblingVerifiedLoginMethod(id, label, rev, credential)
		return m.Method.Path, from, reason
	}
	if path, _, reason := pick("admin-v", revision, admin); path != "" || reason != learnedlogin.ReasonNone {
		t.Fatalf("no sibling method: %q %q", path, reason)
	}
	// learned만인 방법은 프로그램이 재현해 본 적이 없어 빌리지 않는다.
	if ok, err := r.recordLoginMethodLearned(id, "tester-a", revision, credentialOf(r, id, "tester-a"), learnedAt("/login", "run-job1", when), productLoginEvidenceObserved); !ok || err != nil {
		t.Fatalf("learn: %v", err)
	}
	if path, _, reason := pick("admin-v", revision, admin); path != "" || reason != learnedlogin.ReasonNone {
		t.Fatalf("learned-only sibling borrowed: %q %q", path, reason)
	}
	if ok, err := r.recordLoginMethodVerified(id, "tester-a", revision, credentialOf(r, id, "tester-a"), learnedMethod("/login").Digest(), "run-job2", "confirmation-1", when.Add(time.Minute)); !ok || err != nil {
		t.Fatalf("verify: %v", err)
	}
	if path, from, reason := pick("admin-v", revision, admin); path != "/login" || from != "tester-a" || reason != "" {
		t.Fatalf("verified sibling: %q %q %q", path, from, reason)
	}
	// 검증 전용이 아닌 계정은 빌리지 않는다(자기 방법이 없으면 지금처럼 쓰지 않음).
	if path, _, reason := pick("tester-b", revision, credentialOf(r, id, "tester-b")); path != "" || reason != learnedlogin.ReasonNone {
		t.Fatalf("non verification-only borrowed: %q %q", path, reason)
	}
	if path, _, reason := pick("admin-v", revision+1, admin); path != "" || reason != learnedlogin.ReasonTargetChanged {
		t.Fatalf("target revision changed: %q %q", path, reason)
	}
	if path, _, reason := pick("admin-v", revision, strings.Repeat("0", 64)); path != "" || reason != learnedlogin.ReasonCredentialChanged {
		t.Fatalf("credential changed: %q %q", path, reason)
	}
	// 같은 방법을 verified한 형제가 더 있어도 하나로 본다(출처는 이름순 첫 계정).
	verifySibling(t, r, id, revision, "tester-b", "/login", "run-job3", when.Add(time.Hour))
	if path, from, reason := pick("admin-v", revision, admin); path != "/login" || from != "tester-a" || reason != "" {
		t.Fatalf("same sibling methods: %q %q %q", path, from, reason)
	}
	verifySibling(t, r, id, revision, "tester-b", "/signin", "run-job4", when.Add(2*time.Hour))
	if path, _, reason := pick("admin-v", revision, admin); path != "" || reason != learnedlogin.ReasonSiblingAmbiguous {
		t.Fatalf("different sibling methods: %q %q", path, reason)
	}
	// 형제 자격이 바뀌면 그 방법은 낡아 후보에서 빠진다.
	if _, err := r.setAccountCredential("ARTEX", id, "tester-a", diagnosisprep.AccountCredential{Username: "rotated", Password: "rotated-pass-1"}); err != nil {
		t.Fatal(err)
	}
	if path, from, reason := pick("admin-v", revision, admin); path != "/signin" || from != "tester-b" || reason != "" {
		t.Fatalf("stale sibling excluded: %q %q %q", path, from, reason)
	}
	// 새 자격의 verified 줄이 있어도 learned가 옛 자격에 묶여 있으면 그 계정 상태는 none이라 빌리지 않는다(계정 목록 API와 같음).
	if ok, err := r.recordLoginMethodVerified(id, "tester-a", revision, credentialOf(r, id, "tester-a"), learnedMethod("/login").Digest(), "run-job5", "confirmation-1", when.Add(3*time.Hour)); !ok || err != nil {
		t.Fatalf("verify after rotation: %v", err)
	}
	if path, from, reason := pick("admin-v", revision, admin); path != "/signin" || from != "tester-b" || reason != "" {
		t.Fatalf("learned on old credential borrowed: %q %q %q", path, from, reason)
	}
	if _, err := r.clearAccountVerificationOnly("ARTEX", id, "admin-v"); err != nil {
		t.Fatal(err)
	}
	if path, _, reason := pick("admin-v", revision, admin); path != "" || reason != learnedlogin.ReasonNone {
		t.Fatalf("cleared statement still borrows: %q %q", path, reason)
	}
}

// 후속 검토의 확정 단계 다시 로그인: 검증 전용 계정은 형제 verified 방법으로 다시 로그인하고, 그 성공은 verified 줄로 남기지
// 않는다(그 계정에는 learned가 없다). 검증 전용이 아닌 계정은 빌리지 않는다.
func TestSiblingLoginMethodInConfirmation(t *testing.T) {
	r, root, rec := siblingTarget(t)
	id, revision := rec.Target.ID, rec.Target.Revision
	verifySibling(t, r, id, revision, "tester-a", "/login", "run-job0", time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	creds := map[string]string{"admin-v": credentialOf(r, id, "admin-v"), "tester-b": credentialOf(r, id, "tester-b")}
	runs, job := learnedRunDir(t, nil)
	ll := auditedLearnedLogin(r, runs, job, rec, "run-job1", creds, "/api/me")
	if !ll.usable("admin-v") {
		t.Fatal("verification-only account has no usable method")
	}
	if _, _, reason := ll.plan("tester-b"); reason != learnedlogin.ReasonNone {
		t.Fatalf("non verification-only account borrowed: %q", reason)
	}
	fake := &fakeLearnedAccounts{result: authenticatedResult(), contrast: server.E2HTTPLoginContrastResult{Sent: true, Status: 401}, refs: map[string]string{"admin-v": "acct-1"}}
	if sent := ll.relogin(t.Context(), "admin-v", fake, nil); sent == 0 || len(fake.requests) != 1 {
		t.Fatalf("sent %d, requests %d", sent, len(fake.requests))
	}
	if req := fake.requests[0]; req.Label != "admin-v" || req.Method.Digest() != learnedMethod("/login").Digest() {
		t.Fatalf("relogin request %+v", req)
	}
	obs := map[string]e3contract.Observation{"admin-v": identityObs("admin-v", strings.Repeat("a", 64)), "tester-b": identityObs("tester-b", strings.Repeat("b", 64))}
	for label, o := range obs {
		ll.observeIdentity(label, o)
	}
	lines := accountJournalLines(t, root)
	ll.finish(func(label string) string { ref, _ := fake.AccountBindingRef("", label); return ref }, acceptedOf(obs))
	rows := readLearnedRows(t, runs)
	if last := rows[len(rows)-1]; last.AccountLabel != "admin-v" || last.Actor != learnedlogin.ActorProgram || last.Outcome != learnedlogin.OutcomeSucceeded {
		t.Fatalf("borrowed login row %+v", last)
	}
	if accountJournalLines(t, root) != lines {
		t.Fatal("borrowed method success was journaled as verified")
	}
}

// 이행점검도 검증 전용 계정만 자기 verified 방법이 없을 때 형제 verified 방법을 빌린다. 형제 방법이 모호하면 지금처럼
// login_method_unverified다.
func TestVerifiedFollowupLoginMethodBorrowsSibling(t *testing.T) {
	r, _, rec := siblingTarget(t)
	id, revision := rec.Target.ID, rec.Target.Revision
	selectMethod := func(label string) (string, string) {
		t.Helper()
		m, reason, err := r.verifiedFollowupLoginMethod(id, label, revision, credentialOf(r, id, label))
		if err != nil {
			t.Fatalf("selection error: %v", err)
		}
		return m.Method.Path, reason
	}
	if path, reason := selectMethod("admin-v"); path != "" || reason != "login_method_unverified" {
		t.Fatalf("no sibling: %q %q", path, reason)
	}
	when := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	verifySibling(t, r, id, revision, "tester-a", "/login", "run-job1", when)
	if path, reason := selectMethod("admin-v"); path != "/login" || reason != "" {
		t.Fatalf("sibling borrowed: %q %q", path, reason)
	}
	if path, reason := selectMethod("tester-b"); path != "" || reason != "login_method_unverified" {
		t.Fatalf("non verification-only borrowed: %q %q", path, reason)
	}
	verifySibling(t, r, id, revision, "tester-b", "/signin", "run-job2", when.Add(time.Hour))
	if path, reason := selectMethod("admin-v"); path != "" || reason != "login_method_unverified" {
		t.Fatalf("ambiguous siblings: %q %q", path, reason)
	}
}

// siblingStoredFake는 자기 방법 사유를 정해 두고, 형제 쪽은 늘 tester-a의 /login 방법을 주는 저장 경계다.
type siblingStoredFake struct{ own learnedlogin.Reason }

func (f siblingStoredFake) learnedLoginMethod(string, string, uint64, string) (learnedlogin.Learned, learnedlogin.Reason) {
	return learnedlogin.Learned{}, f.own
}

func (f siblingStoredFake) siblingVerifiedLoginMethod(string, string, uint64, string) (learnedlogin.Learned, string, learnedlogin.Reason) {
	return learnedlogin.Learned{Method: learnedMethod("/login")}, "tester-a", ""
}

// 자기 방법이 없거나 대상 재승인·자격 변경으로 낡았을 때만 형제 방법으로 넘어간다. 기록 손상·출처 불일치처럼 믿을 수 없는
// 사유는 넘어가지 않고 그 사유를 그대로 돌려준다(계약 model-login-attempts §6-2, jsang01 #1270 P3).
func TestSiblingFallbackOnlyForMissingOrStaleOwnMethod(t *testing.T) {
	r, _, rec := siblingTarget(t)
	creds := map[string]string{"admin-v": credentialOf(r, rec.Target.ID, "admin-v")}
	runs, job := learnedRunDir(t, nil)
	for own, borrows := range map[learnedlogin.Reason]bool{
		learnedlogin.ReasonNone: true, learnedlogin.ReasonTargetChanged: true, learnedlogin.ReasonCredentialChanged: true,
		learnedlogin.ReasonRecordInvalid: false, learnedlogin.ReasonTransportUnverified: false, learnedlogin.ReasonFormatUnsupported: false,
	} {
		ll := auditedLearnedLogin(r, runs, job, rec, "run-job1", creds, "/api/me")
		ll.stored = siblingStoredFake{own: own}
		m, source, reason := ll.plan("admin-v")
		if borrows && (reason != "" || source != productSiblingLoginSource+":tester-a" || m.Method.Path != "/login") {
			t.Fatalf("own %s: should borrow, got %q %q %q", own, m.Method.Path, source, reason)
		}
		if !borrows && (reason != own || source != "" || m.Method.Path != "") {
			t.Fatalf("own %s: must not borrow, got %q %q %q", own, m.Method.Path, source, reason)
		}
	}
}

// 빌린 방법이 한 번 실패하면 그 회차에서는 다시 보내지 않는다: 같은 모양·같은 자격은 같은 결과라 같은 아이디 연속 실패만
// 쌓인다(jsang01 #1270). 프로세스가 다시 떠도 회차 시도 기록으로 지킨다. 다른 회차는 다시 시도할 수 있다.
func TestSiblingLoginMethodNotRetriedAfterFailure(t *testing.T) {
	r, _, rec := siblingTarget(t)
	id, revision := rec.Target.ID, rec.Target.Revision
	verifySibling(t, r, id, revision, "tester-a", "/login", "run-job0", time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	creds := map[string]string{"admin-v": credentialOf(r, id, "admin-v")}
	runs, job := learnedRunDir(t, nil)
	failed := server.E2HTTPLearnedLoginResult{Result: server.E2HTTPAuthLoginFailed, Requests: 1, Transport: learnedlogin.TransportSent,
		TransportRef: "call_x/attempt_y", Status: 401, At: time.Now().UTC(), LoginPaths: []string{"/login"}}
	fake := &fakeLearnedAccounts{result: failed, contrast: server.E2HTTPLoginContrastResult{Sent: true, Status: 401}, refs: map[string]string{"admin-v": "acct-1"}}
	ll := auditedLearnedLogin(r, runs, job, rec, "run-job1", creds, "/api/me")
	if sent := ll.relogin(t.Context(), "admin-v", fake, nil); sent == 0 || len(fake.requests) != 1 {
		t.Fatalf("first borrowed login: sent %d, requests %d", sent, len(fake.requests))
	}
	contrasts := len(fake.contrasts)
	if sent := ll.relogin(t.Context(), "admin-v", fake, nil); sent != 0 || len(fake.requests) != 1 || len(fake.contrasts) != contrasts {
		t.Fatalf("failed borrowed method sent again: sent %d, requests %d", sent, len(fake.requests))
	}
	restarted := auditedLearnedLogin(r, runs, job, rec, "run-job1", creds, "/api/me")
	if sent := restarted.relogin(t.Context(), "admin-v", fake, nil); sent != 0 || len(fake.requests) != 1 {
		t.Fatalf("failed borrowed method sent again after restart: sent %d, requests %d", sent, len(fake.requests))
	}
	next := auditedLearnedLogin(r, runs, job, rec, "run-job2", creds, "/api/me")
	if sent := next.relogin(t.Context(), "admin-v", fake, nil); sent == 0 || len(fake.requests) != 2 {
		t.Fatalf("another run must be able to try the borrowed method: sent %d, requests %d", sent, len(fake.requests))
	}
}

// 회차 안 한 번만 규칙은 실패한 빌린 방법에만 걸린다. 빌린 방법이 성공했으면 다시 로그인할 수 있고, 자기 방법은 지금처럼
// 같은 아이디 연속 실패 상한까지 다시 시도한다(자기 방법은 그 계정으로 세운 방법이라 한 번 실패가 모양 문제라는 근거가 없음).
func TestSiblingRetryGuardOnlyForFailedBorrowedMethod(t *testing.T) {
	r, _, rec := siblingTarget(t)
	id, revision := rec.Target.ID, rec.Target.Revision
	verifySibling(t, r, id, revision, "tester-a", "/login", "run-job0", time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	creds := map[string]string{"admin-v": credentialOf(r, id, "admin-v"), "tester-a": credentialOf(r, id, "tester-a")}
	runs, job := learnedRunDir(t, nil)
	ok := &fakeLearnedAccounts{result: authenticatedResult(), contrast: server.E2HTTPLoginContrastResult{Sent: true, Status: 401}, refs: map[string]string{"admin-v": "acct-1", "tester-a": "acct-2"}}
	ll := auditedLearnedLogin(r, runs, job, rec, "run-job1", creds, "/api/me")
	for i := 1; i <= 2; i++ {
		if sent := ll.relogin(t.Context(), "admin-v", ok, nil); sent == 0 || len(ok.requests) != i {
			t.Fatalf("successful borrowed method relogin %d: sent %d, requests %d", i, sent, len(ok.requests))
		}
	}
	if _, source, reason := ll.plan("tester-a"); reason != "" || source != "stored" {
		t.Fatalf("tester-a own method: %q %q", source, reason)
	}
	failed := &fakeLearnedAccounts{result: server.E2HTTPLearnedLoginResult{Result: server.E2HTTPAuthLoginFailed, Requests: 1, Transport: learnedlogin.TransportSent,
		TransportRef: "call_x/attempt_y", Status: 401, At: time.Now().UTC(), LoginPaths: []string{"/login"}}, refs: map[string]string{"tester-a": "acct-2"}}
	for i := 1; i <= 2; i++ {
		if sent := ll.relogin(t.Context(), "tester-a", failed, nil); sent == 0 || len(failed.requests) != i {
			t.Fatalf("own method retry %d after failure: sent %d, requests %d", i, sent, len(failed.requests))
		}
	}
	// 다시 뜬 실행도 자기 방법의 실패 행을 빌린 방법 실패로 보지 않는다(연속 실패 상한 3 안).
	restarted := auditedLearnedLogin(r, runs, job, rec, "run-job1", creds, "/api/me")
	if sent := restarted.relogin(t.Context(), "tester-a", failed, nil); sent == 0 || len(failed.requests) != 3 {
		t.Fatalf("own method retry after restart: sent %d, requests %d", sent, len(failed.requests))
	}
}
