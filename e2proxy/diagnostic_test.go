package e2proxy

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHTTPObservationBoundedIndependentProjection(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Server", "Caddy/2.8")
		w.Header().Set("X-Powered-By", "Bearer private-value")
		w.Write([]byte("private-body"))
	}))
	defer target.Close()
	_, c := coreOpen(t, coreConfig(t, target.URL, &coreRecorder{}, 40))
	for i := 0; i < 33; i++ {
		resp, _, err := c.Do(context.Background(), coreRequest(t, "GET", target.URL+"/allowed/private-id?token=private-query"))
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	result, err := c.Close(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Observations) != 32 || !result.ObservationsTruncated {
		t.Fatal("observation ceiling lost")
	}
	first := result.Observations[0]
	if first.Endpoint != "/allowed/{resource}" || first.ExactFunction || first.StatusCode != 200 || !first.AuditComplete || len(first.Technologies) != 1 {
		t.Fatalf("wrong projection %+v", first)
	}
	// 요청 대상 원문(경로·질의)은 대상 값이라 표시 전용 RequestTarget에만 남는다(절대규칙 2, 2026-11-26 DLP 폐기).
	// 비교 키 RequestPath는 질의가 있으면 비운다. 질의를 뺀 경로는 근거 고르기 전용 RequestComparePath에만 남는다(이슈 #1214).
	// 본문·자격·응답 헤더 값은 여전히 싣지 않는다.
	if first.RequestTarget != "/allowed/private-id?token=private-query" || first.RequestPath != "" || first.RequestComparePath != "/allowed/private-id" {
		t.Fatalf("request target display: %+v", first)
	}
	first.RequestTarget, first.RequestComparePath = "", ""
	raw, _ := json.Marshal(first)
	for _, secret := range []string{"private-id", "private-query", "private-cookie", "private-body", "private-value"} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("private value in projection")
		}
	}
	result.Observations[0].Technologies[0].Name = "changed"
	if c.Result().Observations[0].Technologies[0].Name != "Caddy" {
		t.Fatal("snapshot alias")
	}
}

func TestHTTPObservationExactFunctionExcludesQueryAndResource(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("synthetic"))
	}))
	defer target.Close()
	_, call := coreOpen(t, coreConfig(t, target.URL, &coreRecorder{}, 3))
	for _, path := range []string{"/allowed", "/allowed?mode=other", "/allowed/other"} {
		resp, _, err := call.Do(context.Background(), coreRequest(t, "GET", target.URL+path))
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
	result, err := call.Close(context.Background())
	if err != nil || len(result.Observations) != 3 {
		t.Fatalf("observations %d err=%v", len(result.Observations), err)
	}
	if !result.Observations[0].ExactFunction || result.Observations[1].ExactFunction || result.Observations[2].ExactFunction {
		t.Fatalf("exact-function projection: %+v", result.Observations)
	}
	if got, want := result.Observations[0].RequestPathDigest, fmt.Sprintf("%x", sha256.Sum256([]byte("/allowed"))); got != want || result.Observations[0].RequestPath != "/allowed" || result.Observations[1].RequestPath != "" || result.Observations[1].RequestPathDigest != "" {
		t.Fatalf("actual attempt path or query guard: %+v", result.Observations)
	}
	if got, want := result.Observations[2].RequestPathDigest, fmt.Sprintf("%x", sha256.Sum256([]byte("/allowed/other"))); got != want || result.Observations[2].RequestPath != "/allowed/other" {
		t.Fatalf("dynamic request path lost: %+v", result.Observations[2])
	}
}

func TestHTTPObservationHTMLSecurityHeaderProjection(t *testing.T) {
	for _, tc := range []struct {
		name, contentType string
		headers           []string
		want              string
	}{
		{"missing", "text/html; charset=utf-8", nil, "nosniff_missing"},
		{"present", "text/html", []string{"nosniff"}, "nosniff_present"},
		{"not-html", "application/json", nil, ""},
		{"ambiguous", "text/html", []string{"nosniff", "invalid"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", tc.contentType)
				for _, value := range tc.headers {
					w.Header().Add("X-Content-Type-Options", value)
				}
				_, _ = w.Write([]byte("synthetic private-value body"))
			}))
			defer target.Close()
			_, call := coreOpen(t, coreConfig(t, target.URL, &coreRecorder{}, 2))
			resp, _, err := call.Do(context.Background(), coreRequest(t, "GET", target.URL+"/allowed/document"))
			if err != nil {
				t.Fatal(err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			result, err := call.Close(context.Background())
			if err != nil || len(result.Observations) != 1 {
				t.Fatal(err)
			}
			if got := result.Observations[0].HTMLSecurity; got != tc.want {
				t.Fatalf("projection %q", got)
			}
			raw, _ := json.Marshal(result.Observations[0])
			if strings.Contains(string(raw), "private-value") {
				t.Fatal("secret leaked into projection")
			}
		})
	}
}

