package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/artex/learnedlogin"
)

// E2HTTPFileAuth는 실행 정책의 인증 준비 칸이다(C14 구현 설계 2·4, docs/account-login-decision.md). 실행 시작 때 서버가
// 계정마다 로그인 요청을 한 번 보낸다. 로그인 방식(앱별 설정)과 인증 준비 규칙 참조, 계정별 자격 보호 파일 pin만 담고
// 자격 값은 담지 않는다. 자격 파일은 실행 결속 디렉터리 안에 있고 SHA-256으로 고정한다.
type E2HTTPFileAuth struct {
	PasswordResponse string `json:"password_response,omitempty"`
	RuleRef          string `json:"rule_ref"`
	// PrepRuleRef는 선택 후보 학습 로그인의 준비 GET 전용 규칙(e2proxy.PurposeLoginPrep)이다. 준비가 필요 없는 방법이나
	// 로그인 설정(9칸) 인증 준비에서는 비운다.
	PrepRuleRef string `json:"prep_rule_ref,omitempty"`
	// LearnedMethod는 선택 후보 검증 실행의 학습 로그인 방법이다(docs/contracts/selected-candidate-learned-login.md). 있으면
	// Login(9칸)은 nil이어야 하고, 계정 하나·선택 실행(SelectedAccountRef)에서만 받는다. 방법에는 값이 없다(칸 이름·경로·
	// 세션 자리만). 자격 값은 계정 pin 파일에서만 읽는다.
	LearnedMethod *learnedlogin.Method `json:"learned_method,omitempty"`
	// Login은 운영자가 넣은 대상 로그인 방식(9칸)이다. 없으면(9칸-1, 계약 model-login-attempts §7) 모델 직접 로그인 회차만
	// 받는다. 단 선택 후보의 검증된 학습 방법이 있으면 그 방법의 전용 규칙으로 프로그램 로그인한다. 있는 정책의 JSON은 바뀌지 않는다.
	Login    *diagnosisprep.TargetLogin `json:"login,omitempty"`
	Accounts []E2HTTPFileAuthAccount    `json:"accounts"`
	// ModelLogin은 모델이 직접 로그인하는 회차다(사용자 결정 2026-11-26, docs/contracts/model-login-attempts.md). 켜면 실행을
	// 잡을 때 프로그램이 로그인하지 않고 결속 계정의 자격을 Worker 지침으로 준다. 끈 정책(선택 후보 검증 회차·이전 결속)은
	// 지금처럼 프로그램이 인증 준비로 로그인한다. 확정 단계 다시 로그인은 둘 다 프로그램이 한다.
	ModelLogin bool `json:"model_login,omitempty"`
}

type E2HTTPFileAuthAccount struct {
	Label string `json:"label"`
	// Role은 결속 때 동결한 운영자 역할 진술(member·admin)이다(docs/contracts/multi-account-authorization.md §2). 없으면 역할을
	// 모른다. 역할은 전송 권한을 늘리지 않고 모델 지침·확정 단계 역할 검사에 쓴다. 관리자(admin) 진술 계정의 세션으로는 E②가
	// 모델 쓰기 요청을 막는다(docs/contracts/session-origin-writes.md). 진술이 없는 정책의 JSON은 바뀌지 않는다.
	Role string `json:"role,omitempty"`
	// RoleRevision은 결속 때의 역할 진술 순서다. 같은 역할을 다시 진술해도 확정 단계가 변경을 감지한다.
	RoleRevision uint64 `json:"role_revision,omitempty"`
	// RoleReconfirmRequired는 역할을 진술했지만 그 뒤 자격이 바뀌어 지금 자격의 역할을 모른다는 결속 표시다(Role은 빈 값,
	// 계약 §2-1). 확정 단계는 이 계정이 낀 권한 비교를 끈다. 거짓이면 칸이 없어 정책 JSON이 바뀌지 않는다.
	RoleReconfirmRequired bool          `json:"role_reconfirm_required,omitempty"`
	Credential            E2HTTPFilePin `json:"credential"`
}

// e2HTTPAccountIdentities는 읽은 등록 계정 자격의 로그인 아이디를 관찰의 계정 판(CandidateAccountRevision)에 묶는다(응답 속 다른
// 계정 값 신호). 라벨이 정책 계정에 없거나 판을 못 만들거나 아이디가 비면 뺀다. 비밀번호는 넘기지 않는다.
func e2HTTPAccountIdentities(accounts []E2HTTPFileAuthAccount, credentials []agent.E2HTTPAccountCredential) []e2proxy.AccountIdentity {
	refs := make(map[string]string, len(accounts))
	for _, account := range accounts {
		refs[account.Label] = CandidateAccountRevision(account.Label, account.Credential.SHA256)
	}
	out := make([]e2proxy.AccountIdentity, 0, len(credentials))
	for _, credential := range credentials {
		if ref := refs[credential.Label]; ref != "" && credential.Username != "" {
			out = append(out, e2proxy.AccountIdentity{AccountRef: ref, Identifier: credential.Username})
		}
	}
	return out
}

// CandidateAccountRevision is a non-secret stable reference for one marked
// test account and one credential-file revision. The credential file includes
// a random nonce, so its SHA-256 is not an unsalted password verifier.
func CandidateAccountRevision(label, credentialSHA256 string) string {
	if !diagnosisprep.ValidAccountLabel(label) || len(credentialSHA256) != 64 {
		return ""
	}
	if _, err := hex.DecodeString(credentialSHA256); err != nil {
		return ""
	}
	sum := sha256.Sum256([]byte(label + "\x00" + credentialSHA256))
	return hex.EncodeToString(sum[:])
}

