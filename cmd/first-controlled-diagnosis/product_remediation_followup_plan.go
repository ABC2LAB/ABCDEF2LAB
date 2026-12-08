package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/followup"
	"github.com/Autumn-27/artex/internal/pathscope"
	"github.com/Autumn-27/artex/learnedlogin"
	"github.com/Autumn-27/artex/server"
)

type productFollowupPrepared struct {
	plans       []followup.Plan
	methods     map[string]learnedlogin.Method
	allowMethod func(string, string) bool
	stored      db.FollowupPlan
}

// prepareProductFollowup plans against the original protected E③ inputs and
// today's target approval. It does not issue a lease or contact the target.
func (b *urlPreparationRuntime) prepareProductFollowup(ctx context.Context, pool *sql.DB, request db.FollowupRequest) (productFollowupPrepared, string) {
	failed := func(reason string) (productFollowupPrepared, string) { return productFollowupPrepared{}, reason }
	if b == nil || b.product == nil || b.endpoint == nil || pool == nil || ctx == nil || ctx.Err() != nil ||
		request.ID <= 0 || request.SourceTask <= 0 || request.Requester != "ARTEX" ||
		(request.Latest.State != "requested" && request.Latest.State != "approved" && request.Latest.State != "running") || len(request.Items) == 0 || len(request.Items) > followup.MaxItemsPerRun {
		return failed(followup.ReasonOriginalRequestUnavailable)
	}
	ownerRequest := diagnosisprep.Request{Version: diagnosisprep.Version, RequestID: "followup-original-owner",
		Command: diagnosisprep.AuthorizeTask, Principal: "ARTEX", TaskID: strconv.FormatInt(request.SourceTask, 10)}
	auth, err := b.endpoint.Call(ctx, ownerRequest)
	if err != nil || diagnosisprep.ValidateResponse(ownerRequest, auth) != nil || auth.Authorized == nil ||
		!*auth.Authorized || auth.Job == nil || auth.Job.Scope == nil || auth.Job.TaskID != ownerRequest.TaskID {
		return failed(followup.ReasonOriginalRequestUnavailable)
	}
	l, err := b.load("ARTEX", auth.Job.Input)
	if err != nil || l == nil {
		return failed(followup.ReasonScopeChanged)
	}
	defer l.clearMaterials()
	if l.productTarget == nil || l.productRegistry == nil || l.inspection.Scope == nil {
		return failed(followup.ReasonScopeChanged)
	}
	target, _, err := b.product.targets.view("ARTEX", l.productTarget.Target.ID)
	if err != nil || target == nil || target.State != "approved" || target.ID != auth.Job.Scope.TargetRef ||
		target.Origin != auth.Job.Scope.Origin || target.Revision != l.productTarget.Target.Revision ||
		l.inspection.Scope.TargetRef != target.ID || l.inspection.Scope.Origin != target.Origin ||
		!time.Now().Before(target.ExpiresAt) {
		return failed(followup.ReasonScopeChanged)
	}
	budget, err := server.NewRemediationFollowupBudget(len(request.Items))
	if err != nil || target.Requests < int64(budget.MaxRequests) || l.inspection.Scope.Budget.Requests < int64(budget.MaxRequests) {
		return failed(followup.ReasonBudgetExhausted)
	}
	accounts, err := l.productRegistry.productFollowupCurrentAccounts(*l.productTarget)
	if err != nil {
		return failed(followup.ReasonAccountChanged)
	}
	allows := func(method, path string) bool {
		if (method != "GET" && method != "POST") || !strings.HasPrefix(path, "/") || !pathscope.Allows(path, false, "="+path) ||
			!containsString(target.Methods, method) || !containsString(l.inspection.Scope.Methods, method) ||
			(auth.Job.Input.ExcludedPaths != "" && pathscope.ExcludedAny(path, strings.Split(auth.Job.Input.ExcludedPaths, "\n"))) {
			return false
		}
		for _, p := range target.PathPrefixes {
			if pathscope.Allows(path, false, p) {
				for _, approved := range l.inspection.Scope.PathPrefixes {
					if pathscope.Allows(path, false, approved) {
						return true
					}
				}
			}
		}
		return false
	}
	plans := make([]followup.Plan, 0, len(request.Items))
	for _, item := range request.Items {
		verdictTask, verdictID, verdictJob, ok := productFollowupVerdictRef(ctx, pool, request.SourceTask, auth.Job.ID, item.EntryID)
		if !ok {
			return failed(followup.ReasonOriginalRequestUnavailable)
		}
		record, err := db.GetDiagnosticRemediationRecord(ctx, pool, request.SourceTask, item.EntryID)
		if err != nil || record == nil || record.Stale || record.ID != item.RecordID || record.Bundle.InputDigest != item.OriginalDigest {
			return failed(followup.ReasonOriginalRequestUnavailable)
		}
		verified, err := server.ReadFollowupProductVerdict(ctx, pool, verdictTask, verdictID, verdictJob)
		if err != nil {
			return failed(followup.ReasonOriginalRequestUnavailable)
		}
		source, reason := productFollowupSource(ctx, b.config.RunsDir, productFollowupVerdict{
			TaskID: verdictTask, ResourceType: verified.ResourceType, Value: verified.Value,
			Binding: verified.Binding, RecordIntact: true}, productFollowupRunAccounts(b.config.RunsDir),
			productFollowupRunReadBased(b.config.RunsDir, productFollowupReviewDirection(pool)))
		if reason != "" {
			return failed(reason)
		}
		plan, reason := followup.Prepare(source, followup.Current{Accounts: accounts, Allows: allows})
		if reason != "" {
			return failed(reason)
		}
		plans = append(plans, plan)
	}
	methods := make(map[string]learnedlogin.Method)
	methodDigests := make(map[string]string)
	for _, plan := range plans {
		for _, label := range []string{plan.OwnerLabel, plan.CrossLabel} {
			if _, already := methods[label]; already {
				continue
			}
			learned, reason, err := l.productRegistry.verifiedFollowupLoginMethod(target.ID, label, target.Revision, accounts[label])
			if err != nil || reason != "" || learned.Method.Validate() != "" {
				if reason == "" {
					reason = followup.ReasonLoginMethodUnverified
				}
				return failed(reason)
			}
			method := learned.Method
			if !allows("POST", method.Path) || method.NeedsPrep() && !allows("GET", method.PrepPath()) {
				return failed(followup.ReasonScopeChanged)
			}
			methods[label] = method
			methodDigests[label] = method.Digest()
		}
	}
	now := time.Now().UTC()
	expires := now.Add(10 * time.Minute)
	if target.ExpiresAt.Before(expires) {
		expires = target.ExpiresAt
	}
	if l.inspection.Scope.ExpiresAt.Before(expires) {
		expires = l.inspection.Scope.ExpiresAt
	}
	if !expires.After(now) {
		return failed(followup.ReasonScopeChanged)
	}
	scopeDigest := digestProductFollowupInput(struct {
		Target diagnosisprep.ProductTarget
		Scope  diagnosisprep.Scope
		Input  diagnosisprep.Input
	}{*target, *l.inspection.Scope, auth.Job.Input})
	planDigest := productFollowupPlanDigest(request.ID, request.SourceTask, request.Items, plans, methodDigests, scopeDigest)
	if planDigest == "" || scopeDigest == "" {
		return failed(followup.ReasonOriginalRequestUnavailable)
	}
	return productFollowupPrepared{plans: plans, methods: methods, allowMethod: allows, stored: db.FollowupPlan{Digest: planDigest, ScopeDigest: scopeDigest,
		MaxRequests: budget.MaxRequests, RequestTimeoutMS: 10000, ExpiresAt: expires}}, ""
}

