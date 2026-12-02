package e2proxy

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/oracle"
)

// 조회 쿼리 ID(read.id_query, docs/contracts/e3-read-query-id-decision.md §3.3). 고정 경로 + <키>=<QueryEscape(id)> 한 모양뿐이다.
const (
	e3QueryPath = "/allowed/report"
	e3QueryKey  = "report_id"
)

func e3QueryRule() Rule {
	r := e3Rule(PurposeE3Read, "GET", e3QueryPath)
	r.Ref, r.IDQuery = "read-query", e3QueryKey
	return r
}

func TestE3IDQueryRuleShapes(t *testing.T) {
	for _, tc := range []struct{ path, key string }{
		{e3QueryPath, e3QueryKey},
		{"/items", "id"},
		{"/a/b.c", "a.b-c_d"},
		{"/items", strings.Repeat("k", 64)},
	} {
		r := e3Rule(PurposeE3Read, "GET", tc.path)
		r.IDQuery = tc.key
		if _, err := compileRules([]Rule{r}); err != nil {
			t.Errorf("valid %s %s: %v", tc.path, tc.key, err)
		}
	}
	for name, r := range map[string]Rule{
		"path_has_id":   func() Rule { r := e3QueryRule(); r.PathPrefix = "/items/{id}"; return r }(),
		"trailing":      func() Rule { r := e3QueryRule(); r.PathPrefix = "/items/"; return r }(),
		"root":          func() Rule { r := e3QueryRule(); r.PathPrefix = "/"; return r }(),
		"path_query":    func() Rule { r := e3QueryRule(); r.PathPrefix = "/items?x=1"; return r }(),
		"key_space":     func() Rule { r := e3QueryRule(); r.IDQuery = "report id"; return r }(),
		"key_equals":    func() Rule { r := e3QueryRule(); r.IDQuery = "report_id=1"; return r }(),
		"key_amp":       func() Rule { r := e3QueryRule(); r.IDQuery = "a&b"; return r }(),
		"key_percent":   func() Rule { r := e3QueryRule(); r.IDQuery = "report%5Fid"; return r }(),
		"key_too_long":  func() Rule { r := e3QueryRule(); r.IDQuery = strings.Repeat("k", 65); return r }(),
		"identity_key":  func() Rule { r := e3Rule(PurposeE3Identity, "GET", "/identity"); r.IDQuery = e3QueryKey; return r }(),
		"create_key":    func() Rule { r := e3Rule(PurposeE3Create, "POST", "/items"); r.IDQuery = e3QueryKey; return r }(),
		"auth_prep_key": func() Rule { r := e3Rule(PurposeAuthPrep, "POST", "/login"); r.IDQuery = e3QueryKey; return r }(),
		"worker_key": func() Rule {
			r := e3Rule("", "GET", "/items")
			r.IDQuery = e3QueryKey
			return r
		}(),
	} {
		if _, err := compileRules([]Rule{r}); !errors.Is(err, ErrConfig) {
			t.Errorf("invalid %s accepted: %v", name, err)
		}
	}
}

