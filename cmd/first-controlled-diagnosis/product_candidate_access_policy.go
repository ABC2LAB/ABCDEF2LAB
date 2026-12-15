package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2config"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/responseevidence"
	"github.com/Autumn-27/artex/server"
)

// 후보별 접근통제 정책 확인 API(계약 docs/contracts/access-policy-confirmation.md §6). 준비 서비스가 작업 결속을 확인한 뒤
// 후보·원본 관찰(DB), 실제 경로·계정 귀속(실행 결속 디렉터리), 대상 정책(정책 저널)을 함께 읽는다. 조회·답변은 대상 송신·모델
// 호출이 없고, 답변은 송신 승인도 확정도 아니다.
//
//	GET  /api/tasks/{task}/candidates/{candidate}/access-policy
//	POST 같은 경로 {"evidence_digest","choice","note"?,"read_only"?,"supersedes"?}
const candidateAccessPolicyFormat = "jindo.candidate-access-policy/v1"

// 후보 상태(계약 §6).
const (
	accessStatusNotAccessControl = "not_access_control"
	// accessStatusAmbiguous는 객체·기능 수준 표기가 함께 있어 판정기를 고를 수 없는 접근통제 후보다(종류 칸 없음, 검증 경로 없음).
	accessStatusAmbiguous   = "kind_ambiguous"
	accessStatusObservation = "observation_unavailable"
	// accessStatusNoCrossReference는 객체 수준 후보인데 그 호출에 다른 계정 객체를 가리킨 요청이 없어 근거 관찰이 없는 후보다
	// (사용자 결정 2026-12-09, crAPI 후보 49). 관찰 없음과 같이 정책을 묻지 않고 검증 경로도 열지 않는다 — 수동 검토 대상이다.
	accessStatusNoCrossReference = "cross_account_reference_absent"
	// accessStatusFunctionClaimAbsent·accessStatusFunctionClaimUnsuccessful은 기능 수준 후보인데 그 호출에 주장한 요청이 없거나,
	// 있지만 하나도 2xx가 아니어서 근거 관찰이 없는 후보다(candidateverify.FunctionClaimUnavailable, 12/9 crAPI 후보 47·106 모양).
	// 그 계정이 그 기능을 불러 성공했다는 근거가 없으므로 다른 계정 참조 없음과 같이 정책을 묻지 않고 검증 경로도 열지 않는다 —
	// 수동 검토 대상이다.
	accessStatusFunctionClaimAbsent       = "function_claim_absent"
	accessStatusFunctionClaimUnsuccessful = "function_claim_unsuccessful"
	// accessStatusOutsideReadScope는 원본 관찰이 조회(GET)가 아닌 접근통제 후보다(#1190, 사용자 결정 2026-12-08). 후속 검토는 객체
	// 수준(수평 확정)도 기능 수준(D1 수직 비교)도 조회만 비교하므로 운영자가 정책을 답해도 열리지 않는다. 그래서 정책을 묻지 않고
	// (저장도 받지 않음) 검증 경로도 열지 않는다 — 수동 검토 대상이다. 왜 범위 밖인지 보이도록 관찰은 그대로 싣는다.
	accessStatusOutsideReadScope = "outside_read_scope"
	accessStatusNeeded           = "policy_needed"
	accessStatusUnknown          = "policy_unknown"
	accessStatusAvailable        = "policy_available"
)

// 확정 검토 준비가 안 된 사유(닫힌 목록). 정책 답만으로는 E③ 수평·BFLA 확정 입력이 다 차지 않는다(계약 §5·§6).
const (
	accessMissingPolicy   = "policy_unresolved"
	accessMissingRole     = "account_role_unconfirmed"
	accessMissingFollowup = "followup_review_not_available"
	// accessMissingReadOnly는 후속 검토가 조회(GET) 요청만 다뤄 이 후보를 열 수 없다는 사유다(outside_read_scope에만 붙음).
	// 원본 관찰은 있으므로 followup_review_not_available(관찰 없음)과 다르다.
	accessMissingReadOnly = "followup_read_only"
)

