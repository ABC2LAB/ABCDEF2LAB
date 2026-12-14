package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

// 등록 계정이 없는 탐색 회차의 지침 바이트는 계정 안내를 고치기 전(dev 2d95be19)과 같다. 계정 문단(API 로그인·계정 순회)은
// 계정이 결속된 회차에만 붙는다. 값은 그 커밋에서 explorationSystemPrompt를 조합마다 돌려 얻은 SHA-256이다.
func TestExplorationPromptWithoutAccountsKeepsBytes(t *testing.T) {
	want := map[[2]bool]string{
		{false, false}: "93d7dfb5247d98340fe9ac9f1fdf5bda64d9a14a2deda83a02584365424dbf88",
		{false, true}:  "93d7dfb5247d98340fe9ac9f1fdf5bda64d9a14a2deda83a02584365424dbf88",
		{true, false}:  "cf64f44b692933afc002117c61b45be57963b307ecc8d9eadf9e8460e7a3427f",
		{true, true}:   "53740de8c52302bba98aad7ec1add22c47611e851cfdf7280a5879f676504a7d",
	}
	for key, digest := range want {
		for _, switchBrowser := range []bool{false, true} {
			got := explorationSystemPrompt(key[0], key[1], false, nil, switchBrowser)
			sum := sha256.Sum256([]byte(got))
			if hex.EncodeToString(sum[:]) != digest {
				t.Fatalf("계정 없는 회차 지침이 바뀜(shell=%v apiRecon=%v switch=%v)", key[0], key[1], switchBrowser)
			}
			if strings.Contains(got, explorationAPILogin) || strings.Contains(got, explorationAccountCoverage) {
				t.Fatal("계정 없는 회차에 계정 문단이 들어감")
			}
		}
	}
}

// 2026-12-01 실제 회차: VAmPI(로그인 화면 없는 JSON API) 탐색 로그인 0, 다섯 회차 모두 계정 문맥 바꾸기 0.
// 직접 Bash가 있으면 로그인 API 안내를, 문맥 바꾸기 도구가 있으면 계정 순회 안내를 붙인다. #1052의 역할·관리자 문장은 넣지 않는다.
func TestExplorationPromptAccountGuidance(t *testing.T) {
	creds := []E2HTTPAccountCredential{
		{Label: "acct-b", Username: "synthetic-user-b", Password: "synthetic-pass-b"},
		{Label: "acct-a", Username: "synthetic-user-a", Password: "synthetic-pass-a"},
	}
	cases := []struct {
		shell, switchBrowser, apiLogin, coverage bool
	}{
		{shell: true, switchBrowser: true, apiLogin: true, coverage: true},
		{shell: true, switchBrowser: false, apiLogin: true, coverage: false},
		{shell: false, switchBrowser: true, apiLogin: false, coverage: true},
		{shell: false, switchBrowser: false, apiLogin: false, coverage: false},
	}
	for _, tc := range cases {
		got := explorationSystemPrompt(tc.shell, false, false, creds, tc.switchBrowser)
		if strings.Contains(got, explorationAPILogin) != tc.apiLogin {
			t.Fatalf("shell=%v: 로그인 API 안내 포함=%v, 기대 %v", tc.shell, !tc.apiLogin, tc.apiLogin)
		}
		if strings.Contains(got, explorationAccountCoverage) != tc.coverage {
			t.Fatalf("switch=%v: 계정 순회 안내 포함=%v, 기대 %v", tc.switchBrowser, !tc.coverage, tc.coverage)
		}
		// 브라우저 로그인 안내·연속 실패 상한·자격 줄은 그대로다.
		if !strings.Contains(got, explorationLogin) || !strings.Contains(got, "- acct-a: username \"synthetic-user-a\", password \"synthetic-pass-a\"\n") {
			t.Fatal("기존 로그인 안내나 자격 줄이 바뀜")
		}
		// 계정이 있는 회차에는 Bash 인증 헤더 금지가 없다(사용자 결정 2026-12-02). API 로그인 토큰 안내는 직접 Bash가 있을 때만
		// 붙고, 토큰을 받은 계정 탐색에만 쓰라고 한다.
		if strings.Contains(got, "Do not add authentication headers") || strings.Contains(got, "add authentication headers") {
			t.Fatal("계정 회차 지침에 Bash 인증 헤더 금지가 남음")
		}
		if strings.Contains(got, "Use a token only for requests made as the account that received it") != tc.apiLogin {
			t.Fatalf("shell=%v: 토큰 계정 한정 안내 포함이 로그인 API 안내와 다름", tc.shell)
		}
		// 같은 지침 안에 서로 어긋나는 로그인 명령이 없다(#1059 이동찬 리뷰 P2): 브라우저 로그인 문장은 '브라우저로만'이라고
		// 하지 않고, Bash 로그인은 로그인 화면이 없을 때만의 예외다.
		if strings.Contains(got, "only through the browser") || strings.Contains(got, "Log in only") {
			t.Fatal("브라우저 로그인만 허용하는 문장이 남아 API 로그인 안내와 어긋남")
		}
		if tc.apiLogin && !strings.Contains(got, "Only if the target has no login page of its own") {
			t.Fatal("API 로그인이 로그인 화면 없는 대상의 예외로 적히지 않음")
		}
		for _, other := range []string{"Roles in parentheses", "administrator", "admin", "privilege", "role"} {
			if strings.Contains(strings.ToLower(got), strings.ToLower(other)) {
				t.Fatalf("#1052의 역할·관리자 문장이 들어감: %q", other)
			}
		}
		if tc.apiLogin {
			login := strings.Index(got, explorationAPILogin)
			if login < strings.Index(got, "Registered accounts:") {
				t.Fatal("로그인 API 안내가 등록 계정 줄보다 앞에 있음(\"as listed above\"가 틀림)")
			}
		}
		if tc.coverage && strings.Index(got, explorationAccountCoverage) < strings.Index(got, explorationBrowserAccounts) {
			t.Fatal("계정 순회 안내가 문맥 바꾸기 안내보다 앞에 있음")
		}
	}
	// 로그인 API 안내는 등록 쌍을 그대로 보내라고만 한다(경계의 쓰기 예외는 등록 쌍이 정확히 든 로그인 POST만 받는다).
	for _, phrase := range []string{"exactly as listed", "Do not try other credentials or register accounts", "no login page",
		"with the token the login returned", "never send one account's token while exploring as another account"} {
		if !strings.Contains(explorationAPILogin, phrase) {
			t.Fatalf("로그인 API 안내에 %q가 없음", phrase)
		}
	}
}