// 목적 규칙 일치: 쿼리 ID 규칙은 고정 경로 + <키>=<정규 인코딩 값> 하나만 맞는다. 다른 쿼리·키 추가·인코딩 우회는 맞지 않는다.
func TestE3IDQueryPurposeMatching(t *testing.T) {
	worker := e3Rule("", "GET", "/allowed")
	worker.Ref = "worker"
	rules, err := compileRules([]Rule{e3QueryRule(), e3Rule(PurposeE3Read, "GET", "/allowed/books/{id}"), worker})
	if err != nil {
		t.Fatal(err)
	}
	e := &Execution{rules: rules}
	origin := "http://127.0.0.1:1"
	for _, tc := range []struct {
		method, url, want string
	}{
		{"GET", e3QueryPath + "?report_id=book-a", "read-query"},
		{"GET", e3QueryPath + "?report_id=a+b", "read-query"},
		{"GET", e3QueryPath + "?report_id=" + url.QueryEscape("a&b=c#d é"), "read-query"},
		{"GET", "/allowed/books/book-a", "e3-rule"},
		// 다른 쿼리·키 추가
		{"GET", e3QueryPath, ""},
		{"GET", e3QueryPath + "?", ""},
		{"GET", e3QueryPath + "?report_id", ""},
		{"GET", e3QueryPath + "?report_id=", ""},
		{"GET", e3QueryPath + "?report_id=a&page=1", ""},
		{"GET", e3QueryPath + "?page=1&report_id=a", ""},
		{"GET", e3QueryPath + "?report_id=a&report_id=b", ""},
		{"GET", e3QueryPath + "?report_id=a;page=1", ""},
		{"GET", e3QueryPath + "?other_id=a", ""},
		{"GET", e3QueryPath + "?REPORT_ID=a", ""},
		{"GET", e3QueryPath + "?report_id=a#frag", ""},
		// 인코딩 우회: 같은 값을 정규 인코딩과 다르게 적은 요청
		{"GET", e3QueryPath + "?report%5Fid=a", ""},
		{"GET", e3QueryPath + "?report_id=%61", ""},
		{"GET", e3QueryPath + "?report_id=a%20b", ""},
		{"GET", e3QueryPath + "?report_id=a%2fb", ""},
		{"GET", e3QueryPath + "?report_id=a=b", ""},
		{"GET", e3QueryPath + "?report_id=a%", ""},
		{"GET", e3QueryPath + "?report_id=a%26page%3D1x", "read-query"},
		// 경로·메서드
		{"GET", e3QueryPath + "/x?report_id=a", ""},
		{"GET", e3QueryPath + "x?report_id=a", ""},
		{"GET", e3QueryPath + "/?report_id=a", ""},
		{"POST", e3QueryPath + "?report_id=a", ""},
		// 경로 {id} 규칙은 지금처럼 쿼리를 받지 않는다.
		{"GET", "/allowed/books/book-a?report_id=a", ""},
		{"GET", "/allowed/books/book-a?x=1", ""},
	} {
		r, ok := e.matchPurposeLocked(coreRequest(t, tc.method, origin+tc.url), PurposeE3Read)
		if ok != (tc.want != "") || ok && r.Ref != tc.want {
			t.Errorf("%s %s = %v %q", tc.method, tc.url, ok, r.Ref)
		}
	}
	if _, ok := e.matchPurposeLocked(coreRequest(t, "GET", origin+e3QueryPath+"?report_id=a"), PurposeE3Identity); ok {
		t.Error("다른 목적이 쿼리 ID 규칙과 맞음")
	}
}

// 쿼리 ID 조회도 Worker 승인 범위·운영자 제외 경로를 받는다. 정확 규칙은 가변 ID 쿼리를 덮지 못한다.
func TestE3IDQueryRequiresWorkerPrefixApproval(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*Config)
		ok     bool
	}{
		{"prefix_worker", nil, true},
		{"exact_worker", func(c *Config) { c.Rules[0].PathPrefix, c.Rules[0].PathMatch = e3QueryPath, "exact" }, false},
		{"exact_worker_with_query", func(c *Config) {
			c.Rules[0].PathPrefix, c.Rules[0].PathMatch, c.Rules[0].ExactQuery = e3QueryPath, "exact", "report_id=a"
		}, false},
		{"other_prefix", func(c *Config) { c.Rules[0].PathPrefix = "/allowed/other" }, false},
		{"excluded_fixed_path", func(c *Config) { c.ExcludedPaths = []string{e3QueryPath} }, false},
		{"excluded_wildcard", func(c *Config) { c.ExcludedPaths = []string{"/allowed/*"} }, false},
		{"excluded_other", func(c *Config) { c.ExcludedPaths = []string{"/allowed/books"} }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := coreConfig(t, "https://fixture.invalid", &coreRecorder{}, 2)
			program := e3QueryRule()
			program.Origin = "https://fixture.invalid"
			cfg.Rules = append(cfg.Rules, program)
			if tc.change != nil {
				tc.change(&cfg)
			}
			templateErr := ValidatePolicyTemplate(cfg)
			execution, err := NewExecution(t.Context(), cfg)
			if tc.ok != (templateErr == nil && err == nil && execution != nil) {
				t.Fatalf("ok=%v: %v / %v", tc.ok, templateErr, err)
			}
		})
	}
}

