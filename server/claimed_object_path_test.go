package server

import "testing"

// 짝 없는 객체 수준 후보의 주장 요청 고르기(계약 access-policy-confirmation §2): 선언 조회 틀이 있으면 그 틀만, 없으면(선언 화면
// 제거 2026-12-15) 관찰 틀에 식별자 모양 조각이 정확히 하나인 주장 경로만이다. 낱말 ID·고정 경로·ID 둘은 고르지 않는다.
func TestClaimedObjectPath(t *testing.T) {
	fallback := claimedObjectPath(nil)
	for path, want := range map[string]bool{
		"/api/orders/5": true, "/workshop/api/shop/orders/12": true, "/api/v1/items/3f2a9c1e-1b2c-4d5e-8f90-0a1b2c3d4e5f": true,
		"/me": false, "/books/v1/quartz-atlas": false, "/api/users/1/orders/2": false, "/identity/api/v2/user/dashboard": false, "": false,
	} {
		if got := fallback(path); got != want {
			t.Errorf("대체 맞춤 %q: %v", path, got)
		}
	}
	declared := claimedObjectPath([]string{"/books/v1/{id}"})
	if !declared("/books/v1/quartz-atlas") || declared("/api/orders/5") {
		t.Fatal("선언 틀이 있으면 선언 틀만 본다")
	}
}
