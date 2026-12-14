package exploreboundary

import (
	"context"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/exploration"
	"github.com/Autumn-27/artex/internal/pathscope"
	"github.com/Autumn-27/artex/loginattempt"
)

// ReasonUnresolved는 경계가 직접 푼 이름에 주소가 없을 때다. 계약 §4 목록에 더한 값이다.
const ReasonUnresolved = "unresolved_host"

// ReasonRequestCancelled는 요청을 보낸 쪽이 판정 중에 그 요청을 거둔 경우다(브라우저의 XHR 중단 등). 그 요청만 막고
// 세션은 닫지 않는다(#482 리뷰 R4).
const ReasonRequestCancelled = "request_cancelled"

// 관찰 출처(§7). 입구와 브라우저 이동 여부로만 정한다. 직접 입구는 헤더와 상관없이 API Recon 실행이다.
const (
	SourceBrowserNavigation = "browser_navigation"
	SourceBrowserXHR        = "browser_xhr"
	SourceBrowserForm       = "browser_form"
	SourceAPIReconRuntime   = "api_recon_runtime"
)

// Record는 요청마다 한 행인 경계 기록이다(§4). 헤더·쿠키·본문·query 값은 넣지 않는다.
// 제품 회차의 기록은 보호 저장소에만 두고 모델 입력·공유 보고서·export에 그대로 넣지 않는다.
type Record struct {
	SessionRef    string    `json:"session_ref"`
	Seq           uint64    `json:"seq"`
	At            time.Time `json:"at"`
	Decision      string    `json:"decision"`
	Reason        string    `json:"reason,omitempty"`
	Ingress       Ingress   `json:"ingress"`
	Dest          DestClass `json:"dest_class"`
	Method        string    `json:"method"`
	Status        int       `json:"status,omitempty"`
	Bytes         int64     `json:"bytes,omitempty"`
	PathPattern   string    `json:"path_pattern,omitempty"`
	ExternalHost  string    `json:"external_host,omitempty"`
	FetchDest     string    `json:"fetch_dest,omitempty"`
	FetchMode     string    `json:"fetch_mode,omitempty"`
	HasAuthHeader bool      `json:"has_auth_header"`
}

// Result는 전달한 요청의 결과 메타데이터다. 값 대신 이름·형식·해시만 담는다.
type Result struct {
	// ResponseHeader·ResponseBody(앞부분)는 로그인 시도 판정에만 쓴다. 기록·관찰에 넣지 않는다.
	ResponseHeader      http.Header
	ResponseBody        []byte
	Status              int
	Bytes               int64
	ResponseReceived    bool
	ResponseContentType string
	ResponseSHA256      [32]byte
	QueryKeys           []string
	BodyKeys            []string
	ContentType         string
}

// Session은 한 탐색 회차의 경계 상태다. 서버만 Open·Close하고 실행기는 이 값을 만들거나 넘기지 못한다.
type Session struct {
	// login은 모델 직접 로그인 회차의 로그인 시도 판정기다(AttachLogin). 없으면 판정하지 않는다.
	login *loginattempt.Tracker
	// probes는 판정기가 로그인 대조 요청을 쌓았다는 알림이다(AttachLogin, 판정기가 없으면 nil).
	probes       chan struct{}
	loginMu      sync.Mutex
	loginRows    []loginattempt.Row
	loginOmitted uint64
	policy       Policy
	source       TargetSource
	binding      exploration.Binding
	flow         diagnosisflow.ExplorationBinding
	target       Target
	deadline     time.Time
	mu           sync.Mutex
	active       bool
	reason       exploration.Reason
	closedCh     chan struct{}
	idle         chan struct{}
	targetCount  uint64
	externalSent uint64
	inflight     int
	seq          uint64
	capCloseRows int // 상한으로 닫힌 순간의 완료 순서 경계. 뒤늦게 끝난 요청은 이 뒤에 기록된다.
	records      []Record
	deniedRows   int
	omitted      uint64
	observations map[uint64]diagnosisflow.ExplorationObservation
	// coverage는 승인 대상으로 실제 전달한 요청을 실은 계정 세션별로 센 것이다(docs/contracts/multi-account-authorization.md §3).
	// 키는 등록 계정 라벨이고 빈 키는 등록 계정 세션이 없는 요청이다. mixedSessions는 두 계정 이상의 세션을 함께 실은 요청 수다.
	coverage      map[string]*accountCover
	mixedSessions uint64
}

// accountCover는 계정 하나의 탐색 범위 집계다. 경로는 정규 경로만 상한까지 모은다(질의 값·본문 없음).
type accountCover struct {
	requests    uint64
	confirmed   uint64
	denied      uint64
	paths       map[string]struct{}
	pathsCapped bool
}

// maxCoveragePaths는 계정 하나에 모으는 서로 다른 경로 수 상한이다. 넘으면 수만 상한에서 멈추고 표시한다.
const maxCoveragePaths = 1024

