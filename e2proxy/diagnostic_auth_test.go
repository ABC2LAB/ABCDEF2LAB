package e2proxy

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSelectedSessionInjectionUsesOnlyBoundProtectedAccount(t *testing.T) {
	var hits int
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.Header.Get("Authorization") != "Bearer synthetic-a" || r.Header.Get("Cookie") != "" {
			t.Errorf("selected target received an unexpected account context")
		}
		_, _ = io.WriteString(w, "synthetic response")
	}))
	defer target.Close()
	cfg := coreConfig(t, target.URL, &coreRecorder{}, 3)
	cfg.HeaderMode = HeaderTestAccountPassthrough
	cfg.SelectedAccountRef = strings.Repeat("a", 64)
	cfg.ResolveSentAccount = func(header http.Header) string {
		if header.Get("Authorization") == "Bearer synthetic-a" && header.Get("Cookie") == "" {
			return cfg.SelectedAccountRef
		}
		return ""
	}
	cfg.SelectedSessionHeaders = func() (http.Header, bool) {
		return http.Header{"Authorization": {"Bearer synthetic-a"}}, true
	}
	_, call := coreOpen(t, cfg)
	for _, supplied := range []http.Header{
		{"Authorization": {"Bearer synthetic-b"}},
		{"Cookie": {"sid=synthetic-b"}},
	} {
		request := coreRequest(t, "GET", target.URL+"/allowed")
		request.Header = supplied
		if response, receipt, err := call.Do(t.Context(), request); err == nil || response != nil || receipt.ForwardAttempted {
			t.Fatalf("caller credential reached target: %+v %v", receipt, err)
		}
	}
	request := coreRequest(t, "GET", target.URL+"/allowed")
	response, receipt, err := call.Do(context.Background(), request)
	if err != nil || response == nil || !receipt.AuditComplete || hits != 1 {
		t.Fatalf("protected account send failed: %+v %v hits=%d", receipt, err, hits)
	}
	response.Body.Close()
	observations := call.Result().Observations
	if len(observations) != 3 || observations[2].RequestAccountRef != cfg.SelectedAccountRef ||
		observations[2].RequestAuthContext != "authorization" {
		t.Fatalf("actual sent identity was not observed: %+v", observations)
	}
	encoded, _ := json.Marshal(observations)
	if strings.Contains(string(encoded), "synthetic-a") || strings.Contains(string(encoded), "synthetic-b") {
		t.Fatal("a synthetic credential entered stored observation")
	}
}

func TestExactQueryAndHeadersCannotExpandApprovedRead(t *testing.T) {
	var hits int
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.URL.RawQuery != "mode=review" || r.Header.Get("Accept") != "application/json" {
			t.Error("sent request did not match the pinned input")
		}
		_, _ = io.WriteString(w, "{}")
	}))
	defer target.Close()
	cfg := coreConfig(t, target.URL, &coreRecorder{}, 3)
	cfg.Rules[0].PathPrefix = "/allowed"
	cfg.Rules[0].PathMatch = "exact"
	cfg.Rules[0].ExactQuery = "mode=review"
	cfg.Rules[0].StrictHeaders = true
	cfg.Rules[0].Headers = http.Header{"Accept": {"application/json"}}
	_, call := coreOpen(t, cfg)
	for _, tc := range []struct {
		path, accept string
		allowed      bool
	}{
		{"/allowed?mode=other", "application/json", false},
		{"/allowed?mode=review", "text/html", false},
		{"/allowed?mode=review", "application/json", true},
	} {
		request := coreRequest(t, "GET", target.URL+tc.path)
		request.Header.Set("Accept", tc.accept)
		response, receipt, err := call.Do(t.Context(), request)
		if tc.allowed {
			if err != nil || response == nil || !receipt.AuditComplete {
				t.Fatalf("approved read failed: %+v %v", receipt, err)
			}
			response.Body.Close()
		} else if err == nil || response != nil || receipt.ForwardAttempted {
			t.Fatalf("changed input reached target: %+v %v", receipt, err)
		}
	}
	extra := coreRequest(t, "GET", target.URL+"/allowed?mode=review")
	extra.Header.Set("Accept", "application/json")
	extra.Header.Set("X-Extra", "changed")
	if response, receipt, err := call.Do(t.Context(), extra); err == nil || response != nil || receipt.ForwardAttempted {
		t.Fatalf("unapproved header reached target: %+v %v", receipt, err)
	}
	if hits != 1 {
		t.Fatalf("sent %d requests, want one", hits)
	}
	observation := call.Result().Observations[2]
	if !observation.ExactFunction || len(observation.RequestQueryDigest) != 64 || len(observation.RequestHeaderDigest) != 64 {
		t.Fatalf("approved input digest missing: %+v", observation)
	}
	// 요청 대상 원문은 표시 전용 RequestTarget에만 남는다(절대규칙 2). 승인 입력 대조 칸은 digest뿐이고 헤더 값은 싣지 않는다.
	if observation.RequestTarget != "/allowed?mode=review" {
		t.Fatalf("request target display: %q", observation.RequestTarget)
	}
	observation.RequestTarget = ""
	encoded, _ := json.Marshal(observation)
	if strings.Contains(string(encoded), "mode=review") || strings.Contains(string(encoded), "application/json") {
		t.Fatal("request input was copied to ordinary observation")
	}
}

