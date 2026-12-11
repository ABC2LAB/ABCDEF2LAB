package agent

import (
	"encoding/json"
	"strconv"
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

// 입력이 거절 글 상한(coverageInputLabelLimit)보다 많으면 앞의 것만 적고 남은 수를 붙인다. 안내가 길어지지 않으면서도
// 시험할 입력과 생략한 수를 알려야 한다.
func TestRecordCoverageRefusalShortensManyInputs(t *testing.T) {
	extra := 2
	var params []db.EndpointAssetParam
	for i := range coverageInputLabelLimit + extra {
		params = append(params, db.EndpointAssetParam{Location: "body", Name: "field" + strconv.Itoa(i)})
	}
	store := &fakeCoverageStore{endpoints: []db.EndpointAsset{{ID: 41, URL: "http://target.invalid/api/bulk", Method: "POST", Params: params}}}
	others := append(allKindsExcept(coverageInputKind), coverageNotApplicable{Kinds: []string{coverageInputKind}, Reason: "bulk write without query"})
	raw, _ := json.Marshal(map[string]any{"entries": []any{map[string]any{"asset_ids": []int64{41}, "tried": []string{}, "not_applicable": others}}})
	isErr, text := callCoverageTool(t, store, 5, string(raw))
	for i := range coverageInputLabelLimit {
		label := "body field" + strconv.Itoa(i)
		if !strings.Contains(text, label) {
			t.Fatalf("거절 글에 %q 입력이 없음: %s", label, text)
		}
	}
	last := "body field" + strconv.Itoa(coverageInputLabelLimit-1)
	cut := "body field" + strconv.Itoa(coverageInputLabelLimit)
	if !isErr || len(store.added) != 0 || !strings.Contains(text, last+" and "+strconv.Itoa(extra)+" more") || strings.Contains(text, cut) {
		t.Fatalf("want refusal listing %d inputs and %d more, got err=%v %s", coverageInputLabelLimit, extra, isErr, text)
	}
}

// 도구 설명은 입력 있는 표면의 주입을 해당 없음으로 적을 수 없다고 미리 알린다. 모델이 거절을 받기 전에 규칙을 알게 하려는
// 것이다.
func TestCoverageToolDescriptionStatesInjectionInputRule(t *testing.T) {
	for _, want := range []string{"is an injection surface", "injection cannot be not_applicable there."} {
		if !strings.Contains(coverageToolDescription, want) {
			t.Fatalf("coverage tool description must contain %q", want)
		}
	}
}
