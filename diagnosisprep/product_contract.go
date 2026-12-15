package diagnosisprep

import (
	"github.com/Autumn-27/artex/e3contract"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/internal/pathscope"
	"github.com/Autumn-27/artex/learnedlogin"
)

// MaxTargetRequests는 대상 하나·회차 하나에 승인할 수 있는 E② 요청 수의 코드 상한이다. 설치 정책(target_policy.max_requests)·
// 대상 등록(requests)·워크플로 프로파일이 같은 값을 쓴다. 기본값이 아니라 설치 조직이 고를 수 있는 최대치다(C32). 100이던
// 상한을 2026-11-14에 올렸다: 느린 모델·넓은 대상에서 진단이 승인 요청 수에 먼저 막혀 성능을 깎았다.
const MaxTargetRequests = 1000

// MaxTargetApprovalHours is shared by HTTP/IPC validation and the registry.
// It is an upper bound; the Workbench default remains four hours.
const MaxTargetApprovalHours = 720

// ProductControl is private IPC, never an execution grant or a public v2 command.
// Only the installed product wrapper implements it; generic coordinators reject it.
const ProductControl Command = "product_control"

var candidateControlDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

type ProductRequest struct {
	JobID            string              `json:"job_id,omitempty"`
	CommandKey       string              `json:"command_key,omitempty"`
	ExpectedRevision uint64              `json:"expected_revision,omitempty"`
	SelectedIDs      []string            `json:"selected_ids,omitempty"`
	TargetURL        string              `json:"target_url,omitempty"`
	Operation        string              `json:"operation"`
	TargetID         string              `json:"target_id,omitempty"`
	ProfileID        string              `json:"profile_id,omitempty"`
	Registration     *TargetRegistration `json:"registration,omitempty"`
	// Account는 대상 계정 조작(account_*)의 입력이다(C14 결정 1·2, docs/account-login-decision.md).
	Account *AccountRequest `json:"account,omitempty"`
	// Login은 대상 로그인 방식 설정(target_login_set)이다(C14 결정 3). 자격 값은 없다.
	Login *TargetLogin `json:"login,omitempty"`
	// Credential은 계정 자격(account_credential_set)이다. 준비 프로세스가 보호 파일에 쓰고 저널에는 참조·해시만 남긴다.
	// 응답·로그·모델 입력에는 나가지 않는다.
	Credential *AccountCredential `json:"credential,omitempty"`
	// Declaration은 정책 선언 저장(declaration_put)의 입력이다. 대상 판 기대값은 ExpectedRevision이다.
	Declaration *DeclarationInput `json:"declaration,omitempty"`
	// Reset은 리셋 확인(reset_confirm)의 입력이다.
	Reset *ResetRequest `json:"reset,omitempty"`
	// ExternalConsent는 외부 전송 동의 기록(external_consent_record)의 입력이다. 동의는 설치 단위로 한 번이다.
	ExternalConsent *ExternalConsentRequest `json:"external_consent,omitempty"`
	// AccountRef는 선택 후보 인증 준비 조회(target_login_candidate)의 원본 관찰 계정 참조(라벨·자격 판의 비밀 없는
	// digest)다. 다른 조작에서는 비어 있다.
	AccountRef string `json:"account_ref,omitempty"`
	// Events는 흐름 사건 이력 조회(workflow_events)의 쪽 조건이다. 비면 가장 최근 쪽이다.
	Events *diagnosisflow.EventQuery `json:"events,omitempty"`
}

// 선택 후보 인증 준비 원천(target_login_candidate 응답 source).
const (
	CandidateLoginLearned    = "learned"
	CandidateLoginConfigured = "configured"
	CandidateLoginNone       = "none"
)

// ProductCandidateLogin은 선택 후보 검증이 원본 계정으로 다시 로그인할 방법이다(docs/contracts/selected-candidate-learned-login.md).
// 값(아이디·비밀번호·세션·CSRF)은 없다. learned는 출처를 확인한 학습 방법과 그 수준, configured는 로그인 설정(9칸, 학습 방법이
// 없을 때만), none은 쓸 방법이 없거나 학습 방법을 믿을 수 없다는 고정 사유다.
// learned는 verified 방법뿐이고(2026-11-27 팀 결정) VerifiedRef는 그 검증 사건(E③ login_method_verified 줄)의 비밀 없는 참조다.
type ProductCandidateLogin struct {
	Source      string               `json:"source"`
	Reason      string               `json:"reason,omitempty"`
	Trust       string               `json:"trust,omitempty"`
	VerifiedRef string               `json:"verified_ref,omitempty"`
	Method      *learnedlogin.Method `json:"method,omitempty"`
	Login       *TargetLogin         `json:"login,omitempty"`
}