// candidateAccessPolicyRoute는 경로가 이 API인지와 후보 번호다(작업 번호 검사는 ServeHTTP가 이미 했다).
func candidateAccessPolicyRoute(path string) (int64, bool) {
	tail, ok := strings.CutPrefix(path, "/api/tasks/")
	if !ok {
		return 0, false
	}
	parts := strings.Split(tail, "/")
	if len(parts) != 4 || parts[1] != "candidates" || parts[3] != "access-policy" {
		return 0, false
	}
	id, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != parts[2] {
		return 0, false
	}
	return id, true
}

type candidateAccessObservationView struct {
	Method                string `json:"method"`
	Path                  string `json:"path"`
	Template              string `json:"template"`
	AuthContext           string `json:"auth_context"`
	AccountLabel          string `json:"account_label,omitempty"`
	AccountRole           string `json:"account_role,omitempty"`
	RoleReconfirmRequired bool   `json:"role_reconfirm_required,omitempty"`
	StatusCode            int    `json:"status_code"`
	// query·queryKeys는 원래 요청의 쿼리 원문(시도 기록, 기록하지 못했으면 빈 값)과 감사된 진단 관찰의 쿼리 키 목록이다. 읽기 기반
	// 쿼리 ID 객체 결속(R1)과 기능 정확 쿼리 결속(R4)에만 쓰고 화면 응답에는 싣지 않는다.
	query       string
	queryKeys   []string
	queryAbsent bool
	// dataPaths는 원본 응답 구조 근거에서 고른 기능 비교 데이터 위치 후보다(R4, 값 없음, 화면 응답에는 data_paths로만 싣는다).
	dataPaths []string
	// valueOwners는 원본 관찰의 값 주인 기록(url_value_account_refs)을 원래 회차 결속 계정 판으로 푼 라벨이다(결정안 §1). 풀리지
	// 않은 판은 빈 라벨로 남는다. 읽기 비교의 역할을 고르는 데만 쓰고 소유 근거가 아니다. 화면 응답에는 싣지 않는다.
	valueOwners []string
	// attemptRef는 원본 관찰의 시도 ID다(검토 명세 대조·선택지가 원래 회차 기록을 읽는 열쇠). 화면 응답에는 싣지 않는다.
	attemptRef string
	// evidenceDigest는 후보 근거 digest다(검토 명세 키, 계약 selected-access-review §4-3). 화면 응답에는 싣지 않는다(본문 evidence_digest와 같다).
	evidenceDigest string
	// declarationPublic는 이 후보의 현재 판정 근거 시도가 선언 재사용 정책으로 돌아 세션 없는 요청에도 열림으로 끝났다는 뜻이다
	// (server.CandidateAccessObservation.DeclarationPublicResponse). 화면 응답에는 싣지 않고 대기 사유로만 보인다.
	declarationPublic bool
}

type candidateAccessPolicyView struct {
	ID         string                 `json:"id"`
	Digest     string                 `json:"digest"`
	Choice     string                 `json:"choice"`
	Note       string                 `json:"note,omitempty"`
	ReadOnly   bool                   `json:"read_only,omitempty"`
	Structured accessPolicyStructured `json:"structured"`
	StatedBy   string                 `json:"stated_by"`
	StatedAt   time.Time              `json:"stated_at"`
	Supersedes string                 `json:"supersedes,omitempty"`
	// Reused는 이 후보가 아닌 다른 후보·회차에서 받은 답을 같은 범위로 다시 쓴 것인지다.
	Reused bool `json:"reused"`
	// DataPath는 운영자가 확인한 관리자 전용 보호 데이터 위치다(기능 수준, R4). 없으면 본문 전체 비교다.
	DataPath string `json:"data_path,omitempty"`
}

