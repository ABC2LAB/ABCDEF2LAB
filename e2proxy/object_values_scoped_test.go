package e2proxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// scopedTraffic은 요청 URL에서 범위 값까지 채운 모델 요청 하나다(diagnostic.go와 같은 방식). account가 비면 세션 없는 요청이다.
func scopedTraffic(t *testing.T, account, method, rawURL, response string) objectTraffic {
	t.Helper()
	u, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	components, scoped := urlObjectComponentsScoped(u)
	traffic := objectTraffic{modelRequest: true, accountRef: account, anonymous: account == "", origin: requestOrigin(u),
		page: requestPageKey(method, u), shape: requestPageShapeKey(method, u), urlComponents: components, urlScoped: scoped,
		scopes: requestScopes(u), base: u}
	if response != "" {
		traffic.responseUsable, traffic.response, traffic.responseType = true, []byte(response), "application/json"
	}
	return traffic
}

// scopedTrafficAs는 응답 종류를 정한 scopedTraffic이다.
func scopedTrafficAs(t *testing.T, account, method, rawURL, contentType, response string) objectTraffic {
	t.Helper()
	traffic := scopedTraffic(t, account, method, rawURL, response)
	traffic.responseType = contentType
	return traffic
}

func observeScoped(m *objectValues, traffic objectTraffic) []string {
	obs := HTTPObservation{ForwardAttempted: true, RequestURLDigest: "d", StatusCode: 200}
	m.observe(&obs, traffic)
	return obs.URLValueAccountRefs
}

const scopedOrigin = "https://shop.test"

// 12/9 흐름 확인 체인 crAPI: A의 사용자 번호가 12라 전역 값 "12"의 처음 출처가 A로 굳었다. 그 뒤 B가 만든 주문 12를 A가 조회해도
// 전역 판정은 A 자기 값이라 근거가 없다. 주문 컬렉션 범위에서는 B가 처음 출처라 B 값으로 센다.
func TestScopedNumericValueSurvivesUnrelatedNumber(t *testing.T) {
	var m objectValues
	observeScoped(&m, scopedTraffic(t, "A", "GET", scopedOrigin+"/identity/api/v2/user/dashboard", `{"id":12,"name":"tester a"}`))
	observeScoped(&m, scopedTraffic(t, "B", "POST", scopedOrigin+"/workshop/api/shop/orders", `{"id":12,"message":"Order sent successfully"}`))
	if refs := m.crossAccountRefs(scopedOrigin, []string{"workshop", "api", "shop", "orders", "12"}, "A"); len(refs) != 0 {
		t.Fatalf("global-only lookup should still see A's own number: %v", refs)
	}
	got := observeScoped(&m, scopedTraffic(t, "A", "GET", scopedOrigin+"/workshop/api/shop/orders/12", `{"order":{"id":12}}`))
	if strings.Join(got, ",") != "B" {
		t.Fatalf("order 12 created by B not counted for A's request: %v", got)
	}
}

// A의 수량 2는 주문 ID의 범위 출처가 아니다. B가 만든 주문 2를 B가 조회해도 A 값을 실은 요청이 아니다.
func TestScopedNumericQuantityDoesNotOwnOrderID(t *testing.T) {
	var m objectValues
	observeScoped(&m, scopedTraffic(t, "A", "GET", scopedOrigin+"/api/orders/all", `{"orders":[{"quantity":2}]}`))
	observeScoped(&m, scopedTraffic(t, "B", "POST", scopedOrigin+"/api/orders", `{"id":2}`))
	if got := observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/api/orders/2", "")); len(got) != 0 {
		t.Fatalf("A's quantity became order 2's owner: %v", got)
	}
}

// 날짜·시각 글 안의 숫자(분 12)는 범위 값을 만들지 않는다. 같은 컬렉션 목록에 그런 글이 있어도 B가 만든 주문 12는 B 값이다.
func TestScopedNumericValueIgnoresWordsInsideText(t *testing.T) {
	var m objectValues
	observeScoped(&m, scopedTraffic(t, "A", "GET", scopedOrigin+"/api/orders/all", `{"orders":[{"id":3,"created_on":"2026-12-09T13:12:44"}]}`))
	observeScoped(&m, scopedTraffic(t, "B", "POST", scopedOrigin+"/api/orders", `{"id":12}`))
	got := observeScoped(&m, scopedTraffic(t, "A", "GET", scopedOrigin+"/api/orders/12", ""))
	if strings.Join(got, ",") != "B" {
		t.Fatalf("minute inside A's timestamp took order 12: %v", got)
	}
}

