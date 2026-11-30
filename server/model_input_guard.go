package server

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/artex/internal/privateinput"
	"github.com/Autumn-27/artex/modelguard"
)

// 모델 입력 보내기 전 검사(2026-11-27 최민준 결정). 회차 모델 호출은 모두 회차 예산의 reserve를 지나므로(Worker · Planner ·
// Main = firstDiagnosisModelProvider, 후보 분석 = SelectedCandidateModel, 최종 판정 = SelectedCandidateFinalModel) 검사는
// reserve 한 곳에서 한다. 목록(modelguard.List)은 회차 예산이 들고, 값은 그 값이 처음 생기는 자리에서 넣는다:
//   - OpenRouter API 키: 회차 모델 결속(bindFirstDiagnosisModel) · 후보 모델 생성
//   - jwt.key · 관리자 비밀번호 평문: 서버 생성(newServerConfiguredWithOptions)
//   - 규칙 자격 헤더 · E② CA 개인키 · 저널 키: E② 정책 적재(loadE2HTTPRuntimeOptions, E② 획득 전)
//   - E③ 표식: E② 실행의 표식 등록(e2proxy.Execution.RegisterProgramMarker)
//   - 원격 E② 토큰: 평가 엔진 원격 E② 연결(NewWithRemoteE2)

// ErrModelInputProtectedValue는 모델 요청에 보호 값이 들어 있어 그 요청을 보내지 않았다는 뜻이다. 회차 실행 문맥을 이
// 원인으로 끊으면 URL 실행기가 중지 사유 model_input_protected_value를 붙인다.
var ErrModelInputProtectedValue = errors.New("model_input_protected_value")

// protectedValueStopError는 보내기 전 검사가 회차를 멈춘(실행 문맥 원인 ErrModelInputProtectedValue) 실행의 오류다. 사용자 중지도
// 실패도 아니므로 취소이면서 그 원인을 싣는다: 진단 실행 상태는 cancelled, 저장 기록(diagnosis-run)은 마감이 확인되면 cancelled,
// 진단 로그 사유는 model_input_protected_value가 되어 초안(cancelled + model_input_protected_value)과 같다. 원래 오류도 남긴다.
// 원인이 다르거나 오류가 없으면 그대로다. 이미 그렇게 감싼 오류는 다시 감싸지 않는다(감독자는 문맥 둘에 차례로 쓴다).
func protectedValueStopError(ctx context.Context, err error) error {
	if err == nil || ctx == nil || !errors.Is(context.Cause(ctx), ErrModelInputProtectedValue) {
		return err
	}
	if errors.Is(err, ErrModelInputProtectedValue) && errors.Is(err, context.Canceled) {
		return err
	}
	return errors.Join(ErrModelInputProtectedValue, context.Canceled, err)
}

// protectedRunStopError는 감독자 Run이 끝날 때의 protectedValueStopError다. 실행 문맥(runCtx, 진단 서비스가 만든 자식)과 감독자
// 문맥(supervisorCtx, URL 실행기의 회차 문맥 아래 값 문맥) 둘을 본다. 회차 문맥은 Done을 먼저 닫고 자식들을 차례로 끊으므로, 그
// 사이 감독자가 다른 취소(감독자 문맥 감시 · 게이트웨이 종료)로 먼저 끝나면 실행 문맥에는 아직 원인이 없다(#1024 러너 §7).
// 감독자 문맥의 원인은 회차 문맥 자체의 원인이라 그 순간에도 보인다.
func protectedRunStopError(runCtx, supervisorCtx context.Context, err error) error {
	return protectedValueStopError(supervisorCtx, protectedValueStopError(runCtx, err))
}

// ErrProtectedValueTooShort는 꼭 지킬 보호 값이 하한(modelguard.MinValueBytes)보다 짧아 회차를 시작하지 않는다는 뜻이다.
var ErrProtectedValueTooShort = errors.New("protected_value_too_short")

