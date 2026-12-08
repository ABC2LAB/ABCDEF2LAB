package e3contract

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Autumn-27/artex/oracle"
)

// 사용자 선택형 BFLA 후속 검토(사용자 결정 D1, 계약 docs/contracts/selected-access-review.md §5). 사용자가 고른 기능 수준 후보
// 하나에 대해, 운영자가 읽기 전용이라고 진술한 정확한 GET 경로 하나를 관리자·일반 사용자·세션 없음 문맥으로 비교하고 순수
// 판정기 oracle.EvaluateVertical로 판정한다. 표식 객체를 만들지 않고 쓰기 요청도 보내지 않는다. 읽기 전용 진술이 없으면
// 요청 없이 끈다(D1은 승인된 읽기 전용 비교만 허용한다, 상태 변경 기능의 포괄 승인이 아니다).

// FunctionResourceType은 수직 판정 행의 자원 종류다(저장 판정 resource_type).
const FunctionResourceType = "function"

// 수직 비교만의 비활성 사유다(DisabledReason과 같은 어휘 공간).
const (
	// DisabledFunctionInvalid는 비교할 기능(참조·정확한 경로·데이터 위치)이 계약 모양이 아닌 경우다.
	DisabledFunctionInvalid DisabledReason = "function_spec_invalid"
	// DisabledFunctionPolicy는 운영자 기능 정책이 없거나 읽기 전용 진술이 없는 경우다. 요청을 보내지 않는다.
	DisabledFunctionPolicy DisabledReason = "function_policy_unconfirmed"
)

// 수직 비교만의 제품 사유다(ProductReason과 같은 어휘 공간).
const (
	// ReasonAdminFunctionUnusable은 관리자 문맥 기능 조회를 판정에 쓸 수 없어(보내지 못함·결과 불명) 일반 사용자 조회를
	// 보내지 않은 경우다. 관리자 정상 관찰 없이 일반 사용자 접근을 판정하지 않는다.
	ReasonAdminFunctionUnusable ProductReason = "product_admin_function_unusable"
	// ReasonUnprivilegedDenialUnverified는 일반 사용자 조회 거부 뒤 그 계정 신원을 다시 확인하지 못한 경우다(세션 만료와 접근
	// 거부를 가르지 못함). 원인을 모르는 거부를 접근 거부로 적지 않는다.
	ReasonUnprivilegedDenialUnverified ProductReason = "product_unprivileged_denial_unverified"
)

// FunctionSpec은 비교할 기능 하나다. Path는 관찰한 구체 정확 GET 경로이고(가변 조각이 있으면 그 값 그대로, 틀로 일반화하지 않는다),
// Query는 관찰한 정준 쿼리 원문이다(url.Values.Encode 모양, 없으면 빈 값 — R4). DataPath는 응답 JSON에서 관리자 전용 데이터가 있는
// 위치다("."은 본문 전체, 그 밖은 운영자가 원본 응답 구조 근거에서 확인한 위치를 실행 전에 동결한 값). Ref는 사용자가 고른 후보
// 참조다(저널 function_ref).
type FunctionSpec struct {
	Ref      string `json:"ref"`
	Path     string `json:"path"`
	Query    string `json:"query,omitempty"`
	DataPath string `json:"data_path"`
}

// Valid는 기능 모양 검사다. 경로는 선언의 신원 경로보다 좁혀 E²의 정확한 기능 GET 규칙과 같은 모양만 받는다.
func (s FunctionSpec) Valid() bool {
	return refPattern.MatchString(s.Ref) && plainPath(s.Path) && s.Path != "/" && !strings.HasSuffix(s.Path, "/") &&
		!strings.Contains(s.Path, "//") && !strings.Contains(s.Path, "%") && utf8.ValidString(s.Path) &&
		(s.DataPath == "." || fieldPathPattern.MatchString(s.DataPath) && !strings.Contains(s.DataPath, "..") && !strings.HasSuffix(s.DataPath, ".")) &&
		(s.Query == "" || canonicalFunctionQuery(s.Query))
}

// canonicalFunctionQuery는 기능 조회에 그대로 실을 수 있는 쿼리 원문이다: 상한 안이고 조각 표시·줄바꿈이 없으며 url.Values.Encode와
// 바이트가 같은 정준 모양이고 키마다 값이 하나다(같은 요청을 다른 표기로 보내지 않는다).
func canonicalFunctionQuery(raw string) bool {
	if len(raw) > maxFunctionQueryBytes || strings.ContainsAny(raw, "#\r\n") {
		return false
	}
	values, err := url.ParseQuery(raw)
	if err != nil || len(values) == 0 || values.Encode() != raw {
		return false
	}
	for _, v := range values {
		if len(v) != 1 {
			return false
		}
	}
	return true
}

