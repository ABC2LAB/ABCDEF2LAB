package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2host"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/followup"
	"github.com/Autumn-27/artex/learnedlogin"
	"github.com/Autumn-27/artex/oracle"
)

var ErrRemediationFollowupExecution = errors.New("remediation followup E2 execution unavailable")

// RemediationFollowupStageError는 이행점검 실행이 결과 없이 끝난 단계 이름을 싣는다. errors.Is로는 여전히
// ErrRemediationFollowupExecution이다. 단계 이름은 이 파일·remediation_followup_run.go의 고정 낱말뿐이고 대상 값·세션·비밀은
// 싣지 않는다(준비 서비스 로그에 그대로 남는다). 12/10 crAPI 흐름 확인에서 실패 자리를 로그로 못 가른 뒤 넣었다.
type RemediationFollowupStageError struct{ Stage string }

func (e RemediationFollowupStageError) Error() string {
	return ErrRemediationFollowupExecution.Error() + ": " + e.Stage
}

func (e RemediationFollowupStageError) Unwrap() error { return ErrRemediationFollowupExecution }

func followupStageFailed(stage string) error { return RemediationFollowupStageError{Stage: stage} }

// RemediationFollowupFailedStage는 오류에 실린 이행점검 실행 단계 이름이다. 실리지 않았으면 빈 문자열이다.
func RemediationFollowupFailedStage(err error) string {
	var staged RemediationFollowupStageError
	if errors.As(err, &staged) {
		return staged.Stage
	}
	return ""
}

// RunRemediationFollowup uses one already admitted, fresh E② task. The caller
// must have rechecked the exact approved plan and the current target and must
// close/seal the runtime before storing these results. methodFrom은 계정별로 빌린 형제 검증 방법의 출처 계정 라벨이다(자기
// 방법이면 없음). 송신에는 쓰지 않고 진단 로그에 빌린 방법으로 구별해 남기는 데만 쓴다(계약 model-login-attempts §6-2).
func (r *FirstDiagnosisHTTPRuntime) RunRemediationFollowup(ctx context.Context, intentID int64, origin string,
	plans []followup.Plan, methods map[string]learnedlogin.Method, methodFrom map[string]string) ([]db.FollowupResult, error) {
	if r == nil || r.server == nil || r.server.m == nil || r.host == nil || r.closing.Load() || r.closed.Load() ||
		intentID <= 0 || len(plans) < 1 || len(plans) > followup.MaxItemsPerRun || !candidateVerificationOrigin.MatchString(origin) || r.host.CheckRoot(ctx) != nil {
		return nil, followupStageFailed("runtime_unavailable")
	}
	task := r.server.m.ResolveTask(strconv.FormatInt(r.TaskID(), 10))
	if task == nil || task.Store == nil {
		return nil, followupStageFailed("runtime_task_missing")
	}
	intent, err := task.Store.GetNode(intentID)
	if err != nil || intent == nil || intent.Kind != db.KindIntent {
		return nil, followupStageFailed("runtime_intent_missing")
	}
	return r.host.runtime.runRemediationFollowup(ctx, task, intent, origin, plans, methods, methodFrom)
}

