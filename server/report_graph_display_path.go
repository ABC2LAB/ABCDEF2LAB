package server

import (
	"net/url"
	"strings"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/modelguard"
)

// PathDetailState는 운영자 조회에서 확인할 수 있는 경로 상세 수준이다.
type PathDetailState string

const (
	PathDetailExact       PathDetailState = "exact"
	PathDetailPatternOnly PathDetailState = "pattern_only"
	PathDetailUnavailable PathDetailState = "unavailable"
)

// ObservedPathMaxBytes는 운영자 화면에 싣는 실제 관찰 경로(EscapedPath) 하나의 상한이다. 넘으면 원문을 싣지 않고 표시
// 불가로 둔다(잘라서 다른 경로처럼 보이게 하지 않는다). 작업대 e2-flow 파서의 경로 상한(2048)과 같다.
const ObservedPathMaxBytes = 2048

// ObservedPathValid는 실제 관찰 경로 원문으로 받을 수 있는 모양인지 본다. url.URL.EscapedPath()가 만드는 글만 받는다:
// `/`로 시작, 상한 이하, 출력 가능한 ASCII(공백·제어 문자 없음), query·fragment 구분자 없음. EscapedPath는 `{`·`}`를
// 늘 %7B·%7D로 내므로 중괄호가 있는 값은 원문이 아니라 이전 가림 패턴이다(원문과 가린 패턴이 섞이지 않는 근거).
func ObservedPathValid(p string) bool {
	if !strings.HasPrefix(p, "/") || len(p) > ObservedPathMaxBytes {
		return false
	}
	for i := 0; i < len(p); i++ {
		c := p[i]
		if c <= 0x20 || c >= 0x7f || c == '?' || c == '#' || c == '{' || c == '}' || c == '\\' {
			return false
		}
	}
	// EscapedPath가 내는 percent 인코딩은 완전한 %XX여야 한다.
	_, err := url.PathUnescape(p)
	return err == nil
}

// observedPathProtected는 경로 원문이나 percent 디코드한 모양에 우리 보호 값(제어 비밀·E③ 표식, modelguard 목록)이나
// 호출자가 아는 보호 값(extra)이 있는지 본다. 걸리면 원문 전체를 싣지 않는다(일부만 가려 보이지 않는다). 일반 숫자·UUID·
// 이름 조각은 보호 값으로 보지 않는다(DLP 폐기, 2026-11-26).
func observedPathProtected(escaped string, guard *modelguard.List, extra func(string) bool) bool {
	// %25를 여러 겹 쓴 경로도 풀릴 때마다 검사한다. 깊이가 비정상적으로 크면
	// 보호 값의 유무를 증명할 수 없으므로 원문 전체를 싣지 않는다.
	const maxDecodeRounds = 16
	form := escaped
	for round := 0; ; round++ {
		if _, hit := guard.Find([]byte(form)); hit {
			return true
		}
		if extra != nil && extra(form) {
			return true
		}
		decoded, err := url.PathUnescape(form)
		if err != nil {
			return true
		}
		if decoded == form {
			return false
		}
		if round == maxDecodeRounds {
			return true
		}
		form = decoded
	}
}

// 공개 응답 전용 필드다. DB 그래프의 노드와 간선 식별에는 사용하지 않는다.
type coverageGraphPublicNode struct {
	db.CoverageGraphNode
	DisplayPath     string          `json:"display_path,omitempty"`
	PathDetailState PathDetailState `json:"path_detail_state,omitempty"`
}

type coverageGraphPublic struct {
	Nodes []coverageGraphPublicNode `json:"nodes"`
	Edges []db.CoverageGraphEdge    `json:"edges"`
}

// coverageGraphDisplayPath는 자산 DB에 저장된 엔드포인트 URL의 경로 원문(EscapedPath)을 표시 경로로 낸다(계약
// coverage-graph-display-path.md). 숫자·UUID·이름 조각을 가리지 않는다. 원문으로 받을 수 없는 모양이거나 보호 값이 든
// 경로는 표시하지 않는다(unavailable). 디코드·재정규화하지 않아 저장된 경로의 의미를 바꾸지 않는다.
func coverageGraphDisplayPath(escaped string, guard *modelguard.List) (string, PathDetailState) {
	if guard == nil || !ObservedPathValid(escaped) || observedPathProtected(escaped, guard, nil) {
		return "", PathDetailUnavailable
	}
	return escaped, PathDetailExact
}
