package e2proxy

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// 응답 값 노출 신호(작업 73 D1, docs/contracts/response-value-account-refs.md): B가 받은 JSON 응답에 A 트래픽에서 먼저 나온 식별자
// 모양 값이 B에게 처음 나오면 그 응답 관찰에 A의 계정 판을 싣는다.

const exposureOrigin = "https://app.test"

// exposureTraffic은 시도 번호와 요청 본문을 정한 scopedTraffic이다.
func exposureTraffic(t *testing.T, account, method, path, request, contentType, response string) objectTraffic {
	t.Helper()
	traffic := scopedTrafficAs(t, account, method, exposureOrigin+path, contentType, response)
	if request != "" {
		traffic.request, traffic.requestType, traffic.requestUsable = []byte(request), "application/json", true
	}
	return traffic
}

func observeExposure(m *objectValues, attempt string, traffic objectTraffic) HTTPObservation {
	obs := HTTPObservation{ForwardAttempted: true, RequestURLDigest: "d", StatusCode: 200, AttemptRef: attempt}
	m.observe(&obs, traffic)
	return obs
}

func exposureRefs(o HTTPObservation) string { return strings.Join(o.ResponseValueAccountRefs, ",") }

const (
	exposureEmail   = "alice.a@example.test"
	exposureVehicle = "7f3c9a2e-11aa-4b2c-9d3e-0a1b2c3d4e5f"
)

// crAPI 커뮤니티 모양: A 응답의 이메일·차량 UUID가 B의 목록 응답에 나온다. 객체 ID를 바꾸지 않은 다른 계정 데이터 노출 신호다.
// 같은 값은 B에게 처음 나온 응답에만 싣는다.
func TestResponseValueRefsFirstExposure(t *testing.T) {
	var m objectValues
	a := observeExposure(&m, "a1", exposureTraffic(t, "A", "GET", "/api/me", "", "application/json",
		`{"email":"`+exposureEmail+`","vehicle":"`+exposureVehicle+`"}`))
	if exposureRefs(a) != "" {
		t.Fatalf("own response counted: %+v", a)
	}
	b := observeExposure(&m, "b1", exposureTraffic(t, "B", "GET", "/api/community/posts", "", "application/json",
		`{"posts":[{"author":"`+exposureEmail+`","vehicleid":"`+exposureVehicle+`"}]}`))
	if exposureRefs(b) != "A" || len(b.URLValueAccountRefs) != 0 {
		t.Fatalf("A's values in B's list: %+v", b)
	}
	if got, ok := m.responseRefsForAttempt("b1"); !ok || strings.Join(got, ",") != "A" {
		t.Fatalf("stored response refs: %v %v", got, ok)
	}
	again := observeExposure(&m, "b2", exposureTraffic(t, "B", "GET", "/api/community/posts", "", "application/json",
		`{"posts":[{"author":"`+exposureEmail+`"}]}`))
	if exposureRefs(again) != "" {
		t.Fatalf("value already seen by B counted again: %+v", again)
	}
}

// 한 응답에 서로 다른 다섯 계정의 값이 처음 나타나도 계정 판은 정렬한 앞 네 개까지만 싣는다.
func TestResponseValueRefsCapPerObservation(t *testing.T) {
	var m objectValues
	values := make([]string, 0, 5)
	for i := range 5 {
		suffix := strconv.Itoa(i)
		value := "owner" + suffix + "@example.test"
		values = append(values, value)
		observeExposure(&m, "a"+suffix, exposureTraffic(t, "A"+suffix, "GET", "/api/accounts/"+suffix, "", "application/json",
			`{"email":"`+value+`"}`))
	}
	b := observeExposure(&m, "b1", exposureTraffic(t, "B", "GET", "/api/community/posts", "", "application/json",
		`{"owners":["`+strings.Join(values, `","`)+`"]}`))
	const want = "A0,A1,A2,A3"
	if got := exposureRefs(b); got != want {
		t.Fatalf("한 관찰의 계정 판 상한: got %q, want %q", got, want)
	}
	if stored, ok := m.responseRefsForAttempt("b1"); !ok || strings.Join(stored, ",") != want {
		t.Fatalf("저장된 계정 판 상한: refs=%v ok=%v", stored, ok)
	}
}

