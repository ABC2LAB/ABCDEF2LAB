package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/learnedlogin"
	"log"
	"maps"
	"net/http"
	"net/netip"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2checkpoint"
	"github.com/Autumn-27/artex/e2config"
	"github.com/Autumn-27/artex/e2export"
	"github.com/Autumn-27/artex/e2host"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/artex/internal/privateinput"
	"github.com/Autumn-27/artex/loginattempt"
	"github.com/Autumn-27/artex/modelguard"
	"github.com/Autumn-27/artex/transmit"
	"github.com/Autumn-27/artex/transmit/budget"
)

const E2HTTPFilePolicyFormat = "abc2lab.e2-http-host-policy/v1"

type E2HTTPPolicyAuthority interface {
	Context() context.Context
	CheckRoot(context.Context) error
	AuthorizePolicy(context.Context, [32]byte) error
}
type E2HTTPExecutionSupervisor interface {
	AuthorizeExecution(context.Context, transmit.Scope, int64) error
}

func validRemediationFollowupSeal(result *e2host.SealResult) bool {
	if result == nil || result.Phase != e2checkpoint.Sealed {
		return false
	}
	for _, check := range result.Checks {
		if !check.Included {
			return false
		}
	}
	return true
}

// 신뢰한 Go 조립에서만 사용하는 실제 자원이다. AuditKey 사본은 callback 반환 직후 지운다.
type E2HTTPAcquired struct {
	PolicyFingerprintSHA256 string                           `json:"-"`
	PolicyConfigSHA256      string                           `json:"-"`
	HeaderMode              e2proxy.HeaderMode               `json:"-"`
	Evaluation              *e2proxy.EvaluationCallerContext `json:"-"`
	Execution               *e2proxy.Execution               `json:"-"`
	Runner                  *e2runner.Runner                 `json:"-"`
	Journal                 *e2proxy.Journal                 `json:"-"`
	JournalDirectory        string                           `json:"-"`
	JournalName             string                           `json:"-"`
	AuditKey                []byte                           `json:"-"`
}

func (E2HTTPAcquired) String() string   { return "server.E2HTTPAcquired[protected]" }
func (E2HTTPAcquired) GoString() string { return "server.E2HTTPAcquired[protected]" }

type E2HTTPFileOptions struct {
	HostSocket           string
	CaptureSelectedProof bool
	Workflow             *diagnosisflow.Controller
	// 새 URL 준비의 상위 설치 위임을 재확인한다. 기존 호출자는 nil을 유지한다.
	CheckAuthority   func() error
	RequestApprovals *RequestApprovalService
	PolicyFile       string
	OnAcquire        func(context.Context, E2HTTPAcquired) error
	Authority        E2HTTPPolicyAuthority
	Supervisor       E2HTTPExecutionSupervisor
	ObserveEvent     func(context.Context, e2proxy.Event) error
	ObserveResult    func(context.Context, e2runner.Result) error
	// SelectedLogin은 선택 후보 학습 로그인 결과를 받는다(값 없음). 실행 시작의 학습 로그인 뒤 한 번, 권한 재확인보다 먼저
	// 부른다(권한 철회로 실행이 실패해도 송신 여부를 알게). nil이면 부르지 않는다.
	SelectedLogin func(E2HTTPSelectedLoginOutcome)
	// SelectedAuthCheck는 선택 후보 학습 로그인 실행의 인증 대조 결과를 받는다(값 없음, 계약 selected-candidate-learned-login.md
	// §4-1). 실행기가 행동을 끝내거나 멈출 때 한 번 부른다. nil이면 부르지 않는다.
	SelectedAuthCheck func(CandidateAuthCheck)
	// AttemptPathObserver는 수용시험 회차(eval-e2 설정 v2)의 별도 경로 투영에 쓴다. 제품 화면용 관찰 훅은
	// 옵션이 nil이고 평가 설정이 없을 때 factory가 건다.
	AttemptPathObserver e2proxy.AttemptPathObserver
	// PlannerLimits는 Plan당 상한이다(C26·C32). 0이면 기본값이다.
	PlannerLimits agent.E2HTTPPlannerLimits
	// WebSearch는 진단 Planner·Worker의 원본 검색 도구 설정이다(루프 복원 결정안 §2-1).
	WebSearch agent.E2HTTPWebSearch
	// SealChecked는 E② Host가 봉인 뒤 근거 체크포인트마다 봉인 head 포함 여부를 확인한 결과를 기록한다(E③ 판정 저장 E1,
	// docs/contracts/e3-product-verdict-store.md §6). nil이면 기록하지 않는다(표시는 봉인 미확인).
	SealChecked func(context.Context, E2HTTPSealCheck) error
	// ModelGuard는 이 회차 모델 입력의 보호 값 목록이다(보내기 전 검사, model_input_guard.go). 있으면 정책을 적재할 때 규칙 자격
	// 헤더 · CA 개인키 · 저널 키를 넣고(E② 획득 전), 실행에도 넘겨 확정 단계 표식을 넣게 한다. nil이면 넣지 않는다.
	ModelGuard *modelguard.List
}

// E2HTTPSealCheck는 회차 하나의 봉인 확인 결과다. Host가 신뢰 저장소의 sealed head로 확인했다.
type E2HTTPSealCheck struct {
	TaskID int64
	RunRef string
	Result e2host.SealResult
}

// e2HTTPSealCheckRecordTimeout은 봉인 확인 결과 기록 한 번에 쓰는 시간 상한이다. 봉인은 이미 신뢰 저장소에 게시됐으므로
// 기록이 늦거나 멈춰도 회차 마감(Release → CloseTask → audit-close)을 붙잡지 않는다(#816 리뷰). 기록하지 못한 판정은
// 봉인 미확인으로 보인다. 행 하나를 넣는 DB 쓰기라 짧게 둔다(근거 수가 실행 상한(N+72, 제품 많아야 1072)까지 늘어도 결과 JSON은
// 약 110 KB라 같은 행 하나다). 시험이 줄인다.
var e2HTTPSealCheckRecordTimeout = 10 * time.Second

// recordE2HTTPSealCheck는 봉인 확인 기록 훅을 부르되 e2HTTPSealCheckRecordTimeout 안에 끝나지 않으면 기다리지 않는다. 호출자의
// 취소와는 떼어(중지 정리 문맥이 이미 끝났어도 성공한 봉인의 결과는 남기려고) 별도 기한을 둔다. 훅이 문맥을 무시하고 멈춰
// 있어도 반환한다(그 훅은 끝날 때까지 혼자 돈다).
func recordE2HTTPSealCheck(parent context.Context, hook func(context.Context, E2HTTPSealCheck) error, check E2HTTPSealCheck) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), e2HTTPSealCheckRecordTimeout)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- hook(ctx, check) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// e2HostE3Verifier는 E② Host 클라이언트를 E③ 검증자로 쓴다. 근거 체크포인트도 돌려준다(e2proxy.E3CheckpointVerifier).
type e2HostE3Verifier struct{ host *e2host.Client }

func (v e2HostE3Verifier) Verified(ctx context.Context, b e3contract.RunBinding, ref e3contract.CallRef) (e2proxy.Event, error) {
	return v.host.Verified(ctx, b, ref)
}

func (v e2HostE3Verifier) VerifiedCheckpoint(ctx context.Context, b e3contract.RunBinding, ref e3contract.CallRef) (e2proxy.Event, e2proxy.JournalCheckpoint, error) {
	got, err := v.host.VerifiedAt(ctx, b, ref)
	return got.Event, got.Checkpoint, err
}

func (E2HTTPFileOptions) String() string   { return "server.E2HTTPFileOptions[protected]" }
func (E2HTTPFileOptions) GoString() string { return "server.E2HTTPFileOptions[protected]" }

type E2HTTPFilePin struct {
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
}
type E2HTTPFileRule struct {
	TLSSPKISHA256   string                 `json:"tls_spki_sha256,omitempty"`
	ApprovalDisplay RequestApprovalDisplay `json:"approval_display"`
	Ref             string                 `json:"ref"`
	Origin          string                 `json:"origin"`
	ConnectIP       string                 `json:"connect_ip"`
	PathMatch       string                 `json:"path_match,omitempty"`
	ExactQuery      string                 `json:"exact_query,omitempty"`
	RequestHeaders  map[string]string      `json:"request_headers,omitempty"`
	StrictHeaders   bool                   `json:"strict_headers,omitempty"`
	PathPrefix      string                 `json:"path_prefix"`
	PathScopeRef    string                 `json:"path_scope_ref"`
	Methods         []string               `json:"methods"`
	Credentials     *E2HTTPFilePin         `json:"credentials,omitempty"`
	// Purpose는 인증 준비 전용 규칙 표시다(e2proxy.PurposeAuthPrep). 비면 모델 요청 규칙이다.
	Purpose string `json:"purpose,omitempty"`
	// IDQuery는 E③ 조회 목적 규칙의 객체 ID 쿼리 키다(선언 read.id_query, e2proxy.Rule.IDQuery). 다른 규칙에는 없다.
	IDQuery string `json:"id_query,omitempty"`
}
type E2HTTPFileLimits struct {
	MaxAttempts   uint64 `json:"max_attempts"`
	MaxCalls      int    `json:"max_calls"`
	MaxConcurrent int    `json:"max_concurrent"`
	MaxBodyBytes  int64  `json:"max_body_bytes"`
	// 응답 전달 상한·검사 상한(C16 결정안 3). 없으면 요청 상한과 계산값이고 정책 지문도 그대로다.
	MaxResponseBodyBytes int64  `json:"max_response_body_bytes,omitempty"`
	MaxResponseScanBytes int64  `json:"max_response_scan_bytes,omitempty"`
	RequestTimeoutMS     int64  `json:"request_timeout_ms"`
	CallTimeoutMS        int64  `json:"call_timeout_ms"`
	MaxDenials           uint64 `json:"max_denials"`
	MaxTransient         uint64 `json:"max_transient"`
	MaxUnknown           uint64 `json:"max_unknown"`
	// 대상 무응답 판정 기준(e2proxy.Limits.MaxUnansweredCalls). 없으면 0(판정 안 함)이고 정책 지문도 그대로다.
	MaxUnansweredCalls uint64 `json:"max_unanswered_calls,omitempty"`
	// E③ 확정 단계 몫(사용자 결정 2026-11-18 ②): 실행 하나에서 모델 단계와 따로 떼어 둔 대상 요청 수와 시간.
	// 제품 실행 정책은 늘 둘 다 적는다(확정 단계가 꺼진 회차는 0). 칸이 없는 정책(설치 템플릿·이전 회차·평가 정책)은
	// 몫을 정하지 않은 것이고 지문에서도 0과 구분된다. 실행 정책(run)에서만 받는다.
	E3ConfirmationRequests  *uint64 `json:"e3_confirmation_requests,omitempty"`
	E3ConfirmationTimeoutMS *int64  `json:"e3_confirmation_timeout_ms,omitempty"`
}

