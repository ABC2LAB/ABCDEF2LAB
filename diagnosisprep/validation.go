package diagnosisprep

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"github.com/Autumn-27/artex/llmpolicy"
	"io"
	"net"
	"net/netip"
	"net/url"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Autumn-27/artex/diagnosis"
	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/internal/pathscope"
)

var reference = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// init 인스턴스 = /proc/self/ns/pid 링크 값 + /proc/self/stat 시작 tick. 예: pid:[4026532281]@123456
// 해제 감사 기록(release_contract.go)도 같은 형식을 검사하므로 플랫폼과 무관한 이 파일에 둔다.
var initInstancePattern = regexp.MustCompile(`^pid:\[[0-9]{1,20}\]@[0-9]{1,20}$`)
var digestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
var reasonPattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

func validText(s string, limit int) bool {
	if s == "" || len(s) > limit || !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}
func validTask(id string) bool {
	n, e := strconv.ParseInt(id, 10, 64)
	return e == nil && n > 0 && strconv.FormatInt(n, 10) == id
}

// CanonicalInput은 문자열만 검사한다. 설치 승인·DNS·연결 권위를 만들지 않는다.
func CanonicalInput(input Input) (Input, error) {
	if input.WorkflowMode != "" && !diagnosisflow.ValidMode(input.WorkflowMode) || len(input.ExcludedPaths) > 2048 || input.ExcludedPaths != "" && input.WorkflowMode == "" {
		return Input{}, ErrProtocol
	}
	// 옛 회차별 시험 계정 동의(external_test_accounts)와 '로그인 없이 점검'(without_test_accounts)은 서로 반대 진술이다.
	if input.ExternalTestAccounts && input.WithoutTestAccounts {
		return Input{}, ErrProtocol
	}
	if input.ExcludedPaths != "" {
		paths := strings.Split(input.ExcludedPaths, "\n")
		if len(paths) > pathscope.MaxExcluded {
			return Input{}, ErrProtocol
		}
		// E② 정책 검사와 같은 문법 검사다(E②도 제외 경로를 집행, #627).
		for _, p := range paths {
			if !pathscope.ValidExcluded(p) {
				return Input{}, ErrProtocol
			}
		}
	}

	raw := input.TargetURL
	if len(raw) == 0 || len(raw) > 2048 || !reference.MatchString(input.ProfileID) || (input.DisplayName != "" && !validText(input.DisplayName, 160)) {
		return Input{}, ErrProtocol
	}
	for _, r := range raw {
		if r > 127 || r <= 32 || r == 127 {
			return Input{}, ErrProtocol
		}
	}
	if strings.ContainsAny(raw, "\\%?#") {
		return Input{}, ErrProtocol
	}
	// http 대상도 받는다(C22, 2026-11-13 결정). 대상 소유는 DNS 증명·본인 진술로 확인하고, TLS 고정은 https 대상에만 쓴다.
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || u.User != nil || u.Opaque != "" || u.RawPath != "" || u.RawQuery != "" || u.Fragment != "" {
		return Input{}, ErrProtocol
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || strings.HasSuffix(host, ".") || strings.Contains(host, "%") {
		return Input{}, ErrProtocol
	}
	bracketed := strings.HasPrefix(u.Host, "[")
	if addr, err := netip.ParseAddr(host); err == nil {
		if bracketed != addr.Is6() {
			return Input{}, ErrProtocol
		}
		if addr.Is4In6() || addr.Zone() != "" || addr.String() != host {
			return Input{}, ErrProtocol
		}
	} else {
		if bracketed {
			return Input{}, ErrProtocol
		}
		if strings.Contains(host, ":") || len(host) > 253 {
			return Input{}, ErrProtocol
		}
		numeric := true
		for _, label := range strings.Split(host, ".") {
			if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
				return Input{}, ErrProtocol
			}
			for _, c := range label {
				if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
					return Input{}, ErrProtocol
				}
				if c < '0' || c > '9' {
					numeric = false
				}
			}
		}
		// 브라우저별 정수·축약 IPv4 해석을 받아들이지 않는다.
		if numeric {
			return Input{}, ErrProtocol
		}
		last := host[strings.LastIndex(host, ".")+1:]
		if _, e := strconv.ParseUint(last, 10, 64); e == nil || strings.HasPrefix(last, "0x") {
			return Input{}, ErrProtocol
		}
	}
	port := u.Port()
	if strings.HasSuffix(u.Host, ":") {
		return Input{}, ErrProtocol
	}
	if port != "" {
		n, e := strconv.Atoi(port)
		if e != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
			return Input{}, ErrProtocol
		}
	}
	if (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") {
		port = ""
	}
	authority := host
	if strings.Contains(host, ":") {
		authority = "[" + host + "]"
	}
	if port != "" {
		authority = net.JoinHostPort(host, port)
	}
	path := u.Path
	if path == "" {
		path = "/"
	}
	if !strings.HasPrefix(path, "/") || strings.Contains(path, "//") {
		return Input{}, ErrProtocol
	}
	for _, segment := range strings.Split(path, "/") {
		if segment == "." || segment == ".." {
			return Input{}, ErrProtocol
		}
	}
	input.TargetURL = u.Scheme + "://" + authority + path
	return input, nil
}