// 인증 준비 결과(실행 기록의 account_auth 값)다. 세션 값은 여기에 없다.
const (
	E2HTTPAuthAuthenticated   = "authenticated"
	E2HTTPAuthLoginFailed     = "login_failed"
	E2HTTPAuthSessionNotFound = "session_not_found"
	E2HTTPAuthResultUnknown   = "result_unknown"
	// E2HTTPAuthNotSent는 E②가 보내지 않은 경우다(예산 소진·정책 거부·자격 파일을 읽지 못함 등).
	E2HTTPAuthNotSent = "not_sent"
)

const maxAuthCredentialBytes = 8 << 10

// E2HTTPSessions는 인증된 시험 계정의 보낼 세션 헤더다. 실행 메모리에만 있고 디스크·저널·기록에 쓰지 않는다.
type E2HTTPSessions map[string]http.Header

func (E2HTTPSessions) String() string   { return "server.E2HTTPSessions[protected]" }
func (E2HTTPSessions) GoString() string { return "server.E2HTTPSessions[protected]" }

// E2HTTPAuthResult는 인증 준비 결과다. AccountAuth는 라벨 → 결과(값 없음), Sessions는 인증된 계정의 세션 헤더다.
// CallRefs는 인증 준비가 연 E② 호출이다. Worker Bash 결과가 없는 프로그램 호출이라 마감 대조에서 따로 센다.
type E2HTTPAuthResult struct {
	AccountAuth map[string]string
	Sessions    E2HTTPSessions
	CallRefs    []string
	// LoginPaths는 선택 후보 학습 로그인이 쓴 로그인 화면 경로다(모델 로그인 계약 §4 막힘 기준). 그 밖의 인증 준비는 비어 있다.
	LoginPaths []string
	// EndpointRejected는 로그인 POST가 404·405를 받아 인증하지 못한 계정이다(라벨 → 참). 자격을 확인하기 전 경로·메서드
	// 거절이라 선택 후보 실행이 연속 인증 실패에 세지 않고 따로 센다(모델 로그인 계약 §4 endpoint_rejected, #1135 규칙).
	EndpointRejected map[string]bool
}

// markEndpointRejected는 그 계정의 로그인 POST가 404·405를 받았다고 남긴다.
func (r *E2HTTPAuthResult) markEndpointRejected(label string) {
	if r.EndpointRejected == nil {
		r.EndpointRejected = map[string]bool{}
	}
	r.EndpointRejected[label] = true
}

// loginEndpointRejected는 로그인 응답 상태가 경로·메서드 거절(404·405)인지다(loginattempt와 같은 기준).
func loginEndpointRejected(status int) bool {
	return status == http.StatusNotFound || status == http.StatusMethodNotAllowed
}

func validE2HTTPFileAuth(a *E2HTTPFileAuth, mode e2proxy.HeaderMode, rules []E2HTTPFileRule) bool {
	prepRules := 0
	for _, r := range rules {
		if r.Purpose == e2proxy.PurposeLoginPrep {
			prepRules++
		}
	}
	if a != nil && a.LearnedMethod != nil {
		return validE2HTTPLearnedAuth(*a, mode, rules, prepRules)
	}
	if prepRules != 0 || a != nil && a.PrepRuleRef != "" {
		return false
	}
	if a == nil {
		// 시험 계정 모드는 인증 준비 칸이 있는 정책에서만 받는다(C14 결정 6). 계정 없이 모델이 쓴 자격을 그대로 보내는 실행은 없다.
		return mode != e2proxy.HeaderTestAccountPassthrough
	}
	if a.PasswordResponse != "" && (a.PasswordResponse != e2proxy.PasswordResponseMaskSpans && a.PasswordResponse != e2proxy.PasswordResponseModelVisible || mode != e2proxy.HeaderTestAccountPassthrough) || len(a.Accounts) < 1 || len(a.Accounts) > diagnosisprep.MaxTargetAccounts {
		return false
	}
	if a.Login == nil {
		// 로그인 방식 없이 결속한 계정은 모델이 직접 로그인할 때만 쓴다. 프로그램이 보낼 인증 준비 규칙도 없어야 한다.
		if !a.ModelLogin || a.RuleRef != "" {
			return false
		}
		for _, r := range rules {
			if r.Purpose == e2proxy.PurposeAuthPrep {
				return false
			}
		}
	} else {
		if !diagnosisprep.ValidTargetLogin(*a.Login) {
			return false
		}
		found := false
		for _, r := range rules {
			if r.Ref == a.RuleRef {
				found = r.Purpose == e2proxy.PurposeAuthPrep && r.PathPrefix == a.Login.Path && len(r.Methods) == 1 && r.Methods[0] == a.Login.Method
			}
		}
		if !found {
			return false
		}
	}
	seen := map[string]bool{}
	for _, account := range a.Accounts {
		if !diagnosisprep.ValidAccountLabel(account.Label) || seen[account.Label] || !e2HTTPHostRef.MatchString(account.Credential.File) || !e2HTTPHash(account.Credential.SHA256) ||
			account.Role != "" && !diagnosisprep.ValidAccountRole(account.Role) || account.RoleReconfirmRequired && account.Role != "" || account.RoleRevision != 0 && account.Role == "" {
			return false
		}
		seen[account.Label] = true
	}
	return true
}

