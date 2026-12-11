package server

import (
	"context"
	"errors"
	"log"
	"net"
	"net/url"
	"sync"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisflow"
)

// workflowEndpointAssetStore는 탐색 끝점을 작업의 endpoint 자산으로 올리는 데 쓰는 자산 저장소 몫이다(시험은 가짜로 갈음한다).
type workflowEndpointAssetStore interface {
	UpsertEndpoint(db.UpsertEndpointReq) (int64, error)
	AddAutoScope(taskID int64, assetType, domain, rawURL, ip string) error
}

// workflowAssetSet은 작업 하나에서 자산으로 올린 고른 끝점 ID다. 같은 끝점을 계획 라운드마다 다시 쓰지 않으려는 것이다.
type workflowAssetSet struct {
	mu   sync.Mutex
	done map[string]bool
}

// registerWorkflowEndpoints는 탐색이 찾아 고른 끝점을 작업의 endpoint 자산으로 올린다(작업 68). 그 밖 유형 목표 확인
// (agent coverageGoalCheck)은 작업 범위의 endpoint 자산만 분모로 본다. 그 자산이 Worker가 직접 올린 것뿐이면 탐색이 찾아
// 모델에게 준 끝점이 시험 기록 없이 남아도 목표가 닫힌다. 그래서 계획 라운드마다 새로 고른 끝점을 올린다.
//
// Worker의 insert_assets와 같은 등록(같은 URL·메서드면 한 자산으로 합침)과 범위 추가(AddAutoScope)를 쓴다. 출처 기록은
// 자산 트리거가 만드는 일반 연결 그대로 둔다: Worker가 먼저 올린 자산의 출처(agent)를 덮어쓰지 않으려는 것이다. IP 주소
// 대상은 범위가 자산 IP로 맞춰지므로(contextCoverageCTE) 주소를 IP 칸에도 넣는다. 실패한 끝점은 표시하지 않아 다음 라운드에
// 다시 올린다. 모두 올렸으면 참이다: 그 밖 유형 목표 확인은 거짓이면 확인하지 못한 거절로 남긴다(계획은 막지 않는다).
// 요청은 보내지 않는다(E② 판정과 무관).
func (r *E2HTTPRuntime) registerWorkflowEndpoints(taskID string, taskNum int64, store workflowEndpointAssetStore, endpoints []diagnosisflow.CoverageEndpoint) bool {
	if len(endpoints) == 0 {
		return true
	}
	if r == nil || store == nil || taskNum <= 0 {
		return false
	}
	value, _ := r.workflowAssets.LoadOrStore(taskID, &workflowAssetSet{done: map[string]bool{}})
	set := value.(*workflowAssetSet)
	set.mu.Lock()
	defer set.mu.Unlock()
	failed := 0
	var lastErr error
	for _, ep := range endpoints {
		if set.done[ep.ID] {
			continue
		}
		ip := ""
		if u, err := url.Parse(ep.URL); err == nil && net.ParseIP(u.Hostname()) != nil {
			ip = u.Hostname()
		}
		id, err := store.UpsertEndpoint(db.UpsertEndpointReq{URL: ep.URL, Method: ep.Method, Params: workflowEndpointParams(ep), IP: ip, TaskID: taskNum})
		if err == nil && id <= 0 {
			err = errors.New("endpoint asset id missing")
		}
		if err == nil {
			err = store.AddAutoScope(taskNum, "endpoint", "", ep.URL, ip)
		}
		if err != nil {
			failed++
			lastErr = err
			continue
		}
		set.done[ep.ID] = true
	}
	if failed > 0 {
		// 대상 경로가 오류 글에 들어갈 수 있어 유형만 남긴다.
		log.Printf("[coverage] 작업 %s 탐색 끝점 %d개를 시험 범위 자산으로 올리지 못했다(다음 계획 라운드·목표 확인 때 다시 시도) 오류 유형=%T", taskID, failed, lastErr)
	}
	return failed == 0
}

// workflowEndpointParams는 탐색이 본 요청 모양(이름만)을 자산 파라미터로 옮긴다. 값은 없다. 경로 틀 자산은 값 조각 이름을
// path 위치로 싣는다(작업 74: 시험 범위 기록이 그 자산을 입력 있는 표면으로 본다).
func workflowEndpointParams(ep diagnosisflow.CoverageEndpoint) []map[string]any {
	var params []map[string]any
	for _, name := range ep.PathParams {
		params = append(params, map[string]any{"location": "path", "name": name})
	}
	for _, name := range ep.QueryKeys {
		params = append(params, map[string]any{"location": "query", "name": name})
	}
	for _, name := range ep.BodyKeys {
		params = append(params, map[string]any{"location": "body", "name": name})
	}
	return params
}

// registerWorkflowCoverageAssets는 흐름 모드 실행의 계획 라운드 직전에 고른 끝점을 작업 자산으로 올린다. 고른 끝점 데이터를
// Planner 입력에 붙이는 곳과 같은 곳이다. 준비 단계의 첫 계획은 탐색·범위 선택 전이라 올릴 끝점이 없어 부르지 않는다. 흐름이
// 없으면 할 일이 없어 참이다. 고른 끝점이 있는데 자산 저장소가 없으면 거짓이다(목표 확인이 확인하지 못한 거절로 남김).
func (e *Engine) registerWorkflowCoverageAssets(taskID string, taskNum int64) bool {
	if e == nil || e.e2HTTP == nil || e.e2HTTP.options.Workflow == nil {
		return true
	}
	endpoints := e.e2HTTP.options.Workflow.CoverageEndpoints()
	if e.m == nil || e.m.assets == nil {
		return len(endpoints) == 0
	}
	return e.e2HTTP.registerWorkflowEndpoints(taskID, taskNum, e.m.assets, endpoints)
}

// workflowPlanContext는 흐름 모드 계획 라운드의 문맥이다(작업 68). 고른 탐색 끝점을 이번 라운드 Planner가 볼 수 있게 작업
// 자산으로 미리 올리고, 그 밖 유형 목표 확인이 확인 직전에 다시 올려 보는 함수를 싣는다. 올리기가 실패해도 계획은 한다:
// 끝점 하나가 계속 실패하면 진단 전체가 멈추기 때문이다. 대신 확인이 다 올리지 못한 것을 확인하지 못한 거절로 남긴다
// (agent inventoryCoverageStore). 흐름이 없으면 문맥을 그대로 돌려준다.
func (e *Engine) workflowPlanContext(ctx context.Context, taskID string, taskNum int64) context.Context {
	if e == nil || e.e2HTTP == nil || e.e2HTTP.options.Workflow == nil {
		return ctx
	}
	e.registerWorkflowCoverageAssets(taskID, taskNum)
	return agent.WithE2HTTPCoverageInventory(ctx, func() bool { return e.registerWorkflowCoverageAssets(taskID, taskNum) })
}
