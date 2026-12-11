package agent

import (
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"

	"github.com/Autumn-27/norma/permission"
)

// 진단 Bash 도구 설명은 따옴표 든 본문을 따옴표 친 heredoc으로 보내라고 안내한다. 안내의 예시는 그대로 쓸 수 있어야 한다:
// bash 문법이 맞고, heredoc 본문은 두 종류의 따옴표를 모두 담은 JSON이며, 진단 Bash의 안전 바닥이 그 명령을 막지 않는다.
func TestE2HTTPBashToolPromptGuidesQuotedBodiesThroughHeredoc(t *testing.T) {
	tool := newE2HTTPBashTool(nil, nil, 0, nil, nil, nil, 0)
	prompt := tool.Prompt()
	if !strings.HasSuffix(prompt, "\n\n"+e2HTTPBashQuotedBodyRule) {
		t.Fatalf("진단 Bash 설명 끝에 따옴표 본문 안내가 없음: %q", prompt)
	}

	start := strings.Index(e2HTTPBashQuotedBodyRule, "curl ")
	if start < 0 {
		t.Fatal("안내에 curl 예시가 없음")
	}
	example := e2HTTPBashQuotedBodyRule[start:]
	lines := strings.Split(example, "\n")
	if len(lines) != 3 || !strings.HasSuffix(lines[0], "--data-binary @- <<'EOF'") || lines[2] != "EOF" {
		t.Fatalf("예시가 '명령 <<'EOF' / 본문 / EOF' 세 줄이 아님: %q", example)
	}
	var body map[string]string
	if err := json.Unmarshal([]byte(lines[1]), &body); err != nil {
		t.Fatalf("예시 본문이 JSON이 아님: %v", err)
	}
	if v := body["field"]; !strings.Contains(v, "'") || !strings.Contains(v, `"`) {
		t.Fatalf("예시 본문이 두 종류 따옴표를 담지 않음: %q", v)
	}

	input, err := json.Marshal(map[string]string{"command": example})
	if err != nil {
		t.Fatal(err)
	}
	if got := tool.CheckPermissions(context.Background(), input, permission.Context{}).Behavior; got == permission.Deny {
		t.Fatal("안전 바닥이 안내한 heredoc 명령을 막음")
	}

	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash가 없어 문법 확인을 건너뜀")
	}
	// -n은 실행하지 않고 문법만 본다.
	check := exec.Command(bash, "--noprofile", "--norc", "-n")
	check.Stdin = strings.NewReader(example)
	if out, err := check.CombinedOutput(); err != nil {
		t.Fatalf("예시 명령이 bash 문법에 맞지 않음: %v %s", err, out)
	}
}
