package diagnosisprep

import (
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/diagnosisflow"
)

func workflowEventsRequest(q *diagnosisflow.EventQuery) Request {
	return Request{Version: Version, RequestID: "events", Principal: "ARTEX", Command: ProductControl,
		Product: &ProductRequest{Operation: "workflow_events", JobID: "prep-owned", Events: q}}
}

// workflow_events는 읽기 조건(커서·쪽 크기)만 싣고, 다른 명령은 그 칸을 싣지 못한다. 응답의 쪽은 요청한 회차의 것이고
// 계약 모양이어야 하며, 다른 명령의 응답에는 실리지 않는다.
func TestWorkflowEventsPrivateWireContract(t *testing.T) {
	cursor := "w1.l.0123456789abcdef.5"
	for _, q := range []*diagnosisflow.EventQuery{nil, {}, {Before: cursor, Limit: 20}, {After: cursor}} {
		if ValidateRequest(workflowEventsRequest(q)) != nil {
			t.Fatalf("올바른 조회를 거부: %+v", q)
		}
	}
	for _, q := range []*diagnosisflow.EventQuery{{Before: cursor, After: cursor}, {Before: "5"}, {Limit: diagnosisflow.MaxEventPageSize + 1}, {Limit: -1}} {
		if ValidateRequest(workflowEventsRequest(q)) == nil {
			t.Fatalf("잘못된 조회를 받음: %+v", q)
		}
	}
	smuggled := workflowEventsRequest(nil)
	smuggled.Product.Operation = "workflow_status"
	smuggled.Product.Events = &diagnosisflow.EventQuery{After: cursor}
	if ValidateRequest(smuggled) == nil {
		t.Fatal("다른 명령이 이력 조건을 실음")
	}
	commandKey := workflowEventsRequest(nil)
	commandKey.Product.CommandKey = "command-owned"
	if ValidateRequest(commandKey) == nil {
		t.Fatal("이력 조회가 명령 키를 실음")
	}
	page := diagnosisflow.EventPage{Format: diagnosisflow.EventPageFormat, JobID: "prep-owned", TaskID: "7", RunRef: "run-prep-owned",
		Events:      []diagnosisflow.LogEntry{{Event: diagnosisflow.Event{At: time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC), Kind: "created", Seq: 1}, Stage: "crawling", Revision: 1}},
		NewerCursor: "w1.l.0123456789abcdef.1", Total: 1, HistoryState: diagnosisflow.HistoryComplete}
	request := workflowEventsRequest(nil)
	respond := func(p ProductResponse) Response {
		return Response{Version: Version, RequestID: request.RequestID, Product: &p}
	}
	if ValidateResponse(request, respond(ProductResponse{WorkflowEvents: &page})) != nil {
		t.Fatal("올바른 쪽을 거부")
	}
	if ValidateResponse(request, respond(ProductResponse{Reason: "workflow_not_started"})) != nil {
		t.Fatal("사유 응답을 거부")
	}
	other := page
	other.JobID = "prep-other"
	tooBig := page
	tooBig.Events = []diagnosisflow.LogEntry{page.Events[0]}
	tooBig.Events[0].Path = "/" + strings.Repeat("p", 600)
	for name, response := range map[string]Response{
		"빈 응답":     respond(ProductResponse{}),
		"다른 회차":    respond(ProductResponse{WorkflowEvents: &other}),
		"사유와 같이":   respond(ProductResponse{WorkflowEvents: &page, Reason: "workflow_unavailable"}),
		"상태와 같이":   respond(ProductResponse{WorkflowEvents: &page, Workflow: &diagnosisflow.Snapshot{}}),
		"경로 상한 넘음": respond(ProductResponse{WorkflowEvents: &tooBig}),
	} {
		if ValidateResponse(request, response) == nil {
			t.Fatalf("%s: 잘못된 이력 응답을 받음", name)
		}
	}
	status := workflowEventsRequest(nil)
	status.Product.Operation = "workflow_status"
	if ValidateResponse(status, Response{Version: Version, RequestID: status.RequestID, Product: &ProductResponse{WorkflowEvents: &page}}) == nil {
		t.Fatal("상태 조회 응답에 이력 쪽이 실림")
	}
}
