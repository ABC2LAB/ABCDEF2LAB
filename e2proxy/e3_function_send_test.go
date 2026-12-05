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
	e, identity := e3FunctionExecution(t, target, recorder, "/allowed/admin/users", "")
	return e, E3FunctionReadInput{Binding: identity.Binding, Role: e3contract.RoleUnprivileged, AccountLabel: identity.AccountLabel,
		Spec:   e3contract.FunctionSpec{Ref: "candidate-42", Path: "/allowed/admin/users", DataPath: "users"},
		Marker: identity.Marker, Accounts: identity.Accounts, DigestKey: identity.DigestKey, Timeout: identity.Timeout}
}

// query는 쿼리가 있는 기능 조회(R4)의 정준 쿼리 원문이다(빈 값이면 쿼리 없는 기능).
func e3FunctionExecution(t *testing.T, target string, recorder Recorder, path, query string) (*Execution, E3IdentityInput) {
	t.Helper()
	cfg := coreConfig(t, target, recorder, 3)
	cfg.AuditVersion = JournalVersionV3
	cfg.E3Verifier = e3IdentityVerifier{}
	cfg.E3ConfirmationRequests = 3
	cfg.Rules = append(cfg.Rules, Rule{Ref: "function-rule", Purpose: PurposeE3FunctionRead, Origin: target,
		ConnectIP: netip.MustParseAddr("127.0.0.1"), PathPrefix: path, PathScopeRef: "function-path", Methods: []string{"GET"}, ExactQuery: query})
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

// 쿼리가 있는 기능(R4)은 규칙의 정준 쿼리 원문 그대로 한 모양만 보낸다. 다른 값·순서·추가 키·쿼리 없음은 보내지 않는다.
func TestE3FunctionReadExactQuery(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != "/allowed/admin/report" || r.URL.RawQuery != "scope=all&view=full" {
			t.Errorf("기능 쿼리가 다름: %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"report":{"rows":[{"salary":100}]},"scope":"all"}`)
	}))
	defer server.Close()
	e, identity := e3FunctionExecution(t, server.URL, &coreRecorder{}, "/allowed/admin/report", "scope=all&view=full")
	// 목적 규칙 자체도 쿼리 원문을 검사해야 한다. 송신 함수의 사전 규칙 선택만으로는 이 검사가 빠져도 드러나지 않는다.
	for _, tc := range []struct {
		query string
		want  bool
	}{
		{"scope=all&view=full", true},
		{"scope=mine&view=full", false},
		{"view=full&scope=all", false},
		{"scope=all&view=full&x=1", false},
		{"", false},
	} {
		url := server.URL + "/allowed/admin/report"
		if tc.query != "" {
			url += "?" + tc.query
		}
		_, got := e.matchPurposeLocked(coreRequest(t, "GET", url), PurposeE3FunctionRead)
		if got != tc.want {
			t.Errorf("기능 목적 규칙 쿼리 %q: got %v, want %v", tc.query, got, tc.want)
		}
	}
	in := E3FunctionReadInput{Binding: identity.Binding, Role: e3contract.RoleUnprivileged, AccountLabel: identity.AccountLabel,
		Spec:   e3contract.FunctionSpec{Ref: "candidate-42", Path: "/allowed/admin/report", Query: "scope=all&view=full", DataPath: "report"},
		Marker: identity.Marker, Accounts: identity.Accounts, DigestKey: identity.DigestKey, Timeout: identity.Timeout}
	event, err := e.SendE3FunctionRead(t.Context(), in)
	if err != nil || requests.Load() != 1 || !event.E3Audit.DataPresent || !validE3AuditEvent(event) {
		t.Fatalf("정확 쿼리 기능 조회: err=%v requests=%d audit=%+v", err, requests.Load(), event.E3Audit)
	}
	for _, query := range []string{"", "scope=mine&view=full", "view=full&scope=all", "scope=all&view=full&x=1", "scope=all"} {
		in := in
		in.Spec.Query = query
		if _, err := e.SendE3FunctionRead(t.Context(), in); err == nil {
			t.Fatalf("규칙과 다른 쿼리 %q를 보냄", query)
		}
	}
	if requests.Load() != 1 {
		t.Fatalf("규칙 밖 쿼리 기능 조회가 나감: %d", requests.Load())
	}
	// 목적 규칙 밖 일반 규칙의 정확 쿼리는 여전히 exact 경로 규칙만 받는다. 다른 목적 규칙은 정확 쿼리를 받지 않는다.
	for _, rule := range []Rule{
		{Ref: "plain-q", Origin: server.URL, ConnectIP: netip.MustParseAddr("127.0.0.1"), PathPrefix: "/allowed", PathScopeRef: "p",
			Methods: []string{"GET"}, ExactQuery: "a=1"},
		{Ref: "read-q", Purpose: PurposeE3Read, Origin: server.URL, ConnectIP: netip.MustParseAddr("127.0.0.1"),
			PathPrefix: "/allowed/items/{id}", PathScopeRef: "p", Methods: []string{"GET"}, ExactQuery: "a=1"},
		{Ref: "fn-bad-q", Purpose: PurposeE3FunctionRead, Origin: server.URL, ConnectIP: netip.MustParseAddr("127.0.0.1"),
			PathPrefix: "/allowed/admin/report", PathScopeRef: "p", Methods: []string{"GET"}, ExactQuery: "b=2&a=1"},
	} {
		if _, err := compileRules([]Rule{rule}); err == nil {
			t.Fatalf("정확 쿼리 규칙이 통과함: %+v", rule)
		}
	}
}