// AccountCoverage는 계정 하나의 탐색 범위 집계다. 값·경로 원문 없이 수만 담는다.
type AccountCoverage struct {
	// Label은 등록 계정 라벨이다. 빈 값은 등록 계정 세션 없이 보낸 요청(익명·등록 밖 세션)이다.
	Label string `json:"label"`
	// Requests는 그 계정 세션을 실어 승인 대상으로 전달한 요청 수다(성공·미확인 로그인 세션 모두).
	Requests uint64 `json:"requests"`
	// ConfirmedRequests는 그 가운데 성공 판정(authenticated_contrast)을 받은 로그인 세션을 확인한 방식으로 실은 요청 수다.
	ConfirmedRequests uint64 `json:"confirmed_requests"`
	// Paths는 그 요청들의 서로 다른 정규 경로 수다(상한 maxCoveragePaths, 넘으면 PathsCapped).
	Paths       uint64 `json:"paths"`
	PathsCapped bool   `json:"paths_capped,omitempty"`
	// Denied는 그 요청들 가운데 401·403 응답 수다.
	Denied uint64 `json:"denied"`
}

// AccountCoverageReport는 세션의 계정별 탐색 범위 집계다. Accounts는 라벨 순이다.
type AccountCoverageReport struct {
	Accounts []AccountCoverage `json:"accounts"`
	// MixedSessions는 서로 다른 계정의 세션을 함께 실은 요청 수다(어느 계정에도 세지 않음).
	MixedSessions uint64 `json:"mixed_sessions"`
}

// countCoverageLocked는 전달을 마친 승인 대상 요청 하나를 계정별 집계에 넣는다. 로그인 판정(finishLogin) 전에 부른다:
// 이 응답으로 성공이 서는 로그인의 세션은 아직 미확인으로 센다. 호출자는 s.mu를 보유한다.
func (s *Session) countCoverageLocked(t *Ticket, r Result) {
	use := loginattempt.SessionUse{}
	if s.login != nil {
		use = s.login.SessionOf(t.req.Header)
	}
	if use.Mixed {
		s.mixedSessions++
		return
	}
	if s.coverage == nil {
		s.coverage = map[string]*accountCover{}
	}
	c := s.coverage[use.Label]
	if c == nil {
		c = &accountCover{paths: map[string]struct{}{}}
		s.coverage[use.Label] = c
	}
	c.requests++
	if use.Confirmed {
		c.confirmed++
	}
	if r.Status == http.StatusUnauthorized || r.Status == http.StatusForbidden {
		c.denied++
	}
	if _, seen := c.paths[t.path]; !seen {
		if len(c.paths) < maxCoveragePaths {
			c.paths[t.path] = struct{}{}
		} else {
			c.pathsCapped = true
		}
	}
}

// AccountCoverage는 계정별 탐색 범위 집계를 돌려준다. 세션이 닫힌 뒤에도 읽을 수 있다.
func (s *Session) AccountCoverage() AccountCoverageReport {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := AccountCoverageReport{Accounts: []AccountCoverage{}, MixedSessions: s.mixedSessions}
	for label, c := range s.coverage {
		out.Accounts = append(out.Accounts, AccountCoverage{Label: label, Requests: c.requests, ConfirmedRequests: c.confirmed,
			Paths: uint64(len(c.paths)), PathsCapped: c.pathsCapped, Denied: c.denied})
	}
	sort.Slice(out.Accounts, func(i, j int) bool { return out.Accounts[i].Label < out.Accounts[j].Label })
	return out
}

func validTarget(t Target, b exploration.Binding) bool {
	spki, err := hex.DecodeString(t.SPKISHA256)
	// https 대상은 SPKI 고정값이 있어야 하고, http 대상은 TLS가 없어 고정값이 비어 있어야 한다(C22).
	pinned := t.scheme() == "https" && err == nil && len(spki) == 32 || t.scheme() == "http" && t.SPKISHA256 == ""
	if t.Ref != b.TargetRef || t.Revision != b.TargetRevision || t.Host == "" || t.Host != strings.ToLower(t.Host) || t.Port == 0 ||
		!t.ConnectIP.IsValid() || !pinned || len(t.PathPrefixes) == 0 || len(t.Methods) == 0 || t.ExpiresAt.IsZero() {
		return false
	}
	for _, p := range t.PathPrefixes {
		scope, ok := pathscope.Parse(p)
		if _, valid := canonicalPath(scope.Path); !ok || !valid {
			return false
		}
	}
	for _, p := range t.ExcludedPrefixes {
		if _, ok := canonicalPath(p); !ok {
			return false
		}
	}
	return true
}

