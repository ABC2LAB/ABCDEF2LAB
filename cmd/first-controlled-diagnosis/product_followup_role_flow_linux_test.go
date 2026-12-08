//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/followup"
	"github.com/Autumn-27/artex/oracle"
	"github.com/Autumn-27/artex/server"
	"golang.org/x/crypto/bcrypt"
)

// productRoleFlowEndpoint는 준비 서비스 쪽(product_runtime) 후속 단계를 실제 runtime pool로 실행하는 가짜
// 준비 서비스다. 대상 송신·Host 봉인은 없고, 준비 서비스가 같은 단계에서 부르는 DB 함수만 같은 역할로 부른다.
type productRoleFlowEndpoint struct {
	t        *testing.T
	roles    *productRoleDB
	job      diagnosisprep.Job
	reader   productPreparationEndpoint
	mu       sync.Mutex
	problems []string
}

func (e *productRoleFlowEndpoint) note(format string, args ...any) {
	e.mu.Lock()
	e.problems = append(e.problems, fmt.Sprintf(format, args...))
	e.mu.Unlock()
}

func productRoleHex() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (e *productRoleFlowEndpoint) Call(ctx context.Context, r diagnosisprep.Request) (diagnosisprep.Response, error) {
	if r.Command == diagnosisprep.AuthorizeTask {
		return productReportTestAuthority{job: e.job}.Call(ctx, r)
	}
	if r.Command != diagnosisprep.ProductControl || r.Product == nil {
		return diagnosisprep.Response{}, diagnosisprep.ErrProtocol
	}
	reply := func(reason string) (diagnosisprep.Response, error) {
		return diagnosisprep.Response{Version: r.Version, RequestID: r.RequestID, Product: &diagnosisprep.ProductResponse{Reason: reason}}, nil
	}
	store := &db.DB{DB: e.roles.runtime}
	switch r.Product.Operation {
	case "followup_sources":
		sources, err := e.reader.followupSourcesWithPool(ctx, r, e.roles.runtime)
		if err != nil {
			e.note("followup_sources(runtime): %v", err)
			return diagnosisprep.Response{}, err
		}
		return diagnosisprep.Response{Version: r.Version, RequestID: r.RequestID,
			Product: &diagnosisprep.ProductResponse{FollowupSources: sources}}, nil
	case "followup_plan":
		id, _ := strconv.ParseInt(r.Product.JobID, 10, 64)
		request, err := store.RemediationFollowupRequestByID(ctx, id)
		if err != nil {
			e.note("plan: 요청 읽기(runtime): %v", err)
			return diagnosisprep.Response{}, err
		}
		e.readOriginals(ctx, "plan", request)
		plan := db.FollowupPlan{Digest: productRoleHex(), ScopeDigest: productRoleHex(),
			MaxRequests: len(request.Items) * followup.MaxRequestsPerItem, RequestTimeoutMS: 10000, ExpiresAt: time.Now().UTC().Add(10 * time.Minute)}
		if err := store.PlanRemediationFollowup(ctx, id, plan); err != nil {
			e.note("plan: 계획 저장(runtime): %v", err)
			return diagnosisprep.Response{}, err
		}
		return reply("planned")
	case "followup_execute", "followup_cancel":
		id, _ := strconv.ParseInt(r.Product.JobID, 10, 64)
		request, err := store.RemediationFollowupRequestByID(ctx, id)
		if err != nil || request.Plan == nil || request.Plan.Digest != r.Product.CommandKey {
			e.note("%s: 요청 읽기(runtime): %v", r.Product.Operation, err)
			return diagnosisprep.Response{}, diagnosisprep.ErrProtocol
		}
		if r.Product.Operation == "followup_cancel" {
			return reply("cancelled")
		}
		return reply("scheduled")
	}
	return diagnosisprep.Response{}, diagnosisprep.ErrProtocol
}

