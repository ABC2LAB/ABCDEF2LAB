package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/exploration"
	"github.com/Autumn-27/artex/exploreboundary"
	"github.com/Autumn-27/artex/learnedlogin"
	"github.com/Autumn-27/artex/loginattempt"
	"github.com/Autumn-27/artex/server"
)

// 시험·보호된 Go 조립이 넣는 탐색 capability다. 제품은 설치된 대상 정책 파일(SHA-256 고정)의 exploration 블록으로
// 실제 경계·브라우저 샌드박스를 묶는다(product_exploration_host.go). URL·모델·환경 변수로는 켜지지 않는다.
type urlRuntimeHostCapabilities struct {
	Exploration       server.ExplorationPipelineFactory
	ExplorationLimits *exploration.Limits
}
type urlExplorationStageKey struct{}

func withURLExplorationStage(ctx context.Context, stage server.ExplorationStageFactory) context.Context {
	return context.WithValue(ctx, urlExplorationStageKey{}, stage)
}
func urlExplorationStageFrom(ctx context.Context) server.ExplorationStageFactory {
	stage, _ := ctx.Value(urlExplorationStageKey{}).(server.ExplorationStageFactory)
	return stage
}

// explorationRunBudget은 발급한 실행 정책(운영자 승인에 결속)에서 읽은 회차 대상 요청 수 N과 E③ 확정 몫이다.
type explorationRunBudget struct {
	Requests     uint64
	Confirmation uint64
}

// issuedExplorationRunBudget은 발급한 실행 정책에서 탐색 상한 계산에 쓸 N과 확정 몫을 읽는다.
func issuedExplorationRunBudget(runsDir, jobID string) (explorationRunBudget, error) {
	binding, err := openRunBinding(runsDir, jobID)
	if err != nil {
		return explorationRunBudget{}, err
	}
	out := explorationRunBudget{Requests: binding.policy.MaxRequests}
	if c := binding.policy.Limits.E3ConfirmationRequests; c != nil {
		out.Confirmation = *c
	}
	if err := binding.Close(); err != nil {
		return explorationRunBudget{}, err
	}
	return out, nil
}

// explorationRequestCap은 탐색이 쓸 수 있는 회차 대상 요청 수다. E③ 확정 몫(최대 N/4)을 먼저 떼고 나머지에 설치 비율을 곱한다
// (내림). 진단 E②는 N에서 탐색이 쓴 수를 뺀 나머지를 받고 그 안에서 확정 몫을 따로 잡아 두므로(e2proxy 확정 몫 예약) 탐색·진단·
// 확정의 합은 N을 넘지 않는다(2026-12-01 사용자 결정). 남는 몫이 없으면 0이다(탐색을 열지 않는다).
func explorationRequestCap(run explorationRunBudget, percent uint64) uint64 {
	if run.Requests == 0 || run.Confirmation >= run.Requests || percent == 0 || percent > explorationRequestShareMax {
		return 0
	}
	rest := run.Requests - run.Confirmation
	return rest/100*percent + rest%100*percent/100
}

