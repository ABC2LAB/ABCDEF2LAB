package server

import (
	"context"
	"database/sql"
	"errors"
	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/Autumn-27/artex/modelguard"
	"github.com/Autumn-27/norma/compaction"
	"github.com/Autumn-27/norma/llm"
	"iter"
	"slices"
	"strconv"
	"time"
)

var ErrFirstDiagnosisModel = errors.New("first_diagnosis_model_binding_unavailable")

// ErrFirstDiagnosisModelContextOverflow는 제공자가 요청을 모델 context를 넘는다고 거부했다는 뜻이다. 입력 예약은 context로
// 상한을 두고 보내므로(바이트로 거부하지 않음) context를 넘는지는 제공자가 판정한다. 하네스가 이 오류를 보고 대화를 한 번
// 압축한 뒤 다시 보내도록 문구에 "context length"를 담는다(norma compaction.IsOverflow). 제공자 원문은 싣지 않는다.
var ErrFirstDiagnosisModelContextOverflow = errors.New("first_diagnosis_model_context_length_exceeded: context length exceeded")

// 첫 모드만 실제 단일 task/profile을 고정한다. ModelTag를 SDK 모델 이름으로 바꾸지 않는다.
type firstDiagnosisModelPin struct {
	TaskID        string
	TaskNumber    int64
	ExplorationID int64
	ProfileID     int64
}

func (*firstDiagnosisModelPin) String() string   { return "server.firstDiagnosisModelPin[protected]" }
func (*firstDiagnosisModelPin) GoString() string { return "server.firstDiagnosisModelPin[protected]" }

// 역할 pin 검사는 준비 입력의 실제 profile만 확인하며 task나 공급 권위를 만들지 않는다.
func CheckFirstDiagnosisModelRoleBinding(ctx context.Context, pool *sql.DB, expectedProfileID int64) error {
	if ctx == nil || ctx.Err() != nil || pool == nil || expectedProfileID <= 0 {
		return ErrFirstDiagnosisModel
	}
	check, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var valid bool
	err := pool.QueryRowContext(check, `SELECT EXISTS(SELECT 1 FROM llm_profiles WHERE id=$1)
 AND NOT EXISTS(SELECT 1 FROM agents WHERE key IN ('goals','planner','worker') AND llm_profile_id IS NOT NULL AND llm_profile_id<>$1)`, expectedProfileID).Scan(&valid)
	if err != nil || !valid || check.Err() != nil {
		return ErrFirstDiagnosisModel
	}
	return nil
}

