package exploreboundary

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/exploration"
	"github.com/Autumn-27/artex/loginattempt"
)

// contrastTarget은 로그인 화면 없이 API만 있는 SPA 대상의 흉내다. /app/api/me는 세션 쿠키가 있으면 200, 없으면 401이다.
// 받은 요청의 경로와 인증 헤더 유무만 남긴다.
type contrastTarget struct {
	mu   sync.Mutex
	hits []contrastHit
}

type contrastHit struct {
	path    string
	query   string
	cookie  bool
	authHdr bool
}

func (c *contrastTarget) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	c.hits = append(c.hits, contrastHit{path: r.URL.EscapedPath(), query: r.URL.RawQuery, cookie: r.Header.Get("Cookie") != "", authHdr: r.Header.Get("Authorization") != ""})
	c.mu.Unlock()
	if r.Header.Get("Cookie") == "" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (c *contrastTarget) seen() []contrastHit {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]contrastHit(nil), c.hits...)
}

// contrastSession은 실제 http 대상(httptest)에 닿는 탐색 세션·판정기·대조 송신기를 만든다. 모델 요청은 Admit·Done으로
// 흉내 내고(대상에 보내지 않음), 대조 요청만 송신기가 실제로 보낸다.
func contrastSession(t *testing.T, maxRequests uint64) (*Session, *contrastTarget) {
	t.Helper()
	target := &contrastTarget{}
	upstream := httptest.NewServer(target)
	t.Cleanup(upstream.Close)
	_, portText, _ := net.SplitHostPort(upstream.Listener.Addr().String())
	port, _ := strconv.ParseUint(portText, 10, 16)
	_, source, _ := fixtureSession(t, exploration.ApprovedWrites, exploration.FullLocal, func(tg *Target, p *Policy) {
		tg.Scheme, tg.SPKISHA256 = "http", ""
		tg.Port, tg.ConnectIP = uint16(port), netip.MustParseAddr("127.0.0.1")
		tg.ExpiresAt = time.Now().Add(time.Hour)
		p.Now = time.Now
	})
	b := fixtureBinding(exploration.ApprovedWrites, exploration.FullLocal)
	b.Limits.MaxRequests = maxRequests
	s, err := Open(t.Context(), b, fixtureDigest, source, Policy{Resolver: fakeResolver{}, PathPattern: func(p string) string { return "pattern:" + p }, MaxDeniedRecords: 64, Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AttachLogin(LoginConfig{Accounts: loginAccounts, MaxConsecutiveFailures: 3, MaxContrastProbes: 3, TokenMinBytes: 16}); err != nil {
		t.Fatal(err)
	}
	mitm := newTestCA(t, "boundary-ca")
	proxy, err := NewProxy(ProxyConfig{Ingress: DirectIngress, Current: func() *Session { return s }, CA: mitm.cert, CAKey: mitm.key, Roots: mitm.pool,
		MaxRequestBytes: proxyMaxBody, MaxResponseBytes: proxyMaxResponse, MaxTunnels: proxyMaxTunnels, Timeout: proxyTimeout, LeafValidity: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		proxy.RunContrastProbes(s)
	}()
	t.Cleanup(func() {
		if _, err := s.Close(t.Context(), exploration.Completed); err != nil {
			t.Error(err)
		}
		<-done
	})
	return s, target
}

// SPA처럼 로그인 전 세션 없는 인증 경로 응답이 없는 회차: 모델이 직접 입구로 JSON 로그인 → 세션으로 /app/api/me 200. 관찰
// 대조가 없으니 경계가 같은 URL을 세션 없이 한 번 보내고(401), 그 대조로 로그인 성공이 선다(contrast_source probe).
func TestExplorationContrastProbeConfirmsSPALogin(t *testing.T) {
	s, target := contrastSession(t, 16)
	login := Request{Ingress: DirectIngress, Method: "POST", Scheme: "http", Host: fixtureHost, Port: s.target.Port, EscapedPath: "/app/api/login",
		ContentType: "application/json", Body: []byte(`{"username":"user1","password":"alpha-pass-1"}`), Header: http.Header{}}
	d, ticket := s.Admit(t.Context(), login)
	if !d.Forward {
		t.Fatal(d)
	}
	ticket.Done(Result{Status: 200, ResponseReceived: true, ResponseHeader: http.Header{"Set-Cookie": {"sid=spa-session-value-0042; Path=/"}}})
	me := Request{Ingress: DirectIngress, Method: "GET", Scheme: "http", Host: fixtureHost, Port: s.target.Port, EscapedPath: "/app/api/me", RawQuery: "view=full", HasQuery: true,
		Header: http.Header{"Cookie": {"sid=spa-session-value-0042"}}, HasAuth: true}
	d, ticket = s.Admit(t.Context(), me)
	if !d.Forward {
		t.Fatal(d)
	}
	ticket.Done(Result{Status: 200, ResponseReceived: true, ResponseHeader: http.Header{}})
	deadline := time.Now().Add(proxyTimeout)
	for s.login.AccountAuth()["tester-a"] != loginattempt.AuthAuthenticated {
		if time.Now().After(deadline) {
			t.Fatalf("대조 요청으로 성공이 서지 않음: %v rows=%+v hits=%+v", s.login.AccountAuth(), lastRow(t, s), target.seen())
		}
		time.Sleep(10 * time.Millisecond)
	}
	hits := target.seen()
	if len(hits) != 1 || hits[0].path != "/app/api/me" || hits[0].query != "view=full" || hits[0].cookie || hits[0].authHdr {
		t.Fatalf("대조 요청이 같은 URL을 세션 없이 한 번 보내지 않음: %+v", hits)
	}
	row := lastRow(t, s)
	if row.Outcome != loginattempt.OutcomeSucceeded || row.Followup != loginattempt.FollowupContrast || row.ContrastSource != loginattempt.ContrastProbe || row.ContrastProbes != 1 {
		t.Fatalf("로그인 행: %+v", row)
	}
	waitIdle(t, s)
	rec := lastRecord(t, s)
	if rec.Decision != "forwarded" || rec.Ingress != ProgramIngress || rec.Dest != DestApproved || rec.Method != "GET" || rec.Status != http.StatusUnauthorized ||
		rec.HasAuthHeader || rec.PathPattern != "pattern:/app/api/me" {
		t.Fatalf("경계 기록: %+v", rec)
	}
	// 대조 요청은 탐색 대상 요청 수에 들고, 탐색 관찰(진단 입력)에는 들지 않는다.
	if st := s.Status(); st.TargetRequests != 3 {
		t.Fatalf("탐색 요청 수 %d", st.TargetRequests)
	}
	if seqs, _ := s.Sequences(s.flow); len(seqs) != 2 {
		t.Fatalf("관찰 %v", seqs)
	}
}

// 대조 요청도 탐색 대상 요청 상한 안이다. 상한에 닿았으면 보내지 않고 막은 행만 남기며, 로그인은 확인 안 됨으로 남는다.
func TestExplorationContrastProbeStaysWithinBudget(t *testing.T) {
	s, target := contrastSession(t, 2)
	login := Request{Ingress: DirectIngress, Method: "POST", Scheme: "http", Host: fixtureHost, Port: s.target.Port, EscapedPath: "/app/api/login",
		ContentType: "application/json", Body: []byte(`{"username":"user1","password":"alpha-pass-1"}`), Header: http.Header{}}
	d, ticket := s.Admit(t.Context(), login)
	if !d.Forward {
		t.Fatal(d)
	}
	ticket.Done(Result{Status: 200, ResponseReceived: true, ResponseHeader: http.Header{"Set-Cookie": {"sid=spa-session-value-0042; Path=/"}}})
	me := Request{Ingress: DirectIngress, Method: "GET", Scheme: "http", Host: fixtureHost, Port: s.target.Port, EscapedPath: "/app/api/me", Header: http.Header{"Cookie": {"sid=spa-session-value-0042"}}, HasAuth: true}
	d, ticket = s.Admit(t.Context(), me)
	if !d.Forward {
		t.Fatal(d)
	}
	ticket.Done(Result{Status: 200, ResponseReceived: true, ResponseHeader: http.Header{}})
	deadline := time.Now().Add(proxyTimeout)
	for {
		records, _ := s.Records()
		if len(records) == 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("대조 요청 판정 기록이 없음: %+v", records)
		}
		time.Sleep(10 * time.Millisecond)
	}
	rec := lastRecord(t, s)
	if rec.Decision != "denied" || rec.Reason != ReasonCapExhausted || rec.Ingress != ProgramIngress {
		t.Fatalf("상한 뒤 대조 요청 기록: %+v", rec)
	}
	if hits := target.seen(); len(hits) != 0 {
		t.Fatalf("상한을 넘어 대상에 보냄: %+v", hits)
	}
	if st := s.Status(); st.TargetRequests != 2 {
		t.Fatalf("탐색 요청 수 %d", st.TargetRequests)
	}
	if got := s.login.AccountAuth()["tester-a"]; got != loginattempt.AuthUnconfirmed {
		t.Fatalf("대조 없이 확인됨: %s", got)
	}
}

// 대조 요청 판정은 모델 요청과 같은 경로 판정을 쓴다: 제외 경로·위험 경로·승인 경로 밖은 보내지 않고 막은 행(ingress
// program)만 남긴다. 대조 입구 표시는 프록시 요청으로 만들 수 없다.
func TestExplorationContrastProbeScope(t *testing.T) {
	s, _, _ := fixtureSession(t, exploration.ApprovedWrites, exploration.FullLocal, nil)
	for _, tc := range []struct {
		path   string
		reason string
	}{
		{"/app/admin/users", ReasonOutOfScopePath},
		{"/app/logout", ReasonRiskyPath},
		{"/other/me", ReasonOutOfScopePath},
	} {
		d, ticket, busy := s.admitContrast(t.Context(), Request{EscapedPath: tc.path})
		if d.Forward || ticket != nil || busy || d.Reason != tc.reason {
			t.Fatalf("%s: %+v busy=%v", tc.path, d, busy)
		}
		if rec := lastRecord(t, s); rec.Ingress != ProgramIngress || rec.Decision != "denied" || rec.Reason != tc.reason || rec.Method != "GET" || rec.HasAuthHeader {
			t.Fatalf("%s 기록: %+v", tc.path, rec)
		}
	}
	d, ticket, busy := s.admitContrast(t.Context(), Request{EscapedPath: "/app/item", RawQuery: "id=3", HasQuery: true, Header: http.Header{"Cookie": {"sid=x"}}, HasAuth: true, Method: "POST"})
	if !d.Forward || busy || ticket == nil || ticket.req.Method != "GET" || ticket.req.HasAuth || len(ticket.req.Header) != 0 || ticket.req.Ingress != ProgramIngress {
		t.Fatalf("범위 안 대조 요청: %+v %+v", d, ticket)
	}
	ticket.Done(Result{Status: 401, ResponseReceived: true})
	forged := approved("GET", "/app/item")
	forged.Ingress = ProgramIngress
	if d, _ := s.Admit(t.Context(), forged); d.Forward || d.Reason != ReasonProtocolUnsupported {
		t.Fatalf("프록시 요청이 대조 입구로 들어옴: %+v", d)
	}
}

// 대조 요청은 동시 연결 상한에서 기록 없이 기다린다(막은 행을 남기지 않음).
func TestExplorationContrastProbeWaitsForConcurrency(t *testing.T) {
	s, _, _ := fixtureSession(t, exploration.ApprovedWrites, exploration.FullLocal, nil)
	var tickets []*Ticket
	for i := 0; i < fixtureMaxConc; i++ {
		d, ticket := s.Admit(t.Context(), approved("GET", "/app/item"))
		if !d.Forward {
			t.Fatal(d)
		}
		tickets = append(tickets, ticket)
	}
	before, _ := s.Records()
	if d, ticket, busy := s.admitContrast(t.Context(), Request{EscapedPath: "/app/item"}); d.Forward || ticket != nil || !busy {
		t.Fatalf("동시 상한에서 대조 요청: %+v busy=%v", d, busy)
	}
	if after, _ := s.Records(); len(after) != len(before) {
		t.Fatal("동시 상한 대기를 막은 행으로 남김")
	}
	for _, ticket := range tickets {
		ticket.Done(Result{Status: 200, ResponseReceived: true})
	}
}

func waitIdle(t *testing.T, s *Session) {
	t.Helper()
	deadline := time.Now().Add(proxyTimeout)
	for {
		s.mu.Lock()
		n := s.inflight
		s.mu.Unlock()
		if n == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("진행 중 요청이 끝나지 않음")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// 제어 소켓 open으로 판정 설정을 받은 세션은 경계 프록시가 대조 요청 송신기를 띄운다(조립 전체). 브라우저 프록시가 앞에
// 있어도 직접 입구 프록시가 보낸다.
func TestControlOpenStartsContrastProbes(t *testing.T) {
	m, client, source := controlFixture(t, sameUID)
	target := &contrastTarget{}
	upstream := httptest.NewServer(target)
	t.Cleanup(upstream.Close)
	_, portText, _ := net.SplitHostPort(upstream.Listener.Addr().String())
	port, _ := strconv.ParseUint(portText, 10, 16)
	source.mu.Lock()
	source.target.Scheme, source.target.SPKISHA256 = "http", ""
	source.target.Port, source.target.ConnectIP = uint16(port), netip.MustParseAddr("127.0.0.1")
	source.mu.Unlock()
	mitm := newTestCA(t, "boundary-ca")
	for _, ingress := range []Ingress{BrowserIngress, DirectIngress} {
		proxy, err := NewProxy(ProxyConfig{Ingress: ingress, Current: m.Current, CA: mitm.cert, CAKey: mitm.key, Roots: mitm.pool,
			MaxRequestBytes: proxyMaxBody, MaxResponseBytes: proxyMaxResponse, MaxTunnels: proxyMaxTunnels, Timeout: proxyTimeout, LeafValidity: time.Hour})
		if err != nil {
			t.Fatal(err)
		}
		m.Proxies = append(m.Proxies, proxy)
	}
	if p := m.contrastProber(); p == nil || p.cfg.Ingress != DirectIngress {
		t.Fatal("대조 송신 프록시가 직접 입구가 아님")
	}
	binding := fixtureBinding(exploration.ApprovedWrites, exploration.FullLocal)
	binding.Limits.MaxRequests = 16
	login := &WireLogin{Accounts: []WireLoginAccount{{Label: "tester-a", Username: "user1", Password: "alpha-pass-1"}}, MaxConsecutiveFailures: 3, MaxContrastProbes: 3, TokenMinBytes: 16}
	lease, err := ControlBoundary{Client: client, SourceDigest: fixtureDigest, Target: source.Current, Login: login}.Open(t.Context(), binding)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = lease.Close(t.Context(), exploration.Completed) })
	s := m.Current()
	d, ticket := s.Admit(t.Context(), Request{Ingress: DirectIngress, Method: "POST", Scheme: "http", Host: fixtureHost, Port: uint16(port), EscapedPath: "/app/api/login",
		ContentType: "application/json", Body: []byte(`{"username":"user1","password":"alpha-pass-1"}`), Header: http.Header{}})
	if !d.Forward {
		t.Fatal(d)
	}
	ticket.Done(Result{Status: 200, ResponseReceived: true, ResponseHeader: http.Header{"Set-Cookie": {"sid=spa-session-value-0042; Path=/"}}})
	d, ticket = s.Admit(t.Context(), Request{Ingress: DirectIngress, Method: "GET", Scheme: "http", Host: fixtureHost, Port: uint16(port), EscapedPath: "/app/api/me",
		Header: http.Header{"Cookie": {"sid=spa-session-value-0042"}}, HasAuth: true})
	if !d.Forward {
		t.Fatal(d)
	}
	ticket.Done(Result{Status: 200, ResponseReceived: true, ResponseHeader: http.Header{}})
	deadline := time.Now().Add(proxyTimeout)
	for s.login.AccountAuth()["tester-a"] != loginattempt.AuthAuthenticated {
		if time.Now().After(deadline) {
			t.Fatalf("open으로 연 세션의 대조 요청이 안 나감: %+v", target.seen())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if hits := target.seen(); len(hits) != 1 || hits[0].cookie {
		t.Fatalf("대조 요청 %+v", hits)
	}
}

// 대조 요청도 모델 요청과 같이 승인 대상 저장소를 다시 읽는다: 실행 중 철회면 target_ended로, 저장소 장애면 보내지 않고
// 세션을 닫는다. 동시 상한을 기다린 뒤 다시 물을 때도 새로 확인한다(#1099 이동찬 리뷰 P2).
func TestExplorationContrastProbeRechecksTarget(t *testing.T) {
	s, source, _ := fixtureSession(t, exploration.ApprovedWrites, exploration.FullLocal, nil)
	source.set(ErrTargetEnded)
	if d, ticket, busy := s.admitContrast(t.Context(), Request{EscapedPath: "/app/item"}); d.Forward || ticket != nil || busy || d.Reason != ReasonTargetEnded {
		t.Fatalf("철회된 대상에 대조 요청: %+v busy=%v", d, busy)
	}
	if st := s.Status(); st.ClosedReason != exploration.TargetEnded {
		t.Fatalf("철회 뒤 세션 %+v", st)
	}
	if rec := lastRecord(t, s); rec.Ingress != ProgramIngress || rec.Decision != "denied" || rec.Reason != ReasonTargetEnded {
		t.Fatalf("철회 기록 %+v", rec)
	}
	s, source, _ = fixtureSession(t, exploration.ApprovedWrites, exploration.FullLocal, nil)
	source.set(errors.New("registry unavailable"))
	if d, ticket, _ := s.admitContrast(t.Context(), Request{EscapedPath: "/app/item"}); d.Forward || ticket != nil {
		t.Fatalf("저장소 장애에 대조 요청: %+v", d)
	}
	if st := s.Status(); st.ClosedReason != exploration.BoundaryUnavailable {
		t.Fatalf("저장소 장애 뒤 세션 %+v", st)
	}
	// 동시 상한으로 기다리는 사이 철회되면 다시 물을 때 막힌다.
	s, source, _ = fixtureSession(t, exploration.ApprovedWrites, exploration.FullLocal, nil)
	var tickets []*Ticket
	for i := 0; i < fixtureMaxConc; i++ {
		d, ticket := s.Admit(t.Context(), approved("GET", "/app/item"))
		if !d.Forward {
			t.Fatal(d)
		}
		tickets = append(tickets, ticket)
	}
	if _, _, busy := s.admitContrast(t.Context(), Request{EscapedPath: "/app/item"}); !busy {
		t.Fatal("동시 상한인데 기다리지 않음")
	}
	source.set(ErrTargetEnded)
	for _, ticket := range tickets {
		ticket.Done(Result{Status: 200, ResponseReceived: true})
	}
	if d, ticket, busy := s.admitContrast(t.Context(), Request{EscapedPath: "/app/item"}); d.Forward || ticket != nil || busy || d.Reason != ReasonTargetEnded {
		t.Fatalf("기다린 뒤 철회된 대상에 대조 요청: %+v busy=%v", d, busy)
	}
}

// 평가 upstream(평문)인 배치에서 https 대상이면 대조 요청도 forward처럼 protocol_unsupported로 막고 보내지 않는다.
func TestExplorationContrastProbeRefusesHTTPSUnderEvalUpstream(t *testing.T) {
	s, _, _ := fixtureSession(t, exploration.ApprovedWrites, exploration.FullLocal, nil)
	if err := s.AttachLogin(LoginConfig{Accounts: loginAccounts, MaxConsecutiveFailures: 3, MaxContrastProbes: 3, TokenMinBytes: 16}); err != nil {
		t.Fatal(err)
	}
	mitm := newTestCA(t, "boundary-ca")
	proxy, err := NewProxy(ProxyConfig{Ingress: DirectIngress, Current: func() *Session { return s }, CA: mitm.cert, CAKey: mitm.key, Roots: mitm.pool,
		MaxRequestBytes: proxyMaxBody, MaxResponseBytes: proxyMaxResponse, MaxTunnels: proxyMaxTunnels, Timeout: proxyTimeout, LeafValidity: time.Hour,
		EvalUpstream: netip.MustParseAddrPort("127.0.0.1:9")})
	if err != nil {
		t.Fatal(err)
	}
	proxy.sendContrast(s, loginattempt.Probe{Path: "/app/item"})
	if rec := lastRecord(t, s); rec.Ingress != ProgramIngress || rec.Decision != "denied" || rec.Reason != ReasonProtocolUnsupported {
		t.Fatalf("평가 upstream https 대조 요청 기록 %+v", rec)
	}
	if st := s.Status(); st.TargetRequests != 0 {
		t.Fatalf("보내지 않은 대조 요청을 셈 %d", st.TargetRequests)
	}
}

// 대조 요청 응답 본문은 응답 상한 안에서 끝까지 읽었을 때만 판정 상한까지 판정기로 간다. 넘으면 상태·헤더만 간다.
func TestContrastResultBodyBounds(t *testing.T) {
	resp := func(body string) *http.Response {
		return &http.Response{StatusCode: 401, Header: http.Header{"Content-Type": {"text/html"}}, Body: io.NopCloser(strings.NewReader(body))}
	}
	r := contrastResult(resp("<form>login</form>"), 64)
	if !r.ResponseReceived || r.Status != 401 || string(r.ResponseBody) != "<form>login</form>" || r.ResponseContentType != "text/html" {
		t.Fatalf("상한 안 응답 %+v", r)
	}
	r = contrastResult(resp(strings.Repeat("x", 65)), 64)
	if !r.ResponseReceived || r.Status != 401 || r.ResponseBody != nil || r.Bytes != 65 {
		t.Fatalf("상한 넘는 응답의 본문을 넘김 %+v", r)
	}
	long := strings.Repeat("y", loginattempt.MaxObservedBodyBytes+10)
	if r = contrastResult(resp(long), int64(len(long))); len(r.ResponseBody) != loginattempt.MaxObservedBodyBytes {
		t.Fatalf("판정 상한으로 자르지 않음 %d", len(r.ResponseBody))
	}
}
