package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/claimverify"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisapi"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/report"
)

const (
	// CandidateSessionEnableEnv는 범용 검증 세션(llm/v2)을 켜는 설치 설정이다. 기본은 꺼짐이고 켜는 시점은 팀이 정한다.
	CandidateSessionEnableEnv = "JINDO_SELECTED_VERIFY_SESSION"
	candidateSessionMethod    = "llm/v2"
	// candidateSessionBodyBytes는 계획·결정·재검토·취소 요청 본문 상한이다(digest 몇 개).
	candidateSessionBodyBytes = 1024
	// candidateSessionAnswerBodyBytes는 운영자 답 요청 본문 상한이다(답 4096바이트와 JSON 이스케이프 여유).
	candidateSessionAnswerBodyBytes = 32 << 10
	candidateSessionAnswerBytes     = 4096
	candidateSessionRequestTimeout  = 15 * time.Second
)

// candidateSessionLookupEnv는 시험이 바꿀 수 있는 설정 읽기다.
var candidateSessionLookupEnv = os.LookupEnv

// ErrCandidateSessionConfig는 켜기 설정 값이 정해진 값이 아니라는 뜻이다(조용히 끄거나 켜지 않음).
var ErrCandidateSessionConfig = errors.New("candidate session configuration invalid")

// candidateSessionEnabled는 켜기 설정이다. "1"·"true"면 켜고, 없거나 ""·"0"·"false"면 끈다. 그 밖 값은 설정 오류다.
func candidateSessionEnabled() (bool, error) {
	v, _ := candidateSessionLookupEnv(CandidateSessionEnableEnv)
	switch strings.TrimSpace(v) {
	case "1", "true":
		return true, nil
	case "", "0", "false":
		return false, nil
	}
	return false, ErrCandidateSessionConfig
}

// refuseDisabledCandidateSession은 세션이 꺼져 있으면 새 진행(요청·계획·승인·재검토)을 거부하고 참을 돌려준다. 취소·거절·답·
// 조회는 막지 않는다(켜기 설정을 끈 뒤에도 진행 중 세션을 멈출 수 있어야 함).
func refuseDisabledCandidateSession(w http.ResponseWriter) bool {
	on, err := candidateSessionEnabled()
	if err != nil {
		candidateVerificationError(w, 503, "candidate_session_config_invalid")
		return true
	}
	if !on {
		candidateVerificationError(w, 409, "candidate_session_disabled")
		return true
	}
	return false
}

// candidateSessionDispatch는 요청 방법이 llm/v2인 검증의 계획·결정·답·취소와 재검토(v2 전용)를 v2 처리로 보낸다. 다른 방법이거나
// 경로·인증이 맞지 않으면 거짓을 돌려 기존 처리(llm/v1 등)가 그대로 답하게 한다(기존 경로·응답 불변).
func candidateSessionDispatch(w http.ResponseWriter, r *http.Request, pool *sql.DB, authenticate diagnosisapi.Authenticate, endpoint diagnosisprep.Endpoint) bool {
	// 경로 조각은 글자 그대로 둔다(제품 경로 대조 표 시험이 이 파일의 조각을 읽는다).
	var action string
	switch {
	case strings.HasSuffix(r.URL.Path, "/reassess"):
		action = "reassess"
	case strings.HasSuffix(r.URL.Path, "/plan"):
		action = "plan"
	case strings.HasSuffix(r.URL.Path, "/decision"):
		action = "decision"
	case strings.HasSuffix(r.URL.Path, "/answers"):
		action = "answers"
	case strings.HasSuffix(r.URL.Path, "/cancel"):
		action = "cancel"
	default:
		return false
	}
	if action == "reassess" {
		candidateSessionHTTP(w, r, pool, authenticate, endpoint, action)
		return true
	}
	route, id, ok := parseCandidateDecisionRouteAt(r, action)
	if !ok || pool == nil {
		return false
	}
	if owner, err := authenticate(r); err != nil || owner == "" {
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), candidateSessionRequestTimeout)
	defer cancel()
	var method string
	if pool.QueryRowContext(ctx, `SELECT method FROM diagnostic_candidate_verification_requests WHERE id=$1 AND task_id=$2 AND candidate_id=$3`,
		id, route.task, route.candidate).Scan(&method) != nil || method != candidateSessionMethod {
		return false
	}
	candidateSessionHTTP(w, r, pool, authenticate, endpoint, action)
	return true
}

type candidateSessionInput struct {
	ReviewDigest  string `json:"review_digest,omitempty"`
	PlanDigest    string `json:"plan_digest,omitempty"`
	Decision      string `json:"decision,omitempty"`
	QuestionIndex int    `json:"question_index,omitempty"`
	Answer        string `json:"answer,omitempty"`
}

