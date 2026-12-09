package e3contract

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Autumn-27/artex/oracle"
)

// 읽기 기반 수평 확정(열린 결정 R1, 계약 docs/contracts/selected-access-review.md §4-1). 사용자가 고른 객체 수준 후보 하나에 대해,
// 운영 대상의 기존 객체를 그 정확한 경로로 A(소유)·B(교차)·세션 없음 문맥에서 읽기만 해서 비교하고 순수 판정기 oracle.EvaluateRead로
// 판정한다. 표식 객체를 만들지 않고 쓰기 요청도 보내지 않는다. 소유 근거는 선언한 소유자 칸(read.owner_path)에 대상이 적은 값이
// A 신원과 같은지이고, 데이터 근거는 선언한 소유자 전용 칸 값이 A·B 응답에서 같은지다(둘 다 E² 안 실행별 키 digest 비교).

// 읽기 기반 비교만의 비활성 사유다(DisabledReason과 같은 어휘 공간).
const (
	// DisabledObjectInvalid는 비교할 객체(후보 참조·정확한 경로·객체 ID·소유자 칸)가 계약 모양이 아니거나 지금 선언의 그 종류와
	// 맞지 않는 경우다. 요청을 보내지 않는다.
	DisabledObjectInvalid DisabledReason = "object_spec_invalid"
)

// 읽기 기반 비교만의 제품 사유다(ProductReason과 같은 어휘 공간).
const (
	// ReasonOwnerObjectUnusable은 A 문맥 객체 조회를 판정에 쓸 수 없어(보내지 못함·결과 불명) B 조회를 보내지 않은 경우다.
	// A의 정상 관찰과 소유 근거 없이 B 접근을 판정하지 않는다.
	ReasonOwnerObjectUnusable ProductReason = "product_owner_object_unusable"
)

// ReadDirection은 읽기 비교의 소유·교차 역할을 어디서 정했는지다(결정안 §1, 닫힌 값).
type ReadDirection string

const (
	// ReadDirectionDeclaration은 동결 선언의 소유 계정(A)·교차 계정(B)을 그대로 쓴 비교다. 빈 값도 이것으로 읽는다.
	ReadDirectionDeclaration ReadDirection = "declaration"
	// ReadDirectionObservation은 원본 관찰(값 주인 기록·요청 계정)로 역할을 고른 비교다. 선언 짝 안에서 방향만 바뀐다: 입력 Owner·
	// Cross가 선언 짝을 뒤집은 것이어도 받는다. 값 주인 기록은 역할을 고르는 데만 쓰고 소유 근거가 아니다 — 소유 확인(oracle
	// Ownership)은 그대로 본다.
	ReadDirectionObservation ReadDirection = "observation"
)

// Valid는 닫힌 값인지다(빈 값은 선언 방향).
func (d ReadDirection) Valid() bool {
	return d == "" || d == ReadDirectionDeclaration || d == ReadDirectionObservation
}

// maxObjectIDBytes는 후보 경로·쿼리에서 꺼낸 객체 ID(디코드한 값) 길이 상한이다.
const maxObjectIDBytes = 256

// ObjectSpec은 비교할 기존 객체 하나다(R1, 계약 §4-1). 조회 방식은 둘 중 하나다.
//   - 경로 ID(IDQuery 빈 값): Path는 선언 조회 틀의 {id}에 디코드한 ObjectID를 넣은 정확한 경로(E² 규칙 비교에 쓰는 디코드 모양)이고,
//     RawPath는 실제로 보낼 이스케이프 경로다(후보 관찰의 원문 그대로, {id} 조각만 url.PathEscape 정준 인코딩일 수 있다).
//   - 쿼리 ID(IDQuery 키): Path는 선언 조회 틀의 고정 경로(=RawPath)이고, 실제 요청은 <Path>?<IDQuery>=<url.QueryEscape(ObjectID)> 한
//     모양뿐이다.
//
// OwnerPath·OwnerOnlyFields·DataPath·StatusPath·NormalValue·ItemPath·ItemIDField는 지금 선언의 그 종류 값이다(소유자 칸·소유자 전용
// 칸은 데이터 위치 기준이고, 배열 원소 선택 칸이 있으면 그 배열에서 ID가 같은 원소 하나 기준이다). Ref는 사용자가 고른 후보 참조다
// (저널 function_ref). ObjectID는 비밀이 아니다(후보 관찰 경로·쿼리에 이미 있다). E²는 반사 검사·원소 선택에 쓴다.
type ObjectSpec struct {
	Ref             string   `json:"ref"`
	ResourceType    string   `json:"resource_type"`
	Path            string   `json:"path"`
	RawPath         string   `json:"raw_path"`
	IDQuery         string   `json:"id_query,omitempty"`
	ObjectID        string   `json:"object_id"`
	OwnerPath       string   `json:"owner_path"`
	OwnerOnlyFields []string `json:"owner_only_fields"`
	DataPath        string   `json:"data_path"`
	StatusPath      string   `json:"status_path,omitempty"`
	NormalValue     string   `json:"normal_value,omitempty"`
	ItemPath        string   `json:"item_path,omitempty"`
	ItemIDField     string   `json:"item_id_field,omitempty"`
}

