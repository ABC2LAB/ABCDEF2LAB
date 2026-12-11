package server

import (
	"context"
	"errors"
	"iter"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/Autumn-27/norma/llm"
)

// localModelResponseTimeout는 로컬 모델 호출 하나가 응답 헤더를 기다리는 상한이다. 로컬 호출은 스트리밍하지 않아 생성이 끝나야
// 헤더가 오므로 이 값이 생성 한 번의 상한이 된다. 없으면 서버가 멈췄을 때 호출 하나가 회차 끝까지 매달리고, 로컬 모델 칸이 하나라
// Planner·Worker가 모두 선다(2026-12-12 gemma4 VAmPI: 1953초 매달림, 회차 절반 정지). 같은 서버에서 출력 상한(16384 토큰)까지
// 쓴 가장 긴 정상 호출이 196초였고, 로컬 모델 호환 점검(local-model-check)의 호출 상한 기본값은 5분이다. 느린 장비의 정상 생성을
// 끊지 않도록 그 두 배로 둔다. 끊긴 호출은 다른 일시 오류처럼 다시 보낸다(firstDiagnosisRetryModelCallImmediate).
const localModelResponseTimeout = 10 * time.Minute

// 시험용 인스턴스는 짧은 상한을 줄 수 있다. 제품 인스턴스의 0값은 위 기본 상한이다.
func effectiveLocalModelResponseTimeout(override time.Duration) time.Duration {
	if override > 0 {
		return override
	}
	return localModelResponseTimeout
}

var (
	ErrLocalLLMPolicy  = errors.New("server: local LLM policy unavailable")
	ErrLocalLLMProfile = errors.New("server: local LLM profile unavailable")
)

// NewWithLocalLLM loads the operator manifest before starting the server. A bad
// or missing file aborts startup; it never selects the legacy provider path.
// The policy is fixed for this process lifetime. Changes require a restart.
func NewWithLocalLLM(ctx context.Context, m *Manager, skillDir, dataDir, keyDir, manifestPath string) (*Server, error) {
	resolver, err := llmpolicy.LoadProfileManifestFile(manifestPath)
	if err != nil {
		return nil, ErrLocalLLMPolicy
	}
	return newServer(ctx, m, skillDir, dataDir, keyDir, resolver), nil
}

// newProfileProvider carries the same effective Config snapshot from policy
// resolution into the guarded provider factory. The selected profile ID comes
// from the trusted DB lookup, never from a model or the manifest itself.
func (s *Server) newProfileProvider(id int64, cfg agent.Config) (llm.Provider, error) {
	if s.firstModelBudget != nil && s.firstModelBudget.checkConfig(cfg) != nil {
		return nil, ErrFirstDiagnosisModelBudget
	}
	if s.openRouterPolicy != nil {
		policy, err := s.openRouterPolicy.Resolve(llmpolicy.ProfileTarget{ID: id, Format: string(cfg.Format), Model: cfg.Model, BaseURL: cfg.BaseURL})
		if err != nil {
			return nil, ErrFirstDiagnosisModel
		}
		return cfg.NewOpenRouterProvider(policy)
	}
	if s.localResolver == nil {
		return cfg.NewProvider()
	}
	policy, err := s.localResolver.Resolve(llmpolicy.ProfileTarget{
		ID: id, Format: string(cfg.Format), Model: cfg.Model, BaseURL: cfg.BaseURL,
	})
	if err != nil {
		return nil, ErrLocalLLMProfile
	}
	provider, err := cfg.NewLocalProvider(policy, llmpolicy.ClientOptions{
		DisableRedirects: s.firstModelBudget != nil, ResponseHeaderTimeout: effectiveLocalModelResponseTimeout(s.localResponseHeaderTimeout)})
	if err != nil {
		return nil, ErrLocalLLMProfile
	}
	return provider, nil
}

// blockedLocalProvider preserves an explicit binding's precedence when its
// local policy fails. Returning ok=false there would silently pick a different
// task/global provider. No request from this provider reaches a network client.
type blockedLocalProvider struct{}

func (blockedLocalProvider) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{}, ErrLocalLLMProfile)
	}
}

func (blockedLocalProvider) Complete(context.Context, llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	return llm.Message{}, "", llm.Usage{}, ErrLocalLLMProfile
}

func (s *Server) clearLocalLLM() {
	if !s.hasModelPolicy() {
		return
	}
	s.cfgMu.Lock()
	s.chatAgent = nil
	s.llmProv = nil
	s.llmDirect = nil
	s.llmCfg = agent.Config{}
	s.llmOn = false
	s.llmProf = ""
	s.cfgMu.Unlock()
	s.invalidateProfileAgents()
}
