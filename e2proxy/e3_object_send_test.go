package e2proxy

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"

	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/oracle"
)

// 읽기 기반 수평 확정(R1)의 객체 조회 송신 시험이다. 목적 규칙의 정확한 객체 경로 하나에만, A·B 문맥은 그 계정 세션만, 세션 없음
// 문맥은 세션 없이 보내고, 소유자 칸은 신원 digest와 같은 계산으로, 소유자 전용 값은 실행별 키 digest로만 남는지 본다.

const objectReadPath = "/allowed/orders/7"

// 기록 원문 검색에 쓰는 소유자·소유자 전용 값이다. 숫자·16진수로는 나올 수 없는 글자를 넣었다: 숫자 값(예: 7001)은 기록 시각
// 나노초나 무작위 call_ref·attempt 참조에 우연히 들어가 시험이 가끔 실패했다(dev 7517729b, 12000번에 23번).
const (
	e3ObjectOwnerMarker     = "OWNER_zq7x"
	e3ObjectOwnerOnlyMarker = "OWNERONLY_zq7x"
)

func e3ObjectFixture(t *testing.T, target string, recorder Recorder) (*Execution, E3ObjectReadInput) {
	t.Helper()
	return e3ObjectFixtureWith(t, target, recorder, objectReadPath, "", e3contract.ObjectSpec{Ref: "candidate-77", ResourceType: "order",
		Path: objectReadPath, RawPath: objectReadPath, ObjectID: "7", OwnerPath: "UserId", OwnerOnlyFields: []string{"address", "phone"}, DataPath: "."})
}

