package candidateverify

import (
	"cmp"
	"net/http"
	"slices"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/e3contract"
)

// EvidencePickPair는 요청이 여러 건인 호출에서 프로그램이 E② 교차 계정 짝 기록으로 근거 시도를 골랐고, 그 시도의 메서드·경로가
// 후보의 주장 자원과 같다는 표시다(StoredObservationV2.EvidencePick, 객체 수준 접근통제 후보). 짝 기록만으로는 고르지 않는다
// (후보가 그 자원을 말하는지 모른다).
const EvidencePickPair = "cross_account_pair"

// EvidencePickPairRepeat는 주장과 맞는 B 쪽 요청이 여럿인데, 그 모두가 같은 요청을 다시 보낸 것(메서드·요청 URL digest·요청
// 계정·값 주인 계정 집합이 모두 같음)이라 한 요청으로 보고 순번이 가장 앞선 것을 고른 표시다(감독 결정 2026-12-09). E②가
// 같은 요청을 다시 보낸 B 요청에도 처음 판정(다른 계정 값)을 싣게 되면(#1211), 한 호출 안에서 같은 객체를 두 번 읽은 짝이 '짝
// 둘'이 되어 못 고르던 것을 막는다. URL이 다른 짝(질의 값이 다른 객체 포함)은 같은 요청이 아니라 묶지 않는다(EvidenceGroupSize에
// 같은 요청 건수).
const EvidencePickPairRepeat = "cross_account_pair_repeat"

// 세션 없는 2xx 시도를 지목한 객체 후보에서 같은 호출의 귀속 요청을 고른 표시다. 세 값은 각각 짝 하나, 같은 요청을 반복한
// 짝, 선언 객체 경로의 주장 요청에 대응한다. 저장 관찰의 evidence_pick만으로 지목한 세션 없는 시도 대신 귀속 원본을 골랐음을 알린다.
const (
	EvidencePickAnonymousClaimPair       = "anonymous_claim_cross_account_pair"
	EvidencePickAnonymousClaimPairRepeat = "anonymous_claim_cross_account_pair_repeat"
	EvidencePickAnonymousClaimRequest    = "anonymous_claim_request"
)

// EvidencePickClaim은 요청이 여러 건인 호출에서 교차 계정 짝은 없지만, 그 호출에 후보의 주장 자원(메서드·실제 경로)과 글자 그대로
// 같은 요청이 있어 그 요청을 골랐다는 표시다(객체 수준 접근통제 후보). 고른 요청은 시험 계정으로 귀속되고 2xx를 받은 것이며,
// 같은 주장 자원 요청이 여럿이면 모두 같은 URL(메서드·경로·질의)일 때만 고른다(어느 요청이든 같은 객체). 이 관찰은 소유 근거가
// 아니다: 후속 검토(E③ R1)가 선언한 소유자 칸으로 A 응답의 소유자가 A 신원인지 따로 확인하고, 아니면 판단 불가로 남긴다
// (selected-access-review §4-1). 짝을 요구하면 두 계정이 같은 객체를 200으로 읽었는데도 값 출처 기록이 없어(추측한 순번 ID,
// 회차 밖에서 만든 객체, 세션 없이 먼저 넣어 본 값) 후속 검토가 열리지 않았다(12/9 체인 접근통제 후보 22개 중 준비 1개).
// 주장 경로가 운영자가 선언한 객체 조회 틀에 맞아 객체 ID가 뽑힐 때만 고른다(최민준 리뷰 2026-12-09): 위조 토큰처럼 선언한
// 객체 경로가 아닌 곳을 주장한 객체 수준 후보(crAPI 후보 49 모양)는 고르지 않아 '다른 계정 참조 없음' 수동 검토로 남는다.
const EvidencePickClaim = "claimed_request"

