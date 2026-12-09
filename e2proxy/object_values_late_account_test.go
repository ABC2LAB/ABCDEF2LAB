package e2proxy

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// lateAccounts는 시험용 로그인 확인 상태다. 토큰별로 pending(미확인)·confirmed(확인)·failed(실패)이고, 바뀌면 changed를 닫는다.
type lateAccounts struct {
	mu      sync.Mutex
	state   map[string]string
	refs    map[string]string
	changed chan struct{}
}

func newLateAccounts(refs map[string]string, state map[string]string) *lateAccounts {
	return &lateAccounts{state: state, refs: refs, changed: make(chan struct{})}
}

func (l *lateAccounts) token(h http.Header) string {
	return strings.TrimPrefix(h.Get("Authorization"), "Bearer ")
}

func (l *lateAccounts) set(token, state string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.state[token] = state
	close(l.changed)
	l.changed = make(chan struct{})
}

func (l *lateAccounts) install(cfg *Config) {
	cfg.HeaderMode = HeaderTestAccountPassthrough
	cfg.ResolveSentAccount = func(h http.Header) string {
		l.mu.Lock()
		defer l.mu.Unlock()
		if tk := l.token(h); l.state[tk] == "confirmed" {
			return l.refs[tk]
		}
		return ""
	}
	cfg.PendingSentAccount = func(h http.Header) PendingSession {
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.state[l.token(h)] != "pending" {
			return nil
		}
		// 손잡이는 토큰 원문 대신 digest만 든다(제품 손잡이와 같게).
		return lateHandle{l: l, digest: sha256.Sum256([]byte(l.token(h)))}
	}
	cfg.SentAccountChanged = func() <-chan struct{} {
		l.mu.Lock()
		defer l.mu.Unlock()
		return l.changed
	}
}

// lateHandle은 시험용 PendingSession이다. 토큰 digest로 상태를 다시 찾는다.
type lateHandle struct {
	l      *lateAccounts
	digest [sha256.Size]byte
}

func (h lateHandle) Resolve() (string, bool) {
	h.l.mu.Lock()
	defer h.l.mu.Unlock()
	for tk, state := range h.l.state {
		if sha256.Sum256([]byte(tk)) != h.digest {
			continue
		}
		if state == "confirmed" {
			return h.l.refs[tk], false
		}
		return "", state == "pending"
	}
	return "", false
}

// lateTarget은 A의 목록이 객체 ID를 주고, 그 ID 경로는 누구에게나 200인 대상이다.
func lateTarget(t *testing.T) *httptest.Server {
	t.Helper()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/allowed/mine":
			_, _ = io.WriteString(w, `{"item":"it-5501"}`)
		default:
			_, _ = io.WriteString(w, `{"ok":true}`)
		}
	}))
	t.Cleanup(target.Close)
	return target
}

func lateSend(t *testing.T, call *Call, url, token string) string {
	t.Helper()
	req := coreRequest(t, http.MethodGet, url)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, receipt, err := call.Do(context.Background(), req)
	if err != nil || resp == nil || receipt.Reason != Complete {
		t.Fatalf("요청 %s: receipt=%+v err=%v", url, receipt, err)
	}
	resp.Body.Close()
	return receipt.AttemptID
}

func lateObservation(t *testing.T, call *Call, attempt string) HTTPObservation {
	t.Helper()
	for _, o := range call.Result().Observations {
		if o.AttemptRef == attempt {
			return o
		}
	}
	t.Fatalf("관찰 없음: %s", attempt)
	return HTTPObservation{}
}

