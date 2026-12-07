package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2host"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/learnedlogin"
	"github.com/Autumn-27/artex/responseevidence"
)

var errCandidateE2Execution = errors.New("candidate E2 execution unavailable")

// Only a static exact path reconstructed from a server-checked observation is
// accepted. No caller-supplied shell metacharacter or query reaches Bash.
var candidateFixedGETURL = regexp.MustCompile(`^https?://[A-Za-z0-9.-]+(?::[0-9]{1,5})?/(?:[A-Za-z-]+(?:/[A-Za-z-]+)*)?$`)
var candidateVerificationOrigin = regexp.MustCompile(`^https?://[A-Za-z0-9.-]+(?::[0-9]{1,5})?$`)

// runSelectedCandidateGET is called by the protected host only after a new
// candidate-specific task, policy, lease and approved plan have been bound.
// PrepareWork performs the normal E² admission and records both fixed Bash
// commands through the same trusted-result observer used by model workers.
// The caller must drain and seal the runtime before assessing the results.
func (r *E2HTTPRuntime) runSelectedCandidateGET(ctx context.Context, task *Task, intent *db.Node, exactURL string) (results []e2runner.TrustedResult, resultErr error) {
	if r == nil || task == nil || intent == nil || intent.Kind != db.KindIntent || !candidateFixedGETURL.MatchString(exactURL) {
		return nil, errCandidateE2Execution
	}
	bound, finish, err := r.PrepareWork(ctx, task, intent)
	if err != nil || finish == nil {
		return nil, errCandidateE2Execution
	}
	defer func() {
		if closeErr := finish(); closeErr != nil {
			log.Print("[candidate-e2] work drain unavailable")
			resultErr = errors.Join(resultErr, errCandidateE2Execution)
		}
	}()
	t, err := r.taskFor(task)
	if err != nil {
		return nil, errCandidateE2Execution
	}
	t.mu.Lock()
	lease := t.lease
	valid := t.validLease && lease != nil && lease.Runner != nil
	t.mu.Unlock()
	if !valid {
		return nil, errCandidateE2Execution
	}
	command := "curl --silent --show-error --max-time 15 --output /dev/null --url " + strconv.Quote(exactURL)
	for i := 0; i < 2; i++ {
		if bound.Err() != nil || ctx.Err() != nil {
			return nil, errCandidateE2Execution
		}
		result, runErr := lease.Runner.RunForIntent(bound, intent.ID, command)
		if err := r.observeResult(bound, t, lease, intent.ID, result); err != nil {
			return nil, errCandidateE2Execution
		}
		if runErr != nil {
			return nil, errCandidateE2Execution
		}
	}
	return r.Results(task.ID), nil
}