// maxFunctionQueryBytes는 기능 쿼리 원문 상한이다(E² 정확 쿼리 규칙 상한과 같다).
const maxFunctionQueryBytes = 512

// FunctionReadRequest는 기능 조회 GET 하나다. 세션 없음 문맥(RoleAnonymous)은 계정 라벨이 비어 있고 E²가 세션을 붙이지 않는다.
type FunctionReadRequest struct {
	Binding      RunBinding
	Spec         FunctionSpec
	Role         Role
	AccountLabel string
	Timeout      time.Duration
}

// VerticalTransport는 수직 비교가 쓰는 E² 프로그램 요청이다. 표식 등록·신원 확인은 수평 Transport와 같고 기능 조회가 더해진다.
type VerticalTransport interface {
	Transport
	FunctionRead(ctx context.Context, req FunctionReadRequest) (Observation, error)
}

// VerticalPolicy는 운영자 기능 정책을 판정 입력으로 줄인 것이다(정책 확인 저널의 기능 답). Registered는 그 답이 있는지,
// ReadOnly는 운영자가 이 기능을 상태를 바꾸지 않는 조회라고 진술했는지다. 진술이 없으면 요청 없이 끈다.
type VerticalPolicy struct {
	MemberAccess oracle.ExpectedAccess
	Exception    oracle.ResolutionState
	ReadOnly     bool
	Registered   bool
}

// VerticalInput은 수직 비교 한 회의 입력이다. 모두 서버가 실행 결속·정책 확인 저널에서 채우고 모델이 쓴 값은 없다.
// Privileged·Unprivileged의 Role은 결속 때 동결한 운영자 역할 진술이다(admin·member). 역할을 응답 차이로 추론하지 않는다.
type VerticalInput struct {
	Binding                  RunBinding
	TargetRef                string
	Privileged, Unprivileged Account
	Function                 FunctionSpec
	Policy                   VerticalPolicy
	// PolicyValidFrom·PolicyValidUntil은 대상 승인 기간과 실행 기간이 겹치는 구간이다(수평 Input과 같다).
	PolicyValidFrom, PolicyValidUntil time.Time
	Candidate                         Candidate
	RequestTimeout                    time.Duration
}

// VerticalDeps는 수직 비교가 부르는 갈래다. 쓰기가 없으므로 리셋 확인·쓰기 기록이 없다.
type VerticalDeps struct {
	Transport    VerticalTransport
	Journal      Journal
	Declarations DeclarationReader
	Random       io.Reader
	Now          func() time.Time
	Logger       *slog.Logger
	Started      func()
	Relogin      func(ctx context.Context, label string) (requests int)
}

type vertical struct {
	run
	vin   VerticalInput
	vdeps VerticalDeps
}

// RunVertical은 수직 비교 한 회를 돈다. 순서: 조건 → 정책 동결본 대조(신원 경로) → 표식 등록(E² 결속 확인용, 요청에 넣지
// 않음) → 다시 로그인 → 관리자·일반 사용자 신원 → 관리자 기능 조회 → 일반 사용자 기능 조회 → (열렸으면) 세션 없음 대조 →
// 일반 사용자 신원 재확인 → 판정. 결속·진위가 깨지면 판정을 버리고 StatusIntegrityFailed로 끝낸다.
func RunVertical(ctx context.Context, deps VerticalDeps, in VerticalInput) RunResult {
	v := &vertical{vin: in, vdeps: deps}
	v.run = run{deps: Deps{Transport: deps.Transport, Journal: deps.Journal, Declarations: deps.Declarations,
		Random: deps.Random, Now: deps.Now, Logger: deps.Logger, Started: deps.Started, Relogin: deps.Relogin},
		in: Input{Binding: in.Binding, TargetRef: in.TargetRef, Owner: in.Privileged, Cross: in.Unprivileged,
			PolicyValidFrom: in.PolicyValidFrom, PolicyValidUntil: in.PolicyValidUntil, Candidates: []Candidate{in.Candidate},
			RequestTimeout: in.RequestTimeout},
		seen: map[string]bool{}}
	res := v.execute(ctx)
	if deps.Logger != nil {
		deps.Logger.Info("E③ 수직 비교 끝", "status", string(res.Status), "reason", res.Reason,
			"verdicts", len(res.Verdicts), "requests", res.Requests)
	}
	return res
}

