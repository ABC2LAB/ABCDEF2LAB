package server

import (
	"net/http"
	"sort"
	"strings"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/diagnosisprep"
)

// e2HTTPSessionWorkspaceFiles는 확인된 등록 계정 세션을 진단 Bash 작업 공간 파일로 만든다(계정마다
// agent.E2HTTPSessionFileName, "이름: 값" 한 줄씩, curl -H @파일로 그대로 싣는 모양). 모델 직접 로그인 회차에서 판정기가
// 성공으로 확인한 세션(세션 저장소)만 넣는다. 모델이 이미 받은 대상 발급 세션 값이라 모델 입력 범위(절대 규칙 2)를 넓히지
// 않고, 우리 제어 비밀은 저장소에 없다. 라벨이 계정 라벨 형식 밖이거나 헤더 이름·값에 줄바꿈·NUL이 있으면 그 계정 파일을
// 만들지 않는다(다른 줄로 읽히지 않게).
func e2HTTPSessionWorkspaceFiles(sessions E2HTTPSessions) map[string][]byte {
	if len(sessions) == 0 {
		return nil
	}
	files := make(map[string][]byte, len(sessions))
	for label, header := range sessions {
		if !diagnosisprep.ValidAccountLabel(label) {
			continue
		}
		if content, ok := e2HTTPSessionFileContent(header); ok {
			files[agent.E2HTTPSessionFileName(label)] = content
		}
	}
	return files
}

func e2HTTPSessionFileContent(header http.Header) ([]byte, bool) {
	names := make([]string, 0, len(header))
	for name := range header {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, name := range names {
		if name == "" || strings.ContainsAny(name, "\r\n\x00: ") {
			return nil, false
		}
		for _, value := range header[name] {
			if value == "" || strings.ContainsAny(value, "\r\n\x00") {
				return nil, false
			}
			b.WriteString(name + ": " + value + "\n")
		}
	}
	if b.Len() == 0 {
		return nil, false
	}
	return []byte(b.String()), true
}
