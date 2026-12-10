package diagnosisflow

import (
	"reflect"
	"testing"
)

// 시험 범위에 올리는 끝점은 진단 단계의 고른 범위 안 페이지·API·폼이다. 스크립트·정적 자원·고르지 않은 것·범위 밖은
// 빼고, 범위 선택을 기다리는 동안과 기록이 깨진 뒤에는 비운다(작업 68).
func TestCoverageEndpointsSelectsDiagnosableSurfaces(t *testing.T) {
	c, _ := flowFixture(t, Auto)
	add := func(method, path, kind string, selected, inScope bool) {
		c.record.Snapshot.Endpoints = append(c.record.Snapshot.Endpoints, Endpoint{ID: endpointID(c.origin, method, path), Method: method, Path: path, Kind: kind, Source: SourceAPIReconRuntime, InScope: inScope, Change: "possible", Selected: selected})
	}
	c.record.Snapshot.Endpoints = nil
	add("GET", "/read/page", "page", true, true)
	add("POST", "/read/api/orders", "api", true, true)
	add("POST", "/read/form", "form", true, true)
	add("GET", "/read/bundle", "script", true, true)
	add("GET", "/read/static/main.CSS", "api", true, true)
	add("GET", "/read/static/logo.svg", "api", true, true)
	add("GET", "/read/robots.txt", "api", true, true)
	add("GET", "/read/unselected", "api", false, true)
	add("GET", "/read/blocked", "api", true, false)
	add("GET", "/read/link", "link", true, true)
	c.record.Snapshot.Endpoints[1].QueryKeys = []string{"page"}
	c.record.Snapshot.Endpoints[1].BodyKeys = []string{"coupon_code"}

	c.record.Snapshot.Stage = "awaiting_selection"
	if got := c.CoverageEndpoints(); got != nil {
		t.Fatalf("selection can still change before diagnosis: %+v", got)
	}
	c.record.Snapshot.Stage = "diagnosing"
	got := c.CoverageEndpoints()
	var urls []string
	for _, e := range got {
		urls = append(urls, e.Method+" "+e.URL)
		if e.ID != endpointID(c.origin, e.Method, e.URL[len(c.origin):]) {
			t.Fatalf("endpoint id must stay the program-owned id: %+v", e)
		}
	}
	want := []string{"GET https://owned.test/read/page", "POST https://owned.test/read/api/orders", "POST https://owned.test/read/form", "GET https://owned.test/read/robots.txt"}
	if !reflect.DeepEqual(urls, want) {
		t.Fatalf("coverage endpoints = %v, want %v", urls, want)
	}
	if !reflect.DeepEqual(got[1].QueryKeys, []string{"page"}) || !reflect.DeepEqual(got[1].BodyKeys, []string{"coupon_code"}) {
		t.Fatalf("request shape names must come along: %+v", got[1])
	}
	// 돌려준 이름 목록을 바꿔도 기록은 그대로다.
	got[1].QueryKeys[0] = "changed"
	if c.record.Snapshot.Endpoints[1].QueryKeys[0] != "page" {
		t.Fatal("returned keys must not alias the record")
	}

	c.poisoned = true
	if got := c.CoverageEndpoints(); got != nil {
		t.Fatalf("a poisoned record must not feed coverage: %+v", got)
	}
	var none *Controller
	if none.CoverageEndpoints() != nil {
		t.Fatal("nil controller")
	}
}