func (r *E2HTTPRuntime) runRemediationFollowup(ctx context.Context, task *Task, intent *db.Node, origin string,
	plans []followup.Plan, methods map[string]learnedlogin.Method, methodFrom map[string]string) (out []db.FollowupResult, resultErr error) {
	if r == nil || ctx == nil || task == nil || intent == nil || len(plans) < 1 || len(plans) > followup.MaxItemsPerRun ||
		!candidateVerificationOrigin.MatchString(origin) {
		return nil, followupStageFailed("run_input_invalid")
	}
	for _, p := range plans {
		if p.OwnerLabel == "" || p.CrossLabel == "" || p.OwnerLabel == p.CrossLabel || p.MaxRequests != followup.MaxRequestsPerItem ||
			!validSelectedExactPath(p.Path) || !validSelectedExactPath(p.Identity.Path) || p.Read.PathTemplate == "" || !followupPlanComparable(p) {
			return nil, followupStageFailed("plan_invalid")
		}
	}
	if !followupSameAccountPair(plans) {
		return nil, followupStageFailed("plan_accounts_mismatch")
	}
	bound, finish, err := r.PrepareWork(ctx, task, intent)
	if err != nil || finish == nil {
		return nil, followupStageFailed("prepare_work")
	}
	defer func() {
		if finish() != nil {
			resultErr = followupStageFailed("finish_work")
			out = nil
		}
	}()
	t, err := r.taskFor(task)
	if err != nil {
		return nil, followupStageFailed("lease_task_missing")
	}
	t.mu.Lock()
	lease := t.lease
	usable := t.validLease && lease != nil && lease.Execution != nil && lease.sessionStore != nil &&
		lease.VerifyFollowup != nil && lease.programCalls != nil
	t.mu.Unlock()
	if !usable || !strings.HasPrefix(lease.Execution.Snapshot().Scope.CaseRef, "followup-") ||
		lease.Execution.Snapshot().Scope.RunRef != r.options.Expected.RunRef {
		return nil, followupStageFailed("lease_unusable")
	}
	key := make([]byte, sha256.Size)
	if _, err := rand.Read(key); err != nil {
		return nil, followupStageFailed("key_unavailable")
	}
	defer clear(key)
	// The E② refresh counter is per execution. Log in each registered account
	// once, then verify identity separately for every selected object. Repeating
	// LearnedRelogin per item hits the cooldown and may resend an unknown POST.
	auth := prepareRemediationFollowupAuth(bound, lease, plans[0], methods, methodFrom, key)
	return runRemediationFollowupItems(bound, lease, origin, plans, auth, key, func() bool { return ctx.Err() != nil })
}

// runRemediationFollowupItems는 같은 두 계정의 조치들을 차례로 실행한다. 로그인은 첫 조치 방향으로 한 번 했고(auth), 조치마다
// 그 조치의 소유·교차 방향에 맞춰 쓴다. ctx(E② 실행 결속)나 stopped(호출자 문맥)가 끝나면 결과 없이 멈춘다.
func runRemediationFollowupItems(ctx context.Context, lease *E2HTTPRunOptions, origin string, plans []followup.Plan,
	auth remediationFollowupAuth, key []byte, stopped func() bool) ([]db.FollowupResult, error) {
	out := make([]db.FollowupResult, 0, len(plans))
	for i, p := range plans {
		if ctx.Err() != nil || stopped() {
			return nil, followupStageFailed("items_stopped")
		}
		result := runRemediationFollowupItem(ctx, lease, origin, p, auth.forPlan(plans[0], p), key)
		result.Position = i + 1
		out = append(out, result)
	}
	return out, nil
}

type remediationFollowupAuth struct {
	ownerLogin, crossLogin       followup.Login
	ownerBinding, crossBinding   string
	ownerExpected, crossExpected string
	refs                         []db.FollowupAuditRef
	unknown                      bool
	// budget는 E②가 예산·시도 상한으로 로그인을 보내지 않았다는 뜻이다(④ 근거 칸 BudgetExhausted).
	budget bool
}

// followupSameAccountPair는 한 실행의 조치들이 모두 같은 두 계정을 쓰는지다. 소유·교차 방향은 조치마다 다를 수 있다: 읽기
// 기반 확정은 원본 관찰로 방향을 고르거나(observation) 역할을 바꿔(read_roles_swapped) 선언과 뒤집힌 짝이 될 수 있다. 같은 계정은
// 조치 사이에 판(revision)도 같아야 한다. 로그인은 실행에 계정마다 한 번이고, 예산(조치당 10건)도 두 계정 로그인만 셈한다.
func followupSameAccountPair(plans []followup.Plan) bool {
	if len(plans) == 0 {
		return false
	}
	first := plans[0]
	if first.OwnerLabel == "" || first.CrossLabel == "" || first.OwnerLabel == first.CrossLabel {
		return false
	}
	revision := map[string]string{first.OwnerLabel: first.OwnerRevision, first.CrossLabel: first.CrossRevision}
	for _, p := range plans {
		same := p.OwnerLabel == first.OwnerLabel && p.CrossLabel == first.CrossLabel
		reversed := p.OwnerLabel == first.CrossLabel && p.CrossLabel == first.OwnerLabel
		if !same && !reversed || p.OwnerRevision != revision[p.OwnerLabel] || p.CrossRevision != revision[p.CrossLabel] {
			return false
		}
	}
	return true
}

