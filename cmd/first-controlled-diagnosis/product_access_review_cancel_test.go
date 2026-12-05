package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/server"
)

// 후속 검토 취소(R3) 런타임 쪽: 요청 ID·근거 digest 모양이 틀리면 아무것도 끊지 않고, 운영자 취소 표시가 있어야만 실행 문맥 취소를
// user_cancelled로 마감한다(서비스 종료 등 다른 취소는 execution_failed 그대로).
func TestAccessReviewCancelRuntimeGuards(t *testing.T) {
	digest := strings.Repeat("a", 64)
	b := &urlPreparationRuntime{}
	for _, bad := range [][2]string{{"0", digest}, {"07", digest}, {"x", digest}, {"7", "short"}, {"7", strings.Repeat("A", 64)}} {
		if reason, err := b.cancelAccessReview(t.Context(), bad[0], bad[1]); err == nil || reason != "" {
			t.Fatalf("malformed cancel %v accepted: %q %v", bad, reason, err)
		}
	}
	var none *urlPreparationRuntime
	if _, err := none.cancelAccessReview(t.Context(), "7", digest); err == nil {
		t.Fatal("nil runtime accepted a cancel")
	}
	// 저장소를 못 열면(설정 없음) 끊지 않는다.
	called := false
	b.candidateWorkers = map[int64]context.CancelFunc{7: func() { called = true }}
	if _, err := b.cancelAccessReview(t.Context(), "7", digest); err == nil || called {
		t.Fatalf("cancel without storage reached the worker: err=%v called=%v", err, called)
	}
	service, stopService := context.WithCancelCause(t.Context())
	worker, stopOperator := context.WithCancelCause(service)
	stopService(context.Canceled)
	stopOperator(errAccessReviewUserCancelled)
	if state, reason := accessReviewFailure(worker); state != "cancelled" || reason != server.AccessReviewReasonFailed {
		t.Fatalf("plain cancellation: %s %s", state, reason)
	}
	operator, cancelOperator := context.WithCancelCause(t.Context())
	cancelOperator(errAccessReviewUserCancelled)
	if state, reason := accessReviewFailure(operator); state != "cancelled" || reason != server.AccessReviewReasonUserCancelled {
		t.Fatalf("operator cancellation: %s %s", state, reason)
	}
	if state, _ := accessReviewFailure(t.Context()); state != "failed" {
		t.Fatalf("other error: %s", state)
	}
}

// 확정 실행이 끝난 뒤 완료 기록 전에 운영자 취소가 들어오면 완료 판정을 쓰지 않는다. 마감은 운영자 취소 표시로 step 3
// cancelled·user_cancelled가 되고 판정이 없다(#1079 재상 리뷰, 계약 selected-access-review §4-2 경합 줄).
func TestAccessReviewCancelBeforeCompletionRecordsNoVerdict(t *testing.T) {
	b := &urlPreparationRuntime{}
	writes := 0
	write := func() error { writes++; return nil }
	operator, cancelOperator := context.WithCancelCause(t.Context())
	cancelOperator(errAccessReviewUserCancelled)
	if err := b.recordAccessReviewCompletion(operator, write); err == nil || writes != 0 {
		t.Fatalf("취소 뒤 완료 판정을 씀: err=%v writes=%d", err, writes)
	}
	if state, reason := accessReviewFailure(operator); state != "cancelled" || reason != server.AccessReviewReasonUserCancelled {
		t.Fatalf("취소 뒤 마감: %s %s", state, reason)
	}
	// 취소가 없으면 한 번 쓴다. 쓰기 실패는 완료로 답하지 않는다.
	if err := b.recordAccessReviewCompletion(t.Context(), write); err != nil || writes != 1 {
		t.Fatalf("완료 기록: err=%v writes=%d", err, writes)
	}
	if err := b.recordAccessReviewCompletion(t.Context(), func() error { return errPreparation }); err == nil {
		t.Fatal("완료 기록 실패를 성공으로 답함")
	}
	// 취소가 잠금을 쥔 동안에는 완료 기록이 기다린다(같은 잠금으로 순서를 정함).
	b.mu.Lock()
	done := make(chan error, 1)
	go func() { done <- b.recordAccessReviewCompletion(t.Context(), write) }()
	select {
	case <-done:
		t.Fatal("취소가 잠금을 쥔 동안 완료 기록이 진행됨")
	case <-time.After(50 * time.Millisecond):
	}
	b.mu.Unlock()
	if err := <-done; err != nil || writes != 2 {
		t.Fatalf("잠금 뒤 완료 기록: err=%v writes=%d", err, writes)
	}
}
