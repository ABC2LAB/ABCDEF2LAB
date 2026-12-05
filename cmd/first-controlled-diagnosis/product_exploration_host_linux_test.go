//go:build linux

package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/exploration"
	"github.com/Autumn-27/artex/exploreboundary"
	"github.com/Autumn-27/artex/loginattempt"
	"github.com/Autumn-27/artex/server"
)

type hostTestCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
	pool *x509.CertPool
	pem  []byte
}

func newHostTestCA(t *testing.T, name string) hostTestCA {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: name}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return hostTestCA{cert: cert, key: key, pool: pool, pem: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})}
}

func (ca hostTestCA) leaf(t *testing.T, host string) (tls.Certificate, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: host}, DNSNames: []string{host}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, key.Public(), ca.key)
	if err != nil {
		t.Fatal(err)
	}
	cert, _ := x509.ParseCertificate(der)
	sum := sha256.Sum256(cert.RawSubjectPublicKeyInfo)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, hex.EncodeToString(sum[:])
}

type noExternalResolver struct{}

func (noExternalResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return nil, errors.New("no external names in this test")
}

type hostFixture struct {
	manager *exploreboundary.Manager
	host    *productExplorationHost
	rec     productTargetRecord
	binding exploration.Binding
	flow    diagnosisflow.ExplorationBinding
	target  string
	hits    *atomic.Int64
	ended   *atomic.Bool
	digest  string
	policy  productExplorationPolicy
	caPEM   []byte
}

