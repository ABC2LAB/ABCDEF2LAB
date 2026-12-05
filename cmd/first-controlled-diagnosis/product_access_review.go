package main

import (
	"strconv"

	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e3contract"
)

// 사용자 선택형 접근통제 후속 검토의 준비 조건(계약 docs/contracts/selected-access-review.md §2·§3). 정책 확인 API의 GET과 후속
// 실행이 같은 판단을 쓴다. 대기는 판정이 아니고, 대기 사유가 하나라도 있으면 후속 실행을 열지 않는다(송신 없음).
const (
	accessWaitPolicyNotOwnerOnly  = "policy_not_owner_only"
	accessWaitPolicyConflict      = "policy_conflict"
	accessWaitDeclarationMissing  = "declaration_missing"
	accessWaitDeclarationType     = "declaration_type_unmatched"
	accessWaitAccountsUnconfirmed = "accounts_unconfirmed"
	accessWaitWriteConsent        = "write_consent_missing"
	accessWaitTargetNotApproved   = "target_not_approved"
)

// accessPolicyFromDeclarationPrefix는 지금 E③ 선언의 그 종류 owner_only를 재사용한 정책 표시 ID의 머리다(운영자가 선언에서 이미
// 확인한 규칙). 뒤는 선언 digest 앞 32자리다. 정책 저널 판(ap-…)이 아니므로 그 답을 바꿀 때 supersedes로 쓰지 않는다.
const accessPolicyFromDeclarationPrefix = "decl-"

// accessReviewPlan은 준비가 끝난 후보의 후속 검토 입력이다.
type accessReviewPlan struct {
	record            productTargetRecord
	declaration       e3contract.Declaration
	declarationDigest string
	policyDigest      string
	candidate         e3contract.Candidate
}

// accessReviewReadiness는 객체 수준 후보의 후속 검토 대기 사유와(없으면) 실행 입력을 만든다. 정책은 정책 저널의 지금 판을 먼저
// 보고, 없으면 지금 선언의 맞는 종류가 owner_only인지로 재사용한다. 저널 답이 소유자 전용이 아니면(공유·공개) 선언과 충돌이다.
// 정책 상태가 정책 필요·모름이면 그 사유는 policy_unresolved(정책 질문)로 이미 보이므로 여기서는 나머지 조건만 더한다.
func (b *urlPreparationRuntime) accessReviewReadiness(job *diagnosisprep.Job, obs *candidateAccessObservationView, candidateID int64, journal *productAccessPolicy) ([]string, *accessReviewPlan) {
	var waiting []string
	if job == nil || job.Scope == nil || b.product == nil || b.product.targets == nil {
		return []string{accessWaitTargetNotApproved}, nil
	}
	rec, approved := b.product.targets.approvedRecord("ARTEX", job.Scope.TargetRef)
	if !approved {
		return []string{accessWaitTargetNotApproved}, nil
	}
	if !rec.ReversibleWrites || rec.WriteConsent == "" {
		// 표식 생성은 상태 변경이다: 쓰기 동의·리셋 가능 표시가 있는 소유·폐기 가능 환경에서만 돈다(계약 §4).
		waiting = append(waiting, accessWaitWriteConsent)
	}
	decl, active := b.product.targets.activeDeclaration(rec)
	var matched []e3contract.TypeDeclaration
	if !active {
		waiting = append(waiting, accessWaitDeclarationMissing)
	} else if obs != nil && obs.Method == "GET" && obs.Template != "" {
		for _, t := range decl.Types {
			if e3contract.PathPatternMatches(obs.Template, t.Read.PathTemplate) {
				matched = append(matched, t)
			}
		}
	}
	if active && (len(matched) != 1 || !matched[0].Confirmable()) {
		waiting = append(waiting, accessWaitDeclarationType)
	}
	switch {
	case journal != nil && journal.Choice == "unknown":
		// 정책 질문(policy_unresolved)이 이미 보인다.
	case journal != nil && journal.Structured.ExpectedAccess != "owner_only":
		if len(matched) == 1 && matched[0].Sharing == e3contract.SharingOwnerOnly {
			waiting = append(waiting, accessWaitPolicyConflict)
		} else {
			waiting = append(waiting, accessWaitPolicyNotOwnerOnly)
		}
	}
	if active {
		for _, label := range []string{decl.OwnerAccountLabel, decl.CrossAccountLabel} {
			role, _, reconfirm, ok := b.product.targets.accountRoleState(rec.Target.ID, label)
			// D2·D5: 같은 등급 확인은 선언 칸만으로 받지 않고, 지금 자격 판에 두 계정 모두 일반 회원으로 진술돼 있어야 한다.
			if label == "" || decl.OwnerAccountLabel == decl.CrossAccountLabel || !ok || reconfirm || role != "member" {
				waiting = append(waiting, accessWaitAccountsUnconfirmed)
				break
			}
		}
	}
	if len(waiting) != 0 || obs == nil || obs.Template == "" || journal != nil && journal.Choice == "unknown" {
		return waiting, nil
	}
	digest := accessDeclarationDigest(decl)
	if digest == "" {
		return []string{accessWaitDeclarationMissing}, nil
	}
	plan := &accessReviewPlan{record: rec, declaration: decl, declarationDigest: digest, policyDigest: digest,
		candidate: e3contract.Candidate{Ref: accessReviewCandidateRef(candidateID), Method: obs.Method, PathPattern: obs.Template}}
	if journal != nil {
		plan.policyDigest = journal.Digest
	}
	return nil, plan
}

// accessReviewCandidateRef는 확정 단계 후보 참조다(모델 후보 연결과 같은 모양, 판정 행 candidate_refs).
func accessReviewCandidateRef(candidateID int64) string {
	return "candidate-" + strconv.FormatInt(candidateID, 10)
}
