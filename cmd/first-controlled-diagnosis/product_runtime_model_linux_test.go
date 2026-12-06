//go:build linux

package main

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/Autumn-27/artex/llmpolicy"
)

// 제품 실행 입력의 모델(launch model_ref)은 그 설치의 승인 manifest 모델과 같아야 한다. 둘 다 허용 목록 안이어도 다르면 거부한다.
func productOpenRouterRuntimeProfiles(t *testing.T, launchModel, manifestModel string) (string, error) {
	t.Helper()
	f := newURLNegativeFixture(t)
	completeProductTemplateForTest(f)
	f.launch.ModelExecutionMode = "openrouter"
	f.launch.LocalLLMManifestPath = ""
	f.launch.OpenRouterManifestPath = filepath.Join(filepath.Dir(f.path), "external.json")
	f.launch.ModelBaseURL, f.launch.ModelRef = llmpolicy.OpenRouterBaseURL, launchModel
	p := &f.config.Profiles[0]
	p.InputTokensPerCall = 262144
	p.Budget.InputTokens = 524288
	p.Budget.CostUSDMicros = 600000
	p.AggregateBudget = p.Budget
	f.write()
	p.ManifestSHA256 = urlNegativeWrite(t, f.launch.OpenRouterManifestPath, map[string]any{
		"version": 1, "profile_id": f.launch.ModelProfileID, "format": "openai", "base_url": llmpolicy.OpenRouterBaseURL, "model": manifestModel,
		"provider_slug": "fixture/endpoint", "expected_provider_name": "Fixture", "approval_id": "product-model", "expires_at": time.Now().Add(time.Hour),
		"strict_privacy_ack": true, "account_spend_cap_ack": true, "max_requests": 2, "max_input_tokens": 524288, "max_output_tokens": 2048, "max_cost_usd_micros": 600000,
		"max_input_tokens_per_call": 262144, "max_output_tokens_per_call": 1024, "timeout_seconds": 2, "max_concurrent": 1,
		"max_input_price_usd_micros_per_million": 1000000, "max_output_price_usd_micros_per_million": 1000000,
	})
	m := f.config.Profiles[0]
	m.TargetRef, m.ScopeRef, m.AllowPrivateTarget, m.Attestation = "", "", false, urlNonmutatingAttestation{}
	f.policy.Rules = f.policy.Rules[:0]
	m.PolicySHA256 = urlNegativeWrite(t, f.launch.HTTP.PolicyFile, f.policy)
	f.config.Profiles = nil
	policyPath := filepath.Join(filepath.Dir(f.path), "targets-policy.json")
	digest := urlNegativeWrite(t, policyPath, productTargetPolicy{Format: "abc2lab.product-target-policy/v1", AllowedPorts: []int{443}, PrivateCIDRs: []string{"10.200.1.0/24"}, MaxRequests: 4, MaxTargets: 32})
	f.config.Product = &urlProductInstallation{Format: "abc2lab.product-runtime/v2", TargetPolicy: urlProtectedPin{File: policyPath, SHA256: digest}, Models: []urlPreparationProfile{m}}
	urlNegativeWrite(t, f.path, f.config)
	cfg, pin, err := readURLInstallation(f.path)
	if err != nil {
		return "", err
	}
	runtime, err := newProductRuntime(cfg, pin)
	if err != nil {
		return "", err
	}
	defer runtime.targets.Close()
	profiles, err := runtime.profiles()
	if err != nil {
		return "", err
	}
	if len(profiles) != 1 || profiles[0].Model == nil {
		t.Fatalf("profiles %d", len(profiles))
	}
	return profiles[0].Model.Model, nil
}

func TestProductRuntimeOpenRouterModelMatchesManifest(t *testing.T) {
	for _, model := range llmpolicy.OpenRouterModels() {
		got, err := productOpenRouterRuntimeProfiles(t, model, model)
		if err != nil || got != model {
			t.Fatalf("%s 설치 거부 또는 다른 모델 %q: %v", model, got, err)
		}
	}
	if _, err := productOpenRouterRuntimeProfiles(t, "qwen/qwen3.6-35b-a3b", llmpolicy.OpenRouterDefaultModel); err == nil {
		t.Fatal("launch 모델과 승인 manifest 모델이 달라도 받아들임")
	}
}
