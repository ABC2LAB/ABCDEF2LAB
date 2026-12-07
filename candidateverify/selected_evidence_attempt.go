package candidateverify

import (
	"net/http"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
)

// EvidencePickPair는 요청이 여러 건인 호출에서 프로그램이 E② 교차 계정 짝 기록으로 근거 시도를 골랐고, 그 시도의 메서드·경로가
// 후보의 주장 자원과 같다는 표시다(StoredObservationV2.EvidencePick, 객체 수준 접근통제 후보). 모델의 주장만으로는 고르지 않고
// (틀린 주장은 다른 자원의 시험 결과를 이 후보에 붙인다), 짝 기록만으로도 고르지 않는다(후보가 그 자원을 말하는지 모른다).
const EvidencePickPair = "cross_account_pair"

// EvidencePick은 호출 하나에서 고른 근거 시도, 고른 근거, 그 관찰이 결속되는 후보 하나다.
type EvidencePick struct {
	AttemptRef  string
	By          string
	CandidateID int64
}

// CrossAccountRequest는 교차 계정 객체 요청 짝에서 B 쪽(다른 계정의 값을 URL에 실은) 요청이다. Method·Path는 그 요청의 메서드와
// E②가 기록한 실제 경로(EscapedPath, 우리 보호 값이 든 경로면 빈 값)다.
type CrossAccountRequest struct {
	CallRef    string
	AttemptRef string
	Method     string
	Path       string
}

// CrossAccountObjectRequests는 회차의 교차 계정 객체 요청 짝에서 B 쪽 요청을 낸다(사용자 결정 2026-12-03, IDOR 목표 근거와 같은 규칙).
//   - B의 요청: E②가 그 URL의 경로 조각·질의 값에 A 계정 트래픽(A의 요청 본문, A가 받은 응답 본문)에서 먼저 나온 값이 있다고
//     실은 관찰(URLValueAccountRefs에 A). 세션 없는 트래픽이나 B 자기 트래픽에 먼저 나온 값은 E②가 싣지 않는다.
//   - A의 요청: 같은 메서드·같은 URL(RequestURLDigest)을 A의 세션으로 보낸 관찰. 순서는 묻지 않는다.
//   - 계정(RequestAccountRef)은 E②가 실제로 보낸 인증 값으로 정한 시험 계정 판이다. 비었으면 어느 계정인지 모른다.
//   - 둘 다 응답이 2xx여야 한다. 거부(401·403·404)·메서드 없음(405)·리다이렉트는 객체를 읽은 근거가 아니다(사용자 2026-12-04,
//     12/4 crAPI 405·405 짝).
//   - 로그인 요청은 객체 조회가 아니라 빼고, 보내지 않았거나 응답을 끝까지 받지 못한 요청도 뺀다.
func CrossAccountObjectRequests(results []e2runner.TrustedResult) []CrossAccountRequest {
	type request struct{ method, url, account string }
	type claim struct {
		owner request // B의 요청을 A 계정으로 바꿔 쓴 것: A가 같은 URL을 요청했으면 짝이다.
		by    CrossAccountRequest
	}
	sent := map[request]bool{}
	var claims []claim
	for _, result := range results {
		for _, o := range result.Call.Observations {
			if !crossAccountEligible(o) {
				continue
			}
			sent[request{o.Method, o.RequestURLDigest, o.RequestAccountRef}] = true
			for _, owner := range o.URLValueAccountRefs {
				if owner != "" && owner != o.RequestAccountRef {
					claims = append(claims, claim{request{o.Method, o.RequestURLDigest, owner},
						CrossAccountRequest{CallRef: result.Call.CallRef, AttemptRef: o.AttemptRef, Method: o.Method, Path: o.RequestPath}})
				}
			}
		}
	}
	var out []CrossAccountRequest
	seen := map[CrossAccountRequest]bool{}
	for _, c := range claims {
		if sent[c.owner] && !seen[c.by] {
			seen[c.by] = true
			out = append(out, c.by)
		}
	}
	return out
}

func crossAccountEligible(o e2proxy.HTTPObservation) bool {
	return o.RequestURLDigest != "" && o.RequestAccountRef != "" && o.LoginAttempt == nil && o.ForwardAttempted && o.ResponseComplete &&
		o.StatusCode >= http.StatusOK && o.StatusCode < http.StatusMultipleChoices
}