// 이 단일 SQL snapshot은 실제 chain과 역할 우선순위를 함께 대조한다.
func readFirstDiagnosisModel(ctx context.Context, pool *sql.DB, taskID int64) (firstDiagnosisModelPin, error) {
	var out firstDiagnosisModelPin
	if ctx == nil || ctx.Err() != nil || pool == nil || taskID <= 0 {
		return out, ErrFirstDiagnosisModel
	}
	check, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var profile, active sql.NullInt64
	var chainCount, readyCount int
	var rolesMatch bool
	err := pool.QueryRowContext(check, `SELECT t.id,t.exploration_id,t.llm_profile_id,t.active_llm_profile_id,
 (SELECT count(*) FROM task_llm_profiles p WHERE p.task_id=t.id),
 (SELECT count(*) FROM task_llm_profiles p WHERE p.task_id=t.id AND p.profile_id=t.llm_profile_id AND p.position=0 AND p.status='ready'),
 NOT EXISTS(SELECT 1 FROM agents a WHERE a.key IN ('goals','planner','worker') AND a.llm_profile_id IS NOT NULL AND a.llm_profile_id<>t.llm_profile_id)
 FROM tasks t WHERE t.id=$1 AND t.deleted_at IS NULL`, taskID).Scan(&out.TaskNumber, &out.ExplorationID, &profile, &active, &chainCount, &readyCount, &rolesMatch)
	if err != nil || check.Err() != nil || out.TaskNumber != taskID || out.ExplorationID <= 0 || !profile.Valid || profile.Int64 <= 0 || !active.Valid || active.Int64 != profile.Int64 || chainCount != 1 || readyCount != 1 || !rolesMatch {
		return firstDiagnosisModelPin{}, ErrFirstDiagnosisModel
	}
	out.TaskID = strconv.FormatInt(out.TaskNumber, 10)
	out.ProfileID = profile.Int64
	return out, nil
}
func CheckFirstDiagnosisTaskProfileBinding(ctx context.Context, pool *sql.DB, taskID, expectedProfileID int64) error {
	if expectedProfileID <= 0 {
		return ErrFirstDiagnosisModel
	}
	actual, err := readFirstDiagnosisModel(ctx, pool, taskID)
	if err != nil || actual.ProfileID != expectedProfileID {
		return ErrFirstDiagnosisModel
	}
	return nil
}
func (s *Server) bindFirstDiagnosisModel(ctx context.Context, task *Task) error {
	if s == nil {
		return ErrFirstDiagnosisModel
	}
	if !s.firstDiagnosis {
		return nil
	}
	number, err := e2HTTPTaskIdentity(task)
	if err != nil || ctx == nil || ctx.Err() != nil || s.m == nil || s.m.pg == nil || !s.hasModelPolicy() || s.ctx == nil || s.ctx.Err() != nil {
		return ErrFirstDiagnosisModel
	}
	actual, err := readFirstDiagnosisModel(ctx, s.m.pg.DB, number)
	current, exists := s.m.Task(task.ID)
	if err != nil || actual.ExplorationID != task.ExpID || !exists || current != task {
		return ErrFirstDiagnosisModel
	}
	s.firstModelMu.Lock()
	defer s.firstModelMu.Unlock()
	if s.firstModel != nil {
		if *s.firstModel != actual {
			return ErrFirstDiagnosisModel
		}
		return nil
	}
	// 결속한 외부 모델 프로필의 API 키를 회차 보내기 전 검사 목록에 넣는다. 준비 단계 · 실행 단계가 모델을 부르기 전에 여기를
	// 지나므로 짧은 키는 회차 시작 전에 거부된다. 로컬 모델(자리표시 키)은 넣지 않는다.
	if s.openRouterPolicy != nil {
		cfg, ok := s.loadProfileConfig(actual.ProfileID)
		if !ok {
			return ErrFirstDiagnosisModel
		}
		if err := protectModelInput(ctx, s.modelInputGuard(), "model_profile", modelguard.SourceOpenRouterAPIKey, false, openRouterAPIKey(true, cfg)); err != nil {
			return err
		}
	}
	s.firstModel = &actual
	return nil
}
func (s *Server) checkFirstDiagnosisModel(ctx context.Context, task *Task) error {
	if s == nil {
		return ErrFirstDiagnosisModel
	}
	if !s.firstDiagnosis {
		return nil
	}
	number, err := e2HTTPTaskIdentity(task)
	if err != nil || ctx == nil || ctx.Err() != nil || s.m == nil || s.m.pg == nil || !s.hasModelPolicy() || s.ctx == nil || s.ctx.Err() != nil {
		return ErrFirstDiagnosisModel
	}
	s.firstModelMu.RLock()
	pin := s.firstModel
	if pin == nil {
		s.firstModelMu.RUnlock()
		return ErrFirstDiagnosisModel
	}
	expected := *pin
	s.firstModelMu.RUnlock()
	if expected.TaskID != task.ID || expected.TaskNumber != number || expected.ExplorationID != task.ExpID {
		return ErrFirstDiagnosisModel
	}
	current, exists := s.m.Task(task.ID)
	if !exists || current != task {
		return ErrFirstDiagnosisModel
	}
	actual, err := readFirstDiagnosisModel(ctx, s.m.pg.DB, number)
	if err != nil || actual != expected {
		return ErrFirstDiagnosisModel
	}
	return nil
}
func (s *Server) firstDiagnosisProfileID(ctx context.Context, task *Task) (int64, error) {
	if s == nil || !s.firstDiagnosis || s.checkFirstDiagnosisModel(ctx, task) != nil {
		return 0, ErrFirstDiagnosisModel
	}
	s.firstModelMu.RLock()
	defer s.firstModelMu.RUnlock()
	if s.firstModel == nil || s.firstModel.TaskID != task.ID {
		return 0, ErrFirstDiagnosisModel
	}
	return s.firstModel.ProfileID, nil
}

