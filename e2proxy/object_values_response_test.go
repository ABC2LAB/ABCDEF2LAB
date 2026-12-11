package e2proxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// 응답 속 다른 계정 값 신호(d-confirm-boost D1) 시험. 판정은 object_values.go 머리 설명과 docs/contracts/idor-goal-evidence.md
// '응답 속 다른 계정 값' 절을 따른다.

const responseRefsOrigin = "http://owned.test:80"

func responseTraffic(account string, anonymous, sessionless bool, path []string, requestBody, response string) objectTraffic {
	t := objectTraffic{modelRequest: true, accountRef: account, anonymous: anonymous, sessionless: sessionless,
		origin: responseRefsOrigin, urlComponents: path}
	if requestBody != "" {
		t.requestUsable, t.request, t.requestType = true, []byte(requestBody), "application/json"
	}
	if response != "" {
		t.responseUsable, t.response, t.responseType = true, []byte(response), "application/json"
	}
	return t
}

func observeResponse(m *objectValues, attempt string, t objectTraffic) HTTPObservation {
	obs := HTTPObservation{ForwardAttempted: true, RequestURLDigest: "d", StatusCode: http.StatusOK, AttemptRef: attempt}
	m.observe(&obs, t)
	return obs
}

func joinedResponseRefs(o HTTPObservation) string {
	return strings.Join(o.ResponseValueAccountRefs, ",")
}

// A가 자기 요청 본문에 쓴 값이 B(또는 등록 계정으로 풀리지 않은 세션)의 응답에 통째로 나오면 A다. A 자신의 응답은 세지 않는다.
func TestResponseValueAccountRefsAuthoredValue(t *testing.T) {
	var m objectValues
	observeResponse(&m, "a1", responseTraffic("A", false, false, []string{"books"}, `{"title":"Ledger of Alder","copies":3}`, `{"status":"created"}`))
	list := `{"books":[{"title":"Ledger of Alder","owner":"x"}]}`
	if got := joinedResponseRefs(observeResponse(&m, "b1", responseTraffic("B", false, false, []string{"books"}, "", list))); got != "A" {
		t.Fatalf("B list refs = %q, want A", got)
	}
	if got := joinedResponseRefs(observeResponse(&m, "a2", responseTraffic("A", false, false, []string{"books"}, "", list))); got != "" {
		t.Fatalf("A's own value counted: %q", got)
	}
	// 세션을 실었지만 등록 계정으로 풀리지 않은 요청(계정 판 없음)도 다른 계정 값을 받으면 싣는다. 공개 표시는 하지 않는다.
	if got := joinedResponseRefs(observeResponse(&m, "u1", responseTraffic("", true, false, []string{"books"}, "", list))); got != "A" {
		t.Fatalf("unattributed session refs = %q, want A", got)
	}
	if got := joinedResponseRefs(observeResponse(&m, "b2", responseTraffic("B", false, false, []string{"books"}, "", list))); got != "A" {
		t.Fatalf("unattributed session made the value public: %q", got)
	}
	if refs, ok := m.responseRefsForAttempt("b1"); !ok || strings.Join(refs, ",") != "A" {
		t.Fatalf("attempt refs = %v %v", refs, ok)
	}
}

// 세지 않는 것: 같은 요청의 URL·본문에 실은 값(되울림), 짧은 값, 낱말로만 나온 값, A가 쓰기 전에 이미 나온 값, 수 하나.
func TestResponseValueAccountRefsExclusions(t *testing.T) {
	var m objectValues
	// A가 쓰기 전에 B 응답에 먼저 나온 값은 A가 쓴 값이 아니다.
	observeResponse(&m, "b0", responseTraffic("B", false, false, []string{"catalog"}, "", `{"genre":"long-standing-genre"}`))
	observeResponse(&m, "a1", responseTraffic("A", false, false, []string{"books"},
		`{"title":"Ledger of Alder","tag":"short","genre":"long-standing-genre","pages":123456}`, `{"status":"created"}`))
	for _, tc := range []struct {
		name, body, response string
		path                 []string
	}{
		{"echo in body", `{"q":"Ledger of Alder"}`, `{"results":["Ledger of Alder"]}`, []string{"search"}},
		{"echo in URL", "", `{"title":"Ledger of Alder"}`, []string{"books", "Ledger of Alder"}},
		{"short value", "", `{"tag":"short"}`, []string{"tags"}},
		{"word inside a longer text", "", `{"message":"found Ledger of Alder here"}`, []string{"books"}},
		{"value seen before A wrote it", "", `{"genre":"long-standing-genre"}`, []string{"catalog"}},
	} {
		if got := joinedResponseRefs(observeResponse(&m, "b-"+tc.name, responseTraffic("B", false, false, tc.path, tc.body, tc.response))); got != "" {
			t.Fatalf("%s: refs = %q", tc.name, got)
		}
	}
	// 6바이트 이상 수는 A가 쓴 값이다(전화번호 같은 값).
	if got := joinedResponseRefs(observeResponse(&m, "b-num", responseTraffic("B", false, false, []string{"stats"}, "", `{"pages":123456}`))); got != "A" {
		t.Fatalf("long number refs = %q, want A", got)
	}
}

