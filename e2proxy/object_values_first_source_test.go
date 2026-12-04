package e2proxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 사용자 결정 2026-12-04(a28e4905 NodeGoat 짝 0): 모델이 로그인 전 세션 없이 /allocations/2를 넣어 보고(302) 그 뒤 A 메뉴 링크에
// 2가 나왔는데, 세션 없는 요청 URL이 처음 출처로 굳어 A 값이 못 됐다. 요청 URL에서만 본 값은 처음 출처를 정하지 않고 응답에
// 처음 나온 곳을 출처로 정한다. 세션 없는 요청이 2xx를 받았으면 공개 자원이라 지금처럼 근거 아님이다. B가 먼저 URL에 쓴 값,
// 계정이 자기 URL에 먼저 실은 값(자기 링크·두 계정이 같이 여는 메뉴)은 지금처럼 빠진다.
func TestURLValueAccountRefsDeferFirstSourceUntilResponse(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		switch {
		case user == "" && r.URL.Path == "/allowed/public/7":
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "<html>public</html>")
		case user == "":
			// NodeGoat 모양: 세션 없는 요청은 로그인 화면으로 보냄
			w.Header().Set("Location", "/allowed/login")
			w.WriteHeader(http.StatusFound)
		case r.URL.Path == "/allowed/inbox":
			// 계정마다 같은 메뉴가 붙는 다른 페이지(메뉴 낱말 contributions)
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, `<html><a href="/allowed/contributions">Contributions</a></html>`)
		case r.URL.Path == "/allowed/dashboard":
			id := map[string]string{"synthetic-a": "2", "synthetic-b": "3"}[user]
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, `<html><a href="/allowed/dashboard">Home</a><a href="/allowed/allocations/`+id+`">Allocations</a>`+
				`<a href="/allowed/public/7">Public</a><a href="/allowed/contributions">Contributions</a><a href="/allowed/memos/`+map[string]string{"synthetic-a": "4", "synthetic-b": "5"}[user]+`">Memos</a></html>`)
		default:
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "<html>ok</html>")
		}
	}))
	defer target.Close()
	refA, refB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	cfg := coreConfig(t, target.URL, &coreRecorder{}, 60)
	cfg.HeaderMode = HeaderTestAccountPassthrough
	cfg.ResolveSentAccount = func(header http.Header) string {
		return map[string]string{"Bearer synthetic-a": refA, "Bearer synthetic-b": refB}[header.Get("Authorization")]
	}
	_, call := coreOpen(t, cfg)
	send := func(path, account string) string {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, target.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if account != "" {
			req.Header.Set("Authorization", "Bearer "+account)
		}
		resp, r, err := call.Do(context.Background(), req)
		if err != nil || r.Reason != Complete {
			t.Fatalf("GET %s: %v %+v", path, err, r)
		}
		resp.Body.Close()
		observations := call.Result().Observations
		return strings.Join(observations[len(observations)-1].URLValueAccountRefs, ",")
	}
	// 로그인 전 세션 없는 탐색: 302(근거를 정하지 않음), 공개 페이지 200(근거 아님으로 정함).
	for _, path := range []string{"/allowed/allocations/1", "/allowed/allocations/2", "/allowed/allocations/3", "/allowed/allocations/4", "/allowed/dashboard", "/allowed/contributions"} {
		send(path, "")
	}
	send("/allowed/public/7", "")
	// B가 A보다 먼저 4를 요청 URL에 실음 → B에게는 4가 근거가 아님.
	send("/allowed/memos/4", "synthetic-b")
	send("/allowed/dashboard", "synthetic-a")
	// B는 A가 처음 본 페이지(/dashboard)가 아닌 다른 페이지에서 같은 메뉴 낱말을 먼저 본다(같은 페이지 거르기에 안 걸림).
	send("/allowed/inbox", "synthetic-b")
	send("/allowed/contributions", "synthetic-a")
	if got := send("/allowed/contributions", "synthetic-b"); got != "" {
		t.Fatalf("menu word probed anonymously, A's menu first, B saw it on its own page: refs %q", got)
	}
	send("/allowed/dashboard", "synthetic-b")
	for _, tc := range []struct{ path, account, want, why string }{
		{"/allowed/allocations/2", "synthetic-b", refA, "anonymous 302 probe then A's menu link"},
		{"/allowed/allocations/3", "synthetic-b", "", "B's own id"},
		{"/allowed/allocations/3", "synthetic-a", refB, "B's menu link (anonymous probe first)"},
		{"/allowed/public/7", "synthetic-b", "", "anonymous request got 2xx: public resource"},
		{"/allowed/memos/4", "synthetic-b", "", "B put the value in a URL before A's response"},
		{"/allowed/dashboard", "synthetic-b", "", "menu both accounts open (self link)"},
		{"/allowed/dashboard", "synthetic-a", "", "menu both accounts open (self link)"},
	} {
		if got := send(tc.path, tc.account); got != tc.want {
			t.Fatalf("%s as %s (%s): refs %q want %q", tc.path, tc.account, tc.why, got, tc.want)
		}
	}
}