// e3ConfirmationBehavior는 정책의 확정 단계 몫을 지문 입력으로 바꾼다. 칸이 없으면 nil, 하나만 있으면 거부한다.
func (l E2HTTPFileLimits) e3ConfirmationBehavior() (*e2export.E3ConfirmationShare, bool) {
	if l.E3ConfirmationRequests == nil && l.E3ConfirmationTimeoutMS == nil {
		return nil, true
	}
	if l.E3ConfirmationRequests == nil || l.E3ConfirmationTimeoutMS == nil || *l.E3ConfirmationTimeoutMS < 0 ||
		*l.E3ConfirmationTimeoutMS > MaxFirstDiagnosisTaskSeconds*1000 || (*l.E3ConfirmationRequests == 0) != (*l.E3ConfirmationTimeoutMS == 0) {
		return nil, false
	}
	return &e2export.E3ConfirmationShare{Requests: *l.E3ConfirmationRequests, Timeout: time.Duration(*l.E3ConfirmationTimeoutMS) * time.Millisecond}, true
}

// e3ConfirmationShare는 정책의 확정 단계 몫을 읽고 실행 상한 안인지 본다: 요청 몫은 요청 상한의 1/4, 시간 몫은 유효
// 창의 1/4 이하다. 정책 문서 검사(조회)와 실행 factory(런타임 로딩)가 같은 이 검사를 쓴다(#716 이동찬 리뷰).
func (p E2HTTPFilePolicy) e3ConfirmationShare() (*e2export.E3ConfirmationShare, bool) {
	share, ok := p.Limits.e3ConfirmationBehavior()
	if !ok {
		return nil, false
	}
	if share != nil && (share.Requests > p.MaxRequests/E3ConfirmationShareDivisor ||
		share.Timeout > p.ValidUntil.Sub(p.ValidFrom)/E3ConfirmationShareDivisor) {
		return nil, false
	}
	return share, true
}

type E2HTTPFileProxy struct {
	HeaderTimeoutMS  int64 `json:"header_timeout_ms"`
	RequestTimeoutMS int64 `json:"request_timeout_ms"`
	MaxHeaderBytes   int   `json:"max_header_bytes"`
	MaxConnections   int   `json:"max_connections"`
}
type E2HTTPFileRuntime struct {
	MaxWorkerTurns   int    `json:"max_worker_turns"`
	MaxToolCalls     int    `json:"max_tool_calls"`
	WorkerTimeoutMS  int64  `json:"worker_timeout_ms"`
	MaxPlannerRounds uint64 `json:"max_planner_rounds"`
	MaxIntentRuns    uint64 `json:"max_intent_runs"`
	DrainTimeoutMS   int64  `json:"drain_timeout_ms"`
	OutputLimit      int    `json:"output_limit"`
}

// task/intent는 파일 입력이 아니다. 실제 생성된 객체를 supervisor가 확인한 뒤 채운다.
func (E2HTTPFilePolicy) String() string   { return "server.E2HTTPFilePolicy[protected]" }
func (E2HTTPFilePolicy) GoString() string { return "server.E2HTTPFilePolicy[protected]" }

type E2HTTPWorkflowPolicy struct {
	Format      string `json:"format"`
	Mode        string `json:"mode"`
	InputSHA256 string `json:"input_sha256"`
	// ExcludedPaths는 워크플로 입력의 운영자 제외 경로다. E②가 진단 흐름과 별도로 거부한다(#627). 없으면 칸을 쓰지 않는다
	// (제외 경로 없는 정책의 바이트·지문은 그대로).
	ExcludedPaths []string `json:"excluded_paths,omitempty"`
}

// excludedPaths는 E②가 집행할 운영자 제외 경로다. 워크플로 실행은 워크플로 칸의 목록, 워크플로 없는 실행(원본 워크플로
// 회차를 이은 사용자 선택형 후속 검토 등)은 최상위 칸의 목록이다. 둘을 함께 쓰는 정책은 검사에서 거부한다.
func (p E2HTTPFilePolicy) excludedPaths() []string {
	if p.Workflow != nil {
		return p.Workflow.ExcludedPaths
	}
	return p.ExcludedPaths
}

// ExcludedPathList는 정책이 E②에 넘길 운영자 제외 경로의 사본이다(워크플로 칸 또는 최상위 칸).
func (p E2HTTPFilePolicy) ExcludedPathList() []string {
	return append([]string(nil), p.excludedPaths()...)
}

// e2HTTPExcludedPathsField는 문서 검사와 직접 factory 로딩에서 제외 경로 칸의 같은 규칙을 집행한다.
// 명시한 null·빈 배열이나 대소문자 별칭이 "제외 없음" 또는 다른 칸으로 조용히 바뀌지 않게 한다.
func e2HTTPExcludedPathsField(raw []byte, policy E2HTTPFilePolicy) bool {
	var document map[string]json.RawMessage
	if json.Unmarshal(raw, &document) != nil {
		return false
	}
	for name := range document {
		if strings.EqualFold(name, "excluded_paths") && name != "excluded_paths" || strings.EqualFold(name, "workflow") && name != "workflow" {
			return false
		}
	}
	_, topPresent := document["excluded_paths"]
	workflowRaw, workflowPresent := document["workflow"]
	if topPresent && (len(policy.ExcludedPaths) == 0 || workflowPresent || policy.Evaluation != nil) ||
		workflowPresent && policy.Workflow == nil {
		return false
	}
	if workflowPresent {
		var workflow map[string]json.RawMessage
		if json.Unmarshal(workflowRaw, &workflow) != nil || workflow == nil {
			return false
		}
		for name := range workflow {
			if strings.EqualFold(name, "excluded_paths") && name != "excluded_paths" {
				return false
			}
		}
		if _, present := workflow["excluded_paths"]; present && len(policy.Workflow.ExcludedPaths) == 0 {
			return false
		}
	}
	return true
}

type E2HTTPFilePolicy struct {
	FollowupOnly bool `json:"followup_only,omitempty"`
	// LoginAttempts는 제품 회차의 로그인 시도 판정 설정이다(계약 docs/contracts/model-login-attempts.md §4·§5). 계정을 등록하지
	// 않은 회차도 등록 밖 아이디(기본 계정 시험 등)의 연속 실패 상한을 지키도록 인증 칸과 따로 둔다(사용자 결정 2026-11-26).
	LoginAttempts *E2HTTPLoginAttemptLimits `json:"login_attempts,omitempty"`
	// ExplorationLoginEvidence binds new product runs to the protected
	// exploration projection. An absent field denotes an older run.
	ExplorationLoginEvidence string                `json:"exploration_login_evidence,omitempty"`
	ExplorationSourceDigest  string                `json:"exploration_source_digest,omitempty"`
	Workflow                 *E2HTTPWorkflowPolicy `json:"workflow,omitempty"`
	// ExcludedPaths는 워크플로 없는 실행이 이어받은 운영자 제외 경로다(원본 워크플로 회차의 workflow.excluded_paths와 같은 목록,
	// 사용자 선택형 후속 검토). 워크플로 칸과 함께 쓰지 않고, 쓰면 비지 않아야 한다. 없으면 칸을 쓰지 않는다(기존 정책 바이트·지문 그대로).
	ExcludedPaths      []string                         `json:"excluded_paths,omitempty"`
	ApprovalMode       e2proxy.ApprovalMode             `json:"approval_mode"`
	Format             string                           `json:"format"`
	RunRef             string                           `json:"run_ref"`
	ResetRef           string                           `json:"reset_ref"`
	PolicyRef          string                           `json:"policy_ref"`
	CaseRef            string                           `json:"case_ref"`
	PolicyRevision     string                           `json:"policy_revision"`
	BudgetRef          string                           `json:"budget_ref"`
	OwnerRef           string                           `json:"owner_ref"`
	AccountRef         string                           `json:"account_ref"`
	SessionRef         string                           `json:"session_ref"`
	ValidFrom          time.Time                        `json:"valid_from"`
	ValidUntil         time.Time                        `json:"valid_until"`
	MaxRequests        uint64                           `json:"max_requests"`
	HeaderMode         e2proxy.HeaderMode               `json:"header_mode"`
	SelectedAccountRef string                           `json:"selected_account_ref,omitempty"`
	Evaluation         *e2proxy.EvaluationCallerContext `json:"evaluation"`
	StateDir           string                           `json:"state_dir"`
	Helper             string                           `json:"helper"`
	HelperSHA256       string                           `json:"helper_sha256"`
	CACert             E2HTTPFilePin                    `json:"ca_cert"`
	CAKey              E2HTTPFilePin                    `json:"ca_key"`
	AuditKey           E2HTTPFilePin                    `json:"audit_key"`
	UpstreamCA         *E2HTTPFilePin                   `json:"upstream_ca,omitempty"`
	Rules              []E2HTTPFileRule                 `json:"rules"`
	// Auth는 인증 준비 칸이다(C14). 없으면 로그인하지 않는다.
	Auth *E2HTTPFileAuth `json:"auth,omitempty"`
	// 제품 실행의 동결된 쓰기 승인과 리셋 가능 대상 판이다. 확정 요청에만 적용한다.
	E3WriteConsent bool              `json:"e3_write_consent,omitempty"`
	E3Resettable   bool              `json:"e3_resettable,omitempty"`
	Limits         E2HTTPFileLimits  `json:"limits"`
	Proxy          E2HTTPFileProxy   `json:"proxy"`
	Runtime        E2HTTPFileRuntime `json:"runtime"`
}

