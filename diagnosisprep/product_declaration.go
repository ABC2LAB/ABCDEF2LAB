package diagnosisprep

import (
	"regexp"
	"time"

	"github.com/Autumn-27/artex/e3contract"
)

// DeclarationInput은 정책 선언 저장(declaration_put)의 입력이다(E③ 확정 경로, docs/contracts/e3-product-confirmation-interface.md §3).
// 선언자·시각·대상·대상 판·형식 판은 화면이 보내지 않고 준비 프로세스가 인증 주체·저장 시각·대상 기록으로 채운다.
// 대상 판 기대값은 ProductRequest.ExpectedRevision에 싣는다.
type DeclarationInput struct {
	Identity e3contract.IdentitySpec      `json:"identity"`
	Types    []e3contract.TypeDeclaration `json:"types"`
	// 확정 단계 계정 역할(계약 §4): 소유(A)·교차(B) 시험 계정 라벨과 두 계정이 같은 권한 등급이라는 운영자 확인.
	OwnerAccountLabel     string `json:"owner_account_label,omitempty"`
	CrossAccountLabel     string `json:"cross_account_label,omitempty"`
	AccountsSamePrivilege bool   `json:"accounts_same_privilege,omitempty"`
}

// 선언 상태다. none은 선언이 없음, active는 지금 대상 판에 묶인 유효 선언, invalid는 대상 판이 바뀌었거나(재승인·철회)
// 승인이 만료돼 무효인 선언이다.
const (
	DeclarationNone    = "none"
	DeclarationActive  = "active"
	DeclarationInvalid = "invalid"
)

// ProductDeclaration은 대상 하나의 정책 선언 조회 결과다. 동결 digest는 조회에 넣지 않는다(실행 시작 때 동결한다).
type ProductDeclaration struct {
	State          string    `json:"state"`
	InvalidReason  string    `json:"invalid_reason,omitempty"`
	TargetRevision uint64    `json:"target_revision,omitempty"`
	DeclaredBy     string    `json:"declared_by,omitempty"`
	DeclaredAt     time.Time `json:"declared_at,omitempty"`
	// Declaration은 state가 none이면 비어 있다. IPC는 null을 받지 않으므로 생략하고, 공개 API가 null로 투영한다.
	Declaration *e3contract.Declaration `json:"declaration,omitempty"`
}

// declarationField는 형식 오류 응답의 칸 이름 모양이다(e3contract.DeclarationFieldError·저장 API가 만드는 이름). 값은 담지 않는다.
var declarationField = regexp.MustCompile(`^[a-z_]+(\[[0-9]{1,3}\])?(\.[a-z_]+(\[[0-9]{1,3}\])?){0,3}$`)

// ValidDeclarationField는 형식 오류 응답의 칸 이름 검사다.
func ValidDeclarationField(s string) bool { return len(s) <= 96 && declarationField.MatchString(s) }

func validProductDeclaration(p ProductDeclaration) bool {
	switch p.State {
	case DeclarationNone:
		return p.InvalidReason == "" && p.TargetRevision == 0 && p.DeclaredBy == "" && p.DeclaredAt.IsZero() && p.Declaration == nil
	case DeclarationActive, DeclarationInvalid:
		if (p.State == DeclarationActive) != (p.InvalidReason == "") {
			return false
		}
		if p.State == DeclarationInvalid && p.InvalidReason != "target_reapproved" && p.InvalidReason != "target_expired" {
			return false
		}
		d := p.Declaration
		return d != nil && d.Validate() == nil && p.TargetRevision > 0 && p.DeclaredBy == d.DeclaredBy && p.DeclaredAt.Equal(d.DeclaredAt)
	}
	return false
}

// ResetRequest는 리셋 확인(reset_confirm)의 입력이다. 운영자가 진술(ProductResetState.Statement)에 동의했다는 뜻이고,
// WritesRef는 운영자가 화면에서 본 쓰기 기록 줄의 고유 참조(ProductResetState.LastWritesRef)다. 저장 시점의 기록과 다르면
// 반영하지 않는다.
type ResetRequest struct {
	StatementConfirmed bool   `json:"statement_confirmed"`
	WritesRef          string `json:"writes_ref"`
}

// ProductResetState는 대상의 확정 단계 쓰기와 리셋 확인 상태다(E③ 결정 §6.1). ResetRequired면 운영자가 리셋 진술을
// 남기기 전까지 다음 회차를 시작하지 않는다. 객체 ID·표식은 담지 않고 개수만 보인다.
type ProductResetState struct {
	ResetRequired     bool      `json:"reset_required"`
	LastWritesJob     string    `json:"last_writes_job,omitempty"`
	LastWritesAt      time.Time `json:"last_writes_at,omitempty"`
	LastWritesObjects int       `json:"last_writes_objects,omitempty"`
	// LastWritesRef는 마지막 쓰기 기록 줄의 고유 참조다. 리셋 동의(ResetRequest.WritesRef)에 그대로 보낸다.
	LastWritesRef string    `json:"last_writes_ref,omitempty"`
	ConfirmedBy   string    `json:"confirmed_by,omitempty"`
	ConfirmedAt   time.Time `json:"confirmed_at,omitempty"`
	Statement     string    `json:"statement"`
}

