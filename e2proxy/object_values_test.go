package e2proxy

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// #1111 이동찬 P2: 승인 origin이 둘이면 origin A의 객체 URL과 origin B의 같은 경로는 다른 객체다. digest가 다르고, origin A
// 트래픽에 나온 값은 origin B 요청의 근거가 되지 않는다. 같은 origin은 대소문자·기본 포트 표기가 달라도 같은 digest다.
func TestURLValueAccountRefsStayWithinOrigin(t *testing.T) {
	const marker = "Alpha Ledger 17"
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"book_title":"`+marker+`"}`)
	})
	first, second := httptest.NewServer(handler), httptest.NewServer(handler)
	defer first.Close()
	defer second.Close()
	refA, refB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	cfg := coreConfig(t, first.URL, &coreRecorder{}, 40)
	cfg.HeaderMode = HeaderTestAccountPassthrough
	cfg.Rules[0].Methods = []string{"GET", "POST"}
	other := cfg.Rules[0]
	other.Ref, other.Origin = "rule-second", second.URL
	cfg.Rules = append(cfg.Rules, other)
	cfg.ResolveSentAccount = func(header http.Header) string {
		return map[string]string{"Bearer synthetic-a": refA, "Bearer synthetic-b": refB}[header.Get("Authorization")]
	}
	_, call := coreOpen(t, cfg)
	send := func(method, origin, path, account, body string) HTTPObservation {
		t.Helper()
		var reader io.Reader
		if body != "" {
			reader = strings.NewReader(body)
		}
		req, err := http.NewRequest(method, origin+path, reader)
		if err != nil {
			t.Fatal(err)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("Authorization", "Bearer "+account)
		resp, r, err := call.Do(context.Background(), req)
		if err != nil || r.Reason != Complete {
			t.Fatalf("%s %s%s: %v %+v", method, origin, path, err, r)
		}
		resp.Body.Close()
		observations := call.Result().Observations
		return observations[len(observations)-1]
	}
	bookPath := "/allowed/books/Alpha%20Ledger%2017"
	send("POST", first.URL, "/allowed/books", "synthetic-a", `{"book_title":"`+marker+`"}`)
	a := send("GET", first.URL, bookPath, "synthetic-a", "")
	b := send("GET", second.URL, bookPath, "synthetic-b", "")
	if len(b.URLValueAccountRefs) != 0 || b.RequestURLDigest == "" || b.RequestURLDigest == a.RequestURLDigest {
		t.Fatalf("other origin paired: a=%+v b=%+v", a, b)
	}
	if o := send("GET", first.URL, bookPath, "synthetic-b", ""); strings.Join(o.URLValueAccountRefs, ",") != refA || o.RequestURLDigest != a.RequestURLDigest {
		t.Fatalf("same origin not paired: %+v", o)
	}
	for _, same := range []string{"HTTP://Owned.Test:80/x", "http://owned.test/x"} {
		u, _ := url.Parse(same)
		if requestOrigin(u) != "http://owned.test:80" {
			t.Fatalf("origin %s = %s", same, requestOrigin(u))
		}
	}
	if u, _ := url.Parse("https://[::1]/x"); requestOrigin(u) != "https://[::1]:443" {
		t.Fatalf("ipv6 origin %s", requestOrigin(u))
	}
}

// 처음 나온 출처 기준(사용자 2026-12-03, #1111 판정): A가 만든 객체는 나중에 B의 목록이나 세션 없는 목록에 나와도 A의 값이다.
// 세션 없는 트래픽에 처음 나온 값, 두 계정이 같은 페이지에서 본 장식 낱말(NodeGoat 메뉴 링크), 요청 URL에 처음 나온 자기
// 링크는 근거가 아니다. 실제 E② 실행으로 본다.
func TestURLValueAccountRefsFirstSource(t *testing.T) {
	var mu sync.Mutex
	var titles []string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		user := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		html := func(body string) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "<html>"+body+"</html>")
		}
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/allowed/v1/books" && r.Method == http.MethodPost:
			var in struct {
				Title string `json:"title"`
			}
			_ = json.Unmarshal(body, &in)
			titles = append(titles, in.Title)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"status":"created"}`)
		case r.URL.Path == "/allowed/v1/books":
			out, _ := json.Marshal(map[string]any{"books": titles})
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(out)
		case strings.HasPrefix(r.URL.Path, "/allowed/v1/books/"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"secret":"shelf"}`)
		case r.URL.Path == "/allowed/home":
			id := map[string]string{"synthetic-a": "41", "synthetic-b": "42"}[user]
			note := map[string]string{"synthetic-a": "51", "synthetic-b": "52"}[user]
			html(`<a href="/allowed/home">Home</a> <a href="/allowed/contributions">Contributions</a> <a href="/allowed/memos/` + id + `">Memos</a> <a href="/allowed/notes/` + note + `">Notes</a>`)
		case r.URL.Path == "/allowed/feed":
			html(`<a href="/allowed/notes/51">Shared note</a>`)
		case r.URL.Path == "/allowed/contributions" || strings.HasPrefix(r.URL.Path, "/allowed/memos/") || strings.HasPrefix(r.URL.Path, "/allowed/notes/") || strings.HasPrefix(r.URL.Path, "/allowed/catalog"):
			html("ok")
		case r.URL.Path == "/allowed/next":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"next":"catalog"}`)
		case r.URL.Path == "/allowed/notice":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"ticket":"tk-7001"}`)
		case r.URL.Path == "/allowed/report":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"report":"ok"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer target.Close()
	refA, refB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	cfg := coreConfig(t, target.URL, &coreRecorder{}, 60)
	cfg.HeaderMode = HeaderTestAccountPassthrough
	cfg.Rules[0].Methods = []string{"GET", "POST"}
	cfg.ResolveSentAccount = func(header http.Header) string {
		return map[string]string{"Bearer synthetic-a": refA, "Bearer synthetic-b": refB}[header.Get("Authorization")]
	}
	_, call := coreOpen(t, cfg)
	send := func(method, path, account, body string) HTTPObservation {
		t.Helper()
		var reader io.Reader
		if body != "" {
			reader = strings.NewReader(body)
		}
		req, err := http.NewRequest(method, target.URL+path, reader)
		if err != nil {
			t.Fatal(err)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if account != "" {
			req.Header.Set("Authorization", "Bearer "+account)
		}
		resp, r, err := call.Do(context.Background(), req)
		if err != nil || r.Reason != Complete {
			t.Fatalf("%s %s: %v %+v", method, path, err, r)
		}
		resp.Body.Close()
		observations := call.Result().Observations
		return observations[len(observations)-1]
	}
	refs := func(o HTTPObservation) string { return strings.Join(o.URLValueAccountRefs, ",") }

	// A 생성 → B 목록(B 응답에 X) → B /books/v1/X: A.
	send("POST", "/allowed/v1/books", "synthetic-a", `{"title":"Quartz Atlas"}`)
	send("GET", "/allowed/v1/books", "synthetic-b", "")
	firstB := send("GET", "/allowed/v1/books/Quartz%20Atlas", "synthetic-b", "")
	if refs(firstB) != refA {
		t.Fatalf("A-created object seen in B's list not counted: %+v", firstB)
	}
	// 첫 호출에서 같은 URL을 A로 귀속하지 못해도, 다음 호출의 B·A 짝에는 첫 B 판정이 남아야 한다.
	send("GET", "/allowed/v1/books/Quartz%20Atlas", "", "")
	// B가 같은 요청을 다시 보내도 처음 판정(A 값)을 그대로 둔다(12/9 crAPI 차량 위치: 다시 보낸 B 요청의 근거가 비어, A가 같은
	// URL을 보낸 호출에서 짝이 서지 않았다). 같은 값을 실은 다른 요청은 지금처럼 앞서 URL에 실은 값이라 뺀다.
	if o := send("GET", "/allowed/v1/books/Quartz%20Atlas", "synthetic-b", ""); refs(o) != refA {
		t.Fatalf("B's repeat of the same request lost A's value: %+v", o)
	}
	if o := send("GET", "/allowed/v1/books/Quartz%20Atlas", "synthetic-a", ""); o.RequestURLDigest != firstB.RequestURLDigest || refs(o) != "" {
		t.Fatalf("A's paired request changed URL or gained a foreign value: %+v", o)
	}
	if o := send("GET", "/allowed/v1/books/Quartz%20Atlas?view=full", "synthetic-b", ""); refs(o) != "" {
		t.Fatalf("value from B's earlier URL counted on another request: %+v", o)
	}
	// 출처를 정하기 전에 B가 URL에 실은 값은, A가 뒤에 만든 같은 이름이어도 B의 같은 요청에서 세지 않는다(처음 판정이 '안 셈').
	if o := send("GET", "/allowed/v1/books/Ember%20Key", "synthetic-b", ""); refs(o) != "" {
		t.Fatalf("undecided value counted: %+v", o)
	}
	send("POST", "/allowed/v1/books", "synthetic-a", `{"title":"Ember Key"}`)
	if o := send("GET", "/allowed/v1/books/Ember%20Key", "synthetic-b", ""); refs(o) != "" {
		t.Fatalf("value B sent before its origin was decided counted on repeat: %+v", o)
	}
	// A 생성 → 세션 없는 목록 → B 요청: A.
	send("POST", "/allowed/v1/books", "synthetic-a", `{"title":"Cobalt Index"}`)
	send("GET", "/allowed/v1/books", "", "")
	if o := send("GET", "/allowed/v1/books/Cobalt%20Index", "synthetic-b", ""); refs(o) != refA {
		t.Fatalf("A-created object seen in anonymous list not counted: %+v", o)
	}
	// 세션 없는 트래픽이 처음인 값: A에게 나중에 나와도 거절.
	send("GET", "/allowed/notice", "", "")
	send("GET", "/allowed/notice", "synthetic-a", "")
	if o := send("GET", "/allowed/report?ticket=tk-7001", "synthetic-b", ""); refs(o) != "" {
		t.Fatalf("anonymous-first value counted: %+v", o)
	}
	// NodeGoat 메뉴 모양: 두 계정 모두 /home HTML에서 /contributions 링크를 본 뒤 둘 다 /contributions → 거절.
	// /home 자기 링크는 요청 URL이 처음 출처라 B의 첫 /home도 거절. A의 객체 id(memos/41)는 인정, B 자기 id는 거절.
	send("GET", "/allowed/home", "synthetic-a", "")
	if o := send("GET", "/allowed/home", "synthetic-b", ""); refs(o) != "" {
		t.Fatalf("self link counted: %+v", o)
	}
	if o := send("GET", "/allowed/contributions", "synthetic-b", ""); refs(o) != "" {
		t.Fatalf("menu word counted for B: %+v", o)
	}
	if o := send("GET", "/allowed/contributions", "synthetic-b", ""); refs(o) != "" {
		t.Fatalf("repeat of B's menu request counted: %+v", o)
	}
	if o := send("GET", "/allowed/contributions", "synthetic-a", ""); refs(o) != "" {
		t.Fatalf("menu word counted for A: %+v", o)
	}
	if o := send("GET", "/allowed/memos/41", "synthetic-b", ""); refs(o) != refA {
		t.Fatalf("A's id from the shared page not counted: %+v", o)
	}
	if o := send("GET", "/allowed/memos/42", "synthetic-b", ""); refs(o) != "" {
		t.Fatalf("own id counted: %+v", o)
	}
	// HTML 링크의 숫자 51을 B도 자기 /feed에서 봤으면 공통 메뉴와 구별할 수 없어 근거로 세지 않는다.
	// A 화면에만 나온 객체 링크는 TestScopedHTMLLinkCommonMenuAndPrivateObject에서 계속 센다.
	send("GET", "/allowed/feed", "synthetic-b", "")
	if o := send("GET", "/allowed/notes/51", "synthetic-b", ""); refs(o) != "" {
		t.Fatalf("HTML link value seen in B's own page counted: %+v", o)
	}
	// B가 앞서 보낸 요청 URL 단어는 B의 다음 요청 근거가 아니다(정적 경로 단어 거르기): A 응답에 처음 나온 "catalog"를
	// B가 한 번 요청 URL에 실은 뒤, B 자기 객체 /catalog/77은 거절.
	send("GET", "/allowed/next", "synthetic-a", "")
	send("GET", "/allowed/catalog", "synthetic-b", "")
	if o := send("GET", "/allowed/catalog/77", "synthetic-b", ""); refs(o) != "" {
		t.Fatalf("word from B's earlier URL counted: %+v", o)
	}
	if o := send("GET", "/allowed/catalog/77", "synthetic-b", ""); refs(o) != "" {
		t.Fatalf("repeat of a request that was not counted got counted: %+v", o)
	}
}

// 자격을 해석할 수 없는 요청에서 먼저 본 값은 뒤 계정의 첫 출처로 바꾸지 않는다.
func TestURLValueAccountRefsUnknownCredentialFirstSource(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ticket":"tk-7002"}`)
	}))
	defer target.Close()
	refA, refB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	cfg := coreConfig(t, target.URL, &coreRecorder{}, 4)
	cfg.HeaderMode = HeaderTestAccountPassthrough
	cfg.ResolveSentAccount = func(h http.Header) string {
		return map[string]string{"Bearer synthetic-a": refA, "Bearer synthetic-b": refB}[h.Get("Authorization")]
	}
	_, call := coreOpen(t, cfg)
	send := func(path, account string, unknown bool) HTTPObservation {
		t.Helper()
		req := coreRequest(t, http.MethodGet, target.URL+path)
		req.Header.Set("Authorization", "Bearer "+account)
		if unknown {
			req.Header.Set("X-Account-Hint", "unresolved")
		}
		resp, receipt, err := call.Do(context.Background(), req)
		if err != nil || resp == nil || receipt.Reason != Complete {
			t.Fatalf("요청 %s: receipt=%+v err=%v", path, receipt, err)
		}
		resp.Body.Close()
		observations := call.Result().Observations
		return observations[len(observations)-1]
	}
	first := send("/allowed/notice", "synthetic-a", true)
	if first.RequestAuthContext != "unknown" || first.RequestAccountRef != "" {
		t.Fatalf("해석 불가 자격을 귀속함: %+v", first)
	}
	send("/allowed/notice", "synthetic-b", false)
	last := send("/allowed/report?ticket=tk-7002", "synthetic-a", false)
	if last.RequestAccountRef != refA || len(last.URLValueAccountRefs) != 0 {
		t.Fatalf("나중에 본 B를 첫 출처로 기록함: %+v", last)
	}
}

