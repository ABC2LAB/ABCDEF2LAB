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

func e3ObjectFixture(t *testing.T, target string, recorder Recorder) (*Execution, E3ObjectReadInput) {
	t.Helper()
	cfg := coreConfig(t, target, recorder, 3)
	cfg.AuditVersion = JournalVersionV3
	cfg.E3Verifier = e3IdentityVerifier{}
	cfg.E3ConfirmationRequests = 3
	cfg.Rules = append(cfg.Rules, Rule{Ref: "object-rule", Purpose: PurposeE3ObjectRead, Origin: target,
		ConnectIP: netip.MustParseAddr("127.0.0.1"), PathPrefix: objectReadPath, PathScopeRef: "object-path", Methods: []string{"GET"}})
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
		Spec: e3contract.ObjectSpec{Ref: "candidate-77", ResourceType: "order", Path: objectReadPath, ObjectID: "7", OwnerPath: "UserId",
			OwnerOnlyFields: []string{"address", "phone"}, DataPath: "."},
		Marker: identity.Marker, Accounts: identity.Accounts, DigestKey: identity.DigestKey, Timeout: identity.Timeout}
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
	server := jsonServer(t, http.StatusOK, `{"UserId":7001,"address":"1 Secret Rd","phone":"010-0000","status":"paid"}`, func(r *http.Request) {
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
	// 소유자 칸(숫자)은 신원 확인과 같은 계산이다: 신원 응답의 같은 값과 digest가 같다.
	if a.OwnerDigest != subjectDigest(in.DigestKey, "7001") {
		t.Fatal("소유자 칸 digest가 신원 digest 계산과 다름")
	}
	for _, row := range recorder.events {
		raw, err := json.Marshal(row)
		if err != nil || !validJournalRecordEvent(row, JournalVersionV3) || bytes.Contains(raw, []byte("fixture-session")) ||
			bytes.Contains(raw, []byte("Secret Rd")) || bytes.Contains(raw, []byte("7001")) {
			t.Fatalf("v3 사건에 세션·응답 값 원문이 남거나 형식이 틀림: %s", raw)
		}
	}
	// 같은 소유자 전용 값은 칸 순서·다른 칸과 관계없이 같은 digest다. 값이 다르면 다르다.
	same := jsonServer(t, http.StatusOK, `{"status":"shipped","phone":"010-0000","address":"1 Secret Rd","UserId":"7001"}`, nil)
	e2, in2 := e3ObjectFixture(t, same.URL, &coreRecorder{})
	got, err := e2.SendE3ObjectRead(t.Context(), in2)
	if err != nil || got.E3Audit.DataDigest != a.DataDigest || got.E3Audit.OwnerDigest != a.OwnerDigest {
		t.Fatalf("같은 값의 digest가 다름: %v", err)
	}
	diff := jsonServer(t, http.StatusOK, `{"UserId":7001,"address":"2 Other Rd","phone":"010-0000"}`, nil)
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
	other.Spec.ObjectID, other.Spec.Path = "8", "/allowed/orders/8"
	if _, err := e.SendE3ObjectRead(t.Context(), other); err != ErrDenied {
		t.Fatalf("목적 규칙 밖 객체 경로: %v", err)
	}
	// 규칙 경로로 시작하는 하위 경로·더 긴 ID도 규칙 밖이다(정확한 경로만, #1077 재상 리뷰).
	for _, tc := range []struct{ path, id string }{{objectReadPath + "/7", "7"}, {objectReadPath + "7", "77"}} {
		sub := other
		sub.Spec.Path, sub.Spec.ObjectID = tc.path, tc.id
		if _, err := e.SendE3ObjectRead(t.Context(), sub); err != ErrDenied {
			t.Fatalf("규칙 경로의 하위 경로 %s: %v", tc.path, err)
		}
	}
}
