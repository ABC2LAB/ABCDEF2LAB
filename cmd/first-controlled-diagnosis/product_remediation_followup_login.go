package main

import "github.com/Autumn-27/artex/learnedlogin"

// 후속 실행은 끝난 원본 회차의 세션이나 단지 learned 상태인 방법을 쓰지 않는다.
// 실제 송신 전 현재 승인·범위 검사는 별도로 다시 수행한다.
func (r *productTargetRegistry) verifiedFollowupLoginMethod(targetID, label string, revision uint64, credentialSHA256 string) (learnedlogin.Learned, string, error) {
	if r == nil || targetID == "" || label == "" || credentialSHA256 == "" {
		return learnedlogin.Learned{}, "account_changed", errPreparation
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.check() != nil {
		return learnedlogin.Learned{}, "login_method_unverified", errPreparation
	}
	rec, ok := r.records[targetID]
	st := r.accounts[targetID][label]
	if !ok || st == nil || rec.Target.Revision != revision || st.credentialSHA256 != credentialSHA256 {
		return learnedlogin.Learned{}, "account_changed", nil
	}
	l := st.loginLearned
	if l == nil || l.targetRevision != revision || l.credentialSHA256 != credentialSHA256 ||
		loginMethodVerifiedFor(rec, st, l.methodSHA256, l.since) == nil {
		return learnedlogin.Learned{}, "login_method_unverified", nil
	}
	m := l.method.Clone()
	if m.Validate() != "" || m.Digest() != l.methodSHA256 {
		return learnedlogin.Learned{}, "login_method_unverified", errPreparation
	}
	return learnedlogin.Learned{Method: m, Source: learnedlogin.Source{RunRef: l.runRef, AttemptRef: l.attemptRef, At: l.at}}, "", nil
}