// Open은 서버가 넘긴 결속으로 대상 등록 저장소에서 승인 대상을 직접 읽어 세션을 연다.
func Open(ctx context.Context, b exploration.Binding, sourceDigest string, source TargetSource, p Policy) (*Session, error) {
	digest, err := hex.DecodeString(sourceDigest)
	if ctx == nil || b.Validate() != nil || err != nil || len(digest) != 32 || source == nil || !p.valid() {
		return nil, ErrConfig
	}
	if p.Now == nil {
		p.Now = time.Now
	}
	target, err := source.Current(ctx, b.TargetRef, b.TargetRevision)
	if err != nil {
		return nil, err
	}
	now := p.Now()
	if !validTarget(target, b) || !now.Before(target.ExpiresAt) {
		return nil, ErrConfig
	}
	deadline := now.Add(time.Duration(b.Limits.TimeBudgetSeconds) * time.Second)
	if target.ExpiresAt.Before(deadline) {
		deadline = target.ExpiresAt
	}
	idle := make(chan struct{})
	close(idle)
	return &Session{policy: p, source: source, binding: b, target: target, deadline: deadline, active: true, closedCh: make(chan struct{}), idle: idle,
		flow:         diagnosisflow.ExplorationBinding{SessionRef: b.SessionRef, RunRef: b.RunRef, JobID: b.JobID, TaskID: b.TaskID, TargetRef: b.TargetRef, TargetRevision: b.TargetRevision, SourceDigest: sourceDigest},
		observations: map[uint64]diagnosisflow.ExplorationObservation{}}, nil
}

// Closed는 세션이 닫히면 닫힌다. 네트워크 조립은 이 신호로 진행 중인 연결을 끊는다(§6).
func (s *Session) Closed() <-chan struct{} { return s.closedCh }

// 세션이 닫힌 세부 원인(감사 원자료의 closed_by). 실행기의 정상 마감·상한·철회는 비워 두고, 아래 둘만 남긴다
// (docs/contracts/exploration-boundary.md 세션 수명). 탐색 실행기가 사라진 뒤 페이지가 스스로 보내는 요청을 끊은 경우다.
const (
	// CloseCauseRestartCleanup은 새로 시작한 준비 서비스가 이전 실행이 남긴 세션을 닫은 것이다.
	CloseCauseRestartCleanup = "restart_cleanup"
	// CloseCauseControlLost는 경계가 실행기의 상태 조회가 끊긴 것을 보고 스스로 닫은 것이다.
	CloseCauseControlLost = "control_lost"
)

func (s *Session) closeLocked(reason exploration.Reason) { s.closeCauseLocked(reason, "") }

func (s *Session) closeCauseLocked(reason exploration.Reason, cause string) {
	if !s.active {
		return
	}
	if reason == exploration.CapExhausted {
		s.capCloseRows = len(s.records)
	}
	s.active = false
	s.reason = reason
	close(s.closedCh)
	if s.policy.Evidence != nil {
		s.policy.Evidence.closed(reason, cause, s.policy.Now().UTC())
	}
}

func (s *Session) stateLocked() exploration.State {
	return exploration.State{Binding: s.binding, Active: s.active, ClosedReason: s.reason, TargetRequests: s.targetCount, ExternalRequests: s.externalSent, ActiveConnections: s.inflight}
}

// Status는 현재 상태다. 닫혔어도 진행 중 연결이 남아 있으면 ActiveConnections가 0이 아니다.
func (s *Session) Status() exploration.State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stateLocked()
}

// Close는 새 요청을 막고 진행 중 요청이 끝나기를 ctx 안에서 기다린다. 기다리지 못하면 연결이 남은 상태를 그대로
// 돌려주므로 호출자는 마감을 확정할 수 없다(탐색 몫을 모름으로 남긴다).
func (s *Session) Close(ctx context.Context, reason exploration.Reason) (exploration.State, error) {
	return s.closeCause(ctx, reason, "")
}

func (s *Session) closeCause(ctx context.Context, reason exploration.Reason, cause string) (exploration.State, error) {
	if ctx == nil || !reason.Valid() || cause != "" && cause != CloseCauseRestartCleanup && cause != CloseCauseControlLost {
		return exploration.State{}, ErrConfig
	}
	s.mu.Lock()
	s.closeCauseLocked(reason, cause)
	idle := s.idle
	s.mu.Unlock()
	select {
	case <-idle:
	case <-ctx.Done():
	}
	return s.Status(), nil
}

