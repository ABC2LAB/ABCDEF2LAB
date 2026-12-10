package db

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// DiagnosticCandidate는 확정 finding이 아닌, 실제 실행 관찰에 연결된 검토 대상이다.
// 기존 fact 저장소를 사용하며 triage/오라클 판정 상태를 재정의하지 않는다.
type DiagnosticCandidate struct {
	SuggestedSeverity string    `json:"suggested_severity,omitempty"`
	SeverityRationale string    `json:"severity_rationale,omitempty"`
	SeveritySource    string    `json:"severity_source,omitempty"`
	ID                int64     `json:"id"`
	TaskID            int64     `json:"task_id"`
	IntentID          int64     `json:"intent_id"`
	RunRef            string    `json:"run_ref"`
	CallRef           string    `json:"call_ref"`
	VulnClass         string    `json:"vulnclass"`
	VerificationClaim string    `json:"verification_claim,omitempty"`
	Name              string    `json:"name"`
	Summary           string    `json:"summary"`
	Remediation       string    `json:"remediation"`
	Classification    string    `json:"classification"`
	Verification      string    `json:"verification"`
	EvidenceVersion   int64     `json:"evidence_version"`
	EvidenceDigest    string    `json:"evidence_digest"`
	ObservedAt        time.Time `json:"observed_at"`
	Evidence          string    `json:"evidence"`
	OutputTruncated   bool      `json:"output_truncated"`
	// LanguageMixed는 모델이 쓴 이름·설명·조치·근거에 한자·가나가 섞인 채 저장됐다는 표시다('다른 언어 섞임').
	// LanguageRewrites는 그 때문에 다시 쓰게 한 횟수(0~MaxDiagnosticLanguageRewrites)다(2026-11-24,
	// agent/e2_diagnostic_candidate_lang.go). 둘 다 0이면 칸을 쓰지 않는다.
	LanguageMixed    bool `json:"language_mixed,omitempty"`
	LanguageRewrites int  `json:"language_rewrites,omitempty"`
	// ClaimedMethod·ClaimedPath는 후보를 낸 모델이 "이 후보는 이 요청에 관한 것"이라고 적은 메서드와 실제 경로다(값이 채워진
	// 경로 그대로, 자리표시·질의 없음). 둘 다 있거나 둘 다 없다. 주장일 뿐 판정 근거가 아니다. 요청이 여러 건인 호출에서 프로그램이
	// 이 주장과 메서드·실제 경로가 글자 그대로 같은 요청만 이 후보의 원본 관찰로 고른다. E② 교차 계정 짝을 우선하고,
	// 맞는 짝이 없으면 귀속 2xx 주장 요청을 고른다(candidateverify.SelectedEvidenceAttempts, 2026-12-07·12-09 결정).
	ClaimedMethod string `json:"claimed_method,omitempty"`
	ClaimedPath   string `json:"claimed_path,omitempty"`
	// ClaimedAttemptRef는 후보를 낸 모델이 근거 호출의 신뢰 결과에서 지목한 요청 하나의 E② 시도 참조다(observations[].attempt_ref,
	// 2026-12-10 작업 72). 있으면 ClaimedMethod·ClaimedPath는 모델이 적은 글이 아니라 후보 도구가 그 시도에서 옮긴 값이고, 회차 끝
	// 근거 고르기는 경로 글자 맞추기 대신 이 시도를 그대로 본다. 12/10 3회차에 주장 경로와 실제 요청이 어긋나거나(자리표시·다른
	// 객체) 같은 경로의 URL이 여럿이라 근거를 못 고른 후보가 있었다. 주장일 뿐 판정 근거가 아니다. 이 칸이 있으면 주장 메서드·경로도
	// 있고, 그 셋이 근거 호출의 관찰 하나와 같아야 한다(Validate).
	ClaimedAttemptRef string `json:"claimed_attempt_ref,omitempty"`
	// AccessKind는 후보를 낸 모델이 후보 도구의 닫힌 칸에 적은 접근통제 종류다(결정안 docs/access-review-followup-decision.md §2):
	// object_level·function_level·none. 칸이 없었거나 값이 목록 밖이면 비어 있다(칸 없는 후보 — 종류는 지금처럼 유형 낱말로 고른다).
	// 종류(어느 검토 경로인지)만 고르고 정책 답·판정에는 쓰지 않는다.
	AccessKind string `json:"access_kind,omitempty"`
	// SaveFence is server-owned metadata outside the immutable candidate payload.
	SaveFence *DiagnosticCandidateSaveFence `json:"-"`
}

