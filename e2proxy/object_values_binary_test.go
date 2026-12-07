package e2proxy

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// 사용자 12/7 중간안: 바이너리(image/*·font/*·audio/*·video/*·application/octet-stream)와, Content-Type이 없거나 글 종류가
// 아닐 때 UTF-8이 아니거나 NUL이 있는 본문은 값을 뽑지 않는다. 글 종류(text/*·JSON·JS·XML·CSS·폼)는 그대로 뽑는다.
func TestResponseObjectValuesSkipBinaryBodies(t *testing.T) {
	binary := []byte("\x00\x00\x01\x00 2 3 GIF89a 7")
	for _, ct := range []string{"image/x-icon", "IMAGE/PNG", "font/woff2", "audio/mpeg", "video/mp4", "application/octet-stream"} {
		if got := responseObjectValues([]byte("plain 2 words"), ct); got != nil {
			t.Fatalf("%s 본문에서 값을 뽑음: %v", ct, got)
		}
	}
	for _, ct := range []string{"", "application/pdf", "bogus"} {
		if got := responseObjectValues(binary, ct); got != nil {
			t.Fatalf("Content-Type %q의 NUL 본문에서 값을 뽑음: %v", ct, got)
		}
		if got := responseObjectValues([]byte("ok \xff\xfe 5"), ct); got != nil {
			t.Fatalf("Content-Type %q의 UTF-8 아닌 본문에서 값을 뽑음: %v", ct, got)
		}
		if got := responseObjectValues([]byte("order 5"), ct); strings.Join(got, ",") != "order,5" {
			t.Fatalf("Content-Type %q의 글 본문 값 = %v", ct, got)
		}
	}
	// 글 종류는 본문을 다시 재지 않는다(공개 표시를 정하는 세션 없는 글 응답을 그대로 둔다).
	for _, ct := range []string{"text/plain", "text/css", "text/javascript", "application/javascript", "application/x-javascript",
		"application/ecmascript", "application/xml", "application/atom+xml", "application/problem+json"} {
		if got := responseObjectValues([]byte("var id = 7;\x00"), ct); !containsString(got, "7") {
			t.Fatalf("%s 본문 값 = %v", ct, got)
		}
	}
	// 훑는 범위 경계에서 잘린 여러 바이트 글자 하나는 UTF-8 오류가 아니다.
	if got := responseObjectValues([]byte(" 9 "+strings.Repeat("a", MaxObjectValueScanBytes-4)+"가 8"), ""); !containsString(got, "9") {
		t.Fatalf("경계에서 글자가 잘린 본문을 바이너리로 봄: %v", got)
	}
	if got := responseObjectValues([]byte(" 9 "+strings.Repeat("a", MaxObjectValueScanBytes-4)+"\xff"+"가"), ""); got != nil {
		t.Fatalf("경계 앞 UTF-8 오류를 글로 봄: %v", got)
	}
	// 요청 본문은 판별하지 않는다(그 계정이 보낸 값 표시를 잃지 않게, #1146 재상 봇 P3).
	if got := objectValuesFrom(binary, "multipart/form-data"); !containsString(got, "2") {
		t.Fatalf("요청 본문 값이 빠짐: %v", got)
	}
	// 훑는 범위(앞 1 MiB) 뒤의 바이트는 재지 않는다.
	if got := responseObjectValues([]byte(" 9 "+strings.Repeat("a", MaxObjectValueScanBytes)+"\x00\xff"), ""); !containsString(got, "9") {
		t.Fatalf("훑는 범위 뒤 바이트로 바이너리로 봄: %v", got)
	}
}

// 세션 없는 바이너리 응답은 값의 출처를 정하지 않는다(뒤 계정 응답이 처음 출처가 된다). 세션 없는 글 응답은 그대로 '근거 아님'
// 으로 정한다.
func TestAnonymousBinaryResponseDoesNotDecideSource(t *testing.T) {
	origin := "https://app.test"
	page := func(p string) objectValueEvent {
		u, _ := url.Parse(origin + p)
		return objectValueEvent{page: requestPageKey("GET", u), shape: requestPageShapeKey("GET", u)}
	}
	for _, tc := range []struct {
		ct      string
		decided bool
	}{{"image/x-icon", false}, {"text/plain", true}} {
		m := &objectValues{}
		ev := page("/favicon.ico")
		ev.anonymous = true
		ev.responseKeys = objectValueKeys(origin, responseObjectValues([]byte("x 3 y"), tc.ct))
		m.appendEvent(ev)
		src := m.seen[objectValueKey(origin, "3")]
		if (src != nil && src.decided) != tc.decided {
			t.Fatalf("%s: 세션 없는 응답이 출처를 정함 = %v, 기대 %v", tc.ct, src != nil && src.decided, tc.decided)
		}
	}
}

