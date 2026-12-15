// Package diagnosisprep는 URL 초안과 신뢰 준비 프로세스 사이의 최소 계약이다.
// 공개 입력은 실행 권위가 아니며 엔진·DB·보호 파일 타입은 이 경계를 넘지 않는다.
package diagnosisprep

import (
	"context"
	"errors"
	"github.com/Autumn-27/artex/diagnosis"
	"github.com/Autumn-27/artex/diagnosisflow"
	"time"
)

const Version = "diagnosis-preparation.v1"
const MaxFrameBytes = 64 << 10

type Command string

const (
	Catalog       Command = "catalog"
	ListRuns      Command = "list_runs"
	Create        Command = "create"
	Lookup        Command = "lookup"
	Validate      Command = "validate"
	Start         Command = "start"
	Status        Command = "status"
	Stop          Command = "stop"
	AuthorizeTask Command = "authorize_task"
)

type State string

const (
	AwaitingApproval State = "awaiting_approval"
	Ready            State = "ready"
	Preparing        State = "preparing"
	Running          State = "running"
	Stopping         State = "stopping"
	Completed        State = "completed"
	Cancelled        State = "cancelled"
	Failed           State = "failed"
	Unknown          State = "unknown"
)

type Phase string

const (
	DraftPhase     Phase = "draft"
	ScopeCheck     Phase = "scope_check"
	TaskCreation   Phase = "task_creation"
	Planning       Phase = "planning"
	Authority      Phase = "authority"
	Gateway        Phase = "gateway"
	ExecutionPhase Phase = "execution"
	Closure        Phase = "closure"
	Report         Phase = "report"
)

type AuthorityState string

const (
	AuthorityNotIssued AuthorityState = "not_issued"
	AuthorityIssued    AuthorityState = "issued"
	AuthorityConsumed  AuthorityState = "consumed"
	AuthorityUnknown   AuthorityState = "unknown"
)

type Input struct {
	WorkflowMode  string `json:"workflow_mode,omitempty"`
	ExcludedPaths string `json:"excluded_paths,omitempty"`
	TargetURL     string `json:"target_url"`
	ProfileID     string `json:"profile_id"`
	DisplayName   string `json:"display_name,omitempty"`
	// ExternalTestAccounts는 외부 API 모델 실행에 시험 계정 세션을 보내는 것에 대한 회차별 운영자 진술이었다(C14 결정 4).
	// 제품 설치는 2026-11-26부터 설치 단위 동의(외부 전송 동의 기록)로 결속을 정하고 이 값을 쓰지 않는다. 이미 저장된
	// 초안·회차 입력(원본 요약 포함)과 옛 클라이언트를 그대로 읽으려고 칸은 남긴다.
	ExternalTestAccounts bool `json:"external_test_accounts,omitempty"`
	// WithoutTestAccounts는 이 회차를 로그인 없이 돌린다는 운영자 선택이다(새 점검의 '로그인 없이 점검', 사용자 결정
	// 2026-12-07). 있으면 대상에 저장된 시험 계정을 결속하지 않아 계정이 없는 대상의 회차와 같다(계정이 있어야 하는 IDOR ·
	// 관리자 기능 비교는 빠진다). 없으면 지금처럼 대상의 시험 계정을 결속한다. 후속 실행은 원본 입력을 다시 읽어 같은 선택을
	// 따른다. omitempty라 이 칸이 없는 입력의 기록 바이트·원본 요약은 전과 같다.
	WithoutTestAccounts bool `json:"without_test_accounts,omitempty"`
	// ExclusionsReviewed·BackupConfirmed는 운영자가 시작 확인 화면에서 한 진술이다. 초안 입력과 함께 준비 저널에 남겨
	// 누가 무엇을 확인하고 시작했는지 나중에 볼 수 있게 한다(감사 기록). 서버는 이 진술의 사실 여부를 확인하지 않고,
	// 요청 허용·거부에도 쓰지 않는다(GET 자체는 통제하지 않는다). 없으면 진술하지 않은 것이다(옛 화면·CLI·평가 러너).
	// 그래서 없는 초안도 거부하지 않고, omitempty로 두어 진술이 없는 입력의 기록 바이트·원본 요약이 전과 같게 한다.
	// ExclusionsReviewed: GET으로 상태가 바뀌는 주소를 확인해 제외 경로에 넣었거나 그런 주소가 없음을 확인했다.
	ExclusionsReviewed bool `json:"exclusions_reviewed,omitempty"`
	// BackupConfirmed: 점검 대상이 복사본(시험 환경)이거나 원본이면 백업이 있다.
	BackupConfirmed bool `json:"backup_confirmed,omitempty"`
}

