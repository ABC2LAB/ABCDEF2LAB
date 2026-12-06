package server

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/Autumn-27/artex/llmrec"
)

// 제품 OpenRouter 설치는 기록이 꺼져 있으면 기록기로 감싸지 않는다(호출 경로가 기록 기능 전과 같다, 공식 측정 조건).
// 설치 입력 llm_records로 켠 회차만 기록 전용 감싸기를 쓴다(DLP 폐기 ⑥-2c).
func TestOpenRouterProviderWrapFollowsLLMRecords(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("dedicated PostgreSQL unavailable: %v", err)
	}
	t.Cleanup(func() { _ = m.Close() })
	profile := &db.LLMProfile{Name: fmt.Sprintf("openrouter-wrap-%d", time.Now().UnixNano()), Format: "openai", Model: llmpolicy.OpenRouterDefaultModel,
		BaseURL: llmpolicy.OpenRouterBaseURL, APIKey: "synthetic-not-a-secret", ContextWindowK: 262, MaxTokens: 4096}
	id, err := m.pg.SaveProfile(profile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.pg.DeleteProfile(id) })
	manifest := map[string]any{"version": 1, "profile_id": id, "format": "openai", "base_url": llmpolicy.OpenRouterBaseURL, "model": llmpolicy.OpenRouterDefaultModel,
		"provider_slug": "parasail/fp8", "expected_provider_name": "Parasail", "approval_id": "synthetic-owned-approval", "expires_at": time.Now().Add(time.Hour).UTC(),
		"strict_privacy_ack": true, "account_spend_cap_ack": true, "max_requests": 2, "max_input_tokens": 524288, "max_output_tokens": 8192, "max_cost_usd_micros": 1000000,
		"max_input_tokens_per_call": 262144, "max_output_tokens_per_call": 4096, "timeout_seconds": 30, "max_concurrent": 1,
		"max_input_price_usd_micros_per_million": 150000, "max_output_price_usd_micros_per_million": 1000000}
	root := t.TempDir()
	if err := os.Chmod(root, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "model.json")
	raw, _ := json.Marshal(manifest)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	external, err := llmpolicy.LoadOpenRouterManifestFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, on := range []bool{false, true} {
		m.UseLLMRecords(on)
		s := &Server{m: m, firstDiagnosis: true, openRouterPolicy: external, provByProfile: map[int64]*provEntry{}}
		provider, _, ok := s.providerForProfile(id)
		if !ok {
			t.Fatalf("records=%v: OpenRouter profile did not build", on)
		}
		_, wrapped := provider.(*llmrec.Recorder)
		if wrapped != on {
			t.Fatalf("records=%v: provider %T wrapped=%v", on, provider, wrapped)
		}
	}
	m.UseLLMRecords(false)
	if m.LLMRecordEnabled() {
		t.Fatal("process-only toggle did not turn off")
	}
	m.UseLLMRecords(true)
	t.Cleanup(func() { m.UseLLMRecords(false) })
	if m.pg.GetBool(settingLLMRecord, false) {
		t.Fatal("process-only toggle was persisted to settings")
	}
}
