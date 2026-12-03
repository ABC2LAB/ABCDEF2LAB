package e2proxy

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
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