func (v *vertical) disabledReason() DisabledReason {
	d, in := v.vdeps, v.vin
	if d.Transport == nil || d.Journal == nil || d.Declarations == nil {
		return DisabledNotWired
	}
	if in.Binding.Policy == (PolicySource{}) {
		return DisabledNoDeclaration
	}
	if in.Binding.Validate() != nil || !refPattern.MatchString(in.TargetRef) {
		return DisabledBindingInvalid
	}
	v.bindingValid = true
	if in.Binding.Policy.ValidateProduct() != nil {
		return DisabledPolicyKind
	}
	p, u := in.Privileged, in.Unprivileged
	if !p.Authenticated || !u.Authenticated || !refPattern.MatchString(p.Label) || !refPattern.MatchString(u.Label) || p.Label == u.Label {
		return DisabledAccountsUnverified
	}
	// 역할은 운영자 진술만 인정한다(D2). 관리자·일반 사용자 진술이 아니면(재확인 필요 포함) 끈다.
	if p.Role != AccountRoleAdmin || u.Role != AccountRoleMember {
		return DisabledPrivilegeUnconfirmed
	}
	if !in.Function.Valid() || !refPattern.MatchString(in.Candidate.Ref) || in.Candidate.Ref != in.Function.Ref ||
		in.Candidate.Method != "GET" || in.Candidate.PathPattern != in.Function.Path {
		return DisabledFunctionInvalid
	}
	if !in.Policy.Registered || !in.Policy.ReadOnly {
		return DisabledFunctionPolicy
	}
	if in.PolicyValidFrom.IsZero() || !in.PolicyValidFrom.Before(in.PolicyValidUntil) {
		return DisabledPolicyWindow
	}
	if in.RequestTimeout <= 0 {
		return DisabledShareUnavailable
	}
	return ""
}

func (v *vertical) execute(ctx context.Context) RunResult {
	if reason := v.disabledReason(); reason != "" {
		return v.result(StatusDisabled, string(reason))
	}
	decl, err := v.vdeps.Declarations.ReadFrozen(ctx, v.vin.Binding.Policy)
	if err != nil {
		return v.result(StatusStartRefused, string(RefusePolicySourceUnavailable))
	}
	if VerifyFrozen(v.vin.Binding.Policy, decl) != nil {
		v.integrity = IntegrityPolicyDigestMismatch
		return v.integrityResult()
	}
	if decl.TargetRef != v.vin.TargetRef {
		v.integrity = IntegrityPolicyTargetMismatch
		return v.integrityResult()
	}
	v.decl = decl
	if v.vdeps.Started != nil {
		v.vdeps.Started()
	}
	random := v.vdeps.Random
	if random == nil {
		random = rand.Reader
	}
	// 표식은 요청에 넣지 않는다. E²가 이 실행의 확정 단계 결속을 확인하는 등록 값이다(신원 요청이 표식 없음을 검사한다).
	marker, err := NewMarker(random)
	if err != nil {
		return v.result(StatusStartRefused, string(RefuseMarkerGenerationFailed))
	}
	if err := v.vdeps.Transport.RegisterMarker(ctx, v.vin.Binding, marker); err != nil {
		if errors.Is(err, ErrAuthorityRevoked) {
			v.integrity = IntegrityAuthorityRevoked
			return v.integrityResult()
		}
		return v.result(StatusStartRefused, string(RefuseMarkerRegistrationFailed))
	}
	v.marker = marker
	v.relogin(ctx)
	verdict := v.compare(ctx)
	if v.integrity != "" {
		return v.integrityResult()
	}
	status := StatusCompleted
	if v.stopped {
		status = StatusInterrupted
	}
	res := v.result(status, "")
	if verdict.ResourceType == "" {
		// 요청을 시작하기 전에 중지됐다. 판정 행 없이 중단으로 남긴다(후보는 의심 그대로).
		return res
	}
	res.Verdicts = []Verdict{verdict}
	level := oracle.Suspected
	if verdict.Value == oracle.Confirmed {
		level = oracle.Confirmed
	}
	res.Candidates = []CandidateConfirmation{{CandidateRef: v.vin.Candidate.Ref, Level: level, ResourceType: FunctionResourceType}}
	return res
}

// verticalSubjects는 신원 확인 결과다. 값은 실행별 키 digest다.
type verticalSubjects struct {
	privileged, unprivileged string
}

