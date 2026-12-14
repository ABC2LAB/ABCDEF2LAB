package loginattempt

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

// Schema는 기록 이름이다(§3).
const Schema = "jindo.login-attempt/v1"

// 단계·주체(§3 stage·actor).
const (
	StageExploration  = "exploration"
	StageDiagnosis    = "diagnosis"
	StageConfirmation = "confirmation"
	ActorModel        = "model"
	ActorProgram      = "program"
)

// MaxEndpointRejections는 로그인 요청이 404·405를 받아도 되는 횟수다(회차당, §5). 등록 계정의 등록 비밀번호 로그인은 계정마다,
// 그 밖의 로그인(등록 안 된 아이디)은 아이디마다 센다. 404·405는 대상이 자격을 확인하기 전에 경로·메서드로 거절한 응답이라
// 연속 실패에 세지 않는다. 그 대신 없는 경로에 자격을 끝없이 뿌리지 않게 이 횟수에 닿은 계정·아이디의 로그인은 보내기 전에
// 막는다(등록 안 된 아이디까지 넓힌 것은 #1135 동찬 리뷰 P2, 사용자 결정 2026-12-05). 10은 로그인 경로를 모르는 모델이 흔한
// 경로 몇 개(로그인·인증·회원가입, API 판 접두)를 짚어 보기에 충분한 수로 잡았다(사용자 결정 2026-12-05, 12/5 VAmPI 체인
// 진단 모델이 추측 경로 3곳씩 404·405를 받아 두 계정이 잠긴 일).
const MaxEndpointRejections = 10

// 전송 결과·판정(§3 transport·outcome).
const (
	TransportSent      = "sent"
	TransportNotSent   = "not_sent"
	TransportUnknown   = "result_unknown"
	OutcomeSucceeded   = "succeeded"
	OutcomeUnconfirmed = "unconfirmed"
	OutcomeFailed      = "failed"
	OutcomeNotSent     = "not_sent"
	OutcomeUnknown     = "result_unknown"
)

// 세션 자리(§3 session_source).
const (
	SourceSetCookie = "set_cookie"
	SourceJSONField = "json_field"
	SourceHeader    = "header"
	SourceContinued = "continued"
	SourceNone      = "none"
)

// 뒤 요청 신호(§4 followup)와 대조 출처.
const (
	FollowupContrast    = "authenticated_contrast"
	FollowupNoLoginForm = "no_login_form"
	FollowupLoginForm   = "login_form"
	FollowupNone        = "none"
	ContrastObserved    = "observed"
	ContrastProbe       = "probe"
)

// 보내기 전 거부 사유다. 그 요청만 실패하고 회차는 계속한다.
const (
	RefusalExhausted = "login_attempts_exhausted"
	RefusalPending   = "login_verification_pending"
	// RefusalContextInUse는 같은 브라우저 문맥에 다른 등록 계정이 이미 로그인해 있어 막은 로그인이다. 계정을 바꾸려면 새
	// 문맥을 연다(쿠키가 섞이면 어느 계정 세션을 실었는지 가를 수 없다).
	RefusalContextInUse = "browser_account_in_use"
	// RefusalHistoryUnavailable은 앞 단계(탐색)의 로그인 기록을 넘겨받지 못해 회차 공통 연속 실패 수를 알 수 없어 막은
	// 로그인이다. 상한을 지킬 수 없으면 로그인만 보내지 않고 일반 요청은 계속한다(#969 동찬 리뷰 P2).
	RefusalHistoryUnavailable = "login_history_unavailable"
	// RefusalPasswordUnregistered는 등록 계정 아이디에 등록된 비밀번호가 아닌 값을 실은 로그인이다. 보내지 않고 연속 실패 수에도
	// 세지 않는다. 모델이 틀린 비밀번호로 등록 아이디를 상한까지 막아 확정 단계 프로그램 재로그인(등록 비밀번호)까지 막는
	// 일을 없앤다(12/3 최종 체인 VAmPI, 사용자 결정 2026-12-03). 등록 안 된 아이디의 로그인은 그대로 보낸다.
	RefusalPasswordUnregistered = "login_password_unregistered"
	// RefusalEndpointRejections는 같은 계정(등록 비밀번호)·같은 아이디(등록 안 된 아이디)의 로그인 요청이 404·405를
	// MaxEndpointRejections번 받아 막은 로그인이다(§5). 연속 실패 상한과 따로 센다.
	RefusalEndpointRejections = "login_endpoint_rejections_exhausted"
)

// 화면 계정 상태(§4 account_auth). not_attempted·unconfirmed는 모델 로그인에서 새로 생긴 값이다.
const (
	AuthNotAttempted  = "not_attempted"
	AuthAuthenticated = "authenticated"
	AuthNotSent       = "not_sent"
	AuthLoginFailed   = "login_failed"
	AuthUnconfirmed   = "unconfirmed"
	AuthResultUnknown = "result_unknown"
)

// 탐색 쓰기 예외의 계정별 상태(§2-2).
const (
	StateLoggedOut = "logged_out"
	StateVerifying = "verifying"
	StateLoggedIn  = "logged_in"
)

const (
	maxSessionNames     = 16
	maxOpenedPerAttempt = 64
	maxAnonURLs         = 4096
	// maxAnonCookieValues는 세션 없는 응답이 준 쿠키 이름·값을 세는 표의 상한이다. 다 차면 새 값은 세지 않는다(이미 센 값은
	// 계속 센다). 세션 없는 요청마다 새 세션 쿠키를 주는 대상(saveUninitialized)은 값마다 한 번씩이라 공통 쿠키가 아니다.
	maxAnonCookieValues = 4096
	maxRecentBodies     = 32
	// MaxObservedBodyBytes는 경계가 판정기에 넘기는 응답 본문 앞부분 상한이다(로그인 화면·토큰 칸 판정용).
	MaxObservedBodyBytes = 64 << 10
	maxRecentBodyBytes   = 64 << 10
	maxSentAsPrefix      = 16
	// maxSentAsCookieName은 토큰을 값 그대로 실은 쿠키 이름의 길이 상한이다(`Cookie:<이름>=` 행 칸 크기). 이름이 더 길면
	// 그 쿠키로는 전달 방식을 적지 않는다.
	maxSentAsCookieName = 64
)

var ErrConfig = errors.New("loginattempt: invalid config")

// Row는 시도 한 행이다(§3). 비밀번호·세션 값·응답 본문은 넣지 않는다.
type Row struct {
	Schema               string           `json:"schema"`
	AttemptRef           string           `json:"attempt_ref"`
	RunRef               string           `json:"run_ref"`
	Stage                string           `json:"stage"`
	Actor                string           `json:"actor"`
	TransportRef         string           `json:"transport_ref"`
	At                   string           `json:"at"`
	AccountLabel         string           `json:"account_label"`
	Identifier           string           `json:"identifier"`
	PasswordRegistered   bool             `json:"password_registered"`
	Method               string           `json:"method"`
	Path                 string           `json:"path"`
	QueryKeys            []string         `json:"query_keys"`
	Format               string           `json:"format"`
	WriteException       bool             `json:"write_exception"`
	IdentifierField      string           `json:"identifier_field"`
	PasswordField        string           `json:"password_field"`
	OtherFields          []string         `json:"other_fields"`
	FieldsFromResponse   []string         `json:"fields_from_response"`
	FieldSources         []RowFieldSource `json:"field_sources,omitempty"`
	SourceUnresolved     bool             `json:"source_unresolved,omitempty"`
	Status               int              `json:"status"`
	Transport            string           `json:"transport"`
	Refusal              string           `json:"refusal"`
	RedirectPath         string           `json:"redirect_path"`
	LoginFormReturned    bool             `json:"login_form_returned"`
	SessionSource        string           `json:"session_source"`
	SessionNames         []string         `json:"session_names"`
	SessionSeenAnonymous []string         `json:"session_seen_anonymous"`
	SessionSentAs        string           `json:"session_sent_as"`
	Followup             string           `json:"followup"`
	ContrastSource       string           `json:"contrast_source"`
	ContrastProbes       int              `json:"contrast_probes"`
	SessionEnded         bool             `json:"session_ended"`
	Outcome              string           `json:"outcome"`
	ConsecutiveFailures  int              `json:"consecutive_failures"`
	// EndpointRejected는 로그인 응답이 404·405였다는 뜻이다. failed로 남기되 연속 실패에 세지 않는다(§4·§5).
	EndpointRejected bool `json:"endpoint_rejected"`
	// MethodFrom은 프로그램 확정 단계 로그인이 형제 검증 방법을 빌렸을 때 그 방법의 계정 라벨이다(learnedlogin.Row와 같은 칸,
	// 계약 model-login-attempts §6-2). 모델 로그인 행에는 없다. 같은 파일을 읽는 엄격한 판독기가 이 칸을 모르는 칸으로 거부하지 않게 둔다.
	MethodFrom string `json:"method_from,omitempty"`
}

// RowFieldSource는 동적 로그인 필드의 관찰 위치만 기록하고 값은 기록하지 않는다.
// SourceRef는 이번 회차의 별도 GET 관찰을 가리킨다.
type RowFieldSource struct {
	Destination  string `json:"destination"`
	SourceMethod string `json:"source_method"`
	SourcePath   string `json:"source_path"`
	SourceType   string `json:"source_type"`
	SourceField  string `json:"source_field"`
	SourceRef    string `json:"source_ref"`
	SourceStatus int    `json:"source_status"`
}