var candidateLoginReason = regexp.MustCompile(`^[a-z][a-z0-9_]{2,63}$`)

func validProductCandidateLogin(c ProductCandidateLogin) bool {
	switch c.Source {
	case CandidateLoginLearned:
		return c.Reason == "" && c.Login == nil && c.Method != nil && c.Method.Validate() == "" && c.Trust == "verified" &&
			candidateControlDigest.MatchString(c.VerifiedRef)
	case CandidateLoginConfigured:
		return c.Reason == "" && c.Trust == "" && c.VerifiedRef == "" && c.Method == nil && c.Login != nil && ValidTargetLogin(*c.Login)
	case CandidateLoginNone:
		return candidateLoginReason.MatchString(c.Reason) && c.Trust == "" && c.VerifiedRef == "" && c.Method == nil && c.Login == nil
	}
	return false
}

// ExternalConsentRequest는 관리자가 화면의 외부 전송 동의 문장에 동의했다는 진술이다(설치 입력으로 동의하지 않은 기존
// 설치가 한 번 남긴다). 문장 자체는 서버 상수이고 기록에는 그 SHA-256만 남는다.
type ExternalConsentRequest struct {
	StatementConfirmed bool `json:"statement_confirmed"`
	// StatementSHA256은 관리자가 화면에서 본 문장의 SHA-256(소문자 16진수)이다. 지금 문장과 다르면 동의를 남기지 않는다.
	StatementSHA256 string `json:"statement_sha256"`
}

// ProductExternalConsent는 이 설치의 외부 전송 동의 상태다(사용자 결정 2026-11-26: 외부 전송 동의는 설치 때 한 번).
//   - Required: 이 설치에 외부 모델(OpenRouter)이 있어 동의가 필요한지. 거짓이면 나머지는 비어 있다.
//   - Statement: 동의할 문장(지금 서버 상수). 화면은 이 문장을 그대로 보인다.
//   - Consented·Source·ConsentedBy·ConsentedAt: 지금 문장에 대한 동의 기록. Source는 install(설치 입력)·admin(관리자 화면).
//     문장이 바뀌면 옛 동의는 지금 문장의 동의가 아니므로 Consented는 거짓이다.
type ProductExternalConsent struct {
	Required    bool       `json:"required"`
	Statement   string     `json:"statement,omitempty"`
	Consented   bool       `json:"consented"`
	Source      string     `json:"source,omitempty"`
	ConsentedBy string     `json:"consented_by,omitempty"`
	ConsentedAt *time.Time `json:"consented_at,omitempty"`
}

func validProductExternalConsent(c ProductExternalConsent) bool {
	if !c.Required {
		return c == (ProductExternalConsent{})
	}
	if !validText(c.Statement, 2048) || c.Statement == "" {
		return false
	}
	if !c.Consented {
		return c.Source == "" && c.ConsentedBy == "" && c.ConsentedAt == nil
	}
	return (c.Source == "install" || c.Source == "admin") && reference.MatchString(c.ConsentedBy) && c.ConsentedAt != nil && !c.ConsentedAt.IsZero()
}

// TargetLogin은 대상 앱의 로그인 방식이다. 앱의 경로·필드 이름은 코드가 아니라 이 설정으로만 받는다(하드코딩 금지).
// 경로는 승인된 경로 접두 안이어야 한다. 세션 위치는 Set-Cookie 이름 목록(Cookies) 또는 JSON 응답 필드 경로(JSONField)와
// 그 값을 실을 요청 헤더(Header·Prefix) 중 하나다.
type TargetLogin struct {
	Method        string   `json:"method"`
	Path          string   `json:"path"`
	Format        string   `json:"format"`
	UsernameField string   `json:"username_field"`
	PasswordField string   `json:"password_field"`
	Cookies       []string `json:"cookies,omitempty"`
	JSONField     string   `json:"json_field,omitempty"`
	Header        string   `json:"header,omitempty"`
	Prefix        string   `json:"prefix,omitempty"`
}

// AccountCredential은 계정 하나의 로그인 자격이다.
type AccountCredential struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

var (
	loginField  = regexp.MustCompile(`^[A-Za-z0-9_.\-\[\]]{1,64}$`)
	cookieName  = regexp.MustCompile("^[A-Za-z0-9!#$%&'*+.^_`|~-]{1,64}$")
	headerName  = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
	jsonSegment = regexp.MustCompile(`^[A-Za-z0-9_\-]{1,64}$`)
)

