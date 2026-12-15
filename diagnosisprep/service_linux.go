//go:build linux

package diagnosisprep

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"os"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/artex/diagnosis"
)

// C34: 메모리·복원 시험과 128 MiB 입력 상한을 함께 둔다.
const maxJobs = 8192

type storedInspection struct {
	Scope              *Scope `json:"scope,omitempty"`
	ReasonCode         string `json:"reason_code,omitempty"`
	InstallationDigest string `json:"installation_digest,omitempty"`
	DelegationRef      string `json:"delegation_ref,omitempty"`
	MaxRuns            int64  `json:"max_runs"`
	AggregateBudget    Budget `json:"aggregate_budget"`
}

func storeInspection(i Inspection) storedInspection {
	return storedInspection{i.Scope, i.ReasonCode, i.InstallationDigest, i.DelegationRef, i.MaxRuns, i.AggregateBudget}
}
func (i storedInspection) runtime() Inspection {
	return Inspection{Scope: i.Scope, ReasonCode: i.ReasonCode, InstallationDigest: i.InstallationDigest, DelegationRef: i.DelegationRef, MaxRuns: i.MaxRuns, AggregateBudget: i.AggregateBudget}
}

type receipt struct {
	ExecutionEvidenceVersion uint8  `json:"execution_evidence_version,omitempty"`
	RecoveryWitnessBootID    string `json:"recovery_witness_boot_id,omitempty"`
	ExecutionBootID          string `json:"execution_boot_id,omitempty"`
	// 실행을 시작한 준비 서비스가 PID 1이던 init 인스턴스(PID namespace + 시작 tick)다.
	// 컨테이너 재시작 복구 증거로만 쓴다(C04).
	ExecutionInitInstance     string           `json:"execution_init_instance,omitempty"`
	ExecutionReturned         bool             `json:"execution_returned,omitempty"`
	ResourcesRecovered        bool             `json:"resources_recovered,omitempty"`
	ExternalTransferConfirmed bool             `json:"external_transfer_confirmed,omitempty"`
	Principal                 string           `json:"principal"`
	CreateKey                 string           `json:"create_key"`
	StartKey                  string           `json:"start_key,omitempty"`
	Inspection                storedInspection `json:"inspection"`
	Job                       Job              `json:"job"`
	// OperatorRelease는 멈춘 작업 해제 감사 기록이다(C04, release_linux.go). 한번 붙으면 지우지 않는다.
	OperatorRelease *ReleaseRecord `json:"operator_release,omitempty"`
}
type executionHandle struct {
	cancel context.CancelFunc
	done   chan struct{}
}
type Service struct {
	mu      sync.Mutex
	ctx     context.Context
	cancel  context.CancelFunc
	backend Backend
	journal *journal
	jobs    map[string]receipt
	// 확인 시각 전용의 신뢰된 프로세스 시계다. RPC·환경 변수로 지정하지 않는다.
	now        func() time.Time
	executions map[string]executionHandle
	// Candidate work has its own immutable DB reservation, counted with Start.
	// This live gate prevents Start from racing an in-progress follow-up.
	candidateActive map[int64]bool
	// 이 서비스가 PID 1일 때만 채운다. 비어 있으면 init 증거를 쓰지도 남기지도 않는다.
	initInstance string
	// boot는 이 서비스가 읽은 boot ID다. 해제 완료 증거(release_linux.go)에 쓴다.
	boot string
	// 멈춘 작업 해제(C04): 활동 없음 기준, 영수증 마지막 갱신 시각, 재시작 요청. releaseClock은 해제 근거 전용 시계라
	// 실행 시각 확인(now)의 호출 횟수·의미를 바꾸지 않는다.
	releaseClock func() time.Time
	quiet        time.Duration
	updatedAt    map[string]time.Time
	restart      chan struct{}
	restartOnce  sync.Once
	restartGrace time.Duration
	closed       bool
	failed       bool
	released     bool
}

func sourceDigest(input Input, installation string) string { return SourceDigest(input, installation) }
func cloneReceipt(r receipt) receipt {
	raw, _ := json.Marshal(r)
	var copy receipt
	_ = json.Unmarshal(raw, &copy)
	return copy
}
func sameInspection(a, b storedInspection) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}
func inspectionOK(i Inspection) bool {
	if !validScope(i.Scope) || (i.ReasonCode != "" && !reasonPattern.MatchString(i.ReasonCode)) {
		return false
	}
	if i.Scope == nil {
		return i.InstallationDigest == "" || digestPattern.MatchString(i.InstallationDigest)
	}
	return digestPattern.MatchString(i.InstallationDigest) && reference.MatchString(i.DelegationRef) && i.MaxRuns > 0 && validBudget(i.AggregateBudget) && withinBudget(Budget{}, i.Scope.Budget, i.AggregateBudget)
}
func withinBudget(used, add, limit Budget) bool {
	a := []int64{used.Requests, used.ModelRequests, used.InputTokens, used.OutputTokens, used.CostUSDMicros, used.DurationSeconds}
	b := []int64{add.Requests, add.ModelRequests, add.InputTokens, add.OutputTokens, add.CostUSDMicros, add.DurationSeconds}
	c := []int64{limit.Requests, limit.ModelRequests, limit.InputTokens, limit.OutputTokens, limit.CostUSDMicros, limit.DurationSeconds}
	for n := range a {
		if a[n] < 0 || b[n] < 0 || c[n] < 0 || a[n] > c[n] || b[n] > c[n]-a[n] {
			return false
		}
	}
	return true
}
func addBudget(a, b Budget) Budget {
	return Budget{a.Requests + b.Requests, a.ModelRequests + b.ModelRequests, a.InputTokens + b.InputTokens, a.OutputTokens + b.OutputTokens, a.CostUSDMicros + b.CostUSDMicros, a.DurationSeconds + b.DurationSeconds}
}

