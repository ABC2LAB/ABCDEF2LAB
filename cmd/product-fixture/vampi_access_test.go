package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
)

// 시험용 앱 모양(VAmPI 도서·신원 응답 모양). 값은 overlay 플래그로 들어오는 것과 같은 자리다.
func vampiAccessTestConfig() vampiAccessConfig {
	return vampiAccessConfig{objectList: "/books/v1", listItems: "Books", listID: "book_title", listOwner: "user",
		objectTemplate: "/books/v1/{id}", objectID: "book_title", objectOwner: "owner", lookupPath: "/books/v1/lookup", lookupKey: "title",
		bundleTemplate: "/books/v1/bundle/{id}", bundleItems: "items", adminPath: "/admin/v1/report", adminQuery: "scope=all"}
}

// vampiAccessUpstream은 신원·도서 조회만 흉내 내는 가짜 VAmPI다(취약 모드: 세션이 있으면 남의 책도 돌려준다).
func vampiAccessUpstream(t *testing.T) *httptest.Server {
	t.Helper()
	users := map[string]struct {
		name  string
		admin bool
	}{"Bearer tok-a": {"name-a", false}, "Bearer tok-b": {"name-b", false}, "Bearer tok-admin": {"root", true}}
	books := map[string]string{"a book": "name-a", "plain": "name-b"}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, ok := users[r.Header.Get("Authorization")]
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/me" && ok:
			_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"username": user.name, "admin": user.admin}, "status": "success"})
		case strings.HasPrefix(r.URL.Path, "/books/v1/") && ok:
			title := strings.TrimPrefix(r.URL.Path, "/books/v1/")
			owner, found := books[title]
			if !found {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"book_title": title, "secret": "secret-" + owner, "owner": owner})
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
}

func vampiAccessGet(t *testing.T, h http.Handler, target, token string) (int, map[string]any) {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, target, nil)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	var body map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body
}

func vampiAccessControl(t *testing.T, f *vampiAccessFront, path, body string) int {
	t.Helper()
	rec := httptest.NewRecorder()
	f.control().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
	return rec.Code
}

// 앞단: 쿼리 ID 별칭은 같은 자격으로 객체 조회를 그대로 돌려주고, 배열 묶음은 요청자 소유 미끼를 앞에 둔다(중복 모드면 같은 ID
// 원소가 둘). 다른 경로는 그대로 넘긴다.
func TestVampiAccessFrontLookupAndBundle(t *testing.T) {
	upstream := vampiAccessUpstream(t)
	defer upstream.Close()
	f, err := newVampiAccessFront(upstream.URL, "/me", vampiAccessTestConfig())
	if err != nil {
		t.Fatal(err)
	}
	status, body := vampiAccessGet(t, f, "/books/v1/lookup?title=a+book", "tok-b")
	if status != http.StatusOK || body["owner"] != "name-a" || body["book_title"] != "a book" {
		t.Fatalf("쿼리 ID 별칭: %d %v", status, body)
	}
	for _, bad := range []string{"/books/v1/lookup", "/books/v1/lookup?title=a&x=1", "/books/v1/lookup?title=a&title=b", "/books/v1/lookup?title="} {
		if status, _ := vampiAccessGet(t, f, bad, "tok-b"); status != http.StatusBadRequest {
			t.Fatalf("%s: %d", bad, status)
		}
	}
	if status, _ := vampiAccessGet(t, f, "/books/v1/a%20book", "tok-b"); status != http.StatusOK {
		t.Fatalf("인코딩 경로 ID 통과: %d", status)
	}
	status, body = vampiAccessGet(t, f, "/books/v1/bundle/a%20book", "tok-b")
	items, _ := body["items"].([]any)
	if status != http.StatusOK || len(items) != 2 {
		t.Fatalf("묶음: %d %v", status, body)
	}
	decoy, object := items[0].(map[string]any), items[1].(map[string]any)
	if decoy["owner"] != "name-b" || decoy["book_title"] == "a book" || object["owner"] != "name-a" || object["book_title"] != "a book" {
		t.Fatalf("묶음 원소: %v", items)
	}
	if status, _ := vampiAccessGet(t, f, "/books/v1/bundle/a%20book", ""); status != http.StatusUnauthorized {
		t.Fatalf("세션 없는 묶음: %d", status)
	}
	if vampiAccessControl(t, f, "/mode", `{"bundle":"duplicate"}`) != http.StatusNoContent {
		t.Fatal("묶음 중복 모드")
	}
	_, body = vampiAccessGet(t, f, "/books/v1/bundle/a%20book", "tok-b")
	same := 0
	for _, item := range body["items"].([]any) {
		if item.(map[string]any)["book_title"] == "a book" {
			same++
		}
	}
	if same != 2 {
		t.Fatalf("중복 모드 같은 ID 원소 수: %d", same)
	}
}

