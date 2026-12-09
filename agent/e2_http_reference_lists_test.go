package agent

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/e2sandbox"
)

func statAs(path string) func(string) (os.FileInfo, error) {
	return func(name string) (os.FileInfo, error) {
		if name != e2sandbox.JWTSecretListFile {
			return nil, fs.ErrNotExist
		}
		return os.Stat(path)
	}
}

// 목록 파일이 있을 때만 위치와 오프라인 대조를 알리고, 없거나 파일이 아니거나 읽지 못하면 아무 문장도 더하지 않는다.
func TestE2HTTPReferenceListPromptOnlyWhenListPresent(t *testing.T) {
	dir := t.TempDir()
	list := filepath.Join(dir, "list")
	if err := os.WriteFile(list, []byte("secret\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	got := e2HTTPReferenceListPrompt(statAs(list))
	for _, want := range []string{e2sandbox.JWTSecretListFile, "every line", "offline", "sends nothing to the target"} {
		if !strings.Contains(got, want) {
			t.Errorf("안내에 %q 없음: %q", want, got)
		}
	}
	if !strings.HasPrefix(got, " ") {
		t.Errorf("앞 문장과 띄우지 않음: %q", got)
	}
	for name, stat := range map[string]func(string) (os.FileInfo, error){
		"없음":   statAs(filepath.Join(dir, "missing")),
		"디렉터리": statAs(dir),
		"권한":   func(string) (os.FileInfo, error) { return nil, fs.ErrPermission },
		"기타":   func(string) (os.FileInfo, error) { return nil, errors.New("io") },
	} {
		if got := e2HTTPReferenceListPrompt(stat); got != "" {
			t.Errorf("%s: 안내를 더함 %q", name, got)
		}
	}
}

// 진단 Bash 도구 지침은 이 호스트에 목록이 있는지와 같은 판단을 쓴다(개발 PC·CI에는 없어 안내가 없어야 한다).
func TestE2HTTPBashToolPromptFollowsReferenceList(t *testing.T) {
	info, err := os.Stat(e2sandbox.JWTSecretListFile)
	present := err == nil && info.Mode().IsRegular()
	tool := newE2HTTPBashTool(nil, nil, 0, nil, nil, nil, 0)
	prompt := tool.Prompt()
	if got := strings.Contains(prompt, e2sandbox.JWTSecretListFile); got != present {
		t.Fatalf("목록 있음=%v인데 안내 포함=%v: %q", present, got, prompt)
	}
}