func (in candidateSessionInput) valid(action string) bool {
	digest := candidateVerificationDigest.MatchString
	switch action {
	case "plan", "reassess":
		return digest(in.ReviewDigest) && in.PlanDigest == "" && in.Decision == "" && in.QuestionIndex == 0 && in.Answer == ""
	case "decision":
		return digest(in.PlanDigest) && (in.Decision == "approved" || in.Decision == "rejected") && in.ReviewDigest == "" &&
			in.QuestionIndex == 0 && in.Answer == ""
	case "answers":
		// 운영자 답은 그대로 모델 입력·기록에 간다(절대규칙 2, 2026-11-26 DLP 폐기). 형식만 본다.
		return digest(in.ReviewDigest) && in.QuestionIndex >= 1 && in.QuestionIndex <= claimverify.MaxQuestions &&
			utf8.ValidString(in.Answer) && strings.TrimSpace(in.Answer) != "" && len(in.Answer) <= candidateSessionAnswerBytes &&
			!strings.ContainsRune(in.Answer, 0) && in.PlanDigest == "" && in.Decision == ""
	case "cancel":
		return (in.PlanDigest == "" || digest(in.PlanDigest)) && in.ReviewDigest == "" && in.Decision == "" && in.QuestionIndex == 0 && in.Answer == ""
	}
	return false
}

// candidateSessionRequest는 잠근 세션 하나다. 작업 행과 요청 행을 잠근 트랜잭션 안에서 저장 기록으로 다시 만든 세션을 든다.
type candidateSessionRequest struct {
	route     candidateVerificationRoute
	id        int64
	owner     string
	ownerReq  diagnosisprep.Request
	job       diagnosisprep.Job
	tx        *sql.Tx
	candidate db.DiagnosticCandidate
	// evidenceDigest는 요청 행에 묶인 원본 근거 digest다(실행 역할 작업의 결속 키).
	evidenceDigest string
	// latest는 잠근 요청의 최신 사건이다. view는 취소에서는 만들지 않는다(빈 값).
	latest candidateSessionEvent
	view   CandidateSessionView
}

// candidateSessionHTTP는 llm/v2 세션의 관리 API다. 어느 처리도 대상·모델 송신을 직접 하지 않는다: 계획은 저장만, 승인은 결정
// 기록과 실행 예약만, 재검토는 모델 단계 예약만, 답은 진술 기록만이다. 실제 송신 여부는 실행 역할의 E②·감독이 다시 정한다.
func candidateSessionHTTP(w http.ResponseWriter, r *http.Request, pool *sql.DB, authenticate diagnosisapi.Authenticate, endpoint diagnosisprep.Endpoint, action string) {
	route, id, ok := parseCandidateDecisionRouteAt(r, action)
	if !ok {
		candidateVerificationError(w, 400, "invalid_verification_request")
		return
	}
	owner, err := authenticate(r)
	if err != nil || owner == "" {
		candidateVerificationError(w, 401, "authentication_required")
		return
	}
	if pool == nil || endpoint == nil {
		candidateVerificationError(w, 503, "verification_storage_unavailable")
		return
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		candidateVerificationError(w, 400, "invalid_verification_request")
		return
	}
	limit := int64(candidateSessionBodyBytes)
	if action == "answers" {
		limit = candidateSessionAnswerBodyBytes
	}
	var in candidateSessionInput
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil || strictJSON(raw, &in) != nil || !in.valid(action) {
		candidateVerificationError(w, 400, "invalid_verification_request")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), candidateSessionRequestTimeout)
	defer cancel()
	s, ok := openCandidateSession(ctx, w, pool, endpoint, owner, route, id, action != "cancel")
	if !ok {
		return
	}
	defer s.tx.Rollback()
	switch action {
	case "plan":
		s.plan(ctx, w, r, authenticate, endpoint, in)
	case "decision":
		s.decide(ctx, w, r, authenticate, endpoint, in)
	case "answers":
		s.answer(ctx, w, r, authenticate, endpoint, in)
	case "reassess":
		s.reassess(ctx, w, r, authenticate, endpoint, in)
	case "cancel":
		s.cancel(ctx, w, r, authenticate, endpoint, in)
	}
}

