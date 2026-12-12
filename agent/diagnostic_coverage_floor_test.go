package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

// 객체 ID를 받는 끝점: 경로 틀·객체 ID 모양 조각·객체 ID 이름의 질의·경로·질의 파라미터. 대상 이름이 아니라 모양만 본다.
func TestEndpointObjectInput(t *testing.T) {
	for _, tc := range []struct {
		ep   db.EndpointAsset
		want bool
	}{
		{db.EndpointAsset{URL: "http://t.invalid/api/items/%7Bid%7D"}, true},
		{db.EndpointAsset{URL: "http://t.invalid/api/items/:itemId/comment"}, true},
		{db.EndpointAsset{URL: "http://t.invalid/api/items/42"}, true},
		{db.EndpointAsset{URL: "http://t.invalid/api/v2/vehicle/0b9c1a2e-3f4d-4e5f-8a6b-7c8d9e0f1a2b/location"}, true},
		{db.EndpointAsset{URL: "http://t.invalid/api/report?report_id=3"}, true},
		{db.EndpointAsset{URL: "http://t.invalid/api/report?orderId=3"}, true},
		{db.EndpointAsset{URL: "http://t.invalid/api/report", Params: []db.EndpointAssetParam{{Name: "report_id", Location: "query"}}}, true},
		{db.EndpointAsset{URL: "http://t.invalid/api/report", Params: []db.EndpointAssetParam{{Name: "ID", Location: "path"}}}, true},
		{db.EndpointAsset{URL: "http://t.invalid/api/login"}, false},
		{db.EndpointAsset{URL: "http://t.invalid/api/v2/users"}, false},
		{db.EndpointAsset{URL: "http://t.invalid/api/search?q=x&valid=1"}, false},
		{db.EndpointAsset{URL: "http://t.invalid/api/report", Params: []db.EndpointAssetParam{{Name: "report_id", Location: "body"}}}, false},
		{db.EndpointAsset{URL: "http://t.invalid/api/report", Params: []db.EndpointAssetParam{{Name: "X-Request-Id", Location: "header"}}}, false},
		{db.EndpointAsset{URL: "http://t.invalid/api/report", Params: []db.EndpointAssetParam{{Name: "paid", Location: "query"}}}, false},
	} {
		if got := endpointObjectInput(tc.ep); got != tc.want {
			t.Errorf("%s %+v: object input %v, want %v", tc.ep.URL, tc.ep.Params, got, tc.want)
		}
	}
}

