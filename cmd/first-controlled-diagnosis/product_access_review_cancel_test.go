package main

import (
	"context"
	"strings"
	"testing"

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