// EvidencePickFunctionClaim은 요청이 여러 건인 호출에서 기능 수준 접근통제 후보(BFLA)의 주장 요청을 고른 표시다. 고르는 요청은
// EvidencePickClaim과 같다(주장 메서드·실제 경로와 글자 그대로 같고 시험 계정으로 귀속돼 2xx를 받은 요청, 같은 URL만이면 가장 앞
// 시도). 기능은 객체가 아니어서 선언 객체 조회 틀은 묻지 않는다. 이 관찰은 "그 계정이 그 기능을 불러 2xx를 받았다"까지만 말하고
// 그 역할이 막혀야 하는지는 말하지 않는다: 후속 검토(BFLA D1)가 운영자의 기능 정책·관리자 진술 계정으로 따로 비교하고, 모자라면
// 대기·판단 불가로 남는다. 이 표시가 없을 때 기능 수준 후보는 요청이 여러 건인 호출에서 원본 관찰을 못 얻어 늘 '관찰 없음'이었다
// (12/9 세 대상 체인 기능 수준 후보 5개 중 4개, 그중 crAPI 후보 97은 주장과 같은 귀속 200 요청이 호출에 정확히 하나 있었다).
const EvidencePickFunctionClaim = "function_claimed_request"

// EvidencePick은 호출 하나에서 고른 근거 시도, 고른 근거, 그 관찰이 결속되는 후보 하나다. GroupSize는 같은 요청 반복에서 첫째를 고른
// 경우(EvidencePickPairRepeat 또는 EvidencePickAnonymousClaimPairRepeat)의 같은 요청 건수이고, 그 밖에는 0이다.
type EvidencePick struct {
	AttemptRef  string
	By          string
	CandidateID int64
	GroupSize   int
}

// CrossAccountRequest는 교차 계정 객체 요청 짝에서 B 쪽(다른 계정의 값을 URL에 실은) 요청이다. Method·Path는 그 요청의 메서드와
// E②가 기록한 경로(observationPath: 실제 경로, 질의가 붙었으면 질의를 뺀 비교용 경로, 우리 보호 값이 든 경로면 빈 값)다. 나머지는
// 같은 요청을 다시 보낸 것인지 가르는 데 쓴다: 순번, 요청 URL digest(경로·질의), 요청 계정 판, URL 값 주인 계정 판(정렬).
type CrossAccountRequest struct {
	CallRef     string
	AttemptRef  string
	Method      string
	Path        string
	Sequence    uint64
	URLDigest   string
	AccountRef  string
	ValueOwners []string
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
			owners := append([]string(nil), o.URLValueAccountRefs...)
			slices.Sort(owners)
			for _, owner := range o.URLValueAccountRefs {
				if owner != "" && owner != o.RequestAccountRef {
					claims = append(claims, claim{request{o.Method, o.RequestURLDigest, owner},
						CrossAccountRequest{CallRef: result.Call.CallRef, AttemptRef: o.AttemptRef, Method: o.Method, Path: observationPath(o),
							Sequence: o.Sequence, URLDigest: o.RequestURLDigest, AccountRef: o.RequestAccountRef, ValueOwners: owners}})
				}
			}
		}
	}
	var out []CrossAccountRequest
	type key struct{ call, attempt, method, path string }
	seen := map[key]bool{}
	for _, c := range claims {
		k := key{c.by.CallRef, c.by.AttemptRef, c.by.Method, c.by.Path}
		if sent[c.owner] && !seen[k] {
			seen[k] = true
			out = append(out, c.by)
		}
	}
	return out
}

// observationPath는 근거 고르기가 주장 경로(claimed_path, 질의 없음)와 맞춰 보는 관찰 경로다. E②가 남긴 실제 경로(RequestPath)이고,
// 질의가 붙어 그 칸이 비었으면 질의를 뺀 비교용 경로(RequestComparePath, 이슈 #1214)다. 비교용 경로는 실제 경로와 같은 상한·보호
// 값 검사를 거친 값이고 회차 끝 고르기·기록에만 쓴다(모델 입력에 싣지 않음). 질의가 다른 요청은 경로가 같아도 URL digest가 달라
// 아래 규칙(정확히 하나·같은 URL만)이 다른 객체를 묶지 않는다. 둘 다 없으면(보호 값이 든 경로·길이 초과·보내지 않음) 빈 값이다.
func observationPath(o e2proxy.HTTPObservation) string {
	if o.RequestPath != "" {
		return o.RequestPath
	}
	return o.RequestComparePath
}