func e2HTTPNil(value any) bool {
	if value == nil {
		return true
	}
	v := reflect.ValueOf(value)
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface, reflect.Map, reflect.Slice, reflect.Func, reflect.Chan:
		return v.IsNil()
	}
	return false
}
func e2HTTPPinnedBytes(dir string, pin E2HTTPFilePin, limit int64) ([]byte, error) {
	if !e2HTTPHostRef.MatchString(pin.File) || filepath.Base(pin.File) != pin.File {
		return nil, ErrE2HTTPHost
	}
	expected, err := hex.DecodeString(pin.SHA256)
	if err != nil || len(expected) != sha256.Size || hex.EncodeToString(expected) != pin.SHA256 {
		return nil, ErrE2HTTPHost
	}
	data, err := privateinput.ReadFile(filepath.Join(dir, pin.File), limit)
	if err != nil {
		return nil, ErrE2HTTPHost
	}
	actual := sha256.Sum256(data)
	if hex.EncodeToString(actual[:]) != pin.SHA256 {
		clear(data)
		return nil, ErrE2HTTPHost
	}
	return data, nil
}
func e2HTTPMilliseconds(value int64, max time.Duration) (time.Duration, bool) {
	if value <= 0 || value > max.Milliseconds() {
		return 0, false
	}
	return time.Duration(value) * time.Millisecond, true
}

// LoadE2HTTPRuntimeOptions는 승인된 기존 파일만 소비한다. 키·epoch·회차 승인을 발급하지 않는다.
func LoadE2HTTPRuntimeOptions(ctx context.Context, input E2HTTPFileOptions) (E2HTTPRuntimeOptions, error) {
	return loadE2HTTPRuntimeOptions(ctx, input, nil, nil)
}