// compare는 신원·기능 조회를 모아 판정 행 하나를 만든다. 앞 단계가 판정에 쓸 수 없으면 뒤 요청을 보내지 않는다.
func (v *vertical) compare(ctx context.Context) Verdict {
	facts := unknownVerticalFacts()
	subjects, reason, evidence := v.identities(ctx)
	if v.integrity != "" || v.stopped && len(evidence) == 0 {
		return Verdict{}
	}
	if reason != "" {
		return v.verdict(subjects, oracle.StateUnknown, facts, evidence, reason)
	}
	admin, reason := v.functionRead(ctx, RolePrivileged, v.vin.Privileged.Label)
	if v.integrity != "" {
		return Verdict{}
	}
	if admin.Ref.valid() {
		evidence = append(evidence, admin.Ref)
	}
	if reason != "" {
		if reason == ReasonRequestResultUnknown {
			reason = ReasonAdminFunctionUnusable
		}
		return v.verdict(subjects, oracle.StateUnknown, facts, evidence, reason)
	}
	facts.AdminNormal = adminNormal(admin)
	if facts.AdminNormal != oracle.StateYes {
		// 관리자 정상 관찰이 없으면 일반 사용자 비교를 보내지 않는다(요청 최소화, 판정은 function_admin_not_normal).
		return v.verdict(subjects, oracle.StateUnknown, facts, evidence, "")
	}
	member, reason := v.functionRead(ctx, RoleUnprivileged, v.vin.Unprivileged.Label)
	if v.integrity != "" {
		return Verdict{}
	}
	if member.Ref.valid() {
		evidence = append(evidence, member.Ref)
	}
	if reason != "" {
		return v.verdict(subjects, oracle.StateUnknown, facts, evidence, reason)
	}
	facts.SameFunction = oracle.StateYes
	facts.UnprivilegedOpened, facts.ErrorExcluded = memberOpened(member)
	facts.AdminDataMatch = dataMatch(admin, member)
	if member.DataPresent {
		facts.TemplateExcluded = oracle.StateYes
	}
	// 세션 없음 대조는 일반 사용자가 관리자와 같은 데이터를 정상으로 받았을 때만 판정을 바꾼다(공개 기능 배제). 그 밖에는
	// 보내지 않는다(요청 최소화).
	if facts.UnprivilegedOpened == oracle.StateYes && facts.ErrorExcluded == oracle.StateYes && facts.AdminDataMatch == oracle.StateYes {
		anonymous, reason := v.functionRead(ctx, RoleAnonymous, "")
		if v.integrity != "" {
			return Verdict{}
		}
		if anonymous.Ref.valid() {
			evidence = append(evidence, anonymous.Ref)
		}
		if reason != "" {
			return v.verdict(subjects, oracle.StateUnknown, facts, evidence, reason)
		}
		facts.AnonymousDenied = anonymousDenied(anonymous)
	}
	// 일반 사용자 요청이 그 계정 세션 하나만 실었는지 다시 확인한다. 같은 주체면 결속(yes), 관리자 주체로 바뀌었으면 섞임(no)이다.
	bound, recheck, reason := v.recheckUnprivileged(ctx, subjects)
	if v.integrity != "" {
		return Verdict{}
	}
	if recheck.Ref.valid() {
		evidence = append(evidence, recheck.Ref)
	}
	if reason != "" && facts.UnprivilegedOpened == oracle.StateNo {
		// 거부 뒤 신원을 다시 확인하지 못했으면 접근 거부로 적지 않는다(세션 만료일 수 있다). 대상을 다시 본 것으로도 치지
		// 않는다(#1103 리뷰 2026-12-05). 일반 회원이 열린 뒤의 재확인 실패는 대상 동작을 본 것이라 그대로 둔다.
		facts.UnprivilegedOpened = oracle.StateUnknown
		v.targetObserved = false
		if reason == ReasonCrossDenialUnverified {
			reason = ReasonUnprivilegedDenialUnverified
		}
	}
	facts.AuditComplete = oracle.StateYes
	return v.verdict(subjects, bound, facts, evidence, reason)
}