// validE2HTTPLearnedAuth는 선택 후보 학습 로그인 칸이다. 계정 하나, 모델 로그인 아님, 9칸 비움, 방법이 재현 가능하고, 로그인
// POST 규칙(auth_prep)·준비 GET 규칙(login_prep, 준비가 필요할 때만 하나)이 방법의 정확한 경로·메서드와 같아야 한다.
func validE2HTTPLearnedAuth(a E2HTTPFileAuth, mode e2proxy.HeaderMode, rules []E2HTTPFileRule, prepRules int) bool {
	m := *a.LearnedMethod
	if mode != e2proxy.HeaderTestAccountPassthrough || a.ModelLogin || a.Login != nil || len(a.Accounts) != 1 ||
		m.Validate() != "" || m.Method != http.MethodPost ||
		a.PasswordResponse != "" && a.PasswordResponse != e2proxy.PasswordResponseMaskSpans && a.PasswordResponse != e2proxy.PasswordResponseModelVisible ||
		!diagnosisprep.ValidAccountLabel(a.Accounts[0].Label) || !e2HTTPHostRef.MatchString(a.Accounts[0].Credential.File) || !e2HTTPHash(a.Accounts[0].Credential.SHA256) {
		return false
	}
	login, prep, loginRules := false, false, 0
	for _, r := range rules {
		if r.Purpose == e2proxy.PurposeAuthPrep {
			loginRules++
		}
		switch r.Ref {
		case a.RuleRef:
			login = r.Purpose == e2proxy.PurposeAuthPrep && r.PathPrefix == m.Path && len(r.Methods) == 1 && r.Methods[0] == http.MethodPost
		case a.PrepRuleRef:
			prep = a.PrepRuleRef != "" && r.Purpose == e2proxy.PurposeLoginPrep && r.PathPrefix == m.PrepPath() && len(r.Methods) == 1 &&
				r.Methods[0] == http.MethodGet
		}
	}
	if loginRules != 1 {
		return false
	}
	if m.NeedsPrep() {
		return login && prep && prepRules == 1
	}
	return login && a.PrepRuleRef == "" && prepRules == 0
}

// e2HTTPAuthCredentialHeader는 세션 귀속을 볼 대상 고유 자격 헤더다. 학습 방법은 배운 세션 전달 자리(헤더 이름)에서,
// 로그인 설정은 9칸의 헤더 칸에서 온다. Authorization·Cookie는 늘 보므로 빈 값이다.
func e2HTTPAuthCredentialHeader(a *E2HTTPFileAuth) string {
	if a == nil {
		return ""
	}
	if a.LearnedMethod == nil {
		if a.Login != nil {
			return a.Login.Header
		}
		return ""
	}
	name, _, ok := learnedlogin.SentAsHeader(a.LearnedMethod.SessionSentAs)
	if !ok || name == "Authorization" {
		return ""
	}
	return name
}

var errAuthLoginFailed = errors.New("auth_login_failed")

// e2HTTPApprovedOrigin은 정책의 대상 승인 origin이다: 모델 요청 규칙(목적 없음)의 origin. 프로그램 로그인 · 대조 요청 · 로그인
// 시도 판정이 같은 origin을 쓴다. 인증 준비 규칙에서 읽지 않는다: 로그인 방식(9칸) 없이 결속한 정책에는 그 규칙이 없다(9칸-1).
// 제품 정책은 모든 규칙이 같은 origin · 연결 IP다(url_preparation_config 읽기 검사).
func e2HTTPApprovedOrigin(policy E2HTTPFilePolicy) string {
	for _, rule := range policy.Rules {
		if rule.Purpose == "" {
			return rule.Origin
		}
	}
	return ""
}

// 계정 결속 참조(E③↔E② v3 계약 §2.2·§4, account_binding_ref). C14 인증에 성공한 세션마다 세션 저장소가 새 난수로
// 발급한다. 실행(run_ref)·계정 라벨·세션 판에 결속하는 것은 이 저장소의 표이고, 참조 값에는 실행·라벨·자격·세션 값이 하나도
// 들어가지 않는다(그래서 참조에서 아무것도 추정할 수 없다). 다시 로그인으로 세션이 바뀌면 참조도 새로 발급하고 옛 참조는
// 버린다. 참조는 비밀이 아니다(v3 이벤트·영수증에 실린다).
const (
	e2HTTPAccountBindingPrefix      = "acct-"
	e2HTTPAccountBindingRandomBytes = 16
)

// ErrE2HTTPAccountBinding은 계정 결속 참조가 그 실행·라벨의 지금 결속이 아니어서 세션을 주지 않는 경우다(옛 참조·다른
// 라벨·다른 실행·발급 안 됨).
var ErrE2HTTPAccountBinding = errors.New("server: account binding is not current")

// E2HTTPAccountBindings는 E²가 확정 단계(E③) 프로그램 요청에 시험 계정 세션을 붙일 때 쓰는 조회다(v3 계약 §9의
// AccountBindingRef). 신뢰된 세션 저장소만 구현한다. 모델·요청이 준 참조로는 세션을 얻을 수 없고, 지금 결속과 같은
// 참조만 그 순간의 세션 사본을 받는다.
type E2HTTPAccountBindings interface {
	// AccountBindingRef는 그 실행·라벨에 지금 결속된 참조다. 인증된 세션이 없거나 실행이 다르면 ok=false다.
	AccountBindingRef(runRef, label string) (ref string, ok bool)
	// BoundSession은 ref가 그 실행·라벨의 지금 결속일 때만 세션 헤더 사본을 준다. 아니면 ErrE2HTTPAccountBinding이다.
	BoundSession(runRef, label, ref string) (http.Header, error)
}