// runSelectedCandidateActions executes only the immutable approved read plan.
// Every curl call uses the same protected Runner and trusted-result observer as
// ordinary model work. The model has no shell, browser or direct HTTP tool.
func (r *E2HTTPRuntime) runSelectedCandidateActions(ctx context.Context, task *Task, intent *db.Node,
	origin string, actions []CandidateLLMPlanAction, accountRef string, firstReadStatus int) (results []e2runner.TrustedResult, resultErr error) {
	accountBound := accountRef != ""
	if r == nil || task == nil || intent == nil || intent.Kind != db.KindIntent || len(actions) < 1 || len(actions) > 3 {
		return nil, errCandidateE2Execution
	}
	for _, action := range actions {
		if action.Method != "GET" && action.Method != "HEAD" || !validSelectedExactPath(action.ExactPath) ||
			!validSelectedActionInputs(action.Query, action.Headers) ||
			!candidateVerificationOrigin.MatchString(origin) {
			return nil, errCandidateE2Execution
		}
	}
	bound, finish, err := r.PrepareWork(ctx, task, intent)
	if err != nil || finish == nil {
		return nil, errCandidateE2Execution
	}
	defer func() {
		if closeErr := finish(); closeErr != nil {
			resultErr = errors.Join(resultErr, errCandidateE2Execution)
		}
	}()
	t, err := r.taskFor(task)
	if err != nil {
		return nil, errCandidateE2Execution
	}
	t.mu.Lock()
	lease := t.lease
	valid := t.validLease && lease != nil && lease.Runner != nil
	t.mu.Unlock()
	if !valid {
		return nil, errCandidateE2Execution
	}
	// 인증된 원본의 재현은 이 실행의 인증 준비(9칸 또는 학습 로그인)가 그 계정 하나를 인증했을 때만 보낸다. 실패·결과 불명·
	// 미전송이면 재현 행동을 하나도 시도하지 않는다(다시 로그인하지 않음).
	if accountBound {
		label, result := "", ""
		for l, value := range lease.AccountAuth {
			label, result = l, value
		}
		if len(lease.AccountAuth) != 1 || result != E2HTTPAuthAuthenticated {
			return nil, &CandidateAuthPreparationError{Result: result, EndpointRejected: len(lease.AccountAuth) == 1 && lease.AuthEndpointRejected[label]}
		}
	}
	// 학습 로그인 실행(계획 v2)은 로그인 성공을 모델 로그인 계약 §4 authenticated_contrast로만 세운다. 세션을 실어 '열림'인 GET과
	// 같은 URL로 세션 없는 GET(대조 요청)을 보낸다(docs/contracts/selected-candidate-learned-login.md §4-1). 9칸 실행은 그대로다.
	var contrast *selectedContrast
	if accountBound && lease.SelectedLogin != nil {
		contrast = newSelectedContrast(actions, lease.SelectedLoginPaths, func(action CandidateLLMPlanAction) selectedAnonResponse {
			return r.sendSelectedContrast(bound, lease, origin, action, lease.SelectedLoginPaths)
		})
		defer func() {
			if lease.SelectedAuthCheck != nil {
				lease.SelectedAuthCheck(contrast.check)
			}
		}()
	}
	results = make([]e2runner.TrustedResult, 0, len(actions))
	for _, action := range actions {
		if bound.Err() != nil || ctx.Err() != nil {
			return nil, errCandidateE2Execution
		}
		url := origin + action.ExactPath
		if query := selectedActionQuery(action.Query); query != "" {
			url += "?" + query
		}
		command := "curl --silent --show-error --max-time 15 --output /dev/null --request " + action.Method + " --url " + strconv.Quote(url)
		names := make([]string, 0, len(action.Headers))
		for name := range action.Headers {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			command += " --header " + strconv.Quote(name+": "+action.Headers[name])
		}
		result, runErr := lease.Runner.RunForIntent(bound, intent.ID, command)
		observeErr := r.observeResult(bound, t, lease, intent.ID, result)
		if observeErr != nil || runErr != nil {
			log.Printf("[candidate-e2] action result unavailable: observed=%t runner=%t", observeErr == nil, runErr == nil)
			return nil, errCandidateE2Execution
		}
		if lease.VerifySelected != nil {
			if len(result.Trusted.Call.Observations) != 1 {
				log.Print("[candidate-e2] action observation count invalid")
				return nil, errCandidateE2Execution
			}
			observation := result.Trusted.Call.Observations[0]
			verified, err := lease.VerifySelected(bound, e2host.ObservationRef{
				CallRef: result.Trusted.Call.CallRef, AttemptID: observation.AttemptRef, Sequence: observation.Sequence,
			})
			matched := err == nil && selectedVerifiedResult(result.Trusted, verified)
			e2HTTPProofLimitReached(r.logContext(bound), lease, err, e2HTTPProofStageCandidate)
			if !matched {
				log.Printf("[candidate-e2] host verification unavailable: proof=%t matched=%t", err == nil, matched)
				if err == nil {
					e, c := verified.Event, verified.Checkpoint
					log.Printf("[candidate-e2] proof comparison: stage=%t sequence=%t version=%t scope=%t policy=%t intent=%t ordinary=%t references=%t method=%t rule=%t decision=%t reason=%t status=%t forward=%t written=%t response=%t complete=%t audit=%t untruncated=%t sent=%t time=%t",
						e.Stage == "result", e.Index > 0 && e.Index <= c.Sequence, e.Version == e2proxy.JournalVersionV3 && c.Version == e2proxy.JournalVersionV3,
						e.Scope == result.Trusted.Execution.Scope && c.Scope == e.Scope, e.PolicyRevision == result.Trusted.Execution.PolicyRevision,
						e.IntentID == result.Trusted.Call.IntentID, e.Program == "" && e.E3Audit == nil,
						e.CallRef == result.Trusted.Call.CallRef && e.AttemptID == observation.AttemptRef && e.Sequence == observation.Sequence,
						e.Method == observation.Method, e.RuleRef == observation.RuleRef, e.Decision == observation.Decision,
						e.Reason == observation.Reason, e.StatusCode == observation.StatusCode,
						e.ForwardAttempted == observation.ForwardAttempted, e.RequestWritten,
						e.ResponseReceived, e.ResponseComplete == observation.ResponseComplete, e.AuditComplete == observation.AuditComplete,
						!e.ResponseTruncated, !e.NotSent, selectedAuditTimeFollowsReceipt(e.At, observation.ObservedAt))
				}
				return nil, errCandidateE2Execution
			}
			result.Trusted.SelectedProof = &e2runner.SelectedAuditProof{Event: verified.Event, Checkpoint: verified.Checkpoint}
		}
		results = append(results, result.Trusted)
		// 인증된 재현의 첫 읽기는 이 계정 세션이 지금도 통하는지의 첫 근거다. 다음 행동을 보내기 전에 본다: 막힘(401·403)·
		// 로그인 화면 복귀·결과 확인 불가면 남은 행동을 보내지 않고, 이미 받은 관찰(감사 근거 포함)은 그대로 돌려준다.
		if accountBound && len(results) == 1 {
			if reason := selectedFirstReadRefusal(result.Trusted, accountRef, lease.SelectedLogin, lease.SelectedLoginPaths, firstReadStatus); reason != "" {
				log.Printf("[candidate-e2] first authenticated read refused: %s", reason)
				return results, &CandidateFirstReadError{Reason: reason}
			}
		}
		contrast.step(action, result.Trusted, accountRef)
	}
	if contrast != nil && !contrast.check.Contrast {
		// 승인한 관찰은 다 받았지만 이번 실행에서 인증을 확인하지 못했다. 받은 관찰은 돌려주고 판정은 만들지 않는다(§6).
		log.Print("[candidate-e2] authenticated contrast not established")
		return results, &CandidateFirstReadError{Reason: CandidateAuthContrastMissing}
	}
	return results, nil
}

