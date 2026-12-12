package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
	actool "github.com/Autumn-27/norma/tool"
)

type e2DiagnosticObservation struct {
	Evidence       string
	At             time.Time
	Classification string
	Truncated      bool
	// ComparePaths는 질의가 붙어 request_path가 빈 시도의 질의 뺀 비교용 경로다(시도 참조 → 경로). 모델 입력과 후보 근거에는
	// 싣지 않고(ModelObservations), 후보가 그 시도를 지목했을 때 주장 경로를 옮기는 데만 쓴다(작업 72: 질의 ID 객체 요청은
	// 모델이 주장 경로를 베낄 칸이 없어 근거를 못 골랐다).
	ComparePaths map[string]string
}

func (s *e2HTTPToolState) observeDiagnostic(execution E2HTTPScope, intentID int64, command string, result e2runner.Result) {
	t := result.Trusted
	if t.Call.CallRef == "" || t.Call.IntentID != intentID || t.Execution.IntentID != intentID {
		return
	}
	// 모델이 증거 본문/버전/실행 상태를 채우지 못하도록 실제 도구 반환 직전에 복사한다.
	// 후보 근거는 저장 기록이다. 제품 기록은 대상 응답·시험 계정 자격·세션 값을 가리지 않고(절대규칙 2, 2026-11-26 DLP
	// 폐기), 뒤에 모델 입력(후보 검증)으로 다시 갈 수 있으므로 E③ 표식·제어 비밀만 가린다(RedactRecord).
	// 응답 구조 근거는 종료 뒤 저장 관찰(ProjectTrustedSelected)에만 옮긴다. 후보 근거 원문에는 넣지 않아 이 사본이 독립 근거처럼
	// 쓰이지 않게 한다. 비교용 경로 칸(RequestComparePath)도 회차 끝 근거 고르기 전용이라 후보 근거에 넣지 않는다(후보 근거는 뒤에
	// 후보 검증 모델 입력으로 갈 수 있다, 이슈 #1214).
	result.Trusted.Call.ResponseEvidence = nil
	var comparePaths map[string]string
	for _, o := range result.Trusted.Call.Observations {
		if o.AttemptRef != "" && o.RequestPath == "" && o.RequestComparePath != "" {
			if comparePaths == nil {
				comparePaths = map[string]string{}
			}
			comparePaths[o.AttemptRef] = o.RequestComparePath
		}
	}
	result.Trusted.Call.Observations = e2proxy.ModelObservations(result.Trusted.Call.Observations)
	safeCommand := string(execution.RedactRecord([]byte(command)))
	result.ToolOutput = string(execution.RedactRecord([]byte(result.ToolOutput)))
	// JSON escaping 팽창까지 계산한다. 원문 전체를 보존했다고 주장하지 않고
	// 일부 관찰을 남겨 큰 출력만으로 후보가 사라지지 않게 한다.
	captureTruncated := false
	clonedObservations := false
	var raw []byte
	for {
		var err error
		raw, err = json.Marshal(struct {
			e2runner.Result
			Command          string `json:"command"`
			CaptureTruncated bool   `json:"capture_truncated"`
		}{result, safeCommand, captureTruncated})
		if err != nil {
			return
		}
		if len(raw) <= 256<<10 {
			break
		}
		captureTruncated = true
		result.Trusted.OutputTruncated = true
		if len(result.ToolOutput) > 1024 {
			result.ToolOutput = diagnosticUTF8Prefix(result.ToolOutput, len(result.ToolOutput)/2)
		} else if len(safeCommand) > 1024 {
			safeCommand = diagnosticUTF8Prefix(safeCommand, len(safeCommand)/2)
		} else {
			// 32개의 표시 전용 request_target은 JSON 이스케이프 뒤 256KiB를 넘길 수 있다.
			// 후보 근거를 통째로 잃기 전에 뒤 관찰부터 표시값만 버린다. 원본 결과는 건드리지 않는다.
			if !clonedObservations {
				result.Trusted.Call.Observations = slices.Clone(result.Trusted.Call.Observations)
				clonedObservations = true
			}
			removed := false
			for i := len(result.Trusted.Call.Observations) - 1; i >= 0; i-- {
				if result.Trusted.Call.Observations[i].RequestTarget != "" {
					result.Trusted.Call.Observations[i].RequestTarget = ""
					removed = true
					break
				}
			}
			if !removed {
				return
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.observations == nil {
		s.observations = map[string]e2DiagnosticObservation{}
	}
	if len(s.observations) >= E2HTTPMaxTaskCalls {
		return
	}
	s.observations[t.Call.CallRef] = e2DiagnosticObservation{string(raw), time.Now().UTC(), t.Classification, result.Trusted.OutputTruncated, comparePaths}
}

type diagnosticCandidateStore interface {
	RecordDiagnosticCandidate(context.Context, db.DiagnosticCandidate) (int64, error)
}

// diagnosticCandidateClaimReader는 저장된 후보의 주장 자원을 다시 읽는 저장소다. 저장 뒤 실제 보관 상태를 응답에 알리는 데 쓴다.
type diagnosticCandidateClaimReader interface {
	DiagnosticCandidateClaim(ctx context.Context, taskID, id int64) (method, path, attemptRef string, err error)
}

type diagnosticCandidateFenceStore interface {
	RecordDiagnosticCandidateWithFence(context.Context, db.DiagnosticCandidate, func() (db.DiagnosticCandidateSaveFence, error)) (int64, error)
}

func newE2DiagnosticCandidateTool(store diagnosticCandidateStore, binding E2HTTPExecution, state *e2HTTPToolState, onSaved ...func()) actool.CoreTool {
	// 같은 워커 안의 중복 제출은 순차 처리하고 DB는 intent 잠금으로 중복을 제어한다.
	var mu sync.Mutex
	// languagePending은 한국어 칸 언어 섞임으로 다시 쓰기를 기다리는 후보다(e2_diagnostic_candidate_lang.go). 같은 호출·
	// 유형·증거 digest(candidateLanguagePendingKey)면 이름이 달라도 고친 판으로 본다 — 이름도 다시 쓰게 하므로 후보가 둘로
	// 갈리지 않게 한다. 같은 호출이라도 유형·증거가 다른 후보는 따로 기다린다. held는 붙잡아 둔 마지막 제출이고, 모델이 다시
	// 내지 않고 끝나면 Worker 끝에서 '다른 언어 섞임' 표시를 붙여 저장한다(후보를 잃지 않는다, flushHeldCandidates).
	// languageDone은 다시 쓰게 한 뒤 저장한 후보(저장소 기준 candidateLanguageKey)의 다시 쓰기 횟수다. 같은 후보를 다시
	// 내면 또 다시 쓰게 하지 않고 그 횟수로 저장한다.
	//
	// 같은 자리에 주장 자원 칸(claimed_method·claimed_path)을 기다리는 객체 수준 후보도 둔다(claimHeld). 요청이 여러 건인
	// 호출을 근거로 칸 없이 온 객체 수준 후보는 저장 전에 한 번만 붙잡고 칸을 채워 다시 내게 한다. 다시 낸 판은 칸이 있든 없든 저장하고, 다시 내지 않으면 Worker가
	// 어떻게 끝나든 끝에서 주장 없이 저장한다(후보를 잃지 않는다 — 사용자 결정 2026-12-07, #1155 윤재상 봇 P2: 저장한 뒤
	// 알리면 다시 낸 판이 중복 검사에 걸려 주장이 버려진다).
	type languageWait struct {
		asks      int
		held      db.DiagnosticCandidate
		claimHeld bool
		// kindState는 붙잡은 제출의 종류 칸 상태다(값·absent·invalid). 끝날 때 저장하면 이 상태로 센다.
		kindState string
	}
	languagePending := map[string]*languageWait{}
	languageDone := map[string]int{}
	// claimAsked는 주장 자원 칸을 채워 다시 내라고 한 번 물은 후보(candidateLanguagePendingKey)다. 후보당 한 번만 묻는다.
	claimAsked := map[string]bool{}
	// savedClaims는 이 도구가 저장한 후보(저장소 중복 검사와 같은 열쇠 candidateLanguageKey)의 주장 자원이다. 같은 후보를
	// 다시 내면 저장소는 처음 저장한 기록을 그대로 돌려준다(주장을 고쳐 내도 바뀌지 않는다). 응답이 실제 보관 상태를 알리도록
	// 저장 뒤에 보관된 기록의 주장을 다시 읽어 방금 낸 제출과 견준다(diagnosticCandidateClaimReader — 다른 Worker의 도구가
	// 저장한 후보여도 맞다). 이 맵은 다시 읽지 못하는 저장소의 대비책이고, 그대로 또 낸 제출을 로그에 다시 세지 않는 데 쓴다
	// (#1155 윤재상 봇 P2·이동찬 리뷰).
	type savedClaim struct{ method, path, attemptRef string }
	savedClaims := map[string]savedClaim{}
	saved := func(ctx context.Context, c db.DiagnosticCandidate, event func(name, status, reason, ref string)) (int64, bool) {
		var id int64
		var err error
		// Selected verification uses the same post-save E² attempt fence for
		// every candidate class. Legacy runs retain their previous behavior.
		if fenced, ok := store.(diagnosticCandidateFenceStore); ok && (candidateverify.SupportedV2(c) || binding.CaptureSelectedProof) {
			id, err = fenced.RecordDiagnosticCandidateWithFence(ctx, c, func() (db.DiagnosticCandidateSaveFence, error) {
				if binding.Runner == nil {
					return db.DiagnosticCandidateSaveFence{}, db.ErrDiagnosticCandidate
				}
				view := binding.Runner.SnapshotForIntent(c.IntentID)
				if !view.AuditComplete || view.IntentID != c.IntentID || view.Scope.TaskRef != strconv.FormatInt(c.TaskID, 10) || view.Scope.RunRef != c.RunRef || view.Counts.Attempts == 0 {
					return db.DiagnosticCandidateSaveFence{}, db.ErrDiagnosticCandidate
				}
				scope, marshalErr := json.Marshal(view.Scope)
				if marshalErr != nil {
					return db.DiagnosticCandidateSaveFence{}, marshalErr
				}
				return db.DiagnosticCandidateSaveFence{AttemptHighWater: view.Counts.Attempts, TaskRef: view.Scope.TaskRef, RunRef: view.Scope.RunRef, ScopeDigest: db.DiagnosticEvidenceDigest(string(scope)), PolicyRevision: view.PolicyRevision}, nil
			})
		} else {
			id, err = store.RecordDiagnosticCandidate(ctx, c)
		}
		if err != nil {
			event("candidate_saved", "failed", "candidate_store_failed", c.CallRef)
			return 0, false
		}
		event("candidate_saved", "manual_review_required", "", c.CallRef)
		for _, done := range onSaved {
			if done != nil {
				done()
			}
		}
		if binding.OnCandidateSaved != nil {
			binding.OnCandidateSaved(c)
		}
		return id, true
	}
	if state != nil && store != nil {
		state.mu.Lock()
		state.candidateFlush = func(ctx context.Context) {
			mu.Lock()
			defer mu.Unlock()
			refs := make([]string, 0, len(languagePending))
			for ref := range languagePending {
				refs = append(refs, ref)
			}
			sort.Strings(refs)
			for _, ref := range refs {
				c, kindState := languagePending[ref].held, languagePending[ref].kindState
				delete(languagePending, ref)
				diagnosticAgentEvent(ctx, diagnosticlog.Event{Event: "candidate_access_kind_checked", Stage: "candidate_storage", Status: "completed",
					ReasonCode: "candidate_access_kind_" + kindState, TaskID: binding.TaskID, RunRef: binding.RunRef, IntentID: binding.IntentID, CallRef: c.CallRef, Tool: "submit_diagnostic_candidate"})
				// 끝날 때 저장하는 후보의 주장 칸 상태도 센다. 칸을 기다리던 객체 수준 후보는 다시 내지 않은 것(unanswered)이다.
				diagnosticAgentEvent(ctx, diagnosticlog.Event{Event: "candidate_claim_checked", Stage: "candidate_storage", Status: "completed",
					ReasonCode: candidateClaimEndReason(c), TaskID: binding.TaskID, RunRef: binding.RunRef, IntentID: binding.IntentID, CallRef: c.CallRef, Tool: "submit_diagnostic_candidate"})
				saved(ctx, c, func(name, status, reason, ref string) {
					diagnosticAgentEvent(ctx, diagnosticlog.Event{Event: name, Stage: "candidate_storage", Status: status, ReasonCode: reason, TaskID: binding.TaskID, RunRef: binding.RunRef, IntentID: binding.IntentID, CallRef: ref, Tool: "submit_diagnostic_candidate"})
				})
			}
		}
		state.mu.Unlock()
	}
	schema := map[string]any{"type": "object", "additionalProperties": false, "properties": map[string]any{
		"suggested_severity":  map[string]any{"type": "string", "enum": []string{"critical", "high", "medium", "low", "info"}},
		"severity_rationale":  map[string]any{"type": "string", "maxLength": db.MaxSeverityRationaleBytes, "description": "A short single-line Korean explanation grounded in actual observed impact and known prerequisites. Keep it within 1,024 UTF-8 bytes (about 300 Korean characters); long explanations are truncated at a UTF-8 boundary with an explicit omission marker. No credentials or invented CVSS."},
		"related_call_refs":   map[string]any{"type": "array", "maxItems": 8, "items": map[string]any{"type": "string", "maxLength": 256}},
		"call_ref":            map[string]any{"type": "string", "maxLength": 256},
		"claimed_method":      map[string]any{"type": "string", "maxLength": 16, "description": "HTTP method of the one request this candidate is about, for example GET. For IDOR/BOLA candidates, provide this together with claimed_path, or provide claimed_attempt_ref instead. Optional for other types."},
		"claimed_path":        map[string]any{"type": "string", "maxLength": db.MaxCandidateClaimPathBytes, "description": "The actual path of that one request exactly as it was sent: real values filled in, no placeholders such as {id}, :id or <id>, no scheme or host, no query string. Copy observations[].request_path from this call's trusted result when present. For IDOR/BOLA candidates, provide this together with claimed_method, or provide claimed_attempt_ref instead. Optional for other types."},
		"claimed_attempt_ref": map[string]any{"type": "string", "maxLength": db.MaxCandidateClaimAttemptRefBytes, "description": "The attempt_ref of the one request this candidate is about, copied from this call_ref's trusted result (observations[].attempt_ref). Prefer it to typing claimed_method and claimed_path: the host takes the method and the actual path from that request, so they cannot be mistyped. For an IDOR/BOLA candidate name the object request that the other account sent. Optional."},
		"vulnclass":           map[string]any{"type": "string", "maxLength": 128},
		"access_kind":         map[string]any{"type": "string", "enum": db.CandidateAccessKinds(), "description": "Which kind of access control problem this candidate is about. Always set it and choose exactly one. object_level: the account may call this endpoint, but the object it reached belongs to another account (IDOR/BOLA). function_level: the account's role must not be able to use this function or endpoint at all (BFLA, for example a normal member using an admin function). none: every other vulnerability type (for example injection, XSS, misconfiguration). This value alone selects which follow-up review the candidate goes to; the vulnclass wording does not override it. Without it the review is chosen from the vulnclass wording, and a candidate whose wording mentions both kinds or uses no standard English term cannot continue to follow-up review. It does not confirm anything."},
		"verification_claim":  map[string]any{"type": "string", "enum": []string{"html_nosniff_missing", "server_version_banner"}, "description": "Optional legacy metadata for historical passive/v2 records. It does not confirm a new candidate and does not require additional target calls."},
		"name":                map[string]any{"type": "string", "maxLength": 512, "description": "A short title for the reviewer, written in Korean. If it names the request path, write the actual path of the request this candidate is about (the same value as claimed_path, real values filled in), never a documented placeholder such as {id}, :id or <id>."},
		"summary":             map[string]any{"type": "string", "maxLength": 8192},
		"remediation":         map[string]any{"type": "string", "maxLength": 8192},
	}, "required": []string{"call_ref", "vulnclass", "name", "summary"}}
	// 제공자에게는 정상 문자열 스키마를 알리되, 새 선택 평가 두 칸이나 주장 자원 두 칸, 종류 칸의 형식만 잘못되어도 스키마 검사에서
	// 후보가 사라지지 않게 한다(주장 자원 칸과 종류 칸은 아래에서 따로 본다).
	// RawInput은 아래의 핵심/기존 필드 스키마·엄격 디코더·후보 결속 검사를 대신하지 않는다.
	coreProperties := map[string]any{}
	for key, value := range schema["properties"].(map[string]any) {
		if key != "suggested_severity" && key != "severity_rationale" && key != "claimed_method" && key != "claimed_path" && key != "claimed_attempt_ref" && key != "access_kind" {
			coreProperties[key] = value
		}
	}
	coreSchema := map[string]any{"type": "object", "properties": coreProperties, "required": []any{"call_ref", "vulnclass", "name", "summary"}}
	return actool.Build(actool.Spec{
		Name:        "submit_diagnostic_candidate",
		Description: "Preserve a potential vulnerability for review using an actual Bash call_ref from this intent. This tool cannot confirm a vulnerability, change approval, send requests, or invent evidence. Always set access_kind (object_level, function_level or none): it selects which follow-up review the candidate goes to, and a candidate without it may not continue to follow-up review. Prefer claimed_attempt_ref: copy observations[].attempt_ref for the one request this candidate is about from that call's trusted result. The host fills claimed_method and claimed_path from that request, including requests with a query string. Otherwise, set both claimed_method and claimed_path to its HTTP method and actual path exactly as sent. For IDOR/BOLA candidates, name the object request made by the other account; a candidate without this reference or both fields is still recorded but cannot continue to follow-up review. Include related_call_refs only for separately recorded calls already available; do not make requests to satisfy a fixed verification claim or count. Explain plausible normal behavior in the summary. Display text must be Korean. Optionally suggest severity only from observed impact, resource sensitivity and known prerequisites in a completed HTTP observation; never infer a rating from the vulnerability class alone. Omit the estimate when evidence is insufficient. Estimates never confirm a finding.",
		Schema:      schema,
		RawInput:    true,
		Concurrent:  func(json.RawMessage) bool { return false },
		Run: func(ctx context.Context, input json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			event := func(name, status, reason, ref string) {
				diagnosticAgentEvent(ctx, diagnosticlog.Event{Event: name, Stage: "candidate_storage", Status: status, ReasonCode: reason, TaskID: binding.TaskID, RunRef: binding.RunRef, IntentID: binding.IntentID, CallRef: ref, Tool: "submit_diagnostic_candidate"})
			}
			event("candidate_submitted", "started", "", "")
			mu.Lock()
			defer mu.Unlock()
			if store == nil || state == nil || binding.Runner == nil || len(input) > 24<<10 {
				event("candidate_validated", "failed", "candidate_unavailable", "")
				return actool.Errorf("diagnostic_candidate_unavailable"), nil
			}
			execution := binding.Runner
			if execution == nil {
				event("candidate_validated", "failed", "candidate_unavailable", "")
				return actool.Errorf("diagnostic_candidate_unavailable"), nil
			}
			// call_ref 없이 지목한 시도만 준 제출은 그 시도가 있는 이 의도의 근거 호출로 call_ref를 채운다(작업 84).
			state.mu.Lock()
			input, callRefFilled := candidateInputWithCallRef(input, state.observations)
			state.mu.Unlock()
			properties, _ := schema["properties"].(map[string]any)
			if err := actool.ValidateInput(coreSchema, input); err != nil || candidateRequiredBlank(input) {
				event("candidate_validated", "failed", "candidate_input_invalid", "")
				return actool.Errorf(candidateInputProblem(input, properties, err)), nil
			}
			var in struct {
				SuggestedSeverity json.RawMessage `json:"suggested_severity"`
				SeverityRationale json.RawMessage `json:"severity_rationale"`
				RelatedCallRefs   []string        `json:"related_call_refs"`
				ClaimedMethod     json.RawMessage `json:"claimed_method"`
				ClaimedPath       json.RawMessage `json:"claimed_path"`
				ClaimedAttemptRef json.RawMessage `json:"claimed_attempt_ref"`
				AccessKind        json.RawMessage `json:"access_kind"`
				CallRef           string          `json:"call_ref"`
				VulnClass         string          `json:"vulnclass"`
				VerificationClaim string          `json:"verification_claim"`
				Name              string          `json:"name"`
				Summary           string          `json:"summary"`
				Remediation       string          `json:"remediation"`
			}
			decoder := json.NewDecoder(bytes.NewReader(input))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&in); err != nil {
				event("candidate_validated", "failed", "candidate_input_invalid", "")
				return actool.Errorf(candidateInputProblem(input, properties, err)), nil
			}
			if _, err := decoder.Token(); err != io.EOF {
				event("candidate_validated", "failed", "candidate_input_invalid", "")
				return actool.Errorf(candidateInputProblem(input, properties, errors.New("extra data after the JSON object"))), nil
			}
			state.mu.Lock()
			observed, ok := state.observations[in.CallRef]
			var related []json.RawMessage
			seen := map[string]bool{in.CallRef: true}
			if len(in.RelatedCallRefs) > 8 {
				ok = false
			}
			sort.Strings(in.RelatedCallRefs)
			for _, ref := range in.RelatedCallRefs {
				other, found := state.observations[ref]
				if !found || seen[ref] {
					ok = false
					break
				}
				seen[ref] = true
				related = append(related, json.RawMessage(other.Evidence))
			}
			state.mu.Unlock()
			if !ok {
				event("candidate_validated", "failed", "candidate_observation_not_found", "")
				return actool.Errorf("diagnostic_candidate_observation_not_found"), nil
			}
			if len(related) > 0 {
				var envelope map[string]json.RawMessage
				if json.Unmarshal([]byte(observed.Evidence), &envelope) != nil {
					event("candidate_validated", "failed", "candidate_observation_invalid", "")
					return actool.Errorf("diagnostic_candidate_observation_invalid"), nil
				}
				rawRelated, err := json.Marshal(related)
				if err != nil {
					event("candidate_validated", "failed", "candidate_observation_invalid", "")
					return actool.Errorf("diagnostic_candidate_observation_invalid"), nil
				}
				envelope["related_calls"] = rawRelated
				combined, err := json.Marshal(envelope)
				if err != nil || len(combined) > 256<<10 {
					event("candidate_validated", "failed", "candidate_evidence_too_large", "")
					return actool.Errorf("diagnostic_candidate_evidence_too_large"), nil
				}
				observed.Evidence = string(combined)
			}
			redact := func(s string) string { return string(execution.RedactRecord([]byte(s))) }
			candidate := db.DiagnosticCandidate{
				TaskID: binding.TaskID, IntentID: binding.IntentID, RunRef: binding.RunRef, CallRef: in.CallRef,
				VulnClass: redact(in.VulnClass), VerificationClaim: in.VerificationClaim, Name: redact(in.Name), Summary: redact(in.Summary), Remediation: redact(in.Remediation),
				Classification: observed.Classification, Verification: "manual_review_required", EvidenceVersion: 1,
				Evidence: observed.Evidence, EvidenceDigest: db.DiagnosticEvidenceDigest(observed.Evidence), ObservedAt: observed.At,
				OutputTruncated: observed.Truncated,
			}
			var severity, rationale string
			if json.Unmarshal(in.SuggestedSeverity, &severity) == nil && json.Unmarshal(in.SeverityRationale, &rationale) == nil {
				candidate.SuggestedSeverity, candidate.SeverityRationale, candidate.SeveritySource = severity, boundedSeverityRationale(redact(rationale)), db.WorkerEstimate
			}
			candidate = candidate.NormalizedSeverity()
			// 주장 자원(메서드·실제 경로): 후보가 어느 요청에 관한 것인지 적는 칸이다. 형식이 맞는 값만 후보에 남긴다. 없거나 틀려도
			// 후보는 잃지 않는다(아래에서 객체 수준 후보를 한 번 붙잡았다가, 끝내 없으면 주장 없이 저장한다).
			// 종류 칸: 닫힌 목록 값만 후보에 남긴다. 없거나 목록 밖이어도 후보는 잃지 않고 칸 없는 후보로 저장한다(종류는 지금처럼
			// 유형 낱말로 고른다, 결정안 access-review-followup-decision §2). 칸을 채우는 비율을 보려고 상태를 진단 로그에 남긴다.
			kindState := "absent"
			if candidateClaimGiven(in.AccessKind) {
				kindState = "invalid"
				var kind string
				if json.Unmarshal(in.AccessKind, &kind) == nil && db.ValidCandidateAccessKind(kind) {
					candidate.AccessKind, kindState = kind, kind
				}
			}
			attemptGiven := candidateClaimGiven(in.ClaimedAttemptRef)
			claimGiven := attemptGiven || candidateClaimGiven(in.ClaimedMethod) || candidateClaimGiven(in.ClaimedPath)
			objectLevel := candidateverify.ObjectLevelCandidate(candidate)
			claimState := "missing" // 칸 없음
			// 지목한 시도(claimed_attempt_ref)가 근거 호출에 있으면 주장 메서드·경로를 그 시도에서 옮긴다(작업 72). 모델이 적은
			// 메서드·경로와 다르면 시도 쪽이 맞다. 시도를 못 쓰면 지금처럼 적은 메서드·경로를 본다(후보는 잃지 않는다).
			attemptNote := ""
			if attemptGiven {
				if ref, method, path, ok := candidateAttemptClaim(in.ClaimedAttemptRef, observed, redact); ok {
					candidate.ClaimedAttemptRef, candidate.ClaimedMethod, candidate.ClaimedPath = ref, method, path
					claimState = "filled"
					if candidateClaimGiven(in.ClaimedMethod) || candidateClaimGiven(in.ClaimedPath) {
						if typedMethod, typedPath, typed := candidateClaim(in.ClaimedMethod, in.ClaimedPath, redact); !typed || typedMethod != method || typedPath != path {
							attemptNote = candidateClaimFromAttemptNote
						}
					}
				} else {
					attemptNote = candidateAttemptUnusedNote
				}
			}
			if claimState != "filled" {
				if method, path, ok := candidateClaim(in.ClaimedMethod, in.ClaimedPath, redact); ok {
					candidate.ClaimedMethod, candidate.ClaimedPath = method, path
					claimState = "filled"
				} else if claimGiven {
					claimState = "invalid" // 칸은 있는데 형식이 틀림
				}
			}
			// 화면 제목 속 문서 경로 틀({id}·:id·<id>)을 주장 경로나 근거 호출이 보낸 실제 요청 경로로 바꾼다. 바꾼 제목이 저장
			// 검사를 못 넘으면(길이 상한 등) 원래 제목을 둔다 — 제목 때문에 후보를 잃지 않는다.
			named := candidate
			named.Name = candidateNameWithActualPaths(named.Name, named.ClaimedPath, candidateObservedPaths(observed.Evidence, redact))
			if named.Validate() == nil {
				candidate = named
			}
			// 한국어 칸 언어 섞임은 저장될 글(가린 뒤)로 본다. 섞이면 붙잡아 두고 섞인 칸·조각을 짚어 다시 쓰게 하며(최대
			// db.MaxDiagnosticLanguageRewrites번), 그래도 섞이면 표시를 붙여 저장한다(회차·후보를 막지 않는다).
			findings := candidateLanguageFindings(candidate)
			mixed := len(findings) > 0
			pendingKey, doneKey := candidateLanguagePendingKey(candidate), candidateLanguageKey(candidate)
			asks, done := languageDone[doneKey]
			if wait := languagePending[pendingKey]; wait != nil {
				asks, done = wait.asks, false
			}
			if asks > 0 {
				candidate.LanguageMixed, candidate.LanguageRewrites = mixed, asks
			}
			if candidate.Validate() != nil {
				event("candidate_validated", "failed", "candidate_binding_invalid", "")
				return actool.Errorf("diagnostic_candidate_binding_invalid"), nil
			}
			if mixed && !done && asks < db.MaxDiagnosticLanguageRewrites {
				asks++
				candidate.LanguageMixed, candidate.LanguageRewrites = true, asks
				// 앞서 붙잡아 둔 제출은 버리고 이번 제출을 붙잡는다(끝까지 안 고쳐지면 가장 나중 판을 표시와 함께 저장).
				languagePending[pendingKey] = &languageWait{asks: asks, held: candidate, kindState: kindState}
				event("candidate_validated", "failed", "candidate_language_mixed", in.CallRef)
				return actool.Errorf(candidateLanguageRewriteRequest(findings, asks)), nil
			}
			// 객체 수준 후보에 주장 자원 칸이 없으면 저장 전에 한 번만 붙잡는다. 다음 회차에서 모델이 안내를 듣고 칸을 채우는 비율을
			// 보려고 진단 로그(candidate_claim_checked)에 붙잡음(held_*)·다시 냄(refilled·still_*)·끝날 때 저장(unanswered)을
			// 사유 코드로 나눠 남긴다. 상태 값 incomplete는 진단 로그 자체가 불완전하다는 뜻이라 쓰지 않는다.
			claimEvent := func(reason string) {
				event("candidate_claim_checked", "completed", "candidate_claim_"+reason, in.CallRef)
			}
			// 주장은 요청이 여러 건인 호출에서만 쓰인다(요청 1건 호출은 그 관찰이 그대로 원본이다). 그런 호출의 후보는 붙잡지 않는다.
			claimNeeded := objectLevel && claimState != "filled" && candidateCallRequests(candidate.Evidence) > 1
			if claimNeeded && !claimAsked[pendingKey] {
				claimAsked[pendingKey] = true
				languagePending[pendingKey] = &languageWait{asks: asks, held: candidate, claimHeld: true, kindState: kindState}
				claimEvent("object_held_" + claimState)
				return actool.Errorf(candidateClaimAsk), nil
			}
			claimKind := "other"
			if objectLevel {
				claimKind = "object"
			}
			claimValue := savedClaim{candidate.ClaimedMethod, candidate.ClaimedPath, candidate.ClaimedAttemptRef}
			// 처음 저장이라면 남길 사유·안내다(이미 저장된 후보를 다시 낸 경우는 저장 뒤에 정한다).
			claimReason, claimNote := claimKind+"_"+claimState, ""
			switch {
			case objectLevel && claimState == "filled" && claimAsked[pendingKey]:
				claimReason = "object_refilled"
			case objectLevel && claimState == "filled":
			case claimNeeded:
				claimReason, claimNote = "object_still_"+claimState, candidateClaimMissingNote
			case objectLevel:
				claimReason = "object_not_needed"
			case claimState == "invalid":
				claimNote = candidateClaimInvalidNote
			}
			event("candidate_validated", "succeeded", "", in.CallRef)
			id, ok := saved(ctx, candidate, event)
			if !ok {
				// 다시 쓴 제출을 저장하지 못하면 붙잡아 둔 첫 제출은 그대로 둔다(Worker 끝에 표시를 붙여 저장해 후보를 잃지 않는다).
				return actool.Errorf("diagnostic_candidate_store_failed"), nil
			}
			// 고친 판(또는 표시를 붙인 판)을 저장했으니 붙잡아 둔 제출은 버린다(이름이 바뀌었어도 같은 후보).
			delete(languagePending, pendingKey)
			if asks > 0 {
				languageDone[doneKey] = asks
			}
			// 이미 저장된 후보를 다시 낸 것인지, 보관된 주장이 방금 낸 것과 같은지 정한다. 저장소에서 보관된 주장을 다시 읽었으면
			// 그 실제 값과의 비교가 최종 판단이다(다른 Worker가 저장한 후보여도, 앞서 다른 주장으로 냈다가 보관 값으로 다시 내도
			// 맞다 — #1155 이동찬 리뷰). 재조회에 실패하면 보관된 주장 상태는 확인 불가로 응답한다.
			keptClaim, seenBefore := savedClaims[doneKey]
			kindNote := ""
			if !seenBefore {
				// 이 도구가 처음 저장한 후보만 종류 칸 상태를 센다(같은 후보를 다시 낸 것은 저장 기록이 바뀌지 않는다).
				event("candidate_access_kind_checked", "completed", "candidate_access_kind_"+kindState, in.CallRef)
				if kindState == "invalid" {
					kindNote = candidateAccessKindInvalidNote
				}
			}
			readBack := false
			readFailed := false
			if reader, canRead := store.(diagnosticCandidateClaimReader); canRead {
				if method, path, attemptRef, readErr := reader.DiagnosticCandidateClaim(ctx, candidate.TaskID, id); readErr != nil {
					readFailed = true
					log.Printf("[e2-http] intent %d 저장한 후보 %d의 주장 자원을 다시 읽지 못함: %v", binding.IntentID, id, readErr)
				} else {
					keptClaim, readBack = savedClaim{method, path, attemptRef}, true
				}
			}
			if !readBack && !seenBefore {
				// 임시 입력값을 기억한다. 재조회 실패 때는 아래에서 보관 상태를 확인 불가로 표시한다.
				keptClaim = claimValue
			}
			savedClaims[doneKey] = keptClaim
			switch {
			case readFailed:
				// 저장은 끝났지만 보관된 주장을 확인할 수 없으므로 제출값을 저장값으로 단정하지 않는다.
				claimNote = candidateClaimReadUnavailableNote
			case keptClaim != claimValue:
				// 보관된 기록의 주장이 방금 낸 것과 다르다: 저장소가 앞서 저장된 기록을 돌려줬고 주장은 바뀌지 않았다.
				claimReason, claimNote = claimKind+"_late", candidateClaimLateNote
			case seenBefore:
				// 이 도구가 이미 저장한 후보를 보관된 주장 그대로 또 냈다(저장소 중복). 주장 칸을 다시 세지 않는다.
				claimReason = ""
			}
			if claimReason != "" {
				claimEvent(claimReason)
			}
			callRefNote := ""
			if callRefFilled {
				callRefNote = candidateCallRefFromAttemptNote
			}
			return actool.Text("Unconfirmed candidate recorded: " + strconv.FormatInt(id, 10) + ". Manual review required; this is not an E3 verdict or confirmed finding." + claimNote + attemptNote + kindNote + callRefNote), nil
		},
	})
}

// 주장 자원 칸에 관해 모델에 돌려주는 글이다(영어).
const (
	// candidateClaimAsk는 칸 없이 온 객체 수준 후보를 한 번 붙잡을 때 돌려준다. 후보는 아직 저장하지 않았다.
	candidateClaimAsk = "diagnostic_candidate_claim_needed: this IDOR/BOLA (object-level access control) candidate is held, not recorded yet. " +
		"Resubmit it once with claimed_attempt_ref set to the attempt_ref of the one request that shows the cross-account access (copy observations[].attempt_ref of this call_ref; the host fills the method and path, including requests with a query string), " +
		"or with claimed_method and claimed_path set to that request: the HTTP method (for example GET) and the actual path exactly as it was sent " +
		"(real values filled in, no placeholders such as {id} or :id, no scheme or host, no query string; copy observations[].request_path). " +
		"If you resubmit without them, or do not resubmit, it is recorded without them and cannot continue to follow-up review."
	// 아래 셋은 저장 결과에 덧붙인다. 후보는 저장됐다.
	candidateClaimMissingNote = " It is recorded without claimed_method and claimed_path, so it cannot continue to follow-up review. Resubmitting it will not add them."
	candidateClaimLateNote    = " This candidate was already recorded; the stored record was not changed, so its claimed_method, claimed_path and claimed_attempt_ref stay as first recorded."
	candidateClaimInvalidNote = " claimed_method and claimed_path were not recorded: give both, an HTTP method and the actual path exactly as sent " +
		"(real values filled in, no placeholders such as {id} or :id, no scheme or host, no query string; copy observations[].request_path)."
	// 아래 둘은 지목한 시도(claimed_attempt_ref)에 관한 안내다.
	candidateClaimFromAttemptNote = " claimed_method and claimed_path were taken from the request that claimed_attempt_ref names, not from the values given."
	candidateAttemptUnusedNote    = " claimed_attempt_ref was not used: it must name exactly one request in this candidate's call_ref (observations[].attempt_ref) with a recorded path. For requests with a query string, the host uses the path without the query string."
)

// candidateAccessKindInvalidNote는 종류 칸 값이 목록 밖이라 남기지 않았다는 안내다. 후보는 칸 없이 저장됐다.
const candidateAccessKindInvalidNote = " access_kind was not recorded: it must be one of object_level, function_level, none. Resubmitting this candidate will not change the stored record."

const candidateClaimReadUnavailableNote = " The candidate ID was recorded, but its stored claimed_method, claimed_path and claimed_attempt_ref could not be verified. Do not assume this submission changed the stored record."

// candidateClaimEndReason은 Worker 끝에서 저장하는 붙잡아 둔 후보의 주장 칸 사유 코드다. 객체 수준 후보에 주장이 없으면 칸을
// 채워 다시 내지 않은 채 끝난 것이다.
func candidateClaimEndReason(c db.DiagnosticCandidate) string {
	filled := c.ClaimedMethod != "" && c.ClaimedPath != ""
	switch {
	case candidateverify.ObjectLevelCandidate(c) && filled:
		return "candidate_claim_object_filled"
	case candidateverify.ObjectLevelCandidate(c) && candidateCallRequests(c.Evidence) > 1:
		return "candidate_claim_object_unanswered"
	case candidateverify.ObjectLevelCandidate(c):
		return "candidate_claim_object_not_needed"
	case filled:
		return "candidate_claim_other_filled"
	}
	return "candidate_claim_other_missing"
}

// candidateCallRequests는 후보 근거(그 호출의 신뢰 결과)에 든 요청 수다. 읽지 못하면 0이다.
func candidateCallRequests(evidence string) int {
	var envelope struct {
		Trusted struct {
			Call struct {
				Observations []json.RawMessage `json:"observations"`
			} `json:"call"`
		} `json:"trusted"`
	}
	if json.Unmarshal([]byte(evidence), &envelope) != nil {
		return 0
	}
	return len(envelope.Trusted.Call.Observations)
}

// candidateAttemptClaim은 지목한 시도를 후보 근거(그 호출의 신뢰 결과)의 관찰에서 찾아 주장 메서드·실제 경로를 옮긴다. 그 시도가
// 호출에 정확히 하나 있고, 경로가 기록돼 있으며(request_path, 질의가 붙어 비었으면 숨겨 둔 비교용 경로; 보호 값·길이 상한 때문에
// 비지 않음), 우리 보호 값을 가려도 그대로인 형식 맞는 주장일 때만 준다. DB 검증(db.DiagnosticCandidate.Validate)도 시도·메서드를
// 다시 본다.
func candidateAttemptClaim(rawRef json.RawMessage, observed e2DiagnosticObservation, redact func(string) string) (ref, method, path string, ok bool) {
	var envelope struct {
		Trusted struct {
			Call struct {
				Observations []struct {
					AttemptRef  string `json:"attempt_ref"`
					Method      string `json:"method"`
					RequestPath string `json:"request_path"`
				} `json:"observations"`
			} `json:"call"`
		} `json:"trusted"`
	}
	if json.Unmarshal(rawRef, &ref) != nil || json.Unmarshal([]byte(observed.Evidence), &envelope) != nil {
		return "", "", "", false
	}
	ref = strings.TrimSpace(ref)
	if ref == "" || len(ref) > db.MaxCandidateClaimAttemptRefBytes {
		return "", "", "", false
	}
	found := 0
	for _, o := range envelope.Trusted.Call.Observations {
		if o.AttemptRef == ref {
			found++
			method, path = o.Method, o.RequestPath
			if path == "" {
				path = observed.ComparePaths[ref]
			}
		}
	}
	if found != 1 || redact(path) != path || !db.ValidCandidateClaim(method, path) {
		return "", "", "", false
	}
	return ref, method, path, true
}

func candidateClaimGiven(raw json.RawMessage) bool {
	return len(raw) > 0 && string(raw) != "null"
}

// candidateClaim은 도구 입력의 주장 메서드·경로를 읽는다. 둘 다 문자열이고 형식이 맞을 때만(db.ValidCandidateClaim) 준다. 메서드는
// 대문자로 맞추고, 경로는 저장 기록이라 우리 보호 값을 가린 뒤 다시 형식을 본다(가려져 바뀐 경로는 짝 기록과 맞지 않아 쓰이지 않는다).
func candidateClaim(rawMethod, rawPath json.RawMessage, redact func(string) string) (string, string, bool) {
	var method, path string
	if json.Unmarshal(rawMethod, &method) != nil || json.Unmarshal(rawPath, &path) != nil {
		return "", "", false
	}
	method, path = strings.ToUpper(strings.TrimSpace(method)), redact(strings.TrimSpace(path))
	if !db.ValidCandidateClaim(method, path) {
		return "", "", false
	}
	return method, path, true
}

// 호출 전에 실행 보호 값·DLP를 먼저 가린다. 설명의 잘림은 HTTP 관찰의 잘림이 아니다.
func boundedSeverityRationale(rationale string) string {
	rationale = strings.TrimSpace(rationale)
	if len(rationale) <= db.MaxSeverityRationaleBytes {
		return rationale
	}
	for _, r := range rationale {
		if unicode.IsControl(r) {
			return ""
		}
	}
	const suffix = " … [근거 일부 생략]"
	prefix := diagnosticUTF8Prefix(rationale, db.MaxSeverityRationaleBytes-len(suffix))
	hangul := false
	for _, r := range prefix {
		hangul = hangul || unicode.In(r, unicode.Hangul)
	}
	// 안내 문장의 한글이 원래 근거의 형식 검사를 대신하지 않게 한다.
	if !hangul || !utf8.ValidString(prefix) || utf8.RuneCountInString(prefix) < 8 {
		return ""
	}
	return prefix + suffix
}

func diagnosticUTF8Prefix(s string, n int) string {
	if n >= len(s) {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// 저장 증거는 최대 256KiB다. 모델의 상세 조회가 원문으로 문맥을 채우지 않게 한다.
func diagnosticNodeResult(n *db.Node) (actool.Result, error) {
	n = withoutCoverageGaps(n) // 미결 목표의 "시험하지 못한 것" 목록은 모델에 주지 않는다(작업 54).
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(n.Payload, &payload); err != nil {
		return actool.Errorf("node_payload_invalid"), nil
	}
	raw, ok := payload["diagnostic_candidate_v1"]
	if !ok {
		return jsonResult(n)
	}
	var candidate map[string]json.RawMessage
	if err := json.Unmarshal(raw, &candidate); err != nil || candidate == nil {
		return actool.Errorf("diagnostic_candidate_payload_invalid"), nil
	}
	delete(candidate, "evidence")
	candidate["evidence_omitted"] = json.RawMessage(`true`)
	var err error
	payload["diagnostic_candidate_v1"], err = json.Marshal(candidate)
	if err != nil {
		return actool.Errorf("diagnostic_candidate_payload_invalid"), nil
	}
	copy := *n
	copy.Payload, err = json.Marshal(payload)
	if err != nil {
		return actool.Errorf("node_payload_invalid"), nil
	}
	return jsonResult(&copy)
}
