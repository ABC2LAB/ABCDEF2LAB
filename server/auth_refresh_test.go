package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 갱신 쿠키(#29 C안) 시험. 앞쪽은 DB 없이 키 분리·출처 검사·쿠키 속성을, 뒤쪽(…DB)은 실제 DB로 로그인 → 갱신 → 비밀번호
// 변경 · 로그아웃 뒤 거절까지 본다.

const refreshTestHash = "synthetic-refresh-hash"

func refreshTestServer() *Server {
	return &Server{jwtKey: []byte(strings.Repeat("s", 32))}
}

func TestRefreshTokenKeySeparated(t *testing.T) {
	s := refreshTestServer()
	refresh, err := signRefreshJWT(s.refreshSigningKey(refreshTestHash))
	if err != nil {
		t.Fatal(err)
	}
	access, err := signJWT(s.signingKey(refreshTestHash))
	if err != nil {
		t.Fatal(err)
	}
	if !verifyRefreshJWT(refresh, s.refreshSigningKey(refreshTestHash)) {
		t.Fatal("갱신 토큰을 갱신 키로 확인하지 못함")
	}
	// 원본 검증기는 Subject 를 보지 않는다. 갱신 토큰을 Bearer 로 넣어도 접근 키로는 통과하면 안 된다.
	if verifyJWT(refresh, s.signingKey(refreshTestHash)) {
		t.Fatal("갱신 토큰이 접근 토큰 검증을 통과함")
	}
	if verifyRefreshJWT(access, s.refreshSigningKey(refreshTestHash)) {
		t.Fatal("접근 토큰이 갱신 토큰 검증을 통과함")
	}
	if verifyRefreshJWT(refresh, s.refreshSigningKey("changed-hash")) {
		t.Fatal("비밀번호 해시가 바뀌었는데 갱신 토큰이 통과함")
	}
}

func TestRefreshRejectsOtherOrigins(t *testing.T) {
	s := refreshTestServer()
	for _, path := range []string{"/api/auth/refresh", "/api/auth/logout"} {
		for _, site := range []string{"cross-site", "same-site", "none"} {
			req := httptest.NewRequest(http.MethodPost, path, nil)
			req.Header.Set("Sec-Fetch-Site", site)
			rec := httptest.NewRecorder()
			if path == "/api/auth/refresh" {
				s.authRefresh(rec, req)
			} else {
				s.authLogout(rec, req)
			}
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s Sec-Fetch-Site=%s → %d, 기대 403", path, site, rec.Code)
			}
			if len(rec.Result().Cookies()) != 0 {
				t.Fatalf("%s Sec-Fetch-Site=%s 가 쿠키를 건드림", path, site)
			}
		}
	}
}

func TestRefreshWithoutCookieOrPassword(t *testing.T) {
	s := refreshTestServer()
	req := httptest.NewRequest(http.MethodPost, "/api/auth/refresh", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	s.authRefresh(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("쿠키 없는 갱신 → %d, 기대 401", rec.Code)
	}
	// DB 가 없으면 비밀번호 해시가 비어 있다. 해시 없이 서명한 갱신 토큰도 받지 않고 쿠키를 지운다.
	tok, err := signRefreshJWT(s.refreshSigningKey(""))
	if err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodPost, "/api/auth/refresh", nil)
	req.AddCookie(&http.Cookie{Name: refreshCookieName, Value: tok})
	rec = httptest.NewRecorder()
	s.authRefresh(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("비밀번호 없는 설치의 갱신 → %d, 기대 401", rec.Code)
	}
	expectRefreshCookieCleared(t, rec.Result())
}