// 세션 없는 요청의 본문 값은 요청 URL 값과 같이 다룬다(결정안 docs/anonymous-request-body-origin-decision.md, 사용자 2026-12-08).
// 12/7 VAmPI 모양: Worker가 빈 자격으로 보낸 책 만들기 401·고치기 405의 본문이 책 이름을 근거 아님으로 굳혀, 뒤에 A가 같은 이름으로
// 만든 책을 B가 읽어도 값 주인이 실리지 않았다. 세션 없음은 자격 헤더가 없는 요청과 계정을 정하지 못한 자격을 실은 요청 둘 다다.
func TestURLValueAccountRefsAnonymousRequestBody(t *testing.T) {
	var mu sync.Mutex
	// latest는 대상이 받아들인 마지막 제목이다. 계정이 요청 URL에 값을 싣지 않고 응답에서만 보게 하는 데 쓴다(요청 URL에 실으면
	// 자기 URL 거르기에 걸려 처음 출처 규칙을 보지 못한다).
	var latest string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var in struct {
			Title string `json:"title"`
		}
		_ = json.Unmarshal(body, &in)
		user := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		member := user == "synthetic-a" || user == "synthetic-b"
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.URL.Path == "/allowed/v1/books" && r.Method == http.MethodPost && member:
			latest = in.Title
			_, _ = io.WriteString(w, `{"status":"created"}`)
		case r.URL.Path == "/allowed/v1/books" && r.Method == http.MethodPost:
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"status":"fail"}`)
		case r.URL.Path == "/allowed/v1/echo" && r.Method == http.MethodPost && !member:
			// 거부 응답이 요청 본문 값을 되울린다.
			w.WriteHeader(http.StatusUnauthorized)
			out, _ := json.Marshal(map[string]string{"status": "fail", "rejected": in.Title})
			_, _ = w.Write(out)
		case r.URL.Path == "/allowed/v1/suggestions" && r.Method == http.MethodPost:
			// 세션 없이도 받아 주는 공개 쓰기.
			latest = in.Title
			_, _ = io.WriteString(w, `{"status":"accepted"}`)
		case r.URL.Path == "/allowed/v1/latest":
			out, _ := json.Marshal(map[string]string{"latest": latest})
			_, _ = w.Write(out)
		case strings.HasPrefix(r.URL.Path, "/allowed/v1/books/") && r.Method == http.MethodPatch:
			w.WriteHeader(http.StatusMethodNotAllowed)
			_, _ = io.WriteString(w, `{"status":"fail"}`)
		case strings.HasPrefix(r.URL.Path, "/allowed/v1/books/"):
			_, _ = io.WriteString(w, `{"secret":"shelf"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer target.Close()
	refA, refB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	// 세션 없는 요청 두 모양: 자격 헤더 없음, 계정을 정하지 못한 자격. 계정을 정하지 못한 Authorization 쓰기는 E②가 보내지 않으므로
	// (docs/contracts/session-origin-writes.md), 계정을 정하지 못한 자격은 판정기가 모르는 쿠키로 싣는다.
	for _, anonymous := range []struct{ name, credential string }{{"no_credential", ""}, {"unresolved_credential", "cookie:sid=synthetic-unknown"}} {
		t.Run(anonymous.name, func(t *testing.T) {
			cfg := coreConfig(t, target.URL, &coreRecorder{}, 40)
			cfg.HeaderMode = HeaderTestAccountPassthrough
			cfg.Rules[0].Methods = []string{"GET", "POST", "PATCH"}
			cfg.ResolveSentAccount = func(header http.Header) string {
				return map[string]string{"Bearer synthetic-a": refA, "Bearer synthetic-b": refB}[header.Get("Authorization")]
			}
			_, call := coreOpen(t, cfg)
			send := func(method, path, account, body string, status int) HTTPObservation {
				t.Helper()
				var reader io.Reader
				if body != "" {
					reader = strings.NewReader(body)
				}
				req, err := http.NewRequest(method, target.URL+path, reader)
				if err != nil {
					t.Fatal(err)
				}
				if body != "" {
					req.Header.Set("Content-Type", "application/json")
				}
				if cookie, ok := strings.CutPrefix(account, "cookie:"); ok {
					req.Header.Set("Cookie", cookie)
				} else if account != "" {
					req.Header.Set("Authorization", "Bearer "+account)
				}
				resp, r, err := call.Do(context.Background(), req)
				if err != nil || r.Reason != Complete {
					t.Fatalf("%s %s: %v %+v", method, path, err, r)
				}
				resp.Body.Close()
				observations := call.Result().Observations
				o := observations[len(observations)-1]
				if o.StatusCode != status {
					t.Fatalf("%s %s: 상태 %d, 시험 전제 %d", method, path, o.StatusCode, status)
				}
				if (account == "synthetic-a" || account == "synthetic-b") == (o.RequestAccountRef == "") {
					t.Fatalf("%s %s: 계정 귀속이 시험 전제와 다름: %+v", method, path, o)
				}
				return o
			}
			refs := func(o HTTPObservation) string { return strings.Join(o.URLValueAccountRefs, ",") }
			who := anonymous.credential

			// 1. 후보 19 순서: 세션 없는 만들기 401 → 세션 없는 고치기 405 → A 만들기 200 → B 조회 200. 거부된 요청의 본문은
			// 출처를 정하지 않으므로 A가 만든 값이 A 것이다.
			send("POST", "/allowed/v1/books", who, `{"title":"amber_ledger_01"}`, 401)
			send("PATCH", "/allowed/v1/books/amber_ledger_01", who, `{"title":"amber_ledger_01"}`, 405)
			send("POST", "/allowed/v1/books", "synthetic-a", `{"title":"amber_ledger_01"}`, 200)
			if o := send("GET", "/allowed/v1/books/amber_ledger_01", "synthetic-b", "", 200); refs(o) != refA {
				t.Fatalf("거부된 세션 없는 요청 본문이 값 출처를 굳힘: %+v", o)
			}
			// 2. 세션 없는 요청이 2xx를 받으면 그 본문 값은 공개 자원이라 근거 아님이다. 뒤에 A 응답에 나와도 A 값이 아니다.
			send("POST", "/allowed/v1/suggestions", who, `{"title":"birch_folio_02"}`, 200)
			send("GET", "/allowed/v1/latest", "synthetic-a", "", 200)
			if o := send("GET", "/allowed/v1/books/birch_folio_02", "synthetic-b", "", 200); refs(o) != "" {
				t.Fatalf("받아들여진 세션 없는 요청 본문 값이 근거가 됨: %+v", o)
			}
			// 4. 세션 없는 요청의 거부 응답이 본문 값을 되울리면 응답에 처음 나온 값이라 근거 아님이다(규칙을 더 두지 않는다).
			send("POST", "/allowed/v1/echo", who, `{"title":"cedar_atlas_04"}`, 401)
			send("POST", "/allowed/v1/books", "synthetic-a", `{"title":"cedar_atlas_04"}`, 200)
			if o := send("GET", "/allowed/v1/books/cedar_atlas_04", "synthetic-b", "", 200); refs(o) != "" {
				t.Fatalf("거부 응답이 되울린 값이 근거가 됨: %+v", o)
			}
			// 미룬 값 규칙은 그대로다: 거부된 세션 없는 본문에 먼저 나온 값을 A가 정한 뒤, B가 자기 응답에서 먼저 보고 요청하면 세지
			// 않는다. 세션 없는 본문을 아예 기억하지 않으면 여기서 A가 실린다(A 생성 → B 목록 → B 조회 모양).
			send("POST", "/allowed/v1/books", who, `{"title":"dune_codex_05"}`, 401)
			send("POST", "/allowed/v1/books", "synthetic-a", `{"title":"dune_codex_05"}`, 200)
			send("GET", "/allowed/v1/latest", "synthetic-b", "", 200)
			if o := send("GET", "/allowed/v1/books/dune_codex_05", "synthetic-b", "", 200); refs(o) != "" {
				t.Fatalf("미룬 값을 B가 자기 응답에서 본 뒤 요청했는데 근거가 됨: %+v", o)
			}
		})
	}
}