type Profile struct {
	// WorkflowRequestLimit은 설치의 회차당 요청 상한이다. 이름과 달리 제품 설치 프로필이면 워크플로 여부와 상관없이 싣는다.
	WorkflowRequestLimit int64                 `json:"workflow_request_limit,omitempty"`
	Workflow             *diagnosisflow.Limits `json:"workflow,omitempty"`
	ID                   string                `json:"id"`
	Label                string                `json:"label"`
	ModelProfileRef      string                `json:"model_profile_ref"`
	ModelLabel           string                `json:"model_label"`
	Model                *ModelInfo            `json:"model,omitempty"`
}

// 공개 경계에는 설치된 모델의 비밀 없는 라우팅 사실만 전달한다.
type ModelInfo struct {
	Mode             string `json:"mode"`
	Model            string `json:"model"`
	Provider         string `json:"provider"`
	ExternalTransfer bool   `json:"external_transfer"`
	InputPerCall     int64  `json:"input_tokens_per_call"`
	OutputPerCall    int64  `json:"output_tokens_per_call"`
}

// 요청·토큰은 실제 송신 전 예약 상한이다. 로컬 모델 비용은 0이며 유료 fallback은 없다.
type Budget struct {
	Requests        int64 `json:"requests"`
	ModelRequests   int64 `json:"model_requests"`
	InputTokens     int64 `json:"input_tokens"`
	OutputTokens    int64 `json:"output_tokens"`
	CostUSDMicros   int64 `json:"cost_usd_micros"`
	DurationSeconds int64 `json:"duration_seconds"`
}

// 경로 표현 /prefix는 자신과 하위 경로, =/exact는 query 없는 경로 하나다. 실제 E② 범위를 축소해 표시하지 않는다.
// 이 projection에는 연결 IP·보호 경로·키·승인 원문을 넣지 않는다.
type Scope struct {
	TargetRef      string     `json:"target_ref"`
	ScopeRef       string     `json:"scope_ref"`
	Origin         string     `json:"origin"`
	PathPrefixes   []string   `json:"path_prefixes"`
	Methods        []string   `json:"methods"`
	QueryPolicy    string     `json:"query_policy"`
	BodyPolicy     string     `json:"body_policy"`
	MaxBodyBytes   int64      `json:"max_body_bytes"`
	ApprovalMode   string     `json:"approval_mode"`
	AttestationRef string     `json:"attestation_ref"`
	Budget         Budget     `json:"budget"`
	ExpiresAt      time.Time  `json:"expires_at"`
	Model          *ModelInfo `json:"model,omitempty"`
}

type ModelUsage struct {
	Requests    int64 `json:"requests"`
	InputTokens int64 `json:"input_tokens"`
	// CacheReadInputTokens는 InputTokens 가운데 제공자가 캐시에서 읽었다고 보고한 입력이다. 입력 토큰 상한(Budget.InputTokens)은
	// InputTokens에서 이것을 뺀 입력만 센다(2026-12-04). 0이면 칸을 싣지 않는다.
	CacheReadInputTokens  int64 `json:"cache_read_input_tokens,omitempty"`
	OutputTokens          int64 `json:"output_tokens"`
	ReservedInputTokens   int64 `json:"reserved_input_tokens"`
	ReservedOutputTokens  int64 `json:"reserved_output_tokens"`
	CostUSDMicros         int64 `json:"cost_usd_micros"`
	ReservedCostUSDMicros int64 `json:"reserved_cost_usd_micros,omitempty"`
	// UsageKnown은 모든 호출이 실제 값 또는 예약 상한으로 정산됐다는 뜻이다. 상한으로 정산한 호출 수는
	// UnknownUsageCalls이고, 0보다 크면 입력·출력·비용은 실제 사용의 상한이다(P3 결정안 C05).
	UsageKnown        bool  `json:"usage_known"`
	UnknownUsageCalls int64 `json:"unknown_usage_calls,omitempty"`
}