type candidateAccessPolicyBody struct {
	Format         string                          `json:"format"`
	CandidateID    int64                           `json:"candidate_id"`
	EvidenceDigest string                          `json:"evidence_digest"`
	Status         string                          `json:"status"`
	Kind           string                          `json:"kind,omitempty"`
	Observation    *candidateAccessObservationView `json:"observation"`
	Policy         *candidateAccessPolicyView      `json:"policy"`
	// VerificationReady는 후속 확정 검토(e3/v1)의 준비 조건이 모두 갖춰졌는지다(객체 수준 후보만). 참이어도 송신 승인이 아니다:
	// 실행은 운영자가 후보를 고른 뒤 준비 서비스가 조건을 다시 보고서만 연다.
	VerificationReady bool     `json:"verification_ready"`
	Missing           []string `json:"missing"`
	// DataPaths는 기능 수준 후보의 관리자 전용 데이터 위치 후보다(R4). 원본 응답 구조 근거에서 프로그램이 고른 JSON 객체 칸 경로이며
	// 값은 없다. 운영자가 그중 하나를 고르면 정책 답(data_path)으로 남는다. 근거가 없으면 비어 있다(본문 전체 비교만).
	DataPaths []string `json:"data_paths,omitempty"`
	// ObservationGap은 상태가 observation_unavailable이고 원본 관찰이 없을 때, 근거 시도를 못 고른 까닭이 회차 끝 기록에 있으면 그
	// 값이다(호출 공유·주장 요청 없음·응답 실패·계정 귀속 없음, candidateverify.PreparationGaps, 작업 73 A3). 상태와 질문·준비
	// 조건은 바꾸지 않는다: 운영자가 다음에 무엇을 볼지 알게 하는 설명이다. 모르면 빠진다.
	ObservationGap string `json:"observation_gap,omitempty"`
	// ReviewSpec은 선언 없이 도는 후속 검토의 후보별 검토 명세 상태다(계약 selected-access-review §4-3, access-policy-confirmation §6).
	// 객체·기능 수준이고 조회(GET) 관찰이 있는 후보에만 있다. 선언 경로(이전 호환)면 status=declaration이다.
	ReviewSpec *candidateReviewSpecView `json:"review_spec,omitempty"`
}

