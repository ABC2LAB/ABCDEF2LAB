package loginattempt

import (
	"net/http"
	"strings"
	"testing"
)

// crAPI 모양(12/3 최종 체인): JSON 토큰 로그인 뒤 같은 URL이 세션으로 200(로그인 화면 아님), 세션 없이 404면 대조가 선다.
// 세션 응답이 로그인 화면이면 404든 401이든 대조로 인정하지 않는다.
func TestNotFoundWithoutSessionContrast(t *testing.T) {
	jsonResp := func(status int, s string) Response {
		return Response{Status: status, Header: hdr("Content-Type", "application/json"), Body: []byte(s)}
	}
	tok := "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyMiJ9.c2lnbmF0dXJlLXZhbHVl"
	login := func(tr *Tracker) {
		l := Request{Method: "POST", Path: "/identity/api/auth/login", ContentType: "application/json", Body: []byte(`{"email":"user2","password":"bravo-pass-2"}`), Header: http.Header{}}
		p := tr.Prepare(l, true)
		tr.Complete(p, "1", l, jsonResp(200, `{"token":"`+tok+`","type":"Bearer"}`))
	}
	const dash = "/identity/api/v2/user/dashboard?email=user2"
	// 대조 요청(probe)이 404를 받는다.
	tr, rec := newTracker(t, false)
	login(tr)
	tr.Observe(get(dash, "Authorization", "Bearer "+tok), jsonResp(200, `{"id":2}`))
	p, ok := tr.NextProbe()
	if !ok || p.URLKey() != dash {
		t.Fatalf("대조 요청: %+v %v", p, ok)
	}
	tr.ProbeDone(p, &Response{Status: 404, Header: http.Header{}})
	if r := rec.last("exploration-1"); r.Outcome != OutcomeSucceeded || r.Followup != FollowupContrast || r.ContrastSource != ContrastProbe {
		t.Fatalf("세션 200·세션 없음 404: %+v", r)
	}
	// 모델이 세션 없이 받은 404도 같은 URL이면 관찰 대조다(순서 무관).
	tr, rec = newTracker(t, false)
	tr.Observe(get(dash), Response{Status: 404, Header: http.Header{}})
	login(tr)
	tr.Observe(get(dash, "Authorization", "Bearer "+tok), jsonResp(200, `{"id":2}`))
	if r := rec.last("exploration-1"); r.Outcome != OutcomeSucceeded || r.ContrastSource != ContrastObserved {
		t.Fatalf("관찰 404 대조: %+v", r)
	}
	// 세션 응답도 404면 대조가 아니다(그 자원이 없을 뿐).
	tr, rec = newTracker(t, false)
	tr.Observe(get(dash), Response{Status: 404, Header: http.Header{}})
	login(tr)
	tr.Observe(get(dash, "Authorization", "Bearer "+tok), jsonResp(404, `{}`))
	if r := rec.last("exploration-1"); r.Outcome == OutcomeSucceeded {
		t.Fatalf("세션 404를 열림으로 셈: %+v", r)
	}
	// 세션 응답이 200이 아닌 열림(204·다른 경로 302)이면 세션 없는 404는 대조가 아니다(막힘만 대조).
	for _, sessionResp := range []Response{{Status: 204, Header: http.Header{}}, redirect("/home")} {
		tr, rec = newTracker(t, false)
		tr.Observe(get(dash), Response{Status: 404, Header: http.Header{}})
		login(tr)
		tr.Observe(get(dash, "Authorization", "Bearer "+tok), sessionResp)
		if r := rec.last("exploration-1"); r.Outcome == OutcomeSucceeded {
			t.Fatalf("세션 %d·세션 없음 404를 대조로 셈: %+v", sessionResp.Status, r)
		}
	}
	// 세션 응답이 로그인 화면이면 세션 없는 404·401 어느 쪽도 대조가 아니다.
	for _, anon := range []int{404, 401} {
		tr, rec = newTracker(t, false)
		tr.Observe(get("/account"), Response{Status: anon, Header: http.Header{}})
		login(tr)
		tr.Observe(get("/account", "Authorization", "Bearer "+tok), html(200, loginPage))
		if r := rec.last("exploration-1"); r.Outcome == OutcomeSucceeded {
			t.Fatalf("로그인 화면 세션 응답·세션 없음 %d을 대조로 셈: %+v", anon, r)
		}
	}
}

// 한 경로로 판정이 안 나면(세션 없이도 열리는 공개 화면) 그 세션이 연 다른 경로로 대조를 이어 간다. 질의 값만 다른 같은
// 경로에는 대조 요청을 다시 쓰지 않는다(12/3 최종 체인 crAPI: 대조 3번이 모두 dashboard?… 한 경로).
func TestContrastProbeMovesToOtherPath(t *testing.T) {
	tr, rec := newTracker(t, false)
	login := formLogin("user2", "bravo-pass-2")
	p := tr.Prepare(login, true)
	tr.Complete(p, "1", login, redirect("/home", "Set-Cookie", "sid=user-session-0004"))
	for _, u := range []string{"/news?id=1", "/news?id=2", "/news?id=3", "/orders"} {
		tr.Observe(get(u, "Cookie", "sid=user-session-0004"), html(200, "<p>page</p>"))
	}
	var sent []string
	for {
		probe, ok := tr.NextProbe()
		if !ok {
			break
		}
		sent = append(sent, probe.URLKey())
		status := 200
		if probe.Path == "/orders" {
			status = 401
		}
		tr.ProbeDone(probe, &Response{Status: status, Header: http.Header{}})
	}
	if strings.Join(sent, ",") != "/news?id=1,/orders" {
		t.Fatalf("대조 요청 순서: %v", sent)
	}
	if r := rec.last("exploration-1"); r.Outcome != OutcomeSucceeded || r.ContrastProbes != 2 || r.ContrastSource != ContrastProbe {
		t.Fatalf("다른 경로 대조: %+v", r)
	}
}
