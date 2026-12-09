package e2proxy

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"
)

func TestObjectValuesScanBoundaryDoesNotInventID(t *testing.T) {
	start := []byte(`{"pad":0,`)
	key := []byte(`"id":"`)
	spaces := bytes.Repeat([]byte(" "), MaxObjectValueScanBytes-len(start)-len(key)-5)
	body := append(append(append(append([]byte{}, start...), spaces...), key...), []byte(`abcde-object-value"}`)...)
	if got := objectValuesFrom(body, "application/json"); containsString(got, "abcde") {
		t.Fatalf("partial JSON value retained: %v", got)
	}
	for _, tc := range []struct {
		name, media, prefix string
	}{
		{"html", "text/html", "<p>"},
		{"form", "application/x-www-form-urlencoded", "k="},
	} {
		t.Run(tc.name, func(t *testing.T) {
			padding := bytes.Repeat([]byte(" "), MaxObjectValueScanBytes-len(tc.prefix)-5)
			body := append(append([]byte(tc.prefix), padding...), []byte("abcde-object-value")...)
			if got := objectValuesFrom(body, tc.media); containsString(got, "abcde") {
				t.Fatalf("partial %s value retained: %v", tc.name, got)
			}
		})
	}
	var m objectValues
	a := HTTPObservation{ForwardAttempted: true, RequestURLDigest: "source"}
	m.observe(&a, objectTraffic{modelRequest: true, accountRef: "A", origin: "http://owned.test:80", response: body, responseType: "application/json", responseUsable: true})
	b := HTTPObservation{ForwardAttempted: true, RequestURLDigest: "target"}
	m.observe(&b, objectTraffic{modelRequest: true, accountRef: "B", origin: "http://owned.test:80", urlComponents: []string{"abcde"}})
	if len(b.URLValueAccountRefs) != 0 {
		t.Fatalf("partial JSON value became cross-account evidence: %v", b.URLValueAccountRefs)
	}
}

func TestURLValueAccountRefsMenuOnDifferentObjectPages(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if strings.HasPrefix(r.URL.Path, "/allowed/memos/") {
			_, _ = io.WriteString(w, `<a href="/allowed/contributions">Contributions</a>`)
			return
		}
		_, _ = io.WriteString(w, "ok")
	}))
	defer target.Close()
	refA, refB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	cfg := coreConfig(t, target.URL, &coreRecorder{}, 20)
	cfg.HeaderMode = HeaderTestAccountPassthrough
	cfg.ResolveSentAccount = func(h http.Header) string {
		return map[string]string{"Bearer A": refA, "Bearer B": refB}[h.Get("Authorization")]
	}
	_, call := coreOpen(t, cfg)
	send := func(path, account string) HTTPObservation {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, target.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+account)
		resp, receipt, err := call.Do(context.Background(), req)
		if err != nil || !receipt.ResponseComplete {
			t.Fatalf("%s %s: %v %+v", account, path, err, receipt)
		}
		resp.Body.Close()
		for _, obs := range call.Result().Observations {
			if obs.Sequence == receipt.Sequence {
				return obs
			}
		}
		t.Fatal("observation missing")
		return HTTPObservation{}
	}
	send("/allowed/memos/41", "A")
	send("/allowed/memos/42", "B")
	b := send("/allowed/contributions", "B")
	a := send("/allowed/contributions", "A")
	if len(b.URLValueAccountRefs) != 0 || b.RequestURLDigest == "" || b.RequestURLDigest != a.RequestURLDigest {
		t.Fatalf("menu link became an object request: B=%+v A=%+v", b, a)
	}
}