// 12/6 b801b618 체인 NodeGoat 모양(합성): 세션 없는 GET /favicon.ico(image/x-icon)가 계정 트래픽보다 먼저 와서, 그 바이트 속
// 우연한 낱말(1·2·3)을 글로 훑으면 계정 페이지 링크의 객체 ID가 '근거 아님'으로 굳어 교차 계정 짝이 0이 됐다. 바이너리를 빼면
// A 화면 링크의 ID가 A 값이 되어 B 요청이 짝이 된다. 같은 바이트를 글 종류로 내면(고치기 전 동작) 짝이 없다.
func TestReplayAnonymousBinaryFaviconPair(t *testing.T) {
	favicon := []byte("\x00\x00\x01\x00\x10\x10 1 \xff\xd8 2 \x00 3 \x89PNG")
	run := func(faviconType string) []string {
		var m objectValues
		var pairs []string
		step := func(account string, anonymous bool, path string, status int, response []byte, contentType string) {
			obs := HTTPObservation{ForwardAttempted: true, RequestURLDigest: "d-" + account + path, StatusCode: status}
			m.observe(&obs, objectTraffic{modelRequest: true, accountRef: account, anonymous: anonymous, origin: "https://nodegoat.test",
				responseUsable: response != nil, response: response, responseType: contentType,
				urlComponents: strings.Split(strings.Trim(path, "/"), "/")})
			if len(obs.URLValueAccountRefs) > 0 && status >= 200 && status < 300 {
				pairs = append(pairs, path)
			}
		}
		step("", true, "/login", 200, []byte(`<form action="/login" method="post"><input name="userName" value=""></form>`), "text/html; charset=utf-8")
		step("", true, "/favicon.ico", 200, favicon, faviconType)
		step("acct-a", false, "/dashboard", 200, []byte(`<a href="/allocations/3">Allocations</a>`), "text/html; charset=utf-8")
		step("acct-b", false, "/dashboard", 200, []byte(`<a href="/allocations/2">Allocations</a>`), "text/html; charset=utf-8")
		step("acct-b", false, "/allocations/3", 200, []byte(`<td>Stocks</td>`), "text/html; charset=utf-8")
		return pairs
	}
	if got := run("image/x-icon"); strings.Join(got, ",") != "/allocations/3" {
		t.Fatalf("바이너리 favicon을 뺀 짝 = %v, 기대 [/allocations/3]", got)
	}
	if got := run("text/plain"); len(got) != 0 {
		t.Fatalf("favicon 바이트를 글로 훑은 짝 = %v, 기대 없음", got)
	}
}