func ValidateRequest(r Request) error {
	if (r.ExternalTransferConfirmed && r.Command != Start) || r.Version != Version || !reference.MatchString(r.RequestID) || !validText(r.Principal, 256) {
		return ErrProtocol
	}
	noInput := r.Input == nil
	if r.Command != ListRuns && r.Runs != nil {
		return ErrProtocol
	}
	if r.Command != ProductControl && r.Product != nil {
		return ErrProtocol
	}
	if (r.Command == Release) != (r.Release != nil) {
		return ErrProtocol
	}
	switch r.Command {
	case ProductControl:
		if r.JobID != "" || r.ExpectedRevision != 0 || r.IdempotencyKey != "" || !noInput || r.TaskID != "" || !validProductRequest(r.Product) {
			return ErrProtocol
		}
	case ListRuns:
		if r.JobID != "" || r.ExpectedRevision != 0 || r.IdempotencyKey != "" || !noInput || r.TaskID != "" || !validRunListRequest(r.Runs) {
			return ErrProtocol
		}
	case Catalog:
		if r.JobID != "" || r.ExpectedRevision != 0 || r.IdempotencyKey != "" || !noInput || r.TaskID != "" {
			return ErrProtocol
		}
	case Create:
		if r.JobID != "" || r.ExpectedRevision != 0 || !reference.MatchString(r.IdempotencyKey) || noInput || r.TaskID != "" {
			return ErrProtocol
		}
		if _, err := CanonicalInput(*r.Input); err != nil {
			return err
		}
	case Lookup:
		if r.JobID != "" || r.ExpectedRevision != 0 || !reference.MatchString(r.IdempotencyKey) || !noInput || r.TaskID != "" {
			return ErrProtocol
		}
	case Validate:
		if !reference.MatchString(r.JobID) || r.ExpectedRevision == 0 || r.IdempotencyKey != "" || !noInput || r.TaskID != "" {
			return ErrProtocol
		}
	case Start:
		if !reference.MatchString(r.JobID) || r.ExpectedRevision == 0 || !reference.MatchString(r.IdempotencyKey) || !noInput || r.TaskID != "" {
			return ErrProtocol
		}
	case Status:
		if !reference.MatchString(r.JobID) || r.ExpectedRevision != 0 || r.IdempotencyKey != "" || !noInput || r.TaskID != "" {
			return ErrProtocol
		}
	case Stop:
		if !reference.MatchString(r.JobID) || r.ExpectedRevision == 0 || r.IdempotencyKey != "" || !noInput || r.TaskID != "" {
			return ErrProtocol
		}
	case AuthorizeTask:
		if r.JobID != "" || r.ExpectedRevision != 0 || r.IdempotencyKey != "" || !noInput || !validTask(r.TaskID) {
			return ErrProtocol
		}
	case ReleaseStatus:
		if r.JobID != "" || r.ExpectedRevision != 0 || r.IdempotencyKey != "" || !noInput || r.TaskID != "" {
			return ErrProtocol
		}
	case Release:
		if !reference.MatchString(r.JobID) || r.ExpectedRevision == 0 || r.IdempotencyKey != "" || !noInput || r.TaskID != "" || !validReleaseReason(r.Release.Reason) {
			return ErrProtocol
		}
	default:
		return ErrProtocol
	}
	return nil
}