// e3ObjectFixtureWith는 객체 조회 목적 규칙(경로·쿼리 키)과 객체를 바꿔 쓰는 실행이다. configure는 실행 설정(시간 상한 등)을
// 바꾸는 시험에만 준다.
func e3ObjectFixtureWith(t *testing.T, target string, recorder Recorder, rulePath, ruleQuery string, spec e3contract.ObjectSpec, configure ...func(*Config)) (*Execution, E3ObjectReadInput) {
	t.Helper()
	cfg := coreConfig(t, target, recorder, 3)
	cfg.AuditVersion = JournalVersionV3
	cfg.E3Verifier = e3IdentityVerifier{}
	cfg.E3ConfirmationRequests = 3
	cfg.Rules = append(cfg.Rules, Rule{Ref: "object-rule", Purpose: PurposeE3ObjectRead, Origin: target,
		ConnectIP: netip.MustParseAddr("127.0.0.1"), PathPrefix: rulePath, IDQuery: ruleQuery, PathScopeRef: "object-path", Methods: []string{"GET"}})
	for _, f := range configure {
		f(&cfg)
	}
	e, err := NewExecution(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, identity := e3IdentityFixture(t, target, recorder)
	value := identity.Marker.Reveal()
	defer clear(value)
	if err := e.RegisterProgramMarker(value); err != nil {
		t.Fatal(err)
	}
	return e, E3ObjectReadInput{Binding: identity.Binding, Role: e3contract.RoleOwner, AccountLabel: identity.AccountLabel,
		Spec: spec, Marker: identity.Marker, Accounts: identity.Accounts, DigestKey: identity.DigestKey, Timeout: identity.Timeout}
}

func jsonServer(t *testing.T, status int, body string, seen func(*http.Request)) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if seen != nil {
			seen(r)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(server.Close)
	return server
}

func subjectDigest(key []byte, subject string) string {
	h := hmac.New(sha256.New, key)
	_, _ = h.Write([]byte("e3-subject\x00"))
	_, _ = h.Write([]byte(subject))
	return hex.EncodeToString(h.Sum(nil))
}

func TestE3ObjectReadDigestsOwnerAndOwnerOnlyData(t *testing.T) {
	var requests atomic.Int64
	server := jsonServer(t, http.StatusOK, `{"UserId":"`+e3ObjectOwnerMarker+`","address":"`+e3ObjectOwnerOnlyMarker+`","phone":"010-0000","status":"paid"}`, func(r *http.Request) {
		requests.Add(1)
		if r.Method != "GET" || r.URL.Path != objectReadPath || r.URL.RawQuery != "" || r.Header.Get("Authorization") != "Bearer fixture-session" ||
			r.Header.Get(AttemptHeader) == "" {
			t.Error("객체 조회의 메서드·경로·세션·시도 참조가 다름")
		}
	})
	recorder := &coreRecorder{}
	e, in := e3ObjectFixture(t, server.URL, recorder)
	event, err := e.SendE3ObjectRead(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	a := event.E3Audit
	if requests.Load() != 1 || event.Program != ProgramE3ObjectRead || !event.ResponseComplete || a == nil || a.Normal != oracle.StateYes ||
		!a.DataPresent || len(a.DataDigest) != 64 || a.DataReflected || a.FunctionRef != "candidate-77" || a.ResourceType != "order" ||
		a.Role != e3contract.RoleOwner || !validE3AuditEvent(event) {
		t.Fatalf("객체 조회 결과·감사 칸: event=%+v audit=%+v", event, a)
	}
	// 소유자 칸은 신원 확인과 같은 계산이다: 신원 응답의 같은 값과 digest가 같다.
	if a.OwnerDigest != subjectDigest(in.DigestKey, e3ObjectOwnerMarker) {
		t.Fatal("소유자 칸 digest가 신원 digest 계산과 다름")
	}
	// 기록 전체를 글자로 찾는다: 어느 칸에 원문이 새도 잡는다.
	for _, row := range recorder.events {
		raw, err := json.Marshal(row)
		if err != nil || !validJournalRecordEvent(row, JournalVersionV3) || bytes.Contains(raw, []byte("fixture-session")) ||
			bytes.Contains(raw, []byte(e3ObjectOwnerOnlyMarker)) || bytes.Contains(raw, []byte(e3ObjectOwnerMarker)) {
			t.Fatalf("v3 사건에 세션·응답 값 원문이 남거나 형식이 틀림: %s", raw)
		}
	}
	// 숫자 소유자 칸도 신원 확인처럼 같은 텍스트로 digest한다(JSON 숫자 7001 = 문자열 "7001"). 숫자는 기록에 우연히 나올 수
	// 있어 이 응답들의 기록은 원문 검색을 하지 않는다.
	for _, body := range []string{`{"UserId":7001,"address":"x","phone":"y"}`, `{"UserId":"7001","address":"x","phone":"y"}`} {
		numeric := jsonServer(t, http.StatusOK, body, nil)
		en, inn := e3ObjectFixture(t, numeric.URL, &coreRecorder{})
		got, err := en.SendE3ObjectRead(t.Context(), inn)
		if err != nil || got.E3Audit == nil || got.E3Audit.OwnerDigest != subjectDigest(inn.DigestKey, "7001") {
			t.Fatalf("소유자 칸 %s의 digest가 신원 계산과 다름: %v", body, err)
		}
	}
	// 같은 소유자 전용 값은 칸 순서·다른 칸과 관계없이 같은 digest다. 값이 다르면 다르다.
	same := jsonServer(t, http.StatusOK, `{"status":"shipped","phone":"010-0000","address":"`+e3ObjectOwnerOnlyMarker+`","UserId":"`+e3ObjectOwnerMarker+`"}`, nil)
	e2, in2 := e3ObjectFixture(t, same.URL, &coreRecorder{})
	got, err := e2.SendE3ObjectRead(t.Context(), in2)
	if err != nil || got.E3Audit.DataDigest != a.DataDigest || got.E3Audit.OwnerDigest != a.OwnerDigest {
		t.Fatalf("같은 값의 digest가 다름: %v", err)
	}
	diff := jsonServer(t, http.StatusOK, `{"UserId":"`+e3ObjectOwnerMarker+`","address":"OWNERONLY_kw3v","phone":"010-0000"}`, nil)
	e3, in3 := e3ObjectFixture(t, diff.URL, &coreRecorder{})
	if got, err := e3.SendE3ObjectRead(t.Context(), in3); err != nil || got.E3Audit.DataDigest == a.DataDigest {
		t.Fatalf("다른 값이 같은 digest: %v", err)
	}
}

func TestE3ObjectReadExcludesUnusableResponses(t *testing.T) {
	cases := map[string]struct {
		status      int
		body        string
		html        bool
		normal      oracle.CheckState
		owner, data bool
		reflected   bool
	}{
		"denied":             {status: http.StatusForbidden, body: `{"UserId":7001,"address":"x","phone":"y"}`, normal: oracle.StateNo},
		"json error":         {status: http.StatusOK, body: `{"error":"denied","UserId":7001,"address":"x","phone":"y"}`, normal: oracle.StateNo},
		"html template":      {status: http.StatusOK, body: `<html>login</html>`, html: true, normal: oracle.StateUnknown},
		"missing only data":  {status: http.StatusOK, body: `{"UserId":7001,"address":"x"}`, normal: oracle.StateYes, owner: true},
		"empty only data":    {status: http.StatusOK, body: `{"UserId":7001,"address":"","phone":"y"}`, normal: oracle.StateYes, owner: true},
		"no owner field":     {status: http.StatusOK, body: `{"address":"x","phone":"y"}`, normal: oracle.StateYes, data: true},
		"id reflected":       {status: http.StatusOK, body: `{"UserId":7001,"address":"7","phone":"y"}`, normal: oracle.StateYes, owner: true, data: true, reflected: true},
		"numeric reflection": {status: http.StatusOK, body: `{"UserId":7001,"address":7,"phone":"y"}`, normal: oracle.StateYes, owner: true, data: true, reflected: true},
		"nested reflection":  {status: http.StatusOK, body: `{"UserId":7001,"address":{"order":{"id":7}},"phone":"y"}`, normal: oracle.StateYes, owner: true, data: true, reflected: true},
	}
	for name, tc := range cases {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if tc.html {
				w.Header().Set("Content-Type", "text/html")
			} else {
				w.Header().Set("Content-Type", "application/json")
			}
			w.WriteHeader(tc.status)
			_, _ = io.WriteString(w, tc.body)
		}))
		e, in := e3ObjectFixture(t, server.URL, &coreRecorder{})
		event, err := e.SendE3ObjectRead(t.Context(), in)
		server.Close()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		a := event.E3Audit
		if a.Normal != tc.normal || (a.OwnerDigest != "") != tc.owner || a.DataPresent != tc.data || a.DataReflected != tc.reflected ||
			!validE3AuditEvent(event) {
			t.Errorf("%s: normal=%s owner=%v data=%v reflected=%v", name, a.Normal, a.OwnerDigest != "", a.DataPresent, a.DataReflected)
		}
	}
}