func TestLogoutClearsRefreshCookie(t *testing.T) {
	s := refreshTestServer()
	req := httptest.NewRequest(http.MethodPost, "/api/auth/logout", nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("X-Forwarded-Proto", "https")
	rec := httptest.NewRecorder()
	s.authLogout(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("로그아웃 → %d, 기대 204", rec.Code)
	}
	c := expectRefreshCookieCleared(t, rec.Result())
	if !c.Secure {
		t.Fatal("HTTPS 프록시 뒤인데 Secure 가 없음")
	}
}

func TestManagementSessionPath(t *testing.T) {
	for _, p := range []string{"/api/auth/status", "/api/auth/login", "/api/auth/refresh", "/api/auth/logout"} {
		if !managementSessionPath(p) {
			t.Fatalf("%s 가 로그인 경로가 아님", p)
		}
	}
	for _, p := range []string{"/api/auth/init", "/api/auth/change-password", "/api/auth/refresh/x", "/api/tasks"} {
		if managementSessionPath(p) {
			t.Fatalf("%s 가 로그인 경로로 열림", p)
		}
	}
}

// refreshCookieOf 는 응답의 갱신 쿠키 하나를 꺼내고 공통 속성(HttpOnly · SameSite=Strict · 갱신 경로 한정)을 확인한다.
func refreshCookieOf(t *testing.T, res *http.Response) *http.Cookie {
	t.Helper()
	var found *http.Cookie
	for _, c := range res.Cookies() {
		if c.Name == "artex_token" {
			t.Fatal("원본 extractToken 이 읽는 artex_token 쿠키를 심음")
		}
		if c.Name == refreshCookieName {
			if found != nil {
				t.Fatal("갱신 쿠키가 둘")
			}
			found = c
		}
	}
	if found == nil {
		t.Fatal("갱신 쿠키 없음")
	}
	if !found.HttpOnly || found.SameSite != http.SameSiteStrictMode || found.Path != refreshCookiePath {
		t.Fatalf("갱신 쿠키 속성 = HttpOnly %v SameSite %v Path %q", found.HttpOnly, found.SameSite, found.Path)
	}
	return found
}

func expectRefreshCookieCleared(t *testing.T, res *http.Response) *http.Cookie {
	t.Helper()
	c := refreshCookieOf(t, res)
	if c.Value != "" || c.MaxAge >= 0 {
		t.Fatalf("갱신 쿠키를 지우지 않음: 값 길이 %d MaxAge %d", len(c.Value), c.MaxAge)
	}
	return c
}

// doWithCookie 는 rig.do 와 같되 갱신 쿠키를 싣고 응답 전체를 돌려준다.
func (r *authTestRig) doWithCookie(method, path, token string, cookie *http.Cookie, body map[string]any) (*http.Response, map[string]any) {
	r.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if cookie != nil {
		req.AddCookie(&http.Cookie{Name: cookie.Name, Value: cookie.Value})
	}
	rec := httptest.NewRecorder()
	r.h.ServeHTTP(rec, req)
	out := map[string]any{}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Result(), out
}

func TestAuthRefreshCookieDB(t *testing.T) {
	rig := newAuthTestRig(t)
	const password = "synthetic-refresh-password"
	t.Setenv(adminPasswordEnv, password)
	rig.s.bootstrapAuth()

	res, body := rig.doWithCookie(http.MethodPost, "/api/auth/login", "", nil, map[string]any{"username": "ABC2LAB", "password": password})
	rig.expect(200, res.StatusCode, body, "")
	cookie := refreshCookieOf(t, res)
	if cookie.Value == "" || cookie.MaxAge <= 0 || cookie.Secure {
		t.Fatalf("로그인 갱신 쿠키: 값 길이 %d MaxAge %d Secure %v(평문 루프백은 Secure 없음)", len(cookie.Value), cookie.MaxAge, cookie.Secure)
	}

	// 새로고침: 쿠키로 새 접근 토큰을 받고 그 토큰으로 API 를 부른다.
	res, body = rig.doWithCookie(http.MethodPost, "/api/auth/refresh", "", cookie, nil)
	rig.expect(200, res.StatusCode, body, "")
	if res.Header.Get("Cache-Control") != "no-store" {
		t.Fatal("갱신 응답이 캐시될 수 있음")
	}
	access, _ := body["token"].(string)
	code, pingBody := rig.do(http.MethodGet, "/api/ping", access, nil)
	rig.expect(200, code, pingBody, "")

	// 갱신 토큰을 Bearer 로 넣어도 API 는 받지 않는다.
	code, pingBody = rig.do(http.MethodGet, "/api/ping", cookie.Value, nil)
	rig.expect(401, code, pingBody, authErrTokenInvalid)

	// 쿠키 없는 갱신은 거절한다(다른 출처는 TestRefreshRejectsOtherOrigins).
	res, body = rig.doWithCookie(http.MethodPost, "/api/auth/refresh", "", nil, nil)
	rig.expect(401, res.StatusCode, body, authErrUnauthorized)

	// 비밀번호를 바꾸면 앞 갱신 쿠키는 무효, 변경 응답이 새 쿠키를 심는다.
	res, body = rig.doWithCookie(http.MethodPost, "/api/auth/change-password", access, nil, map[string]any{"old_password": password, "new_password": "synthetic-refresh-changed"})
	rig.expect(200, res.StatusCode, body, "")
	changed := refreshCookieOf(t, res)
	res, body = rig.doWithCookie(http.MethodPost, "/api/auth/refresh", "", cookie, nil)
	rig.expect(401, res.StatusCode, body, authErrTokenInvalid)
	expectRefreshCookieCleared(t, res)
	res, body = rig.doWithCookie(http.MethodPost, "/api/auth/refresh", "", changed, nil)
	rig.expect(200, res.StatusCode, body, "")

	// 로그아웃은 쿠키를 지운다.
	res, _ = rig.doWithCookie(http.MethodPost, "/api/auth/logout", "", changed, nil)
	if res.StatusCode != http.StatusNoContent {
		t.Fatalf("로그아웃 → %d, 기대 204", res.StatusCode)
	}
	expectRefreshCookieCleared(t, res)
}