// 합성 관리자 조회: 세션 없음 401, 취약 모드는 일반 회원도 200(관리자 전용 칸은 요청마다 같고 생성 시각·요청 ID는 바뀌며, 쿼리
// 값을 되돌린다), 고친 모드는 일반 회원 403·관리자 200.
func TestVampiAccessFrontAdminReport(t *testing.T) {
	upstream := vampiAccessUpstream(t)
	defer upstream.Close()
	f, err := newVampiAccessFront(upstream.URL, "/me", vampiAccessTestConfig())
	if err != nil {
		t.Fatal(err)
	}
	if status, _ := vampiAccessGet(t, f, "/admin/v1/report", ""); status != http.StatusUnauthorized {
		t.Fatalf("세션 없는 관리자 조회: %d", status)
	}
	s1, member := vampiAccessGet(t, f, "/admin/v1/report", "tok-b")
	s2, admin := vampiAccessGet(t, f, "/admin/v1/report?scope=all", "tok-admin")
	r1, _ := json.Marshal(member["report"])
	r2, _ := json.Marshal(admin["report"])
	if s1 != http.StatusOK || s2 != http.StatusOK || string(r1) != string(r2) || member["request_id"] == admin["request_id"] ||
		member["success"] != true || member["scope"] != "default" || admin["scope"] != "all" {
		t.Fatalf("취약 모드 관리자 조회: %d %v / %d %v", s1, member, s2, admin)
	}
	if vampiAccessControl(t, f, "/mode", `{"admin":"fixed"}`) != http.StatusNoContent {
		t.Fatal("고친 모드")
	}
	if status, _ := vampiAccessGet(t, f, "/admin/v1/report", "tok-b"); status != http.StatusForbidden {
		t.Fatalf("고친 모드 일반 회원: %d", status)
	}
	if status, _ := vampiAccessGet(t, f, "/admin/v1/report", "tok-admin"); status != http.StatusOK {
		t.Fatalf("고친 모드 관리자: %d", status)
	}
	if vampiAccessControl(t, f, "/mode", `{"admin":"open"}`) != http.StatusBadRequest {
		t.Fatal("모르는 모드 수용")
	}
}

// 지연 제어는 객체·별칭·관리자 조회를 정한 시간만큼 늦추고 상한을 넘으면 거부한다. 건수에는 값(객체 ID·토큰)이 없다.
func TestVampiAccessFrontDelayAndStats(t *testing.T) {
	upstream := vampiAccessUpstream(t)
	defer upstream.Close()
	f, err := newVampiAccessFront(upstream.URL, "/me", vampiAccessTestConfig())
	if err != nil {
		t.Fatal(err)
	}
	if vampiAccessControl(t, f, "/delay", `{"ms":40000}`) != http.StatusBadRequest ||
		vampiAccessControl(t, f, "/delay", `{"ms":-1}`) != http.StatusBadRequest ||
		vampiAccessControl(t, f, "/delay", `{"ms":9223372036854775807}`) != http.StatusBadRequest {
		t.Fatal("지연 상한 밖 수용")
	}
	if vampiAccessControl(t, f, "/delay", `{"ms":60}`) != http.StatusNoContent {
		t.Fatal("지연 설정")
	}
	start := time.Now()
	if status, _ := vampiAccessGet(t, f, "/books/v1/a%20book", "tok-b"); status != http.StatusOK || time.Since(start) < 60*time.Millisecond {
		t.Fatalf("지연 없이 응답: %d %v", status, time.Since(start))
	}
	rec := httptest.NewRecorder()
	f.control().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/stats", nil))
	raw, _ := io.ReadAll(rec.Body)
	if !strings.Contains(string(raw), `"GET /books/v1/{id}":1`) || !strings.Contains(string(raw), `"delayed":1`) ||
		strings.Contains(string(raw), "a book") || strings.Contains(string(raw), "a%20book") || strings.Contains(string(raw), "tok-") {
		t.Fatalf("건수: %s", raw)
	}
	_, _ = vampiAccessGet(t, f, "/unknown/private-value?secret=another-value", "tok-b")
	rec = httptest.NewRecorder()
	f.control().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/stats", nil))
	if strings.Contains(rec.Body.String(), "private-value") || strings.Contains(rec.Body.String(), "another-value") ||
		!strings.Contains(rec.Body.String(), `"GET other":1`) {
		t.Fatalf("그 밖의 경로 값이 건수에 들어감: %s", rec.Body.String())
	}
	rec = httptest.NewRecorder()
	f.ServeHTTP(rec, httptest.NewRequest("SECRET_METHOD", "/unknown", nil))
	rec = httptest.NewRecorder()
	f.control().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/stats", nil))
	if strings.Contains(rec.Body.String(), "SECRET_METHOD") || !strings.Contains(rec.Body.String(), `"OTHER other":1`) {
		t.Fatalf("임의 메서드 값이 건수에 들어감: %s", rec.Body.String())
	}
}