// e2HTTPSessionStore는 실행이 들고 있는 시험 계정 세션이다. refresh_session이 성공하면 그 계정 세션을 바꾸고, Worker를
// 시작할 때마다 사본을 읽는다(#550 이동찬 리뷰: 로그인이 이전 세션을 무효로 하는 대상에서 다음 Worker가 옛 세션으로 시작하지
// 않게). 여러 Worker가 동시에 읽고 다시 로그인이 쓰므로 잠근다. 세션마다 계정 결속 참조를 같은 잠금 안에서 바꾼다.
type e2HTTPSessionStore struct {
	mu        sync.RWMutex
	sessions  E2HTTPSessions
	gateMu    sync.Mutex
	gates     map[string]chan struct{}
	refreshes *e2HTTPRefreshCounter
	// runRef는 이 저장소가 속한 실행이다. 비었으면 결속 참조를 발급하지 않는다(세션은 그대로 쓴다).
	runRef   string
	random   io.Reader
	bindings map[string]string
	// relogin은 확정 단계 직전 다시 로그인이다. refresh_session과 같은 경로(인증 준비 규칙·같은 계정 줄 세우기·실패·간격
	// 상한)이고, 확정 몫을 쓰는 호출로 연다. 시험 계정 실행이고 인증된 계정이 있을 때만 채운다(저장소를 넘기기 전에 정하고
	// 바꾸지 않는다).
	relogin func(context.Context, string) (http.Header, string)
	// learned·contrast는 확정 단계 학습 로그인 재사용과 세션 없는 대조 요청이다(e2_http_learned_login.go). relogin과 같은
	// 때에 같은 조건으로 채운다.
	learned  func(context.Context, E2HTTPLearnedLoginRequest) (E2HTTPLearnedLoginResult, http.Header)
	contrast func(context.Context, string) E2HTTPLoginContrastResult
}

var (
	_ E2HTTPAccountBindings = (*e2HTTPSessionStore)(nil)
	_ E2HTTPAccountRelogin  = (*e2HTTPSessionStore)(nil)
)

// E2HTTPAccountRelogin은 확정 단계(E③) 직전에 시험 계정 하나를 다시 로그인시킨다(사용자 결정 2026-11-20 (가)). 세션
// 저장소만 구현한다. 결과는 인증 준비와 같은 고정 코드(authenticated·login_failed·session_not_found·result_unknown·
// not_sent·refresh_limit·refresh_cooldown)이고 세션 값은 저장소 안에만 둔다.
type E2HTTPAccountRelogin interface {
	Relogin(ctx context.Context, label string) string
}

// Relogin은 refresh_session과 같은 경로로 계정 하나를 다시 로그인시킨다. 다시 로그인 경로가 없는 실행이면 보내지 않는다.
func (s *e2HTTPSessionStore) Relogin(ctx context.Context, label string) string {
	if s == nil || s.relogin == nil {
		return E2HTTPAuthNotSent
	}
	_, result := s.relogin(ctx, label)
	return result
}

// E2HTTPAuthSent는 다시 로그인 결과 코드가 로그인 요청을 실제로 보낸 경우인지다(보내지 않음·상한·간격 거부는 아니다).
func E2HTTPAuthSent(result string) bool {
	switch result {
	case E2HTTPAuthAuthenticated, E2HTTPAuthLoginFailed, E2HTTPAuthSessionNotFound, E2HTTPAuthResultUnknown:
		return true
	}
	return false
}

// newE2HTTPSessionStore는 처음 인증 준비의 세션(인증 성공만 들어 있음)으로 저장소를 만들고 계정마다 결속 참조를 발급한다.
// random이 nil이면 crypto/rand다.
func newE2HTTPSessionStore(initial E2HTTPSessions, runRef string, random io.Reader) *e2HTTPSessionStore {
	if random == nil {
		random = rand.Reader
	}
	s := &e2HTTPSessionStore{sessions: E2HTTPSessions{}, refreshes: &e2HTTPRefreshCounter{}, runRef: runRef, random: random,
		bindings: map[string]string{}}
	labels := make([]string, 0, len(initial))
	for label := range initial {
		labels = append(labels, label)
	}
	sort.Strings(labels) // 발급 순서를 정해 시험의 난수 소비가 재현되게 한다
	for _, label := range labels {
		s.sessions[label] = initial[label].Clone()
		s.issueLocked(label) // 빈 세션에는 발급하지 않는다
	}
	return s
}

// issueLocked는 label의 지금 세션에 새 결속 참조를 발급한다. 실행을 모르거나 난수를 읽지 못하면 결속을 지운다(옛 참조가
// 새 세션을 가리키지 않게, 그 계정은 확정 단계에 쓸 수 없음). 호출자는 s.mu를 쓰기로 잡는다.
func (s *e2HTTPSessionStore) issueLocked(label string) {
	delete(s.bindings, label)
	if s.runRef == "" || len(s.sessions[label]) == 0 {
		return
	}
	b := make([]byte, e2HTTPAccountBindingRandomBytes)
	if _, err := io.ReadFull(s.random, b); err != nil {
		log.Printf("E② 계정 결속 참조를 발급하지 못함: 확정 단계에서 이 계정을 쓰지 않음")
		return
	}
	s.bindings[label] = e2HTTPAccountBindingPrefix + hex.EncodeToString(b)
}