// New는 보호된 설치 루트만 받는다. 이전 실행을 다시 호출하거나 권위를 재발급하지 않는다.
func New(ctx context.Context, root string, backend Backend) (*Service, error) {
	return newServiceForBoot(ctx, root, backend, executionBootID())
}

func newServiceForBoot(ctx context.Context, root string, backend Backend, boot string) (*Service, error) {
	return newServiceForBootWithCompactionHook(ctx, root, backend, boot, nil)
}

// hook는 시험에서만 전달하며 제품 설정이나 RPC에 노출하지 않는다.
func newServiceForBootWithCompactionHook(ctx context.Context, root string, backend Backend, boot string, hook compactionHook) (*Service, error) {
	return newServiceForRuntime(ctx, root, backend, boot, serviceInitInstance(), hook)
}

// boot·initInstance는 실제 커널 값을 읽어 넘긴다. 시험만 모의 값을 넘기며 RPC·설정으로 받지 않는다.
func newServiceForRuntime(ctx context.Context, root string, backend Backend, boot, initInstance string, hook compactionHook) (*Service, error) {
	if initInstance != "" && !initInstancePattern.MatchString(initInstance) {
		return nil, ErrProtocol
	}
	if ctx == nil || ctx.Err() != nil || backend == nil {
		return nil, ErrProtocol
	}
	j, records, err := openPreparationJournal(root)
	if err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithCancel(ctx)
	s := &Service{ctx: lifetime, cancel: cancel, backend: backend, journal: j, jobs: map[string]receipt{}, executions: map[string]executionHandle{}, candidateActive: map[int64]bool{}, now: time.Now, initInstance: initInstance,
		boot: boot, quiet: DefaultReleaseQuiet, updatedAt: map[string]time.Time{}, restart: make(chan struct{}), restartGrace: restartResponseGrace, releaseClock: time.Now}
	fail := func() (*Service, error) { cancel(); _ = j.close(); return nil, errStorage }
	jobs, err := replayPreparationReceipts(ctx, records, j.snapshotCount)
	if err != nil {
		return fail()
	}
	s.jobs = jobs
	// 재시작 전 갱신 시각은 모른다. 기동 시각을 갱신 시각으로 두어 활동 없음 기준을 다시 센다(보수적).
	for id := range jobs {
		s.updatedAt[id] = s.releaseClock()
	}
	if len(records) > len(jobs) {
		snapshots, err := preparationSnapshots(jobs)
		if err != nil {
			return fail()
		}
		err = j.compact(ctx, snapshots, func(candidate []json.RawMessage, count int) error {
			restored, err := replayPreparationReceipts(ctx, candidate, count)
			if err != nil || !reflect.DeepEqual(restored, jobs) {
				return errStorage
			}
			return nil
		}, hook)
		if err != nil {
			if errors.Is(err, errCompactionValidation) || ctx.Err() != nil || j.poisoned || !j.current() {
				return fail()
			}
			log.Print("준비 기록: 압축을 보류하고 검증된 이전 저널로 기동합니다")
		}
	}
	if j.snapshotCount > 0 && j.blockLegacyReader(nil) != nil {
		return fail()
	}
	records = nil
	// 실행 중단의 결과를 추정하지 않는다. 저장된 사실을 유지하고 재실행을 금지한다.
	for id, r := range s.jobs {
		if active(r.Job.State) {
			r.Job = interruptedJob(r.Job, "service_interrupted")
			if err := s.save(r); err != nil {
				return fail()
			}
			s.jobs[id] = r
		}
	}
	// 이전 계약에서 정상 마감+drain은 새 시작을 막지 않았다. 구 형식만 그 의미를 보존한다.
	// 새 실행은 증거 버전을 저장하므로 boot를 못 읽어도 구 형식으로 잘못 복원하지 않는다.
	for _, r := range s.jobs {
		if r.StartKey != "" && r.ExecutionEvidenceVersion == 0 && r.ExecutionBootID == "" && terminal(r.Job.State) && r.Job.DrainComplete && !r.ExecutionReturned {
			r.ExecutionReturned = true
			if s.save(r) != nil {
				return fail()
			}
		}
	}
	// 호스트 재부팅은 이전 커널의 실행·소켓·자식 프로세스가 종료된 증거다.
	// 서비스/컨테이너 재시작만으로는 같은 boot ID이므로 자원 마감을 추정하지 않는다.
	for _, r := range s.jobs {
		if r.StartKey == "" || r.ExecutionReturned && (r.Job.DrainComplete || r.ResourcesRecovered) || !bootIDPattern.MatchString(boot) {
			continue
		}
		// 운영자 해제를 기다리는 기록은 init·boot 증거에 더해 탐색 경계 세션 없음까지 확인한 뒤에 푼다(completeReleasesLocked).
		if r.OperatorRelease != nil && r.OperatorRelease.Pending() {
			continue
		}
		proofBoot := r.ExecutionBootID
		if proofBoot == "" {
			// 구 형식은 과거의 실행 boot를 추정하지 않는다. 현재 미확인 자원을 관찰한 boot만 저장한다.
			if r.RecoveryWitnessBootID == "" {
				r.RecoveryWitnessBootID = boot
				if s.save(r) != nil {
					return fail()
				}
			}
			proofBoot = r.RecoveryWitnessBootID
		}
		if proofBoot != boot && (!r.ExecutionReturned || !r.Job.DrainComplete && !r.ResourcesRecovered) {
			r.ExecutionReturned, r.ResourcesRecovered = true, true
			if s.save(r) != nil {
				return fail()
			}
			continue
		}
		// 같은 boot의 컨테이너 재시작(C04): 실행 서비스가 PID 1이던 PID namespace는 init 종료와 함께
		// 커널이 남은 프로세스를 모두 죽인다. 지금 다른 init 인스턴스가 배타 저널 잠금을 쥐었으면 그 init은
		// 끝났다(PID 1 서비스는 미마감 기록이 있으면 종료 때 잠금을 프로세스 종료까지 놓지 않는다).
		// namespace 번호는 재시작 뒤 재사용되므로(docker restart에서 실측) init 시작 tick과 묶어 비교한다.
		// 결과·감사 성공으로 해석하지 않고 새 시작 잠금만 푼다. tick은 같은 boot 안에서만 비교한다.
		// 준비 namespace 안의 E② 실행 자원만 증명한다. 다른 컨테이너(탐색 브라우저·경계)의 세션 종료는 아니다.
		if r.ExecutionInitInstance != "" && r.ExecutionBootID == boot && s.initInstance != "" && s.initInstance != r.ExecutionInitInstance {
			r.ExecutionReturned, r.ResourcesRecovered = true, true
			if s.save(r) != nil {
				return fail()
			}
			log.Print("진단 준비: 이전 컨테이너 init의 종료를 확인해 새 시작 잠금을 풉니다")
		}
	}
	s.mu.Lock()
	s.completeReleasesLocked(ctx)
	s.mu.Unlock()
	return s, nil
}