// identities는 관리자·일반 사용자 신원을 확인한다. 실패하면 기능 조회를 보내지 않는다.
func (v *vertical) identities(ctx context.Context) (verticalSubjects, ProductReason, []CallRef) {
	var s verticalSubjects
	var evidence []CallRef
	reason := ProductReason("")
	for _, acct := range []struct {
		role  Role
		label string
		out   *string
	}{{RolePrivileged, v.vin.Privileged.Label, &s.privileged}, {RoleUnprivileged, v.vin.Unprivileged.Label, &s.unprivileged}} {
		if v.budget {
			return verticalSubjects{}, ReasonConfirmationBudgetExhaust, evidence
		}
		obs, ok := v.identity(ctx, acct.role, acct.label)
		if v.integrity != "" || v.stopped {
			return verticalSubjects{}, ReasonIdentityUnverified, evidence
		}
		if v.budget {
			return verticalSubjects{}, ReasonConfirmationBudgetExhaust, evidence
		}
		if ok {
			evidence = append(evidence, obs.Ref)
		}
		if ok && obs.Sent && obs.TimedOut {
			reason = ReasonRequestTimeout
			continue
		}
		if !ok || !obs.Sent || !obs.ResponseComplete || obs.Normal != oracle.StateYes || obs.SubjectDigest == "" {
			if reason == "" {
				reason = ReasonIdentityUnverified
			}
			continue
		}
		*acct.out = obs.SubjectDigest
	}
	if reason != "" {
		return verticalSubjects{}, reason, evidence
	}
	if s.privileged == s.unprivileged {
		return s, ReasonSubjectsIdentical, evidence
	}
	return s, "", evidence
}

func (v *vertical) identity(ctx context.Context, role Role, label string) (Observation, bool) {
	return v.call(ctx, Observation{Purpose: PurposeIdentity, Role: role, AccountLabel: label}, func() (Observation, error) {
		return v.vdeps.Transport.Identity(ctx, IdentityRequest{Binding: v.vin.Binding, Spec: v.decl.Identity, Role: role,
			AccountLabel: label, Timeout: v.vin.RequestTimeout})
	})
}

// functionRead는 기능 조회 하나를 부르고, 판정에 쓸 수 없으면 사유를 돌려준다.
func (v *vertical) functionRead(ctx context.Context, role Role, label string) (Observation, ProductReason) {
	if v.budget {
		return Observation{}, ReasonConfirmationBudgetExhaust
	}
	if v.stopped {
		return Observation{}, ReasonRequestResultUnknown
	}
	obs, ok := v.call(ctx, Observation{Purpose: PurposeFunctionRead, Role: role, AccountLabel: label, FunctionRef: v.vin.Function.Ref},
		func() (Observation, error) {
			return v.vdeps.Transport.FunctionRead(ctx, FunctionReadRequest{Binding: v.vin.Binding, Spec: v.vin.Function, Role: role,
				AccountLabel: label, Timeout: v.vin.RequestTimeout})
		})
	if v.integrity != "" {
		return Observation{}, ""
	}
	if !ok {
		return Observation{}, v.unusableReason(Observation{}, false, false)
	}
	return obs, v.notUsable(obs, false)
}

// recheckUnprivileged는 일반 사용자 비교 뒤 그 계정 신원을 다시 본다. 같은 주체면 세션 결속 yes, 관리자 주체면 no(섞임)다.
func (v *vertical) recheckUnprivileged(ctx context.Context, s verticalSubjects) (oracle.CheckState, Observation, ProductReason) {
	if v.budget || v.stopped {
		return oracle.StateUnknown, Observation{}, ReasonCrossDenialUnverified
	}
	obs, ok := v.identity(ctx, RoleUnprivileged, v.vin.Unprivileged.Label)
	if v.integrity != "" {
		return oracle.StateUnknown, Observation{}, ""
	}
	if !ok || !obs.Sent || obs.TimedOut || !obs.ResponseComplete {
		return oracle.StateUnknown, obs, ReasonCrossDenialUnverified
	}
	switch {
	case obs.Normal == oracle.StateYes && obs.SubjectDigest == s.unprivileged:
		return oracle.StateYes, obs, ""
	case obs.Normal == oracle.StateYes && obs.SubjectDigest == s.privileged:
		return oracle.StateNo, obs, ""
	case obs.StatusCode == 401 || obs.StatusCode == 403:
		return oracle.StateUnknown, obs, ReasonSessionExpired
	}
	return oracle.StateUnknown, obs, ReasonCrossDenialUnverified
}

func unknownVerticalFacts() oracle.VerticalFacts {
	u := oracle.StateUnknown
	return oracle.VerticalFacts{SameFunction: u, AdminNormal: u, UnprivilegedOpened: u, AdminDataMatch: u, AnonymousDenied: u,
		TemplateExcluded: u, ErrorExcluded: u, AuditComplete: u}
}