// 실제 NodeGoat 캡처로 다시 돌리는 시험이다. 대상 원문·회차 기록은 커밋하지 않으므로(CONTRIBUTING 「자료와 보안」, #1146
// 이동찬 P2) ABC2LAB_NODEGOAT_CAPTURE에 로컬 캡처 폴더(seq.json·index.json·<계정><경로>.body)를 줄 때만 돈다. 12/7 확인:
// 12/6 run3의 E② 시도 400건 순서 + 같은 이미지 사본 응답으로 dev는 짝 0, 이 변경 뒤 /allocations/3 짝 1.
func TestNodeGoatCaptureReplay(t *testing.T) {
	dir := os.Getenv("ABC2LAB_NODEGOAT_CAPTURE")
	if dir == "" {
		t.Skip("ABC2LAB_NODEGOAT_CAPTURE 없음(로컬 캡처로만 도는 재현 시험)")
	}
	var steps []struct {
		Method, Who, Path string
		Status            int
	}
	var index map[string]json.RawMessage
	for name, v := range map[string]any{"seq.json": &steps, "index.json": &index} {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || json.Unmarshal(raw, v) != nil {
			t.Fatalf("%s 읽기 실패: %v", name, err)
		}
	}
	capture := map[string]string{"A": "user1", "B": "user2", "anon": "anon"}
	run := func(faviconType string) []string {
		var m objectValues
		origin := "https://nodegoat.test:9443"
		pairs := map[string]bool{}
		for _, s := range steps {
			who, ok := capture[s.Who]
			// 로그인 시도는 값 기억에서 빠진다(observe의 LoginAttempt). 세션 종류를 모르는 요청도 기억하지 않는다.
			if !ok || s.Method == "POST" && (s.Path == "/login" || s.Path == "/signup") {
				continue
			}
			account := ""
			if s.Who != "anon" {
				account = "acct-" + s.Who
			}
			u, err := url.Parse(origin + s.Path)
			if err != nil {
				t.Fatal(err)
			}
			obs := HTTPObservation{ForwardAttempted: true, RequestURLDigest: "d", StatusCode: s.Status}
			tr := objectTraffic{modelRequest: true, accountRef: account, anonymous: s.Who == "anon", origin: origin,
				page: requestPageKey(s.Method, u), shape: requestPageShapeKey(s.Method, u), urlComponents: urlObjectComponents(u)}
			if s.Method == "GET" && (s.Status == 200 || s.Status == 302) {
				var meta []any
				body, err := os.ReadFile(filepath.Join(dir, who+strings.ReplaceAll(s.Path, "/", "_")+".body"))
				if err == nil && json.Unmarshal(index[who+"::"+s.Path], &meta) == nil && len(meta) > 1 {
					tr.responseUsable, tr.response, tr.responseType = true, body, fmt.Sprint(meta[1])
					if s.Path == "/favicon.ico" {
						tr.responseType = faviconType
					}
				}
			}
			m.observe(&obs, tr)
			if len(obs.URLValueAccountRefs) > 0 && s.Status >= 200 && s.Status < 300 {
				pairs[s.Path] = true
			}
		}
		var out []string
		for p := range pairs {
			out = append(out, p)
		}
		sort.Strings(out)
		return out
	}
	if got := run("image/x-icon"); strings.Join(got, ",") != "/allocations/3" {
		t.Fatalf("바이너리 favicon을 뺀 재현 짝 = %v, 기대 [/allocations/3]", got)
	}
	if got := run("text/plain"); len(got) != 0 {
		t.Fatalf("favicon 바이트를 글로 훑은 재현 짝 = %v, 기대 없음", got)
	}
}

// observe 배선: 세션 없는 바이너리 응답은 출처를 정하지 않아 뒤 A 응답의 값이 근거가 되고, A가 보낸 요청 본문(바이너리가
// 섞인 multipart)의 값은 그대로 A 값이라 B 응답에 나중에 나와도 A 요청의 근거가 되지 않는다(#1146 재상 봇 P3).
func TestObserveBinaryResponseOnly(t *testing.T) {
	var m objectValues
	send := func(account string, anonymous bool, path string, tr objectTraffic) []string {
		tr.modelRequest, tr.accountRef, tr.anonymous, tr.origin = true, account, anonymous, "https://app.test"
		tr.urlComponents = strings.Split(strings.Trim(path, "/"), "/")
		obs := HTTPObservation{ForwardAttempted: true, RequestURLDigest: "d-" + path, StatusCode: 200}
		m.observe(&obs, tr)
		return obs.URLValueAccountRefs
	}
	send("", true, "/favicon.ico", objectTraffic{responseUsable: true, response: []byte("\x00\x00\x01\x00 7 x"), responseType: "image/x-icon"})
	// A 응답에는 값 7만 둔다(경로 낱말 items가 따로 짝을 만들지 않게).
	send("acct-a", false, "/home", objectTraffic{responseUsable: true, response: []byte(`{"id":"7"}`), responseType: "application/json"})
	if got := send("acct-b", false, "/items/7", objectTraffic{}); strings.Join(got, ",") != "acct-a" {
		t.Fatalf("세션 없는 바이너리 응답 뒤 A 값 = %v, 기대 [acct-a]", got)
	}
	send("acct-a", false, "/upload", objectTraffic{requestUsable: true, request: []byte("file=\x00\x01 item_id 42"), requestType: "multipart/form-data"})
	send("acct-b", false, "/feed", objectTraffic{responseUsable: true, response: []byte(`{"id":"42"}`), responseType: "application/json"})
	if got := send("acct-a", false, "/items/42", objectTraffic{}); len(got) != 0 {
		t.Fatalf("A가 보낸 요청 본문 값이 B 값으로 잡힘: %v", got)
	}
}