// 데이터 위치 값이 요청 쿼리 값을 되돌린 것이거나 bool 하나(공통 성공 표시)면 관리자 전용 데이터 근거로 쓰지 않는다(R4).
func TestE3FunctionReadReflectionAndBoolAreNotData(t *testing.T) {
	for name, tc := range map[string]struct{ dataPath, body, query string }{
		"reflected":          {"scope", `{"scope":"all","rows":[1]}`, ""},
		"reflected_number":   {"page", `{"page":1.0,"rows":[1]}`, ""},
		"reflected_overflow": {"page", `{"page":1e400,"rows":[1]}`, "page=10e399&scope=all"},
		"reflected_object":   {".", `{"scope":"all","success":true}`, ""},
		"bool":               {"success", `{"success":true}`, ""},
		"success_object":     {".", `{"success":true,"status":"ok"}`, ""},
		"status_case":        {".", `{"Success":"yes","Code":200}`, ""},
		"success_array":      {".", `[{"success":true}]`, ""},
		"message":            {"message", `{"message":"ok"}`, ""},
		"result_ok":          {".", `{"result":"OK"}`, ""},
		"scalar_ok":          {".", `"OK"`, ""},
		"html_json_string":   {".", `"<html><body>shared shell</body></html>"`, ""},
		"error_envelope":     {".", `{"error":"access denied"}`, ""},
		"duplicate_key":      {".", `{"users":[1],"users":[2]}`, ""},
	} {
		query := tc.query
		if query == "" {
			query = "page=1&scope=all"
		}
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, tc.body)
		}))
		e, identity := e3FunctionExecution(t, server.URL, &coreRecorder{}, "/allowed/admin/report", query)
		in := E3FunctionReadInput{Binding: identity.Binding, Role: e3contract.RoleUnprivileged, AccountLabel: identity.AccountLabel,
			Spec:   e3contract.FunctionSpec{Ref: "candidate-42", Path: "/allowed/admin/report", Query: query, DataPath: tc.dataPath},
			Marker: identity.Marker, Accounts: identity.Accounts, DigestKey: identity.DigestKey, Timeout: identity.Timeout}
		event, err := e.SendE3FunctionRead(t.Context(), in)
		server.Close()
		if err != nil || event.E3Audit == nil || event.E3Audit.Normal != oracle.StateYes || event.E3Audit.DataPresent || event.E3Audit.DataDigest != "" {
			t.Fatalf("%s: 데이터 근거로 남음: err=%v audit=%+v", name, err, event.E3Audit)
		}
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
