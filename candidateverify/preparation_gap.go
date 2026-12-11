package candidateverify

import (
	"net/http"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
)

// 접근통제 후보가 근거 시도를 못 고른 까닭 가운데 프로그램이 후보 목록과 E② 기록으로 확인할 수 있는 네 가지다(PreparationGaps,
// 작업 73 A3). 3회차 체인에서 기능 수준 후보 6개 중 5개가 까닭 없이 '관찰 없음'으로만 보였다. 운영자가 다음에 무엇을 할지
// (후보를 나눠 다시 낼지, 계정 세션을 확인할지, 대상 상태를 볼지) 알 수 있게 가른다.
const (
	// PreparationGapCallShared는 같은 호출을 근거로 낸 접근통제 후보가 여럿이라 저장 관찰(호출당 하나)을 한 후보에 결속하지
	// 못했다는 뜻이다. 객체 수준 후보는 같은 호출의 객체 수준 후보가 둘 이상일 때, 기능 수준 후보는 같은 호출에 객체 수준 후보가
	// 있거나 기능 수준 후보가 둘 이상일 때다(SelectedEvidenceAttempts가 그 호출을 고르지 않는 조건 그대로).
	PreparationGapCallShared = "call_shared"
	// PreparationGapClaimAbsent는 주장한 메서드·경로와 같은 요청이 그 호출에 없다는 뜻이다.
	PreparationGapClaimAbsent = "claim_absent"
	// PreparationGapResponseFailed는 주장 요청을 보냈지만 모두 응답을 끝까지 받지 못했거나 서버 오류(5xx)였다는 뜻이다. 2xx인데
	// E②가 본문을 보류한(사유 withheld) 요청은 여기에 넣지 않는다(모름, claimedRequestGap). 본문을 읽다 끊긴 2xx는 넣는다.
	PreparationGapResponseFailed = "response_failed"
	// PreparationGapAccountUnattributed는 주장 요청이 2xx를 받았지만 그 어느 것도 등록 시험 계정 세션에 귀속되지 않았다는
	// 뜻이다(세션 없음·시험 계정으로 풀리지 않는 토큰). 그 계정이 그 자원·기능에 닿았다는 근거가 없다.
	PreparationGapAccountUnattributed = "account_unattributed"
)

// ValidPreparationGap은 PreparationGaps가 내는 값인지다.
func ValidPreparationGap(v string) bool {
	switch v {
	case PreparationGapCallShared, PreparationGapClaimAbsent, PreparationGapResponseFailed, PreparationGapAccountUnattributed:
		return true
	}
	return false
}

// PreparationGaps는 요청이 여러 건인 호출에서 근거 시도를 못 고른 접근통제 후보(객체 수준 objectLevel·기능 수준 functionLevel)의
// 까닭이다. CrossAccountReferenceAbsent·FunctionClaimUnavailable이 붙은 후보는 그쪽이 먼저다(회차 끝 기록이 하나만 싣는다).
// 다음은 모르므로 까닭을 붙이지 않고 지금처럼 '관찰 없음'으로 남긴다(모름은 '없음'이 아니다):
//   - 호출 참조가 없거나 둘 이상인 호출, 후보 ID가 없는 후보. 호출 공유가 아닌데 주장(ClaimedMethod·ClaimedPath)이 없는 후보.
//   - 호출 공유가 아니면서 관찰이 잘린 호출: 보지 못한 요청이 주장 요청일 수 있다.
//   - 지목한 시도(ClaimedAttemptRef)가 그 호출에 정확히 하나 있지 않거나 주장과 어긋남: 기록이 어긋난 것이다.
//   - 지목한 시도가 없을 때, 주장 메서드인데 E②가 경로를 기록하지 못한 요청이 있음: 주장 요청이었을 수 있다.
//   - 주장과 같은 요청 가운데 로그인 시도가 있거나, 계정에 귀속된 2xx가 있음(고르지 못한 까닭이 선언 틀·URL 여럿·짝 여럿 등
//     다른 곳에 있다), 보내지 않은 요청만 있거나 3xx·4xx와 실패가 섞여 위 네 가지로 말할 수 없음.
//   - 주장과 같은 요청 가운데 2xx인데 E②가 본문을 보류한(사유 withheld) 요청이 있음: 대상은 성공으로 답했고 못 쓴 까닭은 보류다.
//
// 요청이 하나뿐인 호출은 그 관찰을 그대로 저장하므로(selectedObservation) 여기서 다루지 않는다. 근거 시도를 고른 호출도 마찬가지다.
func PreparationGaps(candidates []db.DiagnosticCandidate, calls []e2runner.TrustedResult, picks map[string]EvidencePick,
	objectLevel, functionLevel func(db.DiagnosticCandidate) bool) map[int64]string {
	out := map[int64]string{}
	byCall := make(map[string]e2runner.TrustedResult, len(calls))
	duplicateRefs := map[string]bool{}
	for _, call := range calls {
		if _, dup := byCall[call.Call.CallRef]; dup {
			duplicateRefs[call.Call.CallRef] = true
			continue
		}
		byCall[call.Call.CallRef] = call
	}
	objectOwners, functionOwners := map[string]int{}, map[string]int{}
	isObject := func(c db.DiagnosticCandidate) bool { return objectLevel != nil && objectLevel(c) }
	isFunction := func(c db.DiagnosticCandidate) bool { return !isObject(c) && functionLevel != nil && functionLevel(c) }
	for _, c := range candidates {
		switch {
		case isObject(c):
			objectOwners[c.CallRef]++
		case isFunction(c):
			functionOwners[c.CallRef]++
		}
	}
	for _, c := range candidates {
		object, function := isObject(c), isFunction(c)
		if c.ID <= 0 || c.CallRef == "" || !object && !function || duplicateRefs[c.CallRef] {
			continue
		}
		call, ok := byCall[c.CallRef]
		if !ok || len(call.Call.Observations) <= 1 {
			continue
		}
		if pick, picked := picks[c.CallRef]; picked && pick.CandidateID == c.ID {
			continue
		}
		if object && objectOwners[c.CallRef] >= 2 || function && (objectOwners[c.CallRef] >= 1 || functionOwners[c.CallRef] >= 2) {
			out[c.ID] = PreparationGapCallShared
			continue
		}
		if c.ClaimedMethod == "" || c.ClaimedPath == "" || call.Call.ObservationsTruncated {
			continue
		}
		var matched []e2proxy.HTTPObservation
		if c.ClaimedAttemptRef != "" {
			o, ok := claimedAttemptObservation(call, c)
			if !ok {
				continue
			}
			matched = []e2proxy.HTTPObservation{o}
		} else {
			var known bool
			if matched, known = claimedRequests(call.Call.Observations, c.ClaimedMethod, c.ClaimedPath); !known {
				continue
			}
		}
		if reason := claimedRequestGap(matched); reason != "" {
			out[c.ID] = reason
		}
	}
	return out
}

