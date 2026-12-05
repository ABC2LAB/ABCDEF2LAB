package e3contract

import (
	"errors"
	"fmt"
	"time"

	"github.com/Autumn-27/artex/oracle"
)

// Purpose는 E² 프로그램 요청의 목적이다. 인증 준비(auth_prep·refresh_session)처럼 목적 규칙으로만 열리고,
// 모델 요청의 규칙 찾기에서는 빠진다(#596 §7).
type Purpose string

const (
	PurposeCreate   Purpose = "e3_create"
	PurposeRead     Purpose = "e3_read"
	PurposeIdentity Purpose = "e3_identity"
	// PurposeFunctionRead는 사용자 선택형 BFLA 후속 검토(D1)의 기능 조회 GET이다. 선택한 후보의 정확한 경로 하나에 관리자·일반
	// 사용자·세션 없음 문맥으로 보낸다(계약 docs/contracts/selected-access-review.md §5). 표식·객체를 쓰지 않는다.
	PurposeFunctionRead Purpose = "e3_function_read"
	// PurposeObjectRead는 읽기 기반 수평 확정(R1)의 객체 조회 GET이다. 선택한 후보의 정확한 객체 경로 하나에 A(owner)·B(cross)·
	// 세션 없음 문맥으로 보낸다(계약 selected-access-review §4-1). 표식·객체를 쓰지 않는다.
	PurposeObjectRead Purpose = "e3_object_read"
)

// Role은 요청에 붙인 시험 계정의 역할이다. A가 owner, B가 cross다.
type Role string

const (
	RoleOwner Role = "owner"
	RoleCross Role = "cross"
	// 수직 비교(BFLA D1)의 문맥이다. 관리자(privileged)·일반 사용자(unprivileged)는 운영자 역할 진술(admin·member)로 정하고,
	// 세션 없음(anonymous)은 계정 세션을 붙이지 않는 대조 요청이다(라벨·결속 참조 없음). 수평 역할과 섞지 않는다.
	RolePrivileged   Role = "privileged"
	RoleUnprivileged Role = "unprivileged"
	RoleAnonymous    Role = "anonymous"
)

// validRoleFor는 목적마다 받는 역할이다. 신원 확인은 수평(owner·cross)과 수직(privileged·unprivileged) 계정 모두 받고,
// 기능 조회는 수직 문맥만, 생성·조회는 수평 역할만 받는다.
func validRoleFor(purpose Purpose, role Role) bool {
	switch purpose {
	case PurposeIdentity:
		return role == RoleOwner || role == RoleCross || role == RolePrivileged || role == RoleUnprivileged
	case PurposeFunctionRead:
		return role == RolePrivileged || role == RoleUnprivileged || role == RoleAnonymous
	case PurposeObjectRead:
		return role == RoleOwner || role == RoleCross || role == RoleAnonymous
	case PurposeCreate, PurposeRead:
		return role == RoleOwner || role == RoleCross
	}
	return false
}

// MarkerStatus는 E² 안 표식 검사의 상태다. 검사하지 못한 것을 "표식 없음"으로 기록하지 않는다.
type MarkerStatus string

const (
	MarkerComplete    MarkerStatus = "complete"
	MarkerPartial     MarkerStatus = "partial"
	MarkerUnsupported MarkerStatus = "unsupported"
	MarkerFailed      MarkerStatus = "failed"
)

// MarkerPresence는 검사가 끝났을(complete) 때만 값이 있다.
type MarkerPresence string

const (
	MarkerPresent MarkerPresence = "present"
	MarkerAbsent  MarkerPresence = "absent"
)

// MatchMethod는 표식이 어떤 방식으로 맞았는지다(#596 §6 정규화기). 한 번만 풀고, 지원 밖이면 MarkerUnsupported다.
type MatchMethod string

const (
	MatchExact              MatchMethod = "exact"
	MatchCaseInsensitive    MatchMethod = "case_insensitive"
	MatchDecodedJSON        MatchMethod = "decoded_json"
	MatchDecodedURL         MatchMethod = "decoded_url"
	MatchDecodedHTMLNumeric MatchMethod = "decoded_html_numeric"
	MatchDecodedHTMLNamed   MatchMethod = "decoded_html_named"
)

// NotSentReason은 E²가 요청을 보내지 않은 것이 확실할 때의 사유다. 보냈는지 모르면 이 칸을 쓰지 않는다.
type NotSentReason string

const (
	NotSentApprovalDenied  NotSentReason = "approval_denied"
	NotSentApprovalTimeout NotSentReason = "approval_timeout"
	// NotSentBudgetExhausted는 실행 시작 때 떼어 둔 확정 단계 전용 몫(시간·요청)이 다 된 경우다.
	NotSentBudgetExhausted NotSentReason = "confirmation_budget_exhausted"
	NotSentPolicyDenied    NotSentReason = "policy_denied"
)