// 거르기는 범위 값에도 그대로다: 세션 없는 응답에 그 컬렉션에서 처음 나온 숫자는 근거가 아니고, 처음 출처와 같은 페이지에서 본
// 계정의 요청도 세지 않는다.
func TestScopedNumericValueKeepsFilters(t *testing.T) {
	t.Run("anonymous first in collection", func(t *testing.T) {
		var m objectValues
		observeScoped(&m, scopedTraffic(t, "", "GET", scopedOrigin+"/api/products", `{"items":[{"id":5}]}`))
		observeScoped(&m, scopedTraffic(t, "A", "GET", scopedOrigin+"/api/products", `{"items":[{"id":5}]}`))
		if got := observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/api/products/5", "")); len(got) != 0 {
			t.Fatalf("public catalog id counted: %v", got)
		}
	})
	t.Run("same page", func(t *testing.T) {
		var m objectValues
		observeScoped(&m, scopedTraffic(t, "A", "GET", scopedOrigin+"/api/orders/all", `{"orders":[{"id":7}]}`))
		observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/api/orders/all", `{"orders":[{"id":7}]}`))
		if got := observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/api/orders/7", "")); len(got) != 0 {
			t.Fatalf("id B saw on the same page counted: %v", got)
		}
	})
	t.Run("own earlier URL", func(t *testing.T) {
		var m objectValues
		observeScoped(&m, scopedTraffic(t, "A", "GET", scopedOrigin+"/api/orders/9", ""))
		observeScoped(&m, scopedTraffic(t, "B", "POST", scopedOrigin+"/api/orders", `{"id":9}`))
		if got := observeScoped(&m, scopedTraffic(t, "A", "GET", scopedOrigin+"/api/orders/9?x=1", "")); len(got) != 0 {
			t.Fatalf("value A put in an earlier URL counted: %v", got)
		}
	})
}

// 범위에서 처음 출처를 정하지 않은 숫자(다른 컬렉션 응답에만 나옴)는 지금처럼 전역 값으로 판정한다.
func TestScopedNumericValueFallsBackToGlobal(t *testing.T) {
	var m objectValues
	observeScoped(&m, scopedTraffic(t, "A", "POST", scopedOrigin+"/api/merchant/contact", `{"report_id":5}`))
	if got := observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/api/mechanic/report?report_id=5", "")); strings.Join(got, ",") != "A" {
		t.Fatalf("out-of-scope value lost its global source: %v", got)
	}
}

func TestURLObjectComponentsScoped(t *testing.T) {
	u, err := url.Parse("https://shop.test/a/b%2Fc/12?x=7&y=z")
	if err != nil {
		t.Fatal(err)
	}
	out, scoped := urlObjectComponentsScoped(u)
	if len(out) != len(scoped) {
		t.Fatalf("components %v and scoped %v differ in length", out, scoped)
	}
	got := map[string]string{}
	for i, v := range out {
		got[v] = scoped[i]
	}
	want := map[string]string{"a": "", "b/c": "", "12": "/a/b%2Fc\x0112", "7": "/a/b%2Fc/12\x017", "z": ""}
	if len(got) != len(want) {
		t.Fatalf("components %v", got)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("scoped %q = %q, want %q", k, got[k], v)
		}
	}
	if plain := urlObjectComponents(u); len(plain) != len(out) {
		t.Fatalf("urlObjectComponents changed: %v vs %v", plain, out)
	}
	for _, tc := range []struct {
		path string
		want []string
	}{
		{"https://shop.test/api/orders/12", []string{"/api/orders/12", "/api/orders"}},
		{"https://shop.test/api/orders/", []string{"/api/orders", "/api"}},
		{"https://shop.test/", []string{"/"}},
	} {
		u, _ := url.Parse(tc.path)
		if got := requestScopes(u); !slices.Equal(got, tc.want) {
			t.Fatalf("requestScopes(%s) = %v, want %v", tc.path, got, tc.want)
		}
	}
}

func TestScopedNumericValueKeyBudget(t *testing.T) {
	if got := scopedValueKeys(scopedOrigin, []string{"", ""}); got != nil {
		t.Fatalf("nonnumeric URL reserved scoped keys: %v", got)
	}
	noNumber := scopedTraffic(t, "A", "GET", scopedOrigin+"/api/orders", "")
	obs := HTTPObservation{ForwardAttempted: true, RequestURLDigest: "d", StatusCode: 200}
	p, ok := prepareObjectValues(&obs, noNumber)
	if !ok || p.keyCount() != len(p.request.urlKeys) || len(p.request.urlScopedKeys) != 0 {
		t.Fatalf("nonnumeric URL key budget = %d, URL keys = %d", p.keyCount(), len(p.request.urlKeys))
	}
	withNumber := scopedTraffic(t, "A", "GET", scopedOrigin+"/api/orders/12", `{"id":12}`)
	p, ok = prepareObjectValues(&obs, withNumber)
	// 늦은 귀속 키 예산은 응답 속 다른 계정 값 신호의 통째 값·되울림 키도 센다(기다리는 동안 같이 든다).
	if !ok || len(p.request.urlKeys) != len(p.request.urlScopedKeys) || p.keyCount() !=
		len(p.request.urlKeys)+len(p.request.urlScopedKeys)+len(p.response.responseKeys)+len(p.response.wholeKeys)+len(p.response.echoKeys) ||
		len(p.response.wholeKeys) == 0 || len(p.response.echoKeys) != len(p.request.urlKeys) {
		t.Fatalf("numeric URL key budget = %d, URL keys = %d, scoped keys = %d, response keys = %d, whole = %d, echo = %d",
			p.keyCount(), len(p.request.urlKeys), len(p.request.urlScopedKeys), len(p.response.responseKeys), len(p.response.wholeKeys), len(p.response.echoKeys))
	}
}