func (b *urlPreparationRuntime) productExplorationOptions(l *urlLoadedProfile, e diagnosisprep.Execution, taskID string, flow *diagnosisflow.Controller, run explorationRunBudget) (server.ExplorationPipelineOptions, bool) {
	if b == nil || b.product == nil || l == nil || l.productTarget == nil || flow == nil {
		return server.ExplorationPipelineOptions{}, false
	}
	percent := uint64(explorationRequestShareDefault)
	if host := b.product.exploration; host != nil {
		percent = explorationRequestShare(host.requestSharePercent)
	}
	share := explorationRequestCap(run, percent)
	if share == 0 {
		return server.ExplorationPipelineOptions{}, false
	}
	requests := min(l.profile.Budget.Requests, l.productTarget.Target.Requests)
	if requests < 0 {
		requests = 0
	}
	if uint64(requests) > share {
		requests = int64(share)
	}
	timeout := time.Duration(l.policy.Runtime.WorkerTimeoutMS) * time.Millisecond
	seconds := min(l.profile.Budget.DurationSeconds, int64((timeout+time.Second-1)/time.Second))
	snapshot, _ := flow.Snapshot()
	limits := exploration.Limits{TimeBudgetSeconds: seconds, MaxRequests: uint64(requests), MaxConcurrency: l.policy.Limits.MaxConcurrent, MaxResponseBytes: int64(snapshot.Limits.MaxResponseBytes)}
	limits.MaxConcurrency = min(limits.MaxConcurrency, int(requests))
	if host := b.product.exploration; host != nil && b.hostCapabilities.ExplorationLimits == nil && l.launch.ModelExecutionMode == "openrouter" {
		// 외부 통신 승인 모드에서만 렌더링용 외부 자원 상한을 준다. 완전 로컬은 0이다(규칙 8).
		limits.MaxExternalRequests = host.maxExternalRequests
	}
	if b.hostCapabilities.ExplorationLimits != nil {
		approved := *b.hostCapabilities.ExplorationLimits
		limits.TimeBudgetSeconds = min(limits.TimeBudgetSeconds, approved.TimeBudgetSeconds)
		limits.MaxRequests = min(limits.MaxRequests, approved.MaxRequests)
		limits.MaxConcurrency = min(limits.MaxConcurrency, approved.MaxConcurrency)
		limits.MaxResponseBytes = min(limits.MaxResponseBytes, approved.MaxResponseBytes)
		limits.MaxExternalRequests = approved.MaxExternalRequests
	}
	mode := exploration.FullLocal
	if l.launch.ModelExecutionMode == "openrouter" {
		mode = exploration.ExternalAllowed
	}
	binding := exploration.Binding{SessionRef: "explore-" + rand.Text(), RunRef: "run-" + e.Job.ID, JobID: e.Job.ID, TaskID: taskID, TargetRef: l.productTarget.Target.ID, TargetRevision: l.productTarget.Target.Revision, WriteMode: exploration.ReadOnly, CommMode: mode, Limits: limits}
	maxDuration := min(timeout, time.Duration(limits.TimeBudgetSeconds)*time.Second)
	options := server.ExplorationPipelineOptions{Workflow: flow, Binding: binding, SourceDigest: e.Job.SourceDigest, TargetURL: e.Job.Input.TargetURL, ApprovedPaths: productExplorationPaths(e.Job), MaxTurns: l.policy.Runtime.MaxWorkerTurns, MaxDuration: maxDuration}
	// 탐색 에이전트도 등록 계정으로 브라우저에서 직접 로그인한다(사용자 결정 2026-11-26). 자격을 못 읽으면 탐색을 열지 않는다.
	credentials, err := l.explorationCredentials()
	if err != nil {
		return server.ExplorationPipelineOptions{}, false
	}
	options.Credentials = credentials
	if factory := b.hostCapabilities.Exploration; factory != nil {
		options.OpenHost = func(ctx context.Context, got exploration.Binding, w *agent.Worker) (server.ExplorationPipelineHost, error) {
			return factory(ctx, got, w)
		}
	} else if host := b.product.exploration; host != nil && b.product.targets != nil {
		// 설치 정책에 탐색 블록이 있으면 실제 경계·브라우저 샌드박스를 쓴다. 이 실행의 대상 기록·원본 digest·제외 경로로 묶는다.
		excluded := []string{}
		if e.Job.Input.ExcludedPaths != "" {
			excluded = strings.Split(e.Job.Input.ExcludedPaths, "\n")
		}
		options.RecordCapClose = func(call context.Context) {
			stateDir := filepath.Join(b.config.RunsDir, e.Job.ID, "state")
			if err := host.saveCapCloseObservations(call, stateDir, binding, e.Job.SourceDigest); err != nil {
				log.Printf("[first-diagnosis] 탐색 종료 관찰 기록을 확인하지 못함 (회차 %s): %v", e.Job.ID, err)
			}
		}
		options.OpenHost = host.factory(*l.productTarget, b.product.targets.current, e.Job.SourceDigest, excluded, limits.MaxResponseBytes, l.productConnection, productExplorationLogin(credentials))
	}

	return options, true
}

