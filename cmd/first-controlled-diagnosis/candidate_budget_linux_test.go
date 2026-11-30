package main

import (
	"testing"

	"github.com/Autumn-27/artex/diagnosisprep"
)

// 제품이 아닌 URL 실행기(개발 · URL 공정 수용 시험 경로)에는 선택 후보 검증이 없으므로 쓴 후보 예산은 0이다. 장부를 열 수
// 없다고 실패를 돌려주면 그 경로의 모든 시작이 unavailable이 된다(550d4d60 뒤 URL 공정 시험 start 503). 제품 설치에서 장부를
// 못 읽으면 여전히 실패다.
func TestCandidateBudgetUsageOutsideProductIsZero(t *testing.T) {
	used, runs, err := (&urlPreparationRuntime{}).CandidateBudgetUsage(t.Context(), "delegation-synthetic")
	if err != nil || runs != 0 || used != (diagnosisprep.Budget{}) {
		t.Fatalf("non-product usage = %+v runs=%d err=%v", used, runs, err)
	}
	if _, _, err := (&urlPreparationRuntime{product: &productRuntime{}}).CandidateBudgetUsage(t.Context(), "delegation-synthetic"); err == nil {
		t.Fatal("product ledger failure hidden")
	}
}
