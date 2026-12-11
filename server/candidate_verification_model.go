package server

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/Autumn-27/artex/llmrec"
	"github.com/Autumn-27/artex/modelguard"
	"github.com/Autumn-27/norma/llm"
)

var ErrCandidateModelUnavailable = errors.New("selected candidate model unavailable")

// 선택 후보 호출의 llm_records 일꾼 이름이다(회차 안 goals·planner·worker와 가른다).
const (
	candidateAnalysisRecordWorker = "candidate_analysis"
	candidateVerdictRecordWorker  = "candidate_verdict"
)

// SelectedCandidateModel is a single installed-profile client. It has no
// target tools and uses a new budget for the selected request. The caller must
// check current ownership, scope and request state in the protected runtime.
type SelectedCandidateModel struct {
	provider llm.Provider
	config   agent.Config
	budget   *FirstDiagnosisModelBudget
	// records는 provider가 기록 전용 감싸기(llmrec.WrapOutOfRunRecords)인지다. 켜졌을 때만 호출 문맥에 기록 결속을 붙인다.
	records bool
}

func NewSelectedCandidateModel(ctx context.Context, pool *sql.DB, profileID int64, options FirstDiagnosisModelOptions) (*SelectedCandidateModel, error) {
	if ctx == nil || ctx.Err() != nil || pool == nil || profileID <= 0 || options.Budget == nil {
		return nil, ErrCandidateModelUnavailable
	}
	profile, err := (&db.DB{DB: pool}).ProfileByID(profileID)
	if err != nil || profile == nil || profile.APIKey == "" {
		return nil, ErrCandidateModelUnavailable
	}
	config := agent.ConfigFrom(profile.Format, profile.Model, profile.BaseURL, profile.APIKey, profile.Proxy)
	config.RatePerSecond, config.RatePerMinute = profile.RatePerSecond, profile.RatePerMinute
	config.ContextWindowK, config.MaxTokens, config.MaxTokensField = profile.ContextWindowK, profile.MaxTokens, profile.MaxTokensField
	config.ThinkingType, config.ReasoningEffort = profile.ThinkingType, profile.ReasoningEffort
	config.Stream, config.SessionHeaderKey = profile.Streaming, profile.SessionHeaderKey
	// An unknown model outcome must not be silently resent by an SDK retry.
	config.Retry = agent.RetryConfig{ConnectAttempts: -1, EmptyAttempts: -1, StreamAttempts: -1}
	if options.Budget.checkConfig(config) != nil {
		return nil, ErrCandidateModelUnavailable
	}
	target := llmpolicy.ProfileTarget{ID: profileID, Format: profile.Format, Model: profile.Model, BaseURL: profile.BaseURL}
	if CheckFirstDiagnosisModelOptions(options, target) != nil {
		return nil, ErrCandidateModelUnavailable
	}
	local, external, err := options.load()
	if err != nil {
		return nil, ErrCandidateModelUnavailable
	}
	// 외부 모델 API 키와 관리 API 토큰 서명 원본은 이 요청 예산의 보내기 전 검사 목록에 넣는다(짧거나 못 읽으면 만들지 않는다).
	if protectModelInput(ctx, options.Budget.ModelInputGuard(), "model_profile", modelguard.SourceOpenRouterAPIKey, false, openRouterAPIKey(external != nil, config)) != nil ||
		protectCandidateJWTKey(ctx, options.Budget.ModelInputGuard(), options.KeyDir) != nil {
		return nil, ErrCandidateModelUnavailable
	}
	var provider llm.Provider
	if external != nil {
		resolved, resolveErr := external.Resolve(target)
		if resolveErr == nil {
			provider, err = config.NewOpenRouterProvider(resolved)
		} else {
			err = resolveErr
		}
	} else {
		resolved, resolveErr := local.Resolve(target)
		if resolveErr == nil {
			provider, err = newSelectedCandidateLocalProvider(config, resolved, options.localResponseHeaderTimeout)
		} else {
			err = resolveErr
		}
	}
	if err != nil || provider == nil {
		return nil, ErrCandidateModelUnavailable
	}
	// 기록을 켠 설치에서만 감싼다. 감싸기는 예산 reserve(보내기 전 검사) 안쪽이라 막힌 호출은 기록기에 오지 않는다. 사용량은
	// 이 요청 예산이 후보 표에 저장하므로 사용량 행(llm_usage)은 쓰지 않는다.
	if options.LLMRecords {
		provider = llmrec.WrapOutOfRunRecordsWithThinking(provider, &db.DB{DB: pool}, profile.Model, profile.Name, external == nil,
			config.ThinkingType, config.ReasoningEffort)
	}
	return &SelectedCandidateModel{provider: provider, config: config, budget: options.Budget, records: options.LLMRecords}, nil
}