// openCandidateSession은 소유자 권한을 확인하고 작업 행·요청 행을 잠근 뒤 저장 기록에서 세션을 다시 만든다. 실패면 응답을 쓰고
// 거짓이다(트랜잭션은 닫힌다). withView가 거짓이면(취소) 후보 경계 검사와 세션 재구성을 건너뛴다: 후보가 뒤에 E③에 묶이거나
// 근거가 바뀌어도 진행 중 세션은 멈출 수 있어야 한다. 취소는 송신·모델 호출을 열지 않는다.
func openCandidateSession(ctx context.Context, w http.ResponseWriter, pool *sql.DB, endpoint diagnosisprep.Endpoint, owner string,
	route candidateVerificationRoute, id int64, withView bool) (*candidateSessionRequest, bool) {
	ownerReq := diagnosisprep.Request{Version: diagnosisprep.Version, RequestID: "candidate-session-owner", Command: diagnosisprep.AuthorizeTask,
		Principal: owner, TaskID: strconv.FormatInt(route.task, 10)}
	ownerResp, err := endpoint.Call(ctx, ownerReq)
	if err != nil || diagnosisprep.ValidateResponse(ownerReq, ownerResp) != nil {
		candidateVerificationError(w, 503, "verification_owner_unavailable")
		return nil, false
	}
	if ownerResp.Authorized == nil || !*ownerResp.Authorized || ownerResp.Job == nil || ownerResp.Job.Scope == nil || ownerResp.Job.TaskID != ownerReq.TaskID {
		candidateVerificationError(w, 403, "verification_scope_denied")
		return nil, false
	}
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		candidateVerificationError(w, 503, "verification_storage_unavailable")
		return nil, false
	}
	fail := func(status int, code string) (*candidateSessionRequest, bool) {
		_ = tx.Rollback()
		candidateVerificationError(w, status, code)
		return nil, false
	}
	var exploration int64
	err = tx.QueryRowContext(ctx, `SELECT exploration_id FROM tasks WHERE id=$1 AND deleted_at IS NULL FOR UPDATE`, route.task).Scan(&exploration)
	if errors.Is(err, sql.ErrNoRows) {
		return fail(404, "task_not_found")
	}
	if err != nil || exploration <= 0 {
		return fail(503, "verification_storage_unavailable")
	}
	candidate, found, err := db.ReadDiagnosticCandidateWithFence(ctx, tx, exploration, route.task, route.candidate)
	if err != nil {
		return fail(503, "candidate_integrity_failed")
	}
	if !found {
		return fail(404, "candidate_not_found")
	}
	var requester, digest, runRef string
	var version int64
	err = tx.QueryRowContext(ctx, `SELECT requester,original_evidence_digest,original_evidence_version,original_run_ref
FROM diagnostic_candidate_verification_requests WHERE id=$1 AND task_id=$2 AND candidate_id=$3 AND method=$4 FOR UPDATE`,
		id, route.task, route.candidate, candidateSessionMethod).Scan(&requester, &digest, &version, &runRef)
	if errors.Is(err, sql.ErrNoRows) {
		return fail(404, "verification_not_found")
	}
	if err != nil || requester != owner || !candidateVerificationDigest.MatchString(digest) {
		return fail(403, "verification_scope_denied")
	}
	latest, _, err := lockCandidateSessionLatest(ctx, tx, id)
	if err != nil {
		return fail(503, "candidate_session_integrity_failed")
	}
	s := &candidateSessionRequest{route: route, id: id, owner: owner, ownerReq: ownerReq, job: *ownerResp.Job, tx: tx, candidate: candidate,
		evidenceDigest: digest, latest: latest}
	if !withView {
		return s, true
	}
	run, err := readDiagnosticRun(ctx, tx, route.task)
	if err != nil || run == nil || run.State != report.DiagnosticRunCompleted || run.VerificationVersion != diagnosisVerificationSelected ||
		run.RunRef != candidate.RunRef {
		return fail(409, "diagnosis_not_completed")
	}
	linkedE3, linkErr := candidateClaimedByE3(ctx, tx, route.task, candidate.ID)
	if linkErr != nil {
		return fail(503, "verification_scope_unavailable")
	}
	// 접근통제 후보는 E③ 판정기만 판정한다(llm/v1과 같은 경계). 세션 요청이 생긴 뒤 후보가 E③에 묶여도 여기서 멈춘다.
	if ownershipIDORCandidate(candidate) || linkedE3 {
		return fail(409, "idor_requires_e3")
	}
	if CandidateAccessPolicyKind(candidate) != "" {
		return fail(409, "access_control_requires_e3")
	}
	if digest != candidate.EvidenceDigest || version != candidate.EvidenceVersion || runRef != candidate.RunRef {
		return fail(409, "candidate_evidence_changed")
	}
	original, err := readCandidateSessionOriginalTx(ctx, tx, id)
	if err != nil {
		return fail(503, "verification_evidence_invalid")
	}
	view, err := readCandidateSessionTx(ctx, tx, id, original)
	if err != nil || len(view.Events) == 0 || view.Latest().ID != latest.ID {
		return fail(503, "candidate_session_integrity_failed")
	}
	s.view = view
	return s, true
}

// finish는 커밋 직전에 같은 사용자·작업 권한을 다시 확인한다(긴 요청 동안 권한이 바뀌었으면 쓰지 않음).
func (s *candidateSessionRequest) finish(ctx context.Context, w http.ResponseWriter, r *http.Request, authenticate diagnosisapi.Authenticate, endpoint diagnosisprep.Endpoint) bool {
	if current, err := authenticate(r); err != nil || current != s.owner {
		candidateVerificationError(w, 401, "authentication_required")
		return false
	}
	recheck, err := endpoint.Call(ctx, s.ownerReq)
	if err != nil || diagnosisprep.ValidateResponse(s.ownerReq, recheck) != nil || recheck.Authorized == nil || !*recheck.Authorized ||
		recheck.Job == nil || recheck.Job.TaskID != s.ownerReq.TaskID {
		candidateVerificationError(w, 403, "verification_scope_denied")
		return false
	}
	if s.tx.Commit() != nil {
		candidateVerificationError(w, 503, "verification_storage_unavailable")
		return false
	}
	return true
}

func (s *candidateSessionRequest) target(ctx context.Context, w http.ResponseWriter, endpoint diagnosisprep.Endpoint, targetID string) (*diagnosisprep.ProductTarget, bool) {
	req := diagnosisprep.Request{Version: diagnosisprep.Version, RequestID: "candidate-session-target", Command: diagnosisprep.ProductControl,
		Principal: s.owner, Product: &diagnosisprep.ProductRequest{Operation: "target", TargetID: targetID}}
	resp, err := endpoint.Call(ctx, req)
	if err != nil || diagnosisprep.ValidateResponse(req, resp) != nil || resp.Error != "" || resp.Product == nil || resp.Product.Target == nil || resp.Product.Reason != "" {
		candidateVerificationError(w, 503, "verification_target_unavailable")
		return nil, false
	}
	return resp.Product.Target, true
}