func crossAccountEligible(o e2proxy.HTTPObservation) bool {
	return o.RequestURLDigest != "" && o.RequestAccountRef != "" && o.LoginAttempt == nil && o.ForwardAttempted && o.ResponseComplete &&
		o.StatusCode >= http.StatusOK && o.StatusCode < http.StatusMultipleChoices
}

// EvidencePicks는 SelectedEvidenceAttempts의 결과다. 요청이 여러 건인 호출에서 후보마다 근거 시도를 하나씩 고르고(작업 73 D5: 저장
// 관찰은 호출당 하나가 아니라 후보당 하나), 같은 호출 안에서 같은 시도로 모인 후보의 주장이 모두 같으면 가장 작은 ID에만 결속한다.
type EvidencePicks struct {
	// ByCall은 호출 → 그 호출에서 고른 근거 시도들이다(후보 ID 순, 시도는 서로 다름).
	ByCall map[string][]EvidencePick
	// Shared는 같은 시도를 고른 후보 중 결속하지 못한 후보다(PreparationGapCallShared). 주장이 같으면 가장 작은 ID를 뺀
	// 후보들이고, 주장이 다르면 모두다. 한 관찰을 두 후보의 원본으로 주지 않는다(#1155 이동찬 P1).
	Shared map[int64]bool
}

// For는 후보 c에 결속된 근거 시도다.
func (p EvidencePicks) For(c db.DiagnosticCandidate) (EvidencePick, bool) {
	for _, pick := range p.ByCall[c.CallRef] {
		if pick.CandidateID == c.ID {
			return pick, true
		}
	}
	return EvidencePick{}, false
}