// NodeGoat 모양(12/4 마지막 체인): 세션 없는 /tutorial 안내문 글자에 시드 ID(한 자리 숫자)가 먼저 나와, 계정 페이지 링크·폼의
// ID가 처음 출처 규칙(세션 없는 트래픽이 처음이면 근거 아님)에 걸려 IDOR 짝이 0이었다. HTML은 링크 속성 URL·폼 값만 보므로 안내문
// 글자는 출처가 아니고, 계정 페이지 링크(href)·폼(input hidden·option value)의 ID는 A의 것으로 기억된다. 세션 없는 페이지의
// 링크에 먼저 나온 값은 지금처럼 근거가 아니다.
func TestURLValueAccountRefsHTMLLinksAndFormsOnly(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch {
		case r.URL.Path == "/allowed/tutorial/a1":
			// 세션 없는 안내문: 글자에 2·3·9·17·88이 나오고, 링크에는 5가 나온다.
			_, _ = io.WriteString(w, `<html><body><h1>Step 2 of 3</h1><p>Users 2 and 3 see 9 memos and 17 items, 88 total.</p><a href="/allowed/allocations/5">sample</a><script>var x = "<a href='/allowed/allocations/2'>";</script></body></html>`)
		case r.URL.Path == "/allowed/dashboard":
			id := map[string]string{"synthetic-a": "2", "synthetic-b": "3"}[user]
			memo := map[string]string{"synthetic-a": "9", "synthetic-b": "10"}[user]
			item := map[string]string{"synthetic-a": "17", "synthetic-b": "18"}[user]
			_, _ = io.WriteString(w, `<html><body><p>Account 88</p><a href="/allowed/allocations/`+id+`">Allocations</a><a href="/allowed/allocations/5">Sample</a>`+
				`<form action="/allowed/memos"><input type="hidden" name="memoId" value="`+memo+`"><select name="item"><option value="`+item+`">Item</option></select></form></body></html>`)
		default:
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
	send("/allowed/tutorial/a1", "")
	send("/allowed/dashboard", "synthetic-a")
	send("/allowed/dashboard", "synthetic-b")
	for _, tc := range []struct{ path, want, why string }{
		{"/allowed/allocations/2", refA, "A's link id also in anonymous text and script"},
		{"/allowed/memos/9", refA, "A's hidden form value"},
		{"/allowed/items/17", refA, "A's option value"},
		{"/allowed/allocations/3", "", "B's own link id"},
		{"/allowed/allocations/88", "", "A's page text is not a source"},
		{"/allowed/allocations/5", "", "value first seen in an anonymous page link"},
	} {
		if got := send(tc.path, "synthetic-b"); got != tc.want {
			t.Fatalf("%s (%s): refs %q want %q", tc.path, tc.why, got, tc.want)
		}
	}
}

// 사용자 결정 2026-12-03: B 계정 요청 URL의 경로 조각·질의 값에 A 계정 트래픽(A의 요청 본문, A가 받은 응답 본문)에서 먼저 나온
// 값이 있을 때만 관찰에 A의 계정 판을 싣는다. 세션 없는 트래픽이나 B 자기 트래픽에 먼저 나온 값은 세지 않는다. 실제 E② 실행으로
// 대상 모양 넷(VAmPI·crAPI·목록·NodeGoat)과 질의 ID를 본다.
func TestURLValueAccountRefsThroughExecution(t *testing.T) {
	const marker = "Alpha Ledger 17"
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		user := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		json := func(body string) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, body)
		}
		switch {
		case r.URL.Path == "/allowed/":
			json(`{"message":"books service, see /allowed/books"}`)
		case r.URL.Path == "/allowed/books" && r.Method == http.MethodPost:
			json(`{"status":"created"}`)
		case r.URL.Path == "/allowed/books":
			json(`{"Books":[{"book_title":"` + marker + `","user":"tester-a"}]}`)
		case strings.HasPrefix(r.URL.Path, "/allowed/books/"):
			json(`{"book_title":"` + marker + `","secret":"shelf-9"}`)
		case r.URL.Path == "/allowed/identity/api/v2/user/dashboard":
			id := map[string]string{"synthetic-a": "5", "synthetic-b": "6"}[user]
			json(`{"id":` + id + `,"email":"` + user + `@example.test","role":"ROLE_USER"}`)
		case r.URL.Path == "/allowed/dashboard":
			id := map[string]string{"synthetic-a": "2", "synthetic-b": "3"}[user]
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, `<html><a href="/allowed/allocations/`+id+`">Allocations</a></html>`)
		case strings.HasPrefix(r.URL.Path, "/allowed/allocations/"):
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "<html>allocation</html>")
		case r.URL.Path == "/allowed/contact":
			json(`{"report_id":4417}`)
		case r.URL.Path == "/allowed/report":
			json(`{"report":"ok"}`)
		case r.URL.Path == "/allowed/notice":
			json(`{"ticket":"tk-5150"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer target.Close()
	refA, refB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	cfg := coreConfig(t, target.URL, &coreRecorder{}, 40)
	cfg.HeaderMode = HeaderTestAccountPassthrough
	cfg.Rules[0].Methods = []string{"GET", "POST"}
	cfg.ResolveSentAccount = func(header http.Header) string {
		return map[string]string{"Bearer synthetic-a": refA, "Bearer synthetic-b": refB}[header.Get("Authorization")]
	}
	_, call := coreOpen(t, cfg)
	send := func(method, path, account, body string) HTTPObservation {
		t.Helper()
		var reader io.Reader
		if body != "" {
			reader = strings.NewReader(body)
		}
		req, err := http.NewRequest(method, target.URL+path, reader)
		if err != nil {
			t.Fatal(err)
		}
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if account != "" {
			req.Header.Set("Authorization", "Bearer "+account)
		}
		resp, r, err := call.Do(context.Background(), req)
		if err != nil || r.Reason != Complete {
			t.Fatalf("%s %s: %v %+v", method, path, err, r)
		}
		resp.Body.Close()
		observations := call.Result().Observations
		return observations[len(observations)-1]
	}
	refs := func(o HTTPObservation) string { return strings.Join(o.URLValueAccountRefs, ",") }

	send("GET", "/allowed/", "", "")
	// VAmPI 모양: A가 만든 책 제목(A의 요청 본문)으로 B가 조회 → A. A 자신의 조회는 자기 값이라 없음.
	send("POST", "/allowed/books", "synthetic-a", `{"book_title":"`+marker+`","secret":"shelf-9"}`)
	bookPath := "/allowed/books/Alpha%20Ledger%2017"
	if o := send("GET", bookPath, "synthetic-b", ""); refs(o) != refA || o.RequestURLDigest == "" {
		t.Fatalf("VAmPI shape: B request on A's book: %+v", o)
	}
	a := send("GET", bookPath, "synthetic-a", "")
	if refs(a) != "" {
		t.Fatalf("own object counted: %+v", a)
	}
	// crAPI 모양: 두 계정이 객체 ID 없는 dashboard → 없음.
	send("GET", "/allowed/identity/api/v2/user/dashboard", "synthetic-a", "")
	if o := send("GET", "/allowed/identity/api/v2/user/dashboard", "synthetic-b", ""); refs(o) != "" {
		t.Fatalf("crAPI shape: dashboard counted: %+v", o)
	}
	// 목록 경로 → 없음.
	send("GET", "/allowed/books", "synthetic-a", "")
	if o := send("GET", "/allowed/books", "synthetic-b", ""); refs(o) != "" {
		t.Fatalf("list path counted: %+v", o)
	}
	// NodeGoat 모양: A의 응답(HTML 링크)에 나온 A의 id로 B가 요청 → A. B 자기 id는 없음.
	send("GET", "/allowed/dashboard", "synthetic-a", "")
	send("GET", "/allowed/dashboard", "synthetic-b", "")
	if o := send("GET", "/allowed/allocations/2", "synthetic-b", ""); refs(o) != refA {
		t.Fatalf("NodeGoat shape: B request on A's id: %+v", o)
	}
	if o := send("GET", "/allowed/allocations/3", "synthetic-b", ""); refs(o) != "" {
		t.Fatalf("own id counted: %+v", o)
	}
	// 질의 ID(crAPI report_id): A가 받은 응답의 report_id로 B가 조회 → A. A의 같은 URL과 digest가 같다.
	send("POST", "/allowed/contact", "synthetic-a", `{"problem":"engine"}`)
	b := send("GET", "/allowed/report?report_id=4417", "synthetic-b", "")
	a = send("GET", "/allowed/report?report_id=4417", "synthetic-a", "")
	if refs(b) != refA || b.RequestURLDigest == "" || b.RequestURLDigest != a.RequestURLDigest {
		t.Fatalf("query id: %+v %+v", b, a)
	}
	// 세션 없는 트래픽에 먼저 나온 값은 A 응답에 나중에 나와도 세지 않는다.
	send("GET", "/allowed/notice", "", "")
	send("GET", "/allowed/notice", "synthetic-a", "")
	if o := send("GET", "/allowed/report?report_id=tk-5150", "synthetic-b", ""); refs(o) != "" || o.RequestURLDigest == b.RequestURLDigest {
		t.Fatalf("anonymous value counted or digests collide: %+v", o)
	}
	// B 자기 요청 URL에 먼저 나온 값도 세지 않는다(B가 먼저 /allocations/7을 열고 나서 A 응답에 7이 나옴).
	send("GET", "/allowed/allocations/7", "synthetic-b", "")
	send("POST", "/allowed/books", "synthetic-a", `{"book_title":"7"}`)
	if o := send("GET", "/allowed/allocations/7", "synthetic-b", ""); refs(o) != "" {
		t.Fatalf("value from B's own earlier URL counted: %+v", o)
	}
	// 해시·시각 칸은 비우고 본다: 16진 digest나 나노초 시각에 숫자 값(4417)이 우연히 들어가 시험이 가끔 깨졌다.
	observations := call.Result().Observations
	for i := range observations {
		o := &observations[i]
		o.AttemptRef, o.RequestURLDigest, o.RequestPathDigest, o.RequestQueryDigest, o.RequestHeaderDigest, o.RequestAccountRef = "", "", "", "", "", ""
		o.URLValueAccountRefs, o.ObservedAt = nil, time.Time{}
		// 요청 대상 원문(경로·질의)은 표시 전용 RequestTarget에 남는다(대상 값 가림 폐기). 그 칸을 빼고 본다.
		o.RequestTarget = ""
	}
	encoded, _ := json.Marshal(observations)
	// 경로는 기존 RequestPath 칸에도 남는다(대상 값 가림 폐기). 본문 값·질의 값·자격은 다른 관찰 칸에 들어가지 않는다.
	for _, value := range []string{"4417", "tk-5150", "shelf-9", "engine", "synthetic-a", "synthetic-b"} {
		if strings.Contains(string(encoded), value) {
			t.Fatalf("value %q entered observations", value)
		}
	}
}

// 본문 값 뽑기: JSON은 키를 빼고 값만, 폼은 값만, 그 밖은 낱말. 길이·개수 상한.
func TestObjectValuesFrom(t *testing.T) {
	got := objectValuesFrom([]byte(`{"book_title":"Alpha Ledger","n":42,"nested":[{"id":"u-7"}]}`), "application/json")
	want := map[string]bool{"Alpha Ledger": true, "Alpha": true, "Ledger": true, "42": true, "u-7": true}
	for _, v := range got {
		if !want[v] {
			t.Fatalf("unexpected value %q (keys must not be values)", v)
		}
		delete(want, v)
	}
	if len(want) != 0 {
		t.Fatalf("missing values %v", want)
	}
	if got := objectValuesFrom([]byte("title=Alpha+Ledger&id=9"), "application/x-www-form-urlencoded"); strings.Join(got, ",") != "Alpha Ledger,Alpha,Ledger,9" && strings.Join(got, ",") != "9,Alpha Ledger,Alpha,Ledger" {
		t.Fatalf("form values %v", got)
	}
	// HTML은 링크 속성 URL·폼 값만 본다(태그·속성 이름·본문 글자는 값이 아니다).
	if got := objectValuesFrom([]byte(`<a href="/allocations/2">x</a>`), "text/html"); strings.Join(got, ",") != "allocations,2" {
		t.Fatalf("html runs %v", got)
	}
	// HTML 자리: 링크 속성 URL(경로 낱말·질의 값 통째와 낱말, 퍼센트·엔티티 풂), input·option value. 글자·다른 속성·주석·
	// 스크립트·스타일·다른 요소의 value는 보지 않는다. 닫는 '>' 없는 태그(경계에서 잘림)는 버린다.
	for _, tc := range []struct{ body, want string }{
		{`<p>id 7</p><img SRC='/img/u-9.png' alt="x 8"><form ACTION=/save?id=12&amp;tag=Red%20Fox></form>`, "img,u-9.png,save,12,Red Fox,Red,Fox"},
		{`<input type=hidden name=k value="4"><option value='5'>6</option><button value="7">8</button><li value="9">`, "4,5"},
		{`<!-- <a href="/c/1"> --><script>"<a href='/s/2'>"</script><style>a{background:url(/x/3)}</style><a href="/ok/4">`, "ok,4"},
		{`<a href="/a/1">x</a><a href="/a/2`, "a,1"},
		{`<a href="/a/1">x</a><a href="/a/2"`, "a,1"},
		{`<a href="/a/1"><a href="/a/1"><input value="1">`, "a,1"},
	} {
		if got := objectValuesFrom([]byte(tc.body), "text/html"); strings.Join(got, ",") != tc.want {
			t.Fatalf("html %q: %v want %s", tc.body, got, tc.want)
		}
	}
	if got := objectValuesFrom([]byte(`<input value="3"> 4`), "application/xhtml+xml"); strings.Join(got, ",") != "3" {
		t.Fatalf("xhtml %v", got)
	}
	if got := objectValuesFrom([]byte(`<input value="3"> 4`), "text/plain"); strings.Join(got, ",") != "input,value,3,4" {
		t.Fatalf("plain text keeps word runs: %v", got)
	}
	// JSON 훑기: 키(이스케이프 따옴표 포함)는 빼고, 이스케이프는 풀고, 참·거짓·null 뒤에도 키·값 순서를 잃지 않는다.
	got = objectValuesFrom([]byte(`{"a\"key":{"inner":"v1"},"flag":true,"none":null,"arr":["v\u0032",-3.5e2,[false]],"x":"v3"}`), "application/json")
	if strings.Join(got, ",") != "v1,v2,-3.5e2,v3" {
		t.Fatalf("json scan %q", got)
	}
	if got := objectValuesFrom([]byte(`{"v":"`+strings.Repeat("x", MaxObjectValueBytes+1)+`"}`), "application/json"); len(got) != 0 {
		t.Fatalf("long value kept %d", len(got))
	}
	var many strings.Builder
	for i := 0; i < MaxObjectValuesPerMessage+10; i++ {
		many.WriteString(" v")
		many.WriteString(strings.Repeat("y", 1+i%50))
		many.WriteString(string(rune('a' + i%26)))
		many.WriteString(strings.Repeat("z", i/1300))
	}
	if got := objectValuesFrom([]byte(many.String()), "text/plain"); len(got) > MaxObjectValuesPerMessage {
		t.Fatalf("per-message cap %d", len(got))
	}
}

