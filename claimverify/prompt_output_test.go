package claimverify

import (
	"errors"
	"strings"
	"testing"
)

// 세션 지시는 출력 모양(펜스 없는 JSON 하나·글 칸은 문자열 하나)을 말하고, 해석은 그 모양만 받는다(감독 D-56 ②: 12/11 B2 다시
// 돌리기에서 ```json 펜스와 배열 limitations로 출력 검사에 떨어진 세션 호출). 해석이 펜스를 벗겨 주지 않으므로 지시가 이 둘을
// 꼭 말해야 한다.
func TestSessionPromptStatesOutputShapeTheParserRequires(t *testing.T) {
	for _, want := range []string{"no Markdown code fence", "no text before or after it", "limitations", "single JSON strings, never arrays"} {
		if !strings.Contains(SystemPrompt, want) {
			t.Fatalf("session prompt does not state %q", want)
		}
	}
	valid := `{"version":"claimverify/round-v1","candidate_id":7,"decision":"cannot_verify","reason":"r","limitations":"a; b"}`
	if _, err := ParseRoundProposal([]byte(valid), 7); err != nil {
		t.Fatalf("plain proposal rejected: %v", err)
	}
	for name, raw := range map[string]string{
		"fenced":            "```json\n" + valid + "\n```",
		"text before":       "Here is the proposal:\n" + valid,
		"array limitations": strings.Replace(valid, `"limitations":"a; b"`, `"limitations":["a","b"]`, 1),
	} {
		if _, err := ParseRoundProposal([]byte(raw), 7); !errors.Is(err, ErrProposal) {
			t.Fatalf("%s: proposal accepted or wrong error: %v", name, err)
		}
	}
}
