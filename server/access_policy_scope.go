package server

import (
	"regexp"
	"strings"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/report"
)

// 후보별 접근통제 정책 확인·후속 검토의 범위 규칙(계약 access-policy-confirmation §2, selected-access-review §2). 관리 API(후속 검토
// 선택)와 준비 서비스(정책 확인·후속 실행)가 같은 판단을 쓴다.

// 정책 종류: 객체 수준(BOLA·IDOR)과 기능 수준(BFLA). AccessPolicyAmbiguous는 객체 수준(IDOR·BOLA·object-level)과 기능 수준
// 표기가 함께 있어 판정기를 고를 수 없는 접근통제 후보다(작업 지시 §3.4). E③ 수평·수직 어느 쪽에도 넣지 않고 LLM 검증으로도
// 넘기지 않는다 — 확인되지 않은 상태로 남고 사유는 access_kind_ambiguous다.
const (
	AccessPolicyObject    = "object"
	AccessPolicyFunction  = "function"
	AccessPolicyAmbiguous = "ambiguous"
)

// 식별자 모양 경로 조각(계약 §2). 대상 앱 이름·경로를 하드코딩하지 않고 값의 모양만 본다.
var (
	accessPathDecimal = regexp.MustCompile(`^[0-9]+$`)
	accessPathUUID    = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	accessPathHex     = regexp.MustCompile(`^[0-9a-fA-F]{8,}$`)
	accessPathToken   = regexp.MustCompile(`^[A-Za-z0-9_-]{24,}$`)
)

// AccessPolicyTemplate은 실제 경로 원문을 정책 경로 틀로 바꾼다. 식별자 모양 조각만 {id}로 바꾸고 나머지는 원문 그대로 둔다.
// 원문이 정책 범위로 쓸 수 없는 모양이면 빈 값이다.
func AccessPolicyTemplate(path string) string {
	if !strings.HasPrefix(path, "/") || len(path) > ObservedPathMaxBytes || strings.ContainsAny(path, "?#{} \t\r\n") {
		return ""
	}
	parts := strings.Split(path, "/")
	for i, p := range parts {
		if p == "" {
			continue
		}
		if accessPathDecimal.MatchString(p) || accessPathUUID.MatchString(p) || accessPathHex.MatchString(p) && strings.ContainsAny(p, "0123456789") ||
			accessPathToken.MatchString(p) && strings.ContainsAny(p, "0123456789") {
			parts[i] = "{id}"
		}
	}
	return strings.Join(parts, "/")
}

// AccessPolicyKindOf는 후보 분류 낱말로 종류를 고른다(계약 §2). 접근통제 후보가 아니면 빈 값이다. 모델 문구는 종류만 고르고
// 정책 답을 짓지 않는다.
func AccessPolicyKindOf(labels ...string) string {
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
		return AccessPolicyAmbiguous
	case function:
		return AccessPolicyFunction
	case object || has("access_control", "access control", "broken_access", "authorization"):
		return AccessPolicyObject
	}
	return ""
}

// candidateObjectLevel은 후보가 객체 수준 접근통제 후보(BOLA·IDOR)인지다. 근거 시도를 프로그램이 고를지 가른다.
func candidateObjectLevel(c db.DiagnosticCandidate) bool {
	return AccessPolicyKindOf(c.VulnClass, c.VerificationClaim, c.Name) == AccessPolicyObject
}

// accessClassOfCandidate는 최초 후보 표기(유형·주장·이름)에서 유도한 접근통제 분류다(보고서 D4, 미검증). 기능 수준은 BFLA, 객체
// 수준은 BOLA이고, 후보가 스스로 IDOR(직접 객체 참조)라고 적었으면 그 세부 표시를 단다. 접근통제 후보가 아니면 nil이다.
func accessClassOfCandidate(c db.DiagnosticCandidate) *report.DiagnosticAccessClass {
	switch AccessPolicyKindOf(c.VulnClass, c.VerificationClaim, c.Name) {
	case AccessPolicyFunction:
		return &report.DiagnosticAccessClass{Class: report.AccessClassBFLA, Source: report.AccessClassFromCandidate}
	case AccessPolicyObject:
		text := strings.ToLower(c.VulnClass + " " + c.VerificationClaim + " " + c.Name)
		direct := strings.Contains(text, "idor") || strings.Contains(text, "direct object") || strings.Contains(text, "직접 객체")
		return &report.DiagnosticAccessClass{Class: report.AccessClassBOLA, DirectObjectReference: direct, Source: report.AccessClassFromCandidate}
	}
	return nil
}
