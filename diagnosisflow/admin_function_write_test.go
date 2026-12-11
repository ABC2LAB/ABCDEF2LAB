package diagnosisflow

import (
	"errors"
	"reflect"
	"testing"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/loginattempt"
)

// 관리·권한 기능 경로의 쓰기는 되돌릴 수 있는 쓰기 승인이 있어도 어느 계정으로도 보내지 않는다(docs/contracts/session-origin-writes.md).
// 같은 경로 읽기, 단어 전체가 맞지 않는 경로, 등록 계정 로그인은 막지 않는다. 풀린 경로 조각도 본다.
func TestBeforeRefusesAdminFunctionWrites(t *testing.T) {
	c := diagnosingFlow(t)
	view := func(method, path string, login bool) e2proxy.RequestView {
		v := e2proxy.RequestView{Method: method, URL: "https://owned.test" + path, RegisteredLogin: login}
		if method != "GET" && method != "HEAD" {
			v.BodyPresent, v.BodyBytes = true, 2
		}
		return v
	}
	for _, tc := range []struct {
		view    e2proxy.RequestView
		refused bool
	}{
		{view("POST", "/read/admin/users", false), true},
		{view("POST", "/read/users/7/role", false), true},
		{view("POST", "/read/userRoles", false), true},
		{view("POST", "/read/users/7/grant-permission", false), true},
		{view("POST", "/read/super-user/add", false), true},
		{view("POST", "/read/%61dmin/users", false), true},
		// 적힌 표기는 "3"·"cadmin"으로 나뉘어 admin을 놓친다. 대상이 처리하는 풀린 경로(/read/<admin)로도 본다.
		{view("POST", "/read/%3Cadmin", false), true},
		{view("POST", "/read/users/7/impersonate", false), true},
		{view("POST", "/read/admin/login", false), true},
		{view("post", "/read/admin/users", false), true},
		{view("POST", "/read/admin/login", true), false},
		{view("POST", "/read/admin/login/", true), false},
		{view("POST", "/read/admin/log%69n", true), false},
		{view("POST", "/read/admin/auth", true), false},
		{view("POST", "/read/admin/sign-in", true), false},
		{view("POST", "/read/admin/login.php", true), false},
		{view("POST", "/read/admin/login.PHP", true), false},
		{view("POST", "/read/admin/sign-in.aspx", true), false},
		{view("POST", "/read/admin/users/promote", true), true},
		{view("POST", "/read/admin/login/roles", true), true},
		{view("POST", "/read/admin/login-roles", true), true},
		{view("POST", "/read/admin/sign-in-roles", true), true},
		{view("POST", "/read/admin/log-in-admin", true), true},
		{view("POST", "/read/admin/login-roles.php", true), true},
		{view("POST", "/read/admin/session.grant", true), true},
		{view("POST", "/read/admin/promote-login", true), true},
		{view("GET", "/read/admin/users", false), false},
		{view("HEAD", "/read/roles", false), false},
		{view("POST", "/read/administrative-notes", false), false},
		{view("POST", "/read/items/7", false), false},
	} {
		err := c.Before(t.Context(), tc.view)
		if !tc.refused {
			if err != nil {
				t.Errorf("%s %s(login=%v): 막힘 %v", tc.view.Method, tc.view.URL, tc.view.RegisteredLogin, err)
			}
			continue
		}
		if !errors.Is(err, ErrDenied) || e2proxy.DenialOf(err) != e2proxy.DenialWriteAdminFunction {
			t.Errorf("%s %s: err=%v 세부 사유 %q", tc.view.Method, tc.view.URL, err, e2proxy.DenialOf(err))
		}
	}
}

// 로그인 분류기는 본문만 보므로 등록 아이디·비밀번호를 관리 기능 본문에 섞어도 송신을 허용하지 않는다.
func TestRegisteredLoginBodyCannotBypassAdminFunctionWrite(t *testing.T) {
	c := diagnosingFlow(t)
	accounts := []loginattempt.Account{{Label: "tester-a", Username: "alice", Password: "pass-a-1234"}}
	for _, body := range []string{
		`{"username":"alice","password":"pass-a-1234","role":"admin"}`,
		`{"user":"alice","password":"pass-a-1234","new_role":"admin","target_user":"bob"}`,
	} {
		candidate, ok := loginattempt.Classify("POST", "application/json", []byte(body), accounts, nil)
		if !ok || !candidate.Pair {
			t.Fatal("재현 본문을 등록 계정 로그인으로 분류하지 않음")
		}
		view := e2proxy.RequestView{Method: "POST", URL: "https://owned.test/read/admin/users/promote", BodyPresent: true,
			BodyBytes: len(body), RegisteredLogin: candidate.Pair}
		if denial := e2proxy.DenialOf(c.Before(t.Context(), view)); denial != e2proxy.DenialWriteAdminFunction {
			t.Fatalf("관리 기능 쓰기가 등록 자격 본문으로 우회됨: %q", denial)
		}
	}
}