// refusePlanBlocked는 라운드를 계획할 수 없는 원본(9칸-2a 계정 붙음·인증 불명, 원본 관찰 없음)이면 거부한다.
func (s *candidateSessionRequest) refusePlanBlocked(w http.ResponseWriter) bool {
	switch candidateSessionPlanBlocked(s.view.Original) {
	case "":
		return false
	case CandidateAccountVerificationUnavailable:
		candidateVerificationError(w, 409, CandidateAccountVerificationUnavailable)
	default:
		candidateVerificationError(w, 409, "candidate_original_observation_unavailable")
	}
	return true
}

func candidateSessionBudgetError(w http.ResponseWriter, reason string) {
	writeJSON(w, 409, map[string]string{"error": "candidate_session_budget_exhausted", "reason": reason})
}

// readCandidateRoundPlanRow는 라운드 계획 행 하나를 읽고 digest를 다시 맞춘다.
func readCandidateRoundPlanRow(ctx context.Context, tx *sql.Tx, requestID int64, round int) (CandidateRoundPlan, string, int, error) {
	var raw []byte
	var digest string
	var seq int
	var p CandidateRoundPlan
	if tx.QueryRowContext(ctx, `SELECT plan,plan_digest,review_seq FROM diagnostic_candidate_verification_round_plans WHERE request_id=$1 AND round=$2`,
		requestID, round).Scan(&raw, &digest, &seq) != nil || strictJSON(raw, &p) != nil || p.Round != round {
		return CandidateRoundPlan{}, "", 0, ErrCandidateSession
	}
	if sum, err := candidateRoundPlanDigest(p); err != nil || sum != digest {
		return CandidateRoundPlan{}, "", 0, ErrCandidateSession
	}
	return p, digest, seq, nil
}

// plan은 최신 검토가 다음 라운드를 정했을 때 그 검토의 행동(엔진과 검토 단계가 이미 거른 것)으로 라운드 계획을 만들고 승인 대기로
// 둔다. 모델 출력을 다시 해석하지 않는다. 같은 검토로 다시 부르면 저장된 계획을 돌려준다(지금도 승인 범위 안일 때만).
func (s *candidateSessionRequest) plan(ctx context.Context, w http.ResponseWriter, r *http.Request, authenticate diagnosisapi.Authenticate,
	endpoint diagnosisprep.Endpoint, in candidateSessionInput) {
	if refuseDisabledCandidateSession(w) {
		return
	}
	latest, review := s.view.Latest(), s.view.latestReview()
	if review == nil || review.TransitionDigest != in.ReviewDigest {
		candidateVerificationError(w, 409, "analysis_changed")
		return
	}
	now := time.Now().UTC()
	if latest.State == "awaiting_approval" {
		stored, digest, seq, err := readCandidateRoundPlanRow(ctx, s.tx, s.id, latest.Round)
		if err != nil || stored.ReviewDigest != review.TransitionDigest || seq != review.Seq {
			candidateVerificationError(w, 503, "verification_plan_invalid")
			return
		}
		target, ok := s.target(ctx, w, endpoint, stored.TargetID)
		if !ok {
			return
		}
		if !candidateRoundPlanStillApproved(now, stored, s.job.Input, *s.job.Scope, *target) {
			// 저장한 계획은 바꾸지 않는다. 범위가 바뀌었으면 취소하고 새로 시작한다.
			candidateVerificationError(w, 409, "verification_plan_changed")
			return
		}
		if !s.finish(ctx, w, r, authenticate, endpoint) {
			return
		}
		writeJSON(w, 200, map[string]any{"request_id": strconv.FormatInt(s.id, 10), "process_state": latest.State, "round": stored.Round,
			"plan": stored, "plan_digest": digest})
		return
	}
	if latest.State != "analysis_ready" || review.Next != claimverify.NextPlanRound || review.Round != latest.Round {
		candidateVerificationError(w, 409, "analysis_not_ready")
		return
	}
	if s.refusePlanBlocked(w) {
		return
	}
	budget, recorded := s.view.Budget()
	if !recorded {
		candidateVerificationError(w, 503, "candidate_session_integrity_failed")
		return
	}
	target, ok := s.target(ctx, w, endpoint, s.job.Scope.TargetRef)
	if !ok {
		return
	}
	plan, digest, dropped, err := makeCandidateRoundPlan(now, s.view.Original, latest.Round+1, review.TransitionDigest, review.Transition.Actions,
		s.job.Input, *s.job.Scope, *target)
	if err != nil {
		switch {
		case errors.Is(err, ErrCandidateSessionScope):
			candidateVerificationError(w, 409, CandidateAccountVerificationUnavailable)
		case len(dropped) > 0 && len(dropped) == len(review.Transition.Actions):
			// 검토 뒤 대상 범위가 바뀌어 행동이 모두 빠졌다. 보낼 것이 없으니 계획을 만들지 않는다(운영자가 취소하고 새로 시작).
			writeJSON(w, 409, map[string]any{"error": "candidate_round_plan_empty", "dropped": dropped})
		default:
			candidateVerificationError(w, 409, "candidate_action_plan_unavailable")
		}
		return
	}
	if reason := budget.RoundBlocked(s.view.Usage(now), plan.MaxRequests); reason != "" {
		candidateSessionBudgetError(w, reason)
		return
	}
	encoded, err := json.Marshal(plan)
	if err != nil || len(encoded) > candidateRoundPlanBytes {
		candidateVerificationError(w, 409, "candidate_action_plan_unavailable")
		return
	}
	if _, err := s.tx.ExecContext(ctx, `INSERT INTO diagnostic_candidate_verification_round_plans
(request_id,round,review_seq,plan,plan_digest,target_id,target_revision,expires_at) VALUES($1,$2,$3,$4::jsonb,$5,$6,$7,$8)`,
		s.id, plan.Round, review.Seq, encoded, digest, plan.TargetID, plan.TargetRevision, plan.ExpiresAt); err != nil ||
		insertCandidateSessionEvent(ctx, s.tx, s.id, latest.Step+1, "awaiting_approval", "round_plan_ready", plan.Round, "") != nil {
		candidateVerificationError(w, 503, "verification_storage_unavailable")
		return
	}
	if !s.finish(ctx, w, r, authenticate, endpoint) {
		return
	}
	writeJSON(w, 200, map[string]any{"request_id": strconv.FormatInt(s.id, 10), "process_state": "awaiting_approval", "round": plan.Round,
		"plan": plan, "plan_digest": digest, "dropped": dropped})
}