// 짧은 값·상태 낱말·숫자로만 된 값·시각·글 속 낱말은 계정과 상관없이 여러 화면에 나와 세지 않는다.
func TestResponseValueRefsIgnoreCommonValues(t *testing.T) {
	var m objectValues
	observeExposure(&m, "a1", exposureTraffic(t, "A", "GET", "/api/orders", "", "application/json",
		`[{"status":"delivered","total":12345678,"code":"A1","created":"2026-12-09T13:12:44","note":"ship to `+exposureEmail+` today"}]`))
	b := observeExposure(&m, "b1", exposureTraffic(t, "B", "GET", "/api/summary", "", "application/json",
		`{"status":"delivered","total":12345678,"code":"A1","created":"2026-12-09T13:40:01"}`))
	if exposureRefs(b) != "" {
		t.Fatalf("common values counted: %+v", b)
	}
}

// 같은 요청·같은 경로 틀(숫자 ID만 다름)에서 두 계정이 보는 값은 화면 장식이다.
func TestResponseValueRefsSkipSamePage(t *testing.T) {
	var m objectValues
	observeExposure(&m, "a1", exposureTraffic(t, "A", "GET", "/api/config", "", "application/json", `{"build":"rel2026a1b2"}`))
	if b := observeExposure(&m, "b1", exposureTraffic(t, "B", "GET", "/api/config", "", "application/json", `{"build":"rel2026a1b2"}`)); exposureRefs(b) != "" {
		t.Fatalf("same page counted: %+v", b)
	}
	observeExposure(&m, "a2", exposureTraffic(t, "A", "GET", "/api/items/1", "", "application/json", `{"etag":"tag9f8e7d6c"}`))
	if b := observeExposure(&m, "b2", exposureTraffic(t, "B", "GET", "/api/items/2", "", "application/json", `{"etag":"tag9f8e7d6c"}`)); exposureRefs(b) != "" {
		t.Fatalf("same path shape counted: %+v", b)
	}
}

// B가 보낸 값(요청 URL·요청 본문)이 응답에 돌아온 것은 노출이 아니다. URL 값은 기존 URL 판정이 맡는다.
func TestResponseValueRefsSkipEchoOfSentValues(t *testing.T) {
	var m objectValues
	observeExposure(&m, "a1", exposureTraffic(t, "A", "GET", "/api/me", "", "application/json",
		`{"email":"`+exposureEmail+`","vehicle":"`+exposureVehicle+`"}`))
	byURL := observeExposure(&m, "b1", exposureTraffic(t, "B", "GET", "/api/users/"+exposureEmail, "", "application/json",
		`{"email":"`+exposureEmail+`"}`))
	if exposureRefs(byURL) != "" || strings.Join(byURL.URLValueAccountRefs, ",") != "A" {
		t.Fatalf("URL echo: %+v", byURL)
	}
	byBody := observeExposure(&m, "b2", exposureTraffic(t, "B", "POST", "/api/search", `{"q":"`+exposureVehicle+`"}`, "application/json",
		`{"results":[{"vehicle":"`+exposureVehicle+`"}]}`))
	if exposureRefs(byBody) != "" {
		t.Fatalf("request body echo: %+v", byBody)
	}
}

// 세션 없는 응답에 먼저 나온 값은 공개 값이라 세지 않는다. 세션 없는 응답은 신호도 받지 않는다.
func TestResponseValueRefsSkipPublicValues(t *testing.T) {
	var m objectValues
	observeExposure(&m, "p1", exposureTraffic(t, "", "GET", "/api/public", "", "application/json", `{"sku":"sku7a8b9c0d"}`))
	observeExposure(&m, "a1", exposureTraffic(t, "A", "GET", "/api/cart", "", "application/json", `{"sku":"sku7a8b9c0d","owner":"`+exposureEmail+`"}`))
	if b := observeExposure(&m, "b1", exposureTraffic(t, "B", "GET", "/api/wishlist", "", "application/json", `{"sku":"sku7a8b9c0d"}`)); exposureRefs(b) != "" {
		t.Fatalf("public value counted: %+v", b)
	}
	if anon := observeExposure(&m, "p2", exposureTraffic(t, "", "GET", "/api/feed", "", "application/json", `{"owner":"`+exposureEmail+`"}`)); exposureRefs(anon) != "" {
		t.Fatalf("anonymous response got a signal: %+v", anon)
	}
}