// 같은 provider 재시도도 실제 모델 호출 직전에 DB 결속을 다시 검사한다.
type firstDiagnosisModelProvider struct {
	server    *Server
	task      *Task
	profileID int64
	config    agent.Config
	inner     llm.Provider
}

func (*firstDiagnosisModelProvider) String() string {
	return "server.firstDiagnosisModelProvider[protected]"
}
func (*firstDiagnosisModelProvider) GoString() string {
	return "server.firstDiagnosisModelProvider[protected]"
}
func (p *firstDiagnosisModelProvider) check(ctx context.Context) error {
	if p == nil || p.server == nil || e2HTTPNil(p.inner) || ctx == nil || ctx.Err() != nil {
		return ErrFirstDiagnosisModel
	}
	id, err := p.server.firstDiagnosisProfileID(ctx, p.task)
	if err != nil || id != p.profileID {
		return ErrFirstDiagnosisModel
	}
	_, cfg, ok := p.server.providerForProfile(id)
	if !ok || cfg != p.config {
		return ErrFirstDiagnosisModel
	}
	return nil
}

// wakePlanner는 Worker가 끝났을 때와 같은 알림을 한 번 보낸다. 계획 반복과 heartbeat는 그대로다.
func (p *firstDiagnosisModelProvider) wakePlanner() {
	if p != nil && p.task != nil {
		p.task.Notify()
	}
}
func (p *firstDiagnosisModelProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	if p == nil || p.server == nil {
		return llm.Message{}, "", llm.Usage{}, ErrFirstDiagnosisModel
	}
	budget := p.server.firstModelBudget
	if budget != nil {
		release, err := budget.acquireCall(ctx)
		if err != nil {
			return llm.Message{}, "", llm.Usage{}, err
		}
		defer release()
	}
	// 대기 중 DB/profile 결속이 바뀌었을 수 있어 gate 획득 뒤 다시 확인한다.
	if p.check(ctx) != nil {
		return llm.Message{}, "", llm.Usage{}, ErrFirstDiagnosisModel
	}
	if budget == nil {
		return p.inner.Complete(ctx, req)
	}
	// rateLimited는 이 호출의 마지막 실패가 제공자 요청 한도(429, 청구 없음)였는지다. 그때는 더 길게 기다렸다 다시 보낸다.
	// rejected는 마지막 실패가 요청 내용 거부(400 등)였는지다. 그때는 다시 보내지 않는다.
	rateLimited, rejected := false, false
	// retryAfter는 마지막 요청 한도 응답의 Retry-After다(있을 때만). 다시 보낼 때 그 값을 따른다.
	var retryAfter time.Duration
	hasRetryAfter := false
	// sendReq는 이번에 보낼 요청이다. 앞 응답을 OpenRouter 층이 버렸으면(rejection) 같은 요청을 다시 보내지 않고, 원래 요청에
	// 고칠 점 한 줄을 붙여 다시 묻는다(사용자 2026-12-03: 같은 요청엔 같은 답이 와 재시도가 의미 없음). 버린 응답은 기록에
	// 넣지 않는다. 같은 안내를 두 번 보내면 같은 요청이라 보내지 않고, 보낼 수 있는 횟수는 다시 보내기 간격표 길이 그대로다.
	sendReq := req
	var rejection *agent.OpenRouterResponseRejected
	var sentCorrections []string
	// correctionReason는 고칠 점을 붙인 요청이 예약을 받아 실제로 나갈 때 남길 사유다(예약이 막히면 보낸 게 아니다).
	// correctionsSent는 실제로 나간 안내 요청 수, lastRejected는 이 호출에서 마지막으로 버린 응답의 사유다. 둘은 시도마다
	// 비우지 않는다: 안내를 보낸 뒤 일시 오류로 끝나도 '안내를 붙여도 쓸 응답이 안 옴'으로 남긴다(#1114 동찬 리뷰).
	correctionReason, lastRejected := "", ""
	correctionsSent := 0
	// timedOut은 이 시도가 모델 호출 시간 상한에 끊겼는지다(호출 문맥은 살아 있음). 마지막 시도가 그랬으면 오류에 시간 초과
	// 표시를 붙인다(사용자 2026-12-03, 끝 사유에서 model_error와 가름).
	timedOut := false
	once := func() (llm.Message, string, llm.Usage, error, error) {
		rateLimited, rejected, timedOut = false, false, false
		retryAfter, hasRetryAfter = 0, false
		// 제공자가 연속 일시 오류로 쉬는 중이면 쉬는 시간이 끝날 때까지 여기서 기다린다(예약 전이라 회계는 그대로다).
		// 기다리다 호출 문맥이 끝나면 그 호출만 실패하고, 쉬는 시간이 끝날 때 Planner를 한 번 깨운다.
		releaseProbe, err := budget.awaitProviderCooldown(ctx, p.wakePlanner)
		if err != nil {
			return llm.Message{}, "", llm.Usage{}, nil, err
		}
		defer releaseProbe()
		reserved, err := budget.reserve(ctx, p.config, &sendReq)
		if err != nil {
			return llm.Message{}, "", llm.Usage{}, nil, err
		}
		if correctionReason != "" {
			correctionsSent++
			_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "server", Event: "model_response_correction_sent", Stage: "model_call", Status: "started",
				ReasonCode: correctionReason, Role: diagnosticlog.RoleFrom(ctx), Count: correctionsSent})
			correctionReason = ""
		}
		call, done := budget.modelCallContext(ctx)
		defer done()
		message, reason, usage, callErr := p.inner.Complete(reserved.requestContext(call), sendReq)
		timedOut = callErr != nil && call.Err() == nil && budget.callTimedOut(reserved)
		var discarded *agent.OpenRouterResponseRejected
		switch {
		case callErr != nil && errors.As(callErr, &discarded):
			rejection = discarded
		case callErr != nil:
			// transport 층이 버린 응답(도구 호출 계약 위반)도 같은 안내 경로로 다시 묻는다(12/3 NodeGoat: tool_unknown 뒤 같은
			// 요청이 그대로 다시 나감). 제공자 일시 오류(429·5xx·연결 실패)는 칸이 비어 지금처럼 다시 보낸다.
			rejection = budget.callResponseRejected(reserved)
		default:
			rejection = nil
		}
		if rejection != nil {
			lastRejected = rejection.Reason
		}
		settleErr := budget.settle(reserved, usage, callErr)
		rateLimited = callErr != nil && budget.callRateLimited(reserved)
		// context 초과 거부는 같은 요청을 다시 보내도 같은 결과라 다시 보내지 않는다. 예산 오류에 고정 문구 오류를 함께 실어
		// 하네스가 압축 뒤 다시 보내게 한다(2026-12-01: 바이트로 보내기 전에 거부하던 것을 고친 뒤 진짜 초과는 여기로 온다).
		// OpenRouter transport는 거부 본문을 버리고 정책 오류만 돌려주므로 호출 칸의 표시로 본다. 로컬 경로는 제공자 오류
		// 문구가 그대로 와서 문구로 본다.
		overflow := callErr != nil && (budget.callContextOverflow(reserved) || compaction.IsOverflow(callErr))
		rejected = callErr != nil && (budget.callRejected(reserved) || overflow)
		if overflow && settleErr != nil {
			settleErr = errors.Join(settleErr, ErrFirstDiagnosisModelContextOverflow)
		}
		if rateLimited {
			retryAfter, hasRetryAfter = reserved.retryAfter()
		}
		return message, reason, usage, callErr, settleErr
	}
	retryable := func() bool {
		if rejected || !budget.retryable() {
			return false
		}
		if rejection == nil {
			return true
		}
		note := rejection.Correction()
		if slices.Contains(sentCorrections, note) {
			return false
		}
		sentCorrections = append(sentCorrections, note)
		sendReq = agent.WithOpenRouterCorrection(req, note)
		correctionReason = rejection.Reason
		return true
	}
	message, reason, usage, err := firstDiagnosisRetryModelCallImmediate(ctx, budget.retryDelays, budget.rateLimitDelays, func() bool { return rateLimited },
		func() (time.Duration, bool) { return retryAfter, hasRetryAfter }, func() bool { return rejection != nil }, once, retryable)
	if err != nil && timedOut && ctx.Err() == nil {
		err = errors.Join(err, llmpolicy.ErrOpenRouterModelTimeout)
	}
	if err != nil && correctionsSent > 0 {
		// 고칠 점을 붙인 요청을 한 번 이상 실제로 보냈는데 쓸 수 있는 응답 없이 끝났다(같은 안내를 또 보내야 함, 다시 보내기
		// 횟수를 다 씀, 안내 요청이 일시 오류로 끝남, 그 뒤 예산·취소로 멈춤 모두). 마지막 버린 사유와 실제로 보낸 안내 수를
		// 남긴다. 응답 모양은 시도마다 model_response_rejected에 있다. 안내를 하나도 못 보냈으면(첫 버림 뒤 예산 예약이 막힘·
		// 취소) 안내가 실패한 게 아니라 이 사건을 남기지 않는다. 그 끝은 예산 거부·취소 기록이 맡는다.
		_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "server", Event: "model_response_correction_failed", Stage: "model_call", Status: "failed",
			ReasonCode: lastRejected, Role: diagnosticlog.RoleFrom(ctx), Count: correctionsSent})
	}
	return message, reason, usage, err
}