// forPlan은 첫 조치(first) 방향으로 한 로그인 결과를 조치 p의 소유·교차 방향에 맞춘다. p가 첫 조치와 뒤집힌 짝이면 두 계정의
// 로그인·결속·기대 신원을 맞바꾼다. 같은 짝인지는 followupSameAccountPair가 먼저 확인한다. 감사 참조·결과 불명·예산 소진은
// 실행에 하나라 그대로 둔다.
func (a remediationFollowupAuth) forPlan(first, p followup.Plan) remediationFollowupAuth {
	if p.OwnerLabel == first.OwnerLabel {
		return a
	}
	a.ownerLogin, a.crossLogin = a.crossLogin, a.ownerLogin
	a.ownerBinding, a.crossBinding = a.crossBinding, a.ownerBinding
	a.ownerExpected, a.crossExpected = a.crossExpected, a.ownerExpected
	return a
}

func prepareRemediationFollowupAuth(ctx context.Context, lease *E2HTTPRunOptions, p followup.Plan,
	methods map[string]learnedlogin.Method, methodFrom map[string]string, key []byte) remediationFollowupAuth {
	auth := remediationFollowupAuth{refs: make([]db.FollowupAuditRef, 0, 4)}
	ownerMethod, ownerOK := methods[p.OwnerLabel]
	crossMethod, crossOK := methods[p.CrossLabel]
	if !ownerOK || !crossOK || ownerMethod.Validate() != "" || crossMethod.Validate() != "" {
		auth.ownerLogin, auth.crossLogin = followup.LoginMethodUnverified, followup.LoginMethodUnverified
		return auth
	}
	login := func(label string, method learnedlogin.Method) (followup.Login, string, string, bool) {
		result := lease.sessionStore.LearnedRelogin(ctx, E2HTTPLearnedLoginRequest{Label: label, Method: method, MaxFailures: 3, MethodFrom: methodFrom[label]})
		if result.Reason == learnedlogin.ReasonBudgetExhausted {
			auth.budget = true
		}
		if result.Result == E2HTTPAuthResultUnknown {
			return followup.LoginFailed, "", "", true
		}
		if !followupVerifiedLogin(ctx, lease, result, &auth.refs) {
			return followup.LoginFailed, "", "", false
		}
		if _, err := lease.sessionStore.BoundSession(lease.Execution.Snapshot().Scope.RunRef, label, result.BindingRef); err != nil {
			return followup.LoginFailed, "", "", false
		}
		return followup.LoginOK, result.BindingRef, e2proxy.FollowupSubjectDigest(key, result.Identifier), false
	}
	auth.ownerLogin, auth.ownerBinding, auth.ownerExpected, auth.unknown = login(p.OwnerLabel, ownerMethod)
	if auth.ownerLogin == followup.LoginOK {
		var unknown bool
		auth.crossLogin, auth.crossBinding, auth.crossExpected, unknown = login(p.CrossLabel, crossMethod)
		auth.unknown = auth.unknown || unknown
	}
	return auth
}

func followupAuditMatches(receipt e2proxy.Receipt, verified e2host.Verification, kind e2proxy.ProgramCallKind) bool {
	e, c := verified.Event, verified.Checkpoint
	return receipt.AuditComplete && receipt.ResponseComplete && receipt.ForwardAttempted && !receipt.ResponseTruncated &&
		e.Stage == "result" && e.Version == e2proxy.JournalVersionV3 && c.Version == e2proxy.JournalVersionV3 &&
		e.Scope == receipt.Scope && c.Scope == e.Scope && e.Program == kind && e.E3Audit == nil &&
		e.CallRef == receipt.CallRef && e.AttemptID == receipt.AttemptID && e.Sequence == receipt.Sequence &&
		e.Method == receipt.Method && e.StatusCode == receipt.StatusCode && e.RuleRef == receipt.RuleRef &&
		e.Decision == "allowed" && e.ForwardAttempted && e.RequestWritten && e.ResponseReceived && e.ResponseComplete &&
		e.AuditComplete && !e.NotSent && !e.ResponseTruncated && c.Sequence >= e.Index
}

func followupVerifiedReceipt(ctx context.Context, lease *E2HTTPRunOptions, receipt e2proxy.Receipt, kind e2proxy.ProgramCallKind,
	refs *[]db.FollowupAuditRef) bool {
	if lease == nil || lease.VerifyFollowup == nil || !receipt.AuditComplete || !receipt.ResponseComplete || !receipt.ForwardAttempted {
		return false
	}
	verified, err := lease.VerifyFollowup(ctx, e2host.ObservationRef{CallRef: receipt.CallRef, AttemptID: receipt.AttemptID,
		Sequence: receipt.Sequence, Program: kind})
	e2HTTPProofLimitReached(ctx, lease, err, e2HTTPProofStageFollowup)
	if err != nil || !followupAuditMatches(receipt, verified, kind) {
		return false
	}
	*refs = append(*refs, db.FollowupAuditRef{CallRef: receipt.CallRef, AttemptRef: receipt.AttemptID})
	return true
}

