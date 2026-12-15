package agent

import (
	"strings"
	"testing"
)

// 등록 계정 안내는 확인된 세션 파일(호스트가 Bash 호출마다 덮어씀)을 알리고, 값을 명령에 옮겨 적지 말라고 한다. 파일 경로는
// 서버가 쓰는 E2HTTPSessionFileName과 같은 모양이다. /tmp가 작업 공간과 함께 이어진다는 것도 실행 지침에 있다.
func TestE2HTTPCredentialLinesStateSessionFiles(t *testing.T) {
	got := e2HTTPCredentialLines([]E2HTTPAccountCredential{{Label: "tester-a", Username: "user1", Password: "alpha-pass-1"}})
	for _, must := range []string{
		"After E2 confirms a login for an account",
		E2HTTPSessionFileDir + "/<label>.header",
		"rewrites the file before every Bash command",
		"curl -H @" + E2HTTPSessionFileDir + "/<label>.header",
		"instead of copying session values into commands",
		"Until a login is confirmed, keep the session you received in a file yourself",
	} {
		if !strings.Contains(got, must) {
			t.Fatalf("credential lines lack %q", must)
		}
	}
	if E2HTTPSessionFileName("tester-a") != E2HTTPSessionFileDir+"/tester-a.header" {
		t.Fatal("session file name shape changed")
	}
	if !strings.Contains(e2HTTPSystemPrompt, "files under /tmp carry over too") {
		t.Fatal("system prompt does not say /tmp carries over")
	}
}