// firstDiagnosisModelRetryDelays는 실패한 모델 호출을 다시 보내기 전 기다리는 시간이다(429·5xx·연결 실패 등). 원본 SDK가
// 하던 재시도를 되살리되, 다시 보낼 때마다 새로 예약하고 실패한 호출은 예약량으로 정산한다(P3 결정안 C05·C06 "다시 보낼
// 때는 같은 예약 규칙으로 새로 예약"). 제공자 요청 한도(429)는 몇 초 단위로 풀려서 짧게 두 번 기다린다. 예산마다 이 값을 가진다.
var firstDiagnosisModelRetryDelays = []time.Duration{2 * time.Second, 6 * time.Second}

// firstDiagnosisRateLimitRetryDelays는 마지막 실패가 제공자 요청 한도(429)일 때 다시 보내기 전 기다리는 시간이다. 429는
// 청구되지 않으므로(#584) 더 오래·더 여러 번 기다려도 승인 예산이 줄지 않는다. 2026-11-14 점검 회차에서 2초·6초 두 번으로는
// 요청 한도 구간을 넘기지 못해 준비 계획이 실패했고(429 여섯 번), 수십 분 뒤 같은 요청은 정상이었다. 합계는 준비 계획 상한
// (2분)보다 짧게 둔다.
//
// 2026-11-26 사용자 결정(NodeGoat 회차 2: 429 40%, 계획 호출 하나가 5번째 시도에서 겨우 성공): 다시 보내기를 한 번 늘려 최대
// 5번으로 하고, 응답에 Retry-After가 있으면 이 표의 그 칸과 Retry-After 중 큰 쪽을 기다린다(위는 이 표의 가장 긴 간격 30초,
// 2026-11-27 결정 (나)). 최악 합계(5×30초)도 준비 단계 상한(FirstDiagnosisPreparationTimeout)보다 짧다.
var firstDiagnosisRateLimitRetryDelays = []time.Duration{2 * time.Second, 6 * time.Second, 15 * time.Second, 30 * time.Second, 30 * time.Second}