// 자격 헤더 없이 받은 응답은 그 요청 자신에는 신호(세션 없이 다른 계정 자료가 보임)지만, 그 뒤로 그 값은 공개라 세지 않는다.
func TestResponseValueAccountRefsPublicAfterSessionless(t *testing.T) {
	var m objectValues
	observeResponse(&m, "a1", responseTraffic("A", false, false, []string{"notes"}, `{"note":"call the vendor at noon"}`, `{"id":"n-1"}`))
	public := `[{"note":"call the vendor at noon"}]`
	if got := joinedResponseRefs(observeResponse(&m, "s1", responseTraffic("", true, true, []string{"notes"}, "", public))); got != "A" {
		t.Fatalf("sessionless refs = %q, want A", got)
	}
	if got := joinedResponseRefs(observeResponse(&m, "b1", responseTraffic("B", false, false, []string{"notes"}, "", public))); got != "" {
		t.Fatalf("public value counted for B: %q", got)
	}
	// 자격 없이 보낸 요청이 2xx를 받은 본문 값도 공개다(같은 요청 응답에 되울려도 그 요청 자신은 되울림이라 세지 않는다).
	observeResponse(&m, "a2", responseTraffic("A", false, false, []string{"notes"}, `{"note":"shared-planning-doc"}`, `{"id":"n-2"}`))
	observeResponse(&m, "s2", responseTraffic("", true, true, []string{"search"}, `{"q":"shared-planning-doc"}`, `{"ok":true}`))
	if got := joinedResponseRefs(observeResponse(&m, "b2", responseTraffic("B", false, false, []string{"notes"}, "", `{"note":"shared-planning-doc"}`))); got != "" {
		t.Fatalf("value sent by a sessionless 2xx request counted: %q", got)
	}
}

// 등록 계정 로그인 아이디는 그 계정의 값이다. 승인 origin에 묶이고, 자격 없이 받은 뒤로는 공개다. 두 계정의 아이디가 같으면 세지 않는다.
func TestResponseValueAccountRefsIdentity(t *testing.T) {
	var m objectValues
	m.attachIdentities([]string{responseRefsOrigin}, []AccountIdentity{{AccountRef: "A", Identifier: "tester.alpha@example.test"},
		{AccountRef: "B", Identifier: "tester.bravo@example.test"}, {AccountRef: "C", Identifier: "dup"}, {AccountRef: "D", Identifier: "dup"},
		{AccountRef: "", Identifier: "no-ref"}})
	users := `{"users":[{"email":"tester.alpha@example.test"},{"email":"tester.bravo@example.test"},{"name":"dup"},{"name":"no-ref"}]}`
	if got := joinedResponseRefs(observeResponse(&m, "b1", responseTraffic("B", false, false, []string{"users"}, "", users))); got != "A" {
		t.Fatalf("B refs = %q, want A", got)
	}
	if got := joinedResponseRefs(observeResponse(&m, "a1", responseTraffic("A", false, false, []string{"users"}, "", users))); got != "B" {
		t.Fatalf("A refs = %q, want B", got)
	}
	other := responseTraffic("B", false, false, []string{"users"}, "", users)
	other.origin = "http://other.test:80"
	if got := joinedResponseRefs(observeResponse(&m, "b2", other)); got != "" {
		t.Fatalf("identity matched another origin: %q", got)
	}
	if got := joinedResponseRefs(observeResponse(&m, "s1", responseTraffic("", true, true, []string{"users"}, "", users))); got != "A,B" {
		t.Fatalf("sessionless refs = %q, want A,B", got)
	}
	if got := joinedResponseRefs(observeResponse(&m, "b3", responseTraffic("B", false, false, []string{"users"}, "", users))); got != "" {
		t.Fatalf("public identity counted: %q", got)
	}
}