func TestHTTPObservationDoesNotChooseOneOfMultipleServerBanners(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Server", "Example/1.0")
		w.Header().Add("Server", "Other/2.0")
		_, _ = w.Write([]byte("synthetic response"))
	}))
	defer target.Close()
	_, call := coreOpen(t, coreConfig(t, target.URL, &coreRecorder{}, 2))
	resp, _, err := call.Do(context.Background(), coreRequest(t, "GET", target.URL+"/allowed/document"))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	result, err := call.Close(context.Background())
	if err != nil || len(result.Observations) != 1 || len(result.Observations[0].Technologies) != 0 {
		t.Fatalf("ambiguous banner trusted: err=%v observations=%d", err, len(result.Observations))
	}
}

// 관찰 투영은 일반화한 경로 틀과 보호 검사된 정확 경로를 구분한다. 자격 모양 글자 가림(DLP)은 걷었고(절대규칙 2,
// 2026-11-26 DLP 폐기), 제품 이름 모양에 맞는 배너는 그대로 남는다. 우리 제어 비밀(설정한 보호 값)이 든 정확 경로는 남기지 않는다.
func TestHTTPObservationKeepsBannerAndMasksControlSecret(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Server", "eyJhbGci.eyJzdWIi.c2ln")
		_, _ = w.Write([]byte("synthetic response"))
	}))
	defer target.Close()
	_, call := coreOpen(t, coreConfig(t, target.URL, &coreRecorder{}, 2))
	resp, _, err := call.Do(context.Background(), coreRequest(t, "GET", target.URL+"/allowed/document"))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	result, err := call.Close(context.Background())
	if err != nil || len(result.Observations) != 1 || len(result.Observations[0].Technologies) != 1 || result.Observations[0].Technologies[0].Name != "eyJhbGci.eyJzdWIi.c2ln" {
		t.Fatalf("제품 이름 모양 배너를 뺌: %+v %v", result.Observations, err)
	}

	// 우리 제어 비밀(보호 값)이 든 경로 틀은 저장 기록 가림에 걸려 '/{protected}'로 남는다.
	e, call := coreOpen(t, coreConfig(t, target.URL, &coreRecorder{}, 2))
	if err := e.AddProtectedValues([]byte("allowed")); err != nil {
		t.Fatal(err)
	}
	resp, _, err = call.Do(context.Background(), coreRequest(t, "GET", target.URL+"/allowed/document"))
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	result, err = call.Close(context.Background())
	if err != nil || len(result.Observations) != 1 || result.Observations[0].Endpoint != "/{protected}" || result.Observations[0].RequestPath != "" || result.Observations[0].RequestPathDigest != "" {
		t.Fatalf("제어 비밀이 든 경로 틀이 남음: %+v %v", result.Observations, err)
	}
	e, call = coreOpen(t, coreConfig(t, target.URL, &coreRecorder{}, 2))
	if err := e.AddProtectedValues([]byte("secret")); err != nil {
		t.Fatal(err)
	}
	if call.diagnosticPathUnprotected("/allowed/%2573ecret") {
		t.Fatal("중첩 인코딩 보호 경로가 진단 투영에 허용됨")
	}
	_, _ = call.Close(context.Background())
}