// Check는 시간 상한과 대상 철회·만료를 확인해 해당하면 세션을 닫는다. 서버가 주기적으로도 부른다.
func (s *Session) Check(ctx context.Context) error {
	s.mu.Lock()
	if !s.active {
		s.mu.Unlock()
		return ErrUnavailable
	}
	if !s.policy.Now().Before(s.deadline) {
		s.closeLocked(exploration.CapExhausted)
		s.mu.Unlock()
		return ErrUnavailable
	}
	s.mu.Unlock()
	target, err := s.source.Current(ctx, s.binding.TargetRef, s.binding.TargetRevision)
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case err != nil && ctx.Err() != nil && !errors.Is(err, ErrTargetEnded):
		// 요청 문맥이 끝나 조회가 멈췄다. 저장소·승인 장애가 아니라 그 요청이 거둬진 것이라 세션은 닫지 않는다.
		return ctx.Err()
	case errors.Is(err, ErrTargetEnded):
		s.closeLocked(exploration.TargetEnded)
		return ErrTargetEnded
	case err != nil || !validTarget(target, s.binding) || target.ConnectIP != s.target.ConnectIP || target.SPKISHA256 != s.target.SPKISHA256 || target.scheme() != s.target.scheme():
		// 저장소 장애나 같은 판인데 값이 다르면 승인 근거를 잃은 것이다. 새 송신을 열지 않는다.
		s.closeLocked(exploration.BoundaryUnavailable)
		return ErrUnavailable
	}
	// 조회 동안 시간이 지났을 수 있다. 조회 뒤 시각으로 다시 본다.
	if !s.active || !s.liveLocked(ctx) {
		return ErrUnavailable
	}
	return nil
}

// liveLocked는 최종 허용 직전의 시간 상한·호출 취소 검사다. 이름 풀이·대상 조회 같은 대기 뒤에도 지금 시각으로 다시 본다.
// 시간 상한이 지났으면 세션을 닫는다. 호출자는 s.mu를 보유한다.
func (s *Session) liveLocked(ctx context.Context) bool {
	if !s.active || ctx.Err() != nil {
		return false
	}
	if !s.policy.Now().Before(s.deadline) {
		s.closeLocked(exploration.CapExhausted)
		return false
	}
	return true
}

// Ticket은 전달을 허용한 요청 하나의 마감 핸들이다. Done은 정확히 한 번만 효과가 있다.
type Ticket struct {
	s   *Session
	seq uint64
	req Request
	// 로그인 시도 판정(LoginConfig가 붙은 세션의 승인 대상 요청).
	loginTracked bool
	loginPlan    loginattempt.Plan
	loginReq     loginattempt.Request
	// probe는 경계가 스스로 보낸 로그인 대조 요청이다(admitContrast). 결과는 관찰이 아니라 판정기 ProbeDone으로 간다.
	probe    *loginattempt.Probe
	dest     DestClass
	path     string
	external string
	once     sync.Once
}

func (s *Session) recordLocked(r Record) {
	r = boundRecord(r)
	// 원자료에는 메모리 차단 행 상한과 별개로 모든 행을 쓴다. 쓰지 못하면 원자료가 불완전해졌으므로 새 송신을 멈춘다.
	if s.policy.Evidence != nil && s.policy.Evidence.row(r) != nil {
		s.closeLocked(exploration.BoundaryUnavailable)
	}
	if r.Decision == "denied" {
		if s.deniedRows >= s.policy.MaxDeniedRecords {
			s.omitted++
			return
		}
		s.deniedRows++
	}
	s.records = append(s.records, r)
}

func (s *Session) denyLocked(req Request, dest DestClass, reason string, external string) Decision {
	s.seq++
	pattern := ""
	if dest == DestApproved {
		pattern = s.policy.PathPattern(req.EscapedPath)
	}
	s.recordLocked(Record{SessionRef: s.binding.SessionRef, Seq: s.seq, At: s.policy.Now().UTC(), Decision: "denied", Reason: reason, Ingress: req.Ingress, Dest: dest, Method: req.Method,
		PathPattern: pattern, ExternalHost: external, FetchDest: req.FetchDest, FetchMode: req.FetchMode, HasAuthHeader: req.HasAuth})
	return Decision{Reason: reason, Dest: dest}
}

// Refuse는 경계 조립이 판정 전에 막은 요청(평문 요청, 구현 전 WebSocket, 요청 본문 상한 초과)을 차단 행으로 남긴다.
func (s *Session) Refuse(req Request, reason string) {
	req = normalizeRequest(req)
	s.mu.Lock()
	defer s.mu.Unlock()
	dest := DestExternal
	if s.approvedOriginLocked(req.Host, req.Port) {
		dest = DestApproved
	}
	s.denyLocked(req, dest, reason, "")
}

// approvedOrigin은 요청 이름·포트가 승인 대상과 같은지 본다(Refuse와 같은 정규화, 스킴은 보지 않음).
func (s *Session) approvedOrigin(host string, port uint16) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.approvedOriginLocked(host, port)
}

func (s *Session) approvedOriginLocked(host string, port uint16) bool {
	return strings.ToLower(strings.TrimSuffix(host, ".")) == s.target.Host && port == s.target.Port
}