// 출처를 미룬 값도 늦게 끝난 앞선 요청이 끼어들면 순서대로 다시 정한다: 세션 없는 2xx가 앞 순번이면 공개 자원, 계정 응답이 앞
// 순번이면 그 계정 값이다(되돌리기 기록 undoDecided).
func TestObjectValuesDeferredFirstSourceReplay(t *testing.T) {
	key := objectValueKeys("http://t:80", []string{"2"})
	page := [32]byte{1}
	for _, tc := range []struct {
		name  string
		lateA bool // A 응답 기록이 뒤에 들어오지만 순번은 앞
		want  string
	}{
		{"in order", false, "a"},
		{"late earlier response", true, "a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var m objectValues
			m.appendEvent(objectValueEvent{order: 1, account: "", anonymous: true, urlKeys: key, page: page})
			if tc.lateA {
				m.appendEvent(objectValueEvent{order: 3, account: "b", includeRefs: true, urlKeys: key, page: page})
				m.appendEvent(objectValueEvent{order: 2, account: "a", responseKeys: key, page: [32]byte{2}})
			} else {
				m.appendEvent(objectValueEvent{order: 2, account: "a", responseKeys: key, page: [32]byte{2}})
				m.appendEvent(objectValueEvent{order: 3, account: "b", includeRefs: true, urlKeys: key, page: page})
			}
			bID := uint64(3) // 기록 번호(id)는 들어온 순서
			if tc.lateA {
				bID = 2
			}
			if got := strings.Join(m.refs[bID], ","); got != tc.want {
				t.Fatalf("refs %q want %q", got, tc.want)
			}
			// 공개 자원: 세션 없는 2xx 요청이 앞 순번이면 A 응답이 뒤에 와도 근거 아님.
			var p objectValues
			p.appendEvent(objectValueEvent{order: 1, anonymous: true, publicURL: true, urlKeys: key, page: page})
			p.appendEvent(objectValueEvent{order: 3, account: "b", includeRefs: true, urlKeys: key, page: page})
			p.appendEvent(objectValueEvent{order: 2, account: "a", responseKeys: key, page: [32]byte{2}})
			if got := strings.Join(p.refs[2], ","); got != "" {
				t.Fatalf("public value counted: %q", got)
			}
		})
	}
}

// 계정 목록이 넘쳐 근거에서 뺀 값(saturated)도 늦게 끝난 앞선 요청이 끼어들면 되돌린 뒤 순서대로 다시 계산한다: 넘치게 한 기록이
// 순번상 근거 요청 뒤라면 그 요청의 근거는 남는다(되돌리기 기록 undoSaturated).
func TestObjectValuesSaturationReplay(t *testing.T) {
	key := objectValueKeys("http://t:80", []string{"v"})
	other := objectValueKeys("http://t:80", []string{"w"})
	var m objectValues
	m.appendEvent(objectValueEvent{order: 1, account: "a", responseKeys: key, page: [32]byte{1}})
	for i := 0; i < MaxObjectValueAccounts; i++ {
		m.appendEvent(objectValueEvent{order: uint64(2 + i), account: "c" + itoa(i), responseKeys: key, page: [32]byte{byte(10 + i)}})
	}
	xOrder := uint64(2 + MaxObjectValueAccounts + 1)
	m.appendEvent(objectValueEvent{order: xOrder, account: "x", includeRefs: true, urlKeys: key, page: [32]byte{2}})
	xID := uint64(MaxObjectValueAccounts + 2)                                                              // 기록 번호(id)는 들어온 순서
	m.appendEvent(objectValueEvent{order: xOrder + 1, account: "s", responseKeys: key, page: [32]byte{3}}) // 넘침
	if got := strings.Join(m.refs[xID], ","); got != "a" {
		t.Fatalf("refs before replay %q", got)
	}
	m.appendEvent(objectValueEvent{order: xOrder - 1, account: "z", urlKeys: other, page: [32]byte{4}}) // 늦게 온 앞선 기록
	if got := strings.Join(m.refs[xID], ","); got != "a" {
		t.Fatalf("refs after replay %q, saturation from a later record leaked into an earlier request", got)
	}
	if src := m.seen[key[0]]; src == nil || !src.saturated {
		t.Fatal("value should end saturated")
	}
}