// 선택 후보의 로컬 제공자는 회차 안 제공자와 독립적으로 만들어져 같은 응답 상한을 따로 실어야 한다.
func newSelectedCandidateLocalProvider(config agent.Config, policy *llmpolicy.Policy, responseHeaderTimeout time.Duration) (llm.Provider, error) {
	return config.NewLocalProvider(policy, llmpolicy.ClientOptions{
		DisableRedirects: true, ResponseHeaderTimeout: effectiveLocalModelResponseTimeout(responseHeaderTimeout)})
}

// Analyze uses one reservation and one provider call. A transport failure is
// recorded by the budget and returned as unknown; it is never retried here.
func (m *SelectedCandidateModel) Analyze(ctx context.Context, selected CandidateSelectedContext, admit func(context.Context) error) (CandidateAnalysisProposal, error) {
	if m == nil || m.provider == nil || m.budget == nil || admit == nil || ctx == nil || ctx.Err() != nil {
		return CandidateAnalysisProposal{}, ErrCandidateModelUnavailable
	}
	// 출력 상한은 본 흐름과 같은 설치 프로필 값이다(Assess와 같은 까닭, 감독 D-56).
	request, err := BuildCandidateAnalysisRequest(selected, m.config.MaxTokens)
	if err != nil {
		return CandidateAnalysisProposal{}, err
	}
	release, err := m.budget.acquireCall(ctx)
	if err != nil {
		return CandidateAnalysisProposal{}, err
	}
	defer release()
	if err := admit(ctx); err != nil {
		return CandidateAnalysisProposal{}, err
	}
	reserved, err := m.budget.reserve(ctx, m.config, &request)
	if err != nil {
		return CandidateAnalysisProposal{}, err
	}
	call, cancel := m.budget.modelCallContext(ctx)
	defer cancel()
	call = m.recordContext(call, selected.TaskID, selected.RequestID, candidateAnalysisRecordWorker)
	response, _, usage, callErr := m.provider.Complete(reserved.requestContext(call), request)
	settleErr := m.budget.settle(reserved, usage, callErr)
	if callErr != nil || settleErr != nil {
		return CandidateAnalysisProposal{}, errors.Join(ErrCandidateModelUnavailable, callErr, settleErr)
	}
	return ParseCandidateAnalysisProposal([]byte(response.Text()), selected)
}

// recordContext는 기록이 켜졌을 때 호출을 원본 회차(task_id)·일꾼 이름·검증 요청(행 전용 session)에 묶는다. 원본 회차에
// 묶어야 회차 삭제·archive·회차당 기록 상한이 그대로 따른다. session은 제공자 요청에 실리지 않는다.
func (m *SelectedCandidateModel) recordContext(ctx context.Context, taskID, requestID int64, worker string) context.Context {
	if !m.records {
		return ctx
	}
	ctx = llmrec.WithTaskID(ctx, strconv.FormatInt(taskID, 10))
	ctx = llmrec.WithWorker(ctx, worker)
	return llmrec.WithRecordSession(ctx, candidateRecordSession(requestID, worker))
}

// candidateRecordSession은 선택 후보 호출 행의 session_id다(예: candidate-12-candidate_analysis).
func candidateRecordSession(requestID int64, worker string) string {
	return "candidate-" + strconv.FormatInt(requestID, 10) + "-" + worker
}

func (m *SelectedCandidateModel) Usage() (requests, inputTokens, outputTokens, costMicros int64) {
	if m == nil || m.budget == nil {
		return
	}
	usage := m.budget.Snapshot()
	return usage.Requests, usage.InputTokens, usage.OutputTokens, usage.CostUSDMicros
}
