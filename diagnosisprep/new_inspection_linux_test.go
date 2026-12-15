//go:build linux

package diagnosisprep

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
)

// newInspectionBackend는 새 점검 준비(이전 점검 자격 정리)를 세는 backend다.
type newInspectionBackend struct {
	*fakeBackend
	prepared      atomic.Int64
	inspectBefore atomic.Int64
	fail          atomic.Bool
}

func (b *newInspectionBackend) PrepareNewInspection(_ context.Context, principal string, input Input) error {
	b.prepared.Add(1)
	b.inspectBefore.Store(b.inspectCalls.Load())
	if principal != "owner" || input.TargetURL != "https://example.test/read" {
		return errors.New("unexpected new inspection input")
	}
	if b.fail.Load() {
		return errors.New("journal unavailable")
	}
	return nil
}

// 새 점검을 만들 때(Create) Inspect가 결속을 고르기 전에 한 번 준비를 부른다(사용자 결정 2026-12-15: 새 점검은 이전 점검의
// 시험 계정 자격을 쓰지 않음). 같은 키의 재요청 · 검증 · 시작은 다시 부르지 않는다. 준비가 실패하면 점검을 만들지 않는다.
func TestCreatePreparesNewInspectionBeforeInspect(t *testing.T) {
	b := &newInspectionBackend{fakeBackend: &fakeBackend{inspection: fixtureInspection()}}
	s, err := New(context.Background(), privateDir(t), b)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Shutdown(context.Background()) })
	job := create(t, s, "first")
	if b.prepared.Load() != 1 || b.inspectBefore.Load() != 0 || b.inspectCalls.Load() == 0 {
		t.Fatalf("prepare %d inspectBefore %d inspect %d", b.prepared.Load(), b.inspectBefore.Load(), b.inspectCalls.Load())
	}
	if again := create(t, s, "first"); again.ID != job.ID || b.prepared.Load() != 1 {
		t.Fatalf("idempotent create prepared again: %d", b.prepared.Load())
	}
	if res := start(t, s, job, "first-start"); res.Error != "" {
		t.Fatalf("start: %#v", res)
	}
	if b.prepared.Load() != 1 {
		t.Fatalf("start prepared a new inspection: %d", b.prepared.Load())
	}
	b.fail.Store(true)
	inspected := b.inspectCalls.Load()
	r := request(Create)
	r.IdempotencyKey = "second"
	r.Input = &Input{TargetURL: "https://example.test/read", ProfileID: "local"}
	if res := call(t, s, r); res.Error != "unavailable" || res.Job != nil {
		t.Fatalf("create after failed prepare: %#v", res)
	}
	if b.inspectCalls.Load() != inspected {
		t.Fatal("inspect ran after a failed new inspection prepare")
	}
	b.fail.Store(false)
	if second := create(t, s, "second"); second.ID == job.ID || b.prepared.Load() != 3 {
		t.Fatalf("retry after failure: %+v prepared %d", second, b.prepared.Load())
	}
}