func validBudget(b Budget) bool {
	return b.Requests >= 0 && b.ModelRequests >= 0 && b.InputTokens >= 0 && b.OutputTokens >= 0 && b.CostUSDMicros >= 0 && b.DurationSeconds >= 0
}

// openRouterRecordModel은 기록에서 읽을 수 있는 외부 모델이다: 보낼 수 있는 모델(llmpolicy 허용 목록, 회차는 승인 manifest의
// 모델 하나로 보내고 launch·전송이 정확히 대조) + 2026-11-14 전에 만든 작업·설치 기록의 3.5(그 모델로는 보내지 못함).
func openRouterRecordModel(model string) bool {
	return llmpolicy.OpenRouterRecordModel(model)
}

func validModel(m *ModelInfo) bool {
	if m == nil {
		return true
	}
	return m.Mode == "openrouter" && openRouterRecordModel(m.Model) && validText(m.Provider, 128) && m.Provider != "" && m.ExternalTransfer && m.InputPerCall == 262144 && m.OutputPerCall > 0 && m.OutputPerCall <= m.InputPerCall
}
func validScope(s *Scope) bool {
	if s == nil {
		return true
	}
	if !validModel(s.Model) || !reference.MatchString(s.TargetRef) || !reference.MatchString(s.ScopeRef) || !reference.MatchString(s.AttestationRef) || !validText(s.ApprovalMode, 64) || !validText(s.QueryPolicy, 64) || !validText(s.BodyPolicy, 64) || !validBudget(s.Budget) || s.MaxBodyBytes < 0 || s.ExpiresAt.IsZero() || len(s.PathPrefixes) == 0 || len(s.PathPrefixes) > 64 || len(s.Methods) == 0 || len(s.Methods) > 8 {
		return false
	}
	input, err := CanonicalInput(Input{TargetURL: s.Origin, ProfileID: "scope"})
	if err != nil || input.TargetURL != s.Origin+"/" {
		return false
	}
	for _, p := range s.PathPrefixes {
		scope, ok := pathscope.Parse(p)
		if !ok {
			return false
		}
		c, e := CanonicalInput(Input{TargetURL: s.Origin + scope.Path, ProfileID: "scope"})
		if e != nil || c.TargetURL != s.Origin+scope.Path {
			return false
		}
	}
	for _, m := range s.Methods {
		// 쓰기 메서드는 대상 등록이 되돌릴 수 있는 쓰기 승인과 함께 넣었을 때만 여기 온다. 자동 모드(preauthorized_scope)도
		// 건별 확인 없이 쓴다(C21).
		if m != "GET" && m != "HEAD" && m != "POST" && m != "PUT" && m != "PATCH" {
			return false
		}
	}
	return true
}
func validUsage(u *ModelUsage) bool {
	return u == nil || (u.Requests >= 0 && u.InputTokens >= 0 && u.OutputTokens >= 0 && u.ReservedInputTokens >= 0 && u.ReservedOutputTokens >= 0 && u.CostUSDMicros >= 0 && u.ReservedCostUSDMicros >= 0 && u.UnknownUsageCalls >= 0 && u.UnknownUsageCalls <= u.Requests)
}
func validPhase(p Phase) bool {
	switch p {
	case DraftPhase, ScopeCheck, TaskCreation, Planning, Authority, Gateway, ExecutionPhase, Closure, Report:
		return true
	}
	return false
}
func terminal(s State) bool { return s == Completed || s == Cancelled || s == Failed }
func active(s State) bool   { return s == Preparing || s == Running || s == Stopping }
func validJob(j Job) bool {
	if !validRunTiming(j.Started, j.DrainComplete, j.StartedAt, j.FinishedAt) || !validTimeLimit(j.TimeLimit, j.PreparationStarted) {
		return false
	}
	if j.Scope != nil && j.Scope.ApprovalMode == "workbench_selective_v1" && j.Input.WorkflowMode != "user_approval_v1" {
		return false
	}
	if !reference.MatchString(j.ID) || j.Revision == 0 || !digestPattern.MatchString(j.SourceDigest) || !validPhase(j.Phase) || !validScope(j.Scope) || !validUsage(j.ModelUsage) || (j.ReasonCode != "" && !reasonPattern.MatchString(j.ReasonCode)) || (j.TaskID != "" && !validTask(j.TaskID)) {
		return false
	}
	in, e := CanonicalInput(j.Input)
	if e != nil || in != j.Input {
		return false
	}
	switch j.AuthorityState {
	case AuthorityNotIssued, AuthorityIssued, AuthorityConsumed, AuthorityUnknown:
	default:
		return false
	}
	if j.Started && (!j.PreparationStarted || j.TaskID == "" || (j.AuthorityState != AuthorityConsumed && j.AuthorityState != AuthorityUnknown)) {
		return false
	}
	if (j.DrainComplete || j.ResultReady) && !j.PreparationStarted {
		return false
	}
	if j.ResultReady && j.TaskID == "" {
		return false
	}
	if !validJobResult(j) {
		return false
	}
	switch j.State {
	case AwaitingApproval, Ready:
		return !j.PreparationStarted && !j.Started && !j.DrainComplete && !j.ResultReady && j.TaskID == "" && j.AuthorityState == AuthorityNotIssued
	case Preparing:
		return j.PreparationStarted && !j.Started
	case Running:
		return j.PreparationStarted && j.Started && !j.DrainComplete && !j.ResultReady
	case Stopping:
		return j.PreparationStarted && !j.ResultReady
	case Completed:
		return j.PreparationStarted && j.Started && j.DrainComplete && j.ResultReady
	case Cancelled, Failed:
		return j.PreparationStarted && j.DrainComplete && (!j.Started || j.ResultReady)
	case Unknown:
		return j.PreparationStarted
	default:
		return false
	}
}