// DiagnosticCandidateSaveFence is captured only after the first candidate
// insert commits. AttemptHighWater is the E② execution-wide admitted attempt
// count at that point; it is not a timestamp from a model or another host.
type DiagnosticCandidateSaveFence struct {
	AttemptHighWater uint64    `json:"attempt_high_water"`
	TaskRef          string    `json:"task_ref"`
	RunRef           string    `json:"run_ref"`
	ScopeDigest      string    `json:"scope_digest"`
	PolicyRevision   string    `json:"policy_revision"`
	CapturedAt       time.Time `json:"captured_at"`
}

var ErrDiagnosticCandidate = errors.New("diagnostic_candidate_invalid")

// MaxDiagnosticLanguageRewrites는 한국어 칸 언어 섞임으로 한 후보를 다시 쓰게 하는 최대 횟수다(2026-11-24 사용자 결정).
const MaxDiagnosticLanguageRewrites = 2

const diagnosticCandidateOrigin = "e2_diagnostic_candidate_v1"
const diagnosticCandidateSaveFenceOrigin = "diagnostic_candidate_save_fence_v2"
const MaxDiagnosticCandidates = 10000

func DiagnosticEvidenceDigest(evidence string) string {
	sum := sha256.Sum256([]byte(evidence))
	return hex.EncodeToString(sum[:])
}

func (c DiagnosticCandidate) Validate() error {
	if c.TaskID <= 0 || c.IntentID <= 0 || c.RunRef == "" || c.CallRef == "" ||
		c.Verification != "manual_review_required" || c.EvidenceVersion != 1 ||
		c.ObservedAt.IsZero() || c.ObservedAt.Year() < 1 || c.ObservedAt.Year() > 9999 ||
		c.EvidenceDigest != DiagnosticEvidenceDigest(c.Evidence) {
		return ErrDiagnosticCandidate
	}
	for _, s := range []string{c.RunRef, c.CallRef, c.VulnClass, c.Name, c.Summary, c.Remediation, c.Evidence} {
		if !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
			return ErrDiagnosticCandidate
		}
	}
	if len(c.RunRef) > 256 || len(c.CallRef) > 256 || strings.TrimSpace(c.Name) == "" ||
		len(c.Name) > 512 || strings.TrimSpace(c.VulnClass) == "" || len(c.VulnClass) > 128 ||
		len(c.Summary) > 8192 || len(c.Remediation) > 8192 || len(c.Evidence) > 256<<10 {
		return ErrDiagnosticCandidate
	}
	if c.VerificationClaim != "" && c.VerificationClaim != "html_nosniff_missing" && c.VerificationClaim != "server_version_banner" {
		return ErrDiagnosticCandidate
	}
	// 섞임 표시는 한 번 이상 다시 쓰게 한 뒤에만 붙는다.
	if c.LanguageRewrites < 0 || c.LanguageRewrites > MaxDiagnosticLanguageRewrites || c.LanguageMixed && c.LanguageRewrites < 1 {
		return ErrDiagnosticCandidate
	}
	switch c.Classification {
	case "completed", "policy_not_executed", "partial_policy_denial", "unsupported", "partial_unsupported",
		"result_unknown", "tool_failure", "transient_failure", "forward_not_attempted", "terminated", "isolation_unavailable":
	default:
		return ErrDiagnosticCandidate
	}
	var evidence struct {
		Related []json.RawMessage `json:"related_calls"`
		Trusted struct {
			Classification string `json:"classification"`
			Execution      struct {
				Scope struct {
					TaskRef string `json:"TaskRef"`
					RunRef  string `json:"RunRef"`
				} `json:"scope"`
				IntentID int64 `json:"intent_id"`
			} `json:"execution"`
			Call struct {
				CallRef      string                      `json:"call_ref"`
				IntentID     int64                       `json:"intent_id"`
				Observations []candidateClaimObservation `json:"observations"`
			} `json:"call"`
			OutputTruncated bool `json:"output_truncated"`
		} `json:"trusted"`
	}
	if json.Unmarshal([]byte(c.Evidence), &evidence) != nil ||
		evidence.Trusted.Classification != c.Classification ||
		evidence.Trusted.Execution.Scope.TaskRef != strconv.FormatInt(c.TaskID, 10) ||
		evidence.Trusted.Execution.Scope.RunRef != c.RunRef ||
		evidence.Trusted.Execution.IntentID != c.IntentID ||
		evidence.Trusted.Call.CallRef != c.CallRef ||
		evidence.Trusted.Call.IntentID != c.IntentID ||
		evidence.Trusted.OutputTruncated != c.OutputTruncated {
		return ErrDiagnosticCandidate
	}
	if len(evidence.Related) > 8 {
		return ErrDiagnosticCandidate
	}
	if (c.ClaimedMethod != "" || c.ClaimedPath != "") && !ValidCandidateClaim(c.ClaimedMethod, c.ClaimedPath) {
		return ErrDiagnosticCandidate
	}
	if c.ClaimedAttemptRef != "" && !candidateClaimMatchesAttempt(evidence.Trusted.Call.Observations, c.ClaimedAttemptRef, c.ClaimedMethod, c.ClaimedPath) {
		return ErrDiagnosticCandidate
	}
	if c.AccessKind != "" && !ValidCandidateAccessKind(c.AccessKind) {
		return ErrDiagnosticCandidate
	}
	seen := map[string]bool{c.CallRef: true}
	for _, raw := range evidence.Related {
		var other struct {
			Related []json.RawMessage `json:"related_calls"`
			Trusted struct {
				Classification  string `json:"classification"`
				OutputTruncated bool   `json:"output_truncated"`
				Call            struct {
					CallRef string `json:"call_ref"`
				} `json:"call"`
			} `json:"trusted"`
		}
		if json.Unmarshal(raw, &other) != nil || len(other.Related) > 0 || seen[other.Trusted.Call.CallRef] {
			return ErrDiagnosticCandidate
		}
		seen[other.Trusted.Call.CallRef] = true
		copy := c
		copy.Evidence = string(raw)
		copy.EvidenceDigest = DiagnosticEvidenceDigest(copy.Evidence)
		copy.CallRef = other.Trusted.Call.CallRef
		copy.Classification = other.Trusted.Classification
		copy.OutputTruncated = other.Trusted.OutputTruncated
		// 주장 자원은 후보 자신의 것이다(관련 호출 근거의 형식 검사에는 쓰지 않는다).
		copy.ClaimedMethod, copy.ClaimedPath, copy.ClaimedAttemptRef = "", "", ""
		if copy.Validate() != nil {
			return ErrDiagnosticCandidate
		}
	}
	return nil
}