// readOriginals는 prepareProductFollowup이 runtime으로 읽는 원본(조치 기록·제품 판정)을 같은 함수로 읽는다.
func (e *productRoleFlowEndpoint) readOriginals(ctx context.Context, step string, request db.FollowupRequest) {
	for _, item := range request.Items {
		record, err := db.GetDiagnosticRemediationRecord(ctx, e.roles.runtime, request.SourceTask, item.EntryID)
		if err != nil || record == nil || record.ID != item.RecordID {
			e.note("%s: 조치 기록 읽기(runtime): %v", step, err)
		}
		verdictID, _ := strconv.ParseInt(strings.TrimPrefix(item.EntryID, "product-verdict-"), 10, 64)
		if _, err := server.ReadFollowupProductVerdict(ctx, e.roles.runtime, request.SourceTask, verdictID, e.job.ID); err != nil {
			e.note("%s: 제품 판정 읽기(runtime): %v", step, err)
		}
		// 읽기 기반 확정이면 그 회차 후속 검토 실행 행의 방향·라벨도 읽는다(행이 없어도 권한 오류는 아니어야 한다).
		if _, _, err := server.ReadAccessReviewDirection(ctx, e.roles.runtime, request.SourceTask); err != nil {
			e.note("%s: 후속 검토 실행 방향 읽기(runtime): %v", step, err)
		}
	}
}

