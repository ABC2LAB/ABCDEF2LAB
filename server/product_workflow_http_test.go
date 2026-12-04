package server

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/diagnosisprep"
)

func TestWorkflowHTTPBindsOperatorCommandAndRejectsMalformedInput(t *testing.T) {
	p := &productControlRecorder{}
	invoke := func(method, path, body, key, owner string) int {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if key != "" {
			r.Header.Set("Idempotency-Key", key)
		}
		w := httptest.NewRecorder()
		productWorkflowHTTP(w, r, owner, p)
		return w.Code
	}
	body := `{"version":"abc2lab.workbench-flow/v1","expected_revision":9,"selected_ids":["endpoint-owned"]}`
	if invoke("POST", "/api/product/workflows/prep-owned/selection", body, "command-owned", "ARTEX") != 200 || len(p.requests) != 1 {
		t.Fatal("valid operator selection did not reach private IPC")
	}
	r := p.requests[0]
	if r.Principal != "ARTEX" || r.Product.JobID != "prep-owned" || r.Product.ExpectedRevision != 9 || r.Product.CommandKey != "command-owned" || r.Product.SelectedIDs[0] != "endpoint-owned" {
		t.Fatal("selection binding lost")
	}
	for _, tc := range []struct{ method, path, body, key, owner string }{
		{"POST", "/api/product/workflows/prep-owned/selection", body, "command-owned", "viewer"},
		{"POST", "/api/product/workflows/prep-owned/selection", body, "", "ARTEX"},
		{"POST", "/api/product/workflows/prep-owned/pause", body, "command-owned", "ARTEX"},
		{"GET", "/api/product/workflows/prep-owned?task=other", "", "", "ARTEX"},
		{"POST", "/api/product/workflows/prep-owned/resume", strings.Replace(body, `"expected_revision":9`, `"expected_revision":0`, 1), "command-owned", "ARTEX"},
		{"POST", "/api/product/workflows/prep-owned/selection", strings.TrimSuffix(body, "}") + `,"origin":"https://other.example"}`, "command-owned", "ARTEX"},
	} {
		before := len(p.requests)
		if invoke(tc.method, tc.path, tc.body, tc.key, tc.owner) < 400 || len(p.requests) != before {
			t.Fatal("malformed or unauthorized command reached IPC", tc.path)
		}
	}
}

// workflowEventsRecorder는 준비 서비스가 흐름 사건 이력 한 쪽을 돌려주는 것처럼 답한다.
type workflowEventsRecorder struct {
	requests []diagnosisprep.Request
	page     *diagnosisflow.EventPage
}

func (p *workflowEventsRecorder) Call(_ context.Context, r diagnosisprep.Request) (diagnosisprep.Response, error) {
	p.requests = append(p.requests, r)
	return diagnosisprep.Response{Version: diagnosisprep.Version, RequestID: r.RequestID, Product: &diagnosisprep.ProductResponse{WorkflowEvents: p.page}}, nil
}

// 흐름 사건 이력은 읽기(GET)만, 서버가 준 커서·쪽 크기만 받아 준비 서비스로 넘긴다. 다른 쿼리 이름·겹친 값·모양이 틀린
// 커서·before와 after 같이는 IPC에 닿지 않는다. 다른 회차의 쪽이 돌아오면 내보내지 않는다.
func TestWorkflowEventsHTTPPassesOnlyBoundedReadQuery(t *testing.T) {
	cursor := "w1.l.0123456789abcdef.5"
	page := &diagnosisflow.EventPage{Format: diagnosisflow.EventPageFormat, JobID: "prep-owned", TaskID: "7", RunRef: "run-prep-owned",
		Events:      []diagnosisflow.LogEntry{{Event: diagnosisflow.Event{At: time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC), Kind: "created", Seq: 1}, Stage: "crawling", Revision: 1}},
		NewerCursor: "w1.l.0123456789abcdef.1", Total: 1, HistoryState: diagnosisflow.HistoryComplete}
	p := &workflowEventsRecorder{page: page}
	invoke := func(method, path, owner string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		productWorkflowHTTP(w, httptest.NewRequest(method, path, nil), owner, p)
		return w
	}
	for _, tc := range []struct {
		path string
		want diagnosisflow.EventQuery
	}{
		{"/api/product/workflows/prep-owned/events", diagnosisflow.EventQuery{}},
		{"/api/product/workflows/prep-owned/events?before=" + cursor + "&limit=20", diagnosisflow.EventQuery{Before: cursor, Limit: 20}},
		{"/api/product/workflows/prep-owned/events?after=" + cursor, diagnosisflow.EventQuery{After: cursor}},
	} {
		before := len(p.requests)
		w := invoke("GET", tc.path, "ARTEX")
		if w.Code != 200 || len(p.requests) != before+1 || !strings.Contains(w.Body.String(), `"workflow_events"`) {
			t.Fatal("이력 조회가 준비 서비스에 닿지 않음", tc.path, w.Code, w.Body.String())
		}
		r := p.requests[before]
		if r.Principal != "ARTEX" || r.Product.Operation != "workflow_events" || r.Product.JobID != "prep-owned" || r.Product.Events == nil || *r.Product.Events != tc.want {
			t.Fatalf("조회 조건이 바뀜: %+v", r.Product)
		}
	}
	for _, tc := range []struct{ method, path, owner string }{
		{"GET", "/api/product/workflows/prep-owned/events", "viewer"},
		{"POST", "/api/product/workflows/prep-owned/events", "ARTEX"},
		{"GET", "/api/product/workflows/prep-owned/events?task=9", "ARTEX"},
		{"GET", "/api/product/workflows/prep-owned/events?before=" + cursor + "&after=" + cursor, "ARTEX"},
		{"GET", "/api/product/workflows/prep-owned/events?before=" + cursor + "&before=" + cursor, "ARTEX"},
		{"GET", "/api/product/workflows/prep-owned/events?before=5", "ARTEX"},
		{"GET", "/api/product/workflows/prep-owned/events?after=", "ARTEX"},
		{"GET", "/api/product/workflows/prep-owned/events?limit=0", "ARTEX"},
		{"GET", "/api/product/workflows/prep-owned/events?limit=101", "ARTEX"},
		{"GET", "/api/product/workflows/prep-owned/events?limit=020", "ARTEX"},
		{"GET", "/api/product/workflows/prep-owned/selection?before=" + cursor, "ARTEX"},
	} {
		before := len(p.requests)
		if w := invoke(tc.method, tc.path, tc.owner); w.Code < 400 || len(p.requests) != before {
			t.Fatal("잘못된 이력 조회가 준비 서비스에 닿음", tc.method, tc.path, w.Code)
		}
	}
	other := *page
	other.JobID = "prep-other"
	p.page = &other
	if w := invoke("GET", "/api/product/workflows/prep-owned/events", "ARTEX"); w.Code != 503 || strings.Contains(w.Body.String(), "prep-other") {
		t.Fatal("다른 회차의 쪽을 내보냄", w.Code, w.Body.String())
	}
}
