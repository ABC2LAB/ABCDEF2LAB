package e2proxy

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

// #1111 이동찬 P2: 승인 origin이 둘이면 origin A의 객체 URL과 origin B의 같은 경로는 다른 객체다. digest가 다르고, origin A
// 트래픽에 나온 값은 origin B 요청의 근거가 되지 않는다. 같은 origin은 대소문자·기본 포트 표기가 달라도 같은 digest다.
func TestURLValueAccountRefsStayWithinOrigin(t *testing.T) {
	const marker = "Alpha Ledger 17"
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"book_title":"`+marker+`"}`)
	})
	first, second := httptest.NewServer(handler), httptest.NewServer(handler)
	defer first.Close()
	defer second.Close()
	refA, refB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	cfg := coreConfig(t, first.URL, &coreRecorder{}, 40)
	cfg.HeaderMode = HeaderTestAccountPassthrough
	cfg.Rules[0].Methods = []string{"GET", "POST"}
	other := cfg.Rules[0]
	other.Ref, other.Origin = "rule-second", second.URL
	cfg.Rules = append(cfg.Rules, other)
	cfg.ResolveSentAccount = func(header http.Header) string {
		return map[string]string{"Bearer synthetic-a": refA, "Bearer synthetic-b": refB}[header.Get("Authorization")]
	}
	_, call := coreOpen(t, cfg)
	send := func(method, origin, path, account, body string) HTTPObservation {
		t.Helper()
		var reader io.Reader
		if body != "" {
			reader = strings.NewReader(body)
		}
		req, err := http.NewRequest(method, origin+path, reader)
		if err != nil {
			t.Fatal(err)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Authorization", "Bearer "+account)
		resp, r, err := call.Do(context.Background(), req)
		if err != nil || r.Reason != Complete {
			t.Fatalf("%s %s%s: %v %+v", method, origin, path, err, r)
		}
		resp.Body.Close()
		observations := call.Result().Observations
		return observations[len(observations)-1]
	}
	bookPath := "/allowed/books/Alpha%20Ledger%2017"
	send("POST", first.URL, "/allowed/books", "synthetic-a", `{"book_title":"`+marker+`"}`)
	a := send("GET", first.URL, bookPath, "synthetic-a", "")
	b := send("GET", second.URL, bookPath, "synthetic-b", "")
	if len(b.URLValueAccountRefs) != 0 || b.RequestURLDigest == "" || b.RequestURLDigest == a.RequestURLDigest {
		t.Fatalf("other origin paired: a=%+v b=%+v", a, b)
	}
	if o := send("GET", first.URL, bookPath, "synthetic-b", ""); strings.Join(o.URLValueAccountRefs, ",") != refA || o.RequestURLDigest != a.RequestURLDigest {
		t.Fatalf("same origin not paired: %+v", o)
	}
	for _, same := range []string{"HTTP://Owned.Test:80/x", "http://owned.test/x"} {
		u, _ := url.Parse(same)
		if requestOrigin(u) != "http://owned.test:80" {
			t.Fatalf("origin %s = %s", same, requestOrigin(u))
		}
	}
	if u, _ := url.Parse("https://[::1]/x"); requestOrigin(u) != "https://[::1]:443" {
		t.Fatalf("ipv6 origin %s", requestOrigin(u))
	}
}

// 사용자 결정 2026-12-03: B 계정 요청 URL의 경로 조각·질의 값에 A 계정 트래픽(A의 요청 본문, A가 받은 응답 본문)에서 먼저 나온
// 값이 있을 때만 관찰에 A의 계정 판을 싣는다. 세션 없는 트래픽이나 B 자기 트래픽에 먼저 나온 값은 세지 않는다. 실제 E② 실행으로
// 대상 모양 넷(VAmPI·crAPI·목록·NodeGoat)과 질의 ID를 본다.
func TestURLValueAccountRefsThroughExecution(t *testing.T) {
	const marker = "Alpha Ledger 17"
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		user := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		json := func(body string) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, body)
		}
		switch {
		case r.URL.Path == "/allowed/":
			json(`{"message":"books service, see /allowed/books"}`)
		case r.URL.Path == "/allowed/books" && r.Method == http.MethodPost:
			json(`{"status":"created"}`)
		case r.URL.Path == "/allowed/books":
			json(`{"Books":[{"book_title":"` + marker + `","user":"tester-a"}]}`)
		case strings.HasPrefix(r.URL.Path, "/allowed/books/"):
			json(`{"book_title":"` + marker + `","secret":"shelf-9"}`)
		case r.URL.Path == "/allowed/identity/api/v2/user/dashboard":
			id := map[string]string{"synthetic-a": "5", "synthetic-b": "6"}[user]
			json(`{"id":` + id + `,"email":"` + user + `@example.test","role":"ROLE_USER"}`)
		case r.URL.Path == "/allowed/dashboard":
			id := map[string]string{"synthetic-a": "2", "synthetic-b": "3"}[user]
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, `<html><a href="/allowed/allocations/`+id+`">Allocations</a></html>`)
		case strings.HasPrefix(r.URL.Path, "/allowed/allocations/"):
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "<html>allocation</html>")
		case r.URL.Path == "/allowed/contact":
			json(`{"report_id":4417}`)
		case r.URL.Path == "/allowed/report":
			json(`{"report":"ok"}`)
		case r.URL.Path == "/allowed/notice":
			json(`{"ticket":"tk-5150"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer target.Close()
	refA, refB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	cfg := coreConfig(t, target.URL, &coreRecorder{}, 40)
	cfg.HeaderMode = HeaderTestAccountPassthrough
	cfg.Rules[0].Methods = []string{"GET", "POST"}
	cfg.ResolveSentAccount = func(header http.Header) string {
		return map[string]string{"Bearer synthetic-a": refA, "Bearer synthetic-b": refB}[header.Get("Authorization")]
	}
	_, call := coreOpen(t, cfg)
	send := func(method, path, account, body string) HTTPObservation {
		t.Helper()
		var reader io.Reader
		if body != "" {
			reader = strings.NewReader(body)
		}
		req, err := http.NewRequest(method, target.URL+path, reader)
		if err != nil {
			t.Fatal(err)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if account != "" {
			req.Header.Set("Authorization", "Bearer "+account)
		}
		resp, r, err := call.Do(context.Background(), req)
		if err != nil || r.Reason != Complete {
			t.Fatalf("%s %s: %v %+v", method, path, err, r)
		}
		resp.Body.Close()
		observations := call.Result().Observations
		return observations[len(observations)-1]
	}
	refs := func(o HTTPObservation) string { return strings.Join(o.URLValueAccountRefs, ",") }

	send("GET", "/allowed/", "", "")
	// VAmPI 모양: A가 만든 책 제목(A의 요청 본문)으로 B가 조회 → A. A 자신의 조회는 자기 값이라 없음.
	send("POST", "/allowed/books", "synthetic-a", `{"book_title":"`+marker+`","secret":"shelf-9"}`)
	bookPath := "/allowed/books/Alpha%20Ledger%2017"
	if o := send("GET", bookPath, "synthetic-b", ""); refs(o) != refA || o.RequestURLDigest == "" {
		t.Fatalf("VAmPI shape: B request on A's book: %+v", o)
	}
	a := send("GET", bookPath, "synthetic-a", "")
	if refs(a) != "" {
		t.Fatalf("own object counted: %+v", a)
	}
	// crAPI 모양: 두 계정이 객체 ID 없는 dashboard → 없음.
	send("GET", "/allowed/identity/api/v2/user/dashboard", "synthetic-a", "")
	if o := send("GET", "/allowed/identity/api/v2/user/dashboard", "synthetic-b", ""); refs(o) != "" {
		t.Fatalf("crAPI shape: dashboard counted: %+v", o)
	}
	// 목록 경로 → 없음.
	send("GET", "/allowed/books", "synthetic-a", "")
	if o := send("GET", "/allowed/books", "synthetic-b", ""); refs(o) != "" {
		t.Fatalf("list path counted: %+v", o)
	}
	// NodeGoat 모양: A의 응답(HTML 링크)에 나온 A의 id로 B가 요청 → A. B 자기 id는 없음.
	send("GET", "/allowed/dashboard", "synthetic-a", "")
	send("GET", "/allowed/dashboard", "synthetic-b", "")
	if o := send("GET", "/allowed/allocations/2", "synthetic-b", ""); refs(o) != refA {
		t.Fatalf("NodeGoat shape: B request on A's id: %+v", o)
	}
	if o := send("GET", "/allowed/allocations/3", "synthetic-b", ""); refs(o) != "" {
		t.Fatalf("own id counted: %+v", o)
	}
	// 질의 ID(crAPI report_id): A가 받은 응답의 report_id로 B가 조회 → A. A의 같은 URL과 digest가 같다.
	send("POST", "/allowed/contact", "synthetic-a", `{"problem":"engine"}`)
	b := send("GET", "/allowed/report?report_id=4417", "synthetic-b", "")
	a = send("GET", "/allowed/report?report_id=4417", "synthetic-a", "")
	if refs(b) != refA || b.RequestURLDigest == "" || b.RequestURLDigest != a.RequestURLDigest {
		t.Fatalf("query id: %+v %+v", b, a)
	}
	// 세션 없는 트래픽에 먼저 나온 값은 A 응답에 나중에 나와도 세지 않는다.
	send("GET", "/allowed/notice", "", "")
	send("GET", "/allowed/notice", "synthetic-a", "")
	if o := send("GET", "/allowed/report?report_id=tk-5150", "synthetic-b", ""); refs(o) != "" || o.RequestURLDigest == b.RequestURLDigest {
		t.Fatalf("anonymous value counted or digests collide: %+v", o)
	}
	// B 자기 요청 URL에 먼저 나온 값도 세지 않는다(B가 먼저 /allocations/7을 열고 나서 A 응답에 7이 나옴).
	send("GET", "/allowed/allocations/7", "synthetic-b", "")
	send("POST", "/allowed/books", "synthetic-a", `{"book_title":"7"}`)
	if o := send("GET", "/allowed/allocations/7", "synthetic-b", ""); refs(o) != "" {
		t.Fatalf("value from B's own earlier URL counted: %+v", o)
	}
	encoded, _ := json.Marshal(call.Result().Observations)
	// 경로는 기존 RequestPath 칸에 남는다(대상 값 가림 폐기). 본문 값·질의 값·자격은 관찰에 들어가지 않는다.
	for _, value := range []string{"4417", "tk-5150", "shelf-9", "engine", "synthetic-a", "synthetic-b"} {
		if strings.Contains(string(encoded), value) {
			t.Fatalf("value %q entered observations", value)
		}
	}
}

// 본문 값 뽑기: JSON은 키를 빼고 값만, 폼은 값만, 그 밖은 낱말. 길이·개수 상한.
func TestObjectValuesFrom(t *testing.T) {
	got := objectValuesFrom([]byte(`{"book_title":"Alpha Ledger","n":42,"nested":[{"id":"u-7"}]}`), "application/json")
	want := map[string]bool{"Alpha Ledger": true, "Alpha": true, "Ledger": true, "42": true, "u-7": true}
	for _, v := range got {
		if !want[v] {
			t.Fatalf("unexpected value %q (keys must not be values)", v)
		}
		delete(want, v)
	}
	if len(want) != 0 {
		t.Fatalf("missing values %v", want)
	}
	if got := objectValuesFrom([]byte("title=Alpha+Ledger&id=9"), "application/x-www-form-urlencoded"); strings.Join(got, ",") != "Alpha Ledger,Alpha,Ledger,9" && strings.Join(got, ",") != "9,Alpha Ledger,Alpha,Ledger" {
		t.Fatalf("form values %v", got)
	}
	if got := objectValuesFrom([]byte(`<a href="/allocations/2">x</a>`), "text/html"); strings.Join(got, ",") != "a,href,allocations,2,x" {
		t.Fatalf("html runs %v", got)
	}
	if got := objectValuesFrom([]byte(`{"v":"`+strings.Repeat("x", MaxObjectValueBytes+1)+`"}`), "application/json"); len(got) != 0 {
		t.Fatalf("long value kept %d", len(got))
	}
	var many strings.Builder
	for i := 0; i < MaxObjectValuesPerMessage+10; i++ {
		many.WriteString(" v")
		many.WriteString(strings.Repeat("y", 1+i%50))
		many.WriteString(string(rune('a' + i%26)))
		many.WriteString(strings.Repeat("z", i/1300))
	}
	if got := objectValuesFrom([]byte(many.String()), "text/plain"); len(got) > MaxObjectValuesPerMessage {
		t.Fatalf("per-message cap %d", len(got))
	}
}

// 실행 기억 상한: 다 차면 새 값은 기억하지 않는다. 계정 수 상한.
func TestObjectValuesMemoryLimits(t *testing.T) {
	var m objectValues
	values := make([]string, 0, MaxObjectValues+5)
	for i := 0; i < MaxObjectValues+5; i++ {
		values = append(values, "v"+strings.Repeat("x", i%7)+string(rune('a'+i%26))+itoa(i))
	}
	m.remember("http://owned.test:80", values, "acct-a", false, false)
	if len(m.seen) != MaxObjectValues {
		t.Fatalf("memory cap %d", len(m.seen))
	}
	if refs := m.crossAccountRefs("http://owned.test:80", []string{values[len(values)-1]}, "acct-b"); len(refs) != 0 {
		t.Fatal("value past the cap remembered")
	}
	if refs := m.crossAccountRefs("http://owned.test:80", []string{values[0]}, "acct-b"); strings.Join(refs, ",") != "acct-a" {
		t.Fatalf("remembered value lost %v", refs)
	}
	var n objectValues
	for i := 0; i < MaxObjectValueAccounts+3; i++ {
		n.remember("", []string{"shared"}, "acct-"+itoa(i), false, false)
	}
	if refs := n.crossAccountRefs("", []string{"shared"}, "other"); len(refs) != MaxURLValueAccountRefs {
		t.Fatalf("refs cap %d", len(refs))
	}
	if src := n.seen[objectValueKey("", "shared")]; len(src.accounts) != MaxObjectValueAccounts {
		t.Fatalf("accounts cap %d", len(src.accounts))
	}
}

func itoa(i int) string { return strconv.Itoa(i) }


// 모델 로그인 시도는 값 기억에 넣지 않는다: 세션 없이 나가는 로그인 본문의 아이디가 '세션 없는 값'이 되면 그 아이디로 객체를
// 고르는 URL을 셀 수 없다.
func TestObjectValuesSkipLoginAttempts(t *testing.T) {
	var m objectValues
	login := HTTPObservation{ForwardAttempted: true, RequestURLDigest: "d", LoginAttempt: &LoginAttemptObservation{Outcome: "succeeded"}}
	m.observe(&login, objectTraffic{modelRequest: true, anonymous: true, requestUsable: true, request: []byte(`{"username":"name1"}`), urlComponents: []string{"users", "login"}})
	if len(m.seen) != 0 {
		t.Fatalf("login traffic remembered: %d", len(m.seen))
	}
	me := HTTPObservation{ForwardAttempted: true, RequestURLDigest: "d"}
	m.observe(&me, objectTraffic{modelRequest: true, accountRef: "acct-a", responseUsable: true, response: []byte(`{"data":{"username":"name1"}}`), responseType: "application/json", urlComponents: []string{"me"}})
	b := HTTPObservation{ForwardAttempted: true, RequestURLDigest: "d2"}
	m.observe(&b, objectTraffic{modelRequest: true, accountRef: "acct-b", urlComponents: []string{"users", "v1", "name1"}})
	if strings.Join(b.URLValueAccountRefs, ",") != "acct-a" {
		t.Fatalf("value from A's identity response not counted: %v", b.URLValueAccountRefs)
	}
	// 프로그램 요청·보내지 않은 요청·URL digest 없는 요청은 기억하지도 싣지도 않는다.
	for _, tc := range []struct {
		obs HTTPObservation
		t   objectTraffic
	}{
		{HTTPObservation{ForwardAttempted: true, RequestURLDigest: "d"}, objectTraffic{accountRef: "acct-b", urlComponents: []string{"name1"}}},
		{HTTPObservation{RequestURLDigest: "d"}, objectTraffic{modelRequest: true, accountRef: "acct-b", urlComponents: []string{"name1"}}},
		{HTTPObservation{ForwardAttempted: true}, objectTraffic{modelRequest: true, accountRef: "acct-b", urlComponents: []string{"name1"}}},
	} {
		obs := tc.obs
		m.observe(&obs, tc.t)
		if len(obs.URLValueAccountRefs) != 0 {
			t.Fatalf("refs on %+v", tc)
		}
	}
}