// Config는 회차·단계 하나의 판정기 설정이다.
type Config struct {
	RunRef string
	Stage  string
	Actor  string
	// Origin은 승인 origin이다. 리다이렉트가 같은 origin인지 가리는 데만 쓴다.
	Origin   *url.URL
	Accounts []Account
	// MaxConsecutiveFailures는 아이디별 연속 실패 상한이다(§5, 기본 3은 사용자 결정 2026-11-26).
	MaxConsecutiveFailures int
	// MaxContrastProbes는 시도마다 보내는 프로그램 대조 요청 URL 수 상한이다(§4, 기본 3).
	MaxContrastProbes int
	// TokenMinBytes는 응답 JSON·헤더 값을 세션 토큰 후보로 볼 최소 길이다(계약 밖 해석, 설정값).
	TokenMinBytes int
	// Exception은 이 단계에서 §2-2 탐색 쓰기 예외를 쓰는지다(탐색 단계만).
	Exception bool
	Now       func() time.Time
	// Sink는 행이 바뀔 때마다 받는다. 판정기 잠금 안에서 부르므로 판정기를 다시 부르지 않는다.
	Sink func(Row)
	// OnSucceeded는 등록 계정 라벨의 시도가 성공한 순간 그 세션을 실어 보낼 헤더(Cookie 또는 토큰 헤더)로 받는다. 값은
	// 회차 메모리에만 둔다(세션 저장소·확정 단계 계정 결속). 판정기 잠금 안에서 부른다.
	OnSucceeded func(label string, session http.Header)
	// OnProbe는 보낼 프로그램 대조 요청이 새로 쌓였을 때 부른다(NextProbe로 꺼낸다). 판정기 잠금 안에서 부르므로 막지 않는
	// 알림만 한다.
	OnProbe func()
	// HistoryUnavailable은 앞 단계 기록을 넘겨받지 못했다는 뜻이다. 그러면 모든 로그인 시도를 보내기 전에 막는다.
	HistoryUnavailable bool
	// OnAccountLocked는 등록 계정이 이번 실행에서 처음 잠긴 순간(연속 실패 상한 또는 404·405 거절 상한) 부른다
	// (AccountAvailability). 판정기 잠금 안에서 부르므로 막지 않는 알림만 한다.
	OnAccountLocked func()
}

type observation struct {
	key    string
	path   string
	status int
	loc    string
	seq    int
	probe  bool
	// loginForm은 응답이 로그인 화면(HTML에 비밀번호 입력 칸)이라는 뜻이다. 세션을 실은 응답이 로그인 화면이면 열림이 아니다.
	loginForm bool
	// cookies는 이 요청이 세션 시도의 값 그대로 실은 그 시도의 쿠키 이름이다(대조를 세운 요청이 실제로 쓴 이름).
	cookies []string
}

type attempt struct {
	row Row
	// context는 시도가 나온 브라우저 문맥이고, detached는 그 문맥이 닫혀 이 시도의 세션이 더는 그 저장소에 없다는 뜻이다.
	context     string
	detached    bool
	order       int
	cand        Candidate
	exception   bool
	priorState  string
	done        bool
	seeded      bool
	cookies     map[string]string
	tokens      []token
	opened      []observation
	contrastKey string
	successSeq  int
	// confirmedCookies는 성공 대조를 세운 요청이 실제로 실은 쿠키 이름이다. 같은 모양 다시 로그인 세션 귀속은 이 이름만
	// 물려준다(#1120 동찬 리뷰 P2: 로그인 응답에 같이 온 비인증 쿠키 theme 하나만 실린 요청이 계정에 귀속됐다).
	confirmedCookies []string
	// probed는 이 시도가 대조 요청을 보낸 URL(질의 값까지)이고 probedPaths는 그 경로다. waiting은 대조 요청을 넣었지만
	// 아직 결과(ProbeDone)를 받지 못한 수다.
	probed      map[string]bool
	probedPaths map[string]bool
	waiting     int
	last        []byte
}

// Probe는 프로그램 대조 요청 하나다(§4). 모델이 이 세션으로 이미 GET한 정확한 URL을 세션 없이 다시 연다.
type Probe struct {
	Path     string
	RawQuery string
	attempt  *attempt
}

func (p Probe) URLKey() string { return urlKey(p.Path, p.RawQuery) }

// Plan은 보내기 전 판정이다. Refusal이 있으면 보내지 않는다(행은 이미 남겼다).
type Plan struct {
	Login     bool
	Exception bool
	Refusal   string
	attempt   *attempt
	// account·failures는 거부한 시도의 계정 라벨과 그때 연속 실패 수다(Result가 돌려준다). 보낸 시도는 attempt 행에서 읽는다.
	account  string
	failures int
}

// Result는 로그인 시도 하나의 지금 판정이다. 시도를 보낸 Worker에게 그대로 돌려준다(사용자 결정 2026-12-01: 12/1 NodeGoat
// 회차에서 판정기는 실패로 봤는데 모델은 "로그인 성공"으로 사실에 적었다). 아이디·비밀번호·세션 값은 싣지 않는다.
type Result struct {
	// Account는 등록 계정 라벨이다. 등록 계정에 귀속되지 않은 시도는 빈 값이다.
	Account string
	// Outcome은 §3 outcome(succeeded·unconfirmed·failed·not_sent·result_unknown)이다. 응답 직후에는 failed 아니면
	// unconfirmed이고, 대조가 끝나면 succeeded·failed로 바뀐다(이 값은 부른 순간의 값).
	Outcome string
	// Refusal은 보내지 않은 까닭(§5 거부 사유)이다.
	Refusal string
	// ConsecutiveFailures는 이 아이디의 연속 실패 수다(상한 MaxConsecutiveFailures).
	ConsecutiveFailures int
}