// 운영자가 비변경을 확인한 끝점(attested_read)은 관리 기능 경로라도 쓰기 메서드 요청을 막지 않는다(관리자 검색 POST 등).
func TestBeforeAdminFunctionWriteKeepsAttestedRead(t *testing.T) {
	c, _ := flowFixture(t, Manual)
	c.mu.Lock()
	c.record.Snapshot.Stage = "diagnosing"
	e := c.addLocked("POST", "/read/admin/search", "form", "html_form", "/read")
	if e == nil {
		c.mu.Unlock()
		t.Fatal("fixture endpoint")
	}
	e.Selected, e.InScope, e.Change = true, true, "attested_read"
	c.mu.Unlock()
	v := e2proxy.RequestView{Method: "POST", URL: "https://owned.test/read/admin/search", BodyPresent: true, BodyBytes: 2}
	if err := c.Before(t.Context(), v); err != nil {
		t.Fatalf("확인한 읽기 관리 검색이 막힘: %v", err)
	}
	e.Change = "possible"
	if err := c.Before(t.Context(), v); e2proxy.DenialOf(err) != e2proxy.DenialWriteAdminFunction {
		t.Fatalf("부작용 가능 관리 끝점: %v(%q)", err, e2proxy.DenialOf(err))
	}
}

// 쓰기 승인이 없으면 관리 기능 경로도 지금처럼 write_not_approved로 남는다(더 일반적인 사유가 먼저다).
func TestBeforeAdminFunctionWriteAfterWriteApproval(t *testing.T) {
	c := diagnosingFlow(t)
	c.mu.Lock()
	c.binding.ReversibleWrites = false
	c.mu.Unlock()
	err := c.Before(t.Context(), e2proxy.RequestView{Method: "POST", URL: "https://owned.test/read/admin/users", BodyPresent: true, BodyBytes: 2})
	if e2proxy.DenialOf(err) != e2proxy.DenialWriteNotApproved {
		t.Fatalf("쓰기 승인 없음: %v(%q)", err, e2proxy.DenialOf(err))
	}
}

// 관리 단어는 확정 단계 학습 로그인이 같이 쓰는 위험 요청 검사(RiskyRequest)에 들어가지 않는다. 관리자 로그인 경로를 막지 않게.
func TestRiskyRequestExcludesAdminFunctionWords(t *testing.T) {
	for _, path := range []string{"/admin/login", "/api/roles", "/admin/users"} {
		if RiskyRequest("POST", path) {
			t.Errorf("RiskyRequest(POST %s) = true", path)
		}
	}
}

// 관리 기능 단어 목록은 계약(docs/contracts/session-origin-writes.md §3)에 적힌 그대로다. 단어마다 쓰기 경로 조각 하나로 막히고,
// 같은 경로를 읽기 메서드로 부르면 막히지 않는다. 메서드는 호출하는 쪽(Before)이 대문자로 바꿔 넘긴다.
func TestAdminFunctionWordsMatchContract(t *testing.T) {
	want := []string{"admin", "admins", "administrator", "administrators", "administration", "superuser", "superusers",
		"role", "roles", "permission", "permissions", "privilege", "privileges", "grant", "grants", "revoke", "promote", "demote",
		"impersonate", "impersonation"}
	if !reflect.DeepEqual(adminFunctionWords, want) {
		t.Fatalf("관리 기능 단어 목록이 계약과 다름: %v", adminFunctionWords)
	}
	for _, word := range want {
		if !adminFunctionWrite("POST", "/api/"+word+"/7") || !adminFunctionWrite("PATCH", "/api/x", "/api/"+word) {
			t.Errorf("%s 쓰기를 관리 기능으로 보지 않음", word)
		}
		for _, method := range []string{"GET", "HEAD", "OPTIONS"} {
			if adminFunctionWrite(method, "/api/"+word+"/7") {
				t.Errorf("%s %s 읽기를 관리 기능 쓰기로 봄", method, word)
			}
		}
	}
}