// ValidTargetLogin은 로그인 방식의 형식 검사다. 경로가 승인 경로 접두 안인지는 대상 기록을 가진 쪽이 따로 본다.
func ValidTargetLogin(l TargetLogin) bool {
	if l.Method != "POST" || (l.Format != "form" && l.Format != "json") || !loginField.MatchString(l.UsernameField) || !loginField.MatchString(l.PasswordField) ||
		l.UsernameField == l.PasswordField || len(l.Path) < 1 || len(l.Path) > 512 || !strings.HasPrefix(l.Path, "/") || strings.HasPrefix(l.Path, "//") || strings.ContainsAny(l.Path, "?#%;\\ ") {
		return false
	}
	cookies := len(l.Cookies) > 0
	field := l.JSONField != "" || l.Header != "" || l.Prefix != ""
	if cookies == field {
		return false
	}
	if cookies {
		if len(l.Cookies) > 8 {
			return false
		}
		seen := map[string]bool{}
		for _, c := range l.Cookies {
			if !cookieName.MatchString(c) || seen[c] {
				return false
			}
			seen[c] = true
		}
		return true
	}
	segments := strings.Split(l.JSONField, ".")
	// 접두는 선택이다(값만 싣는 헤더도 있다). 있으면 제어 문자 없는 32바이트 이하다.
	if len(segments) > 8 || !headerName.MatchString(l.Header) || l.Prefix != "" && !validText(l.Prefix, 32) {
		return false
	}
	switch strings.ToLower(l.Header) {
	case "host", "cookie", "content-length", "transfer-encoding", "connection", "proxy-authorization":
		return false
	}
	for _, s := range segments {
		if !jsonSegment.MatchString(s) {
			return false
		}
	}
	return true
}

// ValidAccountCredential은 새 자격 값의 길이·제어 문자와 사용자명 앞뒤 공백을 검사한다.
func ValidAccountCredential(c AccountCredential) bool {
	return len(c.Username) >= 1 && len(c.Username) <= 256 && strings.TrimSpace(c.Username) == c.Username &&
		len(c.Password) >= 1 && len(c.Password) <= 512 &&
		!strings.ContainsAny(c.Username, "\x00\r\n") && !strings.ContainsAny(c.Password, "\x00\r\n")
}

// AccountRequest는 대상에 붙인 계정 하나를 가리킨다. Label은 화면·감사용 이름이고 사용자명 원문이 아니다.
// Role은 역할 진술(account_role_set)에서만 쓴다.
type AccountRequest struct {
	Label string `json:"label"`
	Role  string `json:"role,omitempty"`
}

// 계정 역할은 운영자가 그 계정의 대상 서비스 권한 수준을 진술한 값이다(docs/contracts/multi-account-authorization.md §2).
// 프로그램은 라벨·아이디·화면 이름으로 역할을 추론하지 않는다. 같은 대상에서 member로 진술한 계정들은 운영자가 같은 권한
// 수준의 일반 사용자라고 확인한 것이고, admin은 대상 서비스의 관리자(상위 권한)다. JinDo 제품 관리자 계정과는 상관없고,
// 역할은 승인 범위·메서드·요청 승인 같은 전송 권한을 늘리지 않는다. 진술이 없으면 역할을 모르는 것이고, 그 계정이 낀
// 권한 비교는 미검증으로 남는다.
const (
	AccountRoleMember = "member"
	AccountRoleAdmin  = "admin"
)

// ValidAccountRole은 진술할 수 있는 역할 값인지다(빈 값은 진술 없음이라 받지 않는다).
func ValidAccountRole(role string) bool { return role == AccountRoleMember || role == AccountRoleAdmin }