func followupVerifiedLogin(ctx context.Context, lease *E2HTTPRunOptions, result E2HTTPLearnedLoginResult,
	refs *[]db.FollowupAuditRef) bool {
	if result.Result != E2HTTPAuthAuthenticated || result.BindingRef == "" || result.Requests < 1 || result.Requests > 2 {
		return false
	}
	callRef, attemptRef, ok := strings.Cut(result.TransportRef, "/")
	if !ok || callRef == "" || attemptRef == "" {
		return false
	}
	for _, call := range lease.Execution.Calls() {
		if call.CallRef != callRef {
			continue
		}
		if call.Program != e2proxy.ProgramFollowupLogin || !call.Final || !call.AuditComplete ||
			call.ObservationsTruncated || len(call.Observations) != result.Requests ||
			call.Observations[len(call.Observations)-1].AttemptRef != attemptRef {
			return false
		}
		scope := lease.Execution.Snapshot().Scope
		for i, observation := range call.Observations {
			if observation.Decision != "allowed" || !observation.ForwardAttempted || !observation.ResponseComplete ||
				!observation.AuditComplete || observation.ResponseTruncated || observation.Reason != e2proxy.Complete ||
				(i == len(call.Observations)-1 && observation.Method != http.MethodPost) {
				return false
			}
			verified, err := lease.VerifyFollowup(ctx, e2host.ObservationRef{CallRef: callRef, AttemptID: observation.AttemptRef,
				Sequence: observation.Sequence, Program: e2proxy.ProgramFollowupLogin})
			e2HTTPProofLimitReached(ctx, lease, err, e2HTTPProofStageFollowup)
			e, c := verified.Event, verified.Checkpoint
			if err != nil || e.Stage != "result" || e.Version != e2proxy.JournalVersionV3 ||
				c.Version != e2proxy.JournalVersionV3 || e.Scope != scope || c.Scope != scope ||
				e.Program != e2proxy.ProgramFollowupLogin || e.E3Audit != nil ||
				e.CallRef != callRef || e.AttemptID != observation.AttemptRef || e.Sequence != observation.Sequence ||
				e.Method != observation.Method || e.RuleRef != observation.RuleRef || e.StatusCode != observation.StatusCode ||
				e.Decision != "allowed" || !e.ForwardAttempted || !e.RequestWritten || !e.ResponseReceived ||
				!e.AuditComplete || !e.ResponseComplete || e.ResponseTruncated || e.NotSent || c.Sequence < e.Index {
				return false
			}
			*refs = append(*refs, db.FollowupAuditRef{CallRef: callRef, AttemptRef: observation.AttemptRef})
		}
		return true
	}
	return false
}

// followupReadStep은 후속 GET 하나를 E②로 보낸다. E②가 예산·시도 상한(budget_exhausted·attempt_limit)으로 보내지 않았으면
// budget을 참으로 둔다. 그래야 ④가 미송신(request_not_sent)이 아니라 예산 소진(budget_exhausted)으로 판정한다.
func followupReadStep(ctx context.Context, lease *E2HTTPRunOptions, origin, label, bindingRef, path string,
	inspect func(*http.Response, []byte), refs *[]db.FollowupAuditRef, budget *bool) followup.Step {
	if lease == nil || lease.sessionStore == nil || label == "" || bindingRef == "" {
		return followup.Step{}
	}
	session, err := lease.sessionStore.BoundSession(lease.Execution.Snapshot().Scope.RunRef, label, bindingRef)
	if err != nil || len(session) == 0 {
		return followup.Step{}
	}
	return followupSend(ctx, lease, origin, path, session, e2proxy.ProgramFollowupRead, inspect, refs, budget)
}

// followupAnonymousReadStep은 인증 없이 열림 이행점검의 세션 없는 조회다(결정안 unauthenticated-owner-data-decision §3-6). 등록
// 계정 세션을 꺼내지 않고 빈 헤더로 E② 세션 없는 후속 조회(followup_anonymous_read)로 보낸다. E②는 그 호출에 자격 헤더가 있거나
// 등록 계정으로 귀속되면 보내지 않는다.
func followupAnonymousReadStep(ctx context.Context, lease *E2HTTPRunOptions, origin, path string,
	inspect func(*http.Response, []byte), refs *[]db.FollowupAuditRef, budget *bool) followup.Step {
	return followupSend(ctx, lease, origin, path, http.Header{}, e2proxy.ProgramFollowupAnonymousRead, inspect, refs, budget)
}