func validProductResetState(s ProductResetState) bool {
	if !validText(s.Statement, 1024) || s.LastWritesObjects < 0 || s.LastWritesObjects > e3contract.MaxDeclarationTypes {
		return false
	}
	if s.LastWritesJob == "" {
		return !s.ResetRequired && s.LastWritesAt.IsZero() && s.LastWritesObjects == 0 && s.LastWritesRef == "" && s.ConfirmedBy == "" &&
			s.ConfirmedAt.IsZero()
	}
	if !ValidResetWritesRef(s.LastWritesRef) {
		return false
	}
	confirmed := s.ConfirmedBy != ""
	return reference.MatchString(s.LastWritesJob) && !s.LastWritesAt.IsZero() && s.LastWritesObjects > 0 &&
		s.ResetRequired != confirmed && confirmed != s.ConfirmedAt.IsZero() && (!confirmed || reference.MatchString(s.ConfirmedBy))
}

// ValidResetWritesRef는 리셋 확인이 가리키는 쓰기 기록 줄 참조(SHA-256 소문자 16진)의 모양이다.
func ValidResetWritesRef(s string) bool { return writesRefPattern.MatchString(s) }

var writesRefPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ProductPolicySource는 회차 하나의 E③ 정책 동결본(runs/<job>/e3-declaration.json) 바이트의 SHA-256이다(판정 상세 조회
// OD06). 동결본 원문·선언 내용은 담지 않는다. 동결본이 없으면 Present가 false이고 SHA256은 비어 있다.
// OwnerAccountLabel·CrossAccountLabel은 동결본이 정한 소유(A)·교차(B) 시험 계정 라벨이다(제품 판정 목록 결정 2). C14 등록
// 라벨이라 자격·세션이 아니다. 동결본에서만 읽고 현재 등록·현재 선언으로 대신하지 않으며, 동결본이 없거나 라벨을 정하지
// 않았으면 둘 다 비어 있다. Present가 true면 Types는 늘 1개 이상이다(요약을 만들 수 없는 동결본은 읽지 못한 것으로 다룬다).
type ProductPolicySource struct {
	Present           bool   `json:"present"`
	SHA256            string `json:"sha256,omitempty"`
	OwnerAccountLabel string `json:"owner_account_label,omitempty"`
	CrossAccountLabel string `json:"cross_account_label,omitempty"`
	// Types는 동결본 types[]의 요약이다(제품 접근통제 지도 §1, 동결본 순서 = type 오름차순). 종류 이름·공유 여부·확정 가능
	// 여부만이고 경로·본문 틀·표식 칸·ID 칸은 담지 않는다. 동결본에서만 읽고 현재 선언으로 대신하지 않는다.
	Types []ProductDeclaredType `json:"types,omitempty"`
	// Basis는 동결본의 출처다. 빈 값은 운영자 정책 선언(이전 호환)이고 PolicyBasisReviewSpec은 검토 명세로 만든 계획 선언이다(계약
	// selected-access-review §4-3, product-access-map §2.1). 검토 명세 동결본의 소유자 전용 종류는 표식 생성 없이 읽기 기반
	// 비교(R1)로 시험하므로 Confirmable이 참이다.
	Basis string `json:"basis,omitempty"`
}

// PolicyBasisReviewSpec은 검토 명세(후보·근거에 묶인 모델 제안 대조 결과·운영자 진술)로 만든 계획 선언 동결본의 출처 값이다.
const PolicyBasisReviewSpec = "review_spec"

// ProductDeclaredType은 동결본 자원 종류 하나의 요약이다. Confirmable은 e3contract.TypeDeclaration.Confirmable() 결과이고,
// 유효한 동결본에서는 Sharing이 owner_only인 것과 같다. 둘을 다 싣는 것은 받는 쪽이 sharing을 따로 해석하지 않게 하려는
// 것이고, 어긋난 값은 모양 검사가 거부한다.
type ProductDeclaredType struct {
	Type        string `json:"type"`
	Sharing     string `json:"sharing"`
	Confirmable bool   `json:"confirmable"`
}

var (
	policySourceDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)
	// declaredTypeName은 e3contract의 자원 종류 이름 모양과 같다(그쪽 정규식은 내보내지 않는다).
	declaredTypeName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
)