// productFollowupPlanDigest는 운영자 승인에 묶는 계획 digest다. 칸 이름·순서·followup.Plan의 직렬화가 그대로 들어가므로, 이
// 모양이 바뀌면 이미 승인 대기 중인 계획과 같은 입력에서 다른 값이 나온다. 표식 확정 계획의 값은 시험
// (TestProductFollowupPlanDigestUnchangedForMarkerPlan)이 고정한다.
func productFollowupPlanDigest(requestID, source int64, items []db.FollowupSelection, plans []followup.Plan, methods map[string]string, scope string) string {
	return digestProductFollowupInput(struct {
		RequestID int64
		Source    int64
		Items     []db.FollowupSelection
		Plans     []followup.Plan
		Methods   map[string]string
		Scope     string
	}{requestID, source, items, plans, methods, scope})
}

func digestProductFollowupInput(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

// planRemediationFollowup is invoked only over the private ProductControl IPC.
// A repeated call returns the stored plan; it never changes the approval scope
// and never sends HTTP to the target.
func (b *urlPreparationRuntime) planRemediationFollowup(ctx context.Context, idText string) (string, error) {
	id, err := strconv.ParseInt(idText, 10, 64)
	if b == nil || ctx == nil || err != nil || id <= 0 || strconv.FormatInt(id, 10) != idText {
		return "", errPreparation
	}
	pool, err := b.candidateDatabase(ctx)
	if err != nil {
		return "", errPreparation
	}
	defer pool.Close()
	store := &db.DB{DB: pool}
	request, err := store.RemediationFollowupRequestByID(ctx, id)
	if err != nil || request.Requester != "ARTEX" {
		return "", errPreparation
	}
	if request.Latest.State == "awaiting_approval" && request.Plan != nil && time.Now().Before(request.Plan.ExpiresAt) {
		return "planned", nil
	}
	if request.Latest.State != "requested" {
		return "", errPreparation
	}
	prepared, reason := b.prepareProductFollowup(ctx, pool, request)
	if reason != "" {
		return reason, nil
	}
	if err := store.PlanRemediationFollowup(ctx, id, prepared.stored); err != nil {
		return "", errPreparation
	}
	return "planned", nil
}

// productFollowupVerdictRef는 이행점검 항목이 가리키는 제품 확정 판정의 위치(판정 task·판정 ID·그 회차 job)다. 원래 회차 판정
// (product-verdict-N)은 원래 task·원래 job이다. 사용자가 고른 후속 검토가 확정해 원본 후보 항목에 투영된 판정(candidate-N)은 실행
// 결속이 가리키는 후속 검토 task·후속 job이다(작업 16, DB 함수 remediation_followup_access_review_verdict와 같은 규칙). 원래
// 회차의 승인·범위·제외 경로 검사는 호출자가 원래 job으로 그대로 한다. 그 밖의 모양이거나 이을 수 없으면 ok=false다.
func productFollowupVerdictRef(ctx context.Context, pool *sql.DB, sourceTask int64, sourceJob, entry string) (task, verdict int64, job string, ok bool) {
	if id, product := strings.CutPrefix(entry, "product-verdict-"); product {
		n, err := strconv.ParseInt(id, 10, 64)
		if err != nil || n <= 0 || strconv.FormatInt(n, 10) != id {
			return 0, 0, "", false
		}
		return sourceTask, n, sourceJob, true
	}
	candidate, found := server.FollowupCandidateEntryID(entry)
	if !found {
		return 0, 0, "", false
	}
	review, err := server.ResolveFollowupAccessReviewVerdict(ctx, pool, sourceTask, candidate)
	if err != nil {
		return 0, 0, "", false
	}
	return review.ReviewTask, review.VerdictID, review.JobID, true
}