var bootIDPattern = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)

// /proc/<pid>/stat에서 comm 괄호 뒤 starttime(전체 22번째 칸)의 위치다. 괄호 뒤는 3번째 칸부터 센다.
const statStartTimeField = 22 - 3

// serviceInitInstance는 이 프로세스가 자기 PID namespace의 init(PID 1)일 때만 인스턴스를 돌려준다.
// init이 아니면 프로세스 종료가 자식 종료를 뜻하지 않으므로 증거로 쓰지 않는다.
func serviceInitInstance() string {
	if os.Getpid() != 1 {
		return ""
	}
	namespace, err := os.Readlink("/proc/self/ns/pid")
	if err != nil {
		return ""
	}
	stat, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		return ""
	}
	end := strings.LastIndexByte(string(stat), ')')
	if end < 0 {
		return ""
	}
	fields := strings.Fields(string(stat[end+1:]))
	if len(fields) <= statStartTimeField {
		return ""
	}
	value := namespace + "@" + fields[statStartTimeField]
	if !initInstancePattern.MatchString(value) {
		return ""
	}
	return value
}

// unresolvedExecution은 실제 반환과 자원 마감 증거가 모두 없는 시작 기록이 있는지 본다.
func (s *Service) unresolvedExecution() bool {
	for _, r := range s.jobs {
		if r.StartKey != "" && (!r.ExecutionReturned || !r.Job.DrainComplete && !r.ResourcesRecovered) {
			return true
		}
	}
	return false
}

func executionBootID() string {
	raw, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	value := strings.TrimSpace(string(raw))
	if err != nil || !bootIDPattern.MatchString(value) {
		return ""
	}
	return value
}
func validReceiptChange(old, next receipt) bool {
	if old.StartKey != "" && old.ExecutionEvidenceVersion != next.ExecutionEvidenceVersion {
		return false
	}
	if old.RecoveryWitnessBootID != "" && old.RecoveryWitnessBootID != next.RecoveryWitnessBootID {
		return false
	}
	if old.StartKey != "" && (old.ExecutionBootID != next.ExecutionBootID || old.ExecutionInitInstance != next.ExecutionInitInstance) {
		return false
	}
	if old.ExecutionReturned && !next.ExecutionReturned || old.ResourcesRecovered && !next.ResourcesRecovered {
		return false
	}
	if !validReleaseChange(old, next) {
		return false
	}
	if old.Principal != next.Principal || old.CreateKey != next.CreateKey || old.Job.ID != next.Job.ID || (next.Job.Revision != old.Job.Revision+1 && !(reflect.DeepEqual(old.Job, next.Job) && (old.ExecutionReturned != next.ExecutionReturned || old.ResourcesRecovered != next.ResourcesRecovered || old.RecoveryWitnessBootID != next.RecoveryWitnessBootID || !reflect.DeepEqual(old.OperatorRelease, next.OperatorRelease)))) || old.Job.Input != next.Job.Input {
		return false
	}
	if old.StartKey != "" {
		if old.ExternalTransferConfirmed != next.ExternalTransferConfirmed || old.StartKey != next.StartKey || old.Job.SourceDigest != next.Job.SourceDigest || !sameInspection(old.Inspection, next.Inspection) || !monotonic(old.Job, next.Job) {
			return false
		}
		if terminal(old.Job.State) || old.Job.State == Unknown {
			return reflect.DeepEqual(old.Job, next.Job) && (!next.ResourcesRecovered || next.ExecutionReturned)
		}
	}
	return true
}
func (s *Service) save(r receipt) error {
	raw, err := json.Marshal(r)
	if err != nil || s.failed || s.released {
		return errStorage
	}
	if err = s.journal.append(raw); err != nil {
		s.failed = true
		s.cancel()
		return errStorage
	}
	s.jobs[r.Job.ID] = cloneReceipt(r)
	s.updatedAt[r.Job.ID] = s.releaseClock()
	return nil
}
func responseError(r Request, code string) Response {
	return Response{Version: Version, RequestID: r.RequestID, Error: code}
}

