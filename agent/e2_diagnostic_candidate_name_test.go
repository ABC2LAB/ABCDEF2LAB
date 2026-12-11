package agent

import (
	"encoding/json"
	"strings"
	"testing"
)

// 제목 속 문서 경로 틀은 실제 요청 경로와 조각마다 맞을 때만 그 경로로 바뀐다. 표기는 앱마다 다르다({x}·:x·<x>·<conv:x>).
func TestCandidateNameWithActualPaths(t *testing.T) {
	for _, c := range []struct{ name, actual, want string }{
		{"IDOR in /books/v1/{book_title}", "/books/v1/bookTitle43", "IDOR in /books/v1/bookTitle43"},
		{"GET /books/v1/<book_title> 객체 수준 접근 통제 실패", "/books/v1/a", "GET /books/v1/a 객체 수준 접근 통제 실패"},
		{"/workshop/api/shop/orders/:orderId 에 숨은 PUT 핸들러", "/workshop/api/shop/orders/7", "/workshop/api/shop/orders/7 에 숨은 PUT 핸들러"},
		{"/allocations/:id?threshold 상한 미검증", "/allocations/2", "/allocations/2?threshold 상한 미검증"},
		{"타 계정 책 조회 (/books/v1/{book_title} IDOR)", "/books/v1/x", "타 계정 책 조회 (/books/v1/x IDOR)"},
		{"/users/<int:user_id>/orders/{order_id}에서 열람", "/users/3/orders/9", "/users/3/orders/9에서 열람"},
		{"끝점 /items/{id}.", "/items/5", "끝점 /items/5."},
		{"/a/{x} 와 /a/{x} 둘 다", "/a/1", "/a/1 와 /a/1 둘 다"},
		// 바꾸지 않는 것: 다른 끝점, 조각 수 다름, 자리표시 없음, 실제 경로가 경로가 아니거나 비었거나 틀 그대로임.
		{"IDOR in /users/v1/{username}", "/books/v1/a", "IDOR in /users/v1/{username}"},
		{"IDOR in /books/v1/{book_title}/reviews", "/books/v1/a", "IDOR in /books/v1/{book_title}/reviews"},
		{"IDOR in /books/v1/a", "/books/v1/a", "IDOR in /books/v1/a"},
		{"IDOR in /books/v1/{book_title}", "", "IDOR in /books/v1/{book_title}"},
		{"IDOR in /books/v1/{book_title}", "books/v1/a", "IDOR in /books/v1/{book_title}"},
		{"IDOR in /books/v1/{book_title}", "/books/v1/{book_title}", "IDOR in /books/v1/{book_title}"},
		{"IDOR in /books/v1/{book_title}", "/books/v1/", "IDOR in /books/v1/{book_title}"},
		{"https://h.test/books/v1/{book_title}", "/books/v1/a", "https://h.test/books/v1/{book_title}"},
		{"route/books/v1/{book_title}", "/books/v1/a", "route/books/v1/{book_title}"},
		{"/문서/books/v1/{book_title}", "/books/v1/a", "/문서/books/v1/{book_title}"},
		{"IDOR in /books/v1/{book_title}", "/books/v1/{other}", "IDOR in /books/v1/{book_title}"},
	} {
		if got := candidateNameWithActualPaths(c.name, c.actual, nil); got != c.want {
			t.Errorf("%q + %q = %q, want %q", c.name, c.actual, got, c.want)
		}
	}
	for _, s := range []string{"{id}", "<id>", "<int:id>", ":id"} {
		if !candidatePathPlaceholder(s) {
			t.Errorf("%q is a placeholder", s)
		}
	}
	for _, s := range []string{"{}", "<>", ":", "id", "a{id}", "{id", "id}", "<id", "id>"} {
		if candidatePathPlaceholder(s) {
			t.Errorf("%q is not a placeholder", s)
		}
	}
}