func e3QueryReadFixture(t *testing.T, id string, serveRead func(http.ResponseWriter, *http.Request)) (*Execution, E3ReadInput, *coreRecorder, *atomic.Int64) {
	t.Helper()
	reads := new(atomic.Int64)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":` + string(mustJSON(t, id)) + `}`))
		case http.MethodGet:
			reads.Add(1)
			serveRead(w, r)
		default:
			t.Errorf("예상하지 않은 메서드: %s", r.Method)
		}
	}))
	t.Cleanup(server.Close)
	recorder := &coreRecorder{}
	cfg := coreConfig(t, server.URL, recorder, 3)
	cfg.AuditVersion = JournalVersionV3
	cfg.E3Verifier = e3IdentityVerifier{}
	cfg.E3ConfirmationRequests = 3
	cfg.E3WriteConsent = true
	cfg.E3Resettable = true
	read := e3QueryRule()
	read.Origin = server.URL
	cfg.Rules = append(cfg.Rules,
		Rule{Ref: "create-worker", Origin: server.URL, ConnectIP: netip.MustParseAddr("127.0.0.1"),
			PathPrefix: "/allowed", PathScopeRef: "create-worker-path", Methods: []string{"POST"}},
		Rule{Ref: "create-program", Purpose: PurposeE3Create, Origin: server.URL, ConnectIP: netip.MustParseAddr("127.0.0.1"),
			PathPrefix: "/allowed/reports", PathScopeRef: "create-program-path", Methods: []string{"POST"}},
		read)
	e, err := NewExecution(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	marker, err := e3contract.NewMarker(bytes.NewReader(bytes.Repeat([]byte{2}, 128)))
	if err != nil {
		t.Fatal(err)
	}
	value := marker.Reveal()
	if err := e.RegisterProgramMarker(value); err != nil {
		t.Fatal(err)
	}
	clear(value)
	spec := e3contract.CreateSpec{Path: "/allowed/reports", Method: http.MethodPost, Kind: e3contract.BodyJSON,
		BodyTemplate: `{}`, MarkerField: "marker", IDPath: "id"}
	body, err := e3contract.AssembleBody(spec, marker, "")
	if err != nil {
		t.Fatal(err)
	}
	create := E3CreateInput{Binding: e3contract.RunBinding{JobRef: "job-1", RunRef: "run", TaskRef: "task",
		E2PolicyRef: "policy", GenerationRef: "generation-1", InstanceRef: "instance-1",
		Policy: e3contract.PolicySource{Kind: e3contract.PolicyProductDeclaration, Ref: "declaration-1",
			DigestSHA256: strings.Repeat("a", 64), TargetApprovalRevision: "approval-1"}},
		ResourceType: "report", AccountLabel: "owner-a", Spec: spec, Marker: marker, Body: body,
		Accounts:  &e3IdentityAccounts{ref: "acct-1", header: http.Header{"Authorization": {"Bearer fixture-session"}}, current: true},
		DigestKey: bytes.Repeat([]byte{7}, 32), Timeout: time.Second}
	created, err := e.SendE3Create(t.Context(), create)
	if err != nil || !created.ResponseComplete || created.E3Audit == nil || created.E3Audit.ObjectIDDigest == "" {
		t.Fatalf("생성 fixture 실패: %v", err)
	}
	e.cfg.E3Verifier = e3ReadVerifier{event: created}
	accounts := &e3ReadAccounts{owner: create.Accounts.(*e3IdentityAccounts),
		cross: &e3IdentityAccounts{ref: "acct-2", header: http.Header{"Authorization": {"Bearer fixture-cross-session"}}, current: true}}
	in := E3ReadInput{Binding: create.Binding, ResourceType: create.ResourceType, Role: e3contract.RoleOwner,
		AccountLabel: "owner-a", Spec: e3contract.ReadSpec{PathTemplate: e3QueryPath, IDQuery: e3QueryKey, DataPath: "data"},
		MarkerField: "marker", CreateRef: e3contract.CallRef{CallRef: created.CallRef, AttemptID: created.AttemptID,
			Sequence: created.Sequence}, Marker: marker, Accounts: accounts, DigestKey: create.DigestKey, Timeout: create.Timeout}
	return e, in, recorder, reads
}