func (b *urlPreparationRuntime) productExplorationStage(l *urlLoadedProfile, e diagnosisprep.Execution, taskID string, flow *diagnosisflow.Controller, run explorationRunBudget) server.ExplorationStageFactory {
	// 작업대 '보낸 요청' 총계의 탐색 몫(url_target_requests.go). 탐색 단계가 없는 회차도 없음을 기록한다(기록이 없으면 모름).
	stateDir := filepath.Join(b.config.RunsDir, e.Job.ID, "state")
	options, ok := b.productExplorationOptions(l, e, taskID, flow, run)
	if !ok {
		recordExplorationStage(stateDir, explorationKnown(explorationNone, 0))
		return nil
	}
	// 회차 요약(진단 로그 request_split)에 실제로 준 탐색 상한을 남긴다.
	capped := func(r explorationRequestsRecord) explorationRequestsRecord {
		n := options.Binding.Limits.MaxRequests
		r.RequestCap = &n
		return r
	}
	return func(host *server.Server) server.E2HTTPExplorationStage {
		return func(ctx context.Context, task *server.Task) (server.ExplorationCharge, error) {
			if task == nil || task.ID != taskID {
				return server.ExplorationCharge{}, exploration.ErrBinding
			}
			// 탐색 경계 로그인 기록 인계는 확인되기 전까지 '넘겨받지 못함'이다. 경계를 열기 전에 표지를 쓰고 인계가 확인될 때만
			// 지운다(#969 동찬 리뷰 P2). 표지를 못 쓰면 진단이 탐색 실패 수를 알 수 없으므로 탐색을 열지 않는다(대상 송신 없음).
			tracked := b.explorationLoginTracked()
			if tracked && server.MarkLoginHistoryUnavailable(stateDir) != nil {
				log.Print("[first-diagnosis] 탐색 로그인 기록 인계 표지를 쓰지 못해 탐색을 열지 않음")
				return server.ExplorationCharge{Known: true}, errExplorationLoginHandover
			}
			recordExplorationStage(stateDir, capped(explorationRequestsRecord{Format: explorationRequestsFormat, State: explorationRunning}))
			result, err := host.RunExplorationPipeline(ctx, task, options)
			notRun := result.Status == "NOT_RUN"
			recordExplorationStage(stateDir, capped(explorationResultRecord(notRun, result.Charge.Known, result.Charge.Requests)))
			// 탐색 단계 로그인 시도 행을 회차 기록에 옮긴다. 진단 단계(E②)가 이 행으로 아이디별 연속 실패를 이어 센다(계약 §5).
			if tracked {
				b.recordExplorationLoginAttempts(ctx, stateDir, options.Binding, options.SourceDigest, options.Credentials, notRun,
					explorationOutcome{Status: result.Status, Reason: result.Reason})
			}
			return result.Charge, err
		}
	}
}

const capCloseObservationsFile = "exploration-cap-close.json"

type capCloseObservations struct {
	Binding      diagnosisflow.ExplorationBinding `json:"binding"`
	Reason       exploration.Reason               `json:"reason"`
	Observations []exploreboundary.Record         `json:"observations"`
}

