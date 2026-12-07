package llmpolicy

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/internal/diagnosticlog"
)

func openRouterModelFixture(t *testing.T, model string) (*OpenRouterPolicy, error) {
	t.Helper()
	m := openRouterManifest{Version: 1, ProfileID: 7, Format: "openai", BaseURL: OpenRouterBaseURL, Model: model,
		ProviderSlug: "fixture/endpoint", ExpectedProviderName: "Fixture", ApprovalID: "fixture-approval",
		ExpiresAt: time.Now().Add(time.Hour), StrictPrivacyAck: true, AccountSpendCapAck: true,
		MaxRequests: 3, MaxInputTokens: 3 * openRouterContext, MaxOutputTokens: 300, MaxCostMicros: 1000000,
		MaxInputPerCall: openRouterContext, MaxOutputPerCall: 100, TimeoutSeconds: 2, MaxConcurrent: 1, InputPrice: 1000000, OutputPrice: 1000000}
	raw, _ := json.Marshal(m)
	p, err := ParseOpenRouterManifest(raw)
	if err != nil {
		return nil, err
	}
	p.ledger = func(int64, int64, int64) error { return nil }
	return p, nil
}

// 허용 목록의 모델마다 manifest를 받고, 그 모델 이름으로만 보내고 받는지 본다.
func TestOpenRouterEachAllowedModelSendsOnlyItself(t *testing.T) {
	if !slices.Contains(OpenRouterModels(), OpenRouterDefaultModel) {
		t.Fatal("기본 모델이 허용 목록에 없음")
	}
	for _, model := range OpenRouterModels() {
		t.Run(model, func(t *testing.T) {
			p, err := openRouterModelFixture(t, model)
			if err != nil {
				t.Fatal(err)
			}
			if p.Model() != model {
				t.Fatalf("Model() = %q", p.Model())
			}
			reply := strings.Replace(openRouterReply, OpenRouterDefaultModel, model, 1)
			c := openRouterClient(p, openRouterRT(func(r *http.Request) (*http.Response, error) {
				return openRouterResponse(reply), nil
			}))
			send := func(reqModel string) error {
				r, _ := http.NewRequest("POST", openRouterEndpoint, strings.NewReader(`{"model":"`+reqModel+`","messages":[{"role":"user","content":"synthetic"}],"max_tokens":100,"stream":false}`))
				resp, err := c.Do(r)
				if err == nil {
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
				}
				return err
			}
			if err := send(model); err != nil {
				t.Fatal(err)
			}
			for _, other := range OpenRouterModels() {
				if other != model {
					if err := send(other); err == nil {
						t.Fatalf("manifest %s로 %s 요청이 나감", model, other)
					}
					break
				}
			}
		})
	}
}

func TestOpenRouterResponseModelMustMatchManifest(t *testing.T) {
	model := "deepseek/deepseek-v4.1-flash-1017"
	p, err := openRouterModelFixture(t, model)
	if err != nil {
		t.Fatal(err)
	}
	c := openRouterClient(p, openRouterRT(func(r *http.Request) (*http.Response, error) {
		return openRouterResponse(openRouterReply), nil // 응답 모델은 기본 모델
	}))
	r, _ := http.NewRequest("POST", openRouterEndpoint, strings.NewReader(`{"model":"`+model+`","messages":[{"role":"user","content":"synthetic"}],"max_tokens":100,"stream":false}`))
	if resp, err := c.Do(r); err == nil {
		_ = resp.Body.Close()
		t.Fatal("다른 모델 응답을 받아들임")
	}
}

func TestOpenRouterManifestRejectsUnlistedModels(t *testing.T) {
	for _, model := range []string{"qwen/qwen3.5-35b-a3b", "qwen/qwen3.7-35b-a3b", "deepseek/deepseek-v4.1-flash", "", "QWEN/QWEN4-35B-A3B"} {
		if _, err := openRouterModelFixture(t, model); err == nil {
			t.Fatalf("%q manifest를 받아들임", model)
		}
		if OpenRouterModelAllowed(model) {
			t.Fatalf("%q 허용", model)
		}
	}
}

// 진단 로그 어휘가 기록 대상 모델(실행 허용 + 기록만)과 같아야 한다.
// diagnosticlog는 llmpolicy를 가져올 수 없어 목록을 따로 들고 있다.
func TestOpenRouterRecordModelsMatchDiagnosticVocabulary(t *testing.T) {
	got := OpenRouterRecordModels()
	slices.Sort(got)
	want := diagnosticlog.KnownModels()
	if !slices.Equal(got, want) {
		t.Fatalf("기록 모델 %v, 진단 로그 어휘 %v", got, want)
	}
	for _, m := range OpenRouterModels() {
		if !OpenRouterRecordModel(m) {
			t.Fatalf("%s 기록 대상 아님", m)
		}
	}
	if OpenRouterModelAllowed("qwen/qwen3.5-35b-a3b") || !OpenRouterRecordModel("qwen/qwen3.5-35b-a3b") {
		t.Fatal("qwen3.5는 기록만 허용")
	}
}