func (b *urlPreparationRuntime) serveCandidateAccessPolicy(w http.ResponseWriter, r *http.Request, job *diagnosisprep.Job, candidateID int64) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeAccessPolicyError(w, http.StatusMethodNotAllowed, "invalid_access_policy_request")
		return
	}
	if job == nil || job.Scope == nil || job.Scope.TargetRef == "" || b.product == nil || b.product.targets == nil {
		writeAccessPolicyError(w, http.StatusConflict, "access_policy_target_unavailable")
		return
	}
	var input struct {
		EvidenceDigest string `json:"evidence_digest"`
		Choice         string `json:"choice"`
		Note           string `json:"note,omitempty"`
		ReadOnly       bool   `json:"read_only,omitempty"`
		DataPath       string `json:"data_path,omitempty"`
		Supersedes     string `json:"supersedes,omitempty"`
	}
	if r.Method == http.MethodPost {
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		raw, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<10))
		if err != nil || media != "application/json" || readErr != nil || e2config.StrictJSON(raw, &input) != nil || !urlDigestValid(input.EvidenceDigest) {
			writeAccessPolicyError(w, http.StatusBadRequest, "invalid_access_policy_request")
			return
		}
	} else if r.ContentLength != 0 || r.URL.RawQuery != "" {
		writeAccessPolicyError(w, http.StatusBadRequest, "invalid_access_policy_request")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	task, err := strconv.ParseInt(job.TaskID, 10, 64)
	if err != nil {
		writeAccessPolicyError(w, http.StatusBadRequest, "invalid_access_policy_request")
		return
	}
	pool, err := b.candidateDatabase(ctx)
	if err != nil {
		writeAccessPolicyError(w, http.StatusServiceUnavailable, "access_policy_storage_unavailable")
		return
	}
	defer pool.Close()
	read, found, err := server.ReadCandidateAccessObservation(ctx, pool, task, candidateID)
	switch {
	case err != nil:
		log.Print("[access-policy] 후보 관찰을 읽지 못함")
		writeAccessPolicyError(w, http.StatusServiceUnavailable, "access_policy_storage_unavailable")
		return
	case !found:
		writeAccessPolicyError(w, http.StatusNotFound, "candidate_not_found")
		return
	}
	view, scope := b.candidateAccessView(job, read)
	if r.Method == http.MethodPost {
		if rejectCandidateAccessPolicyPost(w, input.EvidenceDigest, input.DataPath, read, view, scope) {
			return
		}
		_, err := b.product.targets.putAccessPolicy("ARTEX", job.Scope.TargetRef, accessPolicyInput{Scope: *scope, Choice: input.Choice, Note: input.Note,
			ReadOnly: input.ReadOnly, DataPath: input.DataPath, Supersedes: input.Supersedes, Source: accessPolicySource{TaskID: job.TaskID, CandidateID: read.Candidate.ID,
				EvidenceDigest: read.Candidate.EvidenceDigest, CallRef: read.Candidate.CallRef}})
		var status int
		switch {
		case errors.Is(err, errAccessPolicyConflict):
			status = http.StatusConflict
		case err != nil && err.Error() == "invalid_access_policy":
			status = http.StatusBadRequest
		case err != nil && (err.Error() == "target_not_approved" || err.Error() == "target_not_found"):
			status = http.StatusConflict
		case err != nil:
			status = http.StatusServiceUnavailable
		}
		if err != nil {
			reason := err.Error()
			if status == http.StatusServiceUnavailable {
				reason = "access_policy_storage_unavailable"
			}
			writeAccessPolicyError(w, status, reason)
			return
		}
		view, _ = b.candidateAccessView(job, read)
		// 이 후보를 이미 골라 둔 후속 검토(선택 대기)가 있으면 정책 답변 뒤 다시 예약한다. 고르지 않은 후보는 행이 없어 아무것도
		// 시작되지 않는다(정책 답변 자체는 송신 승인이 아님).
		if view.VerificationReady {
			b.scheduleAccessReviewForCandidate(ctx, pool, task, candidateID)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(view); err != nil {
		logLiveWriteError(r, "access-policy", err)
	}
}

// POST 입력은 저장 전에 이 후보의 원본 응답 구조와 결속한다. 재사용 정책의 위치도 이 후보에서 다시 검증한다.
func rejectCandidateAccessPolicyPost(w http.ResponseWriter, digest, dataPath string, read server.CandidateAccessObservation, view candidateAccessPolicyBody, scope *accessPolicyScope) bool {
	switch {
	case digest != read.Candidate.EvidenceDigest:
		writeAccessPolicyError(w, http.StatusConflict, "candidate_evidence_changed")
	case scope == nil:
		writeAccessPolicyError(w, http.StatusConflict, "access_policy_not_applicable")
	case dataPath != "" && (view.Observation == nil || !containsString(view.Observation.dataPaths, dataPath)):
		// 관리자 전용 데이터 위치는 원본 관찰 응답 구조에 있는 위치만 받는다(R4). 재현 결과를 보고 고르는 위치가 아니다.
		writeAccessPolicyError(w, http.StatusBadRequest, "function_data_path_unobserved")
	default:
		return false
	}
	return true
}

// candidateAccessView는 후보의 정책 확인 상태와 (정책을 저장할 수 있으면) 범위를 만든다.
func (b *urlPreparationRuntime) candidateAccessView(job *diagnosisprep.Job, read server.CandidateAccessObservation) (candidateAccessPolicyBody, *accessPolicyScope) {
	c := read.Candidate
	out := candidateAccessPolicyBody{Format: candidateAccessPolicyFormat, CandidateID: c.ID, EvidenceDigest: c.EvidenceDigest, Missing: []string{}}
	out.Kind = server.CandidateAccessPolicyKind(c)
	if out.Kind == "" {
		out.Status = accessStatusNotAccessControl
		return out, nil
	}
	if out.Kind == server.AccessPolicyAmbiguous {
		// 객체·기능 수준 표기가 함께 있다. 정책을 묻지 않고 검증 경로도 열지 않는다(확인되지 않음, 사유 access_kind_ambiguous).
		out.Kind, out.Status = "", accessStatusAmbiguous
		return out, nil
	}
	obs := b.candidateAccessObservation(job, read)
	if obs == nil && out.Kind == accessPolicyObject && read.CrossAccountReferenceAbsent {
		out.Status = accessStatusNoCrossReference
		out.Missing = append(out.Missing, accessMissingPolicy, accessMissingFollowup)
		return out, nil
	}
	if obs == nil && out.Kind == accessPolicyFunction {
		switch read.FunctionClaimUnavailable {
		case candidateverify.FunctionClaimAbsent:
			out.Status = accessStatusFunctionClaimAbsent
		case candidateverify.FunctionClaimUnsuccessful:
			out.Status = accessStatusFunctionClaimUnsuccessful
		}
		if out.Status != "" {
			out.Missing = append(out.Missing, accessMissingPolicy, accessMissingFollowup)
			return out, nil
		}
	}
	if obs == nil || obs.Template == "" {
		out.Status, out.Observation = accessStatusObservation, obs
		if obs == nil && candidateverify.ValidPreparationGap(read.PreparationGap) {
			out.ObservationGap = read.PreparationGap
		}
		out.Missing = append(out.Missing, accessMissingPolicy, accessMissingFollowup)
		return out, nil
	}
	out.Observation = obs
	if obs.Method != "GET" {
		// 객체 수준은 선언 조회 틀(GET)로만 종류를 맞추고(declaration_type_unmatched), 기능 수준은 GET 기능만 비교한다
		// (function_path_unsupported). 정책 범위(scope)를 내지 않으므로 POST 저장도 access_policy_not_applicable로 막힌다.
		out.Status = accessStatusOutsideReadScope
		out.Missing = append(out.Missing, accessMissingReadOnly)
		return out, nil
	}
	if out.Kind == accessPolicyFunction {
		out.DataPaths = obs.dataPaths
	}
	scope := accessPolicyScope{Kind: out.Kind, Method: obs.Method, PathTemplate: obs.Template}
	policy, ok, err := b.product.targets.currentAccessPolicy("ARTEX", job.Scope.TargetRef, scope)
	switch {
	case err != nil || !ok:
		out.Status = accessStatusNeeded
	case policy.Choice == "unknown":
		out.Status = accessStatusUnknown
	default:
		out.Status = accessStatusAvailable
	}
	if err == nil && ok {
		out.Policy = &candidateAccessPolicyView{ID: policy.ID, Digest: policy.Digest, Choice: policy.Choice, Note: policy.Note, ReadOnly: policy.ReadOnly,
			DataPath: policy.DataPath, Structured: policy.Structured,
			StatedBy: policy.StatedBy, StatedAt: policy.StatedAt, Supersedes: policy.Supersedes,
			Reused: policy.Source.TaskID != job.TaskID || policy.Source.CandidateID != c.ID}
	}
	var waiting []string
	var journal *productAccessPolicy
	if err == nil && ok {
		journal = &policy
	}
	declared := false
	if rec, approved := b.product.targets.approvedRecord("ARTEX", job.Scope.TargetRef); approved {
		if out.Kind == accessPolicyFunction {
			_, declared = b.product.targets.activeDeclaration(rec)
		} else {
			_, _, declared = b.objectDeclarationMatched(rec, obs)
		}
	}
	if out.Kind == accessPolicyFunction {
		waiting, _ = b.functionReviewReadiness(job, obs, c.ID, journal)
	} else {
		waiting, _ = b.accessReviewReadiness(job, obs, c.ID, journal)
		// 선언 재사용은 선언 경로(지금 유효 선언의 종류가 관찰과 맞음)에서만이다. 검토 명세 경로는 운영자 정책 답만 쓴다(§4-3).
		if journal == nil && err == nil && declared && !containsString(waiting, accessWaitDeclarationType) &&
			!containsString(waiting, accessWaitAnonymousOpenPolicy) {
			// 정책 저널에 답이 없어도 지금 선언의 맞는 종류가 owner_only면 그 확인을 재사용하고 다시 묻지 않는다(계약 selected-access-review §3).
			decl := b.declarationFor(job)
			if digest := accessDeclarationDigestOf(decl); digest != "" {
				out.Status = accessStatusAvailable
				out.Policy = &candidateAccessPolicyView{ID: accessPolicyFromDeclarationPrefix + digest[:32], Digest: digest, Choice: "owner_only",
					Structured: accessPolicyStructuredOf(accessPolicyObject, "owner_only"), StatedBy: decl.DeclaredBy, StatedAt: decl.DeclaredAt, Reused: true}
			}
		}
	}
	if out.Status != accessStatusAvailable || out.Policy.Structured.Sharing == "unresolved" || out.Policy.Structured.MemberAccess == "unknown" {
		out.Missing = append(out.Missing, accessMissingPolicy)
	}
	if obs.AccountLabel != "" && (obs.AccountRole == "" || obs.RoleReconfirmRequired) {
		out.Missing = append(out.Missing, accessMissingRole)
	}
	out.Missing = append(out.Missing, waiting...)
	out.ReviewSpec = b.reviewSpecViewFor(job, obs, c.ID, out.Kind, declared)
	// 요청 계정 역할 재확인은 후속 비교 입력이 아니다(수평은 선언의 소유·교차 계정, 수직은 관리자·일반 사용자 진술 계정으로 돈다).
	// 표시만 하고 막지 않는다.
	out.VerificationReady = !containsString(out.Missing, accessMissingPolicy) && len(waiting) == 0
	return out, &scope
}

func containsString(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// declarationFor는 작업 대상의 지금 유효 선언이다(없으면 nil).
func (b *urlPreparationRuntime) declarationFor(job *diagnosisprep.Job) *e3contract.Declaration {
	if job == nil || job.Scope == nil || b.product == nil || b.product.targets == nil {
		return nil
	}
	rec, ok := b.product.targets.approvedRecord("ARTEX", job.Scope.TargetRef)
	if !ok {
		return nil
	}
	decl, active := b.product.targets.activeDeclaration(rec)
	if !active {
		return nil
	}
	return &decl
}

func accessDeclarationDigestOf(d *e3contract.Declaration) string {
	if d == nil {
		return ""
	}
	return accessDeclarationDigest(*d)
}

func accessDeclarationDigest(d e3contract.Declaration) string {
	raw, err := d.CanonicalBytes()
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// candidateAccessObservation은 원본 관찰의 메서드·실제 경로(화면용 시도 기록 exact)·계정 귀속을 실행 결속에서 다시 읽는다.
// 원본 관찰·결속·정확한 경로가 없으면 nil 또는 틀 없는 관찰이다(범위를 지어내지 않는다).
func (b *urlPreparationRuntime) candidateAccessObservation(job *diagnosisprep.Job, read server.CandidateAccessObservation) *candidateAccessObservationView {
	if read.Original == nil {
		return nil
	}
	o := read.Original.Source.Observation
	view := &candidateAccessObservationView{Method: o.Method, AuthContext: o.RequestAuthContext, StatusCode: o.StatusCode,
		queryKeys: append([]string(nil), o.RequestQueryKeys...), dataPaths: functionDataPathsOf(read.Original.ResponseEvidence),
		declarationPublic: read.DeclarationPublicResponse, evidenceDigest: read.Candidate.EvidenceDigest, attemptRef: o.AttemptRef}
	binding, err := openRunBinding(b.config.RunsDir, job.ID)
	if err != nil {
		return view
	}
	defer binding.Close()
	if p, ok := attemptPatterns(binding)[o.AttemptRef]; ok && p.State == server.PathDetailExact {
		view.Path, view.Template, view.query, view.queryAbsent = p.Path, accessPolicyTemplate(p.Path), p.Query, p.QueryAbsent
	}
	if binding.policy.Auth != nil {
		labels := map[string]string{}
		for _, a := range binding.policy.Auth.Accounts {
			ref := server.CandidateAccountRevision(a.Label, a.Credential.SHA256)
			if ref == "" {
				continue
			}
			labels[ref] = a.Label
			if o.RequestAccountRef != "" && ref == o.RequestAccountRef {
				view.AccountLabel, view.AccountRole, view.RoleReconfirmRequired = a.Label, a.Role, a.RoleReconfirmRequired
			}
		}
		// 값 주인 기록도 요청 계정과 같은 원래 회차 결속 계정 판으로만 푼다(다른 회차·지금 등록으로 대신하지 않는다).
		for _, ref := range o.URLValueAccountRefs {
			view.valueOwners = append(view.valueOwners, labels[ref])
		}
	}
	return view
}

func writeAccessPolicyError(w http.ResponseWriter, status int, reason string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": reason})
}

// maxFunctionDataPaths는 화면에 내는 기능 비교 데이터 위치 후보 수 상한이다(응답 구조 근거의 칸 수 상한 안).
const maxFunctionDataPaths = 64

// functionDataPathsOf는 원본 응답 구조 근거(값 없음)에서 기능 비교 데이터 위치 후보를 고른다(R4). 끝까지 추출한 JSON 근거만 쓰고,
// 오류 모양·중복 키 응답은 위치가 모호해 쓰지 않는다. 배열 원소 경로·빈 값·bool·null·보호 값 칸은 공통 성공 표시나 빈 데이터와
// 구별되지 않거나 비교할 수 없어 뺀다. LLM 추정이 아니라 실제 관찰 구조에서 고른다.
func functionDataPathsOf(ev *candidateverify.SelectedResponseEvidence) []string {
	if ev == nil || ev.Evidence.State != responseevidence.StateComplete || ev.Evidence.JSON == nil || ev.Evidence.JSON.ErrorShape ||
		ev.Evidence.JSON.DuplicateKeys {
		return nil
	}
	var out []string
	for _, f := range ev.Evidence.JSON.Fields {
		if f.Empty || f.Protected || strings.Contains(f.Path, "[") || !validFunctionDataPath(f.Path) {
			continue
		}
		switch f.Type {
		case "object", "array", "string", "number":
			out = append(out, f.Path)
		}
	}
	sort.Strings(out)
	if len(out) > maxFunctionDataPaths {
		out = out[:maxFunctionDataPaths]
	}
	return out
}

// candidateAccessReviewSpecRoute는 경로가 검토 명세 답 API인지와 후보 번호다(계약 access-policy-confirmation §6).
func candidateAccessReviewSpecRoute(path string) (int64, bool) {
	tail, ok := strings.CutPrefix(path, "/api/tasks/")
	if !ok {
		return 0, false
	}
	parts := strings.Split(tail, "/")
	if len(parts) != 4 || parts[1] != "candidates" || parts[3] != "access-review-spec" {
		return 0, false
	}
	id, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != parts[2] {
		return 0, false
	}
	return id, true
}

// serveCandidateAccessReviewSpec은 검토 명세 운영자 답을 받는다(POST만). 답은 후보·근거 digest에 묶인 운영자 진술로 남고, 송신
// 승인이 아니다: 고른 후속 검토가 선택 대기 중이고 준비 조건이 다 차면 다시 예약할 뿐이다. 응답은 정책 확인 조회와 같은 모양이다.
//
//	POST /api/tasks/{task}/candidates/{candidate}/access-review-spec
//	     {"evidence_digest","identity"?:{path,subject_id_path},"object"?:{read_path_template?,id_query?,owner_path,owner_only_fields}}
func (b *urlPreparationRuntime) serveCandidateAccessReviewSpec(w http.ResponseWriter, r *http.Request, job *diagnosisprep.Job, candidateID int64) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeAccessPolicyError(w, http.StatusMethodNotAllowed, "invalid_access_review_spec")
		return
	}
	if job == nil || job.Scope == nil || job.Scope.TargetRef == "" || b.product == nil || b.product.targets == nil {
		writeAccessPolicyError(w, http.StatusConflict, "access_policy_target_unavailable")
		return
	}
	var input struct {
		EvidenceDigest string              `json:"evidence_digest"`
		Identity       *reviewSpecIdentity `json:"identity,omitempty"`
		Object         *reviewSpecObject   `json:"object,omitempty"`
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	raw, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<10))
	if err != nil || media != "application/json" || readErr != nil || r.URL.RawQuery != "" || e2config.StrictJSON(raw, &input) != nil ||
		!urlDigestValid(input.EvidenceDigest) || input.Identity == nil && input.Object == nil {
		writeAccessPolicyError(w, http.StatusBadRequest, "invalid_access_review_spec")
		return
	}
	if input.Object != nil {
		fields := append([]string{}, input.Object.OwnerOnlyFields...)
		sort.Strings(fields)
		input.Object.OwnerOnlyFields = fields
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	task, err := strconv.ParseInt(job.TaskID, 10, 64)
	if err != nil {
		writeAccessPolicyError(w, http.StatusBadRequest, "invalid_access_review_spec")
		return
	}
	pool, err := b.candidateDatabase(ctx)
	if err != nil {
		writeAccessPolicyError(w, http.StatusServiceUnavailable, "access_policy_storage_unavailable")
		return
	}
	defer pool.Close()
	read, found, err := server.ReadCandidateAccessObservation(ctx, pool, task, candidateID)
	switch {
	case err != nil:
		log.Print("[access-review-spec] 후보 관찰을 읽지 못함")
		writeAccessPolicyError(w, http.StatusServiceUnavailable, "access_policy_storage_unavailable")
		return
	case !found:
		writeAccessPolicyError(w, http.StatusNotFound, "candidate_not_found")
		return
	}
	view, scope := b.candidateAccessView(job, read)
	switch {
	case input.EvidenceDigest != read.Candidate.EvidenceDigest:
		writeAccessPolicyError(w, http.StatusConflict, "candidate_evidence_changed")
		return
	case scope == nil || view.ReviewSpec == nil || view.ReviewSpec.Status == reviewSpecStatusDeclaration || view.Observation == nil:
		writeAccessPolicyError(w, http.StatusConflict, "access_review_spec_not_applicable")
		return
	}
	rec, ok := b.product.targets.approvedRecord("ARTEX", job.Scope.TargetRef)
	if !ok {
		writeAccessPolicyError(w, http.StatusConflict, "target_not_approved")
		return
	}
	obs := view.Observation
	stored := reviewStoredRun{identities: map[string]map[string]reviewStoredResponse{}}
	if input.Object != nil {
		stored = readReviewStoredRun(ctx, b.config.RunsDir, job.ID, obs.attemptRef)
	}
	if !validateReviewAnswer(view.Kind, input.Identity, input.Object, stored, obs) ||
		!reviewSpecAnswerInScope(rec, input.Identity, input.Object, obs.Path) {
		writeAccessPolicyError(w, http.StatusBadRequest, "invalid_access_review_spec")
		return
	}
	_, err = b.product.targets.putAccessReviewSpec("ARTEX", rec.Target.ID, productAccessReviewSpec{Kind: view.Kind, Entry: reviewSpecEntryAnswer,
		Identity: input.Identity, Object: input.Object, Source: accessPolicySource{TaskID: job.TaskID, CandidateID: read.Candidate.ID,
			EvidenceDigest: read.Candidate.EvidenceDigest, CallRef: read.Candidate.CallRef}})
	switch {
	case errors.Is(err, errAccessReviewSpecInvalid):
		writeAccessPolicyError(w, http.StatusBadRequest, "invalid_access_review_spec")
		return
	case err != nil && (err.Error() == "target_not_approved" || err.Error() == "target_not_found"):
		writeAccessPolicyError(w, http.StatusConflict, err.Error())
		return
	case err != nil:
		writeAccessPolicyError(w, http.StatusServiceUnavailable, "access_policy_storage_unavailable")
		return
	}
	view, _ = b.candidateAccessView(job, read)
	// 이 후보를 골라 둔 후속 검토(선택 대기)가 있으면 다시 예약한다. 고르지 않은 후보는 행이 없어 아무것도 시작되지 않는다.
	if view.VerificationReady {
		b.scheduleAccessReviewForCandidate(ctx, pool, task, candidateID)
	}
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(view); err != nil {
		logLiveWriteError(r, "access-review-spec", err)
	}
}