// validJobResult는 실행 결과 칸의 계약 규칙이다(docs/contracts/run-outcome-states.md §3.2).
func validJobResult(j Job) bool {
	if j.DiagnosticLogIncomplete && j.State != Completed {
		return false
	}
	if j.AccountAuth != nil && (!accountAuthState(j.State) || !diagnosis.ValidAccountAuth(j.AccountAuth)) {
		return false
	}
	if !validAccountAuthTimes(j.State, j.AccountAuth, j.AccountAuthAt) {
		return false
	}
	if j.IntentOutcomes != nil && (!j.IntentOutcomes.Valid() || j.State != Completed && j.State != Cancelled) {
		return false
	}
	if j.Outcome == "" {
		return j.ClosingReason == "" && (j.State != Completed || j.IntentOutcomes == nil)
	}
	if j.State != Completed || j.IntentOutcomes == nil {
		return false
	}
	return diagnosis.RunResult{Outcome: j.Outcome, ClosingReason: j.ClosingReason, IntentOutcomes: *j.IntentOutcomes}.Valid()
}
func validError(code string) bool {
	switch code {
	case "invalid_request", "not_found", "forbidden", "revision_conflict", "idempotency_conflict", "approval_changed", "approval_required", "busy", "budget_exhausted", "capacity", "unavailable", "unknown", "service_closed", "snapshot_changed":
		return true
	}
	return validReleaseError(code)
}
func ValidateResponse(r Request, response Response) error {
	if ValidateRequest(r) != nil || response.Version != Version || response.RequestID != r.RequestID {
		return ErrProtocol
	}
	if r.Command != ListRuns && response.RunPage != nil {
		return ErrProtocol
	}
	if r.Command != ProductControl && response.Product != nil {
		return ErrProtocol
	}
	if r.Command != ReleaseStatus && r.Command != Release && response.Release != nil {
		return ErrProtocol
	}
	if response.Error != "" {
		if response.Product != nil || response.RunPage != nil || response.Release != nil || response.Confirmation != nil || (validReleaseError(response.Error) && r.Command != Release) {
			return ErrProtocol
		}
		if !validError(response.Error) || response.Job != nil || response.Authorized != nil || len(response.Profiles) != 0 {
			return ErrProtocol
		}
		// 거절 사유는 Start의 busy에만, 닫힌 목록 값으로만 온다.
		if response.BusyReason != "" && (response.Error != "busy" || r.Command != Start || !ValidBusyReason(response.BusyReason)) {
			return ErrProtocol
		}
		return nil
	}
	if response.BusyReason != "" {
		return ErrProtocol
	}
	// 확정 단계 상태는 회차를 돌려준 Status에만, 계약 모양으로만 온다.
	if response.Confirmation != nil && (r.Command != Status || response.Job == nil || !validProductConfirmationState(*response.Confirmation)) {
		return ErrProtocol
	}
	switch r.Command {
	case ListRuns:
		if response.Job != nil || response.Authorized != nil || len(response.Profiles) != 0 || !validRunPage(r, response.RunPage) {
			return ErrProtocol
		}

	case ProductControl:
		if response.Product == nil || response.Job != nil || response.Authorized != nil || len(response.Profiles) != 0 || len(response.Product.Targets) > 128 ||
			len(response.Product.Accounts) > MaxTargetAccounts {
			return ErrProtocol
		}
		consentOp := r.Product.Operation == "external_consent" || r.Product.Operation == "external_consent_record"
		if response.Product.ExternalConsent != nil && (!consentOp || response.Product.Reason != "" || !validProductExternalConsent(*response.Product.ExternalConsent)) {
			return ErrProtocol
		}
		if consentOp && response.Product.Reason == "" && response.Product.ExternalConsent == nil {
			return ErrProtocol
		}
		if response.Product.Login != nil && !ValidTargetLogin(*response.Product.Login) {
			return ErrProtocol
		}
		candidateLoginOp := r.Product.Operation == "target_login_candidate"
		if response.Product.CandidateLogin != nil && (!candidateLoginOp || response.Product.Reason != "" || response.Product.Login != nil ||
			!validProductCandidateLogin(*response.Product.CandidateLogin)) {
			return ErrProtocol
		}
		if candidateLoginOp && response.Error == "" && response.Product.Reason == "" && response.Product.CandidateLogin == nil {
			return ErrProtocol
		}
		declarationOp := r.Product.Operation == "declaration" || r.Product.Operation == "declaration_put"
		if response.Product.Declaration != nil && (!declarationOp || response.Product.Reason != "" || !validProductDeclaration(*response.Product.Declaration)) {
			return ErrProtocol
		}
		resetOp := r.Product.Operation == "reset_confirmation" || r.Product.Operation == "reset_confirm"
		if response.Product.Reset != nil && (!resetOp || response.Product.Reason != "" || !validProductResetState(*response.Product.Reset)) {
			return ErrProtocol
		}
		if response.Product.Field != "" && (r.Product.Operation != "declaration_put" || response.Product.Reason != "invalid_declaration" || !ValidDeclarationField(response.Product.Field)) {
			return ErrProtocol
		}
		policySourceOp := r.Product.Operation == "policy_source"
		if response.Product.PolicySource != nil && (!policySourceOp || response.Product.Reason != "" || !validProductPolicySource(*response.Product.PolicySource)) {
			return ErrProtocol
		}
		if policySourceOp && response.Error == "" && response.Product.Reason == "" && (response.Product.PolicySource == nil || response.Product.Confirmation == nil) {
			return ErrProtocol
		}
		if response.Product.Confirmation != nil && (!policySourceOp || response.Product.Reason != "" || !validProductConfirmationState(*response.Product.Confirmation)) {
			return ErrProtocol
		}
		// 흐름 사건 이력은 workflow_events에만, 요청한 회차의 쪽 모양으로만 온다.
		eventsOp := r.Product.Operation == "workflow_events"
		if response.Product.WorkflowEvents != nil && (!eventsOp || response.Product.Reason != "" || response.Product.Workflow != nil || !diagnosisflow.ValidEventPage(*response.Product.WorkflowEvents, r.Product.JobID)) {
			return ErrProtocol
		}
		if eventsOp && response.Product.Reason == "" && response.Product.WorkflowEvents == nil {
			return ErrProtocol
		}
		followupSourcesOp := r.Product.Operation == "followup_sources"
		if response.Product.FollowupSources != nil && (!followupSourcesOp || response.Product.Reason != "" || !ValidProductFollowupSources(*response.Product.FollowupSources)) {
			return ErrProtocol
		}
		if followupSourcesOp && response.Error == "" && response.Product.Reason == "" && response.Product.FollowupSources == nil {
			return ErrProtocol
		}
		accounts := response.Product.Accounts
		if response.Product.Account != nil {
			accounts = append(append([]ProductAccount(nil), accounts...), *response.Product.Account)
		}
		seen := map[string]bool{}
		for i, a := range accounts {
			if !validProductAccount(a) || i < len(response.Product.Accounts) && seen[a.Label] {
				return ErrProtocol
			}
			seen[a.Label] = true
		}
	case Catalog:
		if response.Job != nil || response.Authorized != nil || len(response.Profiles) > 256 {
			return ErrProtocol
		}
		seen := map[string]bool{}
		for _, p := range response.Profiles {
			if (p.Workflow != nil && (!p.Workflow.Valid() || p.WorkflowRequestLimit < 1)) || p.WorkflowRequestLimit < 0 || p.WorkflowRequestLimit > MaxTargetRequests || !validModel(p.Model) || !reference.MatchString(p.ID) || seen[p.ID] || !reference.MatchString(p.ModelProfileRef) || !validText(p.Label, 160) || !validText(p.ModelLabel, 160) {
				return ErrProtocol
			}
			seen[p.ID] = true
		}
	case ReleaseStatus:
		if response.Release == nil || response.Job != nil || response.Authorized != nil || len(response.Profiles) != 0 || !validReleaseView(*response.Release) {
			return ErrProtocol
		}
	case Release:
		if response.Release == nil || response.Release.Record == nil || response.Release.Record.JobID != r.JobID || response.Release.Refusal != ReleasePending ||
			!validReleaseView(*response.Release) || response.Job == nil || !validJob(*response.Job) || response.Job.ID != r.JobID || response.Authorized != nil || len(response.Profiles) != 0 {
			return ErrProtocol
		}
	case AuthorizeTask:
		if response.Authorized == nil || len(response.Profiles) != 0 {
			return ErrProtocol
		}
		if *response.Authorized {
			if response.Job == nil || !validJob(*response.Job) || response.Job.TaskID != r.TaskID {
				return ErrProtocol
			}
		} else if response.Job != nil {
			return ErrProtocol
		}
	default:
		if response.Job == nil || !validJob(*response.Job) || response.Authorized != nil || len(response.Profiles) != 0 {
			return ErrProtocol
		}
		if r.JobID != "" && response.Job.ID != r.JobID {
			return ErrProtocol
		}
	}
	return nil
}

