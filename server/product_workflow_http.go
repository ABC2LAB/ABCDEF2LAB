package server

import (
	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/diagnosisprep"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// 제품 workflow 명령은 공개 task 실행 API로 우회하지 않고 인증된 IPC만 사용한다.
func productWorkflowHTTP(w http.ResponseWriter, r *http.Request, owner string, endpoint diagnosisprep.Endpoint) {
	if owner != "ARTEX" {
		writeJSON(w, 403, map[string]string{"error": "forbidden"})
		return
	}
	if r.URL.RawPath != "" || r.URL.ForceQuery || strings.ContainsAny(r.URL.Path, "%\\") {
		writeJSON(w, 400, map[string]string{"error": "invalid_workflow_request"})
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/product/workflows/"), "/")
	if len(parts) < 1 || len(parts) > 2 || !managementApprovalRef.MatchString(parts[0]) {
		writeJSON(w, 400, map[string]string{"error": "invalid_workflow_request"})
		return
	}
	request := &diagnosisprep.ProductRequest{Operation: "workflow_status", JobID: parts[0]}
	// 흐름 사건 이력(읽기 전용, 쪽 단위)만 쿼리를 받는다. 나머지 경로는 지금처럼 쿼리를 받지 않는다.
	if len(parts) == 2 && parts[1] == "events" {
		if r.Method != "GET" {
			writeJSON(w, 405, map[string]string{"error": "method_not_allowed"})
			return
		}
		query, ok := workflowEventsQuery(r.URL.RawQuery)
		if !ok {
			writeJSON(w, 400, map[string]string{"error": "invalid_workflow_events_query"})
			return
		}
		request.Operation = "workflow_events"
		request.Events = &query
		callProductControl(w, r, owner, endpoint, request)
		return
	}
	if r.URL.RawQuery != "" {
		writeJSON(w, 400, map[string]string{"error": "invalid_workflow_request"})
		return
	}
	if len(parts) == 1 {
		if r.Method != "GET" {
			writeJSON(w, 405, map[string]string{"error": "method_not_allowed"})
			return
		}
	} else {
		if r.Method != "POST" || parts[1] != "selection" && parts[1] != "pause" && parts[1] != "resume" {
			writeJSON(w, 405, map[string]string{"error": "method_not_allowed"})
			return
		}
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		raw, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, 8192))
		var body struct {
			Version          string   `json:"version"`
			ExpectedRevision uint64   `json:"expected_revision"`
			SelectedIDs      []string `json:"selected_ids,omitempty"`
		}
		key := r.Header.Get("Idempotency-Key")
		if err != nil || media != "application/json" || readErr != nil || strictJSON(raw, &body) != nil || body.Version != "abc2lab.workbench-flow/v1" || body.ExpectedRevision == 0 || len(r.Header.Values("Idempotency-Key")) != 1 || !managementApprovalRef.MatchString(key) || len(body.SelectedIDs) > 64 || parts[1] != "selection" && len(body.SelectedIDs) != 0 {
			writeJSON(w, 400, map[string]string{"error": "invalid_workflow_request"})
			return
		}
		request.Operation = "workflow_" + parts[1]
		request.CommandKey = key
		request.ExpectedRevision = body.ExpectedRevision
		request.SelectedIDs = body.SelectedIDs
	}
	callProductControl(w, r, owner, endpoint, request)
}

// workflowEventsQuery는 사건 이력 쿼리를 엄격히 읽는다: before·after·limit만, 각각 한 번, 커서는 서버가 준 모양, limit은
// 1부터 쪽 상한까지, before와 after는 같이 못 쓴다.
func workflowEventsQuery(raw string) (diagnosisflow.EventQuery, bool) {
	var q diagnosisflow.EventQuery
	values, err := url.ParseQuery(raw)
	if err != nil {
		return q, false
	}
	for key, list := range values {
		if len(list) != 1 {
			return q, false
		}
		switch key {
		case "before":
			q.Before = list[0]
		case "after":
			q.After = list[0]
		case "limit":
			n, err := strconv.Atoi(list[0])
			if err != nil || n < 1 || strconv.Itoa(n) != list[0] {
				return q, false
			}
			q.Limit = n
		default:
			return q, false
		}
	}
	if (values.Has("before") && q.Before == "") || (values.Has("after") && q.After == "") {
		return q, false
	}
	return q, diagnosisflow.ValidEventQuery(q)
}