func followupSend(ctx context.Context, lease *E2HTTPRunOptions, origin, path string, header http.Header, kind e2proxy.ProgramCallKind,
	inspect func(*http.Response, []byte), refs *[]db.FollowupAuditRef, budget *bool) followup.Step {
	var step followup.Step
	if lease == nil || lease.Execution == nil || !validSelectedExactPath(path) {
		return step
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+path, nil)
	if err != nil {
		return step
	}
	request.Header = header
	call, err := lease.Execution.BeginFollowupCall(ctx, kind, "followup-read")
	if err != nil {
		return step
	}
	lease.programCalls.add(call.Ref())
	receipt, sendErr := call.FollowupRead(ctx, request, inspect)
	if receipt.Reason == e2proxy.BudgetExhausted || receipt.Reason == e2proxy.AttemptLimit {
		*budget = true
	}
	closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	_, closeErr := call.Close(closeCtx)
	cancel()
	step = followup.Step{Sent: receipt.ForwardAttempted, Unknown: receipt.Reason == e2proxy.Unknown,
		ResponseComplete: receipt.ResponseComplete, Truncated: receipt.ResponseTruncated, Status: receipt.StatusCode}
	if sendErr == nil && closeErr == nil {
		step.AuditComplete = followupVerifiedReceipt(ctx, lease, receipt, kind, refs)
	}
	return step
}