// 표시 전용 요청 대상 원문(RequestTarget): 질의가 붙은 요청, RequestPath 상한(1024)을 넘는 경로, 보내지 않은(거부) 시도에도
// 남는다. 승인 origin 밖 거부 시도는 scheme://host를 앞에 붙인다. 상한(2048)을 넘거나 경로·질의(인코딩·폼 + 표기 포함)·
// 호스트에 우리 제어 비밀이 들면 비운다. 비교 키(RequestPath·digest)는 바뀌지 않는다.
func TestHTTPObservationRequestTargetDisplay(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("synthetic"))
	}))
	defer target.Close()
	long := "/allowed/" + strings.Repeat("a", 1500)
	tooLong := "/allowed/" + strings.Repeat("b", MaxRequestTargetBytes)
	e, call := coreOpen(t, coreConfig(t, target.URL, &coreRecorder{}, 20))
	if err := e.AddProtectedValues([]byte("control-secret"), []byte("two words")); err != nil {
		t.Fatal(err)
	}
	// compare는 근거 고르기 전용 RequestComparePath다(이슈 #1214): 보낸 시도의 질의를 뺀 경로이고 RequestPath와 같은 상한·보호
	// 검사를 거친다. 질의에만 보호 값이 있으면 경로는 남는다(질의는 싣지 않음).
	cases := []struct {
		name, url, want, compare string
		sent                     bool
	}{
		{"query", target.URL + "/allowed/items?id=7&q=a+b", "/allowed/items?id=7&q=a+b", "/allowed/items", true},
		{"over-request-path-cap", target.URL + long, long, "", true},
		{"over-target-cap", target.URL + tooLong, "", "", true},
		{"denied-same-origin", target.URL + "/outside/x?y=1", "/outside/x?y=1", "", false},
		{"denied-other-origin", "http://other.invalid:8080/x?y=1", "http://other.invalid:8080/x?y=1", "", false},
		{"protected-encoded-query", target.URL + "/allowed/x?k=%63ontrol-secret", "", "/allowed/x", true},
		{"protected-form-query", target.URL + "/allowed/x?k=two+words", "", "/allowed/x", true},
		{"protected-encoded-form-query", target.URL + "/allowed/x?k=two%2Bwords", "", "/allowed/x", true},
		{"protected-nested-form-query", target.URL + "/allowed/x?k=two%252Bwords", "", "/allowed/x", true},
		{"protected-path", target.URL + "/allowed/control-secret", "", "", true},
		{"protected-encoded-path", target.URL + "/allowed/%63ontrol-secret?id=7", "", "", true},
		{"protected-host", "http://control-secret.invalid/x", "", "", false},
		{"plain", target.URL + "/allowed/plain", "/allowed/plain", "/allowed/plain", true},
	}
	for _, tc := range cases {
		resp, _, err := call.Do(context.Background(), coreRequest(t, "GET", tc.url))
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
		}
	}
	result, err := call.Close(context.Background())
	if err != nil || len(result.Observations) != len(cases) {
		t.Fatalf("observations %d err=%v", len(result.Observations), err)
	}
	for i, tc := range cases {
		o := result.Observations[i]
		if o.RequestTarget != tc.want || o.ForwardAttempted != tc.sent {
			t.Errorf("%s: target %q sent=%t, want %q sent=%t", tc.name, o.RequestTarget, o.ForwardAttempted, tc.want, tc.sent)
		}
		if o.RequestTarget != "" && !ValidRequestTarget(o.RequestTarget) {
			t.Errorf("%s: invalid target shape %q", tc.name, o.RequestTarget)
		}
		// 질의가 없으면 비교용 경로는 RequestPath와 같고, 질의가 있으면 RequestPath는 비고 비교용 경로만 남는다.
		if o.RequestComparePath != tc.compare || o.RequestPath != "" && o.RequestPath != o.RequestComparePath {
			t.Errorf("%s: compare path %q (request path %q), want %q", tc.name, o.RequestComparePath, o.RequestPath, tc.compare)
		}
	}
	if o := result.Observations[len(cases)-1]; o.RequestPath != "/allowed/plain" || o.RequestPathDigest == "" {
		t.Fatalf("plain request lost its comparison key: %+v", o)
	}
	if o := result.Observations[0]; o.RequestPath != "" || o.Endpoint != "/allowed/{resource}" {
		t.Fatalf("comparison key changed for query request: %+v", o)
	}
	if o := result.Observations[1]; o.RequestPath != "" || o.RequestPathDigest != "" {
		t.Fatalf("RequestPath cap changed: %+v", o)
	}
	raw, _ := json.Marshal(result)
	if strings.Contains(string(raw), "control-secret") || strings.Contains(string(raw), "two+words") {
		t.Fatal("control secret in observation")
	}
}

func TestValidRequestTarget(t *testing.T) {
	for _, tc := range []struct {
		target string
		want   bool
	}{
		{"/a?b=c", true},
		{"https://host.test:8443/a?b=c", true},
		{"/" + strings.Repeat("a", MaxRequestTargetBytes-1), true},
		{"/" + strings.Repeat("a", MaxRequestTargetBytes), false},
		{"", false},
		{"a/b", false},
		{"ftp://host/a", false},
		{"/a b", false},
		{"/a#frag", false},
		{"/a\x7f", false},
		{"/a\u202e", false},
		{"/a\xff", false},
	} {
		if got := ValidRequestTarget(tc.target); got != tc.want {
			t.Errorf("%q: %t", tc.target, got)
		}
	}
}

// 모델 입력 사본은 비교용 경로 칸만 비우고 원본 관찰은 바꾸지 않는다(이슈 #1214).
func TestModelObservationsDropsComparePathOnly(t *testing.T) {
	if ModelObservations(nil) != nil {
		t.Fatal("nil observations became non-nil")
	}
	in := []HTTPObservation{{AttemptRef: "a1", RequestPath: "/x", RequestComparePath: "/x"}, {AttemptRef: "a2", RequestComparePath: "/y", RequestTarget: "/y?id=7"}}
	out := ModelObservations(in)
	if len(out) != 2 || out[0].RequestComparePath != "" || out[1].RequestComparePath != "" || out[0].RequestPath != "/x" || out[1].RequestTarget != "/y?id=7" ||
		out[0].AttemptRef != "a1" || out[1].AttemptRef != "a2" {
		t.Fatalf("model copy: %+v", out)
	}
	if in[0].RequestComparePath != "/x" || in[1].RequestComparePath != "/y" {
		t.Fatalf("model copy changed the original: %+v", in)
	}
}