// 평가 backend만 동결 원문과 단일 reset 결속을 제공한다. 일반 M01은 파일의 고정 reset을 유지한다.
func loadE2HTTPRuntimeOptions(ctx context.Context, input E2HTTPFileOptions, frozen []byte, resetBinding func() (string, error), hostConnector ...func(context.Context, string, transmit.Scope, string, int) (*e2host.Client, error)) (E2HTTPRuntimeOptions, error) {
	var empty E2HTTPRuntimeOptions
	connectHost := e2host.OpenClient
	if len(hostConnector) == 1 && hostConnector[0] != nil {
		connectHost = hostConnector[0]
	} else if len(hostConnector) > 1 {
		return empty, ErrE2HTTPHost
	}
	if ctx == nil || ctx.Err() != nil || e2HTTPNil(input.Authority) || e2HTTPNil(input.Supervisor) {
		return empty, ErrE2HTTPHost
	}
	authorityCtx := input.Authority.Context()
	if authorityCtx == nil || authorityCtx.Err() != nil || input.Authority.CheckRoot(ctx) != nil {
		return empty, ErrE2HTTPHost
	}
	raw := append([]byte(nil), frozen...)
	var err error
	if frozen == nil {
		raw, err = privateinput.ReadFile(input.PolicyFile, e2config.MaxPolicyBytes)
	}
	if err != nil {
		return empty, ErrE2HTTPHost
	}
	defer clear(raw)
	if len(raw) == 0 || len(raw) > e2config.MaxPolicyBytes {
		return empty, ErrE2HTTPHost
	}
	digest := sha256.Sum256(raw)
	if input.Authority.AuthorizePolicy(ctx, digest) != nil {
		return empty, ErrE2HTTPHost
	}
	var policy E2HTTPFilePolicy
	if strictJSON(raw, &policy) != nil || !validE2HTTPRuleSelectorFields(raw) || !validE2HTTPPasswordResponseField(raw) || policy.Format != E2HTTPFilePolicyFormat || len(policy.Rules) == 0 || len(policy.Rules) > 256 || policy.MaxRequests == 0 || !policy.ValidUntil.After(policy.ValidFrom) || !policy.ValidUntil.After(time.Now()) || policy.ValidFrom.After(time.Now()) || privateinput.CheckDirectory(policy.StateDir, true) != nil {
		return empty, ErrE2HTTPHost
	}
	if !validE2HTTPFileAuth(policy.Auth, policy.HeaderMode, policy.Rules) || !validE2HTTPLoginAttempts(policy) || !validE2HTTPFollowupPolicy(policy) {
		return empty, ErrE2HTTPHost
	}
	if policy.Workflow != nil {
		if policy.Workflow.Format != diagnosisflow.Version || !input.Workflow.Matches(policy.Workflow.Mode, policy.Workflow.InputSHA256) {
			return empty, ErrE2HTTPHost
		}
	} else if input.Workflow != nil {
		return empty, ErrE2HTTPHost
	}
	if !e2HTTPExcludedPathsField(raw, policy) {
		return empty, ErrE2HTTPHost
	}
	// 제품 실행은 시도별 화면용 경로 패턴을 상태 디렉터리에 남긴다(작업대 e2-flow path_pattern). 평가 회차와 이미 관찰
	// 훅을 받은 실행(수용시험 경로 투영)은 그대로 둔다. 허용 판단·송신·감사·계수에는 영향이 없다.
	productPatterns := input.AttemptPathObserver == nil && policy.Evaluation == nil
	if policy.ApprovalMode != e2proxy.ApprovalConfirmEveryRequest && policy.ApprovalMode != e2proxy.ApprovalPreauthorizedScope && policy.ApprovalMode != e2proxy.ApprovalWorkbenchV1 {
		return empty, ErrE2HTTPHost
	}
	if (policy.ApprovalMode == e2proxy.ApprovalConfirmEveryRequest || policy.ApprovalMode == e2proxy.ApprovalWorkbenchV1) && (input.RequestApprovals == nil || policy.OwnerRef != "ARTEX") {
		return empty, ErrE2HTTPHost
	}
	if e2runner.ValidateRootDirLayout(filepath.Join(policy.StateDir, "calls")) != nil {
		return empty, ErrE2HTTPHost
	}
	for _, ref := range []string{policy.RunRef, policy.ResetRef, policy.PolicyRef, policy.CaseRef, policy.PolicyRevision, policy.BudgetRef, policy.OwnerRef, policy.AccountRef, policy.SessionRef} {
		if !e2HTTPHostRef.MatchString(ref) {
			return empty, ErrE2HTTPHost
		}
	}
	helperDigest, err := e2HTTPExecutableDigest(policy.Helper)
	if err != nil || hex.EncodeToString(helperDigest[:]) != policy.HelperSHA256 {
		return empty, ErrE2HTTPHost
	}
	dir := filepath.Dir(input.PolicyFile)
	certBytes, err := e2HTTPPinnedBytes(dir, policy.CACert, 1<<20)
	if err != nil {
		return empty, err
	}
	defer clear(certBytes)
	keyBytes, err := e2HTTPPinnedBytes(dir, policy.CAKey, 1<<20)
	if err != nil {
		return empty, err
	}
	defer clear(keyBytes)
	caBlock, caRest := pem.Decode(certBytes)
	if caBlock == nil || caBlock.Type != "CERTIFICATE" || len(caBlock.Headers) != 0 || len(bytes.TrimSpace(caRest)) != 0 {
		return empty, ErrE2HTTPHost
	}
	certificate, err := tls.X509KeyPair(certBytes, keyBytes)
	if err != nil || len(certificate.Certificate) != 1 || !bytes.Equal(caBlock.Bytes, certificate.Certificate[0]) {
		return empty, ErrE2HTTPHost
	}
	auditKey, err := e2HTTPPinnedBytes(dir, policy.AuditKey, 32)
	if err != nil || len(auditKey) != 32 {
		clear(auditKey)
		return empty, ErrE2HTTPHost
	}
	// factory는 단일 획득만 허용한다. 이 사본은 실제 journal이 인수하면 즉시 지운다.
	var upstreamRoots *x509.CertPool
	if policy.UpstreamCA != nil {
		pem, loadErr := e2HTTPPinnedBytes(dir, *policy.UpstreamCA, 1<<20)
		if loadErr != nil {
			clear(auditKey)
			return empty, loadErr
		}
		upstreamRoots = x509.NewCertPool()
		ok := upstreamRoots.AppendCertsFromPEM(pem)
		clear(pem)
		if !ok {
			clear(auditKey)
			return empty, ErrE2HTTPHost
		}
	}
	rules := make([]e2proxy.Rule, 0, len(policy.Rules))
	for _, rule := range policy.Rules {
		ip, parseErr := netip.ParseAddr(rule.ConnectIP)
		if parseErr != nil {
			clear(auditKey)
			return empty, ErrE2HTTPHost
		}
		var credentials http.Header
		if rule.Credentials != nil {
			data, loadErr := e2HTTPPinnedBytes(dir, *rule.Credentials, 32<<10)
			if loadErr != nil {
				clear(auditKey)
				return empty, loadErr
			}
			var secret struct {
				Headers http.Header `json:"headers"`
			}
			decodeErr := strictJSON(data, &secret)
			clear(data)
			if decodeErr != nil {
				clear(auditKey)
				return empty, ErrE2HTTPHost
			}
			credentials = secret.Headers
		}
		rules = append(rules, e2proxy.Rule{Ref: rule.Ref, Purpose: rule.Purpose, Origin: rule.Origin, ConnectIP: ip, TLSSPKISHA256: rule.TLSSPKISHA256, PathPrefix: rule.PathPrefix, PathMatch: rule.PathMatch, ExactQuery: rule.ExactQuery, StrictHeaders: rule.StrictHeaders, Headers: selectedActionHeaders(rule.RequestHeaders), PathScopeRef: rule.PathScopeRef, Methods: append([]string(nil), rule.Methods...), CredentialHeaders: credentials, IDQuery: rule.IDQuery})
	}
	// 모델 입력 보내기 전 검사 목록에 규칙 자격 헤더(결정 (나)의 하한) · CA 개인키 · 저널 키를 E② 획득 전에 넣는다. 꼭 지킬
	// 값이 짧으면 실행을 시작하지 않는다(진단 로그에 종류만).
	if input.ModelGuard != nil {
		if protectRuleCredentials(ctx, input.ModelGuard, rules) != nil ||
			protectModelInput(ctx, input.ModelGuard, "e2_policy", modelguard.SourceE2CAKey, false, keyBytes) != nil ||
			protectModelInput(ctx, input.ModelGuard, "e2_policy", modelguard.SourceE2JournalKey, false, auditKey) != nil {
			clear(auditKey)
			return empty, ErrE2HTTPHost
		}
	}
	requestTimeout, ok1 := e2HTTPMilliseconds(policy.Limits.RequestTimeoutMS, time.Minute)
	callTimeout, ok2 := e2HTTPMilliseconds(policy.Limits.CallTimeoutMS, time.Hour)
	headerTimeout, ok3 := e2HTTPMilliseconds(policy.Proxy.HeaderTimeoutMS, time.Minute)
	proxyTimeout, ok4 := e2HTTPMilliseconds(policy.Proxy.RequestTimeoutMS, time.Minute)
	workerTimeout, ok5 := e2HTTPMilliseconds(policy.Runtime.WorkerTimeoutMS, time.Hour)
	drainTimeout, ok6 := e2HTTPMilliseconds(policy.Runtime.DrainTimeoutMS, 2*time.Minute)
	if !ok1 || !ok2 || !ok3 || !ok4 || !ok5 || !ok6 {
		clear(auditKey)
		return empty, ErrE2HTTPHost
	}
	proxy := e2proxy.ProxyConfig{CA: certificate, HeaderTimeout: headerTimeout, RequestTimeout: proxyTimeout, MaxHeaderBytes: policy.Proxy.MaxHeaderBytes, MaxConnections: policy.Proxy.MaxConnections}
	if e2proxy.ValidateProxyConfig(proxy) != nil {
		clear(auditKey)
		return empty, ErrE2HTTPHost
	}
	if policy.HeaderMode == "" {
		policy.HeaderMode = e2proxy.HeaderPreserve
	}
	limits := e2proxy.Limits{MaxAttempts: policy.Limits.MaxAttempts, MaxCalls: policy.Limits.MaxCalls, MaxConcurrent: policy.Limits.MaxConcurrent, MaxBodyBytes: policy.Limits.MaxBodyBytes, MaxResponseBodyBytes: policy.Limits.MaxResponseBodyBytes, MaxResponseScanBytes: policy.Limits.MaxResponseScanBytes, RequestTimeout: requestTimeout, CallTimeout: callTimeout, MaxDenials: policy.Limits.MaxDenials, MaxTransient: policy.Limits.MaxTransient, MaxUnknown: policy.Limits.MaxUnknown, MaxUnansweredCalls: policy.Limits.MaxUnansweredCalls}
	if e2proxy.ValidatePolicyTemplate(e2proxy.Config{ApprovalMode: policy.ApprovalMode, Scope: transmit.Scope{RunRef: policy.RunRef}, Rules: rules, ExcludedPaths: policy.excludedPaths(), Limits: limits, HeaderMode: policy.HeaderMode, PasswordResponse: e2HTTPPasswordResponse(policy.Auth), Evaluation: policy.Evaluation}) != nil {
		clear(auditKey)
		return empty, ErrE2HTTPHost
	}
	share, shareOK := policy.e3ConfirmationShare()
	if !shareOK {
		clear(auditKey)
		return empty, ErrE2HTTPHost
	}
	fingerprint, fingerprintErr := e2export.PolicyFingerprint(e2proxy.Config{ApprovalMode: policy.ApprovalMode, Scope: transmit.Scope{RunRef: policy.RunRef}, Rules: rules, ExcludedPaths: policy.excludedPaths(), Limits: limits, HeaderMode: policy.HeaderMode, PasswordResponse: e2HTTPPasswordResponse(policy.Auth), Evaluation: policy.Evaluation}, policy.MaxRequests, e2export.PolicyBehavior{MaxWorkerTurns: policy.Runtime.MaxWorkerTurns, MaxToolCalls: policy.Runtime.MaxToolCalls, WorkerTimeout: workerTimeout, MaxPlannerRounds: policy.Runtime.MaxPlannerRounds, MaxIntentRuns: policy.Runtime.MaxIntentRuns, DrainTimeout: drainTimeout, OutputLimit: policy.Runtime.OutputLimit, ProxyHeaderTimeout: headerTimeout, ProxyRequestTimeout: proxyTimeout, ProxyMaxHeaderBytes: policy.Proxy.MaxHeaderBytes, ProxyMaxConnections: policy.Proxy.MaxConnections, E3Confirmation: share})
	if fingerprintErr != nil {
		clear(auditKey)
		return empty, ErrE2HTTPHost
	}
	policyConfigSHA := hex.EncodeToString(digest[:])
	expected := E2HTTPExpectedBinding{RunRef: policy.RunRef, ResetRef: policy.ResetRef, PolicyRef: policy.PolicyRef, CaseRef: policy.CaseRef, PolicyRevision: policy.PolicyRevision, BudgetRef: policy.BudgetRef}
	current := func(checkCtx context.Context) error {
		if input.CheckAuthority != nil && input.CheckAuthority() != nil {
			return ErrE2HTTPHost
		}
		if checkCtx == nil || checkCtx.Err() != nil || authorityCtx.Err() != nil || input.Authority.CheckRoot(checkCtx) != nil || input.Authority.AuthorizePolicy(checkCtx, digest) != nil {
			return ErrE2HTTPHost
		}
		return nil
	}
	var transmissionCheck func() error
	if input.CheckAuthority != nil {
		transmissionCheck = func() error { return current(authorityCtx) }
	}
	reset := func() (string, error) {
		if resetBinding != nil {
			return resetBinding()
		}
		return policy.ResetRef, nil
	}
	authorize := func(checkCtx context.Context, request E2HTTPRequest) error {
		resetRef, resetErr := reset()
		if resetErr != nil {
			return ErrE2HTTPHost
		}
		if current(checkCtx) != nil || request.TaskIDNumber <= 0 || request.IntentID <= 0 || request.ExplorationID <= 0 || strconv.FormatInt(request.TaskIDNumber, 10) != request.TaskID {
			return ErrE2HTTPHost
		}
		scope := transmit.Scope{TaskRef: request.TaskID, RunRef: policy.RunRef, CaseRef: policy.CaseRef, ResetRef: resetRef, PolicyRef: policy.PolicyRef}
		if input.Supervisor.AuthorizeExecution(checkCtx, scope, request.IntentID) != nil {
			return ErrE2HTTPHost
		}
		return nil
	}
	var acquireMu sync.Mutex
	context.AfterFunc(authorityCtx, func() { acquireMu.Lock(); clear(auditKey); acquireMu.Unlock() })
	claimed := false
	// 다시 로그인 실패·간격은 실행 판 하나(acquire 한 번)의 계정별 세션 저장소에서 보호한다.
	acquire := func(taskctx context.Context, request E2HTTPRequest) (E2HTTPRunOptions, error) {
		acquireMu.Lock()
		defer acquireMu.Unlock()
		if claimed || authorize(taskctx, request) != nil {
			return E2HTTPRunOptions{}, ErrE2HTTPHost
		}
		diagnosisRequests, allowanceErr := e2HTTPDiagnosisRequests(policy.MaxRequests, request)
		if allowanceErr != nil {
			return E2HTTPRunOptions{}, allowanceErr
		}
		resetRef, resetErr := reset()
		if resetErr != nil {
			return E2HTTPRunOptions{}, ErrE2HTTPHost
		}
		claimed = true
		defer clear(auditKey)
		if privateinput.CheckDirectory(policy.StateDir, true) != nil {
			return E2HTTPRunOptions{}, ErrE2HTTPHost
		}
		currentHelper, helperErr := e2HTTPExecutableDigest(policy.Helper)
		if helperErr != nil || currentHelper != helperDigest {
			return E2HTTPRunOptions{}, ErrE2HTTPHost
		}
		ledger, createErr := budget.New(budget.Limits{MaxApprovals: 1, MaxRequestsPerApproval: diagnosisRequests})
		if createErr != nil {
			return E2HTTPRunOptions{}, ErrE2HTTPHost
		}
		grantKey := budget.Key{TaskRef: request.TaskID, BudgetRef: policy.BudgetRef}
		budgetBinding := budget.Binding{PolicyRef: policy.PolicyRef, ResetRef: resetRef}
		if ledger.Register(budget.Grant{Key: grantKey, Binding: budgetBinding, MaxRequests: diagnosisRequests, ValidFrom: policy.ValidFrom, ValidUntil: policy.ValidUntil}, time.Now()) != nil {
			return E2HTTPRunOptions{}, ErrE2HTTPHost
		}
		scope := transmit.Scope{TaskRef: request.TaskID, RunRef: policy.RunRef, CaseRef: policy.CaseRef, ResetRef: resetRef, PolicyRef: policy.PolicyRef}
		var hostRecorder *e2host.Client
		proofLimit := 0
		if input.HostSocket != "" {
			if input.HostSocket != e2host.ProductSocketPath || policy.Evaluation != nil {
				return E2HTTPRunOptions{}, ErrE2HTTPHost
			}
			var limitErr error
			if proofLimit, limitErr = e2HTTPProofLimit(policy.MaxRequests); limitErr != nil {
				log.Printf(logT("[e2-host] task %d 근거 상한을 정할 수 없는 실행 요청 수"), request.TaskIDNumber)
				return E2HTTPRunOptions{}, ErrE2HTTPHost
			}
			hostRecorder, createErr = connectHost(taskctx, input.HostSocket, scope, policy.PolicyRevision, proofLimit)
			if createErr != nil {
				return E2HTTPRunOptions{}, ErrE2HTTPHost
			}
		}
		// Host 모드의 로컬 저널은 화면 사본이다. 확정 단계 사건의 화면 투영도 싣는다(e2HTTPV3MirrorRecorder).
		createLocal := e2proxy.CreateJournal
		if hostRecorder != nil {
			createLocal = e2proxy.CreateScreenJournal
		}
		// E②를 잡았다는 기록을 화면용 저널보다 먼저 남긴다(E2AcquireRecordFile, 계약 workbench-live-data §4). 작업대 e2-flow가
		// '처음부터 E②를 잡지 않은 실행'과 '저널이 없어진 실행'을 이 기록으로 가른다. 남기지 못하면 저널을 만들지 않고 E②를
		// 잡지 않는다(아래 실패 길과 같다).
		var journal *e2proxy.Journal
		acquireRecord, createErr := json.Marshal(struct {
			Version        string         `json:"version"`
			Scope          transmit.Scope `json:"scope"`
			PolicyRevision string         `json:"policy_revision"`
		}{e2AcquireRecordVersion, scope, policy.PolicyRevision})
		if createErr == nil {
			createErr = e2HTTPRecordAcquire(policy.StateDir, append(acquireRecord, '\n'))
		}
		if createErr == nil {
			journal, createErr = createLocal(policy.StateDir, "events.jsonl", auditKey)
		}
		if createErr != nil {
			if hostRecorder != nil {
				// 아직 실행이나 송신자가 없다. 취소된 준비 문맥과 분리하여
				// 빈 Host 저널을 봉인한다. ACK 실패는 미봉인으로 남긴다.
				sealCtx, cancel := context.WithTimeout(context.WithoutCancel(taskctx), drainTimeout)
				if hostRecorder.Seal(sealCtx) != nil {
					hostRecorder.Abort()
				}
				cancel()
			}
			return E2HTTPRunOptions{}, ErrE2HTTPHost
		}
		release := func(ctx context.Context) error {
			if err := journal.Close(); err != nil {
				if hostRecorder != nil {
					hostRecorder.Abort()
				}
				return err
			}
			if hostRecorder != nil {
				result, err := hostRecorder.SealChecked(ctx)
				if err != nil {
					return err
				}
				// A follow-up result becomes durable after Close. For this
				// program-only run an unverified or divergent Host seal cannot
				// be treated as a completed fixed/reproduced verdict.
				if policy.FollowupOnly && !validRemediationFollowupSeal(result) {
					return ErrE2HTTPHost
				}
				// 봉인은 이미 저장소에 게시됐다. 확인 결과를 남기지 못해도 봉인 성공이고, 판정 표시는 봉인 미확인이다.
				if result != nil && input.SealChecked != nil {
					if recordErr := recordE2HTTPSealCheck(ctx, input.SealChecked, E2HTTPSealCheck{TaskID: request.TaskIDNumber, RunRef: scope.RunRef, Result: *result}); recordErr != nil {
						if policy.FollowupOnly {
							return ErrE2HTTPHost
						}
						log.Printf(logT("[e2-host] task %d 봉인 확인 기록 실패(판정은 봉인 미확인)"), request.TaskIDNumber)
					}
				} else if policy.FollowupOnly {
					return ErrE2HTTPHost
				}
			}
			return nil
		}
		// accountAuth는 인증 준비가 돈 뒤의 계정별 결과다. 그 뒤에 실행 획득이 실패해도 실행 결과에 싣도록 실패 반환에도
		// 넣는다(계약 §3.4: 실행을 잡지 못하고 실패해도 인증 준비가 돌았으면 싣는다, #532 이동찬 리뷰).
		var accountAuth map[string]string
		failed := func(execution *e2proxy.Execution, runner *e2runner.Runner) (E2HTTPRunOptions, error) {
			// Runtime이 Stop·Close와 활성 호출 drain을 확인한 뒤에만
			// Release를 호출한다. 실패한 준비도 감사 head를 봉인해 다음
			// 회차를 허용하되, 종료 불명·ACK 실패는 미봉인으로 차단한다.
			return E2HTTPRunOptions{Runner: newLocalE2HTTPRun(runner), Execution: execution, Release: release, AccountAuth: accountAuth}, ErrE2HTTPHost
		}
		recorder := e2proxy.Recorder(journal)
		if hostRecorder != nil {
			recorder = e2HTTPV3MirrorRecorder{host: hostRecorder, legacy: journal}
		}
		if input.ObserveEvent != nil {
			recorder = e2HTTPJournalObserver{next: recorder, observe: input.ObserveEvent}
		}
		var gate e2proxy.RequestApprovalGate
		if input.RequestApprovals != nil {
			if input.RequestApprovals.bind(taskctx, request.TaskIDNumber, "ARTEX", policy.RunRef, policy.Rules) != nil {
				return failed(nil, nil)
			}
			if policy.ApprovalMode == e2proxy.ApprovalConfirmEveryRequest || policy.ApprovalMode == e2proxy.ApprovalWorkbenchV1 {
				gate = input.RequestApprovals
			}
			recorder = e2HTTPJournalObserver{next: recorder, observe: input.RequestApprovals.observe, observeE3: input.RequestApprovals.observeE3}
		}
		// 화면용 시도 경로 원문에 이 실행의 보호 값(E③ 표식·기록 가림 값)이 있는지 볼 때 쓴다.
		var patternExecution atomic.Pointer[e2proxy.Execution]
		var accountSessionStore atomic.Pointer[e2HTTPSessionStore]
		var accountLoginAttempts atomic.Pointer[loginattempt.Tracker]
		var resolveSentAccount func(http.Header) string
		var pendingSentAccount func(http.Header) e2proxy.PendingSession
		var sentAccountChanged func() <-chan struct{}
		var sentSessionOriginOf func(http.Header) e2proxy.SessionOrigin
		var selectedSessionHeaders func() (http.Header, bool)
		credentialHeader := ""
		if policy.Auth != nil {
			credentialHeader = e2HTTPAuthCredentialHeader(policy.Auth)
			accountRefs := make(map[string]string, len(policy.Auth.Accounts))
			for _, account := range policy.Auth.Accounts {
				accountRefs[account.Label] = CandidateAccountRevision(account.Label, account.Credential.SHA256)
			}
			resolveSentAccount = func(sent http.Header) string {
				return resolveSentAccountRef(accountLoginAttempts.Load(), accountSessionStore.Load(), credentialHeader, accountRefs, sent)
			}
			pendingSentAccount = func(sent http.Header) e2proxy.PendingSession {
				return pendingSentSession(accountLoginAttempts.Load(), accountRefs, sent)
			}
			roles := make(map[string]string, len(policy.Auth.Accounts))
			for _, account := range policy.Auth.Accounts {
				roles[account.Label] = account.Role
			}
			sentSessionOriginOf = func(sent http.Header) e2proxy.SessionOrigin {
				return sentSessionOrigin(accountLoginAttempts.Load(), accountSessionStore.Load(), credentialHeader, roles, sent)
			}
			sentAccountChanged = func() <-chan struct{} {
				if tracker := accountLoginAttempts.Load(); tracker != nil {
					return tracker.Changed()
				}
				return nil
			}
			if policy.SelectedAccountRef != "" && len(policy.Auth.Accounts) == 1 &&
				accountRefs[policy.Auth.Accounts[0].Label] == policy.SelectedAccountRef {
				label := policy.Auth.Accounts[0].Label
				selectedSessionHeaders = func() (http.Header, bool) {
					store := accountSessionStore.Load()
					if store == nil {
						return nil, false
					}
					header := store.snapshot()[label]
					return header, len(header) > 0
				}
			}
		}
		observer := input.AttemptPathObserver
		var productObserver e2proxy.AttemptObserver
		if productPatterns {
			guard := input.ModelGuard
			productObserver = productAttemptPatterns(policy.StateDir, func(escaped string) bool {
				e := patternExecution.Load()
				if e == nil {
					return true
				}
				return observedPathProtected(escaped, guard, func(form string) bool {
					return string(e.RedactRecord([]byte(form))) != form
				})
			})
		}
		auditVersion := e2proxy.Version
		if hostRecorder != nil {
			auditVersion = e2proxy.JournalVersionV3
		}
		e3Requests := uint64(0)
		if share != nil {
			e3Requests = share.Requests
		}
		var e3Verifier e2proxy.E3Verifier
		if hostRecorder != nil {
			e3Verifier = e2HostE3Verifier{host: hostRecorder}
		}
		execution, createErr := e2proxy.NewExecution(taskctx, e2proxy.Config{ModelInputGuard: input.ModelGuard, FollowupOnly: policy.FollowupOnly, AuditVersion: auditVersion, E3Verifier: e3Verifier, E3ConfirmationRequests: e3Requests,
			E3WriteConsent: policy.E3WriteConsent, E3Resettable: policy.E3Resettable, RequestBoundary: workflowBoundary(input.Workflow), CheckAuthority: transmissionCheck, ApprovalMode: policy.ApprovalMode, RequestApproval: gate, Evaluation: policy.Evaluation, HeaderMode: policy.HeaderMode, TargetCredentialHeader: credentialHeader, ResolveSentAccount: resolveSentAccount, PendingSentAccount: pendingSentAccount, SentSessionOrigin: sentSessionOriginOf, SentAccountChanged: sentAccountChanged, SelectedSessionHeaders: selectedSessionHeaders, SelectedAccountRef: policy.SelectedAccountRef, PasswordResponse: e2HTTPPasswordResponse(policy.Auth), Scope: scope, IntentID: request.IntentID, OwnerRef: policy.OwnerRef, PolicyRevision: policy.PolicyRevision, AccountRef: policy.AccountRef, SessionRef: policy.SessionRef, ExpiresAt: policy.ValidUntil, Rules: rules, ExcludedPaths: policy.excludedPaths(), Budget: transmit.CumulativeBudget{Ledger: ledger, Key: grantKey, Binding: budgetBinding}, Recorder: recorder, RootCAs: upstreamRoots, Limits: limits, AttemptPathObserver: observer, AttemptObserver: productObserver})
		if createErr != nil {
			return failed(nil, nil)
		}
		patternExecution.Store(execution)
		if input.RequestApprovals != nil {
			input.RequestApprovals.attachExecution(request.TaskIDNumber, execution)
		}
		callRoot := filepath.Join(policy.StateDir, "calls")
		if e2HTTPCreatePrivateDirectory(callRoot) != nil {
			return failed(execution, nil)
		}
		if request.WorkerCount < 0 {
			return failed(execution, nil)
		}
		slots := 1
		if request.WorkerCount > 0 {
			slots = min(request.WorkerCount, limits.MaxConcurrent)
		}
		// 확인된 등록 계정 세션 파일(12/15 사용자 결정): 모델 직접 로그인 회차(로그인 판정기가 붙은 실행)에서 판정기가 성공으로
		// 확인한 세션을 Bash 호출마다 작업 공간에 덮어쓴다. 모델이 토큰을 명령에 옮겨 적지 않고 파일로 싣게 한다. 판정기와
		// 저장소는 러너 뒤에 붙으므로 호출 때 읽는다. 판정기가 없는 실행(프로그램 로그인·선택 후보 검증·후속)은 넣지 않는다:
		// 그 세션은 프로그램이 로그인해 받은 값이고 지침의 세션 줄·refresh_session이 따로 다룬다(파일 안내는 모델 직접 로그인
		// 지침에만 있다).
		sessionFiles := func() map[string][]byte {
			store := accountSessionStore.Load()
			if accountLoginAttempts.Load() == nil || store == nil {
				return nil
			}
			return e2HTTPSessionWorkspaceFiles(store.snapshot())
		}
		runner, createErr := e2runner.New(e2runner.Config{BashSlots: slots, Execution: execution, Helper: policy.Helper, RootDir: callRoot, CACert: filepath.Join(dir, policy.CACert.File), Proxy: proxy, CommandTimeout: workerTimeout, DrainTimeout: drainTimeout, OutputLimit: policy.Runtime.OutputLimit,
			// 같은 intent의 Bash 호출 사이에 /work를 잇는다(C29, docs/workspace-decision.md).
			PersistWorkspace: true, WorkspaceFiles: sessionFiles})
		if createErr != nil || current(taskctx) != nil {
			return failed(execution, runner)
		}
		conditions, createErr := json.Marshal(struct {
			Version                     string                 `json:"version"`
			Scope                       transmit.Scope         `json:"scope"`
			PolicyRevision              string                 `json:"policy_revision"`
			WorkerCount                 int                    `json:"worker_count"`
			ProcessLimits               e2runner.ProcessLimits `json:"process_limits"`
			QueueConsumesCommandTimeout bool                   `json:"queue_consumes_command_timeout"`
		}{"e2-runtime-conditions/v1", execution.Snapshot().Scope, policy.PolicyRevision, request.WorkerCount, runner.ProcessLimits(), true})
		if createErr != nil || e2HTTPRecordRuntimeConditions(policy.StateDir, append(conditions, '\n')) != nil {
			return failed(execution, runner)
		}
		// 모델 직접 로그인(사용자 결정 2026-11-26, docs/contracts/model-login-attempts.md): 프로그램이 실행 시작 때 로그인하지
		// 않는다. 결속된 등록 계정의 자격을 읽어 모델 지침에 넣고, 모델이 대상의 로그인 화면·API로 직접 로그인해 받은 세션을
		// 스스로 실어 보낸다. 확정 단계 다시 로그인(E③)은 아래 sessionStore.relogin이 지금 로그인 방식으로 한다.
		var auth E2HTTPAuthResult
		var credentials []agent.E2HTTPAccountCredential
		switch {
		case policy.FollowupOnly:
			// Program-only follow-up reads pinned credentials only inside its
			// learned-login call. No credential enters a Worker/model context.
		case policy.Auth != nil && (!policy.Auth.ModelLogin || policy.SelectedAccountRef != ""):
			// 인증 준비(C14): 프로그램이 계정마다 로그인 요청을 E② 인증 준비 규칙으로 한 번 보낸다. 모델 로그인을 켜지 않은
			// 정책(이전 결속)과 선택 후보 검증 회차(#950, 모델이 없는 프로그램 회차)다. 세션 값은 출력 가림 전용 값으로 등록되고
			// 실행 메모리에만 있다. 결과(값 없음)는 계정별로 실행 기록에 남긴다.
			var authErr error
			if policy.Auth.LearnedMethod != nil {
				// 선택 후보 검증의 학습 로그인(계획에 결속한 방법·계정 하나, 전용 규칙). 로그인 설정(9칸)을 쓰지 않는다.
				auth, authErr = e2HTTPSelectedLearnedLogin(taskctx, execution, dir, e2HTTPApprovedOrigin(policy), *policy.Auth, input.SelectedLogin)
			} else {
				auth, authErr = e2HTTPAuthPrep(taskctx, execution, dir, e2HTTPApprovedOrigin(policy), *policy.Auth)
			}
			accountAuth = auth.AccountAuth
			if authErr != nil || current(taskctx) != nil {
				return failed(execution, runner)
			}
		case policy.Auth != nil:
			var unread map[string]string
			credentials, unread = e2HTTPAccountCredentials(taskctx, execution, dir, *policy.Auth)
			if len(unread) > 0 {
				accountAuth = unread
			}
			if current(taskctx) != nil {
				return failed(execution, runner)
			}
		}
		// 응답 속 다른 계정 값 신호: 등록 계정 로그인 아이디를 Worker 첫 요청 전에 E②에 붙인다(값 키만 둔다). 모델 직접 로그인
		// 회차에서만 자격을 읽으므로 그 회차에서만 붙는다.
		if policy.Auth != nil && len(credentials) > 0 {
			execution.AttachAccountIdentities(e2HTTPAccountIdentities(policy.Auth.Accounts, credentials))
		}
		// 쓸 계정이 없으면(자격을 못 읽었거나 선택 검증 로그인이 안 됨) 이 실행은 계정 없이 진행한다. 첫 요청 전에 E②를
		// preserve처럼 묶는다(C14 결정 5·6).
		if policy.HeaderMode == e2proxy.HeaderTestAccountPassthrough && !policy.FollowupOnly && len(credentials) == 0 && len(auth.Sessions) == 0 {
			execution.DisableTestAccountPassthrough()
		}
		if input.OnAcquire != nil {
			verifierKey := append([]byte(nil), auditKey...)
			acquireErr := input.OnAcquire(taskctx, E2HTTPAcquired{Execution: execution, Runner: runner, Journal: journal, JournalDirectory: policy.StateDir, JournalName: "events.jsonl", AuditKey: verifierKey, PolicyFingerprintSHA256: fingerprint, PolicyConfigSHA256: policyConfigSHA, HeaderMode: policy.HeaderMode, Evaluation: e2HTTPCloneEvaluation(policy.Evaluation)})
			clear(verifierKey)
			if acquireErr != nil || current(taskctx) != nil {
				return failed(execution, runner)
			}
		}
		var refresh func(context.Context, string) (http.Header, string)
		sessionStore := newE2HTTPSessionStore(auth.Sessions, execution.Snapshot().Scope.RunRef, nil)
		accountSessionStore.Store(sessionStore)
		// 모델 직접 로그인 회차는 모델 요청마다 로그인 시도를 판정한다(계약 docs/contracts/model-login-attempts.md). Worker가
		// 첫 요청을 보내기 전에 붙인다. 판정기를 못 만들면 상한을 지킬 수 없으므로 실행을 열지 않는다.
		var loginAttempts *loginattempt.Tracker
		var prober *loginContrastProber
		var learnedLogins []agent.E2HTTPLearnedLogin
		// 계정 등록 여부와 상관없이 판정 설정이 있는 제품 회차면 붙인다. 이전 결속(프로그램 로그인)과 선택 후보 검증 회차는 제외다.
		if policy.LoginAttempts != nil && policy.SelectedAccountRef == "" && (policy.Auth == nil || policy.Auth.ModelLogin) {
			var trackerErr error
			prober = newLoginContrastProber(nil)
			loginAttempts, trackerErr = newE2HTTPLoginAttempts(taskctx, policy, credentials, sessionStore, prober, request.OnAccountLocked)
			if trackerErr != nil {
				return failed(execution, runner)
			}
			execution.AttachLoginAttempts(loginAttempts)
			accountLoginAttempts.Store(loginAttempts)
			learnedLogins = e2HTTPExplorationLearnedLogins(policy.StateDir, credentials)

		}
		programCalls := newE2HTTPProgramCalls(auth.CallRefs...)
		if prober != nil {
			// 프로그램 대조 요청은 실행 문맥 동안만 보낸다(마감·취소면 멈춤). 호출 참조는 프로그램 호출로 마감 대조에서 뺀다.
			prober.execution, prober.tracker, prober.calls = execution, loginAttempts, programCalls
			go prober.run(taskctx)
		}
		// 선택 후보 학습 로그인 실행에는 다시 로그인 경로가 없다(로그인 설정이 없고 E③ 확정 몫도 없음, 한 번만 로그인).
		if policy.Auth != nil && policy.Auth.LearnedMethod == nil && policy.HeaderMode == e2proxy.HeaderTestAccountPassthrough && (policy.FollowupOnly || len(credentials) > 0 || len(auth.Sessions) > 0) {
			authPolicy, origin := *policy.Auth, e2HTTPApprovedOrigin(policy)
			// 모델 회차에는 Worker의 refresh_session이 없다(모델이 직접 다시 로그인한다, 2026-11-26). 선택 후보 검증 회차(#950)는
			// 프로그램이 같은 계정 세션을 다시 받아야 하므로(두 번째 재검증 등) 그 경로를 남긴다.
			if len(auth.Sessions) > 0 {
				refresh = func(ctx context.Context, label string) (http.Header, string) {
					// 성공하면 다음 호출도 새 세션으로 시작한다. 같은 계정 다시 로그인은 줄을 세운다.
					return sessionStore.refresh(ctx, label, func() (http.Header, string) {
						return e2HTTPRefreshSession(ctx, execution, dir, origin, authPolicy, sessionStore.refreshes, programCalls, label, false)
					})
				}
			}
			// 확정 단계 직전 다시 로그인은 지금 로그인 방식으로 프로그램이 하고, 확정 몫을 쓰는 호출로 연다(사용자 결정
			// 2026-11-20 (가)). 처음 세션이 없어도 연다: 모델 회차의 확정 단계 계정 세션은 이 다시 로그인으로만 생긴다(모델 로그인
			// 기록 재사용이 들어오기 전까지, 계약 §7).
			sessionStore.relogin = func(ctx context.Context, label string) (http.Header, string) {
				return sessionStore.refresh(ctx, label, func() (http.Header, string) {
					return e2HTTPRefreshSession(ctx, execution, dir, origin, authPolicy, sessionStore.refreshes, programCalls, label, true)
				})
			}
			// 확정 단계 학습 로그인 재사용(모델 로그인 계약 §6-2)도 같은 실행·같은 계정 줄·같은 실패·간격 상한·확정 몫을 쓴다.
			// 허용은 Worker 승인 규칙이 정한다(E② PurposeLearnedLogin·PurposeLoginPrep).
			sessionStore.learned = func(ctx context.Context, req E2HTTPLearnedLoginRequest) (E2HTTPLearnedLoginResult, http.Header) {
				if strings.HasPrefix(policy.CaseRef, "followup-") {
					return e2HTTPLearnedLogin(ctx, execution, dir, origin, authPolicy, sessionStore.refreshes, programCalls, req, e2proxy.ProgramFollowupLogin)
				}
				return e2HTTPLearnedLogin(ctx, execution, dir, origin, authPolicy, sessionStore.refreshes, programCalls, req)
			}
			sessionStore.contrast = func(ctx context.Context, path string) E2HTTPLoginContrastResult {
				return e2HTTPLoginContrast(ctx, execution, origin, programCalls, path)
			}
		}
		var verifySelected func(context.Context, e2host.ObservationRef) (e2host.Verification, error)
		var verifyFollowup func(context.Context, e2host.ObservationRef) (e2host.Verification, error)
		if hostRecorder != nil {
			verifySelected = hostRecorder.ObservedAt
			verifyFollowup = hostRecorder.FollowupObservedAt
		}
		var selectedLogin *learnedlogin.Method
		var selectedLoginPaths []string
		if policy.Auth != nil && policy.Auth.LearnedMethod != nil && policy.SelectedAccountRef != "" {
			m := policy.Auth.LearnedMethod.Clone()
			selectedLogin = &m
			selectedLoginPaths = append([]string(nil), auth.LoginPaths...)
		}
		return E2HTTPRunOptions{Runner: newLocalE2HTTPRun(runner), Execution: execution, Release: release, ObserveResult: input.ObserveResult, VerifySelected: verifySelected, VerifyFollowup: verifyFollowup, ProofLimit: proofLimit, AccountAuth: accountAuth, Sessions: auth.Sessions, AuthEndpointRejected: maps.Clone(auth.EndpointRejected), RefreshSession: refresh, Credentials: credentials, LearnedLogins: learnedLogins, LoginAttempts: loginAttempts, sessionStore: sessionStore, programCalls: programCalls, loginContrast: prober, SelectedLogin: selectedLogin, SelectedLoginPaths: selectedLoginPaths, SelectedAuthCheck: input.SelectedAuthCheck}, nil
	}
	// 진단 Worker의 insert_assets는 검사를 거친 일반 규칙과 인증 준비 규칙의 origin을 쓴다(C24).
	approvedOrigins := make([]string, 0, len(policy.Rules))
	modelWrite := false
	for _, rule := range policy.Rules {
		if rule.Purpose == "" || rule.Purpose == e2proxy.PurposeAuthPrep {
			approvedOrigins = append(approvedOrigins, rule.Origin)
		}
		if rule.Purpose == "" {
			modelWrite = modelWrite || e2HTTPWriteMethods(rule.Methods)
		}
	}
	options := E2HTTPRuntimeOptions{Workflow: input.Workflow, CaptureSelectedProof: input.CaptureSelectedProof, RequestApprovals: input.RequestApprovals, PolicyFingerprintSHA256: fingerprint, PolicyConfigSHA256: policyConfigSHA, HeaderMode: policy.HeaderMode, Evaluation: e2HTTPCloneEvaluation(policy.Evaluation), AuthorityContext: authorityCtx, CheckAuthority: current, AuthorizeIntent: authorize, Expected: expected, Acquire: acquire, RunRequests: policy.MaxRequests, MaxWorkerTurns: policy.Runtime.MaxWorkerTurns, MaxToolCalls: policy.Runtime.MaxToolCalls, WorkerTimeout: workerTimeout, MaxPlannerRounds: policy.Runtime.MaxPlannerRounds, MaxIntentRuns: policy.Runtime.MaxIntentRuns, DrainTimeout: drainTimeout, PlannerLimits: input.PlannerLimits, WebSearch: input.WebSearch, ApprovedOrigins: approvedOrigins, ModelWriteApproved: modelWrite,
		Accounts: e2HTTPPlannerAccountBindings(policy.Auth)}
	if current(ctx) != nil {
		clear(auditKey)
		return empty, ErrE2HTTPHost
	}
	options.PromptProjection = true
	return options, nil
}