// ObjectPath는 경로 ID 조회 틀의 {id}에 객체 ID를 넣은 정확한 경로(디코드 모양)와 보낼 이스케이프 경로다. 틀이 {id} 조각 하나가
// 아니거나 ID가 받을 수 없는 값이면 빈 값이다.
func ObjectPath(template, id string) (path, raw string) {
	if !readTemplate(template) || !validObjectID(id) {
		return "", ""
	}
	return strings.Replace(template, IDPlaceholder, id, 1), strings.Replace(template, IDPlaceholder, url.PathEscape(id), 1)
}

// ObjectIDFromPath는 관찰한 이스케이프 경로가 조회 틀과 같은 모양일 때 {id} 자리의 객체 ID(디코드한 값)와 정확한 경로(디코드 모양)를
// 꺼낸다. 고정 조각은 글자 그대로 같아야 하고, ID 조각은 url.PathEscape 정준 인코딩만 받는다(겹 인코딩·다른 표기·인코딩한 /·\·%·.
// 은 받지 않는다 — 같은 객체를 가리킨다고 증명할 수 없다).
func ObjectIDFromPath(template, escaped string) (id, path string, ok bool) {
	if !readTemplate(template) || !strings.HasPrefix(escaped, "/") || len(escaped) > maxObjectPathBytes {
		return "", "", false
	}
	want, got := strings.Split(template[1:], "/"), strings.Split(escaped[1:], "/")
	if len(want) != len(got) {
		return "", "", false
	}
	for i, seg := range want {
		if seg != IDPlaceholder {
			if got[i] != seg || strings.Contains(seg, "%") {
				return "", "", false
			}
			continue
		}
		decoded, err := url.PathUnescape(got[i])
		if err != nil || !validObjectID(decoded) || url.PathEscape(decoded) != got[i] {
			return "", "", false
		}
		id = decoded
	}
	if id == "" {
		return "", "", false
	}
	path, _ = ObjectPath(template, id)
	return id, path, path != ""
}

// ObjectIDFromQuery는 관찰한 쿼리 원문이 정확히 <key>=<값> 하나이고 값이 url.QueryEscape 정준 인코딩일 때 디코드한 객체 ID를
// 꺼낸다. 다른 키·같은 키 반복·빈 값·다른 표기(%20 대 +, ';' 구분 등)는 받지 않는다(E² matchE3IDQuery와 같은 기준).
func ObjectIDFromQuery(key, raw string) (string, bool) {
	if !ValidQueryKey(key) {
		return "", false
	}
	value, found := strings.CutPrefix(raw, key+"=")
	if !found || value == "" || strings.ContainsAny(value, "&;=#") {
		return "", false
	}
	decoded, err := url.QueryUnescape(value)
	if err != nil || !validQueryObjectID(decoded) || url.QueryEscape(decoded) != value {
		return "", false
	}
	return decoded, true
}

// maxObjectPathBytes는 객체 경로(이스케이프 모양) 길이 상한이다(관찰 경로 상한과 같은 크기).
const maxObjectPathBytes = 2048

// validObjectID는 경로 조각 하나로 넣을 수 있는 디코드한 객체 ID다. 비지 않고 상한 안이며, 조각 경계·쿼리·조각 표시·겹 인코딩을
// 숨길 수 있는 글자(/ \ ? # % { })·제어 문자·공백 외 공백류가 없고 점 조각이 아니다. 공백(U+0020)은 정준 인코딩(%20)으로만 보낸다.
func validObjectID(id string) bool {
	if id == "" || len(id) > maxObjectIDBytes || !utf8.ValidString(id) || strings.ContainsAny(id, "/\\?#{}%") || id == "." || id == ".." {
		return false
	}
	for _, r := range id {
		if unicode.IsControl(r) || unicode.IsSpace(r) && r != ' ' {
			return false
		}
	}
	return true
}

