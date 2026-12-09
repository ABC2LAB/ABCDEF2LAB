package e2proxy

import (
	"net/url"
	"slices"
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
		scopes: requestScopes(u)}
	if response != "" {
		traffic.responseUsable, traffic.response, traffic.responseType = true, []byte(response), "application/json"
	}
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
	if !ok || len(p.request.urlKeys) != len(p.request.urlScopedKeys) || p.keyCount() !=
		len(p.request.urlKeys)+len(p.request.urlScopedKeys)+len(p.response.responseKeys) {
		t.Fatalf("numeric URL key budget = %d, URL keys = %d, scoped keys = %d, response keys = %d",
			p.keyCount(), len(p.request.urlKeys), len(p.request.urlScopedKeys), len(p.response.responseKeys))
	}
}

func TestWholeNumericValues(t *testing.T) {
	got := wholeNumericValues([]byte(`{"id":12,"quantity":34,"price":56,"orders":[{"order_id":"78"},{"orderId":90},{"orderID":[91,92]},{"paid":93},{"PAID":94},{"orderid":96}],"nested":{"id":95},"idObject":{"quantity":96}}`), "application/json")
	if !slices.Equal(got, []string{"12", "78", "90", "91", "92", "95"}) {
		t.Fatalf("json ID fields = %v", got)
	}
	got = wholeNumericValues([]byte(`id=12&quantity=56&order_id=34&paid=99`), "application/x-www-form-urlencoded")
	if !slices.Equal(got, []string{"12", "34"}) {
		t.Fatalf("form ID fields = %v", got)
	}
	got = wholeNumericValues([]byte(`order%5Fid=%31%32&id=56&quantity=12%`), "application/x-www-form-urlencoded")
	if !slices.Equal(got, []string{"12", "56"}) {
		t.Fatalf("decoded form ID fields = %v", got)
	}
	cutForm := strings.Repeat("x", MaxObjectValueScanBytes-len("&id=12")) + "&id=123"
	if got := wholeNumericValues([]byte(cutForm), "application/x-www-form-urlencoded"); len(got) != 0 {
		t.Fatalf("cut form value counted: %v", got)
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