// ProductAccount는 대상에 등록된 계정 하나다. 프로그램은 계정을 시험·실계정으로 분류하지 않는다(사용자 결정 2026-11-26,
// CLAUDE.md 절대규칙 2: 시험 계정만 등록하라는 공지는 사용자 책임). 예전 분류 칸(classification·reason·classified_by·
// classified_at·marked_revision)은 싣지 않는다.
type ProductAccount struct {
	Label        string    `json:"label"`
	RegisteredBy string    `json:"registered_by"`
	RegisteredAt time.Time `json:"registered_at"`
	// CredentialConfigured는 보호 파일에 자격이 있다는 뜻이다. 값·해시는 내보내지 않는다.
	CredentialConfigured bool `json:"credential_configured,omitempty"`
	// CredentialUsedByInspection은 그 자격이 이미 점검(최초 회차)에 쓰였다는 것이다. 그 점검의 재현 · 검증은 이 자격을 그대로
	// 쓰고, 같은 대상에 새 점검을 만들 때 서버가 지운다(사용자 결정 2026-12-15). 새 점검 화면은 이 자격을 저장된 것으로 세지 않는다.
	CredentialUsedByInspection bool `json:"credential_used_by_inspection,omitempty"`
	// LoginMethodMissing은 자격이 등록돼 있지만 대상의 로그인 방식이 설정되지 않은 경우였다. 9칸-1부터 서버는 내지 않는다(자격이
	// 있으면 로그인 방식 없이도 결속한다). 칸은 9칸-2에서 걷는다.
	LoginMethodMissing bool `json:"login_method_missing,omitempty"`
	// LoginMethod는 모델이 배운 로그인 방법 상태다(docs/contracts/model-login-attempts.md §6-1-3). 목록·변경 응답에 늘 싣는다.
	LoginMethod *ProductLoginMethod `json:"login_method,omitempty"`
	// Role은 운영자가 진술한 대상 서비스 역할(member·admin)이다. 진술이 없으면 칸이 없다. RoleStatedBy·RoleStatedAt은 그
	// 진술의 주체·시각이다(진술 출처는 늘 운영자다. 모델 추정은 여기에 들어오지 않는다).
	Role         string     `json:"role,omitempty"`
	RoleStatedBy string     `json:"role_stated_by,omitempty"`
	RoleStatedAt *time.Time `json:"role_stated_at,omitempty"`
	// RoleReconfirmRequired는 역할을 진술한 뒤 자격이 바뀌거나 철회되어 그 진술을 지금 자격의 신원에 넘기지 않았다는 것이다
	// (계약 §2-1). 이때 Role은 비어 있고 PreviousRole이 무효가 된 진술 값이다(다시 물을 때 보여 주는 용도). 재진술·철회 전까지
	// 이 계정이 낀 권한 비교는 확정하지 않는다.
	RoleReconfirmRequired bool   `json:"role_reconfirm_required,omitempty"`
	PreviousRole          string `json:"previous_role,omitempty"`
	// VerificationOnly는 운영자가 이 계정을 검증 전용으로 진술했다는 것이다(docs/contracts/multi-account-authorization.md §2-2).
	// 검증 전용 계정은 모델이 자격을 받는 실행(최초 회차의 탐색·진단, 선택 후보 모델 검증)에 결속하지 않고, 모델 없는 프로그램
	// 실행(접근통제 후속 검토·이행점검)에만 결속한다. 진술이 없으면 칸이 없다. VerificationOnlyStatedBy·VerificationOnlyStatedAt은
	// 그 진술의 주체·시각이다.
	VerificationOnly         bool       `json:"verification_only,omitempty"`
	VerificationOnlyStatedBy string     `json:"verification_only_stated_by,omitempty"`
	VerificationOnlyStatedAt *time.Time `json:"verification_only_stated_at,omitempty"`
}

// ProductLoginMethod는 계정의 배운 로그인 방법 상태다(계약 §6-1-3). 아이디·비밀번호·세션 값은 없다.
type ProductLoginMethod struct {
	// State는 none(쓸 수 있는 방법 없음)·learned(배움)·verified(검증됨)다.
	State string `json:"state"`
	// ClearedReason은 state none이고 예전 방법이 무효가 됐을 때만: target_reapproved·credential_changed.
	ClearedReason string                     `json:"cleared_reason,omitempty"`
	Learned       *ProductLoginMethodLearned `json:"learned,omitempty"`
	Verified      *ProductLoginMethodProof   `json:"verified,omitempty"`
	Method        *ProductLoginMethodObject  `json:"method,omitempty"`
}

// ProductLoginMethodLearned는 방법을 배운 근거다. Evidence는 observed_contrast·probe_contrast다.
type ProductLoginMethodLearned struct {
	At         time.Time `json:"at"`
	RunRef     string    `json:"run_ref"`
	Stage      string    `json:"stage"`
	AttemptRef string    `json:"attempt_ref"`
	Evidence   string    `json:"evidence"`
}

// ProductLoginMethodProof는 검증 근거다. Evidence는 e3_relogin이다.
type ProductLoginMethodProof struct {
	At         time.Time `json:"at"`
	RunRef     string    `json:"run_ref"`
	AttemptRef string    `json:"attempt_ref"`
	Evidence   string    `json:"evidence"`
}

