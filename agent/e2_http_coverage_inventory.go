package agent

import (
	"context"
	"errors"

	"github.com/Autumn-27/artex/db"
)

// E2HTTPCoverageInventory는 그 밖 유형 목표 확인 직전에 흐름 모드의 고른 탐색 끝점을 작업 endpoint 자산으로 올리고, 모두
// 올렸는지 돌려준다(작업 68). 확인의 분모가 Worker가 직접 올린 자산만으로 줄어 목표가 거짓으로 닫히지 않게 하려는 것이다.
type E2HTTPCoverageInventory func() (complete bool)

type e2HTTPCoverageInventoryKey struct{}

// WithE2HTTPCoverageInventory는 진단 Planner 문맥에 분모 채우기 함수를 싣는다. 흐름 모드 실행만 싣는다.
func WithE2HTTPCoverageInventory(ctx context.Context, ensure E2HTTPCoverageInventory) context.Context {
	return context.WithValue(ctx, e2HTTPCoverageInventoryKey{}, ensure)
}

// E2HTTPCoverageInventoryFrom은 진단 Planner 문맥의 분모 채우기 함수다. 없으면 nil이다(그때 확인은 지금 자산만 본다).
func E2HTTPCoverageInventoryFrom(ctx context.Context) E2HTTPCoverageInventory {
	ensure, _ := ctx.Value(e2HTTPCoverageInventoryKey{}).(E2HTTPCoverageInventory)
	return ensure
}

// errCoverageInventoryIncomplete는 고른 탐색 끝점 가운데 아직 작업 자산으로 올리지 못한 것이 있다는 뜻이다.
var errCoverageInventoryIncomplete = errors.New("coverage_inventory_incomplete")

// inventoryCoverageStore는 목표 확인이 분모를 읽기 직전에 분모를 채운다. 다 채우지 못하면 분모를 읽지 못한 것으로 본다:
// 빠진 끝점을 모른 채 받으면 목표가 거짓으로 닫힌다. 계획은 막지 않는다(끝점 하나가 계속 실패해도 진단은 이어지고, 같은
// 거절이 이어지면 §5대로 미결로 닫힌다). record_coverage의 자산 확인에는 쓰지 않는다.
type inventoryCoverageStore struct {
	coverageStore
	ensure E2HTTPCoverageInventory
}

func (s inventoryCoverageStore) TaskEndpointAssets(taskID int64, limit int) ([]db.EndpointAsset, bool, error) {
	if !s.ensure() {
		return nil, false, errCoverageInventoryIncomplete
	}
	return s.coverageStore.TaskEndpointAssets(taskID, limit)
}

// withCoverageInventory는 목표 확인용 저장소다. 저장소나 채우기 함수가 없으면 그대로 돌려준다.
func withCoverageInventory(store coverageStore, ensure E2HTTPCoverageInventory) coverageStore {
	if store == nil || ensure == nil {
		return store
	}
	return inventoryCoverageStore{coverageStore: store, ensure: ensure}
}