func TestRequestAuthContextKeepsOnlyCredentialHeaderPresence(t *testing.T) {
	if got := requestAuthContext(http.Header{"X-Auth-Token": {"synthetic-secret"}}, "X-Auth-Token"); got != "custom" {
		t.Fatal("custom approved credential header was classified anonymous", got)
	}
	for _, tc := range []struct {
		headers http.Header
		want    string
	}{
		{http.Header{}, "none"},
		{http.Header{"Authorization": {"Bearer synthetic-secret"}}, "authorization"},
		{http.Header{"Cookie": {"sid=synthetic-secret"}}, "cookie"},
		{http.Header{"Authorization": {"Bearer synthetic-secret"}, "Cookie": {"sid=synthetic-secret"}}, "authorization_and_cookie"},
		{http.Header{"X-Api-Key": {"synthetic-secret"}}, "unknown"},
		{http.Header{"Authorization": {"Bearer synthetic-secret"}, "X-Api-Key": {"synthetic-secret"}}, "unknown"},
		{http.Header{"Accept": {"application/json"}}, "none"},
		{http.Header{"Content-Length": {"2"}, "Origin": {"https://target.example"}, "Referer": {"https://target.example/form"}, "Cache-Control": {"no-cache"}, "Sec-Fetch-Site": {"same-origin"}}, "none"},
		{http.Header{"Cookie": {"sid=synthetic-secret"}, "X-Csrf-Token": {"synthetic-other"}}, "unknown"},
	} {
		got := requestAuthContext(tc.headers)
		if got != tc.want {
			t.Fatalf("context=%q want %q", got, tc.want)
		}
		encoded, err := json.Marshal(HTTPObservation{RequestAuthContext: got})
		if err != nil || strings.Contains(string(encoded), "synthetic-secret") || strings.Contains(string(encoded), "sid") {
			t.Fatalf("credential leaked into observation projection: %s %v", encoded, err)
		}
	}
}

func TestPostWithOrdinaryHeadersKeepsSentAccountAttribution(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok") }))
	defer target.Close()
	cfg := coreConfig(t, target.URL, &coreRecorder{}, 3)
	cfg.Rules[0].Methods = []string{http.MethodPost}
	cfg.HeaderMode = HeaderTestAccountPassthrough
	cfg.SelectedAccountRef = strings.Repeat("a", 64)
	cfg.SelectedSessionHeaders = func() (http.Header, bool) { return http.Header{"Cookie": {"sid=synthetic"}}, true }
	cfg.ResolveSentAccount = func(h http.Header) string {
		if h.Get("Cookie") == "sid=synthetic" {
			return cfg.SelectedAccountRef
		}
		return ""
	}
	var attempts []AttemptObservation
	cfg.AttemptObserver = func(_ Receipt, o AttemptObservation) { attempts = append(attempts, o) }
	_, call := coreOpen(t, cfg)
	request, err := http.NewRequest(http.MethodPost, target.URL+"/allowed", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Content-Length", "2")
	request.Header.Set("Origin", target.URL)
	request.Header.Set("Referer", target.URL+"/form")
	response, receipt, err := call.Do(t.Context(), request)
	if err != nil || response == nil || !receipt.ForwardAttempted {
		t.Fatalf("post not sent: %+v %v", receipt, err)
	}
	response.Body.Close()
	got := call.Result().Observations
	if len(got) != 1 || len(attempts) != 1 || got[0].RequestAuthContext != "cookie" ||
		got[0].RequestAccountRef != cfg.SelectedAccountRef || attempts[0].AccountRef != cfg.SelectedAccountRef {
		t.Fatalf("ordinary POST headers hid account: observations=%+v attempts=%+v", got, attempts)
	}
}

func TestDiagnosticMediaClassNeverCopiesTargetHeader(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{"application/json; charset=utf-8", "json"},
		{"text/html; secret=synthetic-private", "html"},
		{"application/x-synthetic-private", "other"},
		{"broken; synthetic-private", "unknown"},
	} {
		if got := diagnosticMediaClass(tc.raw); got != tc.want || strings.Contains(got, "synthetic-private") {
			t.Fatalf("media projection=%q want %q", got, tc.want)
		}
	}
}