// 폭 하한(D11): 이 회차에 시험 계정 세션 요청이 있으면, 객체 ID를 받는 끝점 자산마다 시험 계정 세션으로 보내 형식 거절이
// 아닌 응답을 받은 요청이 있어야 시험 범위 목표를 받는다. 세션 없이만 보낸 객체 끝점은 거절 글·미결 목록에 남는다.
func TestCoverageObjectSessionFloor(t *testing.T) {
	withoutCoverageProvenance(t)
	t.Setenv(CoverageObjectSessionFloorEnv, "")
	t.Setenv(CoverageDepthFloorEnv, "off") // 폭 하한만 본다(깊이 하한은 TestCoverageDepthFloor)
	record := coverageRecord{Version: coverageRecordVersion, Entries: []coverageEntry{
		{AssetIDs: []int64{11}, Tried: []string{"injection"}, NotApplicable: allKindsExcept("injection")},
		{AssetIDs: []int64{12}, Tried: []string{"user_enumeration"}, NotApplicable: allKindsExcept("user_enumeration")},
		{AssetIDs: []int64{13}, NotApplicable: allKindsExcept()},
	}}
	store := &fakeCoverageStore{endpoints: coverageTestEndpoints(), facts: []*db.Node{coverageFact(t, record)}}
	login := E2HTTPSentRequest{Method: "POST", Path: "/api/login", Status: 200, Account: "acct-a"}
	anonItem := E2HTTPSentRequest{Method: "GET", Path: "/api/items/7", Status: 200}
	check := func(sent ...E2HTTPSentRequest) coverageVerdict {
		return coverageGoalCheck(store, 7, sentRequests(sent...))
	}

	refused := check(login, anonItem)
	for _, want := range []string{"1 GET or HEAD endpoint assets take an object ID", "no diagnostic request to them sent with a test account session: asset 11 GET /api/items/42;", "Request each one as a test account"} {
		if !strings.Contains(refused.refusal, want) {
			t.Fatalf("refusal lacks %q: %s", want, refused.refusal)
		}
	}
	if strings.Contains(refused.refusal, "asset 12") || strings.Contains(refused.refusal, "asset 13") {
		t.Fatalf("non-object endpoints listed: %s", refused.refusal)
	}
	gaps := coverageGapRecordOf(refused, GoalUnresolvedCoverageIncomplete, coverageRefusalRepeatLimit)
	if gaps.ObjectNoSessionTotal != 1 || len(gaps.ObjectNoSession) != 1 || gaps.ObjectNoSession[0].AssetID != 11 || gaps.ObjectNoSession[0].Path != "/api/items/42" {
		t.Fatalf("unresolved list: %+v", gaps)
	}

	for name, tc := range map[string]struct {
		sent   []E2HTTPSentRequest
		accept bool
	}{
		"session request to the object":         {[]E2HTTPSentRequest{login, anonItem, {Method: "GET", Path: "/api/items/9", Status: 403, Account: "acct-b"}}, true},
		"session request with unknown status":   {[]E2HTTPSentRequest{login, {Method: "GET", Path: "/api/items/9", Account: "acct-a"}}, true},
		"session request rejected as malformed": {[]E2HTTPSentRequest{login, anonItem, {Method: "GET", Path: "/api/items/9", Status: 422, Account: "acct-a"}}, false},
		"session request with another method":   {[]E2HTTPSentRequest{login, anonItem, {Method: "PUT", Path: "/api/items/9", Status: 200, Account: "acct-a"}}, false},
		"session request to another path":       {[]E2HTTPSentRequest{login, anonItem, {Method: "GET", Path: "/api/items/9/comments", Status: 200, Account: "acct-a"}}, false},
		// 계정 세션 요청이 하나도 없는 회차(계정 없는 대상)에는 볼 수 없어 건너뛴다.
		"run without sessions": {[]E2HTTPSentRequest{{Method: "POST", Path: "/api/login", Status: 200}, anonItem}, true},
	} {
		v := check(tc.sent...)
		if (v.refusal == "") != tc.accept || !tc.accept && !strings.Contains(v.refusal, "asset 11 GET /api/items/42;") {
			t.Errorf("%s: accept=%v refusal=%s", name, v.refusal == "", v.refusal)
		}
	}

	// 목록이 바뀌면 같은 거절이 아니다(같은 요청 수여도).
	other := coverageGoalCheck(&fakeCoverageStore{endpoints: append(coverageTestEndpoints(), db.EndpointAsset{ID: 14, URL: "http://target.invalid/api/items/%7Bid%7D/notes", Method: "GET"}),
		facts: []*db.Node{coverageFact(t, coverageRecord{Version: coverageRecordVersion, Entries: append(record.Entries, coverageEntry{AssetIDs: []int64{14}, Tried: []string{"injection"}, NotApplicable: allKindsExcept("injection")})})}},
		7, sentRequests(login, anonItem, E2HTTPSentRequest{Method: "GET", Path: "/api/items/7/notes", Status: 200}))
	if other.refusal == "" || other.signature == refused.signature || !strings.Contains(other.refusal, "2 GET or HEAD endpoint assets take an object ID") {
		t.Fatalf("signature must follow the object list: %s", other.refusal)
	}

	// 쓰기 메서드 객체 자산은 보지 않는다(쓰기 승인 범위가 막으면 채울 수 없다). 메서드 없는 자산·HEAD는 본다.
	writes := []db.EndpointAsset{{ID: 21, URL: "http://t.invalid/api/items/%7Bid%7D", Method: "PUT"}, {ID: 22, URL: "http://t.invalid/api/items/42", Method: "delete"},
		{ID: 23, URL: "http://t.invalid/api/items/42"}, {ID: 24, URL: "http://t.invalid/api/items/42", Method: "head"}}
	if g := coverageFloorCheck(coverageFloors{objectSession: true}, writes, []E2HTTPSentRequest{login}, nil); len(g.objectNoSession) != 2 || g.objectNoSession[0].ID != 23 || g.objectNoSession[1].ID != 24 {
		t.Fatalf("read-method object assets only: %+v", g.objectNoSession)
	}
	if !strings.Contains(coverageToolDescriptionFor(coverageFloorsFromEnv()), coverageObjectSessionFloorNote) {
		t.Fatal("record_coverage 설명에 폭 하한 문장 없음")
	}
	// 설정으로 끄면 보지 않고 설명에서도 뺀다.
	for _, off := range []string{"off", "0", "false", "NO"} {
		t.Setenv(CoverageObjectSessionFloorEnv, off)
		if v := check(login, anonItem); v.refusal != "" {
			t.Fatalf("%s: floor not switched off: %s", off, v.refusal)
		}
		if strings.Contains(coverageToolDescriptionFor(coverageFloorsFromEnv()), coverageObjectSessionFloorNote) {
			t.Fatalf("%s: description still states the floor", off)
		}
	}
	t.Setenv(CoverageObjectSessionFloorEnv, "on")
	if v := check(login, anonItem); v.refusal == "" {
		t.Fatal("floor must be on for any other value")
	}
}