const (
	// ModelInputProtectedValueReason은 보호 값이 든 모델 요청을 막고 회차를 멈춘 사유다(실행 결과 상태 값 계약 §3.1 cancelled).
	ModelInputProtectedValueReason = "model_input_protected_value"
	// ProtectedValueTooShortReason은 짧은 보호 값으로 시작을 거부한 사유다(진단 로그).
	ProtectedValueTooShortReason = "protected_value_too_short"
	// protectedValueInvalidReason은 보호 값을 찾을 모양으로 바꾸지 못해 시작을 거부한 사유다(진단 로그).
	protectedValueInvalidReason = "protected_value_invalid"
)

// LocalModelAPIKeyPlaceholder는 제품 설치가 로컬 모델 프로필에 넣는 API 키 자리표시 값이다. 키가 아니므로 보호 값 목록에
// 넣지 않는다.
const LocalModelAPIKeyPlaceholder = "local-managed"

// openRouterAPIKey는 외부 모델(OpenRouter) 호출에 쓰는 API 키다. 외부 모델이 아니거나 자리표시 값이면 nil이다.
func openRouterAPIKey(external bool, cfg agent.Config) []byte {
	if !external || cfg.APIKey == "" || cfg.APIKey == LocalModelAPIKeyPlaceholder {
		return nil
	}
	return []byte(cfg.APIKey)
}

// protectModelInput은 보호 값을 목록에 넣는다. 넣지 못하면 진단 로그에 종류와 사유만 남기고 시작 거부 오류다.
func protectModelInput(ctx context.Context, guard *modelguard.List, stage string, src modelguard.Source, optional bool, values ...[]byte) error {
	var err error
	if optional {
		err = guard.AddOptional(src, values...)
	} else {
		err = guard.Add(src, values...)
	}
	if err == nil {
		return nil
	}
	kind, _ := modelguard.KindOf(src)
	reason := protectedValueInvalidReason
	if errors.Is(err, modelguard.ErrTooShort) {
		reason = ProtectedValueTooShortReason
	}
	// 기록 실패로 결과를 바꾸지 않는다(C10). 값은 싣지 않는다.
	_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "server", Event: "stage_finished", Stage: stage, Status: "failed", ReasonCode: reason, ProtectedKind: string(kind)})
	if reason == ProtectedValueTooShortReason {
		return errors.Join(ErrProtectedValueTooShort, err)
	}
	return err
}

// protectCandidateJWTKey는 회차 밖 후보 모델의 목록에 관리 API 토큰 서명 원본(keyDir/jwt.key)을 넣는다. 후보 모델은 서버 객체
// 없이(다른 작업에서) 만들어져 서버 생성 때의 넣기를 지나지 않으므로, 서버와 같은 파일을 서버와 같은 함수(jwtSigningKeyOf)로 읽어
// 서명 값과 같은 값을 넣는다(같은 출처 SourceJWTKey, 2026-11-27 최민준 확정). keyDir가 비면 넣지 않고, 있는데 못 읽거나 서명 값
// 모양이 아니면 오류다.
func protectCandidateJWTKey(ctx context.Context, guard *modelguard.List, keyDir string) error {
	if keyDir == "" {
		return nil
	}
	raw, err := privateinput.ReadFile(filepath.Join(keyDir, jwtKeyFilename), 4096)
	defer clear(raw)
	if err != nil {
		return err
	}
	key, ok := jwtSigningKeyOf(raw)
	defer clear(key)
	if !ok {
		return ErrProtectedValueTooShort
	}
	return protectModelInput(ctx, guard, "model_profile", modelguard.SourceJWTKey, false, key)
}