// 준비 단계에서 결과가 불명이면 Started=false일 수 있다.
// diagnosis.v1 실행 snapshot과 달리 이 상태는 모델 준비의 불명도 나타낸다.
// 세 가지 known fact는 독립이며 unknown을 성공·미실행으로 승격하지 않는다.
type Job struct {
	ID                 string         `json:"id"`
	Revision           uint64         `json:"revision"`
	SourceDigest       string         `json:"source_digest"`
	Input              Input          `json:"input"`
	State              State          `json:"state"`
	Phase              Phase          `json:"phase"`
	ReasonCode         string         `json:"reason_code,omitempty"`
	Scope              *Scope         `json:"scope,omitempty"`
	TaskID             string         `json:"task_id,omitempty"`
	PreparationStarted bool           `json:"preparation_started"`
	AuthorityState     AuthorityState `json:"authority_state"`
	Started            bool           `json:"started"`
	DrainComplete      bool           `json:"drain_complete"`
	// 시각은 준비 서비스가 해당 사실의 최초 전환을 확인해 저장한다. 구 기록·미확인은 생략한다.
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	// TimeLimit은 실행 backend가 실제로 집행하는 회차 시간 상한이다(docs/contracts/diagnosis-run-timing.md §시간 상한).
	// backend가 상한을 정한 뒤 한 번 게시하고, 준비 서비스는 처음 받은 값을 바꾸지 않는다. 구 기록·상한 전은 생략한다.
	TimeLimit   *TimeLimit  `json:"time_limit,omitempty"`
	ResultReady bool        `json:"result_ready"`
	ModelUsage  *ModelUsage `json:"model_usage,omitempty"`
	// 실행 결과(docs/contracts/run-outcome-states.md §3.2). outcome·closing_reason은 completed에만,
	// intent_outcomes는 completed·cancelled에만 있다. 이 칸이 생기기 전에 저장된 completed에는 없을 수 있다.
	Outcome        string                    `json:"outcome,omitempty"`
	ClosingReason  string                    `json:"closing_reason,omitempty"`
	IntentOutcomes *diagnosis.IntentOutcomes `json:"intent_outcomes,omitempty"`
	// 진단 로그(운영 기록) 일부가 남지 않았다는 경고다(C10). 감사·결과에는 영향이 없다. completed에만 있다.
	DiagnosticLogIncomplete bool `json:"diagnostic_log_incomplete,omitempty"`
	// 시험 계정별 인증 상태다(계약 §3.4, C14). 계정을 결속한 실행만, 인증 준비가 끝난 뒤의 running·stopping과
	// completed·cancelled·failed에 싣는다. 실행 중에는 확정 단계와 같은 기준(최초 인증 결과 + 지금 세션 결속)으로 바뀐다.
	// 라벨과 고정 상태 코드만 있고 자격·세션 값은 없다.
	AccountAuth map[string]string `json:"account_auth,omitempty"`
	// AccountAuthAt은 계정별로 account_auth 값이 마지막으로 바뀐 시각(UTC)이다. 키는 account_auth와 같다. 준비 서비스가
	// 갱신을 받을 때 값이 바뀐 계정만 새 시각을 찍는다.
	AccountAuthAt map[string]time.Time `json:"account_auth_updated_at,omitempty"`
}

// Principal은 API가 기존 Bearer 인증으로 확인한 주체다. 브라우저 body에서는 받지 않는다.
// socket 주소·descriptor·파일 경로·환경 변수·명령·권위 자료는 요청 필드가 아니다.
type Request struct {
	Runs                      *RunListRequest `json:"runs,omitempty"`
	Version                   string          `json:"version"`
	RequestID                 string          `json:"request_id"`
	Command                   Command         `json:"command"`
	Principal                 string          `json:"principal"`
	JobID                     string          `json:"job_id,omitempty"`
	ExpectedRevision          uint64          `json:"expected_revision,omitempty"`
	IdempotencyKey            string          `json:"idempotency_key,omitempty"`
	Input                     *Input          `json:"input,omitempty"`
	TaskID                    string          `json:"task_id,omitempty"`
	ExternalTransferConfirmed bool            `json:"external_transfer_confirmed,omitempty"`
	Product                   *ProductRequest `json:"product,omitempty"`
	// Release는 멈춘 작업 해제(release) 요청의 사유다(release_contract.go).
	Release *ReleaseRequest `json:"release,omitempty"`
}