// 첫 인증 읽기·인증 대조 판정 결과(값 없음). 실행 실패 사유로 그대로 쓰고, 선택 로그인 예약을 닫을 때 verified 해제·유지를
// 가르는 근거다(docs/contracts/selected-candidate-learned-login.md §5-1).
//   - Denied: 9칸(로그인 설정) 실행의 첫 읽기 401·403. 학습 로그인 실행은 401·403에서 멈추지 않는다.
//   - LoginPage: 첫 읽기가 학습 방법의 로그인 폼이 있는 화면이다(verified 유지).
//   - LoginRedirect: 대조가 서기 전 첫 읽기가 로그인 화면 경로로 리다이렉트됐다(§4 login_form, 이번 시도 실패, verified 해제).
//   - Unconfirmed: 첫 읽기를 끝까지 받지 못했거나 세션 귀속·응답 근거를 확인하지 못했다(verified 해제).
//   - ContrastMissing: 승인한 관찰은 다 받았지만 대조가 서지 않았다(인증 미확인, verified 유지, 판정 없음).
const (
	CandidateFirstReadDenied        = "candidate_first_read_denied"
	CandidateFirstReadLoginPage     = "candidate_first_read_login_page"
	CandidateFirstReadLoginRedirect = "candidate_first_read_login_redirect"
	CandidateFirstReadUnconfirmed   = "candidate_auth_unconfirmed"
	CandidateAuthContrastMissing    = "candidate_auth_contrast_missing"
	// CandidateAuthEndpointRejected는 인증 준비 로그인 POST가 404·405를 받아 재현 행동을 보내지 않은 실패다. 연속 인증 실패에 세지
	// 않고 같은 로그인 경로의 거절 수로 따로 센다(loginattempt.MaxEndpointRejections, 모델 로그인 계약 §5 '없는 경로 거절 상한').
	CandidateAuthEndpointRejected = "candidate_auth_endpoint_rejected"
)