func TestURLValueAccountRefsUseSendOrderAfterLateResponse(t *testing.T) {
	postReceived, releasePost := make(chan struct{}), make(chan struct{})
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/allowed/books":
			close(postReceived)
			<-releasePost
			_, _ = io.WriteString(w, `{"created":true}`)
		case r.URL.Path == "/allowed/books":
			_, _ = io.WriteString(w, `{"books":["Quartz Atlas"]}`)
		default:
			_, _ = io.WriteString(w, `{"ok":true}`)
		}
	}))
	defer target.Close()
	refA := strings.Repeat("a", 64)
	cfg := coreConfig(t, target.URL, &coreRecorder{}, 20)
	cfg.HeaderMode = HeaderTestAccountPassthrough
	cfg.Rules[0].Methods = []string{"GET", "POST"}
	cfg.ResolveSentAccount = func(h http.Header) string {
		return map[string]string{"Bearer A": refA, "Bearer B": strings.Repeat("b", 64)}[h.Get("Authorization")]
	}
	_, call := coreOpen(t, cfg)
	send := func(method, path, account, body string) Receipt {
		t.Helper()
		req, _ := http.NewRequest(method, target.URL+path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Authorization", "Bearer "+account)
		resp, receipt, err := call.Do(context.Background(), req)
		if err != nil || !receipt.ResponseComplete {
			t.Errorf("%s %s: %v %+v", method, path, err, receipt)
			return receipt
		}
		resp.Body.Close()
		return receipt
	}
	postDone := make(chan Receipt, 1)
	go func() { postDone <- send("POST", "/allowed/books", "A", `{"title":"Quartz Atlas"}`) }()
	<-postReceived
	send("GET", "/allowed/books", "B", "")
	bReceipt := send("GET", "/allowed/books/Quartz%20Atlas", "B", "")
	close(releasePost)
	if receipt := <-postDone; !receipt.ResponseComplete {
		t.Fatal("A creation did not complete")
	}
	var b HTTPObservation
	for _, obs := range call.Result().Observations {
		if obs.Sequence == bReceipt.Sequence {
			b = obs
		}
	}
	if strings.Join(b.URLValueAccountRefs, ",") != refA {
		t.Fatalf("B read lost A's earlier body source: %+v", b)
	}
	aReceipt := send("GET", "/allowed/books/Quartz%20Atlas", "A", "")
	for _, obs := range call.Result().Observations {
		if obs.Sequence == aReceipt.Sequence && len(obs.URLValueAccountRefs) != 0 {
			t.Fatalf("A read gained reversed B source: %+v", obs)
		}
	}
	closed, err := call.Close(context.Background())
	if err != nil || !closed.Final {
		t.Fatalf("call close failed: %v %+v", err, closed)
	}
	for _, obs := range closed.Observations {
		if obs.Sequence == bReceipt.Sequence && strings.Join(obs.URLValueAccountRefs, ",") != refA {
			t.Fatalf("final trusted observation lost A source: %+v", obs)
		}
	}
}

func TestURLValueAccountRefsDoNotBackdateResponseValues(t *testing.T) {
	var m objectValues
	b := HTTPObservation{AttemptRef: "b", ForwardAttempted: true, RequestURLDigest: "target"}
	m.observe(&b, objectTraffic{modelRequest: true, accountRef: "B", origin: "http://owned.test:80",
		order: 2, urlComponents: []string{"late-id"}})
	a := HTTPObservation{AttemptRef: "a", ForwardAttempted: true, RequestURLDigest: "source"}
	m.observe(&a, objectTraffic{modelRequest: true, accountRef: "A", origin: "http://owned.test:80",
		order: 1, responseOrder: 3, responseUsable: true, responseType: "application/json", response: []byte(`{"id":"late-id"}`)})
	if refs, ok := m.refsForAttempt("b"); !ok || len(refs) != 0 {
		t.Fatalf("A's response received after B's request was backdated: %v, present=%v", refs, ok)
	}
}

// 꼬리 다시 계산(#1111 사용자 결정 2026-12-03): 늦게 들어온 기록 뒤 꼬리만 되돌렸다 다시 적용한 결과가, 모든 기록을 순번
// 순으로 처음부터 적용한 결과(동찬 0caa18bc의 전체 다시 계산)와 같아야 한다. 동시 진행 중 순번을 받고 놓으며 굳은 기록은 뺀다.
func TestObjectValuesTailReplayMatchesFullReplay(t *testing.T) {
	accounts := []string{"A", "B", "C", ""}
	pages := [][32]byte{{1}, {2}, {3}}
	for seed := int64(1); seed <= 200; seed++ {
		rng := rand.New(rand.NewSource(seed))
		var m objectValues
		type pending struct {
			order uint64
			event objectValueEvent
		}
		var queue []pending
		var all []objectValueEvent
		key := func() [][32]byte {
			out := make([][32]byte, rng.Intn(4))
			for i := range out {
				out[i] = objectValueKey("o", fmt.Sprint("v", rng.Intn(12)))
			}
			return out
		}
		for step := 0; step < 120; step++ {
			if len(queue) < 4 && rng.Intn(3) != 0 {
				o := m.reserveOrder()
				acct := accounts[rng.Intn(len(accounts))]
				ev := objectValueEvent{order: o, attempt: fmt.Sprint(o), page: pages[rng.Intn(3)], shape: pages[rng.Intn(3)],
					account: acct, anonymous: acct == "", includeRefs: acct != "", urlKeys: key(), requestKeys: key(), responseKeys: key()}
				queue = append(queue, pending{o, ev})
				continue
			}
			if len(queue) == 0 {
				continue
			}
			i := rng.Intn(len(queue))
			p := queue[i]
			queue = append(queue[:i], queue[i+1:]...)
			m.appendEvent(p.event)
			all = append(all, p.event)
			m.releaseOrder(p.order)
			// 굳지 않은 기록만 남는다: 남은 기록은 모두 진행 중인 가장 이른 순번보다 뒤다.
			earliest := uint64(1<<64 - 1)
			for _, q := range queue {
				earliest = min(earliest, q.order)
			}
			for _, e := range m.events {
				if e.order < earliest {
					t.Fatalf("seed %d: settled event %d kept (earliest in flight %d)", seed, e.order, earliest)
				}
			}
		}
		for _, p := range queue {
			m.appendEvent(p.event)
			all = append(all, p.event)
			m.releaseOrder(p.order)
		}
		if len(m.events) != 0 || m.pendingKeys != 0 || len(m.inflight) != 0 {
			t.Fatalf("seed %d: not compacted: events=%d pending=%d inflight=%d", seed, len(m.events), m.pendingKeys, len(m.inflight))
		}
		// 기준: 순번 순으로 처음부터 한 번에.
		sort.Slice(all, func(i, j int) bool { return all[i].order < all[j].order })
		var ref objectValues
		ref.refs = map[uint64][]string{}
		for i := range all {
			e := all[i]
			e.id = uint64(i + 1)
			ref.processEventLocked(&e)
			want := ref.refs[e.id]
			got, ok := m.refsForAttempt(e.attempt)
			if !ok || strings.Join(got, ",") != strings.Join(want, ",") {
				t.Fatalf("seed %d attempt %s: refs %v, full replay %v", seed, e.attempt, got, want)
			}
		}
		if len(ref.seen) != len(m.seen) {
			t.Fatalf("seed %d: seen %d vs %d", seed, len(m.seen), len(ref.seen))
		}
		for k, w := range ref.seen {
			g := m.seen[k]
			if g == nil || g.first != w.first || g.firstPage != w.firstPage || g.firstShape != w.firstShape ||
				strings.Join(g.samePage, ",") != strings.Join(w.samePage, ",") || strings.Join(g.requestedBy, ",") != strings.Join(w.requestedBy, ",") ||
				fmt.Sprint(g.requestedPage) != fmt.Sprint(w.requestedPage) || len(g.requestedPage) != len(g.requestedBy) {
				t.Fatalf("seed %d: source differs: %+v vs %+v", seed, g, w)
			}
		}
	}
}