type Response struct {
	RunPage    *RunPage  `json:"run_page,omitempty"`
	Version    string    `json:"version"`
	RequestID  string    `json:"request_id"`
	Profiles   []Profile `json:"profiles,omitempty"`
	Job        *Job      `json:"job,omitempty"`
	Authorized *bool     `json:"authorized,omitempty"`
	Error      string    `json:"error,omitempty"`
	// Confirmation은 제품 설치의 Status 응답에 붙는 E③ 확정 단계 결과 파일의 상태다(판정 목록 policy_source와 같은 판독기,
	// docs/contracts/e3-product-confirmation-interface.md '회차 상태 응답'). 제품이 아닌 설치·다른 명령에는 없다.
	Confirmation *ProductConfirmationState `json:"confirmation,omitempty"`
	// BusyReason은 Start의 "busy" 거절 사유다(start_refusal.go). 다른 오류·성공 응답에는 없다. 모르면 비운다.
	BusyReason string           `json:"busy_reason,omitempty"`
	Product    *ProductResponse `json:"product,omitempty"`
	// Release는 멈춘 작업 해제 판단 근거와 감사 기록이다(release_status·release만).
	Release *ReleaseView `json:"release,omitempty"`
}

// Endpoint는 이미 설치된 비공개 서비스 연결이다. Call은 변경 요청을 자동 재송신하지 않는다.
type Endpoint interface {
	Call(context.Context, Request) (Response, error)
}

var ErrProtocol = errors.New("진단 준비 계약을 확인할 수 없습니다")
var ErrUnavailable = errors.New("진단 준비 서비스의 응답을 확인할 수 없습니다")

// 아래 타입은 서비스 내부 조립용이며 JSON 전송이나 브라우저 응답에 넣지 않는다.
// SourceDigest는 정본 Input과 이 InstallationDigest를 함께 결속해야 한다.
// digest에는 위임 원문·정책 원문·manifest/helper/CA/audit pin을 포함한다.
type Inspection struct {
	Scope              *Scope
	ReasonCode         string
	InstallationDigest string
	DelegationRef      string
	MaxRuns            int64
	AggregateBudget    Budget
	// ExternalTransferConsented는 설치 조직이 외부 모델 전송에 설치 단위로 한 번 동의했다는 backend 판정이다(사용자 결정
	// 2026-11-26: 외부 전송 동의는 설치 때 한 번). 참이면 외부 모델 회차의 시작에 회차별 확인(ExternalTransferConfirmed)을
	// 요구하지 않는다. 저장 검토(storedInspection)에는 넣지 않는다 — 동의는 승인 범위가 아니라 시작 조건이다.
	ExternalTransferConsented bool
}

// Execution은 영속 start receipt와 위임 총량 예약을 끝낸 한 회차다.
// 같은 회차는 재시작 이후에도 Execute를 다시 호출하지 않는다.
type Execution struct {
	Principal  string
	Job        Job
	Inspection Inspection
}

// Update는 Job의 실행 projection 전체다. 사실을 되돌리는 갱신은 거부해야 한다.
// 부작용 시작 전 단계도 Publish가 내구성 있게 기록된 뒤에만 진행한다.
type Update struct {
	State              State
	Phase              Phase
	ReasonCode         string
	TaskID             string
	PreparationStarted bool
	AuthorityState     AuthorityState
	Started            bool
	DrainComplete      bool
	ResultReady        bool
	ModelUsage         *ModelUsage
	// Result는 진단 실행이 completed로 마감했을 때의 결과다. 다른 상태에서는 nil이어야 한다.
	Result *diagnosis.RunResult
	// DiagnosticLogIncomplete는 completed 실행의 진단 로그 경고다(reason_code와 따로).
	DiagnosticLogIncomplete bool
	// AccountAuth는 시험 계정별 인증 상태다(running·stopping·completed·cancelled·failed에 싣는다, 인증 준비 전이면 nil).
	AccountAuth map[string]string
	// TimeLimit은 실행 backend가 정해 집행하는 시간 상한이다. 한 번 게시한 뒤에는 같은 값만 다시 보낸다(nil은 바꾸지 않음).
	TimeLimit *TimeLimit
}