func (s *e2HTTPSessionStore) AccountBindingRef(runRef, label string) (string, bool) {
	if s == nil {
		return "", false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	ref, ok := s.bindings[label]
	if s.runRef == "" || runRef != s.runRef || !ok || len(s.sessions[label]) == 0 {
		return "", false
	}
	return ref, true
}

func (s *e2HTTPSessionStore) BoundSession(runRef, label, ref string) (http.Header, error) {
	if s == nil {
		return nil, ErrE2HTTPAccountBinding
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	current, ok := s.bindings[label]
	header := s.sessions[label]
	if s.runRef == "" || runRef != s.runRef || !ok || ref == "" || ref != current || len(header) == 0 {
		return nil, ErrE2HTTPAccountBinding
	}
	return header.Clone(), nil
}

func (s *e2HTTPSessionStore) snapshot() E2HTTPSessions {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(E2HTTPSessions, len(s.sessions))
	for label, header := range s.sessions {
		out[label] = header.Clone()
	}
	return out
}

// matchSentAccount inspects only the protected in-memory sessions and the
// actual headers passed to the target. A claimed label or matching header
// category alone is never account proof. Ambiguous matches fail closed.
func (s *e2HTTPSessionStore) matchSentAccount(sent http.Header, customHeader string) (string, bool) {
	if s == nil || sent == nil {
		return "", false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	matched := ""
	for label, session := range s.sessions {
		if len(session) == 0 || s.bindings[label] == "" {
			continue
		}
		equal := true
		for key, values := range session {
			if !slices.Equal(sent.Values(key), values) {
				equal = false
				break
			}
		}
		for _, key := range []string{"Authorization", "Cookie", customHeader} {
			if key != "" && len(sent.Values(key)) > 0 && len(session.Values(key)) == 0 {
				equal = false
			}
		}
		if !equal {
			continue
		}
		if matched != "" {
			return "", false
		}
		matched = label
	}
	return matched, matched != ""
}

// e2HTTPProgramCalls는 서버가 연 E② 호출(인증 준비 등)이다. Worker Bash 결과가 없으므로 마감 때 E② 기록의 최종·감사
// 완료만 확인하고 신뢰 결과 대조에서는 뺀다. 다시 로그인처럼 실행 중에 더해질 수 있어 잠근다.
type e2HTTPProgramCalls struct {
	mu   sync.Mutex
	refs map[string]bool
}

func newE2HTTPProgramCalls(refs ...string) *e2HTTPProgramCalls {
	p := &e2HTTPProgramCalls{refs: map[string]bool{}}
	for _, ref := range refs {
		p.add(ref)
	}
	return p
}

func (p *e2HTTPProgramCalls) add(ref string) {
	if p == nil || ref == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refs[ref] = true
}

func (p *e2HTTPProgramCalls) snapshot() map[string]bool {
	out := map[string]bool{}
	if p == nil {
		return out
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for ref := range p.refs {
		out[ref] = true
	}
	return out
}

// replace는 세션을 바꾸고 같은 잠금 안에서 결속 참조를 새로 발급한다. 조회가 새 세션과 옛 참조를 같이 보는 순간이 없다.
func (s *e2HTTPSessionStore) replace(label string, header http.Header) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessions[label] = header.Clone()
	s.issueLocked(label)
	return s.bindings[label]
}

func (s *e2HTTPSessionStore) gate(label string) chan struct{} {
	s.gateMu.Lock()
	defer s.gateMu.Unlock()
	if s.gates == nil {
		s.gates = map[string]chan struct{}{}
	}
	if s.gates[label] == nil {
		s.gates[label] = make(chan struct{}, 1)
	}
	return s.gates[label]
}

func (s *e2HTTPSessionStore) refresh(ctx context.Context, label string, login func() (http.Header, string)) (http.Header, string) {
	header, result, _ := s.refreshWithBinding(ctx, label, login)
	return header, result
}

// refreshWithBinding은 계정 하나의 다시 로그인을 보내기부터 세션 교체까지 한 번에 하나만 한다(#550 이동찬 리뷰: 두 Worker가 같은
// 계정을 동시에 다시 로그인시키면 먼저 보낸 쪽 응답이 늦게 와서 더 새 세션을 옛 세션으로 덮을 수 있다). 다른 계정은 막지
// 않는다. 기다리는 동안 문맥이 끝나면 보내지 않는다. 검증에는 이 호출이 설치한 세션의 결속 참조만 돌려준다.
func (s *e2HTTPSessionStore) refreshWithBinding(ctx context.Context, label string, login func() (http.Header, string)) (http.Header, string, string) {
	if ctx == nil {
		return nil, E2HTTPAuthNotSent, ""
	}
	gate := s.gate(label)
	select {
	case gate <- struct{}{}:
	case <-ctx.Done():
		return nil, E2HTTPAuthNotSent, ""
	}
	defer func() { <-gate }()
	header, result := login()
	var ref string
	if result == E2HTTPAuthAuthenticated && len(header) > 0 {
		ref = s.replace(label, header)
	}
	return header, result, ref
}

// 성공 횟수는 제한하지 않는다. 같은 실행·계정의 연속 실패와 로그인 폭주만 제한하며,
// 처음 인증 준비는 세지 않는다. 간격은 이전 재로그인 종료부터 다음 시작까지다.
const (
	maxSessionRefreshFailuresPerAccount = 3
	minSessionRefreshInterval           = 10 * time.Second
)

// E2HTTPRefreshLimit는 계정별 연속 실패 상한이다. E2HTTPRefreshCooldown은 짧은 간격/실행 중 거부다.
// 둘 다 새 로그인 요청을 보내지 않고 해당 명령만 실패시킨다.
const E2HTTPRefreshLimit = "refresh_limit"
const E2HTTPRefreshCooldown = "refresh_cooldown"

// e2HTTPRefreshCounter는 실행 전체의 계정별 연속 실패·재로그인 간격을 보호한다.
// now는 신뢰 호스트 내부 시계다(없으면 time.Now). 외부 정책/모델 입력이 아니다.
type e2HTTPRefreshCounter struct {
	mu       sync.Mutex
	accounts map[string]*e2HTTPRefreshState
	now      func() time.Time
}

type e2HTTPRefreshState struct {
	failures int
	running  bool
	next     time.Time
}

func (c *e2HTTPRefreshCounter) timeLocked() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *e2HTTPRefreshCounter) begin(label string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.accounts == nil {
		c.accounts = map[string]*e2HTTPRefreshState{}
	}
	s := c.accounts[label]
	if s == nil {
		s = &e2HTTPRefreshState{}
		c.accounts[label] = s
	}
	if s.failures >= maxSessionRefreshFailuresPerAccount {
		return E2HTTPRefreshLimit
	}
	if s.running || c.timeLocked().Before(s.next) {
		return E2HTTPRefreshCooldown
	}
	s.running = true
	return ""
}

func (c *e2HTTPRefreshCounter) finish(label string, success bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.accounts[label]
	if success {
		s.failures = 0
	} else {
		s.failures++
	}
	s.running = false
	s.next = c.timeLocked().Add(minSessionRefreshInterval)
}

// e2HTTPRefreshSession은 계정 하나를 인증 준비와 같은 경로(E② 인증 준비 규칙, 보호 값 등록, 세션 가림)로 다시
// 로그인시킨다. 정책에 없는 라벨은 보내지 않는다. 상한에 닿으면 보내지 않는다.
// e3Share가 참이면 확정 단계 직전 다시 로그인이라 떼어 둔 확정 몫을 쓰는 호출로 연다(e2proxy.BeginE3ReloginCall). Worker의
// refresh_session은 거짓이라 확정 몫을 쓰지 못한다.
func e2HTTPRefreshSession(ctx context.Context, execution *e2proxy.Execution, dir, origin string, auth E2HTTPFileAuth, counter *e2HTTPRefreshCounter, program *e2HTTPProgramCalls, label string, e3Share bool) (header http.Header, result string) {
	var account *E2HTTPFileAuthAccount
	for i := range auth.Accounts {
		if auth.Accounts[i].Label == label {
			account = &auth.Accounts[i]
		}
	}
	// 로그인 방식(9칸)이 없는 결속은 프로그램이 다시 로그인하지 않는다(보내지 않음).
	if execution == nil || ctx == nil || ctx.Err() != nil || account == nil || counter == nil || auth.Login == nil {
		return nil, E2HTTPAuthNotSent
	}
	if status := counter.begin(label); status != "" {
		logAccountAuthNotSent(ctx, label)
		return nil, status
	}
	defer func() { counter.finish(label, result == E2HTTPAuthAuthenticated && len(header) > 0) }()
	begin := func() (*e2proxy.Call, error) {
		return execution.BeginProgramCall(ctx, e2proxy.ProgramRefreshSession, "auth-refresh")
	}
	if e3Share {
		begin = func() (*e2proxy.Call, error) { return execution.BeginE3ReloginCall(ctx, "e3-relogin") }
	}
	call, err := begin()
	if err != nil {
		logAccountAuthNotSent(ctx, label)
		return nil, E2HTTPAuthNotSent
	}
	// Worker Bash 결과가 없는 서버 호출이라 마감 대조에서 따로 센다(#555).
	program.add(call.Ref())
	defer func() {
		if _, closeErr := call.Close(context.WithoutCancel(ctx)); closeErr != nil {
			log.Print("[e2-http] 다시 로그인 call 마감 실패")
		}
	}()
	sessions := E2HTTPSessions{}
	result = authPrepOne(ctx, call, execution, dir, origin, *auth.Login, *account, sessions, nil)
	return sessions[label], result
}

// e2HTTPAccountCredentials는 결속된 등록 계정의 자격을 읽어 모델 지침에 넣을 값으로 돌려준다(사용자 결정 2026-11-26:
// 모델이 직접 로그인한다, CLAUDE.md 절대규칙 2). 읽은 비밀번호는 이 실행에 등록한다. model_visible_v1(제품)은 저장 기록에서도
// 가리지 않으므로(2026-11-26 DLP 폐기) E②가 받기만 하고, 짧은 비밀번호 계정도 결속된다. 이전 정책 실행은 보호 값으로
// 등록하지 못하는 값이면 그 계정을 모델에 주지 않는다. 읽지 못하거나 등록하지 못한 계정은 두 번째 값에 not_sent로 남긴다.
func e2HTTPAccountCredentials(ctx context.Context, execution *e2proxy.Execution, dir string, auth E2HTTPFileAuth) ([]agent.E2HTTPAccountCredential, map[string]string) {
	out := []agent.E2HTTPAccountCredential{}
	unread := map[string]string{}
	if execution == nil || ctx == nil {
		return out, unread
	}
	for _, account := range auth.Accounts {
		raw, err := e2HTTPPinnedBytes(dir, account.Credential, maxAuthCredentialBytes)
		if err != nil {
			unread[account.Label] = E2HTTPAuthNotSent
			logAccountAuthNotSent(ctx, account.Label)
			continue
		}
		var cred struct {
			Username string `json:"username"`
			Password string `json:"password"`
		}
		decodeErr := json.Unmarshal(raw, &cred)
		clear(raw)
		if decodeErr != nil || cred.Username == "" || cred.Password == "" {
			unread[account.Label] = E2HTTPAuthNotSent
			logAccountAuthNotSent(ctx, account.Label)
			continue
		}
		// 이전 정책 실행에서 보호 값으로 등록하지 못하는 비밀번호는 모델에 주지 않는다(그 계정은 not_sent). model_visible_v1은
		// 등록이 늘 성공한다(가리지 않으므로 받기만 함).
		if execution.AddProtectedPasswords([]byte(cred.Password)) != nil {
			unread[account.Label] = E2HTTPAuthNotSent
			logAccountAuthNotSent(ctx, account.Label)
			continue
		}
		out = append(out, agent.E2HTTPAccountCredential{Label: account.Label, Role: account.Role, Username: cred.Username, Password: cred.Password})
	}
	return out, unread
}

// e2HTTPAuthPrep는 계정마다 로그인 요청을 E② 인증 준비 규칙으로 한 번씩 보낸다. 재시도는 없다. 세션 값은 출력 가림
// 전용 값으로 등록하고(응답 보류에는 쓰지 않음) 결과에만 담는다. 자격 값은 쓴 뒤 지운다.
func e2HTTPAuthPrep(ctx context.Context, execution *e2proxy.Execution, dir, origin string, auth E2HTTPFileAuth) (E2HTTPAuthResult, error) {
	out := E2HTTPAuthResult{AccountAuth: map[string]string{}, Sessions: E2HTTPSessions{}}
	if execution == nil || ctx == nil {
		return out, ErrE2HTTPHost
	}
	// 로그인 방식(9칸)이 없으면 프로그램 인증 준비를 보내지 않는다(검사 validE2HTTPFileAuth가 이런 정책을 막지만 한 번 더).
	if auth.Login == nil {
		for _, account := range auth.Accounts {
			out.AccountAuth[account.Label] = E2HTTPAuthNotSent
			logAccountAuthNotSent(ctx, account.Label)
		}
		return out, nil
	}
	call, err := execution.BeginProgramCall(ctx, e2proxy.ProgramAuthPrep, "auth-prep")
	if err != nil {
		for _, account := range auth.Accounts {
			out.AccountAuth[account.Label] = E2HTTPAuthNotSent
			logAccountAuthNotSent(ctx, account.Label)
		}
		return out, nil
	}
	out.CallRefs = append(out.CallRefs, call.Ref())
	defer func() {
		if _, closeErr := call.Close(context.WithoutCancel(ctx)); closeErr != nil {
			log.Print("[e2-http] 인증 준비 call 마감 실패")
		}
	}()
	for _, account := range auth.Accounts {
		label := account.Label
		out.AccountAuth[label] = authPrepOne(ctx, call, execution, dir, origin, *auth.Login, account, out.Sessions, func() { out.markEndpointRejected(label) })
	}
	return out, nil
}

func logAccountAuthNotSent(ctx context.Context, label string) {
	_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "server", Event: "account_auth_checked", Stage: "execution",
		Status: "not_sent", ReasonCode: "auth_not_sent", AccountLabel: label})
}

