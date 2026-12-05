package e2proxy

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/oracle"
)

// 사용자 선택형 BFLA 후속 검토(D1)의 기능 조회 송신 시험이다. 목적 규칙의 정확한 경로 하나에만, 관리자·일반 사용자 문맥은 그
// 계정 세션만, 세션 없음 문맥은 세션 없이 보내고, 데이터 위치 값은 실행별 키 digest로만 남는지 본다.

func e3FunctionFixture(t *testing.T, target string, recorder Recorder) (*Execution, E3FunctionReadInput) {
	t.Helper()
	e, identity := e3FunctionExecution(t, target, recorder, "/allowed/admin/users")
	return e, E3FunctionReadInput{Binding: identity.Binding, Role: e3contract.RoleUnprivileged, AccountLabel: identity.AccountLabel,
		Spec:   e3contract.FunctionSpec{Ref: "candidate-42", Path: "/allowed/admin/users", DataPath: "users"},
		Marker: identity.Marker, Accounts: identity.Accounts, DigestKey: identity.DigestKey, Timeout: identity.Timeout}
}

func e3FunctionExecution(t *testing.T, target string, recorder Recorder, path string) (*Execution, E3IdentityInput) {
	t.Helper()
	cfg := coreConfig(t, target, recorder, 3)
	cfg.AuditVersion = JournalVersionV3
	cfg.E3Verifier = e3IdentityVerifier{}
	cfg.E3ConfirmationRequests = 3
	cfg.Rules = append(cfg.Rules, Rule{Ref: "function-rule", Purpose: PurposeE3FunctionRead, Origin: target,
		ConnectIP: netip.MustParseAddr("127.0.0.1"), PathPrefix: path, PathScopeRef: "function-path", Methods: []string{"GET"}})
	e, err := NewExecution(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, in := e3IdentityFixture(t, target, recorder)
	value := in.Marker.Reveal()
	defer clear(value)
	if err := e.RegisterProgramMarker(value); err != nil {
		t.Fatal(err)
	}
	return e, in
}

func TestE3FunctionReadSendsSessionAndDigestsData(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != "GET" || r.URL.Path != "/allowed/admin/users" || r.URL.RawQuery != "" ||
			r.Header.Get("Authorization") != "Bearer fixture-session" || r.Header.Get(AttemptHeader) == "" {
			t.Error("기능 조회의 메서드·경로·세션·시도 참조가 다름")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"users":[{"email":"admin-only@example.test"}],"at":"now"}`)
	}))
	defer server.Close()
	recorder := &coreRecorder{}
	e, in := e3FunctionFixture(t, server.URL, recorder)
	event, err := e.SendE3FunctionRead(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	a := event.E3Audit
	if requests.Load() != 1 || event.Program != ProgramE3FunctionRead || event.Stage != "result" || !event.ResponseComplete ||
		a == nil || a.Normal != oracle.StateYes || !a.DataPresent || len(a.DataDigest) != 64 || a.FunctionRef != "candidate-42" ||
		a.Role != e3contract.RoleUnprivileged || a.AccountBindingRef != "acct-1" || !validE3AuditEvent(event) {
		t.Fatalf("기능 조회 결과·감사 칸: requests=%d event=%+v audit=%+v", requests.Load(), event, a)
	}
	for _, row := range recorder.events {
		if !validJournalRecordEvent(row, JournalVersionV3) {
			t.Fatalf("잘못된 v3 행: %s", row.Stage)
		}
		raw, err := json.Marshal(row)
		if err != nil || bytes.Contains(raw, []byte("fixture-session")) || bytes.Contains(raw, []byte("admin-only@example.test")) {
			t.Fatal("v3 사건에 세션 또는 응답 값 원문이 남음")
		}
	}
	// 같은 위치 값은 같은 digest다(위치 밖 칸 'at'은 비교에 들지 않는다). 다른 값은 다른 digest다.
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"at":"later","users":[{"email":"admin-only@example.test"}]}`)
	}))
	defer other.Close()
	e2, in2 := e3FunctionFixture(t, other.URL, &coreRecorder{})
	same, err := e2.SendE3FunctionRead(t.Context(), in2)
	if err != nil || same.E3Audit.DataDigest != a.DataDigest {
		t.Fatalf("같은 위치 값의 digest가 다름: %v", err)
	}
}

