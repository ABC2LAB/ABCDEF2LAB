package e3contract_test

import (
	"context"
	"testing"

	"github.com/Autumn-27/artex/e3contract"
)

// 운영자 역할 진술(계약 multi-account-authorization §2·§4): 선언의 같은 등급 확인이 있어도, 결속한 역할 진술이 관리자를 끼우거나
// 두 진술이 다르면 수평 확정은 요청 없이 꺼진다(관리자를 B로 써서 정상 권한 조회를 거짓 CONFIRMED로 내지 않게). 진술이
// 없거나 둘 다 member면 지금처럼 진행한다.
func TestRunHorizontalRoleStatementGate(t *testing.T) {
	cases := map[string]struct {
		owner, cross string
		disabled     bool
	}{
		"admin_cross":       {e3contract.AccountRoleMember, e3contract.AccountRoleAdmin, true},
		"admin_owner":       {e3contract.AccountRoleAdmin, e3contract.AccountRoleMember, true},
		"admin_cross_alone": {"", e3contract.AccountRoleAdmin, true},
		"both_admin":        {e3contract.AccountRoleAdmin, e3contract.AccountRoleAdmin, true},
		"both_member":       {e3contract.AccountRoleMember, e3contract.AccountRoleMember, false},
		"one_unstated":      {e3contract.AccountRoleMember, "", false},
		"none_stated":       {"", "", false},
		"unknown_role":      {"owner", e3contract.AccountRoleMember, true},
		// 진술 뒤 자격이 바뀐 계정(§2-1)은 진술 없음으로 되돌아가지 않는다: 선언이 같은 등급이라고 해도 끈다.
		"reconfirm_cross": {e3contract.AccountRoleMember, e3contract.AccountRoleReconfirm, true},
		"reconfirm_owner": {e3contract.AccountRoleReconfirm, "", true},
		"reconfirm_both":  {e3contract.AccountRoleReconfirm, e3contract.AccountRoleReconfirm, true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.in.Owner.Role, f.in.Cross.Role = c.owner, c.cross
			started := 0
			deps := f.deps()
			deps.Started = func() { started++ }
			res := e3contract.Run(context.Background(), deps, f.in)
			if c.disabled {
				noConfirmed(t, res)
				if res.Status != e3contract.StatusDisabled || res.Reason != string(e3contract.DisabledPrivilegeUnconfirmed) || len(f.fake.Calls()) != 0 || started != 0 {
					t.Fatalf("%+v calls=%d started=%d", res, len(f.fake.Calls()), started)
				}
				for _, run := range []func(context.Context, e3contract.Deps, e3contract.Input) e3contract.RunResult{
					e3contract.RunStopped, e3contract.RunWithoutExecution,
				} {
					stopped := run(context.Background(), deps, f.in)
					if stopped.Status != e3contract.StatusDisabled || stopped.Reason != string(e3contract.DisabledPrivilegeUnconfirmed) || len(f.fake.Calls()) != 0 {
						t.Fatalf("중지/미실행 경로: %+v calls=%d", stopped, len(f.fake.Calls()))
					}
				}
				return
			}
			// 같은 등급(또는 진술 없음)이면 역할 검사가 흐름을 바꾸지 않는다: 취약한 픽스처는 지금처럼 확정된다.
			confirmed := false
			for _, v := range res.Verdicts {
				confirmed = confirmed || v.Value == "confirmed"
			}
			if res.Status == e3contract.StatusDisabled || started != 1 || !confirmed {
				t.Fatalf("same-privilege roles changed the stage: %+v started=%d", res, started)
			}
		})
	}
}