// 범위 처음 출처는 항목 자신의 id 칸뿐이다(민준 2026-12-10). 외래 키 칸(product_id·userId·order_id), 이름에 컬렉션이 붙은 항목 칸
// (orderId — 계약 한계), 항목이 품은 객체·배열의 id는 범위 값을 만들지 않는다.
func TestWholeNumericValues(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"root item and its embedded objects", `{"id":12,"quantity":34,"price":56,"product_id":2,"userId":3,"items":[{"id":78},{"id":"79"}],"nested":{"id":95},"id2":{"id":96}}`, []string{"12"}},
		{"root array items", `[{"id":1,"product_id":2,"product":{"id":3}},{"ID":"4","owner":{"id":5}},{"orderId":6},[{"id":7}]]`, []string{"1", "4"}},
		{"wrapped list items", `{"orders":[{"id":7,"product_id":2,"product":{"id":3},"lines":[{"id":4}]},{"Id":8}],"count":2,"user":{"id":9}}`, []string{"7", "8"}},
		{"wrapped list behind root id", `{"orders":[{"id":7}],"id":12}`, []string{"12"}},
		{"id array", `{"id":[21,22],"tags":[{"id":23}]}`, []string{"21", "22"}},
		{"escaped id key", `[{"\u0069d":31}]`, []string{"31"}},
		{"wrapper object is not a list", `{"order":{"id":41,"product":{"id":42}}}`, nil},
		{"foreign key only", `{"orders":[{"order_id":"51","orderId":52,"userId":53,"paid":54}]}`, nil},
	} {
		if got := wholeNumericValues([]byte(tc.body), "application/json"); !slices.Equal(got, tc.want) {
			t.Fatalf("%s: json item IDs = %v, want %v", tc.name, got, tc.want)
		}
	}
	got := wholeNumericValues([]byte(`id=12&quantity=56&order_id=34&productId=78&paid=99`), "application/x-www-form-urlencoded")
	if !slices.Equal(got, []string{"12"}) {
		t.Fatalf("form ID fields = %v", got)
	}
	got = wholeNumericValues([]byte(`order%5Fid=%31%32&i%64=%35%36&quantity=12%`), "application/x-www-form-urlencoded")
	if !slices.Equal(got, []string{"56"}) {
		t.Fatalf("decoded form ID fields = %v", got)
	}
	cutForm := strings.Repeat("x", MaxObjectValueScanBytes-len("&id=12")) + "&id=123"
	if got := wholeNumericValues([]byte(cutForm), "application/x-www-form-urlencoded"); len(got) != 0 {
		t.Fatalf("cut form value counted: %v", got)
	}
	// 앞 1 MiB만 훑은 최상위 객체는 뒤에 자기 id 칸이 있을 수 있어 바로 아래 배열을 감싼 목록으로 보지 않는다.
	cutWrapper := []byte(`{"items":[{"id":61}],"t":"` + strings.Repeat("x", MaxObjectValueScanBytes) + `","id":62}`)
	if got := wholeNumericValues(cutWrapper, "application/json"); len(got) != 0 {
		t.Fatalf("list under a cut root object counted: %v", got)
	}
	if got := wholeNumericValues([]byte(`order 12 sent`), "text/plain"); len(got) != 0 {
		t.Fatalf("text words = %v", got)
	}
	// 훑기 경계에 걸친 문자열의 낱말(12)은 통째 값이 아니다. 전역 값 뽑기는 지금처럼 그 낱말을 쓴다.
	cut := []byte(`{"id":7,"t":"` + strings.Repeat("x", MaxObjectValueScanBytes-20) + ` 12 ` + strings.Repeat("y", 64) + `"}`)
	if got := wholeNumericValues(cut, "application/json"); !slices.Equal(got, []string{"7"}) {
		t.Fatalf("cut string words = %v", got)
	}
	if got := objectValuesFrom(cut, "application/json"); !slices.Contains(got, "12") {
		t.Fatalf("global values lost the cut string's words: %v", got)
	}
}

func TestScopedNumericValueDoesNotCollideWithGlobalControlString(t *testing.T) {
	var m objectValues
	observeScoped(&m, scopedTraffic(t, "A", "GET", scopedOrigin+"/api/me", `{"value":"/api/orders\u000112"}`))
	observeScoped(&m, scopedTraffic(t, "B", "POST", scopedOrigin+"/api/orders", `{"id":12}`))
	if got := observeScoped(&m, scopedTraffic(t, "A", "GET", scopedOrigin+"/api/orders/12", "")); !slices.Equal(got, []string{"B"}) {
		t.Fatalf("global control string took scoped source: %v", got)
	}
}