// decide는 운영자가 라운드 계획 digest 하나를 승인·거절한다. 승인은 그 digest의 실행 예약만이다(포괄 송신 권한 없음).
func (s *candidateSessionRequest) decide(ctx context.Context, w http.ResponseWriter, r *http.Request, authenticate diagnosisapi.Authenticate,
	endpoint diagnosisprep.Endpoint, in candidateSessionInput) {
	latest, review := s.view.Latest(), s.view.latestReview()
	if review == nil {
		candidateVerificationError(w, 409, "verification_not_awaiting_approval")
		return
	}
	if latest.State == "approved" || latest.State == "rejected" {
		var decision, digest string
		if s.tx.QueryRowContext(ctx, `SELECT decision,plan_digest FROM diagnostic_candidate_verification_round_decisions WHERE request_id=$1 AND round=$2`,
			s.id, latest.Round).Scan(&decision, &digest) != nil || decision != latest.State {
			candidateVerificationError(w, 503, "verification_plan_invalid")
			return
		}
		if decision != in.Decision || digest != in.PlanDigest {
			candidateVerificationError(w, 409, "verification_already_decided")
			return
		}
		if !s.finish(ctx, w, r, authenticate, endpoint) {
			return
		}
		start := "not_requested"
		if decision == "approved" {
			start = triggerCandidateSessionExecution(ctx, endpoint, s.owner, s.id, digest)
		}
		writeJSON(w, 200, map[string]any{"request_id": strconv.FormatInt(s.id, 10), "process_state": decision, "round": latest.Round,
			"plan_digest": digest, "execution_start": start})
		return
	}
	if latest.State != "awaiting_approval" {
		candidateVerificationError(w, 409, "verification_not_awaiting_approval")
		return
	}
	plan, digest, seq, err := readCandidateRoundPlanRow(ctx, s.tx, s.id, latest.Round)
	if err != nil || plan.ReviewDigest != review.TransitionDigest || seq != review.Seq {
		candidateVerificationError(w, 503, "verification_plan_invalid")
		return
	}
	if digest != in.PlanDigest {
		candidateVerificationError(w, 409, "verification_plan_changed")
		return
	}
	now := time.Now().UTC()
	if !now.Before(plan.ExpiresAt) {
		if insertCandidateSessionEvent(ctx, s.tx, s.id, latest.Step+1, "expired", "plan_expired", latest.Round, "") != nil {
			candidateVerificationError(w, 503, "verification_storage_unavailable")
			return
		}
		if !s.finish(ctx, w, r, authenticate, endpoint) {
			return
		}
		candidateVerificationError(w, 409, "verification_plan_expired")
		return
	}
	approvalRef := ""
	if in.Decision == "approved" {
		if refuseDisabledCandidateSession(w) || s.refusePlanBlocked(w) {
			return
		}
		budget, recorded := s.view.Budget()
		if !recorded {
			candidateVerificationError(w, 503, "candidate_session_integrity_failed")
			return
		}
		if reason := budget.RoundBlocked(s.view.Usage(now), plan.MaxRequests); reason != "" {
			candidateSessionBudgetError(w, reason)
			return
		}
		target, ok := s.target(ctx, w, endpoint, plan.TargetID)
		if !ok {
			return
		}
		if !candidateRoundPlanStillApproved(now, plan, s.job.Input, *s.job.Scope, *target) {
			candidateVerificationError(w, 409, "verification_plan_expired")
			return
		}
		approvalRef = fmt.Sprintf("approval-session-%d-r%d-%s", s.id, plan.Round, digest[:16])
	}
	reason := "user_rejected"
	if in.Decision == "approved" {
		reason = "user_approved"
	}
	if _, err := s.tx.ExecContext(ctx, `INSERT INTO diagnostic_candidate_verification_round_decisions(request_id,round,plan_digest,decision,decided_by)
VALUES($1,$2,$3,$4,$5)`, s.id, plan.Round, digest, in.Decision, s.owner); err != nil {
		candidateVerificationError(w, 503, "verification_storage_unavailable")
		return
	}
	if _, err := s.tx.ExecContext(ctx, `INSERT INTO diagnostic_candidate_verification_events
(request_id,step,process_state,reason,sources,sources_digest,rule_version,execution_ref,approval_ref,round)
VALUES($1,$2,$3,$4,'[]'::json,$5,$6,'',$7,$8)`, s.id, latest.Step+1, in.Decision, reason, candidateSessionEmptySources, candidateSessionRuleVersion,
		approvalRef, plan.Round); err != nil {
		candidateVerificationError(w, 503, "verification_storage_unavailable")
		return
	}
	if !s.finish(ctx, w, r, authenticate, endpoint) {
		return
	}
	start := "not_requested"
	if in.Decision == "approved" {
		start = triggerCandidateSessionExecution(ctx, endpoint, s.owner, s.id, digest)
	}
	writeJSON(w, 200, map[string]any{"request_id": strconv.FormatInt(s.id, 10), "process_state": in.Decision, "round": plan.Round,
		"plan_digest": digest, "approval_ref": approvalRef, "execution_start": start})
}

