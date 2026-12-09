//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/claimverify"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/Autumn-27/artex/oracle"
	"github.com/Autumn-27/artex/server"
	"golang.org/x/crypto/bcrypt"
)

// productRoleRoute는 설치 역할로 부르는 제품 경로 하나다. Tokens는 경로 목록 대조(TestProductRouteTokensCovered)가
// 이 경로로 덮였다고 보는 소스 경로 조각이다. 조각은 역할 시험이 이 이름으로 실제로 부른 경로에 들어 있어야 하고
// (productRouteBindingProblems), Role의 역할마다 그 이름 단계에서 SQL이 한 문 이상 돌아야 한다. 표에 조각만 적고 부르지
// 않으면 실패한다(#1081 이동찬 P2).
type productRoleRoute struct {
	Name   string
	Role   string // 이 경로의 SQL을 실제로 실행하는 설치 역할("+"로 여럿). 비면 DB를 쓰지 않는 경로다
	Tokens []string
}

// productRouteTestedElsewhere는 TestProductRoutesInstalledRoles가 아닌 시험이 부르는 표 항목이다. 그 시험이 같은 이름으로
// 부른 경로에 조각을 결속한다. SQL은 그 시험이 단계별로 따로 본다.
var productRouteTestedElsewhere = map[string]string{
	"프로그램 이행점검 흐름": "TestProductFollowupFlowInstalledRoles",
}

// productRouteCall은 역할 시험이 실제로 부른 경로 하나다(표 이름·메서드·쿼리를 뺀 경로).
type productRouteCall struct{ Name, Method, Path string }

// productRouteBindingProblems는 test가 맡은 표 항목마다 (1) 그 이름으로 실제로 불렀는지 (2) 조각마다 그 이름으로 부른 요청
// 하나 이상과 맞는지(productRouteTokenMatches: 조각 종류대로 마디 경계에 고정, 메서드가 붙은 조각은 메서드까지) (3) statements가
// 있으면 Role의 역할마다 그 단계 SQL이 한 문 이상인지 본다. 업무 404·409로 끝나는 경로가 SQL 전에 돌아가도록 바뀌어도 (3)이
// 잡는다. kinds는 라우터 AST의 조각 종류다(productRouteTokens). 거기 없는 조각은 정확 경로로 본다.
func productRouteBindingProblems(table []productRoleRoute, test string, calls []productRouteCall, statements func(string) map[string]int, kinds map[string]productRouteToken) []string {
	var problems []string
	for _, route := range table {
		owner := productRouteTestedElsewhere[route.Name]
		if owner == "" {
			owner = "TestProductRoutesInstalledRoles"
		}
		if owner != test {
			continue
		}
		var mine []productRouteCall
		for _, c := range calls {
			if c.Name == route.Name {
				mine = append(mine, c)
			}
		}
		if len(route.Tokens) > 0 && len(mine) == 0 {
			problems = append(problems, fmt.Sprintf("표 항목 %q: 조각이 있는데 시험이 이 이름으로 부르지 않음", route.Name))
		}
		for _, tok := range route.Tokens {
			kind := kinds[tok].Kind
			if kind == "" {
				kind = productRouteExact
			}
			if len(mine) > 0 && !slices.ContainsFunc(mine, func(c productRouteCall) bool { return productRouteTokenMatches(tok, kind, c.Method, c.Path) }) {
				problems = append(problems, fmt.Sprintf("표 항목 %q: 조각 %q(%s)와 맞는 실제 호출이 없음 %v", route.Name, tok, kind, mine))
			}
		}
		if statements == nil || route.Role == "" {
			continue
		}
		counts := statements(route.Name)
		for _, role := range strings.Split(route.Role, "+") {
			if counts[role] == 0 {
				problems = append(problems, fmt.Sprintf("표 항목 %q: %s 역할 SQL 0문(SQL %v)", route.Name, role, counts))
			}
		}
	}
	return problems
}

