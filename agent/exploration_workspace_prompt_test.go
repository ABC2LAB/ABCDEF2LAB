package agent

import (
	"strings"
	"testing"

	"github.com/Autumn-27/artex/exploresandbox"
)

// /work를 이어 쓰는 세션은 "명령마다 새로 만든다" 문장 대신 이어 쓰기 안내를 받는다. 셸이 없으면 작업 공간 안내가 없고,
// 이어 쓰지 않는 세션의 지침은 바이트가 그대로다(TestExplorationPromptWithoutAccountsKeepsBytes).
func TestExplorationPromptWorkspacePersistence(t *testing.T) {
	recreated := "/work is recreated for every command"
	got := explorationSystemPrompt(true, true, true, nil, false)
	if !strings.Contains(got, explorationAPIReconPersist) || !strings.Contains(got, explorationKeepFiles) || strings.Contains(got, recreated) {
		t.Fatalf("persisting api-recon session prompt: %q", got)
	}
	if strings.Count(got, explorationAPIReconBase) != 1 {
		t.Fatal("api-recon paragraph repeated or missing")
	}
	got = explorationSystemPrompt(true, false, true, nil, false)
	if !strings.Contains(got, explorationKeepFiles) || strings.Contains(got, explorationAPIReconBase) || strings.Contains(got, recreated) {
		t.Fatalf("persisting shell without api-recon: %q", got)
	}
	if got := explorationSystemPrompt(false, false, true, nil, false); strings.Contains(got, explorationKeepFiles) || strings.Contains(got, "/work") {
		t.Fatalf("no shell must not mention the workspace: %q", got)
	}
	fresh := explorationSystemPrompt(true, true, false, nil, false)
	if !strings.Contains(fresh, explorationAPIRecon) || strings.Contains(fresh, explorationKeepFiles) {
		t.Fatalf("fresh workspace session: %q", fresh)
	}
	// 계정 없는 세션은 로그인이 금지라 로그인 세션 파일 안내가 없다(Codex 리뷰 12/15 P2).
	if got := explorationSystemPrompt(true, true, true, nil, false); strings.Contains(got, explorationKeepAPISession) || strings.Contains(got, "session_") {
		t.Fatalf("no-account session got login session guidance: %q", got)
	}
	creds := []E2HTTPAccountCredential{{Label: "acct-a", Username: "synthetic-user-a", Password: "synthetic-pass-a"}}
	withAccounts := explorationSystemPrompt(true, true, true, creds, true)
	if !strings.HasSuffix(withAccounts, explorationAPIReconPersist+"\n"+explorationKeepFiles+"\n"+explorationKeepAPISession) {
		t.Fatalf("workspace guidance must close the prompt after the account paragraphs: %q", withAccounts)
	}
	if !strings.Contains(withAccounts, explorationLogin) {
		t.Fatal("browser login guidance dropped")
	}
	if got := explorationSystemPrompt(true, true, false, creds, true); strings.Contains(got, explorationKeepAPISession) {
		t.Fatalf("fresh workspace session got session file guidance: %q", got)
	}
}

// 이 명령의 /work를 보관하지 못하면 모델에게 그 사실과 이전 보관본이 남아 있음을 알린다. 보관했거나 이어 쓰지 않는 세션은
// 출력에 덧붙이지 않는다.
func TestExploreBashOutputWorkspaceState(t *testing.T) {
	base := exploresandbox.Result{BashExited: true, ExitCode: 0, Output: []byte("ok")}
	for _, state := range []string{"", "saved"} {
		r := base
		r.WorkspaceState = state
		if got := exploreBashOutput(r); got != "exit_code=0\nok" {
			t.Fatalf("state %q added text: %q", state, got)
		}
	}
	for _, state := range []string{"too_large", "not_saved", "invalid"} {
		r := base
		r.WorkspaceState = state
		got := exploreBashOutput(r)
		if !strings.Contains(got, "were not kept ("+state+")") || !strings.Contains(got, "last kept command") {
			t.Fatalf("state %q not reported: %q", state, got)
		}
	}
}
