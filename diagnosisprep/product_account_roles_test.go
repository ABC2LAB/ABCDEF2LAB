package diagnosisprep

import (
	"testing"
	"time"
)

// 계정 역할 진술(계약 multi-account-authorization §2): member·admin만 받고, 역할 칸은 역할 진술 조작에만 쓴다.
func TestProductAccountRoleRequestValidation(t *testing.T) {
	id := "target-abc"
	ok := []ProductRequest{
		{Operation: "account_role_set", TargetID: id, Account: &AccountRequest{Label: "member-a", Role: AccountRoleMember}},
		{Operation: "account_role_set", TargetID: id, Account: &AccountRequest{Label: "svc-admin", Role: AccountRoleAdmin}},
		{Operation: "account_role_clear", TargetID: id, Account: &AccountRequest{Label: "member-a"}},
	}
	for _, r := range ok {
		r := r
		if !validProductRequest(&r) {
			t.Errorf("valid %s rejected", r.Operation)
		}
	}
	cred := AccountCredential{Username: "u", Password: "p"}
	bad := map[string]ProductRequest{
		"role empty":              {Operation: "account_role_set", TargetID: id, Account: &AccountRequest{Label: "member-a"}},
		"role unknown":            {Operation: "account_role_set", TargetID: id, Account: &AccountRequest{Label: "member-a", Role: "owner"}},
		"role uppercase":          {Operation: "account_role_set", TargetID: id, Account: &AccountRequest{Label: "member-a", Role: "Admin"}},
		"role without account":    {Operation: "account_role_set", TargetID: id},
		"role bad label":          {Operation: "account_role_set", TargetID: id, Account: &AccountRequest{Label: "Admin", Role: AccountRoleAdmin}},
		"role with credential":    {Operation: "account_role_set", TargetID: id, Account: &AccountRequest{Label: "member-a", Role: AccountRoleMember}, Credential: &cred},
		"clear with role":         {Operation: "account_role_clear", TargetID: id, Account: &AccountRequest{Label: "member-a", Role: AccountRoleMember}},
		"register with role":      {Operation: "account_register", TargetID: id, Account: &AccountRequest{Label: "member-a", Role: AccountRoleAdmin}},
		"credential with role":    {Operation: "account_credential_set", TargetID: id, Account: &AccountRequest{Label: "member-a", Role: AccountRoleAdmin}, Credential: &cred},
		"cred clear with role":    {Operation: "account_credential_clear", TargetID: id, Account: &AccountRequest{Label: "member-a", Role: AccountRoleAdmin}},
		"role with job":           {Operation: "account_role_set", TargetID: id, JobID: "job-1", Account: &AccountRequest{Label: "member-a", Role: AccountRoleMember}},
		"role without target":     {Operation: "account_role_set", Account: &AccountRequest{Label: "member-a", Role: AccountRoleMember}},
		"role on non-account ops": {Operation: "targets", Account: &AccountRequest{Label: "member-a", Role: AccountRoleMember}},
	}
	for name, r := range bad {
		r := r
		if validProductRequest(&r) {
			t.Errorf("%s accepted", name)
		}
	}
}

// 응답의 역할 진술은 값·주체·시각이 함께 있거나 함께 없다. 진술할 수 없는 값은 받지 않는다.
func TestProductAccountRoleResponseValidation(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	base := ProductAccount{Label: "member-a", RegisteredBy: "ARTEX", RegisteredAt: at}
	if !validProductAccount(base) {
		t.Fatal("account without role rejected")
	}
	stated := base
	stated.Role, stated.RoleStatedBy, stated.RoleStatedAt = AccountRoleAdmin, "ARTEX", &at
	if !validProductAccount(stated) {
		t.Fatal("stated role rejected")
	}
	zero := time.Time{}
	for name, mutate := range map[string]func(*ProductAccount){
		"role without actor": func(a *ProductAccount) { a.RoleStatedBy = "" },
		"role without time":  func(a *ProductAccount) { a.RoleStatedAt = nil },
		"zero time":          func(a *ProductAccount) { a.RoleStatedAt = &zero },
		"unknown role":       func(a *ProductAccount) { a.Role = "superuser" },
		"actor without role": func(a *ProductAccount) { a.Role = "" },
	} {
		a := stated
		mutate(&a)
		if validProductAccount(a) {
			t.Errorf("%s accepted", name)
		}
	}
}