// CallRef는 E² 영수증·저널 이벤트를 가리키는 비민감 참조다.
type CallRef struct {
	CallRef   string `json:"call_ref"`
	AttemptID string `json:"attempt_id"`
	Sequence  uint64 `json:"sequence"`
}

func (c CallRef) valid() bool {
	return refPattern.MatchString(c.CallRef) && refPattern.MatchString(c.AttemptID) && c.Sequence > 0
}

// MarkerCheck는 조회 응답 하나의 표식 검사 결과다. 표식 원값·본문 원문은 없다.
type MarkerCheck struct {
	Status   MarkerStatus   `json:"status,omitempty"`
	Presence MarkerPresence `json:"presence,omitempty"`
	Method   MatchMethod    `json:"method,omitempty"`
	// Field는 검사한 선언 칸(소유자 전용 필드)이다.
	Field string `json:"field,omitempty"`
}

// Observation은 E² 프로그램 요청 하나의 구조화 관찰이다. E³는 이것만 받는다. URL·본문·표식·객체 ID·사용자 식별자 원문은
// 없다. 같은 값이 E² 저널의 봉인된 이벤트에도 있어야 한다(Journal.Sealed).
type Observation struct {
	Binding RunBinding `json:"binding"`
	Purpose Purpose    `json:"purpose"`
	Role    Role       `json:"role"`
	// AccountLabel은 E²가 실제로 붙인 C14 시험 계정 라벨이다. 모델이 쓴 라벨은 근거가 아니다.
	AccountLabel string  `json:"account_label"`
	ResourceType string  `json:"resource_type,omitempty"`
	Ref          CallRef `json:"ref"`
	// Sent는 E²가 대상으로 요청을 쓰기 시작했는지다. 보내지 않은 것이 확실하면 false와 NotSent 사유다.
	Sent    bool          `json:"sent"`
	NotSent NotSentReason `json:"not_sent,omitempty"`
	// ResponseComplete는 응답 전체를 받았는지다. Sent인데 false면 결과 불명이다(다시 보내지 않는다).
	ResponseComplete bool `json:"response_complete"`
	// TimedOut은 확정 요청 전용 시간 상한(요청의 Timeout)이 지나 E²가 끊었는지다. 보낸 뒤 결과 불명일 때만 참일 수 있다.
	TimedOut   bool `json:"timed_out,omitempty"`
	StatusCode int  `json:"status_code,omitempty"`
	// Normal은 선언한 상태 칸(없으면 E²의 HTTP 상태 판정)으로 본 정상 응답 여부다.
	Normal oracle.CheckState `json:"normal,omitempty"`
	// RequestMarkerFree는 조회·신원 요청에서 E²가 보낸 요청(URL·헤더·본문)에 표식이 없음을 확인했는지다.
	RequestMarkerFree bool        `json:"request_marker_free"`
	Marker            MarkerCheck `json:"marker"`
	// BodyDigestSHA256·BodyComplete는 본문 digest와 그것이 전체 본문인지다. 부분 digest를 전체 근거로 쓰지 않는다.
	BodyDigestSHA256 string `json:"body_digest_sha256,omitempty"`
	BodyComplete     bool   `json:"body_complete"`
	// ObjectIDDigest는 생성 응답에서 꺼낸 객체 ID의 실행별 키 digest다(생성만).
	ObjectIDDigest string `json:"object_id_digest,omitempty"`
	// Create는 조회가 읽은 생성 관찰이다(조회만). ID 원문은 E² 안에서만 경로에 넣는다.
	Create CallRef `json:"create,omitempty"`
	// SubjectDigest는 신원 응답의 사용자 식별자를 실행별 키로 만든 digest다(신원만).
	SubjectDigest string `json:"subject_digest,omitempty"`
	// FunctionRef는 기능 조회가 가리키는 선택 기능 참조다(기능 조회만). DataDigest는 응답 JSON의 선언 데이터 위치 값을 실행별
	// 키로 만든 digest이고, DataPresent는 그 위치에 비지 않은 값이 있었는지다(기능 조회만, 전체 본문을 읽었을 때만). 값 원문은
	// E² 밖으로 나오지 않는다.
	// 객체 조회(R1)도 같은 세 칸을 쓴다: FunctionRef는 선택 후보 참조, DataDigest·DataPresent는 선언한 소유자 전용 칸 전체 값의
	// digest와 그 칸이 모두 비지 않았는지다.
	FunctionRef string `json:"function_ref,omitempty"`
	DataDigest  string `json:"data_digest,omitempty"`
	DataPresent bool   `json:"data_present,omitempty"`
	// OwnerDigest는 객체 조회 응답의 소유자 칸(read.owner_path) 값을 신원 digest와 같은 방식으로 만든 값이다(객체 조회만). 신원
	// 관찰의 SubjectDigest와 같으면 대상이 그 계정을 이 객체의 소유자로 적었다는 뜻이다. DataReflected는 소유자 전용 값 가운데
	// 요청한 객체 ID와 같은 값이 있었는지다(반사 배제, 객체 조회만).
	OwnerDigest   string    `json:"owner_digest,omitempty"`
	DataReflected bool      `json:"data_reflected,omitempty"`
	At            time.Time `json:"at"`
}