// CandidateFirstReadError는 인증된 재현이 그 계정 세션을 확인하지 못해 멈췄거나(첫 읽기) 끝까지 인증을 확인하지 못했다는
// 뜻이다(대조 미성립). 이미 받은 관찰은 함께 돌려준다(버리지 않음). 결정적 판정을 만들지 않는다.
type CandidateFirstReadError struct{ Reason string }

func (e *CandidateFirstReadError) Error() string { return "candidate_first_read_refused" }

// CandidateFirstReadReason은 첫 인증 읽기 거절 사유다. 그 오류가 아니면 빈 값이다.
func CandidateFirstReadReason(err error) string {
	var first *CandidateFirstReadError
	if errors.As(err, &first) {
		return first.Reason
	}
	return ""
}

// selectedFirstReadRefusal은 첫 인증 읽기가 선택 계정 세션으로 인증된 응답인지 본다. 새 요청을 만들지 않고 검증된 영수증과
// 그 시도의 응답 구조 근거만 쓴다. 근거가 없거나 불완전하면 인증됐다고 추정하지 않는다.
//
// 학습 로그인 실행(login != nil, docs/contracts/selected-candidate-learned-login.md §5-1, 2026-12-04 팀 결정):
//   - 응답을 끝까지 받지 못했거나 상태가 없으면, 이 계정 세션이 실렸다는 귀속이 없으면(인증 범주 none·unknown, 다른 계정
//     참조) 확인 불가다. 귀속 검사가 401·403보다 먼저다(귀속이 확인된 응답에만 401·403 규칙을 쓴다).
//   - 401·403이면 멈추지 않는다(남은 승인 행동을 보낸다, verified 유지). 정당한 접근 거부와 세션 만료를 가를 근거가 없다.
//   - 3xx는 Location이 같은 origin 경로로 읽히면 모델 로그인 계약 §4를 따른다: 로그인 화면 경로면 막힘(대조 전이라 이번 시도
//     실패), 다른 경로면 열림. Location이 없거나 읽을 수 없으면 확인 불가다.
//   - 그 밖의 400 이상은 원본 인증 관찰과 같은 상태일 때만 같은 인증 문맥의 응답으로 본다.
//   - HEAD는 본문이 없어 로그인 화면을 배제할 수 없다(계획이 HEAD 첫 행동을 받지 않음).
//   - HTML이면 근거가 끝까지 추출돼야 하고(폼·입력 생략 없음), 학습 방법의 로그인 폼(같은 로그인 경로로 가는 POST 폼, 또는
//     학습 방법의 아이디 칸과 비밀번호 칸이 함께 있는 폼)이면 로그인 화면이다(멈춤, verified 유지). 비밀번호 칸만 있는 폼
//     (비밀번호 변경 등)은 로그인 화면으로 보지 않는다.
//
// 9칸(로그인 설정) 실행(login == nil)은 기존 범위 그대로다: 완료 → 401·403 막힘 → 귀속 → 3xx 확인 불가 → 원본과 다른 4xx·5xx
// 확인 불가 → HEAD 통과 → 응답 근거 확인.
func selectedFirstReadRefusal(trusted e2runner.TrustedResult, accountRef string, login *learnedlogin.Method, loginPaths []string, firstReadStatus int) string {
	if len(trusted.Call.Observations) != 1 {
		return CandidateFirstReadUnconfirmed
	}
	o := trusted.Call.Observations[0]
	attributed := o.RequestAccountRef == accountRef && o.RequestAuthContext != "" && o.RequestAuthContext != "none" && o.RequestAuthContext != "unknown"
	if login != nil {
		switch {
		case !o.ResponseComplete || o.StatusCode == 0 || !attributed:
			return CandidateFirstReadUnconfirmed
		case o.StatusCode == 401 || o.StatusCode == 403:
			return ""
		case o.StatusCode >= 300 && o.StatusCode < 400:
			if o.ResponseRedirectPath == "" {
				return CandidateFirstReadUnconfirmed
			}
			if slices.Contains(loginPaths, o.ResponseRedirectPath) {
				return CandidateFirstReadLoginRedirect
			}
			return ""
		case o.StatusCode >= 400 && (firstReadStatus == 0 || o.StatusCode != firstReadStatus):
			return CandidateFirstReadUnconfirmed
		case o.Method == "HEAD":
			return CandidateFirstReadUnconfirmed
		}
	} else {
		switch {
		case !o.ResponseComplete || o.StatusCode == 0:
			return CandidateFirstReadUnconfirmed
		case o.StatusCode == 401 || o.StatusCode == 403:
			return CandidateFirstReadDenied
		case !attributed:
			return CandidateFirstReadUnconfirmed
		case o.StatusCode >= 300 && o.StatusCode < 400:
			return CandidateFirstReadUnconfirmed
		case o.StatusCode >= 400 && (firstReadStatus == 0 || o.StatusCode != firstReadStatus):
			// 2xx가 아닌 응답(404·500 등)은 완전히 받았고 세션을 실었어도 대상이 그 세션을 인증했다는 근거가 아니다. 원본 인증
			// 관찰(같은 기능·같은 계정)과 같은 상태일 때만 같은 인증 문맥의 응답으로 본다(오류 노출 후보의 재현 능력 보존).
			return CandidateFirstReadUnconfirmed
		case o.Method == "HEAD":
			// 로그인 설정(9칸) 실행은 학습 방법이 없어 로그인 화면 판정을 하지 않는다(상태·세션 검사만, 기존 범위).
			return ""
		}
	}
	ev := selectedResponseEvidence(trusted, o)
	// 구조 추출이 제한되거나 실패한 응답에는 로그인 화면이 숨어 있을 수 있다.
	if ev == nil || ev.State != responseevidence.StateComplete {
		return CandidateFirstReadUnconfirmed
	}
	if ev.MediaClass != "html" {
		return ""
	}
	if !selectedHTMLComplete(ev) {
		return CandidateFirstReadUnconfirmed
	}
	if o.StatusCode == http.StatusOK && selectedLoginFormPresent(ev.HTML, login) {
		return CandidateFirstReadLoginPage
	}
	return ""
}

