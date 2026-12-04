package main

import (
	"context"
	"database/sql"
	"errors"
	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/diagnosisprep"
	"strconv"
	"strings"
)

func (b *urlPreparationRuntime) createWorkflow(ctx context.Context, l *urlLoadedProfile, e diagnosisprep.Execution, taskID string, current func() error) (*diagnosisflow.Controller, *sql.DB, error) {
	if e.Job.Input.WorkflowMode == "" {
		return nil, nil, nil
	}
	if b.product == nil || b.product.targets.policy.Workflow == nil || l.productTarget == nil {
		return nil, nil, errPreparation
	}
	pin, err := l.databasePin()
	if err != nil {
		return nil, nil, errPreparation
	}
	pool, err := urlOpenDatabase(ctx, b.config, pin)
	if err != nil {
		return nil, nil, errPreparation
	}
	limits := *b.product.targets.policy.Workflow
	limits.MaxPages = min(limits.MaxPages, max(1, int(l.profile.Budget.Requests/2)))
	excluded := append([]string{}, inputExcludedPaths(e.Job.Input)...)
	binding := diagnosisflow.Binding{TargetRef: l.productTarget.Target.ID, TargetRevision: l.productTarget.Target.Revision, JobID: e.Job.ID, TaskID: taskID, RunRef: "run-" + e.Job.ID, SourceDigest: e.Job.SourceDigest, InputDigest: workflowInputDigest(e.Job.Input), Owner: e.Principal, Mode: e.Job.Input.WorkflowMode, TargetURL: e.Job.Input.TargetURL, PathPrefixes: l.productTarget.Target.PathPrefixes, ReadonlyPrefixes: l.productTarget.Target.PathPrefixes, Methods: l.productTarget.Target.Methods, Excluded: excluded, ReversibleWrites: l.productTarget.ReversibleWrites && limits.AllowReversibleWrites && (e.Job.Input.WorkflowMode != diagnosisflow.Auto || l.productTarget.autoWritesAllowed()), Limits: limits, Current: current}
	flow, err := diagnosisflow.New(ctx, binding, diagnosisflow.Postgres{DB: pool})
	if err != nil {
		pool.Close()
		return nil, nil, errPreparation
	}
	b.product.flowMu.Lock()
	b.product.flows[e.Job.ID] = flow
	b.product.flowMu.Unlock()
	return flow, pool, nil
}
func workflowTerminal(stage diagnosisprep.State) string {
	switch stage {
	case diagnosisprep.Completed:
		return "completed"
	case diagnosisprep.Cancelled:
		return "stopped"
	case diagnosisprep.Unknown:
		return "unknown"
	default:
		return "failed"
	}
}
func (e productPreparationEndpoint) workflowControl(ctx context.Context, r diagnosisprep.Request) (*diagnosisflow.Snapshot, error) {
	request := r.Product
	bound, err := e.base.Call(ctx, diagnosisprep.Request{Version: diagnosisprep.Version, RequestID: r.RequestID, Principal: r.Principal, Command: diagnosisprep.Status, JobID: request.JobID})
	if err != nil || bound.Error != "" || bound.Job == nil || bound.Job.Input.WorkflowMode == "" || bound.Job.TaskID == "" {
		return nil, errors.New("workflow_not_started")
	}
	job := bound.Job
	e.product.flowMu.RLock()
	flow := e.product.flows[job.ID]
	e.product.flowMu.RUnlock()
	var snapshot diagnosisflow.Snapshot
	if flow != nil {
		if request.Operation == "workflow_status" {
			snapshot, err = flow.SnapshotWithDisplay(ctx)
		} else {
			if job.State != diagnosisprep.Running && job.State != diagnosisprep.Preparing {
				return nil, errors.New("workflow_closed")
			}
			snapshot, err = flow.Command(ctx, r.Principal, strings.TrimPrefix(request.Operation, "workflow_"), request.CommandKey, request.ExpectedRevision, request.SelectedIDs)
		}
	} else {
		if request.Operation != "workflow_status" {
			return nil, errors.New("workflow_closed")
		}
		pool, loadErr := e.closedRunDatabase(ctx, job)
		if loadErr != nil {
			return nil, loadErr
		}
		defer pool.Close()
		record, readErr := (diagnosisflow.Postgres{DB: pool}).Read(ctx, r.Principal, job.ID)
		err = readErr
		snapshot = diagnosisflow.Project(record.Snapshot)
		if err == nil {
			snapshot.Plan, snapshot.Activity, err = (diagnosisflow.Postgres{DB: pool}).Display(ctx, r.Principal, job.ID)
		}
	}
	if err != nil {
		return nil, err
	}
	if snapshot.JobID != job.ID || snapshot.TaskID != job.TaskID || snapshot.SourceDigest != job.SourceDigest || snapshot.Mode != job.Input.WorkflowMode {
		return nil, errPreparation
	}
	switch job.State {
	case diagnosisprep.Completed, diagnosisprep.Cancelled, diagnosisprep.Failed, diagnosisprep.Unknown:
		snapshot.Stage = workflowTerminal(job.State)
		snapshot.Paused = false
	}
	if _, err = strconv.ParseInt(snapshot.TaskID, 10, 64); err != nil {
		return nil, errPreparation
	}
	snapshot = diagnosisflow.Project(snapshot)
	return &snapshot, nil
}