// RecordDiagnosticCandidate는 신뢰된 E② 어댑터 전용이며 모델의 확정/증거 본문을 받지 않는다.
// task/intent 귀속 확인과 fact/edge 삽입을 같은 트랜잭션으로 처리한다.
func (s *ExplorationStore) RecordDiagnosticCandidate(ctx context.Context, c DiagnosticCandidate) (int64, error) {
	return s.recordDiagnosticCandidate(ctx, c, nil)
}

// RecordDiagnosticCandidateWithFence captures the execution's admitted-attempt
// high-water only after the first candidate insert commits. A duplicate never
// rewrites or backfills the first save fence. If the post-commit capture fails,
// the candidate remains available for review but cannot receive a v2 verdict.
func (s *ExplorationStore) RecordDiagnosticCandidateWithFence(ctx context.Context, c DiagnosticCandidate, capture func() (DiagnosticCandidateSaveFence, error)) (int64, error) {
	if capture == nil {
		return 0, ErrDiagnosticCandidate
	}
	return s.recordDiagnosticCandidate(ctx, c, capture)
}

func (s *ExplorationStore) recordDiagnosticCandidate(ctx context.Context, c DiagnosticCandidate, capture func() (DiagnosticCandidateSaveFence, error)) (int64, error) {
	c = c.NormalizedSeverity()
	if ctx == nil || c.ID != 0 || c.Validate() != nil {
		return 0, ErrDiagnosticCandidate
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var kind string
	err = tx.QueryRowContext(ctx, `SELECT n.kind FROM tasks t JOIN exploration_nodes n ON n.exploration_id=t.exploration_id WHERE t.id=$1 AND t.exploration_id=$2 AND n.id=$3 FOR UPDATE OF n`, c.TaskID, s.expID, c.IntentID).Scan(&kind)
	if err != nil {
		return 0, err
	}
	if kind != KindIntent {
		return 0, ErrDiagnosticCandidate
	}
	// 같은 call/type/name 제출은 기존 후보를 반환한다. 다른 관찰과 이름만으로 합치지 않는다.
	var existing int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM exploration_nodes WHERE exploration_id=$1 AND origin=$2 AND payload->'diagnostic_candidate_v1'->>'run_ref'=$3 AND payload->'diagnostic_candidate_v1'->>'call_ref'=$4 AND payload->'diagnostic_candidate_v1'->>'vulnclass'=$5 AND payload->'diagnostic_candidate_v1'->>'name'=$6 AND payload->'diagnostic_candidate_v1'->>'intent_id'=$7 AND payload->'diagnostic_candidate_v1'->>'evidence_digest'=$8 AND COALESCE(payload->'diagnostic_candidate_v1'->>'verification_claim','')=$9 ORDER BY id LIMIT 1`, s.expID, diagnosticCandidateOrigin, c.RunRef, c.CallRef, c.VulnClass, c.Name, strconv.FormatInt(c.IntentID, 10), c.EvidenceDigest, c.VerificationClaim).Scan(&existing)
	if err == nil {

		err := tx.Commit()
		if err == nil && capture != nil {
			var present bool
			err = s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM exploration_nodes WHERE exploration_id=$1 AND kind='fact' AND state='confirmed' AND origin=$2 AND payload->>'candidate_id'=$3)`, s.expID, diagnosticCandidateSaveFenceOrigin, strconv.FormatInt(existing, 10)).Scan(&present)
			if err == nil && !present {
				err = ErrDiagnosticCandidate
			}
		}
		if err == nil {
			_ = diagnosticlog.Emit(ctx, diagnosticlog.Event{Component: "db", Event: "candidate_duplicate", Stage: "candidate_storage", Status: "manual_review_required", TaskID: c.TaskID, RunRef: c.RunRef, IntentID: c.IntentID, CallRef: c.CallRef, CandidateID: existing})
		}
		return existing, err
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	// fact의 confirmed는 관찰 존재를 뜻한다. 후보 확정 여부는 별도 verification으로 고정한다.
	raw, err := json.Marshal(map[string]any{"summary": "Unconfirmed diagnostic candidate; manual review required", "diagnostic_candidate_v1": c})
	if err != nil {
		return 0, err
	}
	var id int64
	err = tx.QueryRowContext(ctx, `INSERT INTO exploration_nodes(exploration_id,kind,payload,priority,state,origin) VALUES($1,'fact',$2,5,'confirmed',$3) RETURNING id`, s.expID, string(raw), diagnosticCandidateOrigin).Scan(&id)
	if err != nil {
		return 0, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO exploration_edges(exploration_id,src_id,rel,dst_id) VALUES($1,$2,'yields',$3)`, s.expID, c.IntentID, id)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if capture == nil {
		return id, nil
	}
	fence, err := capture()
	if err != nil || fence.AttemptHighWater == 0 || fence.TaskRef != strconv.FormatInt(c.TaskID, 10) || fence.RunRef != c.RunRef || fence.ScopeDigest == "" {
		return id, ErrDiagnosticCandidate
	}
	// Append a separate fact with the existing INSERT permission. The candidate
	// payload is never updated. clock_timestamp() is after the first commit and
	// is for provenance, not cross-host ordering comparisons.
	rawFence, err := json.Marshal(fence)
	if err != nil {
		return id, err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO exploration_nodes(exploration_id,kind,state,origin,payload) VALUES($1,'fact','confirmed',$2,jsonb_build_object('candidate_id',$3::bigint,'task_id',$4::bigint,'fence',jsonb_set($5::jsonb,'{captured_at}',to_jsonb(clock_timestamp()),true)))`, s.expID, diagnosticCandidateSaveFenceOrigin, id, c.TaskID, string(rawFence))
	if err != nil {
		return id, err
	}
	return id, nil
}

