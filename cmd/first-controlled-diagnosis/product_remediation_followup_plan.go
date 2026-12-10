package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"log"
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
	// methodFrom은 형제 검증 방법을 빌린 계정의 출처 계정 라벨이다(진단 로그 표시용, 계획 해시에는 방법 해시만 들어간다).
	methodFrom map[string]string
}

type productFollowupMethodSelection struct {
	methods    map[string]learnedlogin.Method
	digests    map[string]string
	methodFrom map[string]string
}

// 계획 단계 거절 단계(서버 로그용). 같은 사유를 내는 검사가 여럿이라 어느 검사에서 거절했는지 이 이름으로 가른다. 원본 읽기·
// followup.PrepareDetail 단계 이름은 각자 정한다. API·결과 이력에는 사유만 나간다.
const (
	productFollowupStepRequestShape           = "request_shape_invalid"
	productFollowupStepSourceTaskUnauthorized = "source_task_unauthorized"
	productFollowupStepJobInput               = "job_input_unloadable"
	productFollowupStepScopeMaterial          = "scope_material_missing"
	productFollowupStepTargetChanged          = "target_changed"
	productFollowupStepBudgetShort            = "budget_short"
	productFollowupStepCurrentAccounts        = "current_accounts_unreadable"
	productFollowupStepVerdictRef             = "verdict_ref_unresolved"
	productFollowupStepRemediationRecord      = "remediation_record_mismatch"
	productFollowupStepProductVerdict         = "product_verdict_unverified"
	productFollowupStepLoginMethod            = "login_method_unverified"
	productFollowupStepLoginPath              = "login_path_out_of_scope"
	productFollowupStepPlanWindow             = "plan_window_closed"
	productFollowupStepPlanDigest             = "plan_digest_failed"
)

