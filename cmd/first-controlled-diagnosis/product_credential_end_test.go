package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/diagnosisprep"
)

// 새 점검 자동 철회 줄(행위자 system)의 재생 규칙: 단계 · 실행 참조 · 지운 자격 판이 맞을 때만 받고, 운영자 줄과 섞인 모양은
// 받지 않는다(설치 정지).
func TestSystemCredentialClearReplay(t *testing.T) {
	base := func(target diagnosisprep.ProductTarget, sha string) productAccountEvent {
		return productAccountEvent{TargetID: target.ID, Label: "tester-a", Action: accountCredentialClear, Actor: productSystemActor, At: time.Now().UTC(),
			TargetRevision: target.Revision, CredentialSHA256: sha, RunRef: "run-job-x", Stage: credentialClearNewInspection}
	}
	for name, tc := range map[string]struct {
		forge func(productAccountEvent) productAccountEvent
		ok    bool
	}{
		"valid new inspection": {func(e productAccountEvent) productAccountEvent { return e }, true},
		"system run end stage": {func(e productAccountEvent) productAccountEvent { e.Stage = "run_end"; return e }, false},
		"other credential": {func(e productAccountEvent) productAccountEvent {
			e.CredentialSHA256 = strings.Repeat("a", 64)
			return e
		}, false},
		"no credential hash": {func(e productAccountEvent) productAccountEvent { e.CredentialSHA256 = ""; return e }, false},
		"no run ref":         {func(e productAccountEvent) productAccountEvent { e.RunRef = ""; return e }, false},
		"bare job ref":       {func(e productAccountEvent) productAccountEvent { e.RunRef = "job-x"; return e }, false},
		"role":               {func(e productAccountEvent) productAccountEvent { e.Role = "member"; return e }, false},
		"statement": {func(e productAccountEvent) productAccountEvent {
			e.StatementSHA256 = productAccountStatementSHA256()
			return e
		}, false},
		"other action":           {func(e productAccountEvent) productAccountEvent { e.Action = accountCredential; return e }, false},
		"operator with stage":    {func(e productAccountEvent) productAccountEvent { e.Actor = "ARTEX"; return e }, false},
		"system without stage":   {func(e productAccountEvent) productAccountEvent { e.Stage = ""; return e }, false},
		"system unknown stage":   {func(e productAccountEvent) productAccountEvent { e.Stage = "confirmation"; return e }, false},
		"account without secret": {func(e productAccountEvent) productAccountEvent { e.Label = "tester-b"; return e }, false},
	} {
		t.Run(name, func(t *testing.T) {
			r, root, target := accountTestTarget(t, true)
			for _, label := range []string{"tester-a", "tester-b"} {
				if _, err := r.registerAccount("ARTEX", target.ID, label); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := r.setAccountCredential("ARTEX", target.ID, "tester-a", diagnosisprep.AccountCredential{Username: "u", Password: "p"}); err != nil {
				t.Fatal(err)
			}
			raw, _ := json.Marshal(tc.forge(base(target, r.accounts[target.ID]["tester-a"].credentialSHA256)))
			if err := r.accountJournal.Append(raw); err != nil {
				t.Fatal(err)
			}
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := newProductTargetRegistry(root, r.policy, func() error { return nil })
			if !tc.ok {
				if err == nil {
					reopened.Close()
					t.Fatal("forged system clear replayed")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			if accountByLabel(t, reopened, target.ID, "tester-a").CredentialConfigured {
				t.Fatal("system clear did not clear on replay")
			}
		})
	}
}

// clearRunCredential은 결속한 자격 판이 지금 저장 자격일 때만 지우고(철회된 대상 포함), 아니면 기록 없이 거짓이다.
func TestClearRunCredentialOnlyBoundRevision(t *testing.T) {
	r, root, target := accountTestTarget(t, true)
	if _, err := r.registerAccount("ARTEX", target.ID, "tester-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.setAccountCredential("ARTEX", target.ID, "tester-a", diagnosisprep.AccountCredential{Username: "u", Password: "p"}); err != nil {
		t.Fatal(err)
	}
	sha := r.accounts[target.ID]["tester-a"].credentialSHA256
	before := accountJournalLines(t, root)
	for _, c := range []struct{ target, label, sha string }{{target.ID, "tester-a", strings.Repeat("b", 64)}, {target.ID, "missing", sha}, {"no-such-target", "tester-a", sha}} {
		if done, err := r.clearRunCredential(c.target, c.label, c.sha, "job-x", credentialClearNewInspection); done || err != nil {
			t.Fatalf("cleared a credential the run did not bind: %+v %v", c, err)
		}
	}
	if accountJournalLines(t, root) != before {
		t.Fatal("no-op clear wrote the journal")
	}
	if _, err := r.revoke("ARTEX", target.ID); err != nil {
		t.Fatal(err)
	}
	if done, err := r.clearRunCredential(target.ID, "tester-a", sha, "job-x", credentialClearNewInspection); !done || err != nil {
		t.Fatalf("clear on a revoked target: %v %v", done, err)
	}
	if done, _ := r.clearRunCredential(target.ID, "tester-a", sha, "job-x", credentialClearNewInspection); done {
		t.Fatal("second clear wrote again")
	}
}