// Result는 Prepare가 돌려준 계획의 지금 판정이다. 로그인 시도가 아니면 거짓이다.
func (t *Tracker) Result(p Plan) (Result, bool) {
	if t == nil || !p.Login {
		return Result{}, false
	}
	if p.Refusal != "" {
		return Result{Account: p.account, Outcome: OutcomeNotSent, Refusal: p.Refusal, ConsecutiveFailures: p.failures}, true
	}
	if p.attempt == nil {
		return Result{}, false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	row := p.attempt.row
	return Result{Account: row.AccountLabel, Outcome: row.Outcome, Refusal: row.Refusal, ConsecutiveFailures: row.ConsecutiveFailures}, true
}

// Tracker는 회차·단계 하나의 로그인 시도 판정기다. 세션 값과 질의 값은 이 메모리에만 있고 회차가 끝나면 버린다.
type Tracker struct {
	mu       sync.Mutex
	cfg      Config
	attempts []*attempt
	failures map[string]int
	// rejections는 로그인 요청이 404·405를 받은 수다(MaxEndpointRejections). 키는 rejectionKey다.
	rejections  map[string]int
	state       map[string]string
	loginPaths  map[string]bool
	anon        map[string][]observation
	anonCookies map[string]bool
	// anonCookieValues는 세션 없는 응답이 준 쿠키 이름·값별 횟수다(쿠키 세션 귀속에서 공통 쿠키를 거르려고). 값은 메모리에만 둔다.
	anonCookieValues map[cookieValue]int
	sessionHeaders   map[string]bool
	recent           []recentBody
	recentSources    []sourceResponse
	pending          []Probe
	obsSeq           int
	n                int
	// everAuthenticated는 이번 실행(앞 단계 기록 포함)에서 성공한 로그인이 한 번이라도 있었던 등록 계정 라벨이다. 뒤에 잠기거나
	// 세션이 끝나도 지우지 않는다. lockedSeen은 잠김을 이미 알린 계정 라벨이다.
	everAuthenticated map[string]bool
	lockedSeen        map[string]bool
	// changed는 어느 시도의 outcome이 바뀌면 닫고 새로 만드는 알림이다(Changed). 미확인 세션으로 앞서 보낸 진단 요청의 계정
	// 귀속을 그 로그인이 성공으로 확인될 때까지 기다리는 쪽이 쓴다(e2proxy Config.SentAccountChanged).
	changed chan struct{}
}

func New(cfg Config) (*Tracker, error) {
	if cfg.RunRef == "" || cfg.Stage == "" || cfg.MaxConsecutiveFailures <= 0 || cfg.MaxContrastProbes < 0 || cfg.TokenMinBytes <= 0 || cfg.Origin == nil {
		return nil, ErrConfig
	}
	if cfg.Actor == "" {
		cfg.Actor = ActorModel
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Tracker{cfg: cfg, everAuthenticated: map[string]bool{}, lockedSeen: map[string]bool{}, failures: map[string]int{}, rejections: map[string]int{}, state: map[string]string{}, loginPaths: map[string]bool{},
		anon: map[string][]observation{}, anonCookies: map[string]bool{}, anonCookieValues: map[cookieValue]int{},
		sessionHeaders: map[string]bool{}, changed: make(chan struct{})}, nil
}

// Changed는 지금 뒤로 어느 로그인 시도의 outcome이 처음 바뀔 때 닫히는 채널이다. 채널을 먼저 받고 상태(AccountOf·SessionOf)를
// 본 뒤 기다려야 그 사이 바뀐 것을 놓치지 않는다.
func (t *Tracker) Changed() <-chan struct{} {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.changed
}

func urlKey(p, rawQuery string) string {
	if rawQuery == "" {
		return p
	}
	return p + "?" + rawQuery
}

func queryKeys(rawQuery string) []string {
	values, err := url.ParseQuery(rawQuery)
	if err != nil && len(values) == 0 {
		return []string{}
	}
	out := []string{}
	for k := range values {
		out = appendName(out, k)
	}
	sort.Strings(out)
	return out
}

// Prepare는 보내기 전에 요청을 판정한다. writeAllowed는 회차 쓰기 승인 범위가 이 요청을 이미 허용하는지다.
// 로그인 시도가 아니면 빈 Plan이다. 로그인 시도인데 Refusal이 있으면 보내지 않는다.
func (t *Tracker) Prepare(req Request, writeAllowed bool) Plan {
	t.mu.Lock()
	defer t.mu.Unlock()
	cand, ok := Classify(req.Method, req.ContentType, req.Body, t.cfg.Accounts, t.fromResponseLocked)
	if !ok {
		return Plan{}
	}
	t.n++
	a := &attempt{order: t.n, cand: cand, probed: map[string]bool{}, probedPaths: map[string]bool{}, context: req.Context}
	a.row = Row{Schema: Schema, AttemptRef: t.cfg.Stage + "-" + itoa(t.n), RunRef: t.cfg.RunRef, Stage: t.cfg.Stage, Actor: t.cfg.Actor, TransportRef: req.TransportRef,
		At: t.cfg.Now().UTC().Format(time.RFC3339Nano), AccountLabel: cand.AccountLabel, Identifier: cand.Identifier,
		PasswordRegistered: cand.PasswordRegistered, Method: req.Method, Path: cleanPath(req.Path), QueryKeys: queryKeys(req.RawQuery),
		Format: cand.Format, IdentifierField: cand.IdentifierField, PasswordField: cand.PasswordField,
		OtherFields: nonNil(cand.OtherFields), FieldsFromResponse: nonNil(cand.FieldsFromResponse),
		SessionNames: []string{}, SessionSeenAnonymous: []string{}, Followup: FollowupNone}
	for _, name := range cand.FieldsFromResponse {
		if source, ok := t.fieldSourceLocked(req, name, cand.otherValues[name]); ok {
			a.row.FieldSources = append(a.row.FieldSources, source)
		} else if t.responseFromOtherPathLocked(cand.otherValues[name], cleanPath(req.Path)) {
			a.row.SourceUnresolved = true
		}
	}
	// V2 방법은 발급 GET 한 건만 재현한다. 부분 또는 혼합 출처는 유효한 이력 행으로
	// 남기되 재현 방법으로 만들지 않는다.
	if len(a.row.FieldSources) > 0 {
		if len(a.row.FieldSources) != len(cand.FieldsFromResponse) {
			a.row.SourceUnresolved = true
		} else {
			first := a.row.FieldSources[0]
			for _, source := range a.row.FieldSources[1:] {
				if source.SourcePath != first.SourcePath || source.SourceRef != first.SourceRef ||
					source.SourceType != first.SourceType || source.SourceStatus != first.SourceStatus {
					a.row.SourceUnresolved = true
					break
				}
			}
		}
		if a.row.SourceUnresolved {
			a.row.FieldSources = nil
		}
	}
	t.attempts = append(t.attempts, a)
	if t.cfg.HistoryUnavailable {
		t.refuseLocked(a, RefusalHistoryUnavailable)
		return Plan{Login: true, Refusal: RefusalHistoryUnavailable, account: cand.AccountLabel, failures: t.failures[cand.Identifier]}
	}
	if cand.passwordUnregistered {
		t.refuseLocked(a, RefusalPasswordUnregistered)
		return Plan{Login: true, Refusal: RefusalPasswordUnregistered, account: cand.AccountLabel, failures: t.failures[cand.Identifier]}
	}
	if t.rejections[rejectionKey(cand.Pair, cand.AccountLabel, cand.Identifier)] >= MaxEndpointRejections {
		t.refuseLocked(a, RefusalEndpointRejections)
		return Plan{Login: true, Refusal: RefusalEndpointRejections, account: cand.AccountLabel, failures: t.failures[cand.Identifier]}
	}
	if t.failures[cand.Identifier] >= t.cfg.MaxConsecutiveFailures {
		t.refuseLocked(a, RefusalExhausted)
		return Plan{Login: true, Refusal: RefusalExhausted, account: cand.AccountLabel, failures: t.failures[cand.Identifier]}
	}
	if req.Context != "" && cand.AccountLabel != "" && t.contextHeldLocked(req.Context, cand.AccountLabel) {
		t.refuseLocked(a, RefusalContextInUse)
		return Plan{Login: true, Refusal: RefusalContextInUse, account: cand.AccountLabel, failures: t.failures[cand.Identifier]}
	}
	plan := Plan{Login: true, attempt: a}
	if t.cfg.Exception && !writeAllowed && cand.Pair {
		switch st := t.stateLocked(cand.AccountLabel); st {
		case StateVerifying:
			t.refuseLocked(a, RefusalPending)
			return Plan{Login: true, Refusal: RefusalPending, account: cand.AccountLabel, failures: t.failures[cand.Identifier]}
		case StateLoggedOut:
			// 그 계정의 확인된 세션 값을 실은 요청은 로그인됨으로 보고 예외를 주지 않는다. 브라우저 문맥을 바꿔 상태가 '로그인
			// 안 됨'이 돼도 직접 요청(curl)은 그 세션을 들고 있을 수 있다(사용자 결정 2026-11-26). 상태는 바꾸지 않는다(세션
			// 없는 새 브라우저 문맥의 로그인은 예외를 받는다).
			if t.carriesConfirmedLocked(req.Header, cand.AccountLabel) {
				break
			}
			a.exception, a.priorState = true, st
			a.row.WriteException = true
			t.state[cand.AccountLabel] = StateVerifying
			plan.Exception = true
		}
	}
	return plan
}

// contextHeldLocked는 같은 문맥에서 다른 등록 계정이 로그인 중이거나(응답 대기) 로그인해 있는지(성공·확인 안 됨) 본다.
// 실패·미전송·결과 불명 시도와 닫힌 문맥의 시도는 세지 않는다.
func (t *Tracker) contextHeldLocked(context, label string) bool {
	for _, a := range t.attempts {
		if a.detached || a.seeded || a.context != context || a.cand.AccountLabel == "" || a.cand.AccountLabel == label {
			continue
		}
		if !a.done || a.row.Outcome == OutcomeSucceeded || a.row.Outcome == OutcomeUnconfirmed {
			return true
		}
	}
	return false
}

// ResetContext는 브라우저 문맥 하나를 닫았을 때 부른다. 그 문맥에서 로그인한 계정의 세션은 저장소에서 사라졌으므로
// 예외 상태를 '로그인 안 됨'으로 돌려 다시 로그인할 수 있게 한다. 저장해 둔 세션을 새 문맥에 다시 싣는 구현이면 이것을
// 부르지 않고 그 계정을 '로그인됨'으로 둔다(사용자 결정 2026-11-26, 만료가 확인되면 그때 '로그인 안 됨').
func (t *Tracker) ResetContext(context string) {
	if context == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	kept := t.recentSources[:0]
	for _, source := range t.recentSources {
		if source.context != context {
			kept = append(kept, source)
		}
	}
	t.recentSources = kept
	for _, a := range t.attempts {
		if a.context != context || a.detached || a.seeded {
			continue
		}
		a.detached = true
		if t.cfg.Exception && a.cand.AccountLabel != "" {
			t.state[a.cand.AccountLabel] = StateLoggedOut
		}
	}
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func (t *Tracker) stateLocked(label string) string {
	if st, ok := t.state[label]; ok {
		return st
	}
	return StateLoggedOut
}

func (t *Tracker) refuseLocked(a *attempt, reason string) {
	a.row.Transport, a.row.Outcome, a.row.Refusal = TransportNotSent, OutcomeNotSent, reason
	a.row.ConsecutiveFailures = t.failures[a.cand.Identifier]
	a.done = true
	t.emitLocked(a)
}

// NotSent는 로그인 시도가 다른 경계 규칙(범위·메서드·예산 등)으로 보내지지 않았을 때 부른다. transportRef는 그 거부를 남긴
// 경계·E② 기록 참조다(비면 Prepare 때 값을 둔다). 예외로 바꾼 상태는 되돌린다.
func (t *Tracker) NotSent(p Plan, transportRef, reason string) {
	if p.attempt == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	a := p.attempt
	if transportRef != "" {
		a.row.TransportRef = transportRef
	}
	if a.exception {
		t.state[a.cand.AccountLabel] = a.priorState
	}
	t.refuseLocked(a, reason)
}

// Unknown은 보냈는지·응답을 모를 때 부른다. 자동으로 다시 보내지 않는다. 예외 상태는 꺼짐(로그인됨) 쪽으로 둔다.
func (t *Tracker) Unknown(p Plan, transportRef string) {
	if p.attempt == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	a := p.attempt
	a.row.TransportRef, a.row.Transport, a.row.Outcome = transportRef, TransportUnknown, OutcomeUnknown
	a.row.ConsecutiveFailures = t.failures[a.cand.Identifier]
	a.done = true
	if a.exception {
		t.state[a.cand.AccountLabel] = StateLoggedIn
	}
	t.emitLocked(a)
}

// Complete는 로그인 시도의 응답을 받은 뒤 부른다(§4 로그인 응답의 실패 신호·세션 자리).
func (t *Tracker) Complete(p Plan, transportRef string, req Request, resp Response) {
	if p.attempt == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	a := p.attempt
	now := t.cfg.Now()
	a.done = true
	a.row.TransportRef, a.row.Transport, a.row.Status = transportRef, TransportSent, resp.Status
	loginPath := cleanPath(req.Path)
	t.loginPaths[loginPath] = true
	a.row.RedirectPath = redirectPath(t.cfg.Origin, loginPath, resp)
	a.row.LoginFormReturned = hasPasswordInput(resp) || a.row.RedirectPath != "" && a.row.RedirectPath == loginPath
	cookies := newCookies(resp, now)
	tokens := append(jsonTokens(resp.Body, t.cfg.TokenMinBytes), headerTokens(resp.Header, t.cfg.TokenMinBytes)...)
	// 응답이 되돌려 준 아이디·비밀번호는 세션이 아니다.
	kept := tokens[:0]
	for _, tk := range tokens {
		if tk.value != a.cand.password && tk.value != a.cand.Identifier {
			kept = append(kept, tk)
		}
	}
	tokens = kept
	switch {
	case len(cookies) > 0:
		a.row.SessionSource = SourceSetCookie
		a.cookies = cookies
		a.row.SessionNames = sortedKeys(cookies)
		for _, name := range a.row.SessionNames {
			if t.anonCookies[name] {
				a.row.SessionSeenAnonymous = append(a.row.SessionSeenAnonymous, name)
			}
		}
	case len(tokens) > 0:
		a.row.SessionSource = tokens[0].source
		a.row.SessionNames = tokenNames(tokens, tokens[0].source)
	default:
		if continued := requestCookies(req.Header); len(continued) > 0 {
			a.row.SessionSource = SourceContinued
			a.cookies = continued
			a.row.SessionNames = sortedKeys(continued)
		} else {
			a.row.SessionSource = SourceNone
		}
	}
	a.tokens = tokens
	t.rememberLocked(req.Path, resp.Body)
	// 404·405는 자격을 확인하기 전 거절이라 실패로 남기되 연속 실패에 세지 않고, 계정(등록 비밀번호)·아이디의 거절 수를 센다.
	a.row.EndpointRejected = endpointRejected(resp.Status)
	if a.row.EndpointRejected {
		t.rejections[rejectionKey(a.cand.Pair, a.cand.AccountLabel, a.cand.Identifier)]++
	}
	failed := resp.Status >= 400 || a.row.SessionSource == SourceNone || a.row.LoginFormReturned
	if failed {
		t.setOutcomeLocked(a, OutcomeFailed)
	} else {
		t.setOutcomeLocked(a, OutcomeUnconfirmed)
		// 실패가 분명하지 않으면 대조 전이라도 예외는 끈다(§2-2, 팀 합의 2026-11-26).
		if t.cfg.Exception && a.cand.AccountLabel != "" {
			t.state[a.cand.AccountLabel] = StateLoggedIn
		}
	}
	// 결과가 바뀐 이 행을 다른 시도의 갱신보다 먼저 남긴다. 기록 순서가 실패 수가 바뀐 순서와 같아야 다음 단계가 Seed로 같은
	// 수를 이어받는다(#969 동찬 리뷰 P2).
	t.emitLocked(a)
	t.reevaluateLocked()
	t.emitLocked(a)
}

// rejectionKey는 404·405 거절 수의 키다. 등록 계정의 등록 비밀번호 로그인은 계정 라벨, 그 밖은 아이디(아이디 칸이 없으면 빈
// 아이디 하나로 묶음, 연속 실패와 같음)로 센다. 두 이름 공간이 섞이지 않게 접두를 붙인다.
func rejectionKey(pair bool, label, identifier string) string {
	if pair {
		return "account:" + label
	}
	return "identifier:" + identifier
}

// endpointRejected는 로그인 응답 상태가 경로·메서드 거절(404·405)인지다.
func endpointRejected(status int) bool {
	return status == http.StatusNotFound || status == http.StatusMethodNotAllowed
}

func tokenNames(tokens []token, source string) []string {
	out := []string{}
	for _, tk := range tokens {
		if tk.source == source {
			out = appendName(out, tk.name)
		}
	}
	sort.Strings(out)
	return out
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = appendName(out, k)
	}
	sort.Strings(out)
	return out
}

func (t *Tracker) setOutcomeLocked(a *attempt, outcome string) {
	if a.row.Outcome == outcome {
		return
	}
	a.row.Outcome = outcome
	close(t.changed)
	t.changed = make(chan struct{})
	switch outcome {
	case OutcomeFailed:
		if !a.row.EndpointRejected {
			t.failures[a.cand.Identifier]++
		}
		if t.cfg.Exception && a.cand.AccountLabel != "" {
			t.state[a.cand.AccountLabel] = StateLoggedOut
		}
	case OutcomeSucceeded:
		t.failures[a.cand.Identifier] = 0
		if a.cand.AccountLabel != "" {
			t.everAuthenticated[a.cand.AccountLabel] = true
		}
		if t.cfg.OnSucceeded != nil && a.cand.AccountLabel != "" && !a.seeded {
			if h := sessionHeader(a); len(h) > 0 {
				t.cfg.OnSucceeded(a.cand.AccountLabel, h)
			}
		}
	}
	a.row.ConsecutiveFailures = t.failures[a.cand.Identifier]
	t.noteLocksLocked()
}

// sessionHeader는 성공한 시도의 세션을 뒤 요청이 실어 보낸 방식 그대로 헤더로 만든다. 쿠키는 이름 순으로 붙인다.
func sessionHeader(a *attempt) http.Header {
	h := http.Header{}
	if a.row.SessionSentAs == "cookie" && len(a.cookies) > 0 {
		parts := make([]string, 0, len(a.cookies))
		for _, name := range sortedKeys(a.cookies) {
			parts = append(parts, name+"="+a.cookies[name])
		}
		h.Set("Cookie", strings.Join(parts, "; "))
		return h
	}
	name, prefix, ok := strings.Cut(a.row.SessionSentAs, ":")
	if !ok || name == "" {
		return nil
	}
	value, ok := sessionToken(a)
	if !ok {
		return nil
	}
	h.Set(name, prefix+value)
	return h
}

// sessionToken은 성공 대조에서 확인한 세션 자리(session_source·session_names)의 토큰 값이다.
func sessionToken(a *attempt) (string, bool) {
	for _, tk := range a.tokens {
		if tk.source == a.row.SessionSource && (len(a.row.SessionNames) == 0 || a.row.SessionNames[0] == tk.name) {
			return tk.value, true
		}
	}
	return "", false
}

// cookieTokenSentAs는 토큰을 쿠키 name의 값 그대로 실은 전달 방식이다(`Cookie:<이름>=`).
func cookieTokenSentAs(name string) string { return "Cookie:" + name + "=" }

// tokenCookieOf는 `Cookie:<이름>=` 전달 방식의 쿠키 이름이다. 다른 모양(쿠키 값 안에 토큰이 섞인 접두 등)이면 false다.
func tokenCookieOf(sentAs string) (string, bool) {
	header, prefix, ok := strings.Cut(sentAs, ":")
	if !ok || http.CanonicalHeaderKey(header) != "Cookie" {
		return "", false
	}
	name, rest, ok := strings.Cut(prefix, "=")
	if !ok || name == "" || rest != "" || strings.ContainsAny(name, "; ") {
		return "", false
	}
	return name, true
}

// sentTokenAsLocked는 sentTokenAs에 더해, 쿠키로 실은 토큰이면 그 이름·값이 공통 쿠키(sharedCookieLocked: 다른 계정 로그인도
// 받았거나 세션 없는 응답이 여러 번 준 값)가 아니어야 한다(계약 §3 공통 쿠키는 귀속에 쓰지 않음, Codex Blue P2).
func (t *Tracker) sentTokenAsLocked(a *attempt, h sentView, sentAs, value string) bool {
	if name, ok := tokenCookieOf(sentAs); ok && t.sharedCookieLocked(a, name, value) {
		return false
	}
	return sentTokenAs(h, sentAs, value)
}

// sentTokenAs는 토큰 값 value가 전달 방식 sentAs로 정확히 실렸는지 본다. 쿠키로 실은 토큰은 그 이름 쿠키의 값만 본다:
// Cookie 헤더 전체는 다른 쿠키가 붙거나 순서가 바뀌면 달라진다(qwen4 3차 탐색에서 B 세션 요청이 하나도 귀속되지 않음, 12/15).
// 헤더로 실은 토큰은 그 헤더 값이 접두+토큰과 정확히 같아야 한다.
func sentTokenAs(h sentView, sentAs, value string) bool {
	if name, ok := tokenCookieOf(sentAs); ok {
		return h.cookieIs(name, value)
	}
	header, prefix, ok := strings.Cut(sentAs, ":")
	return ok && header != "" && h.headerHas(header, prefix+value)
}

// AccountOf는 요청 헤더가 실은 세션이 성공한 등록 계정 로그인의 것이면 그 라벨을 준다. 둘 이상의 계정 세션이 맞거나
// 성공하지 않은 세션이면 빈 값이다(모르면 귀속하지 않는다).
//
// 같은 계정이 같은 로그인 모양으로 다시 로그인해 받은 미확인 세션도, 앞선 성공 로그인이 확인한 실리는 방식 그대로 실렸으면
// 그 계정으로 귀속한다(inheritsConfirmedLocked, 사용자 결정 2026-12-04). 12/3 체인에서 모델이 스크립트마다 다시 로그인해
// 진단 로그인이 대부분 미확인(VAmPI 53/75·crAPI 50/56)이었고, 그 세션으로 보낸 요청이 계정에 붙지 않아 IDOR 근거(#1111)를
// 놓쳤다. 귀속에만 쓰고 그 시도의 outcome·계정 상태 표·대조 요청·실패 수는 바꾸지 않는다.
func (t *Tracker) AccountOf(h http.Header) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.accountOfLocked(newRawSent(h))
}

func (t *Tracker) accountOfLocked(h sentView) string {
	label := ""
	for _, a := range t.attempts {
		if a.seeded || a.cand.AccountLabel == "" {
			continue
		}
		switch {
		case a.row.Outcome == OutcomeSucceeded && t.carriesSessionLocked(a, h):
		case a.row.Outcome == OutcomeUnconfirmed && t.inheritsConfirmedLocked(a, h):
		default:
			continue
		}
		if label != "" && label != a.cand.AccountLabel {
			return ""
		}
		label = a.cand.AccountLabel
	}
	return label
}

// SessionUse는 요청 하나가 실은 등록 계정 세션의 귀속이다(docs/contracts/multi-account-authorization.md §3). 계정별 탐색
// 범위를 셀 때 쓴다. 판정 근거가 아니라 관찰 집계다.
type SessionUse struct {
	// Label은 요청이 실은 세션의 등록 계정 라벨이다. 계정 세션이 없거나 등록 밖 아이디의 세션이면 빈 값이다.
	Label string
	// Confirmed는 AccountOf가 이 요청을 Label 계정으로 귀속한다는 뜻이다(AccountOf와 같은 기준): 성공(authenticated_contrast)한
	// 로그인 세션을 확인한 방식 그대로 실었거나, 같은 계정의 같은 모양 다시 로그인 세션을 그 방식으로 실었다.
	Confirmed bool
	// Mixed는 한 요청이 서로 다른 등록 계정의 세션을 함께 실었다는 뜻이다. 이때 Label은 비어 있다(어느 계정에도 귀속하지 않음).
	Mixed bool
}

// SessionOf는 요청 헤더가 실은 등록 계정 세션을 찾는다. 실패하지 않고 보낸 로그인(성공·미확인)의 쿠키 값이나 토큰 값이
// 그대로 실렸으면 그 계정이다. 두 계정 이상이 맞으면 Mixed다. 실패·결과 불명·미전송 시도의 세션은 보지 않는다.
// Label은 집계용이라 AccountOf보다 넓게 잡고(미확인 세션도 셈), Confirmed는 AccountOf 판정을 그대로 쓴다.
func (t *Tracker) SessionOf(h http.Header) SessionUse {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.sessionOfLocked(newRawSent(h))
}

// SessionOfDigest는 SessionOf와 같되 헤더 원문 대신 그 digest(DigestSent)로 묻는다. 늦은 귀속이 자격 값 원문을 들지 않고
// 로그인 확인 뒤 다시 물을 때 쓴다.
func (t *Tracker) SessionOfDigest(d SentDigest) SessionUse {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.sessionOfLocked(d)
}

func (t *Tracker) sessionOfLocked(h sentView) SessionUse {
	labels := t.carriedLabelsLocked(h)
	switch len(labels) {
	case 0:
		return SessionUse{}
	case 1:
		for label := range labels {
			return SessionUse{Label: label, Confirmed: t.accountOfLocked(h) == label}
		}
	}
	return SessionUse{Mixed: true}
}

// carriedLabelsLocked는 요청이 고유 세션 표지를 실은 등록 계정 라벨이다. 실패하지 않고 보낸 로그인(성공·미확인)만 본다.
func (t *Tracker) carriedLabelsLocked(h sentView) map[string]bool {
	// 같은 값을 두 계정의 로그인 응답이 함께 준 경우(예: 공통 CSRF/테마 쿠키), 그 값만으로는 어느 계정 세션인지
	// 알 수 없다. 계정별 고유 표지만 귀속에 쓴다.
	markers := map[string]map[string]bool{}
	for _, a := range t.attempts {
		if !a.done || a.seeded || a.cand.AccountLabel == "" || a.row.Transport != TransportSent ||
			a.row.Outcome != OutcomeSucceeded && a.row.Outcome != OutcomeUnconfirmed {
			continue
		}
		for _, marker := range t.sessionMarkersLocked(a, h) {
			labels := markers[marker]
			if labels == nil {
				labels = map[string]bool{}
				markers[marker] = labels
			}
			labels[a.cand.AccountLabel] = true
		}
	}
	labels := map[string]bool{}
	for _, owners := range markers {
		if len(owners) != 1 {
			continue
		}
		for label := range owners {
			labels[label] = true
		}
	}
	return labels
}

// sessionMarkersLocked는 요청이 정확하게 실은 세션 표지들이다. 성공한 로그인은 대조 때 확인한 전송 방식만 받고, 미확인
// 로그인은 정확한 쿠키 값·토큰 값(또는 Authorization의 알려진 접두사)만 받는다. 부분 문자열은 받지 않는다. 공통 쿠키
// (sharedCookieLocked: 다른 계정 로그인도 받았거나 세션 없는 응답이 여러 번 준 값)는 계정 표지가 아니라 뺀다.
func (t *Tracker) sessionMarkersLocked(a *attempt, h sentView) []string {
	var out []string
	if a.row.Outcome == OutcomeSucceeded && a.row.SessionSentAs != "cookie" {
		value, ok := sessionToken(a)
		if !ok || !t.sentTokenAsLocked(a, h, a.row.SessionSentAs, value) {
			return nil
		}
		header, prefix, _ := strings.Cut(a.row.SessionSentAs, ":")
		return []string{"header:" + http.CanonicalHeaderKey(header) + "\x00" + prefix + value}
	}
	for name, value := range a.cookies {
		if h.cookieIs(name, value) && !t.sharedCookieLocked(a, name, value) {
			out = append(out, "cookie:"+name+"\x00"+value)
		}
	}
	if a.row.Outcome == OutcomeSucceeded {
		return out
	}
	for _, tk := range a.tokens {
		if h.otherHeaderHas(tk.value) || h.anyNamedHas("Authorization", "Bearer "+tk.value) ||
			h.anyNamedHas("Authorization", "Token "+tk.value) || h.anyCookieIs(tk.value) {
			out = append(out, "token:"+tk.value)
		}
	}
	return out
}

// inheritsConfirmedLocked는 미확인 시도 a의 세션이 요청에 실렸고, 같은 계정이 a보다 먼저 같은 로그인 모양(메서드·경로·본문
// 형식·세션 자리)으로 성공한 로그인이 있으며, a의 세션이 그 성공이 확인한 방식(session_sent_as)으로 실렸는지 본다. 등록
// 비밀번호로 보낸 로그인만 받는다.
func (t *Tracker) inheritsConfirmedLocked(a *attempt, h sentView) bool {
	if !a.done || a.row.Transport != TransportSent || !a.row.PasswordRegistered {
		return false
	}
	for _, s := range t.attempts {
		if s == a || s.seeded || s.order >= a.order || s.row.Outcome != OutcomeSucceeded || !s.row.PasswordRegistered ||
			s.cand.AccountLabel != a.cand.AccountLabel || s.row.Method != a.row.Method || s.row.Path != a.row.Path ||
			s.row.Format != a.row.Format || s.row.SessionSource != a.row.SessionSource || s.row.SessionSentAs == "" {
			continue
		}
		names := s.row.SessionNames
		if s.row.SessionSentAs == "cookie" {
			names = s.confirmedCookies
		}
		if t.carriesSessionAsLocked(a, s.row.SessionSentAs, names, h) {
			return true
		}
	}
	return false
}

// carriesSessionAsLocked는 시도 a의 세션(쿠키·토큰)이 확인된 방식 sentAs와 세션 이름 names(그 성공 시도의 것)로 정확히
// 실렸는지 본다. 쿠키는 성공 대조를 세운 요청이 실은 이름(names) 가운데 공통 쿠키(sharedCookieLocked)를 뺀 이름이 모두 a의 값
// 그대로 실려야 한다. 남는 이름이 없으면(빈 목록·모두 공통) 귀속하지 않는다. 토큰은 확인한 헤더 이름·접두와 정확한 값이다.
func (t *Tracker) carriesSessionAsLocked(a *attempt, sentAs string, names []string, h sentView) bool {
	if sentAs == "cookie" {
		own := 0
		for _, name := range names {
			value, ok := a.cookies[name]
			if ok && t.sharedCookieLocked(a, name, value) {
				continue
			}
			if !ok || !h.cookieIs(name, value) {
				return false
			}
			own++
		}
		return own > 0
	}
	if header, _, ok := strings.Cut(sentAs, ":"); !ok || header == "" || len(names) == 0 {
		return false
	}
	for _, tk := range a.tokens {
		if tk.source != a.row.SessionSource || tk.name != names[0] {
			continue
		}
		if t.sentTokenAsLocked(a, h, sentAs, tk.value) {
			return true
		}
	}
	return false
}

// carriesConfirmedLocked는 요청이 그 계정의 성공한 로그인 세션(확인한 방식 그대로)을 실었는지 본다. 닫힌 브라우저 문맥의
// 세션도 센다(서버 세션은 살아 있을 수 있다).
func (t *Tracker) carriesConfirmedLocked(h http.Header, label string) bool {
	for _, a := range t.attempts {
		if !a.seeded && a.row.Outcome == OutcomeSucceeded && a.cand.AccountLabel == label && t.carriesSessionLocked(a, newRawSent(h)) {
			return true
		}
	}
	return false
}

// carriesSession은 요청 헤더가 성공 대조에서 확인한 방식(session_sent_as)으로 그 시도의 세션을 실었는지 본다.
func (t *Tracker) carriesSessionLocked(a *attempt, h sentView) bool {
	// 귀속은 성공 대조에서 확인한 방식으로만 한다(#969 동찬 리뷰 P2). 처음 세션 자리를 찾을 때(carrierLocked)처럼 아무
	// 헤더에서나 토큰을 찾으면 관계없는 메타데이터 헤더에 토큰 문자열이 든 요청도 그 계정으로 귀속된다.
	if a.row.SessionSentAs == "cookie" {
		// 공통 쿠키는 빼고, 남은 쿠키 가운데 하나만 맞아도 귀속한다. 전부 맞기를 요구하면 요청마다 바뀌는 쿠키(CSRF 등)가
		// 있는 대상에서 귀속이 끊긴다.
		for name, value := range a.cookies {
			if h.cookieIs(name, value) && !t.sharedCookieLocked(a, name, value) {
				return true
			}
		}
		return false
	}
	value, ok := sessionToken(a)
	return ok && t.sentTokenAsLocked(a, h, a.row.SessionSentAs, value)
}

// cookieValue는 쿠키 이름·값 한 쌍이다.
type cookieValue struct{ name, value string }

// sharedCookieLocked는 시도 a의 쿠키 name=value가 그 계정만의 것이 아닌지 본다(2026-12-04). 다른 등록 계정의 로그인 시도가
// 같은 이름·값을 받았거나 실었으면, 또는 세션 없는 응답 둘 이상이 같은 이름·값을 줬으면(대상이 누구에게나 주는 쿠키) 공통
// 쿠키다. 공통 쿠키만 실은 요청은 그 계정으로 귀속하지 않는다.
//
// 다른 계정의 실패한 로그인이 실어 보내기만 한 쿠키(session_source continued)는 공통 근거가 아니다(#1125 윤재상 봇·이동찬
// P2). 응답이 Set-Cookie 없이 실패하면 그 시도의 쿠키는 모델 쿠키 통에 있던 값(예: A의 세션)일 뿐이고, 실패한 로그인은 서버
// 세션을 그 계정으로 바꾸지 않는다. 실패 시도라도 대상이 준 쿠키(set_cookie)는 넣는다. 성공·미확인 continued(세션 고정 대상에서
// 다른 계정이 같은 세션으로 로그인)는 공통으로 본다.
//
// 세션 없는 응답이 한 번 준 값은 공통으로 보지 않는다. 세션 고정 대상(로그인 뒤 세션 ID를 바꾸지 않음, 예 NodeGoat)은
// 세션 없는 응답이 준 세션 쿠키를 로그인 요청이 그대로 실어(session_source continued) 그 값이 로그인 뒤 그 계정의 세션이
// 되기 때문이다. 같은 대상이 세션 없는 요청마다 새 세션 쿠키를 주면 값마다 한 번이라 공통이 아니다.
func (t *Tracker) sharedCookieLocked(a *attempt, name, value string) bool {
	if t.anonCookieValues[cookieValue{name: name, value: value}] >= 2 {
		return true
	}
	for _, b := range t.attempts {
		if b == a || b.seeded || b.cand.AccountLabel == "" || b.cand.AccountLabel == a.cand.AccountLabel {
			continue
		}
		if b.row.Outcome == OutcomeFailed && b.row.SessionSource == SourceContinued {
			continue
		}
		if v, ok := b.cookies[name]; ok && v == value {
			return true
		}
	}
	return false
}

type recentBody struct {
	path string
	body []byte
}

func (t *Tracker) rememberLocked(requestPath string, body []byte) {
	if len(body) == 0 {
		return
	}
	if len(body) > maxRecentBodyBytes {
		body = body[:maxRecentBodyBytes]
	}
	t.recent = append(t.recent, recentBody{path: cleanPath(requestPath), body: bytes.Clone(body)})
	if len(t.recent) > maxRecentBodies {
		t.recent = t.recent[len(t.recent)-maxRecentBodies:]
	}
}

func (t *Tracker) fromResponseLocked(value string) bool {
	for _, b := range t.recent {
		if bytes.Contains(b.body, []byte(value)) {
			return true
		}
	}
	return false
}

func (t *Tracker) responseFromOtherPathLocked(value, loginPath string) bool {
	for _, b := range t.recent {
		if b.path != loginPath && bytes.Contains(b.body, []byte(value)) {
			return true
		}
	}
	return false
}

// anonymousLocked는 요청이 실제로 인증을 싣지 않았는지 본다(§4 세션 없는 응답).
func (t *Tracker) anonymousLocked(h http.Header) bool {
	if h.Get("Cookie") != "" || h.Get("Authorization") != "" {
		return false
	}
	for name := range t.sessionHeaders {
		if h.Get(name) != "" {
			return false
		}
	}
	return true
}

// carrierLocked는 요청이 실은 세션의 시도(가장 늦은 것)와 실어 보낸 방식을 찾는다.
func (t *Tracker) carrierLocked(h http.Header) (*attempt, string, *token) {
	sent := requestCookieValues(h)
	for i := len(t.attempts) - 1; i >= 0; i-- {
		a := t.attempts[i]
		if !a.done || a.seeded || a.row.Transport != TransportSent {
			continue
		}
		for name, value := range a.cookies {
			if v, ok := soleCookie(sent[name]); ok && v == value {
				return a, "cookie", nil
			}
		}
		if sentAs, k, ok := tokenCarrier(h, sent, a.tokens); ok {
			return a, sentAs, &a.tokens[k]
		}
	}
	return nil, "", nil
}

// tokenCarrier는 시도의 토큰들 가운데 요청에 실린 것과 그 자리를 정해진 순서로 찾아 전달 방식(session_sent_as)과 토큰 위치를
// 준다. 모든 토큰에 대해 Cookie가 아닌 헤더를 이름 순으로 먼저 보고(Authorization과 쿠키에 함께 실리면 Authorization), 다음은
// 한 값으로만 실린 쿠키 가운데 값이 토큰과 정확히 같은 것을 이름 순으로 보고 `Cookie:<이름>=`으로 적는다. 헤더 맵을 그냥 돌면
// 같은 요청에서도 실행마다 다른 자리가 잡혔고, 쿠키에 실린 토큰은 Cookie 헤더 앞부분(다른 쿠키들)을 접두로 잘라 적어 뒤 요청과
// 맞지 않았다(qwen4 3차 탐색 B 세션 미귀속, 12/15). 토큰마다 따로 찾으면 토큰 순서(JSON 응답 순회)에 따라 refresh 토큰
// 쿠키가 access 토큰 헤더보다 먼저 잡힌다(Codex Blue P1). 쿠키 값 안에 토큰이 섞여 있으면 전처럼 Cookie 헤더 접두로 적는다
// (그 요청을 세션 실은 요청으로 보는 데만 쓰인다). 그 접두가 `Cookie:<이름>=` 모양이면 그 이름 쿠키로 오인되므로 쓰지 않는다.
func tokenCarrier(h http.Header, cookies map[string][]string, tokens []token) (string, int, bool) {
	order := make([]int, len(tokens))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(i, j int) bool {
		x, y := tokens[order[i]], tokens[order[j]]
		if x.source != y.source {
			return x.source < y.source
		}
		if x.name != y.name {
			return x.name < y.name
		}
		return x.value < y.value
	})
	names := make([]string, 0, len(h))
	for name := range h {
		names = append(names, name)
	}
	sort.Strings(names)
	prefixIn := func(name string) (string, int, bool) {
		for _, v := range h[name] {
			for _, k := range order {
				if idx := strings.Index(v, tokens[k].value); idx >= 0 {
					prefix := v[:idx]
					if len(prefix) > maxSentAsPrefix {
						prefix = prefix[:maxSentAsPrefix]
					}
					return http.CanonicalHeaderKey(name) + ":" + prefix, k, true
				}
			}
		}
		return "", 0, false
	}
	for _, name := range names {
		if http.CanonicalHeaderKey(name) == "Cookie" {
			continue
		}
		if sentAs, k, ok := prefixIn(name); ok {
			return sentAs, k, true
		}
	}
	cookieNames := make([]string, 0, len(cookies))
	for name := range cookies {
		cookieNames = append(cookieNames, name)
	}
	sort.Strings(cookieNames)
	for _, name := range cookieNames {
		value, ok := soleCookie(cookies[name])
		if !ok || len(name) > maxSentAsCookieName {
			continue
		}
		for _, k := range order {
			if tokens[k].value == value {
				return cookieTokenSentAs(name), k, true
			}
		}
	}
	for _, name := range names {
		if http.CanonicalHeaderKey(name) != "Cookie" {
			continue
		}
		if sentAs, k, ok := prefixIn(name); ok {
			if _, clean := tokenCookieOf(sentAs); !clean {
				return sentAs, k, true
			}
		}
	}
	return "", 0, false
}