func TestScopedNumericValueLateAttributionReplaysURLKeys(t *testing.T) {
	var m objectValues
	firstOrder := m.reserveOrder()
	first := scopedTraffic(t, "", "POST", scopedOrigin+"/api/orders", `{"id":12}`)
	first.order, first.responseOrder = firstOrder, 4
	obs := HTTPObservation{ForwardAttempted: true, RequestURLDigest: "d", StatusCode: 200}
	p, ok := prepareObjectValues(&obs, first)
	if !ok {
		t.Fatal("first source was not prepared")
	}
	d := m.deferOrder(firstOrder, p)
	if d == nil {
		t.Fatal("first source was not deferred")
	}
	m.releaseOrder(firstOrder)

	second := scopedTraffic(t, "B", "POST", scopedOrigin+"/api/orders", `{"id":12}`)
	second.order, second.responseOrder = 2, 5
	observeScoped(&m, second)
	query := scopedTraffic(t, "C", "GET", scopedOrigin+"/api/orders/12", "")
	query.order = 6
	queryObs := HTTPObservation{ForwardAttempted: true, RequestURLDigest: "d", StatusCode: 200, AttemptRef: "query"}
	m.observe(&queryObs, query)
	if !slices.Equal(queryObs.URLValueAccountRefs, []string{"B"}) {
		t.Fatalf("source before late attribution = %v", queryObs.URLValueAccountRefs)
	}
	if !m.settleDeferred(d, "A") {
		t.Fatal("late source did not settle")
	}
	if refs, ok := m.refsForAttempt("query"); !ok || !slices.Equal(refs, []string{"A"}) {
		t.Fatalf("replayed scoped URL refs = %v, found %v", refs, ok)
	}
	if got := observeScoped(&m, scopedTraffic(t, "C", "GET", scopedOrigin+"/api/orders/12?v=2", "")); len(got) != 0 {
		t.Fatalf("C's earlier URL was not restored after replay: %v", got)
	}
}

// 다시 보낸 같은 요청은 처음 판정을 따른다(계약 §1). 처음 보낼 때 범위 출처가 없어 전역 값(A)으로 셌고 그 뒤 범위 출처가 정해져도,
// 같은 요청을 다시 보내면 그대로 센다. 처음 세지 않은 요청(전역 값이 자기 값)은 범위 출처가 뒤에 정해져도 다시 보낸 것을 세지
// 않는다.
func TestScopedNumericValueRepeatKeepsFirstJudgment(t *testing.T) {
	t.Run("undecided collection falls back to global", func(t *testing.T) {
		var m objectValues
		observeScoped(&m, scopedTraffic(t, "A", "GET", scopedOrigin+"/api/me", `{"id":12}`))
		// URL에서만 본 범위 키는 아직 출처가 없다. B의 첫 요청은 전역 A 출처로 판정해야 한다.
		observeScoped(&m, scopedTraffic(t, "A", "GET", scopedOrigin+"/api/orders/12?view=summary", ""))
		for range 2 {
			if got := observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/api/orders/12", "")); !slices.Equal(got, []string{"A"}) {
				t.Fatalf("undecided collection hid global source on first or repeated request: %v", got)
			}
		}
	})
	t.Run("counted first", func(t *testing.T) {
		var m objectValues
		observeScoped(&m, scopedTraffic(t, "A", "GET", scopedOrigin+"/api/me", `{"id":12}`))
		if got := observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/api/orders/12", "")); strings.Join(got, ",") != "A" {
			t.Fatalf("first send = %v", got)
		}
		observeScoped(&m, scopedTraffic(t, "A", "GET", scopedOrigin+"/api/orders/all", `{"orders":[{"id":12}]}`))
		if got := observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/api/orders/12", "")); strings.Join(got, ",") != "A" {
			t.Fatalf("repeat after the collection source was decided = %v", got)
		}
		if got := observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/api/orders/12?v=2", "")); len(got) != 0 {
			t.Fatalf("value from B's earlier URL counted on another request: %v", got)
		}
	})
	t.Run("not counted first", func(t *testing.T) {
		var m objectValues
		observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/api/me", `{"id":12}`))
		if got := observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/api/orders/12", "")); len(got) != 0 {
			t.Fatalf("first send = %v", got)
		}
		observeScoped(&m, scopedTraffic(t, "A", "GET", scopedOrigin+"/api/orders/all", `{"orders":[{"id":12}]}`))
		if got := observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/api/orders/12", "")); len(got) != 0 {
			t.Fatalf("repeat counted though the first send was not: %v", got)
		}
	})
}

