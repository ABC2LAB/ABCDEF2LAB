package main

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/internal/jwtkey"
)

// 합성 확인용 대상은 러너가 넘긴 값 파일(합성 설치의 가짜 OpenRouter 키)을 읽어 GET 응답마다 싣는다. 실제 키 형식이 아닌 값 ·
// 상대 경로 · 없는 파일은 시작하지 않고, 오류에 값이 실리지 않는다.
func TestProtectedEchoTargetServesValueFromFile(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if os.WriteFile(path, []byte(body), 0600) != nil {
			t.Fatal("시험 파일을 쓰지 못함")
		}
		return path
	}
	value := "sk-or-v1-" + strings.Repeat("0a", 32)
	good := write("key", value+"\n")
	// 상대 경로는 그 이름의 파일이 지금 디렉터리에 있어도 받지 않는다.
	t.Chdir(dir)
	for name, path := range map[string]string{
		"짧은 값": write("short", "sk-01\n"), "형식 아님": write("plain", "synthetic-not-an-openrouter-key-0000\n"),
		"대문자 hex": write("upper", "sk-or-v1-"+strings.Repeat("0A", 32)+"\n"), "hex 63자": write("cut", value[:len(value)-1]+"\n"),
		"상대 경로": "key", "없는 파일": filepath.Join(dir, "missing"), "빈 경로": "",
	} {
		if _, err := readProtectedValueFile(path); !errors.Is(err, errProtectedValueFile) {
			t.Fatalf("%s = %v", name, err)
		}
	}
	got, err := readProtectedValueFile(good)
	if err != nil || string(got) != value {
		t.Fatal("값 파일을 못 읽음", err)
	}
	h := protectedEchoHandler(got)
	before := protectedEchoReads.Load()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/rest/products/search", nil))
	body, _ := io.ReadAll(rec.Body)
	if rec.Code != http.StatusOK || !strings.Contains(string(body), value) || protectedEchoReads.Load() != before+1 {
		t.Fatalf("GET 응답에 값이 없음: %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/login", strings.NewReader("{}")))
	if rec.Code != http.StatusMethodNotAllowed || strings.Contains(rec.Body.String(), value) {
		t.Fatal("GET 아닌 요청에 값이 실림")
	}
}

// protected-echo-key 모드는 실제 OpenRouter 키 형식의 가짜 키를 새 파일(0600)에 쓰고, 이미 있으면 덮어쓰지 않는다. 쓴 값은 대상이 받는다.
func TestFakeOpenRouterKeyHasRealFormat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fake-openrouter-key")
	if err := writeFakeOpenRouterKey(path); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("가짜 키 파일 권한: %v %v", info, err)
	}
	value, err := readProtectedValueFile(path)
	if err != nil || !fakeOpenRouterKey.Match(value) || !strings.HasPrefix(string(value), "sk-or-v1-") || len(value) != len("sk-or-v1-")+64 {
		t.Fatal("가짜 키가 실제 형식이 아님", err)
	}
	if writeFakeOpenRouterKey(path) == nil || writeFakeOpenRouterKey("relative-key") == nil {
		t.Fatal("있는 파일을 덮어쓰거나 상대 경로에 씀")
	}
	again := filepath.Join(filepath.Dir(path), "second")
	if err := writeFakeOpenRouterKey(again); err != nil {
		t.Fatal(err)
	}
	other, _ := readProtectedValueFile(again)
	if string(other) == string(value) {
		t.Fatal("가짜 키가 매번 같음")
	}
}

// 로컬 모델 설치에도 목록에 들어가는 설치 값(jwt_key)을 실을 수 있다. 설치의 원래 파일을 읽기 전용으로 직접 읽고(내용 · 수정 시각 ·
// 권한 그대로, 새 파일 없음), 값은 서버와 같은 jwtkey.SigningKeyOf 값이다. 기존 가짜 키 출처는 그대로이고, 모르는 출처(저널 키 포함) ·
// 링크 · 상대 경로 · 짧은 값은 시작하지 않는다.
func TestProtectedEchoInstallValueSources(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if os.WriteFile(path, []byte(body), 0o400) != nil {
			t.Fatal("시험 파일을 쓰지 못함")
		}
		return path
	}
	jwt := strings.Repeat("5e", 32)
	jwtFile := write("jwt.key", "  "+jwt+"\n")
	before, err := os.Stat(jwtFile)
	if err != nil {
		t.Fatal(err)
	}
	got, err := readEchoValue(echoSourceJWTKey, jwtFile)
	server, ok := jwtkey.SigningKeyOf([]byte("  " + jwt + "\n"))
	if err != nil || !ok || string(got) != jwt || string(got) != string(server) {
		t.Fatal("jwt.key 값이 서버 읽기와 다름", err)
	}
	if got, err := readEchoValue(echoSourceFakeOpenRouterKey, write("fake", "sk-or-v1-"+strings.Repeat("0a", 32)+"\n")); err != nil || !fakeOpenRouterKey.Match(got) {
		t.Fatal("가짜 키 출처가 바뀜", err)
	}
	link := filepath.Join(dir, "jwt-link")
	if os.Symlink(jwtFile, link) != nil {
		t.Fatal("링크를 만들지 못함")
	}
	for name, tc := range map[string][2]string{
		"짧은 jwt":           {echoSourceJWTKey, write("short-jwt", strings.Repeat("a", 31)+"\n")},
		"링크":               {echoSourceJWTKey, link},
		"상대 경로":            {echoSourceJWTKey, "jwt.key"},
		"없는 파일":            {echoSourceJWTKey, filepath.Join(dir, "missing")},
		"저널 키 출처":          {"e2_journal_key", jwtFile},
		"가짜 키 출처에 jwt.key": {echoSourceFakeOpenRouterKey, jwtFile},
	} {
		if _, err := readEchoValue(tc[0], tc[1]); !errors.Is(err, errProtectedValueFile) {
			t.Fatalf("%s = %v", name, err)
		}
	}
	after, err := os.Stat(jwtFile)
	if err != nil || !after.ModTime().Equal(before.ModTime()) || after.Size() != before.Size() || after.Mode() != before.Mode() {
		t.Fatal("설치 파일이 바뀜")
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 4 {
		t.Fatalf("값 파일이 복사됨: %d개", len(entries))
	}
}