// 실행 기억 상한: 다 차면 새 값은 기억하지 않는다. 계정 수 상한.
func TestObjectValuesMemoryLimits(t *testing.T) {
	var m objectValues
	values := make([]string, 0, MaxObjectValues+5)
	for i := 0; i < MaxObjectValues+5; i++ {
		values = append(values, "v"+strings.Repeat("x", i%7)+string(rune('a'+i%26))+itoa(i))
	}
	var page [32]byte
	m.remember("http://owned.test:80", page, values, "acct-a", false, false)
	if len(m.seen) != MaxObjectValues {
		t.Fatalf("memory cap %d", len(m.seen))
	}
	if refs := m.crossAccountRefs("http://owned.test:80", []string{values[len(values)-1]}, "acct-b"); len(refs) != 0 {
		t.Fatal("value past the cap remembered")
	}
	if refs := m.crossAccountRefs("http://owned.test:80", []string{values[0]}, "acct-b"); strings.Join(refs, ",") != "acct-a" {
		t.Fatalf("remembered value lost %v", refs)
	}
	// 관찰 하나에 싣는 계정 판 상한: 조각마다 처음 출처 계정이 다르면 상한까지만.
	var n objectValues
	var components []string
	for i := 0; i < MaxURLValueAccountRefs+3; i++ {
		v := "value-" + itoa(i)
		n.remember("", page, []string{v}, "acct-"+itoa(i), false, false)
		components = append(components, v)
	}
	if refs := n.crossAccountRefs("", components, "other"); len(refs) != MaxURLValueAccountRefs {
		t.Fatalf("refs cap %d", len(refs))
	}
	// 같은 페이지 계정·요청 URL 계정 수 상한.
	for i := 0; i < MaxObjectValueAccounts+3; i++ {
		n.remember("", page, []string{"value-0"}, "seen-"+itoa(i), false, false)
		n.remember("", page, []string{"value-0"}, "asked-"+itoa(i), false, true)
	}
	if src := n.seen[objectValueKey("", "value-0")]; src.first != "acct-0" || len(src.samePage) != MaxObjectValueAccounts ||
		len(src.requestedBy) != MaxObjectValueAccounts || len(src.requestedPage) != len(src.requestedBy) {
		t.Fatalf("accounts cap first=%s same=%d asked=%d pages=%d", src.first, len(src.samePage), len(src.requestedBy), len(src.requestedPage))
	}
	// 목록이 넘친 값은 누구의 근거도 아니다(걸렀어야 할 계정을 모름).
	if refs := n.crossAccountRefs("", []string{"value-0"}, "other"); len(refs) != 0 {
		t.Fatalf("saturated value refs %v", refs)
	}
	if refs := n.crossAccountRefs("", []string{"value-1"}, "other"); len(refs) != 1 {
		t.Fatalf("unsaturated value refs %v", refs)
	}
}

