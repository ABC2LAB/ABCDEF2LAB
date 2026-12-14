package e2proxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type exchangeRecorder struct {
	mu   sync.Mutex
	rows []AttemptExchange
	recs []Receipt
}

func (x *exchangeRecorder) observe(r Receipt, ex AttemptExchange) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.rows, x.recs = append(x.rows, ex), append(x.recs, r)
}

func (x *exchangeRecorder) all() ([]AttemptExchange, []Receipt) {
	x.mu.Lock()
	defer x.mu.Unlock()
	return append([]AttemptExchange(nil), x.rows...), append([]Receipt(nil), x.recs...)
}

// 모델 진단 요청이 대상에 쓰이면 보낸 헤더/본문과 도구에 돌려준 응답 헤더/본문을 한 번 넘긴다. 대상 값(세션, 응답)은 그대로
// 둔다. 우리 보호 값이 든 응답은 E②가 도구에 주지 않으므로(보류) 응답 칸 없이 요청만 넘긴다. 거부된 요청은 넘기지 않는다.
func TestAttemptExchangeObserverSeesSentModelRequest(t *testing.T) {
	const secret = "synthetic-control-secret-value"
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Echo-Session", r.Header.Get("Cookie"))
		if r.URL.Path == "/allowed/leak" {
			_, _ = io.WriteString(w, `{"leak":"`+secret+`"}`)
			return
		}
		_, _ = io.WriteString(w, `{"got":"`+string(body)+`"}`)
	}))
	defer target.Close()
	seen := &exchangeRecorder{}
	cfg := coreConfig(t, target.URL, &coreRecorder{}, 10)
	cfg.Rules[0].Methods = []string{http.MethodGet, http.MethodPost}
	cfg.AttemptExchangeObserver = seen.observe
	// 시험 계정 세션은 E②가 붙여 보낸다(모델 요청에 자격 헤더를 직접 싣지 않음)
	cfg.HeaderMode = HeaderTestAccountPassthrough
	cfg.SelectedAccountRef = strings.Repeat("a", 64)
	cfg.SelectedSessionHeaders = func() (http.Header, bool) { return http.Header{"Cookie": {"sid=target-session"}}, true }
	cfg.ResolveSentAccount = func(h http.Header) string {
		if h.Get("Cookie") == "sid=target-session" {
			return cfg.SelectedAccountRef
		}
		return ""
	}
	e, call := coreOpen(t, cfg)
	if err := e.AddProtectedValues([]byte(secret)); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, target.URL+"/allowed/items?x=1", strings.NewReader("name=a"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, receipt, err := call.Do(context.Background(), req)
	if err != nil || resp == nil || !receipt.RequestWritten {
		t.Fatalf("model request not sent: %v %+v", err, receipt)
	}
	shown, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if r, _, _ := call.Do(context.Background(), coreRequest(t, http.MethodGet, target.URL+"/outside")); r != nil {
		r.Body.Close()
	}
	leakReq := coreRequest(t, http.MethodGet, target.URL+"/allowed/leak")
	leakReq.Header.Set("X-Note", "carry "+secret)
	if r, leak, _ := call.Do(context.Background(), leakReq); r != nil || leak.Reason != Withheld {
		t.Fatalf("leak response not withheld: %+v", leak)
	}
	rows, recs := seen.all()
	if len(rows) != 2 || recs[0].AttemptID != receipt.AttemptID || !recs[0].AuditComplete {
		t.Fatalf("observer calls %d %+v", len(rows), recs)
	}
	if l := rows[1]; l.ResponseShown || l.ResponseHeaders != nil || l.ResponseBody != nil || l.Target != "/allowed/leak" ||
		l.RequestHeaders.Get("X-Note") != "carry [REDACTED]" {
		t.Fatalf("withheld response passed to observer: %+v", l)
	}
	x := rows[0]
	if x.Method != http.MethodPost || x.Target != "/allowed/items?x=1" || x.Host == "" || string(x.RequestBody) != "name=a" ||
		x.RequestHeaders.Get("Cookie") != "sid=target-session" || x.RequestHeaders.Get(AttemptHeader) != receipt.AttemptID {
		t.Fatalf("request side %+v", x)
	}
	if !x.ResponseShown || x.ResponseHeaders.Get("Content-Type") != "application/json" || x.ResponseHeaders.Get("X-Echo-Session") != "sid=target-session" ||
		string(x.ResponseBody) != string(shown) || string(x.ResponseBody) != `{"got":"name=a"}` {
		t.Fatalf("response side %+v / shown %q", x, shown)
	}
}

// 프로그램 요청(인증 준비)은 넘기지 않는다. 로그인 본문의 등록 자격과 세션 응답은 화면용 원문 기록에 남지 않는다.
func TestAttemptExchangeObserverSkipsProgramRequests(t *testing.T) {
	_, srv := newAuthTarget(t)
	cfg := authConfig(t, srv.URL)
	seen := &exchangeRecorder{}
	cfg.AttemptExchangeObserver = seen.observe
	_, call := authProgramOpen(t, cfg)
	if _, r, err := call.AuthPrep(context.Background(), loginRequest(t, srv.URL+"/login"), cookieExtractor("session")); err != nil || !r.RequestWritten {
		t.Fatalf("auth prep: %v %+v", err, r)
	}
	if rows, _ := seen.all(); len(rows) != 0 {
		t.Fatalf("program request observed: %+v", rows)
	}
}

// 훅은 판단, 송신, 계수를 바꾸지 않는다.
func TestAttemptExchangeObserverDoesNotChangeOutcomes(t *testing.T) {
	run := func(observer AttemptExchangeObserver) Counts {
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok") }))
		defer target.Close()
		cfg := coreConfig(t, target.URL, &coreRecorder{}, 10)
		cfg.AttemptExchangeObserver = observer
		e, call := coreOpen(t, cfg)
		for _, path := range []string{"/allowed", "/outside", "/allowed/x"} {
			if r, _, _ := call.Do(context.Background(), coreRequest(t, http.MethodGet, target.URL+path)); r != nil {
				r.Body.Close()
			}
		}
		return e.Snapshot().Counts
	}
	seen := &exchangeRecorder{}
	if plain, observed := run(nil), run(seen.observe); plain != observed {
		t.Fatalf("observer changed outcomes: %+v vs %+v", plain, observed)
	}
	if rows, _ := seen.all(); len(rows) != 2 {
		t.Fatalf("observer calls %d", len(rows))
	}
}
