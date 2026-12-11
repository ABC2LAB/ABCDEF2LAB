package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

// 입력이 있는 자산(틀 조각·객체 ID 조각인 경로 값, URL 질의, 헤더·쿠키 외 위치의 params 이름)은 주입을 해당 없음으로 적을 수 없다
// (작업 74). 4차 체인 VAmPI에서 /users/v1/<이름> 자산의 주입이 "파라미터 없는 읽기 출력"으로 해당 없음이 되어 목표가 닫혔다.
// 시도함·미시험은 받고, 입력이 없는 자산과 헤더·쿠키 params만 있는 자산의 해당 없음도 받는다.
func TestRecordCoverageRefusesInjectionNotApplicableOnInputs(t *testing.T) {
	endpoints := []db.EndpointAsset{
		{ID: 21, URL: "http://target.invalid/api/users/%7Busername%7D", Method: "GET"},
		{ID: 22, URL: "http://target.invalid/api/allocations/42", Method: "GET"},
		{ID: 23, URL: "http://target.invalid/api/search?q=1&page=2", Method: "GET"},
		{ID: 24, URL: "http://target.invalid/api/books", Method: "POST", Params: []db.EndpointAssetParam{{Location: "body", Name: "title"}}},
		{ID: 25, URL: "http://target.invalid/api/users/alice", Method: "GET", Params: []db.EndpointAssetParam{{Location: "path", Name: "username"}}},
		{ID: 26, URL: "http://target.invalid/api/orders/:orderId", Method: "GET"},
		{ID: 27, URL: "http://target.invalid/api/users/alice%40example.com", Method: "GET"},
		{ID: 31, URL: "http://target.invalid/api/me", Method: "GET"},
		{ID: 32, URL: "http://target.invalid/api/profile", Method: "GET", Params: []db.EndpointAssetParam{{Location: "header", Name: "Authorization"}, {Location: "cookie", Name: "session"}}},
		{ID: 33, URL: "http://target.invalid/api/report", Method: "GET", Params: []db.EndpointAssetParam{{Location: "metadata", Name: "source"}}},
		{ID: 34, URL: "http://target.invalid/api/search", Method: "POST", Params: []db.EndpointAssetParam{{Location: "json", Name: "q"}}},
		{ID: 35, URL: "http://target.invalid/api/forms", Method: "POST", Params: []db.EndpointAssetParam{{Location: "form", Name: "title"}}},
		{ID: 36, URL: "http://target.invalid/api/upload", Method: "POST", Params: []db.EndpointAssetParam{{Location: "formdata", Name: "file"}}},
		{ID: 37, URL: "http://target.invalid/api/attachments", Method: "POST", Params: []db.EndpointAssetParam{{Location: "multipart", Name: "attachment"}}},
	}
	record := func(ids []int64, injection string) string {
		entry := map[string]any{"asset_ids": ids, "tried": []string{}}
		others := allKindsExcept(coverageInputKind)
		switch injection {
		case "not_applicable":
			others = append(others, coverageNotApplicable{Kinds: []string{coverageInputKind}, Reason: "read-only output without parameters"})
		case "untested":
			entry["untested"] = []coverageNotApplicable{{Kinds: []string{coverageInputKind}, Reason: "left to the injection intent"}}
		case "tried":
			entry["tried"] = []string{coverageInputKind}
		}
		entry["not_applicable"] = others
		raw, _ := json.Marshal(map[string]any{"entries": []any{entry}})
		return string(raw)
	}
	for name, tc := range map[string]struct {
		ids  []int64
		want []string
	}{
		"template segment":         {[]int64{21}, []string{"asset 21 GET /api/users/%7Busername%7D", "path value {username}"}},
		"object id segment":        {[]int64{22}, []string{"asset 22", "path value 42 (object ID)"}},
		"url query":                {[]int64{23}, []string{"asset 23", "query page; query q"}},
		"body param":               {[]int64{24}, []string{"asset 24", "body title"}},
		"path param":               {[]int64{25}, []string{"asset 25", "path value {username}"}},
		"colon template":           {[]int64{26}, []string{"asset 26", "path value :orderId"}},
		"encoded email object id":  {[]int64{27}, []string{"asset 27", "path value alice@example.com (object ID)"}},
		"other param location":     {[]int64{33}, []string{"asset 33", "metadata source"}},
		"json param":               {[]int64{34}, []string{"asset 34", "json q"}},
		"form param":               {[]int64{35}, []string{"asset 35", "form title"}},
		"formdata param":           {[]int64{36}, []string{"asset 36", "formdata file"}},
		"multipart param":          {[]int64{37}, []string{"asset 37", "multipart attachment"}},
		"grouped with no-input":    {[]int64{31, 22}, []string{"asset 22"}},
		"names the inputs to test": {[]int64{21}, []string{"record injection as tried after sending injection variants in those inputs, or as untested"}},
	} {
		t.Run(name, func(t *testing.T) {
			store := &fakeCoverageStore{endpoints: endpoints}
			isErr, text := callCoverageTool(t, store, 5, record(tc.ids, "not_applicable"))
			if !isErr || len(store.added) != 0 || !strings.Contains(text, "injection cannot be not_applicable") {
				t.Fatalf("want refusal, got err=%v %s (stored %d)", isErr, text, len(store.added))
			}
			for _, want := range tc.want {
				if !strings.Contains(text, want) {
					t.Fatalf("refusal must contain %q: %s", want, text)
				}
			}
		})
	}
	for name, tc := range map[string]struct {
		ids       []int64
		injection string
	}{
		"no input":               {[]int64{31}, "not_applicable"},
		"header and cookie only": {[]int64{32}, "not_applicable"},
		"input untested":         {[]int64{21, 22, 23, 24, 25, 26, 27}, "untested"},
		"input tried":            {[]int64{21, 22, 23, 24, 25, 26, 27}, "tried"},
	} {
		t.Run(name, func(t *testing.T) {
			store := &fakeCoverageStore{endpoints: endpoints}
			if isErr, text := callCoverageTool(t, store, 5, record(tc.ids, tc.injection)); isErr || len(store.added) != 1 {
				t.Fatalf("want stored, got err=%v %s", isErr, text)
			}
		})
	}
}

