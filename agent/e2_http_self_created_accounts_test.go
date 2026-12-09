package agent

import (
	"net/http"
	"strings"
	"testing"
)

// 두 계정 안내(host 로그인 세션, 모델 직접 로그인 계정) 모두 직접 가입한 계정은 세션 없는 요청으로 기록된다고 알린다
// (12/9 흐름 확인 체인 NodeGoat: 새로 가입한 계정을 값 주인으로 댄 IDOR 증명 2번 거절).
func TestE2HTTPAccountLinesStateSelfCreatedAccounts(t *testing.T) {
	sessions := e2HTTPSessionLines(map[string]http.Header{"tester-a": {"Cookie": []string{"sid=synthetic"}}})
	credentials := e2HTTPCredentialLines([]E2HTTPAccountCredential{{Label: "tester-a", Username: "a", Password: "synthetic"}})
	for name, text := range map[string]string{"host sessions": sessions, "model login": credentials} {
		if !strings.Contains(text, e2HTTPSelfCreatedAccounts) {
			t.Fatalf("%s block does not state the self-created account rule: %q", name, text)
		}
	}
	if !strings.Contains(e2HTTPSelfCreatedAccounts, "recorded as requests without a session") {
		t.Fatalf("rule does not say how E2 records them: %q", e2HTTPSelfCreatedAccounts)
	}
	if !strings.Contains(e2HTTPSelfCreatedAccounts, "never count as evidence, even if a registered account sees them later") {
		t.Fatalf("rule does not preserve the first-source rejection: %q", e2HTTPSelfCreatedAccounts)
	}
}