// ListDiagnosticCandidates는 연결 task를 합치지 않고 선택한 회차만 읽는다.
// limit+1 사용은 호출자의 책임이며 잘못된/변경된 증거는 부분 성공 대신 오류다.
func (s *ExplorationStore) ListDiagnosticCandidates(taskID int64, runRef string, limit int) ([]DiagnosticCandidate, error) {
	return ListDiagnosticCandidatesQuery(context.Background(), s.db.DB, s.expID, taskID, runRef, limit)
}

type DiagnosticCandidateQueryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// ReadDiagnosticCandidate는 작업 하나의 후보 하나를 같은 읽기 트랜잭션에서 읽는다(판정 상세 조회 candidate selector).
// 없거나 다른 작업·탐색의 노드면 ok=false다. 노드는 있는데 저장 형식·작업 결속이 어긋나면 ErrDiagnosticCandidate다.
func ReadDiagnosticCandidate(ctx context.Context, q DiagnosticCandidateQueryer, explorationID, taskID, id int64) (DiagnosticCandidate, bool, error) {
	rows, err := q.QueryContext(ctx, `SELECT n.payload FROM exploration_nodes n JOIN tasks t ON t.exploration_id=n.exploration_id WHERE n.id=$1 AND t.id=$2 AND n.exploration_id=$3 AND n.origin=$4 AND n.kind='fact' LIMIT 2`,
		id, taskID, explorationID, diagnosticCandidateOrigin)
	if err != nil {
		return DiagnosticCandidate{}, false, err
	}
	defer rows.Close()
	var raw []byte
	found := 0
	for rows.Next() {
		found++
		if found > 1 {
			return DiagnosticCandidate{}, false, ErrDiagnosticCandidate
		}
		if err := rows.Scan(&raw); err != nil {
			return DiagnosticCandidate{}, false, err
		}
	}
	if err := rows.Err(); err != nil {
		return DiagnosticCandidate{}, false, err
	}
	if found == 0 {
		return DiagnosticCandidate{}, false, nil
	}
	c, err := decodeDiagnosticCandidate(id, raw, taskID, "")
	if err != nil {
		return DiagnosticCandidate{}, false, ErrDiagnosticCandidate
	}
	return c, true, nil
}

