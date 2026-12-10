package candidateverify

import (
	"regexp"
	"strconv"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/responseevidence"
)

var accountRevisionRef = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ProjectTrustedSelected preserves bounded, safe E² observations for later
// candidate review. It makes no vulnerability verdict and applies no
// vulnerability-type rule. StoredObservationV2 is reused only as a storage
// envelope; revision 2 keeps these rows distinct from passive/v2 evidence.
func ProjectTrustedSelected(taskID int64, runRef string, calls []e2runner.TrustedResult) ([]StoredObservationV2, error) {
	return ProjectTrustedSelectedPicked(taskID, runRef, calls, EvidencePicks{})
}

// ProjectTrustedSelectedPicked는 요청이 여러 건인 호출에서도 고른 근거 시도마다 관찰을 남긴다(후보당 하나, 작업 73 D5). picks
// (SelectedEvidenceAttempts)가 그 호출의 시도 하나를 정확히 가리킬 때만이고, 가리키지 않거나 그 시도가 아래 관찰 조건(전송·감사·
// 응답 완료)에 안 맞으면 그 고르기는 저장하지 않는다(추측하지 않음, 같은 호출의 다른 고르기는 그대로). 요청이 1건인 호출은 picks와
// 상관없이 그 관찰 하나다.
func ProjectTrustedSelectedPicked(taskID int64, runRef string, calls []e2runner.TrustedResult, picks EvidencePicks) ([]StoredObservationV2, error) {
	if taskID <= 0 || runRef == "" {
		return nil, db.ErrDiagnosticCandidate
	}
	callRefs := map[string]bool{}
	for _, call := range calls {
		if callRefs[call.Call.CallRef] {
			// 유효성 검사에서 한쪽만 빠져도 같은 참조의 다른 결과를 원본으로 남기지 않는다.
			return nil, nil
		}
		callRefs[call.Call.CallRef] = true
	}
	out := make([]StoredObservationV2, 0)
	// 행 하나는 (호출, 결속 후보)다. 고르지 않은 행의 후보는 0이다.
	type rowKey struct {
		call      string
		candidate int64
	}
	seenRows, seenAttempts := map[rowKey]bool{}, map[string]bool{}
	for _, call := range calls {
		if call.Call.Program != "" || call.Call.IntentID <= 0 || call.Execution.IntentID != call.Call.IntentID ||
			call.Execution.Scope.TaskRef != strconv.FormatInt(taskID, 10) || call.Execution.Scope.RunRef != runRef ||
			call.Call.CallRef == "" || len(call.Call.CallRef) > 128 || call.Execution.PolicyRevision == "" ||
			!call.Final || !call.ProcessDrained || !call.ProxyDrained || !call.Execution.AuditComplete ||
			call.Classification != "completed" || call.OutputTruncated || !call.Call.Final ||
			!call.Call.AuditComplete || call.Call.ObservationsTruncated {
			continue
		}
		for _, selected := range selectedObservations(call, picks) {
			obs, picked := selected.observation, selected.pick
			if obs.Sequence == 0 || obs.ObservedAt.IsZero() || obs.AttemptRef == "" || len(obs.AttemptRef) > 128 || obs.Method == "" ||
				obs.Endpoint == "" || obs.RuleRef == "" || obs.Decision != "allowed" || !obs.ForwardAttempted ||
				!obs.AuditComplete || !obs.ResponseComplete || obs.ResponseTruncated ||
				(call.Execution.HeaderMode != e2proxy.HeaderPreserve && call.Execution.HeaderMode != e2proxy.HeaderProtectedSessionProposal &&
					call.Execution.HeaderMode != e2proxy.HeaderTestAccountPassthrough) {
				continue
			}
			key := rowKey{call.Call.CallRef, picked.CandidateID}
			if seenRows[key] || seenAttempts[obs.AttemptRef] {
				// A duplicated audit reference is ambiguous. Do not persist a partial
				// set that a later reviewer might mistake for independent evidence.
				return nil, nil
			}
			row := StoredObservationV2{Revision: 2, Source: makeSource(call, obs), HeaderMode: call.Execution.HeaderMode,
				SelectedProof: call.SelectedProof, EvidencePick: picked.By, EvidenceCandidateID: picked.CandidateID, EvidenceGroupSize: picked.GroupSize}
			if picked.By != "" && (row.SelectedProof == nil || row.SelectedProof.Event.AttemptID != obs.AttemptRef) {
				// Host 증빙은 시도 하나에 묶인다. 고른 시도의 것이 아니면 싣지 않는다(증빙 없는 관찰은 확정 근거가 못 됨).
				row.SelectedProof = nil
			}
			var evidence *responseevidence.Evidence
			if ev, ok := callResponseEvidence(call, obs); ok {
				evidence = &ev
			}
			// 행 상한(4096바이트) 안에서 응답 근거를 먼저 줄인다. Host 증빙이 혼자 상한을 넘으면 기존처럼 증빙 없는 관찰로 남기고
			// (저장만으로는 확정 근거가 못 됨), 그래도 넘으면 이 행을 저장하지 않는다.
			row, fitted := fitSelectedRow(row, evidence)
			if !fitted {
				continue
			}
			seenRows[key], seenAttempts[obs.AttemptRef] = true, true
			out = append(out, row)
			if len(out) > MaxStoredObservationsV2 {
				return nil, db.ErrDiagnosticCandidate
			}
		}
	}
	return out, nil
}