// productRoleRouteTable은 TestProductRoutesInstalledRoles가 실제로 부르는 경로다. 새 제품 경로가 생기면 여기에 더하고
// 시험에서 부르거나, productRouteExclusions에 이유와 함께 넣는다.
var productRoleRouteTable = []productRoleRoute{
	{"로그인 상태", "product_api", []string{"/api/auth/status", "GET /api/auth/status"}},
	{"로그인", "product_api", []string{"/api/auth/login", "POST /api/auth/login"}},
	{"로그인 갱신", "product_api", []string{"/api/auth/refresh", "POST /api/auth/refresh"}}, // 갱신 쿠키 확인에 비밀번호 해시를 읽는다
	{"로그아웃", "", []string{"/api/auth/logout", "POST /api/auth/logout"}},                // 갱신 쿠키만 지우고 DB는 쓰지 않는다
	{"제품 상태", "", []string{"/api/product/health"}},                                     // 준비 서비스 상태만 묻고 DB는 쓰지 않는다
	{"모델 자격 등록", "product_model_writer", []string{"/api/product/model-credentials"}},
	{"조치 목록", "product_runtime", []string{"/api/report/diagnostic/remediation", "GET /api/report/diagnostic/remediation"}},
	{"조치 저장", "product_runtime", []string{"/api/report/diagnostic/remediation", "POST /api/report/diagnostic/remediation"}},
	{"조치 프롬프트", "product_runtime", []string{"/api/report/diagnostic/remediation/prompt", "GET /api/report/diagnostic/remediation/prompt"}},
	{"보고서 조회", "product_runtime", []string{"/api/report/diagnostic", "/api/report/", "GET /api/report/diagnostic"}},
	{"보고서 이행점검 투영", "product_runtime", []string{"/api/report/diagnostic"}},
	{"보고서 업무 규칙 검토", "product_runtime", []string{"/api/report/diagnostic"}},
	{"보고서 이미지", "product_runtime", []string{"/api/report/diagnostic/image", "GET /api/report/diagnostic/image"}},
	{"진단 회차 결과", "product_runtime", []string{"/diagnosis-run", "GET /api/tasks/{id}/diagnosis-run"}},
	{"저장 승인 목록", "product_runtime", []string{"saved-request-approvals", "GET /api/tasks/{id}/saved-request-approvals"}},
	{"저장 승인 한 건", "product_runtime", []string{"saved-request-approvals", "GET /api/tasks/{id}/saved-request-approvals/{approvalID}"}},
	{"검사 범위 그래프", "product_api+product_runtime", []string{"coverage-graph", "/coverage-graph", "GET /api/tasks/{id}/coverage-graph"}},
	{"접근 지도", "product_api+product_runtime", []string{"access-map", "/access-map", "GET /api/tasks/{id}/access-map"}},
	{"저장 활동", "product_runtime", []string{"/api/exploration/activity"}},
	{"제품 판정 목록", "product_api", []string{"/product-verdicts"}},
	{"판정 상세", "product_api", []string{"finding-verdict-detail"}},
	{"진단 후보", "product_api", []string{"/diagnostic-candidates"}},
	{"제품 접근 지도", "product_api", []string{"/product-access-map"}},
	{"이행점검 초안", "product_api", []string{"/remediation-followup"}},
	{"이행점검 검토 저장", "product_api", []string{"/remediation-followup"}},
	{"후보 검증 목록", "product_api", []string{"/api/product/tasks/", "candidates", "verifications"}},
	{"후보 검증 만들기", "product_api", []string{"candidates", "verifications"}},
	{"후보 분석 실행(준비 서비스)", "product_runtime", nil},
	{"후보 업무 답", "product_api", []string{"/answers"}},
	{"후보 행동 계획", "product_api", []string{"/plan"}},
	{"후보 결정", "product_api", []string{"/decision"}},
	{"후보 취소", "product_api", []string{"/cancel"}},
	{"후보 분석 실패 마감(준비 서비스)", "product_runtime", nil},
	// 범용 검증 세션(llm/v2): 재검토 예약은 관리 API, 모델 단계 저장은 준비 서비스다.
	{"후보 세션 재검토", "product_api", []string{"/reassess"}},
	{"후보 세션 모델 단계(준비 서비스)", "product_runtime", nil},
	// 후보 정책 확인(access-policy)은 준비 서비스 handler가 설치 DSN 파일로 연 product_runtime 연결로 읽는다. 경로째는 못 불러
	// handler가 부르는 SQL을 같은 역할로 부른다(productRouteExclusions의 access-policy 사유).
	{"후보 정책 확인 판독(준비 서비스)", "product_runtime", nil},
	// 프로그램 이행점검(#1073)은 TestProductFollowupFlowInstalledRoles가 흐름 전체를 부른다.
	{"프로그램 이행점검 흐름", "product_api+product_runtime", []string{"/remediation-followups"}},
}

// productRoleRoutesEndpoint는 관리 API가 부르는 준비 서비스 IPC 가짜다. DB가 없는 응답(작업 결속·대상·상태)만 준다.
type productRoleRoutesEndpoint struct {
	job diagnosisprep.Job
	// reader는 준비 서비스의 정책 원천·회차 상태 판독기(파일)다. 제품 판정 경로가 E③ 정본을 대조할 때 쓴다.
	reader   productPreparationEndpoint
	analyzed []string
	// others는 원래 작업 말고 결속된 작업(이행점검 검토의 현재 점검 작업)이다.
	others map[string]diagnosisprep.Job
}

func (e *productRoleRoutesEndpoint) Call(ctx context.Context, r diagnosisprep.Request) (diagnosisprep.Response, error) {
	reply := func(reason string) (diagnosisprep.Response, error) {
		return diagnosisprep.Response{Version: r.Version, RequestID: r.RequestID, Product: &diagnosisprep.ProductResponse{Reason: reason}}, nil
	}
	switch {
	case r.Command == diagnosisprep.Status:
		return e.reader.Call(ctx, r)
	case r.Command == diagnosisprep.ProductControl && r.Product != nil && r.Product.Operation == "policy_source":
		return e.reader.Call(ctx, r)
	case r.Command == diagnosisprep.Catalog:
		return diagnosisprep.Response{Version: r.Version, RequestID: r.RequestID, Profiles: []diagnosisprep.Profile{{ID: "local"}}}, nil
	case r.Command == diagnosisprep.ProductControl && r.Product != nil:
		switch r.Product.Operation {
		case "candidate_analyze":
			e.analyzed = append(e.analyzed, r.Product.JobID)
			return reply("scheduled")
		case "candidate_analysis_cancel", "candidate_cancel", "candidate_llm_cancel", "candidate_stored_cancel", "candidate_session_cancel":
			return reply("cancelled")
		case "candidate_session_step":
			e.analyzed = append(e.analyzed, r.Product.JobID)
			return reply("scheduled")
		}
	}
	if other, ok := e.others[r.TaskID]; ok && r.Command == diagnosisprep.AuthorizeTask {
		return productReportTestAuthority{job: other}.Call(ctx, r)
	}
	return productReportTestAuthority{job: e.job}.Call(ctx, r)
}