// Observe는 로그인 시도가 아닌 요청을 보내고 받은 응답마다 부른다(정적 크롤·모델 요청 모두).
func (t *Tracker) Observe(req Request, resp Response) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.observeLocked(req, resp, false)
}

func (t *Tracker) observeLocked(req Request, resp Response, probe bool) {
	if !probe {
		t.rememberSourceLocked(req, resp)
	}
	t.rememberLocked(req.Path, resp.Body)
	t.obsSeq++
	p := cleanPath(req.Path)
	o := observation{key: urlKey(p, req.RawQuery), path: p, status: resp.Status, loc: redirectPath(t.cfg.Origin, p, resp), seq: t.obsSeq, probe: probe,
		loginForm: hasPasswordInput(resp)}
	// 실린 세션 후보를 먼저 본다. 사용자 지정 헤더(X-Auth-Token 등)로 실은 세션은 그 헤더 이름을 아직 모르는 첫 요청에서도
	// 무인증으로 분류되면 안 된다(#969 동찬 리뷰 P2).
	a, sentAs, tk := t.carrierLocked(req.Header)
	if a == nil && t.anonymousLocked(req.Header) {
		for name, value := range newCookies(resp, t.cfg.Now()) {
			t.anonCookies[name] = true
			key := cookieValue{name: name, value: value}
			if _, ok := t.anonCookieValues[key]; ok || len(t.anonCookieValues) < maxAnonCookieValues {
				t.anonCookieValues[key]++
			}
		}
		if hasPasswordInput(resp) {
			t.loginPaths[p] = true
		}
		if req.Method == "GET" && (len(t.anon) < maxAnonURLs || t.anon[o.key] != nil) {
			t.anon[o.key] = append(t.anon[o.key], o)
		}
		t.reevaluateLocked()
		return
	}
	if a == nil {
		return
	}
	if a.row.SessionSentAs == "" {
		a.row.SessionSentAs = sentAs
	}
	if tk != nil {
		t.sessionHeaders[strings.SplitN(sentAs, ":", 2)[0]] = true
		if a.row.SessionSource != tk.source || len(a.row.SessionNames) != 1 || a.row.SessionNames[0] != tk.name {
			a.row.SessionSource, a.row.SessionNames = tk.source, []string{tk.name}
		}
	}
	if req.Method == "GET" && a.row.Outcome == OutcomeSucceeded && !a.row.SessionEnded && o.key == a.contrastKey && t.blocked(o) {
		// 대조 URL이 이 세션으로 다시 막히면 세션 끊김이다(§2-2·§4). 다른 URL의 막힘은 보지 않는다.
		a.row.SessionEnded = true
		if t.cfg.Exception && a.cand.AccountLabel != "" {
			t.state[a.cand.AccountLabel] = StateLoggedOut
		}
	}
	if req.Method == "GET" && len(a.opened) < maxOpenedPerAttempt {
		if sentAs == "cookie" {
			sent := requestCookieValues(req.Header)
			for _, name := range sortedKeys(a.cookies) {
				if v, ok := soleCookie(sent[name]); ok && v == a.cookies[name] {
					o.cookies = append(o.cookies, name)
				}
			}
		}
		a.opened = append(a.opened, o)
	}
	t.reevaluateLocked()
	t.emitLocked(a)
}

