package candidateverify

import (
	"net/http"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
)

// 기능 수준 후보가 근거 시도를 못 고른 까닭 가운데 프로그램이 E② 기록으로 확인할 수 있는 두 가지다(FunctionClaimUnavailable).
const (
	// FunctionClaimAbsent는 주장한 메서드·경로와 같은 요청이 그 호출에 없다는 뜻이다(12/9 crAPI 후보 47 모양: 주장한
	// POST 요청이 그 호출에 없었다).
	FunctionClaimAbsent = "absent"
	// FunctionClaimUnsuccessful은 계정에 귀속된 주장 요청을 보내 응답까지 받았지만 모두 4xx였다는 뜻이다(12/9 crAPI
	// 후보 106 모양: 주장 요청이 전부 404).
	FunctionClaimUnsuccessful = "unsuccessful"
)

// FunctionClaimUnavailable은 기능 수준 접근통제 후보(BFLA)가 요청이 여러 건인 호출에서 근거 시도를 못 고른 까닭이 '주장 요청
// 없음'(FunctionClaimAbsent)이나 '주장 요청이 성공하지 않음'(FunctionClaimUnsuccessful)인 후보다. 둘 다 그 계정이 그 기능을 불러
// 2xx를 받았다는 근거가 없다는 뜻이라 정책을 묻지 않고 수동 검토로 남긴다. 준비 화면이 이 둘을 "관찰 없음"과 가른다(12/9 체인
// 기능 수준 후보 5개 가운데 2개가 이 모양이었는데 '관찰 없음'으로만 보였다). 객체 수준 후보의 CrossAccountReferenceAbsent와 같은
// 자리의 기록이다.
//
// SelectedEvidenceAttempts가 기능 수준 후보를 고를 수 있었던 호출만 본다: 호출 참조가 하나이고 관찰이 잘리지 않았으며, 그 호출에
// 객체 수준 후보가 없고 기능 수준 후보가 정확히 하나이며 주장(ClaimedMethod·ClaimedPath)이 있는 호출이다. 그 밖(고를 수 있는지
// 자체를 모르거나 결속할 후보를 못 정함)은 지금처럼 관찰 없음으로 남긴다.
//
// 주장과 같은 요청은 메서드가 같고 E②가 기록한 실제 경로(RequestPath)나 질의를 뺀 비교용 경로(RequestComparePath)가 주장 경로와
// 글자 그대로 같은 요청이다. 다음은 모르므로 '없음'·'성공 안 함'이라 하지 않는다(모름은 '없음'이 아니다):
//   - 주장 메서드인데 E②가 경로를 기록하지 못한 요청(보내지 않음, 보호 값이 든 경로, 길이 초과): 주장 요청이었을 수 있다.
//   - 주장과 같은 요청 가운데 로그인 시도, 보내지 않은 것, 응답이 끝나지 않은 것: 결과를 모른다.
//   - 주장과 같은 요청 가운데 2xx가 있는데 고르지 못한 것(귀속 없음, URL 둘 이상): 성공은 했으므로 위 두 까닭이 아니다.
//
// 요청이 하나뿐인 호출은 그 관찰을 그대로 저장하므로(selectedObservation) 여기서 다루지 않는다. 근거 시도를 고른 호출도 마찬가지다.
func FunctionClaimUnavailable(candidates []db.DiagnosticCandidate, calls []e2runner.TrustedResult, picks map[string]EvidencePick,
	objectLevel, functionLevel func(db.DiagnosticCandidate) bool) map[int64]string {
	out := map[int64]string{}
	if functionLevel == nil {
		return out
	}
	byCall := make(map[string]e2runner.TrustedResult, len(calls))
	duplicateRefs := map[string]bool{}
	for _, call := range calls {
		if _, dup := byCall[call.Call.CallRef]; dup {
			duplicateRefs[call.Call.CallRef] = true
			continue
		}
		byCall[call.Call.CallRef] = call
	}
	objectCalls, functionOwners := map[string]bool{}, map[string][]db.DiagnosticCandidate{}
	for _, c := range candidates {
		switch {
		case objectLevel != nil && objectLevel(c):
			objectCalls[c.CallRef] = true
		case functionLevel(c):
			functionOwners[c.CallRef] = append(functionOwners[c.CallRef], c)
		}
	}
	for ref, own := range functionOwners {
		c := own[0]
		if len(own) != 1 || c.ID <= 0 || objectCalls[ref] || duplicateRefs[ref] || c.ClaimedMethod == "" || c.ClaimedPath == "" {
			continue
		}
		call, ok := byCall[ref]
		if !ok || len(call.Call.Observations) <= 1 || call.Call.ObservationsTruncated {
			continue
		}
		if _, picked := picks[ref]; picked {
			continue
		}
		if c.ClaimedAttemptRef != "" {
			// 지목한 시도가 있으면 그 시도만 본다(작업 72). 시도가 호출에 없거나 주장과 어긋나면 모름이다.
			if o, ok := claimedAttemptObservation(call, c); ok {
				if reason := functionClaimReason([]e2proxy.HTTPObservation{o}, c.ClaimedMethod, c.ClaimedPath); reason != "" {
					out[c.ID] = reason
				}
			}
			continue
		}
		if reason := functionClaimReason(call.Call.Observations, c.ClaimedMethod, c.ClaimedPath); reason != "" {
			out[c.ID] = reason
		}
	}
	return out
}

// functionClaimReason은 호출 관찰에서 주장 요청의 까닭(위 규칙)이다. 모르면 빈 값이다.
func functionClaimReason(observations []e2proxy.HTTPObservation, method, path string) string {
	matched := 0
	for _, o := range observations {
		if o.Method != method {
			continue
		}
		if o.RequestPath == "" && o.RequestComparePath == "" {
			return ""
		}
		if o.RequestPath != path && o.RequestComparePath != path {
			continue
		}
		matched++
		if o.LoginAttempt != nil || !o.ForwardAttempted || !o.ResponseComplete || o.RequestAccountRef == "" ||
			o.StatusCode < http.StatusBadRequest || o.StatusCode >= http.StatusInternalServerError {
			return ""
		}
	}
	if matched == 0 {
		return FunctionClaimAbsent
	}
	return FunctionClaimUnsuccessful
}