// claimedRequests는 호출에서 주장과 같은 요청(메서드가 같고 실제 경로나 질의 뺀 비교용 경로가 주장 경로와 글자 그대로 같음)이다.
// 주장 메서드인데 경로를 기록하지 못한 요청이 있으면 그 요청이 주장 요청이었을 수 있어 known이 거짓이다.
func claimedRequests(observations []e2proxy.HTTPObservation, method, path string) (matched []e2proxy.HTTPObservation, known bool) {
	for _, o := range observations {
		if o.Method != method {
			continue
		}
		if o.RequestPath == "" && o.RequestComparePath == "" {
			return nil, false
		}
		if o.RequestPath == path || o.RequestComparePath == path {
			matched = append(matched, o)
		}
	}
	return matched, true
}

// claimedRequestGap은 주장과 같은 요청들(빈 목록이면 주장 요청 없음)의 까닭이다. 모르면 빈 값이다(위 규칙).
func claimedRequestGap(matched []e2proxy.HTTPObservation) string {
	if len(matched) == 0 {
		return PreparationGapClaimAbsent
	}
	failed, unattributedSuccess := 0, false
	for _, o := range matched {
		if o.LoginAttempt != nil {
			return ""
		}
		ok2xx := o.StatusCode >= http.StatusOK && o.StatusCode < http.StatusMultipleChoices
		if o.ForwardAttempted && ok2xx && o.Reason == e2proxy.Withheld {
			// E②가 2xx 본문을 보류하면(사유 withheld: 크기 상한·보호 값 가림) 응답 완료가 거짓이다. 대상은 성공으로 답했으니 응답
			// 실패가 아니고, 근거로 못 쓴 까닭은 보류라 네 가지 어디에도 맞지 않는다(2026-12-11 결정). 화면에 "응답 못 받음"으로
			// 잘못 보이지 않게 모름으로 둔다. 상태 줄을 받은 뒤 본문을 읽다 끊긴 2xx(사유 unknown)는 응답을 끝까지 못 받은 것이라
			// 보류가 아니다 — 아래에서 응답 실패로 센다.
			return ""
		}
		success := o.ForwardAttempted && o.ResponseComplete && ok2xx
		switch {
		case success && o.RequestAccountRef != "":
			return ""
		case success:
			unattributedSuccess = true
		case o.ForwardAttempted && (!o.ResponseComplete || o.StatusCode < http.StatusOK || o.StatusCode >= http.StatusInternalServerError):
			failed++
		}
	}
	switch {
	case unattributedSuccess:
		return PreparationGapAccountUnattributed
	case failed == len(matched):
		return PreparationGapResponseFailed
	}
	return ""
}