// SelectedEvidenceAttempts는 요청이 여러 건인 호출에서 접근통제 후보마다 저장할 근거 시도를 정한다. 후보마다 아래 규칙을 따로
// 적용하고(같은 호출의 다른 후보와 상관없이), 같은 호출에서 두 후보 이상이 같은 시도를 고르면 접근 수준·주장 메서드·경로·
// 지목 시도까지 모두 같을 때만 가장 작은 후보 ID에 결속한다. 나머지는 Shared에 넣고, 주장이 다르면 모두 Shared에 넣는다.
//   - 접근통제 후보(객체 수준 objectLevel, 기능 수준 functionLevel)만 고른다. 고른 요청은 늘 후보가 적은 주장 자원
//     (ClaimedMethod·ClaimedPath)과 메서드·경로가 글자 그대로 같은 요청이다(#1155 이동찬 P1: 한 호출에 자원 X·Y가 있고 짝은
//     X에만 있는데 후보는 Y를 말하는 경우 X의 관찰이 붙음). 경로는 observationPath(질의가 붙은 요청은 질의를 뺀 비교용 경로, 이슈
//     #1214)다.
//   - 객체 수준: 먼저 프로그램이 E② 기록으로 찾은 교차 계정 짝의 B 쪽 요청 가운데 주장과 같은 것이 정확히 하나면 그 시도다
//     (EvidencePickPair, 사용자 결정 2026-12-07). 둘 이상이어도 모두 같은 요청 반복이면 순번이 가장 앞선 시도다
//     (EvidencePickPairRepeat, 2026-12-09 감독 결정). URL digest·요청 계정·값 주인 집합이 같고 순번이 달라야 하며 관찰이 잘리지
//     않아야 한다. 조건이 다른 짝 요청이 둘 이상이면 고르지 않는다.
//   - 맞는 짝이 없으면, 주장 경로가 선언한 객체 조회 틀의 객체 경로(declaredObject가 참, ID가 뽑힘)일 때만 그 호출에서 주장과
//     같은 귀속 2xx 요청(로그인 아님, 전송·응답 완료)이 모두 같은 URL이면 가장 앞 시도다(EvidencePickClaim, 2026-12-09).
//     URL이 둘 이상이면 어느 객체인지 몰라 고르지 않는다. declaredObject가 nil(선언 없음·옛 회차)이면 주장 요청을 고르지 않는다.
//     소유는 후속 검토가 따로 확인한다.
//   - 객체 후보가 세션 없는 2xx 시도를 지목하면 같은 호출의 위 규칙으로 귀속 원본을 고른다. 고른 행에는 세션 없는 지목에서
//     왔다는 별도 표시를 남긴다. 지목 시도가 귀속 시도거나 2xx가 아니면 그 시도 하나만 본다.
//   - 기능 수준(functionLevel): 위 주장 요청과 같은 규칙으로 고른다(EvidencePickFunctionClaim). 선언 객체 틀은 묻지 않는다. 관찰이
//     잘린 호출은 보지 못한 요청에 다른 URL이 있을 수 있어 고르지 않는다. functionLevel이 nil이면 기능 수준 후보를 고르지 않는다.
//   - 위 세션 없는 객체 시도 예외 밖에서는 후보가 지목한 시도(ClaimedAttemptRef)만 본다(작업 72).
//   - 주장이 없거나 맞는 요청이 없으면 고르지 않는다. 그 밖 후보, 후보 ID가 없는 후보, 같은 호출 참조가 둘인 호출도 고르지 않는다.
func SelectedEvidenceAttempts(candidates []db.DiagnosticCandidate, calls []e2runner.TrustedResult, objectLevel, functionLevel func(db.DiagnosticCandidate) bool, declaredObject func(path string) bool) EvidencePicks {
	pairs := map[string][]CrossAccountRequest{}
	for _, p := range CrossAccountObjectRequests(calls) {
		pairs[p.CallRef] = append(pairs[p.CallRef], p)
	}
	truncated := map[string]bool{}
	results := map[string]e2runner.TrustedResult{}
	duplicateRefs := map[string]bool{}
	for _, call := range calls {
		if call.Call.ObservationsTruncated {
			truncated[call.Call.CallRef] = true
		}
		if _, dup := results[call.Call.CallRef]; dup {
			// 같은 호출 참조가 둘이면 어느 결과의 요청인지 모른다(저장 쪽도 이 호출을 버린다).
			duplicateRefs[call.Call.CallRef] = true
			continue
		}
		results[call.Call.CallRef] = call
	}
	type claim struct {
		object     bool
		method     string
		path       string
		attemptRef string
	}
	byCall, seenCandidates := map[string][]EvidencePick{}, map[int64]bool{}
	claims := map[int64]claim{}
	for _, c := range candidates {
		ref := c.CallRef
		// 후보 ID가 없는 후보는 결속할 수 없다: 저장 쪽(selectedObservations)이 후보 없는 고르기를 버린다. 같은 ID가 두 번
		// 나오면(기록 어긋남) 처음 것만 본다.
		if c.ID <= 0 || seenCandidates[c.ID] || duplicateRefs[ref] || c.ClaimedMethod == "" || c.ClaimedPath == "" {
			continue
		}
		var pick EvidencePick
		isObject := false
		switch {
		case objectLevel != nil && objectLevel(c):
			isObject = true
			pick = objectEvidencePick(results[ref], pairs[ref], truncated[ref], c, declaredObject)
		case functionLevel != nil && functionLevel(c) && !truncated[ref]:
			pick = functionEvidencePick(results[ref], c)
		default:
			continue
		}
		seenCandidates[c.ID] = true
		if pick.AttemptRef != "" {
			pick.CandidateID = c.ID
			byCall[ref] = append(byCall[ref], pick)
			claims[c.ID] = claim{object: isObject, method: c.ClaimedMethod, path: c.ClaimedPath, attemptRef: c.ClaimedAttemptRef}
		}
	}
	out := EvidencePicks{ByCall: map[string][]EvidencePick{}, Shared: map[int64]bool{}}
	for ref, picks := range byCall {
		attempts := map[string][]EvidencePick{}
		for _, p := range picks {
			attempts[p.AttemptRef] = append(attempts[p.AttemptRef], p)
		}
		var kept []EvidencePick
		for _, group := range attempts {
			if len(group) == 1 {
				kept = append(kept, group[0])
				continue
			}
			winner, sameClaim := group[0], true
			firstClaim := claims[winner.CandidateID]
			for _, p := range group[1:] {
				if claims[p.CandidateID] != firstClaim {
					sameClaim = false
				}
				if p.CandidateID < winner.CandidateID {
					winner = p
				}
			}
			for _, p := range group {
				if sameClaim && p.CandidateID == winner.CandidateID {
					kept = append(kept, p)
				} else {
					out.Shared[p.CandidateID] = true
				}
			}
		}
		if len(kept) > 0 {
			slices.SortFunc(kept, func(a, b EvidencePick) int { return cmp.Compare(a.CandidateID, b.CandidateID) })
			out.ByCall[ref] = kept
		}
	}
	return out
}

