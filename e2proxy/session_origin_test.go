package e2proxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/loginattempt"
)

type fixedPending struct{}

func (fixedPending) Resolve() (string, bool) { return "", true }

// 세션 출처별 쓰기 권한(docs/contracts/session-origin-writes.md): 모델 진단 쓰기 요청이 등록 밖 자격 세션이나 관리자 진술 계정
// 세션을 실으면 대상에 닿기 전에 policy_denied와 고정 세부 사유로 막는다. 읽기, 세션 없는 쓰기, 등록 계정 세션(확인 대기 포함)
// 쓰기는 그대로 나간다. 쿠키는 호스트가 미등록이라고 알린 값만 막는다.
func TestWriteSessionOriginDenials(t *testing.T) {
	var received atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { received.Add(1); io.WriteString(w, "ok") }))
	defer target.Close()
	resolveA := func(h http.Header) string {
		if h.Get("Authorization") == "Bearer registered-a" || h.Get("X-Session") == "registered-a" {
			return "account-a"
		}
		return ""
	}
	origin := func(o SessionOrigin) func(http.Header) SessionOrigin {
		return func(http.Header) SessionOrigin { return o }
	}
	cases := []struct {
		name    string
		method  string
		headers []string
		setup   func(*Config)
		want    Denial
	}{
		{name: "unregistered authorization", method: "POST", headers: []string{"Authorization", "Bearer forged"}, setup: func(c *Config) { c.ResolveSentAccount = resolveA }, want: DenialWriteUnregisteredSession},
		{name: "authorization without resolver", method: "PUT", headers: []string{"Authorization", "Bearer forged"}, want: DenialWriteUnregisteredSession},
		{name: "registered authorization", method: "POST", headers: []string{"Authorization", "Bearer registered-a"}, setup: func(c *Config) { c.ResolveSentAccount = resolveA }},
		{name: "pending registered login", method: "PATCH", headers: []string{"Authorization", "Bearer pending-b"}, setup: func(c *Config) {
			c.ResolveSentAccount = resolveA
			c.PendingSentAccount = func(h http.Header) PendingSession {
				if h.Get("Authorization") == "Bearer pending-b" {
					return fixedPending{}
				}
				return nil
			}
		}},
		{name: "pending resolver does not cover other values", method: "POST", headers: []string{"Authorization", "Bearer forged"}, setup: func(c *Config) {
			c.PendingSentAccount = func(http.Header) PendingSession { return nil }
		}, want: DenialWriteUnregisteredSession},
		{name: "unregistered custom credential header", method: "POST", headers: []string{"X-Session", "forged"}, setup: func(c *Config) {
			c.TargetCredentialHeader, c.ResolveSentAccount = "X-Session", resolveA
		}, want: DenialWriteUnregisteredSession},
		{name: "registered custom credential header", method: "POST", headers: []string{"X-Session", "registered-a"}, setup: func(c *Config) {
			c.TargetCredentialHeader, c.ResolveSentAccount = "X-Session", resolveA
		}},
		{name: "other header is not a credential header", method: "POST", headers: []string{"X-Session", "forged"}, setup: func(c *Config) { c.ResolveSentAccount = resolveA }},
		{name: "cookie without host origin", method: "POST", headers: []string{"Cookie", "sid=anonymous"}, setup: func(c *Config) { c.ResolveSentAccount = resolveA }},
		{name: "host unregistered cookie", method: "POST", headers: []string{"Cookie", "sid=leaked"}, setup: func(c *Config) {
			c.SentSessionOrigin = origin(SessionOriginUnregistered)
		}, want: DenialWriteUnregisteredSession},
		{name: "host admin session", method: "DELETE", headers: []string{"Authorization", "Bearer registered-a"}, setup: func(c *Config) {
			c.ResolveSentAccount, c.SentSessionOrigin = resolveA, origin(SessionOriginAdmin)
		}, want: DenialWriteAdminSession},
		{name: "host none keeps credential check", method: "POST", headers: []string{"Authorization", "Bearer forged"}, setup: func(c *Config) {
			c.SentSessionOrigin = origin(SessionOriginNone)
		}, want: DenialWriteUnregisteredSession},
		{name: "sessionless write", method: "POST", setup: func(c *Config) { c.SentSessionOrigin = origin(SessionOriginNone) }},
		{name: "read with unregistered authorization", method: "GET", headers: []string{"Authorization", "Bearer forged"}},
		{name: "read with admin session", method: "GET", headers: []string{"Cookie", "sid=admin"}, setup: func(c *Config) { c.SentSessionOrigin = origin(SessionOriginAdmin) }},
		{name: "head with unregistered cookie", method: "HEAD", headers: []string{"Cookie", "sid=leaked"}, setup: func(c *Config) { c.SentSessionOrigin = origin(SessionOriginUnregistered) }},
		{name: "options with unregistered authorization", method: "OPTIONS", headers: []string{"Authorization", "Bearer forged"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := &coreRecorder{}
			cfg := coreConfig(t, target.URL, recorder, 10)
			cfg.HeaderMode = HeaderTestAccountPassthrough
			cfg.Rules[0].Methods = []string{"GET", "HEAD", "OPTIONS", "POST", "PUT", "PATCH", "DELETE"}
			if tc.setup != nil {
				tc.setup(&cfg)
			}
			_, c := coreOpen(t, cfg)
			req := coreRequest(t, tc.method, target.URL+"/allowed/items/1")
			for i := 0; i+1 < len(tc.headers); i += 2 {
				req.Header.Set(tc.headers[i], tc.headers[i+1])
			}
			before := received.Load()
			resp, r, _ := c.Do(t.Context(), req)
			if resp != nil {
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}
			sent := received.Load() != before
			if tc.want == "" {
				if r.Reason != Complete || r.DenialDetail != "" || !sent {
					t.Fatalf("보내야 함: 사유 %s·세부 %q·송신 %v", r.Reason, r.DenialDetail, sent)
				}
				return
			}
			if r.Decision != "denied" || r.Reason != PolicyDenied || r.DenialDetail != tc.want || sent {
				t.Fatalf("막아야 함: 결정 %s·사유 %s·세부 %q(기대 %q)·송신 %v", r.Decision, r.Reason, r.DenialDetail, tc.want, sent)
			}
			recorder.mu.Lock()
			defer recorder.mu.Unlock()
			for _, ev := range recorder.events {
				if !validJournalEvent(ev, ev.Version) {
					t.Fatalf("감사 검증 실패: %+v", ev)
				}
				if ev.Stage == "result" && (ev.Reason != PolicyDenied || ev.DenialDetail != tc.want) {
					t.Fatalf("결과 행 사유 %s·세부 %q", ev.Reason, ev.DenialDetail)
				}
			}
		})
	}
}