// 송신 모양: 경로는 고정 경로 그대로, 쿼리는 정확히 <키>=<QueryEscape(id)>. ID 원문은 v3 사건·영수증·관찰에 남지 않는다.
func TestE3ReadIDQuerySendsExactShapeAndKeepsIDPrivate(t *testing.T) {
	const id = "rep 7&page=2+#é"
	var marker string
	e, in, recorder, reads := e3QueryReadFixture(t, id, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != e3QueryPath || r.URL.RawQuery != e3QueryKey+"="+url.QueryEscape(id) ||
			r.URL.Query().Get(e3QueryKey) != id || len(r.URL.Query()) != 1 || strings.Contains(r.URL.String(), marker) {
			t.Errorf("쿼리 ID 조회 모양이 다름: %s", r.URL.RequestURI())
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":{"marker":`+string(mustJSON(t, marker))+`}}`)
	})
	marker = string(in.Marker.Reveal())
	owner, err := e.SendE3Read(t.Context(), in)
	if err != nil || owner.E3Audit == nil || owner.E3Audit.Marker.Presence != e3contract.MarkerPresent ||
		owner.E3Audit.Normal != oracle.StateYes || !owner.ResponseComplete {
		t.Fatalf("소유자 조회 실패: err=%v", err)
	}
	in.Role, in.AccountLabel = e3contract.RoleCross, "cross-b"
	cross, err := e.SendE3Read(t.Context(), in)
	if err != nil || cross.E3Audit == nil || cross.E3Audit.AccountBindingRef != "acct-2" || reads.Load() != 2 {
		t.Fatalf("교차 조회 실패: err=%v reads=%d", err, reads.Load())
	}
	secrets := [][]byte{[]byte(marker), []byte(id), []byte(url.QueryEscape(id)), []byte(url.PathEscape(id)), []byte("rep 7"), []byte("rep+7")}
	for _, row := range recorder.events {
		if !validJournalRecordEvent(row, JournalVersionV3) {
			t.Fatalf("잘못된 v3 사건: %s", row.Stage)
		}
		raw, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range secrets {
			if bytes.Contains(raw, s) {
				t.Fatalf("v3 사건·영수증에 표식·객체 ID 원문이 남음: %s", row.Stage)
			}
		}
	}
	for _, event := range []Event{owner, cross} {
		raw, _ := json.Marshal(event)
		for _, s := range secrets {
			if bytes.Contains(raw, s) {
				t.Fatal("돌려준 사건에 객체 ID 원문이 남음")
			}
		}
	}
}

// 쿼리 ID 조회 입력이 선언 모양이 아니거나 규칙과 다르면 보내지 않는다.
func TestE3ReadIDQueryRejectsMismatchedSpecBeforeSending(t *testing.T) {
	e, in, _, reads := e3QueryReadFixture(t, "rep-1", func(http.ResponseWriter, *http.Request) { t.Error("조회가 나가면 안 됨") })
	for name, spec := range map[string]e3contract.ReadSpec{
		"other_key":    {PathTemplate: e3QueryPath, IDQuery: "other_id", DataPath: "data"},
		"no_key":       {PathTemplate: e3QueryPath, DataPath: "data"},
		"bad_key":      {PathTemplate: e3QueryPath, IDQuery: "report id", DataPath: "data"},
		"key_and_id":   {PathTemplate: e3QueryPath + "/{id}", IDQuery: e3QueryKey, DataPath: "data"},
		"other_path":   {PathTemplate: "/allowed/other", IDQuery: e3QueryKey, DataPath: "data"},
		"path_with_id": {PathTemplate: "/allowed/report/{id}", DataPath: "data"},
	} {
		in.Spec = spec
		if _, err := e.SendE3Read(t.Context(), in); !errors.Is(err, ErrConfig) && !errors.Is(err, ErrDenied) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if reads.Load() != 0 {
		t.Fatal("거부한 조회가 송신됨")
	}
}