// endpointRejected가 있으면 로그인 POST가 404·405로 거절됐을 때 부른다(다시 로그인 경로는 nil).
func authPrepOne(ctx context.Context, call *e2proxy.Call, execution *e2proxy.Execution, dir, origin string, login diagnosisprep.TargetLogin, account E2HTTPFileAuthAccount, sessions E2HTTPSessions, endpointRejected func()) (result string) {
	reason := ""
	defer func() {
		status := "failed"
		if result == E2HTTPAuthAuthenticated {
			status = "succeeded"
		} else if result == E2HTTPAuthResultUnknown {
			status = "unknown"
		} else if result == E2HTTPAuthNotSent {
			status = "not_sent"
		}
		_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "server", Event: "account_auth_checked", Stage: "execution",
			Status: status, ReasonCode: reason, AccountLabel: account.Label, CallRef: call.Ref()})
	}()
	raw, err := e2HTTPPinnedBytes(dir, account.Credential, maxAuthCredentialBytes)
	if err != nil {
		reason = "auth_credential_unavailable"
		return E2HTTPAuthNotSent
	}
	var cred struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	decodeErr := json.Unmarshal(raw, &cred)
	clear(raw)
	if decodeErr != nil || cred.Username == "" || cred.Password == "" {
		reason = "auth_credential_unavailable"
		return E2HTTPAuthNotSent
	}
	// 비밀번호는 보내기 전에 이 실행에 등록한다. model_visible_v1(제품 진단·선택 후보 검증)은 받기만 하므로 짧은 비밀번호도
	// 로그인한다(2026-11-26 DLP 폐기). 이전 정책(보류·mask_spans_v1)은 대상이 비밀번호를 되돌려 준 응답을 보류·구간 가림하고,
	// 보호할 수 없는 비밀번호(너무 짧음 등)면 로그인하지 않는다.
	if execution.AddProtectedPasswords([]byte(cred.Password)) != nil {
		cred.Username, cred.Password = "", ""
		reason = "auth_password_unprotectable"
		return E2HTTPAuthNotSent
	}
	body, contentType := authPrepBody(login, cred.Username, cred.Password)
	cred.Username, cred.Password = "", ""
	defer clear(body)
	req, err := http.NewRequestWithContext(ctx, login.Method, origin+login.Path, bytes.NewReader(body))
	if err != nil {
		reason = "auth_request_invalid"
		return E2HTTPAuthNotSent
	}
	req.Header.Set("Content-Type", contentType)
	softFail := false
	session, receipt, err := call.AuthPrep(ctx, req, authExtractor(login, &softFail))
	switch {
	case err == nil:
	case errors.Is(err, e2proxy.ErrAuthSession):
		// 400 이상 또는 400 미만이어도 로그인 화면을 다시 준 응답(soft fail)은 분명한 로그인 실패다.
		if receipt.StatusCode >= http.StatusBadRequest || softFail {
			reason = "auth_login_rejected"
			if endpointRejected != nil && loginEndpointRejected(receipt.StatusCode) {
				endpointRejected()
			}
			return E2HTTPAuthLoginFailed
		}
		reason = "auth_session_unavailable"
		return E2HTTPAuthSessionNotFound
	case receipt.Reason == e2proxy.Unknown:
		// 대상이 받았을 수 있다. 다시 보내지 않는다.
		reason = "auth_request_unknown"
		return E2HTTPAuthResultUnknown
	default:
		reason = "auth_not_sent"
		return E2HTTPAuthNotSent
	}
	values := authSessionValues(login, session)
	if len(values) == 0 {
		reason = "auth_session_value_missing"
		return E2HTTPAuthSessionNotFound
	}
	// 시험 계정 실행은 세션을 모델에 주고 기록에서도 가리지 않아 값을 받기만 한다(절대규칙 2, 2026-11-26 DLP 폐기). 시험 계정
	// 실행이 아닌 실행에서 출력 가림 목록에 넣지 못한 세션(길이·개수 상한)은 모델용 세션으로 내보내지 않는다.
	if err := execution.AddRedactValues(values...); err != nil {
		reason = "auth_session_redact_failed"
		return E2HTTPAuthSessionNotFound
	}
	sessions[account.Label] = session
	return E2HTTPAuthAuthenticated
}