type e2HTTPJournalObserver struct {
	next    e2proxy.Recorder
	observe func(context.Context, e2proxy.Event) error
	// observeE3는 확정 단계 사건 중 이 관찰자가 다뤄야 하는 것만 받는다(승인 이력 갱신). nil이면 확정 사건을 넘기지
	// 않는다. 확정 사건은 일반 observe에 넘기지 않는다: 평가 관찰기도 이 관찰자를 쓰고 그 오류는 감사 실패로 번진다.
	// 실패를 반환하지 않으므로 확정 사건 기록을 실패로 만들지 않는다.
	observeE3 func(context.Context, e2proxy.Event)
}

// 제품 화면의 v2 흐름(화면 사본)은 Host가 ACK한 행을 투영한다. E③ 확정 단계 행은 E3Audit을 뺀 화면 투영
// (e2proxy.E3ScreenProjection)으로 싣는다. 판정·근거 검증은 계속 Host v3 저널만 쓴다. 사본에 확정 행이 없으면 작업대
// 보낸 요청 총계·요청 목록에서 확정 요청이 빠졌다(2026-11-25 화면 회차, 사용자·이동찬 결정 (가)).
type e2HTTPV3MirrorRecorder struct {
	host   e2proxy.Recorder
	legacy *e2proxy.Journal
}

