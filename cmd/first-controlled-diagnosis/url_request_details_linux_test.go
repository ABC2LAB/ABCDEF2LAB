package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/pathmask"
	"github.com/Autumn-27/artex/server"
)

func requestDetailsGet(t *testing.T, runsDir, path string) *httptest.ResponseRecorder {
	t.Helper()
	view := liveDataView(strings.SplitN(path, "?", 2)[0])
	if view == "" {
		t.Fatalf("요청 상세 경로가 아님: %s", path)
	}
	w := httptest.NewRecorder()
	serveLiveData(w, httptest.NewRequest(http.MethodGet, path, nil), runsDir, liveJob, view)
	return w
}

func requestsFixture(t *testing.T) string {
	t.Helper()
	runsDir, policy := liveRunFixture(t, func(add func(e2proxy.Event)) {
		for _, e := range targetRequestEvents() {
			add(e)
		}
	})
	// 시도별 화면용 경로: v3 원문(보낸 요청·거부된 요청), v3 원문 미기록(너무 김·보호 값), 이전 v2 가린 틀이 섞인 회차다.
	v3 := server.E2AttemptObservedDisplayVersion
	rows := []server.E2AttemptPatternRow{
		{AttemptID: strings.Repeat("a", 32), ObservedPath: "/api/users/123", DisplayVersion: v3},
		{AttemptID: strings.Repeat("b", 32), PathWithheld: server.E2PathWithheldTooLong, DisplayVersion: v3},
		{AttemptID: strings.Repeat("c", 32), ObservedPath: "/api/users/456", DisplayVersion: v3},
		{AttemptID: strings.Repeat("1", 32), PathPattern: "/api/{id}/login", DisplayVersion: 2},
		{AttemptID: strings.Repeat("3", 32), PathWithheld: server.E2PathWithheldProtected, DisplayVersion: v3},
	}
	var raw []byte
	for _, row := range rows {
		line, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		raw = append(append(raw, line...), '\n')
	}
	if err := os.WriteFile(filepath.Join(policy.StateDir, server.E2AttemptPatternsFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return runsDir
}

// 전체 기록은 쪽 단위로 보낸 요청만 저널 순서대로 한 번씩 주고, 건수는 e2-flow 대상 요청 내역(저널 몫)과 같다.
func TestE2RequestsPagesMatchFlowTargetRequests(t *testing.T) {
	runsDir := requestsFixture(t)
	flow := targetRequestsGet(t, runsDir, nil)
	journalSent := flow.Model + flow.Login + flow.Confirmation + flow.Unclassified
	var rows []e2RequestRow
	path := "/api/tasks/9/e2-flow/requests?limit=2"
	for pages := 0; ; pages++ {
		if pages > 10 {
			t.Fatal("쪽이 끝나지 않음")
		}
		w := requestDetailsGet(t, runsDir, path)
		var page e2RequestsPage
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &page) != nil || page.Format != e2RequestsViewFormat || len(page.Rows) > 2 {
			t.Fatalf("전체 기록 쪽 %d: %s", w.Code, w.Body.String())
		}
		if page.Total != journalSent {
			t.Fatalf("전체 기록 건수 %d, e2-flow 저널 몫 %d", page.Total, journalSent)
		}
		rows = append(rows, page.Rows...)
		if page.NextCursor == nil {
			break
		}
		path = "/api/tasks/9/e2-flow/requests?limit=2&cursor=" + strings.TrimSpace(string(must(json.Marshal(*page.NextCursor))))
	}
	if len(rows) != journalSent {
		t.Fatalf("쪽을 다 모은 줄 %d개, 기대 %d", len(rows), journalSent)
	}
	kinds := map[string]int{}
	seen := map[string]bool{}
	for i, row := range rows {
		if row.CallRef == "" || !attemptRefValid(row.AttemptID) || seen[row.AttemptID] || i > 0 && row.Index <= rows[i-1].Index || row.At.IsZero() {
			t.Fatalf("줄 %d 모양 %+v", i, row)
		}
		seen[row.AttemptID] = true
		if (row.Path == "" || row.Path == pathmask.LongPath) && row.PathDetailState != server.PathDetailUnavailable {
			t.Fatalf("경로 기록이 없는 줄의 상태: %+v", row)
		}
		kinds[row.Kind]++
	}
	if kinds[e2RequestKindModel] != flow.Model || kinds[string(e2proxy.ProgramAuthPrep)]+kinds[string(e2proxy.ProgramRefreshSession)]+kinds[string(e2proxy.ProgramLoginContrast)] != flow.Login || kinds[string(e2proxy.ProgramAuthPrep)] != 1 {
		t.Fatalf("줄 종류 %+v, e2-flow %+v", kinds, flow)
	}
	if rows[1].Path != "/api/users/123" || rows[1].PathDetailState != server.PathDetailExact || rows[1].Kind != e2RequestKindModel || rows[1].Status != 200 {
		t.Fatalf("모델 줄 경로 원문·코드 %+v", rows[1])
	}
	byAttempt := map[string]e2RequestRow{}
	for _, row := range rows {
		byAttempt[row.AttemptID] = row
	}
	// 이전 v2 기록은 가린 틀 그대로 pattern_only, 보호 값이 든 경로는 자리 표시와 unavailable이다.
	if r := byAttempt[strings.Repeat("1", 32)]; r.Path != "/api/{id}/login" || r.PathDetailState != server.PathDetailPatternOnly {
		t.Fatalf("이전 기록 줄 %+v", r)
	}
	if r := byAttempt[strings.Repeat("3", 32)]; r.Path != server.E2ProtectedPathPlaceholder || r.PathDetailState != server.PathDetailUnavailable {
		t.Fatalf("보호 값 줄 %+v", r)
	}
	// 목록과 상세는 같은 시도에 같은 경로·상태를 보인다.
	for _, row := range rows {
		var detail e2RequestDetail
		w := requestDetailsGet(t, runsDir, "/api/tasks/9/e2-flow/requests/"+row.CallRef+"/"+row.AttemptID)
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &detail) != nil || detail.PathPattern != row.Path || detail.PathDetailState != row.PathDetailState {
			t.Fatalf("목록 %+v와 상세 %+v의 경로가 다름", row, detail)
		}
	}
	for _, bad := range []string{"?limit=0", "?limit=201", "?cursor=x", "?after=1", "?cursor=1&cursor=2", "?limit=01"} {
		if w := requestDetailsGet(t, runsDir, "/api/tasks/9/e2-flow/requests"+bad); w.Code != http.StatusBadRequest {
			t.Fatalf("%s: %d", bad, w.Code)
		}
	}
}