// authPrepBody는 로그인 방식의 본문 형식대로 사용자명·비밀번호를 담는다.
func authPrepBody(login diagnosisprep.TargetLogin, username, password string) ([]byte, string) {
	if login.Format == "form" {
		return []byte(url.Values{login.UsernameField: {username}, login.PasswordField: {password}}.Encode()), "application/x-www-form-urlencoded"
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]string{login.UsernameField: username, login.PasswordField: password})
	return bytes.TrimSpace(b.Bytes()), "application/json"
}

// authExtractor는 로그인 방식의 세션 위치에서 보낼 헤더를 뽑는다. 4xx·5xx는 로그인 실패다. 400 미만이어도 그 로그인 화면을
// 다시 준 응답(설정된 아이디·비밀번호 칸이 다 있는 HTML, 같은 origin 로그인 경로로의 리다이렉트)은 세션 쿠키가 와도 실패다
// (soft fail, 2026-11-27 팀 결정: 실패해도 200 + 로그인 화면 + 세션 쿠키를 주는 앱). 그때 softFail을 켠다.
func authExtractor(login diagnosisprep.TargetLogin, softFail *bool) e2proxy.AuthExtractor {
	return func(resp *http.Response, body []byte) (http.Header, error) {
		if resp.StatusCode >= http.StatusBadRequest {
			return nil, errAuthLoginFailed
		}
		if authLoginScreenReturned(login, resp, body) {
			if softFail != nil {
				*softFail = true
			}
			return nil, errAuthLoginFailed
		}
		if len(login.Cookies) > 0 {
			got := map[string]string{}
			for _, c := range resp.Cookies() {
				got[c.Name] = c.Value
			}
			parts := make([]string, 0, len(login.Cookies))
			for _, name := range login.Cookies {
				if got[name] == "" {
					return nil, e2proxy.ErrAuthSession
				}
				parts = append(parts, name+"="+got[name])
			}
			return http.Header{"Cookie": {strings.Join(parts, "; ")}}, nil
		}
		var doc any
		if json.Unmarshal(body, &doc) != nil {
			return nil, e2proxy.ErrAuthSession
		}
		for _, segment := range strings.Split(login.JSONField, ".") {
			object, ok := doc.(map[string]any)
			if !ok {
				return nil, e2proxy.ErrAuthSession
			}
			doc = object[segment]
		}
		value, ok := doc.(string)
		if !ok || value == "" || strings.ContainsAny(value, "\r\n") {
			return nil, e2proxy.ErrAuthSession
		}
		return http.Header{http.CanonicalHeaderKey(login.Header): {login.Prefix + value}}, nil
	}
}

