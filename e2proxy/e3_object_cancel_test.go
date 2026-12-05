package e2proxy

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/e3contract"
)

// 후속 검토 취소(R3, 계약 selected-access-review §4-2)는 실행 문맥을 끊는다. 이미 대상에 간 E③ 객체 조회도 그때 끊겨야 한다:
// 응답을 기다리지 않고 바로 돌아오고, 그 요청은 결과 불명(unknown)으로 감사가 닫히며, 같은 요청을 다시 보내지 않는다.
// 요청 시간 상한을 길게 두어 끊김(취소)과 시간 초과가 시간·오류 둘 다로 갈리게 한다.
func TestE3ObjectReadCallerCancelCutsInFlightRequest(t *testing.T) {
	const holdLimit = 10 * time.Second
	const cutWithin = 2 * time.Second
	arrived := make(chan struct{}, 1)
	release := make(chan struct{})
	var objectReads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != objectReadPath {
			http.NotFound(w, r)
			return
		}
		objectReads.Add(1)
		select {
		case arrived <- struct{}{}:
		default:
		}
		// 응답을 내지 않고 붙잡는다. 끊기면(클라이언트 연결 종료) 또는 시험이 끝나면 놓는다.
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() {
		close(release)
		server.Close()
	})
	rec := &coreRecorder{}
	e, in := e3ObjectFixtureWith(t, server.URL, rec, objectReadPath, "", e3contract.ObjectSpec{Ref: "candidate-77", ResourceType: "order",
		Path: objectReadPath, RawPath: objectReadPath, ObjectID: "7", OwnerPath: "UserId", OwnerOnlyFields: []string{"address", "phone"}, DataPath: "."}, func(c *Config) {
		c.Limits.RequestTimeout = holdLimit
	})
	in.Timeout = holdLimit
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var cancelledAt atomic.Int64
	go func() {
		select {
		case <-arrived:
			cancelledAt.Store(time.Now().UnixNano())
			cancel()
		case <-ctx.Done():
		}
	}()
	start := time.Now()
	event, err := e.SendE3ObjectRead(ctx, in)
	returned := time.Now()
	// 끊긴 요청은 오류로 돌아오거나, 감사가 닫힌 결과 불명 사건으로 돌아온다(호출자가 판단 불가로 다룸). 판정에 쓸 응답으로
	// 돌아오면 안 된다.
	if errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("취소가 아니라 시간 초과로 끝남: %v", err)
	}
	if err == nil && event.Reason != Unknown {
		t.Fatalf("끊긴 객체 조회가 결과 불명이 아님: reason=%s", event.Reason)
	}
	if cancelledAt.Load() == 0 {
		t.Fatalf("객체 조회가 대상에 닿기 전에 끝남(%s): %v", returned.Sub(start), err)
	}
	if after := returned.Sub(time.Unix(0, cancelledAt.Load())); after > cutWithin {
		t.Fatalf("취소 뒤 %s 동안 응답을 기다림(보내는 중이던 요청이 끊기지 않음)", after)
	}
	if n := objectReads.Load(); n != 1 {
		t.Fatalf("객체 조회 %d번(다시 보내면 안 됨)", n)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	var result *Event
	closed := false
	for i := range rec.events {
		ev := rec.events[i]
		if ev.Program != ProgramE3ObjectRead {
			continue
		}
		switch ev.Stage {
		case "result":
			result = &rec.events[i]
		case "call_closed":
			closed = result != nil && ev.CallRef == result.CallRef
		}
	}
	if result == nil {
		t.Fatal("끊긴 객체 조회의 결과 기록이 없음")
	}
	if result.Reason != Unknown || !result.RequestWritten || result.ResponseReceived || !result.AuditComplete {
		t.Fatalf("결과 기록: reason=%s written=%v received=%v audit=%v", result.Reason, result.RequestWritten, result.ResponseReceived, result.AuditComplete)
	}
	if !closed {
		t.Fatal("끊긴 객체 조회의 호출 마감 기록이 없음")
	}
}
