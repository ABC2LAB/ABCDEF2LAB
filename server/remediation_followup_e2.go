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
	"github.com/Autumn-27/artex/followup"
	"github.com/Autumn-27/artex/learnedlogin"
	"github.com/Autumn-27/artex/oracle"
)

var ErrRemediationFollowupExecution = errors.New("remediation followup E2 execution unavailable")

// RunRemediationFollowup uses one already admitted, fresh E② task. The caller
// must have rechecked the exact approved plan and the current target and must
// close/seal the runtime before storing these results.
func (r *FirstDiagnosisHTTPRuntime) RunRemediationFollowup(ctx context.Context, intentID int64, origin string,
	plans []followup.Plan, methods map[string]learnedlogin.Method) ([]db.FollowupResult, error) {
	if r == nil || r.server == nil || r.server.m == nil || r.host == nil || r.closing.Load() || r.closed.Load() ||
		intentID <= 0 || len(plans) < 1 || len(plans) > followup.MaxItemsPerRun || !candidateVerificationOrigin.MatchString(origin) || r.host.CheckRoot(ctx) != nil {
		return nil, ErrRemediationFollowupExecution
	}
	task := r.server.m.ResolveTask(strconv.FormatInt(r.TaskID(), 10))
	if task == nil || task.Store == nil {
		return nil, ErrRemediationFollowupExecution
	}
	intent, err := task.Store.GetNode(intentID)
	if err != nil || intent == nil || intent.Kind != db.KindIntent {
		return nil, ErrRemediationFollowupExecution
	}
	return r.host.runtime.runRemediationFollowup(ctx, task, intent, origin, plans, methods)
}

func (r *E2HTTPRuntime) runRemediationFollowup(ctx context.Context, task *Task, intent *db.Node, origin string,
	plans []followup.Plan, methods map[string]learnedlogin.Method) (out []db.FollowupResult, resultErr error) {
	if r == nil || ctx == nil || task == nil || intent == nil || len(plans) < 1 || len(plans) > followup.MaxItemsPerRun ||
		!candidateVerificationOrigin.MatchString(origin) {
		return nil, ErrRemediationFollowupExecution
	}
	for _, p := range plans {
		if p.OwnerLabel == "" || p.CrossLabel == "" || p.OwnerLabel == p.CrossLabel || p.MaxRequests != followup.MaxRequestsPerItem ||
			!validSelectedExactPath(p.Path) || !validSelectedExactPath(p.Identity.Path) || p.Read.PathTemplate == "" || p.MarkerField == "" {
			return nil, ErrRemediationFollowupExecution
		}
		if p.OwnerLabel != plans[0].OwnerLabel || p.CrossLabel != plans[0].CrossLabel ||
			p.OwnerRevision != plans[0].OwnerRevision || p.CrossRevision != plans[0].CrossRevision {
			return nil, ErrRemediationFollowupExecution
		}
	}
	bound, finish, err := r.PrepareWork(ctx, task, intent)
	if err != nil || finish == nil {
		return nil, ErrRemediationFollowupExecution
	}
	defer func() {
		if finish() != nil {
			resultErr = ErrRemediationFollowupExecution
			out = nil
		}
	}()
	t, err := r.taskFor(task)
	if err != nil {
		return nil, ErrRemediationFollowupExecution
	}
	t.mu.Lock()
	lease := t.lease
	usable := t.validLease && lease != nil && lease.Execution != nil && lease.sessionStore != nil &&
		lease.VerifyFollowup != nil && lease.programCalls != nil
	t.mu.Unlock()
	if !usable || !strings.HasPrefix(lease.Execution.Snapshot().Scope.CaseRef, "followup-") ||
		lease.Execution.Snapshot().Scope.RunRef != r.options.Expected.RunRef {
		return nil, ErrRemediationFollowupExecution
	}
	key := make([]byte, sha256.Size)
	if _, err := rand.Read(key); err != nil {
		return nil, ErrRemediationFollowupExecution
	}
	defer clear(key)
	// The E② refresh counter is per execution. Log in each registered account
	// once, then verify identity separately for every selected object. Repeating
	// LearnedRelogin per item hits the cooldown and may resend an unknown POST.
	auth := prepareRemediationFollowupAuth(bound, lease, plans[0], methods, key)
	out = make([]db.FollowupResult, 0, len(plans))
	for i, p := range plans {
		if bound.Err() != nil || ctx.Err() != nil {
			return nil, ErrRemediationFollowupExecution
		}
		result := runRemediationFollowupItem(bound, lease, origin, p, auth, key)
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

func prepareRemediationFollowupAuth(ctx context.Context, lease *E2HTTPRunOptions, p followup.Plan,
	methods map[string]learnedlogin.Method, key []byte) remediationFollowupAuth {
	auth := remediationFollowupAuth{refs: make([]db.FollowupAuditRef, 0, 4)}
	ownerMethod, ownerOK := methods[p.OwnerLabel]
	crossMethod, crossOK := methods[p.CrossLabel]
	if !ownerOK || !crossOK || ownerMethod.Validate() != "" || crossMethod.Validate() != "" {
		auth.ownerLogin, auth.crossLogin = followup.LoginMethodUnverified, followup.LoginMethodUnverified
		return auth
	}
	login := func(label string, method learnedlogin.Method) (followup.Login, string, string, bool) {
		result := lease.sessionStore.LearnedRelogin(ctx, E2HTTPLearnedLoginRequest{Label: label, Method: method, MaxFailures: 3})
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
	var step followup.Step
	if lease == nil || lease.sessionStore == nil || !validSelectedExactPath(path) {
		return step
	}
	session, err := lease.sessionStore.BoundSession(lease.Execution.Snapshot().Scope.RunRef, label, bindingRef)
	if err != nil {
		return step
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+path, nil)
	if err != nil {
		return step
	}
	request.Header = session
	call, err := lease.Execution.BeginFollowupCall(ctx, e2proxy.ProgramFollowupRead, "followup-read")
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
		step.AuditComplete = followupVerifiedReceipt(ctx, lease, receipt, e2proxy.ProgramFollowupRead, refs)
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
				read := func(label, binding string) followup.Read {
					var normal oracle.CheckState
					var present bool
					var digest string
					step := followupReadStep(ctx, lease, origin, label, binding, p.Path,
						func(resp *http.Response, body []byte) {
							normal, present, digest = e2proxy.InspectFollowupRead(resp, body, p.Read.DataPath, p.Read.StatusPath, p.Read.NormalValue, p.MarkerField, key)
						}, &refs, &evidence.BudgetExhausted)
					return followup.Read{Step: step, Normal: normal, FieldPresent: present, FieldDigest: digest}
				}
				evidence.Owner = read(p.OwnerLabel, auth.ownerBinding)
				if evidence.Owner.AuditComplete && evidence.Owner.Normal == oracle.StateYes && evidence.Owner.FieldPresent {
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
