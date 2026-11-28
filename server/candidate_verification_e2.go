package server

import (
	"context"
	"errors"
	"log"
	"regexp"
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
		result := ""
		for _, value := range lease.AccountAuth {
			result = value
		}
		if len(lease.AccountAuth) != 1 || result != E2HTTPAuthAuthenticated {
			return nil, &CandidateAuthPreparationError{Result: result}
		}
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
			if reason := selectedFirstReadRefusal(result.Trusted, accountRef, lease.SelectedLogin, firstReadStatus); reason != "" {
				log.Printf("[candidate-e2] first authenticated read refused: %s", reason)
				return results, &CandidateFirstReadError{Reason: reason}
			}
		}
	}
	return results, nil
}

// 첫 인증 읽기 판정 결과(값 없음). 선택 로그인 예약을 닫는 해제 사유·실패 사유로 그대로 쓴다.
const (
	CandidateFirstReadDenied      = "candidate_first_read_denied"
	CandidateFirstReadLoginPage   = "candidate_first_read_login_page"
	CandidateFirstReadUnconfirmed = "candidate_auth_unconfirmed"
)

// CandidateFirstReadError는 인증된 재현의 첫 읽기가 그 계정 세션을 확인하지 못해 남은 행동을 보내지 않았다는 뜻이다.
// 이미 보낸 첫 읽기의 관찰은 함께 돌려준다(버리지 않음). 결정적 판정을 만들지 않는다.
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
//   - 응답을 끝까지 받지 못했거나 상태가 없으면, 이 계정 세션이 실리지 않았으면(인증 범주 none·unknown, 다른 계정 참조) 확인 불가
//   - 401·403이면 막힘(정당한 접근 거부와 세션 만료를 가를 근거가 없어 verified는 보수적으로 해제한다, 취약점 여부는 단정 안 함)
//   - 3xx는 리다이렉트를 따라가지 않으므로 인증을 확인할 수 없다
//   - HTML이면 근거가 끝까지 추출돼야 하고(폼·입력 생략 없음), 학습 방법의 로그인 폼(같은 로그인 경로로 가는 POST 폼, 또는
//     학습 방법의 아이디 칸과 비밀번호 칸이 함께 있는 폼)이면 로그인 화면 복귀다. 비밀번호 칸만 있는 폼(비밀번호 변경 등)은
//     로그인 화면으로 보지 않는다.
func selectedFirstReadRefusal(trusted e2runner.TrustedResult, accountRef string, login *learnedlogin.Method, firstReadStatus int) string {
	if len(trusted.Call.Observations) != 1 {
		return CandidateFirstReadUnconfirmed
	}
	o := trusted.Call.Observations[0]
	switch {
	case !o.ResponseComplete || o.StatusCode == 0:
		return CandidateFirstReadUnconfirmed
	case o.StatusCode == 401 || o.StatusCode == 403:
		return CandidateFirstReadDenied
	case o.RequestAccountRef != accountRef || o.RequestAuthContext == "" || o.RequestAuthContext == "none" || o.RequestAuthContext == "unknown":
		return CandidateFirstReadUnconfirmed
	case o.StatusCode >= 300 && o.StatusCode < 400:
		return CandidateFirstReadUnconfirmed
	case o.StatusCode >= 400 && (firstReadStatus == 0 || o.StatusCode != firstReadStatus):
		// 2xx가 아닌 응답(404·500 등)은 완전히 받았고 세션을 실었어도 대상이 그 세션을 인증했다는 근거가 아니다. 원본 인증
		// 관찰(같은 기능·같은 계정)과 같은 상태일 때만 같은 인증 문맥의 응답으로 본다(오류 노출 후보의 재현 능력 보존).
		return CandidateFirstReadUnconfirmed
	}
	if o.Method == "HEAD" {
		if login != nil {
			// 학습 로그인 실행: 본문이 없는 첫 읽기로는 200 로그인 화면 복귀를 배제할 수 없다(계획이 HEAD 첫 행동을 받지 않음).
			return CandidateFirstReadUnconfirmed
		}
		// 로그인 설정(9칸) 실행은 학습 방법이 없어 로그인 화면 판정을 하지 않는다(상태·세션 검사만, 기존 범위).
		return ""
	}
	var ev *responseevidence.Evidence
	for i := range trusted.Call.ResponseEvidence {
		if r := trusted.Call.ResponseEvidence[i]; r.AttemptRef == o.AttemptRef && r.Sequence == o.Sequence {
			ev = &trusted.Call.ResponseEvidence[i].Evidence
		}
	}
	// 구조 추출이 제한되거나 실패한 응답에는 로그인 화면이 숨어 있을 수 있다.
	if ev == nil || ev.State != responseevidence.StateComplete {
		return CandidateFirstReadUnconfirmed
	}
	if ev.MediaClass != "html" {
		return ""
	}
	if ev.HTML == nil || ev.HTML.FormsOmitted > 0 {
		return CandidateFirstReadUnconfirmed
	}
	for _, form := range ev.HTML.Forms {
		if form.InputsOmitted > 0 {
			return CandidateFirstReadUnconfirmed
		}
	}
	if selectedLoginFormPresent(ev.HTML, login) {
		return CandidateFirstReadLoginPage
	}
	return ""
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
// Result는 인증 준비 고정 결과 코드다(값 없음).
type CandidateAuthPreparationError struct{ Result string }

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
		return "candidate_auth_failed"
	}
	return "candidate_auth_not_sent"
}
