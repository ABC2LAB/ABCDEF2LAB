package main

import (
	"os"
	"testing"

	"github.com/Autumn-27/artex/diagnosisprep"
)

// 회차의 대상 요청 상한은 설치 정책 target_policy.max_requests가 정한다(D-74, 2026-12-12). 코드 최대치
// diagnosisprep.MaxTargetRequests(4000)는 설치가 고를 수 있는 끝일 뿐이다. 칸을 비운 기본 설치는 바꾸기 전과 같이 400이고,
// 1000(지금까지의 코드 최대)·2000(비교 회차)·4000은 고른 값 그대로 정책 요청·송신 시도·회차 예산·화면 등록 상한(프로필
// workflow_request_limit)·대상 등록 검사에 실린다. 대상 등록은 코드 최대치가 더 커도 설치 값을 넘으면 거부한다.
func TestTargetRequestCapFollowsInstallPolicy(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("protected preparation uses an unprivileged owner")
	}
	for _, tc := range []struct{ set, want int64 }{{0, 400}, {1000, 1000}, {2000, 2000}, {diagnosisprep.MaxTargetRequests, diagnosisprep.MaxTargetRequests}} {
		policy := withTargetPolicyDefaults(productTargetPolicy{PrivateCIDRs: []string{"10.200.1.0/24"}, MaxRequests: tc.set})
		if !validProductTargetPolicy(policy) || policy.MaxRequests != tc.want {
			t.Fatalf("set %d: policy %d valid %v", tc.set, policy.MaxRequests, validProductTargetPolicy(policy))
		}
		bounds, ok := productPolicyBounds(productInstallInput{TargetPolicy: policy})
		if !ok || bounds.MaxRequests != uint64(tc.want) || bounds.Limits.MaxAttempts != uint64(tc.want) {
			t.Fatalf("set %d: e2 policy %d attempts %d ok %v", tc.set, bounds.MaxRequests, bounds.Limits.MaxAttempts, ok)
		}
		if b := productRunBudget(policy, 128, 4096, 1800); b.Requests != tc.want {
			t.Fatalf("set %d: run budget %d", tc.set, b.Requests)
		}
		// 화면은 프로필의 workflow_request_limit(설치 상한, product_runtime.go)으로 대상을 등록한다. 카탈로그 응답 검사가 받아야 한다.
		request := diagnosisprep.Request{Version: diagnosisprep.Version, RequestID: "r", Principal: "owner", Command: diagnosisprep.Catalog}
		response := diagnosisprep.Response{Version: diagnosisprep.Version, RequestID: "r", Profiles: []diagnosisprep.Profile{{ID: "product-model-local", Label: "fixture", ModelProfileRef: "model-local", ModelLabel: "fixture", WorkflowRequestLimit: policy.MaxRequests}}}
		if err := diagnosisprep.ValidateResponse(request, response); err != nil {
			t.Fatalf("set %d: catalog profile limit %d refused: %v", tc.set, policy.MaxRequests, err)
		}
		root := t.TempDir()
		if os.Chmod(root, 0700) != nil {
			t.Fatal("private root")
		}
		registry, err := newProductTargetRegistry(root, policy, func() error { return nil })
		if err != nil {
			t.Fatalf("set %d: registry %v", tc.set, err)
		}
		at := targetTestSpec("cap.example.test")
		at.Requests = tc.want
		if _, err := registry.register("ARTEX", at); err != nil {
			t.Fatalf("set %d: registration at the install limit refused: %v", tc.set, err)
		}
		over := targetTestSpec("over.example.test")
		over.Requests = tc.want + 1
		if _, err := registry.register("ARTEX", over); err == nil || err.Error() != "readonly_scope_required" {
			t.Fatalf("set %d: registration over the install limit: %v", tc.set, err)
		}
		_ = registry.Close()
	}
	// 코드 최대치를 넘는 설치 값은 설치 전에 거부한다.
	if validProductTargetPolicy(withTargetPolicyDefaults(productTargetPolicy{PrivateCIDRs: []string{"10.200.1.0/24"}, MaxRequests: diagnosisprep.MaxTargetRequests + 1})) {
		t.Fatal("install limit over the code maximum accepted")
	}
}