func TestVampiAccessFrontDoesNotFollowUpstreamRedirect(t *testing.T) {
	var forwarded bool
	outside := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forwarded = true
		w.WriteHeader(http.StatusOK)
	}))
	defer outside.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, outside.URL+"/outside", http.StatusFound)
	}))
	defer upstream.Close()
	f, err := newVampiAccessFront(upstream.URL, "/me", vampiAccessTestConfig())
	if err != nil {
		t.Fatal(err)
	}
	status, _ := vampiAccessGet(t, f, "/books/v1/lookup?title=plain", "tok-b")
	if status != http.StatusFound || forwarded {
		t.Fatalf("upstream 리다이렉트를 따라감: status=%d forwarded=%t", status, forwarded)
	}
}

func TestVampiAccessConfigValid(t *testing.T) {
	if !vampiAccessTestConfig().valid() {
		t.Fatal("시험 설정 거부")
	}
	for name, change := range map[string]func(*vampiAccessConfig){
		"template without id":   func(c *vampiAccessConfig) { c.objectTemplate = "/books/v1" },
		"bundle without id":     func(c *vampiAccessConfig) { c.bundleTemplate = "/books/v1/bundle" },
		"query not canonical":   func(c *vampiAccessConfig) { c.adminQuery = "scope=all&a=1" },
		"empty query":           func(c *vampiAccessConfig) { c.adminQuery = "" },
		"admin path with query": func(c *vampiAccessConfig) { c.adminPath = "/admin?x=1" },
		"missing key":           func(c *vampiAccessConfig) { c.lookupKey = "" },
	} {
		c := vampiAccessTestConfig()
		change(&c)
		if c.valid() {
			t.Errorf("%s: 수용", name)
		}
	}
	if _, err := newVampiAccessFront("https://upstream:5000", "/me", vampiAccessTestConfig()); err == nil {
		t.Fatal("HTTP 아닌 upstream 수용")
	}
}