func runRemediationFollowupItem(ctx context.Context, lease *E2HTTPRunOptions, origin string, p followup.Plan,
	auth remediationFollowupAuth, key []byte) db.FollowupResult {
	evidence := followup.Evidence{BudgetExhausted: auth.budget}
	refs := append(make([]db.FollowupAuditRef, 0, 10), auth.refs...)
	evidence.OwnerLogin, evidence.CrossLogin = auth.ownerLogin, auth.crossLogin
	if !auth.unknown {
		if evidence.OwnerLogin == followup.LoginOK && evidence.CrossLogin == followup.LoginOK {
			identity := func(label, binding string) (followup.Identity, string) {
				var digest string
				step := followupReadStep(ctx, lease, origin, label, binding, p.Identity.Path,
					func(resp *http.Response, body []byte) {
						digest = e2proxy.InspectFollowupIdentity(resp, body, p.Identity.SubjectIDPath, key)
					}, &refs, &evidence.BudgetExhausted)
				return followup.Identity{Step: step}, digest
			}
			var ownerSubject, crossSubject string
			evidence.OwnerIdentity, ownerSubject = identity(p.OwnerLabel, auth.ownerBinding)
			evidence.CrossIdentity, crossSubject = identity(p.CrossLabel, auth.crossBinding)
			evidence.OwnerIdentity.Matches = auth.ownerExpected != "" && auth.crossExpected != "" && auth.ownerExpected != auth.crossExpected && ownerSubject == auth.ownerExpected
			evidence.CrossIdentity.Matches = auth.ownerExpected != "" && auth.crossExpected != "" && auth.ownerExpected != auth.crossExpected && crossSubject == auth.crossExpected
			if evidence.OwnerIdentity.Matches && evidence.CrossIdentity.Matches &&
				evidence.OwnerIdentity.AuditComplete && evidence.CrossIdentity.AuditComplete {
				// label이 비면 세션 없는 조회다(인증 없이 열림 계획에서만).
				read := func(label, binding string) followup.Read {
					var normal oracle.CheckState
					var present bool
					var digest, owner string
					send := func(inspect func(*http.Response, []byte)) followup.Step {
						if label == "" {
							return followupAnonymousReadStep(ctx, lease, origin, p.Path, inspect, &refs, &evidence.BudgetExhausted)
						}
						return followupReadStep(ctx, lease, origin, label, binding, p.Path, inspect, &refs, &evidence.BudgetExhausted)
					}
					step := send(
						func(resp *http.Response, body []byte) {
							if p.ReadBased {
								normal, owner, present, digest = e2proxy.InspectFollowupObjectRead(resp, body, e2proxy.FollowupObjectSpec{
									DataPath: p.Read.DataPath, StatusPath: p.Read.StatusPath, NormalValue: p.Read.NormalValue, OwnerPath: p.Read.OwnerPath,
									OwnerOnlyFields: p.OwnerOnlyFields, ItemPath: p.Read.ItemPath, ItemIDField: p.Read.ItemIDField, ObjectID: p.ObjectID}, key)
								return
							}
							normal, present, digest = e2proxy.InspectFollowupRead(resp, body, p.Read.DataPath, p.Read.StatusPath, p.Read.NormalValue, p.MarkerField, key)
						})
					// 읽기 기반 계획: 응답의 소유자 칸이 이 실행에서 신원을 확인한 소유 계정의 값과 같은지다(A 응답이면 그 객체가 여전히
					// A 것, B 응답이면 B가 받은 것이 A의 객체). 표식 계획에서는 쓰지 않는다.
					return followup.Read{Step: step, Normal: normal, FieldPresent: present, FieldDigest: digest,
						OwnerMatches: p.ReadBased && owner != "" && owner == ownerSubject}
				}
				evidence.Owner = read(p.OwnerLabel, auth.ownerBinding)
				// 소유 계정이 원래 객체를 정상으로 읽지 못했으면(읽기 기반은 소유자 칸 확인 포함) 교차 조회를 보내지 않는다. 판정은
				// 확인 못 함이다(고쳐짐이 아니다).
				ownerRead := evidence.Owner.AuditComplete && evidence.Owner.Normal == oracle.StateYes && evidence.Owner.FieldPresent &&
					(!p.ReadBased || evidence.Owner.OwnerMatches)
				// 인증 없이 열림 계획: 세션 없는 조회를 먼저 보내고, 막혔을 때(401·403·404)만 교차 조회로 간다. 세션 없는 조회가
				// 열렸거나 모호하면 판정은 교차 조회 없이 정해지므로 보내지 않는다(조치 하나 10건 상한, 여유 없음).
				if ownerRead && p.AnonymousRead {
					anonymous := read("", "")
					evidence.Anonymous = &anonymous
					ownerRead = anonymous.AuditComplete && (anonymous.Status == 401 || anonymous.Status == 403 || anonymous.Status == 404)
				}
				if ownerRead {
					evidence.Cross = read(p.CrossLabel, auth.crossBinding)
					if evidence.Cross.AuditComplete && (evidence.Cross.Status == 401 || evidence.Cross.Status == 403 || evidence.Cross.Status == 404) {
						recheck, digest := identity(p.CrossLabel, auth.crossBinding)
						recheck.Matches = digest != "" && digest == crossSubject
						evidence.CrossRecheck = &recheck
					}
				}
			}
		}
	}
	judged := followup.Judge(p, evidence)
	if auth.unknown {
		judged.Outcome, judged.Reason = followup.Inconclusive, followup.ReasonResultUnknown
	}
	raw, _ := json.Marshal(struct {
		Policy string
		Path   string
		Input  followup.Evidence
		Output followup.Result
	}{p.PolicyDigest, p.Path, evidence, judged})
	digest := sha256.Sum256(raw)
	clear(raw)
	return db.FollowupResult{Outcome: judged.Outcome, Reason: judged.Reason, RuleVersion: judged.Version,
		EvidenceDigest: hex.EncodeToString(digest[:]), AuditRefs: refs, CompletedAt: time.Now().UTC()}
}

// followupPlanComparable은 계획이 비교할 칸을 갖췄는지다. 표식 계획은 표식 칸이 있어야 한다. 읽기 기반 계획(결정안
// docs/remediation-followup-read-based-decision.md)은 표식 칸이 없고 소유자 칸·소유자 전용 칸이 있어야 하며, 계획 경로가 그
// 종류 조회 틀과 객체 ID로 다시 만든 경로와 글자 그대로 같아야 한다(객체 ID가 질의 값인 종류·이스케이프가 필요한 ID는 받지 않는다).
//
// 세션 없는 조회(AnonymousRead)는 읽기 기반 계획에만 있다.
func followupPlanComparable(p followup.Plan) bool {
	if !p.ReadBased {
		return p.MarkerField != "" && len(p.OwnerOnlyFields) == 0 && !p.AnonymousRead
	}
	exact, raw := e3contract.ObjectPath(p.Read.PathTemplate, p.ObjectID)
	return p.MarkerField == "" && p.Read.OwnerPath != "" && p.Read.IDQuery == "" && len(p.OwnerOnlyFields) > 0 &&
		exact != "" && exact == p.Path && raw == p.Path
}
