package report

import (
	"strings"
	"testing"
)

// 후보가 주장한 요청과 저장 원본 관찰 하나의 요청은 있을 때만 그 후보 항목에 보인다(HTML·DOCX). 없으면 칸 자체가 없다.
// 채점 스크립트(scripts/eval/gt_compare.py)가 이 두 칸을 `메서드 /경로` 한 덩어리 글로 읽는다. 칸 이름이나 칸 안 모양(태그로 나누기 등)을
// 바꾸면 그쪽 시험(TestCandidateRequestCells)의 칸 모양도 같이 맞춘다.
func TestCandidateRequestsShownOnlyWhenPresent(t *testing.T) {
	in := accessReportFixture()
	in.Entries[0].ClaimedRequest, in.Entries[0].OriginalRequest = "GET /things/quartz-atlas", "GET /things/quartz-atlas"
	in.Entries[0].OriginalPickReason = "세션 없는 시도를 지목한 후보라 같은 호출의 교차 계정 짝을 원본으로 골랐습니다."
	in.Entries[1].ClaimedRequest = "GET /things/<b>&other"
	html, err := DiagnosticHTML(in)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := DiagnosticDOCX(in)
	if err != nil {
		t.Fatal(err)
	}
	page, word := string(html), string(readWord(t, doc)["word/document.xml"])
	for _, want := range []string{
		"<dt>후보 주장 요청</dt><dd>GET /things/quartz-atlas</dd><dt>원본 관찰 요청</dt><dd>GET /things/quartz-atlas</dd>",
		// 모델이 적은 글이라 이스케이프돼 나간다.
		"<dt>후보 주장 요청</dt><dd>GET /things/&lt;b&gt;&amp;other</dd>",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("HTML에 %q 없음", want)
		}
	}
	if got := strings.Count(page, "<dt>후보 주장 요청</dt>"); got != 2 {
		t.Errorf("주장 요청 칸 %d개, 기대 2(주장 없는 후보에는 칸 없음)", got)
	}
	if got := strings.Count(page, "<dt>원본 관찰 요청</dt>"); got != 1 {
		t.Errorf("원본 관찰 요청 칸 %d개, 기대 1(원본 관찰 없는 후보에는 칸 없음)", got)
	}
	if got := strings.Count(page, "<dt>원본 선택 근거</dt>"); got != 1 || !strings.Contains(page, in.Entries[0].OriginalPickReason) {
		t.Errorf("HTML 원본 선택 근거: 건수 %d", got)
	}
	if strings.Count(word, "후보 주장 요청") != 2 || strings.Count(word, "원본 관찰 요청") != 1 || !strings.Contains(word, "GET /things/quartz-atlas") {
		t.Errorf("DOCX 칸 수가 다름: 주장 %d 원본 %d", strings.Count(word, "후보 주장 요청"), strings.Count(word, "원본 관찰 요청"))
	}
	if strings.Count(word, "원본 선택 근거") != 1 || !strings.Contains(word, in.Entries[0].OriginalPickReason) {
		t.Error("DOCX 원본 선택 근거 누락")
	}
}