// ReadDiagnosticCandidateWithFence는 후보의 원본과 최초 저장 뒤 E② 시도
// 상한을 같은 트랜잭션에서 확인한다. 없는 표식을 추정하거나 채우지 않는다.
func ReadDiagnosticCandidateWithFence(ctx context.Context, q DiagnosticCandidateQueryer, explorationID, taskID, id int64) (DiagnosticCandidate, bool, error) {
	c, ok, err := ReadDiagnosticCandidate(ctx, q, explorationID, taskID, id)
	if err != nil || !ok {
		return c, ok, err
	}
	rows, err := q.QueryContext(ctx, `SELECT EXISTS (SELECT 1 FROM exploration_nodes n JOIN exploration_edges e ON e.dst_id=n.id AND e.exploration_id=n.exploration_id AND e.rel='yields' JOIN exploration_nodes src ON src.id=e.src_id AND src.exploration_id=n.exploration_id AND src.kind='intent' WHERE n.id=$1 AND n.exploration_id=$2 AND n.state='confirmed' AND src.id=$3)`, id, explorationID, c.IntentID)
	if err != nil {
		return DiagnosticCandidate{}, false, err
	}
	defer rows.Close()
	var bound bool
	if !rows.Next() || rows.Scan(&bound) != nil || rows.Next() || rows.Err() != nil || !bound {
		return DiagnosticCandidate{}, false, ErrDiagnosticCandidate
	}
	if err := rows.Close(); err != nil {
		return DiagnosticCandidate{}, false, err
	}
	fences, err := q.QueryContext(ctx, `SELECT payload FROM exploration_nodes WHERE exploration_id=$1 AND kind='fact' AND state='confirmed' AND origin=$2 AND payload->>'task_id'=$3 AND payload->>'candidate_id'=$4 ORDER BY id LIMIT 2`, explorationID, diagnosticCandidateSaveFenceOrigin, strconv.FormatInt(taskID, 10), strconv.FormatInt(id, 10))
	if err != nil {
		return DiagnosticCandidate{}, false, err
	}
	defer fences.Close()
	for fences.Next() {
		if c.SaveFence != nil {
			return DiagnosticCandidate{}, false, ErrDiagnosticCandidate
		}
		var raw []byte
		var marker struct {
			CandidateID int64                        `json:"candidate_id"`
			TaskID      int64                        `json:"task_id"`
			Fence       DiagnosticCandidateSaveFence `json:"fence"`
		}
		if fences.Scan(&raw) != nil || json.Unmarshal(raw, &marker) != nil || marker.CandidateID != id || marker.TaskID != taskID || marker.Fence.AttemptHighWater == 0 || marker.Fence.CapturedAt.IsZero() || marker.Fence.TaskRef != strconv.FormatInt(taskID, 10) || marker.Fence.RunRef != c.RunRef {
			return DiagnosticCandidate{}, false, ErrDiagnosticCandidate
		}
		fence := marker.Fence
		c.SaveFence = &fence
	}
	if err := fences.Err(); err != nil {
		return DiagnosticCandidate{}, false, err
	}
	return c, true, nil
}