func TestE3FunctionReadAnonymousCarriesNoSession(t *testing.T) {
	var sawAuth atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			sawAuth.Store(true)
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	e, in := e3FunctionFixture(t, server.URL, &coreRecorder{})
	in.Role, in.AccountLabel = e3contract.RoleAnonymous, ""
	event, err := e.SendE3FunctionRead(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	a := event.E3Audit
	if sawAuth.Load() || event.StatusCode != http.StatusUnauthorized || a.Normal != oracle.StateNo || a.DataPresent ||
		a.AccountLabel != "" || a.AccountBindingRef != "" || a.Role != e3contract.RoleAnonymous || !validE3AuditEvent(event) {
		t.Fatalf("세션 없음 대조: sawAuth=%v event=%+v audit=%+v", sawAuth.Load(), event, a)
	}
	// 세션 없음 문맥에 계정 라벨을 붙이면 보내지 않는다.
	in.AccountLabel = "owner-a"
	if _, err := e.SendE3FunctionRead(t.Context(), in); err != ErrConfig {
		t.Fatalf("세션 없음 문맥의 계정 라벨: %v", err)
	}
}

func TestE3FunctionReadNonJSONIsUnknown(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = io.WriteString(w, "<html>app shell</html>")
	}))
	defer server.Close()
	e, in := e3FunctionFixture(t, server.URL, &coreRecorder{})
	event, err := e.SendE3FunctionRead(t.Context(), in)
	if err != nil || event.E3Audit.Normal != oracle.StateUnknown || event.E3Audit.DataPresent {
		t.Fatalf("HTML 200을 정상 데이터로 봄: %v %+v", err, event.E3Audit)
	}
}

func TestE3FunctionReadOnlyExactRuleAndGET(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { requests.Add(1) }))
	defer server.Close()
	e, in := e3FunctionFixture(t, server.URL, &coreRecorder{})
	for _, path := range []string{"/allowed/admin/users/1", "/allowed/admin", "/allowed/admin/users?x=1"} {
		in := in
		in.Spec.Path = path
		if _, err := e.SendE3FunctionRead(t.Context(), in); err == nil {
			t.Fatalf("규칙 밖 경로 %s를 보냄", path)
		}
	}
	if requests.Load() != 0 {
		t.Fatalf("규칙 밖 기능 조회가 %d건 나감", requests.Load())
	}
	// 목적 규칙은 GET 하나만 받는다(쓰기 메서드·가변 조각 규칙 거부).
	for _, rule := range []Rule{
		{Ref: "fn-post", Purpose: PurposeE3FunctionRead, Origin: server.URL, ConnectIP: netip.MustParseAddr("127.0.0.1"),
			PathPrefix: "/allowed/admin/users", PathScopeRef: "function-path", Methods: []string{"POST"}},
		{Ref: "fn-id", Purpose: PurposeE3FunctionRead, Origin: server.URL, ConnectIP: netip.MustParseAddr("127.0.0.1"),
			PathPrefix: "/allowed/admin/{id}", PathScopeRef: "function-path", Methods: []string{"GET"}},
	} {
		if _, err := compileRules([]Rule{rule}); err == nil {
			t.Fatalf("기능 조회 규칙이 통과함: %+v", rule)
		}
	}
	if !strings.HasPrefix(string(ProgramE3FunctionRead), "e3_") || !ProgramE3FunctionRead.IsE3() {
		t.Fatal("기능 조회가 E③ 프로그램 호출로 분류되지 않음")
	}
}

// 결속 계정의 현재 세션(헤더 이름·값)에 표식이 섞이면 기능 조회를 보내지 않는다(다른 E③ 송신과 같은 방어 줄, #1071 재상 리뷰).
func TestE3FunctionReadMarkerInSessionNeverSends(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { requests.Add(1) }))
	defer server.Close()
	for name, change := range map[string]func(*E3FunctionReadInput){
		"세션 값": func(in *E3FunctionReadInput) {
			in.Accounts.(*e3IdentityAccounts).header.Set("Authorization", "Bearer "+string(in.Marker.Reveal()))
		},
		"세션 헤더 이름": func(in *E3FunctionReadInput) {
			in.Accounts.(*e3IdentityAccounts).header.Set(string(in.Marker.Reveal()), "fixture")
		},
	} {
		e, in := e3FunctionFixture(t, server.URL, &coreRecorder{})
		change(&in)
		if _, err := e.SendE3FunctionRead(t.Context(), in); err != ErrDenied || requests.Load() != 0 {
			t.Fatalf("%s에 표식이 섞인 세션으로 송신함: %v requests=%d", name, err, requests.Load())
		}
	}
}
