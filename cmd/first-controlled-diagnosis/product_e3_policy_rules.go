package main

import (
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/internal/pathscope"
	"github.com/Autumn-27/artex/oracle"
	"github.com/Autumn-27/artex/server"
)

// productE3PolicyRules는 대상 승인·동결 선언과 시험 계정 역할이 맞을 때만 목적별 규칙을 발급한다.
// 호출자는 같은 선언을 회차에 동결하고, 결과 정책 전체를 authority.json의 digest에 묶는다.
func productE3PolicyRules(policy server.E2HTTPFilePolicy, target productTargetRecord, declaration e3contract.Declaration) (server.E2HTTPFilePolicy, int) {
	if !target.ReversibleWrites || target.WriteConsent == "" || policy.Auth == nil ||
		declaration.Validate() != nil || declarationScopeField(target, declaration) != "" ||
		declaration.OwnerAccountLabel == "" || declaration.CrossAccountLabel == "" ||
		declaration.OwnerAccountLabel == declaration.CrossAccountLabel || !declaration.AccountsSamePrivilege {
		return policy, 0
	}
	labels := map[string]bool{}
	for _, account := range policy.Auth.Accounts {
		labels[account.Label] = true
	}
	if !labels[declaration.OwnerAccountLabel] || !labels[declaration.CrossAccountLabel] {
		return policy, 0
	}
	// 현재 E② 계약은 각 목적 규칙의 메서드도 Worker 승인 범위에 있어야 한다.
	// 이 조건이 없으면 실행 정책 자체가 거부되므로, 확정 단계만 0몫으로 둔다. 쿼리 ID 조회(withQuery)는 고정 경로 전체를
	// 쿼리가 붙은 채로 덮는 접두 규칙이어야 한다(e2proxy e3InWorkerScope와 같은 규칙, 결정안 §3.2).
	covered := func(path, method string, read, withQuery bool) bool {
		matchPath := path
		if read {
			matchPath, _, _ = strings.Cut(path, "/{id}")
		}
		for _, rule := range policy.Rules {
			if rule.Purpose != "" || rule.Origin != target.Target.Origin || rule.ConnectIP != target.SelectedIP ||
				rule.TLSSPKISHA256 != target.Target.TLSSPKISHA256 || read && rule.PathMatch == "exact" {
				continue
			}
			methodAllowed := false
			for _, allowed := range rule.Methods {
				methodAllowed = methodAllowed || allowed == method
			}
			if methodAllowed && (pathscope.Scope{Path: rule.PathPrefix, Mode: pathscope.Mode(rule.PathMatch)}).Allows(matchPath, withQuery) {
				return true
			}
		}
		return false
	}
	if !covered(declaration.Identity.Path, "GET", false, false) {
		return policy, 0
	}
	for _, kind := range declaration.Types {
		if kind.Confirmable() && (!covered(kind.Create.Path, kind.Create.Method, false, false) ||
			!covered(kind.Read.PathTemplate, "GET", true, kind.Read.IDQuery != "")) {
			return policy, 0
		}
	}
	add := func(ref, purpose, path, method, idQuery string) {
		policy.Rules = append(policy.Rules, server.E2HTTPFileRule{Ref: ref, Purpose: purpose,
			Origin: target.Target.Origin, ConnectIP: target.SelectedIP, TLSSPKISHA256: target.Target.TLSSPKISHA256,
			PathPrefix: path, PathScopeRef: ref + "-path", Methods: []string{method}, IDQuery: idQuery,
			ApprovalDisplay: server.RequestApprovalDisplay{QueryKeys: []string{}, JSONFields: []string{}}})
	}
	count := 0
	for _, kind := range declaration.Types {
		if kind.Confirmable() {
			count++
		}
	}
	if count == 0 {
		return policy, 0
	}
	// 기존 Worker 규칙의 ref와 겹치면 실행 정책 전체가 무효가 되므로 확정 몫만 닫는다.
	refs := make(map[string]bool, len(policy.Rules)+1+count*2)
	for _, rule := range policy.Rules {
		refs[rule.Ref] = true
	}
	if refs["e3-identity"] {
		return policy, 0
	}
	for i, kind := range declaration.Types {
		if !kind.Confirmable() {
			continue
		}
		ref := "e3-" + strconv.Itoa(i)
		if refs[ref+"-create"] || refs[ref+"-read"] {
			return policy, 0
		}
	}
	add("e3-identity", e2proxy.PurposeE3Identity, declaration.Identity.Path, "GET", "")
	for i, kind := range declaration.Types {
		if !kind.Confirmable() {
			continue
		}
		ref := "e3-" + strconv.Itoa(i)
		add(ref+"-create", e2proxy.PurposeE3Create, kind.Create.Path, kind.Create.Method, "")
		// 쿼리 ID 조회는 조회 규칙에 키를 싣는다. E②가 그 규칙으로 <경로>?<키>=<ID> 한 모양만 보낸다.
		add(ref+"-read", e2proxy.PurposeE3Read, kind.Read.PathTemplate, "GET", kind.Read.IDQuery)
	}
	policy.E3WriteConsent, policy.E3Resettable = true, true
	return policy, count
}