// 입력 목록은 경로·질의·params 순이고 같은 입력은 한 번만 적는다. 경로 틀 자산은 URL 틀 조각과 params의 path 이름이 같은 입력이다.
func TestEndpointInputsDeduplicatesAndOrders(t *testing.T) {
	got := endpointInputs(db.EndpointAsset{URL: "http://target.invalid/api/users/%7Busername%7D/books/7?sort=asc", Params: []db.EndpointAssetParam{
		{Location: "path", Name: "username"}, {Location: "query", Name: "sort"}, {Location: "body", Name: "title"}, {Location: "", Name: "x"}, {Location: "header", Name: "X-Token"},
	}})
	want := []string{"path value {username}", "path value 7 (object ID)", "query sort", "body title", "parameter x"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("inputs = %q, want %q", got, want)
	}
	if got := endpointInputs(db.EndpointAsset{URL: "http://target.invalid/api/me"}); len(got) != 0 {
		t.Fatalf("no inputs expected: %q", got)
	}
}

// 거절 글은 입력을 coverageInputLabelLimit개까지만 적고 나머지는 수로 줄인다(#1303 변이 A6). 입력이 많은 자산에서도 거절 글이
// 한 줄 안내로 끝나야 모델이 다시 보낼 때 읽는다.
func TestRecordCoverageInputRefusalListsAtMostLimit(t *testing.T) {
	var query []string
	for i := range coverageInputLabelLimit + 2 {
		query = append(query, fmt.Sprintf("q%02d=1", i))
	}
	store := &fakeCoverageStore{endpoints: []db.EndpointAsset{{ID: 41, URL: "http://target.invalid/api/search?" + strings.Join(query, "&"), Method: "GET"}}}
	raw, _ := json.Marshal(map[string]any{"entries": []any{map[string]any{"asset_ids": []int64{41}, "tried": []string{}, "not_applicable": allKindsExcept()}}})
	isErr, text := callCoverageTool(t, store, 5, string(raw))
	if !isErr || len(store.added) != 0 {
		t.Fatalf("want refusal, got err=%v %s (stored %d)", isErr, text, len(store.added))
	}
	last := fmt.Sprintf("query q%02d", coverageInputLabelLimit-1)
	hidden := fmt.Sprintf("query q%02d", coverageInputLabelLimit)
	if !strings.Contains(text, "(query q00; ") || !strings.Contains(text, last+" and 2 more)") || strings.Contains(text, hidden) {
		t.Fatalf("refusal must list %d inputs then the rest as a count: %s", coverageInputLabelLimit, text)
	}
}

// 도구 설명이 입력 있는 자산의 주입은 해당 없음으로 적을 수 없다고 미리 알린다(#1303 변이 A16). 설명에 없으면 모델은 거절을 받은
// 뒤에야 알게 된다.
func TestCoverageToolDescriptionSaysInputsCannotSkipInjection(t *testing.T) {
	if !strings.Contains(coverageToolDescription, "is an injection surface: injection cannot be not_applicable there.") {
		t.Fatalf("record_coverage 설명에 입력 있는 자산의 주입 규칙이 없음: %q", coverageToolDescription)
	}
}