// objectEvidencePick은 객체 수준 후보 하나의 근거 시도다(SelectedEvidenceAttempts의 객체 수준 규칙). 못 고르면 빈 값이다.
func objectEvidencePick(call e2runner.TrustedResult, pairs []CrossAccountRequest, truncated bool, c db.DiagnosticCandidate, declaredObject func(string) bool) EvidencePick {
	if c.ClaimedAttemptRef != "" {
		// 세션 없는 성공 시도는 그 자체로 귀속 원본이 아니므로 같은 호출의 기존 짝·선언 경로 규칙을 적용한다.
		if o, ok := claimedAttemptObservation(call, c); ok && anonymousSuccessfulAttempt(o) {
			pick := unclaimedObjectEvidencePick(call, pairs, truncated, c, declaredObject)
			switch pick.By {
			case EvidencePickPair:
				pick.By = EvidencePickAnonymousClaimPair
			case EvidencePickPairRepeat:
				pick.By = EvidencePickAnonymousClaimPairRepeat
			case EvidencePickClaim:
				pick.By = EvidencePickAnonymousClaimRequest
			}
			return pick
		}
		// 그 밖의 지목은 기존처럼 그 시도 하나만 본다(작업 72).
		if attempt, by := claimedAttemptObjectPick(call, pairs, c, declaredObject); by != "" {
			return EvidencePick{AttemptRef: attempt, By: by}
		}
		return EvidencePick{}
	}
	return unclaimedObjectEvidencePick(call, pairs, truncated, c, declaredObject)
}

func anonymousSuccessfulAttempt(o e2proxy.HTTPObservation) bool {
	return o.RequestAccountRef == "" && o.LoginAttempt == nil && o.ForwardAttempted && o.ResponseComplete &&
		o.StatusCode >= http.StatusOK && o.StatusCode < http.StatusMultipleChoices
}

func unclaimedObjectEvidencePick(call e2runner.TrustedResult, pairs []CrossAccountRequest, truncated bool, c db.DiagnosticCandidate, declaredObject func(string) bool) EvidencePick {
	var matched []CrossAccountRequest
	for _, p := range pairs {
		if p.Method == c.ClaimedMethod && p.Path == c.ClaimedPath {
			matched = append(matched, p)
		}
	}
	switch {
	case len(matched) == 1:
		return EvidencePick{AttemptRef: matched[0].AttemptRef, By: EvidencePickPair}
	case len(matched) > 1 && !truncated && sameRequestRepeated(matched):
		first := matched[0]
		for _, p := range matched[1:] {
			if p.Sequence < first.Sequence {
				first = p
			}
		}
		return EvidencePick{AttemptRef: first.AttemptRef, By: EvidencePickPairRepeat, GroupSize: len(matched)}
	case len(matched) == 0 && declaredObject != nil && declaredObject(c.ClaimedPath):
		if attempt := claimedRequestAttempt(call, c.ClaimedMethod, c.ClaimedPath); attempt != "" {
			return EvidencePick{AttemptRef: attempt, By: EvidencePickClaim}
		}
	}
	return EvidencePick{}
}

// functionEvidencePick은 기능 수준 후보 하나의 근거 시도다(EvidencePickFunctionClaim). 못 고르면 빈 값이다.
func functionEvidencePick(call e2runner.TrustedResult, c db.DiagnosticCandidate) EvidencePick {
	if c.ClaimedAttemptRef != "" {
		if o, ok := claimedAttemptObservation(call, c); ok && crossAccountEligible(o) {
			return EvidencePick{AttemptRef: o.AttemptRef, By: EvidencePickFunctionClaim}
		}
		return EvidencePick{}
	}
	if attempt := claimedRequestAttempt(call, c.ClaimedMethod, c.ClaimedPath); attempt != "" {
		return EvidencePick{AttemptRef: attempt, By: EvidencePickFunctionClaim}
	}
	return EvidencePick{}
}