// productE3FunctionRules는 사용자 선택형 BFLA 후속 검토(D1)의 목적 규칙이다: 동결 선언의 신원 GET 하나와 고른 기능의 정확한
// GET 하나뿐이다. 쓰기 규칙·쓰기 동의 표시는 싣지 않는다(읽기 전용 비교). 관리자·일반 사용자 계정이 실행 정책에 결속돼 있고 두
// 경로가 같은 Worker 승인 범위 안일 때만 발급하고, 아니면 확정 몫 0이다(E②가 규칙 밖·제외 경로 요청을 다시 막는다).
func productE3FunctionRules(policy server.E2HTTPFilePolicy, target productTargetRecord, declaration e3contract.Declaration, plan *accessReviewPlan) (server.E2HTTPFilePolicy, int) {
	if plan == nil || plan.kind != accessPolicyFunction || !plan.function.Valid() || policy.Auth == nil ||
		policy.E3WriteConsent || policy.E3Resettable ||
		!plan.vertical.Registered || !plan.vertical.ReadOnly || plan.vertical.MemberAccess != oracle.AccessDeny ||
		plan.candidate.Ref != plan.function.Ref || plan.candidate.Method != "GET" || plan.candidate.PathPattern != plan.function.Path ||
		declaration.Validate() != nil || declarationScopeField(target, declaration) != "" ||
		plan.privileged == "" || plan.unprivileged == "" || plan.privileged == plan.unprivileged {
		return policy, 0
	}
	// 확정 몫은 종류 하나 몫이다(다시 로그인·신원 2 + 기능 조회 3 + 신원 재확인 1이 그 안에 든다).
	return programReadRules(policy, target, declaration, plan.privileged, plan.unprivileged, "e3-function", e2proxy.PurposeE3FunctionRead, plan.function.Path, "",
		plan.function.Query)
}

// productE3ObjectRules는 읽기 기반 수평 확정(R1, 계약 selected-access-review §4-1)의 목적 규칙이다: 동결 선언의 신원 GET 하나와
// 고른 객체의 정확한 GET 하나뿐이다. 쓰기 규칙·쓰기 동의 표시는 싣지 않는다(표식 생성 없음). 고른 객체가 동결 선언의 그 종류와
// 맞고, 선언의 A·B 계정이 실행 정책에 결속돼 있고, 두 경로가 같은 Worker 승인 범위 안일 때만 발급하며 아니면 확정 몫 0이다.
func productE3ObjectRules(policy server.E2HTTPFilePolicy, target productTargetRecord, declaration e3contract.Declaration, plan *accessReviewPlan) (server.E2HTTPFilePolicy, int) {
	if plan == nil || plan.kind != accessPolicyObject || !plan.object.Valid() || policy.Auth == nil ||
		policy.E3WriteConsent || policy.E3Resettable || plan.candidate.Ref != plan.object.Ref || plan.candidate.Method != "GET" ||
		declaration.Validate() != nil || declarationScopeField(target, declaration) != "" {
		return policy, 0
	}
	matched := 0
	for _, t := range declaration.Types {
		if plan.object.MatchesType(t) && e3contract.PathPatternMatches(plan.candidate.PathPattern, t.Read.PathTemplate) {
			matched++
		}
	}
	if matched != 1 {
		return policy, 0
	}
	// 확정 몫은 종류 하나 몫이다(다시 로그인·신원 2 + 객체 조회 3 + 신원 재확인 1이 그 안에 든다).
	return programReadRules(policy, target, declaration, declaration.OwnerAccountLabel, declaration.CrossAccountLabel, "e3-object",
		e2proxy.PurposeE3ObjectRead, plan.object.Path, plan.object.IDQuery, "")
}