// saveCapCloseObservations는 경계가 상한으로 닫힐 때까지 모은 행을 운영자용 회차 파일에만 쓴다.
func (h *productExplorationHost) saveCapCloseObservations(ctx context.Context, stateDir string, b exploration.Binding, digest string) error {
	flow := diagnosisflow.ExplorationBinding{SessionRef: b.SessionRef, RunRef: b.RunRef, JobID: b.JobID, TaskID: b.TaskID,
		TargetRef: b.TargetRef, TargetRevision: b.TargetRevision, SourceDigest: digest}
	reader := exploreboundary.ControlReader{Client: h.control, Binding: b, Flow: flow}
	rows, err := reader.CapCloseObservations(ctx)
	if err != nil || rows == nil {
		return err
	}
	data, err := json.Marshal(capCloseObservations{Binding: flow, Reason: exploration.CapExhausted, Observations: rows})
	if err != nil {
		return err
	}
	return writePrivateFileAtomic(filepath.Join(stateDir, capCloseObservationsFile), data)
}

// productExplorationPaths는 실행에 결속된 대상 승인 경로다(승인 기록 그대로, 순서 유지). 없으면 nil이다.
func productExplorationPaths(job diagnosisprep.Job) []string {
	if job.Scope == nil {
		return nil
	}
	return append([]string(nil), job.Scope.PathPrefixes...)
}

// productExplorationLogin은 탐색 경계의 로그인 시도 판정 설정이다. 계정이 없어도 판정한다(등록 밖 아이디도 연속 실패
// 상한을 받는다, 계약 §1). 자격은 진단 단계와 같은 실행 자료에서 읽은 것이다.
func productExplorationLogin(credentials []agent.E2HTTPAccountCredential) *exploreboundary.WireLogin {
	login := &exploreboundary.WireLogin{Accounts: []exploreboundary.WireLoginAccount{}, MaxConsecutiveFailures: productLoginConsecutiveFailures,
		MaxContrastProbes: productLoginContrastProbes, TokenMinBytes: productLoginTokenMinBytes}
	for _, c := range credentials {
		login.Accounts = append(login.Accounts, exploreboundary.WireLoginAccount{Label: c.Label, Username: c.Username, Password: c.Password})
	}
	return login
}

// errExplorationLoginHandover는 탐색 로그인 기록 인계 표지를 쓰지 못해 탐색을 열지 않은 경우다.
var errExplorationLoginHandover = errors.New("first-diagnosis: exploration login handover marker unavailable")

// explorationLoginTracked는 이 회차 탐색이 제품 탐색 경계(로그인 시도 판정·기록)를 쓰는지다. 외부 호스트 탐색은 경계 기록이
// 여기 없어 인계하지 않는다.
func (b *urlPreparationRuntime) explorationLoginTracked() bool {
	return b != nil && b.product != nil && b.product.exploration != nil && b.hostCapabilities.Exploration == nil
}