// 늦게 들어온 앞선 요청(순번이 앞)이 A의 값을 쓴 것이면, 이미 기록한 B 응답의 판정을 다시 계산한다(관찰은 시도 참조로 다시 채운다).
// 순번이 B 응답보다 뒤인 A의 쓰기는 세지 않는다.
func TestResponseValueAccountRefsFollowSendOrder(t *testing.T) {
	var m objectValues
	list := `{"items":[{"name":"Quarterly Plan v2"}]}`
	b := responseTraffic("B", false, false, []string{"items"}, "", list)
	b.order, b.responseOrder = 5, 6
	if got := joinedResponseRefs(observeResponse(&m, "b1", b)); got != "" {
		t.Fatalf("refs before A's write arrived: %q", got)
	}
	a := responseTraffic("A", false, false, []string{"items"}, `{"name":"Quarterly Plan v2"}`, `{"ok":true}`)
	a.order, a.responseOrder = 2, 3
	observeResponse(&m, "a1", a)
	if refs, ok := m.responseRefsForAttempt("b1"); !ok || strings.Join(refs, ",") != "A" {
		t.Fatalf("B refs after earlier A write = %v %v", refs, ok)
	}
	late := responseTraffic("A", false, false, []string{"items"}, `{"name":"Written After The Read"}`, `{"ok":true}`)
	late.order, late.responseOrder = 9, 10
	observeResponse(&m, "a2", late)
	early := responseTraffic("B", false, false, []string{"items"}, "", `{"items":[{"name":"Written After The Read"}]}`)
	early.order, early.responseOrder = 7, 8
	observeResponse(&m, "b2", early)
	if refs, _ := m.responseRefsForAttempt("b2"); len(refs) != 0 {
		t.Fatalf("A's later write counted for an earlier read: %v", refs)
	}
}

// 뒤늦게 들어온 앞선 무자격 응답의 공개 표시는 B의 이미 계산한 판정을 지운다. 그보다 앞선 C를 다시 끼우면 공개 표시를
// 되돌렸다가 적용하므로 C에는 A가 남고 B에는 남지 않는다.
func TestResponseValueAccountRefsRecomputesPublic(t *testing.T) {
	var m objectValues
	const body = `{"note":"private-note-7731"}`
	a := responseTraffic("A", false, false, []string{"notes"}, body, `{"ok":true}`)
	a.order, a.responseOrder = 1, 2
	observeResponse(&m, "a1", a)
	b := responseTraffic("B", false, false, []string{"notes"}, "", body)
	b.order, b.responseOrder = 9, 10
	if got := joinedResponseRefs(observeResponse(&m, "b1", b)); got != "A" {
		t.Fatalf("B refs before public response = %q", got)
	}
	public := responseTraffic("", true, true, []string{"notes"}, "", body)
	public.order, public.responseOrder = 6, 7
	if got := joinedResponseRefs(observeResponse(&m, "s1", public)); got != "A" {
		t.Fatalf("sessionless refs = %q", got)
	}
	if refs, _ := m.responseRefsForAttempt("b1"); len(refs) != 0 {
		t.Fatalf("B refs after public response = %v", refs)
	}
	c := responseTraffic("C", false, false, []string{"notes"}, "", body)
	c.order, c.responseOrder = 3, 4
	if got := joinedResponseRefs(observeResponse(&m, "c1", c)); got != "A" {
		t.Fatalf("C refs before public response = %q", got)
	}
	if refs, _ := m.responseRefsForAttempt("b1"); len(refs) != 0 {
		t.Fatalf("B refs after public replay = %v", refs)
	}
}

