package main

import (
	"sort"

	"github.com/Autumn-27/artex/learnedlogin"
)

// 검증 전용 계정(multi-account-authorization §2-2)은 모델 실행에 결속되지 않아 모델이 로그인한 적이 없고, 그래서 자기 배운
// 방법이 없다. 프로그램 로그인(model-login-attempts §6-2)은 새 로그인 방법을 지어내지 않으므로, 같은 대상에서 다른 계정이
// 프로그램 재현으로 verified까지 세운 방법의 모양(경로·칸 이름·세션 자리)만 빌린다. 아이디·비밀번호 값은 늘 그 계정 자신의
// 결속 자격에서 읽는다(빌린 방법에는 값이 없다).

// productSiblingLoginSource는 빌린 방법으로 다시 로그인했다는 출처 표시다(로그). 이 방법의 재현 성공은 그 계정의 verified로
// 남기지 않는다(그 계정에는 learned가 없고, verified를 세운 자격은 형제 계정의 것이다).
const productSiblingLoginSource = "sibling"

// productSiblingMethodReader는 형제 검증 방법을 읽는 경계다(대상 레지스트리가 구현).
type productSiblingMethodReader interface {
	siblingVerifiedLoginMethod(targetID, label string, revision uint64, credentialSHA256 string) (learnedlogin.Learned, string, learnedlogin.Reason)
}

// siblingVerifiedLoginMethod는 label이 지금 검증 전용이고 지금 대상 판·자격 판이 결속한 것과 같을 때, 같은 대상 다른 계정의
// verified 방법과 그 계정 라벨을 준다. 검증 전용이 아니면 learned_login_none이다(형제 방법은 검증 전용 계정만 빌린다).
func (r *productTargetRegistry) siblingVerifiedLoginMethod(targetID, label string, revision uint64, credentialSHA256 string) (learnedlogin.Learned, string, learnedlogin.Reason) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.check() != nil {
		return learnedlogin.Learned{}, "", learnedlogin.ReasonRecordInvalid
	}
	return r.siblingVerifiedLocked(targetID, label, revision, credentialSHA256)
}

// siblingVerifiedLocked는 레지스트리 잠금 안에서 형제 검증 방법을 고른다. 형제 계정의 방법은 그 계정의 지금 learned가 지금
// 대상 판·그 계정 지금 자격 판에 묶여 있고 그 방법의 verified가 유효할 때만 후보다(이행점검 verifiedFollowupLoginMethod와 같은
// 조건). 후보 방법의 해시가 둘 이상 다르면 어느 것이 이 계정의 로그인인지 프로그램이 정할 근거가 없어 고르지 않는다.
func (r *productTargetRegistry) siblingVerifiedLocked(targetID, label string, revision uint64, credentialSHA256 string) (learnedlogin.Learned, string, learnedlogin.Reason) {
	rec, ok := r.records[targetID]
	st := r.accounts[targetID][label]
	switch {
	case !ok || st == nil || !st.verificationOnly:
		return learnedlogin.Learned{}, "", learnedlogin.ReasonNone
	case rec.Target.Revision != revision:
		return learnedlogin.Learned{}, "", learnedlogin.ReasonTargetChanged
	case credentialSHA256 == "" || st.credentialSHA256 != credentialSHA256:
		return learnedlogin.Learned{}, "", learnedlogin.ReasonCredentialChanged
	}
	others := make([]string, 0, len(r.accounts[targetID]))
	for other := range r.accounts[targetID] {
		if other != label {
			others = append(others, other)
		}
	}
	sort.Strings(others)
	var chosen learnedlogin.Learned
	var from, digest string
	for _, other := range others {
		o := r.accounts[targetID][other]
		l := o.loginLearned
		if l == nil || l.targetRevision != revision || o.credentialSHA256 == "" || l.credentialSHA256 != o.credentialSHA256 ||
			loginMethodVerifiedFor(rec, o, l.methodSHA256, l.since) == nil {
			continue
		}
		m := l.method.Clone()
		if m.Validate() != "" || m.Digest() != l.methodSHA256 {
			continue
		}
		if digest != "" && digest != l.methodSHA256 {
			return learnedlogin.Learned{}, "", learnedlogin.ReasonSiblingAmbiguous
		}
		if digest == "" {
			digest, from = l.methodSHA256, other
			chosen = learnedlogin.Learned{Method: m, Source: learnedlogin.Source{RunRef: l.runRef, AttemptRef: l.attemptRef, At: l.at}}
		}
	}
	if digest == "" {
		return learnedlogin.Learned{}, "", learnedlogin.ReasonNone
	}
	return chosen, from, ""
}

// siblingFallback은 자기 방법을 못 쓴 사유 가운데 형제 방법으로 넘어가도 되는 것이다. 자기 방법이 없거나, 있던 방법이 대상
// 재승인·자격 변경으로 낡았을 때만이다. 기록 손상·출처 불일치처럼 믿을 수 없는 상태는 넘어가지 않는다(실패 사유를 숨기지 않음).
func siblingFallback(reason learnedlogin.Reason) bool {
	switch reason {
	case learnedlogin.ReasonNone, learnedlogin.ReasonTargetChanged, learnedlogin.ReasonCredentialChanged:
		return true
	}
	return false
}