// validQueryObjectID는 쿼리 값으로 넣을 수 있는 디코드한 객체 ID다(비지 않고 상한 안, 제어 문자 없음).
func validQueryObjectID(id string) bool {
	if id == "" || len(id) > maxObjectIDBytes || !utf8.ValidString(id) {
		return false
	}
	for _, r := range id {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// Valid는 객체 모양 검사다.
func (s ObjectSpec) Valid() bool {
	if !refPattern.MatchString(s.Ref) || !typePattern.MatchString(s.ResourceType) || !fieldPathPattern.MatchString(s.OwnerPath) ||
		len(s.OwnerOnlyFields) == 0 || len(s.OwnerOnlyFields) > MaxOwnerOnlyFields || s.DataPath != "." && !fieldPathPattern.MatchString(s.DataPath) ||
		(s.StatusPath == "") != (s.NormalValue == "") || s.StatusPath != "" && (!fieldPathPattern.MatchString(s.StatusPath) || !normalValue(s.NormalValue)) ||
		(s.ItemPath == "") != (s.ItemIDField == "") || s.ItemPath != "" && (!fieldPathPattern.MatchString(s.ItemPath) || !fieldPathPattern.MatchString(s.ItemIDField) ||
		pathsOverlap(s.ItemIDField, s.OwnerPath)) {
		return false
	}
	if s.IDQuery != "" {
		if !ValidQueryKey(s.IDQuery) || !plainPath(s.Path) || s.RawPath != s.Path || strings.Contains(s.Path, "%") || !validQueryObjectID(s.ObjectID) {
			return false
		}
	} else if !validObjectID(s.ObjectID) || s.Path == "" || s.RawPath == "" {
		return false
	}
	for i, f := range s.OwnerOnlyFields {
		if !fieldPathPattern.MatchString(f) || i > 0 && s.OwnerOnlyFields[i-1] >= f || pathsOverlap(f, s.OwnerPath) ||
			s.ItemIDField != "" && pathsOverlap(f, s.ItemIDField) {
			return false
		}
	}
	return true
}

// MatchesType은 이 객체가 선언 종류 t의 읽기 기반 비교 대상인지다(같은 종류·조회 방식·소유자 칸·소유자 전용 칸·배열 원소 칸, 경로가
// 조회 틀에 ID를 넣은 값).
func (s ObjectSpec) MatchesType(t TypeDeclaration) bool {
	if !s.Valid() || t.Type != s.ResourceType || !t.ReadComparable() || t.Read.IDQuery != s.IDQuery || t.Read.OwnerPath != s.OwnerPath ||
		!slices.Equal(t.OwnerOnlyFields, s.OwnerOnlyFields) || t.Read.DataPath != s.DataPath || t.Read.StatusPath != s.StatusPath ||
		t.Read.NormalValue != s.NormalValue || t.Read.ItemPath != s.ItemPath || t.Read.ItemIDField != s.ItemIDField {
		return false
	}
	if s.IDQuery != "" {
		return t.Read.PathTemplate == s.Path
	}
	path, raw := ObjectPath(t.Read.PathTemplate, s.ObjectID)
	return path == s.Path && raw == s.RawPath
}

// ObjectReadRequest는 객체 조회 GET 하나다. 세션 없음 문맥(RoleAnonymous)은 계정 라벨이 비어 있고 E²가 세션을 붙이지 않는다.
type ObjectReadRequest struct {
	Binding      RunBinding
	Spec         ObjectSpec
	Role         Role
	AccountLabel string
	Timeout      time.Duration
}

// ReadTransport는 읽기 기반 비교가 쓰는 E² 프로그램 요청이다. 표식 등록·신원 확인은 수평 Transport와 같고 객체 조회가 더해진다.
type ReadTransport interface {
	Transport
	ObjectRead(ctx context.Context, req ObjectReadRequest) (Observation, error)
}

// ReadInput은 읽기 기반 비교 한 회의 입력이다. 모두 서버가 실행 결속·지금 선언·정책에서 채우고 모델이 쓴 값은 없다.
// Owner·Cross의 Role은 결속 때 동결한 운영자 역할 진술이다(둘 다 member여야 한다, D2). 정책은 owner_only 확인(정책 저널 답 또는
// 선언의 소유자 전용 진술)이 준비 조건이라 판정 입력은 표식 판정과 같다(B 거부, 공유·위임 없음).
// Direction이 관찰 방향이면 Owner·Cross는 선언 짝을 뒤집은 것일 수 있다(선언 짝 밖의 계정은 어느 방향이든 받지 않는다).
// PolicyOperatorStated는 적용 정책이 운영자가 그 메서드·경로 틀에 직접 답한 소유자 전용인가다(선언 진술 재사용이면 거짓). 참일
// 때만 세션 없는 요청에도 열린 객체를 "인증 없이 열림"으로 확정할 수 있다(결정안 docs/unauthenticated-owner-data-decision.md §3-4).
// 송신(어느 요청을 보내나)은 이 값으로 바뀌지 않는다.
type ReadInput struct {
	Binding                           RunBinding
	TargetRef                         string
	Owner                             Account
	Cross                             Account
	Direction                         ReadDirection
	Object                            ObjectSpec
	Candidate                         Candidate
	PolicyValidFrom, PolicyValidUntil time.Time
	RequestTimeout                    time.Duration
	PolicyOperatorStated              bool
}

// ReadDeps는 읽기 기반 비교가 부르는 갈래다. 쓰기가 없으므로 리셋 확인·쓰기 기록이 없다.
type ReadDeps struct {
	Transport    ReadTransport
	Journal      Journal
	Declarations DeclarationReader
	Random       io.Reader
	Now          func() time.Time
	Logger       *slog.Logger
	Started      func()
	Relogin      func(ctx context.Context, label string) (requests int)
}

type readHorizontal struct {
	run
	rin   ReadInput
	rdeps ReadDeps
	// swapped는 소유 조회 응답의 소유자 칸이 교차 계정 신원이라 두 역할을 바꿨는지다. 한 번만 바꾼다(swapRoles).
	swapped bool
}

// RunReadHorizontal은 읽기 기반 비교 한 회를 돈다. 순서: 조건 → 정책 동결본 대조(종류·소유자 칸·조회 틀) → 표식 등록(E² 결속
// 확인용, 요청에 넣지 않음) → 다시 로그인 → A·B 신원 → A 객체 조회(소유 근거) → B 객체 조회 → (드러났으면) 세션 없음 대조 →
// B 신원 재확인 → 판정. 결속·진위가 깨지면 판정을 버리고 StatusIntegrityFailed로 끝낸다.
func RunReadHorizontal(ctx context.Context, deps ReadDeps, in ReadInput) RunResult {
	h := &readHorizontal{rin: in, rdeps: deps}
	h.run = run{deps: Deps{Transport: deps.Transport, Journal: deps.Journal, Declarations: deps.Declarations,
		Random: deps.Random, Now: deps.Now, Logger: deps.Logger, Started: deps.Started, Relogin: deps.Relogin},
		in: Input{Binding: in.Binding, TargetRef: in.TargetRef, Owner: in.Owner, Cross: in.Cross,
			PolicyValidFrom: in.PolicyValidFrom, PolicyValidUntil: in.PolicyValidUntil, Candidates: []Candidate{in.Candidate},
			RequestTimeout: in.RequestTimeout},
		seen: map[string]bool{}}
	res := h.execute(ctx)
	if deps.Logger != nil {
		deps.Logger.Info("E③ 읽기 기반 수평 비교 끝", "status", string(res.Status), "reason", res.Reason, "direction", string(in.Direction),
			"verdicts", len(res.Verdicts), "requests", res.Requests)
	}
	return res
}

func (h *readHorizontal) disabledReason() DisabledReason {
	d, in := h.rdeps, h.rin
	if d.Transport == nil || d.Journal == nil || d.Declarations == nil {
		return DisabledNotWired
	}
	if in.Binding.Policy == (PolicySource{}) {
		return DisabledNoDeclaration
	}
	if in.Binding.Validate() != nil || !refPattern.MatchString(in.TargetRef) {
		return DisabledBindingInvalid
	}
	h.bindingValid = true
	if in.Binding.Policy.ValidateProduct() != nil {
		return DisabledPolicyKind
	}
	o, c := in.Owner, in.Cross
	if !o.Authenticated || !c.Authenticated || !refPattern.MatchString(o.Label) || !refPattern.MatchString(c.Label) || o.Label == c.Label {
		return DisabledAccountsUnverified
	}
	// D2: 두 계정 모두 지금 자격 판에 일반 회원으로 진술돼 있어야 한다(관리자를 B로 써서 정상 권한 조회를 거짓 확정하지 않게).
	if o.Role != AccountRoleMember || c.Role != AccountRoleMember {
		return DisabledPrivilegeUnconfirmed
	}
	if !in.Direction.Valid() {
		return DisabledAccountsUnverified
	}
	if !in.Object.Valid() || !refPattern.MatchString(in.Candidate.Ref) || in.Candidate.Ref != in.Object.Ref || in.Candidate.Method != "GET" {
		return DisabledObjectInvalid
	}
	if in.PolicyValidFrom.IsZero() || !in.PolicyValidFrom.Before(in.PolicyValidUntil) {
		return DisabledPolicyWindow
	}
	if in.RequestTimeout <= 0 {
		return DisabledShareUnavailable
	}
	return ""
}

func (h *readHorizontal) execute(ctx context.Context) RunResult {
	if reason := h.disabledReason(); reason != "" {
		return h.result(StatusDisabled, string(reason))
	}
	decl, err := h.rdeps.Declarations.ReadFrozen(ctx, h.rin.Binding.Policy)
	if err != nil {
		return h.result(StatusStartRefused, string(RefusePolicySourceUnavailable))
	}
	if VerifyFrozen(h.rin.Binding.Policy, decl) != nil {
		h.integrity = IntegrityPolicyDigestMismatch
		return h.integrityResult()
	}
	if decl.TargetRef != h.rin.TargetRef {
		h.integrity = IntegrityPolicyTargetMismatch
		return h.integrityResult()
	}
	// 읽기 비교도 동결 선언의 A·B 역할과 같은 등급 확인에 결속한다. 입력 라벨만 믿으면 다른 계정 짝으로
	// 기존 객체를 조회하고도 선언의 owner_only 정책을 적용할 수 있다. 관찰 방향(결정안 §1)은 같은 짝의 방향만 바꾼다.
	if decl.OwnerAccountLabel == "" {
		return h.result(StatusDisabled, string(DisabledAccountRolesUndeclared))
	}
	declared := decl.OwnerAccountLabel == h.rin.Owner.Label && decl.CrossAccountLabel == h.rin.Cross.Label
	reversed := h.rin.Direction == ReadDirectionObservation &&
		decl.OwnerAccountLabel == h.rin.Cross.Label && decl.CrossAccountLabel == h.rin.Owner.Label
	if !declared && !reversed {
		return h.result(StatusDisabled, string(DisabledAccountsUnverified))
	}
	if !decl.AccountsSamePrivilege || horizontalRolesConflict(h.rin.Owner, h.rin.Cross) {
		return h.result(StatusDisabled, string(DisabledPrivilegeUnconfirmed))
	}
	// 동결 선언의 그 종류와 정확히 하나 맞아야 한다(종류·소유자 칸·소유자 전용 칸·조회 틀). 후보 경로 틀도 그 조회 틀과 같은 모양이다.
	matched := 0
	for _, t := range decl.Types {
		if h.rin.Object.MatchesType(t) && pathPatternMatches(h.rin.Candidate.PathPattern, t.Read.PathTemplate) {
			matched++
		}
	}
	if matched != 1 {
		return h.result(StatusDisabled, string(DisabledObjectInvalid))
	}
	h.decl = decl
	if h.rdeps.Started != nil {
		h.rdeps.Started()
	}
	random := h.rdeps.Random
	if random == nil {
		random = rand.Reader
	}
	// 표식은 요청에 넣지 않는다. E²가 이 실행의 확정 단계 결속을 확인하는 등록 값이다(요청이 표식 없음을 검사한다).
	marker, err := NewMarker(random)
	if err != nil {
		return h.result(StatusStartRefused, string(RefuseMarkerGenerationFailed))
	}
	if err := h.rdeps.Transport.RegisterMarker(ctx, h.rin.Binding, marker); err != nil {
		if errors.Is(err, ErrAuthorityRevoked) {
			h.integrity = IntegrityAuthorityRevoked
			return h.integrityResult()
		}
		return h.result(StatusStartRefused, string(RefuseMarkerRegistrationFailed))
	}
	h.marker = marker
	h.relogin(ctx)
	verdict := h.compare(ctx)
	if h.integrity != "" {
		return h.integrityResult()
	}
	status := StatusCompleted
	if h.stopped {
		status = StatusInterrupted
	}
	res := h.result(status, "")
	if verdict.ResourceType == "" {
		// 요청을 시작하기 전에 중지됐다. 판정 행 없이 중단으로 남긴다(후보는 의심 그대로).
		return res
	}
	res.Verdicts = []Verdict{verdict}
	level := oracle.Suspected
	if verdict.Value == oracle.Confirmed {
		level = oracle.Confirmed
	}
	res.Candidates = []CandidateConfirmation{{CandidateRef: h.rin.Candidate.Ref, Level: level, ResourceType: h.rin.Object.ResourceType}}
	return res
}

// readSubjects는 신원 확인 결과다. 값은 실행별 키 digest다.
type readSubjects struct {
	owner, cross string
}

// compare는 신원·객체 조회를 모아 판정 행 하나를 만든다. 앞 단계가 판정에 쓸 수 없으면 뒤 요청을 보내지 않는다.
func (h *readHorizontal) compare(ctx context.Context) Verdict {
	facts := unknownReadFacts()
	subjects, reason, evidence := h.identities(ctx)
	if h.integrity != "" || h.stopped && len(evidence) == 0 {
		return Verdict{}
	}
	if reason != "" {
		return h.verdict(subjects, oracle.StateUnknown, facts, evidence, reason)
	}
	owner, stop, done := h.ownerRead(ctx, &subjects, &facts, &evidence)
	if done {
		return stop
	}
	if facts.OwnerNormal != oracle.StateYes || facts.Ownership != oracle.StateYes {
		// A 정상 관찰·소유 근거가 없으면 B 조회를 보내지 않는다(요청 최소화, A 소유가 아닌 객체를 A·B 수평으로 비교하지 않는다).
		return h.verdict(subjects, oracle.StateUnknown, facts, evidence, "")
	}
	cross, reason := h.objectRead(ctx, RoleCross, h.rin.Cross.Label)
	if h.integrity != "" {
		return Verdict{}
	}
	if cross.Ref.valid() {
		evidence = append(evidence, cross.Ref)
	}
	if reason != "" {
		return h.verdict(subjects, oracle.StateUnknown, facts, evidence, reason)
	}
	facts.SameObject = oracle.StateYes
	facts.CrossOpened, facts.ErrorExcluded = memberOpened(cross)
	facts.OwnerDataMatch = dataMatch(owner, cross)
	if facts.CrossOpened == oracle.StateYes {
		facts.CrossOwnerIsOwner = ownerIs(cross, subjects.owner)
	}
	if cross.DataPresent {
		facts.TemplateExcluded = oracle.StateYes
		facts.ReflectionExcluded = oracle.StateYes
		if cross.DataReflected || owner.DataReflected {
			facts.ReflectionExcluded = oracle.StateNo
		}
	}
	// 세션 없음 대조는 B가 A 소유 객체의 같은 소유자 전용 데이터를 정상으로 받았을 때만 판정을 바꾼다(공개 정보 배제). 그 밖에는
	// 보내지 않는다(요청 최소화).
	if facts.CrossOpened == oracle.StateYes && facts.ErrorExcluded == oracle.StateYes && facts.OwnerDataMatch == oracle.StateYes &&
		facts.CrossOwnerIsOwner == oracle.StateYes {
		anonymous, reason := h.objectRead(ctx, RoleAnonymous, "")
		if h.integrity != "" {
			return Verdict{}
		}
		if anonymous.Ref.valid() {
			evidence = append(evidence, anonymous.Ref)
		}
		if reason != "" {
			return h.verdict(subjects, oracle.StateUnknown, facts, evidence, reason)
		}
		facts.AnonymousDenied = anonymousDenied(anonymous)
		if facts.AnonymousDenied == oracle.StateNo {
			// 세션 없는 응답도 열렸다: 교차 비교와 같은 검사(소유자 칸·소유자 전용 칸 digest·오류 응답·ID 되돌림)를 그 응답에도
			// 건다. 판정은 오라클이 다섯 사실이 모두 확인됐을 때만 "인증 없이 열림"으로 내린다.
			facts.AnonymousOwnerIsOwner = ownerIs(anonymous, subjects.owner)
			facts.AnonymousDataMatch = dataMatch(owner, anonymous)
			_, facts.AnonymousErrorExcluded = memberOpened(anonymous)
			if anonymous.DataPresent {
				facts.AnonymousReflectionExcluded = oracle.StateYes
				if anonymous.DataReflected {
					facts.AnonymousReflectionExcluded = oracle.StateNo
				}
			}
		}
	}
	// B 조회가 B 세션 하나만 실었는지 다시 확인한다. 같은 주체면 결속(yes), A 주체로 바뀌었으면 섞임(no)이다.
	bound, recheck, reason := h.recheckCross(ctx, subjects)
	if h.integrity != "" {
		return Verdict{}
	}
	if recheck.Ref.valid() {
		evidence = append(evidence, recheck.Ref)
	}
	if reason != "" && facts.CrossOpened == oracle.StateNo {
		// 거부 뒤 신원을 다시 확인하지 못했으면 접근 거부로 적지 않는다(세션 만료일 수 있다). 대상을 다시 본 것으로도 치지
		// 않는다(#1103 리뷰 2026-12-05). B가 열린 뒤의 재확인 실패는 대상 동작을 본 것이라 그대로 둔다.
		facts.CrossOpened = oracle.StateUnknown
		h.targetObserved = false
	}
	facts.AuditComplete = oracle.StateYes
	return h.verdict(subjects, bound, facts, evidence, reason)
}

// ownerRead는 소유 조회를 보내고 소유 사실을 채운다. 대상이 적은 소유자가 교차 계정이면 역할을 바꿔(swapRoles) 새 소유
// 계정으로 한 번 더 읽는다. 다시 읽기는 역할을 바꾸지 못하는 readOwnerOnce로만 해서, 바꾸기는 구조상 한 번이고 소유 조회는 많아야
// 두 번이다(대상이 읽을 때마다 소유자 칸을 상대 계정으로 적어도 끝난다). done이 참이면 그 판정(무결성 실패면 빈 판정)으로 끝낸다.
func (h *readHorizontal) ownerRead(ctx context.Context, s *readSubjects, facts *oracle.ReadFacts, evidence *[]CallRef) (Observation, Verdict, bool) {
	owner, stop, done := h.readOwnerOnce(ctx, *s, facts, evidence)
	if done || !h.swapRoles(owner, s) {
		return owner, stop, done
	}
	return h.readOwnerOnce(ctx, *s, facts, evidence)
}

// readOwnerOnce는 지금 소유 계정으로 객체를 한 번 읽는다. 역할은 바꾸지 않는다.
func (h *readHorizontal) readOwnerOnce(ctx context.Context, s readSubjects, facts *oracle.ReadFacts, evidence *[]CallRef) (Observation, Verdict, bool) {
	owner, reason := h.objectRead(ctx, RoleOwner, h.rin.Owner.Label)
	if h.integrity != "" {
		return owner, Verdict{}, true
	}
	if owner.Ref.valid() {
		*evidence = append(*evidence, owner.Ref)
	}
	if reason != "" {
		if reason == ReasonRequestResultUnknown {
			reason = ReasonOwnerObjectUnusable
		}
		return owner, h.verdict(s, oracle.StateUnknown, *facts, *evidence, reason), true
	}
	facts.OwnerNormal = adminNormal(owner)
	facts.Ownership = ownerIs(owner, s.owner)
	return owner, Verdict{}, false
}

// swapRoles는 소유 조회 응답의 소유자 칸이 교차 계정 신원과 같으면 두 역할을 바꾼다(후보 162, 민준 2026-12-09). 원본 관찰을
// 고를 때 객체가 누구 것인지 모르면(값 주인 기록 없는 claimed_request 등) 선언 방향대로 A를 소유로 두는데, 대상이 적은 소유자가 B면
// 그 객체는 B 것이고 A 조회는 교차 조회였다. 그때 B로 소유 조회를 다시 보내고 A를 교차로 비교한다(A 조회를 교차 근거로 다시 쓰지
// 않는다 — 소유 근거가 먼저 확인돼야 교차 비교를 보낸다는 순서를 지킨다). 확정 조건(소유자 칸·같은 소유자 전용 데이터·세션 없음
// 대조)은 그대로다. 한 번만 바꾼다(ownerRead가 구조로 지킨다). 소유자 전용 데이터가 든 정상 응답이 아니거나 소유자 칸이 교차
// 신원과 같지 않으면 바꾸지 않는다(지금처럼 판단 불가). 두 신원은 신원 단계에서 서로 다르다고 확인됐으므로(같으면
// subjects_identical로 이미 끝남) 소유자 칸이 교차 신원과 같으면 소유 신원과는 다르다.
func (h *readHorizontal) swapRoles(owner Observation, s *readSubjects) bool {
	if adminNormal(owner) != oracle.StateYes || ownerIs(owner, s.cross) != oracle.StateYes {
		return false
	}
	h.swapped = true
	h.rin.Owner, h.rin.Cross = h.rin.Cross, h.rin.Owner
	s.owner, s.cross = s.cross, s.owner
	if h.rdeps.Logger != nil {
		h.rdeps.Logger.Info("E③ 읽기 기반 비교: 대상 응답의 소유자 칸이 교차 계정이라 역할을 바꿈", "candidate", h.rin.Candidate.Ref)
	}
	return true
}

// identities는 A·B 신원을 확인한다. 실패하면 객체 조회를 보내지 않는다.
func (h *readHorizontal) identities(ctx context.Context) (readSubjects, ProductReason, []CallRef) {
	var s readSubjects
	var evidence []CallRef
	reason := ProductReason("")
	for _, acct := range []struct {
		role  Role
		label string
		out   *string
	}{{RoleOwner, h.rin.Owner.Label, &s.owner}, {RoleCross, h.rin.Cross.Label, &s.cross}} {
		if h.budget {
			return readSubjects{}, ReasonConfirmationBudgetExhaust, evidence
		}
		obs, ok := h.identity(ctx, acct.role, acct.label)
		if h.integrity != "" || h.stopped {
			return readSubjects{}, ReasonIdentityUnverified, evidence
		}
		if h.budget {
			return readSubjects{}, ReasonConfirmationBudgetExhaust, evidence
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
		return readSubjects{}, reason, evidence
	}
	if s.owner == s.cross {
		return s, ReasonSubjectsIdentical, evidence
	}
	return s, "", evidence
}

func (h *readHorizontal) identity(ctx context.Context, role Role, label string) (Observation, bool) {
	return h.call(ctx, Observation{Purpose: PurposeIdentity, Role: role, AccountLabel: label}, func() (Observation, error) {
		return h.rdeps.Transport.Identity(ctx, IdentityRequest{Binding: h.rin.Binding, Spec: h.decl.Identity, Role: role,
			AccountLabel: label, Timeout: h.rin.RequestTimeout})
	})
}

// objectRead는 객체 조회 하나를 부르고, 판정에 쓸 수 없으면 사유를 돌려준다.
func (h *readHorizontal) objectRead(ctx context.Context, role Role, label string) (Observation, ProductReason) {
	if h.budget {
		return Observation{}, ReasonConfirmationBudgetExhaust
	}
	if h.stopped {
		return Observation{}, ReasonRequestResultUnknown
	}
	obs, ok := h.call(ctx, Observation{Purpose: PurposeObjectRead, Role: role, AccountLabel: label, ResourceType: h.rin.Object.ResourceType,
		FunctionRef: h.rin.Object.Ref},
		func() (Observation, error) {
			return h.rdeps.Transport.ObjectRead(ctx, ObjectReadRequest{Binding: h.rin.Binding, Spec: h.rin.Object, Role: role,
				AccountLabel: label, Timeout: h.rin.RequestTimeout})
		})
	if h.integrity != "" {
		return Observation{}, ""
	}
	if !ok {
		return Observation{}, h.unusableReason(Observation{}, false, false)
	}
	return obs, h.notUsable(obs, false)
}

// recheckCross는 B 비교 뒤 그 계정 신원을 다시 본다. 같은 주체면 세션 결속 yes, A 주체면 no(섞임)다.
func (h *readHorizontal) recheckCross(ctx context.Context, s readSubjects) (oracle.CheckState, Observation, ProductReason) {
	if h.budget || h.stopped {
		return oracle.StateUnknown, Observation{}, ReasonCrossDenialUnverified
	}
	obs, ok := h.identity(ctx, RoleCross, h.rin.Cross.Label)
	if h.integrity != "" {
		return oracle.StateUnknown, Observation{}, ""
	}
	if !ok || !obs.Sent || obs.TimedOut || !obs.ResponseComplete {
		return oracle.StateUnknown, obs, ReasonCrossDenialUnverified
	}
	switch {
	case obs.Normal == oracle.StateYes && obs.SubjectDigest == s.cross:
		return oracle.StateYes, obs, ""
	case obs.Normal == oracle.StateYes && obs.SubjectDigest == s.owner:
		return oracle.StateNo, obs, ""
	case obs.StatusCode == 401 || obs.StatusCode == 403:
		return oracle.StateUnknown, obs, ReasonSessionExpired
	}
	return oracle.StateUnknown, obs, ReasonCrossDenialUnverified
}

func unknownReadFacts() oracle.ReadFacts {
	u := oracle.StateUnknown
	return oracle.ReadFacts{SameObject: u, OwnerNormal: u, Ownership: u, CrossOpened: u, CrossOwnerIsOwner: u, OwnerDataMatch: u,
		AnonymousDenied: u, ReflectionExcluded: u, TemplateExcluded: u, ErrorExcluded: u, AuditComplete: u,
		AnonymousOwnerIsOwner: u, AnonymousDataMatch: u, AnonymousErrorExcluded: u, AnonymousReflectionExcluded: u, PolicyOperatorStated: u}
}

// ownerIs는 응답의 소유자 칸 digest가 A 신원과 같은지다. 소유자 칸을 읽지 못했으면 모르고, 다른 값(B 포함)이면 no다.
func ownerIs(o Observation, owner string) oracle.CheckState {
	switch {
	case owner == "" || o.Normal != oracle.StateYes || o.OwnerDigest == "":
		return oracle.StateUnknown
	case o.OwnerDigest == owner:
		return oracle.StateYes
	}
	return oracle.StateNo
}

// verdict는 모은 사실로 oracle.EvaluateRead를 불러 판정 행을 만든다. 판정 값은 오라클 결과 그대로다.
func (h *readHorizontal) verdict(s readSubjects, bound oracle.CheckState, facts oracle.ReadFacts, evidence []CallRef, reason ProductReason) Verdict {
	observedAt := h.lastAt
	if observedAt.IsZero() {
		now := h.rdeps.Now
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
	member := func(role string) oracle.CheckState {
		if role == AccountRoleMember {
			return oracle.StateYes
		}
		return oracle.StateUnknown
	}
	// owner_only 확인이 준비 조건이다: B는 기대 접근이 거부이고, 공유·위임은 없다(표식 판정과 같은 정책 입력).
	c := oracle.ReadCase{
		Policy: oracle.PolicyAssertion{ExpectedAccess: oracle.AccessDeny, Sharing: oracle.ResolvedNone, Delegation: oracle.ResolvedNone,
			HasRegisteredSource: true, ValidFrom: h.rin.PolicyValidFrom, ValidUntil: h.rin.PolicyValidUntil, HintMatchesCanonical: true},
		Subjects: oracle.ReadSubjects{Subjects: oracle.SubjectContext{OwnerStatus: status(s.owner), EvaluatedStatus: status(s.cross),
			OwnerRef: s.owner, EvaluatedRef: s.cross}, OwnerMember: member(h.rin.Owner.Role), CrossMember: member(h.rin.Cross.Role),
			SessionBound: bound},
		Facts: facts,
	}
	if h.rin.PolicyOperatorStated {
		c.Facts.PolicyOperatorStated = oracle.StateYes
	}
	out := oracle.EvaluateRead(c, observedAt)
	verdict := Verdict{ResourceType: h.rin.Object.ResourceType, Value: out.Value, PolicyCheck: out.PolicyCheck,
		TargetObserved: h.targetObserved, TargetSent: h.sentIn(evidence), ReadRolesSwapped: h.swapped,
		IdentityCheck: out.IdentityCheck, DataCheck: out.DataCheck, OracleReasons: out.ReasonCodes,
		ProductReasons: []ProductReason{}, CandidateRefs: []string{h.rin.Candidate.Ref}, Evidence: evidence,
		ObservedAt: observedAt.UTC()}
	if verdict.Evidence == nil {
		verdict.Evidence = []CallRef{}
	}
	if reason != "" {
		verdict.ProductReasons = []ProductReason{reason}
	}
	return verdict
}
