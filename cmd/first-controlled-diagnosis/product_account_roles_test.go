package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/diagnosisprep"
)

// 계정 역할 진술(계약 multi-account-authorization §2): 운영자 진술만 역할이 된다. 라벨에 admin이 들어 있어도 진술이 없으면 역할이
// 없다. 진술·철회는 저널로 다시 열어도 같고, 결속에는 동결한 진술이 들어간다.
func TestProductAccountRoleStatementLifecycle(t *testing.T) {
	r, root, target := accountTestTarget(t, true)
	for _, label := range []string{"admin-user", "member-a", "member-b"} {
		if _, err := r.registerAccount("ARTEX", target.ID, label); err != nil {
			t.Fatal(err)
		}
		if _, err := r.setAccountCredential("ARTEX", target.ID, label, diagnosisprep.AccountCredential{Username: "u-" + label, Password: "p-" + label}); err != nil {
			t.Fatal(err)
		}
	}
	// 라벨로 추론하지 않는다.
	if a := accountByLabel(t, r, target.ID, "admin-user"); a.Role != "" || a.RoleStatedBy != "" || a.RoleStatedAt != nil {
		t.Fatalf("role inferred from label: %+v", a)
	}
	noRoles, noRoleDigest, err := r.runAccounts(r.records[target.ID])
	if err != nil || len(noRoles.Accounts) != 3 {
		t.Fatalf("binding before roles: %+v %v", noRoles, err)
	}
	// 역할을 넣기 전 결속 요약은 역할 칸이 없는 바이트와 같다(기존 결속 디렉터리 이름이 바뀌지 않는다).
	legacy, _ := json.Marshal(struct {
		Accounts []struct {
			Label            string `json:"label"`
			CredentialSHA256 string `json:"credential_sha256"`
		} `json:"accounts"`
		PasswordResponse string `json:"password_response,omitempty"`
	}{Accounts: []struct {
		Label            string `json:"label"`
		CredentialSHA256 string `json:"credential_sha256"`
	}{{noRoles.Accounts[0].Label, noRoles.Accounts[0].CredentialSHA256}, {noRoles.Accounts[1].Label, noRoles.Accounts[1].CredentialSHA256}, {noRoles.Accounts[2].Label, noRoles.Accounts[2].CredentialSHA256}},
		PasswordResponse: noRoles.PasswordResponse})
	if urlSHA(legacy) != noRoleDigest {
		t.Fatal("binding digest without roles changed")
	}
	for label, role := range map[string]string{"member-a": diagnosisprep.AccountRoleMember, "member-b": diagnosisprep.AccountRoleMember} {
		a, err := r.setAccountRole("ARTEX", target.ID, label, role)
		if err != nil || a.Role != role || a.RoleStatedBy != "ARTEX" || a.RoleStatedAt == nil {
			t.Fatalf("set %s: %+v %v", label, a, err)
		}
	}
	if _, err := r.setAccountRole("ARTEX", target.ID, "admin-user", "superuser"); err == nil || err.Error() != "invalid_account_role" {
		t.Fatalf("unknown role: %v", err)
	}
	if _, err := r.setAccountRole("ARTEX", target.ID, "missing", diagnosisprep.AccountRoleAdmin); err == nil || err.Error() != "account_not_found" {
		t.Fatalf("missing account: %v", err)
	}
	if _, err := r.setAccountRole("other", target.ID, "admin-user", diagnosisprep.AccountRoleAdmin); err == nil || err.Error() != "target_not_found" {
		t.Fatalf("another principal: %v", err)
	}
	if _, err := r.setAccountRole("ARTEX", target.ID, "admin-user", diagnosisprep.AccountRoleAdmin); err != nil {
		t.Fatal(err)
	}
	bound, digest, err := r.runAccounts(r.records[target.ID])
	if err != nil || digest == noRoleDigest {
		t.Fatalf("binding with roles: %v (digest unchanged %v)", err, digest == noRoleDigest)
	}
	got := map[string]string{}
	for _, a := range bound.Accounts {
		got[a.Label] = a.Role
	}
	if got["admin-user"] != diagnosisprep.AccountRoleAdmin || got["member-a"] != diagnosisprep.AccountRoleMember || got["member-b"] != diagnosisprep.AccountRoleMember {
		t.Fatalf("bound roles: %+v", got)
	}
	// 역할 진술은 자격을 바꾸지 않으므로 진행 중인 결속은 그대로 유효하다(그 회차는 동결한 역할을 쓴다).
	if err := r.accountsCurrent(r.records[target.ID], noRoles.Accounts); err != nil {
		t.Fatalf("role statement invalidated running binding: %v", err)
	}
	if a, err := r.clearAccountRole("ARTEX", target.ID, "member-b"); err != nil || a.Role != "" || a.RoleStatedAt != nil {
		t.Fatalf("clear: %+v %v", a, err)
	}
	before := accountJournalLines(t, root)
	if _, err := r.clearAccountRole("ARTEX", target.ID, "member-b"); err != nil || accountJournalLines(t, root) != before {
		t.Fatalf("repeated clear wrote again: %v", err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := newProductTargetRegistry(root, r.policy, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if a := accountByLabel(t, reopened, target.ID, "admin-user"); a.Role != diagnosisprep.AccountRoleAdmin || a.RoleStatedBy != "ARTEX" {
		t.Fatalf("admin role after replay: %+v", a)
	}
	if a := accountByLabel(t, reopened, target.ID, "member-b"); a.Role != "" {
		t.Fatalf("cleared role after replay: %+v", a)
	}
}

// 역할 칸은 역할 진술 줄에만 있다. 다른 줄에 붙은 역할·진술할 수 없는 값·없는 계정의 진술·진술 없는 철회는 재생이 받지 않는다.
func TestProductAccountRoleReplayRejectsForged(t *testing.T) {
	for name, forge := range map[string]func(productAccountEvent) productAccountEvent{
		"role on register": func(e productAccountEvent) productAccountEvent {
			e.Action, e.Label, e.Role = accountRegister, "tester-z", diagnosisprep.AccountRoleAdmin
			return e
		},
		"unknown value":       func(e productAccountEvent) productAccountEvent { e.Role = "root"; return e },
		"empty value":         func(e productAccountEvent) productAccountEvent { e.Role = ""; return e },
		"missing account":     func(e productAccountEvent) productAccountEvent { e.Label = "tester-z"; return e },
		"statement hash":      func(e productAccountEvent) productAccountEvent { e.StatementSHA256 = strings.Repeat("0", 64); return e },
		"clear without state": func(e productAccountEvent) productAccountEvent { e.Action, e.Role = accountRoleClear, ""; return e },
		"clear with value":    func(e productAccountEvent) productAccountEvent { e.Action = accountRoleClear; return e },
		"credential with role": func(e productAccountEvent) productAccountEvent {
			e.Action, e.CredentialSHA256 = accountCredential, strings.Repeat("a", 64)
			return e
		},
	} {
		t.Run(name, func(t *testing.T) {
			r, root, target := accountTestTarget(t, true)
			if _, err := r.registerAccount("ARTEX", target.ID, "tester-a"); err != nil {
				t.Fatal(err)
			}
			e := forge(productAccountEvent{TargetID: target.ID, Label: "tester-a", Action: accountRole, Role: diagnosisprep.AccountRoleMember, Actor: "ARTEX", At: time.Now().UTC(), TargetRevision: target.Revision})
			raw, _ := json.Marshal(e)
			if err := r.accountJournal.Append(raw); err != nil {
				t.Fatal(err)
			}
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			if reopened, err := newProductTargetRegistry(root, r.policy, func() error { return nil }); err == nil {
				reopened.Close()
				t.Fatal("forged role event replayed")
			}
		})
	}
}

// 철회된 대상에는 역할을 진술하지 않는다.
func TestProductAccountRoleRejectedOnRevokedTarget(t *testing.T) {
	r, _, target := accountTestTarget(t, true)
	if _, err := r.registerAccount("ARTEX", target.ID, "tester-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.revoke("ARTEX", target.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.setAccountRole("ARTEX", target.ID, "tester-a", diagnosisprep.AccountRoleMember); err == nil || err.Error() != "target_not_approved" {
		t.Fatalf("role on revoked target: %v", err)
	}
}