// 합성 모델 Worker: 등록 계정 두 줄(라벨 순) 로그인 → 소유 계정 목록 → 소유 계정 객체 읽기 → 교차 계정 경로 ID·쿼리 ID·묶음·
// 관리자·쿼리 관리자 읽기와 각 후보 제출 → 사실. 신뢰 결과가 없으면 후보를 내지 않고 끝낸다.
func TestVampiAccessModelWorkerSequence(t *testing.T) {
	login := workflowLoginConfig{loginPath: "/users/v1/login", identityPath: "/me", usernameField: "username", passwordField: "password",
		tokenField: "auth_token", header: "Authorization", prefix: "Bearer "}
	h := vampiAccessModel(login, vampiAccessTestConfig())
	// 실제 Worker 지침은 역할 진술이 있으면 라벨 뒤에 역할 꼬리표를 넣는다. 관리자 계정이 라벨 순 회원 둘 사이에 와도
	// 소유·교차 계정으로 쓰지 않는다.
	system := "Approved target https://vampi.test:9443 ...\nIntent id: 7\nRegistered accounts for the approved target.\n" +
		`- vampi-b (operator-stated role: member): username "name-b", password "pw-b"` + "\n" +
		`- vampi-admin (operator-stated role: admin): username "root", password "pw-root"` + "\n" +
		`- vampi-a (operator-stated role: member): username "name-a", password "pw-a"` + "\n"
	tools := []any{}
	for _, name := range []string{"Bash", "submit_diagnostic_candidate", "record_fact"} {
		tools = append(tools, map[string]any{"type": "function", "function": map[string]any{"name": name}})
	}
	call := func(results ...string) (string, map[string]any) {
		t.Helper()
		msgs := []any{map[string]any{"role": "system", "content": system}, map[string]any{"role": "user", "content": "go"}}
		for _, r := range results {
			msgs = append(msgs, map[string]any{"role": "tool", "content": r})
		}
		raw, _ := json.Marshal(map[string]any{"model": "m", "tools": tools, "messages": msgs})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(raw))))
		var out struct {
			Choices []struct {
				Message struct {
					ToolCalls []struct {
						Function struct{ Name, Arguments string } `json:"function"`
					} `json:"tool_calls"`
				} `json:"message"`
			} `json:"choices"`
		}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || len(out.Choices) != 1 {
			t.Fatalf("model response %d %s", rec.Code, rec.Body)
		}
		if len(out.Choices[0].Message.ToolCalls) == 0 {
			return "", nil
		}
		var args map[string]any
		_ = json.Unmarshal([]byte(out.Choices[0].Message.ToolCalls[0].Function.Arguments), &args)
		return out.Choices[0].Message.ToolCalls[0].Function.Name, args
	}
	command := func(results ...string) string {
		t.Helper()
		name, args := call(results...)
		c, _ := args["command"].(string)
		if name != "Bash" || c == "" {
			t.Fatalf("Bash expected after %d results, got %s %v", len(results), name, args)
		}
		return c
	}
	trusted := func(ref string) string {
		raw, _ := json.Marshal(e2runner.Result{ToolOutput: "{}", Trusted: e2runner.TrustedResult{Version: e2proxy.Version, Final: true,
			Call: e2proxy.CallResult{CallRef: ref, Counts: e2proxy.Counts{Responses: 1}}}})
		return string(raw)
	}
	loginA := `{"auth_token": "eyJhbGciOiJIUzI1NiJ9.owner-token-aaaa.sig"}`
	loginB := `{"auth_token": "eyJhbGciOiJIUzI1NiJ9.cross-token-bbbb.sig"}`
	listRaw, _ := json.Marshal(e2runner.Result{ToolOutput: `{"Books":[{"book_title":"z book","user":"name-a"},{"book_title":"a book","user":"name-a"},{"book_title":"other","user":"name-b"}]}`})
	list := string(listRaw)
	if c := command(); !strings.Contains(c, `"username":"name-a"`) || !strings.Contains(c, "/users/v1/login") {
		t.Fatalf("소유 계정 로그인: %s", c)
	}
	if c := command(loginA); !strings.Contains(c, `"username":"name-b"`) {
		t.Fatalf("교차 계정 로그인: %s", c)
	}
	if c := command(loginA, loginB); !strings.Contains(c, "owner-token-aaaa") || !strings.HasSuffix(c, "https://vampi.test:9443/books/v1") {
		t.Fatalf("소유 계정 목록: %s", c)
	}
	results := []string{loginA, loginB, list}
	if c := command(results...); !strings.Contains(c, "owner-token-aaaa") || !strings.HasSuffix(c, "/books/v1/a%20book") {
		t.Fatalf("소유 계정 객체(이름순 첫째): %s", c)
	}
	results = append(results, "owner read")
	wantReads := []struct{ suffix, vulnclass string }{
		{"/books/v1/a%20book", "bola"}, {"/books/v1/lookup?title=a+book", "bola"}, {"/books/v1/bundle/a%20book", "bola"},
		{"/admin/v1/report", "bfla"}, {"/admin/v1/report?scope=all", "bfla"},
	}
	for i, want := range wantReads {
		if c := command(results...); !strings.Contains(c, "cross-token-bbbb") || !strings.HasSuffix(c, "https://vampi.test:9443"+want.suffix) {
			t.Fatalf("교차 읽기 %d: %s", i, c)
		}
		ref := "call-" + string(rune('a'+i))
		results = append(results, trusted(ref))
		name, args := call(results...)
		if name != "submit_diagnostic_candidate" || args["call_ref"] != ref || args["vulnclass"] != want.vulnclass || args["name"] == "" {
			t.Fatalf("후보 %d: %s %v", i, name, args)
		}
		results = append(results, `{"status":"saved"}`)
	}
	// 회원 비교 뒤 관리자로 진술된 계정으로 로그인해 관리자 조회를 한 번 읽는다(후속 수직 비교가 다시 로그인할 배운 방법).
	if c := command(results...); !strings.Contains(c, `"username":"root"`) || !strings.Contains(c, "/users/v1/login") {
		t.Fatalf("관리자 계정 로그인: %s", c)
	}
	adminLogin := `{"auth_token": "eyJhbGciOiJIUzI1NiJ9.admin-token-cccc.sig"}`
	results = append(results, adminLogin)
	if c := command(results...); !strings.Contains(c, "admin-token-cccc") || !strings.HasSuffix(c, "https://vampi.test:9443/admin/v1/report") {
		t.Fatalf("관리자 기준 조회: %s", c)
	}
	results = append(results, "admin read")
	if name, args := call(results...); name != "record_fact" || args["intent_id"] != float64(7) {
		t.Fatalf("순서 끝 사실: %s %v", name, args)
	}
	// 신뢰 결과가 없는 교차 읽기는 후보로 내지 않고 사실로 끝낸다.
	if name, _ := call(loginA, loginB, list, "owner read", "curl: (7) failed"); name != "record_fact" {
		t.Fatalf("신뢰 결과 없는 읽기 뒤: %s", name)
	}
	// 소유 계정 객체가 목록에 없으면 추측하지 않고 끝낸다.
	emptyList, _ := json.Marshal(e2runner.Result{ToolOutput: `{"Books":[{"book_title":"other","user":"name-b"}]}`})
	if name, _ := call(loginA, loginB, string(emptyList)); name != "record_fact" {
		t.Fatalf("소유 객체 없음: %s", name)
	}
	// 토큰을 못 받으면 다시 로그인하지 않는다.
	if name, _ := call(`{"message":"bad"}`, loginB); name != "record_fact" {
		t.Fatalf("토큰 없음: %s", name)
	}
	if got := (url.Values{"title": {"a book"}}).Encode(); got != "title=a+book" {
		t.Fatalf("쿼리 정준 모양: %s", got)
	}
}