// 12/9 흐름 확인 체인 NodeGoat 순서 그대로: 세션 없는 JS의 낱말 2·3이 전역 값을 근거 아님으로 굳혔다. A 대시보드 링크
// /allocations/2는 링크 경로 범위(/allocations, 2)에서 A가 처음 출처라, B가 처음 보낸 /allocations/2는 A 값이다. A가 B 링크를
// 보기 전에 URL로 먼저 넣은 3은 A에게 근거가 아니다(B 링크가 뒤에 처음 출처를 정해도).
func TestScopedHTMLLinkNodeGoatOrder(t *testing.T) {
	const origin = "http://nodegoat.test:4000"
	var m objectValues
	observeScoped(&m, scopedTrafficAs(t, "", "GET", origin+"/vendor/chart.min.js", "application/javascript", `var w=2,h=3;`))
	observeScoped(&m, scopedTrafficAs(t, "A", "GET", origin+"/dashboard", "text/html",
		`<ul><li><a href="/allocations/2">Allocations</a></li><li><a href="/memos">Memos</a></li></ul>`))
	if got := observeScoped(&m, scopedTraffic(t, "A", "GET", origin+"/allocations/2", "")); len(got) != 0 {
		t.Fatalf("A's own allocation counted: %v", got)
	}
	observeScoped(&m, scopedTraffic(t, "A", "GET", origin+"/allocations/3", ""))
	observeScoped(&m, scopedTrafficAs(t, "B", "GET", origin+"/dashboard", "text/html",
		`<ul><li><a href="/allocations/3">Allocations</a></li><li><a href="/memos">Memos</a></li></ul>`))
	if refs := m.crossAccountRefs(origin, []string{"allocations", "2"}, "B"); len(refs) != 0 {
		t.Fatalf("global-only lookup should still lose 2 to the anonymous script: %v", refs)
	}
	if got := observeScoped(&m, scopedTraffic(t, "B", "GET", origin+"/allocations/2", "")); strings.Join(got, ",") != "A" {
		t.Fatalf("B's first request for A's linked allocation = %v", got)
	}
	if got := observeScoped(&m, scopedTraffic(t, "A", "GET", origin+"/allocations/3", "")); len(got) != 0 {
		t.Fatalf("value A put in a URL before B's link counted: %v", got)
	}
	if got := observeScoped(&m, scopedTraffic(t, "B", "GET", origin+"/allocations/3", "")); len(got) != 0 {
		t.Fatalf("B's own allocation counted: %v", got)
	}
	if got := observeScoped(&m, scopedTraffic(t, "B", "GET", origin+"/memos", "")); len(got) != 0 {
		t.Fatalf("menu word counted: %v", got)
	}
}

// 두 계정의 서로 다른 페이지에 나온 같은 숫자 메뉴 링크의 숫자(범위 키)는 B의 자기 화면 값이므로 A 값 근거가 아니다.
// A 화면에만 나온 객체 링크는 B의 첫 요청에서 여전히 A 값으로 센다. 링크 경로 낱말(pages·feed)은 전역 키라 HTML 거르기를
// 받지 않으므로(민준 2026-12-10), 숫자 자리만 보도록 세션 없는 스크립트가 그 낱말을 먼저 근거 아님으로 정한다.
func TestScopedHTMLLinkCommonMenuAndPrivateObject(t *testing.T) {
	t.Run("common menu", func(t *testing.T) {
		var m objectValues
		observeScoped(&m, scopedTrafficAs(t, "", "GET", scopedOrigin+"/app.js", "application/javascript", `var nav="pages";`))
		observeScoped(&m, scopedTrafficAs(t, "A", "GET", scopedOrigin+"/a-home", "text/html", `<a href="/pages/1">menu</a>`))
		observeScoped(&m, scopedTrafficAs(t, "B", "GET", scopedOrigin+"/b-home", "text/html", `<a href="/pages/1">menu</a>`))
		if got := observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/pages/1", "")); len(got) != 0 {
			t.Fatalf("common menu link counted as A object: %v", got)
		}
	})
	t.Run("common page query", func(t *testing.T) {
		var m objectValues
		observeScoped(&m, scopedTrafficAs(t, "", "GET", scopedOrigin+"/app.js", "application/javascript", `var nav="feed";`))
		observeScoped(&m, scopedTrafficAs(t, "A", "GET", scopedOrigin+"/a-home", "text/html", `<a href="/feed?page=2">menu</a>`))
		observeScoped(&m, scopedTrafficAs(t, "B", "GET", scopedOrigin+"/b-home", "text/html", `<a href="/feed?page=2">menu</a>`))
		if got := observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/feed?page=2", "")); len(got) != 0 {
			t.Fatalf("common page query counted as A object: %v", got)
		}
	})
	t.Run("A-only object", func(t *testing.T) {
		var m objectValues
		// 전역 값 2는 세션 없는 스크립트가 차지한다. B 요청은 HTML 링크의 범위 출처로만 센다.
		observeScoped(&m, scopedTrafficAs(t, "", "GET", scopedOrigin+"/app.js", "application/javascript", `var n=2;`))
		observeScoped(&m, scopedTrafficAs(t, "A", "GET", scopedOrigin+"/a-home", "text/html", `<a href="/allocations/2">object</a>`))
		observeScoped(&m, scopedTrafficAs(t, "B", "GET", scopedOrigin+"/b-home", "text/html", `<a href="/allocations/3">own object</a>`))
		for range 2 {
			if got := observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/allocations/2", "")); !slices.Equal(got, []string{"A"}) {
				t.Fatalf("A-only scoped link lost its owner on first or repeated request: %v", got)
			}
		}
	})
}

