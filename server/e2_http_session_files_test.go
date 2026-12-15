package server

import (
	"net/http"
	"testing"
)

// 확인된 세션은 계정마다 "이름: 값" 줄 파일이 된다. 라벨 형식 밖·줄바꿈·NUL이 있는 계정은 파일을 만들지 않는다.
func TestE2HTTPSessionWorkspaceFiles(t *testing.T) {
	files := e2HTTPSessionWorkspaceFiles(E2HTTPSessions{
		"member-a":  http.Header{"Authorization": {"Bearer synthetic-a"}},
		"member-b":  http.Header{"Cookie": {"sid=synthetic-b; lang=en"}, "X-Csrf": {"c1"}},
		"Bad/Label": http.Header{"Cookie": {"sid=x"}},
		"split":     http.Header{"Cookie": {"sid=x\r\nX-Injected: 1"}},
		"nul":       http.Header{"Cookie": {"sid=x\x00"}},
		"empty":     http.Header{},
		"bad-name":  http.Header{"X Bad": {"v"}},
		"empty-val": http.Header{"Cookie": {""}},
	})
	want := map[string]string{
		".sessions/member-a.header": "Authorization: Bearer synthetic-a\n",
		".sessions/member-b.header": "Cookie: sid=synthetic-b; lang=en\nX-Csrf: c1\n",
	}
	if len(files) != len(want) {
		t.Fatalf("files=%d want=%d", len(files), len(want))
	}
	for name, content := range want {
		if string(files[name]) != content {
			t.Fatalf("%s: %q", name, files[name])
		}
	}
	if e2HTTPSessionWorkspaceFiles(nil) != nil {
		t.Fatal("files without sessions")
	}
}