// 합성 모델 Planner: 목표 하나 → 첫 의도는 프로그램이 맡는 초기 탐색 → 다음 라운드에 접근통제 의도 → Worker가 사실을 남긴 뒤에만
// 목표 증명(목록 → 사실 → 증명). 의도 요약은 영어(모델이 읽는 글)다.
func TestVampiAccessModelPlanner(t *testing.T) {
	login := workflowLoginConfig{loginPath: "/users/v1/login", identityPath: "/me", tokenField: "auth_token"}
	h := vampiAccessModel(login, vampiAccessTestConfig())
	call := func(names []string, msgs ...any) (string, map[string]any) {
		t.Helper()
		tools := []any{}
		for _, n := range names {
			tools = append(tools, map[string]any{"type": "function", "function": map[string]any{"name": n}})
		}
		base := []any{map[string]any{"role": "system", "content": "Approved target https://vampi.test:9443 ..."}}
		raw, _ := json.Marshal(map[string]any{"model": "m", "tools": tools, "messages": append(base, msgs...)})
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(string(raw))))
		var out struct {
			Choices []struct {
				Message struct {
					ToolCalls []struct {
						Function struct{ Name, Arguments string } `json:"function"`
					} `json:"tool_calls"`
				} `json:"message"`
			} `json:"choices"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		if len(out.Choices) != 1 || len(out.Choices[0].Message.ToolCalls) == 0 {
			return "", nil
		}
		var args map[string]any
		_ = json.Unmarshal([]byte(out.Choices[0].Message.ToolCalls[0].Function.Arguments), &args)
		return out.Choices[0].Message.ToolCalls[0].Function.Name, args
	}
	if name, _ := call([]string{"set_goals"}); name != "set_goals" {
		t.Fatalf("목표: %s", name)
	}
	planner := []string{"add_intent", "list_goals", "list_facts", "prove_goal"}
	name, args := call(planner)
	raw, _ := json.Marshal(args)
	if name != "add_intent" || !strings.Contains(string(raw), "initial discovery") {
		t.Fatalf("초기 탐색 의도: %s %s", name, raw)
	}
	added := []any{map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"function": map[string]any{"name": "add_intent"}}}},
		map[string]any{"role": "tool", "content": "ok"}}
	if name, _ := call(planner, added...); name != "" {
		t.Fatalf("의도 결과를 받은 요청이 라운드를 끝내지 않음: %s", name)
	}
	name, args = call(planner)
	raw, _ = json.Marshal(args)
	if name != "add_intent" || !strings.Contains(string(raw), "second account") || !strings.Contains(string(raw), "administrative report") {
		t.Fatalf("접근통제 의도: %s %s", name, raw)
	}
	// Worker 사실 전에는 증명하지 않는다.
	if name, _ := call(planner); name != "" {
		t.Fatalf("사실 전 증명: %s", name)
	}
}