// 선택 후보 학습 로그인 실행의 인증 대조 요청(G13 3·4, 2026-12-04): ProgramLoginContrast 호출에는 보호 세션을 붙이지 않고,
// 호출자가 인증 헤더를 실으면 보내지 않는다. 같은 실행의 일반 호출은 지금처럼 그 계정 세션을 붙인다.
func TestSelectedContrastCallCarriesNoSession(t *testing.T) {
	var anonymous, authenticated int
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" && r.Header.Get("Cookie") == "" {
			anonymous++
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		authenticated++
		_, _ = io.WriteString(w, "{}")
	}))
	defer target.Close()
	cfg := coreConfig(t, target.URL, &coreRecorder{}, 4)
	cfg.HeaderMode = HeaderTestAccountPassthrough
	cfg.SelectedAccountRef = strings.Repeat("a", 64)
	cfg.ResolveSentAccount = func(header http.Header) string {
		if header.Get("Authorization") == "Bearer synthetic-a" {
			return cfg.SelectedAccountRef
		}
		return ""
	}
	cfg.SelectedSessionHeaders = func() (http.Header, bool) {
		return http.Header{"Authorization": {"Bearer synthetic-a"}}, true
	}
	e, call := coreOpen(t, cfg)
	response, _, err := call.Do(t.Context(), coreRequest(t, "GET", target.URL+"/allowed"))
	if err != nil || response == nil || response.StatusCode != http.StatusOK {
		t.Fatalf("session read failed: %v", err)
	}
	response.Body.Close()
	contrast, err := e.BeginProgramCall(t.Context(), ProgramLoginContrast, "login-contrast")
	if err != nil {
		t.Fatal(err)
	}
	defer contrast.Close(context.Background())
	response, receipt, err := contrast.Do(t.Context(), coreRequest(t, "GET", target.URL+"/allowed"))
	if err != nil || response == nil || response.StatusCode != http.StatusUnauthorized || !receipt.AuditComplete {
		t.Fatalf("anonymous contrast failed: %+v %v", receipt, err)
	}
	response.Body.Close()
	carried := coreRequest(t, "GET", target.URL+"/allowed")
	carried.Header.Set("Authorization", "Bearer synthetic-b")
	if response, receipt, err := contrast.Do(t.Context(), carried); err == nil || response != nil || receipt.ForwardAttempted {
		t.Fatalf("contrast with credential reached target: %+v %v", receipt, err)
	}
	if anonymous != 1 || authenticated != 1 {
		t.Fatalf("anonymous %d authenticated %d", anonymous, authenticated)
	}
	if o := contrast.Result().Observations; len(o) == 0 || o[0].RequestAccountRef != "" || o[0].RequestAuthContext != "none" {
		t.Fatalf("contrast observation carried an account: %+v", o)
	}
}

// 3xx 관찰은 같은 origin의 Location 절대 경로만 남긴다(질의·조각 없음, 정리한 경로). 다른 origin·상대 경로·우리 보호 값이
// 든 경로는 남기지 않는다.
func TestObservationRedirectPathSameOriginOnly(t *testing.T) {
	location := ""
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", location)
		w.WriteHeader(http.StatusFound)
	}))
	defer target.Close()
	cfg := coreConfig(t, target.URL, &coreRecorder{}, 16)
	e, call := coreOpen(t, cfg)
	if err := e.AddProtectedValues([]byte("protected-secret-value")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ location, want string }{
		{"/login?next=%2Fallowed", "/login"},
		{target.URL + "/signin/../login", "/login"},
		{"https://elsewhere.example/login", ""},
		{"login", ""},
		{"", ""},
	} {
		location = tc.location
		response, _, err := call.Do(t.Context(), coreRequest(t, "GET", target.URL+"/allowed"))
		if err != nil || response == nil {
			t.Fatalf("%q: redirect read failed: %v", tc.location, err)
		}
		response.Body.Close()
		observations := call.Result().Observations
		if got := observations[len(observations)-1].ResponseRedirectPath; got != tc.want {
			t.Fatalf("%q: redirect path %q want %q", tc.location, got, tc.want)
		}
	}
	// 우리 보호 값이 Location에 비치면 E②가 응답을 보류하고, 관찰에도 그 경로를 남기지 않는다.
	location = "/reset/protected-secret-value"
	if response, _, err := call.Do(t.Context(), coreRequest(t, "GET", target.URL+"/allowed")); err == nil || response != nil {
		t.Fatal("protected value in Location was not withheld")
	}
	for _, o := range call.Result().Observations {
		if strings.Contains(o.ResponseRedirectPath, "protected") {
			t.Fatalf("protected redirect path recorded: %+v", o)
		}
	}
}