func TestE3ObjectReadAnonymousAndScope(t *testing.T) {
	var sawAuth atomic.Bool
	server := jsonServer(t, http.StatusUnauthorized, `{}`, func(r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			sawAuth.Store(true)
		}
	})
	e, in := e3ObjectFixture(t, server.URL, &coreRecorder{})
	in.Role, in.AccountLabel = e3contract.RoleAnonymous, ""
	event, err := e.SendE3ObjectRead(t.Context(), in)
	if err != nil {
		t.Fatal(err)
	}
	a := event.E3Audit
	if sawAuth.Load() || a.Normal != oracle.StateNo || a.AccountLabel != "" || a.AccountBindingRef != "" || a.OwnerDigest != "" || !validE3AuditEvent(event) {
		t.Fatalf("세션 없음 대조: sawAuth=%v audit=%+v", sawAuth.Load(), a)
	}
	// 수직 역할·세션 없음 문맥의 라벨·규칙 밖 경로·모양 밖 객체는 보내지 않는다.
	for name, edit := range map[string]func(*E3ObjectReadInput){
		"privileged role":    func(i *E3ObjectReadInput) { i.Role, i.AccountLabel = e3contract.RolePrivileged, "owner-a" },
		"anonymous label":    func(i *E3ObjectReadInput) { i.Role, i.AccountLabel = e3contract.RoleAnonymous, "owner-a" },
		"query in path":      func(i *E3ObjectReadInput) { i.Spec.Path = objectReadPath + "?x=1" },
		"owner only overlap": func(i *E3ObjectReadInput) { i.Spec.OwnerOnlyFields = []string{"UserId"} },
	} {
		_, base := e3ObjectFixture(t, server.URL, &coreRecorder{})
		edit(&base)
		if _, err := e.SendE3ObjectRead(t.Context(), base); err != ErrConfig {
			t.Errorf("%s: %v", name, err)
		}
	}
	other := in
	other.Role, other.AccountLabel = e3contract.RoleOwner, "owner-a"
	other.Spec.ObjectID, other.Spec.Path, other.Spec.RawPath = "8", "/allowed/orders/8", "/allowed/orders/8"
	if _, err := e.SendE3ObjectRead(t.Context(), other); err != ErrDenied {
		t.Fatalf("목적 규칙 밖 객체 경로: %v", err)
	}
	// 규칙 경로로 시작하는 하위 경로·더 긴 ID도 규칙 밖이다(정확한 경로만, #1077 재상 리뷰).
	for _, tc := range []struct{ path, id string }{{objectReadPath + "/7", "7"}, {objectReadPath + "7", "77"}} {
		sub := other
		sub.Spec.Path, sub.Spec.RawPath, sub.Spec.ObjectID = tc.path, tc.path, tc.id
		if _, err := e.SendE3ObjectRead(t.Context(), sub); err != ErrDenied {
			t.Fatalf("규칙 경로의 하위 경로 %s: %v", tc.path, err)
		}
	}
}