var rawType = reflect.TypeFor[json.RawMessage]()
var timeType = reflect.TypeFor[time.Time]()

// closedFields는 encoding/json의 익명 구조체 탐색·이름 충돌 규칙으로 닫힌 칸 목록을 만든다.
// LogEntry.Event처럼 태그 이름 없는 구조체를 품으면 그 칸이 바깥 JSON 객체에 나타난다.
func closedFields(t reflect.Type) map[string]reflect.Type {
	type candidate struct {
		typ       reflect.Type
		depth     int
		tagged    bool
		ambiguous bool
	}
	type node struct {
		typ  reflect.Type
		path []reflect.Type
	}
	chosen := map[string]candidate{}
	level := []node{{typ: t, path: []reflect.Type{t}}}
	for depth := 0; len(level) > 0; depth++ {
		var next []node
		for _, n := range level {
			for i := 0; i < n.typ.NumField(); i++ {
				f := n.typ.Field(i)
				inner := f.Type
				if f.Anonymous && inner.Kind() == reflect.Pointer {
					inner = inner.Elem()
				}
				if !f.IsExported() && (!f.Anonymous || inner.Kind() != reflect.Struct) {
					continue
				}
				tag := f.Tag.Get("json")
				if tag == "-" {
					continue
				}
				name := strings.Split(tag, ",")[0]
				if !validJSONFieldName(name) {
					name = ""
				}
				if name == "" && f.Anonymous && inner.Kind() == reflect.Struct {
					cycle := false
					for _, ancestor := range n.path {
						if ancestor == inner {
							cycle = true
							break
						}
					}
					if !cycle {
						path := append(append([]reflect.Type(nil), n.path...), inner)
						next = append(next, node{typ: inner, path: path})
					}
					continue
				}
				tagged := name != ""
				if !tagged {
					name = f.Name
				}
				old, exists := chosen[name]
				switch {
				case !exists || depth < old.depth || depth == old.depth && tagged && !old.tagged:
					chosen[name] = candidate{typ: f.Type, depth: depth, tagged: tagged}
				case depth == old.depth && tagged == old.tagged:
					old.ambiguous = true
					chosen[name] = old
				}
			}
		}
		level = next
	}
	fields := make(map[string]reflect.Type, len(chosen))
	for name, field := range chosen {
		if !field.ambiguous {
			fields[name] = field.typ
		}
	}
	return fields
}

