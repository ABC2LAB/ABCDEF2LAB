package agent

import (
	"strconv"
	"strings"
	"testing"
)

// 역할 진술이 없는 회차의 진단 자격 줄은 역할을 넣기 전과 같은 바이트다(측정·기존 회차 지침 digest 불변).
func TestE2HTTPCredentialLinesWithoutRolesUnchanged(t *testing.T) {
	creds := []E2HTTPAccountCredential{{Label: "tester-b", Username: "user2", Password: "beta-pass-2"}, {Label: "tester-a", Username: "user1", Password: "alpha-pass-1"}}
	got := e2HTTPCredentialLines(creds)
	want := "\n\nRegistered accounts for the approved target (the operator registered them for this assessment). Log in yourself through the target's own login page or API with these credentials, keep the session the target issues (cookie or token) and send it yourself on later requests to the approved origin. Switch between accounts to compare what each one can access. " + e2HTTPSelfCreatedAccounts + e2HTTPSessionOriginWrites + "If a session stops working (redirected to the login page, 401 or 403 where it worked before), log in again. Three failed logins in a row for the same username block that username for the rest of this run, so check the login form and fields before retrying. Never send these credentials or sessions to any other host, and do not change passwords or delete accounts. E2 judges every login request you send and returns the judgment in the trusted call result (observations[].login_attempt): \"failed\" means the target did not log you in (read the login form or API and its response, field names included, before retrying), \"unconfirmed\" means a session was issued but is not verified yet, and \"not_sent\" with a refusal means it was not sent (for example the three-failure limit). Do not record a login as successful when E2 reports \"failed\".\n" +
		"- tester-a: username " + strconv.Quote("user1") + ", password " + strconv.Quote("alpha-pass-1") + "\n" +
		"- tester-b: username " + strconv.Quote("user2") + ", password " + strconv.Quote("beta-pass-2") + "\n"
	if got != want {
		t.Fatalf("credential lines changed without roles:\n%s", got)
	}
	if e2HTTPCredentialLines(nil) != "" {
		t.Fatal("no accounts must add nothing")
	}
}

// 역할 진술이 있으면 그 계정 줄에 운영자 진술 꼬리표와 역할 안내가 붙는다. 진술 없는 계정은 꼬리표가 없고, 알 수 없는 값은 싣지 않는다.
func TestE2HTTPCredentialLinesWithRoles(t *testing.T) {
	creds := []E2HTTPAccountCredential{
		{Label: "admin-user", Role: "admin", Username: "root@owned.test", Password: "r-pass"},
		{Label: "member-a", Role: "member", Username: "a@owned.test", Password: "a-pass"},
		{Label: "member-b", Role: "member", Username: "b@owned.test", Password: "b-pass"},
		{Label: "unknown-c", Username: "c@owned.test", Password: "c-pass"},
		{Label: "forged-d", Role: "superuser", Username: "d@owned.test", Password: "d-pass"},
	}
	got := e2HTTPCredentialLines(creds)
	for _, want := range []string{
		e2HTTPAccountRoles,
		"- admin-user (operator-stated role: admin): username",
		"- member-a (operator-stated role: member): username",
		"- member-b (operator-stated role: member): username",
		"- unknown-c: username",
		"- forged-d: username",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(got, "superuser") {
		t.Fatal("unknown role value reached the model")
	}
	// 역할 안내는 관리자 상태 변경 기능 금지와 세션 섞임 금지를 담는다(지시서 §7·§11).
	for _, must := range []string{"did not verify", "never reuse the admin session", "Never call state-changing admin functions", "never widens what E2 lets you send",
		"E2 refuses every state-changing request sent with an admin account's session", "to an admin, role or permission path, whichever account sends it"} {
		if !strings.Contains(e2HTTPAccountRoles, must) {
			t.Fatalf("role guidance lacks %q", must)
		}
	}
}

// 탐색 지침: 계정이 없으면 바이트가 그대로이고, 문맥 바꾸기가 있는 계정 회차에는 계정 순회 안내가, 역할 진술이 있으면 역할
// 안내가 붙는다.
func TestExplorationPromptAccountCoverageAndRoles(t *testing.T) {
	if got := explorationSystemPrompt(false, false, false, nil, true); strings.Contains(got, explorationAccountCoverage) || strings.Contains(got, explorationAccountRoles) {
		t.Fatal("account guidance without accounts")
	}
	if explorationSystemPrompt(false, false, false, nil, true) != explorationSystemBase+"\n"+explorationNoShell+"\n"+explorationNoShellLimits {
		t.Fatal("prompt without accounts changed")
	}
	plain := []E2HTTPAccountCredential{{Label: "tester-a", Username: "user1", Password: "alpha-pass-1"}}
	if got := explorationSystemPrompt(false, false, false, plain, false); strings.Contains(got, explorationAccountCoverage) {
		t.Fatal("coverage guidance without the switch tool")
	}
	got := explorationSystemPrompt(false, false, false, plain, true)
	if !strings.Contains(got, explorationAccountCoverage) || strings.Contains(got, explorationAccountRoles) || strings.Contains(got, "operator-stated") {
		t.Fatalf("plain accounts prompt: %s", got)
	}
	roles := []E2HTTPAccountCredential{{Label: "admin-user", Role: "admin", Username: "root", Password: "r"}, {Label: "member-a", Role: "member", Username: "a", Password: "a"}}
	got = explorationSystemPrompt(false, false, false, roles, true)
	if !strings.Contains(got, explorationAccountRoles) || !strings.Contains(got, "- admin-user (operator-stated role: admin): username") {
		t.Fatalf("role prompt: %s", got)
	}
	got = explorationSystemPrompt(true, false, false, roles, true)
	if !strings.Contains(got, explorationAPILogin) || !strings.Contains(got, explorationAccountCoverage) || !strings.Contains(got, explorationAccountRoles) {
		t.Fatalf("API 로그인·계정 순회·역할 안내 조합 누락: %s", got)
	}
}