// programReadRules는 두 계정이 실행 정책에 결속돼 있고 신원 경로·조회 경로가 같은 Worker GET 승인 범위 안일 때 신원 GET 규칙과
// 조회 GET 규칙 하나(정확한 경로, 쿼리 ID 객체 조회면 고정 경로+키)를 더하고 확정 몫 1을 돌려준다. 이미 E③ 규칙이 있거나 참조가
// 겹치면 몫 0이다. 쿼리 ID 규칙은 E②와 같이 쿼리가 붙은 고정 경로를 덮는 접두 Worker 규칙이 있어야 한다.
// exactQuery는 쿼리가 있는 기능 조회(R4)의 정준 쿼리 원문이다(E² 정확 쿼리 규칙). idQuery와 함께 쓰지 않는다.
func programReadRules(policy server.E2HTTPFilePolicy, target productTargetRecord, declaration e3contract.Declaration, first, second, ref, purpose, path, idQuery, exactQuery string) (server.E2HTTPFilePolicy, int) {
	if idQuery != "" && exactQuery != "" {
		return policy, 0
	}
	if first == "" || second == "" || first == second {
		return policy, 0
	}
	labels := map[string]bool{}
	for _, account := range policy.Auth.Accounts {
		labels[account.Label] = true
	}
	if !labels[first] || !labels[second] {
		return policy, 0
	}
	covered := func(path string, withQuery bool) bool {
		for _, rule := range policy.Rules {
			if rule.Purpose != "" || rule.Origin != target.Target.Origin || rule.ConnectIP != target.SelectedIP ||
				rule.TLSSPKISHA256 != target.Target.TLSSPKISHA256 || withQuery && pathscope.Mode(rule.PathMatch) != pathscope.Prefix {
				continue
			}
			for _, allowed := range rule.Methods {
				if allowed == "GET" && (pathscope.Scope{Path: rule.PathPrefix, Mode: pathscope.Mode(rule.PathMatch)}).Allows(path, withQuery) {
					return true
				}
			}
		}
		return false
	}
	if !covered(declaration.Identity.Path, false) || !covered(path, idQuery != "" || exactQuery != "") {
		return policy, 0
	}
	for _, rule := range policy.Rules {
		if rule.Ref == "e3-identity" || rule.Ref == ref || rule.Purpose == e2proxy.PurposeE3Identity || rule.Purpose == e2proxy.PurposeE3Create ||
			rule.Purpose == e2proxy.PurposeE3Read || rule.Purpose == e2proxy.PurposeE3FunctionRead || rule.Purpose == e2proxy.PurposeE3ObjectRead {
			return policy, 0
		}
	}
	for _, r := range []struct{ ref, purpose, path string }{
		{"e3-identity", e2proxy.PurposeE3Identity, declaration.Identity.Path},
		{ref, purpose, path},
	} {
		policy.Rules = append(policy.Rules, server.E2HTTPFileRule{Ref: r.ref, Purpose: r.purpose,
			Origin: target.Target.Origin, ConnectIP: target.SelectedIP, TLSSPKISHA256: target.Target.TLSSPKISHA256,
			PathPrefix: r.path, PathScopeRef: r.ref + "-path", Methods: []string{"GET"},
			ApprovalDisplay: server.RequestApprovalDisplay{QueryKeys: []string{}, JSONFields: []string{}}})
	}
	if idQuery != "" {
		policy.Rules[len(policy.Rules)-1].IDQuery = idQuery
	}
	if exactQuery != "" {
		policy.Rules[len(policy.Rules)-1].ExactQuery = exactQuery
	}
	return policy, 1
}
