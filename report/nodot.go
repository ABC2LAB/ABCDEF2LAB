package report

import (
	"bytes"
	"regexp"
	"strings"
)

// 내려받는 보고서(HTML, Word)에는 가운뎃점(U+00B7)을 두지 않는다(사용자 12/15, 화면과 같은 규칙). 서버 문구와 모델이 쓴 글
// 모두에 걸고, 실제 관찰 증거 원문(대상 응답, 도구 출력)만 그대로 둔다: 증거는 사실 기록이라 글자를 바꾸지 않는다.
// 앞뒤를 띄어 쓴 나열은 " / ", 붙여 쓴 것은 ", " 로 바꾼다.
var middleDotRE = regexp.MustCompile("[ \t]*\u00b7[ \t]*")

// NoMiddleDot는 글의 가운뎃점을 바꾼다(띄어 쓴 나열은 " / ", 붙여 쓴 것은 ", "). 보고서 출력과 그 시험이 같이 쓴다.
func NoMiddleDot(s string) string {
	if !strings.ContainsRune(s, '\u00b7') {
		return s
	}
	return middleDotRE.ReplaceAllStringFunc(s, func(m string) string {
		if len(m) > len("\u00b7") && (m[0] == ' ' || m[0] == '\t') && (m[len(m)-1] == ' ' || m[len(m)-1] == '\t') {
			return " / "
		}
		return ", "
	})
}

// evidencePreOpen는 HTML 템플릿에서 증거 원문 상자를 여는 표식이다. html/template 이 증거 글의 '<' 를 이스케이프하므로
// 상자 안에 '</pre>' 가 그대로 나올 수 없어, 여는 표식부터 다음 '</pre>' 까지가 증거 원문이다.
const evidencePreOpen = `<pre class="evidence">`

// noMiddleDotHTML은 증거 원문 상자 밖의 가운뎃점만 바꾼다.
func noMiddleDotHTML(page []byte) []byte {
	var out bytes.Buffer
	rest := page
	for {
		i := bytes.Index(rest, []byte(evidencePreOpen))
		if i < 0 {
			out.WriteString(NoMiddleDot(string(rest)))
			return out.Bytes()
		}
		out.WriteString(NoMiddleDot(string(rest[:i])))
		rest = rest[i:]
		j := bytes.Index(rest, []byte("</pre>"))
		if j < 0 {
			out.Write(rest)
			return out.Bytes()
		}
		j += len("</pre>")
		out.Write(rest[:j])
		rest = rest[j:]
	}
}