// 깊이 하한(D11): ① 객체 조회 자산은 시험 계정 둘 이상이나 서로 다른 경로(질의 뺀 비교 경로) 둘 이상으로 요청해야 한다(형식
// 거절 제외). 질의만 다른 요청은 한 경로다(동찬 #1330 P2). 폭 하한을
// 켰으면 세션 요청이 없는 자산은 폭 목록에만 있다. ② 입력이 있고 주입을 tried로 적은 자산은 정상 처리 응답이 하나 이상 있어야
// 한다(2xx·3xx·409는 누구에게든, 401·403·404·405는 시험 계정 세션에, 세션 없는 회차면 누구에게든). 오류만 받은 주입 시험은
// 대조가 없다.
func TestCoverageDepthFloor(t *testing.T) {
	withoutCoverageProvenance(t)
	item := db.EndpointAsset{ID: 11, URL: "http://target.invalid/api/items/42", Method: "GET"}
	login := db.EndpointAsset{ID: 12, URL: "http://target.invalid/api/login", Method: "POST"}
	coupon := db.EndpointAsset{ID: 14, URL: "http://target.invalid/api/coupon/validate", Method: "POST", Params: []db.EndpointAssetParam{{Name: "coupon_code", Location: "body"}}}
	// 입력이 있지만 주입을 tried로 적지 않은 자산(주입 하한을 보지 않는다, 객체 ID도 아님).
	search := db.EndpointAsset{ID: 15, URL: "http://target.invalid/api/search?q=x", Method: "GET"}
	endpoints := []db.EndpointAsset{item, login, coupon, search}
	tried := map[int64]*endpointCoverage{
		15: {triedKinds: map[string]bool{"data_exposure": true}},
		11: {triedKinds: map[string]bool{"injection": true}},
		12: {triedKinds: map[string]bool{"injection": true}}, // 입력 없는 자산은 주입 하한을 보지 않는다
		14: {triedKinds: map[string]bool{"injection": true}},
	}
	session := E2HTTPSentRequest{Method: "POST", Path: "/api/login", Status: 200, Account: "acct-a"}
	ok := E2HTTPSentRequest{Method: "POST", Path: "/api/coupon/validate", Status: 200, Account: "acct-a"}
	// path는 E②의 질의 뺀 비교 경로다(request_compare_path). /api/items/7?sort=asc·?sort=desc는 둘 다 /api/items/7로 온다.
	get := func(account, path string, status int) E2HTTPSentRequest {
		return E2HTTPSentRequest{Method: "GET", Path: path, Status: status, Account: account}
	}
	const p7, p8 = "/api/items/7", "/api/items/8"
	itemA, itemB := get("acct-a", p7, 200), get("acct-b", p7, 200) // 자산 11의 두 하한을 채움
	both := coverageFloors{objectSession: true, depth: true}
	ids := func(list []db.EndpointAsset) []int64 {
		var out []int64
		for _, ep := range list {
			out = append(out, ep.ID)
		}
		return out
	}
	for name, tc := range map[string]struct {
		floors              coverageFloors
		sent                []E2HTTPSentRequest
		noSession, single   []int64
		injectionNoBaseline []int64
	}{
		"one account one path": {both, []E2HTTPSentRequest{session, ok, get("acct-a", p7, 200)}, nil, []int64{11}, nil},
		"same path twice":      {both, []E2HTTPSentRequest{session, ok, get("acct-a", p7, 200), get("acct-a", p7, 403)}, nil, []int64{11}, nil},
		// 한 계정이 같은 객체에 질의만 바꿔 보냄(?sort=asc·?sort=desc): 비교 경로가 같아 한 객체다.
		"query only differs":                {both, []E2HTTPSentRequest{session, ok, get("acct-a", p7, 200), get("acct-a", p7, 200)}, nil, []int64{11}, nil},
		"two accounts":                      {both, []E2HTTPSentRequest{session, ok, get("acct-a", p7, 200), get("acct-b", p7, 403)}, nil, nil, nil},
		"another object id in the path":     {both, []E2HTTPSentRequest{session, ok, get("acct-a", p7, 200), get("acct-a", p8, 404)}, nil, nil, nil},
		"another object id rejected":        {both, []E2HTTPSentRequest{session, ok, get("acct-a", p7, 200), get("acct-a", p8, 422)}, nil, []int64{11}, nil},
		"another object id without session": {both, []E2HTTPSentRequest{session, ok, get("acct-a", p7, 200), get("", p8, 200)}, nil, []int64{11}, nil},
		// 인코딩만 다른 같은 객체(jsang01 #1330 P3). 경로 매개변수(;x=1)는 아래 틀 자산에서 본다(ID 글자 자산과는 안 맞음).
		"same object percent-encoded":      {both, []E2HTTPSentRequest{session, ok, get("acct-a", p7, 200), get("acct-a", "/api/items/%37", 200)}, nil, []int64{11}, nil},
		"no session request: breadth only": {both, []E2HTTPSentRequest{session, ok, get("", p7, 200)}, []int64{11}, nil, nil},
		"no session request, breadth off":  {coverageFloors{depth: true}, []E2HTTPSentRequest{session, ok, get("", p7, 200)}, nil, []int64{11}, nil},
		"depth off":                        {coverageFloors{objectSession: true}, []E2HTTPSentRequest{session, get("acct-a", p7, 200), {Method: "POST", Path: "/api/coupon/validate", Status: 500, Account: "acct-a"}}, nil, nil, nil},
		// 주입 대조(②): 쿠폰 확인 끝점.
		"injection errors only": {both, []E2HTTPSentRequest{session, get("acct-a", p7, 200), get("acct-b", p7, 200),
			{Method: "POST", Path: "/api/coupon/validate", Status: 500, Account: "acct-a"}, {Method: "POST", Path: "/api/coupon/validate", Status: 401}, {Method: "POST", Path: "/api/login", Status: 500}}, nil, nil, []int64{14}},
		"injection malformed only":            {both, []E2HTTPSentRequest{session, itemA, itemB, {Method: "POST", Path: "/api/coupon/validate", Status: 400, Account: "acct-a"}}, nil, nil, []int64{14}},
		"injection anonymous 2xx":             {both, []E2HTTPSentRequest{session, itemA, itemB, {Method: "POST", Path: "/api/coupon/validate", Status: 204}}, nil, nil, nil},
		"injection unknown status":            {both, []E2HTTPSentRequest{session, itemA, itemB, {Method: "POST", Path: "/api/coupon/validate"}}, nil, nil, nil},
		"injection conflict":                  {both, []E2HTTPSentRequest{session, itemA, itemB, {Method: "POST", Path: "/api/coupon/validate", Status: 409}}, nil, nil, nil},
		"injection redirect":                  {both, []E2HTTPSentRequest{session, itemA, itemB, {Method: "POST", Path: "/api/coupon/validate", Status: 302}}, nil, nil, nil},
		"injection 403 to a test account":     {both, []E2HTTPSentRequest{session, itemA, itemB, {Method: "POST", Path: "/api/coupon/validate", Status: 403, Account: "acct-a"}}, nil, nil, nil},
		"injection 405 to a test account":     {both, []E2HTTPSentRequest{session, itemA, itemB, {Method: "POST", Path: "/api/coupon/validate", Status: 405, Account: "acct-a"}}, nil, nil, nil},
		"injection 403 without session":       {both, []E2HTTPSentRequest{session, itemA, itemB, {Method: "POST", Path: "/api/coupon/validate", Status: 403}}, nil, nil, []int64{14}},
		"injection 410 to a test account":     {both, []E2HTTPSentRequest{session, itemA, itemB, {Method: "POST", Path: "/api/coupon/validate", Status: 410, Account: "acct-a"}}, nil, nil, []int64{14}},
		"injection 404 to a test account":     {both, []E2HTTPSentRequest{session, itemA, itemB, {Method: "POST", Path: "/api/coupon/validate", Status: 404, Account: "acct-a"}}, nil, nil, nil},
		"injection 401 without session":       {both, []E2HTTPSentRequest{session, itemA, itemB, {Method: "POST", Path: "/api/coupon/validate", Status: 401}}, nil, nil, []int64{14}},
		"injection other method only":         {both, []E2HTTPSentRequest{session, itemA, itemB, {Method: "GET", Path: "/api/coupon/validate", Status: 200, Account: "acct-a"}}, nil, nil, []int64{14}},
		"run without sessions: 401 counts":    {both, []E2HTTPSentRequest{{Method: "POST", Path: "/api/coupon/validate", Status: 401}, get("", p7, 200)}, nil, nil, nil},
		"run without sessions: 5xx still not": {both, []E2HTTPSentRequest{{Method: "POST", Path: "/api/coupon/validate", Status: 502}, get("", p7, 200)}, nil, nil, []int64{14}},
	} {
		g := coverageFloorCheck(tc.floors, endpoints, tc.sent, tried)
		if !slices.Equal(ids(g.objectNoSession), tc.noSession) || !slices.Equal(ids(g.objectSingleProbe), tc.single) || !slices.Equal(ids(g.injectionNoBaseline), tc.injectionNoBaseline) {
			t.Errorf("%s: no session %v single %v injection %v", name, ids(g.objectNoSession), ids(g.objectSingleProbe), ids(g.injectionNoBaseline))
		}
	}

	// 질의로만 객체 ID를 받는 자산: 비교 경로가 늘 하나라 다른 ID 값을 질의에 넣어도 계정 둘이어야 채운다(질의 속 ID는 비교 안 함).
	report := db.EndpointAsset{ID: 16, URL: "http://target.invalid/api/report?report_id=1", Method: "GET"}
	reportGet := func(account string) E2HTTPSentRequest {
		return E2HTTPSentRequest{Method: "GET", Path: "/api/report", Status: 200, Account: account}
	}
	for name, tc := range map[string]struct {
		sent   []E2HTTPSentRequest
		single bool
	}{
		"query id, one account, two ids": {[]E2HTTPSentRequest{reportGet("acct-a"), reportGet("acct-a")}, true},
		"query id, two accounts":         {[]E2HTTPSentRequest{reportGet("acct-a"), reportGet("acct-b")}, false},
	} {
		g := coverageFloorCheck(both, []db.EndpointAsset{report}, tc.sent, nil)
		if got := slices.Equal(ids(g.objectSingleProbe), []int64{16}); got != tc.single || len(g.objectNoSession) != 0 {
			t.Errorf("%s: single %v no session %v", name, ids(g.objectSingleProbe), ids(g.objectNoSession))
		}
	}

	// 경로 틀 자산: 틀 조각은 아무 값과 맞으므로 인코딩·경로 매개변수만 다른 같은 객체를 한 경로로 모아야 한다(jsang01 #1330 P3).
	book := db.EndpointAsset{ID: 17, URL: "http://target.invalid/api/books/{id}", Method: "GET"}
	bookGet := func(path string) E2HTTPSentRequest {
		return E2HTTPSentRequest{Method: "GET", Path: path, Status: 200, Account: "acct-a"}
	}
	for name, tc := range map[string]struct {
		second string
		single bool
	}{
		"template, percent-encoded same id": {"/api/books/%37", true},
		"template, path parameter same id":  {"/api/books/7;x=1", true},
		"template, encoded path parameter":  {"/api/books/7%3Bx=1", true},
		"template, another id":              {"/api/books/8;x=1", false},
	} {
		g := coverageFloorCheck(both, []db.EndpointAsset{book}, []E2HTTPSentRequest{bookGet("/api/books/7"), bookGet(tc.second)}, nil)
		if got := slices.Equal(ids(g.objectSingleProbe), []int64{17}); got != tc.single || len(g.objectNoSession) != 0 {
			t.Errorf("%s: single %v no session %v", name, ids(g.objectSingleProbe), ids(g.objectNoSession))
		}
	}

	// 목록이 다르면 요청 수가 같아도 다른 거절이다: 같은 자산이 다른 목록에 있어도, 같은 목록에 다른 자산이 있어도.
	sig := func(floors coverageFloors, sent ...E2HTTPSentRequest) string {
		h := sha256.New()
		coverageFloorCheck(floors, endpoints, sent, tried).writeSignature(h)
		return hex.EncodeToString(h.Sum(nil))
	}
	coupon500 := E2HTTPSentRequest{Method: "POST", Path: "/api/coupon/validate", Status: 500, Account: "acct-a"}
	if a, b := sig(both, session, get("", p7, 200), coupon500), sig(both, session, get("acct-a", p7, 200), coupon500); a == b {
		t.Fatal("same asset in another floor list must change the signature")
	}
	if a, b := sig(both, session, itemA, get("acct-a", p7, 200), coupon500), sig(both, session, itemA, itemB, coupon500); a == b {
		t.Fatal("single-probe list must drive the signature")
	}

	// 미결 기록 목록은 상한까지, 전체 수는 따로.
	many := make([]db.EndpointAsset, coverageGapRecordLimit+1)
	for i := range many {
		many[i] = db.EndpointAsset{ID: int64(i + 1), URL: "http://target.invalid/api/items/" + strconv.Itoa(i+1), Method: "GET"}
	}
	if list, total := gapSurfaces(many); len(list) != coverageGapRecordLimit || total != coverageGapRecordLimit+1 || list[0].Path != "/api/items/1" {
		t.Fatalf("gap surfaces: %d %d", len(list), total)
	}

	// 목표 확인 끝까지: 거절 글·미결 목록·signature.
	t.Setenv(CoverageObjectSessionFloorEnv, "")
	t.Setenv(CoverageDepthFloorEnv, "")
	record := coverageRecord{Version: coverageRecordVersion, Entries: []coverageEntry{
		{AssetIDs: []int64{11, 14}, Tried: []string{"injection"}, NotApplicable: allKindsExcept("injection")},
		{AssetIDs: []int64{12}, Tried: []string{"user_enumeration"}, NotApplicable: allKindsExcept("user_enumeration")},
	}}
	store := &fakeCoverageStore{endpoints: endpoints[:3], facts: []*db.Node{coverageFact(t, record)}}
	errorsOnly := []E2HTTPSentRequest{session, get("acct-a", p7, 200), {Method: "POST", Path: "/api/coupon/validate", Status: 500, Account: "acct-a"}}
	v := coverageGoalCheck(store, 7, sentRequests(errorsOnly...))
	for _, want := range []string{
		"1 GET or HEAD endpoint assets take an object ID, but this run requested each of them with at most one test account for one path (requests that differ only in the query are one path): asset 11 GET /api/items/42;",
		"Request each one again as another test account for the same object, or, when the object ID is in the path, for another object ID in the path",
		"1 endpoint assets that take input have injection recorded as tried, but no diagnostic request to them in this run got a response showing the endpoint processed it",
		"asset 14 POST /api/coupon/validate;", "record injection as untested on them (it is then listed as a missing kind)",
	} {
		if !strings.Contains(v.refusal, want) {
			t.Fatalf("refusal lacks %q: %s", want, v.refusal)
		}
	}
	if strings.Contains(v.refusal, "asset 12") {
		t.Fatalf("endpoint without input listed: %s", v.refusal)
	}
	gaps := coverageGapRecordOf(v, GoalUnresolvedCoverageIncomplete, coverageRefusalRepeatLimit)
	if gaps.ObjectSingleProbeTotal != 1 || gaps.ObjectSingleProbe[0].AssetID != 11 || gaps.InjectionNoBaselineTotal != 1 || gaps.InjectionNoBaseline[0].Path != "/api/coupon/validate" || gaps.ObjectNoSessionTotal != 0 {
		t.Fatalf("unresolved lists: %+v", gaps)
	}
	// 뒤 기록이 주입을 untested로 고치면 ② 목록에서 빠지고 주입이 빠진 유형으로 보인다(동찬·jsang01 #1330 P2, 감독 (가)).
	later := coverageRecord{Version: coverageRecordVersion, Entries: []coverageEntry{
		{AssetIDs: []int64{14}, NotApplicable: allKindsExcept("injection"), Untested: []coverageNotApplicable{{Kinds: []string{"injection"}, Reason: "no valid coupon"}}},
	}}
	retried := coverageRecord{Version: coverageRecordVersion, Entries: []coverageEntry{{AssetIDs: []int64{14}, Tried: []string{"injection"}, NotApplicable: allKindsExcept("injection")}}}
	withLater := func(records ...coverageRecord) coverageVerdict {
		facts := []*db.Node{}
		for _, r := range records {
			facts = append(facts, coverageFact(t, r))
		}
		return coverageGoalCheck(&fakeCoverageStore{endpoints: endpoints[:3], facts: facts}, 7, sentRequests(errorsOnly...))
	}
	withdrawn := withLater(record, later)
	if strings.Contains(withdrawn.refusal, "injection recorded as tried") || !strings.Contains(withdrawn.refusal, "asset 14 POST /api/coupon/validate (missing: injection)") || withdrawn.signature == v.signature {
		t.Fatalf("later untested record must move the asset to missing kinds: %s", withdrawn.refusal)
	}
	if g := coverageGapRecordOf(withdrawn, GoalUnresolvedCoverageIncomplete, coverageRefusalRepeatLimit); g.InjectionNoBaselineTotal != 0 || g.UncoveredTotal != 1 || g.Uncovered[0].AssetID != 14 || !slices.Equal(g.Uncovered[0].Missing, []string{"injection"}) {
		t.Fatalf("withdrawn gaps: %+v", g)
	}
	// 거둔 자산을 빠진 유형에 더해도 다른 미결 자산의 빠진 유형은 그대로다(감독 #1330 변이 C6). 자산 15(검색)는 기록이 없어
	// 13유형이 다 빠졌고, 목록 순서는 자산 순서(14 → 15)다.
	mixed := coverageGoalCheck(&fakeCoverageStore{endpoints: endpoints, facts: []*db.Node{coverageFact(t, record), coverageFact(t, later)}}, 7, sentRequests(errorsOnly...))
	if g := coverageGapRecordOf(mixed, GoalUnresolvedCoverageIncomplete, coverageRefusalRepeatLimit); g.UncoveredTotal != 2 ||
		g.Uncovered[0].AssetID != 14 || !slices.Equal(g.Uncovered[0].Missing, []string{"injection"}) ||
		g.Uncovered[1].AssetID != 15 || !slices.Equal(g.Uncovered[1].Missing, coverageKinds) {
		t.Fatalf("other uncovered asset must keep its missing kinds: %+v", g)
	}
	if again := withLater(record, later, retried); again.signature != v.signature || !strings.Contains(again.refusal, "injection recorded as tried") {
		t.Fatalf("tried again after untested must come back to the baseline list: %s", again.refusal)
	}
	// 마지막 주입 기록이 해당 없음이어도 거둠이 풀린다(감독 #1330 변이 C12). 입력 자산의 주입 해당 없음은 record_coverage가
	// 막지만(작업 74), 저장된 기록 순서 규칙은 tried·not_applicable·untested를 같은 방식으로 따른다.
	naLater := coverageRecord{Version: coverageRecordVersion, Entries: []coverageEntry{
		{AssetIDs: []int64{14}, NotApplicable: allKindsExcept()},
	}}
	if na := withLater(record, later, naLater); na.signature != v.signature || !strings.Contains(na.refusal, "injection recorded as tried") {
		t.Fatalf("not_applicable after untested must come back to the baseline list: %s", na.refusal)
	}
	// 다른 유형만 untested로 적은 뒤 기록은 주입을 거두지 않는다(감독 #1330 변이 C14). 항목은 13유형을 다 적어야 하므로 주입은
	// 다시 tried로 적었다(untested 묶음이 가장 뒤에 읽혀도 주입이 없으면 거두지 않아야 한다).
	otherLater := coverageRecord{Version: coverageRecordVersion, Entries: []coverageEntry{
		{AssetIDs: []int64{14}, Tried: []string{"injection"}, NotApplicable: allKindsExcept("injection", "ssrf_redirect"),
			Untested: []coverageNotApplicable{{Kinds: []string{"ssrf_redirect"}, Reason: "left to another intent"}}},
	}}
	if other := withLater(record, later, otherLater); !strings.Contains(other.refusal, "injection recorded as tried") || strings.Contains(other.refusal, "(missing: injection)") {
		t.Fatalf("untested of another kind must not withdraw injection: %s", other.refusal)
	}
	// 대조를 받은 자산은 뒤 untested가 있어도 빠진 유형이 아니다(다른 의도의 untested가 앞 시험을 지우지 않음).
	baselinedLater := coverageGoalCheck(&fakeCoverageStore{endpoints: endpoints[:3], facts: []*db.Node{coverageFact(t, record), coverageFact(t, later)}}, 7,
		sentRequests(append(errorsOnly, ok, get("acct-b", p7, 403))...))
	if baselinedLater.refusal != "" {
		t.Fatalf("baselined injection must stay accounted: %s", baselinedLater.refusal)
	}
	baselined := coverageGoalCheck(store, 7, sentRequests(append(errorsOnly, ok)...))
	if baselined.refusal == "" || strings.Contains(baselined.refusal, "asset 14") || baselined.signature == v.signature {
		t.Fatalf("baseline must clear the injection list and change the signature: %s", baselined.refusal)
	}
	if done := coverageGoalCheck(store, 7, sentRequests(append(errorsOnly, ok, get("acct-b", p7, 403))...)); done.refusal != "" {
		t.Fatalf("both floors met: %s", done.refusal)
	}
	if !strings.Contains(coverageToolDescriptionFor(coverageFloorsFromEnv()), coverageDepthFloorNote) ||
		!strings.Contains(coverageToolDescriptionFor(coverageFloors{depth: true}), coverageObjectSessionFloorNote) {
		t.Fatal("record_coverage 설명에 깊이 하한 문장 없음")
	}
	// 깊이 하한만 끄면 폭 하한은 그대로다(감독 D-49: 깊이만 빼는 head).
	t.Setenv(CoverageDepthFloorEnv, "off")
	if v := coverageGoalCheck(store, 7, sentRequests(errorsOnly...)); v.refusal != "" {
		t.Fatalf("depth off: %s", v.refusal)
	}
	if v := coverageGoalCheck(store, 7, sentRequests(session, get("", p7, 200), errorsOnly[2])); !strings.Contains(v.refusal, "sent with a test account session") {
		t.Fatalf("breadth must stay on: %s", v.refusal)
	}
	if strings.Contains(coverageToolDescriptionFor(coverageFloorsFromEnv()), coverageDepthFloorNote) {
		t.Fatal("depth off: description still states the depth floor")
	}
}