// firstDiagnosisRetryModelCall은 호출 하나를 보내고, 호출이 실패했지만(callErr) 예산·승인이 막히지 않았으면 정한 간격으로
// 다시 보낸다. 예산 거부(예약 실패·상한)·막힘·문맥 취소는 다시 보내지 않는다. 마지막 결과의 예산 오류를 돌려준다.
func firstDiagnosisRetryModelCall(ctx context.Context, delays []time.Duration, once func() (llm.Message, string, llm.Usage, error, error), retryable func() bool) (llm.Message, string, llm.Usage, error) {
	return firstDiagnosisRetryModelCallWith(ctx, delays, nil, nil, once, retryable)
}

// firstDiagnosisRetryModelCallWith는 위와 같되, 마지막 실패가 요청 한도(rateLimited)이면 rateLimitDelays 간격을 쓴다.
// 시도 횟수는 두 간격에 함께 센다.
func firstDiagnosisRetryModelCallWith(ctx context.Context, delays, rateLimitDelays []time.Duration, rateLimited func() bool, once func() (llm.Message, string, llm.Usage, error, error), retryable func() bool) (llm.Message, string, llm.Usage, error) {
	return firstDiagnosisRetryModelCallAfter(ctx, delays, rateLimitDelays, rateLimited, nil, once, retryable)
}