// ListDiagnosticCandidatesQuery는 보고서의 동일 repeatable-read 트랜잭션에 참여한다.
func ListDiagnosticCandidatesQuery(ctx context.Context, q DiagnosticCandidateQueryer, explorationID, taskID int64, runRef string, limit int) ([]DiagnosticCandidate, error) {
	if taskID <= 0 || limit <= 0 || limit > MaxDiagnosticCandidates+1 {
		return nil, ErrDiagnosticCandidate
	}
	rows, err := q.QueryContext(ctx, `SELECT n.id,n.payload FROM exploration_nodes n JOIN tasks t ON t.exploration_id=n.exploration_id WHERE t.id=$1 AND n.exploration_id=$2 AND n.origin=$3 AND n.kind='fact' AND ($4='' OR n.payload->'diagnostic_candidate_v1'->>'run_ref'=$4) ORDER BY n.id LIMIT $5`, taskID, explorationID, diagnosticCandidateOrigin, runRef, limit)
	candidates, err := readDiagnosticCandidateRows(rows, err, taskID, runRef)
	if err != nil {
		return nil, err
	}
	if err := attachDiagnosticCandidateSaveFences(ctx, q, explorationID, taskID, candidates); err != nil {
		return nil, err
	}
	return candidates, nil
}

const LiveDiagnosticCandidateLimit = 200
const diagnosticCandidateReadBytes = 16 << 20
const liveDiagnosticCandidateRowBytes = 2 << 20

