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

// 같은 경로라도 질의 값이 고르는 자원이 공개·보호로 다를 수 있다(#1109 동찬 리뷰 P2). 새 경로가 없으면 남은 몫으로 같은 경로의
// 다른 정확한 URL에 대조 요청을 보낸다. 경계가 막아 보내지 못한 대조 요청 뒤에도 다음 URL로 이어 간다.
func TestContrastProbeTriesOtherQueryOnSamePath(t *testing.T) {
	run := func(t *testing.T, blockFirst bool) ([]string, Row) {
		tr, rec := newTracker(t, false)
		login := formLogin("user2", "bravo-pass-2")
		p := tr.Prepare(login, true)
		tr.Complete(p, "1", login, redirect("/home", "Set-Cookie", "sid=user-session-0004"))
		for _, u := range []string{"/orders?id=public", "/orders?id=private"} {
			tr.Observe(get(u, "Cookie", "sid=user-session-0004"), html(200, "<p>order</p>"))
		}
		var sent []string
		for {
			probe, ok := tr.NextProbe()
			if !ok {
				break
			}
			sent = append(sent, probe.URLKey())
			switch {
			case blockFirst && len(sent) == 1:
				tr.ProbeDone(probe, nil)
			case probe.RawQuery == "id=private":
				tr.ProbeDone(probe, &Response{Status: 401, Header: http.Header{}})
			default:
				tr.ProbeDone(probe, &Response{Status: 200, Header: http.Header{}})
			}
		}
		return sent, rec.last("exploration-1")
	}
	sent, r := run(t, false)
	if strings.Join(sent, ",") != "/orders?id=public,/orders?id=private" || r.Outcome != OutcomeSucceeded || r.ContrastProbes != 2 {
		t.Fatalf("같은 경로 보호 URL 대조: %v %+v", sent, r)
	}
	sent, r = run(t, true)
	if strings.Join(sent, ",") != "/orders?id=public,/orders?id=private" || r.Outcome != OutcomeSucceeded {
		t.Fatalf("막힌 대조 요청 뒤 다음 URL: %v %+v", sent, r)
	}
}

// 예약한 대조 요청을 보내기 전에 그 URL의 세션 없는 응답이 먼저 관찰되면(대조가 안 섬) 그 예약은 건너뛰고, 기다리느라 미뤘던
// 같은 경로의 다른 URL을 대조한다(#1109 동찬 리뷰 반례).
func TestContrastProbeAfterSkippedReservation(t *testing.T) {
	tr, rec := newTracker(t, false)
	login := formLogin("user2", "bravo-pass-2")
	p := tr.Prepare(login, true)
	tr.Complete(p, "1", login, redirect("/home", "Set-Cookie", "sid=user-session-0004"))
	for _, u := range []string{"/orders?id=public", "/orders?id=private"} {
		tr.Observe(get(u, "Cookie", "sid=user-session-0004"), html(200, "<p>order</p>"))
	}
	tr.Observe(get("/orders?id=public"), html(200, "<p>order</p>"))
	probe, ok := tr.NextProbe()
	if !ok || probe.URLKey() != "/orders?id=private" {
		t.Fatalf("private URL never probed after public observation: %v ok=%v", probe.URLKey(), ok)
	}
	tr.ProbeDone(probe, &Response{Status: 401, Header: http.Header{}})
	if r := rec.last("exploration-1"); r.Outcome != OutcomeSucceeded {
		t.Fatalf("contrast not established: %+v", r)
	}
}