// 호스트 훅은 실제로 보낼 헤더로 묻는다(모델이 보낸 원래 헤더 그대로가 아니라 넘기기 규칙을 지난 값).
func TestWriteSessionOriginSeesForwardedHeaders(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }))
	defer target.Close()
	var seen http.Header
	cfg := coreConfig(t, target.URL, &coreRecorder{}, 10)
	cfg.HeaderMode = HeaderTestAccountPassthrough
	cfg.Rules[0].Methods = []string{"POST"}
	cfg.SentSessionOrigin = func(h http.Header) SessionOrigin { seen = h.Clone(); return SessionOriginNone }
	_, c := coreOpen(t, cfg)
	req := coreRequest(t, "POST", target.URL+"/allowed/items")
	// 정규화하지 않은 이름으로 실으면 원래 헤더의 Get("Cookie")는 비고, 넘기기 규칙을 지난 헤더에는 Cookie로 실린다.
	req.Header["cookie"] = []string{"sid=value-1"}
	resp, r, _ := c.Do(t.Context(), req)
	if resp != nil {
		resp.Body.Close()
	}
	if r.Reason != Complete || seen.Get("Cookie") != "sid=value-1" {
		t.Fatalf("훅 입력 %v, 사유 %s", seen, r.Reason)
	}
}

// 등록 계정 아이디·등록 비밀번호 로그인은 세션을 바꾸는 요청이라 남은 등록 밖 자격을 실어도 쓰기 검사에서 뺀다. 등록 밖 아이디
// 본문(가입·사용자 만들기)은 비밀번호 칸이 있어 로그인으로 분류돼도 쓰기로 본다. 관리 기능 검사에 쓰는 요청 경계 입력에도 등록
// 계정 로그인 여부가 실린다.
func TestWriteSessionOriginRegisteredLoginExemption(t *testing.T) {
	var received atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received.Add(1)
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"status":"fail"}`)
	}))
	defer target.Close()
	origin, _ := url.Parse(target.URL)
	tracker, err := loginattempt.New(loginattempt.Config{RunRef: "run", Stage: loginattempt.StageDiagnosis, Origin: origin, MaxConsecutiveFailures: 3, MaxContrastProbes: 3, TokenMinBytes: 16,
		Accounts: []loginattempt.Account{{Label: "rh-a", Username: "tester_a", Password: "pass-a-1234"}}, Now: time.Now, Sink: func(loginattempt.Row) {}})
	if err != nil {
		t.Fatal(err)
	}
	boundary := &viewBoundary{}
	cfg := coreConfig(t, target.URL, &coreRecorder{}, 10)
	cfg.HeaderMode = HeaderTestAccountPassthrough
	cfg.Rules[0].Methods = []string{"POST"}
	cfg.RequestBoundary = boundary
	e, c := coreOpen(t, cfg)
	e.AttachLoginAttempts(tracker)
	send := func(body string) Receipt {
		t.Helper()
		req, _ := http.NewRequest("POST", target.URL+"/allowed/login", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer stale-unregistered")
		resp, r, _ := c.Do(context.Background(), req)
		if resp != nil {
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
		return r
	}
	if r := send(`{"username":"tester_a","password":"pass-a-1234"}`); r.Reason != Complete || received.Load() != 1 {
		t.Fatalf("등록 계정 로그인: %+v", r)
	}
	if v := boundary.last(); !v.RegisteredLogin {
		t.Fatalf("경계 입력에 등록 계정 로그인 표시 없음: %+v", v)
	}
	if r := send(`{"username":"new-user","password":"new-pass-1234"}`); r.Reason != PolicyDenied || r.DenialDetail != DenialWriteUnregisteredSession || received.Load() != 1 {
		t.Fatalf("등록 밖 아이디 본문: %+v", r)
	}
}

// viewBoundary는 마지막 요청 경계 입력을 기억하고 모두 통과시킨다.
type viewBoundary struct {
	countingBoundary
	views []RequestView
}

func (b *viewBoundary) Before(_ context.Context, v RequestView) error {
	b.views = append(b.views, v)
	return nil
}

func (b *viewBoundary) last() RequestView {
	if len(b.views) == 0 {
		return RequestView{}
	}
	return b.views[len(b.views)-1]
}

// 쓰기 메서드 판정은 대소문자를 가리지 않는다(진단 흐름 경계의 normalizedMethod와 같은 기준).
func TestWriteMethodIgnoresCase(t *testing.T) {
	for method, want := range map[string]bool{"GET": false, "get": false, "Head": false, "options": false, "POST": true, "post": true, "Delete": true, "PROPFIND": true} {
		if writeMethod(method) != want {
			t.Errorf("writeMethod(%q) = %v", method, !want)
		}
	}
}