// ErrObservation은 관찰이 계약 모양이 아닌 경우다. 진위 실패로 다룬다. Transport가 이 오류를 돌려줘도(E² v3 이벤트가
// 단계별 필수 조건을 어김 등, v3 계약 §2.3) 같다.
var ErrObservation = errors.New("e3contract: 관찰이 계약 모양이 아니다")

// ErrObservationMismatch는 Transport가 관찰 밖 칸으로 요청과 다름을 확인한 경우다(예: v3 이벤트의 계정 결속 참조가
// 그 실행·라벨의 결속이 아님, v3 계약 §4). 진위 실패(observation_mismatch)로 다룬다.
var ErrObservationMismatch = errors.New("e3contract: 관찰이 요청과 맞지 않는다")

// Validate는 관찰 하나의 모양과 칸 사이 불변식을 본다.
func (o Observation) Validate() error {
	bad := func(field string) error { return fmt.Errorf("%w: %s", ErrObservation, field) }
	if err := o.Binding.Validate(); err != nil {
		return bad("binding")
	}
	if !validRoleFor(o.Purpose, o.Role) {
		return bad("role")
	}
	// 세션 없음 문맥은 계정을 붙이지 않는다. 그 밖의 문맥은 E²가 실제로 붙인 계정 라벨이 있어야 한다.
	if o.Role == RoleAnonymous && o.AccountLabel != "" || o.Role != RoleAnonymous && !refPattern.MatchString(o.AccountLabel) {
		return bad("account_label")
	}
	if o.Purpose != PurposeFunctionRead && o.Purpose != PurposeObjectRead && (o.FunctionRef != "" || o.DataDigest != "" || o.DataPresent) {
		return bad("function_fields")
	}
	if o.Purpose != PurposeObjectRead && (o.OwnerDigest != "" || o.DataReflected) {
		return bad("object_fields")
	}
	if !o.Ref.valid() {
		return bad("ref")
	}
	if o.At.IsZero() {
		return bad("at")
	}
	if err := o.validateResult(); err != nil {
		return err
	}
	switch o.Purpose {
	case PurposeIdentity:
		if o.ResourceType != "" || o.ObjectIDDigest != "" || o.Create != (CallRef{}) || o.Marker != (MarkerCheck{}) {
			return bad("identity_fields")
		}
		if o.SubjectDigest != "" && !digestPattern.MatchString(o.SubjectDigest) {
			return bad("subject_digest")
		}
	case PurposeCreate:
		if o.Role != RoleOwner {
			return bad("create_role")
		}
		if !typePattern.MatchString(o.ResourceType) || o.SubjectDigest != "" || o.Create != (CallRef{}) ||
			o.Marker != (MarkerCheck{}) {
			return bad("create_fields")
		}
		if o.ObjectIDDigest != "" && !digestPattern.MatchString(o.ObjectIDDigest) {
			return bad("object_id_digest")
		}
	case PurposeRead:
		if !typePattern.MatchString(o.ResourceType) || o.SubjectDigest != "" || o.ObjectIDDigest != "" || !o.Create.valid() {
			return bad("read_fields")
		}
		if err := o.validateMarker(); err != nil {
			return err
		}
	case PurposeFunctionRead:
		if o.ResourceType != "" || o.ObjectIDDigest != "" || o.SubjectDigest != "" || o.Create != (CallRef{}) ||
			o.Marker != (MarkerCheck{}) || !refPattern.MatchString(o.FunctionRef) {
			return bad("function_read_fields")
		}
		// 데이터 digest는 전체 본문을 읽고 위치 값이 있을 때만 있다(부분 본문을 데이터 일치 근거로 쓰지 않는다).
		if o.DataPresent != (o.DataDigest != "") || o.DataDigest != "" && (!digestPattern.MatchString(o.DataDigest) || !o.BodyComplete) {
			return bad("data_digest")
		}
	case PurposeObjectRead:
		if !typePattern.MatchString(o.ResourceType) || o.ObjectIDDigest != "" || o.SubjectDigest != "" || o.Create != (CallRef{}) ||
			o.Marker != (MarkerCheck{}) || !refPattern.MatchString(o.FunctionRef) {
			return bad("object_read_fields")
		}
		// 소유자 전용 값 digest·반사 표시는 전체 본문을 읽고 모든 칸에 값이 있을 때만, 소유자 digest는 전체 본문에서만 있다.
		if o.DataPresent != (o.DataDigest != "") || o.DataDigest != "" && (!digestPattern.MatchString(o.DataDigest) || !o.BodyComplete) ||
			o.DataReflected && !o.DataPresent {
			return bad("data_digest")
		}
		if o.OwnerDigest != "" && (!digestPattern.MatchString(o.OwnerDigest) || !o.BodyComplete) {
			return bad("owner_digest")
		}
	default:
		return bad("purpose")
	}
	return nil
}