// 늦은 귀속에서 밀려나 귀속 없이 기억한 요청은 세션을 실은 요청이라 그 응답 값을 공개로 표시하지 않는다.
func TestResponseValueAccountRefsEvictedDeferredIsNotPublic(t *testing.T) {
	var m objectValues
	observeResponse(&m, "a1", responseTraffic("A", false, false, []string{"cards"}, `{"card":"card-holder-7731"}`, `{"ok":true}`))
	pending := HTTPObservation{ForwardAttempted: true, RequestURLDigest: "d", StatusCode: http.StatusOK, AttemptRef: "p1"}
	p, ok := prepareObjectValues(&pending, responseTraffic("", false, false, []string{"cards"}, "", `{"card":"card-holder-7731"}`))
	if !ok {
		t.Fatal("pending request not prepared")
	}
	m.mu.Lock()
	_, refs := m.commitLocked(p, "", true)
	m.mu.Unlock()
	if strings.Join(refs, ",") != "A" {
		t.Fatalf("evicted request refs = %v", refs)
	}
	if got := joinedResponseRefs(observeResponse(&m, "b1", responseTraffic("B", false, false, []string{"cards"}, "", `{"card":"card-holder-7731"}`))); got != "A" {
		t.Fatalf("evicted session marked the value public: %q", got)
	}
}

func TestWholeObjectValues(t *testing.T) {
	for _, tc := range []struct {
		name, body, contentType string
		want                    []string
	}{
		{"json strings and numbers, no words", `{"title":"Ledger of Alder","n":42,"ok":true,"tags":["a-b c"]}`, "application/json", []string{"Ledger of Alder", "42", "a-b c"}},
		{"form values", "title=Ledger+of+Alder&code=x%2Fy", "application/x-www-form-urlencoded", []string{"Ledger of Alder", "x/y"}},
		{"html form values only", `<html><a href="/u/7?x=link-value">text-value</a><input value="Ledger of Alder"><option value="opt-1">o</option></html>`, "text/html", []string{"Ledger of Alder", "opt-1"}},
		{"plain text has no whole values", "Ledger of Alder", "text/plain", nil},
	} {
		got := wholeObjectValues([]byte(tc.body), tc.contentType)
		slices.Sort(got)
		want := slices.Clone(tc.want)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("%s: got %q want %q", tc.name, got, want)
		}
	}
	if got := authoredObjectValues([]byte(`{"a":"short","b":"long-enough"}`), "application/json"); !slices.Equal(got, []string{"long-enough"}) {
		t.Fatalf("authored values = %q", got)
	}
	var page strings.Builder
	for i := 0; i <= MaxObjectValuesPerMessage; i++ {
		page.WriteString(`<a href="/item/`)
		page.WriteString(strconv.Itoa(i))
		page.WriteString(`">open</a>`)
	}
	page.WriteString(`<input value="owned-form-value">`)
	if got := wholeObjectValues([]byte(page.String()), "text/html"); !slices.Equal(got, []string{"owned-form-value"}) {
		t.Fatalf("links consumed the whole-value limit: %q", got)
	}
}

// 실제 실행을 거쳐: A가 만든 책 제목이 B의 목록 응답에 나오면 B 관찰에 A, 등록 로그인 아이디가 나오면 그 계정이 실린다. 모델 결과
// 투영(ModelObservations)에도 그대로 남는다.
func TestResponseValueAccountRefsThroughExecution(t *testing.T) {
	const title = "Alpha Ledger 17"
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/allowed/books" && r.Method == http.MethodPost:
			_, _ = io.WriteString(w, `{"status":"created"}`)
		case r.URL.Path == "/allowed/books":
			_, _ = io.WriteString(w, `{"Books":[{"book_title":"`+title+`"}]}`)
		case r.URL.Path == "/allowed/users":
			_, _ = io.WriteString(w, `{"users":[{"username":"tester-a"},{"username":"tester-b"}]}`)
		case r.URL.Path == "/allowed/public":
			_, _ = io.WriteString(w, `{"note":"public-note-xyz"}`)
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
	execution, call := coreOpen(t, cfg)
	execution.AttachAccountIdentities([]AccountIdentity{{AccountRef: refA, Identifier: "tester-a"}, {AccountRef: refB, Identifier: "tester-b"}})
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
	send("POST", "/allowed/books", "synthetic-a", `{"book_title":"`+title+`"}`)
	if o := send("GET", "/allowed/books", "synthetic-b", ""); joinedResponseRefs(o) != refA {
		t.Fatalf("B list refs = %v", o.ResponseValueAccountRefs)
	}
	if o := send("GET", "/allowed/books", "synthetic-a", ""); len(o.ResponseValueAccountRefs) != 0 {
		t.Fatalf("A's own list refs = %v", o.ResponseValueAccountRefs)
	}
	if o := send("GET", "/allowed/users", "synthetic-a", ""); joinedResponseRefs(o) != refB {
		t.Fatalf("A users refs = %v", o.ResponseValueAccountRefs)
	}
	projected := ModelObservations(call.Result().Observations)
	if last := projected[len(projected)-1]; joinedResponseRefs(last) != refB {
		t.Fatalf("model projection dropped refs: %v", last.ResponseValueAccountRefs)
	}
	// 자격 헤더 없는 요청: 그 요청 자신에는 A가 실리고, 그 뒤로 그 값은 공개라 B에게 세지 않는다.
	send("POST", "/allowed/books", "synthetic-a", `{"note":"public-note-xyz"}`)
	if o := send("GET", "/allowed/public", "", ""); joinedResponseRefs(o) != refA || o.RequestAuthContext != "none" {
		t.Fatalf("sessionless refs = %v (%s)", o.ResponseValueAccountRefs, o.RequestAuthContext)
	}
	if o := send("GET", "/allowed/public", "synthetic-b", ""); len(o.ResponseValueAccountRefs) != 0 {
		t.Fatalf("public value counted for B: %v", o.ResponseValueAccountRefs)
	}
}