// selectedResponseEvidence는 관찰과 같은 시도의 응답 구조 근거다. 없으면 nil이다.
func selectedResponseEvidence(trusted e2runner.TrustedResult, o e2proxy.HTTPObservation) *responseevidence.Evidence {
	var ev *responseevidence.Evidence
	for i := range trusted.Call.ResponseEvidence {
		if r := trusted.Call.ResponseEvidence[i]; r.AttemptRef == o.AttemptRef && r.Sequence == o.Sequence {
			ev = &trusted.Call.ResponseEvidence[i].Evidence
		}
	}
	return ev
}

// selectedHTMLComplete는 HTML 구조 근거에 폼·입력 생략이 없는지다.
func selectedHTMLComplete(ev *responseevidence.Evidence) bool {
	if ev.HTML == nil || ev.HTML.FormsOmitted > 0 {
		return false
	}
	for _, form := range ev.HTML.Forms {
		if form.InputsOmitted > 0 {
			return false
		}
	}
	return true
}

// selectedLoginFormPresent는 완전한 HTML 근거에 학습 방법의 로그인 폼이 있는지다.
func selectedLoginFormPresent(h *responseevidence.HTMLStructure, login *learnedlogin.Method) bool {
	if login == nil {
		return false
	}
	for _, f := range h.Forms {
		if strings.EqualFold(f.Method, "post") && strings.TrimPrefix(f.Action, "absolute:") == login.Path {
			return true
		}
		password, identifier := false, false
		for _, in := range f.Inputs {
			password = password || in.Type == "password" && in.Name == login.PasswordField
			identifier = identifier || in.Type != "password" && in.Name == login.IdentifierField
		}
		if password && identifier {
			return true
		}
	}
	return false
}