// 같은 컬렉션의 항목 id(숫자)는 이 요청 경로 범위로만 본다. A가 만든 주문 8이 B의 주문 목록에 나오면 A, 상품 목록의 상품 8은 아니다.
func TestResponseValueRefsScopedItemIDs(t *testing.T) {
	var m objectValues
	observeExposure(&m, "a1", exposureTraffic(t, "A", "POST", "/api/orders", `{"product_id":8,"quantity":1}`, "application/json", `{"id":8}`))
	if p := observeExposure(&m, "b1", exposureTraffic(t, "B", "GET", "/api/products", "", "application/json", `[{"id":8,"name":"chair"}]`)); exposureRefs(p) != "" {
		t.Fatalf("product 8 counted as A's order: %+v", p)
	}
	observeExposure(&m, "b2", exposureTraffic(t, "B", "POST", "/api/orders", `{"product_id":8,"quantity":1}`, "application/json", `{"id":9}`))
	o := observeExposure(&m, "b3", exposureTraffic(t, "B", "GET", "/api/orders", "", "application/json", `{"orders":[{"id":8},{"id":9}]}`))
	if exposureRefs(o) != "A" {
		t.Fatalf("A's order 8 in B's order list: %+v", o)
	}
}

// 본문 값 상한으로 기억하지 못한 값은 노출 신호에도 쓰지 않는다. 그렇지 않으면 B의 seenBy가 남지 않아
// 같은 큰 응답을 받을 때마다 첫 노출로 잘못 잡힌다.
func TestResponseValueRefsSkipUnrememberedValues(t *testing.T) {
	var m objectValues
	observeExposure(&m, "a1", exposureTraffic(t, "A", "GET", "/api/me", "", "application/json", `{"email":"`+exposureEmail+`"}`))
	var body strings.Builder
	body.WriteByte('[')
	for i := 0; i < MaxObjectValuesPerMessage; i++ {
		body.WriteString(`"w`)
		body.WriteString(strconv.Itoa(i))
		body.WriteString(`",`)
	}
	body.WriteString(`"` + exposureEmail + `"]`)
	for _, attempt := range []string{"b1", "b2"} {
		b := observeExposure(&m, attempt, exposureTraffic(t, "B", "GET", "/api/feed", "", "application/json", body.String()))
		if exposureRefs(b) != "" {
			t.Fatalf("unremembered value counted on %s: %+v", attempt, b)
		}
	}
}

// HTML 응답은 보지 않는다(링크·폼 값은 대개 화면 장식이다).
func TestResponseValueRefsSkipHTML(t *testing.T) {
	var m objectValues
	observeExposure(&m, "a1", exposureTraffic(t, "A", "GET", "/api/me", "", "application/json", `{"ref":"ord_a1b2c3d4"}`))
	b := observeExposure(&m, "b1", exposureTraffic(t, "B", "GET", "/account", "", "text/html",
		`<html><form><input name="ref" value="ord_a1b2c3d4"></form></html>`))
	if exposureRefs(b) != "" {
		t.Fatalf("HTML form value counted: %+v", b)
	}
}