// newHostFixture는 실제 탐색 경계(Manager·직접 입구 프록시·제어 소켓)를 같은 프로세스에 띄우고, 승인 대상 역할의 TLS
// 서버와 그 대상 등록 기록을 만든다. Docker·모델은 쓰지 않는다.
func newHostFixture(t *testing.T) hostFixture {
	t.Helper()
	const host = "owned.test"
	upstreamCA, boundaryCA := newHostTestCA(t, "upstream-ca"), newHostTestCA(t, "boundary-ca")
	leaf, spki := upstreamCA.leaf(t, host)
	hits := &atomic.Int64{}
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, `<a href="/read/item">item</a>`)
	}))
	upstream.TLS = &tls.Config{Certificates: []tls.Certificate{leaf}}
	upstream.StartTLS()
	t.Cleanup(upstream.Close)
	_, portText, _ := net.SplitHostPort(upstream.Listener.Addr().String())
	port, _ := strconv.Atoi(portText)

	manager := &exploreboundary.Manager{Policy: exploreboundary.Policy{Resolver: noExternalResolver{}, PathPattern: func(p string) string { return p }, MaxDeniedRecords: 16, Now: time.Now},
		CloseWait: time.Second}
	proxy, err := exploreboundary.NewProxy(exploreboundary.ProxyConfig{Ingress: exploreboundary.DirectIngress, Current: manager.Current, CA: boundaryCA.cert, CAKey: boundaryCA.key,
		Roots: upstreamCA.pool, MaxRequestBytes: 1 << 16, MaxResponseBytes: 1 << 16, MaxTunnels: 8, Timeout: 5 * time.Second, LeafValidity: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	manager.Proxies = []*exploreboundary.Proxy{proxy}
	front := httptest.NewServer(proxy)
	t.Cleanup(front.Close)
	// unix 소켓 경로 상한 때문에 짧은 임시 디렉터리를 쓴다.
	dir, err := os.MkdirTemp("", "jx")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "c.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = manager.Serve(ctx, listener, func(net.Conn) bool { return true }) }()
	t.Cleanup(func() { listener.Close() })

	caFile := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(caFile, boundaryCA.pem, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(boundaryCA.pem)
	policy := productExplorationPolicy{ControlSocket: socket, DirectProxy: front.URL, BoundaryCAFile: caFile, BoundaryCASHA256: hex.EncodeToString(sum[:]), MCPURL: "http://explore-mcp:8931/mcp"}
	h, err := newProductExplorationHost(policy, boundaryCA.pem)
	if err != nil {
		t.Fatal(err)
	}
	h.bashRootParent = dir
	origin := "https://" + host + ":" + portText
	rec := productTargetRecord{SelectedIP: "127.0.0.1", Target: diagnosisprep.ProductTarget{ID: "target-1", Revision: 2, Origin: origin, State: "approved", Port: port,
		PathPrefixes: []string{"/read"}, Methods: []string{"GET", "HEAD"}, TLSSPKISHA256: spki, ExpiresAt: time.Now().Add(time.Hour)}}
	binding := exploration.Binding{SessionRef: "explore-host-1", RunRef: "run-job-1", JobID: "job-1", TaskID: "7", TargetRef: "target-1", TargetRevision: 2,
		WriteMode: exploration.ReadOnly, CommMode: exploration.FullLocal, Limits: exploration.Limits{TimeBudgetSeconds: 60, MaxRequests: 5, MaxConcurrency: 2, MaxResponseBytes: 4096}}
	digest := strings.Repeat("a", 64)
	flow := diagnosisflow.ExplorationBinding{SessionRef: binding.SessionRef, RunRef: binding.RunRef, JobID: binding.JobID, TaskID: binding.TaskID, TargetRef: binding.TargetRef, TargetRevision: binding.TargetRevision, SourceDigest: digest}
	return hostFixture{manager: manager, host: h, rec: rec, binding: binding, flow: flow, target: origin, hits: hits, ended: &atomic.Bool{}, digest: digest, policy: policy, caPEM: boundaryCA.pem}
}

func (f hostFixture) current(productTargetRecord) error {
	if f.ended.Load() {
		return server.ErrFirstDiagnosisTargetEnded
	}
	return nil
}

// 설치 정책의 탐색 블록으로 만든 host가 실제 경계를 열고, 정적 fetch 본문을 같은 순번 관찰과 맞추고, 제외 경로를 막고,
// 브라우저 MCP 정보를 결속대로 주고, 마감하면 새 요청을 받지 않는다.
func TestProductExplorationHostDrivesRealBoundary(t *testing.T) {
	f := newHostFixture(t)
	host, err := f.host.factory(f.rec, f.current, f.digest, []string{"/read/admin"}, 4096, &productTargetConnection{IP: f.rec.SelectedIP, SPKI: f.rec.Target.TLSSPKISHA256, jobID: f.binding.JobID}, productExplorationLogin(nil))(t.Context(), f.binding, &agent.Worker{})
	if err != nil {
		t.Fatal(err)
	}
	if host.Reader == nil || host.Fetch == nil || host.Sequences == nil || host.Session.Boundary == nil || host.Session.StartBrowser == nil || host.Session.Redact == nil {
		t.Fatal("host is missing a capability the pipeline requires")
	}
	// 도구 결과는 가리지 않고 모델·활동 기록으로 간다(절대규칙 2, 2026-11-26 DLP 폐기): 대상이 준 세션·응답과 시험 계정 자격이
	// 그대로 남는다(탐색 모델이 직접 로그인한다).
	toolResult := "Set-Cookie: sid=synthetic-session-77aa\nAuthorization: Bearer synthetic-bearer-77aa\n" +
		`{"password":"synthetic-pass-77aa"} next ` + f.target + "/read/item"
	if got := string(host.Session.Redact([]byte(toolResult))); got != toolResult {
		t.Fatalf("exploration output changed: %q", got)
	}
	lease, err := host.Session.Boundary.Open(t.Context(), f.binding)
	if err != nil {
		t.Fatal(err)
	}
	result, err := host.Fetch(t.Context(), f.target+"/read")
	if err != nil || result.Seq == 0 || !result.Complete || result.Reason != "" || f.hits.Load() != 1 {
		t.Fatalf("static fetch through the real boundary: %+v %v hits=%d", result, err, f.hits.Load())
	}
	o, err := host.Reader.ReadObservation(t.Context(), f.flow, result.Seq)
	if err != nil || o.Path != "/read" || o.ResponseSHA256 != sha256.Sum256(result.Body) {
		t.Fatalf("observation for the fetched body: %+v %v", o, err)
	}
	seqs, err := host.Sequences(t.Context(), f.flow)
	if err != nil || len(seqs) != 1 || seqs[0] != result.Seq {
		t.Fatalf("sequences: %v %v", seqs, err)
	}
	if _, err := host.Fetch(t.Context(), f.target+"/read/admin/users"); !errors.Is(err, exploreboundary.ErrFetchRefused) || f.hits.Load() != 1 {
		t.Fatalf("excluded path reached the target: %v hits=%d", err, f.hits.Load())
	}
	browser, err := host.Session.StartBrowser(t.Context(), f.binding)
	if err != nil {
		t.Fatal(err)
	}
	info := browser.Info()
	u, _ := url.Parse(info.MCP.URL)
	if info.Binding != f.binding || info.PackageVersion != exploration.MCPPackageVersion || info.MCP.Name != exploration.MCPServerName || info.MCP.Transport != "http" || u.Host != "explore-mcp:8931" {
		t.Fatalf("browser lease info: %+v", info)
	}
	other := f.binding
	other.SessionRef = "explore-host-other"
	if _, err := host.Session.StartBrowser(t.Context(), other); !errors.Is(err, exploration.ErrBinding) {
		t.Fatal("browser lease accepted another session binding")
	}
	state, err := lease.Close(t.Context(), exploration.Completed)
	if err != nil || state.Active || state.TargetRequests != 1 {
		t.Fatalf("close: %+v %v", state, err)
	}
	if _, err := host.Fetch(t.Context(), f.target+"/read"); err == nil && f.hits.Load() != 1 {
		t.Fatal("closed session still reached the target")
	}
}

// 대상 승인이 철회·만료되면 경계를 열지 않는다. 다른 대상·판으로는 host를 만들지 않는다.
// 첫 요청을 진행 중으로 둔 채 그 뒤 두 요청을 완료한다. 경계가 상한으로 닫히면 순번이
// 더 작은 첫 요청도 뒤늦게 끝날 수 있다. 마감 파일은 경계가 닫힌 시점의 두 행이어야 한다.
func TestProductCapClosePreservesLastTwoObservations(t *testing.T) {
	f := newHostFixture(t)
	ctx := t.Context()
	f.binding.Limits.MaxRequests = 3
	connection := &productTargetConnection{IP: f.rec.SelectedIP, SPKI: f.rec.Target.TLSSPKISHA256, jobID: f.binding.JobID}
	host, err := f.host.factory(f.rec, f.current, f.digest, nil, 4096, connection, productExplorationLogin(nil))(ctx, f.binding, &agent.Worker{})
	if err != nil {
		t.Fatal(err)
	}
	lease, err := host.Session.Boundary.Open(ctx, f.binding)
	if err != nil {
		t.Fatal(err)
	}
	s := f.manager.Current()
	req := exploreboundary.Request{Ingress: exploreboundary.BrowserIngress, Method: "GET", Scheme: "https", Host: "owned.test", Port: uint16(f.rec.Target.Port)}
	admit := func(path string) *exploreboundary.Ticket {
		t.Helper()
		req.EscapedPath = path
		decision, ticket := s.Admit(ctx, req)
		if !decision.Forward || ticket == nil {
			t.Fatal(decision)
		}
		return ticket
	}
	late := admit("/read/late")
	first := admit("/read/first")
	first.Done(exploreboundary.Result{Status: 200, ResponseReceived: true})
	second := admit("/read/second")
	second.Done(exploreboundary.Result{Status: 204, ResponseReceived: true})
	if decision, _ := s.Admit(ctx, req); decision.Forward || decision.Reason != exploreboundary.ReasonCapExhausted {
		t.Fatal(decision)
	}
	late.Done(exploreboundary.Result{Status: 201, ResponseReceived: true})
	closed, err := lease.Close(ctx, exploration.Completed)
	if err != nil || closed.ClosedReason != exploration.CapExhausted {
		t.Fatal(closed, err)
	}
	if _, err := host.Reader.Session(ctx); err == nil {
		t.Fatal("종료 후 발견을 받는 세션이 열려 있음")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, capCloseObservationsFile)
	for i := 0; i < 2; i++ {
		if err := f.host.saveCapCloseObservations(ctx, dir, f.binding, f.digest); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var audit capCloseObservations
		if err := json.Unmarshal(data, &audit); err != nil {
			t.Fatal(err)
		}
		rows := audit.Observations
		if audit.Binding != f.flow || audit.Reason != exploration.CapExhausted || len(rows) != 2 ||
			rows[0].Seq != first.Seq() || rows[0].Status != 200 || rows[0].PathPattern != "/read/first" ||
			rows[1].Seq != second.Seq() || rows[1].Status != 204 || rows[1].PathPattern != "/read/second" {
			t.Fatalf("운영자 종료 기록 불일치: %+v", audit)
		}
	}
	// 발견 목록에 싣는 쪽(#1049 후속, 사용자 결정 2026-12-01): 같은 마감 행의 순번만 주고(마감 뒤에 끝난 late 제외), 닫힌
	// 세션에서도 같은 결속의 관찰을 읽을 수 있다. 다른 결속은 거부한다.
	if host.CapCloseSequences == nil {
		t.Fatal("제품 host에 상한 마감 순번 통로가 없음")
	}
	seqs, err := host.CapCloseSequences(ctx, f.flow)
	if err != nil || len(seqs) != 2 || seqs[0] != first.Seq() || seqs[1] != second.Seq() {
		t.Fatal("상한 마감 순번 불일치", seqs, err)
	}
	for _, seq := range seqs {
		o, err := host.Reader.ReadObservation(ctx, f.flow, seq)
		if err != nil || o.Seq != seq || o.Binding != f.flow || !o.Forwarded {
			t.Fatal("닫힌 세션의 상한 마감 관찰을 읽지 못함", seq, o, err)
		}
	}
	wrong := f.flow
	wrong.SessionRef += "-other"
	if _, err := host.CapCloseSequences(ctx, wrong); err == nil {
		t.Fatal("다른 결속으로 상한 마감 순번을 읽음")
	}
	if st := s.Status(); st != closed || st.TargetRequests != 3 || f.hits.Load() != 0 {
		t.Fatal("종료 기록을 읽는 동안 경계 상태나 실제 전송 수가 바뀜", st, f.hits.Load())
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("종료 기록 권한 불일치", err)
	}
	other := t.TempDir()
	if err := f.host.saveCapCloseObservations(ctx, other, f.binding, strings.Repeat("b", 64)); err == nil {
		t.Fatal("다른 회차 결속으로 종료 기록을 읽음")
	}
	if _, err := os.Stat(filepath.Join(other, capCloseObservationsFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("결속 불일치인데 파일이 있음", err)
	}
}

func TestProductExplorationHostHonorsTargetApproval(t *testing.T) {
	f := newHostFixture(t)
	f.ended.Store(true)
	host, err := f.host.factory(f.rec, f.current, f.digest, nil, 4096, &productTargetConnection{IP: f.rec.SelectedIP, SPKI: f.rec.Target.TLSSPKISHA256, jobID: f.binding.JobID}, productExplorationLogin(nil))(t.Context(), f.binding, &agent.Worker{})
	if err != nil {
		t.Fatal(err)
	}
	if lease, err := host.Session.Boundary.Open(t.Context(), f.binding); err == nil || lease != nil && f.hits.Load() != 0 {
		t.Fatalf("revoked target opened the boundary: %v", err)
	}
	wrong := f.binding
	wrong.TargetRevision = 3
	if _, err := f.host.factory(f.rec, f.current, f.digest, nil, 4096, &productTargetConnection{IP: f.rec.SelectedIP, SPKI: f.rec.Target.TLSSPKISHA256, jobID: f.binding.JobID}, productExplorationLogin(nil))(t.Context(), wrong, &agent.Worker{}); !errors.Is(err, exploration.ErrBinding) {
		t.Fatal("host accepted another target revision")
	}
}

func TestProductExplorationPolicyValidation(t *testing.T) {
	good := productExplorationPolicy{ControlSocket: "/run/explore-control/control.sock", DirectProxy: "http://explore-boundary:3129", BoundaryCAFile: "/run/explore-ca/ca.pem",
		BoundaryCASHA256: strings.Repeat("a", 64), MCPURL: "http://explore-mcp:8931/mcp"}
	if good.validate() != nil {
		t.Fatal("valid policy rejected")
	}
	for name, change := range map[string]func(*productExplorationPolicy){
		"relative socket": func(p *productExplorationPolicy) { p.ControlSocket = "control.sock" },
		"long socket": func(p *productExplorationPolicy) {
			p.ControlSocket = "/" + strings.Repeat("s", maxExplorationSocketPath)
		},
		"https proxy":       func(p *productExplorationPolicy) { p.DirectProxy = "https://explore-boundary:3129" },
		"proxy path":        func(p *productExplorationPolicy) { p.DirectProxy = "http://explore-boundary:3129/x" },
		"proxy no port":     func(p *productExplorationPolicy) { p.DirectProxy = "http://explore-boundary" },
		"proxy credentials": func(p *productExplorationPolicy) { p.DirectProxy = "http://u:p@explore-boundary:3129" },
		"relative ca":       func(p *productExplorationPolicy) { p.BoundaryCAFile = "ca.pem" },
		"bad ca digest":     func(p *productExplorationPolicy) { p.BoundaryCASHA256 = strings.Repeat("A", 64) },
		"mcp path":          func(p *productExplorationPolicy) { p.MCPURL = "http://explore-mcp:8931/other" },
		"mcp https":         func(p *productExplorationPolicy) { p.MCPURL = "https://explore-mcp:8931/mcp" },
		"external cap":      func(p *productExplorationPolicy) { p.MaxExternalRequests = maxExplorationExternal + 1 },
		"request share":     func(p *productExplorationPolicy) { p.RequestSharePercent = explorationRequestShareMax + 1 },
	} {
		p := good
		change(&p)
		if p.validate() == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := newProductExplorationHost(good, []byte("not a certificate")); err == nil {
		t.Fatal("host built without a boundary CA")
	}
}

func TestExploreTargetOfUsesRegisteredAddressAndPin(t *testing.T) {
	rec := productTargetRecord{SelectedIP: "10.0.0.5", Target: diagnosisprep.ProductTarget{ID: "t", Revision: 4, Origin: "https://app.owned.test:8443", Port: 8443,
		PathPrefixes: []string{"/api"}, Methods: []string{"GET"}, TLSSPKISHA256: strings.Repeat("b", 64), ExpiresAt: time.Unix(2000000000, 0)}}
	target, err := exploreTargetOf(rec, []string{"/api/admin"})
	if err != nil || target.Host != "app.owned.test" || target.Port != 8443 || target.ConnectIP != netip.MustParseAddr("10.0.0.5") || target.SPKISHA256 != rec.Target.TLSSPKISHA256 ||
		target.Ref != "t" || target.Revision != 4 || strings.Join(target.ExcludedPrefixes, ",") != "/api/admin" || len(target.RiskyWords) == 0 || !target.ExpiresAt.Equal(rec.Target.ExpiresAt) {
		t.Fatalf("target: %+v %v", target, err)
	}
	for name, change := range map[string]func(*productTargetRecord){
		"no ip":    func(r *productTargetRecord) { r.SelectedIP = "" },
		"http":     func(r *productTargetRecord) { r.Target.Origin = "http://app.owned.test:8443" },
		"no pin":   func(r *productTargetRecord) { r.Target.TLSSPKISHA256 = "" },
		"bad port": func(r *productTargetRecord) { r.Target.Port = 0 },
	} {
		r := rec
		change(&r)
		if _, err := exploreTargetOf(r, nil); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// 설치 정책에 탐색 블록이 있으면 실행 옵션이 실제 host를 쓴다. 외부 자원 상한은 외부 통신 승인 모드에서만 준다.
func TestProductExplorationOptionsUseInstalledHost(t *testing.T) {
	runtime, loaded, execution, flow := productExplorationFixture(t, "target-owned", "7", 1)
	f := newHostFixture(t)
	f.host.maxExternalRequests = 6
	runtime.product = &productRuntime{exploration: f.host, targets: &productTargetRegistry{}}
	options, ok := runtime.productExplorationOptions(loaded, execution, "7", flow, fixtureRunBudget)
	if !ok || options.OpenHost == nil || options.RecordCapClose == nil || options.Binding.Limits.MaxExternalRequests != 6 || options.Binding.Validate() != nil {
		t.Fatalf("installed exploration host not used: %+v", options.Binding.Limits)
	}
	loaded.launch.ModelExecutionMode = "local"
	options, _ = runtime.productExplorationOptions(loaded, execution, "7", flow, fixtureRunBudget)
	if options.OpenHost == nil || options.Binding.Limits.MaxExternalRequests != 0 || options.Binding.Validate() != nil {
		t.Fatalf("full local mode got external requests: %+v", options.Binding.Limits)
	}
	runtime.product.exploration = nil
	if options, _ = runtime.productExplorationOptions(loaded, execution, "7", flow, fixtureRunBudget); options.OpenHost != nil {
		t.Fatal("exploration host invented without an installed policy block")
	}
}

// 탐색 host는 도구 결과를 가리지 않는다(절대규칙 2, 2026-11-26 DLP 폐기): 모델 입력(Redact)은 대상 응답·시험 계정 자격·
// 대상이 발급한 세션 값을 그대로 두고, 저장 기록에 따로 거는 가림(RedactRecord)은 없다. 탐색 모델이 직접 로그인하므로
// 로그인 응답의 토큰·쿠키를 읽을 수 있어야 한다.
func TestProductExplorationHostDoesNotRedact(t *testing.T) {
	f := newHostFixture(t)
	connection := &productTargetConnection{IP: f.rec.SelectedIP, SPKI: f.rec.Target.TLSSPKISHA256, jobID: f.binding.JobID}
	host, err := f.host.factory(f.rec, f.current, f.digest, nil, 4096, connection, productExplorationLogin(nil))(t.Context(), f.binding, &agent.Worker{})
	if err != nil {
		t.Fatal(err)
	}
	if host.Session.RedactRecord != nil {
		t.Fatal("탐색 저장 기록에 따로 가림이 걸려 있음")
	}
	for _, result := range []string{
		`{"password":"tester-password"}`,
		"Set-Cookie: connect.sid=s%3Asynthetic-session-value; Path=/; HttpOnly",
		`{"token":"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ0ZXN0ZXIifQ.c3ludGhldGljLXNpZ25hdHVyZQ"}`,
		"Authorization: Bearer synthetic-bearer-token-value",
	} {
		if got := string(host.Session.Redact([]byte(result))); got != result {
			t.Fatalf("탐색 도구 결과가 바뀜: %s", got)
		}
	}
}

// 실행 옵션은 이 실행의 결속 계정 자격(실행 자료)을 탐색 지침과 경계 로그인 판정 설정에 잇는다. 탐색 기록은 그 비밀번호를
// 가리지 않고, 실행이 끝나도(clearMaterials) 도구 결과를 통째로 가리지 않는다.
func TestProductExplorationOptionsBindRunCredentials(t *testing.T) {
	runtime, loaded, execution, flow := productExplorationFixture(t, "target-owned", "7", 1)
	f := newHostFixture(t)
	runtime.product = &productRuntime{exploration: f.host, targets: &productTargetRegistry{}}
	rec := f.rec
	rec.Target.Requests = 20
	loaded.productTarget = &rec
	loaded.productConnection = &productTargetConnection{IP: rec.SelectedIP, SPKI: rec.Target.TLSSPKISHA256, jobID: execution.Job.ID}
	loaded.policy.Auth = &server.E2HTTPFileAuth{Accounts: []server.E2HTTPFileAuthAccount{{Label: "a", Credential: server.E2HTTPFilePin{File: "cred-a.json"}}}}
	loaded.materials = map[string][]byte{"cred-a.json": []byte(`{"username":"tester-a","password":"12345"}`)}
	options, ok := runtime.productExplorationOptions(loaded, execution, "7", flow, fixtureRunBudget)
	if !ok || options.OpenHost == nil {
		t.Fatal("installed exploration host not used")
	}
	// 짧은 비밀번호 계정도 탐색 지침에 들어간다(가림 때문에 빼던 #967 임시 규칙을 풂).
	if len(options.Credentials) != 1 || options.Credentials[0].Label != "a" || options.Credentials[0].Username != "tester-a" || options.Credentials[0].Password != "12345" {
		t.Fatalf("탐색 지침 자격: %d개", len(options.Credentials))
	}
	host, err := options.OpenHost(t.Context(), options.Binding, &agent.Worker{})
	if err != nil {
		t.Fatal(err)
	}
	record := `{"password":"12345"}`
	if host.Session.RedactRecord != nil || string(host.Session.Redact([]byte(record))) != record {
		t.Fatal("탐색 기록에서 시험 계정 비밀번호를 가림")
	}
	loaded.clearMaterials()
	if got := string(host.Session.Redact([]byte("after run"))); got != "after run" {
		t.Fatalf("record after run end: %s", got)
	}
}

// 모델 직접 로그인: 탐색 host는 경계 로그인 판정 설정 없이는 열지 않는다(연속 실패 상한 없이 로그인 POST가 나가지 않게).
// 판정 설정은 실행 자료의 자격과 제품 기본 상한으로 만든다.
func TestProductExplorationHostRequiresLoginConfig(t *testing.T) {
	f := newHostFixture(t)
	connection := &productTargetConnection{IP: f.rec.SelectedIP, SPKI: f.rec.Target.TLSSPKISHA256, jobID: f.binding.JobID}
	if _, err := f.host.factory(f.rec, f.current, f.digest, nil, 4096, connection, nil)(t.Context(), f.binding, &agent.Worker{}); !errors.Is(err, exploration.ErrBinding) {
		t.Fatalf("판정 설정 없이 탐색을 엶: %v", err)
	}
	login := productExplorationLogin([]agent.E2HTTPAccountCredential{{Label: "tester-a", Username: "user1", Password: "alpha-pass-1"}})
	if len(login.Accounts) != 1 || login.Accounts[0].Label != "tester-a" || login.Accounts[0].Password != "alpha-pass-1" ||
		login.MaxConsecutiveFailures != productLoginConsecutiveFailures || login.MaxContrastProbes != productLoginContrastProbes || login.TokenMinBytes != productLoginTokenMinBytes {
		t.Fatalf("판정 설정: %+v", login.Accounts)
	}
	if empty := productExplorationLogin(nil); empty == nil || len(empty.Accounts) != 0 || empty.MaxConsecutiveFailures != productLoginConsecutiveFailures {
		t.Fatal("계정 없는 회차도 상한을 지켜야 함")
	}
}

// 탐색 로그인 요약(계약 §6): 탐색 단계 행만으로 계정별 결과를 §4 규칙으로 정해 0600 파일로 남긴다. 등록 계정마다 값이 있고
// 시도가 없는 계정은 not_attempted다.
func TestWriteLoginSummaryFromExplorationRows(t *testing.T) {
	dir := t.TempDir()
	rows := []loginattempt.Row{
		{Schema: loginattempt.Schema, AttemptRef: "exploration-1", AccountLabel: "tester-a", Outcome: loginattempt.OutcomeFailed},
		{Schema: loginattempt.Schema, AttemptRef: "exploration-2", AccountLabel: "tester-a", Outcome: loginattempt.OutcomeUnconfirmed},
		{Schema: loginattempt.Schema, AttemptRef: "exploration-3", AccountLabel: "tester-b", Outcome: loginattempt.OutcomeUnconfirmed},
		{Schema: loginattempt.Schema, AttemptRef: "exploration-3", AccountLabel: "tester-b", Outcome: loginattempt.OutcomeSucceeded},
	}
	if err := writeLoginSummary(dir, loginSummary{Format: loginSummaryFormat, Exploration: loginattempt.AccountAuthOfRows(rows, []string{"tester-a", "tester-b", "tester-c"})}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, loginSummaryFile))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("요약 파일: %v %v", info, err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, loginSummaryFile))
	var got struct {
		Format      string            `json:"format"`
		Exploration map[string]string `json:"exploration"`
	}
	if json.Unmarshal(raw, &got) != nil || got.Format != loginSummaryFormat || got.Exploration["tester-a"] != loginattempt.AuthUnconfirmed ||
		got.Exploration["tester-b"] != loginattempt.AuthAuthenticated || got.Exploration["tester-c"] != loginattempt.AuthNotAttempted {
		t.Fatalf("요약: %s", raw)
	}
}

// 탐색 로그인 기록 인계(#969 동찬 리뷰 P2): 표지는 탐색 시작 때 쓰고 모두 넘겼을 때만 지운다. 경계 조회 실패·빠진 행·기록
// 쓰기 실패면 표지가 남고, 기록과 표지 저장이 모두 실패해도 시작 때 표지가 남아 진단 단계가 로그인 시도를 보내지 않는다.
func TestExplorationLoginHandoverKeepsMarkerUntilConfirmed(t *testing.T) {
	rows := []loginattempt.Row{{Schema: loginattempt.Schema, AttemptRef: "exploration-1", Identifier: "tester@owned.test", AccountLabel: "tester-a", Outcome: loginattempt.OutcomeFailed}}
	marker := func(dir string) bool {
		_, err := os.Lstat(filepath.Join(dir, server.E2HTTPLoginHistoryUnavailableFile))
		return err == nil
	}
	ok := func() ([]loginattempt.Row, uint64, error) { return rows, 0, nil }
	for _, tc := range []struct {
		name       string
		read       func() ([]loginattempt.Row, uint64, error)
		readOnly   bool
		block      string
		handedOver bool
	}{
		{"handed over", ok, false, "", true},
		{"no attempts", func() ([]loginattempt.Row, uint64, error) { return nil, 0, nil }, false, "", true},
		{"read failure", func() ([]loginattempt.Row, uint64, error) { return nil, 0, errors.New("boundary unavailable") }, false, "", false},
		{"omitted rows", func() ([]loginattempt.Row, uint64, error) { return rows, 1, nil }, false, "", false},
		// 기록 쓰기만 실패한다(기록 자리에 디렉터리). 표지는 지울 수 있어도 남아야 한다.
		{"record write fails", ok, false, server.E2HTTPLoginAttemptsFile, false},
		// 기록은 넘겼지만 표지를 지우지 못한다(표지 자리에 비어 있지 않은 디렉터리). 인계 확인이 아니다.
		{"marker removal fails", ok, false, server.E2HTTPLoginHistoryUnavailableFile, false},
		// 기록 쓰기와 표지 다시 쓰기·지우기가 모두 실패한다(디렉터리 쓰기 불가).
		{"record and marker writes fail", ok, true, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.block != "" {
				if err := os.MkdirAll(filepath.Join(dir, tc.block, "keep"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if tc.block != server.E2HTTPLoginHistoryUnavailableFile {
				if err := server.MarkLoginHistoryUnavailable(dir); err != nil {
					t.Fatal(err)
				}
			}
			if tc.readOnly {
				// 표지 파일도 읽기 전용으로 둬야 이미 있는 표지 다시 쓰기가 실패한다(디렉터리만 0500이면 0600 표지는 다시
				// 써진다, #969 동찬 리뷰 P3). 기록 생성과 표지 다시 쓰기가 둘 다 실패하는지 먼저 확인한다.
				if err := os.Chmod(filepath.Join(dir, server.E2HTTPLoginHistoryUnavailableFile), 0o400); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(dir, 0o500); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
				if server.MarkLoginHistoryUnavailable(dir) == nil || server.AppendLoginAttemptRows(dir, rows) == nil {
					t.Fatal("시험 조건: 기록 생성과 표지 다시 쓰기가 둘 다 실패해야 함")
				}
			}
			got, auth := handOverExplorationLogins(dir, tc.read, []string{"tester-a"})
			if got != tc.handedOver || marker(dir) == tc.handedOver {
				t.Fatalf("인계 %v·표지 %v, 기대 인계 %v", got, marker(dir), tc.handedOver)
			}
			if !got && auth != nil {
				t.Fatalf("인계 실패 뒤 로그인 결과를 사용함: %+v", auth)
			}
		})
	}
}