// prepareProductFollowup plans against the original protected E③ inputs and
// today's target approval. It does not issue a lease or contact the target.
// 거절하면 사유와 거절한 검사 이름을 서버 로그에 남긴다(같은 사유라도 검사가 여럿이라, 로그가 없으면 실제 설치에서 원인을 못
// 가른다 — 12/8 VAmPI 이행점검 계획 거절).
func (b *urlPreparationRuntime) prepareProductFollowup(ctx context.Context, pool *sql.DB, request db.FollowupRequest) (productFollowupPrepared, string) {
	failed := func(reason, step string) (productFollowupPrepared, string) {
		log.Printf("[이행점검] 요청 %d 계획 거절: 사유 %s, 검사 %s", request.ID, reason, step)
		return productFollowupPrepared{}, reason
	}
	if b == nil || b.product == nil || b.endpoint == nil || pool == nil || ctx == nil || ctx.Err() != nil ||
		request.ID <= 0 || request.SourceTask <= 0 || request.Requester != "ARTEX" ||
		(request.Latest.State != "requested" && request.Latest.State != "approved" && request.Latest.State != "running") || len(request.Items) == 0 || len(request.Items) > followup.MaxItemsPerRun {
		return failed(followup.ReasonOriginalRequestUnavailable, productFollowupStepRequestShape)
	}
	ownerRequest := diagnosisprep.Request{Version: diagnosisprep.Version, RequestID: "followup-original-owner",
		Command: diagnosisprep.AuthorizeTask, Principal: "ARTEX", TaskID: strconv.FormatInt(request.SourceTask, 10)}
	auth, err := b.endpoint.Call(ctx, ownerRequest)
	if err != nil || diagnosisprep.ValidateResponse(ownerRequest, auth) != nil || auth.Authorized == nil ||
		!*auth.Authorized || auth.Job == nil || auth.Job.Scope == nil || auth.Job.TaskID != ownerRequest.TaskID {
		return failed(followup.ReasonOriginalRequestUnavailable, productFollowupStepSourceTaskUnauthorized)
	}
	// 이행점검은 모델 없는 프로그램 실행이라 검증 전용 계정까지 결속한다(multi-account-authorization §2-2).
	l, err := b.loadProgram("ARTEX", auth.Job.Input)
	if err != nil || l == nil {
		return failed(followup.ReasonScopeChanged, productFollowupStepJobInput)
	}
	defer l.clearMaterials()
	if l.productTarget == nil || l.productRegistry == nil || l.inspection.Scope == nil {
		return failed(followup.ReasonScopeChanged, productFollowupStepScopeMaterial)
	}
	target, _, err := b.product.targets.view("ARTEX", l.productTarget.Target.ID)
	if err != nil || target == nil || target.State != "approved" || target.ID != auth.Job.Scope.TargetRef ||
		target.Origin != auth.Job.Scope.Origin || target.Revision != l.productTarget.Target.Revision ||
		l.inspection.Scope.TargetRef != target.ID || l.inspection.Scope.Origin != target.Origin ||
		!time.Now().Before(target.ExpiresAt) {
		return failed(followup.ReasonScopeChanged, productFollowupStepTargetChanged)
	}
	budget, err := server.NewRemediationFollowupBudget(len(request.Items))
	if err != nil || target.Requests < int64(budget.MaxRequests) || l.inspection.Scope.Budget.Requests < int64(budget.MaxRequests) {
		return failed(followup.ReasonBudgetExhausted, productFollowupStepBudgetShort)
	}
	accounts, err := l.productRegistry.productFollowupCurrentAccounts(*l.productTarget)
	if err != nil {
		return failed(followup.ReasonAccountChanged, productFollowupStepCurrentAccounts)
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
			return failed(followup.ReasonOriginalRequestUnavailable, productFollowupStepVerdictRef)
		}
		record, err := db.GetDiagnosticRemediationRecord(ctx, pool, request.SourceTask, item.EntryID)
		if err != nil || record == nil || record.Stale || record.ID != item.RecordID || record.Bundle.InputDigest != item.OriginalDigest {
			return failed(followup.ReasonOriginalRequestUnavailable, productFollowupStepRemediationRecord)
		}
		verified, err := server.ReadFollowupProductVerdict(ctx, pool, verdictTask, verdictID, verdictJob)
		if err != nil {
			return failed(followup.ReasonOriginalRequestUnavailable, productFollowupStepProductVerdict)
		}
		source, reason, step := productFollowupPlanSource(ctx, b.config.RunsDir, productFollowupVerdict{
			TaskID: verdictTask, ResourceType: verified.ResourceType, Value: verified.Value,
			Binding: verified.Binding, RecordIntact: true}, productFollowupReviewDirection(pool))
		if reason != "" {
			return failed(reason, step)
		}
		plan, reason, step := followup.PrepareDetail(source, followup.Current{Accounts: accounts, Allows: allows})
		if reason != "" {
			return failed(reason, step)
		}
		plans = append(plans, plan)
	}
	selected, reason, step := prepareProductFollowupMethods(l.productRegistry, target.ID, target.Revision, accounts, plans, allows)
	if reason != "" {
		return failed(reason, step)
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
		return failed(followup.ReasonScopeChanged, productFollowupStepPlanWindow)
	}
	scopeDigest := digestProductFollowupInput(struct {
		Target diagnosisprep.ProductTarget
		Scope  diagnosisprep.Scope
		Input  diagnosisprep.Input
	}{*target, *l.inspection.Scope, auth.Job.Input})
	planDigest := productFollowupPlanDigest(request.ID, request.SourceTask, request.Items, plans, selected.digests, scopeDigest)
	if planDigest == "" || scopeDigest == "" {
		return failed(followup.ReasonOriginalRequestUnavailable, productFollowupStepPlanDigest)
	}
	return productFollowupPrepared{plans: plans, methods: selected.methods, methodFrom: selected.methodFrom, allowMethod: allows, stored: db.FollowupPlan{Digest: planDigest, ScopeDigest: scopeDigest,
		MaxRequests: budget.MaxRequests, RequestTimeoutMS: 10000, ExpiresAt: expires}}, ""
}

// prepareProductFollowupMethods는 이행점검 계획에 쓸 계정별 로그인 방법과 빌린 출처를 함께 고른다. 출처는 계획 해시에
// 넣지 않지만 실행의 진단 로그로 전달하므로 방법을 고르는 자리에서 잃으면 안 된다.
func prepareProductFollowupMethods(registry *productTargetRegistry, targetID string, revision uint64, accounts map[string]string,
	plans []followup.Plan, allows func(string, string) bool) (productFollowupMethodSelection, string, string) {
	selected := productFollowupMethodSelection{methods: make(map[string]learnedlogin.Method), digests: make(map[string]string),
		methodFrom: make(map[string]string)}
	for _, plan := range plans {
		for _, label := range []string{plan.OwnerLabel, plan.CrossLabel} {
			if _, already := selected.methods[label]; already {
				continue
			}
			learned, from, reason, err := registry.followupLoginMethod(targetID, label, revision, accounts[label])
			if err != nil || reason != "" || learned.Method.Validate() != "" {
				if reason == "" {
					reason = followup.ReasonLoginMethodUnverified
				}
				return productFollowupMethodSelection{}, reason, productFollowupStepLoginMethod
			}
			method := learned.Method
			if !allows("POST", method.Path) || method.NeedsPrep() && !allows("GET", method.PrepPath()) {
				return productFollowupMethodSelection{}, followup.ReasonScopeChanged, productFollowupStepLoginPath
			}
			selected.methods[label] = method
			selected.digests[label] = method.Digest()
			if from != "" {
				selected.methodFrom[label] = from
			}
		}
	}
	return selected, "", ""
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
