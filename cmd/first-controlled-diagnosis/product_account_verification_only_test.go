package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/learnedlogin"
	"github.com/Autumn-27/artex/server"
)

// 검증 전용 진술(계약 multi-account-authorization §2-2): 진술한 계정은 모델이 자격을 받는 결속(runAccounts)에서 빠지고, 모델 없는
// 프로그램 실행 결속(programRunAccounts)과 관리자·일반 사용자 비교 목록(verticalAccountLabels)에는 남는다. 자격을 바꿔도 진술은
// 그대로고, 진행 중인 결속은 멈추지 않으며, 저널을 다시 열어도 같다.
func TestProductAccountVerificationOnlyLifecycle(t *testing.T) {
	r, root, target := accountTestTarget(t, true)
	for _, label := range []string{"admin-v", "member-a", "member-b"} {
		if _, err := r.registerAccount("ARTEX", target.ID, label); err != nil {
			t.Fatal(err)
		}
		if _, err := r.setAccountCredential("ARTEX", target.ID, label, diagnosisprep.AccountCredential{Username: "u-" + label, Password: "p-" + label}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.setAccountRole("ARTEX", target.ID, "admin-v", diagnosisprep.AccountRoleAdmin); err != nil {
		t.Fatal(err)
	}
	if _, err := r.setAccountRole("ARTEX", target.ID, "member-a", diagnosisprep.AccountRoleMember); err != nil {
		t.Fatal(err)
	}
	rec := r.records[target.ID]
	before, beforeDigest, err := r.runAccounts(rec)
	if err != nil || len(before.Accounts) != 3 {
		t.Fatalf("binding before statement: %+v %v", before, err)
	}
	if a := accountByLabel(t, r, target.ID, "admin-v"); a.VerificationOnly || a.VerificationOnlyStatedAt != nil {
		t.Fatalf("verification-only without statement: %+v", a)
	}
	a, err := r.setAccountVerificationOnly("ARTEX", target.ID, "admin-v")
	if err != nil || !a.VerificationOnly || a.VerificationOnlyStatedBy != "ARTEX" || a.VerificationOnlyStatedAt == nil || a.Role != diagnosisprep.AccountRoleAdmin {
		t.Fatalf("set: %+v %v", a, err)
	}
	if raw, _ := json.Marshal(accountByLabel(t, r, target.ID, "admin-v")); !strings.Contains(string(raw), `"verification_only":true`) {
		t.Fatalf("list view lacks verification_only: %s", raw)
	}
	model, modelDigest, err := r.runAccounts(rec)
	if err != nil || len(model.Accounts) != 2 || model.Accounts[0].Label != "member-a" || model.Accounts[1].Label != "member-b" {
		t.Fatalf("model binding kept a verification-only account: %+v %v", model, err)
	}
	if modelDigest == beforeDigest {
		t.Fatal("excluding an account kept the binding digest")
	}
	program, programDigest, err := r.programRunAccounts(rec)
	if err != nil || len(program.Accounts) != 3 || program.Accounts[0].Label != "admin-v" || program.Accounts[0].Role != diagnosisprep.AccountRoleAdmin {
		t.Fatalf("program binding: %+v %v", program, err)
	}
	// 같은 계정 집합이면 결속 이름도 같다(진술 자체는 결속 요약에 넣지 않는다).
	if programDigest != beforeDigest {
		t.Fatal("program binding digest differs from the same account set")
	}
	current, err := r.productFollowupCurrentAccounts(rec)
	if err != nil || len(current) != 3 || current["admin-v"] == "" || current["member-a"] == "" || current["member-b"] == "" {
		t.Fatalf("followup current accounts excluded verification-only: %v %v", current, err)
	}
	if admins, members := r.verticalAccountLabels(target.ID); len(admins) != 1 || admins[0] != "admin-v" || len(members) != 1 || members[0] != "member-a" {
		t.Fatalf("vertical labels: %v %v", admins, members)
	}
	// 진술 전에 결속한 실행(모델 실행 포함)은 멈추지 않는다. 다음 결속부터 빠진다.
	for name, bound := range map[string][]productRunAccount{"before": before.Accounts, "model": model.Accounts, "program": program.Accounts} {
		if err := r.accountsCurrent(rec, bound); err != nil {
			t.Fatalf("%s binding stopped by the statement: %v", name, err)
		}
	}
	// 진술은 자격 판에 묶이지 않는다: 자격을 바꿔도 검증 전용은 남아 모델 결속에 다시 들어가지 않는다.
	if _, err := r.setAccountCredential("ARTEX", target.ID, "admin-v", diagnosisprep.AccountCredential{Username: "u-admin-v", Password: "rotated"}); err != nil {
		t.Fatal(err)
	}
	if a := accountByLabel(t, r, target.ID, "admin-v"); !a.VerificationOnly || a.Role != "" || !a.RoleReconfirmRequired {
		t.Fatalf("after credential change: %+v", a)
	}
	if again, _, err := r.runAccounts(rec); err != nil || len(again.Accounts) != 2 {
		t.Fatalf("credential change put a verification-only account back: %+v %v", again, err)
	}
	if err := r.accountsCurrent(rec, program.Accounts); err == nil {
		t.Fatal("program run bound to the replaced credential kept sending")
	}
	if err := r.accountsCurrent(rec, model.Accounts); err != nil {
		t.Fatalf("model run without that account stopped: %v", err)
	}
	// 다시 진술해도 받는다(진술 시각이 바뀐다).
	if _, err := r.setAccountVerificationOnly("ARTEX", target.ID, "admin-v"); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := newProductTargetRegistry(root, r.policy, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if a := accountByLabel(t, reopened, target.ID, "admin-v"); !a.VerificationOnly || a.VerificationOnlyStatedBy != "ARTEX" {
		t.Fatalf("after replay: %+v", a)
	}
	rec = reopened.records[target.ID]
	if replayed, _, err := reopened.runAccounts(rec); err != nil || len(replayed.Accounts) != 2 {
		t.Fatalf("replayed model binding: %+v %v", replayed, err)
	}
	if a, err := reopened.clearAccountVerificationOnly("ARTEX", target.ID, "admin-v"); err != nil || a.VerificationOnly || a.VerificationOnlyStatedAt != nil {
		t.Fatalf("clear: %+v %v", a, err)
	}
	lines := accountJournalLines(t, root)
	if _, err := reopened.clearAccountVerificationOnly("ARTEX", target.ID, "admin-v"); err != nil || accountJournalLines(t, root) != lines {
		t.Fatalf("repeated clear wrote again: %v", err)
	}
	if after, _, err := reopened.runAccounts(rec); err != nil || len(after.Accounts) != 3 {
		t.Fatalf("cleared account not back in the model binding: %+v %v", after, err)
	}
}

// 자격이 없는 계정도 먼저 검증 전용으로 진술할 수 있다(자격을 넣는 순간 모델 결속에 들어가지 않게). 없는 계정·다른 주체·철회된
// 대상에는 남기지 않는다.
func TestProductAccountVerificationOnlyRequests(t *testing.T) {
	r, _, target := accountTestTarget(t, true)
	if _, err := r.registerAccount("ARTEX", target.ID, "admin-v"); err != nil {
		t.Fatal(err)
	}
	if a, err := r.setAccountVerificationOnly("ARTEX", target.ID, "admin-v"); err != nil || !a.VerificationOnly || a.CredentialConfigured {
		t.Fatalf("statement before credential: %+v %v", a, err)
	}
	if _, err := r.setAccountCredential("ARTEX", target.ID, "admin-v", diagnosisprep.AccountCredential{Username: "u", Password: "p"}); err != nil {
		t.Fatal(err)
	}
	if model, _, err := r.runAccounts(r.records[target.ID]); err != nil || len(model.Accounts) != 0 {
		t.Fatalf("credential added after the statement entered the model binding: %+v %v", model, err)
	}
	if program, _, err := r.programRunAccounts(r.records[target.ID]); err != nil || len(program.Accounts) != 1 {
		t.Fatalf("program binding: %+v %v", program, err)
	}
	if _, err := r.setAccountVerificationOnly("ARTEX", target.ID, "missing"); err == nil || err.Error() != "account_not_found" {
		t.Fatalf("missing account: %v", err)
	}
	if _, err := r.clearAccountVerificationOnly("ARTEX", target.ID, "missing"); err == nil || err.Error() != "account_not_found" {
		t.Fatalf("clear missing account: %v", err)
	}
	if _, err := r.setAccountVerificationOnly("other", target.ID, "admin-v"); err == nil || err.Error() != "target_not_found" {
		t.Fatalf("another principal: %v", err)
	}
	if _, err := r.revoke("ARTEX", target.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.setAccountVerificationOnly("ARTEX", target.ID, "admin-v"); err == nil || err.Error() != "target_not_approved" {
		t.Fatalf("statement on revoked target: %v", err)
	}
}

// 검증 전용 줄은 라벨·주체·시각만 담는다. 역할·자격 해시·진술 해시가 붙은 줄, 없는 계정의 진술, 진술 없는 철회는 재생이 받지 않는다.
func TestProductAccountVerificationOnlyReplayRejectsForged(t *testing.T) {
	base := func(t *testing.T, r *productTargetRegistry, target diagnosisprep.ProductTarget) productAccountEvent {
		t.Helper()
		if _, err := r.registerAccount("ARTEX", target.ID, "tester-a"); err != nil {
			t.Fatal(err)
		}
		return productAccountEvent{TargetID: target.ID, Label: "tester-a", Action: accountVerificationOnly, Actor: "ARTEX", At: time.Now().UTC(), TargetRevision: target.Revision}
	}
	for name, forge := range map[string]func(productAccountEvent) productAccountEvent{
		"role": func(e productAccountEvent) productAccountEvent { e.Role = diagnosisprep.AccountRoleAdmin; return e },
		"credential hash": func(e productAccountEvent) productAccountEvent {
			e.CredentialSHA256 = strings.Repeat("a", 64)
			return e
		},
		"statement hash":      func(e productAccountEvent) productAccountEvent { e.StatementSHA256 = strings.Repeat("0", 64); return e },
		"missing account":     func(e productAccountEvent) productAccountEvent { e.Label = "tester-z"; return e },
		"another actor":       func(e productAccountEvent) productAccountEvent { e.Actor = "other"; return e },
		"clear without state": func(e productAccountEvent) productAccountEvent { e.Action = accountVerificationOnlyClear; return e },
	} {
		t.Run(name, func(t *testing.T) {
			r, root, target := accountTestTarget(t, true)
			raw, _ := json.Marshal(forge(base(t, r, target)))
			if err := r.accountJournal.Append(raw); err != nil {
				t.Fatal(err)
			}
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			if reopened, err := newProductTargetRegistry(root, r.policy, func() error { return nil }); err == nil {
				reopened.Close()
				t.Fatal("forged verification-only event replayed")
			}
		})
	}
	// 기준 줄 자체는 재생이 받는다(위 반례가 다른 이유로 거부되는 것이 아님을 확인).
	r, root, target := accountTestTarget(t, true)
	raw, _ := json.Marshal(base(t, r, target))
	if err := r.accountJournal.Append(raw); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := newProductTargetRegistry(root, r.policy, func() error { return nil })
	if err != nil {
		t.Fatalf("valid verification-only event rejected: %v", err)
	}
	defer reopened.Close()
	if a := accountByLabel(t, reopened, target.ID, "tester-a"); !a.VerificationOnly {
		t.Fatalf("valid event not applied: %+v", a)
	}
}

// 검증 전용 철회 사건도 진술 해시를 싣지 않는다. 재생기가 해시 칸을 무시하면
// 바뀐 저널 줄을 정상 철회로 받아들일 수 있으므로, 정상 줄과 위조 줄을 함께 본다.
func TestProductAccountVerificationOnlyClearReplayRejectsStatementHash(t *testing.T) {
	for _, tc := range []struct {
		name, hash string
		valid      bool
	}{
		{name: "valid clear", valid: true},
		{name: "forged statement hash", hash: strings.Repeat("0", 64)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, root, target := accountTestTarget(t, true)
			if _, err := r.registerAccount("ARTEX", target.ID, "tester-a"); err != nil {
				t.Fatal(err)
			}
			if _, err := r.setAccountVerificationOnly("ARTEX", target.ID, "tester-a"); err != nil {
				t.Fatal(err)
			}
			event := productAccountEvent{TargetID: target.ID, Label: "tester-a", Action: accountVerificationOnlyClear,
				Actor: "ARTEX", At: time.Now().UTC(), TargetRevision: target.Revision, StatementSHA256: tc.hash}
			raw, err := json.Marshal(event)
			if err != nil {
				t.Fatal(err)
			}
			if err := r.accountJournal.Append(raw); err != nil {
				t.Fatal(err)
			}
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := newProductTargetRegistry(root, r.policy, func() error { return nil })
			if tc.valid {
				if err != nil {
					t.Fatalf("valid clear rejected: %v", err)
				}
				defer reopened.Close()
				if accountByLabel(t, reopened, target.ID, "tester-a").VerificationOnly {
					t.Fatal("valid clear did not remove verification-only statement")
				}
			} else if err == nil {
				reopened.Close()
				t.Fatal("clear with statement hash replayed")
			}
		})
	}
}

// 선택 후보 모델 검증은 원본 관찰의 계정 참조로 계정을 되돌린다(candidateAccount). 그 계정이 지금 검증 전용이면 원본 회차가
// 진술 전이었어도 되돌리지 않는다(자격을 모델 검증에 싣지 않는다). 철회하면 다시 된다.
func TestCandidateAccountRefusesVerificationOnly(t *testing.T) {
	r, _, target := accountTestTarget(t, true)
	if _, err := r.registerAccount("ARTEX", target.ID, "admin-v"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.setAccountCredential("ARTEX", target.ID, "admin-v", diagnosisprep.AccountCredential{Username: "u", Password: "p"}); err != nil {
		t.Fatal(err)
	}
	ref := server.CandidateAccountRevision("admin-v", r.accounts[target.ID]["admin-v"].credentialSHA256)
	if a, reason := r.candidateAccount("ARTEX", target.ID, ref); reason != "" || a.label != "admin-v" {
		t.Fatalf("before statement: %+v %q", a, reason)
	}
	if _, err := r.setAccountVerificationOnly("ARTEX", target.ID, "admin-v"); err != nil {
		t.Fatal(err)
	}
	if _, reason := r.candidateAccount("ARTEX", target.ID, ref); reason != learnedlogin.ReasonCredentialUnavailable {
		t.Fatalf("verification-only account returned to a model verification: %q", reason)
	}
	if _, err := r.clearAccountVerificationOnly("ARTEX", target.ID, "admin-v"); err != nil {
		t.Fatal(err)
	}
	if _, reason := r.candidateAccount("ARTEX", target.ID, ref); reason != "" {
		t.Fatalf("after clear: %q", reason)
	}
}