// firstDiagnosisRetryModelCallAfter는 위와 같되, 마지막 실패가 요청 한도이고 응답에 Retry-After가 있으면(retryAfter) 간격표의
// 그 칸과 Retry-After 중 큰 쪽을 기다린다. 기다리는 시간은 요청 한도 간격표의 가장 긴 간격을 넘지 않는다.
func firstDiagnosisRetryModelCallAfter(ctx context.Context, delays, rateLimitDelays []time.Duration, rateLimited func() bool, retryAfter func() (time.Duration, bool), once func() (llm.Message, string, llm.Usage, error, error), retryable func() bool) (llm.Message, string, llm.Usage, error) {
	return firstDiagnosisRetryModelCallImmediate(ctx, delays, rateLimitDelays, rateLimited, retryAfter, nil, once, retryable)
}

// firstDiagnosisRetryModelCallImmediate는 위와 같되, immediate가 참이면(마지막 실패가 버린 응답이고 고칠 점을 붙여 다시 묻는
// 경우) 기다리지 않고 바로 다시 보낸다. 제공자 일시 오류가 아니라 기다려도 달라질 게 없다. 시도 횟수는 같은 간격표로 센다.
func firstDiagnosisRetryModelCallImmediate(ctx context.Context, delays, rateLimitDelays []time.Duration, rateLimited func() bool, retryAfter func() (time.Duration, bool), immediate func() bool, once func() (llm.Message, string, llm.Usage, error, error), retryable func() bool) (llm.Message, string, llm.Usage, error) {
	for attempt := 0; ; attempt++ {
		message, reason, usage, callErr, budgetErr := once()
		if budgetErr == nil {
			return message, reason, usage, nil
		}
		schedule := delays
		limited := rateLimited != nil && rateLimitDelays != nil && rateLimited()
		if limited {
			schedule = rateLimitDelays
		}
		if callErr == nil || attempt >= len(schedule) || ctx.Err() != nil || !retryable() {
			return llm.Message{}, "", usage, budgetErr
		}
		wait := schedule[attempt]
		if immediate != nil && immediate() {
			if ctx.Err() != nil {
				return llm.Message{}, "", usage, budgetErr
			}
			continue
		}
		if limited && retryAfter != nil {
			// Retry-After는 기다림을 늘릴 때만 쓴다: 간격표의 이 칸과 Retry-After 중 큰 쪽, 위는 간격표의 가장 긴 간격이다
			// (2026-11-27 사용자 결정 (나), #980 윤재상 리뷰: 0·짧은 값을 그대로 따르면 예전보다 빨리 포기한다).
			if hint, ok := retryAfter(); ok {
				wait = min(max(hint, wait), slices.Max(schedule))
			}
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return llm.Message{}, "", usage, budgetErr
		case <-timer.C:
		}
	}
}
func (p *firstDiagnosisModelProvider) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		if p.check(ctx) != nil || p.server.firstModelBudget != nil {
			yield(llm.StreamEvent{}, ErrFirstDiagnosisModel)
			return
		}
		for event, err := range p.inner.Stream(ctx, req) {
			if !yield(event, err) {
				return
			}
		}
	}
}