// 동찬님 #1127 P2: 미룬 출처 메뉴 낱말을 A 뒤 B0~B8 아홉 계정이 서로 다른 자기 페이지에서 보면, seenBy에 못 들어간 B8도
// 그 값을 A의 근거로 싣지 않는다(제품은 시험 계정 16개까지).
func TestObjectValuesDeferredSeenByOverflowNinthAccount(t *testing.T) {
	var n objectValues
	pageOf := func(name string) [sha256.Size]byte { return sha256.Sum256([]byte(name)) }
	n.remember("", pageOf("anon /contributions"), []string{"contributions"}, "", true, true) // 세션 없는 요청 URL, 302
	n.remember("", pageOf("A /dashboard"), []string{"contributions"}, "A", false, false)     // A 응답이 출처를 정함(미룸)
	for i := 0; i <= MaxObjectValueAccounts; i++ {
		b := "B" + itoa(i)
		n.remember("", pageOf(b+" /page-"+itoa(i)), []string{"contributions"}, b, false, false)
		if refs := n.crossAccountRefs("", []string{"contributions"}, b); len(refs) != 0 {
			t.Fatalf("account %s saw its own menu, but cross-account refs = %v", b, refs)
		}
	}
	// 넘치기 전 계정도 그대로 빠지고, 값을 보지 않은 다른 계정에도 근거가 되지 않는다.
	if refs := n.crossAccountRefs("", []string{"contributions"}, "C"); len(refs) != 0 {
		t.Fatalf("saturated value refs for unseen account %v", refs)
	}
}