// adminNormal은 관리자 응답이 정상이고 데이터 위치에 비지 않은 값이 있는지다.
func adminNormal(o Observation) oracle.CheckState {
	switch {
	case o.Normal == oracle.StateYes && o.DataPresent:
		return oracle.StateYes
	case o.Normal == oracle.StateUnknown:
		return oracle.StateUnknown
	}
	return oracle.StateNo
}

// memberOpened는 일반 사용자 응답이 거부(401·403·404)인지 열렸는지와, 오류 응답이 아닌지다. 정상 판정을 못 하면 모른다.
func memberOpened(o Observation) (opened, errorExcluded oracle.CheckState) {
	switch {
	case CrossDenied(o.StatusCode):
		return oracle.StateNo, oracle.StateUnknown
	case o.Normal == oracle.StateYes:
		return oracle.StateYes, oracle.StateYes
	case o.Normal == oracle.StateNo:
		return oracle.StateYes, oracle.StateNo
	}
	return oracle.StateUnknown, oracle.StateUnknown
}

// dataMatch는 일반 사용자 응답의 같은 데이터 위치 값이 관리자 값과 같은지다(E² 안 실행별 키 digest 비교).
func dataMatch(admin, member Observation) oracle.CheckState {
	switch {
	case !admin.DataPresent:
		return oracle.StateUnknown
	case member.DataPresent && member.DataDigest == admin.DataDigest:
		return oracle.StateYes
	case member.Normal == oracle.StateYes || CrossDenied(member.StatusCode):
		return oracle.StateNo
	}
	return oracle.StateUnknown
}

// anonymousDenied는 세션 없는 대조가 거부됐는지다. 정상 응답이면 공개 기능이다(no). 그 밖은 모른다.
func anonymousDenied(o Observation) oracle.CheckState {
	switch {
	case CrossDenied(o.StatusCode):
		return oracle.StateYes
	case o.Normal == oracle.StateYes:
		return oracle.StateNo
	}
	return oracle.StateUnknown
}

// verdict는 모은 사실로 oracle.EvaluateVertical을 불러 판정 행을 만든다. 판정 값은 오라클 결과 그대로다.
func (v *vertical) verdict(s verticalSubjects, bound oracle.CheckState, facts oracle.VerticalFacts, evidence []CallRef, reason ProductReason) Verdict {
	observedAt := v.lastAt
	if observedAt.IsZero() {
		now := v.vdeps.Now
		if now == nil {
			now = time.Now
		}
		observedAt = now()
	}
	status := func(digest string) oracle.SubjectStatus {
		if digest == "" {
			return oracle.SubjectUnknown
		}
		return oracle.SubjectVerified
	}
	yes := func(ok bool) oracle.CheckState {
		if ok {
			return oracle.StateYes
		}
		return oracle.StateUnknown
	}
	c := oracle.VerticalCase{
		Policy: oracle.FunctionPolicy{MemberAccess: v.vin.Policy.MemberAccess, Exception: v.vin.Policy.Exception,
			ReadOnly: v.vin.Policy.ReadOnly, HasRegisteredSource: v.vin.Policy.Registered, HintMatchesCanonical: true,
			ValidFrom: v.vin.PolicyValidFrom, ValidUntil: v.vin.PolicyValidUntil},
		Subjects: oracle.RoleSubjects{PrivilegedStatus: status(s.privileged), UnprivilegedStatus: status(s.unprivileged),
			PrivilegedRef: s.privileged, UnprivilegedRef: s.unprivileged,
			PrivilegedRoleAdmin:    yes(v.vin.Privileged.Role == AccountRoleAdmin),
			UnprivilegedRoleMember: yes(v.vin.Unprivileged.Role == AccountRoleMember), SessionBound: bound},
		Facts: facts,
	}
	out := oracle.EvaluateVertical(c, observedAt)
	verdict := Verdict{ResourceType: FunctionResourceType, Value: out.Value, PolicyCheck: out.PolicyCheck,
		TargetObserved: v.targetObserved, TargetSent: v.sentIn(evidence),
		IdentityCheck: out.IdentityCheck, DataCheck: out.DataCheck, OracleReasons: out.ReasonCodes,
		ProductReasons: []ProductReason{}, CandidateRefs: []string{v.vin.Candidate.Ref}, Evidence: evidence,
		ObservedAt: observedAt.UTC()}
	if verdict.Evidence == nil {
		verdict.Evidence = []CallRef{}
	}
	if reason != "" {
		verdict.ProductReasons = []ProductReason{reason}
	}
	return verdict
}