func must(raw []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return raw
}

// 상세는 저널 칸만 주고 헤더·본문은 저장하지 않음으로 내린다. 못 읽는 경우는 이유 코드로 나눈다.
func TestE2RequestDetailShowsJournalFieldsAndReasons(t *testing.T) {
	runsDir := requestsFixture(t)
	w := requestDetailsGet(t, runsDir, "/api/tasks/9/e2-flow/requests/call-model-a/"+strings.Repeat("a", 32))
	var detail e2RequestDetail
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &detail) != nil {
		t.Fatalf("상세 %d: %s", w.Code, w.Body.String())
	}
	notStored := func(f e2RequestField) bool { return reflect.DeepEqual(f, e2RequestField{State: e2FieldNotStored}) }
	if detail.Format != e2RequestViewFormat || detail.Kind != e2RequestKindModel || detail.Method != "POST" || detail.PathPattern != "/api/users/123" || detail.PathDetailState != server.PathDetailExact || detail.RuleRef != "target-path-a" ||
		detail.Decision != "allowed" || detail.Reason != string(e2proxy.Complete) || detail.StatusCode != 200 || !detail.RequestWritten || !detail.ResponseReceived || !detail.ResponseComplete ||
		!notStored(detail.RequestHeaders) || !notStored(detail.RequestBody) || !notStored(detail.ResponseHeaders) || !notStored(detail.ResponseBody) ||
		detail.RequestHost != "" || detail.RequestTarget != "" {
		t.Fatalf("상세 칸 %+v", detail)
	}
	// 거부된 로그인 시도도 저널에 있으면 상세가 열린다(보내지 않았음이 칸에 보인다).
	detail = e2RequestDetail{}
	w = requestDetailsGet(t, runsDir, "/api/tasks/9/e2-flow/requests/call-login-denied/"+strings.Repeat("2", 32))
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &detail) != nil || detail.Kind != string(e2proxy.ProgramAuthPrep) || detail.RequestWritten || detail.Decision != "denied" ||
		detail.PathPattern != "" || detail.PathDetailState != server.PathDetailUnavailable {
		t.Fatalf("거부 시도 상세 %d %+v", w.Code, detail)
	}
	// 거부된 모델 요청도 관찰 경로가 있으면 원문을 보이되 보낸 요청으로 표시하지 않는다.
	detail = e2RequestDetail{}
	w = requestDetailsGet(t, runsDir, "/api/tasks/9/e2-flow/requests/call-model-c/"+strings.Repeat("c", 32))
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &detail) != nil || detail.PathPattern != "/api/users/456" || detail.PathDetailState != server.PathDetailExact ||
		detail.RequestWritten || detail.ForwardAttempted || detail.Decision != "denied" {
		t.Fatalf("거부 모델 시도 상세 %d %+v", w.Code, detail)
	}
	detail = e2RequestDetail{}
	w = requestDetailsGet(t, runsDir, "/api/tasks/9/e2-flow/requests/call-model-b/"+strings.Repeat("b", 32))
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &detail) != nil ||
		detail.PathPattern != pathmask.LongPath || detail.PathDetailState != server.PathDetailUnavailable {
		t.Fatalf("길이 상한 시도 상세 %d %+v", w.Code, detail)
	}
	reason := func(w *httptest.ResponseRecorder) string {
		var out map[string]string
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return out["reason"]
	}
	if w := requestDetailsGet(t, runsDir, "/api/tasks/9/e2-flow/requests/call-model-a/"+strings.Repeat("f", 32)); w.Code != http.StatusNotFound || reason(w) != e2RequestNotFound {
		t.Fatalf("없는 시도 %d %s", w.Code, w.Body.String())
	}
	if w := requestDetailsGet(t, runsDir, "/api/tasks/9/e2-flow/requests/call-other/"+strings.Repeat("a", 32)); w.Code != http.StatusNotFound || reason(w) != e2RequestNotFound {
		t.Fatalf("다른 호출의 시도 %d %s", w.Code, w.Body.String())
	}
	if w := requestDetailsGet(t, runsDir, "/api/tasks/9/e2-flow/requests/call-model-a/"+strings.Repeat("a", 32)+"?limit=1"); w.Code != http.StatusBadRequest {
		t.Fatalf("상세 조회 조건 %d", w.Code)
	}
	// 저널이 아직 없는 회차(실행 전)는 저널에 안 남음, 검증하지 못한 저널은 따로 이유를 준다.
	empty, _ := liveRunFixture(t, nil)
	for _, path := range []string{"/api/tasks/9/e2-flow/requests", "/api/tasks/9/e2-flow/requests/call-model-a/" + strings.Repeat("a", 32)} {
		if w := requestDetailsGet(t, empty, path); w.Code != http.StatusNotFound || reason(w) != e2RequestNotJournaled {
			t.Fatalf("저널 없음 %s %d %s", path, w.Code, w.Body.String())
		}
	}
	journal := filepath.Join(runsDir, liveJob, "state", "events.jsonl")
	raw, err := os.ReadFile(journal)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(journal, []byte(strings.Replace(string(raw), "call-model-a", "call-model-z", 1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if w := requestDetailsGet(t, runsDir, "/api/tasks/9/e2-flow/requests"); w.Code != http.StatusConflict || reason(w) != e2RequestJournalInvalid {
		t.Fatalf("바뀐 저널 %d %s", w.Code, w.Body.String())
	}
}

// 같은 시도의 결과 행이 다른 시도 사이에 끼어도(A(1)·B(2)·A(3)) 쪽 넘김이 줄을 빠뜨리거나 두 번 주지 않는다. 줄은 시도마다
// 마지막 결과 행의 저널 번호 순서다(#931 이동찬 P2).
func TestE2RequestsPagesInterleavedDuplicateResults(t *testing.T) {
	a := liveEvent("result", "call-a", strings.Repeat("a", 32), 1, "allowed", e2proxy.Complete)
	b := liveEvent("result", "call-b", strings.Repeat("b", 32), 1, "allowed", e2proxy.Complete)
	c := liveEvent("result", "call-c", strings.Repeat("c", 32), 1, "allowed", e2proxy.Complete)
	runsDir, _ := liveRunFixture(t, func(add func(e2proxy.Event)) {
		for _, e := range []e2proxy.Event{a, b, a, c, b} {
			add(e)
		}
	})
	var got []string
	path := "/api/tasks/9/e2-flow/requests?limit=1"
	for pages := 0; ; pages++ {
		if pages > 10 {
			t.Fatal("쪽이 끝나지 않음")
		}
		w := requestDetailsGet(t, runsDir, path)
		var page e2RequestsPage
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &page) != nil || page.Total != 3 {
			t.Fatalf("쪽 %d: %s", w.Code, w.Body.String())
		}
		for _, row := range page.Rows {
			got = append(got, row.CallRef)
		}
		if page.NextCursor == nil {
			break
		}
		path = "/api/tasks/9/e2-flow/requests?limit=1&cursor=" + string(must(json.Marshal(*page.NextCursor)))
	}
	// 마지막 결과 행 번호: A=3, C=4, B=5.
	if strings.Join(got, ",") != "call-a,call-c,call-b" {
		t.Fatalf("쪽을 이은 줄 %v", got)
	}
}

// 화면용 요청/응답 기록(server.E2AttemptExchangesDir)이 있는 보낸 시도는 상세의 헤더/본문 칸을 그 기록으로 채운다. 기록이
// 다른 시도 ID를 담았거나 형식이 틀리면 없는 것으로 보고(not_stored), 보내지 않은 시도에는 기록이 있어도 붙이지 않는다.
func TestE2RequestDetailFillsStoredExchange(t *testing.T) {
	runsDir := requestsFixture(t)
	state := filepath.Join(runsDir, liveJob, "state", server.E2AttemptExchangesDir)
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name string, row server.E2AttemptExchangeRow) {
		raw, err := json.Marshal(row)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(state, name+".json"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a, c := strings.Repeat("a", 32), strings.Repeat("c", 32)
	resHeaders := server.E2ExchangeHeaders{Lines: []server.E2ExchangeHeader{{Name: "Content-Type", Value: "application/json"}}}
	resBody := server.E2ExchangeBody{Text: `{"id":123}`, Size: 10}
	write(a, server.E2AttemptExchangeRow{Version: server.E2AttemptExchangeVersion, AttemptID: a, Method: "POST", Host: "target.test", Target: "/api/users/123?x=1",
		RequestHeaders: server.E2ExchangeHeaders{Lines: []server.E2ExchangeHeader{{Name: "Authorization", Value: "Bearer synthetic-session"}}, Truncated: true},
		RequestBody:    server.E2ExchangeBody{Withheld: server.E2ExchangeWithheldBinary, Size: 4},
		ResponseShown:  true, ResponseHeaders: &resHeaders, ResponseBody: &resBody})
	// 보내지 않은 시도의 기록은 붙이지 않는다
	write(c, server.E2AttemptExchangeRow{Version: server.E2AttemptExchangeVersion, AttemptID: c, Method: "GET", RequestHeaders: server.E2ExchangeHeaders{Lines: []server.E2ExchangeHeader{}}})
	var detail e2RequestDetail
	w := requestDetailsGet(t, runsDir, "/api/tasks/9/e2-flow/requests/call-model-a/"+a)
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &detail) != nil {
		t.Fatalf("상세 %d: %s", w.Code, w.Body.String())
	}
	text := `{"id":123}`
	size, four := 10, 4
	want := map[string]e2RequestField{
		"request_headers":  {State: e2FieldStored, Headers: []server.E2ExchangeHeader{{Name: "Authorization", Value: "Bearer synthetic-session"}}, Truncated: true},
		"request_body":     {State: e2FieldWithheld, Size: &four, Reason: server.E2ExchangeWithheldBinary},
		"response_headers": {State: e2FieldStored, Headers: resHeaders.Lines},
		"response_body":    {State: e2FieldStored, Text: &text, Size: &size},
	}
	got := map[string]e2RequestField{"request_headers": detail.RequestHeaders, "request_body": detail.RequestBody, "response_headers": detail.ResponseHeaders, "response_body": detail.ResponseBody}
	if !reflect.DeepEqual(got, want) || detail.RequestHost != "target.test" || detail.RequestTarget != "/api/users/123?x=1" {
		t.Fatalf("기록 칸 %+v / host %q target %q", got, detail.RequestHost, detail.RequestTarget)
	}
	detail = e2RequestDetail{}
	w = requestDetailsGet(t, runsDir, "/api/tasks/9/e2-flow/requests/call-model-c/"+c)
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &detail) != nil || detail.RequestHeaders.State != e2FieldNotStored || detail.RequestTarget != "" {
		t.Fatalf("보내지 않은 시도 %d %+v", w.Code, detail)
	}
	// 다른 시도 ID를 담은 기록, 응답 칸이 응답 표시와 안 맞는 기록은 없는 것으로 본다
	for _, bad := range []server.E2AttemptExchangeRow{
		{Version: server.E2AttemptExchangeVersion, AttemptID: c, Method: "POST", RequestHeaders: server.E2ExchangeHeaders{Lines: []server.E2ExchangeHeader{}}},
		{Version: server.E2AttemptExchangeVersion, AttemptID: a, Method: "POST", RequestHeaders: server.E2ExchangeHeaders{Lines: []server.E2ExchangeHeader{}}, ResponseShown: true},
		{Version: server.E2AttemptExchangeVersion + 1, AttemptID: a, Method: "POST", RequestHeaders: server.E2ExchangeHeaders{Lines: []server.E2ExchangeHeader{}}},
	} {
		write(a, bad)
		detail = e2RequestDetail{}
		w = requestDetailsGet(t, runsDir, "/api/tasks/9/e2-flow/requests/call-model-a/"+a)
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &detail) != nil || detail.RequestHeaders.State != e2FieldNotStored || detail.ResponseBody.State != e2FieldNotStored {
			t.Fatalf("틀린 기록 %+v 가 붙음: %+v", bad, detail)
		}
	}
}