// recordExplorationLoginAttempts는 탐색 경계의 로그인 시도 행을 회차 상태 디렉터리 기록에 덧붙인다. 탐색이 경계를 열기 전에
// 끝났으면(NOT_RUN) 탐색 로그인이 없으므로 읽지 않고 인계를 확인한다.
func (b *urlPreparationRuntime) recordExplorationLoginAttempts(ctx context.Context, stateDir string, binding exploration.Binding, sourceDigest string, credentials []agent.E2HTTPAccountCredential, notRun bool, outcome explorationOutcome) {
	host := b.product.exploration
	var auth map[string]string
	// 계정별 탐색 범위(계약 multi-account-authorization §3)는 로그인 기록 인계와 따로 읽는다. 읽지 못하면 범위를 모르는 것으로
	// 남기고 인계·진단에는 영향을 주지 않는다. 경계를 열지 않은 탐색은 보낸 요청이 없다.
	defer func() {
		var coverage *exploreboundary.AccountCoverageReport
		if notRun {
			coverage = &exploreboundary.AccountCoverageReport{Accounts: []exploreboundary.AccountCoverage{}}
		} else {
			readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), explorationCloseTimeout)
			report, err := host.accountCoverage(readCtx, binding)
			cancel()
			if err != nil {
				log.Print("[first-diagnosis] 탐색 계정별 범위를 읽지 못함(범위 모름으로 남김)")
			} else {
				coverage = &report
			}
		}
		if err := writeLoginSummary(stateDir, buildLoginSummary(auth, credentials, coverage, outcome)); err != nil {
			log.Print("[first-diagnosis] 탐색 로그인 요약을 쓰지 못함")
		}
	}()
	read := func() ([]loginattempt.Row, uint64, error) {
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), explorationCloseTimeout)
		defer cancel()
		return host.loginAttempts(readCtx, binding)
	}
	if notRun {
		read = func() ([]loginattempt.Row, uint64, error) { return nil, 0, nil }
	}
	labels := make([]string, 0, len(credentials))
	for _, c := range credentials {
		labels = append(labels, c.Label)
	}
	if notRun {
		_, auth = handOverExplorationLogins(stateDir, read, labels, func([]loginattempt.Row) error {
			return learnedlogin.WriteExplorationEvidence(stateDir, learnedlogin.ExplorationEvidence{
				Schema: learnedlogin.ExplorationEvidenceSchema, RunRef: binding.RunRef, SessionRef: binding.SessionRef,
				JobID: binding.JobID, TaskID: binding.TaskID, TargetRef: binding.TargetRef,
				TargetRevision: binding.TargetRevision, SourceDigest: sourceDigest, Sends: []learnedlogin.ExplorationSend{},
			})
		})
		return
	}
	_, auth = handOverExplorationLogins(stateDir, read, labels, func(rows []loginattempt.Row) error {
		readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), explorationCloseTimeout)
		defer cancel()
		evidence, err := host.explorationLoginEvidence(readCtx, binding, sourceDigest, rows)
		if err != nil {
			return err
		}
		return learnedlogin.WriteExplorationEvidence(stateDir, evidence)
	})
}

// handOverExplorationLogins는 탐색 로그인 시도 행을 회차 기록에 덧붙이고, 모두 넘겼을 때만 인계 표지를 지운다. 읽기 실패·
// 상한으로 빠진 행·기록 쓰기 실패·표지 지우기 실패면 표지가 남아 진단 단계는 로그인 시도를 보내지 않는다(회차 공통 연속 실패
// 상한을 지킬 수 없으므로, #969 동찬 리뷰 P2). 일반 조회·감사 기록은 그대로다. 인계를 확인했으면 true다.
func handOverExplorationLogins(stateDir string, read func() ([]loginattempt.Row, uint64, error), labels []string, prepare ...func([]loginattempt.Row) error) (bool, map[string]string) {
	unavailable := func(why string) (bool, map[string]string) {
		log.Print("[first-diagnosis] 탐색 로그인 시도 기록을 넘겨받지 못함: " + why + "(진단 단계는 로그인 시도를 보내지 않음)")
		// 표지는 탐색 시작 때 썼다. 다시 써 두되 못 써도 시작 때 표지가 남아 있다.
		if server.MarkLoginHistoryUnavailable(stateDir) != nil {
			log.Print("[first-diagnosis] 탐색 로그인 기록 인계 실패 표지를 다시 쓰지 못함")
		}
		return false, nil
	}
	rows, omitted, err := read()
	if err != nil {
		return unavailable("경계 조회 실패")
	}
	if omitted > 0 {
		log.Printf("[first-diagnosis] 탐색 로그인 시도 행 %d개가 경계 상한으로 빠짐", omitted)
		return unavailable("행 빠짐")
	}
	if len(prepare) > 1 || len(prepare) == 1 && prepare[0](rows) != nil {
		return unavailable("독립 경계 근거 인계 실패")
	}
	if err := server.AppendLoginAttemptRows(stateDir, rows); err != nil {
		return unavailable("기록 쓰기 실패")
	}
	if server.ClearLoginHistoryUnavailable(stateDir) != nil {
		log.Print("[first-diagnosis] 탐색 로그인 기록 인계 표지를 지우지 못함(진단 단계는 로그인 시도를 보내지 않음)")
		return false, nil
	}
	// 표지 해제가 확인된 뒤에만 로그인 결과를 최종 요약으로 넘긴다. 실패 때 남은 파일이나 이전 요약은 신뢰하지 않는다.
	return true, loginattempt.AccountAuthOfRows(rows, labels)
}