// 인코딩 ID는 디코드 모양 규칙으로 맞추고 관찰 원문 이스케이프 경로 그대로 보낸다. 쿼리 ID는 <키>=<QueryEscape(ID)> 한 모양뿐이다.
// 배열 응답은 요청 ID와 같은 원소가 정확히 하나일 때만 그 원소로 소유 · 데이터 근거를 남긴다.
func TestE3ObjectReadEncodedQueryAndItems(t *testing.T) {
	base := e3contract.ObjectSpec{Ref: "candidate-77", ResourceType: "order", OwnerPath: "UserId", OwnerOnlyFields: []string{"address", "phone"}, DataPath: "."}
	var sawPath, sawQuery string
	var sends atomic.Int64
	server := jsonServer(t, http.StatusOK, `{"UserId":7001,"address":"1 Secret Rd","phone":"010"}`, func(r *http.Request) {
		sends.Add(1)
		sawPath, sawQuery = r.URL.EscapedPath(), r.URL.RawQuery
	})
	encoded := base
	encoded.Path, encoded.RawPath, encoded.ObjectID = "/allowed/orders/book one", "/allowed/orders/book%20one", "book one"
	e, in := e3ObjectFixtureWith(t, server.URL, &coreRecorder{}, "/allowed/orders/book one", "", encoded)
	event, err := e.SendE3ObjectRead(t.Context(), in)
	if err != nil || sawPath != "/allowed/orders/book%20one" || sawQuery != "" || event.E3Audit.OwnerDigest == "" || !validE3AuditEvent(event) {
		t.Fatalf("인코딩 ID 송신: err=%v path=%q query=%q audit=%+v", err, sawPath, sawQuery, event.E3Audit)
	}
	// 같은 객체의 다른 표기(비정준 원문)는 보내지 않는다.
	odd := encoded
	odd.RawPath = "/allowed/orders/book%2520one"
	if _, err := e.SendE3ObjectRead(t.Context(), E3ObjectReadInput{Binding: in.Binding, Role: in.Role, AccountLabel: in.AccountLabel, Spec: odd,
		Marker: in.Marker, Accounts: in.Accounts, DigestKey: in.DigestKey, Timeout: in.Timeout}); err != ErrConfig {
		t.Fatalf("겹 인코딩 원문: %v", err)
	}
	// E² 직접 입력도 디코드 경로와 RawPath가 같은 문자열로 풀린다는 사실만으로 위험 인코딩을 허용하지 않는다.
	danger := base
	danger.Path, danger.RawPath, danger.ObjectID = "/allowed/orders/a/b", "/allowed/orders/a%2fb", "a"
	if !danger.Valid() {
		t.Fatal("위험 인코딩 반례의 일반 ObjectSpec 모양이 무효")
	}
	eHazard, inHazard := e3ObjectFixtureWith(t, server.URL, &coreRecorder{}, danger.Path, "", danger)
	before := sends.Load()
	if _, err := eHazard.SendE3ObjectRead(t.Context(), inHazard); err != ErrConfig || sends.Load() != before {
		t.Fatalf("인코딩한 조각 경계를 송신함: err=%v sends=%d", err, sends.Load()-before)
	}
	query := base
	query.Path, query.RawPath, query.IDQuery, query.ObjectID = "/allowed/orders", "/allowed/orders", "id", "book one"
	e2, in2 := e3ObjectFixtureWith(t, server.URL, &coreRecorder{}, "/allowed/orders", "id", query)
	event, err = e2.SendE3ObjectRead(t.Context(), in2)
	if err != nil || sawPath != "/allowed/orders" || sawQuery != "id=book+one" || event.E3Audit.DataDigest == "" || !validE3AuditEvent(event) {
		t.Fatalf("쿼리 ID 송신: err=%v path=%q query=%q", err, sawPath, sawQuery)
	}
	// 같은 경로라도 목적 규칙의 쿼리 키가 다르면 E²가 입력을 거부하고 보내지 않는다.
	otherKey := in2
	otherKey.Spec.IDQuery = "other"
	if !otherKey.Spec.Valid() {
		t.Fatal("다른 쿼리 키 반례의 일반 ObjectSpec 모양이 무효")
	}
	before = sends.Load()
	if _, err := e2.SendE3ObjectRead(t.Context(), otherKey); err != ErrDenied || sends.Load() != before {
		t.Fatalf("다른 쿼리 키 목적 규칙으로 송신함: err=%v sends=%d", err, sends.Load()-before)
	}
	items := base
	items.Path, items.RawPath, items.ObjectID, items.ItemPath, items.ItemIDField = objectReadPath, objectReadPath, "7", "items", "id"
	for body, want := range map[string]bool{
		`{"items":[{"id":"8","UserId":9,"address":"b","phone":"2"},{"id":7,"UserId":7001,"address":"a","phone":"1"}]}`:   true,
		`{"items":[{"id":7,"UserId":7001,"address":"a","phone":"1"},{"id":"7","UserId":9,"address":"b","phone":"2"}]}`:   false, // 숫자·문자열 같은 ID 두 개
		`{"items":[{"id":"7","UserId":7001,"address":"a","phone":"1"},{"id":"7","UserId":9,"address":"b","phone":"2"}]}`: false, // 같은 ID 두 개
		`{"items":[{"id":"8","UserId":7001,"address":"a","phone":"1"}]}`:                                                 false, // 요청 객체 없음
		`{"items":{"id":"7","UserId":7001,"address":"a","phone":"1"}}`:                                                   false, // 배열 아님
		`{"items":[{"id":"7","UserId":[7001,9],"address":"a","phone":"1"}]}`:                                             false, // 소유자 여럿
		`{"items":[{"id":"7","error":"denied","UserId":7001,"address":"a","phone":"1"}]}`:                                false, // 고른 원소의 오류 봉투
	} {
		srv := jsonServer(t, http.StatusOK, body, nil)
		e3, in3 := e3ObjectFixtureWith(t, srv.URL, &coreRecorder{}, objectReadPath, "", items)
		ev, err := e3.SendE3ObjectRead(t.Context(), in3)
		if err != nil {
			t.Fatal(err)
		}
		got := ev.E3Audit.OwnerDigest != "" && ev.E3Audit.DataPresent
		if got != want || !validE3AuditEvent(ev) {
			t.Errorf("배열 응답 %s: owner+data=%v want %v", body, got, want)
		}
		if want && ev.E3Audit.OwnerDigest != subjectDigest(in3.DigestKey, "7001") {
			t.Errorf("배열 응답 소유자 digest가 고른 원소 기준이 아님: %s", body)
		}
	}
}

// 객체 조회 규칙 모양: 경로 ID는 디코드한 정확 경로(공백 허용, % · 쿼리 · 점 조각 금지), 쿼리 ID는 고정 경로 + 키.
func TestE3ObjectRulePaths(t *testing.T) {
	for path, want := range map[string]bool{"/allowed/orders/7": true, "/allowed/orders/book one": true, "/allowed/orders/책": true,
		"/allowed/orders/a%20b": false, "/allowed/orders/ x": false, "/allowed/orders/x ": false, "/allowed/../x": false, "/allowed/orders/{id}": false,
		"/allowed/orders/a?b": false, "/allowed/orders/a\\b": false} {
		if got := validE3ObjectPath(path); got != want {
			t.Errorf("validE3ObjectPath(%q)=%v want %v", path, got, want)
		}
	}
}