func validJSONFieldName(name string) bool {
	if name == "" {
		return false
	}
	for _, c := range name {
		if strings.ContainsRune("!#$%&()*+-./:;<=>?@[]^_{|}~ ", c) {
			continue
		}
		if !unicode.IsLetter(c) && !unicode.IsDigit(c) {
			return false
		}
	}
	return true
}

func strictDecode(raw []byte, dst any) error {
	if len(raw) == 0 || !utf8.Valid(raw) || !closedShape(raw, reflect.TypeOf(dst).Elem()) {
		return ErrProtocol
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(dst) != nil {
		return ErrProtocol
	}
	if dec.Decode(new(any)) != io.EOF {
		return ErrProtocol
	}
	return nil
}
func closedShape(raw []byte, t reflect.Type) bool {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return false
	}
	if t == rawType {
		return uniqueJSON(raw)
	}
	if t == timeType {
		return true
	}
	switch t.Kind() {
	case reflect.Struct:
		d := json.NewDecoder(bytes.NewReader(raw))
		token, e := d.Token()
		if e != nil || token != json.Delim('{') {
			return false
		}
		fields := closedFields(t)
		seen := map[string]bool{}
		for d.More() {
			token, e = d.Token()
			key, ok := token.(string)
			ft, known := fields[key]
			if e != nil || !ok || !known || seen[key] {
				return false
			}
			seen[key] = true
			var value json.RawMessage
			if d.Decode(&value) != nil || !closedShape(value, ft) {
				return false
			}
		}
		if _, e = d.Token(); e != nil {
			return false
		}
		_, e = d.Token()
		return e == io.EOF
	case reflect.Slice:
		var parts []json.RawMessage
		if json.Unmarshal(raw, &parts) != nil {
			return false
		}
		for _, p := range parts {
			if !closedShape(p, t.Elem()) {
				return false
			}
		}
	}
	return true
}
func uniqueJSON(raw []byte) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	var walk func() bool
	walk = func() bool {
		token, err := d.Token()
		if err != nil {
			return false
		}
		delim, ok := token.(json.Delim)
		if !ok {
			return token != nil
		}
		switch delim {
		case '{':
			seen := map[string]bool{}
			for d.More() {
				k, e := d.Token()
				key, ok := k.(string)
				if e != nil || !ok || seen[key] {
					return false
				}
				seen[key] = true
				if !walk() {
					return false
				}
			}
		case '[':
			for d.More() {
				if !walk() {
					return false
				}
			}
		default:
			return false
		}
		_, err = d.Token()
		return err == nil
	}
	if !walk() {
		return false
	}
	_, err := d.Token()
	return err == io.EOF
}