// loginSummaryFile은 회차 상태 디렉터리의 탐색 로그인 요약(0600)이다(계약 model-login-attempts §6). 탐색 단계 행만으로 정한
// 계정별 결과를 남겨, 탐색이 대조를 못 세운 비율을 회차마다 본다(사용자 결정 2026-11-26). 화면 API에는 싣지 않는다.
// v2(docs/contracts/multi-account-authorization.md §3)는 v1의 exploration 칸을 그대로 두고, 계정별 역할·탐색 범위·탐색 상태를
// 더한다. 로그인 성공과 그 계정으로 실제 탐색했는지를 따로 적는다.
const (
	loginSummaryFile   = "login-summary.json"
	loginSummaryFormat = "abc2lab.login-summary/v2"
)

// 계정별 탐색 상태(계약 multi-account-authorization §3). 로그인 결과(exploration 칸·accounts[].auth)와 따로 본다.
const (
	// explorationAccountExplored는 확인된 로그인 세션으로 승인 대상에 요청을 보냈고 탐색이 정상으로 끝났다는 뜻이다.
	explorationAccountExplored = "explored"
	// explorationAccountPartial은 확인된 세션으로 탐색했지만 탐색이 상한·중지·장애로 일찍 끝났다는 뜻이다.
	explorationAccountPartial = "partially_explored"
	// explorationAccountUnconfirmed는 그 계정 세션으로 요청을 보냈지만 로그인 성공이 확인되지 않은 세션뿐이었다는 뜻이다.
	explorationAccountUnconfirmed = "explored_unconfirmed_session"
	// explorationAccountNotExplored는 그 계정 세션으로 보낸 요청이 없다는 뜻이다.
	explorationAccountNotExplored = "not_explored"
	// explorationAccountBudget은 탐색 상한에 닿아 그 계정 세션으로 보낸 요청 없이 끝났다는 뜻이다.
	explorationAccountBudget = "not_explored_budget"
	// explorationAccountNotRun은 탐색 경계가 열리지 않아 탐색이 실행되지 않았다는 뜻이다.
	explorationAccountNotRun = "exploration_not_run"
	// explorationAccountUnknown은 계정별 범위를 경계에서 읽지 못했다는 뜻이다(탐색했다고도 안 했다고도 하지 않는다).
	explorationAccountUnknown = "coverage_unknown"
	// loginSummaryAuthUnavailable은 탐색 로그인 기록 인계가 확인되지 않아 로그인 결과를 모른다는 뜻이다.
	loginSummaryAuthUnavailable = "history_unavailable"
)

type explorationOutcome struct {
	Status string
	Reason string
}

type loginSummary struct {
	Format      string            `json:"format"`
	Exploration map[string]string `json:"exploration"`
	// 아래는 v2 칸이다.
	ExplorationStatus string                         `json:"exploration_status,omitempty"`
	ExplorationReason string                         `json:"exploration_reason,omitempty"`
	CoverageKnown     bool                           `json:"coverage_known"`
	Accounts          map[string]loginSummaryAccount `json:"accounts,omitempty"`
	// Anonymous는 등록 계정 세션 없이 보낸 요청의 범위다(공개 영역).
	Anonymous *loginSummaryCoverage `json:"anonymous,omitempty"`
	// MixedSessions는 두 계정 이상의 세션을 함께 실은 요청 수다(어느 계정의 탐색으로도 세지 않음).
	MixedSessions uint64 `json:"mixed_sessions"`
}