// HTML 메뉴 거르기는 JSON의 실제 객체 ID가 B 목록에도 나온 경우를 막지 않는다.
func TestScopedJSONObjectStillCountsAfterOtherAccountList(t *testing.T) {
	var m objectValues
	observeScoped(&m, scopedTraffic(t, "A", "POST", scopedOrigin+"/api/orders", `{"id":2}`))
	observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/api/orders/all", `{"orders":[{"id":2}]}`))
	if got := observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/api/orders/2", "")); !slices.Equal(got, []string{"A"}) {
		t.Fatalf("A's object in B's list lost its owner: %v", got)
	}
}

// 링크 범위 값도 거르기를 그대로 받는다: 세션 없는 페이지에 처음 나온 링크, 두 계정이 같은 페이지에서 본 링크는 근거가 아니다.
func TestScopedHTMLLinkKeepsFilters(t *testing.T) {
	t.Run("anonymous page first", func(t *testing.T) {
		var m objectValues
		observeScoped(&m, scopedTrafficAs(t, "", "GET", scopedOrigin+"/catalog", "text/html", `<a href="/items/7">x</a>`))
		observeScoped(&m, scopedTrafficAs(t, "A", "GET", scopedOrigin+"/home", "text/html", `<a href="/items/7">x</a>`))
		if got := observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/items/7", "")); len(got) != 0 {
			t.Fatalf("public link counted: %v", got)
		}
	})
	t.Run("same page", func(t *testing.T) {
		var m objectValues
		observeScoped(&m, scopedTrafficAs(t, "A", "GET", scopedOrigin+"/team", "text/html", `<a href="/users/3">x</a>`))
		observeScoped(&m, scopedTrafficAs(t, "B", "GET", scopedOrigin+"/team", "text/html", `<a href="/users/3">x</a>`))
		if got := observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/users/3", "")); len(got) != 0 {
			t.Fatalf("link B saw on the same page counted: %v", got)
		}
	})
	t.Run("form values make no scoped value", func(t *testing.T) {
		var m objectValues
		observeScoped(&m, scopedTrafficAs(t, "", "GET", scopedOrigin+"/app.js", "application/javascript", `var n=4;`))
		observeScoped(&m, scopedTrafficAs(t, "A", "GET", scopedOrigin+"/benefits", "text/html", `<input type="hidden" name="userId" value="4">`))
		if got := observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/users/4", "")); len(got) != 0 {
			t.Fatalf("form value took a collection scope: %v", got)
		}
	})
}

func TestHTMLLinkScopedValues(t *testing.T) {
	base, err := url.Parse("https://shop.test/app/dashboard?tab=1")
	if err != nil {
		t.Fatal(err)
	}
	body := `<a href="items/5">a</a><a href="/orders/12?line=3">b</a><a href="https://other.test/items/9">c</a>` +
		`<a href="mailto:x@shop.test">d</a><a href="javascript:go(8)">e</a><form action="../users/6/edit"></form>` +
		`<img src="/img/logo.png"><input value="77"><a href="/items/5">abs</a><a href="items/5">dup</a>`
	got := htmlLinkScopedValues([]byte(body), "text/html; charset=utf-8", base)
	want := []string{"/app/items\x015", "/orders\x0112", "/orders/12\x013", "/users\x016", "/items\x015"}
	if !slices.Equal(got, want) {
		t.Fatalf("htmlLinkScopedValues = %q, want %q", got, want)
	}
	if got := htmlLinkScopedValues([]byte(body), "application/json", base); got != nil {
		t.Fatalf("non-HTML = %q", got)
	}
	if got := htmlLinkScopedValues([]byte(body), "text/html", nil); got != nil {
		t.Fatalf("no base = %q", got)
	}
}

