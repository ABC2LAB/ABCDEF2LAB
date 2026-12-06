package agent

import (
	"context"
	"strings"
	"testing"
)

// Planner 계정 요약(계약 multi-account-authorization §6): 계정이 없으면 문맥·입력이 그대로다(공식 측정 회차 바이트 불변). 있으면
// 라벨·역할 진술·재확인 필요·인증 상태·E② 귀속 요청 수와 계획 안내만 싣고, 아이디·비밀번호는 싣지 않는다.
func TestE2HTTPPlannerAccountsSummary(t *testing.T) {
	base := WithE2HTTPPlanning(context.Background())
	if ctx := WithE2HTTPPlannerAccounts(base, nil); ctx != base || renderE2HTTPPlannerAccounts(e2HTTPPlannerAccountsFrom(ctx)) != "" {
		t.Fatal("empty account list changed the planner context or input")
	}
	accounts := []E2HTTPPlannerAccount{
		{Label: "tester-b", Role: "member", Auth: "not_attempted"},
		{Label: "tester-a", Role: "member", Auth: "authenticated", Requests: 12, Denied: 2},
		{Label: "svc-admin", RoleReconfirmRequired: true, Auth: "login_failed"},
		{Label: "tester-c"},
	}
	got := renderE2HTTPPlannerAccounts(e2HTTPPlannerAccountsFrom(WithE2HTTPPlannerAccounts(base, accounts)))
	for _, want := range []string{
		"- svc-admin: role must be re-confirmed",
		"- tester-a: operator-stated role member; login authenticated; 12 diagnosis requests with this account's session (2 answered 401/403)",
		"- tester-b: operator-stated role member; login not_attempted; no diagnosis request with this account's session yet",
		"- tester-c: role not stated (privilege unknown); login unknown",
		"For an account with login not_attempted, plan the Worker login with its bound credentials before the comparison",
		"compare only after that account's session is confirmed",
		"leave the comparison unverified until login succeeds",
		"login login_failed (no confirmed session for this account)",
		"login unknown (no confirmed session for this account)",
		"even where the task objective says the host logs the accounts in",
		"result_unknown, not_sent",
		"BOLA", "BFLA", "Never plan state-changing admin functions",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("summary missing %q:\n%s", want, got)
		}
	}
	// 인증된 계정·아직 로그인 안 한 계정은 세션 없음 표시를 달지 않는다.
	for _, line := range strings.Split(got, "\n") {
		if strings.HasPrefix(line, "- ") && (strings.Contains(line, "login authenticated") || strings.Contains(line, "login not_attempted")) && strings.Contains(line, "no confirmed session") {
			t.Errorf("no-session marker on a usable account line: %q", line)
		}
	}
	if strings.Index(got, "svc-admin") > strings.Index(got, "tester-a") {
		t.Error("accounts not sorted by label")
	}
	// 요약은 영어(LLM 입력)이고 한글·자격 칸 이름이 없다.
	for _, r := range got {
		if r >= 0xAC00 && r <= 0xD7A3 {
			t.Fatal("planner input contains Korean text")
		}
	}
	if strings.Contains(got, "password") || strings.Contains(got, "username") {
		t.Fatal("credential field names in planner summary")
	}
}