// 목표 확인의 같은 거절 셈: 요청·기록·빠진 유형이 같아도 하한 목록이 다르면 다른 거절이다(감독 #1330 변이 F22). 그래야 하한
// 목록을 줄이는 요청(다른 계정으로 같은 객체 읽기 등)이 셈을 1로 되돌리고, 목록이 그대로인 거절만 미결 닫기까지 센다.
func TestCoverageGoalSignatureFollowsFloorLists(t *testing.T) {
	withoutCoverageProvenance(t)
	item := db.EndpointAsset{ID: 11, URL: "http://target.invalid/api/items/42", Method: "GET"}
	book := db.EndpointAsset{ID: 17, URL: "http://target.invalid/api/books/9", Method: "GET"}
	record := coverageRecord{Version: coverageRecordVersion, Entries: []coverageEntry{
		{AssetIDs: []int64{11, 17}, Tried: []string{"injection"}, NotApplicable: allKindsExcept("injection")},
	}}
	store := &fakeCoverageStore{endpoints: []db.EndpointAsset{item, book}, facts: []*db.Node{coverageFact(t, record)}}
	sent := sentRequests(
		E2HTTPSentRequest{Method: "GET", Path: "/api/items/7", Status: 200, Account: "acct-a"},
		E2HTTPSentRequest{Method: "GET", Path: "/api/books/9", Status: 200},
	)
	t.Setenv(CoverageObjectSessionFloorEnv, "")
	t.Setenv(CoverageDepthFloorEnv, "")
	on := coverageGoalCheck(store, 7, sent) // 폭 목록 [17] + 깊이 목록 [11]
	t.Setenv(CoverageDepthFloorEnv, "off")
	off := coverageGoalCheck(store, 7, sent) // 폭 목록 [17]만
	if on.refusal == "" || off.refusal == "" || !strings.Contains(on.refusal, "asset 11 GET /api/items/42;") || strings.Contains(off.refusal, "asset 11") {
		t.Fatalf("refusals: on=%s off=%s", on.refusal, off.refusal)
	}
	if on.signature == "" || on.signature == off.signature {
		t.Fatal("floor lists must change the refusal signature when requests and records are the same")
	}
}