func (s *Session) admitLocked(req Request, dest DestClass, dial netip.AddrPort, spki, canonical, external string) (Decision, *Ticket) {
	s.seq++
	if dest == DestApproved {
		s.targetCount++
	} else {
		s.externalSent++
	}
	if s.inflight == 0 {
		s.idle = make(chan struct{})
	}
	s.inflight++
	return Decision{Forward: true, Dest: dest, Dial: dial, VerifySPKI: spki}, &Ticket{s: s, seq: s.seq, req: req, dest: dest, path: canonical, external: external}
}

// Admit은 요청 하나를 판정한다. 막힌 요청은 그 요청만 실패하고, 세션을 닫는 것은 시간·대상 요청 상한·대상 철회·
// 경계 장애뿐이다(§3·§6). 외부 자원 상한·동시 연결 상한은 그 요청만 막는다.
func (s *Session) Admit(ctx context.Context, req Request) (Decision, *Ticket) {
	req = normalizeRequest(req)
	if ctx == nil || (req.Ingress != BrowserIngress && req.Ingress != DirectIngress) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.denyLocked(req, DestExternal, ReasonProtocolUnsupported, ""), nil
	}
	host := strings.ToLower(strings.TrimSuffix(req.Host, "."))
	approvedOrigin := host == s.target.Host && req.Port == s.target.Port
	if err := s.Check(ctx); err != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		reason := s.deniedReasonLocked(ctx)
		dest := DestExternal
		if approvedOrigin {
			dest = DestApproved
		}
		return s.denyLocked(req, dest, reason, ""), nil
	}
	if req.Method == "" || req.Method == "CONNECT" || req.Scheme != "https" && req.Scheme != "http" {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.denyLocked(req, DestExternal, ReasonProtocolUnsupported, ""), nil
	}
	if approvedOrigin && req.Scheme == s.target.scheme() {
		return s.admitApproved(ctx, req)
	}
	if approvedOrigin || req.Scheme != "https" {
		// 같은 이름·포트라도 scheme이 다르면 승인 origin이 아니다(https 대상을 평문으로, http 대상을 TLS로). 외부 자원은
		// 가로채 검증한 https만 보낸다. 둘 다 지원하지 않는 프로토콜로 막는다.
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.denyLocked(req, DestExternal, ReasonProtocolUnsupported, ""), nil
	}
	if host == s.target.Host {
		// 같은 이름의 다른 포트는 승인 origin이 아니다. 외부 자원으로도 보내지 않는다.
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.denyLocked(req, DestExternal, ReasonOutOfScopeOrigin, ""), nil
	}
	return s.admitExternal(ctx, req, host)
}

// closedReasonLocked는 닫힌 세션의 차단 사유다. 호출자는 s.mu를 보유한다.
// deniedReasonLocked는 Check·liveLocked에 막힌 요청의 기록 사유다. 세션이 살아 있는데 요청 문맥만 끝났으면 그 요청의
// 취소이고, 아니면 세션이 닫힌 사유다. 호출자는 s.mu를 보유한다.
func (s *Session) deniedReasonLocked(ctx context.Context) string {
	if s.active && ctx.Err() != nil {
		return ReasonRequestCancelled
	}
	return s.closedReasonLocked()
}

func (s *Session) closedReasonLocked() string {
	switch s.reason {
	case exploration.TargetEnded:
		return ReasonTargetEnded
	case exploration.CapExhausted:
		return ReasonCapExhausted
	}
	return ReasonSessionClosed
}

func (s *Session) admitApproved(ctx context.Context, req Request) (Decision, *Ticket) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Check 뒤 잠금 전에 Close가 끼어들 수 있다. 닫힌 세션·지난 시간 상한은 새 송신을 열지 않는다.
	if !s.liveLocked(ctx) {
		return s.denyLocked(req, DestApproved, s.deniedReasonLocked(ctx), ""), nil
	}
	dest, dial, canonical, reason := s.approvedScopeLocked(req)
	switch {
	case reason != "":
		return s.denyLocked(req, dest, reason, ""), nil
	case req.WebSocket && s.binding.WriteMode != exploration.ApprovedWrites:
		return s.denyLocked(req, DestApproved, ReasonWSReadOnly, ""), nil
	case req.WebSocket && req.Method != "GET":
		return s.denyLocked(req, DestApproved, ReasonProtocolUnsupported, ""), nil
	}
	// 모델 직접 로그인(계약 §2-2·§5): 범위·위험 경로 검사를 지난 요청만 판정기에 묻는다. 같은 아이디 연속 실패 상한과
	// 예외 판정 대기 중인 계정의 예외 로그인은 여기서 막고, 쓰기 승인이 없는 회차에서는 그 계정이 '로그인 안 됨'일 때(브라우저
	// 문맥은 그 계정 세션을 싣지 않았을 때도) 등록 아이디·비밀번호 쌍이 정확히 든 로그인 POST만 메서드 검사의 예외로 보낸다.
	// 이미 로그인한 계정의 로그인은 account_already_logged_in으로 막는다.
	var plan loginattempt.Plan
	var loginReq loginattempt.Request
	tracked := s.login != nil
	if tracked {
		loginReq = s.loginRequestLocked(req)
		plan = s.login.Prepare(loginReq, s.loginWriteAllowed())
		if plan.Refusal != "" {
			return s.denyLocked(req, DestApproved, plan.Refusal, ""), nil
		}
	}
	deny := func(reason string) (Decision, *Ticket) {
		if plan.Login {
			s.login.NotSent(plan, loginReq.TransportRef, reason)
		}
		return s.denyLocked(req, DestApproved, reason, ""), nil
	}
	switch {
	case req.Method == "DELETE" || !hasMethod(s.target.Methods, req.Method):
		return deny(ReasonMethodNotApproved)
	case s.binding.WriteMode == exploration.ReadOnly && req.Method != "GET" && req.Method != "HEAD" && !plan.Exception:
		return deny(ReasonMethodNotApproved)
	case s.inflight >= s.binding.Limits.MaxConcurrency:
		return deny(ReasonCapExhausted)
	case s.targetCount >= s.binding.Limits.MaxRequests:
		s.closeLocked(exploration.CapExhausted)
		return deny(ReasonCapExhausted)
	}
	d, ticket := s.admitLocked(req, DestApproved, dial, s.target.SPKISHA256, canonical, "")
	ticket.loginTracked, ticket.loginPlan, ticket.loginReq = tracked, plan, loginReq
	return d, ticket
}