// SelectedEvidenceAttempts는 호출마다 저장할 근거 시도를 정한다(요청이 여러 건인 호출에만 쓰인다).
//   - 객체 수준 접근통제 후보(objectLevel)만 고른다. 두 출처가 같은 요청을 가리켜야 한다(사용자 결정 2026-12-07):
//     프로그램이 E② 기록으로 찾은 교차 계정 짝의 B 쪽 요청, 그리고 후보가 적은 주장 자원(ClaimedMethod·ClaimedPath). 그 후보의
//     호출에 주장과 메서드·실제 경로가 글자 그대로 같은 B 쪽 요청이 정확히 하나일 때 그 시도다.
//   - 주장이 없거나, 맞는 B 쪽 요청이 없거나 둘 이상이면 고르지 않는다. 후보가 가리키는 자원과 관찰의 결속을 확인할 수 없기
//     때문이다(#1155 이동찬 P1: 한 호출에 자원 X·Y가 있고 짝은 X에만 있는데 후보는 Y를 말하는 경우 X의 관찰이 붙음).
//   - 그 밖 후보: 고르지 않는다(지금처럼 저장하지 않음).
//   - 고른 관찰은 후보 하나에 결속한다. 같은 호출을 근거로 낸 객체 수준 후보가 둘 이상이면 저장 관찰이 호출당 하나라서
//     고르지 않는다(#1155 이동찬 P1: 서로 다른 후보가 같은 관찰을 각자의 원본으로 받음).
func SelectedEvidenceAttempts(candidates []db.DiagnosticCandidate, calls []e2runner.TrustedResult, objectLevel func(db.DiagnosticCandidate) bool) map[string]EvidencePick {
	pairs := map[string][]CrossAccountRequest{}
	for _, p := range CrossAccountObjectRequests(calls) {
		pairs[p.CallRef] = append(pairs[p.CallRef], p)
	}
	owners := map[string][]db.DiagnosticCandidate{}
	for _, c := range candidates {
		if objectLevel != nil && objectLevel(c) {
			owners[c.CallRef] = append(owners[c.CallRef], c)
		}
	}
	picks := map[string]EvidencePick{}
	for ref, own := range owners {
		// 후보 ID가 없는 후보는 결속할 수 없다: 저장 쪽(selectedObservation)이 후보 없는 고르기를 버린다.
		if len(own) != 1 || own[0].ClaimedMethod == "" || own[0].ClaimedPath == "" {
			continue
		}
		var matched []string
		for _, p := range pairs[ref] {
			if p.Method == own[0].ClaimedMethod && p.Path == own[0].ClaimedPath {
				matched = append(matched, p.AttemptRef)
			}
		}
		if len(matched) == 1 {
			picks[ref] = EvidencePick{AttemptRef: matched[0], By: EvidencePickPair, CandidateID: own[0].ID}
		}
	}
	return picks
}

// selectedObservation은 호출에서 저장할 관찰 하나와 (여러 건 중 골랐으면) 고른 근거를 낸다.
func selectedObservation(call e2runner.TrustedResult, picks map[string]EvidencePick) (e2proxy.HTTPObservation, EvidencePick, bool) {
	observations := call.Call.Observations
	if len(observations) == 1 {
		return observations[0], EvidencePick{}, true
	}
	pick, ok := picks[call.Call.CallRef]
	if !ok || pick.AttemptRef == "" || pick.By != EvidencePickPair || pick.CandidateID <= 0 {
		return e2proxy.HTTPObservation{}, EvidencePick{}, false
	}
	found := -1
	for i := range observations {
		if observations[i].AttemptRef == pick.AttemptRef {
			if found >= 0 {
				// 같은 시도 참조가 둘이면 어느 쪽인지 모른다.
				return e2proxy.HTTPObservation{}, EvidencePick{}, false
			}
			found = i
		}
	}
	if found < 0 {
		return e2proxy.HTTPObservation{}, EvidencePick{}, false
	}
	return observations[found], pick, true
}

// CandidateOwnsStoredObservation은 저장 관찰이 이 후보의 근거로 고른 것인지 본다. 요청이 1건인 호출의 행(EvidencePick 없음)은
// 지금처럼 그 호출 후보의 관찰이다. 짝으로 고른 행은 그 행이 결속된 객체 수준 후보 하나의 것이고, 같은 호출의 다른 후보는
// (유형이 같아도) 물려받지 않는다.
func CandidateOwnsStoredObservation(c db.DiagnosticCandidate, row StoredObservationV2, objectLevel bool) bool {
	if row.Source.CallRef != c.CallRef {
		return false
	}
	switch row.EvidencePick {
	case "":
		return true
	case EvidencePickPair:
		// 유효한 고른 행의 결속 후보는 늘 0보다 크다(ValidSelectedStoredObservation).
		return objectLevel && row.EvidenceCandidateID == c.ID
	}
	return false
}