// protectRuleCredentials는 E② 정책 규칙의 자격 헤더 값과 파생 값을 넣는다. 결정 (나)(2026-11-27): 인증 토큰(Bearer 등) ·
// Basic "아이디:비밀번호" · Basic 비밀번호는 꼭 지킬 값(짧으면 시작 거부), Basic 아이디와 쿠키 값은 짧으면 검사에서 뺀다(lang=ko
// 같은 쿠키 · admin 같은 아이디가 정상 회차를 멈추지 않게). 헤더 원문 전체는 늘 검사하되 짧으면 건너뛴다 — 짧은 원문 안의 토큰 ·
// 비밀번호는 위 조각 규칙이 이미 거부한다(2026-11-27 최민준 확정).
func protectRuleCredentials(ctx context.Context, guard *modelguard.List, rules []e2proxy.Rule) error {
	var required, optional [][]byte
	for _, part := range e2proxy.RuleCredentialParts(rules) {
		switch part.Kind {
		case e2proxy.CredentialHeaderValue, e2proxy.CredentialBasicUser, e2proxy.CredentialCookieValue:
			optional = append(optional, part.Value)
		default:
			required = append(required, part.Value)
		}
	}
	if err := protectModelInput(ctx, guard, "e2_policy", modelguard.SourceRuleCredential, false, required...); err != nil {
		return err
	}
	return protectModelInput(ctx, guard, "e2_policy", modelguard.SourceRuleCredential, true, optional...)
}

// modelInputGuard는 이 서버의 모델 입력 보호 값 목록이다(생성자가 채운 목록, 없으면 회차 예산의 목록).
func (s *Server) modelInputGuard() *modelguard.List {
	if s.modelGuard != nil {
		return s.modelGuard
	}
	return s.firstModelBudget.ModelInputGuard()
}

// ModelInputGuard는 이 회차의 모델 입력 보호 값 목록이다.
func (b *FirstDiagnosisModelBudget) ModelInputGuard() *modelguard.List {
	if b == nil {
		return nil
	}
	return b.guard
}

// ConfigureProtectedValueStop은 보호 값이 든 모델 요청을 막았을 때 회차를 멈추는 함수를 건다(URL 실행기가 실행 문맥을
// ErrModelInputProtectedValue 원인으로 끊는다). 첫 호출 전에 한 번만 건다. 걸지 않은 예산(회차 밖 후보 검증)은 그 호출만
// 거부한다.
func (b *FirstDiagnosisModelBudget) ConfigureProtectedValueStop(stop func()) error {
	if b == nil || stop == nil {
		return ErrFirstDiagnosisModelBudget
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.protectedStop != nil || b.usage.Requests != 0 {
		return ErrFirstDiagnosisModelBudget
	}
	b.protectedStop = stop
	return nil
}

// screenModelInput은 보낼 모델 요청 바이트(reserve가 직렬화한 요청)에 보호 값이 있는지 본다. 있으면 그 요청을 보내지 않고,
// 진단 로그에 종류만 남기고, 회차를 멈추는 함수가 걸려 있으면 한 번 부른다. 한 번 걸린 예산은 그 뒤 모델 요청을 받지 않는다.
// 예약 전이라 사용량 회계는 그대로 알고 있다(막힘 blocked와 다르다).
func (b *FirstDiagnosisModelBudget) screenModelInput(ctx context.Context, raw []byte) error {
	b.mu.Lock()
	hit := b.protectedHit
	b.mu.Unlock()
	if hit {
		return ErrModelInputProtectedValue
	}
	kind, found := b.guard.Find(raw)
	if !found {
		return nil
	}
	b.mu.Lock()
	first := !b.protectedHit
	b.protectedHit = true
	stop := b.protectedStop
	b.mu.Unlock()
	if first {
		// 기록 실패로 결과를 바꾸지 않는다(C10). 값 · 값 일부 · 해시는 싣지 않는다.
		_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "server", Event: "model_request_denied", Stage: "model_call", Status: "denied", ReasonCode: ModelInputProtectedValueReason, ProtectedKind: string(kind)})
		if stop != nil {
			stop()
		}
	}
	return ErrModelInputProtectedValue
}