func (r e2HTTPV3MirrorRecorder) Record(ctx context.Context, event e2proxy.Event) error {
	if r.host == nil || r.legacy == nil {
		return e2proxy.ErrAudit
	}
	if err := r.host.Record(ctx, event); err != nil {
		return err
	}
	if e3ProgramEvent(event) {
		event = e2proxy.E3ScreenProjection(event)
	}
	// 사본은 Host v3 순번이 아니라 자기 MAC 체인의 다음 순번을 쓴다(11/20 회차 마감 실패에서 고침). Host v3 저널이 권위
	// 원본이다. 사본 기록 실패는 일반 행과 같게 감사 실패다(사본이 빠지면 총계가 저널과 맞지 않는다). 기록은 실행의 기록
	// 잠금으로 직렬화된다(e2proxy Execution.recordEvent).
	event.Version = e2proxy.Version
	event.Index = r.legacy.Checkpoint().Sequence + 1
	return r.legacy.Record(ctx, event)
}

func (r e2HTTPJournalObserver) Record(ctx context.Context, event e2proxy.Event) error {
	if err := r.next.Record(ctx, event); err != nil {
		return err
	}
	if e3ProgramEvent(event) {
		if r.observeE3 != nil {
			r.observeE3(ctx, event)
		}
		return nil
	}
	if err := r.observe(ctx, event); err != nil {
		return ErrE2HTTPHost
	}
	return nil
}

