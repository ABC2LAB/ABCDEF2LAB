//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2config"
	"github.com/Autumn-27/artex/e2host"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/server"
	"github.com/jackc/pgx/v5"
)

// accessReviewExecEndpoint는 후속 검토 실행이 부르는 준비 서비스 둘(원래 회차 소유 확인, 후보 예산 원장)만 갖는 가짜다.
// 예산은 잡은 횟수만 센다. 소유 확인은 원래 회차 작업 번호마다 같은 회차 판을 돌려준다.
type accessReviewExecEndpoint struct {
	mu       sync.Mutex
	jobs     map[string]diagnosisprep.Job
	reserved atomic.Int64
}

func (e *accessReviewExecEndpoint) Call(_ context.Context, r diagnosisprep.Request) (diagnosisprep.Response, error) {
	if r.Command != diagnosisprep.AuthorizeTask {
		return diagnosisprep.Response{}, diagnosisprep.ErrProtocol
	}
	e.mu.Lock()
	job, ok := e.jobs[r.TaskID]
	e.mu.Unlock()
	allowed := ok && r.Principal == "ARTEX"
	out := diagnosisprep.Response{Version: diagnosisprep.Version, RequestID: r.RequestID, Authorized: &allowed}
	if allowed {
		out.Job = &job
	}
	return out, nil
}

func (e *accessReviewExecEndpoint) ReserveCandidateBudget(context.Context, string, int64, string) error {
	e.reserved.Add(1)
	return nil
}

func (e *accessReviewExecEndpoint) FinishCandidateBudget(int64) {}

// accessReviewExecFixture는 executeAccessReview를 실제로 도는 제품 설치 하나다. DB는 설치 역할(product_runtime)로 열고, 대상
// DNS·TLS 확인만 가짜다. 원래 회차는 사용자 승인 모드(workbench) 회차다. 실행 설정의 E② Host 소켓은 제품 경로를 가리키지만
// 시험에는 Host가 없어, 발급·검사를 지난 실행은 시작 단계에서 실패로 끝난다(대상 송신 없음).
type accessReviewExecFixture struct {
	b        *urlPreparationRuntime
	roles    *productRoleDB
	endpoint *accessReviewExecEndpoint
	registry *productTargetRegistry
	target   diagnosisprep.ProductTarget
	runsDir  string
	job      diagnosisprep.Job
	runRef   string
	accounts map[string]string
}

const accessReviewExecJob = "job-review-source"