// 요청 키를 모르는 판정(0)은 같은 요청인지 알 수 없어, 그 계정이 앞서 URL에 실은 값을 늘 뺀다.
func TestObjectValuesRepeatNeedsRequestKey(t *testing.T) {
	var m objectValues
	var unknown [sha256.Size]byte
	m.remember("", sha256.Sum256([]byte("A /orders")), []string{"order-7"}, "A", false, false)
	m.remember("", unknown, []string{"order-7"}, "B", false, true)
	if refs := m.crossAccountRefs("", []string{"order-7"}, "B"); len(refs) != 0 {
		t.Fatalf("value from B's earlier URL counted without a request key: %v", refs)
	}
	if refs := m.crossAccountRefs("", []string{"order-7"}, "C"); strings.Join(refs, ",") != "A" {
		t.Fatalf("A's value lost for another account: %v", refs)
	}
}

func itoa(i int) string { return strconv.Itoa(i) }

// 모델 로그인 시도는 값 기억에 넣지 않는다: 세션 없이 나가는 로그인 본문의 아이디가 '세션 없는 값'이 되면 그 아이디로 객체를
// 고르는 URL을 셀 수 없다.
func TestObjectValuesSkipLoginAttempts(t *testing.T) {
	var m objectValues
	login := HTTPObservation{ForwardAttempted: true, RequestURLDigest: "d", LoginAttempt: &LoginAttemptObservation{Outcome: "succeeded"}}
	m.observe(&login, objectTraffic{modelRequest: true, anonymous: true, requestUsable: true, request: []byte(`{"username":"name1"}`), urlComponents: []string{"users", "login"}})
	if len(m.seen) != 0 {
		t.Fatalf("login traffic remembered: %d", len(m.seen))
	}
	me := HTTPObservation{ForwardAttempted: true, RequestURLDigest: "d"}
	m.observe(&me, objectTraffic{modelRequest: true, accountRef: "acct-a", responseUsable: true, response: []byte(`{"data":{"username":"name1"}}`), responseType: "application/json", urlComponents: []string{"me"}})
	b := HTTPObservation{ForwardAttempted: true, RequestURLDigest: "d2"}
	m.observe(&b, objectTraffic{modelRequest: true, accountRef: "acct-b", urlComponents: []string{"users", "v1", "name1"}})
	if strings.Join(b.URLValueAccountRefs, ",") != "acct-a" {
		t.Fatalf("value from A's identity response not counted: %v", b.URLValueAccountRefs)
	}
	// 프로그램 요청·보내지 않은 요청·URL digest 없는 요청은 기억하지도 싣지도 않는다.
	for _, tc := range []struct {
		obs HTTPObservation
		t   objectTraffic
	}{
		{HTTPObservation{ForwardAttempted: true, RequestURLDigest: "d"}, objectTraffic{accountRef: "acct-b", urlComponents: []string{"name1"}}},
		{HTTPObservation{RequestURLDigest: "d"}, objectTraffic{modelRequest: true, accountRef: "acct-b", urlComponents: []string{"name1"}}},
		{HTTPObservation{ForwardAttempted: true}, objectTraffic{modelRequest: true, accountRef: "acct-b", urlComponents: []string{"name1"}}},
	} {
		obs := tc.obs
		m.observe(&obs, tc.t)
		if len(obs.URLValueAccountRefs) != 0 {
			t.Fatalf("refs on %+v", tc)
		}
	}
}