// ListLiveDiagnosticCandidates는 최근 후보를 행과 바이트 상한까지 읽고, 제외된 행이 있는지 반환한다.
func ListLiveDiagnosticCandidates(ctx context.Context, q DiagnosticCandidateQueryer, explorationID, taskID int64, runRef string) ([]DiagnosticCandidate, bool, error) {
	if taskID <= 0 || explorationID <= 0 || runRef == "" {
		return nil, false, ErrDiagnosticCandidate
	}
	// 크기를 먼저 계산하되 상한 밖의 행은 payload나 intent 연결을 읽기 결과에 넣지 않는다.
	// 행 제한을 넘긴 payload에는 상한만큼의 예산을 계산하고, 반환 범위 안에 있으면 검증에서 거부한다.
	rows, err := q.QueryContext(ctx, `
WITH recent AS MATERIALIZED (
  SELECT n.id
  FROM exploration_nodes n
  WHERE n.exploration_id=$2 AND n.origin=$3
    AND EXISTS (SELECT 1 FROM tasks t WHERE t.id=$1 AND t.exploration_id=$2 AND t.deleted_at IS NULL)
    AND COALESCE(NULLIF(n.payload->'diagnostic_candidate_v1'->>'run_ref',''),$4)=$4
  ORDER BY n.id DESC LIMIT ($5::int + 1)
), sized AS MATERIALIZED (
  SELECT n.id, octet_length(n.payload::text) AS bytes
  FROM (SELECT id FROM recent ORDER BY id DESC LIMIT $5) r
  JOIN exploration_nodes n ON n.id=r.id
), visible AS MATERIALIZED (
  SELECT id, bytes FROM (
    SELECT id, bytes, SUM(LEAST(bytes,$6)) OVER (ORDER BY id DESC ROWS UNBOUNDED PRECEDING) AS running_bytes
    FROM sized
  ) budgeted WHERE running_bytes <= $7
)
SELECT n.id, CASE WHEN n.kind='fact' AND n.state='confirmed' AND v.bytes <= $6
  AND EXISTS (SELECT 1 FROM exploration_nodes src
    JOIN exploration_edges e ON e.src_id=src.id AND e.exploration_id=src.exploration_id
    WHERE src.exploration_id=n.exploration_id AND src.kind='intent' AND e.rel='yields'
      AND e.dst_id=n.id AND src.id::text=n.payload->'diagnostic_candidate_v1'->>'intent_id')
  THEN n.payload::text END, FALSE AS truncated
FROM visible v JOIN exploration_nodes n ON n.id=v.id
UNION ALL
SELECT 0, NULL, TRUE
WHERE (SELECT count(*) FROM recent) > (SELECT count(*) FROM visible)
ORDER BY truncated, id DESC`, taskID, explorationID, diagnosticCandidateOrigin, runRef, LiveDiagnosticCandidateLimit, liveDiagnosticCandidateRowBytes, diagnosticCandidateReadBytes)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := []DiagnosticCandidate{}
	var truncated bool
	for rows.Next() {
		var id int64
		var raw []byte
		if err := rows.Scan(&id, &raw, &truncated); err != nil {
			return nil, false, err
		}
		if truncated {
			continue
		}
		c, err := decodeDiagnosticCandidate(id, raw, taskID, runRef)
		if err != nil {
			return nil, false, err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	return out, truncated, nil
}

func readDiagnosticCandidateRows(rows *sql.Rows, err error, taskID int64, runRef string) ([]DiagnosticCandidate, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DiagnosticCandidate{}
	totalBytes := 0
	for rows.Next() {
		var id int64
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		totalBytes += len(raw)
		if totalBytes > diagnosticCandidateReadBytes {
			return nil, ErrDiagnosticCandidate
		}
		c, err := decodeDiagnosticCandidate(id, raw, taskID, runRef)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// DiagnosticCandidateClaim은 저장된 후보의 주장 자원(메서드·실제 경로·시도 참조)을 읽는다. 후보 저장 도구가 저장 뒤에 실제 보관된 기록과
// 방금 낸 제출을 견주는 데 쓴다: 같은 후보를 다시 내면 저장소는 처음 기록을 그대로 돌려주므로(중복 검사), 다른 Worker가
// 저장한 후보여도 응답이 실제 보관 상태를 알릴 수 있다(#1155 이동찬 리뷰).
func (s *ExplorationStore) DiagnosticCandidateClaim(ctx context.Context, taskID, id int64) (method, path, attemptRef string, err error) {
	c, found, err := ReadDiagnosticCandidate(ctx, s.db, s.expID, taskID, id)
	if err != nil {
		return "", "", "", err
	}
	if !found {
		return "", "", "", ErrDiagnosticCandidate
	}
	return c.ClaimedMethod, c.ClaimedPath, c.ClaimedAttemptRef, nil
}

// 후보 도구의 접근통제 종류 칸 값(닫힌 목록). 빈 값은 칸 없는 후보다.
const (
	CandidateAccessKindObject   = "object_level"
	CandidateAccessKindFunction = "function_level"
	CandidateAccessKindNone     = "none"
)

// CandidateAccessKinds는 종류 칸이 받는 값이다(후보 도구 스키마와 같은 목록).
func CandidateAccessKinds() []string {
	return []string{CandidateAccessKindObject, CandidateAccessKindFunction, CandidateAccessKindNone}
}

// ValidCandidateAccessKind는 종류 칸 값이 닫힌 목록 안인지다.
func ValidCandidateAccessKind(kind string) bool {
	return kind == CandidateAccessKindObject || kind == CandidateAccessKindFunction || kind == CandidateAccessKindNone
}

// MaxCandidateClaimPathBytes는 후보가 주장하는 경로 길이 상한이다.
const MaxCandidateClaimPathBytes = 2048

// MaxCandidateClaimAttemptRefBytes는 후보가 지목하는 E② 시도 참조 길이 상한이다(저장 관찰 attempt_ref 칸 상한과 같음).
const MaxCandidateClaimAttemptRefBytes = 128

// candidateClaimObservation은 후보 근거(그 호출의 신뢰 결과)의 관찰 가운데 주장 시도 확인에 쓰는 칸이다.
type candidateClaimObservation struct {
	AttemptRef  string `json:"attempt_ref"`
	Method      string `json:"method"`
	RequestPath string `json:"request_path"`
}

// candidateClaimMatchesAttempt는 지목한 시도가 근거 호출의 관찰 가운데 정확히 하나이고, 그 메서드·실제 경로가 주장과 글자 그대로
// 같은지다. 질의가 붙어 근거에 request_path가 없는 시도는 경로를 여기서 볼 수 없어 메서드만 본다(경로는 후보 도구가 숨긴 비교용
// 경로에서 옮겼고, 회차 끝 근거 고르기가 신뢰 결과의 비교용 경로로 다시 본다). 같은 시도 참조가 둘이면 어느 요청인지 몰라
// 거짓이다. 형식이 틀린 참조·주장도 거짓이다.
func candidateClaimMatchesAttempt(observations []candidateClaimObservation, attemptRef, method, path string) bool {
	if attemptRef == "" || len(attemptRef) > MaxCandidateClaimAttemptRefBytes || !ValidCandidateClaim(method, path) {
		return false
	}
	for _, r := range attemptRef {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	found := 0
	for _, o := range observations {
		if o.AttemptRef != attemptRef {
			continue
		}
		found++
		if found > 1 || o.Method != method || o.RequestPath != "" && o.RequestPath != path {
			return false
		}
	}
	return found == 1
}

// ValidCandidateClaim은 후보의 주장 메서드·경로 형식을 본다. 메서드는 영문 대문자 낱말, 경로는 "/"로 시작하고 질의·조각·공백·제어
// 문자가 없는 실제 경로다. 내용이 맞는지는 보지 않는다(짝 기록과의 비교는 회차 마감이 한다).
func ValidCandidateClaim(method, path string) bool {
	if method == "" || len(method) > 16 || path == "" || len(path) > MaxCandidateClaimPathBytes || path[0] != '/' || !utf8.ValidString(path) {
		return false
	}
	for _, r := range method {
		if r < 'A' || r > 'Z' {
			return false
		}
	}
	for _, r := range path {
		if r <= ' ' || r == 0x7f || r == '?' || r == '#' {
			return false
		}
	}
	return true
}

func decodeDiagnosticCandidate(id int64, raw []byte, taskID int64, runRef string) (DiagnosticCandidate, error) {
	var payload struct {
		Candidate DiagnosticCandidate `json:"diagnostic_candidate_v1"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return DiagnosticCandidate{}, ErrDiagnosticCandidate
	}
	c := payload.Candidate
	if c.ID != 0 || c.TaskID != taskID || (runRef != "" && c.RunRef != runRef) || c.Validate() != nil {
		return DiagnosticCandidate{}, ErrDiagnosticCandidate
	}
	c = c.NormalizedSeverity()
	c.ID = id
	return c, nil
}

// The marker is an append-only fact written after the candidate's first
// commit. A missing marker leaves old candidates reviewable but unconfirmable.
func attachDiagnosticCandidateSaveFences(ctx context.Context, q DiagnosticCandidateQueryer, explorationID, taskID int64, candidates []DiagnosticCandidate) error {
	if len(candidates) == 0 {
		return nil
	}
	byID := make(map[int64]*DiagnosticCandidate, len(candidates))
	for i := range candidates {
		byID[candidates[i].ID] = &candidates[i]
	}
	rows, err := q.QueryContext(ctx, `SELECT payload FROM exploration_nodes WHERE exploration_id=$1 AND kind='fact' AND state='confirmed' AND origin=$2 AND payload->>'task_id'=$3 ORDER BY id LIMIT $4`, explorationID, diagnosticCandidateSaveFenceOrigin, strconv.FormatInt(taskID, 10), MaxDiagnosticCandidates+1)
	if err != nil {
		return err
	}
	defer rows.Close()
	count := 0
	for rows.Next() {
		count++
		if count > MaxDiagnosticCandidates {
			return ErrDiagnosticCandidate
		}
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		var marker struct {
			CandidateID int64                        `json:"candidate_id"`
			TaskID      int64                        `json:"task_id"`
			Fence       DiagnosticCandidateSaveFence `json:"fence"`
		}
		if json.Unmarshal(raw, &marker) != nil || marker.CandidateID <= 0 || marker.TaskID != taskID {
			return ErrDiagnosticCandidate
		}
		if candidate := byID[marker.CandidateID]; candidate != nil {
			if candidate.SaveFence != nil || marker.Fence.AttemptHighWater == 0 || marker.Fence.CapturedAt.IsZero() || marker.Fence.TaskRef != strconv.FormatInt(taskID, 10) || marker.Fence.RunRef != candidate.RunRef {
				return ErrDiagnosticCandidate
			}
			fence := marker.Fence
			candidate.SaveFence = &fence
		}
	}
	return rows.Err()
}

// CountDiagnosticCandidateLanguage는 한 실행(run_ref)의 진단 후보 가운데 한국어 칸 언어 섞임 때문에 다시 쓰게 한 횟수의
// 합과 '다른 언어 섞임' 표시가 붙은 후보 수다(실행 기록 칸, 2026-11-24). 저장되지 않은 다시 쓰기 요청은 세지 않는다.
func CountDiagnosticCandidateLanguage(ctx context.Context, q DiagnosticCandidateQueryer, explorationID int64, runRef string) (rewrites, mixed int, err error) {
	if explorationID <= 0 || runRef == "" {
		return 0, 0, ErrDiagnosticCandidate
	}
	// 다시 쓰기 횟수는 저장 검사(Validate)를 거친 0~2만 있으므로 그 값만 더한다(형 변환 실패로 집계가 깨지지 않게).
	rows, err := q.QueryContext(ctx, `SELECT COALESCE(sum(CASE n.payload->'diagnostic_candidate_v1'->>'language_rewrites' WHEN '1' THEN 1 WHEN '2' THEN 2 ELSE 0 END),0),
  COALESCE(sum(CASE WHEN n.payload->'diagnostic_candidate_v1'->>'language_mixed'='true' THEN 1 ELSE 0 END),0)
FROM exploration_nodes n
WHERE n.exploration_id=$1 AND n.origin=$2 AND n.kind='fact' AND n.payload->'diagnostic_candidate_v1'->>'run_ref'=$3`, explorationID, diagnosticCandidateOrigin, runRef)
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()
	if !rows.Next() {
		return 0, 0, errors.Join(ErrDiagnosticCandidate, rows.Err())
	}
	if err := rows.Scan(&rewrites, &mixed); err != nil {
		return 0, 0, err
	}
	return rewrites, mixed, rows.Err()
}