func e3ProgramEvent(event e2proxy.Event) bool {
	return event.Program.IsE3()
}

func workflowBoundary(c *diagnosisflow.Controller) e2proxy.RequestBoundary {
	if c == nil {
		return nil
	}
	return c
}

// e2HTTPDiagnosisRequests는 회차 승인 수 N에서 같은 회차 탐색 몫을 뺀 진단 E② 예산이다. 몫을 모르거나 남지 않으면
// 진단 실행을 만들지 않는다. 탐색과 진단이 각각 N을 받아 합계 2N이 되는 조립을 막는다(P1-E).
// e2HTTPProofReserve는 E③ 확정 단계가 Host에서 받을 수 있는 근거 체크포인트 수의 최대치다. 확정 단계의 검증은 그 단계
// 송신 하나 뒤 head마다 많아야 하나(같은 head는 한 번만 셈)라 확정 몫 요청 최대치(다시 로그인 5 + 신원 2 + 종류 16 × 4)에
// 확정 단계 첫 송신 전 head 하나를 더한다.
const e2HTTPProofReserve = E3ConfirmationFixedRequests + E3ConfirmationRequestsPerType*e3contract.MaxDeclarationTypes + 1

// e2HTTPProofLimit은 실행 하나의 Host 근거 체크포인트 상한 = 실행 요청 수 N + E③ 확정 단계 최대치다(2026-12-04). 일반
// 관찰 근거(모델 단계 호출 마감·후보 검증·후속 실행)는 송신을 마친 시도마다 많아야 하나라 N을 넘지 않는다. 상한이 Host
// 최대치를 넘으면 오류다(제품 대상 요청 코드 상한 4000이면 4072라 닿지 않는다).
func e2HTTPProofLimit(runRequests uint64) (int, error) {
	if runRequests == 0 || runRequests > uint64(e2host.MaxProofLimit-e2HTTPProofReserve) {
		return 0, ErrE2HTTPHost
	}
	return int(runRequests) + e2HTTPProofReserve, nil
}