// 재확인 필요(계약 §2-1)는 진술이 없고 무효가 된 진술 값이 있을 때만이다.
func TestProductAccountRoleReconfirmResponseValidation(t *testing.T) {
	at := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	base := ProductAccount{Label: "member-a", RegisteredBy: "ARTEX", RegisteredAt: at, CredentialConfigured: true}
	reconfirm := base
	reconfirm.RoleReconfirmRequired, reconfirm.PreviousRole = true, AccountRoleAdmin
	if !validProductAccount(reconfirm) {
		t.Fatal("reconfirm state rejected")
	}
	for name, mutate := range map[string]func(*ProductAccount){
		"reconfirm without previous": func(a *ProductAccount) { a.PreviousRole = "" },
		"previous without reconfirm": func(a *ProductAccount) { a.RoleReconfirmRequired = false },
		"unknown previous":           func(a *ProductAccount) { a.PreviousRole = "root" },
		"reconfirm with stated role": func(a *ProductAccount) {
			a.Role, a.RoleStatedBy, a.RoleStatedAt = AccountRoleMember, "ARTEX", &at
		},
	} {
		a := reconfirm
		mutate(&a)
		if validProductAccount(a) {
			t.Errorf("%s accepted", name)
		}
	}
}

// 검증 전용 진술(계약 §2-2)의 요청은 라벨만 담고, 응답은 표시·주체·시각이 함께 있거나 함께 없다.
func TestProductAccountVerificationOnlyValidation(t *testing.T) {
	id := "target-abc"
	for _, op := range []string{"account_verification_only_set", "account_verification_only_clear"} {
		r := ProductRequest{Operation: op, TargetID: id, Account: &AccountRequest{Label: "svc-admin"}}
		if !validProductRequest(&r) {
			t.Errorf("valid %s rejected", op)
		}
		cred := AccountCredential{Username: "u", Password: "p"}
		for name, bad := range map[string]ProductRequest{
			"with role":       {Operation: op, TargetID: id, Account: &AccountRequest{Label: "svc-admin", Role: AccountRoleAdmin}},
			"with credential": {Operation: op, TargetID: id, Account: &AccountRequest{Label: "svc-admin"}, Credential: &cred},
			"without account": {Operation: op, TargetID: id},
			"bad label":       {Operation: op, TargetID: id, Account: &AccountRequest{Label: "Admin"}},
			"with job":        {Operation: op, TargetID: id, JobID: "job-1", Account: &AccountRequest{Label: "svc-admin"}},
		} {
			bad := bad
			if validProductRequest(&bad) {
				t.Errorf("%s %s accepted", op, name)
			}
		}
	}
	at := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	stated := ProductAccount{Label: "svc-admin", RegisteredBy: "ARTEX", RegisteredAt: at, VerificationOnly: true, VerificationOnlyStatedBy: "ARTEX", VerificationOnlyStatedAt: &at}
	if !validProductAccount(stated) {
		t.Fatal("stated verification-only rejected")
	}
	zero := time.Time{}
	for name, mutate := range map[string]func(*ProductAccount){
		"without actor": func(a *ProductAccount) { a.VerificationOnlyStatedBy = "" },
		"without time":  func(a *ProductAccount) { a.VerificationOnlyStatedAt = nil },
		"zero time":     func(a *ProductAccount) { a.VerificationOnlyStatedAt = &zero },
		"without flag":  func(a *ProductAccount) { a.VerificationOnly = false },
		"actor without flag or time": func(a *ProductAccount) {
			a.VerificationOnly = false
			a.VerificationOnlyStatedAt = nil
		},
	} {
		a := stated
		mutate(&a)
		if validProductAccount(a) {
			t.Errorf("%s accepted", name)
		}
	}
}
