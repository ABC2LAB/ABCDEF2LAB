package candidateverify

import (
	"net/http"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2runner"
)

// CrossAccountReferenceAbsent는 객체 수준 접근통제 후보인데 그 호출의 요청 어디에도 다른 계정 객체를 가리켰다고 볼 근거가 없어
// 근거 시도를 고르지 못한 후보다(사용자 결정 2026-12-09, crAPI 후보 49: 위조 토큰 후보). 근거 시도를 못 고른 다른 까닭(짝이
// 둘 이상, 주장과 맞는 짝이 없음 등)과 가려, 준비 화면이 "관찰 없음" 대신 "다른 계정 객체를 가리킨 요청 없음"으로 보인다.
//
// 다른 계정 객체를 가리킨 요청은 어떤 시험 계정 B의 세션으로 보낸 요청의 URL(경로 조각·질의 값)에 다른 계정 A의 트래픽에서
// 먼저 나온 값이 실린 것이다(E② URLValueAccountRefs, CrossAccountObjectRequests와 같은 규칙). 그래서 다음은 근거가 없다고
// 단정하지 않고 지금처럼 관찰 없음으로 남긴다(모름은 '없음'이 아니다):
//   - 계정이 귀속된 요청인데 E②가 URL 값을 대조하지 못한 것: 보내지 않음, URL 기록 없음(보호 값이 든 URL), 관찰이 잘림.
//   - 질의 값이 있는 요청: 질의 ID 객체일 수 있다(URL 값 대조와 따로 본다).
//   - 본문이 있을 수 있는 요청(GET·HEAD가 아니고 로그인이 아닌 것): 본문에 실린 값은 E② 관찰에 없다.
//   - 받은 응답에 다른 계정의 값이 나온 요청(E② ResponseValueAccountRefs, 응답 속 다른 계정 값 신호): URL에 그 값이 없어도 다른
//     계정 자료를 받은 근거라 '없음'이 아니다. 요청한 쪽이 계정에 귀속되지 않아도(세션 없음 포함) 같다.
//
// 계정이 귀속되지 않은 요청(세션 없음, 시험 계정으로 풀리지 않는 토큰)은 다른 계정 참조가 될 수 없으므로 URL 값을 묻지 않는다.
// 인증 헤더·쿠키의 토큰 값은 세지 않는다(사용자 2026-12-09). 로그인 시도는 객체 조회가 아니라 뺀다.
//
// 요청이 하나뿐인 호출은 그 관찰을 그대로 저장하므로(selectedObservations) 여기서 다루지 않는다. 근거 시도가 결속된 후보도
// 마찬가지다(같은 호출의 다른 후보가 고른 것은 이 후보의 관찰이 아니다).
func CrossAccountReferenceAbsent(candidates []db.DiagnosticCandidate, calls []e2runner.TrustedResult, picks EvidencePicks,
	objectLevel func(db.DiagnosticCandidate) bool) map[int64]bool {
	byCall := make(map[string]e2runner.TrustedResult, len(calls))
	for _, call := range calls {
		byCall[call.Call.CallRef] = call
	}
	out := map[int64]bool{}
	for _, c := range candidates {
		if c.ID <= 0 || objectLevel == nil || !objectLevel(c) {
			continue
		}
		// 같은 시도를 고른 후보는 '참조 없음'이 아니라 그 시도의 결속이 겹친 것이다.
		if picks.Shared[c.ID] {
			continue
		}
		call, ok := byCall[c.CallRef]
		if !ok || len(call.Call.Observations) <= 1 || call.Call.ObservationsTruncated {
			continue
		}
		if _, picked := picks.For(c); picked {
			continue
		}
		if callWithoutCrossAccountReference(call) {
			out[c.ID] = true
		}
	}
	return out
}

// callWithoutCrossAccountReference는 호출의 로그인 아닌 요청이 하나 이상이고, 그 모두가 다른 계정 객체를 가리켰다고 볼 근거가
// 없는지다(위 규칙).
func callWithoutCrossAccountReference(call e2runner.TrustedResult) bool {
	considered := 0
	for _, o := range call.Call.Observations {
		if o.LoginAttempt != nil {
			continue
		}
		considered++
		if o.Method != http.MethodGet && o.Method != http.MethodHead {
			return false
		}
		if len(o.RequestQueryKeys) != 0 || len(o.URLValueAccountRefs) != 0 || len(o.ResponseValueAccountRefs) != 0 {
			return false
		}
		// 계정이 귀속된 요청은 E②가 URL 값을 실제로 대조했을 때만 '다른 계정 값 없음'으로 본다.
		if o.RequestAccountRef != "" && (!o.ForwardAttempted || o.RequestURLDigest == "") {
			return false
		}
	}
	return considered > 0
}