func (t *Tracker) blocked(o observation) bool {
	return o.status == http.StatusUnauthorized || o.status == http.StatusForbidden || o.loc != "" && t.loginPaths[o.loc]
}

func (t *Tracker) open(o observation) bool {
	return o.status > 0 && o.status < 400 && !(o.loc != "" && t.loginPaths[o.loc]) && !o.loginForm
}

// contrasts는 같은 URL의 세션 응답(session, 열림 — 로그인 화면이 아님은 open이 본다)과 세션 없는 응답(anon)이 로그인 대조가
// 되는지 본다(§4). 세션 없는 응답이 막힘이거나, 세션 응답이 200인데 세션 없는 응답이 404다. 인증 없는 요청에 자원을 숨기는 API(crAPI
// /identity/api/v2/user/dashboard: 세션 200·세션 없음 404, 12/3 최종 체인)도 세션이 유효하다는 근거다(사용자 결정 2026-12-03).
func (t *Tracker) contrasts(session, anon observation) bool {
	return t.blocked(anon) || anon.status == http.StatusNotFound && session.status == http.StatusOK
}

// reevaluateLocked는 지금까지의 관찰로 아직 대조 전인 시도의 뒤 요청 신호와 성공 시도의 세션 끊김을 다시 본다.
// 세션 없는 응답과 세션 응답의 순서를 따지지 않으므로(§4) 관찰마다 처음부터 본다. 시도·관찰 수는 상한이 있다.
func (t *Tracker) reevaluateLocked() {
	for _, a := range t.attempts {
		if !a.done || a.seeded {
			continue
		}
		switch a.row.Outcome {
		case OutcomeUnconfirmed:
			t.followupLocked(a)
		case OutcomeSucceeded:
			if a.row.SessionEnded {
				continue
			}
			for _, o := range a.opened {
				if o.seq > a.successSeq && o.key == a.contrastKey && t.blocked(o) {
					a.row.SessionEnded = true
					if t.cfg.Exception && a.cand.AccountLabel != "" {
						t.state[a.cand.AccountLabel] = StateLoggedOut
					}
					t.emitLocked(a)
					break
				}
			}
		}
	}
}