func selectedVerifiedResult(trusted e2runner.TrustedResult, verified e2host.Verification) bool {
	if len(trusted.Call.Observations) != 1 {
		return false
	}
	o, e, c := trusted.Call.Observations[0], verified.Event, verified.Checkpoint
	return e.Stage == "result" && e.Index > 0 && e.Index <= c.Sequence && e.Version == e2proxy.JournalVersionV3 &&
		e.Scope == trusted.Execution.Scope && c.Scope == e.Scope && c.Version == e2proxy.JournalVersionV3 && c.JournalID != "" &&
		e.PolicyRevision == trusted.Execution.PolicyRevision && e.IntentID == trusted.Call.IntentID && e.Program == "" && e.E3Audit == nil &&
		e.CallRef == trusted.Call.CallRef && e.AttemptID == o.AttemptRef && e.Sequence == o.Sequence &&
		e.Method == o.Method && e.RuleRef == o.RuleRef && e.Decision == o.Decision && e.Reason == o.Reason &&
		e.StatusCode == o.StatusCode && e.ForwardAttempted == o.ForwardAttempted && e.RequestWritten && e.ResponseReceived &&
		e.ResponseComplete == o.ResponseComplete && e.AuditComplete == o.AuditComplete && !e.ResponseTruncated && !e.NotSent &&
		selectedAuditTimeFollowsReceipt(e.At, o.ObservedAt)
}

// The receipt is timestamped before it is appended; the v3 Host journal
// stamps the authenticated event when it records it. Exact equality is not
// valid even for the same call. A bounded, forward-only interval retains the
// time consistency check without conflating those two clocks.
func selectedAuditTimeFollowsReceipt(journalAt, receiptAt time.Time) bool {
	if journalAt.IsZero() || receiptAt.IsZero() {
		return false
	}
	delta := journalAt.Sub(receiptAt)
	return delta >= 0 && delta <= 15*time.Second
}

// CandidateAuthPreparationError는 선택 후보 실행의 인증 준비가 계정을 인증하지 못해 재현 행동을 보내지 않았다는 뜻이다.
// Result는 인증 준비 고정 결과 코드다(값 없음). EndpointRejected는 로그인 POST가 404·405를 받았다는 뜻이다.
type CandidateAuthPreparationError struct {
	Result           string
	EndpointRejected bool
}

func (e *CandidateAuthPreparationError) Error() string { return "candidate_auth_preparation_failed" }

// CandidateAuthFailureReason은 선택 후보 실행 실패의 인증 고정 사유다. 인증 준비 실패가 아니면 빈 값이다.
func CandidateAuthFailureReason(err error) string {
	if reason := CandidateFirstReadReason(err); reason != "" {
		return reason
	}
	var auth *CandidateAuthPreparationError
	if !errors.As(err, &auth) {
		return ""
	}
	switch auth.Result {
	case E2HTTPAuthResultUnknown:
		return "candidate_auth_result_unknown"
	case E2HTTPAuthLoginFailed, E2HTTPAuthSessionNotFound:
		// 404·405는 자격을 확인하기 전 경로·메서드 거절이라 인증 실패와 나눈다(연속 실패에 세지 않음, #1135 규칙).
		if auth.EndpointRejected {
			return CandidateAuthEndpointRejected
		}
		return "candidate_auth_failed"
	}
	return "candidate_auth_not_sent"
}
