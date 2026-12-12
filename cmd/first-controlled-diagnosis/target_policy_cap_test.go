package main

import "testing"

// 설치 정책의 대상 요청 상한은 1부터 코드 상한(diagnosisprep.MaxTargetRequests)까지 받는다(C32, 2026-11-14 100에서 1000,
// 2026-12-12 D-74 1000에서 4000으로 올림).
func TestTargetPolicyMaxRequestsUpToCodeCap(t *testing.T) {
	for requests, ok := range map[int64]bool{1: true, 101: true, 1000: true, 1001: true, 2000: true, 4000: true, 4001: false} {
		p := withTargetPolicyDefaults(productTargetPolicy{PrivateCIDRs: []string{"10.200.1.0/24"}, MaxRequests: requests})
		if validProductTargetPolicy(p) != ok {
			t.Fatalf("max_requests=%d: valid=%v", requests, !ok)
		}
	}
}