// ProductLoginMethodObject는 값 없는 방법 객체다(계약 §6-1-2 칸 이름 그대로).
type ProductLoginMethodObject struct {
	HTTPMethod         string   `json:"http_method"`
	Path               string   `json:"path"`
	Format             string   `json:"format"`
	IdentifierField    string   `json:"identifier_field"`
	PasswordField      string   `json:"password_field"`
	OtherFields        []string `json:"other_fields"`
	FieldsFromResponse []string `json:"fields_from_response"`
	SessionSource      string   `json:"session_source"`
	SessionNames       []string `json:"session_names"`
	SessionSentAs      string   `json:"session_sent_as"`
}

// 대상 계정 상한·라벨 형식이다. 라벨은 소문자·숫자·밑줄·하이픈만 받아 사용자명·이메일 원문을 넣지 못하게 한다.
const MaxTargetAccounts = 16

var accountLabel = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// ValidAccountLabel은 계정 라벨 형식 검사다.
func ValidAccountLabel(s string) bool { return accountLabel.MatchString(s) }

type TargetRegistration struct {
	ReversibleWrites bool     `json:"reversible_writes,omitempty"`
	URL              string   `json:"url"`
	PathPrefixes     []string `json:"path_prefixes"`
	Methods          []string `json:"methods"`
	ReadonlyBasis    string   `json:"readonly_basis"`
	Requests         int64    `json:"requests"`
	ValidHours       int64    `json:"valid_hours"`
}
type ProductTarget struct {
	ID             string    `json:"id"`
	Origin         string    `json:"origin"`
	State          string    `json:"state"`
	Revision       uint64    `json:"revision"`
	PathPrefixes   []string  `json:"path_prefixes,omitempty"`
	Methods        []string  `json:"methods,omitempty"`
	Requests       int64     `json:"requests"`
	ChallengeName  string    `json:"challenge_name,omitempty"`
	ChallengeValue string    `json:"challenge_value,omitempty"`
	Addresses      []string  `json:"addresses,omitempty"`
	Port           int       `json:"port"`
	TLSSPKISHA256  string    `json:"tls_spki_sha256,omitempty"`
	ApprovedAt     time.Time `json:"approved_at,omitempty"`
	ExpiresAt      time.Time `json:"expires_at,omitempty"`
	Reason         string    `json:"reason,omitempty"`
}
type ProductCredential struct {
	ProfileID  string `json:"profile_id"`
	Model      string `json:"model"`
	Configured bool   `json:"configured"`
}
type ProductResponse struct {
	Workflow *diagnosisflow.Snapshot `json:"workflow,omitempty"`
	// WorkflowEvents는 workflow_events의 결과(흐름 사건 이력 한 쪽)다.
	WorkflowEvents *diagnosisflow.EventPage `json:"workflow_events,omitempty"`
	Targets        []ProductTarget          `json:"targets,omitempty"`
	Target         *ProductTarget           `json:"target,omitempty"`
	Credential     *ProductCredential       `json:"credential,omitempty"`
	Accounts       []ProductAccount         `json:"accounts,omitempty"`
	Account        *ProductAccount          `json:"account,omitempty"`
	Login          *TargetLogin             `json:"login,omitempty"`
	// ExternalConsent는 external_consent·external_consent_record의 결과다(설치 단위 외부 전송 동의).
	ExternalConsent *ProductExternalConsent `json:"external_consent,omitempty"`
	Reason          string                  `json:"reason,omitempty"`
	// Declaration은 declaration·declaration_put의 결과다.
	Declaration *ProductDeclaration `json:"declaration,omitempty"`
	// Reset은 reset_confirmation·reset_confirm의 결과다.
	Reset *ProductResetState `json:"reset,omitempty"`
	// Field는 Reason이 invalid_declaration일 때 실패한 칸 이름이다(값 없음).
	Field string `json:"field,omitempty"`
	// PolicySource는 policy_source의 결과다(동결본 digest와 동결본의 계정 라벨 둘).
	PolicySource *ProductPolicySource `json:"policy_source,omitempty"`
	// Confirmation은 policy_source의 결과로 같이 주는 확정 단계 결과 상태다(제품 판정 목록 결정 3).
	Confirmation *ProductConfirmationState `json:"confirmation,omitempty"`
	// CandidateLogin은 target_login_candidate의 결과다.
	CandidateLogin *ProductCandidateLogin `json:"candidate_login,omitempty"`
	// FollowupSources는 준비 서비스가 runtime 역할의 보고서 정본에서 읽은
	// 정상 종료 상태와 유효한 제품 E③ 확정 항목 ID(원래 회차 판정·후속 검토가 확정한 후보)만 담는다. 실행 권한은 아니다.
	FollowupSources *ProductFollowupSources `json:"followup_sources,omitempty"`
}