// ValidSelectedStoredObservation checks a saved projection's shape and
// provenance without turning its content into a vulnerability verdict.
func ValidSelectedStoredObservation(taskID int64, runRef string, row StoredObservationV2) bool {
	s, obs := row.Source, row.Source.Observation
	return taskID > 0 && runRef != "" && row.Revision == 2 &&
		s.TaskRef == strconv.FormatInt(taskID, 10) && s.RunRef == runRef &&
		s.CallRef != "" && len(s.CallRef) <= 128 && s.IntentID > 0 &&
		s.ScopeDigest != "" && s.PolicyRevision != "" &&
		obs.Sequence > 0 && !obs.ObservedAt.IsZero() && obs.AttemptRef != "" && len(obs.AttemptRef) <= 128 &&
		obs.Method != "" && obs.Endpoint != "" && obs.RuleRef != "" && obs.Decision == "allowed" &&
		obs.ForwardAttempted && obs.ResponseComplete && !obs.ResponseTruncated && obs.AuditComplete &&
		(obs.RequestAuthContext == "" || obs.RequestAuthContext == "none" || obs.RequestAuthContext == "authorization" ||
			obs.RequestAuthContext == "cookie" || obs.RequestAuthContext == "authorization_and_cookie" || obs.RequestAuthContext == "custom" || obs.RequestAuthContext == "unknown") &&
		(obs.RequestAccountRef == "" || accountRevisionRef.MatchString(obs.RequestAccountRef)) &&
		(obs.RequestQueryDigest == "" || accountRevisionRef.MatchString(obs.RequestQueryDigest)) &&
		(obs.RequestHeaderDigest == "" || accountRevisionRef.MatchString(obs.RequestHeaderDigest)) &&
		(obs.ResponseMediaClass == "" || obs.ResponseMediaClass == "html" || obs.ResponseMediaClass == "json" ||
			obs.ResponseMediaClass == "plain_text" || obs.ResponseMediaClass == "xml" || obs.ResponseMediaClass == "binary" ||
			obs.ResponseMediaClass == "other" || obs.ResponseMediaClass == "unknown") &&
		s.Digest == sourceDigest(obs) && ValidResponseEvidence(row) &&
		(row.EvidencePick == "" && row.EvidenceCandidateID == 0 && row.EvidenceGroupSize == 0 ||
			validEvidencePick(row.EvidencePick, row.EvidenceGroupSize) && row.EvidenceCandidateID > 0) &&
		(row.HeaderMode == e2proxy.HeaderPreserve || row.HeaderMode == e2proxy.HeaderProtectedSessionProposal ||
			row.HeaderMode == e2proxy.HeaderTestAccountPassthrough)
}
