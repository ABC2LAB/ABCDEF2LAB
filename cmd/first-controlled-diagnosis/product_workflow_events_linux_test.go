//go:build linux

package main

import (
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2proxy"
)

// 흐름 사건 이력(S11): 설치 GRANT 그대로의 product_runtime이 원장에 쓰고, 준비 서비스 IPC(workflow_events)로 그 역할 연결에서
// 쪽을 읽는다. product_api는 원장을 읽지도 쓰지도 못하고, product_runtime은 원장 줄을 고치거나 지우지 못한다. 조회는 대상
// 송신·모델 호출이 없다(Controller의 Before·모델 경로를 부르지 않음).
func TestWorkflowEventsInstalledRuntimeRole(t *testing.T) {
	roles := newProductRoleDB(t, "workflow_events")
	ctx := t.Context()
	row, err := roles.installer.CreateTask("synthetic workflow events", "stored flow events only", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	task := strconv.FormatInt(row.ID, 10)
	job := diagnosisprep.Job{ID: "fixture-workflow-events", TaskID: task, State: diagnosisprep.Running, SourceDigest: strings.Repeat("a", 64),
		Input: diagnosisprep.Input{TargetURL: "https://owned.test/read", ProfileID: "local", WorkflowMode: diagnosisflow.Auto}}
	binding := diagnosisflow.Binding{JobID: job.ID, TaskID: task, RunRef: "run-" + job.ID, SourceDigest: job.SourceDigest, Owner: "ARTEX",
		Mode: diagnosisflow.Auto, TargetURL: "https://owned.test/read", PathPrefixes: []string{"/read"}, ReadonlyPrefixes: []string{"/read"},
		Methods: []string{"GET"}, Limits: diagnosisflow.Limits{Format: diagnosisflow.Version, MaxPages: 2, MaxEndpoints: 32, MaxResponseBytes: 4096},
		Current: func() error { return nil }}
	roles.trace.setStep("흐름 원장 쓰기(runtime)")
	flow, err := diagnosisflow.New(ctx, binding, diagnosisflow.Postgres{DB: roles.runtime})
	if err != nil {
		t.Fatal("product_runtime으로 흐름 시작", err)
	}
	const sent = 40
	for i := range sent {
		if err = flow.After(ctx, e2proxy.RequestView{Method: "GET", URL: "https://owned.test/read/item"}, e2proxy.Receipt{AttemptID: fmt.Sprintf("attempt-%02d", i), CallRef: "call-owned",
			Decision: "allowed", ForwardAttempted: true, RequestWritten: true, ResponseReceived: true, ResponseComplete: true, StatusCode: 200}); err != nil {
			t.Fatal("product_runtime 원장 쓰기", err)
		}
	}
	if s, _ := flow.Snapshot(); s.LogSeq != sent+1 || len(s.Events) != 32 {
		t.Fatalf("원장 순번 %d, 미리보기 %d줄", s.LogSeq, len(s.Events))
	}
	roles.trace.setStep("흐름 사건 이력 조회(runtime IPC)")
	base := &policySourceBase{job: &job}
	endpoint := productPreparationEndpoint{base: base, product: &productRuntime{flows: map[string]*diagnosisflow.Controller{job.ID: flow}}}
	request := diagnosisprep.Request{Version: diagnosisprep.Version, RequestID: "workflow-events", Principal: "ARTEX", Command: diagnosisprep.ProductControl,
		Product: &diagnosisprep.ProductRequest{Operation: "workflow_events", JobID: job.ID, Events: &diagnosisflow.EventQuery{Limit: 25}}}
	seen := map[uint64]int{}
	for {
		response, err := endpoint.Call(ctx, request)
		if err != nil || diagnosisprep.ValidateResponse(request, response) != nil || response.Product.Reason != "" || response.Product.WorkflowEvents == nil {
			t.Fatalf("이력 IPC 실패: %v %+v", err, response.Product)
		}
		page := response.Product.WorkflowEvents
		if page.HistoryState != diagnosisflow.HistoryComplete || page.Total != sent+1 {
			t.Fatalf("이력 상태 %s, 전체 %d", page.HistoryState, page.Total)
		}
		for _, e := range page.Events {
			seen[e.Seq]++
		}
		if !page.HasOlder {
			break
		}
		request.Product.Events = &diagnosisflow.EventQuery{Before: page.OlderCursor, Limit: 25}
	}
	for seq := uint64(1); seq <= sent+1; seq++ {
		if seen[seq] != 1 {
			t.Fatalf("순번 %d가 %d번", seq, seen[seq])
		}
	}
	// 회차가 결과 불명이 아니라 흐름 저장 실패로 끝났으면 완전 이력이라고 하지 않는다.
	failed := job
	failed.State, failed.ReasonCode = diagnosisprep.Failed, "workflow_projection_failed"
	base.job = &failed
	request.Product.Events = nil
	response, err := endpoint.Call(ctx, request)
	if err != nil || response.Product.WorkflowEvents == nil || response.Product.WorkflowEvents.HistoryState != diagnosisflow.HistoryIncomplete ||
		response.Product.WorkflowEvents.HistoryReason != diagnosisflow.HistoryProjectionFailed {
		t.Fatalf("저장 실패로 끝난 회차: %+v %v", response.Product, err)
	}
	// 회차 상태가 다른 작업(task)에 묶여 있으면 저장된 원장의 결속과 달라 내주지 않는다(다른 회차 기록이 섞이지 않게).
	other := job
	other.TaskID = strconv.FormatInt(row.ID+1000, 10)
	base.job = &other
	if response, err = endpoint.Call(ctx, request); err != nil || response.Product.WorkflowEvents != nil || response.Product.Reason == "" {
		t.Fatalf("결속이 다른 회차에 원장을 내줌: %+v %v", response.Product, err)
	}
	roles.trace.setStep("원장 권한 반례")
	for role, statements := range map[string][]string{
		"product_api": {
			`SELECT count(*) FROM diagnosis_workflow_log_entries`,
			`INSERT INTO diagnosis_workflow_log_entries(job_id,seq,owner_ref,task_id,run_ref,revision,format,at,kind,stage) VALUES('` + job.ID + `',999,'ARTEX',` + task + `,'run-x',1,'` + diagnosisflow.LogFormat + `',now(),'forged','crawling')`,
		},
		"product_runtime": {
			`UPDATE diagnosis_workflow_log_entries SET path='/forged' WHERE job_id='` + job.ID + `'`,
			`DELETE FROM diagnosis_workflow_log_entries WHERE job_id='` + job.ID + `'`,
			`TRUNCATE diagnosis_workflow_log_entries`,
		},
	} {
		pool := roles.api
		if role == "product_runtime" {
			pool = roles.runtime
		}
		for _, q := range statements {
			if _, err := pool.ExecContext(ctx, q); err == nil || !strings.Contains(err.Error(), "permission denied") {
				t.Fatalf("%s가 원장에 허용되지 않은 일을 함: %s (%v)", role, q, err)
			}
		}
	}
	var count int
	if err = roles.installer.QueryRowContext(ctx, `SELECT count(*) FROM diagnosis_workflow_log_entries WHERE job_id=$1`, job.ID).Scan(&count); err != nil || count != sent+1 {
		t.Fatalf("반례 뒤 원장 %d줄", count)
	}
	t.Logf("product_runtime 원장 %d줄 저장·IPC 조회 %d줄, product_api 조회·쓰기 거부, product_runtime 수정·삭제 거부", count, len(seen))
}