func (t *Tracker) followupLocked(a *attempt) {
	opened := append([]observation(nil), a.opened...)
	sort.Slice(opened, func(i, j int) bool { return opened[i].seq < opened[j].seq })
	followup := FollowupNone
	var candidates []observation
	for _, o := range opened {
		if o.loc != "" && t.loginPaths[o.loc] {
			a.row.Followup = FollowupLoginForm
			t.setOutcomeLocked(a, OutcomeFailed)
			t.emitLocked(a)
			return
		}
		if !t.open(o) {
			continue
		}
		if src, ok := t.contrastLocked(o); ok {
			a.row.Followup, a.row.ContrastSource, a.contrastKey, a.successSeq = FollowupContrast, src, o.key, t.obsSeq
			a.confirmedCookies = o.cookies
			t.setOutcomeLocked(a, OutcomeSucceeded)
			t.emitLocked(a)
			return
		}
		followup = FollowupNoLoginForm
		if len(t.anon[o.key]) == 0 && !a.probed[o.key] {
			candidates = append(candidates, o)
		}
	}
	t.queueProbesLocked(a, candidates)
	if a.row.Followup != followup {
		a.row.Followup = followup
		t.emitLocked(a)
	}
}

func (t *Tracker) contrastLocked(session observation) (string, bool) {
	src, ok := "", false
	for _, o := range t.anon[session.key] {
		if !t.contrasts(session, o) {
			continue
		}
		ok = true
		if !o.probe {
			return ContrastObserved, true
		}
		src = ContrastProbe
	}
	return src, ok
}

