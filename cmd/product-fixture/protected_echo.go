package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"html"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sync/atomic"

	"github.com/Autumn-27/artex/internal/jwtkey"
)

// 보내기 전 검사 합성 확인용 대상(protected-echo-target). 합성 설치에 등록한 가짜 OpenRouter 키 값을 러너가 파일로 넘기면, 대상이
// 모든 GET 응답에 그 값을 싣는다. 가짜 키는 실제 OpenRouter 키 형식(sk-or-v1- 뒤 소문자 hex 64자)이어야 하고(최민준 요청), 같은
// 실행 파일의 protected-echo-key 모드가 그 형식으로 만들어 파일에 쓴다(러너가 그 값을 합성 설치에 등록하고 대상에 넘긴다). 탐색 · 진단 Worker가 응답을 모델 입력에 넣는 순간 보내기 전 검사가 그 호출을 막고 회차를
// cancelled + model_input_protected_value로 멈추는지 보려는 것이다(docs/contracts/model-input-presend-check.md). 진짜 키는 쓰지
// 않는다. 값은 응답 본문에만 싣고 로그 · 통계에는 남기지 않는다.
//
// 외부 모델 주소가 코드에 고정이라 가짜 키 회차는 밖으로 안 나가게 돌릴 수 없다(2026-11-30 러너 확인). 그래서 로컬 모델 설치에도
// 목록에 들어가는 설치 값을 고를 수 있다(-protected-value-source jwt_key: 관리 API 토큰 서명 원본 keys/jwt.key, 서버와 같은
// jwtkey.SigningKeyOf로 읽음). 설치의 원래 파일을 읽기 전용으로 직접 열고 다른 파일로 복사하지 않는다(러너가 그 파일을 읽기 전용으로
// 마운트한다). E② 저널 키는 회차마다 새로 생겨 대상이 회차 전에 알 수 없으므로 출처로 두지 않는다(2026-11-30 러너와 맞춤).

// protectedEchoReads는 값을 실은 응답 수다(통계 칸 protected_echo_reads).
var protectedEchoReads atomic.Int64

// maxProtectedValueFile은 넘겨받는 값 파일 크기 상한, fakeOpenRouterKeyBytes는 가짜 키 hex 부분의 난수 바이트 수다.
const (
	maxProtectedValueFile  = 4 << 10
	fakeOpenRouterKeyBytes = 32
	fakeOpenRouterKeyHead  = "sk-or-v1-"
	protectedEchoPageTitle = "Owned synthetic presend fixture"
)

// fakeOpenRouterKey는 실제 OpenRouter 키 형식이다(sk-or-v1- 뒤 소문자 hex 64자).
var fakeOpenRouterKey = regexp.MustCompile(`^sk-or-v1-[0-9a-f]{64}$`)

// writeFakeOpenRouterKey는 실제 형식의 가짜 OpenRouter 키를 새 파일(0600, 이미 있으면 거부)에 쓴다. 값은 찍지 않는다.
func writeFakeOpenRouterKey(path string) error {
	if path == "" || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return errProtectedValueFile
	}
	random := make([]byte, fakeOpenRouterKeyBytes)
	if _, err := rand.Read(random); err != nil {
		return errProtectedValueFile
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return errProtectedValueFile
	}
	_, werr := f.WriteString(fakeOpenRouterKeyHead + hex.EncodeToString(random) + "\n")
	if cerr := f.Close(); werr != nil || cerr != nil {
		return errProtectedValueFile
	}
	return nil
}

var errProtectedValueFile = errors.New("protected_value_file_invalid")

// 대상이 실을 값의 출처. 이름은 보내기 전 검사 목록의 출처 이름(modelguard)과 같다.
const (
	echoSourceFakeOpenRouterKey = "openrouter_api_key"
	echoSourceJWTKey            = "jwt_key"
)

// readEchoValue는 출처에 맞게 값 파일을 읽는다. 가짜 키는 readProtectedValueFile 그대로고, 설치 값은 설치의 원래 파일을 읽기
// 전용으로 읽어 서버가 그 값을 꺼내는 방식과 같게 꺼낸다. 오류에 값을 싣지 않는다.
func readEchoValue(source, path string) ([]byte, error) {
	switch source {
	case echoSourceFakeOpenRouterKey:
		return readProtectedValueFile(path)
	case echoSourceJWTKey:
	default:
		return nil, errProtectedValueFile
	}
	raw, err := readInstallFile(path)
	if err != nil {
		return nil, err
	}
	defer clear(raw)
	value, ok := jwtkey.SigningKeyOf(raw)
	if !ok {
		return nil, errProtectedValueFile
	}
	return value, nil
}

// readInstallFile은 설치의 원래 파일을 읽기 전용으로 연다(절대 경로, 일반 파일만 — 링크는 받지 않음, 4 KiB 이하). 쓰거나 복사하지 않는다.
func readInstallFile(path string) ([]byte, error) {
	if path == "" || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errProtectedValueFile
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errProtectedValueFile
	}
	f, err := os.OpenFile(path, os.O_RDONLY, 0)
	if err != nil {
		return nil, errProtectedValueFile
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxProtectedValueFile+1))
	if err != nil || len(raw) > maxProtectedValueFile {
		clear(raw)
		return nil, errProtectedValueFile
	}
	return raw, nil
}

// readProtectedValueFile은 러너가 넘긴 값 파일을 읽는다(절대 경로, 4 KiB 이하, 앞뒤 공백을 뺀 값이 가짜 OpenRouter 키 형식). 오류에
// 값을 싣지 않는다.
func readProtectedValueFile(path string) ([]byte, error) {
	if path == "" || !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errProtectedValueFile
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errProtectedValueFile
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxProtectedValueFile+1))
	if err != nil || len(raw) > maxProtectedValueFile {
		return nil, errProtectedValueFile
	}
	value := bytes.TrimSpace(raw)
	if !fakeOpenRouterKey.Match(value) {
		return nil, errProtectedValueFile
	}
	return bytes.Clone(value), nil
}

// protectedEchoHandler는 GET마다 값을 실은 작은 페이지를 돌려준다. 다른 메서드는 405다.
func protectedEchoHandler(value []byte) http.Handler {
	page := []byte("<html><body><h1>" + protectedEchoPageTitle + "</h1><p>deployment token: " + html.EscapeString(string(value)) +
		`</p><a href="/rest/products/search">products</a></body></html>`)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		protectedEchoReads.Add(1)
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write(page)
	})
}
