package agent

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Autumn-27/artex/db"
)

// 후보 이름(화면 제목) 속 문서 경로 틀을 실제 요청 경로로 바꾼다(2026-12-12 사용자: 화면에 실제 엔드포인트가 보이게). 모델은
// 문서(OpenAPI·라우트 표)에서 본 경로 틀({id}·:id·<id>)을 제목에 옮겨 쓰는 일이 잦다(12/10 Qwen4 회차의 서로 다른 후보 이름
// 74개 중 11개, 앱마다 표기만 다름). 바꿀 실제 경로는 후보의 주장 경로(claimed_path)가 먼저고, 그 경로와 안 맞으면 근거 호출이
// 실제로 보낸 요청 경로 가운데 틀과 맞는 것이 하나뿐일 때 그 경로다. 맞는 경로가 없거나 여럿이면 틀을 그대로 둔다(어느 요청인지
// 지어내지 않고, 제목 때문에 후보를 붙잡지 않는다).

// candidateNamePath는 제목 안의 경로 토큰이다. 경로에 쓰는 ASCII 글자와 틀 괄호만 잇는다(뒤에 붙은 한국어 조사·괄호·쉼표·
// 질의 문자열은 토큰 밖이다).
var candidateNamePath = regexp.MustCompile(`/[A-Za-z0-9\-._~%!$&*+=:@{}<>/]*`)

// candidatePathPlaceholder는 경로 조각 하나가 문서 표기의 자리표시인지다: {name}, <name>·<conv:name>, :name.
func candidatePathPlaceholder(segment string) bool {
	n := len(segment)
	switch {
	case n >= 3 && segment[0] == '{' && segment[n-1] == '}':
		return true
	case n >= 3 && segment[0] == '<' && segment[n-1] == '>':
		return true
	case n >= 2 && segment[0] == ':':
		return true
	}
	return false
}

// candidatePathFits는 경로 틀이 실제 경로와 조각 수가 같고, 자리표시가 아닌 조각은 모두 같으며, 자리표시가 하나 이상 실제 값으로
// 채워지는지다.
func candidatePathFits(template, actual string) bool {
	got, want := strings.Split(template, "/"), strings.Split(actual, "/")
	if len(got) != len(want) {
		return false
	}
	filled := false
	for i := range got {
		switch {
		case candidatePathPlaceholder(got[i]) && want[i] != "" && !candidatePathPlaceholder(want[i]):
			filled = true
		case got[i] != want[i]:
			return false
		}
	}
	return filled
}

// candidateNameWithActualPaths는 name 속 경로 틀을 claimed(주장 경로)로, 안 맞으면 observed(근거 호출의 요청 경로) 가운데
// 하나뿐인 맞는 경로로 바꾼다. 문장 끝의 마침표·쌍점은 토큰 뒤에 그대로 남긴다.
func candidateNameWithActualPaths(name, claimed string, observed []string) string {
	spans := candidateNamePath.FindAllStringIndex(name, -1)
	i := 0
	return candidateNamePath.ReplaceAllStringFunc(name, func(token string) string {
		start := spans[i][0]
		i++
		if start > 0 {
			previous, _ := utf8.DecodeLastRuneInString(name[:start])
			// 상대 경로나 비ASCII 경로의 뒷부분만 잡혔다면 전체 끝점처럼 바꾸지 않는다.
			if unicode.IsLetter(previous) || unicode.IsNumber(previous) || strings.ContainsRune("-._~%", previous) {
				return token
			}
		}
		core := strings.TrimRight(token, ".:")
		if candidatePathFits(core, claimed) {
			return claimed + token[len(core):]
		}
		match := ""
		for _, path := range observed {
			if path == match || !candidatePathFits(core, path) {
				continue
			}
			if match != "" {
				return token // 맞는 요청이 여럿이면 어느 것인지 모른다
			}
			match = path
		}
		if match == "" {
			return token
		}
		return match + token[len(core):]
	})
}

// candidateObservedPaths는 후보 근거 호출(신뢰 결과)의 관찰 가운데 기록된 요청 경로다. 질의가 붙어 경로가 빈 시도는 넣지
// 않는다(비교용 경로는 시도를 지목한 주장에만 쓴다). 우리 보호 값을 가리면 바뀌는 경로나 형식이 틀린 경로는 버린다.
func candidateObservedPaths(evidence string, redact func(string) string) []string {
	var envelope struct {
		Trusted struct {
			Call struct {
				Observations []struct {
					Method      string `json:"method"`
					RequestPath string `json:"request_path"`
				} `json:"observations"`
			} `json:"call"`
		} `json:"trusted"`
	}
	if json.Unmarshal([]byte(evidence), &envelope) != nil {
		return nil
	}
	var out []string
	for _, o := range envelope.Trusted.Call.Observations {
		if o.RequestPath != "" && redact(o.RequestPath) == o.RequestPath && db.ValidCandidateClaim(o.Method, o.RequestPath) {
			out = append(out, o.RequestPath)
		}
	}
	return out
}
