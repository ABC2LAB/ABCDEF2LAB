package server

import "testing"

// 계획 문맥의 운영자 제외 경로 목록은 E② 실행을 잡기 전에는 비어 있다(작업 84). 그때 시험 범위 목표는 지금처럼 모든
// endpoint 자산을 센다.
func TestE2HTTPExcludedPathsWithoutLease(t *testing.T) {
	if got := e2HTTPExcludedPaths(&e2HTTPRuntimeTask{})(); len(got) != 0 {
		t.Fatalf("E② 실행 없이 제외 경로를 줌: %v", got)
	}
	if got := e2HTTPExcludedPaths(&e2HTTPRuntimeTask{lease: &E2HTTPRunOptions{}})(); len(got) != 0 {
		t.Fatalf("실행 없는 lease로 제외 경로를 줌: %v", got)
	}
}
