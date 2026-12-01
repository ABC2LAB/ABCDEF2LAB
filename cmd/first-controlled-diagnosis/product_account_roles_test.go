package main

import (
	"encoding/json"
	"os"
	"strconv"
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
	for _, a := range bound.Accounts {
		if a.Role != "" && a.RoleRevision == 0 {
			t.Fatalf("역할 진술 판이 결속에 없음: %+v", a)
		}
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
	replayed, _, err := reopened.runAccounts(reopened.records[target.ID])
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range replayed.Accounts {
		if a.Label == "admin-user" && a.RoleRevision != 1 {
			t.Fatalf("재생한 역할 진술 판이 달라짐: %+v", a)
		}
	}
}

// 역할 칸은 역할 진술 줄에만 있다. 다른 줄에 붙은 역할·진술할 수 없는 값·없는 계정의 진술·진술 없는 철회는 재생이 받지 않는다.
func TestProductAccountRoleReplayRejectsForged(t *testing.T) {
	for name, forge := range map[string]func(productAccountEvent) productAccountEvent{
		"role on register": func(e productAccountEvent) productAccountEvent {
			e.Action, e.Label, e.Role = accountRegister, "tester-z", diagnosisprep.AccountRoleAdmin
			return e
		},
		"unknown value":   func(e productAccountEvent) productAccountEvent { e.Role = "root"; return e },
		"empty value":     func(e productAccountEvent) productAccountEvent { e.Role = ""; return e },
		"missing account": func(e productAccountEvent) productAccountEvent { e.Label = "tester-z"; return e },
		"statement hash":  func(e productAccountEvent) productAccountEvent { e.StatementSHA256 = strings.Repeat("0", 64); return e },
		"clear without state": func(e productAccountEvent) productAccountEvent {
			e.Action, e.Role, e.CredentialSHA256 = accountRoleClear, "", ""
			return e
		},
		"clear with value": func(e productAccountEvent) productAccountEvent {
			e.Action, e.CredentialSHA256 = accountRoleClear, ""
			return e
		},
		"clear with credential": func(e productAccountEvent) productAccountEvent {
			e.Action, e.Role = accountRoleClear, ""
			return e
		},
		"credential with role": func(e productAccountEvent) productAccountEvent {
			e.Action, e.CredentialSHA256 = accountCredential, strings.Repeat("a", 64)
			return e
		},
		// 역할 진술은 진술 때 저장된 자격 판에만 붙는다(계약 §2-1).
		"role without credential version": func(e productAccountEvent) productAccountEvent { e.CredentialSHA256 = ""; return e },
		"role for another credential": func(e productAccountEvent) productAccountEvent {
			e.CredentialSHA256 = strings.Repeat("b", 64)
			return e
		},
		"role on account without credential": func(e productAccountEvent) productAccountEvent {
			e.Label = "tester-n"
			return e
		},
	} {
		t.Run(name, func(t *testing.T) {
			r, root, target := accountTestTarget(t, true)
			e := forge(roleForgeBase(t, r, target))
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
	// 위조 기준 줄 자체는 재생이 받는다(위 반례가 다른 이유로 거부되는 것이 아님을 확인).
	r, root, target := accountTestTarget(t, true)
	raw, _ := json.Marshal(roleForgeBase(t, r, target))
	if err := r.accountJournal.Append(raw); err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := newProductTargetRegistry(root, r.policy, func() error { return nil })
	if err != nil {
		t.Fatalf("valid role event rejected: %v", err)
	}
	defer reopened.Close()
	if a := accountByLabel(t, reopened, target.ID, "tester-a"); a.Role != diagnosisprep.AccountRoleMember {
		t.Fatalf("valid role event not applied: %+v", a)
	}
}

// roleForgeBase는 자격이 있는 tester-a와 자격이 없는 tester-n을 만들고, tester-a의 지금 자격 판에 대한 올바른 역할 진술 줄을 돌려준다.
func roleForgeBase(t *testing.T, r *productTargetRegistry, target diagnosisprep.ProductTarget) productAccountEvent {
	t.Helper()
	for _, label := range []string{"tester-a", "tester-n"} {
		if _, err := r.registerAccount("ARTEX", target.ID, label); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.setAccountCredential("ARTEX", target.ID, "tester-a", diagnosisprep.AccountCredential{Username: "user-a", Password: "pass-a"}); err != nil {
		t.Fatal(err)
	}
	return productAccountEvent{TargetID: target.ID, Label: "tester-a", Action: accountRole, Role: diagnosisprep.AccountRoleMember, Actor: "ARTEX", At: time.Now().UTC(),
		TargetRevision: target.Revision, CredentialSHA256: r.accounts[target.ID]["tester-a"].credentialSHA256}
}

// 역할은 진술 때의 자격 판(신원)에 묶인다(계약 multi-account-authorization §2-1, 지시서 §5). 같은 라벨에 다른 신원의 자격을
// 넣거나, 자격을 지우고 다시 넣거나, 같은 아이디의 비밀번호만 바꿔도 이전 진술은 새 자격으로 넘어가지 않고 재확인 필요가
// 된다(저널의 보호 파일 해시에 난수가 섞여 비밀번호만 바꿨는지 가릴 수 없음). 재확인 필요는 결속에 실려 확정 단계가
// 진술 없음(선언의 같은 등급 확인)으로 되돌아가지 않게 한다. 저널을 다시 열어도 같고, 재진술·철회로만 풀린다.
func TestProductAccountRoleBoundToCredential(t *testing.T) {
	cases := []struct {
		name   string
		role   string
		change func(t *testing.T, r *productTargetRegistry, id string)
	}{
		{"admin login id replaced by member", diagnosisprep.AccountRoleAdmin, func(t *testing.T, r *productTargetRegistry, id string) {
			setCredential(t, r, id, "acct", "member-user", "member-pass")
		}},
		{"member login id replaced by admin", diagnosisprep.AccountRoleMember, func(t *testing.T, r *productTargetRegistry, id string) {
			setCredential(t, r, id, "acct", "admin-user", "admin-pass")
		}},
		{"credential cleared then other account registered", diagnosisprep.AccountRoleAdmin, func(t *testing.T, r *productTargetRegistry, id string) {
			if _, err := r.clearAccountCredential("ARTEX", id, "acct"); err != nil {
				t.Fatal(err)
			}
			if a := accountByLabel(t, r, id, "acct"); a.Role != "" || !a.RoleReconfirmRequired || a.PreviousRole != diagnosisprep.AccountRoleAdmin || a.CredentialConfigured {
				t.Fatalf("role after credential clear: %+v", a)
			}
			setCredential(t, r, id, "acct", "other-user", "other-pass")
		}},
		{"same login id password rotated", diagnosisprep.AccountRoleMember, func(t *testing.T, r *productTargetRegistry, id string) {
			setCredential(t, r, id, "acct", "first-user", "rotated-pass")
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, root, target := accountTestTarget(t, true)
			if _, err := r.registerAccount("ARTEX", target.ID, "acct"); err != nil {
				t.Fatal(err)
			}
			setCredential(t, r, target.ID, "acct", "first-user", "first-pass")
			if _, err := r.setAccountRole("ARTEX", target.ID, "acct", c.role); err != nil {
				t.Fatal(err)
			}
			before, _, err := r.runAccounts(r.records[target.ID])
			if err != nil || len(before.Accounts) != 1 || before.Accounts[0].Role != c.role || before.Accounts[0].RoleReconfirmRequired {
				t.Fatalf("binding before change: %+v %v", before, err)
			}
			c.change(t, r, target.ID)
			check := func(r *productTargetRegistry, when string) {
				t.Helper()
				a := accountByLabel(t, r, target.ID, "acct")
				if a.Role != "" || a.RoleStatedBy != "" || a.RoleStatedAt != nil || !a.RoleReconfirmRequired || a.PreviousRole != c.role || !a.CredentialConfigured {
					t.Fatalf("%s: previous role carried to new credential: %+v", when, a)
				}
				bound, _, err := r.runAccounts(r.records[target.ID])
				if err != nil || len(bound.Accounts) != 1 || bound.Accounts[0].Role != "" || !bound.Accounts[0].RoleReconfirmRequired {
					t.Fatalf("%s: binding after change: %+v %v", when, bound, err)
				}
				// 바뀌기 전 자격으로 결속한 실행은 새 송신을 멈춘다(기존 자격 교체 통제).
				if err := r.accountsCurrent(r.records[target.ID], before.Accounts); err != errAccountBindingChanged {
					t.Fatalf("%s: running binding with old credential kept: %v", when, err)
				}
			}
			check(r, "live")
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			reopened, err := newProductTargetRegistry(root, r.policy, func() error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			defer reopened.Close()
			check(reopened, "replayed")
			// 운영자가 새 자격의 역할을 다시 진술하면 그 값만 결속된다.
			if a, err := reopened.setAccountRole("ARTEX", target.ID, "acct", diagnosisprep.AccountRoleMember); err != nil || a.Role != diagnosisprep.AccountRoleMember || a.RoleReconfirmRequired || a.PreviousRole != "" {
				t.Fatalf("restate: %+v %v", a, err)
			}
			bound, _, _ := reopened.runAccounts(reopened.records[target.ID])
			if bound.Accounts[0].Role != diagnosisprep.AccountRoleMember || bound.Accounts[0].RoleReconfirmRequired {
				t.Fatalf("binding after restate: %+v", bound.Accounts[0])
			}
		})
	}
}

// 재확인 필요는 철회로도 풀린다(그 뒤로는 진술 없음과 같다). 자격이 없는 계정에는 역할을 진술하지 않는다.
func TestProductAccountRoleReconfirmClearAndCredentialRequired(t *testing.T) {
	r, root, target := accountTestTarget(t, true)
	if _, err := r.registerAccount("ARTEX", target.ID, "acct"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.setAccountRole("ARTEX", target.ID, "acct", diagnosisprep.AccountRoleAdmin); err == nil || err.Error() != "account_credential_required" {
		t.Fatalf("role without credential: %v", err)
	}
	setCredential(t, r, target.ID, "acct", "u1", "p1")
	// 보호 파일이 저널과 어긋나면(밖에서 바뀜) 무엇에 대한 진술인지 정할 수 없다.
	if err := os.WriteFile(r.credentialPath(target.ID, "acct"), []byte(`{"username":"x","password":"y","nonce":"z"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.setAccountRole("ARTEX", target.ID, "acct", diagnosisprep.AccountRoleAdmin); err == nil || err.Error() != "account_credential_required" {
		t.Fatalf("role with tampered credential file: %v", err)
	}
	setCredential(t, r, target.ID, "acct", "u1", "p1")
	if _, err := r.setAccountRole("ARTEX", target.ID, "acct", diagnosisprep.AccountRoleAdmin); err != nil {
		t.Fatal(err)
	}
	setCredential(t, r, target.ID, "acct", "u2", "p2")
	if a, err := r.clearAccountRole("ARTEX", target.ID, "acct"); err != nil || a.Role != "" || a.RoleReconfirmRequired || a.PreviousRole != "" {
		t.Fatalf("clear reconfirm: %+v %v", a, err)
	}
	bound, _, _ := r.runAccounts(r.records[target.ID])
	if bound.Accounts[0].Role != "" || bound.Accounts[0].RoleReconfirmRequired {
		t.Fatalf("binding after clearing reconfirm: %+v", bound.Accounts[0])
	}
	// 진술이 없는 계정의 자격을 바꿔도 재확인 필요가 생기지 않는다(진술 없음 그대로).
	setCredential(t, r, target.ID, "acct", "u3", "p3")
	if a := accountByLabel(t, r, target.ID, "acct"); a.RoleReconfirmRequired || a.PreviousRole != "" {
		t.Fatalf("reconfirm without prior statement: %+v", a)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := newProductTargetRegistry(root, r.policy, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if a := accountByLabel(t, reopened, target.ID, "acct"); a.Role != "" || a.RoleReconfirmRequired {
		t.Fatalf("replayed: %+v", a)
	}
}

// 예전 unmark와 현재 자격 철회가 섞인 저널도 재확인 상태를 보존한다. 재확인 상태의 철회와 재진술만 이를 푼다.
func TestProductAccountRoleReplayLegacyUnmarkSequence(t *testing.T) {
	r, root, target := accountTestTarget(t, true)
	if _, err := r.registerAccount("ARTEX", target.ID, "acct"); err != nil {
		t.Fatal(err)
	}
	setCredential(t, r, target.ID, "acct", "u1", "p1")
	if _, err := r.setAccountRole("ARTEX", target.ID, "acct", diagnosisprep.AccountRoleAdmin); err != nil {
		t.Fatal(err)
	}
	setCredential(t, r, target.ID, "acct", "u2", "p2")
	if _, err := r.clearAccountCredential("ARTEX", target.ID, "acct"); err != nil {
		t.Fatal(err)
	}
	if a := accountByLabel(t, r, target.ID, "acct"); a.Role != "" || !a.RoleReconfirmRequired || a.PreviousRole != diagnosisprep.AccountRoleAdmin || a.CredentialConfigured {
		t.Fatalf("재확인 상태에서 자격 철회: %+v", a)
	}
	setCredential(t, r, target.ID, "acct", "u3", "p3")
	if _, err := r.clearAccountRole("ARTEX", target.ID, "acct"); err != nil {
		t.Fatal(err)
	}
	if a := accountByLabel(t, r, target.ID, "acct"); a.RoleReconfirmRequired || a.PreviousRole != "" {
		t.Fatalf("재확인 상태 철회가 남음: %+v", a)
	}
	if _, err := r.setAccountRole("ARTEX", target.ID, "acct", diagnosisprep.AccountRoleMember); err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{accountMarkTest, accountUnmark} {
		e := productAccountEvent{TargetID: target.ID, Label: "acct", Action: action, Actor: "ARTEX", At: time.Now().UTC(), TargetRevision: target.Revision}
		if action == accountMarkTest {
			e.StatementSHA256 = productAccountStatementSHA256()
		}
		if err := r.appendAccount(e); err != nil {
			t.Fatal(err)
		}
	}
	if a := accountByLabel(t, r, target.ID, "acct"); a.Role != "" || !a.RoleReconfirmRequired || a.PreviousRole != diagnosisprep.AccountRoleMember || a.CredentialConfigured {
		t.Fatalf("옛 unmark 뒤 역할 상태: %+v", a)
	}
	if bound, _, err := r.runAccounts(r.records[target.ID]); err != nil || len(bound.Accounts) != 0 {
		t.Fatalf("옛 unmark 뒤 자격 없는 결속: %+v %v", bound, err)
	}
	setCredential(t, r, target.ID, "acct", "u4", "p4")
	if _, err := r.setAccountRole("ARTEX", target.ID, "acct", diagnosisprep.AccountRoleAdmin); err != nil {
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
	if a := accountByLabel(t, reopened, target.ID, "acct"); a.Role != diagnosisprep.AccountRoleAdmin || a.RoleReconfirmRequired || a.PreviousRole != "" {
		t.Fatalf("재시작 뒤 새 자격 역할: %+v", a)
	}
}

// 진술 → 자격 교체 경합: 결속은 자격 해시와 역할을 같은 잠금 안에서 읽으므로, 교체 전 자격에 교체 전 역할이, 교체 뒤 자격에
// 재확인 필요가 붙는다. 교체 전 자격 + 교체 뒤 상태 같은 섞인 결속은 나오지 않는다.
func TestProductAccountRoleBindingConsistentUnderCredentialRace(t *testing.T) {
	r, _, target := accountTestTarget(t, true)
	if _, err := r.registerAccount("ARTEX", target.ID, "acct"); err != nil {
		t.Fatal(err)
	}
	setCredential(t, r, target.ID, "acct", "u0", "p0")
	if _, err := r.setAccountRole("ARTEX", target.ID, "acct", diagnosisprep.AccountRoleAdmin); err != nil {
		t.Fatal(err)
	}
	first := r.accounts[target.ID]["acct"].credentialSHA256
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 20; i++ {
			if _, err := r.setAccountCredential("ARTEX", target.ID, "acct", diagnosisprep.AccountCredential{Username: "u" + strconv.Itoa(i+1), Password: "p"}); err != nil {
				t.Error(err)
				return
			}
		}
	}()
	for running := true; running; {
		select {
		case <-done:
			running = false
		default:
		}
		bound, _, err := r.runAccounts(r.records[target.ID])
		if err != nil || len(bound.Accounts) != 1 {
			// 쓰기 도중 파일과 저널이 잠깐 어긋나면 그 계정은 결속되지 않는다(실행 시작이 그 자격을 쓰지 않음).
			continue
		}
		a := bound.Accounts[0]
		if a.CredentialSHA256 == first && (a.Role != diagnosisprep.AccountRoleAdmin || a.RoleReconfirmRequired) ||
			a.CredentialSHA256 != first && (a.Role != "" || !a.RoleReconfirmRequired) {
			t.Fatalf("mixed binding: %+v", a)
		}
	}
}

func setCredential(t *testing.T, r *productTargetRegistry, id, label, user, pass string) {
	t.Helper()
	if _, err := r.setAccountCredential("ARTEX", id, label, diagnosisprep.AccountCredential{Username: user, Password: pass}); err != nil {
		t.Fatal(err)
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
