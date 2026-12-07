package candidateverify

import (
	"strings"

	"github.com/Autumn-27/artex/db"
)

// 접근통제 후보 종류: 객체 수준(BOLA·IDOR)과 기능 수준(BFLA). AccessKindAmbiguous는 두 표기가 함께 있어 판정기를 고를 수 없는
// 후보다. 후보 저장 도구(주장 자원 칸 필수 여부)·회차 마감(근거 시도 고르기)·후속 검토(server.AccessPolicyKindOf)가 같은 판단을
// 쓰도록 한 곳에 둔다.
const (
	AccessKindObject    = "object"
	AccessKindFunction  = "function"
	AccessKindAmbiguous = "ambiguous"
)

// AccessKindOf는 후보 분류 낱말로 종류를 고른다(계약 access-policy-confirmation §2). 접근통제 후보가 아니면 빈 값이다. 모델 문구는
// 종류만 고르고 정책 답을 짓지 않는다.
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
	return AccessKindOf(c.VulnClass, c.VerificationClaim, c.Name) == AccessKindObject
}