type ProductFollowupSources struct {
	TaskID           string   `json:"task_id"`
	RunCompleted     bool     `json:"run_completed"`
	ConfirmedEntries []string `json:"confirmed_entries"`
}

// MaxProductFollowupCandidateEntries는 이행점검 원본 목록에 싣는 후속 검토 확정 후보 항목(candidate-N)의 상한이다. 원래 회차
// 제품 판정(product-verdict-N)은 선언 종류 수(e3contract.MaxDeclarationTypes)를 따로 넘지 않는다. 둘을 합쳐도 IPC 한 프레임 안이다.
const MaxProductFollowupCandidateEntries = 256

// ValidProductFollowupSources는 원본 목록 모양이다: 원래 회차 제품 판정 항목과, 사용자가 고른 후속 검토가 확정한 원본 후보 항목.
func ValidProductFollowupSources(s ProductFollowupSources) bool {
	id, err := strconv.ParseInt(s.TaskID, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != s.TaskID || !s.RunCompleted && len(s.ConfirmedEntries) != 0 {
		return false
	}
	seen := make(map[string]bool, len(s.ConfirmedEntries))
	products, candidates := 0, 0
	for _, entry := range s.ConfirmedEntries {
		value, product := strings.CutPrefix(entry, "product-verdict-")
		if !product {
			var ok bool
			if value, ok = strings.CutPrefix(entry, "candidate-"); !ok {
				return false
			}
		}
		n, err := strconv.ParseInt(value, 10, 64)
		if err != nil || n <= 0 || strconv.FormatInt(n, 10) != value || seen[entry] {
			return false
		}
		if product {
			products++
		} else {
			candidates++
		}
		seen[entry] = true
	}
	return products <= e3contract.MaxDeclarationTypes && candidates <= MaxProductFollowupCandidateEntries
}

func validProductAccount(a ProductAccount) bool {
	// 역할 진술은 값·주체·시각이 함께 있거나 함께 없다.
	roleStated := a.Role != "" || a.RoleStatedBy != "" || a.RoleStatedAt != nil
	if roleStated && (!ValidAccountRole(a.Role) || !reference.MatchString(a.RoleStatedBy) || a.RoleStatedAt == nil || a.RoleStatedAt.IsZero()) {
		return false
	}
	// 재확인 필요는 진술이 없고 무효가 된 진술 값이 있을 때뿐이다.
	if a.RoleReconfirmRequired != (a.PreviousRole != "") || a.RoleReconfirmRequired && (roleStated || !ValidAccountRole(a.PreviousRole)) {
		return false
	}
	// 검증 전용 진술도 표시·주체·시각이 함께 있거나 함께 없다.
	if a.VerificationOnly != (a.VerificationOnlyStatedBy != "") || a.VerificationOnly != (a.VerificationOnlyStatedAt != nil) ||
		a.VerificationOnly && (!reference.MatchString(a.VerificationOnlyStatedBy) || a.VerificationOnlyStatedAt.IsZero()) {
		return false
	}
	return ValidAccountLabel(a.Label) && reference.MatchString(a.RegisteredBy) && !a.RegisteredAt.IsZero() && (!a.LoginMethodMissing || a.CredentialConfigured) &&
		(!a.CredentialUsedByInspection || a.CredentialConfigured)
}

func validProductRequest(r *ProductRequest) bool {
	if r == nil {
		return false
	}
	if r.Operation != "resolve" && r.TargetURL != "" {
		return false
	}
	if (r.Operation == "target_login_candidate") != (r.AccountRef != "") || r.AccountRef != "" && !candidateControlDigest.MatchString(r.AccountRef) {
		return false
	}
	if r.Operation != "workflow_events" && r.Events != nil {
		return false
	}
	// 외부 전송 동의는 설치 단위라 대상·작업·모델 칸이 없다.
	if strings.HasPrefix(r.Operation, "external_consent") {
		if r.JobID != "" || r.CommandKey != "" || r.ExpectedRevision != 0 || len(r.SelectedIDs) > 0 || r.TargetURL != "" || r.TargetID != "" || r.ProfileID != "" ||
			r.Registration != nil || r.Account != nil || r.Login != nil || r.Credential != nil || r.Declaration != nil || r.Reset != nil {
			return false
		}
		switch r.Operation {
		case "external_consent":
			return r.ExternalConsent == nil
		case "external_consent_record":
			return r.ExternalConsent != nil && r.ExternalConsent.StatementConfirmed && digestPattern.MatchString(r.ExternalConsent.StatementSHA256)
		}
		return false
	}
	if r.ExternalConsent != nil {
		return false
	}
	if r.Operation == "candidate_execute" || r.Operation == "candidate_cancel" || r.Operation == "candidate_analyze" || r.Operation == "candidate_analysis_cancel" || r.Operation == "candidate_llm_execute" || r.Operation == "candidate_llm_cancel" || r.Operation == "candidate_stored_cancel" ||
		r.Operation == "candidate_session_step" || r.Operation == "candidate_session_execute" || r.Operation == "candidate_session_cancel" ||
		r.Operation == "access_review_schedule" || r.Operation == "access_review_cancel" || r.Operation == "followup_execute" || r.Operation == "followup_cancel" {
		id, err := strconv.ParseInt(r.JobID, 10, 64)
		return err == nil && id > 0 && strconv.FormatInt(id, 10) == r.JobID && candidateControlDigest.MatchString(r.CommandKey) &&
			r.TargetID == "" && r.ProfileID == "" && r.Registration == nil && r.ExpectedRevision == 0 && len(r.SelectedIDs) == 0 &&
			r.Account == nil && r.Login == nil && r.Credential == nil && r.Declaration == nil && r.Reset == nil
	}
	if r.Operation == "followup_plan" {
		id, err := strconv.ParseInt(r.JobID, 10, 64)
		return err == nil && id > 0 && strconv.FormatInt(id, 10) == r.JobID &&
			r.CommandKey == "" && r.TargetID == "" && r.ProfileID == "" && r.Registration == nil &&
			r.ExpectedRevision == 0 && len(r.SelectedIDs) == 0 && r.Account == nil && r.Login == nil &&
			r.Credential == nil && r.Declaration == nil && r.Reset == nil
	}
	if strings.HasPrefix(r.Operation, "reset_confirm") {
		if !reference.MatchString(r.TargetID) || r.ProfileID != "" || r.Registration != nil || r.TargetURL != "" || r.JobID != "" || r.CommandKey != "" || r.ExpectedRevision != 0 || len(r.SelectedIDs) > 0 || r.Account != nil || r.Login != nil || r.Credential != nil || r.Declaration != nil {
			return false
		}
		switch r.Operation {
		case "reset_confirmation":
			return r.Reset == nil
		case "reset_confirm":
			return r.Reset != nil && r.Reset.StatementConfirmed && ValidResetWritesRef(r.Reset.WritesRef)
		}
		return false
	}
	if r.Reset != nil {
		return false
	}
	if strings.HasPrefix(r.Operation, "declaration") {
		if !reference.MatchString(r.TargetID) || r.ProfileID != "" || r.Registration != nil || r.TargetURL != "" || r.JobID != "" || r.CommandKey != "" || len(r.SelectedIDs) > 0 || r.Account != nil || r.Login != nil || r.Credential != nil {
			return false
		}
		switch r.Operation {
		case "declaration":
			return r.Declaration == nil && r.ExpectedRevision == 0
		case "declaration_put":
			return r.Declaration != nil && r.ExpectedRevision > 0 && len(r.Declaration.Types) <= e3contract.MaxDeclarationTypes
		}
		return false
	}
	if r.Declaration != nil {
		return false
	}
	if strings.HasPrefix(r.Operation, "account") {
		if !reference.MatchString(r.TargetID) || r.ProfileID != "" || r.Registration != nil || r.TargetURL != "" || r.JobID != "" || r.CommandKey != "" || r.ExpectedRevision != 0 || len(r.SelectedIDs) > 0 {
			return false
		}
		switch r.Operation {
		case "accounts":
			return r.Account == nil && r.Login == nil && r.Credential == nil
		case "account_register":
			return r.Account != nil && ValidAccountLabel(r.Account.Label) && r.Account.Role == "" && r.Login == nil && r.Credential == nil
		case "account_credential_set":
			return r.Account != nil && ValidAccountLabel(r.Account.Label) && r.Account.Role == "" && r.Login == nil && r.Credential != nil && ValidAccountCredential(*r.Credential)
		case "account_credential_clear":
			return r.Account != nil && ValidAccountLabel(r.Account.Label) && r.Account.Role == "" && r.Login == nil && r.Credential == nil
		case "account_role_set":
			return r.Account != nil && ValidAccountLabel(r.Account.Label) && ValidAccountRole(r.Account.Role) && r.Login == nil && r.Credential == nil
		case "account_role_clear", "account_verification_only_set", "account_verification_only_clear":
			return r.Account != nil && ValidAccountLabel(r.Account.Label) && r.Account.Role == "" && r.Login == nil && r.Credential == nil
		}
		return false
	}
	if strings.HasPrefix(r.Operation, "target_login") {
		if !reference.MatchString(r.TargetID) || r.ProfileID != "" || r.Registration != nil || r.TargetURL != "" || r.JobID != "" || r.CommandKey != "" || r.ExpectedRevision != 0 || len(r.SelectedIDs) > 0 || r.Account != nil || r.Credential != nil {
			return false
		}
		switch r.Operation {
		case "target_login", "target_login_candidate":
			return r.Login == nil
		case "target_login_set":
			return r.Login != nil && ValidTargetLogin(*r.Login)
		}
		return false
	}
	if r.Account != nil || r.Login != nil || r.Credential != nil {
		return false
	}
	// policy_source는 회차 하나의 정책 동결본 digest 조회다(판정 상세 조회 OD06). 회차 소유는 준비 서비스가 확인한다.
	if r.Operation == "policy_source" {
		return reference.MatchString(r.JobID) && r.TargetID == "" && r.ProfileID == "" && r.Registration == nil && r.CommandKey == "" &&
			r.ExpectedRevision == 0 && len(r.SelectedIDs) == 0
	}
	if r.Operation == "followup_sources" {
		return reference.MatchString(r.JobID) && r.TargetID == "" && r.ProfileID == "" && r.Registration == nil && r.CommandKey == "" &&
			r.ExpectedRevision == 0 && len(r.SelectedIDs) == 0
	}
	if strings.HasPrefix(r.Operation, "workflow_") {
		return reference.MatchString(r.JobID) && r.TargetID == "" && r.ProfileID == "" && r.Registration == nil && ((r.Operation == "workflow_status" && r.CommandKey == "" && r.ExpectedRevision == 0 && len(r.SelectedIDs) == 0) ||
			(r.Operation == "workflow_events" && r.CommandKey == "" && r.ExpectedRevision == 0 && len(r.SelectedIDs) == 0 && (r.Events == nil || diagnosisflow.ValidEventQuery(*r.Events))) || ((r.Operation == "workflow_selection" || r.Operation == "workflow_pause" || r.Operation == "workflow_resume") && reference.MatchString(r.CommandKey) && r.ExpectedRevision > 0 && len(r.SelectedIDs) <= 64))
	}
	if r.JobID != "" || r.CommandKey != "" || r.ExpectedRevision != 0 || len(r.SelectedIDs) > 0 {
		return false
	}
	switch r.Operation {
	case "resolve":
		_, e := CanonicalInput(Input{TargetURL: r.TargetURL, ProfileID: "target"})
		return e == nil && r.TargetID == "" && r.ProfileID == "" && r.Registration == nil
	case "targets":
		return r.TargetID == "" && r.ProfileID == "" && r.Registration == nil
	case "register":
		s := r.Registration
		if r.TargetID != "" || r.ProfileID != "" || s == nil || !validText(s.ReadonlyBasis, 1024) || len(s.ReadonlyBasis) < 20 || s.Requests < 1 || s.Requests > MaxTargetRequests || s.ValidHours < 1 || s.ValidHours > MaxTargetApprovalHours || len(s.PathPrefixes) < 1 || len(s.PathPrefixes) > 16 || len(s.Methods) < 1 || len(s.Methods) > 5 {
			return false
		}
		if _, e := CanonicalInput(Input{TargetURL: s.URL, ProfileID: "target"}); e != nil {
			return false
		}
		for _, p := range s.PathPrefixes {
			if _, ok := pathscope.Parse(p); !ok || len(p) > 512 {
				return false
			}
		}
		for _, m := range s.Methods {
			if m != "GET" && m != "HEAD" && !(s.ReversibleWrites && (m == "POST" || m == "PUT" || m == "PATCH")) {
				return false
			}
		}
		return true
	case "approve", "revoke", "target":
		return reference.MatchString(r.TargetID) && r.ProfileID == "" && r.Registration == nil
	case "credentials":
		return reference.MatchString(r.ProfileID) && r.TargetID == "" && r.Registration == nil
	}
	return false
}
