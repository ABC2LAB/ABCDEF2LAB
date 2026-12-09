package candidateverify

import (
	"strings"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
)

// 접근통제 후보 종류: 객체 수준(BOLA·IDOR)과 기능 수준(BFLA). AccessKindAmbiguous는 두 표기가 함께 있어 판정기를 고를 수 없는
// 후보다. 후보 저장 도구(주장 자원 칸 필수 여부)·회차 마감(근거 시도 고르기)·정책 확인·후속 검토 선택·보고서 분류가 같은 판단
// (CandidateAccessKind)을 쓰도록 한 곳에 둔다.
const (
	AccessKindObject    = "object"
	AccessKindFunction  = "function"
	AccessKindAmbiguous = "ambiguous"
)

// CandidateAccessKind는 후보의 종류를 정한다(결정안 docs/access-review-followup-decision.md §2). 접근통제 후보가 아니면 빈 값이다.
//  1. 후보 도구의 종류 칸(db.DiagnosticCandidate.AccessKind)에 값이 있으면 그 값이 종류다. 유형 낱말이나 프로그램 근거로 뒤집지
//     않는다(칸이 none이면 유형에 IDOR가 적혀 있어도 접근통제 후보가 아니다).
//  2. 칸 없는 후보(옛 기록·칸 누락·목록 밖 값)는 지금처럼 유형 낱말로 고른다(AccessKindOf, 두 쪽 낱말이 함께면 애매).
//
// 칸 없는 후보의 프로그램 근거(주장 경로가 선언 객체 조회 틀에 맞으면 객체 수준)는 넣지 않는다(사용자 결정 2026-12-08). 이
// 판단을 쓰는 서버 쪽 자리(회차 마감·후속 검토 선택·보고서)에 선언 조회 틀이 없어, 일부 자리에만 넣으면 같은 후보의 종류가
// 자리마다 달라진다. 실제 회차에서 종류 칸을 채우는 비율(진단 로그 candidate_access_kind_checked)이 낮으면 그때 서버에 선언
// 조회 틀을 주는 방법(접근통제 지도 계약 변경)을 다시 본다.
func CandidateAccessKind(c db.DiagnosticCandidate) string {
	switch c.AccessKind {
	case db.CandidateAccessKindObject:
		return AccessKindObject
	case db.CandidateAccessKindFunction:
		return AccessKindFunction
	case db.CandidateAccessKindNone:
		return ""
	}
	return AccessKindOf(c.VulnClass, c.VerificationClaim, c.Name)
}

// AccessKindOf는 후보 분류 낱말로 종류를 고른다(계약 access-policy-confirmation §2). 접근통제 후보가 아니면 빈 값이다. 모델 문구는
// 종류만 고르고 정책 답을 짓지 않는다. 종류 칸이 없는 후보에만 쓴다 — 후보의 종류는 CandidateAccessKind로 묻는다.
func AccessKindOf(labels ...string) string {
	text := strings.ToLower(strings.Join(labels, " "))
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(text, w) {
				return true
			}
		}
		return false
	}
	function := has("bfla", "function-level", "function level", "privilege")
	object := has("idor", "bola", "object-level", "object level")
	switch {
	case function && object:
		// 객체 수준과 기능 수준을 둘 다 적었다. 한쪽 판정기를 임의로 고르지 않는다.
		return AccessKindAmbiguous
	case function:
		return AccessKindFunction
	case object || has("access_control", "access control", "broken_access", "authorization"):
		return AccessKindObject
	}
	return ""
}

// ObjectLevelCandidate는 후보가 객체 수준 접근통제 후보(BOLA·IDOR)인지다.
func ObjectLevelCandidate(c db.DiagnosticCandidate) bool {
	return CandidateAccessKind(c) == AccessKindObject
}

// FunctionLevelCandidate는 후보가 기능 수준 접근통제 후보(BFLA)인지다. 객체·기능 수준을 둘 다 적은 칸 없는 후보(모호)는 아니다.
func FunctionLevelCandidate(c db.DiagnosticCandidate) bool {
	return CandidateAccessKind(c) == AccessKindFunction
}

// AccessKindValueOwnerMismatches는 종류 칸과 프로그램 쪽 근거가 다른 방향인 후보다(결정안 §2 '칸과 근거가 어긋난 건수'): 칸이
// 기능 수준·그 밖인데, 그 후보가 가리킨 요청에 다른 계정의 E② 값 주인 기록(url_value_account_refs)이 실렸다. 가리킨 요청은 주장
// 자원(메서드·실제 경로)과 글자 그대로 같은 요청이고, 주장이 없으면 요청 한 건 호출의 그 요청이다. 종류는 칸 값 그대로 둔다 —
// 값 주인 기록은 고정 기능 경로에도 실릴 수 있어 종류를 뒤집는 근거가 아니다. 회차 마감이 후보마다 한 번 세어 진단 로그에 남기고,
// 실제 회차에서 모델 칸이 틀리는지 근거가 틀리는지 보는 자료로만 쓴다(판정·정책 입력 아님).
func AccessKindValueOwnerMismatches(candidates []db.DiagnosticCandidate, calls []e2runner.TrustedResult) []db.DiagnosticCandidate {
	byCall := map[string][]e2proxy.HTTPObservation{}
	for _, result := range calls {
		byCall[result.Call.CallRef] = result.Call.Observations
	}
	var out []db.DiagnosticCandidate
	for _, c := range candidates {
		if c.AccessKind != db.CandidateAccessKindFunction && c.AccessKind != db.CandidateAccessKindNone {
			continue
		}
		observations := byCall[c.CallRef]
		claimed := c.ClaimedMethod != "" && c.ClaimedPath != ""
		for _, o := range observations {
			pointed := claimed && o.Method == c.ClaimedMethod && o.RequestPath == c.ClaimedPath || !claimed && len(observations) == 1
			if pointed && crossAccountValueOwner(o) {
				out = append(out, c)
				break
			}
		}
	}
	return out
}

// crossAccountValueOwner는 관찰에 요청 계정과 다른 계정의 값 주인 기록이 있는지다.
func crossAccountValueOwner(o e2proxy.HTTPObservation) bool {
	for _, owner := range o.URLValueAccountRefs {
		if owner != "" && owner != o.RequestAccountRef {
			return true
		}
	}
	return false
}
