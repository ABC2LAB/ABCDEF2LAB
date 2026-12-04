package e2proxy

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/loginattempt"
)

// VAmPI 모양(사용자 결정 2026-12-04, 12/3 체인): 두 계정이 처음 로그인을 대조로 확인한 뒤, 스크립트마다 다시 로그인해 받은
// 미확인 토큰으로 A가 책을 만들고 B가 그 책을 조회한다. 확인된 실리는 방식(Authorization: Bearer)으로 실린 다시 로그인
// 세션은 그 계정에 귀속되어 교차 계정 짝(URLValueAccountRefs=[A])이 선다. 확인 안 한 헤더에 실은 토큰은 귀속하지 않는다.
func TestReloginSessionsFormCrossAccountPair(t *testing.T) {
	var mu sync.Mutex
	tokens := map[string]string{} // 토큰 → 사용자
	books := map[string]string{}  // 제목 → 만든 사용자
	n := 0
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		defer mu.Unlock()
		user := tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		switch {
		case r.URL.Path == "/allowed/users/v1/login":
			var in struct{ Username, Password string }
			_ = json.Unmarshal(body, &in)
			n++
			tok := "eyJhbGciOiJIUzI1NiJ9." + strings.Repeat(string(rune('a'+n)), 24) + ".c2lnbmF0dXJl"
			tokens[tok] = in.Username
			_, _ = io.WriteString(w, `{"auth_token":"`+tok+`","status":"success"}`)
		case user == "":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"status":"fail"}`)
		case r.URL.Path == "/allowed/me":
			_, _ = io.WriteString(w, `{"data":{"username":"`+user+`"}}`)
		case r.URL.Path == "/allowed/books/v1" && r.Method == http.MethodPost:
			var in struct {
				Title string `json:"book_title"`
			}
			_ = json.Unmarshal(body, &in)
			books[in.Title] = user
			_, _ = io.WriteString(w, `{"status":"success"}`)
		case strings.HasPrefix(r.URL.Path, "/allowed/books/v1/"):
			title, _ := url.PathUnescape(strings.TrimPrefix(r.URL.Path, "/allowed/books/v1/"))
			out, _ := json.Marshal(map[string]string{"book_title": title, "owner": books[title]})
			_, _ = w.Write(out)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer target.Close()
	origin, _ := url.Parse(target.URL)
	var rowsMu sync.Mutex
	last := map[string]loginattempt.Row{}
	tracker, err := loginattempt.New(loginattempt.Config{RunRef: "run", Stage: loginattempt.StageDiagnosis, Origin: origin, MaxConsecutiveFailures: 3, MaxContrastProbes: 3, TokenMinBytes: 16,
		Accounts: []loginattempt.Account{{Label: "rh-a", Username: "tester_a", Password: "pass-a-1234"}, {Label: "rh-b", Username: "tester_b", Password: "pass-b-1234"}},
		Now:      time.Now, Sink: func(r loginattempt.Row) { rowsMu.Lock(); last[r.AttemptRef] = r; rowsMu.Unlock() }})
	if err != nil {
		t.Fatal(err)
	}
	refA, refB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	cfg := coreConfig(t, target.URL, &coreRecorder{}, 60)
	cfg.HeaderMode = HeaderTestAccountPassthrough
	cfg.Rules[0].Methods = []string{"GET", "POST"}
	cfg.ResolveSentAccount = func(h http.Header) string {
		return map[string]string{"rh-a": refA, "rh-b": refB}[tracker.AccountOf(h)]
	}
	e, call := coreOpen(t, cfg)
	e.AttachLoginAttempts(tracker)
	send := func(method, path, auth, body string) (HTTPObservation, []byte) {
		t.Helper()
		var reader io.Reader
		if body != "" {
			reader = strings.NewReader(body)
		}
		req, _ := http.NewRequest(method, target.URL+path, reader)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if auth != "" {
			name, value, _ := strings.Cut(auth, ": ")
			req.Header.Set(name, value)
		}
		resp, r, err := call.Do(context.Background(), req)
		if err != nil || r.Reason != Complete {
			t.Fatalf("%s %s: %v %+v", method, path, err, r)
		}
		out, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		observations := call.Result().Observations
		return observations[len(observations)-1], out
	}
	obs := func(method, path, auth, body string) HTTPObservation {
		t.Helper()
		o, _ := send(method, path, auth, body)
		return o
	}
	login := func(user, pass string) string {
		t.Helper()
		_, out := send("POST", "/allowed/users/v1/login", "", `{"username":"`+user+`","password":"`+pass+`"}`)
		var tok struct {
			Token string `json:"auth_token"`
		}
		if json.Unmarshal(out, &tok) != nil || tok.Token == "" {
			t.Fatal("no token")
		}
		return tok.Token
	}
	// 처음 로그인은 대조로 확인한다(세션 없는 /me 401, 세션 /me 200).
	obs("GET", "/allowed/me", "", "")
	a1 := login("tester_a", "pass-a-1234")
	if o := obs("GET", "/allowed/me", "Authorization: Bearer "+a1, ""); o.RequestAccountRef != refA {
		t.Fatalf("A 확인 세션 귀속: %+v", o)
	}
	b1 := login("tester_b", "pass-b-1234")
	if o := obs("GET", "/allowed/me", "Authorization: Bearer "+b1, ""); o.RequestAccountRef != refB {
		t.Fatalf("B 확인 세션 귀속: %+v", o)
	}
	// 스크립트 안 다시 로그인: 새 토큰은 미확인이다.
	a2 := login("tester_a", "pass-a-1234")
	created := obs("POST", "/allowed/books/v1", "Authorization: Bearer "+a2, `{"book_title":"Quartz Atlas","secret":"s1"}`)
	if created.RequestAccountRef != refA {
		t.Fatalf("A 다시 로그인 세션이 귀속 안 됨: %+v", created)
	}
	b2 := login("tester_b", "pass-b-1234")
	read := obs("GET", "/allowed/books/v1/Quartz%20Atlas", "Authorization: Bearer "+b2, "")
	if read.RequestAccountRef != refB || strings.Join(read.URLValueAccountRefs, ",") != refA {
		t.Fatalf("B 다시 로그인 조회가 교차 계정 짝이 아님: %+v", read)
	}
	own := obs("GET", "/allowed/books/v1/Quartz%20Atlas", "Authorization: Bearer "+a2, "")
	if own.RequestAccountRef != refA || own.RequestURLDigest != read.RequestURLDigest || len(own.URLValueAccountRefs) != 0 {
		t.Fatalf("A 같은 URL 조회: %+v", own)
	}
	// 확인 안 한 헤더에 실은 다시 로그인 토큰은 귀속하지 않는다.
	if o := obs("GET", "/allowed/books/v1/Quartz%20Atlas", "X-Access-Token: "+b2, ""); o.RequestAccountRef != "" {
		t.Fatalf("확인 안 한 헤더의 토큰을 귀속함: %+v", o)
	}
	// 귀속은 판정을 바꾸지 않는다: 처음 로그인 둘은 성공, 다시 로그인 둘은 미확인 그대로, 계정 상태는 authenticated.
	rowsMu.Lock()
	rows := make(map[string]loginattempt.Row, len(last))
	for k, v := range last {
		rows[k] = v
	}
	rowsMu.Unlock()
	want := map[string]string{"diagnosis-1": loginattempt.OutcomeSucceeded, "diagnosis-2": loginattempt.OutcomeSucceeded,
		"diagnosis-3": loginattempt.OutcomeUnconfirmed, "diagnosis-4": loginattempt.OutcomeUnconfirmed}
	for ref, outcome := range want {
		if got := rows[ref].Outcome; got != outcome {
			t.Fatalf("%s outcome %q, want %q", ref, got, outcome)
		}
	}
	for _, label := range []string{"rh-a", "rh-b"} {
		if tracker.AccountAuth()[label] != loginattempt.AuthAuthenticated {
			t.Fatalf("%s 계정 상태가 바뀜", label)
		}
	}
}