// TimeLimit은 한 회차의 시간 상한 집행 값이다. 시각은 실행 backend 프로세스 시계(UTC)이고, 다음 식이 정확히 성립한다:
// ModelCloseAt + ModelDrainMS + ConfirmationReserveMS + ShutdownMarginMS = RunDeadlineAt.
// 일시정지·재개·재연결은 이 값을 바꾸지 않는다(실행 시간 상한은 멈추지 않고 흐른다).
type TimeLimit struct {
	// RunDeadlineAt은 실행 시간 상한이다. 이 시각에 실행 문맥을 끊는다(마감 정리는 그 뒤 별도 유예로 한다).
	RunDeadlineAt time.Time `json:"run_deadline_at"`
	// ModelCloseAt은 모델 단계가 새 계획·새 intent를 멈추고 budget_limited 마감을 시작하는 시각이다.
	ModelCloseAt time.Time `json:"model_close_at"`
	// ModelDrainMS는 모델 단계 마감 시작 뒤 진행 중 작업을 마무리하게 두는 최대 시간이다(넘으면 멈춤).
	ModelDrainMS int64 `json:"model_drain_ms"`
	// ConfirmationReserveMS는 E③ 확정 단계에 남겨 둔 시간 몫이다. 확정 단계가 없는 회차는 0이다.
	ConfirmationReserveMS int64 `json:"confirmation_reserve_ms"`
	// ShutdownMarginMS는 실행 상한 안에서 마감 처리에 남겨 둔 여유다.
	ShutdownMarginMS int64 `json:"shutdown_margin_ms"`
}

// Publish 실패는 실행 허가가 아니다. 신규 부작용을 중단하고 기존 실행은 취소·drain한다.
type Publish func(Update) error

// Backend는 설치자가 조립한 신뢰 실행 구현이다. HTTP handler에서 호출하지 않는다.
// Profiles/Inspect는 대상 HTTP·DNS·모델 호출·권위 발급을 하지 않는다.
// Execute만 승인된 exact origin 대조 뒤 제한된 DNS 검사를 하고 실제 준비를 수행한다.
// Execute의 context 취소는 중지 요청이며 rollback 또는 drain 완료의 증거가 아니다.
// 반환 전 terminal Update를 기록해야 한다. 미확인 종료는 서비스가 unknown으로 보존한다.
// 서비스 재시작은 과거 Execute를 복원하지 않고 저장 receipt와 보고서만 조회한다.
type Backend interface {
	Profiles(context.Context, string) ([]Profile, error)
	Inspect(context.Context, string, Input) (Inspection, error)
	Execute(context.Context, Execution, Publish) error
}

// ClosureVerifier는 반환한 Unknown 실행의 잔존 자원을 다시 마감한다.
// nil은 해당 회차의 모델·Bash·E②·감사·HTTP·DB 자원이 실제로 모두 닫힌 증거다.
// 재시작 뒤 핸들이 없거나 확인할 수 없으면 반드시 오류를 반환한다.
// 원래 결과 불명 사실과 예약을 수정하거나 실행을 다시 시작하지 않는다.
type ClosureVerifier interface {
	VerifyClosure(context.Context, Execution) error
}

// NewInspectionPreparer는 새 점검(최초 회차)을 만들기 직전에(Create, 멱등 재요청 제외) 불린다. 제품 설치는 같은 대상의 이전
// 점검 시험 계정 자격을 지워, 새 점검이 운영자가 새로 넣은 자격만 결속하게 한다(사용자 결정 2026-12-15). 오류면 점검을 만들지 않는다.
type NewInspectionPreparer interface {
	PrepareNewInspection(context.Context, string, Input) error
}

// E2HostAdmission은 새 회차를 시작하기 전에 그 실행이 쓸 E② 감사 Host가 새 실행을 열 수 있는지 본다(2026-12-01 사용자
// 결정). 막혀 있으면 BusyE2HostRecoveryRequired·BusyE2HostUnavailable을, 열 수 있거나 Host를 쓰지 않는 실행이면 ""를
// 돌려준다. 읽기 전용이고 Host 상태·예약을 바꾸지 않는다.
type E2HostAdmission interface {
	E2HostAdmission(context.Context, Execution) string
}

// E2HostRecoveryReporter는 멈춘 작업 해제 상태·결과에 "E② 복구가 따로 남음"을 싣기 위해 E② 감사 Host에 이전 회차의 열린
// 기록이 남았는지 본다. 확인하지 못하면 거짓이다. 읽기 전용이다.
type E2HostRecoveryReporter interface {
	E2HostRecoveryRequired(context.Context) bool
}