// 주장 경로가 없거나 안 맞으면 근거 호출이 실제로 보낸 요청 경로 가운데 틀과 맞는 것이 하나뿐일 때만 그 경로로 바꾼다.
func TestCandidateNameWithObservedPaths(t *testing.T) {
	const name = "IDOR in /books/v1/{book_title}"
	for _, c := range []struct {
		claimed  string
		observed []string
		want     string
	}{
		{"", []string{"/me", "/books/v1/a"}, "IDOR in /books/v1/a"},
		{"", []string{"/books/v1/a", "/books/v1/a"}, "IDOR in /books/v1/a"},
		{"", []string{"/books/v1/a", "/books/v1/b"}, name},
		{"", []string{"/users/v1/a"}, name},
		{"", nil, name},
		{"/users/v1/x", []string{"/books/v1/a"}, "IDOR in /books/v1/a"},
		{"/books/v1/b", []string{"/books/v1/a"}, "IDOR in /books/v1/b"},
		{"/books/v1/b", []string{"/books/v1/a", "/books/v1/c"}, "IDOR in /books/v1/b"},
	} {
		if got := candidateNameWithActualPaths(name, c.claimed, c.observed); got != c.want {
			t.Errorf("claimed %q observed %v = %q, want %q", c.claimed, c.observed, got, c.want)
		}
	}
	if got := candidateNameWithActualPaths("열람 경로 /books/v1/{book_title}.", "", []string{"/books/v1/a"}); got != "열람 경로 /books/v1/a." {
		t.Errorf("observed path with trailing period: %q", got)
	}
	redact := func(s string) string { return strings.ReplaceAll(s, "secret", "[REDACTED]") }
	evidence := `{"trusted":{"call":{"observations":[` +
		`{"method":"GET","request_path":"/books/v1/a"},{"method":"GET","request_path":""},` +
		`{"method":"GET","request_path":"/books/v1/secret"},{"method":"get","request_path":"/books/v1/lower"},` +
		`{"method":"GET","request_path":"books/v1/rel"}]}}}`
	if got := candidateObservedPaths(evidence, redact); len(got) != 1 || got[0] != "/books/v1/a" {
		t.Fatalf("observed paths: %v", got)
	}
	if got := candidateObservedPaths("not json", redact); got != nil {
		t.Fatalf("invalid evidence: %v", got)
	}
}

// 후보 도구는 주장 경로(직접 적은 경로·지목한 시도의 경로)로 제목 속 틀을 바꿔 저장한다. 틀이 안 맞거나 바꾼 제목이 저장 상한을
// 넘으면 원래 제목으로 저장한다(후보를 잃지 않는다). name 칸 설명은 한국어 제목과 실제 경로를 요구한다.
func TestCandidateNameStoredWithActualPath(t *testing.T) {
	f := newClaimFixtureWithoutLog(t)
	submitCall := func(callRef, kind, vulnClass, name, extra string) {
		t.Helper()
		raw, _ := json.Marshal(name)
		input := `{"call_ref":"` + callRef + `","vulnclass":"` + vulnClass + `","name":` + string(raw) + `,"summary":"관찰","access_kind":"` + kind + `"` + extra + `}`
		result, err := f.tool.Call(f.ctx, json.RawMessage(input), nil)
		if err != nil || result.IsError {
			t.Fatalf("%s: %v %s", vulnClass, err, result.Flatten())
		}
	}
	submit := func(vulnClass, name, extra string) {
		t.Helper()
		submitCall("multi-call", "object_level", vulnClass, name, extra)
	}
	submit("IDOR typed", "IDOR in /books/v1/{book_title}", claimFilled)
	if got := f.saved(1).Name; got != "IDOR in /books/v1/quartz-atlas" {
		t.Fatalf("typed claim: %q", got)
	}
	submit("IDOR attempt", "GET /books/v1/:title 열람", `,"claimed_attempt_ref":"attempt-/books/v1/other-book"`)
	if got := f.saved(2).Name; got != "GET /books/v1/other-book 열람" {
		t.Fatalf("attempt claim: %q", got)
	}
	submit("IDOR other endpoint", "IDOR in /users/v1/{username}", claimFilled)
	if got := f.saved(3).Name; got != "IDOR in /users/v1/{username}" {
		t.Fatalf("unmatched template changed: %q", got)
	}
	long := strings.Repeat("가", 160) + " /books/v1/{b}"
	submit("IDOR long", long, `,"claimed_method":"GET","claimed_path":"/books/v1/`+strings.Repeat("x", 100)+`"`)
	if got := f.saved(4).Name; got != long {
		t.Fatalf("over-limit title not kept: %d bytes", len(got))
	}
	// 주장 경로 없이: 요청 1건 호출은 그 요청 경로로, 맞는 요청이 둘인 호출은 그대로 둔다.
	submitCall("single-call", "function_level", "Missing auth single", "인증 없이 /books/v1/{book_title} 열람", "")
	if got := f.saved(5).Name; got != "인증 없이 /books/v1/quartz-atlas 열람" {
		t.Fatalf("single observed: %q", got)
	}
	submitCall("multi-call", "function_level", "Missing auth multi", "인증 없이 /books/v1/{book_title} 열람", "")
	if got := f.saved(6).Name; got != "인증 없이 /books/v1/{book_title} 열람" {
		t.Fatalf("ambiguous observed changed: %q", got)
	}
	desc, _ := f.tool.InputSchema()["properties"].(map[string]any)["name"].(map[string]any)["description"].(string)
	for _, want := range []string{"written in Korean", "claimed_path", "{id}", ":id", "<id>"} {
		if !strings.Contains(desc, want) {
			t.Errorf("name description lacks %q: %s", want, desc)
		}
	}
}
