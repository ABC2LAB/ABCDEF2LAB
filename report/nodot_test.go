package report

import (
	"strings"
	"testing"
)

const testDot = "·"

// 내려받는 보고서(HTML, Word)에는 가운뎃점이 없다(사용자 12/15). 서버 문구와 모델 글은 바꾸고, 실제 관찰 증거 원문만 그대로 둔다.
func TestDiagnosticExportsHaveNoMiddleDotExceptEvidence(t *testing.T) {
	in := diagnosticFixture()
	in.Entries[0].Title = "비밀번호" + testDot + "이메일 노출"
	in.Entries[0].Summary = "응답에 계정 " + testDot + " 비밀번호가 있다."
	in.Entries[0].Evidence = "raw" + testDot + "response"
	html, err := DiagnosticHTML(in)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := DiagnosticDOCX(in)
	if err != nil {
		t.Fatal(err)
	}
	word := string(readWord(t, doc)["word/document.xml"])
	for name, got := range map[string]string{"HTML": string(html), "DOCX": word} {
		if !strings.Contains(got, "비밀번호, 이메일 노출") || !strings.Contains(got, "응답에 계정 / 비밀번호가 있다.") {
			t.Errorf("%s: 모델 글의 가운뎃점을 바꾸지 않음", name)
		}
		if !strings.Contains(got, "raw"+testDot+"response") {
			t.Errorf("%s: 증거 원문을 바꿈", name)
		}
		if n := strings.Count(got, testDot); n != 1 {
			t.Errorf("%s: 증거 밖 가운뎃점 %d개", name, n-1)
		}
	}
}

func TestNoMiddleDot(t *testing.T) {
	for in, want := range map[string]string{
		"a " + testDot + " b":     "a / b",
		"a" + testDot + "b":       "a, b",
		"a " + testDot + "b":      "a, b",
		"없음":                      "없음",
		testDot + " 앞":            ", 앞",
		"끝 " + testDot:            "끝, ",
		"x\t" + testDot + "\ty z": "x / y z",
	} {
		if got := NoMiddleDot(in); got != want {
			t.Errorf("NoMiddleDot(%q) = %q, want %q", in, got, want)
		}
	}
}