// busyResponse는 새 시작 거절(busy)에 고정 사유를 붙인다. 사유를 고르지 못하면 busy만 준다.
func busyResponse(r Request, reason string) Response {
	out := responseError(r, "busy")
	if ValidBusyReason(reason) {
		out.BusyReason = reason
	}
	return out
}
func responseJob(r Request, j Job) Response {
	copy := cloneReceipt(receipt{Job: j}).Job
	return Response{Version: Version, RequestID: r.RequestID, Job: &copy}
}
func (s *Service) Call(ctx context.Context, r Request) (Response, error) {
	if ValidateRequest(r) != nil {
		return responseError(r, "invalid_request"), nil
	}
	if ctx == nil || ctx.Err() != nil {
		return Response{}, ErrUnavailable
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failed || s.released {
		return responseError(r, "unavailable"), nil
	}
	if s.closed || s.ctx.Err() != nil {
		return responseError(r, "service_closed"), nil
	}
	if ctx.Err() != nil {
		return Response{}, ErrUnavailable
	}
	switch r.Command {
	case ListRuns:
		return s.listRunsLocked(ctx, r), nil
	case Catalog:
		profiles, err := s.backend.Profiles(ctx, r.Principal)
		if err != nil {
			return responseError(r, "unavailable"), nil
		}
		res := Response{Version: Version, RequestID: r.RequestID, Profiles: profiles}
		if ValidateResponse(r, res) != nil {
			return responseError(r, "unavailable"), nil
		}
		return res, nil
	case Create:
		input, _ := CanonicalInput(*r.Input)
		for _, existing := range s.jobs {
			if existing.Principal == r.Principal && existing.CreateKey == r.IdempotencyKey {
				if existing.Job.Input != input {
					return responseError(r, "idempotency_conflict"), nil
				}
				return responseJob(r, existing.Job), nil
			}
		}
		if len(s.jobs) >= maxJobs {
			return responseError(r, "capacity"), nil
		}
		// 새 점검은 이전 점검의 시험 계정 자격을 쓰지 않는다. Inspect가 결속을 고르기 전에 지운다.
		if preparer, ok := s.backend.(NewInspectionPreparer); ok {
			if err := preparer.PrepareNewInspection(ctx, r.Principal, input); err != nil {
				return responseError(r, "unavailable"), nil
			}
		}
		inspect, err := s.backend.Inspect(ctx, r.Principal, input)
		if err != nil || !inspectionOK(inspect) {
			return responseError(r, "unavailable"), nil
		}
		var entropy [16]byte
		if _, err := rand.Read(entropy[:]); err != nil {
			return responseError(r, "unavailable"), nil
		}
		job := Job{ID: "prep-" + hex.EncodeToString(entropy[:]), Revision: 1, SourceDigest: sourceDigest(input, inspect.InstallationDigest), Input: input, State: AwaitingApproval, Phase: DraftPhase, ReasonCode: inspect.ReasonCode, Scope: inspect.Scope, AuthorityState: AuthorityNotIssued}
		if inspect.Scope != nil && inspect.ReasonCode == "" && inspect.Scope.ExpiresAt.After(time.Now()) {
			job.State = Ready
		} else if job.ReasonCode == "" {
			job.ReasonCode = "approval_required"
		}
		record := receipt{Principal: r.Principal, CreateKey: r.IdempotencyKey, Job: job, Inspection: storeInspection(inspect)}
		if err := s.save(record); err != nil {
			return responseError(r, "unavailable"), nil
		}
		return responseJob(r, job), nil
	case Lookup:
		for _, j := range s.jobs {
			if j.Principal == r.Principal && j.CreateKey == r.IdempotencyKey {
				return responseJob(r, j.Job), nil
			}
		}
		return responseError(r, "not_found"), nil
	case AuthorizeTask:
		allowed := false
		var owned *Job
		for _, j := range s.jobs {
			if j.Principal == r.Principal && j.Job.TaskID == r.TaskID {
				allowed = true
				copy := cloneReceipt(j).Job
				owned = &copy
				break
			}
		}
		return Response{Version: Version, RequestID: r.RequestID, Authorized: &allowed, Job: owned}, nil
	case ReleaseStatus:
		s.completeReleasesLocked(ctx)
		view := s.releaseViewLocked()
		view.E2HostRecoveryRequired = s.e2HostRecoveryRequired(ctx)
		return Response{Version: Version, RequestID: r.RequestID, Release: &view}, nil
	}
	record, exists := s.jobs[r.JobID]
	if !exists || record.Principal != r.Principal {
		return responseError(r, "not_found"), nil
	}
	switch r.Command {
	case Status:
		return responseJob(r, record.Job), nil
	case Validate:
		if r.ExpectedRevision != record.Job.Revision {
			return responseError(r, "revision_conflict"), nil
		}
		if record.StartKey != "" {
			return responseJob(r, record.Job), nil
		}
		inspect, err := s.backend.Inspect(ctx, r.Principal, record.Job.Input)
		if err != nil || !inspectionOK(inspect) {
			return responseError(r, "unavailable"), nil
		}
		next := cloneReceipt(record)
		next.Inspection = storeInspection(inspect)
		next.Job.Scope = inspect.Scope
		next.Job.SourceDigest = sourceDigest(next.Job.Input, inspect.InstallationDigest)
		next.Job.ReasonCode = inspect.ReasonCode
		next.Job.State = AwaitingApproval
		if inspect.Scope != nil && inspect.ReasonCode == "" && inspect.Scope.ExpiresAt.After(time.Now()) {
			next.Job.State = Ready
		} else if next.Job.ReasonCode == "" {
			next.Job.ReasonCode = "approval_required"
		}
		if !sameInspection(record.Inspection, next.Inspection) || !reflect.DeepEqual(record.Job, next.Job) {
			next.Job.Revision++
			if err := s.save(next); err != nil {
				return responseError(r, "unavailable"), nil
			}
		}
		return responseJob(r, next.Job), nil
	case Start:
		for _, other := range s.jobs {
			if other.Principal == r.Principal && other.StartKey == r.IdempotencyKey && other.Job.ID != record.Job.ID {
				return responseError(r, "idempotency_conflict"), nil
			}
		}
		if record.StartKey != "" {
			if record.StartKey != r.IdempotencyKey {
				return responseError(r, "idempotency_conflict"), nil
			}
			return responseJob(r, record.Job), nil
		}
		if record.Job.Revision != r.ExpectedRevision {
			return responseError(r, "revision_conflict"), nil
		}
		if record.Job.State != Ready || record.Job.Scope == nil {
			return responseError(r, "approval_required"), nil
		}
		inspect, err := s.backend.Inspect(ctx, r.Principal, record.Job.Input)
		if err != nil || !inspectionOK(inspect) {
			return responseError(r, "unavailable"), nil
		}
		// 외부 모델 회차는 외부 전송 동의가 있어야 시작한다. 제품 설치는 설치 단위 동의를 backend가 판정하고(없으면 검토
		// 사유로 막음), 그 밖의 backend(개발·평가 경로)는 지금처럼 회차별 확인을 받는다.
		externalConsent := r.ExternalTransferConfirmed || inspect.ExternalTransferConsented
		if record.Job.Scope.Model != nil && record.Job.Scope.Model.ExternalTransfer && !externalConsent {
			return responseError(r, "approval_required"), nil
		}
		if !sameInspection(record.Inspection, storeInspection(inspect)) || sourceDigest(record.Job.Input, inspect.InstallationDigest) != record.Job.SourceDigest {
			return responseError(r, "approval_changed"), nil
		}
		if inspect.Scope == nil || inspect.ReasonCode != "" || !inspect.Scope.ExpiresAt.After(time.Now()) {
			return responseError(r, "approval_required"), nil
		}
		s.completeReleasesLocked(ctx)
		// 복구는 실행 backend가 실제 자원 마감을 검증할 때만 가능하다. 상태·체크박스는 증거가 아니다.
		if verifier, ok := s.backend.(ClosureVerifier); ok {
			for _, old := range s.jobs {
				if old.Job.State == Unknown && old.ExecutionReturned && !old.Job.DrainComplete && !old.ResourcesRecovered {
					if verifier.VerifyClosure(ctx, Execution{Principal: old.Principal, Job: old.Job, Inspection: old.Inspection.runtime()}) == nil {
						old.ResourcesRecovered = true
						if s.save(old) != nil {
							return responseError(r, "unavailable"), nil
						}
					} else {
						log.Print("진단 준비: 자원 마감을 확인하지 못해 새 시작을 보류합니다")
					}
				}
			}
		}
		var used Budget
		var runs int64
		if len(s.candidateActive) != 0 {
			return busyResponse(r, BusyCandidateVerification), nil
		}
		for _, other := range s.jobs {
			// 상태 게시와 실제 backend 반환은 별개다. 종료와 drain 증거를 모두 요구한다.
			if blocksStart(other) {
				// 막는 까닭은 운영자 해제 판단과 같은 근거로 고른다. 사유를 붙여도 거절은 그대로다(잠금을 풀지 않음).
				return busyResponse(r, busyReasonFor(s.releaseViewLocked())), nil
			}
			if other.StartKey != "" && other.Inspection.DelegationRef == inspect.DelegationRef {
				runs++
				b := other.Inspection.Scope.Budget
				if !withinBudget(used, b, inspect.AggregateBudget) {
					return responseError(r, "budget_exhausted"), nil
				}
				used = addBudget(used, b)
			}
		}
		if ledger, ok := s.backend.(candidateBudgetBackend); ok {
			candidateUsed, candidateRuns, err := ledger.CandidateBudgetUsage(ctx, inspect.DelegationRef)
			if err != nil || candidateRuns < 0 || !withinBudget(used, candidateUsed, inspect.AggregateBudget) {
				return responseError(r, "unavailable"), nil
			}
			used, runs = addBudget(used, candidateUsed), runs+candidateRuns
		}
		if runs >= inspect.MaxRuns || !withinBudget(used, inspect.Scope.Budget, inspect.AggregateBudget) {
			return responseError(r, "budget_exhausted"), nil
		}
		// E② 감사 Host가 새 실행을 열 수 없으면(이전 회차의 열린 기록 등) 탐색·모델 비용을 쓰기 전에 거절한다. 시작 기록을
		// 남기지 않으므로 초안은 ready로 남고 실행 횟수도 쓰지 않는다.
		if admission, ok := s.backend.(E2HostAdmission); ok {
			if reason := admission.E2HostAdmission(ctx, Execution{Principal: r.Principal, Job: record.Job, Inspection: inspect}); reason != "" {
				log.Printf("진단 준비: E② 감사 Host가 새 실행을 열 수 없어 시작을 거절합니다(%s)", reason)
				return busyResponse(r, reason), nil
			}
		}
		if s.ctx.Err() != nil {
			return responseError(r, "service_closed"), nil
		}
		record = cloneReceipt(record)
		record.StartKey = r.IdempotencyKey
		record.ExecutionEvidenceVersion = 1
		record.ExecutionBootID = executionBootID()
		if record.ExecutionBootID != "" {
			record.ExecutionInitInstance = s.initInstance
		}
		record.ExternalTransferConfirmed = externalConsent
		record.Job.Revision++
		record.Job.PreparationStarted = true
		record.Job.State = Preparing
		record.Job.Phase = ScopeCheck
		record.Job.ReasonCode = ""
		// 이 fsync는 task·모델·권위 생성보다 앞서며 HTTP context에 종속되지 않는다.
		if err := s.save(record); err != nil {
			return responseError(r, "unavailable"), nil
		}
		runCtx, cancel := context.WithCancel(s.ctx)
		done := make(chan struct{})
		s.executions[record.Job.ID] = executionHandle{cancel, done}
		go s.execute(runCtx, cloneReceipt(record), done)
		return responseJob(r, record.Job), nil
	case Release:
		return s.releaseLocked(ctx, r, record), nil
	case Stop:
		if r.ExpectedRevision != record.Job.Revision {
			return responseError(r, "revision_conflict"), nil
		}
		if !active(record.Job.State) {
			if record.Job.State == Unknown {
				if h, ok := s.executions[record.Job.ID]; ok {
					h.cancel()
				}
			}
			return responseJob(r, record.Job), nil
		}
		if record.Job.State != Stopping {
			record.Job.State = Stopping
			record.Job.ReasonCode = stopRequestedReason
			record.Job.Revision++
			if err := s.save(record); err != nil {
				return responseError(r, "unavailable"), nil
			}
		}
		if h, ok := s.executions[record.Job.ID]; ok {
			h.cancel()
		}
		return responseJob(r, record.Job), nil
	}
	return responseError(r, "invalid_request"), nil
}
func authorityRank(a AuthorityState) int {
	switch a {
	case AuthorityNotIssued:
		return 0
	case AuthorityIssued:
		return 1
	case AuthorityConsumed:
		return 2
	default:
		return -1
	}
}
func phaseRank(p Phase) int {
	switch p {
	case DraftPhase:
		return 0
	case ScopeCheck:
		return 1
	case TaskCreation:
		return 2
	case Planning:
		return 3
	case Authority:
		return 4
	case Gateway:
		return 5
	case ExecutionPhase:
		return 6
	case Closure:
		return 7
	case Report:
		return 8
	}
	return -1
}
func monotonic(old, next Job) bool {
	if !monotonicRunTiming(old, next) {
		return false
	}
	if phaseRank(next.Phase) < phaseRank(old.Phase) {
		return false
	}

	if old.TaskID != "" && next.TaskID != old.TaskID || old.PreparationStarted && !next.PreparationStarted || old.Started && !next.Started || old.DrainComplete && !next.DrainComplete || old.ResultReady && !next.ResultReady {
		return false
	}
	if old.AuthorityState == AuthorityConsumed && next.AuthorityState != AuthorityConsumed {
		return false
	}
	if old.AuthorityState == AuthorityUnknown && next.AuthorityState != AuthorityUnknown {
		return false
	}
	if next.AuthorityState != AuthorityUnknown && authorityRank(next.AuthorityState) < authorityRank(old.AuthorityState) {
		return false
	}
	if old.ModelUsage != nil {
		if next.ModelUsage == nil {
			return false
		}
		a, b := old.ModelUsage, next.ModelUsage
		if b.ReservedCostUSDMicros < a.ReservedCostUSDMicros || b.Requests < a.Requests || b.InputTokens < a.InputTokens || b.OutputTokens < a.OutputTokens || b.ReservedInputTokens < a.ReservedInputTokens || b.ReservedOutputTokens < a.ReservedOutputTokens || b.CostUSDMicros < a.CostUSDMicros || b.UnknownUsageCalls < a.UnknownUsageCalls {
			return false
		}
	}
	return true
}

// stopRequestedReason은 운영자가 중지를 요청한 실행의 사유다. 중지 중과 중지로 끝난 상태에 남는다.
const stopRequestedReason = "stop_requested"

func (s *Service) publish(id string, u Update) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old, ok := s.jobs[id]
	if !ok || s.failed || s.released || terminal(old.Job.State) || old.Job.State == Unknown {
		return ErrUnavailable
	}
	next := cloneReceipt(old)
	next.Job.State = u.State
	next.Job.Phase = u.Phase
	next.Job.ReasonCode = u.ReasonCode
	next.Job.TaskID = u.TaskID
	next.Job.PreparationStarted = u.PreparationStarted
	next.Job.AuthorityState = u.AuthorityState
	next.Job.Started = u.Started
	next.Job.DrainComplete = u.DrainComplete
	next.Job.ResultReady = u.ResultReady
	if !old.Job.Started && u.Started || !old.Job.DrainComplete && u.DrainComplete {
		now := s.now().UTC()
		if validRunTime(&now) {
			if !old.Job.Started && u.Started {
				next.Job.StartedAt = copyRunTime(&now)
			}
			// 벽시계가 역행하면 종료 시각을 만들지 않고 확인된 마감 사실만 보존한다.
			if !old.Job.DrainComplete && u.DrainComplete && (next.Job.StartedAt == nil || !now.Before(*next.Job.StartedAt)) {
				next.Job.FinishedAt = copyRunTime(&now)
			}
		}
	}
	// 시간 상한은 backend가 정한 값을 처음 한 번만 저장한다. 다른 값을 다시 보내면 집행 값이 바뀐 것이라 받지 않는다.
	if u.TimeLimit != nil {
		if old.Job.TimeLimit == nil {
			next.Job.TimeLimit = copyTimeLimit(u.TimeLimit)
		} else if !sameTimeLimit(old.Job.TimeLimit, u.TimeLimit) {
			return ErrProtocol
		}
	}
	next.Job.ModelUsage = u.ModelUsage
	next.Job.Outcome, next.Job.ClosingReason, next.Job.IntentOutcomes = "", "", nil
	next.Job.DiagnosticLogIncomplete = u.DiagnosticLogIncomplete
	next.Job.AccountAuth, next.Job.AccountAuthAt = nil, nil
	if accountAuthState(u.State) {
		next.Job.AccountAuth = diagnosis.CloneAccountAuth(u.AccountAuth)
		next.Job.AccountAuthAt = accountAuthTimes(old.Job, next.Job.AccountAuth, func() time.Time { return s.now().UTC() })
	}
	if u.Result != nil {
		counts := u.Result.IntentOutcomes
		next.Job.Outcome, next.Job.ClosingReason, next.Job.IntentOutcomes = u.Result.Outcome, u.Result.ClosingReason, &counts
	}
	// 새로 completed가 되는 실행은 결과를 함께 싣는다. 결과 없는 완료는 받지 않는다(절대 규칙 5).
	if u.State == Completed && old.Job.State != Completed && u.Result == nil {
		return ErrProtocol
	}
	// 중지 요청을 후속 준비·실행 갱신으로 취소하지 않는다. 확인된 종료는 반영한다.
	if old.Job.State == Stopping && active(next.Job.State) {
		next.Job.State = Stopping
	}
	// 운영자 중지 요청 사유는 중지 중 갱신과 사유 없는 중지 끝 상태에서 지우지 않는다. 실행 쪽이 다른 사유(계정 결속 변경·
	// 대상 철회·결과 불명 등)를 붙였으면 그 사유가 이긴다(B1: 끝 상태에서 운영자 중지를 구분).
	if old.Job.State == Stopping && old.Job.ReasonCode == stopRequestedReason && u.ReasonCode == "" && (next.Job.State == Stopping || next.Job.State == Cancelled) {
		next.Job.ReasonCode = stopRequestedReason
	}
	if old.Job.State == Stopping && phaseRank(next.Job.Phase) > phaseRank(old.Job.Phase) && next.Job.Phase != Closure && next.Job.Phase != Report {
		return ErrUnavailable
	}
	if old.Job.State == Stopping && next.Job.ModelUsage != nil && (old.Job.ModelUsage == nil || next.Job.ModelUsage.Requests > old.Job.ModelUsage.Requests) {
		return ErrUnavailable
	}
	if !validJob(next.Job) || !monotonic(old.Job, next.Job) {
		return ErrProtocol
	}
	if next.Job.TaskID != "" {
		for other, r := range s.jobs {
			if other != id && r.Job.TaskID == next.Job.TaskID {
				return ErrProtocol
			}
		}
	}
	if reflect.DeepEqual(old.Job, next.Job) {
		return nil
	}
	next.Job.Revision++
	return s.save(next)
}
func (s *Service) cancelExecution(id string) {
	s.mu.Lock()
	handle, exists := s.executions[id]
	s.mu.Unlock()
	if exists {
		handle.cancel()
	}
}
func (s *Service) execute(ctx context.Context, r receipt, done chan struct{}) {
	defer func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		// done과 영속 증거를 같은 잠금 아래 기록해 Start와 경쟁하지 않는다.
		r := s.jobs[r.Job.ID]
		if !s.released && !s.failed {
			r.ExecutionReturned = true
			if s.save(r) != nil {
				log.Print("진단 준비: 실행 반환 증거 저장에 실패했습니다")
			}
		}
		close(done)
	}()
	defer func() {
		s.cancelExecution(r.Job.ID)
		if recover() != nil {
			s.finishUnknown(r.Job.ID, "execution_interrupted")
		}
	}()
	err := s.backend.Execute(ctx, Execution{Principal: r.Principal, Job: r.Job, Inspection: r.Inspection.runtime()}, func(u Update) error { return s.publish(r.Job.ID, u) })
	// 기록 지연 중에도 반환한 backend의 자식 작업은 먼저 취소한다.
	s.cancelExecution(r.Job.ID)
	reason := "execution_unconfirmed"
	if err != nil {
		reason = "execution_interrupted"
	}
	s.finishUnknown(r.Job.ID, reason)
}
func interruptedJob(job Job, reason string) Job {
	job.State = Unknown
	job.ReasonCode = reason
	job.Revision++
	// 단계 진입 기록 뒤 권위 파일/단회 marker의 실제 완료는 확인되지 않았을 수 있다.
	if (job.Phase == Authority || job.Phase == Gateway) && job.AuthorityState != AuthorityConsumed {
		job.AuthorityState = AuthorityUnknown
	}
	return job
}
func (s *Service) finishUnknown(id, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.jobs[id]
	if !ok || terminal(r.Job.State) || r.Job.State == Unknown || s.released {
		return
	}
	r.Job = interruptedJob(r.Job, reason)
	if s.save(r) != nil {
		s.failed = true
	}
}

