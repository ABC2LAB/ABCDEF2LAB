package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/Autumn-27/norma/llm"
)

// 제품 인스턴스의 주입값은 0이다. 여기서 기본값이 빠지면 두 제품 경로 모두 상한 없이 호출한다.
func TestEffectiveLocalModelResponseTimeoutUsesDefault(t *testing.T) {
	for _, override := range []time.Duration{0, -time.Second} {
		if got := effectiveLocalModelResponseTimeout(override); got != localModelResponseTimeout {
			t.Fatalf("override=%v: timeout=%v, want=%v", override, got, localModelResponseTimeout)
		}
	}
}

// 응답 헤더를 늦게 주는 실제 로컬 제공자를 통해 서버의 제품 연결에 상한이 실렸는지 본다.
func TestProfileProviderUsesLocalResponseTimeout(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(200 * time.Millisecond)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer upstream.Close()
	baseURL := upstream.URL + "/v1"
	s := &Server{localResolver: localTestResolver(t, baseURL), localResponseHeaderTimeout: 50 * time.Millisecond}
	cfg := agent.Config{Format: llm.FormatOpenAI, Model: "local:test", BaseURL: baseURL, APIKey: "synthetic",
		Retry: agent.RetryConfig{ConnectAttempts: -1, EmptyAttempts: -1}}
	provider, err := s.newProfileProvider(7, cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	_, _, _, err = provider.Complete(ctx, llm.CompletionRequest{Messages: []llm.Message{llm.UserText("fixture")}, MaxTokens: 8})
	if !errors.Is(err, agent.ErrLocalProviderTimeout) || ctx.Err() != nil {
		t.Fatalf("profile provider response timeout = %v, context = %v", err, ctx.Err())
	}
}

// DB 없이도 선택 후보의 별도 로컬 제공자 연결을 시험한다. 변이 시험에서 설치 DB가 없어도 상한 누락을 잡는다.
func TestSelectedCandidateLocalProviderUsesResponseTimeout(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(200 * time.Millisecond)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer upstream.Close()
	baseURL := upstream.URL + "/v1"
	resolver := localTestResolver(t, baseURL)
	policy, err := resolver.Resolve(llmpolicy.ProfileTarget{ID: 7, Format: "openai", Model: "local:test", BaseURL: baseURL})
	if err != nil {
		t.Fatal(err)
	}
	cfg := agent.Config{Format: llm.FormatOpenAI, Model: "local:test", BaseURL: baseURL, APIKey: "synthetic",
		Retry: agent.RetryConfig{ConnectAttempts: -1, EmptyAttempts: -1}}
	provider, err := newSelectedCandidateLocalProvider(cfg, policy, 50*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	_, _, _, err = provider.Complete(ctx, llm.CompletionRequest{Messages: []llm.Message{llm.UserText("fixture")}, MaxTokens: 8})
	if !errors.Is(err, agent.ErrLocalProviderTimeout) || ctx.Err() != nil {
		t.Fatalf("candidate local provider response timeout = %v, context = %v", err, ctx.Err())
	}
}

// 선택 후보 검증은 별도 제공자를 만들므로 같은 상한을 독립적으로 확인한다.
func TestSelectedCandidateProviderUsesLocalResponseTimeout(t *testing.T) {
	s, _, _ := trafficEvidenceServer(t)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(200 * time.Millisecond)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`))
	}))
	defer upstream.Close()
	profile := &db.LLMProfile{Name: fmt.Sprintf("selected-timeout-%d", time.Now().UnixNano()), Format: "openai",
		Model: "local:selected-timeout-test", BaseURL: upstream.URL + "/v1", APIKey: "synthetic-key",
		ContextWindowK: 64, MaxTokens: 8}
	profileID, err := s.m.pg.SaveProfile(profile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.m.pg.DeleteProfile(profileID) })
	manifestDir := t.TempDir()
	if err := os.Chmod(manifestDir, 0700); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(manifestDir, "models.json")
	manifest := fmt.Sprintf(`{"version":1,"profiles":[{"profile_id":%d,"format":"openai","model":%q,"base_url":%q,"addresses":["127.0.0.1"]}]}`,
		profileID, profile.Model, profile.BaseURL)
	if err := os.WriteFile(manifestPath, []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	budget, err := NewFirstDiagnosisModelBudget(diagnosisprep.Budget{ModelRequests: 1, InputTokens: 65536,
		OutputTokens: 8, DurationSeconds: 180}, 65536, 8, func(diagnosisprep.ModelUsage) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	model, err := NewSelectedCandidateModel(t.Context(), s.m.pg.DB, profileID,
		FirstDiagnosisModelOptions{Mode: "local_only", LocalManifestPath: manifestPath, Budget: budget,
			localResponseHeaderTimeout: 50 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	_, _, _, err = model.provider.Complete(ctx, llm.CompletionRequest{Messages: []llm.Message{llm.UserText("fixture")}, MaxTokens: 8})
	if !errors.Is(err, agent.ErrLocalProviderTimeout) || ctx.Err() != nil {
		t.Fatalf("candidate provider response timeout = %v, context = %v", err, ctx.Err())
	}
}