// queueProbesLocked는 대조 요청을 넣는다(시도마다 정확한 URL MaxContrastProbes개까지). 이 세션이 연 경로 가운데 아직 대조
// 요청을 보내지 않은 경로를 먼저 하나씩 넣는다. 질의 값만 다른 같은 경로(dashboard?id=…·?email=…)로 대조 몫을 다 쓰지 않으려는
// 것이다(12/3 최종 체인 crAPI: 대조 3번이 모두 같은 경로). 새 경로가 없고 기다리는 대조 요청도 없을 때만, 이미 보낸 경로의
// 다른 정확한 URL을 하나 넣는다 — 같은 경로라도 질의 값이 고르는 자원이 공개·보호로 다를 수 있다(#1109 동찬 리뷰 P2).
func (t *Tracker) queueProbesLocked(a *attempt, candidates []observation) {
	queued := false
	for _, o := range candidates {
		if len(a.probed) >= t.cfg.MaxContrastProbes {
			return
		}
		if !a.probedPaths[o.path] {
			t.queueProbeLocked(a, o)
			queued = true
		}
	}
	if queued || a.waiting > 0 {
		return
	}
	for _, o := range candidates {
		if len(a.probed) < t.cfg.MaxContrastProbes && !a.probed[o.key] {
			t.queueProbeLocked(a, o)
			return
		}
	}
}

func (t *Tracker) queueProbeLocked(a *attempt, o observation) {
	path, rawQuery, _ := strings.Cut(o.key, "?")
	a.probed[o.key], a.probedPaths[o.path] = true, true
	a.waiting++
	t.pending = append(t.pending, Probe{Path: path, RawQuery: rawQuery, attempt: a})
	if t.cfg.OnProbe != nil {
		t.cfg.OnProbe()
	}
}

