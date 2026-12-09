package e2proxy

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 인증 없이 열림 이행점검의 세션 없는 조회(결정안 unauthenticated-owner-data-decision §3-6): 같은 GET·정확 경로 조건이고, 자격
// 헤더(Authorization·Cookie·대상 자격 헤더)가 하나라도 있거나 등록 계정으로 귀속되면 보내지 않는다. 계정 세션 조회(followup_read)는
// 반대로 자격 없이는 보내지 않는다(TestFollowupReadRequiresExactAuthorizedAccountGET).
func TestFollowupAnonymousReadSendsOnlyWithoutCredentials(t *testing.T) {
	e, origin, seen := followupProgramFixture(t)
	e.cfg.TargetCredentialHeader = "X-Api-Key"
	// 자격 헤더 이름 밖의 헤더로도 계정이 정해지는 설치가 있을 수 있다(대상별 세션 헤더). 그 계정으로 귀속되면 세션 없는 조회가 아니다.
	resolve := e.cfg.ResolveSentAccount
	e.cfg.ResolveSentAccount = func(h http.Header) string {
		if h.Get("X-Session-Ref") == "synthetic" {
			return "account-a"
		}
		return resolve(h)
	}
	if _, err := e.BeginProgramCall(t.Context(), ProgramFollowupAnonymousRead, "old-program"); !errors.Is(err, ErrDenied) {
		t.Fatalf("일반 프로그램 호출이 세션 없는 후속 조회를 엶: %v", err)
	}
	call, err := e.BeginFollowupCall(t.Context(), ProgramFollowupAnonymousRead, "followup-anonymous-read")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = call.Close(t.Context()) }()
	with := func(method, path, name, value string) *http.Request {
		req := coreRequest(t, method, origin+path)
		if name != "" {
			req.Header.Set(name, value)
		}
		return req
	}
	withBody, err := http.NewRequest(http.MethodGet, origin+"/allowed/item", strings.NewReader("id=1"))
	if err != nil {
		t.Fatal(err)
	}
	for name, req := range map[string]*http.Request{
		"cookie":            with("GET", "/allowed/item", "Cookie", "sid=synthetic-session"),
		"unbound cookie":    with("GET", "/allowed/item", "Cookie", "sid=other"),
		"authorization":     with("GET", "/allowed/item", "Authorization", "Bearer synthetic"),
		"target credential": with("GET", "/allowed/item", "X-Api-Key", "synthetic"),
		"account header":    with("GET", "/allowed/item", "X-Session-Ref", "synthetic"),
		"other path":        with("GET", "/allowed/other", "", ""),
		"post":              with("POST", "/allowed/item", "", ""),
		"get with body":     withBody,
	} {
		if receipt, err := call.FollowupRead(t.Context(), req, func(*http.Response, []byte) {}); !errors.Is(err, ErrDenied) || receipt.ForwardAttempted {
			t.Fatalf("%s: 세션 없는 후속 조회가 나감 %+v %v", name, receipt, err)
		}
	}
	if seen.Load() != 0 {
		t.Fatal("자격 헤더가 실린 세션 없는 조회가 대상에 감")
	}
	var inspected string
	receipt, err := call.FollowupRead(t.Context(), with("GET", "/allowed/item", "", ""), func(_ *http.Response, body []byte) { inspected = string(body) })
	if err != nil || inspected != `{"ok":true}` || !receipt.ForwardAttempted || !receipt.AuditComplete || !receipt.ResponseComplete ||
		receipt.Program != ProgramFollowupAnonymousRead || seen.Load() != 1 {
		t.Fatalf("세션 없는 조회 실패: %+v %v", receipt, err)
	}
	// 같은 판에서 계정 세션 조회는 여전히 자격 없이 보내지 않는다.
	read, err := e.BeginFollowupCall(t.Context(), ProgramFollowupRead, "followup-read")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = read.Close(t.Context()) }()
	if receipt, err := read.FollowupRead(t.Context(), with("GET", "/allowed/item", "", ""), func(*http.Response, []byte) {}); !errors.Is(err, ErrDenied) || receipt.ForwardAttempted {
		t.Fatalf("계정 세션 조회가 자격 없이 나감: %+v %v", receipt, err)
	}
}

// 세션 없는 후속 조회 종류는 계획에 결속한 후속 전용 실행의 BeginFollowupCall로만 열린다. 모델 요청(Worker intent 호출)·탐색·
// 진단·인증 준비 같은 다른 경로는 그 종류를 고를 수 없고, 그 종류로 열려고 하거나 다른 호출에서 그 송신 함수를 부르면 E②가
// 보내지 않는다(호출·시도도 만들지 않음).
func TestFollowupAnonymousReadOnlyFromFollowupExecution(t *testing.T) {
	seen := 0
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		seen++
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(target.Close)
	cfg := coreConfig(t, target.URL, &coreRecorder{}, 80)
	cfg.AuditVersion = JournalVersionV3
	e, worker := coreOpen(t, cfg)
	if _, err := e.BeginProgramCall(t.Context(), ProgramFollowupAnonymousRead, "program"); err == nil {
		t.Fatal("일반 프로그램 호출이 세션 없는 후속 조회 종류로 열림")
	}
	if _, err := e.BeginFollowupCall(t.Context(), ProgramFollowupAnonymousRead, "followup-anonymous-read"); !errors.Is(err, ErrDenied) {
		t.Fatalf("후속 전용이 아닌 실행이 세션 없는 후속 조회를 엶: %v", err)
	}
	if ValidCallAttribution(1, ProgramFollowupAnonymousRead) {
		t.Fatal("Worker intent 호출에 세션 없는 후속 조회 종류가 붙음")
	}
	auth, err := e.BeginProgramCall(t.Context(), ProgramAuthPrep, "auth-prep")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = auth.Close(t.Context()) }()
	for name, call := range map[string]*Call{"worker": worker, "auth prep": auth} {
		if receipt, err := call.FollowupRead(t.Context(), coreRequest(t, "GET", target.URL+"/allowed/item"), func(*http.Response, []byte) {}); !errors.Is(err, ErrConfig) || receipt.ForwardAttempted {
			t.Fatalf("%s 호출이 후속 조회로 보냄: %+v %v", name, receipt, err)
		}
	}
	if seen != 0 || e.Snapshot().Counts.Attempts != 0 {
		t.Fatalf("거부한 경로가 대상에 보냄 %d·시도 %d", seen, e.Snapshot().Counts.Attempts)
	}
	// 후속 전용 실행 안에서도 일반 프로그램 호출·Worker 호출로는 열 수 없다.
	followupExec, _, followupSeen := followupProgramFixture(t)
	if _, err := followupExec.BeginProgramCall(t.Context(), ProgramFollowupAnonymousRead, "program"); err == nil {
		t.Fatal("후속 전용 실행의 일반 프로그램 호출이 세션 없는 후속 조회로 열림")
	}
	if _, err := followupExec.BeginCallForIntent(t.Context(), 1, "worker"); !errors.Is(err, ErrDenied) {
		t.Fatalf("후속 전용 실행이 Worker 호출을 엶: %v", err)
	}
	if followupSeen.Load() != 0 || followupExec.Snapshot().Counts.Attempts != 0 {
		t.Fatal("거부한 경로가 후속 전용 실행에서 보냄")
	}
}
