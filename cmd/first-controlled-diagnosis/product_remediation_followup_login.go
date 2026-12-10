package main

import "github.com/Autumn-27/artex/learnedlogin"

// 후속 실행은 끝난 원본 회차의 세션이나 단지 learned 상태인 방법을 쓰지 않는다. 검증 전용 계정만 자기 방법이 없을 때
// 형제 계정의 verified 방법을 빌린다(product_sibling_login_method.go).
// 실제 송신 전 현재 승인·범위 검사는 별도로 다시 수행한다.
func (r *productTargetRegistry) verifiedFollowupLoginMethod(targetID, label string, revision uint64, credentialSHA256 string) (learnedlogin.Learned, string, error) {
	m, _, reason, err := r.followupLoginMethod(targetID, label, revision, credentialSHA256)
	return m, reason, err
}

// followupLoginMethod는 verifiedFollowupLoginMethod와 같고, 형제 방법을 빌렸으면 그 출처 계정 라벨도 돌려준다(자기 방법이면 빈 값).
func (r *productTargetRegistry) followupLoginMethod(targetID, label string, revision uint64, credentialSHA256 string) (learnedlogin.Learned, string, string, error) {
	if r == nil || targetID == "" || label == "" || credentialSHA256 == "" {
		return learnedlogin.Learned{}, "", "account_changed", errPreparation
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.check() != nil {
		return learnedlogin.Learned{}, "", "login_method_unverified", errPreparation
	}
	rec, ok := r.records[targetID]
	st := r.accounts[targetID][label]
	if !ok || st == nil || rec.Target.Revision != revision || st.credentialSHA256 != credentialSHA256 {
		return learnedlogin.Learned{}, "", "account_changed", nil
	}
	l := st.loginLearned
	if l == nil || l.targetRevision != revision || l.credentialSHA256 != credentialSHA256 ||
		loginMethodVerifiedFor(rec, st, l.methodSHA256, l.since) == nil {
		// 자기 verified 방법이 없는 검증 전용 계정은 같은 대상 다른 계정의 verified 방법 모양을 빌린다(§6-2 형제 검증 방법).
		// 계획과 실행이 같은 함수로 다시 고르므로, 그 사이 형제 방법이 바뀌면 방법 해시가 달라 실행 전에 멈춘다.
		if borrowed, from, reason := r.siblingVerifiedLocked(targetID, label, revision, credentialSHA256); reason == "" {
			return borrowed, from, "", nil
		}
		return learnedlogin.Learned{}, "", "login_method_unverified", nil
	}
	m := l.method.Clone()
	if m.Validate() != "" || m.Digest() != l.methodSHA256 {
		return learnedlogin.Learned{}, "", "login_method_unverified", errPreparation
	}
	return learnedlogin.Learned{Method: m, Source: learnedlogin.Source{RunRef: l.runRef, AttemptRef: l.attemptRef, At: l.at}}, "", "", nil
}