// validEvidencePick은 고른 근거와 같은 요청 건수의 모양이다. 같은 요청 반복만 건수가 둘 이상이다.
func validEvidencePick(by string, groupSize int) bool {
	return (by == EvidencePickPair || by == EvidencePickClaim || by == EvidencePickFunctionClaim ||
		by == EvidencePickAnonymousClaimPair || by == EvidencePickAnonymousClaimRequest) && groupSize == 0 ||
		(by == EvidencePickPairRepeat || by == EvidencePickAnonymousClaimPairRepeat) && groupSize >= 2
}

// sameRequestRepeated는 주장과 맞는 B 쪽 요청들이 같은 요청을 다시 보낸 것인지다: 요청 URL digest(빈 값 아님)·요청 계정·값 주인
// 계정 집합이 모두 같고, 순번이 서로 달라 첫째를 하나로 정할 수 있다(메서드·경로는 주장과 같은 것만 들어온다).
func sameRequestRepeated(matched []CrossAccountRequest) bool {
	first := matched[0]
	sequences := map[uint64]bool{}
	for _, p := range matched {
		if p.Sequence == 0 || sequences[p.Sequence] || p.URLDigest == "" || p.URLDigest != first.URLDigest || p.AccountRef != first.AccountRef ||
			!slices.Equal(p.ValueOwners, first.ValueOwners) {
			return false
		}
		sequences[p.Sequence] = true
	}
	return true
}

// claimedRequestAttempt는 호출에서 주장 자원과 메서드·경로(observationPath)가 글자 그대로 같은 귀속 2xx 요청의 가장 앞 시도다.
// 그런 요청이 없거나 URL(RequestURLDigest, 질의 포함)이 둘 이상이면 빈 값이다. 세션 없거나 귀속 안 된 요청은 시험 계정이 객체를
// 읽은 근거가 아니다. method·path는 비지 않은 주장이다(호출하는 쪽이 본다).
func claimedRequestAttempt(call e2runner.TrustedResult, method, path string) string {
	attempt, url := "", ""
	for _, o := range call.Call.Observations {
		if !crossAccountEligible(o) || o.Method != method || observationPath(o) != path {
			continue
		}
		if url != "" && o.RequestURLDigest != url {
			return ""
		}
		if attempt == "" {
			attempt, url = o.AttemptRef, o.RequestURLDigest
		}
	}
	return attempt
}

// claimedAttemptObservation은 후보가 지목한 시도(ClaimedAttemptRef)의 관찰이다. 호출에 그 시도가 정확히 하나 있고 메서드·경로가
// 후보의 주장과 같을 때만 준다(후보 도구가 주장을 그 시도에서 옮겼으므로 다르면 기록이 어긋난 것이다). 경로는 observationPath다.
func claimedAttemptObservation(call e2runner.TrustedResult, c db.DiagnosticCandidate) (e2proxy.HTTPObservation, bool) {
	var out e2proxy.HTTPObservation
	found := 0
	for _, o := range call.Call.Observations {
		if o.AttemptRef != c.ClaimedAttemptRef {
			continue
		}
		found++
		out = o
	}
	path := observationPath(out)
	if found != 1 || out.Method != c.ClaimedMethod || path == "" || path != c.ClaimedPath {
		return e2proxy.HTTPObservation{}, false
	}
	return out, true
}

// claimedAttemptObjectPick은 시도를 지목한 객체 수준 후보의 근거 시도다(작업 72). 그 시도가 E② 교차 계정 짝의 B 쪽 요청이면
// EvidencePickPair, 아니면 지금처럼 주장 경로가 선언한 객체 조회 틀에 맞고 귀속 2xx일 때만 EvidencePickClaim이다(최민준 리뷰
// 2026-12-09 조건 그대로). 시도를 정확히 알므로 같은 경로의 URL이 여럿이어도 고른다. 그 밖에는 고르지 않는다.
func claimedAttemptObjectPick(call e2runner.TrustedResult, pairs []CrossAccountRequest, c db.DiagnosticCandidate, declaredObject func(string) bool) (string, string) {
	o, ok := claimedAttemptObservation(call, c)
	if !ok {
		return "", ""
	}
	for _, p := range pairs {
		if p.AttemptRef == o.AttemptRef {
			return o.AttemptRef, EvidencePickPair
		}
	}
	if declaredObject != nil && declaredObject(c.ClaimedPath) && crossAccountEligible(o) {
		return o.AttemptRef, EvidencePickClaim
	}
	return "", ""
}