// 근거 상한에 닿아 근거를 받지 못한 단계(진단 로그 stage)다.
const (
	e2HTTPProofStageWorker       = "worker"
	e2HTTPProofStageCandidate    = "candidate_verification"
	e2HTTPProofStageFollowup     = "remediation_followup"
	e2HTTPProofLimitReasonCode   = "proof_limit"
	e2HTTPProofLimitReachedEvent = "proof_limit_reached"
)

// e2HTTPProofLimitReached는 Host 근거 조회가 실행 상한(ErrProofLimit)으로 거절됐으면 진단 로그에 남긴다(단계·그때까지 내준
// 근거 수 = 상한). 그 밖의 오류는 부른 쪽이 다룬다. 상한은 실행 요청 수를 따르므로 닿으면 계산이 틀린 것이다(경보).
func e2HTTPProofLimitReached(ctx context.Context, lease *E2HTTPRunOptions, err error, stage string) {
	if !errors.Is(err, e2host.ErrProofLimit) {
		return
	}
	count := 0
	if lease != nil {
		count = lease.ProofLimit
	}
	log.Printf(logT("[e2-host] 근거 상한 도달: 단계 %s, 내준 근거 %d"), stage, count)
	_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "server", Event: e2HTTPProofLimitReachedEvent, Stage: stage,
		Status: "denied", ReasonCode: e2HTTPProofLimitReasonCode, Count: count})
}

func e2HTTPDiagnosisRequests(runRequests uint64, request E2HTTPRequest) (uint64, error) {
	if runRequests == 0 || request.ExplorationUnknown || request.ExplorationRequests >= runRequests {
		return 0, ErrE2HTTPBudgetLimited
	}
	return runRequests - request.ExplorationRequests, nil
}

// resolveSentAccountRef는 진단 요청이 실은 세션의 계정 결속 참조를 정한다(빈 값 = 귀속 안 함). 모델 직접 로그인 회차에서는
// 성공한 로그인 세션을 실었는지로 정한다(값이 정확히 같은 헤더가 아니어도, 브라우저·curl이 다른 쿠키를 같이 실어도). 성공하지
// 않은 세션이나 두 계정 세션은 귀속하지 않는다. 판정기가 계정 세션을 찾지 못한 요청만 보호 세션 저장소와 정확히 대조한다.
func resolveSentAccountRef(tracker *loginattempt.Tracker, store *e2HTTPSessionStore, credentialHeader string, accountRefs map[string]string, sent http.Header) string {
	if tracker != nil {
		// 성공한 세션 A와 미확인 세션 B가 함께 실린 경우 AccountOf는 A만 보지만 SessionOf는 혼합을 보고한다. 미확인 세션만 실은
		// 요청도 귀속하지 않는다. 두 경우 모두 한 계정으로 귀속하거나 저장소 대조로 다시 시도하지 않는다.
		use := tracker.SessionOf(sent)
		if use.Mixed || use.Label != "" && !use.Confirmed {
			return ""
		}
		if use.Label != "" {
			return accountRefs[use.Label]
		}
	}
	if store == nil {
		return ""
	}
	label, ok := store.matchSentAccount(sent, credentialHeader)
	if !ok {
		return ""
	}
	return accountRefs[label]
}

// pendingSentSession은 요청이 실은 세션이 등록 계정 한 곳의 아직 확인되지 않은 모델 로그인 세션이면(resolveSentAccountRef가
// 귀속하지 않는 미확인 갈래) 그 귀속을 나중에 다시 물을 손잡이를 준다. 아니면 nil이다. 손잡이가 있으면 E②가 그 요청의 값 기억을
// 로그인 확인까지 미룬다(Config.PendingSentAccount). 두 계정 세션이 섞였으면 SessionOf가 라벨을 비우므로(Mixed) nil이다.
// 손잡이는 헤더 원문 대신 값 digest(loginattempt.SentDigest)만 든다(#1230 이동찬 P1·민준 2026-12-09).
func pendingSentSession(tracker *loginattempt.Tracker, accountRefs map[string]string, sent http.Header) e2proxy.PendingSession {
	if tracker == nil {
		return nil
	}
	digest := loginattempt.DigestSent(sent)
	if use := tracker.SessionOfDigest(digest); use.Label == "" || use.Confirmed {
		return nil
	}
	return pendingSentSessionHandle{tracker: tracker, accountRefs: accountRefs, sent: digest}
}

// pendingSentSessionHandle은 pendingSentSession의 손잡이다. 귀속은 resolveSentAccountRef의 판정기 갈래와 같다: 확인되면 그 계정,
// 아직 미확인이면 기다림, 그 밖(실패·혼합·세션 없음)이면 귀속하지 않는다. 판정기가 세션을 못 찾은 요청의 보호 저장소 정확 대조는
// 미확인 세션을 실은 요청에는 처음부터 해당하지 않아 하지 않는다.
type pendingSentSessionHandle struct {
	tracker     *loginattempt.Tracker
	accountRefs map[string]string
	sent        loginattempt.SentDigest
}

func (h pendingSentSessionHandle) Resolve() (string, bool) {
	use := h.tracker.SessionOfDigest(h.sent)
	switch {
	case use.Mixed || use.Label == "":
		return "", false
	case use.Confirmed:
		return h.accountRefs[use.Label], false
	}
	return "", true
}

// sentSessionOrigin은 요청이 실은 세션의 출처다(docs/contracts/session-origin-writes.md). 로그인 판정기가 등록 밖 아이디 로그인의
// 세션 값을 찾거나 자격 헤더 자체를 등록 계정 세션으로 확인하지 못하면 unregistered다. 아니면 판정기(확인 전 세션 포함)와
// 보호 세션 저장소 정확 대조로 찾은 계정 가운데 운영자가 관리자로 진술한 계정이 있으면 admin이다. 두 계정 세션을 섞어
// 실은 요청도 그 가운데 관리자가 있으면 admin이다.
func sentSessionOrigin(tracker *loginattempt.Tracker, store *e2HTTPSessionStore, credentialHeader string, roles map[string]string, sent http.Header) e2proxy.SessionOrigin {
	var labels []string
	if tracker != nil {
		carried := tracker.CarriedSessionsOf(sent)
		if carried.Unregistered {
			return e2proxy.SessionOriginUnregistered
		}
		labels = carried.Accounts
	}
	// 등록 계정 쿠키와 출처를 모르는 Authorization을 함께 실으면 계정 귀속은 쿠키만 보고 성공할 수 있다. 대상이 자격
	// 헤더를 우선할 수 있으므로 각 자격 헤더도 등록 계정 로그인 세션이어야 한다. 보호 저장소의 정확한 전체 세션은 두 헤더를
	// 함께 쓰는 등록 계정 세션까지 확인하므로 그대로 인정한다.
	if unregisteredCredentialHeader(tracker, store, credentialHeader, sent) {
		return e2proxy.SessionOriginUnregistered
	}
	if store != nil {
		if label, ok := store.matchSentAccount(sent, credentialHeader); ok {
			labels = append(labels, label)
		}
	}
	for _, label := range labels {
		if roles[label] == diagnosisprep.AccountRoleAdmin {
			return e2proxy.SessionOriginAdmin
		}
	}
	return e2proxy.SessionOriginNone
}

func unregisteredCredentialHeader(tracker *loginattempt.Tracker, store *e2HTTPSessionStore, custom string, sent http.Header) bool {
	if store != nil {
		if _, ok := store.matchSentAccount(sent, custom); ok {
			return false
		}
	}
	seen := map[string]bool{}
	for _, name := range []string{"Authorization", custom} {
		key := http.CanonicalHeaderKey(name)
		if key == "" || key == "Cookie" || seen[key] || len(sent.Values(key)) == 0 {
			continue
		}
		seen[key] = true
		for _, value := range sent.Values(key) {
			if tracker == nil || len(tracker.CarriedSessionsOf(http.Header{key: {value}}).Accounts) == 0 {
				return true
			}
		}
	}
	return false
}

// e2HTTPWriteMethods는 메서드 목록에 쓰기 메서드(GET·HEAD·OPTIONS 밖)가 있는지 본다.
func e2HTTPWriteMethods(methods []string) bool {
	for _, m := range methods {
		switch strings.ToUpper(m) {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
		default:
			return true
		}
	}
	return false
}