// newAccessReviewExecFixture는 roles DB를 쓰는 제품 설치를 만든다. hostSocket이 거짓이면 실행 설정에 E② Host 소켓이 없어
// 발급 정책의 E③ 목적 규칙이 없고 몫이 0이다(후속 검토 모양이 아닌 발급).
func newAccessReviewExecFixture(t *testing.T, roles *productRoleDB, profileID int64, hostSocket bool) *accessReviewExecFixture {
	t.Helper()
	// 설치 DSN 파일은 키=값 형식만 받는다(URL 형식은 거부). 시험 DB의 URL을 같은 접속 정보의 키=값으로 옮긴다.
	parsed, err := pgx.ParseConfig(roles.dsn["product_runtime"])
	if err != nil {
		t.Fatal(err)
	}
	quote := func(v string) string { return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(v) + "'" }
	runtimeDSN := fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable connect_timeout=5",
		quote(parsed.Host), parsed.Port, quote(parsed.User), quote(parsed.Password), quote(parsed.Database))
	f := newURLNegativeFixture(t)
	completeProductTemplateForTest(f)
	if err := os.WriteFile(f.launch.RuntimeDSNFile, []byte(runtimeDSN), 0600); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(parsed.Host, "/") {
		f.config.ProtectedEndpoints = append(f.config.ProtectedEndpoints,
			urlProtectedEndpoint{Host: parsed.Host, Port: int(parsed.Port), Addresses: []string{parsed.Host}})
	}
	f.launch.ModelProfileID = profileID
	if hostSocket {
		f.launch.E2HostSocket = e2host.ProductSocketPath
	}
	// 확정 몫은 실행 요청·시간의 일부라 요청 수와 시간이 실제 후속 검토 상한만큼은 있어야 한다(작으면 몫 0으로 발급된다).
	const requests, seconds = 100, accessReviewMaxSeconds
	profile := &f.config.Profiles[0]
	profile.Budget.Requests, profile.AggregateBudget.Requests = requests, requests
	profile.Budget.DurationSeconds, profile.AggregateBudget.DurationSeconds = seconds, seconds
	profile.ValidUntil = time.Now().UTC().Add(time.Hour)
	f.write()

	m := f.config.Profiles[0]
	m.TargetRef, m.ScopeRef, m.AllowPrivateTarget, m.Attestation = "", "", false, urlNonmutatingAttestation{}
	f.policy.Rules = f.policy.Rules[:0]
	m.PolicySHA256 = urlNegativeWrite(t, f.launch.HTTP.PolicyFile, f.policy)
	f.config.Profiles = nil
	// 되돌릴 수 있는 쓰기는 설치 정책의 워크플로가 허용할 때만 등록된다(쓰기 동의 있는 대상을 만들려면 필요).
	limits := &diagnosisflow.Limits{Format: diagnosisflow.Version, MaxPages: 2, MaxEndpoints: 32, MaxResponseBytes: 4096, AllowReversibleWrites: true}
	policyPath := filepath.Join(filepath.Dir(f.path), "review-target-policy.json")
	digest := urlNegativeWrite(t, policyPath, productTargetPolicy{Format: "abc2lab.product-target-policy/v1", AllowedPorts: []int{443},
		PrivateCIDRs: []string{"10.200.1.0/24"}, MaxRequests: requests, MaxTargets: 32, Workflow: limits})
	f.config.Product = &urlProductInstallation{Format: "abc2lab.product-runtime/v2", TargetPolicy: urlProtectedPin{File: policyPath, SHA256: digest},
		Models: []urlPreparationProfile{m}}
	urlNegativeWrite(t, f.path, f.config)
	cfg, pin, err := readURLInstallation(f.path)
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := newProductRuntime(cfg, pin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtime.targets.Close() })
	r := runtime.targets
	txt := map[string][]string{}
	r.lookupTXT = func(_ context.Context, name string) ([]string, error) { return txt[name], nil }
	r.lookupIP = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("10.200.1.10")}, nil
	}
	r.probe = func(context.Context, string, string, int) (string, time.Time, error) {
		return strings.Repeat("a", 64), time.Now().Add(time.Hour), nil
	}
	spec := targetTestSpec("owned.example.test")
	spec.URL, spec.PathPrefixes = "https://owned.example.test/app", []string{"/app"}
	spec.Methods, spec.ReversibleWrites = []string{"GET", "HEAD", "POST"}, true
	spec.Requests = requests
	target, err := r.register("ARTEX", spec)
	if err != nil {
		t.Fatal(err)
	}
	txt[target.ChallengeName] = []string{target.ChallengeValue}
	if target, err = r.approve(t.Context(), "ARTEX", target.ID); err != nil {
		t.Fatal(err)
	}
	login := diagnosisprep.TargetLogin{Method: "POST", Path: "/app/login", Format: "json", UsernameField: "email", PasswordField: "password", Cookies: []string{"session"}}
	if _, err := r.setTargetLogin("ARTEX", target.ID, login); err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{"tester-a", "tester-b"} {
		if _, err := r.registerAccount("ARTEX", target.ID, label); err != nil {
			t.Fatal(err)
		}
		if _, err := r.setAccountCredential("ARTEX", target.ID, label, diagnosisprep.AccountCredential{Username: "u-" + label, Password: "p-" + label}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.setAccountRole("ARTEX", target.ID, label, diagnosisprep.AccountRoleMember); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.putDeclaration("ARTEX", target.ID, target.Revision, readTestInput()); err != nil {
		t.Fatal(err)
	}

	// 원래 회차 결속 디렉터리: 관찰의 경로 틀과 요청 계정은 여기서 읽는다(정책 확인 화면과 같은 판).
	accounts := map[string]string{"tester-a": strings.Repeat("1", 64), "tester-b": strings.Repeat("2", 64)}
	liveRuns, _ := liveRunFixtureWith(t, nil, func(p *server.E2HTTPFilePolicy) {
		p.Auth.Accounts = []server.E2HTTPFileAuthAccount{
			{Label: "tester-a", Role: diagnosisprep.AccountRoleMember, Credential: server.E2HTTPFilePin{File: "a.json", SHA256: accounts["tester-a"]}},
			{Label: "tester-b", Role: diagnosisprep.AccountRoleMember, Credential: server.E2HTTPFilePin{File: "b.json", SHA256: accounts["tester-b"]}},
		}
	})
	if err := os.Rename(filepath.Join(liveRuns, liveJob), filepath.Join(cfg.RunsDir, accessReviewExecJob)); err != nil {
		t.Fatal(err)
	}
	job := diagnosisprep.Job{ID: accessReviewExecJob, Revision: 1, SourceDigest: strings.Repeat("a", 64),
		Input: diagnosisprep.Input{TargetURL: target.Origin + "/app", ProfileID: m.ID, DisplayName: "Review source", WorkflowMode: diagnosisflow.Manual},
		State: diagnosisprep.Completed, Phase: diagnosisprep.Report, PreparationStarted: true, Started: true,
		DrainComplete: true, ResultReady: true, AuthorityState: diagnosisprep.AuthorityConsumed,
		Scope: &diagnosisprep.Scope{TargetRef: target.ID, ScopeRef: "scope-" + target.ID, Origin: target.Origin,
			PathPrefixes: []string{"/app"}, Methods: []string{"GET", "HEAD", "POST"}, QueryPolicy: "any", BodyPolicy: "bounded",
			ApprovalMode: "installed_delegation", AttestationRef: "proof-" + target.ID,
			Budget:    diagnosisprep.Budget{Requests: requests, DurationSeconds: seconds},
			ExpiresAt: time.Now().UTC().Add(time.Hour)}}
	endpoint := &accessReviewExecEndpoint{jobs: map[string]diagnosisprep.Job{}}
	return &accessReviewExecFixture{
		b:     &urlPreparationRuntime{ctx: t.Context(), path: f.path, config: cfg, endpoint: endpoint, product: runtime},
		roles: roles, endpoint: endpoint, registry: r, target: target, runsDir: cfg.RunsDir, job: job,
		runRef: "run-" + accessReviewExecJob, accounts: accounts,
	}
}

// setWriteConsent는 대상 판의 쓰기 동의만 바꾼다(등록 화면의 동의 판). 빈 값은 동의 없음이다.
func (x *accessReviewExecFixture) setWriteConsent(t *testing.T, consent string) {
	t.Helper()
	x.registry.mu.Lock()
	defer x.registry.mu.Unlock()
	rec, ok := x.registry.records[x.target.ID]
	if !ok {
		t.Fatal("대상 기록 없음")
	}
	rec.WriteConsent = consent
	x.registry.records[x.target.ID] = rec
}

// requestReview는 원래 회차(사용자 승인 모드, 완료) 하나와 그 회차의 접근통제 후보·원래 관찰·후속 검토 요청(step 1)을 저장하고
// 요청 번호를 돌려준다. path는 원래 관찰의 객체 경로다(선언의 어느 종류 조회 틀에 맞는지가 계획을 정한다).
func (x *accessReviewExecFixture) requestReview(t *testing.T, path string) int64 {
	t.Helper()
	ctx := t.Context()
	installer := x.roles.installer
	row, err := installer.CreateTask("access review source", "stored records only", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	task := strconv.FormatInt(row.ID, 10)
	store := installer.Exploration(row.ExplorationID)
	intent, err := store.AddIntent(map[string]any{"description": "synthetic stored observation"}, 5, nil, "fixture")
	if err != nil {
		t.Fatal(err)
	}
	const callRef = "review-call"
	// 시도 번호는 회차 결속의 경로 틀 파일에서 요청마다 달라야 한다(같은 번호가 두 줄이면 경로 틀을 고르지 못한다).
	attempt := fmt.Sprintf("%x", sha256.Sum256([]byte(task+"\n"+path)))[:32]
	now := time.Now().UTC()
	evidence, err := json.Marshal(map[string]any{"tool_output": "synthetic response", "trusted": map[string]any{"classification": "completed",
		"execution": map[string]any{"scope": map[string]any{"TaskRef": task, "RunRef": x.runRef}, "intent_id": intent},
		"call": map[string]any{"call_ref": callRef, "intent_id": intent,
			"observations": []e2proxy.HTTPObservation{{Sequence: 1, AttemptRef: attempt, Method: "GET", Endpoint: path, ObservedAt: now}}}}})
	if err != nil {
		t.Fatal(err)
	}
	candidate := db.DiagnosticCandidate{TaskID: row.ID, IntentID: intent, RunRef: x.runRef, CallRef: callRef, VulnClass: "idor",
		Name: "다른 회원 객체 조회", Summary: "synthetic summary", Classification: "completed", Verification: "manual_review_required",
		EvidenceVersion: 1, EvidenceDigest: db.DiagnosticEvidenceDigest(string(evidence)), ObservedAt: now, Evidence: string(evidence)}
	candidateID, err := store.RecordDiagnosticCandidate(ctx, candidate)
	if err != nil {
		t.Fatal(err)
	}
	account := server.CandidateAccountRevision("tester-b", x.accounts["tester-b"])
	observation := candidateverify.StoredObservationV2{Source: candidateverify.SourceV2{CallRef: callRef, IntentID: intent, TaskRef: task, RunRef: x.runRef,
		Observation: e2proxy.HTTPObservation{Sequence: 1, AttemptRef: attempt, Method: "GET", Endpoint: path, StatusCode: 200, ObservedAt: now,
			RequestAuthContext: "cookie", RequestAccountRef: account}}}
	raw, err := json.Marshal(observation)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	// 회차 기록의 관찰 묶음 digest는 저장한 관찰 행 목록의 JSON digest다(저장 경로와 같은 계산).
	all, err := json.Marshal([]candidateverify.StoredObservationV2{observation})
	if err != nil {
		t.Fatal(err)
	}
	allSum := sha256.Sum256(all)
	policyRecord, _ := json.Marshal(map[string]any{"version": "selected/llm-v1", "task_id": row.ID, "run_ref": x.runRef})
	runRecord, _ := json.Marshal(map[string]any{"version": 1, "task_id": row.ID, "saved_at": now,
		"run": map[string]any{"phase": "closed", "outcome": "completed", "drain_complete": true, "run_ref": x.runRef},
		"verification": map[string]any{"version": "selected/llm-v1", "non_idor_confirmed": 0, "non_idor_negative": 0, "verification_pending": 1,
			"observations_stored": true, "observations_count": 1, "observations_digest": hex.EncodeToString(allSum[:]),
			"candidates": []map[string]any{{"candidate_id": candidateID, "evidence_digest": candidate.EvidenceDigest,
				"result": candidateverify.Result{Status: candidateverify.Insufficient, Reason: "selected_verification_required"}}}}})
	for origin, payload := range map[string][]byte{"diagnosis_verification_policy_v2": policyRecord, "first_diagnosis_run_v1": runRecord} {
		if _, err := installer.ExecContext(ctx, `INSERT INTO exploration_nodes(exploration_id,kind,state,origin,payload) VALUES($1,'fact','confirmed',$2,$3::jsonb)`,
			row.ExplorationID, origin, string(payload)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := installer.ExecContext(ctx, `INSERT INTO diagnostic_candidate_observations_v2(task_id,run_ref,call_ref,attempt_ref,source,source_digest) VALUES($1,$2,$3,$4,$5::jsonb,$6)`,
		row.ID, x.runRef, callRef, attempt, string(raw), hex.EncodeToString(sum[:])); err != nil {
		t.Fatal(err)
	}
	pattern, _ := json.Marshal(server.E2AttemptPatternRow{AttemptID: attempt, ObservedPath: path, QueryAbsent: true, DisplayVersion: server.E2AttemptObservedDisplayVersion,
		RequestAuthContext: "cookie", RequestAccountRef: account})
	patterns := filepath.Join(x.runsDir, accessReviewExecJob, "state", server.E2AttemptPatternsFile)
	file, err := os.OpenFile(patterns, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Write(append(pattern, '\n')); err != nil || file.Close() != nil {
		t.Fatal("경로 틀 기록 실패", err)
	}

	var id int64
	if err := installer.QueryRowContext(ctx, `INSERT INTO diagnostic_candidate_verification_requests(task_id,candidate_id,original_run_ref,original_evidence_version,original_evidence_digest,requester,request_key,method) VALUES($1,$2,$3,1,$4,'ARTEX',$5,$6) RETURNING id`,
		row.ID, candidateID, x.runRef, candidate.EvidenceDigest, "review-"+task, server.AccessReviewMethod).Scan(&id); err != nil {
		t.Fatal(err)
	}
	empty := sha256.Sum256([]byte("[]"))
	if _, err := installer.ExecContext(ctx, `INSERT INTO diagnostic_candidate_verification_events(request_id,step,process_state,reason,sources,sources_digest,rule_version) VALUES($1,1,'requested','selected_by_user','[]'::json,$2,'selected/e3-v1')`,
		id, hex.EncodeToString(empty[:])); err != nil {
		t.Fatal(err)
	}
	job := x.job
	job.TaskID = task
	x.endpoint.mu.Lock()
	x.endpoint.jobs[task] = job
	x.endpoint.mu.Unlock()
	return id
}

// accessReviewRun은 executeAccessReview 한 번의 결과다: 돌려준 값, 남은 요청 기록, 실패로 멈춘 단계 로그, 발급 정책.
type accessReviewRun struct {
	waiting  []string
	err      error
	step     int
	state    string
	reason   string
	stopped  []string
	reserved int64
	// executions는 이 요청으로 연 후속 실행 행 수다(실행 결속은 권한 발급 전에 남는다).
	executions int
	issued     *server.E2HTTPFilePolicy
}

func (x *accessReviewExecFixture) execute(t *testing.T, id int64) accessReviewRun {
	t.Helper()
	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	before := x.endpoint.reserved.Load()
	waiting, err := x.b.executeAccessReview(t.Context(), id)
	log.SetOutput(previous)
	out := accessReviewRun{waiting: waiting, err: err, reserved: x.endpoint.reserved.Load() - before}
	prefix := fmt.Sprintf("[access-review] 요청 %d 후속 검토 준비 실패: ", id)
	for _, line := range strings.Split(logs.String(), "\n") {
		if i := strings.Index(line, prefix); i >= 0 {
			out.stopped = append(out.stopped, strings.TrimSpace(line[i+len(prefix):]))
		}
	}
	var reason *string
	if err := x.roles.installer.QueryRowContext(t.Context(), `SELECT step,process_state,reason FROM diagnostic_candidate_verification_events WHERE request_id=$1 ORDER BY step DESC LIMIT 1`, id).
		Scan(&out.step, &out.state, &reason); err != nil {
		t.Fatal(err)
	}
	if reason != nil {
		out.reason = *reason
	}
	if err := x.roles.installer.QueryRowContext(t.Context(), `SELECT count(*) FROM diagnostic_candidate_access_review_executions WHERE request_id=$1`, id).Scan(&out.executions); err != nil {
		t.Fatal(err)
	}
	matches, _ := filepath.Glob(filepath.Join(x.runsDir, fmt.Sprintf("e3-review-%d-*", id), "policy.json"))
	if len(matches) == 1 {
		raw, err := os.ReadFile(matches[0])
		if err != nil {
			t.Fatal(err)
		}
		var issued server.E2HTTPFilePolicy
		if err := e2config.StrictJSON(raw, &issued); err != nil {
			t.Fatalf("발급 정책 읽기: %v", err)
		}
		out.issued = &issued
	}
	return out
}

// requireOpened는 읽기 계획이 원본 정책을 열고 발급 정책 검사까지 지났는지 본다. E② Host가 없으니 실행 시작에서 실패로 끝나고,
// 준비 단계 실패 로그는 없어야 한다(발급 정책 검사에서 멈췄다면 authority_check가 남는다).
func (x *accessReviewExecFixture) requireOpened(t *testing.T, got accessReviewRun) {
	t.Helper()
	if got.err == nil || len(got.stopped) != 0 || got.reserved != 1 || got.executions != 1 || got.step != 3 || got.state != "failed" ||
		got.issued == nil || got.issued.Workflow != nil || got.issued.ApprovalMode != e2proxy.ApprovalPreauthorizedScope ||
		got.issued.Limits.E3ConfirmationRequests == nil || *got.issued.Limits.E3ConfirmationRequests < 1 {
		t.Fatalf("읽기 계획이 발급·검사를 지나 실행 시작까지 가지 않음: %+v", got)
	}
}

// targetMethods는 발급 정책에서 목적 없는 대상 경로 규칙의 메서드를 모은다(E③·로그인 목적 규칙은 뺀다).
func targetMethods(p *server.E2HTTPFilePolicy, origin string) []string {
	var out []string
	for _, rule := range p.Rules {
		if rule.Purpose == "" && rule.Origin == origin {
			for _, method := range rule.Methods {
				if !slices.Contains(out, method) {
					out = append(out, method)
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

// executeAccessReview를 실제로 돌려 사용자 승인 원본 회차의 후속 검토가 승인 방식·쓰기 동의·발급 정책 검사를 실행 경로에서
// 지키는지 본다(#1164 민준 리뷰 B5~B8·D8). 원본 정책 열기(openAccessReviewFor)와 발급 정책 검사(checkAccessReviewAuthority)는
// 함수 단위 시험이 따로 있고, 여기서는 실행 경로가 실제 계획·대상 판을 넘기고 그 결과로 멈추는지를 본다. E② Host가 없어
// 실행은 발급·검사 뒤 시작 단계에서 실패로 끝난다(대상 송신 없음).
func TestExecuteAccessReviewUserApprovalSource(t *testing.T) {
	roles := newProductRoleDB(t, "access_review_exec")
	profileID, err := roles.installer.SaveProfile(&db.LLMProfile{Name: "access-review-exec", Format: "openai", BaseURL: "http://127.0.0.1:1/v1", Model: "synthetic-model"})
	if err != nil {
		t.Fatal(err)
	}
	x := newAccessReviewExecFixture(t, roles, profileID, true)

	t.Run("marker plan refused before budget", func(t *testing.T) {
		// 표식 종류(note)는 쓰기 동의가 있어야 준비된다. 사용자 승인 원본은 표식 확정을 열지 않는다.
		x.setWriteConsent(t, productWriteConsentAuto)
		got := x.execute(t, x.requestReview(t, "/app/notes/41"))
		if got.err != nil || len(got.waiting) != 0 || got.step != 2 || got.state != "failed" ||
			got.reason != server.AccessReviewReasonApprovalModeUnsupported || got.reserved != 0 || got.executions != 0 || got.issued != nil {
			t.Fatalf("표식 계획이 예산 전에 닫히지 않음: %+v", got)
		}
	})

	t.Run("read plan without auto write consent issues read methods only", func(t *testing.T) {
		x.setWriteConsent(t, "")
		got := x.execute(t, x.requestReview(t, "/app/orders/41"))
		x.requireOpened(t, got)
		if methods := targetMethods(got.issued, x.target.Origin); len(methods) == 0 || slices.ContainsFunc(methods, func(m string) bool { return m != "GET" && m != "HEAD" }) {
			t.Fatalf("쓰기 동의 없는 대상의 발급 규칙에 쓰기 메서드: %v", methods)
		}
	})

	t.Run("read plan with auto write consent keeps write methods", func(t *testing.T) {
		x.setWriteConsent(t, productWriteConsentAuto)
		got := x.execute(t, x.requestReview(t, "/app/orders/41"))
		x.requireOpened(t, got)
		if methods := targetMethods(got.issued, x.target.Origin); !slices.Contains(methods, "POST") {
			t.Fatalf("자동 모드 쓰기 동의 대상의 발급 규칙에서 쓰기 메서드가 빠짐: %v", methods)
		}
	})
}

// 후속 검토 실행은 모델 없는 프로그램 결속을 써야 한다. 검증 전용 계정이 발급 정책에 없으면
// 관리자·일반 회원 비교에 필요한 세션을 실행이 받을 수 없다.
func TestExecuteAccessReviewBindsVerificationOnlyAccount(t *testing.T) {
	roles := newProductRoleDB(t, "access_review_verification_only")
	profileID, err := roles.installer.SaveProfile(&db.LLMProfile{Name: "access-review-verification-only", Format: "openai", BaseURL: "http://127.0.0.1:1/v1", Model: "synthetic-model"})
	if err != nil {
		t.Fatal(err)
	}
	x := newAccessReviewExecFixture(t, roles, profileID, true)
	if _, err := x.registry.setAccountVerificationOnly("ARTEX", x.target.ID, "tester-b"); err != nil {
		t.Fatal(err)
	}
	got := x.execute(t, x.requestReview(t, "/app/orders/41"))
	x.requireOpened(t, got)
	labels := map[string]bool{}
	if got.issued.Auth != nil {
		for _, a := range got.issued.Auth.Accounts {
			labels[a.Label] = true
		}
	}
	if len(labels) != 2 || !labels["tester-a"] || !labels["tester-b"] {
		t.Fatalf("verification-only account missing from review policy: %v", labels)
	}
}

// 발급 정책 검사가 실패하면(E② Host 소켓 없는 설치라 E③ 몫이 0인 정책) 실행을 열지 않고 실패로 닫는다(#1164 민준 리뷰 D8).
// 검사 결과를 보지 않으면 실행 시작까지 가서 다른 이유로 실패하므로, 멈춘 단계 로그가 authority_check 하나인지로 가른다.
func TestExecuteAccessReviewStopsWhenIssuedPolicyIsNotReviewShaped(t *testing.T) {
	roles := newProductRoleDB(t, "access_review_exec_d8")
	profileID, err := roles.installer.SaveProfile(&db.LLMProfile{Name: "access-review-exec", Format: "openai", BaseURL: "http://127.0.0.1:1/v1", Model: "synthetic-model"})
	if err != nil {
		t.Fatal(err)
	}
	x := newAccessReviewExecFixture(t, roles, profileID, false)
	got := x.execute(t, x.requestReview(t, "/app/orders/41"))
	if got.err == nil || got.issued == nil || got.issued.Limits.E3ConfirmationRequests == nil || *got.issued.Limits.E3ConfirmationRequests != 0 {
		t.Fatalf("E③ 몫 없는 정책이 발급되지 않음: %+v", got)
	}
	if !slices.Equal(got.stopped, []string{"authority_check"}) || got.step != 3 || got.state != "failed" || got.executions != 1 {
		t.Fatalf("발급 정책 검사 실패 뒤에도 실행이 열림: %+v", got)
	}
}