// 늦은 귀속: 미확인 로그인 세션으로 A가 먼저 쓴 값을 B가 읽었고 그 뒤 A 로그인이 확인되면, 이미 기록한 B 관찰도 A로 다시 채운다
// (호출 결과를 읽을 때 시도 참조로 다시 찾는다).
func TestResponseValueAccountRefsLateAttribution(t *testing.T) {
	refA, refB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	accounts := newLateAccounts(map[string]string{"token-a": refA, "token-b": refB}, map[string]string{"token-a": "pending", "token-b": "confirmed"})
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/allowed/list" {
			_, _ = io.WriteString(w, `{"notes":["late-written-note-1"]}`)
			return
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer target.Close()
	cfg := coreConfig(t, target.URL, &coreRecorder{}, 8)
	cfg.Rules[0].Methods = []string{"GET", "POST"}
	accounts.install(&cfg)
	_, call := coreOpen(t, cfg)
	req, err := http.NewRequest(http.MethodPost, target.URL+"/allowed/notes", strings.NewReader(`{"note":"late-written-note-1"}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer token-a")
	resp, receipt, err := call.Do(context.Background(), req)
	if err != nil || receipt.Reason != Complete {
		t.Fatalf("A write: %v %+v", err, receipt)
	}
	resp.Body.Close()
	read := lateSend(t, call, target.URL+"/allowed/list", "token-b")
	if o := lateObservation(t, call, read); len(o.ResponseValueAccountRefs) != 0 {
		t.Fatalf("counted before A's login was confirmed: %v", o.ResponseValueAccountRefs)
	}
	accounts.set("token-a", "confirmed")
	if o := waitObservation(t, call, read, func(o HTTPObservation) bool { return len(o.ResponseValueAccountRefs) != 0 }); joinedResponseRefs(o) != refA {
		t.Fatalf("B read not refilled after A confirmed: %v", o.ResponseValueAccountRefs)
	}
}

// 관찰 하나에 싣는 계정 판은 MaxResponseValueAccountRefs개까지다(정렬한 앞쪽). 다섯 계정이 각자 쓴 값이 한 응답에 같이 나와도 넷만
// 싣고, 시도 참조로 다시 읽는 판도 같다(#1301 재상 리뷰 P3와 같은 경계).
func TestResponseValueAccountRefsCapPerObservation(t *testing.T) {
	var m objectValues
	accounts := []string{"A0", "A1", "A2", "A3", "A4"}
	var items []string
	for i, account := range accounts {
		value := "written-by-" + account + "-value"
		observeResponse(&m, "w"+itoa(i), responseTraffic(account, false, false, []string{"notes"}, `{"note":"`+value+`"}`, `{"ok":true}`))
		items = append(items, `{"note":"`+value+`"}`)
	}
	list := `{"notes":[` + strings.Join(items, ",") + `]}`
	// 계약(idor-goal-evidence.md §3)이 4개라고 적었으므로 기대값은 상수에서 끌어오지 않는다.
	want := "A0,A1,A2,A3"
	if got := joinedResponseRefs(observeResponse(&m, "b1", responseTraffic("B", false, false, []string{"notes"}, "", list))); got != want {
		t.Fatalf("refs = %q, want %q", got, want)
	}
	if refs, ok := m.responseRefsForAttempt("b1"); !ok || strings.Join(refs, ",") != want {
		t.Fatalf("attempt refs = %v %v, want %q", refs, ok, want)
	}
}