// waitObservation은 늦은 귀속이 끝나 cond가 참이 될 때까지 기다린다(귀속은 따로 돈다).
func waitObservation(t *testing.T, call *Call, attempt string, cond func(HTTPObservation) bool) HTTPObservation {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		o := lateObservation(t, call, attempt)
		if cond(o) || time.Now().After(deadline) {
			return o
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// 미확인 로그인 세션으로 앞서 보낸 요청(M3, 사용자 2026-12-09): 그 로그인이 뒤에 확인되면 그 요청이 받은 값이 그 계정 값이 되어,
// 확인 전·후의 B 요청 모두 A 값을 실은 것으로 센다. A 관찰도 호출이 열려 있으면 A로 귀속된다.
func TestLateConfirmedLoginAttributesEarlierRequest(t *testing.T) {
	refA, refB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	accounts := newLateAccounts(map[string]string{"token-a": refA, "token-b": refB}, map[string]string{"token-a": "pending", "token-b": "confirmed"})
	target := lateTarget(t)
	cfg := coreConfig(t, target.URL, &coreRecorder{}, 8)
	accounts.install(&cfg)
	_, call := coreOpen(t, cfg)
	early := lateSend(t, call, target.URL+"/allowed/mine", "token-a")
	if o := lateObservation(t, call, early); o.RequestAccountRef != "" {
		t.Fatalf("확인 전에 귀속함: %+v", o)
	}
	// 확인 전 B가 A의 객체를 읽는다. 이 기록은 미룬 A 기록 뒤 순번이라 A가 정해지면 다시 계산된다.
	before := lateSend(t, call, target.URL+"/allowed/items/it-5501", "token-b")
	accounts.set("token-a", "confirmed")
	if o := waitObservation(t, call, early, func(o HTTPObservation) bool { return o.RequestAccountRef != "" }); o.RequestAccountRef != refA {
		t.Fatalf("확인 뒤 A 관찰이 A로 귀속되지 않음: %+v", o)
	}
	if o := waitObservation(t, call, before, func(o HTTPObservation) bool { return len(o.URLValueAccountRefs) != 0 }); len(o.URLValueAccountRefs) != 1 || o.URLValueAccountRefs[0] != refA {
		t.Fatalf("확인 전 B 요청이 A 값으로 안 셈: %+v", o)
	}
	// 같은 요청을 다시 보내도 센다(처음 요청을 A 값으로 다시 셌으므로 requestedPage가 그 요청이다).
	after := lateSend(t, call, target.URL+"/allowed/items/it-5501", "token-b")
	if o := lateObservation(t, call, after); len(o.URLValueAccountRefs) != 1 || o.URLValueAccountRefs[0] != refA {
		t.Fatalf("확인 뒤 B 요청이 A 값으로 안 셈: %+v", o)
	}
}

// 로그인이 실패로 끝나거나, 호출 상한 시간 안에 확인되지 않거나, 기다리지 않는 세션(PendingSentAccount 거짓)이면 지금처럼 귀속 없이
// 넣는다: 그 요청이 받은 값은 근거 아님이고 B 요청은 A 값으로 세지 않는다.
func TestLateLoginNotConfirmedStaysUnattributed(t *testing.T) {
	refA, refB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	for name, tc := range map[string]struct {
		initial     string
		resolve     string
		callTimeout time.Duration
	}{
		"failed":      {"pending", "failed", time.Minute},
		"timeout":     {"pending", "", 300 * time.Millisecond},
		"not pending": {"none", "", time.Minute},
	} {
		t.Run(name, func(t *testing.T) {
			accounts := newLateAccounts(map[string]string{"token-a": refA, "token-b": refB}, map[string]string{"token-a": tc.initial, "token-b": "confirmed"})
			target := lateTarget(t)
			cfg := coreConfig(t, target.URL, &coreRecorder{}, 8)
			cfg.Limits.CallTimeout = tc.callTimeout
			accounts.install(&cfg)
			_, call := coreOpen(t, cfg)
			early := lateSend(t, call, target.URL+"/allowed/mine", "token-a")
			if tc.resolve != "" {
				accounts.set("token-a", tc.resolve)
			}
			// 미룬 기록이 들어갈 때까지 기다린다(실패·상한 시간). 들어가면 순번을 놓아 다음 요청이 그 뒤에 선다.
			deadline := time.Now().Add(5 * time.Second)
			for {
				if _, ok := call.e.objectValues.refsForAttempt(early); ok || time.Now().After(deadline) {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			// 확인되지 않은 동안 다른 갈래로 확인된 것처럼 바뀌어도(시험 전제 확인용) 이미 넣은 기록은 그대로다.
			accounts.set("token-a", "confirmed")
			if o := lateObservation(t, call, early); o.RequestAccountRef != "" {
				t.Fatalf("확인 안 된 요청을 귀속함: %+v", o)
			}
			// 상한 시간 갈래는 그 호출도 상한에 닿아 닫히므로 다음 호출로 본다.
			next := coreNextCall(t, call.e)
			b := lateSend(t, next, target.URL+"/allowed/items/it-5501", "token-b")
			if o := lateObservation(t, next, b); len(o.URLValueAccountRefs) != 0 {
				t.Fatalf("확인 안 된 세션이 받은 값을 A 값으로 셈: %+v", o)
			}
		})
	}
}

// 호출이 닫힌 뒤 확인되면 닫힌 호출 결과(Worker·러너에 넘어감)는 바꾸지 않고, 값 기억만 A로 정해 다음 호출의 B 요청이 A 값으로
// 센다.
func TestLateConfirmedAfterCallClosed(t *testing.T) {
	refA, refB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	accounts := newLateAccounts(map[string]string{"token-a": refA, "token-b": refB}, map[string]string{"token-a": "pending", "token-b": "confirmed"})
	target := lateTarget(t)
	cfg := coreConfig(t, target.URL, &coreRecorder{}, 8)
	accounts.install(&cfg)
	execution, call := coreOpen(t, cfg)
	early := lateSend(t, call, target.URL+"/allowed/mine", "token-a")
	closed, err := call.Close(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	accounts.set("token-a", "confirmed")
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, ok := execution.objectValues.refsForAttempt(early); ok || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, o := range append(closed.Observations, call.Result().Observations...) {
		if o.AttemptRef == early && o.RequestAccountRef != "" {
			t.Fatalf("닫힌 호출 결과를 바꿈: %+v", o)
		}
	}
	next := coreNextCall(t, execution)
	b := lateSend(t, next, target.URL+"/allowed/items/it-5501", "token-b")
	if o := lateObservation(t, next, b); len(o.URLValueAccountRefs) != 1 || o.URLValueAccountRefs[0] != refA {
		t.Fatalf("닫힌 뒤 확인된 A 값을 다음 호출에서 안 셈: %+v", o)
	}
}

func coreNextCall(t *testing.T, e *Execution) *Call {
	t.Helper()
	c, err := e.BeginCall(context.Background(), "command-ref-next")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_, _ = c.Close(ctx)
	})
	return c
}

// 미룬 요청이 쓰이고 응답을 받는 사이에 끝난 다른 요청의 기록도 굳지 않고 남아, 귀속이 정해지면 다시 계산된다(요청 순번을 쥠). A가
// 미확인 세션으로 본문에 값을 실어 보내고 응답이 늦는 동안 B가 그 값으로 읽으면, A가 확인된 뒤 B 요청이 A 값으로 센다.
func TestLateAttributionReplaysRequestsBetweenWriteAndResponse(t *testing.T) {
	refA, refB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	accounts := newLateAccounts(map[string]string{"token-a": refA, "token-b": refB}, map[string]string{"token-a": "pending", "token-b": "confirmed"})
	arrived, release := make(chan struct{}), make(chan struct{})
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/allowed/slow" {
			close(arrived)
			<-release
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	t.Cleanup(target.Close)
	cfg := coreConfig(t, target.URL, &coreRecorder{}, 8)
	accounts.install(&cfg)
	_, call := coreOpen(t, cfg)
	early := make(chan string, 1)
	go func() {
		req := coreRequest(t, http.MethodGet, target.URL+"/allowed/slow")
		req.Body = io.NopCloser(strings.NewReader(`{"item":"it-7701"}`))
		req.ContentLength = int64(len(`{"item":"it-7701"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer token-a")
		resp, receipt, err := call.Do(context.Background(), req)
		if err == nil && resp != nil {
			resp.Body.Close()
		}
		early <- receipt.AttemptID
	}()
	<-arrived
	between := lateSend(t, call, target.URL+"/allowed/items/it-7701", "token-b")
	close(release)
	a := <-early
	if a == "" {
		t.Fatal("A 요청이 안 나감")
	}
	accounts.set("token-a", "confirmed")
	if o := waitObservation(t, call, a, func(o HTTPObservation) bool { return o.RequestAccountRef != "" }); o.RequestAccountRef != refA {
		t.Fatalf("A 관찰: %+v", o)
	}
	if o := waitObservation(t, call, between, func(o HTTPObservation) bool { return len(o.URLValueAccountRefs) != 0 }); len(o.URLValueAccountRefs) != 1 || o.URLValueAccountRefs[0] != refA {
		t.Fatalf("A 요청과 응답 사이의 B 요청이 다시 계산되지 않음: %+v", o)
	}
}

// testDeferPrepared는 요청 URL 값 하나와 응답 값들을 든 시험용 값 키다.
func testDeferPrepared(order uint64, attempt string, values ...string) preparedObjectValues {
	return preparedObjectValues{request: objectValueEvent{order: order, attempt: attempt, urlKeys: objectValueKeys(testDeferOrigin, []string{"late-page"})},
		hasResponse: true, response: objectValueEvent{order: order, responseKeys: objectValueKeys(testDeferOrigin, values)}}
}

const testDeferOrigin = "http://target.test:80"

// testDeferKeys는 URL 값 키를 n개 든 시험용 값 키다(크기 상한 시험).
func testDeferKeys(order uint64, n int) preparedObjectValues {
	keys := make([][sha256.Size]byte, n)
	for i := range keys {
		keys[i] = sha256.Sum256([]byte(fmt.Sprint("key-", order, "-", i)))
	}
	return preparedObjectValues{request: objectValueEvent{order: order, urlKeys: keys}}
}

func evictedNow(d *deferredAttribution) bool {
	select {
	case <-d.evicted:
		return true
	default:
		return false
	}
}

// 이미 놓은 순번(기록이 들어왔거나 0)은 다시 쥐지 않는다. 쥐면 놓을 사람이 없는 순번이 진행 중으로 남아 그 뒤 기록이 끝내 굳지
// 않는다. 기다림은 수·키 상한을 넘으면 가장 오래된 것부터 밀어내고(그 자리에서 귀속 없이 기억·순번 놓음·evicted 닫힘), 끝나면
// 목록·쥔 순번이 모두 빈다.
func TestDeferOrderRefusesReleasedOrderAndEvictsOldest(t *testing.T) {
	var m objectValues
	if m.deferOrder(0, testDeferKeys(0, 1)) != nil {
		t.Fatal("0 순번을 쥠")
	}
	order := m.reserveOrder()
	d := m.deferOrder(order, testDeferKeys(order, 1))
	if d == nil || len(m.deferred) != 1 || m.deferredKeys != 1 {
		t.Fatal("진행 중 순번을 못 쥠")
	}
	m.releaseOrder(order)
	if !m.settleDeferred(d, "") || m.settleDeferred(d, "") {
		t.Fatal("기다림을 한 번만 끝내지 않음")
	}
	if m.deferOrder(order, testDeferKeys(order, 1)) != nil || len(m.inflight) != 0 || len(m.deferred) != 0 || m.deferredKeys != 0 {
		t.Fatalf("놓은 순번을 다시 쥠: %v %d", m.inflight, len(m.deferred))
	}
	// 수 상한: 하나 더 넣으면 가장 오래된 것이 밀려나고 그 순번도 놓인다.
	var waiting []*deferredAttribution
	for range MaxDeferredAttributions + 1 {
		o := m.reserveOrder()
		w := m.deferOrder(o, testDeferKeys(o, 1))
		if w == nil {
			t.Fatal("못 미룸")
		}
		m.releaseOrder(o)
		waiting = append(waiting, w)
	}
	if !evictedNow(waiting[0]) || evictedNow(waiting[1]) || len(m.deferred) != MaxDeferredAttributions || m.deferredKeys != MaxDeferredAttributions ||
		m.inflight[waiting[0].order] != 0 || len(m.inflight) != MaxDeferredAttributions {
		t.Fatalf("수 상한에서 가장 오래된 것을 밀어내지 않음: 기다림 %d·진행 중 %d", len(m.deferred), len(m.inflight))
	}
	// 키 상한: 큰 기다림이 들어오면 합이 상한 안에 들 때까지 오래된 것부터 밀려난다.
	bigOrder := m.reserveOrder()
	big := m.deferOrder(bigOrder, testDeferKeys(bigOrder, MaxDeferredKeys-2))
	m.releaseOrder(bigOrder)
	if big == nil || m.deferredKeys > MaxDeferredKeys || len(m.deferred) != 3 || !evictedNow(waiting[len(waiting)-3]) || evictedNow(waiting[len(waiting)-2]) {
		t.Fatalf("키 상한: 기다림 %d·키 %d", len(m.deferred), m.deferredKeys)
	}
	tooBig := m.reserveOrder()
	if m.deferOrder(tooBig, testDeferKeys(tooBig, MaxDeferredKeys+1)) != nil {
		t.Fatal("상한보다 큰 하나를 미룸")
	}
	m.releaseOrder(tooBig)
	settled := 0
	for _, w := range append(waiting, big) {
		if m.settleDeferred(w, "") {
			settled++
		}
	}
	if settled != 3 || len(m.inflight) != 0 || len(m.deferred) != 0 || m.deferredKeys != 0 {
		t.Fatalf("끝낸 기다림 %d, 놓지 않은 것: %v %d %d", settled, m.inflight, len(m.deferred), m.deferredKeys)
	}
}

// 상한에서 밀려난 요청은 그 자리에서 귀속 없이 기억된다. 그 뒤 로그인이 확인돼 계정 판으로 끝내려 해도 다시 기억하지 않아, 그
// 요청이 받은 값은 A 값이 되지 않는다(#1230 이동찬 P2: 밀려남과 확인이 겹쳐도 미귀속).
func TestEvictedDeferralStaysUnattributedAfterConfirm(t *testing.T) {
	var m objectValues
	o := m.reserveOrder()
	d := m.deferOrder(o, testDeferPrepared(o, "attempt-old", "it-1"))
	m.releaseOrder(o)
	var rest []*deferredAttribution
	for i := range MaxDeferredAttributions {
		oi := m.reserveOrder()
		rest = append(rest, m.deferOrder(oi, testDeferPrepared(oi, fmt.Sprint("attempt-", i), fmt.Sprint("other-", i))))
		m.releaseOrder(oi)
	}
	if !evictedNow(d) {
		t.Fatal("시험 전제: 가장 오래된 기다림이 밀려나지 않음")
	}
	if _, ok := m.refsForAttempt("attempt-old"); !ok {
		t.Fatal("밀려난 요청을 그 자리에서 기억하지 않음")
	}
	recorded := m.nextID
	if m.settleDeferred(d, "ref-a") || m.nextID != recorded {
		t.Fatal("밀려난 요청을 확인 뒤 다시 기억함")
	}
	if refs := m.crossAccountRefs(testDeferOrigin, []string{"it-1"}, "ref-b"); len(refs) != 0 {
		t.Fatalf("밀려난 요청이 받은 값을 A 값으로 셈: %v", refs)
	}
	for _, w := range rest {
		m.settleDeferred(w, "ref-a")
	}
	if refs := m.crossAccountRefs(testDeferOrigin, []string{"other-0"}, "ref-b"); len(refs) != 1 || refs[0] != "ref-a" {
		t.Fatalf("남은 기다림의 확인 귀속: %v", refs)
	}
	if len(m.inflight) != 0 || len(m.deferred) != 0 {
		t.Fatalf("놓지 않은 것: %v %d", m.inflight, len(m.deferred))
	}
}

// stuckPending은 끝내 확인도 실패도 안 되는 미확인 세션 손잡이다.
type stuckPending struct{}

func (stuckPending) Resolve() (string, bool) { return "", true }

// 밀려난 늦은 귀속은 확인을 더 기다리지 않고 곧바로 끝난다(밀려난 고루틴이 호출 상한 시간까지 남지 않음).
func TestAwaitSentAccountStopsWhenEvicted(t *testing.T) {
	e := &Execution{ctx: context.Background()}
	e.cfg.Limits.CallTimeout = time.Minute
	evicted := make(chan struct{})
	close(evicted)
	done := make(chan string, 1)
	go func() { done <- e.awaitSentAccount(stuckPending{}, evicted) }()
	select {
	case ref := <-done:
		if ref != "" {
			t.Fatalf("밀려난 기다림이 계정 %q를 줌", ref)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("밀려난 뒤에도 확인을 기다림")
	}
}

// resolvedPending은 곧바로 확인된 계정 판을 주는 손잡이다.
type resolvedPending string

func (r resolvedPending) Resolve() (string, bool) { return string(r), false }

// 밀려난 뒤 손잡이가 확인 계정을 먼저 돌려줘도(밀려남 신호보다 로그인 확인이 먼저 잡힌 경합) 관찰 계정을 고치지 않는다. 그 요청은
// 밀려날 때 이미 귀속 없이 기억됐다(#1230 이동찬 P2).
func TestLateAttributionAfterEvictionKeepsObservationUnattributed(t *testing.T) {
	refA, refB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	accounts := newLateAccounts(map[string]string{"token-a": refA, "token-b": refB}, map[string]string{"token-a": "pending", "token-b": "confirmed"})
	target := lateTarget(t)
	cfg := coreConfig(t, target.URL, &coreRecorder{}, 8)
	accounts.install(&cfg)
	e, call := coreOpen(t, cfg)
	early := lateSend(t, call, target.URL+"/allowed/mine", "token-a")
	e.objectValues.mu.Lock()
	if len(e.objectValues.deferred) != 1 {
		e.objectValues.mu.Unlock()
		t.Fatal("시험 전제: 미확인 세션 요청이 기다리지 않음")
	}
	waiting := e.objectValues.deferred[0]
	e.objectValues.mu.Unlock()
	var rest []*deferredAttribution
	for range MaxDeferredAttributions {
		o := e.objectValues.reserveOrder()
		rest = append(rest, e.objectValues.deferOrder(o, testDeferKeys(o, 1)))
		e.objectValues.releaseOrder(o)
	}
	if !evictedNow(waiting) {
		t.Fatal("시험 전제: 상한에서 밀려나지 않음")
	}
	call.attributeLater(early, resolvedPending(refA), waiting)
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if o := lateObservation(t, call, early); o.RequestAccountRef != "" {
			t.Fatalf("밀려난 요청의 관찰을 계정 %q로 고침", o.RequestAccountRef)
		}
	}
	for _, d := range rest {
		e.objectValues.settleDeferred(d, "")
	}
}

// 밀려남과 기다림 끝이 동시에 일어나도 요청 하나는 정확히 한 번, 한쪽 결과대로만 기억된다(경합 시험, -race로도 돈다).
func TestDeferredEvictionSettleRace(t *testing.T) {
	for round := range 40 {
		var m objectValues
		value := fmt.Sprint("it-race-", round)
		o := m.reserveOrder()
		d := m.deferOrder(o, testDeferPrepared(o, "attempt-race", value))
		m.releaseOrder(o)
		var settled bool
		var wg sync.WaitGroup
		start := make(chan struct{})
		var rest []*deferredAttribution
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			settled = m.settleDeferred(d, "ref-a")
		}()
		go func() {
			defer wg.Done()
			<-start
			for range MaxDeferredAttributions {
				oi := m.reserveOrder()
				rest = append(rest, m.deferOrder(oi, testDeferKeys(oi, 1)))
				m.releaseOrder(oi)
			}
		}()
		close(start)
		wg.Wait()
		refs := m.crossAccountRefs(testDeferOrigin, []string{value}, "ref-b")
		if settled != (len(refs) == 1 && refs[0] == "ref-a") || !settled && len(refs) != 0 {
			t.Fatalf("round %d: 끝냄=%t인데 B 근거 %v", round, settled, refs)
		}
		if settled == evictedNow(d) {
			t.Fatalf("round %d: 끝냄=%t·밀려남=%t", round, settled, evictedNow(d))
		}
		for _, w := range rest {
			m.settleDeferred(w, "")
		}
		if len(m.inflight) != 0 || len(m.deferred) != 0 {
			t.Fatalf("round %d: 놓지 않은 것 %v %d", round, m.inflight, len(m.deferred))
		}
	}
}

// 늦은 귀속 하나가 오래 기다려도 그 동안 다른 요청이 받은 값은 기억된다. 굳지 못한 기록의 본문 값 칸이 차면 가장 오래 기다린
// 것부터 밀어내 굳힘을 풀기 때문이다(#1230 윤재상 P2 재현: 같은 값 4096개 응답 16번 뒤 새 값).
func TestDeferralDoesNotStarveLaterValues(t *testing.T) {
	for _, n := range []int{15, 16, 17} {
		var m objectValues
		o := m.reserveOrder()
		d := m.deferOrder(o, testDeferPrepared(o, "attempt-late", "it-late"))
		m.releaseOrder(o)
		list := make([]string, MaxObjectValuesPerMessage)
		for i := range list {
			list[i] = fmt.Sprint("list-", i)
		}
		for range n {
			m.appendEvent(objectValueEvent{account: "ref-a", responseKeys: objectValueKeys(testDeferOrigin, list)})
		}
		m.appendEvent(objectValueEvent{account: "ref-b", responseKeys: objectValueKeys(testDeferOrigin, []string{"unique-late"})})
		m.settleDeferred(d, "")
		if m.seen[objectValueKey(testDeferOrigin, "unique-late")] == nil {
			t.Fatalf("n=%d: 기다림 동안 받은 새 값을 기억하지 못함", n)
		}
		if len(m.inflight) != 0 || len(m.deferred) != 0 {
			t.Fatalf("n=%d: 놓지 않은 것 %v %d", n, m.inflight, len(m.deferred))
		}
	}
}

// 뜻 모를 자격 헤더가 함께 실린 요청(인증 맥락 unknown)은 ResolveSentAccount처럼 귀속하지 않는다: 미확인 세션이어도 미루지 않고,
// 그 로그인이 뒤에 확인돼도 그 요청의 값은 A 값이 아니다.
func TestLateAttributionSkipsUnknownAuthContext(t *testing.T) {
	refA, refB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	accounts := newLateAccounts(map[string]string{"token-a": refA, "token-b": refB}, map[string]string{"token-a": "pending", "token-b": "confirmed"})
	target := lateTarget(t)
	cfg := coreConfig(t, target.URL, &coreRecorder{}, 8)
	accounts.install(&cfg)
	_, call := coreOpen(t, cfg)
	req := coreRequest(t, http.MethodGet, target.URL+"/allowed/mine")
	req.Header.Set("Authorization", "Bearer token-a")
	req.Header.Set("X-Session-Extra", "1")
	resp, receipt, err := call.Do(context.Background(), req)
	if err != nil || resp == nil || receipt.Reason != Complete {
		t.Fatalf("요청: receipt=%+v err=%v", receipt, err)
	}
	resp.Body.Close()
	if o := lateObservation(t, call, receipt.AttemptID); o.RequestAuthContext != "unknown" {
		t.Fatalf("시험 전제(인증 맥락 unknown) 아님: %+v", o)
	}
	accounts.set("token-a", "confirmed")
	time.Sleep(100 * time.Millisecond)
	if o := lateObservation(t, call, receipt.AttemptID); o.RequestAccountRef != "" {
		t.Fatalf("unknown 인증 맥락 요청을 귀속함: %+v", o)
	}
	b := lateSend(t, call, target.URL+"/allowed/items/it-5501", "token-b")
	if o := lateObservation(t, call, b); len(o.URLValueAccountRefs) != 0 {
		t.Fatalf("unknown 인증 맥락 요청이 받은 값을 A 값으로 셈: %+v", o)
	}
}