func TestHTMLLinkScopedValuesBaseElement(t *testing.T) {
	base, err := url.Parse("https://shop.test/accounts/dashboard")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"same origin base", `<a href="items/5">before</a><base href="/catalog/"><a href="items/6">after</a>`,
			[]string{"/catalog/items\x015", "/catalog/items\x016"}},
		{"first of two base elements", `<base href="/first/"><base href="/second/"><a href="items/5">item</a>`,
			[]string{"/first/items\x015"}},
		{"base repeats earlier link", `<a href="/catalog/">catalog</a><base href="/catalog/"><a href="items/5">item</a>`,
			[]string{"/catalog/items\x015"}},
		{"external base", `<base href="https://other.test/"><a href="items/5">relative</a><a href="/items/6">root</a><a href="https://shop.test/items/7">absolute</a>`,
			[]string{"/items\x017"}},
		{"invalid base", `<base href="%zz"><a href="items/5">relative</a><a href="https://shop.test/items/7">absolute</a>`,
			[]string{"/items\x017"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := htmlLinkScopedValues([]byte(tc.body), "text/html", base); !slices.Equal(got, tc.want) {
				t.Fatalf("htmlLinkScopedValues = %q, want %q", got, tc.want)
			}
		})
	}
}

// 값 수 상한에 먼저 닿아도 뒤의 base href를 읽어 앞서 모은 상대 링크의 기준을 바로잡는다.
func TestHTMLLinkScopedValuesBaseAfterValueLimit(t *testing.T) {
	base, err := url.Parse("https://shop.test/accounts/dashboard")
	if err != nil {
		t.Fatal(err)
	}
	var body strings.Builder
	for i := 1; i <= MaxObjectValuesPerMessage; i++ {
		body.WriteString(`<a href="items/`)
		body.WriteString(strconv.Itoa(i))
		body.WriteString(`">item</a>`)
	}
	body.WriteString(`<base href="/catalog/">`)
	got := htmlLinkScopedValues([]byte(body.String()), "text/html", base)
	if len(got) != MaxObjectValuesPerMessage {
		t.Fatalf("late base href ignored after value limit: count=%d", len(got))
	}
	if got[0] != "/catalog/items\x011" || got[len(got)-1] != "/catalog/items\x01"+strconv.Itoa(MaxObjectValuesPerMessage) {
		t.Fatalf("late base href ignored after value limit: first=%q last=%q", got[0], got[len(got)-1])
	}
}

// 실제 E② 실행 경로로도 링크 범위 값이 들어간다(diagnostic.go가 요청 URL을 base로 넘김). 세션 없는 스크립트 낱말 2·6이 전역
// 값을 굳혀도, A 페이지 링크(상대 경로·질의 값)의 2·6은 B 요청의 A 값이다.
func TestScopedHTMLLinkThroughExecution(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/allowed/vendor/app.js":
			w.Header().Set("Content-Type", "application/javascript")
			_, _ = io.WriteString(w, `var cols = 2, rows = 6;`)
		case "/allowed/dashboard":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			user := r.Header.Get("Authorization")
			id := map[string]string{"Bearer synthetic-a": "2", "Bearer synthetic-b": "3"}[user]
			report := map[string]string{"Bearer synthetic-a": "6", "Bearer synthetic-b": "7"}[user]
			_, _ = io.WriteString(w, `<a href="allocations/`+id+`">Allocations</a><a href="/allowed/reports?report_id=`+report+`">Report</a>`)
		default:
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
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
	send("/allowed/vendor/app.js", "")
	send("/allowed/dashboard", "synthetic-a")
	// B도 자기 대시보드를 본다: 메뉴 낱말(allocations·reports)은 같은 페이지에서 본 값이라 빠지고, 남는 근거는 링크 범위 값뿐이다.
	send("/allowed/dashboard", "synthetic-b")
	if got := send("/allowed/allocations/2", "synthetic-b"); got != refA {
		t.Fatalf("B's request for A's relative link id = %q, want A", got)
	}
	if got := send("/allowed/reports?report_id=6", "synthetic-b"); got != refA {
		t.Fatalf("B's request for A's link query id = %q, want A", got)
	}
}

// 민준 2026-12-10: A의 주문 목록에 나온 외래 키 product_id 2와 품은 상품 객체의 id 3은 주문 컬렉션의 범위 출처가 아니다. B가 만든
// 주문 2·3을 B가 읽어도 A 값이 붙지 않고, A가 읽으면 B 값이다. 목록 항목 자신의 id 7은 그대로 A 값이다.
func TestScopedNumericValueIgnoresForeignKeyFields(t *testing.T) {
	var m objectValues
	observeScoped(&m, scopedTraffic(t, "A", "GET", scopedOrigin+"/api/orders/all",
		`{"orders":[{"id":7,"product_id":2,"userId":2,"product":{"id":3,"name":"seat"}}]}`))
	observeScoped(&m, scopedTraffic(t, "B", "POST", scopedOrigin+"/api/orders", `{"id":2}`))
	observeScoped(&m, scopedTraffic(t, "B", "POST", scopedOrigin+"/api/orders", `{"id":3}`))
	for _, id := range []string{"2", "3"} {
		if got := observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/api/orders/"+id, "")); len(got) != 0 {
			t.Fatalf("A's foreign key value owned B's order %s: %v", id, got)
		}
		if got := observeScoped(&m, scopedTraffic(t, "A", "GET", scopedOrigin+"/api/orders/"+id+"?view=1", "")); strings.Join(got, ",") != "B" {
			t.Fatalf("B's order %s not counted for A: %v", id, got)
		}
	}
	if got := observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/api/orders/7", "")); strings.Join(got, ",") != "A" {
		t.Fatalf("A's list item id lost its scoped source: %v", got)
	}
}