// approvedScopeLocked는 승인 origin 요청의 연결 주소·경로 범위 판정이다: 제어 통로가 아니고, 승인 경로 안이며 제외 경로
// 밖이고, 위험 경로가 아니다. 막으면 사유와 기록할 목적지 분류를 준다. 모델 요청(admitApproved)과 경계 대조 요청
// (admitContrast)이 같은 판정을 쓴다. 호출자는 s.mu를 보유한다.
func (s *Session) approvedScopeLocked(req Request) (DestClass, netip.AddrPort, string, string) {
	dial := netip.AddrPortFrom(s.target.ConnectIP, s.target.Port)
	if class := s.policy.classify(dial); class == DestControl {
		return DestControl, dial, "", ReasonControlEndpoint
	}
	canonical, ok := canonicalPath(req.EscapedPath)
	inScope := false
	for _, prefix := range s.target.PathPrefixes {
		inScope = inScope || pathscope.Allows(canonical, req.HasQuery, prefix)
	}
	for _, prefix := range s.target.ExcludedPrefixes {
		inScope = inScope && !excludedWithin(canonical, prefix)
	}
	switch {
	case !ok || !inScope:
		return DestApproved, dial, canonical, ReasonOutOfScopePath
	case risky(canonical, s.target.RiskyWords):
		return DestApproved, dial, canonical, ReasonRiskyPath
	}
	return DestApproved, dial, canonical, ""
}

// admitContrast는 경계가 스스로 보내는 로그인 대조 요청 하나를 판정한다(docs/contracts/model-login-attempts.md §4, 사용자
// 결정 2026-12-02 (가)). 승인 origin으로만 가는 세션 없는 GET이고, 모델 요청과 같은 승인 경로·제외 경로·위험 경로 판정과
// 탐색 대상 요청 상한을 받으며 같은 경계 기록(ingress program)에 남는다. 판정기 로그인 판정·쓰기 예외는 거치지 않는다
// (로그인이 아니다). 동시 연결 상한이면 기록 없이 busy를 돌려주고, 호출자가 잠깐 기다렸다 다시 묻는다(다시 물을 때마다 대상
// 상태를 새로 확인한다).
func (s *Session) admitContrast(ctx context.Context, req Request) (Decision, *Ticket, bool) {
	req = normalizeRequest(req)
	req.Ingress, req.Method, req.Scheme, req.Host, req.Port = ProgramIngress, http.MethodGet, s.target.scheme(), s.target.Host, s.target.Port
	req.HasAuth, req.WebSocket, req.FetchDest, req.FetchMode, req.Header, req.Body, req.ContentType = false, false, "", "", http.Header{}, nil, ""
	if ctx == nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.denyLocked(req, DestApproved, ReasonSessionClosed, ""), nil, false
	}
	// 모델 요청(Admit)과 같이 승인 대상 저장소를 다시 읽는다. 실행 중 대상 철회(target_ended)·저장소 장애·같은 판의 값
	// 바뀜이면 세션을 닫고 보내지 않는다(docs/contracts/exploration-boundary.md 실행 중 대상 철회, #1099 이동찬 리뷰 P2).
	if err := s.Check(ctx); err != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.denyLocked(req, DestApproved, s.deniedReasonLocked(ctx), ""), nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.liveLocked(ctx) {
		return s.denyLocked(req, DestApproved, s.deniedReasonLocked(ctx), ""), nil, false
	}
	dest, dial, canonical, reason := s.approvedScopeLocked(req)
	switch {
	case reason != "":
		return s.denyLocked(req, dest, reason, ""), nil, false
	case !hasMethod(s.target.Methods, http.MethodGet):
		return s.denyLocked(req, DestApproved, ReasonMethodNotApproved, ""), nil, false
	case s.targetCount >= s.binding.Limits.MaxRequests:
		s.closeLocked(exploration.CapExhausted)
		return s.denyLocked(req, DestApproved, ReasonCapExhausted, ""), nil, false
	case s.inflight >= s.binding.Limits.MaxConcurrency:
		return Decision{}, nil, true
	}
	d, ticket := s.admitLocked(req, DestApproved, dial, s.target.SPKISHA256, canonical, "")
	return d, ticket, false
}