func validProductPolicySource(p ProductPolicySource) bool {
	if !p.Present {
		return p.SHA256 == "" && p.OwnerAccountLabel == "" && p.CrossAccountLabel == "" && len(p.Types) == 0 && p.Basis == ""
	}
	if p.Basis != "" && p.Basis != PolicyBasisReviewSpec {
		return false
	}
	if (p.OwnerAccountLabel == "") != (p.CrossAccountLabel == "") || p.OwnerAccountLabel != "" &&
		(!ValidAccountLabel(p.OwnerAccountLabel) || !ValidAccountLabel(p.CrossAccountLabel) || p.OwnerAccountLabel == p.CrossAccountLabel) {
		return false
	}
	return policySourceDigest.MatchString(p.SHA256) && validDeclaredTypes(p.Types)
}

// validDeclaredTypes는 동결본 종류 요약의 모양이다. 받는 쪽(지도 투영)이 Confirmable로 적용불가(공유 선언)를 칠하므로
// confirmable ⇔ owner_only를 두 방향 다 요구한다. 한 방향만 보면 소유자 전용 종류가 공유 선언으로 보일 수 있다.
func validDeclaredTypes(types []ProductDeclaredType) bool {
	if len(types) == 0 || len(types) > e3contract.MaxDeclarationTypes {
		return false
	}
	for i, t := range types {
		if !declaredTypeName.MatchString(t.Type) || i > 0 && types[i-1].Type >= t.Type {
			return false
		}
		switch e3contract.Sharing(t.Sharing) {
		case e3contract.SharingOwnerOnly:
			if !t.Confirmable {
				return false
			}
		case e3contract.SharingShared:
			if t.Confirmable {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// ProductConfirmationState는 회차 하나의 E③ 확정 단계 결과 파일(runs/<job>/e3-confirmation.json)의 상태·사유만이다(제품
// 판정 목록 결정 3). 판정·쓰기 기록·결속은 담지 않는다. 파일이 없으면 Present가 false다(확정 단계를 시작하지 않았거나 기록
// 전). 파일이 있는데 읽지 못하거나 형식이 틀리면 Status가 unreadable이다. 화면은 빈 판정 목록의 이유를 이 값으로만 말하고
// 추정하지 않는다.
type ProductConfirmationState struct {
	Present bool   `json:"present"`
	Status  string `json:"status,omitempty"`
	Reason  string `json:"reason,omitempty"`
	// Skipped는 확정 결과 파일의 건너뛴 종류 그대로다(종류·사유 코드, 제품 접근통제 지도 §1). 결과에 없으면 비운다.
	Skipped []ProductSkippedType `json:"skipped,omitempty"`
}

// ProductSkippedType은 확정 단계가 시험하지 않고 건너뛴 자원 종류와 사유 코드다(e3contract.SkippedType).
type ProductSkippedType struct {
	ResourceType string `json:"resource_type"`
	Reason       string `json:"reason"`
}

// ConfirmationUnreadable은 확정 단계 결과 파일이 있는데 읽지 못했다는 상태다(e3contract 상태 값과 겹치지 않는다).
const ConfirmationUnreadable = "unreadable"

var confirmationStatuses = map[string]bool{"disabled": true, "start_refused": true, "completed": true, "interrupted": true,
	"confirmation_integrity_failed": true, ConfirmationUnreadable: true}

var confirmationReason = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// ValidProductPolicySourceValue는 policy_source 응답 값의 모양 검사다(준비 서비스가 보내기 전에 쓴다).
func ValidProductPolicySourceValue(p ProductPolicySource) bool { return validProductPolicySource(p) }

// ValidProductConfirmationState는 확정 단계 상태 값의 모양 검사다(준비 서비스가 보내기 전에 쓴다).
func ValidProductConfirmationState(c ProductConfirmationState) bool {
	return validProductConfirmationState(c)
}

func validProductConfirmationState(c ProductConfirmationState) bool {
	if !c.Present {
		return c.Status == "" && c.Reason == "" && len(c.Skipped) == 0
	}
	if c.Status == ConfirmationUnreadable {
		return c.Reason == "" && len(c.Skipped) == 0
	}
	return confirmationStatuses[c.Status] && (c.Reason == "" || confirmationReason.MatchString(c.Reason)) && validSkippedTypes(c.Skipped)
}

func validSkippedTypes(skipped []ProductSkippedType) bool {
	if len(skipped) > e3contract.MaxDeclarationTypes {
		return false
	}
	seen := make(map[string]bool, len(skipped))
	for _, s := range skipped {
		if !declaredTypeName.MatchString(s.ResourceType) || seen[s.ResourceType] || !confirmationReason.MatchString(s.Reason) {
			return false
		}
		seen[s.ResourceType] = true
	}
	return true
}