// pickedObservation은 저장할 관찰 하나와 (여러 건 중 골랐으면) 고른 근거다.
type pickedObservation struct {
	observation e2proxy.HTTPObservation
	pick        EvidencePick
}

// selectedObservations는 호출에서 저장할 관찰들이다. 요청이 1건인 호출은 그 관찰 하나(고른 근거 없음)이고, 여러 건인 호출은
// 고른 근거 시도마다 그 관찰이다(후보당 하나). 시도 참조가 호출에 정확히 하나 있지 않은 고르기는 버린다.
func selectedObservations(call e2runner.TrustedResult, picks EvidencePicks) []pickedObservation {
	observations := call.Call.Observations
	if len(observations) == 1 {
		return []pickedObservation{{observation: observations[0]}}
	}
	var out []pickedObservation
	for _, pick := range picks.ByCall[call.Call.CallRef] {
		if pick.AttemptRef == "" || pick.CandidateID <= 0 || !validEvidencePick(pick.By, pick.GroupSize) {
			continue
		}
		found := -1
		for i := range observations {
			if observations[i].AttemptRef == pick.AttemptRef {
				if found >= 0 {
					// 같은 시도 참조가 둘이면 어느 쪽인지 모른다.
					found = -2
					break
				}
				found = i
			}
		}
		if found >= 0 {
			out = append(out, pickedObservation{observation: observations[found], pick: pick})
		}
	}
	return out
}

// CandidateOwnsStoredObservation은 저장 관찰이 이 후보의 근거로 고른 것인지 본다. 요청이 1건인 호출의 행(EvidencePick 없음)은
// 지금처럼 그 호출 후보의 관찰이다. 고른 행은 그 행이 결속된 후보 하나의 것이고, 같은 호출의 다른 후보는 (유형이 같아도)
// 물려받지 않는다. 객체 수준 표시의 행은 객체 수준 후보(objectLevel)만, 기능 수준 표시의 행은 기능 수준 후보만 읽는다.
func CandidateOwnsStoredObservation(c db.DiagnosticCandidate, row StoredObservationV2, objectLevel bool) bool {
	if row.Source.CallRef != c.CallRef {
		return false
	}
	switch row.EvidencePick {
	case "":
		return true
	case EvidencePickPair, EvidencePickPairRepeat, EvidencePickClaim,
		EvidencePickAnonymousClaimPair, EvidencePickAnonymousClaimPairRepeat, EvidencePickAnonymousClaimRequest:
		// 유효한 고른 행의 결속 후보는 늘 0보다 크다(ValidSelectedStoredObservation).
		return objectLevel && row.EvidenceCandidateID == c.ID
	case EvidencePickFunctionClaim:
		return FunctionLevelCandidate(c) && row.EvidenceCandidateID == c.ID
	}
	return false
}

// DeclaredObjectPath는 운영자가 선언한 경로 ID 조회 틀(e3contract 선언의 Read.PathTemplate, 질의 ID 아님) 가운데 하나에 맞아
// 실제 경로에서 객체 ID가 뽑히는지를 보는 판정이다(EvidencePickClaim의 조건). 틀이 없으면 nil이라 주장 요청을 고르지 않는다.
// 틀이 무효면 그 틀은 아무 경로에도 맞지 않는다(e3contract.ObjectIDFromPath가 거절).
func DeclaredObjectPath(templates []string) func(path string) bool {
	if len(templates) == 0 {
		return nil
	}
	own := append([]string(nil), templates...)
	return func(path string) bool {
		for _, t := range own {
			if _, _, ok := e3contract.ObjectIDFromPath(t, path); ok {
				return true
			}
		}
		return false
	}
}