// answer는 최신 검토가 묻고 기다리는 업무 질문 하나에 운영자 답을 남긴다. 답은 진술이다: 계획·송신 승인·모델 호출이 아니다.
func (s *candidateSessionRequest) answer(ctx context.Context, w http.ResponseWriter, r *http.Request, authenticate diagnosisapi.Authenticate,
	endpoint diagnosisprep.Endpoint, in candidateSessionInput) {
	latest, review := s.view.Latest(), s.view.latestReview()
	if review == nil || review.TransitionDigest != in.ReviewDigest {
		candidateVerificationError(w, 409, "analysis_changed")
		return
	}
	if latest.State != "analysis_ready" || review.Next != claimverify.NextAwaitOperator {
		candidateVerificationError(w, 409, "analysis_not_ready")
		return
	}
	h := s.view.Hypothesis
	if h == nil || h.Revision != review.HypothesisRevision {
		candidateVerificationError(w, 503, "candidate_session_integrity_failed")
		return
	}
	if in.QuestionIndex > len(h.Questions) {
		candidateVerificationError(w, 409, "analysis_changed")
		return
	}
	question := h.Questions[in.QuestionIndex-1]
	var existing string
	err := s.tx.QueryRowContext(ctx, `SELECT answer FROM diagnostic_candidate_verification_round_answers WHERE request_id=$1 AND question_index=$2`,
		s.id, in.QuestionIndex).Scan(&existing)
	switch {
	case err == nil && existing != in.Answer:
		candidateVerificationError(w, 409, "business_answer_conflict")
		return
	case err != nil && !errors.Is(err, sql.ErrNoRows):
		candidateVerificationError(w, 503, "verification_storage_unavailable")
		return
	case errors.Is(err, sql.ErrNoRows):
		if _, err := s.tx.ExecContext(ctx, `INSERT INTO diagnostic_candidate_verification_round_answers
(request_id,question_index,review_seq,hypothesis_revision,question_digest,answer,answer_digest,answered_by) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`,
			s.id, in.QuestionIndex, review.Seq, review.HypothesisRevision, candidateTextDigest(question), in.Answer, candidateTextDigest(in.Answer), s.owner); err != nil {
			candidateVerificationError(w, 503, "verification_storage_unavailable")
			return
		}
	}
	if !s.finish(ctx, w, r, authenticate, endpoint) {
		return
	}
	writeJSON(w, 200, map[string]any{"request_id": strconv.FormatInt(s.id, 10), "question_index": in.QuestionIndex, "review_digest": review.TransitionDigest,
		"answered": true})
}

