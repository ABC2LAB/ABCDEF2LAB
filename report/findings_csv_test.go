package report

import (
	"bytes"
	"encoding/csv"
	"testing"

	"github.com/Autumn-27/artex/db"
)

// CSV는 글을 가리지 않지만, 대상·모델이 정한 글이 스프레드시트 수식으로 읽히지 않게 수식 시작 글에는 작은따옴표를 붙인다
// (동찬 리뷰 P2). 자유문장 열마다(제목·유형·심각도·상태·작업 설명·요약) 본다. 평범한 글은 그대로다.
func TestFindingsCSVNeutralizesFormulaCells(t *testing.T) {
	columns := map[string]struct {
		index int
		set   func(*db.DBFinding, string)
	}{
		"title":       {1, func(f *db.DBFinding, v string) { f.Name = v }},
		"vulnclass":   {2, func(f *db.DBFinding, v string) { f.VulnClass = v }},
		"severity":    {3, func(f *db.DBFinding, v string) { f.Severity = v }},
		"status":      {4, func(f *db.DBFinding, v string) { f.Status = v }},
		"description": {5, func(f *db.DBFinding, v string) { f.TaskDescription = v }},
		"summary":     {7, func(f *db.DBFinding, v string) { f.Summary = v }},
	}
	read := func(t *testing.T, f *db.DBFinding) []string {
		t.Helper()
		records, err := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(FindingsCSV([]*db.DBFinding{f}), []byte("\xEF\xBB\xBF")))).ReadAll()
		if err != nil || len(records) != 2 {
			t.Fatalf("csv: %v rows=%d", err, len(records))
		}
		return records[1]
	}
	for name, col := range columns {
		for _, formula := range []string{"=1+1", "+1+1", "-1+1", "@SUM(A1)", " =1+1", "\x01=1+1", "=HYPERLINK(\"http://x\")"} {
			f := sampleDBFinding()
			col.set(f, formula)
			want := "'" + formula
			if name == "summary" {
				want = "'" + formula[len(formula)-len(trimmedSummary(formula)):]
			}
			if got := read(t, f)[col.index]; got != want {
				t.Fatalf("%s %q: cell %q, want %q", name, formula, got, want)
			}
		}
		for _, leading := range []string{"\t=1", "\r=1"} {
			if name == "summary" {
				continue // 요약은 앞뒤 공백을 걷어 싣는다(아래 평범한 글 대조와 같은 규칙).
			}
			f := sampleDBFinding()
			col.set(f, leading)
			if got := read(t, f)[col.index]; got != "'"+leading {
				t.Fatalf("%s %q: cell %q", name, leading, got)
			}
		}
		f := sampleDBFinding()
		col.set(f, "plain text 1-2 a=b")
		if got := read(t, f)[col.index]; got != "plain text 1-2 a=b" {
			t.Fatalf("%s: plain text changed to %q", name, got)
		}
	}
	// Markdown·JSON 사본(ProjectFindings)은 원문 그대로다.
	f := sampleDBFinding()
	f.Name = "=1+1"
	out, err := ProjectFindings([]*db.DBFinding{f})
	if err != nil || out[0].Name != "=1+1" {
		t.Fatal("projection changed the stored text")
	}
}

// trimmedSummary는 FindingsCSV가 요약 칸에 쓰는 앞뒤 공백 걷기와 같다.
func trimmedSummary(s string) string {
	for len(s) > 0 && (s[0] == ' ' || s[0] == '\t' || s[0] == '\r' || s[0] == '\n') {
		s = s[1:]
	}
	return s
}