// A가 만든 주문 응답(최상위 항목)의 자기 id는 범위 출처지만, 그 항목이 품은 줄 항목 배열의 id는 아니다.
func TestScopedNumericValueIgnoresEmbeddedItemsOfOneObject(t *testing.T) {
	var m objectValues
	observeScoped(&m, scopedTraffic(t, "A", "POST", scopedOrigin+"/api/orders", `{"id":7,"items":[{"id":4,"qty":1}]}`))
	observeScoped(&m, scopedTraffic(t, "B", "POST", scopedOrigin+"/api/orders", `{"id":4}`))
	if got := observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/api/orders/4", "")); len(got) != 0 {
		t.Fatalf("A's embedded line item id owned B's order: %v", got)
	}
	if got := observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/api/orders/7", "")); strings.Join(got, ",") != "A" {
		t.Fatalf("A's created order id lost its scoped source: %v", got)
	}
}

// 민준 2026-12-10: HTML 거르기는 링크의 숫자 범위 키에만 건다. HTML에서 처음 나온 전역 값(링크의 문자열 ID, 폼 값)은 B가 뒤에
// 자기 목록에서 봐도 12/3 규칙대로 A 값이다. 경로 낱말은 세션 없는 스크립트가 먼저 근거 아님으로 정해 값 자리만 본다.
func TestScopedHTMLFilterOnlyForNumericLinkScope(t *testing.T) {
	t.Run("string ID in a link", func(t *testing.T) {
		var m objectValues
		observeScoped(&m, scopedTrafficAs(t, "", "GET", scopedOrigin+"/app.js", "application/javascript", `var nav="memos";`))
		observeScoped(&m, scopedTrafficAs(t, "A", "GET", scopedOrigin+"/a-home", "text/html", `<a href="/memos/m7xq2">my memo</a>`))
		observeScoped(&m, scopedTrafficAs(t, "B", "GET", scopedOrigin+"/b-list", "text/html", `<a href="/memos/m7xq2">shared</a>`))
		if got := observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/memos/m7xq2", "")); !slices.Equal(got, []string{"A"}) {
			t.Fatalf("A's HTML string ID seen later in B's list lost its owner: %v", got)
		}
	})
	t.Run("numeric form value", func(t *testing.T) {
		var m objectValues
		observeScoped(&m, scopedTrafficAs(t, "", "GET", scopedOrigin+"/app.js", "application/javascript", `var nav="users";`))
		observeScoped(&m, scopedTrafficAs(t, "A", "GET", scopedOrigin+"/a-profile", "text/html", `<input type="hidden" name="userId" value="4">`))
		observeScoped(&m, scopedTrafficAs(t, "B", "GET", scopedOrigin+"/b-team", "text/html", `<option value="4">tester a</option>`))
		if got := observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/users/4", "")); !slices.Equal(got, []string{"A"}) {
			t.Fatalf("A's HTML form value seen later by B lost its owner: %v", got)
		}
	})
	t.Run("numeric link scope", func(t *testing.T) {
		var m objectValues
		observeScoped(&m, scopedTrafficAs(t, "", "GET", scopedOrigin+"/app.js", "application/javascript", `var nav="allocations";`))
		observeScoped(&m, scopedTrafficAs(t, "A", "GET", scopedOrigin+"/a-home", "text/html", `<a href="/allocations/2">mine</a>`))
		observeScoped(&m, scopedTrafficAs(t, "B", "GET", scopedOrigin+"/b-list", "text/html", `<a href="/allocations/2">seen</a>`))
		if got := observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/allocations/2", "")); len(got) != 0 {
			t.Fatalf("numeric HTML link B saw on its own page counted: %v", got)
		}
	})
	// 경로 낱말은 전역 키라 다른 페이지 공통 메뉴에서도 12/3 규칙대로 센다(같은 페이지·경로 틀 거르기만 받는다, 계약 한계).
	t.Run("menu word on different pages", func(t *testing.T) {
		var m objectValues
		observeScoped(&m, scopedTrafficAs(t, "A", "GET", scopedOrigin+"/a-home", "text/html", `<a href="/pages/1">menu</a>`))
		observeScoped(&m, scopedTrafficAs(t, "B", "GET", scopedOrigin+"/b-home", "text/html", `<a href="/pages/1">menu</a>`))
		if got := observeScoped(&m, scopedTraffic(t, "B", "GET", scopedOrigin+"/pages/1", "")); !slices.Equal(got, []string{"A"}) {
			t.Fatalf("menu path word judgment changed: %v", got)
		}
	})
}
