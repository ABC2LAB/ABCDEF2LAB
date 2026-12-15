package main

// activeDeclarationPlan은 지금 유효 선언으로 도는 표식 확정 계획이다(발급 시험용). 선언이 없으면 선언 없는 계획이라 발급이 거절된다.
func activeDeclarationPlan(l *urlLoadedProfile) *accessReviewPlan {
	plan := &accessReviewPlan{kind: accessPolicyObject}
	if l == nil || l.productTarget == nil || l.productRegistry == nil {
		return plan
	}
	if d, ok := l.productRegistry.activeDeclaration(*l.productTarget); ok {
		plan.declaration, plan.declarationDigest = d, accessDeclarationDigest(d)
	}
	return plan
}
