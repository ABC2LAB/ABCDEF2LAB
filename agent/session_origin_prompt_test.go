package agent

import (
	"strings"
	"testing"
)

// 세션 출처별 쓰기 권한(docs/contracts/session-origin-writes.md): E②가 세부 사유를 돌려주지 않으므로 계정 안내가 규칙을 미리
// 알린다. 등록 밖 로그인·가입 세션, 등록 계정 세션이 아닌 Authorization, 읽기는 영향 없음을 모두 담아야 한다.
func TestE2HTTPCredentialLinesStateSessionOriginWrites(t *testing.T) {
	got := e2HTTPCredentialLines([]E2HTTPAccountCredential{{Label: "tester-a", Username: "user1", Password: "alpha-pass-1"}})
	for _, must := range []string{
		"E2 refuses every state-changing request (any method other than GET, HEAD or OPTIONS)",
		"a login or sign-up with credentials outside these accounts",
		"an Authorization header that is not one of these accounts' sessions",
		"make state changes only with these accounts' own sessions or with no session",
		"Read-only requests with any session are not affected",
	} {
		if !strings.Contains(got, must) {
			t.Fatalf("credential lines lack %q", must)
		}
	}
}