// 큰 응답의 값 뽑기 할당(#1111 이동찬 P2): 같은 낱말이 반복되는 2 MiB 응답도 매치를 한꺼번에 모으지 않는다. 고른 값은
// 앞 MaxObjectValueScanBytes 안에서만 나온다.
func TestObjectValuesFromLargeRepetitiveBodyAllocation(t *testing.T) {
	const size = 2 << 20
	tail := "tailmarker"
	repeat := func(unit string) []byte {
		return []byte(strings.Repeat(unit, size/len(unit)))
	}
	for _, tc := range []struct {
		name, contentType string
		body              []byte
	}{
		{"html links", "text/html", append(repeat(`<a href="/a">b</a> `), (`<a href="/` + tail + `">`)...)},
		{"html text", "text/html", append(repeat("a "), tail...)},
		{"json array", "application/json", []byte(`[` + strings.Repeat(`"a",`, size/4) + `"` + tail + `"]`)},
		{"json long string", "application/json", []byte(`{"v":"` + strings.Repeat("a ", size/2) + tail + `"}`)},
		{"form", "application/x-www-form-urlencoded", append(repeat("k=a&"), ("k=" + tail)...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// 할당은 프로세스 전체 값이라 다른 시험 고루틴이 끼어들 수 있다. 세 번 재서 가장 작은 값을 본다.
			var got []string
			allocated := uint64(1 << 62)
			for range 3 {
				var before, after runtime.MemStats
				runtime.GC()
				runtime.ReadMemStats(&before)
				got = objectValuesFrom(tc.body, tc.contentType)
				runtime.ReadMemStats(&after)
				allocated = min(allocated, after.TotalAlloc-before.TotalAlloc)
			}
			t.Logf("allocated %d bytes, values %d", allocated, len(got))
			// 반복 낱말은 새로 만들지 않으므로 본문 크기와 상관없이 작다(고치기 전 html 2 MiB 한 번에 약 145 MB).
			if allocated > 64<<10 {
				t.Fatalf("allocated %d bytes for a %d byte body", allocated, len(tc.body))
			}
			if containsString(got, tail) {
				t.Fatal("value past the scan cap remembered")
			}
			if tc.name == "html text" {
				// HTML 본문 글자는 값이 아니다.
				if len(got) != 0 {
					t.Fatalf("html text values %v", got)
				}
			} else if !containsString(got, "a") {
				t.Fatalf("leading value lost: %v", got)
			}
		})
	}
}

