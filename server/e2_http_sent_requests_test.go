package server

import (
	"context"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
)

// 계획 문맥의 전송 요청 목록(작업 54): 보낸 시도의 메서드와 질의 뺀 경로, 상태, 귀속 계정 판·URL digest(D11)를 넘기고, 보내지 않았거나 비교용 경로가
// 없는(보호 값 검사 탈락 등) 송신도 빈 경로로 센다. 보내지 않은 관찰은 뺀다. 다른 task·기록을 잃은 실행은 읽지 못함이다.
func TestE2HTTPRuntimeSentRequests(t *testing.T) {
	runtime, task := e2HTTPRuntimeFixture(t, nil)
	if err := runtime.AdmitTask(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	read := runtime.sentRequests(task.ID)
	if got, ok := read(); !ok || len(got) != 0 {
		t.Fatalf("empty run: %v %v", got, ok)
	}
	sent := e2proxy.HTTPObservation{Method: "GET", ForwardAttempted: true, RequestComparePath: "/api/items/7", StatusCode: 422,
		RequestAccountRef: "acct-a", RequestURLDigest: "url-items-7"}
	notSent := e2proxy.HTTPObservation{Method: "POST", ForwardAttempted: false, RequestComparePath: "/api/items"}
	noPath := e2proxy.HTTPObservation{Method: "PUT", ForwardAttempted: true}
	runtime.task.mu.Lock()
	runtime.task.results = goalEvidenceResults([]e2proxy.HTTPObservation{sent, notSent}, []e2proxy.HTTPObservation{noPath})
	runtime.task.mu.Unlock()
	got, ok := read()
	if !ok || len(got) != 2 || got[0] != (agent.E2HTTPSentRequest{Method: "GET", Path: "/api/items/7", Status: 422, Account: "acct-a"}) ||
		got[1] != (agent.E2HTTPSentRequest{Method: "PUT"}) {
		t.Fatalf("sent requests: %+v %v", got, ok)
	}
	if _, ok := runtime.sentRequests("8")(); ok {
		t.Fatal("다른 task 기록을 읽음")
	}
	planning, err := runtime.PreparePlanning(context.Background(), task)
	if err != nil {
		t.Fatal(err)
	}
	if hook := agent.E2HTTPSentRequestsFrom(planning); hook == nil {
		t.Fatal("계획 문맥에 전송 요청 목록이 없음")
	} else if got, ok := hook(); !ok || len(got) != 2 {
		t.Fatalf("계획 문맥 전송 요청: %+v %v", got, ok)
	}
	// 보낸 의도(E② 호출 기록의 intent)를 같이 넘긴다(작업 84 3바퀴 tried 출처).
	runtime.task.mu.Lock()
	runtime.task.results = []e2runner.TrustedResult{{Call: e2proxy.CallResult{IntentID: 41, Observations: []e2proxy.HTTPObservation{sent}}}}
	runtime.task.mu.Unlock()
	if got, ok := read(); !ok || len(got) != 1 || got[0].IntentID != 41 {
		t.Fatalf("intent not carried: %+v %v", got, ok)
	}
	runtime.task.mu.Lock()
	runtime.task.resultsFailed = true
	runtime.task.mu.Unlock()
	if _, ok := read(); ok {
		t.Fatal("기록을 잃은 실행에서 읽음")
	}
}