// 설치 GRANT 그대로의 product_api·product_runtime으로 #1073 후속 흐름 전체를 부른다:
// 조치 저장 → 만들기 → 계획 → 승인 → 실행(running·감독·결과 저장) → 조회·목록·보고서 투영, 그리고 거절·취소·
// 같은 원본 동시 승인 잠금·실행 실패 마감·재시작 복구·승인 만료. 대상 송신은 없다. SQL 오류는 단계·역할별로 모아
// 끝에 한 번에 표로 남긴다(⑦은 처음 막힌 한 곳만 보여 줘서).
func TestProductFollowupFlowInstalledRoles(t *testing.T) {
	roles := newProductRoleDB(t, "product_followup_roles")
	installer := roles.installer
	ctx := t.Context()
	step := roles.trace.setStep

	// --- 고정 입력(설치 소유자): 완료된 회차·제품 E③ 확정 판정·동결 선언 ---
	row, err := installer.CreateTask("synthetic followup roles", "stored records only", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	job := diagnosisprep.Job{ID: "fixture-followup-roles", Revision: 1, SourceDigest: strings.Repeat("a", 64),
		Input: diagnosisprep.Input{TargetURL: "https://report.owned.test/", ProfileID: "local"},
		State: diagnosisprep.Completed, Phase: diagnosisprep.Report, PreparationStarted: true, Started: true,
		DrainComplete: true, ResultReady: true, AuthorityState: diagnosisprep.AuthorityConsumed, TaskID: strconv.FormatInt(row.ID, 10),
		Scope: &diagnosisprep.Scope{TargetRef: "owned", ScopeRef: "scope-owned", Origin: "https://report.owned.test",
			PathPrefixes: []string{"/"}, Methods: []string{"GET"}, QueryPolicy: "any", BodyPolicy: "bounded",
			ApprovalMode: "installed_delegation", AttestationRef: "owned",
			Budget:    diagnosisprep.Budget{Requests: 80, ModelRequests: 3, InputTokens: 30, OutputTokens: 20, DurationSeconds: 60},
			ExpiresAt: time.Now().UTC().Add(time.Hour)}}
	frozen := frozenForPolicySource(t, nil)
	policyDigest := sha256.Sum256(frozen)
	verdict, err := installer.RecordProductVerdict(ctx, db.ProductVerdict{TaskID: row.ID,
		Binding: db.ProductBinding{JobRef: job.ID, RunRef: "role-flow-run", E2PolicyRef: "role-flow-policy",
			GenerationRef: "role-flow-generation", InstanceRef: "role-flow-instance",
			Policy: db.ProductPolicySource{Ref: "declaration-" + job.ID, DigestSHA256: policyDigest, TargetApprovalRevision: "1"}},
		Checkpoint:   &db.ProductCheckpoint{JournalID: "role-flow-journal", Sequence: 2, MAC: strings.Repeat("c", 64)},
		ResourceType: "note", ResourceRef: "note:" + strings.Repeat("b", 64), ModelTag: "synthetic-model",
		Value: oracle.Confirmed, PolicyCheck: oracle.StateYes, IdentityCheck: oracle.StateYes, DataCheck: oracle.StateYes,
		OracleReasons: []oracle.JudgeReason{oracle.ReasonPolicyDenyResolved},
		Evidence:      []db.ProductEvidence{{CallRef: "role-flow-call", AttemptID: "role-flow-attempt", Sequence: 1}}, ObservedAt: time.Now().UTC()})
	if err != nil || !verdict.Created {
		t.Fatal("합성 E③ 판정", err)
	}
	entry := "product-verdict-" + strconv.FormatInt(verdict.VerdictID, 10)
	runRecord, err := json.Marshal(map[string]any{"version": 1, "task_id": row.ID, "saved_at": time.Now().UTC(),
		"run": map[string]any{"phase": "closed", "outcome": "completed", "drain_complete": true, "run_ref": "role-flow-run"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := installer.ExecContext(ctx, `INSERT INTO exploration_nodes(exploration_id,kind,state,origin,payload)
		VALUES($1,'fact','confirmed','first_diagnosis_run_v1',$2::jsonb)`, row.ExplorationID, string(runRecord)); err != nil {
		t.Fatal(err)
	}
	runs := t.TempDir()
	if os.Chmod(runs, 0o700) != nil || os.Mkdir(filepath.Join(runs, job.ID), 0o700) != nil ||
		os.WriteFile(filepath.Join(runs, job.ID, productFrozenDeclarationFile), frozen, 0o600) != nil {
		t.Fatal("동결 선언 준비 실패")
	}
	profileID, err := installer.SaveProfile(&db.LLMProfile{Name: "role-flow", Format: "openai", BaseURL: "http://127.0.0.1:1/v1", Model: "synthetic-model"})
	if err != nil {
		t.Fatal(err)
	}

	// --- 조치 저장: 보고서 경로는 준비 서비스(product_runtime)가 쓴다 ---
	step("조치 저장(runtime)")
	original, err := db.LoadDiagnosticRemediationSource(ctx, roles.runtime, row.ID, entry)
	if err != nil {
		t.Log("runtime 조치 원본 읽기 실패, 설치 소유자로 이어 감:", err)
		original, err = db.LoadDiagnosticRemediationSource(ctx, installer.DB, row.ID, entry)
		if err != nil {
			t.Fatal(err)
		}
	}
	record, err := (&db.DB{DB: roles.runtime}).SaveDiagnosticRemediation(ctx, row.ID, entry, original.SourceDigest, nil)
	if err != nil {
		t.Log("runtime 조치 저장 실패, 설치 소유자로 이어 감:", err)
		record, err = installer.SaveDiagnosticRemediation(ctx, row.ID, entry, original.SourceDigest, nil)
		if err != nil {
			t.Fatal(err)
		}
	}

	// --- 관리 API(product_api) 기동 ---
	password := "synthetic-role-flow-password"
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil || installer.SetSetting("auth.password_hash", string(hash)) != nil {
		t.Fatal("인증 설정 실패")
	}
	keyDir, dataDir := t.TempDir(), t.TempDir()
	if os.Chmod(keyDir, 0o700) != nil || os.Chmod(dataDir, 0o700) != nil ||
		os.WriteFile(filepath.Join(keyDir, "jwt.key"), []byte(strings.Repeat("s", 32)), 0o600) != nil {
		t.Fatal("사적 시험 디렉터리 준비 실패")
	}
	upstream := httptest.NewServer(http.NotFoundHandler())
	defer upstream.Close()
	completed := job
	endpoint := &productRoleFlowEndpoint{t: t, roles: roles, job: job,
		reader: productPreparationEndpoint{base: &policySourceBase{job: &completed}, product: &productRuntime{config: urlPreparationInstallation{RunsDir: runs}}}}
	step("관리 API 기동(api)")
	api, err := server.NewProductDiagnosisHandler(ctx, roles.api, keyDir, dataDir, endpoint, upstream.URL, nil, nil)
	if err != nil {
		t.Fatal("product_api 관리 서버", err)
	}
	login := httptest.NewRecorder()
	api.ServeHTTP(login, httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"username":"ABC2LAB","password":"`+password+`"}`)))
	var session struct{ Token string }
	if json.Unmarshal(login.Body.Bytes(), &session) != nil || session.Token == "" {
		t.Fatalf("관리 API 로그인 %d", login.Code)
	}
	base := fmt.Sprintf("/api/product/tasks/%d/remediation-followups", row.ID)
	// 경로 목록 대조 표의 "프로그램 이행점검 흐름" 조각을 이 시험이 실제로 부른 경로에 결속한다(productRouteBindingProblems).
	var flowCalls []productRouteCall
	call := func(method, path string, body any) (int, db.FollowupRequest, string) {
		flowCalls = append(flowCalls, productRouteCall{"프로그램 이행점검 흐름", method, strings.SplitN(path, "?", 2)[0]})
		var reader *bytes.Reader
		if body != nil {
			raw, _ := json.Marshal(body)
			reader = bytes.NewReader(raw)
		} else {
			reader = bytes.NewReader(nil)
		}
		q := httptest.NewRequest(method, path, reader)
		if body == nil {
			q.ContentLength = 0
		}
		q.Header.Set("Authorization", "Bearer "+session.Token)
		if body != nil {
			q.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		api.ServeHTTP(w, q)
		var got db.FollowupRequest
		_ = json.Unmarshal(w.Body.Bytes(), &got)
		return w.Code, got, strings.TrimSpace(w.Body.String())
	}
	var flowProblems []string
	expect := func(name string, got, want int, body string) bool {
		if got != want {
			if len(body) > 160 {
				body = body[:160]
			}
			flowProblems = append(flowProblems, fmt.Sprintf("%s: HTTP %d(기대 %d) %s", name, got, want, body))
			return false
		}
		return true
	}
	items := []map[string]any{{"record_id": record.ID, "entry_id": entry, "original_digest": record.Bundle.InputDigest}}
	create := func(key string) (db.FollowupRequest, bool) {
		step("만들기(api) " + key)
		code, got, body := call("POST", base, map[string]any{"request_id": key, "items": items})
		return got, expect("만들기 "+key, code, 201, body)
	}
	plan := func(key string) (db.FollowupRequest, bool) {
		step("계획(api→runtime) " + key)
		code, got, body := call("POST", base+"/"+key+"/plan", nil)
		return got, expect("계획 "+key, code, 200, body) && got.Plan != nil && got.Latest.State == "awaiting_approval"
	}
	decide := func(action, key string, digest string, want int) (db.FollowupRequest, bool) {
		step(action + "(api) " + key)
		code, got, body := call("POST", base+"/"+key+"/"+action, map[string]string{"plan_digest": digest})
		return got, expect(action+" "+key, code, want, body)
	}
	runtimeStore := &db.DB{DB: roles.runtime}
	// execute는 executeRemediationFollowup의 runtime DB 단계(원본 재확인·실행 작업 만들기·running·감독 확인)를 부른다.
	execute := func(key string, id int64, approvalRef, digest string) (int64, string, bool) {
		step("실행 시작(runtime) " + key)
		request, err := runtimeStore.RemediationFollowupRequestByID(ctx, id)
		if err != nil || request.Latest.State != "approved" {
			flowProblems = append(flowProblems, fmt.Sprintf("실행 %s: 요청 읽기(runtime) %v state=%q", key, err, request.Latest.State))
			return 0, "", false
		}
		endpoint.readOriginals(ctx, "실행 "+key, request)
		actual, err := server.PrepareFirstDiagnosisTask(ctx, roles.runtime, "선택 조치 이행점검", "승인된 계정과 읽기 경로만 실행", profileID, 60)
		if err != nil {
			flowProblems = append(flowProblems, fmt.Sprintf("실행 %s: 실행 작업 만들기(runtime) %v", key, err))
			return 0, "", false
		}
		runRef := "run-remediation-followup-" + strconv.FormatInt(id, 10) + "-" + digest[:12]
		if err := runtimeStore.AppendRemediationFollowupEvent(ctx, id, "running", "execution_started", approvalRef, actual.TaskID, runRef); err != nil {
			flowProblems = append(flowProblems, fmt.Sprintf("실행 %s: running 사건(runtime) %v", key, err))
			return actual.TaskID, runRef, false
		}
		return actual.TaskID, runRef, true
	}
	result := []db.FollowupResult{{Position: 1, Outcome: followup.Reproduced, Reason: followup.ReasonCrossReadExposed,
		RuleVersion: followup.Version, EvidenceDigest: productRoleHex(),
		AuditRefs: []db.FollowupAuditRef{{CallRef: "followup-call-1", AttemptRef: "followup-attempt-1"}}, CompletedAt: time.Now().UTC()}}

	// 실행 감독(RemediationFollowupSupervisor)은 엔진 서버에 붙어야 SQL을 부르므로 여기서는 그 SQL이 읽는 표의
	// runtime 읽기 권한만 확인한다(요청·계획·사건·작업·탐색 노드, 모두 읽기 전용).
	step("실행 감독 읽기 권한(runtime)")
	for _, table := range []string{"remediation_followup_execution_requests", "remediation_followup_execution_plans",
		"remediation_followup_execution_events", "tasks", "exploration_nodes"} {
		var ok bool
		if err := roles.runtime.QueryRowContext(ctx, `SELECT has_table_privilege(current_user,$1,'SELECT')`, table).Scan(&ok); err != nil || !ok {
			flowProblems = append(flowProblems, fmt.Sprintf("실행 감독: runtime %s SELECT 없음(%v)", table, err))
		}
	}

	// 1) 정상 흐름: 만들기(같은 키 재요청 포함) → 계획 → 승인 → 실행 → 결과 저장 → 조회·목록·보고서 투영.
	if got, ok := create("role-flow-main-001"); ok {
		if _, ok := create("role-flow-main-001"); !ok {
			_ = got
		}
		if planned, ok := plan("role-flow-main-001"); ok {
			if approved, ok := decide("approve", "role-flow-main-001", planned.Plan.Digest, 200); ok {
				if _, _, ok := execute("role-flow-main-001", approved.ID, approved.Latest.ApprovalRef, planned.Plan.Digest); ok {
					step("결과 저장(runtime) role-flow-main-001")
					if err := runtimeStore.CompleteRemediationFollowup(ctx, approved.ID, result); err != nil {
						flowProblems = append(flowProblems, fmt.Sprintf("결과 저장(runtime): %v", err))
					}
				}
			}
		}
	}
	step("조회(api)")
	if code, got, body := call("GET", base+"?request_id=role-flow-main-001", nil); expect("조회", code, 200, body) && got.Latest.State != "completed" {
		flowProblems = append(flowProblems, fmt.Sprintf("조회: 끝 상태 %q(기대 completed)", got.Latest.State))
	}
	step("목록(api)")
	if code, _, body := call("GET", base, nil); !expect("목록", code, 200, body) {
		_ = body
	}
	step("보고서 투영(runtime)")
	if _, err := server.ReadRemediationFollowupSources(ctx, roles.runtime, row.ID, job.ID, endpoint.reader); err != nil {
		flowProblems = append(flowProblems, fmt.Sprintf("보고서 투영(runtime): %v", err))
	}

	// 2) 거절.
	if _, ok := create("role-flow-reject-002"); ok {
		if planned, ok := plan("role-flow-reject-002"); ok {
			decide("reject", "role-flow-reject-002", planned.Plan.Digest, 200)
		}
	}
	// 3) 승인 뒤 운영자 취소(api) → 준비 서비스 취소 확인(runtime).
	if _, ok := create("role-flow-cancel-003"); ok {
		if planned, ok := plan("role-flow-cancel-003"); ok {
			if _, ok := decide("approve", "role-flow-cancel-003", planned.Plan.Digest, 200); ok {
				decide("cancel", "role-flow-cancel-003", planned.Plan.Digest, 200)
			}
		}
	}
	// 4) 같은 원본이 실행 중이면 다른 요청의 승인은 잠금 아래 409, 실행은 실패 마감(runtime).
	if _, ok := create("role-flow-lock-004"); ok {
		if planned, ok := plan("role-flow-lock-004"); ok {
			if approved, ok := decide("approve", "role-flow-lock-004", planned.Plan.Digest, 200); ok {
				if _, _, ok := execute("role-flow-lock-004", approved.ID, approved.Latest.ApprovalRef, planned.Plan.Digest); ok {
					if _, ok := create("role-flow-lock-005"); ok {
						if other, ok := plan("role-flow-lock-005"); ok {
							// 같은 원본을 쥔 실행이 있으면 승인 사건 트리거가 23514로 거절한다(의도한 거절).
							roles.trace.expect("approve(api) role-flow-lock-005", "23514")
							decide("approve", "role-flow-lock-005", other.Plan.Digest, 409)
						}
					}
					step("실행 실패 마감(runtime) role-flow-lock-004")
					if err := runtimeStore.AppendRemediationFollowupEvent(ctx, approved.ID, "failed", "followup_execution_failed", "", 0, ""); err != nil {
						flowProblems = append(flowProblems, fmt.Sprintf("실행 실패 마감(runtime): %v", err))
					}
				}
			}
		}
	}
	// 5) 실행 중 운영자 취소(api), 실행 시간 만료 마감(runtime).
	if _, ok := create("role-flow-running-cancel-008"); ok {
		if planned, ok := plan("role-flow-running-cancel-008"); ok {
			if approved, ok := decide("approve", "role-flow-running-cancel-008", planned.Plan.Digest, 200); ok {
				if _, _, ok := execute("role-flow-running-cancel-008", approved.ID, approved.Latest.ApprovalRef, planned.Plan.Digest); ok {
					decide("cancel", "role-flow-running-cancel-008", planned.Plan.Digest, 200)
				}
			}
		}
	}
	if _, ok := create("role-flow-run-expire-009"); ok {
		if planned, ok := plan("role-flow-run-expire-009"); ok {
			if approved, ok := decide("approve", "role-flow-run-expire-009", planned.Plan.Digest, 200); ok {
				if _, _, ok := execute("role-flow-run-expire-009", approved.ID, approved.Latest.ApprovalRef, planned.Plan.Digest); ok {
					step("실행 만료 마감(runtime) role-flow-run-expire-009")
					if err := runtimeStore.AppendRemediationFollowupEvent(ctx, approved.ID, "expired", "followup_execution_timeout", "", 0, ""); err != nil {
						flowProblems = append(flowProblems, fmt.Sprintf("실행 만료 마감(runtime): %v", err))
					}
				}
			}
		}
	}
	// 6) 재시작 복구(runtime): 실행 중이던 요청은 failed, 기한 지난 승인 대기는 expired. 만료는 복구가 보는 시계를 정해 줘서
	// 본다. 짧은 만료를 걸고 벽시계가 흐르기를 기다리면(1.5초 만료 + 2초 대기) 벽시계가 뒤로 보정되거나 실행이 느릴 때
	// 여유가 모자라 실패한다(2026-12-08, 벽시계가 32초마다 1.2초 뒤로 가는 PC에서 전체 실행 5번 중 3번).
	if _, ok := create("role-flow-recover-006"); ok {
		if planned, ok := plan("role-flow-recover-006"); ok {
			if approved, ok := decide("approve", "role-flow-recover-006", planned.Plan.Digest, 200); ok {
				execute("role-flow-recover-006", approved.ID, approved.Latest.ApprovalRef, planned.Plan.Digest)
			}
		}
	}
	var expires time.Time
	if created, ok := create("role-flow-expire-007"); ok {
		if _, ok := plan("role-flow-expire-007"); ok {
			step("계획 만료 시각 읽기(runtime) role-flow-expire-007")
			if stored, err := runtimeStore.RemediationFollowupRequestByID(ctx, created.ID); err != nil || stored.Plan == nil {
				flowProblems = append(flowProblems, fmt.Sprintf("계획 만료 시각 읽기(runtime): %v", err))
			} else {
				expires = stored.Plan.ExpiresAt
			}
		}
	}
	recoverAt := func(name string, at time.Time, want map[string]string) {
		step("재시작 복구(runtime) " + name)
		if err := (&urlPreparationRuntime{now: func() time.Time { return at }}).recoverRemediationFollowups(ctx, roles.runtime); err != nil {
			flowProblems = append(flowProblems, fmt.Sprintf("재시작 복구(runtime) %s: %v", name, err))
		}
		for key, state := range want {
			step("복구 뒤 조회(api) " + key)
			if code, got, body := call("GET", base+"?request_id="+key, nil); expect("복구 뒤 조회 "+key, code, 200, body) && got.Latest.State != state {
				flowProblems = append(flowProblems, fmt.Sprintf("복구 뒤(%s) %s: 상태 %q(기대 %s)", name, key, got.Latest.State, state))
			}
		}
	}
	if !expires.IsZero() {
		// 만료 직전의 복구는 실행 중이던 요청만 닫고 승인 대기는 그대로 둔다. 만료 시각의 복구가 승인 대기를 닫는다.
		recoverAt("만료 직전", expires.Add(-time.Millisecond), map[string]string{"role-flow-recover-006": "failed", "role-flow-expire-007": "awaiting_approval"})
		recoverAt("만료 시각", expires, map[string]string{"role-flow-recover-006": "failed", "role-flow-expire-007": "expired"})
	}

	endpoint.mu.Lock()
	flowProblems = append(flowProblems, endpoint.problems...)
	endpoint.mu.Unlock()
	flowProblems = append(flowProblems, productRouteBindingProblems(productRoleRouteTable, "TestProductFollowupFlowInstalledRoles", flowCalls, nil, productRouteTokens(t))...)
	if len(flowProblems) > 0 {
		t.Errorf("흐름 이상 %d건:\n%s", len(flowProblems), strings.Join(flowProblems, "\n"))
	}
	roles.requireNoRoleFailures(t)
}