// reassess는 운영자 답 뒤 재검토(모델 호출 하나, 대상 송신 없음)를 예약한다. 저장은 하지 않는다: 모델 호출 상태 사건은 실행 역할이
// 쓰고, 그 저장 경계가 답이 최신 검토에 묶였는지 다시 본다.
func (s *candidateSessionRequest) reassess(ctx context.Context, w http.ResponseWriter, r *http.Request, authenticate diagnosisapi.Authenticate,
	endpoint diagnosisprep.Endpoint, in candidateSessionInput) {
	if refuseDisabledCandidateSession(w) {
		return
	}
	latest, review := s.view.Latest(), s.view.latestReview()
	if review == nil || review.TransitionDigest != in.ReviewDigest {
		candidateVerificationError(w, 409, "analysis_changed")
		return
	}
	if latest.State != "analysis_ready" || review.Next != claimverify.NextAwaitOperator {
		candidateVerificationError(w, 409, "analysis_not_ready")
		return
	}
	var answered bool
	if s.tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM diagnostic_candidate_verification_round_answers WHERE request_id=$1 AND review_seq=$2)`,
		s.id, review.Seq).Scan(&answered) != nil {
		candidateVerificationError(w, 503, "verification_storage_unavailable")
		return
	}
	if !answered {
		candidateVerificationError(w, 409, "business_answer_required")
		return
	}
	budget, recorded := s.view.Budget()
	if !recorded {
		candidateVerificationError(w, 503, "candidate_session_integrity_failed")
		return
	}
	if reason := budget.ModelCallBlocked(s.view.Usage(time.Now().UTC())); reason != "" {
		candidateSessionBudgetError(w, reason)
		return
	}
	if !s.finish(ctx, w, r, authenticate, endpoint) {
		return
	}
	state, ok := triggerCandidateSessionStep(ctx, endpoint, s.owner, s.id, s.evidenceDigest)
	if !ok {
		candidateVerificationError(w, 503, "session_schedule_unavailable")
		return
	}
	writeJSON(w, 200, map[string]any{"request_id": strconv.FormatInt(s.id, 10), "review_digest": review.TransitionDigest, "review_start": state})
}

// cancel은 세션을 멈춘다. 송신 전 상태와 모델 호출 중은 관리 API가 취소 사건을 쓰고(모델 호출 중이면 그 뒤 실행 역할에 일꾼
// 중단을 알림), 승인·실행·근거 봉인 중은 실행 역할이 저장을 먼저 닫고 일꾼을 끊는다.
func (s *candidateSessionRequest) cancel(ctx context.Context, w http.ResponseWriter, r *http.Request, authenticate diagnosisapi.Authenticate,
	endpoint diagnosisprep.Endpoint, in candidateSessionInput) {
	latest := s.latest
	if in.PlanDigest != "" {
		_, digest, _, err := readCandidateRoundPlanRow(ctx, s.tx, s.id, latest.Round)
		if err != nil || digest != in.PlanDigest {
			candidateVerificationError(w, 409, "verification_plan_changed")
			return
		}
	}
	state := latest.State
	switch state {
	case "cancelled":
		if !s.finish(ctx, w, r, authenticate, endpoint) {
			return
		}
	case "requested", "checking_stored_evidence", "analysis_ready", "awaiting_approval", "assessing":
		if insertCandidateSessionEvent(ctx, s.tx, s.id, latest.Step+1, "cancelled", "user_cancelled", latest.Round, latest.ExecutionRef) != nil {
			candidateVerificationError(w, 503, "verification_storage_unavailable")
			return
		}
		if !s.finish(ctx, w, r, authenticate, endpoint) {
			return
		}
		if state == "checking_stored_evidence" || state == "assessing" {
			// 저장은 이미 닫혔다(늦게 끝난 모델 결과는 저장되지 않음). 일꾼 중단은 연결이 실패해도 결과를 바꾸지 않는다.
			if _, err := callCandidateSessionRuntime(ctx, endpoint, s.owner, "candidate_session_cancel", s.id, s.evidenceDigest); err != nil {
				log.Printf("[candidate-session] request %d worker interrupt unavailable (cancel stored)", s.id)
			}
		}
		state = "cancelled"
	case "approved", "running", "evidence_ready":
		// 실행 역할이 요청 행을 잠그고 쓰므로 먼저 이 트랜잭션을 닫는다.
		if !s.finish(ctx, w, r, authenticate, endpoint) {
			return
		}
		result, err := callCandidateSessionRuntime(ctx, endpoint, s.owner, "candidate_session_cancel", s.id, s.evidenceDigest)
		if err != nil {
			candidateVerificationError(w, 503, "verification_cancel_unavailable")
			return
		}
		state = result
	default:
		candidateVerificationError(w, 409, "verification_cancel_unavailable")
		return
	}
	writeJSON(w, 200, map[string]string{"request_id": strconv.FormatInt(s.id, 10), "process_state": state})
}

// callCandidateSessionRuntime은 실행 역할 작업 하나를 부르고 그 답(예약됨 또는 지금 상태)을 돌려준다.
func callCandidateSessionRuntime(ctx context.Context, endpoint diagnosisprep.Endpoint, owner, operation string, requestID int64, commandKey string) (string, error) {
	req := diagnosisprep.Request{Version: diagnosisprep.Version, RequestID: strings.ReplaceAll(operation, "_", "-"), Command: diagnosisprep.ProductControl,
		Principal: owner, Product: &diagnosisprep.ProductRequest{Operation: operation, JobID: strconv.FormatInt(requestID, 10), CommandKey: commandKey}}
	resp, err := endpoint.Call(ctx, req)
	if err != nil || diagnosisprep.ValidateResponse(req, resp) != nil || resp.Error != "" || resp.Product == nil || resp.Product.Reason == "" {
		return "", ErrCandidateSession
	}
	return resp.Product.Reason, nil
}

func triggerCandidateSessionStep(ctx context.Context, endpoint diagnosisprep.Endpoint, owner string, requestID int64, evidenceDigest string) (string, bool) {
	state, err := callCandidateSessionRuntime(ctx, endpoint, owner, "candidate_session_step", requestID, evidenceDigest)
	return state, err == nil
}

func triggerCandidateSessionExecution(ctx context.Context, endpoint diagnosisprep.Endpoint, owner string, requestID int64, digest string) string {
	if state, err := callCandidateSessionRuntime(ctx, endpoint, owner, "candidate_session_execute", requestID, digest); err != nil || state != "scheduled" {
		return "unavailable"
	}
	return "scheduled"
}

// candidateSessionSummary는 이력 조회의 llm/v2 최소 표시다. 원문 모델 출력·프롬프트·라운드 관찰 원문은 싣지 않는다(근거 화면은
// 기존 관찰 조회가 맡는다). 판정은 모델 권고 표시(model_supported·model_refuted)로 바꿔 보여준다.
type candidateSessionSummary struct {
	Round             int                         `json:"round"`
	ReviewDigest      string                      `json:"review_digest,omitempty"`
	Next              string                      `json:"next,omitempty"`
	Reason            string                      `json:"reason,omitempty"`
	Questions         []string                    `json:"business_questions,omitempty"`
	Answers           []candidateBusinessAnswer   `json:"business_answers,omitempty"`
	Dropped           []claimverify.DroppedAction `json:"dropped,omitempty"`
	PendingPlan       *CandidateRoundPlan         `json:"pending_plan,omitempty"`
	PendingPlanDigest string                      `json:"pending_plan_digest,omitempty"`
	Usage             claimverify.Usage           `json:"usage"`
	Budget            *claimverify.Budget         `json:"budget,omitempty"`
	Final             *CandidateSessionVerdict    `json:"final_verdict,omitempty"`
}

// validateCandidateSessionAttempt는 목록 행(최신 사건) 모양만 본다. 세션 전체 결속은 readCandidateSessionSummary가 저장 기록으로
// 다시 만들며 확인한다. llm/v1 계획·결정·실행 표 행이 붙어 있으면 거부한다(방법 섞임).
func validateCandidateSessionAttempt(row candidateVerificationAttempt, step int, binding candidateVerificationBinding) error {
	if step < 1 || row.Plan != nil || row.LLMPlan != nil || row.PlanDigest != "" || binding.Decision.Valid || binding.DecisionDigest.Valid ||
		binding.FollowupTask.Valid || binding.RunRef.Valid || row.Latest.RuleVersion != candidateSessionRuleVersion ||
		(row.Latest.State == "completed") != (row.Latest.Verdict != nil) || (row.Latest.State == "approved") != (row.Latest.ApprovalRef != "") {
		return db.ErrDiagnosticCandidate
	}
	return nil
}

// readCandidateSessionSummary는 세션 하나를 저장 기록에서 다시 만들어(관찰·digest 결속 포함) 최소 표시를 만든다.
func readCandidateSessionSummary(ctx context.Context, tx *sql.Tx, row candidateVerificationAttempt) (*candidateSessionSummary, error) {
	id, err := strconv.ParseInt(row.ID, 10, 64)
	if err != nil || id <= 0 {
		return nil, db.ErrDiagnosticCandidate
	}
	original, err := readCandidateSessionOriginalTx(ctx, tx, id)
	if err != nil {
		return nil, db.ErrDiagnosticCandidate
	}
	view, err := readCandidateSessionTx(ctx, tx, id, original)
	if err != nil || len(view.Events) == 0 {
		return nil, db.ErrDiagnosticCandidate
	}
	latest := view.Latest()
	if latest.State != row.Latest.State || latest.Round < 0 {
		return nil, db.ErrDiagnosticCandidate
	}
	out := &candidateSessionSummary{Round: latest.Round, Usage: view.Usage(time.Now().UTC()), Answers: view.Answers}
	if budget, ok := view.Budget(); ok {
		out.Budget = &budget
	}
	if review := view.latestReview(); review != nil {
		out.ReviewDigest, out.Next, out.Reason = review.TransitionDigest, review.Next, review.Transition.Reason
		out.Dropped = review.Transition.Dropped
	}
	if view.Hypothesis != nil {
		out.Questions = view.Hypothesis.Questions
	}
	if latest.State == "awaiting_approval" {
		plan, digest, seq, err := readCandidateRoundPlanRow(ctx, tx, id, latest.Round)
		review := view.latestReview()
		if err != nil || review == nil || seq != review.Seq || plan.ReviewDigest != review.TransitionDigest {
			return nil, db.ErrDiagnosticCandidate
		}
		out.PendingPlan, out.PendingPlanDigest = &plan, digest
	}
	if latest.State == "completed" {
		final, err := readCandidateSessionVerdict(ctx, tx, id, view)
		if err != nil || row.Latest.Verdict == nil || final.Verdict != *row.Latest.Verdict {
			return nil, db.ErrDiagnosticCandidate
		}
		sources, err := json.Marshal(final.Sources)
		if err != nil || !candidateSessionSourcesEqual(sources, latest.Sources) {
			return nil, db.ErrDiagnosticCandidate
		}
		out.Final = final
	}
	return out, nil
}

// readCandidateSessionVerdict는 판정 행을 읽고 저장 digest와 결론 검토 digest를 다시 맞춘다.
func readCandidateSessionVerdict(ctx context.Context, tx *sql.Tx, requestID int64, view CandidateSessionView) (*CandidateSessionVerdict, error) {
	var raw []byte
	var digest string
	var requests int
	if tx.QueryRowContext(ctx, `SELECT result,result_digest,model_requests FROM diagnostic_candidate_verification_verdicts WHERE request_id=$1`, requestID).
		Scan(&raw, &digest, &requests) != nil || requests != 0 {
		return nil, ErrCandidateSession
	}
	var v CandidateSessionVerdict
	if strictJSON(raw, &v) != nil || v.Version != candidateSessionVerdictV1 || v.CandidateID != view.Original.Candidate.ID {
		return nil, ErrCandidateSession
	}
	if _, sum, err := candidateSessionDigest(v, candidateSessionVerdictBytes); err != nil || sum != digest {
		return nil, ErrCandidateSession
	}
	review := view.latestReview()
	if review == nil || review.Next != claimverify.NextConclude || v.ReviewDigest != review.TransitionDigest {
		return nil, ErrCandidateSession
	}
	return &v, nil
}

// candidateSessionEligible은 세션 원본 읽기(readCandidateSelectedContextTx)가 받는 자동 평가인지다.
func candidateSessionEligible(candidate db.DiagnosticCandidate, automatic report.CandidateAssessment) bool {
	return automatic.CandidateID == candidate.ID && automatic.EvidenceDigest == candidate.EvidenceDigest &&
		automatic.Status == candidateverify.Insufficient &&
		(automatic.Reason == "selected_verification_required" || automatic.Reason == "source_unavailable")
}