// workflowEvents는 흐름 사건 이력 한 쪽을 준다(#1126 근본 해결). 회차 소유·결속은 workflowControl과 같은 Status 조회로
// 확인하고, 실행 중이면 그 회차 저장소 연결로, 끝난 회차면 실행 역할 연결을 새로 열어 원장만 읽는다. 읽기 전용이라 실행
// 권한을 되살리지 않고 대상 송신·모델 호출이 없다.
func (e productPreparationEndpoint) workflowEvents(ctx context.Context, r diagnosisprep.Request) (*diagnosisflow.EventPage, error) {
	bound, err := e.base.Call(ctx, diagnosisprep.Request{Version: diagnosisprep.Version, RequestID: r.RequestID, Principal: r.Principal, Command: diagnosisprep.Status, JobID: r.Product.JobID})
	if err != nil || bound.Error != "" || bound.Job == nil || bound.Job.Input.WorkflowMode == "" || bound.Job.TaskID == "" {
		return nil, errors.New("workflow_not_started")
	}
	job := bound.Job
	query := diagnosisflow.EventQuery{}
	if r.Product.Events != nil {
		query = *r.Product.Events
	}
	e.product.flowMu.RLock()
	flow := e.product.flows[job.ID]
	e.product.flowMu.RUnlock()
	var page diagnosisflow.EventPage
	if flow != nil {
		page, err = flow.Events(ctx, r.Principal, query)
	} else {
		pool, loadErr := e.closedRunDatabase(ctx, job)
		if loadErr != nil {
			return nil, loadErr
		}
		defer pool.Close()
		page, err = (diagnosisflow.Postgres{DB: pool}).ReadEvents(ctx, r.Principal, job.ID, query)
	}
	if err != nil {
		// 커서 오류는 그대로 알린다(화면이 처음부터 다시 읽는다). 저장소 오류 원문은 싣지 않는다.
		if errors.Is(err, diagnosisflow.ErrEventCursor) || errors.Is(err, diagnosisflow.ErrEventCursorBinding) {
			return nil, err
		}
		return nil, diagnosisflow.ErrUnavailable
	}
	// 저장된 기록의 결속을 회차와 다시 맞춘다(다른 회차 기록이 섞이지 않게).
	if page.JobID != job.ID || page.TaskID != job.TaskID || page.RunRef != "run-"+job.ID {
		return nil, errPreparation
	}
	// 흐름 기록 저장 실패로 끝난 회차는 마지막 사건이 저장되지 않았다(상태도 같이 저장되지 않아 원장과 기록은 어긋나지 않는다).
	if job.ReasonCode == "workflow_projection_failed" && page.HistoryState == diagnosisflow.HistoryComplete {
		page.HistoryState, page.HistoryReason = diagnosisflow.HistoryIncomplete, diagnosisflow.HistoryProjectionFailed
	}
	return &page, nil
}

// closedRunDatabase는 실행 중 Controller가 없는(끝났거나 서버가 다시 뜬) 회차의 저장 흐름을 읽으려고 그 회차 모델 설정의 실행
// 역할 연결을 연다. 읽기에만 쓴다(실행 권한을 되살리지 않는다).
func (e productPreparationEndpoint) closedRunDatabase(ctx context.Context, job *diagnosisprep.Job) (*sql.DB, error) {
	_, cfg, _, _, err := e.product.model(job.Input.ProfileID)
	if err != nil {
		return nil, errPreparation
	}
	raw, pin, err := urlReadPin(cfg.RuntimeDSNFile, 16<<10, false)
	clear(raw)
	if err != nil {
		return nil, errPreparation
	}
	pool, err := urlOpenDatabase(ctx, e.product.config, pin)
	if err != nil {
		return nil, errPreparation
	}
	return pool, nil
}