// Shutdown은 새 요청을 닫고 실행 마감을 기다린다. 시간 초과는 known fact를 유지한 unknown이다.
func (s *Service) Shutdown(ctx context.Context) error {
	if ctx == nil {
		return ErrProtocol
	}
	s.mu.Lock()
	if s.released {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.cancel()
	waits := make([]chan struct{}, 0, len(s.executions))
	for _, h := range s.executions {
		h.cancel()
		waits = append(waits, h.done)
	}
	s.mu.Unlock()
	timeout := false
	for _, done := range waits {
		select {
		case <-done:
		case <-ctx.Done():
			timeout = true
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.released {
		return nil
	}
	if timeout {
		for _, r := range s.jobs {
			if active(r.Job.State) {
				r.Job = interruptedJob(r.Job, "shutdown_unconfirmed")
				if s.save(r) != nil {
					s.failed = true
				}
			}
		}
	}
	s.released = true
	var err error
	if s.initInstance != "" && s.unresolvedExecution() {
		// 잠금(lease)을 프로세스 종료까지 쥔다. 다음 init 인스턴스가 잠금을 얻었다는 사실이
		// 이 init의 종료 증거가 되게 한다(C04 컨테이너 재시작 복구).
		err = s.journal.closeData()
	} else {
		err = s.journal.close()
	}
	if timeout || s.failed {
		return errors.Join(err, ErrUnavailable)
	}
	return err
}

// 압축 후보도 부팅과 동일한 영수증·참조·상태 전이 검증기를 쓴다.
func replayPreparationReceipts(ctx context.Context, records []json.RawMessage, snapshotCount int) (map[string]receipt, error) {
	if snapshotCount < 0 || snapshotCount > maxJobs || snapshotCount > len(records) {
		return nil, errStorage
	}
	jobs := map[string]receipt{}
	createKeys := map[string]string{}
	for index, raw := range records {
		if ctx.Err() != nil {
			return nil, errStorage
		}
		var r receipt
		if strictDecode(raw, &r) != nil || r.ExecutionInitInstance != "" && (!initInstancePattern.MatchString(r.ExecutionInitInstance) || r.ExecutionBootID == "") || !validText(r.Principal, 256) || !reference.MatchString(r.CreateKey) || !validJob(r.Job) || r.ExecutionEvidenceVersion > 1 || r.ExecutionEvidenceVersion != 0 && r.StartKey == "" || r.ExecutionBootID != "" && !bootIDPattern.MatchString(r.ExecutionBootID) || r.RecoveryWitnessBootID != "" && (!bootIDPattern.MatchString(r.RecoveryWitnessBootID) || r.ExecutionBootID != "" || r.StartKey == "") || r.ResourcesRecovered && !r.ExecutionReturned || (r.ExecutionReturned || r.ExecutionBootID != "") && r.StartKey == "" || !inspectionOK(r.Inspection.runtime()) || r.Job.SourceDigest != sourceDigest(r.Job.Input, r.Inspection.InstallationDigest) || !reflect.DeepEqual(r.Job.Scope, r.Inspection.Scope) || (r.StartKey != "" && (!reference.MatchString(r.StartKey) || (r.Job.Scope != nil && r.Job.Scope.Model != nil && r.Job.Scope.Model.ExternalTransfer && !r.ExternalTransferConfirmed))) || r.Job.PreparationStarted != (r.StartKey != "") || !validStoredRelease(r) {
			return nil, errStorage
		}
		key := r.Principal + "\x00" + r.CreateKey
		if id, ok := createKeys[key]; ok && id != r.Job.ID {
			return nil, errStorage
		}
		if index < snapshotCount {
			if _, exists := jobs[r.Job.ID]; exists {
				return nil, errStorage
			}
		} else if old, exists := jobs[r.Job.ID]; exists {
			if !validReceiptChange(old, r) {
				return nil, errStorage
			}
		} else if r.Job.Revision != 1 || r.StartKey != "" {
			return nil, errStorage
		}
		createKeys[key] = r.Job.ID
		jobs[r.Job.ID] = r
		if len(jobs) > maxJobs {
			return nil, errStorage
		}
	}

	return jobs, nil
}

// accountAuthTimes는 계정별 값이 마지막으로 바뀐 시각이다. 앞 판과 값이 같은 계정은 앞 시각을 그대로 두고, 새로 생기거나
// 값이 바뀐 계정만 지금 시각을 찍는다. 값이 없으면 nil이다. 시계는 바뀐 계정이 있을 때만 한 번 읽는다(같은 갱신을 다시
// 받아도 시각·판이 바뀌지 않게, 실행 시각 규칙과 같음).
func accountAuthTimes(old Job, auth map[string]string, now func() time.Time) map[string]time.Time {
	if auth == nil {
		return nil
	}
	out := make(map[string]time.Time, len(auth))
	var at time.Time
	for label, value := range auth {
		if prev, ok := old.AccountAuthAt[label]; ok && old.AccountAuth[label] == value {
			out[label] = prev
			continue
		}
		if at.IsZero() {
			at = now()
		}
		out[label] = at
	}
	return out
}