// NextProbe는 보낼 프로그램 대조 요청 하나를 꺼낸다. 이미 세션 없는 응답이 생긴 URL은 건너뛴다.
func (t *Tracker) NextProbe() (Probe, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for len(t.pending) > 0 {
		p := t.pending[0]
		t.pending = t.pending[1:]
		if len(t.anon[p.URLKey()]) > 0 || p.attempt.row.Outcome != OutcomeUnconfirmed {
			// 보내기 전에 그 URL의 세션 없는 응답이 생겼으면 보내지 않는다. 기다림을 풀고 다시 판정해, 기다리느라 미뤘던
			// 같은 경로의 다른 URL을 넣는다(#1109 동찬 리뷰: 예약 뒤 익명 응답이 먼저 오면 보호 URL을 끝내 대조하지 않음).
			p.attempt.probeSettled()
			t.reevaluateLocked()
			continue
		}
		p.attempt.row.ContrastProbes++
		t.emitLocked(p.attempt)
		return p, true
	}
	return Probe{}, false
}

// ProbeDone은 대조 요청의 응답을 받으면 부른다. 경계가 막아 보내지 못했으면 resp를 nil로 준다.
func (t *Tracker) ProbeDone(p Probe, resp *Response) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if p.attempt != nil {
		p.attempt.probeSettled()
	}
	if resp == nil {
		// 보내지 못한 대조 요청 뒤에도 남은 몫으로 다음 URL을 넣을 수 있게 다시 본다.
		t.reevaluateLocked()
		return
	}
	t.observeLocked(Request{Method: "GET", Path: p.Path, RawQuery: p.RawQuery, Header: http.Header{}}, *resp, true)
}

func (a *attempt) probeSettled() {
	if a.waiting > 0 {
		a.waiting--
	}
}

func (t *Tracker) emitLocked(a *attempt) {
	if t.cfg.Sink == nil {
		return
	}
	b, err := json.Marshal(a.row)
	if err != nil || bytes.Equal(b, a.last) {
		return
	}
	a.last = b
	t.cfg.Sink(a.row)
}

// ExceptionState는 탐색 쓰기 예외의 계정 상태다(§2-2).
func (t *Tracker) ExceptionState(label string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.stateLocked(label)
}

// AccountAuth는 등록 계정 라벨마다 화면 계정 상태를 정한다(§4 표, 위에서 처음 맞는 행). 아직 응답을 기다리는 시도는 보지 않는다.
func (t *Tracker) AccountAuth() map[string]string {
	t.mu.Lock()
	defer t.mu.Unlock()
	labels := make([]string, 0, len(t.cfg.Accounts))
	for _, acc := range t.cfg.Accounts {
		labels = append(labels, acc.Label)
	}
	return accountAuthOf(labels, t.attempts)
}

// AccountAuthOfRows는 기록 행만으로 라벨마다 §4 표의 계정 상태를 정한다(탐색 로그인 요약 등). 같은 attempt_ref의 마지막
// 행이 그 시도의 지금 값이고, 시도 순서는 처음 나온 순서다.
func AccountAuthOfRows(rows []Row, labels []string) map[string]string {
	return accountAuthOf(labels, attemptsOfRows(rows))
}

func attemptsOfRows(rows []Row) []*attempt {
	byRef := map[string]*attempt{}
	var order []*attempt
	for _, r := range rows {
		if r.Schema != Schema || r.AttemptRef == "" {
			continue
		}
		a, ok := byRef[r.AttemptRef]
		if !ok {
			a = &attempt{seeded: true, done: true, order: len(order) + 1}
			byRef[r.AttemptRef] = a
			order = append(order, a)
		}
		a.row = r
		a.cand.Identifier, a.cand.AccountLabel = r.Identifier, r.AccountLabel
	}
	return order
}

func accountAuthOf(labels []string, attempts []*attempt) map[string]string {
	out := map[string]string{}
	for _, label := range labels {
		if label == "" {
			continue
		}
		var records, sent []*attempt
		succeeded := false
		for _, a := range attempts {
			if a.row.AccountLabel != label || a.row.Outcome == "" {
				continue
			}
			records = append(records, a)
			if a.row.Outcome != OutcomeNotSent {
				sent = append(sent, a)
				succeeded = succeeded || a.row.Outcome == OutcomeSucceeded
			}
		}
		switch {
		case len(records) == 0:
			out[label] = AuthNotAttempted
		case succeeded:
			out[label] = AuthAuthenticated
		case len(sent) == 0:
			out[label] = AuthNotSent
		default:
			last := sent[0]
			for _, a := range sent {
				if a.order > last.order {
					last = a
				}
			}
			switch last.row.Outcome {
			case OutcomeFailed:
				out[label] = AuthLoginFailed
			case OutcomeUnconfirmed:
				out[label] = AuthUnconfirmed
			default:
				out[label] = AuthResultUnknown
			}
		}
	}
	return out
}

// Seed는 앞 단계(탐색)의 기록 행으로 연속 실패 수와 계정 상태를 잇는다(§5 회차당). 세션 값은 없으므로 뒤 요청 판정에는
// 쓰지 않는다. 계정 상태는 시도별 마지막 행(처음 나온 순서)으로 정하고, 실패 수는 기록 순서대로 시도의 결과가 바뀐 행마다
// 다시 센다. 판정기는 결과가 바뀔 때마다 그 행을 바로 남기므로 기록 순서가 실제 실패 수가 바뀐 순서다(앞 시도의 성공이 뒤
// 시도의 실패보다 늦게 확정돼도 같은 수가 된다, #969 동찬 리뷰 P2). 404·405 실패(endpoint_rejected)는 연속 실패에 세지 않고
// 계정·아이디의 거절 수(MaxEndpointRejections)에 시도마다 한 번 센다.
func (t *Tracker) Seed(rows []Row) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, a := range attemptsOfRows(rows) {
		t.n++
		a.order = t.n
		t.attempts = append(t.attempts, a)
	}
	last := map[string]string{}
	rejected := map[string]bool{}
	for _, r := range rows {
		if r.Schema != Schema || r.AttemptRef == "" {
			continue
		}
		if r.EndpointRejected && r.Transport == TransportSent && !rejected[r.AttemptRef] {
			rejected[r.AttemptRef] = true
			t.rejections[rejectionKey(r.AccountLabel != "" && r.PasswordRegistered, r.AccountLabel, r.Identifier)]++
		}
		if last[r.AttemptRef] == r.Outcome {
			continue
		}
		last[r.AttemptRef] = r.Outcome
		switch r.Outcome {
		case OutcomeFailed:
			if !r.EndpointRejected {
				t.failures[r.Identifier]++
			}
		case OutcomeSucceeded:
			t.failures[r.Identifier] = 0
			if r.AccountLabel != "" {
				t.everAuthenticated[r.AccountLabel] = true
			}
		}
	}
	t.noteLocksLocked()
}

// AccountAvailability는 등록 계정 하나가 이번 실행에서 인증 세션을 얻을 수 있는지다(계약 §5-1). Locked는 그 계정 아이디의
// 연속 실패가 상한에 닿았거나 등록 비밀번호 로그인이 404·405 거절 상한에 닿아 판정기가 더는 로그인을 보내지 않는다는 뜻이다.
// EverAuthenticated는 이번 실행(앞 단계 기록 포함)에서 성공한 로그인이 한 번이라도 있었다는 뜻이고, 뒤에 잠기거나 세션이
// 끝나도 참으로 남는다(잠기기 전에 모은 근거로 증명할 수 있는 목표를 닫지 않게, 사용자 결정 2026-12-06). 앞 단계 기록을
// 넘겨받지 못해 로그인을 모두 막는 경우(HistoryUnavailable)는 잠김이 아니다(확정된 잠김만 센다).
type AccountAvailability struct {
	Label             string
	EverAuthenticated bool
	Locked            bool
}

// Authenticatable은 인증 가능 계정인지다: 세션을 얻은 적이 있거나 아직 잠기지 않았다.
func (a AccountAvailability) Authenticatable() bool { return a.EverAuthenticated || !a.Locked }

// AccountAvailability는 등록 계정마다 인증 가능 여부를 등록 순서대로 돌려준다.
func (t *Tracker) AccountAvailability() []AccountAvailability {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]AccountAvailability, 0, len(t.cfg.Accounts))
	for _, acc := range t.cfg.Accounts {
		if acc.Label == "" {
			continue
		}
		out = append(out, AccountAvailability{Label: acc.Label, EverAuthenticated: t.everAuthenticated[acc.Label], Locked: t.lockedLocked(acc)})
	}
	return out
}

func (t *Tracker) lockedLocked(acc Account) bool {
	return t.failures[acc.Username] >= t.cfg.MaxConsecutiveFailures || t.rejections[rejectionKey(true, acc.Label, acc.Username)] >= MaxEndpointRejections
}

// noteLocksLocked는 새로 잠긴 등록 계정이 있으면 OnAccountLocked로 한 번 알린다.
func (t *Tracker) noteLocksLocked() {
	changed := false
	for _, acc := range t.cfg.Accounts {
		if acc.Label != "" && !t.lockedSeen[acc.Label] && t.lockedLocked(acc) {
			t.lockedSeen[acc.Label] = true
			changed = true
		}
	}
	if changed && t.cfg.OnAccountLocked != nil {
		t.cfg.OnAccountLocked()
	}
}