type loginSummaryCoverage struct {
	Requests          uint64 `json:"requests"`
	ConfirmedRequests uint64 `json:"confirmed_requests"`
	Paths             uint64 `json:"paths"`
	PathsCapped       bool   `json:"paths_capped,omitempty"`
	Denied            uint64 `json:"denied"`
}

type loginSummaryAccount struct {
	// Role은 결속 때 동결한 운영자 역할 진술이다(없으면 칸 없음, 역할 모름).
	Role string `json:"role,omitempty"`
	// Auth는 탐색 로그인 결과(§4 account_auth 값, 인계 실패면 history_unavailable)다.
	Auth  string `json:"auth"`
	State string `json:"state"`
	loginSummaryCoverage
}

func writeLoginSummary(stateDir string, summary loginSummary) error {
	if stateDir == "" {
		return errPreparation
	}
	raw, err := json.Marshal(summary)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(stateDir, loginSummaryFile), append(raw, '\n'), 0o600)
}

// buildLoginSummary는 계정별 로그인 결과·역할·탐색 범위로 v2 요약을 만든다. auth가 nil이면 로그인 기록 인계가 확인되지 않은
// 것이고, coverage가 nil이면 경계에서 범위를 읽지 못한 것이다. 어느 쪽이든 모르는 것을 탐색 완료나 실패로 바꾸지 않는다.
func buildLoginSummary(auth map[string]string, credentials []agent.E2HTTPAccountCredential, coverage *exploreboundary.AccountCoverageReport, outcome explorationOutcome) loginSummary {
	out := loginSummary{Format: loginSummaryFormat, Exploration: map[string]string{}, ExplorationStatus: outcome.Status, ExplorationReason: outcome.Reason,
		CoverageKnown: coverage != nil, Accounts: map[string]loginSummaryAccount{}}
	byLabel := map[string]exploreboundary.AccountCoverage{}
	if coverage != nil {
		out.MixedSessions = coverage.MixedSessions
		for _, c := range coverage.Accounts {
			byLabel[c.Label] = c
		}
		if anon, ok := byLabel[""]; ok {
			out.Anonymous = &loginSummaryCoverage{Requests: anon.Requests, ConfirmedRequests: anon.ConfirmedRequests, Paths: anon.Paths, PathsCapped: anon.PathsCapped, Denied: anon.Denied}
		}
	}
	for label, v := range auth {
		out.Exploration[label] = v
	}
	for _, c := range credentials {
		a := loginSummaryAccount{Role: c.Role, Auth: loginSummaryAuthUnavailable}
		if v, ok := auth[c.Label]; ok {
			a.Auth = v
		}
		cov, seen := byLabel[c.Label]
		a.loginSummaryCoverage = loginSummaryCoverage{Requests: cov.Requests, ConfirmedRequests: cov.ConfirmedRequests, Paths: cov.Paths, PathsCapped: cov.PathsCapped, Denied: cov.Denied}
		a.State = explorationAccountState(coverage != nil, seen, cov, outcome)
		out.Accounts[c.Label] = a
	}
	return out
}

// explorationAccountState는 계정 하나의 탐색 상태다. 확인된 세션으로 보낸 요청이 있어야 탐색한 것으로 본다(로그인 성공만으로,
// 모델 주장만으로 탐색했다고 하지 않는다).
func explorationAccountState(known, seen bool, c exploreboundary.AccountCoverage, outcome explorationOutcome) string {
	switch {
	case outcome.Status == "NOT_RUN":
		return explorationAccountNotRun
	case !known:
		return explorationAccountUnknown
	case seen && c.ConfirmedRequests > 0 && outcome.Status == "COMPLETED":
		return explorationAccountExplored
	case seen && c.ConfirmedRequests > 0:
		return explorationAccountPartial
	case seen && c.Requests > 0:
		return explorationAccountUnconfirmed
	case outcome.Reason == string(exploration.CapExhausted):
		return explorationAccountBudget
	}
	return explorationAccountNotExplored
}