// 설치 GRANT 그대로의 product_api·product_runtime·product_model_writer로 제품 경로를 한 번씩 부른다(사용자 결정 12/2 (A)).
// 관리 API는 실제 NewProductDiagnosisHandler(product_api pool)이고, 관리 API가 준비 서비스로 넘기는 보고서·저장 조회는
// 준비 서비스와 같은 저장 보고서 handler(NewFirstDiagnosisReportHandler)를 product_runtime pool로 띄워 받는다. 핵심 경로
// (조치 저장·보고서 조회)는 정상 응답까지 본다((B)). 모든 SQL 오류를 단계·역할별로 모아 끝에 표로 남긴다.
func TestProductRoutesInstalledRoles(t *testing.T) {
	roles := newProductRoleDB(t, "product_role_routes")
	installer := roles.installer
	ctx := t.Context()
	step := roles.trace.setStep
	// 회차 참조는 준비 서비스 규칙(run-<job>)과 같게 둔다. 이행점검 검토(#918)는 그 규칙이 아닌 후보를 원본 근거 없음으로 뺀다.
	const runRef = "run-fixture-role-routes"

	// --- 고정 입력(설치 소유자): 완료된 회차·진단 후보(선택형 분석 판)·제품 E③ 확정 판정·동결 선언 ---
	row, err := installer.CreateTask("synthetic product routes", "stored records only", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	task := strconv.FormatInt(row.ID, 10)
	store := installer.Exploration(row.ExplorationID)
	intent, err := store.AddIntent(map[string]any{"description": "synthetic stored observation"}, 5, nil, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := json.Marshal(map[string]any{"tool_output": "synthetic response", "trusted": map[string]any{"classification": "completed",
		"execution": map[string]any{"scope": map[string]any{"TaskRef": task, "RunRef": runRef}, "intent_id": intent},
		"call": map[string]any{"call_ref": "role-routes-call", "intent_id": intent,
			"observations": []e2proxy.HTTPObservation{{Sequence: 1, AttemptRef: "role-routes-attempt", Method: "GET", Endpoint: "/safe", ObservedAt: time.Now()}}}}})
	if err != nil {
		t.Fatal(err)
	}
	candidate := db.DiagnosticCandidate{TaskID: row.ID, IntentID: intent, RunRef: runRef, CallRef: "role-routes-call", VulnClass: "XSS",
		Name: "합성 관찰", Summary: "synthetic summary", Classification: "completed", Verification: "manual_review_required",
		EvidenceVersion: 1, EvidenceDigest: db.DiagnosticEvidenceDigest(string(evidence)), ObservedAt: time.Now(), Evidence: string(evidence)}
	candidateID, err := store.RecordDiagnosticCandidate(ctx, candidate)
	if err != nil {
		t.Fatal(err)
	}
	job := diagnosisprep.Job{ID: "fixture-role-routes", Revision: 1, SourceDigest: strings.Repeat("a", 64),
		Input: diagnosisprep.Input{TargetURL: "https://report.owned.test/", ProfileID: "local"},
		State: diagnosisprep.Completed, Phase: diagnosisprep.Report, PreparationStarted: true, Started: true,
		DrainComplete: true, ResultReady: true, AuthorityState: diagnosisprep.AuthorityConsumed, TaskID: task,
		Scope: &diagnosisprep.Scope{TargetRef: "owned", ScopeRef: "scope-owned", Origin: "https://report.owned.test",
			PathPrefixes: []string{"/"}, Methods: []string{"GET"}, QueryPolicy: "any", BodyPolicy: "bounded",
			ApprovalMode: "installed_delegation", AttestationRef: "owned",
			Budget:    diagnosisprep.Budget{Requests: 80, ModelRequests: 3, InputTokens: 30, OutputTokens: 20, DurationSeconds: 60},
			ExpiresAt: time.Now().UTC().Add(time.Hour)}}
	frozen := frozenForPolicySource(t, nil)
	policyDigest := sha256.Sum256(frozen)
	verdict, err := installer.RecordProductVerdict(ctx, db.ProductVerdict{TaskID: row.ID,
		Binding: db.ProductBinding{JobRef: job.ID, RunRef: runRef, E2PolicyRef: "role-routes-policy",
			GenerationRef: "role-routes-generation", InstanceRef: "role-routes-instance",
			Policy: db.ProductPolicySource{Ref: "declaration-" + job.ID, DigestSHA256: policyDigest, TargetApprovalRevision: "1"}},
		Checkpoint:   &db.ProductCheckpoint{JournalID: "role-routes-journal", Sequence: 2, MAC: strings.Repeat("c", 64)},
		ResourceType: "note", ResourceRef: "note:" + strings.Repeat("b", 64), ModelTag: "synthetic-model",
		Value: oracle.Confirmed, PolicyCheck: oracle.StateYes, IdentityCheck: oracle.StateYes, DataCheck: oracle.StateYes,
		OracleReasons: []oracle.JudgeReason{oracle.ReasonPolicyDenyResolved},
		Evidence:      []db.ProductEvidence{{CallRef: "role-routes-call", AttemptID: "role-routes-attempt", Sequence: 1}}, ObservedAt: time.Now().UTC()})
	if err != nil || !verdict.Created {
		t.Fatal("합성 E③ 판정", err)
	}
	verdictEntry := "product-verdict-" + strconv.FormatInt(verdict.VerdictID, 10)
	// 선택형 분석 판(selected/llm-v1) 회차: 후보는 자동 판정 없이 '선택 검증 필요'로 남는다(후보 검증 경로가 이 판을 받는다).
	policyRecord, _ := json.Marshal(map[string]any{"version": "selected/llm-v1", "task_id": row.ID, "run_ref": runRef})
	runRecord, _ := json.Marshal(map[string]any{"version": 1, "task_id": row.ID, "saved_at": time.Now().UTC(),
		"run": map[string]any{"phase": "closed", "outcome": "completed", "drain_complete": true, "run_ref": runRef},
		"verification": map[string]any{"version": "selected/llm-v1", "non_idor_confirmed": 0, "non_idor_negative": 0, "verification_pending": 1,
			"candidates": []map[string]any{{"candidate_id": candidateID, "evidence_digest": candidate.EvidenceDigest,
				"result": candidateverify.Result{Status: candidateverify.Insufficient, Reason: "selected_verification_required"}}}}})
	for origin, payload := range map[string][]byte{"diagnosis_verification_policy_v2": policyRecord, "first_diagnosis_run_v1": runRecord} {
		if _, err := installer.ExecContext(ctx, `INSERT INTO exploration_nodes(exploration_id,kind,state,origin,payload) VALUES($1,'fact','confirmed',$2,$3::jsonb)`,
			row.ExplorationID, origin, string(payload)); err != nil {
			t.Fatal(err)
		}
	}
	runs := t.TempDir()
	if os.Chmod(runs, 0o700) != nil || os.Mkdir(filepath.Join(runs, job.ID), 0o700) != nil ||
		os.WriteFile(filepath.Join(runs, job.ID, productFrozenDeclarationFile), frozen, 0o600) != nil {
		t.Fatal("동결 선언 준비 실패")
	}
	analysisProfile, err := installer.SaveProfile(&db.LLMProfile{Name: "role-routes-analysis", Format: "openai", BaseURL: "http://127.0.0.1:1/v1", Model: "synthetic-model"})
	if err != nil {
		t.Fatal(err)
	}
	keyProfile, err := installer.SaveProfile(&db.LLMProfile{Name: "role-routes-openrouter", Format: "openai", BaseURL: llmpolicy.OpenRouterBaseURL, Model: llmpolicy.OpenRouterDefaultModel})
	if err != nil {
		t.Fatal(err)
	}

	// --- 준비 서비스 쪽(product_runtime): 준비 서비스 다리처럼 보고서 범위·제품 판정 문맥을 붙여 저장 보고서 handler로 넘긴다 ---
	password := "synthetic-role-routes-password"
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil || installer.SetSetting("auth.password_hash", string(hash)) != nil {
		t.Fatal("인증 설정 실패")
	}
	keyDir, dataDir := t.TempDir(), t.TempDir()
	if os.Chmod(keyDir, 0o700) != nil || os.Chmod(dataDir, 0o700) != nil ||
		os.WriteFile(filepath.Join(keyDir, "jwt.key"), []byte(strings.Repeat("s", 32)), 0o600) != nil {
		t.Fatal("사적 시험 디렉터리 준비 실패")
	}
	completed := job
	reader := productPreparationEndpoint{base: &policySourceBase{job: &completed}, product: &productRuntime{config: urlPreparationInstallation{RunsDir: runs}}}
	step("저장 보고서 handler 기동(runtime)")
	saved, err := server.NewFirstDiagnosisReportHandler(ctx, roles.runtime, keyDir, dataDir, row.ID)
	if err != nil {
		t.Fatal("product_runtime 저장 보고서 handler", err)
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next := server.WithDiagnosticReportScope(r.Context(), task, *job.Scope)
		if r.URL.Path == "/api/report/diagnostic" || r.URL.Path == "/api/report/diagnostic/remediation" {
			next = server.WithDiagnosticProductReport(next, task, job.ID, reader)
		}
		saved.ServeHTTP(w, r.WithContext(next))
	}))
	defer upstream.Close()

	// --- 관리 API(product_api, 모델 자격은 product_model_writer) ---
	endpoint := &productRoleRoutesEndpoint{job: job, reader: reader}
	step("관리 API 기동(api)")
	models := []server.ProductModelBinding{{ProfileRef: "openrouter", ProfileID: keyProfile, Model: llmpolicy.OpenRouterDefaultModel, Check: func() error { return nil }}}
	api, err := server.NewProductDiagnosisHandler(ctx, roles.api, keyDir, dataDir, endpoint, upstream.URL, roles.writer, models)
	if err != nil {
		t.Fatal("관리 API 기동", err)
	}
	var token string
	var problems []string
	var calls []productRouteCall
	// 갱신 쿠키(#29 C안): 로그인 응답이 심은 쿠키를 갱신 · 로그아웃 호출에 싣는다.
	var refreshCookies []*http.Cookie
	var sendCookies bool
	call := func(name, method, path string, body any, want ...int) (int, []byte) {
		step(name)
		calls = append(calls, productRouteCall{name, method, strings.SplitN(path, "?", 2)[0]})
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
		} else {
			q.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			q.Header.Set("Authorization", "Bearer "+token)
		}
		if sendCookies {
			for _, c := range refreshCookies {
				q.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
			}
		}
		w := httptest.NewRecorder()
		api.ServeHTTP(w, q)
		if name == "로그인" {
			refreshCookies = w.Result().Cookies()
		}
		if !slices.Contains(want, w.Code) {
			out := strings.TrimSpace(w.Body.String())
			if len(out) > 160 {
				out = out[:160]
			}
			problems = append(problems, fmt.Sprintf("%s: %s %s → HTTP %d(기대 %v) %s", name, method, path, w.Code, want, out))
		}
		t.Logf("%s: HTTP %d, SQL %v", name, w.Code, roles.trace.statements(name))
		return w.Code, w.Body.Bytes()
	}

	if code, body := call("로그인", "POST", "/api/auth/login", map[string]string{"username": "ABC2LAB", "password": password}, 200); code == 200 {
		var session struct{ Token string }
		_ = json.Unmarshal(body, &session)
		token = session.Token
	}
	if token == "" {
		roles.requireNoRoleFailures(t)
		t.Fatal("관리 API 로그인 실패")
	}
	call("로그인 상태", "GET", "/api/auth/status", nil, 200)
	if len(refreshCookies) == 0 {
		problems = append(problems, "로그인: 갱신 쿠키 없음")
	}
	sendCookies = true
	if code, body := call("로그인 갱신", "POST", "/api/auth/refresh", nil, 200); code == 200 {
		var refreshed struct{ Token string }
		if json.Unmarshal(body, &refreshed) != nil || refreshed.Token == "" {
			problems = append(problems, "로그인 갱신: 접근 토큰 없음")
		}
	}
	call("로그아웃", "POST", "/api/auth/logout", nil, 204)
	sendCookies = false
	call("제품 상태", "GET", "/api/product/health", nil, 200)
	call("모델 자격 등록", "POST", "/api/product/model-credentials",
		map[string]string{"profile_id": "openrouter", "model": llmpolicy.OpenRouterDefaultModel, "api_key": "synthetic-role-routes-key"}, 200)

	// (B) 조치 저장: 준비 서비스의 저장 보고서가 product_runtime으로 읽고 쓴다.
	reportBase := "/api/report/diagnostic"
	var remediation struct {
		Entries []struct {
			EntryID      string `json:"entry_id"`
			SourceDigest string `json:"source_digest"`
			Available    bool   `json:"available"`
		} `json:"entries"`
	}
	if _, body := call("조치 목록", "GET", reportBase+"/remediation?task="+task+"&audience=internal", nil, 200); json.Unmarshal(body, &remediation) != nil {
		problems = append(problems, "조치 목록: JSON 아님")
	}
	candidateEntry := "candidate-" + strconv.FormatInt(candidateID, 10)
	var sourceDigest, candidateSourceDigest string
	for _, e := range remediation.Entries {
		switch e.EntryID {
		case verdictEntry:
			sourceDigest = e.SourceDigest
		case candidateEntry:
			candidateSourceDigest = e.SourceDigest
		}
	}
	var record struct {
		ID     int64 `json:"id"`
		Bundle struct {
			InputDigest string `json:"input_digest"`
		} `json:"bundle"`
	}
	if sourceDigest == "" {
		problems = append(problems, "조치 목록: 제품 판정 항목 없음")
	} else if _, body := call("조치 저장", "POST", reportBase+"/remediation?task="+task,
		map[string]any{"entry_id": verdictEntry, "expected_source_digest": sourceDigest, "technologies": []string{}}, 200); json.Unmarshal(body, &record) != nil || record.ID == 0 {
		problems = append(problems, "조치 저장: 기록 없음")
	}
	// 진단 후보 조치도 저장한다. 이행점검 검토(#918)는 검증 기준이 있는 후보 조치에만 쓸 수 있다.
	var candidateRecord struct {
		ID     int64 `json:"id"`
		Bundle struct {
			InputDigest string `json:"input_digest"`
		} `json:"bundle"`
	}
	if candidateSourceDigest == "" {
		problems = append(problems, "조치 목록: 진단 후보 항목 없음")
	} else if _, body := call("조치 저장", "POST", reportBase+"/remediation?task="+task,
		map[string]any{"entry_id": candidateEntry, "expected_source_digest": candidateSourceDigest, "technologies": []string{}}, 200); json.Unmarshal(body, &candidateRecord) != nil || candidateRecord.ID == 0 {
		problems = append(problems, "조치 저장(후보): 기록 없음")
	}
	if record.ID != 0 {
		call("조치 프롬프트", "GET", fmt.Sprintf("%s/remediation/prompt?task=%s&audience=internal&entry=%s&record=%d&digest=%s", reportBase, task, verdictEntry, record.ID, record.Bundle.InputDigest), nil, 200)
	}
	// (B) 보고서 조회와 형식들.
	call("보고서 조회", "GET", reportBase+"?task="+task+"&audience=internal", nil, 200)
	call("보고서 이행점검 투영", "GET", reportBase+"?task="+task+"&audience=internal&format=followup-json", nil, 200)
	call("보고서 업무 규칙 검토", "GET", reportBase+"?task="+task+"&audience=internal&format=review-json", nil, 200)
	call("보고서 이미지", "GET", fmt.Sprintf("%s/image?task=%s&audience=internal&entry=candidate-%d&step=%s&digest=%s", reportBase, task, candidateID, "step-1", strings.Repeat("d", 64)), nil, 400, 404)
	call("진단 회차 결과", "GET", "/api/tasks/"+task+"/diagnosis-run", nil, 200)
	// 승인 모드가 아닌 회차라 저장 승인 이력이 없다(404). 조회 SQL까지는 닿는다.
	call("저장 승인 목록", "GET", "/api/tasks/"+task+"/saved-request-approvals", nil, 200, 404)
	call("저장 승인 한 건", "GET", "/api/tasks/"+task+"/saved-request-approvals/approval-1", nil, 404)
	call("검사 범위 그래프", "GET", "/api/tasks/"+task+"/coverage-graph", nil, 200, 409)
	call("접근 지도", "GET", "/api/tasks/"+task+"/access-map", nil, 200, 409)
	call("저장 활동", "GET", "/api/exploration/activity?task="+task, nil, 200)

	// 관리 API가 product_api로 직접 읽는 제품 경로.
	call("제품 판정 목록", "GET", "/api/tasks/"+task+"/product-verdicts", nil, 200)
	call("판정 상세", "GET", fmt.Sprintf("/api/tasks/%s/finding-verdict-detail?verdict_id=%d", task, verdict.VerdictID), nil, 200)
	// 진단 후보 읽기는 실행 중 회차 전용이라 끝난 회차는 409(candidate_run_not_active)다. 작업·탐색 조회 SQL까지는 닿는다.
	call("진단 후보", "GET", "/api/tasks/"+task+"/diagnostic-candidates", nil, 200, 409)
	call("제품 접근 지도", "GET", "/api/tasks/"+task+"/product-access-map", nil, 200, 409)
	call("이행점검 초안", "GET", "/api/tasks/"+task+"/remediation-followup", nil, 200)
	current, err := installer.CreateTask("synthetic current check", "stored records only", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	currentJob := job
	currentJob.ID, currentJob.TaskID = "fixture-role-routes-current", strconv.FormatInt(current.ID, 10)
	endpoint.others = map[string]diagnosisprep.Job{currentJob.TaskID: currentJob}
	// 검토 저장은 INSERT까지 가야 한다(쓰기 경로의 권한 빠짐을 보려고). 근거 단계 없이 '확인 못 함'은 기준이 있는 조치면 받는다.
	call("이행점검 검토 저장", "PUT", fmt.Sprintf("/api/tasks/%s/remediation-followup?current_task=%d", task, current.ID),
		map[string]any{"entry_id": candidateEntry, "record_id": strconv.FormatInt(candidateRecord.ID, 10), "original_digest": candidateRecord.Bundle.InputDigest,
			"outcome": "inconclusive", "reason": "insufficient_evidence", "expected_revision": 0},
		200)
	// 200은 다시 보낸 요청 재확인으로도 나온다. 새 DB에 행이 생겼는지로 INSERT까지 닿았음을 본다.
	var reviews int
	if err := installer.QueryRowContext(ctx, `SELECT count(*) FROM remediation_followup_reviews WHERE source_task=$1 AND current_task=$2`, row.ID, current.ID).Scan(&reviews); err != nil || reviews != 1 {
		problems = append(problems, fmt.Sprintf("이행점검 검토 저장: 검토 행 %d개(err %v), 기대 1", reviews, err))
	}

	// 후보 검증: 관리 API(product_api)가 요청·답·계획·결정·취소를 쓰고, 분석 실행은 준비 서비스(product_runtime)가 쓴다.
	verifications := fmt.Sprintf("/api/product/tasks/%s/candidates/%d/verifications", task, candidateID)
	call("후보 검증 목록", "GET", verifications, nil, 200)
	var page struct {
		Verifications []struct {
			ID         string `json:"id"`
			RequestKey string `json:"request_id"`
		} `json:"verifications"`
	}
	if _, body := call("후보 검증 만들기", "POST", verifications,
		map[string]string{"request_id": "role-routes-candidate-001", "evidence_digest": candidate.EvidenceDigest, "method": "llm/v1"}, 200); json.Unmarshal(body, &page) != nil {
		problems = append(problems, "후보 검증 만들기: JSON 아님")
	}
	var requestID int64
	for _, v := range page.Verifications {
		if v.RequestKey == "role-routes-candidate-001" {
			requestID, _ = strconv.ParseInt(v.ID, 10, 64)
		}
	}
	analysisDigest := ""
	if requestID > 0 {
		step("후보 분석 실행(준비 서비스)")
		selected, err := server.ReadCandidateSelectedContext(ctx, roles.runtime, requestID)
		if err != nil {
			problems = append(problems, fmt.Sprintf("후보 분석: 문맥 읽기(runtime) %v", err))
		} else if err := server.BeginCandidateAnalysis(ctx, roles.runtime, selected); err != nil {
			problems = append(problems, fmt.Sprintf("후보 분석: 시작(runtime) %v", err))
		} else {
			proposal := server.CandidateAnalysisProposal{Version: "selected/analysis-v1", CandidateID: candidateID,
				Claim: "합성 주장", NormalExplanation: "합성 정상 설명", ExistingCallRefs: []string{},
				BusinessQuestions: []string{"이 동작은 업무상 허용됩니까?"}, Actions: []server.CandidateProposedAction{}, Limitations: "합성"}
			if err := server.CompleteCandidateAnalysis(ctx, roles.runtime, selected, analysisProfile, proposal,
				diagnosisprep.ModelUsage{Requests: 1, UsageKnown: true}); err != nil {
				problems = append(problems, fmt.Sprintf("후보 분석: 완료 저장(runtime) %v", err))
			}
		}
		t.Logf("후보 분석 실행: SQL %v", roles.trace.statements("후보 분석 실행(준비 서비스)"))
		var analysis struct {
			Verifications []struct {
				ID       string `json:"id"`
				Analysis *struct {
					Digest string `json:"digest"`
				} `json:"analysis"`
			} `json:"verifications"`
		}
		if _, body := call("후보 검증 목록", "GET", verifications, nil, 200); json.Unmarshal(body, &analysis) == nil {
			for _, v := range analysis.Verifications {
				if v.ID == strconv.FormatInt(requestID, 10) && v.Analysis != nil {
					analysisDigest = v.Analysis.Digest
				}
			}
		}
		if analysisDigest == "" {
			analysisDigest = hex.EncodeToString(make([]byte, 32))
		}
		one := verifications + "/" + strconv.FormatInt(requestID, 10)
		call("후보 업무 답", "POST", one+"/answers", map[string]any{"analysis_digest": analysisDigest, "question_index": 1, "answer": "허용되지 않습니다"}, 200, 409)
		call("후보 행동 계획", "POST", one+"/plan", map[string]string{"analysis_digest": analysisDigest}, 200, 409)
		call("후보 결정", "POST", one+"/decision", map[string]string{"plan_digest": strings.Repeat("e", 64), "decision": "approved"}, 404, 409)
		call("후보 취소", "POST", one+"/cancel", map[string]string{"plan_digest": candidate.EvidenceDigest}, 200, 409)
	}
	// 분석 실행 중 실패 마감(준비 서비스): 다음 요청을 만들고 runtime이 시작 뒤 실패를 남긴다.
	page.Verifications = nil
	if _, body := call("후보 검증 만들기", "POST", verifications,
		map[string]string{"request_id": "role-routes-candidate-002", "evidence_digest": candidate.EvidenceDigest, "method": "llm/v1"}, 200); json.Unmarshal(body, &page) == nil {
		for _, v := range page.Verifications {
			if v.RequestKey == "role-routes-candidate-002" {
				id, _ := strconv.ParseInt(v.ID, 10, 64)
				step("후보 분석 실패 마감(준비 서비스)")
				if selected, err := server.ReadCandidateSelectedContext(ctx, roles.runtime, id); err != nil {
					problems = append(problems, fmt.Sprintf("후보 분석 실패: 문맥 읽기(runtime) %v", err))
				} else if err := server.BeginCandidateAnalysis(ctx, roles.runtime, selected); err != nil {
					problems = append(problems, fmt.Sprintf("후보 분석 실패: 시작(runtime) %v", err))
				} else if err := server.FailCandidateAnalysis(ctx, roles.runtime, id, "analysis_unavailable"); err != nil {
					problems = append(problems, fmt.Sprintf("후보 분석 실패: 마감(runtime) %v", err))
				}
				t.Logf("후보 분석 실패 마감: SQL %v", roles.trace.statements("후보 분석 실패 마감(준비 서비스)"))
			}
		}
	}

	// 범용 검증 세션(llm/v2): 관리 API(product_api)가 요청·업무 답·재검토 예약·취소를 쓰고 이력을 다시 만들어 읽는다. 모델 단계
	// 저장은 준비 서비스(product_runtime)다(합성 제안, 모델 송신 없음).
	t.Setenv(server.CandidateSessionEnableEnv, "1")
	page.Verifications = nil
	var sessionID int64
	if _, body := call("후보 검증 만들기", "POST", verifications,
		map[string]string{"request_id": "role-routes-session-001", "evidence_digest": candidate.EvidenceDigest, "method": "llm/v2"}, 200); json.Unmarshal(body, &page) == nil {
		for _, v := range page.Verifications {
			if v.RequestKey == "role-routes-session-001" {
				sessionID, _ = strconv.ParseInt(v.ID, 10, 64)
			}
		}
	}
	if sessionID > 0 {
		one := verifications + "/" + strconv.FormatInt(sessionID, 10)
		call("후보 세션 재검토", "POST", one+"/reassess", map[string]string{"review_digest": strings.Repeat("0", 64)}, 409)
		// 실행 역할의 예산 원장 예약(ReserveCandidateBudget)을 대신한다.
		if _, err := installer.ExecContext(ctx, `INSERT INTO diagnostic_candidate_budget_reservations
(request_id,task_id,evidence_digest,delegation_ref,installation_digest,requests,model_requests,input_tokens,output_tokens,cost_usd_micros,duration_seconds)
VALUES($1,$2,$3,'delegation-role-routes',$4,9,6,1000000,1000000,0,900)`, sessionID, row.ID, candidate.EvidenceDigest, candidate.EvidenceDigest); err != nil {
			t.Fatal(err)
		}
		hypothesis := &claimverify.Hypothesis{Version: claimverify.HypothesisVersion, Claim: "합성 주장", NormalHypothesis: "합성 정상 설명",
			Questions: []string{"이 동작은 업무상 허용됩니까?"},
			Facts: []claimverify.Fact{{ID: "marker", Statement: "s", Why: "w", ExpectUnderClaim: true,
				Predicate: claimverify.Predicate{Kind: claimverify.PredErrorSignal, Field: "stack_trace"}}}}
		sessionStep := func(proposal claimverify.RoundProposal) {
			step("후보 세션 모델 단계(준비 서비스)")
			begun, err := server.BeginCandidateSessionStep(ctx, roles.runtime, sessionID)
			if err != nil {
				problems = append(problems, fmt.Sprintf("후보 세션: 단계 시작(runtime) %v", err))
				return
			}
			view, err := server.ReadCandidateSession(ctx, roles.runtime, sessionID)
			if err != nil {
				problems = append(problems, fmt.Sprintf("후보 세션: 세션 읽기(runtime) %v", err))
				return
			}
			raw, _ := json.Marshal(proposal)
			out, err := server.DecideCandidateSessionStep(view, raw, claimverify.DefaultBudget(),
				server.CandidateSessionScope{Input: job.Input, Scope: *job.Scope}, time.Now())
			if err != nil {
				problems = append(problems, fmt.Sprintf("후보 세션: 결정 %v", err))
				return
			}
			if err := server.CompleteCandidateSessionStep(ctx, roles.runtime, begun, out, analysisProfile,
				diagnosisprep.ModelUsage{Requests: 1, UsageKnown: true}); err != nil {
				problems = append(problems, fmt.Sprintf("후보 세션: 단계 저장(runtime) %v", err))
			}
			t.Logf("후보 세션 모델 단계: SQL %v", roles.trace.statements("후보 세션 모델 단계(준비 서비스)"))
		}
		sessionStep(claimverify.RoundProposal{Version: claimverify.ProposalVersion, CandidateID: candidateID, Decision: claimverify.DecisionAsk,
			Reason: "business rule unknown", Hypothesis: hypothesis})
		var history struct {
			Verifications []struct {
				ID      string `json:"id"`
				Session *struct {
					ReviewDigest string `json:"review_digest"`
					Final        *struct {
						Verdict string `json:"verdict"`
					} `json:"final_verdict"`
				} `json:"session"`
			} `json:"verifications"`
		}
		reviewDigest := ""
		if _, body := call("후보 검증 목록", "GET", verifications, nil, 200); json.Unmarshal(body, &history) == nil {
			for _, v := range history.Verifications {
				if v.ID == strconv.FormatInt(sessionID, 10) && v.Session != nil {
					reviewDigest = v.Session.ReviewDigest
				}
			}
		}
		if reviewDigest == "" {
			problems = append(problems, "후보 세션: 이력에 검토 digest 없음")
			reviewDigest = strings.Repeat("0", 64)
		}
		call("후보 업무 답", "POST", one+"/answers", map[string]any{"review_digest": reviewDigest, "question_index": 1, "answer": "허용되지 않습니다"}, 200)
		call("후보 세션 재검토", "POST", one+"/reassess", map[string]string{"review_digest": reviewDigest}, 200)
		sessionStep(claimverify.RoundProposal{Version: claimverify.ProposalVersion, CandidateID: candidateID, Decision: claimverify.DecisionConclude,
			Reason: "answer alone does not decide", Conclusion: &claimverify.Conclusion{Verdict: claimverify.VerdictInsufficient,
				Reason: "no new observation", Sources: []claimverify.Ref{}}})
		concluded := false
		if _, body := call("후보 검증 목록", "GET", verifications, nil, 200); json.Unmarshal(body, &history) == nil {
			for _, v := range history.Verifications {
				concluded = concluded || v.ID == strconv.FormatInt(sessionID, 10) && v.Session != nil && v.Session.Final != nil &&
					v.Session.Final.Verdict == claimverify.VerdictInsufficient
			}
		}
		if !concluded {
			problems = append(problems, "후보 세션: 결론이 이력에 없음")
		}
		call("후보 취소", "POST", one+"/cancel", map[string]string{}, 409)
	}

	// 후보 정책 확인(access-policy, 계약 access-policy-confirmation §6): handler(serveCandidateAccessPolicy)의 DB 연결은 설치 DSN
	// 파일로만 열려(candidateDatabase) 이 시험이 handler째 부르지 못한다. handler가 부르는 SQL을 같은 product_runtime 연결로
	// 부른다: 후보·원래 관찰·회차 판독(GET·POST 공통)과 정책 답 뒤 선택 대기(e3/v1 step 1) 요청 조회(POST). 이 후보에는 e3/v1
	// 요청이 없어 예약은 일어나지 않는다. 정책 답 자체는 대상 정책 파일에 쓰여 DB 쓰기가 없다.
	step("후보 정책 확인 판독(준비 서비스)")
	if read, found, err := server.ReadCandidateAccessObservation(ctx, roles.runtime, row.ID, candidateID); err != nil || !found || read.Candidate.ID != candidateID {
		problems = append(problems, fmt.Sprintf("후보 정책 확인: 후보·원래 관찰 판독(runtime) found=%v %v", found, err))
	}
	(&urlPreparationRuntime{}).scheduleAccessReviewForCandidate(ctx, roles.runtime, row.ID, candidateID)
	t.Logf("후보 정책 확인 판독: SQL %v", roles.trace.statements("후보 정책 확인 판독(준비 서비스)"))

	problems = append(problems, productRouteBindingProblems(productRoleRouteTable, "TestProductRoutesInstalledRoles", calls, roles.trace.statements, productRouteTokens(t))...)
	if len(problems) > 0 {
		t.Errorf("경로 이상 %d건:\n%s", len(problems), strings.Join(problems, "\n"))
	}
	roles.requireNoRoleFailures(t)
}