// authSessionValues는 인증 준비가 추출한 세션 값이다(쿠키 각각 또는 접두 없는 토큰). 시험 계정 실행이 아닌 실행에서만
// 출력 전용 가림에 들어간다(AddRedactValues). 응답 보류용 보호 값에는 넣지 않는다.
func authSessionValues(login diagnosisprep.TargetLogin, session http.Header) [][]byte {
	var values []string
	if len(login.Cookies) > 0 {
		for _, part := range strings.Split(session.Get("Cookie"), "; ") {
			if _, value, ok := strings.Cut(part, "="); ok && value != "" {
				values = append(values, value)
			}
		}
	} else {
		full := session.Get(login.Header)
		values = append(values, strings.TrimPrefix(full, login.Prefix))
	}
	sort.Strings(values)
	out := make([][]byte, 0, len(values))
	for i, v := range values {
		if i > 0 && values[i-1] == v {
			continue
		}
		out = append(out, []byte(v))
	}
	return out
}

func e2HTTPPasswordResponse(auth *E2HTTPFileAuth) string {
	if auth == nil {
		return ""
	}
	return auth.PasswordResponse
}

// authLoginScreenReturned는 로그인 응답이 그 로그인 화면을 다시 줬는지다: HTML 응답에 로그인 설정의 아이디 칸과 비밀번호 칸
// (type="password")이 둘 다 있거나, 같은 origin의 로그인 경로로 가는 리다이렉트다. 이 경로는 9칸-2a 가드 밖(일반 인증 준비)이라
// 아무 비밀번호 칸이나 실패로 보지 않는다: 로그인 성공 화면에도 다른 비밀번호 칸이 남는 사이트를 로그인 실패로 오판하지 않게
// 설정된 칸 이름으로 좁힌다(#1002 리뷰 2026-12-05). 학습 로그인(learnedlogin.CheckLogin)은 지금처럼 비밀번호 칸 하나로 본다.
func authLoginScreenReturned(login diagnosisprep.TargetLogin, resp *http.Response, body []byte) bool {
	copied := learnedResponse(resp, body)
	defer clear(copied.Body)
	if learnedlogin.HasLoginFields(copied, login.UsernameField, login.PasswordField) {
		return true
	}
	if resp.Request == nil || resp.Request.URL == nil {
		return false
	}
	origin := &url.URL{Scheme: resp.Request.URL.Scheme, Host: resp.Request.URL.Host}
	redirect := learnedlogin.RedirectPath(origin, copied)
	return redirect != "" && redirect == login.Path
}
