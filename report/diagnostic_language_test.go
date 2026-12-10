package report

import (
	"strings"
	"testing"
	"time"
)

// 한국어 칸 언어 섞임 표시(2026-11-24): 다시 써도 한자·가나가 남은 후보는 보고서(HTML·Word)에 그 사실을 적는다.
func TestDiagnosticLanguageMixedNote(t *testing.T) {
	const note = "다른 언어 섞임"
	entry := DiagnosticEntry{ID: "candidate-1", Kind: "candidate", Outcome: "review", Verification: "manual_review_required", Status: "completed", Title: "합성 후보", Summary: "관찰", EvidenceVersion: 1}
	for _, mixed := range []bool{false, true} {
		e := entry
		e.LanguageMixed = mixed
		in := DiagnosticReport{TaskID: 1, GeneratedAt: time.Now(), Entries: []DiagnosticEntry{e}}
		html, err := DiagnosticHTML(in)
		if err != nil {
			t.Fatal(err)
		}
		word, err := DiagnosticDOCX(in)
		if err != nil {
			t.Fatal(err)
		}
		doc := string(readWord(t, word)["word/document.xml"])
		if strings.Contains(string(html), note) != mixed || strings.Contains(doc, note) != mixed {
			t.Fatalf("mixed=%v: HTML %v Word %v", mixed, strings.Contains(string(html), note), strings.Contains(doc, note))
		}
	}
}

// 시험 범위 장부의 세션·설정 유형(작업 73 A4)도 보고서에 한국어 이름으로 나온다(영어 유형 이름이 그대로 새지 않게).
func TestCoverageKindTextCoversSessionAndConfiguration(t *testing.T) {
	for _, kind := range []string{"session_handling", "request_forgery", "security_config", "data_exposure"} {
		if text, ok := coverageKindText[kind]; !ok || text == "" || text == kind {
			t.Fatalf("coverage kind %q has no Korean text", kind)
		}
	}
}

// 세션·설정 목표의 미결 유형(작업 73 A4)은 그 밖 유형 목표와 다른 한국어 이름으로 나온다.
func TestGoalClassTextSeparatesSessionConfig(t *testing.T) {
	if text, ok := goalClassText["session_config"]; !ok || text == "" || text == goalClassText["other"] {
		t.Fatalf("session_config goal class text = %q", text)
	}
}