func (s *Session) admitExternal(ctx context.Context, req Request, host string) (Decision, *Ticket) {
	deny := func(class DestClass, reason string) (Decision, *Ticket) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.denyLocked(req, class, reason, host), nil
	}
	switch {
	case s.binding.CommMode != exploration.ExternalAllowed:
		return deny(DestExternal, ReasonExternalBlockedLocal)
	case req.Ingress != BrowserIngress:
		return deny(DestExternal, ReasonExternalDirect)
	case req.WebSocket:
		return deny(DestExternal, ReasonProtocolUnsupported)
	case req.Method != "GET" && req.Method != "HEAD":
		return deny(DestExternal, ReasonExternalMethod)
	case req.FetchMode == "navigate":
		return deny(DestExternal, ReasonExternalNavigation)
	}
	var addresses []netip.Addr
	if literal, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		addresses = []netip.Addr{literal}
	} else {
		lookupCtx, cancel := context.WithDeadline(ctx, s.deadline)
		resolved, lookupErr := s.policy.Resolver.LookupNetIP(lookupCtx, "ip", host)
		cancel()
		if lookupErr != nil || len(resolved) == 0 {
			return deny(DestExternal, ReasonUnresolved)
		}
		addresses = resolved
	}
	// 이름 풀이를 기다리는 동안 대상이 철회·만료됐을 수 있다. 대기 뒤 권한을 다시 확인한다.
	if err := s.Check(ctx); err != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.denyLocked(req, DestExternal, s.deniedReasonLocked(ctx), host), nil
	}
	sort.Slice(addresses, func(i, j int) bool { return addresses[i].Less(addresses[j]) })
	// 승인 대상 서버를 다른 이름·IP 리터럴로 부르면 외부 자원이 아니다. 외부로 보내면 승인 경로·위험 경로·제외 경로·
	// SPKI 고정과 대상 요청 수를 모두 건너뛴다(#482 리뷰 R3). 승인 origin이 아니므로 막는다.
	for _, ip := range addresses {
		if ip.Unmap() == s.target.ConnectIP.Unmap() {
			return deny(DestExternal, ReasonOutOfScopeOrigin)
		}
	}
	// 풀린 주소 중 하나라도 내부·메타데이터·제어면 막는다. 섞인 응답으로 내부 주소를 고르게 하는 우회를 막는다.
	for _, ip := range addresses {
		if class := s.policy.classify(netip.AddrPortFrom(ip, req.Port)); class != DestExternal {
			return deny(class, reasonFor(class))
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.liveLocked(ctx) {
		return s.denyLocked(req, DestExternal, s.deniedReasonLocked(ctx), host), nil
	}
	if s.externalSent >= s.binding.Limits.MaxExternalRequests || s.inflight >= s.binding.Limits.MaxConcurrency {
		return s.denyLocked(req, DestExternal, ReasonCapExhausted, host), nil
	}
	return s.admitLocked(req, DestExternal, netip.AddrPortFrom(addresses[0].Unmap(), req.Port), "", "", host)
}

func sourceFor(req Request) (source, kind string) {
	if req.Ingress == DirectIngress {
		return SourceAPIReconRuntime, "api"
	}
	if req.FetchMode == "navigate" {
		if req.Method == "POST" {
			return SourceBrowserForm, "form"
		}
		return SourceBrowserNavigation, "page"
	}
	return SourceBrowserXHR, "api"
}

func boundedKeys(keys []string) []string {
	const maxKeys, maxKeyBytes = 32, 64
	out := []string{}
	for _, k := range keys {
		if k != "" && len(k) <= maxKeyBytes && len(out) < maxKeys {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// Seq는 이 요청의 경계 기록 순번이다.
func (t *Ticket) Seq() uint64 {
	if t == nil {
		return 0
	}
	return t.seq
}

// Done은 전달한 요청의 결과를 기록하고 진행 중 수를 줄인다. 승인 대상 요청만 private 관찰로 남긴다.
func (t *Ticket) Done(r Result) {
	if t == nil {
		return
	}
	t.once.Do(func() {
		s := t.s
		s.mu.Lock()
		defer s.mu.Unlock()
		at := s.policy.Now().UTC()
		pattern := ""
		if t.dest == DestApproved {
			pattern = s.policy.PathPattern(t.req.EscapedPath)
		}
		s.recordLocked(Record{SessionRef: s.binding.SessionRef, Seq: t.seq, At: at, Decision: "forwarded", Ingress: t.req.Ingress, Dest: t.dest, Method: t.req.Method, Status: r.Status, Bytes: r.Bytes,
			PathPattern: pattern, ExternalHost: t.external, FetchDest: t.req.FetchDest, FetchMode: t.req.FetchMode, HasAuthHeader: t.req.HasAuth})
		if t.probe != nil {
			// 경계 대조 요청은 탐색 관찰(진단 입력)이 아니다. 결과는 판정기에만 돌려준다.
			t.finishProbe(r)
		} else if t.dest == DestApproved {
			source, kind := sourceFor(t.req)
			transport := "http"
			if t.req.WebSocket {
				transport = "websocket"
			}
			s.observations[t.seq] = diagnosisflow.ExplorationObservation{Binding: s.flow, Seq: t.seq, At: at, Method: t.req.Method, Path: t.path, Source: source, Kind: kind, Transport: transport,
				Status: r.Status, Forwarded: true, ResponseReceived: r.ResponseReceived, QueryKeys: boundedKeys(r.QueryKeys), BodyKeys: boundedKeys(r.BodyKeys), ContentType: r.ContentType,
				ResponseContentType: r.ResponseContentType, ResponseSHA256: r.ResponseSHA256}
			// 집계를 로그인 판정보다 먼저 한다. 그래서 로그인 성공을 세운 요청은 그 계정의 확인 요청으로 세지 않는다. 로그인
			// 직후 그 한 건만으로 계정이 explored가 되지 않는다(#1052 민준 리뷰 P3-1).
			s.countCoverageLocked(t, r)
			t.finishLogin(r)
		}
		s.inflight--
		if s.inflight == 0 {
			close(s.idle)
		}
	})
}

// Records는 보호 저장소로 옮길 경계 기록과 상한으로 생략한 차단 행 수다. 공개 경로로 내보내지 않는다.
func (s *Session) Records() ([]Record, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Record{}, s.records...), s.omitted
}

// RecordsPage는 offset부터 최대 limit 행을 돌려준다. 남은 행이 있으면 next가 다음 offset이고, 없으면 0이다. 기록은
// 덧붙이기만 하므로 같은 offset은 같은 행을 가리킨다.
func (s *Session) RecordsPage(offset uint64, limit int) ([]Record, uint64, uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, next := recordPage(s.records, offset, limit)
	return rows, s.omitted, next
}

func recordPage(records []Record, offset uint64, limit int) ([]Record, uint64) {
	total := uint64(len(records))
	if limit <= 0 || offset >= total {
		return []Record{}, 0
	}
	end := offset + uint64(limit)
	var next uint64
	if end < total {
		next = end
	} else {
		end = total
	}
	return append([]Record{}, records[offset:end]...), next
}

// Reader는 서버만 쓰는 private 관찰 채널이다. diagnosisflow가 observed 발견을 같은 결속으로만 받게 한다.
func (s *Session) Reader() diagnosisflow.ExplorationReader { return sessionReader{s} }

// Sequences는 승인 대상으로 실제 전달한 요청의 순번이다(차단·외부 자원 제외).
func (s *Session) Sequences(b diagnosisflow.ExplorationBinding) ([]uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if b != s.flow {
		return nil, ErrConfig
	}
	out := make([]uint64, 0, len(s.observations))
	for seq := range s.observations {
		out = append(out, seq)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}

type sessionReader struct{ s *Session }

func (r sessionReader) Session(context.Context) (diagnosisflow.ExplorationBinding, error) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	if !r.s.active {
		return diagnosisflow.ExplorationBinding{}, ErrUnavailable
	}
	return r.s.flow, nil
}

func (r sessionReader) ReadObservation(_ context.Context, b diagnosisflow.ExplorationBinding, seq uint64) (diagnosisflow.ExplorationObservation, error) {
	r.s.mu.Lock()
	defer r.s.mu.Unlock()
	o, ok := r.s.observations[seq]
	if b != r.s.flow || !ok {
		return diagnosisflow.ExplorationObservation{}, ErrUnavailable
	}
	o.QueryKeys = append([]string(nil), o.QueryKeys...)
	o.BodyKeys = append([]string(nil), o.BodyKeys...)
	return o, nil
}

// NetResolver는 표준 resolver를 Resolver로 쓴다. 설치가 고정 resolver 주소를 줄 때 그 Dial만 쓴다.
type NetResolver struct{ *net.Resolver }

func (r NetResolver) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	return r.Resolver.LookupNetIP(ctx, network, host)
}