// 앞선 순번(A)이 늦게 기록되면 B 응답의 판정을 다시 계산한다: 순번으로는 A가 먼저 받은 값이다.
func TestResponseValueRefsLateEarlierRecord(t *testing.T) {
	var m objectValues
	a := exposureTraffic(t, "A", "GET", "/api/me", "", "application/json", `{"vehicle":"`+exposureVehicle+`"}`)
	a.order, a.responseOrder = m.reserveOrder(), m.reserveOrder()
	b := exposureTraffic(t, "B", "GET", "/api/community/posts", "", "application/json", `{"posts":[{"vehicleid":"`+exposureVehicle+`"}]}`)
	b.order, b.responseOrder = m.reserveOrder(), m.reserveOrder()
	if first := observeExposure(&m, "b1", b); exposureRefs(first) != "" {
		t.Fatalf("B is the only source so far: %+v", first)
	}
	m.releaseOrder(b.order)
	m.releaseOrder(b.responseOrder)
	observeExposure(&m, "a1", a)
	if got, ok := m.responseRefsForAttempt("b1"); !ok || strings.Join(got, ",") != "A" {
		t.Fatalf("late earlier record not reflected: %v %v", got, ok)
	}
	m.releaseOrder(a.order)
	m.releaseOrder(a.responseOrder)
	if len(m.events) != 0 {
		t.Fatalf("completed events not compacted: %d", len(m.events))
	}
	if got, ok := m.responseRefsForAttempt("b1"); !ok || strings.Join(got, ",") != "A" {
		t.Fatalf("compacted response refs changed: %v %v", got, ok)
	}
}

// 실행을 거친 관찰: 호출 결과와 닫힌 호출 결과 모두에 실리고, 값 원문은 관찰에 들어가지 않는다.
func TestResponseValueRefsThroughExecution(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/allowed/vehicles":
			if r.Header.Get("Authorization") == "Bearer synthetic-a" {
				_, _ = io.WriteString(w, `{"vehicles":[{"vin":"`+exposureVehicle+`"}]}`)
				return
			}
			_, _ = io.WriteString(w, `{"vehicles":[]}`)
		case "/allowed/community":
			_, _ = io.WriteString(w, `{"posts":[{"vehicleid":"`+exposureVehicle+`"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer target.Close()
	refA, refB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	cfg := coreConfig(t, target.URL, &coreRecorder{}, 10)
	cfg.HeaderMode = HeaderTestAccountPassthrough
	cfg.ResolveSentAccount = func(header http.Header) string {
		return map[string]string{"Bearer synthetic-a": refA, "Bearer synthetic-b": refB}[header.Get("Authorization")]
	}
	_, call := coreOpen(t, cfg)
	send := func(path, account string) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, target.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+account)
		resp, r, err := call.Do(context.Background(), req)
		if err != nil || r.Reason != Complete {
			t.Fatalf("GET %s: %v %+v", path, err, r)
		}
		resp.Body.Close()
	}
	send("/allowed/vehicles", "synthetic-a")
	send("/allowed/community", "synthetic-b")
	check := func(observations []HTTPObservation) {
		t.Helper()
		if len(observations) != 2 || len(observations[0].ResponseValueAccountRefs) != 0 ||
			strings.Join(observations[1].ResponseValueAccountRefs, ",") != refA {
			t.Fatalf("response refs: %+v", observations)
		}
		for _, o := range observations {
			if strings.Contains(o.RequestTarget+o.RequestPath, exposureVehicle) {
				t.Fatalf("value entered observation: %+v", o)
			}
		}
	}
	check(call.Result().Observations)
	closed, err := call.Close(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	check(closed.Observations)
	check(cloneHTTPObservations(closed.Observations))
}

// 노출 값 모양: 이메일이거나 글자와 숫자가 섞인 낱말 글자만의 값, MinExposureValueBytes 이상.
func TestExposureValueShape(t *testing.T) {
	for v, want := range map[string]bool{
		exposureEmail: true, exposureVehicle: true, "ord_a1b2c3d4": true, "rel2026a1b2": true,
		"delivered": false, "12345678": false, "A1": false, "abc1234": false, "2026-12-09T13:12:44": false,
		"ship to me 12345678": false, "nobody@localhost": false, "a.b@c.de": true,
	} {
		if got := exposureValue(v); got != want {
			t.Errorf("exposureValue(%q) = %v, want %v", v, got, want)
		}
	}
}