func (o Observation) validateResult() error {
	bad := func(field string) error { return fmt.Errorf("%w: %s", ErrObservation, field) }
	if o.TimedOut && (!o.Sent || o.ResponseComplete) {
		return bad("timed_out")
	}
	if !o.Sent {
		switch o.NotSent {
		case NotSentApprovalDenied, NotSentApprovalTimeout, NotSentBudgetExhausted, NotSentPolicyDenied:
		default:
			return bad("not_sent")
		}
		if o.ResponseComplete || o.StatusCode != 0 || o.Normal != "" || o.BodyDigestSHA256 != "" || o.BodyComplete ||
			o.ObjectIDDigest != "" || o.SubjectDigest != "" || o.Marker != (MarkerCheck{}) || o.RequestMarkerFree ||
			o.DataDigest != "" || o.DataPresent || o.OwnerDigest != "" || o.DataReflected {
			return bad("not_sent_has_result")
		}
		return nil
	}
	if o.NotSent != "" {
		return bad("sent_with_not_sent")
	}
	if !o.ResponseComplete {
		// 결과 불명: 응답 본문에서 나온 칸이 있으면 안 된다. 상태 줄은 받았을 수 있다(헤더 뒤 본문이 끊김) — E② 일반 행은
		// response_received면 status_code를 남기므로 0 또는 100~599를 받는다(#774 리뷰). 결과 불명이라 판정에 쓰지 않는다.
		if o.StatusCode != 0 && (o.StatusCode < 100 || o.StatusCode > 599) || o.Normal != "" || o.BodyDigestSHA256 != "" || o.BodyComplete || o.ObjectIDDigest != "" ||
			o.SubjectDigest != "" || o.Marker != (MarkerCheck{}) || o.DataDigest != "" || o.DataPresent || o.OwnerDigest != "" || o.DataReflected {
			return bad("unknown_has_result")
		}
		return nil
	}
	if o.StatusCode < 100 || o.StatusCode > 599 {
		return bad("status_code")
	}
	if o.Normal != oracle.StateYes && o.Normal != oracle.StateNo && o.Normal != oracle.StateUnknown {
		return bad("normal")
	}
	if !digestPattern.MatchString(o.BodyDigestSHA256) {
		return bad("body_digest_sha256")
	}
	return nil
}

func (o Observation) validateMarker() error {
	bad := func(field string) error { return fmt.Errorf("%w: marker.%s", ErrObservation, field) }
	m := o.Marker
	if !o.Sent || !o.ResponseComplete {
		return nil // validateResult가 빈 칸을 이미 확인했다.
	}
	switch m.Status {
	case MarkerComplete:
		if m.Presence != MarkerPresent && m.Presence != MarkerAbsent {
			return bad("presence")
		}
		// 전체 본문을 검사한 것만 complete다.
		if !o.BodyComplete {
			return bad("complete_without_full_body")
		}
	case MarkerPartial, MarkerUnsupported, MarkerFailed:
		// 검사하지 못한 것을 "표식 없음"(또는 있음)으로 적지 않는다.
		if m.Presence != "" {
			return bad("presence_without_complete")
		}
	default:
		return bad("status")
	}
	if !fieldPathPattern.MatchString(m.Field) {
		return bad("field")
	}
	switch {
	case m.Presence == MarkerPresent:
		switch m.Method {
		case MatchExact, MatchCaseInsensitive, MatchDecodedJSON, MatchDecodedURL, MatchDecodedHTMLNumeric, MatchDecodedHTMLNamed:
		default:
			return bad("method")
		}
	case m.Method != "":
		return bad("method_without_presence")
	}
	return nil
}

// Same은 두 관찰이 같은지다. 시각은 순간으로 비교한다(저널 왕복에서 위치·단조 시계 정보가 빠질 수 있다).
func (o Observation) Same(p Observation) bool {
	a, b := o, p
	a.At, b.At = time.Time{}, time.Time{}
	return a == b && o.At.Equal(p.At)
}