// 질의에 URL 인코딩된 보호 값이 있으면 digest를 비운다(#1111 이동찬 P2). digest가 비면 관찰에 계정 판도 싣지 않는다.
func TestRequestURLDigestSkipsEncodedProtectedQuery(t *testing.T) {
	c := &Call{e: &Execution{cfg: Config{HeaderMode: HeaderTestAccountPassthrough, PasswordResponse: PasswordResponseModelVisible}, secrets: [][]byte{[]byte("secret123"), []byte("rep 7")}}}
	for _, raw := range []string{"/x?q=secret123", "/x?q=%73ecret123", "/x?q=%2573ecret123", "/x?q=rep+7", "/x?q=rep%207", "/s%65cret123/x"} {
		u, err := url.Parse("http://owned.test" + raw)
		if err != nil {
			t.Fatal(err)
		}
		if d := c.requestURLDigest(u); d != "" {
			t.Fatalf("%s: protected value digested", raw)
		}
	}
	u, _ := url.Parse("http://owned.test/x?q=%73afe1")
	if c.requestURLDigest(u) == "" {
		t.Fatal("ordinary encoded query dropped")
	}
	var m objectValues
	var page [32]byte
	m.remember("http://owned.test:80", page, []string{"secret123"}, "acct-a", false, false)
	obs := HTTPObservation{ForwardAttempted: true}
	m.observe(&obs, objectTraffic{modelRequest: true, accountRef: "acct-b", origin: "http://owned.test:80", urlComponents: []string{"secret123"}})
	if len(obs.URLValueAccountRefs) != 0 {
		t.Fatalf("refs kept without digest: %v", obs.URLValueAccountRefs)
	}
}

// raw-text 요소는 진짜 닫는 태그(이름 뒤 '>'·공백·'/', 대소문자 무시)에서만 끝난다(#1123 이동찬 P2). '</scripture>'처럼 이름이
// 이어지는 것은 스크립트 글자라 그 안의 링크 모양 글자는 값이 아니다.
func TestObjectValuesFromHTMLRawTextEndNeedsBoundary(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want, not  []string
	}{
		{"review repro", `<script>const x="</scripture><a href=\"/allocations/77\">";</script><a href="/ok/2">`, []string{"ok", "2"}, []string{"77", "allocations"}},
		{"style prefix", `<style>p{}</styles><a href="/x/71"></style><a href="/ok/3">`, []string{"3"}, []string{"71"}},
		{"textarea prefix", `<textarea></textarea2><a href="/x/72"></textarea><a href="/ok/4">`, []string{"4"}, []string{"72"}},
		{"title prefix", `<title></titlex><a href="/x/73"></title><a href="/ok/5">`, []string{"5"}, []string{"73"}},
		{"upper-case closer with space", `<SCRIPT>x</SCRIPT ><a href="/ok/6">`, []string{"6"}, nil},
		{"closer with slash", `<script>x</script/><a href="/ok/7">`, []string{"7"}, nil},
		{"closer with tab", "<style>x</STYLE\t><a href=\"/ok/8\">", []string{"8"}, nil},
		{"truncated closer", `<script>x</script`, nil, []string{"script"}},
	} {
		got := objectValuesFrom([]byte(tc.body), "text/html")
		for _, w := range tc.want {
			if !containsString(got, w) {
				t.Fatalf("%s: %q 빠짐: %v", tc.name, w, got)
			}
		}
		for _, n := range tc.not {
			if containsString(got, n) {
				t.Fatalf("%s: %q 들어감: %v", tc.name, n, got)
			}
		}
	}
}

// 태그 하나에 고른 속성이 아주 많아도 임시 보관이 늘지 않는다(#1123 이동찬 P2 재현: `<a` 뒤 ` href="/a"` 50,000개, 고치기 전 할당
// 8,770,336바이트). 닫는 '>'가 없으면 지금처럼 그 태그를 버린다.
func TestObjectValuesFromHTMLLongTagAllocation(t *testing.T) {
	attrs := strings.Repeat(` href="/a"`, 50_000)
	for _, tc := range []struct {
		name string
		body []byte
		want []string
	}{
		{"closed", []byte(`<a` + attrs + `>`), []string{"a"}},
		{"unclosed", []byte(`<a` + attrs), nil},
	} {
		var got []string
		allocated := uint64(1 << 62)
		for range 3 {
			var before, after runtime.MemStats
			runtime.GC()
			runtime.ReadMemStats(&before)
			got = objectValuesFrom(tc.body, "text/html")
			runtime.ReadMemStats(&after)
			allocated = min(allocated, after.TotalAlloc-before.TotalAlloc)
		}
		t.Logf("%s: allocated %d bytes, values %v", tc.name, allocated, got)
		if allocated > 64<<10 {
			t.Fatalf("%s: allocated %d bytes for a %d byte tag", tc.name, allocated, len(tc.body))
		}
		if len(got) != len(tc.want) || (len(tc.want) > 0 && got[0] != tc.want[0]) {
			t.Fatalf("%s: values %v", tc.name, got)
		}
	}
	// 상한 안의 속성은 그대로 고르고, 상한 뒤 속성은 버린다(놓치는 쪽).
	head := strings.Repeat(` href="/a"`, htmlMaxTagPicks-1)
	if got := objectValuesFrom([]byte(`<a`+head+` href="/k/91">`), "text/html"); !containsString(got, "91") {
		t.Fatalf("상한 안 속성 빠짐: %v", got)
	}
	if got := objectValuesFrom([]byte(`<a`+head+` href="/a" href="/k/92">`), "text/html"); containsString(got, "92") {
		t.Fatalf("상한 뒤 속성 고름: %v", got)
	}
}