// SourceDigest는 정본 입력과 보호 설치 digest를 같은 기록 문법으로 결속한다.
// 호출자는 CanonicalInput과 실제 설치 자료 검증을 먼저 수행해야 한다.
func SourceDigest(input Input, installation string) string {
	raw, _ := json.Marshal(struct {
		Input        Input
		Installation string
	}{input, installation})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// accountAuthState는 account_auth를 실을 수 있는 상태다(계약 §2·§3.4). 인증 준비는 실행 단계에서 하므로 준비 중에는 없고,
// 결과 불명에는 싣지 않는다.
func accountAuthState(s State) bool {
	return s == Running || s == Stopping || s == Completed || s == Cancelled || s == Failed
}

// validAccountAuthTimes는 계정별 마지막 변경 시각의 형식이다: account_auth와 키가 같고 시각이 유효해야 한다.
// 이 칸이 생기기 전(2026-11-25) 영수증은 끝난 상태(completed·cancelled·failed)에 account_auth만 있다. 그 이전 형식은 그대로
// 읽는다(재시작 때 기존 영수증을 다시 검증하므로 거부하면 서비스가 시작하지 못한다, #936 이동찬 P1). 실행 중 값은 이 칸과
// 함께 생겼으므로 늘 시각이 있어야 하고, 새로 받는 갱신은 늘 둘을 함께 만든다(apply).
func validAccountAuthTimes(state State, auth map[string]string, at map[string]time.Time) bool {
	if at == nil {
		return auth == nil || state == Completed || state == Cancelled || state == Failed
	}
	if auth == nil {
		return false
	}
	if len(at) != len(auth) {
		return false
	}
	for label := range auth {
		t, ok := at[label]
		if !ok || !validRunTime(&t) {
			return false
		}
	}
	return true
}