// 꼬리 기록 상한: 앞선 순번이 오래 진행 중이어도 굳지 않은 기록의 본문 값은 실행당 MaxObjectValues를 넘지 않는다.
func TestObjectValuesPendingTailCap(t *testing.T) {
	var m objectValues
	held := m.reserveOrder() // 끝나지 않는 앞선 요청
	keys := make([][32]byte, MaxObjectValuesPerMessage)
	for i := 0; i < 20; i++ {
		for j := range keys {
			keys[j] = objectValueKey("o", fmt.Sprint(i, "-", j))
		}
		o := m.reserveOrder()
		m.appendEvent(objectValueEvent{order: o, account: "A", responseKeys: append([][32]byte(nil), keys...)})
		m.releaseOrder(o)
	}
	if len(m.events) != 20 || m.pendingKeys != MaxObjectValues {
		t.Fatalf("tail not capped: events=%d pending=%d", len(m.events), m.pendingKeys)
	}
	if got := len(m.events[19].responseKeys); got != 0 {
		t.Fatalf("event past the cap kept %d body values", got)
	}
	m.releaseOrder(held)
	if len(m.events) != 0 || m.pendingKeys != 0 {
		t.Fatalf("not compacted after the held request ended: %d %d", len(m.events), m.pendingKeys)
	}
}

// 상한이 찬 뒤 늦게 들어온 앞선 요청(#1111 이동찬 P2): 상한은 순번 순으로 걸어 앞선 요청의 값을 먼저 둔다. 뒤 계정 B가
// 응답으로 받은 값 object-X의 처음 출처는 먼저 보낸 A다.
func TestObjectValuesPendingCapKeepsEarlierOrder(t *testing.T) {
	var m objectValues
	early := m.reserveOrder() // A의 앞선 요청(아직 진행 중)
	x := objectValueKey("o", "object-X")
	keys := make([][32]byte, MaxObjectValuesPerMessage)
	for i := 0; i < MaxObjectValues/MaxObjectValuesPerMessage; i++ {
		for j := range keys {
			keys[j] = objectValueKey("o", fmt.Sprint(i, "-", j))
		}
		keys[0] = x
		o := m.reserveOrder()
		m.appendEvent(objectValueEvent{order: o, account: "B", page: [32]byte{2}, responseKeys: append([][32]byte(nil), keys...)})
		m.releaseOrder(o)
	}
	if m.pendingKeys != MaxObjectValues {
		t.Fatalf("tail not full: %d", m.pendingKeys)
	}
	m.appendEvent(objectValueEvent{order: early, account: "A", page: [32]byte{1}, requestKeys: [][32]byte{x}})
	if src := m.seen[x]; src == nil || src.first != "A" {
		t.Fatalf("earlier request's value lost its first source: %+v", src)
	}
	if m.pendingKeys != MaxObjectValues || len(m.events[0].requestKeys) != 1 {
		t.Fatalf("cap not applied in order: pending=%d first=%d", m.pendingKeys, len(m.events[0].requestKeys))
	}
	if last := m.events[len(m.events)-1]; len(last.responseKeys) != MaxObjectValuesPerMessage-1 {
		t.Fatalf("latest event not trimmed: %d", len(last.responseKeys))
	}
	m.releaseOrder(early)
	if len(m.events) != 0 || m.pendingKeys != 0 || m.seen[x].first != "A" {
		t.Fatalf("after settle: events=%d pending=%d first=%q", len(m.events), m.pendingKeys, m.seen[x].first)
	}
}
