package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e3contract"
)

// 후보별 검토 명세(계약 docs/contracts/selected-access-review.md §4-3, 2026-12-15). 선언 화면을 없애면서 고른 후보의 읽기 비교
// (R1·D1)에 필요한 기술 칸을 후보마다 정한다. 정책(소유자 전용·관리자 전용인지)은 정책 저널(access-policies) 몫이고, 이 명세는
// "무엇을 비교하나"만 정한다. 명세는 송신 승인도 판정도 아니다: 한 종류짜리 선언으로 합성돼 기존 동결·E② 목적 규칙·E③ 실행을
// 그대로 지나고, 판정은 후속 실행의 E② 봉인 관찰로만 난다.
//
// 저널 줄은 두 종류다. proposal은 모델 제안과 프로그램 대조 결과(후보·근거 digest당 하나), answer는 운영자 답(다시 답하면 새 판)이다.
// 원래 회차 저장 응답 값은 싣지 않는다(칸 경로·대조 결과 코드만).
const (
	accessReviewSpecVersion = "access-review-spec/v1"
	// accessReviewSpecMaxPerTarget은 대상 하나의 명세 줄 상한이다(정책 저널과 같은 크기).
	accessReviewSpecMaxPerTarget = accessPolicyMaxPerTarget

	reviewSpecEntryProposal = "proposal"
	reviewSpecEntryAnswer   = "answer"

	// 명세 칸 출처(조회 응답 origin).
	reviewSpecOriginModel    = "model_checked"
	reviewSpecOriginOperator = "operator"
	reviewSpecOriginReused   = "operator_reused"

	// 명세 상태(조회 응답 review_spec.status).
	reviewSpecStatusDeclaration = "declaration"
	reviewSpecStatusProposing   = "proposing"
	reviewSpecStatusNeedsAnswer = "needs_answer"
	reviewSpecStatusReady       = "ready"

	// 모델 제안 줄의 상태. checked는 출력을 받아 대조까지 마쳤다는 뜻(칸마다 받았는지는 따로), output_invalid는 출력이 계약
	// 모양이 아니라 버렸다는 뜻이다. 모델을 부르지 못한 경우는 저널에 남기지 않는다(다음 예약 때 다시 부른다).
	reviewProposalChecked       = "checked"
	reviewProposalOutputInvalid = "model_output_invalid"

	// accessWaitReviewSpec은 검토 명세가 다 차지 않아 후속 검토를 열지 않은 대기 사유다(선언 없는 대상의 기본 경로).
	accessWaitReviewSpec = "review_spec_needed"

	// 합성 선언의 고정 값이다. 종류 이름은 후보 번호로 만든다(선언 종류 이름 모양 ^[a-z][a-z0-9_]{0,63}$).
	reviewSpecDeclaredBy   = "access-review-spec"
	reviewSpecFunctionType = "function_review"

	// 운영자 질문 상한(모델이 쓰는 화면 표시 글, 한국어 강제).
	reviewSpecMaxQuestions     = 3
	reviewSpecMaxQuestionRunes = 300
)

// 대조 결과 코드(닫힌 목록, 값 없음). 계약 §4-3.
const (
	reviewRejectIdentityUnobserved  = "identity_path_unobserved"
	reviewRejectIdentitySubject     = "identity_subject_missing"
	reviewRejectIdentityNotDistinct = "identity_subject_not_distinct"
	reviewRejectObjectTemplate      = "object_template_unmatched"
	reviewRejectObjectFields        = "object_fields_missing"
	reviewRejectOwnerValue          = "owner_value_unmatched"
	reviewRejectResponse            = "response_unavailable"
	reviewRejectModelUnavailable    = "model_unavailable"
	reviewRejectModelOutput         = "model_output_invalid"
)

var reviewRejectCodes = map[string]bool{reviewRejectIdentityUnobserved: true, reviewRejectIdentitySubject: true,
	reviewRejectIdentityNotDistinct: true, reviewRejectObjectTemplate: true, reviewRejectObjectFields: true, reviewRejectOwnerValue: true,
	reviewRejectResponse: true, reviewRejectModelUnavailable: true, reviewRejectModelOutput: true}

var (
	accessReviewSpecID = regexp.MustCompile(`^rs-[0-9a-f]{32}$`)
	// reviewFieldPathPattern은 선언 칸 경로와 같은 모양이다(e3contract fieldPathPattern).
	reviewFieldPathPattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
)

// reviewSpecIdentity는 신원 확인 GET과 그 응답의 계정 식별 칸이다(선언 identity와 같은 뜻).
type reviewSpecIdentity struct {
	Path          string `json:"path"`
	SubjectIDPath string `json:"subject_id_path"`
}

// reviewSpecObject는 객체 수준 읽기 비교 칸이다(선언 read.path_template·read.id_query·read.owner_path·owner_only_fields와 같은 뜻).
// 데이터 위치는 본문 전체(.)이고 배열 원소 선택·상태 칸은 이 판에 없다.
type reviewSpecObject struct {
	ReadPathTemplate string   `json:"read_path_template,omitempty"`
	IDQuery          string   `json:"id_query,omitempty"`
	OwnerPath        string   `json:"owner_path"`
	OwnerOnlyFields  []string `json:"owner_only_fields"`
}

// reviewSpecQuestion은 운영자에게 묻는 질문 하나다(모델이 쓴 한국어 글, 없으면 프로그램 고정 글).
type reviewSpecQuestion struct {
	Field string `json:"field"`
	Text  string `json:"text"`
}

// productAccessReviewSpec은 명세 저널 줄 하나다. Digest는 Digest 칸을 비운 정본 바이트의 SHA-256이다.
type productAccessReviewSpec struct {
	Version        string              `json:"version"`
	ID             string              `json:"id"`
	TargetID       string              `json:"target_id"`
	TargetRevision uint64              `json:"target_revision"`
	Kind           string              `json:"kind"`
	Entry          string              `json:"entry"`
	Source         accessPolicySource  `json:"source"`
	Identity       *reviewSpecIdentity `json:"identity,omitempty"`
	Object         *reviewSpecObject   `json:"object,omitempty"`
	// 아래는 proposal 줄만: 상태, 칸마다 대조를 통과했는지, 못 받은 까닭, 모델 질문, 소유자 칸 값과 저장 신원 값이 같았던 일반 회원 계정.
	State            string               `json:"state,omitempty"`
	IdentityAccepted bool                 `json:"identity_accepted,omitempty"`
	ObjectAccepted   bool                 `json:"object_accepted,omitempty"`
	Rejected         []string             `json:"rejected,omitempty"`
	Questions        []reviewSpecQuestion `json:"questions,omitempty"`
	OwnerAccount     string               `json:"owner_account,omitempty"`
	StatedBy         string               `json:"stated_by"`
	StatedAt         time.Time            `json:"stated_at"`
	Digest           string               `json:"digest"`
}

func (p productAccessReviewSpec) digest() (string, error) {
	p.Digest = ""
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// validReviewIdentity는 신원 칸 모양이다(선언 검사와 같은 경로·칸 규칙). 범위 대조는 합성 선언 검사(declarationScopeField)가 한다.
func validReviewIdentity(id *reviewSpecIdentity) bool {
	return id != nil && reviewPlainPath(id.Path) && reviewFieldPathPattern.MatchString(id.SubjectIDPath)
}

// validReviewObject는 객체 칸 모양이다. 조회 틀(경로 {id} 하나)과 쿼리 키 중 하나만, 소유자 전용 칸은 정렬·중복 없음·소유자 칸과
// 안 겹침이다(선언 검사와 같은 규칙).
func validReviewObject(o *reviewSpecObject) bool {
	if o == nil || (o.ReadPathTemplate == "") == (o.IDQuery == "") || !reviewFieldPathPattern.MatchString(o.OwnerPath) ||
		len(o.OwnerOnlyFields) == 0 || len(o.OwnerOnlyFields) > e3contract.MaxOwnerOnlyFields {
		return false
	}
	if o.ReadPathTemplate != "" && strings.Count(o.ReadPathTemplate, e3contract.IDPlaceholder) != 1 {
		return false
	}
	if o.IDQuery != "" && !e3contract.ValidQueryKey(o.IDQuery) {
		return false
	}
	for i, f := range o.OwnerOnlyFields {
		if !reviewFieldPathPattern.MatchString(f) || i > 0 && o.OwnerOnlyFields[i-1] >= f || reviewPathsOverlap(f, o.OwnerPath) {
			return false
		}
	}
	return true
}

// reviewPathsOverlap은 두 칸 경로가 같거나 한쪽이 다른 쪽의 상위 칸인지다(선언 검사 pathsOverlap과 같다).
func reviewPathsOverlap(a, b string) bool {
	return a == b || strings.HasPrefix(a, b+".") || strings.HasPrefix(b, a+".")
}

// reviewPlainPath는 질의·조각·중괄호·점 조각·공백 없는 절대 경로다(선언 plainPath와 같은 모양).
func reviewPlainPath(p string) bool {
	if !strings.HasPrefix(p, "/") || len(p) > 512 || strings.ContainsAny(p, "?# \t\r\n\\{}") {
		return false
	}
	for _, seg := range strings.Split(p[1:], "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

// validReviewQuestionText는 운영자 질문 글이다: 한국어(한글 포함), 한자 없음, 제어 문자 없음, 길이 상한(엔진 언어 규칙 — LLM이 쓰는
// 화면 표시 칸은 한국어 강제).
func validReviewQuestionText(s string) bool {
	if s == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > reviewSpecMaxQuestionRunes {
		return false
	}
	hangul := false
	for _, r := range s {
		switch {
		case unicode.Is(unicode.Hangul, r):
			hangul = true
		case unicode.Is(unicode.Han, r), unicode.IsControl(r):
			return false
		}
	}
	return hangul
}

func validReviewQuestions(qs []reviewSpecQuestion, kind string) bool {
	if len(qs) > reviewSpecMaxQuestions {
		return false
	}
	for _, q := range qs {
		if q.Field != "identity" && (q.Field != "object" || kind != accessPolicyObject) || !validReviewQuestionText(q.Text) {
			return false
		}
	}
	return true
}

// reviewSpecKey는 명세가 붙는 후보 하나다(대상 판·작업·후보·근거 digest).
type reviewSpecKey struct {
	revision       uint64
	taskID         string
	candidateID    int64
	evidenceDigest string
}

func (p productAccessReviewSpec) key() reviewSpecKey {
	return reviewSpecKey{revision: p.TargetRevision, taskID: p.Source.TaskID, candidateID: p.Source.CandidateID, evidenceDigest: p.Source.EvidenceDigest}
}

// accessReviewSpecState는 대상 하나의 명세 줄들이다(저널 순서).
type accessReviewSpecState struct {
	entries []productAccessReviewSpec
	byID    map[string]bool
}

func (r *productTargetRegistry) replayAccessReviewSpec(p productAccessReviewSpec) error {
	rec, ok := r.records[p.TargetID]
	if !ok || p.Version != accessReviewSpecVersion || !accessReviewSpecID.MatchString(p.ID) || p.StatedAt.IsZero() ||
		p.TargetRevision < 1 || p.TargetRevision > rec.Target.Revision || (p.Kind != accessPolicyObject && p.Kind != accessPolicyFunction) ||
		!accessPolicyTask.MatchString(p.Source.TaskID) || p.Source.CandidateID <= 0 || !urlDigestValid(p.Source.EvidenceDigest) ||
		!accessPolicyCall.MatchString(p.Source.CallRef) || p.Kind == accessPolicyFunction && p.Object != nil ||
		p.Identity != nil && !validReviewIdentity(p.Identity) || p.Object != nil && !validReviewObject(p.Object) ||
		!validReviewQuestions(p.Questions, p.Kind) {
		return errPreparation
	}
	for _, code := range p.Rejected {
		if !reviewRejectCodes[code] {
			return errPreparation
		}
	}
	switch p.Entry {
	case reviewSpecEntryProposal:
		if p.StatedBy != reviewSpecDeclaredBy || p.State != reviewProposalChecked && p.State != reviewProposalOutputInvalid ||
			p.IdentityAccepted && p.Identity == nil || p.ObjectAccepted && (p.Object == nil || !p.IdentityAccepted) ||
			p.OwnerAccount != "" && (!p.ObjectAccepted || !managementReference.MatchString(p.OwnerAccount)) {
			return errPreparation
		}
	case reviewSpecEntryAnswer:
		if p.StatedBy != rec.Principal || p.Identity == nil && p.Object == nil || p.State != "" || p.IdentityAccepted || p.ObjectAccepted ||
			len(p.Rejected) != 0 || len(p.Questions) != 0 || p.OwnerAccount != "" {
			return errPreparation
		}
	default:
		return errPreparation
	}
	if d, err := p.digest(); err != nil || d != p.Digest {
		return errPreparation
	}
	st := r.accessReviewSpecs[p.TargetID]
	if st == nil {
		st = &accessReviewSpecState{byID: map[string]bool{}}
		r.accessReviewSpecs[p.TargetID] = st
	}
	if st.byID[p.ID] || len(st.entries) >= accessReviewSpecMaxPerTarget {
		return errPreparation
	}
	// 모델 제안은 후보·근거 digest당 하나다(다시 부르지 않는다). 운영자 답은 새 판으로 쌓인다.
	if p.Entry == reviewSpecEntryProposal {
		for _, e := range st.entries {
			if e.Entry == reviewSpecEntryProposal && e.key() == p.key() {
				return errPreparation
			}
		}
	}
	st.byID[p.ID] = true
	st.entries = append(st.entries, p)
	return nil
}

// effectiveReviewSpec은 후보 하나의 현재 명세다(칸마다 고른 출처). used는 고른 저널 줄이다(합성 선언의 진술 시각).
type effectiveReviewSpec struct {
	identity       *reviewSpecIdentity
	identityOrigin string
	object         *reviewSpecObject
	objectOrigin   string
	ownerAccount   string
	proposal       *productAccessReviewSpec
	answer         *productAccessReviewSpec
	// identityAnswer·objectAnswer는 이 후보에서 그 칸을 마지막으로 답한 운영자 줄이다(부분 답은 칸마다 따로 남는다).
	identityAnswer *productAccessReviewSpec
	objectAnswer   *productAccessReviewSpec
	used           []productAccessReviewSpec
}

// unchangedAnswer는 운영자 답이 이 후보에서 그 칸에 이미 답한 값과 같은지다. 부분 답(신원만·객체만)을 칸마다 대조한다. 같은 답을
// 다시 보내도 새 줄을 남기지 않아야 진술 시각·합성 선언 digest가 바뀌지 않고, 실행 중인 계획이 멈추지 않는다.
func (e effectiveReviewSpec) unchangedAnswer(p productAccessReviewSpec) bool {
	if p.Identity == nil && p.Object == nil {
		return false
	}
	if p.Identity != nil && (e.identityAnswer == nil || !sameReviewIdentity(e.identityAnswer.Identity, p.Identity)) {
		return false
	}
	return p.Object == nil || e.objectAnswer != nil && sameReviewObject(e.objectAnswer.Object, p.Object)
}

// complete는 그 종류의 비교에 필요한 칸이 다 찼는지다.
func (e effectiveReviewSpec) complete(kind string) bool {
	return e.identity != nil && (kind == accessPolicyFunction || e.object != nil)
}

// reviewSpecFor는 지금 대상 판에서 후보 하나의 현재 명세를 고른다: 이 후보 운영자 답 → 받은 모델 제안 → (신원만) 같은 대상 판의
// 최근 운영자 신원 답. 대상이 승인 상태가 아니거나 만료됐으면 빈 명세다.
func (r *productTargetRegistry) reviewSpecFor(principal, targetID string, key reviewSpecKey, kind string) effectiveReviewSpec {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, _, err := r.accountTarget(principal, targetID)
	if err != nil || rec.Target.State != "approved" || !r.now().Before(rec.Target.ExpiresAt) || key.revision != rec.Target.Revision {
		return effectiveReviewSpec{}
	}
	return r.accessReviewSpecs[targetID].effective(key, kind)
}

func (st *accessReviewSpecState) effective(key reviewSpecKey, kind string) effectiveReviewSpec {
	var out effectiveReviewSpec
	if st == nil {
		return out
	}
	var identityAnswer, objectAnswer, reused *productAccessReviewSpec
	for i := range st.entries {
		e := &st.entries[i]
		if e.TargetRevision != key.revision || e.Kind != kind && e.Entry == reviewSpecEntryProposal {
			continue
		}
		mine := e.key() == key
		switch {
		case mine && e.Entry == reviewSpecEntryProposal:
			out.proposal = e
		case mine && e.Entry == reviewSpecEntryAnswer && e.Kind == kind:
			out.answer = e
			if e.Identity != nil {
				identityAnswer = e
			}
			if e.Object != nil {
				objectAnswer = e
			}
		case !mine && e.Entry == reviewSpecEntryAnswer && e.Identity != nil:
			// 신원은 대상 단위 사실이라 같은 대상 판의 다른 후보 답을 다시 쓴다(종류와 관계없이 같은 신원 확인 요청).
			reused = e
		}
	}
	out.identityAnswer, out.objectAnswer = identityAnswer, objectAnswer
	switch {
	case identityAnswer != nil:
		out.identity, out.identityOrigin = identityAnswer.Identity, reviewSpecOriginOperator
		out.used = append(out.used, *identityAnswer)
	case out.proposal != nil && out.proposal.IdentityAccepted:
		out.identity, out.identityOrigin = out.proposal.Identity, reviewSpecOriginModel
		out.used = append(out.used, *out.proposal)
	case reused != nil:
		out.identity, out.identityOrigin = reused.Identity, reviewSpecOriginReused
		out.used = append(out.used, *reused)
	}
	if kind == accessPolicyObject {
		switch {
		case objectAnswer != nil:
			out.object, out.objectOrigin = objectAnswer.Object, reviewSpecOriginOperator
			out.used = append(out.used, *objectAnswer)
		case out.proposal != nil && out.proposal.ObjectAccepted && out.identityOrigin == reviewSpecOriginModel:
			// 모델 객체 칸은 같은 제안의 신원으로 소유자 값을 대조했을 때만 받은 것이다. 신원을 운영자 답으로 바꿨으면 그 대조가
			// 이어지지 않으므로 객체 칸도 다시 묻는다.
			out.object, out.objectOrigin, out.ownerAccount = out.proposal.Object, reviewSpecOriginModel, out.proposal.OwnerAccount
		}
	}
	return out
}

// reviewSpecProposed는 후보·근거 digest에 모델 제안 줄이 이미 있는지다(다시 부르지 않는다).
func (r *productTargetRegistry) reviewSpecProposed(principal, targetID string, key reviewSpecKey) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, _, err := r.accountTarget(principal, targetID); err != nil {
		return true
	}
	st := r.accessReviewSpecs[targetID]
	if st == nil {
		return false
	}
	for _, e := range st.entries {
		if e.Entry == reviewSpecEntryProposal && e.key() == key {
			return true
		}
	}
	return false
}

var errAccessReviewSpecInvalid = errors.New("invalid_access_review_spec")

// putAccessReviewSpec은 명세 줄 하나를 지금 대상 판에 남긴다. 승인된·만료 전 대상에만 남긴다. 같은 후보의 운영자 답이 칸마다
// 지금 답과 같으면 새 줄 없이 지금 답 줄을 돌려준다(멱등).
func (r *productTargetRegistry) putAccessReviewSpec(principal, targetID string, p productAccessReviewSpec) (productAccessReviewSpec, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, _, err := r.accountTarget(principal, targetID)
	if err != nil {
		return productAccessReviewSpec{}, err
	}
	now := r.now().UTC().Truncate(time.Microsecond)
	if rec.Target.State != "approved" || !now.Before(rec.Target.ExpiresAt) {
		return productAccessReviewSpec{}, errors.New("target_not_approved")
	}
	p.Version, p.ID, p.TargetID, p.TargetRevision, p.StatedAt = accessReviewSpecVersion, "rs-"+productRandom(16), targetID, rec.Target.Revision, now
	if p.Entry == reviewSpecEntryAnswer {
		p.StatedBy = principal
		if eff := r.accessReviewSpecs[targetID].effective(p.key(), p.Kind); eff.answer != nil && eff.unchangedAnswer(p) {
			return *eff.answer, nil
		}
	} else {
		p.StatedBy = reviewSpecDeclaredBy
	}
	if p.Digest, err = p.digest(); err != nil {
		return productAccessReviewSpec{}, errPreparation
	}
	raw, err := json.Marshal(p)
	if err != nil || r.check() != nil {
		return productAccessReviewSpec{}, errPreparation
	}
	// 저널에 쓰기 전에 replay와 같은 검사를 사본으로 해 본다(모양이 틀린 줄이 저널에 남아 설치가 열리지 않는 일을 막는다).
	if err := r.replayAccessReviewSpecDry(p); err != nil {
		return productAccessReviewSpec{}, errAccessReviewSpecInvalid
	}
	if err := r.accessReviewSpecJournal.Append(raw); err != nil {
		return productAccessReviewSpec{}, errPreparation
	}
	if err := r.replayAccessReviewSpec(p); err != nil {
		return productAccessReviewSpec{}, errPreparation
	}
	return p, nil
}

// replayAccessReviewSpecDry는 replay 검사를 상태를 바꾸지 않고 해 본다.
func (r *productTargetRegistry) replayAccessReviewSpecDry(p productAccessReviewSpec) error {
	saved := r.accessReviewSpecs[p.TargetID]
	probe := &accessReviewSpecState{byID: map[string]bool{}}
	if saved != nil {
		probe.entries = append([]productAccessReviewSpec(nil), saved.entries...)
		for id := range saved.byID {
			probe.byID[id] = true
		}
	}
	r.accessReviewSpecs[p.TargetID] = probe
	err := r.replayAccessReviewSpec(p)
	if saved == nil {
		delete(r.accessReviewSpecs, p.TargetID)
	} else {
		r.accessReviewSpecs[p.TargetID] = saved
	}
	return err
}

func sameReviewIdentity(a, b *reviewSpecIdentity) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}

func sameReviewObject(a, b *reviewSpecObject) bool {
	return a == nil && b == nil || a != nil && b != nil && a.ReadPathTemplate == b.ReadPathTemplate && a.IDQuery == b.IDQuery &&
		a.OwnerPath == b.OwnerPath && slices.Equal(a.OwnerOnlyFields, b.OwnerOnlyFields)
}

// reviewSpecDeclaration은 현재 명세로 한 종류짜리 선언을 합성한다(계약 §4-3). 객체 수준은 생성 요청 없는 owner_only 종류 하나와
// 소유(A)·교차(B) 계정(같은 등급 확인 참 — 부르는 쪽이 두 계정 모두 지금 자격 판 일반 회원인지 이미 봤다), 기능 수준은 요청 없는
// shared 종류 하나와 신원뿐이다. 진술자·시각은 고정 진술자와 고른 줄 가운데 가장 늦은 진술 시각이라 같은 명세에서 늘 같은 선언·
// digest가 나온다(감독자가 실행 중에도 다시 만들어 대조한다).
func reviewSpecDeclaration(rec productTargetRecord, spec effectiveReviewSpec, kind, objectPath string, candidateID int64, owner, cross string) (e3contract.Declaration, bool) {
	if !spec.complete(kind) || len(spec.used) == 0 {
		return e3contract.Declaration{}, false
	}
	at := spec.used[0].StatedAt
	for _, u := range spec.used[1:] {
		if u.StatedAt.After(at) {
			at = u.StatedAt
		}
	}
	d := e3contract.Declaration{Version: e3contract.DeclarationVersion, TargetRef: rec.Target.ID,
		TargetApprovalRevision: targetApprovalRevision(rec.Target.Revision), DeclaredBy: reviewSpecDeclaredBy, DeclaredAt: at,
		Identity: e3contract.IdentitySpec{Path: spec.identity.Path, SubjectIDPath: spec.identity.SubjectIDPath}}
	if kind == accessPolicyFunction {
		d.Types = []e3contract.TypeDeclaration{{Type: reviewSpecFunctionType, Sharing: e3contract.SharingShared, OwnerOnlyFields: []string{}}}
	} else {
		o := spec.object
		read := e3contract.ReadSpec{PathTemplate: o.ReadPathTemplate, DataPath: ".", OwnerPath: o.OwnerPath}
		if o.IDQuery != "" {
			// 쿼리 ID 객체는 관찰한 고정 경로 그대로다(선언 read.id_query 종류와 같은 모양).
			read.PathTemplate, read.IDQuery = objectPath, o.IDQuery
		}
		fields := append([]string{}, o.OwnerOnlyFields...)
		sort.Strings(fields)
		d.Types = []e3contract.TypeDeclaration{{Type: "candidate_" + strconv.FormatInt(candidateID, 10), Sharing: e3contract.SharingOwnerOnly,
			OwnerOnlyFields: fields, Read: read}}
		d.OwnerAccountLabel, d.CrossAccountLabel, d.AccountsSamePrivilege = owner, cross, true
	}
	if d.Validate() != nil || declarationScopeField(rec, d) != "" {
		return e3contract.Declaration{}, false
	}
	return d, true
}

// currentReviewSpec은 후보 하나의 지금 검토 명세와 그 키다(원본 관찰의 근거 digest·지금 대상 판). 관찰이 없으면 빈 명세다.
func (b *urlPreparationRuntime) currentReviewSpec(rec productTargetRecord, job *diagnosisprep.Job, obs *candidateAccessObservationView, candidateID int64, kind string) (effectiveReviewSpec, reviewSpecKey) {
	if obs == nil || obs.evidenceDigest == "" || job == nil || b.product == nil || b.product.targets == nil {
		return effectiveReviewSpec{}, reviewSpecKey{}
	}
	key := reviewSpecKey{revision: rec.Target.Revision, taskID: job.TaskID, candidateID: candidateID, evidenceDigest: obs.evidenceDigest}
	return b.product.targets.reviewSpecFor("ARTEX", rec.Target.ID, key, kind), key
}

// 정책 확인 조회 응답의 검토 명세 칸(계약 access-policy-confirmation §6). 값은 칸 경로뿐이고 대상 응답 값은 싣지 않는다.
type reviewSpecIdentityView struct {
	reviewSpecIdentity
	Origin string `json:"origin"`
}

type reviewSpecObjectView struct {
	reviewSpecObject
	Origin string `json:"origin"`
}

type reviewSpecProposalView struct {
	State            string              `json:"state"`
	Identity         *reviewSpecIdentity `json:"identity"`
	Object           *reviewSpecObject   `json:"object"`
	IdentityAccepted bool                `json:"identity_accepted"`
	ObjectAccepted   bool                `json:"object_accepted"`
	Rejected         []string            `json:"rejected"`
}

// reviewSpecChoices는 운영자 입력 선택지다: 원래 회차 신원 후보 경로와 원본 응답의 칸 경로(값 없음).
type reviewSpecChoices struct {
	IdentityPaths []string `json:"identity_paths"`
	Fields        []string `json:"fields"`
}

type candidateReviewSpecView struct {
	Status    string                  `json:"status"`
	Identity  *reviewSpecIdentityView `json:"identity"`
	Object    *reviewSpecObjectView   `json:"object"`
	Proposal  *reviewSpecProposalView `json:"proposal"`
	Questions []reviewSpecQuestion    `json:"questions"`
	Choices   reviewSpecChoices       `json:"choices"`
}

const (
	// 모델 질문이 없을 때 운영자에게 보이는 고정 질문이다(화면 글, 한국어).
	reviewSpecIdentityQuestion = "로그인한 계정 자신의 정보를 돌려주는 GET 경로와, 그 응답에서 계정을 구별하는 칸(예: 아이디·이메일)을 알려 주세요."
	reviewSpecObjectQuestion   = "이 후보 응답에서 객체 주인을 나타내는 칸과 주인만 봐야 하는 칸, 객체 ID가 들어가는 조회 경로 틀({id})을 알려 주세요."
	// reviewSpecMaxFieldChoices는 화면에 내는 원본 응답 칸 경로 수 상한이다.
	reviewSpecMaxFieldChoices = 128
	// reviewSpecMaxIdentityChoices는 화면에 내는 신원 후보 경로 수 상한이다(웹 파서 상한과 같다).
	reviewSpecMaxIdentityChoices = 64
	// reviewSpecChoiceCacheSize는 선택지 메모리 캐시 크기다(끝난 원래 회차 기록이라 바뀌지 않는다, 넘치면 비운다).
	reviewSpecChoiceCacheSize = 64
)

// reviewSpecViewFor는 후보의 검토 명세 상태다. declared면 선언 경로(이전 호환)라 명세를 묻지 않는다.
func (b *urlPreparationRuntime) reviewSpecViewFor(job *diagnosisprep.Job, obs *candidateAccessObservationView, candidateID int64, kind string, declared bool) *candidateReviewSpecView {
	view := &candidateReviewSpecView{Questions: []reviewSpecQuestion{}, Choices: reviewSpecChoices{IdentityPaths: []string{}, Fields: []string{}}}
	if declared {
		view.Status = reviewSpecStatusDeclaration
		return view
	}
	rec, ok := b.product.targets.approvedRecord("ARTEX", job.Scope.TargetRef)
	if !ok || obs == nil {
		view.Status = reviewSpecStatusNeedsAnswer
		return view
	}
	spec, key := b.currentReviewSpec(rec, job, obs, candidateID, kind)
	if spec.identity != nil {
		view.Identity = &reviewSpecIdentityView{reviewSpecIdentity: *spec.identity, Origin: spec.identityOrigin}
	}
	if spec.object != nil {
		view.Object = &reviewSpecObjectView{reviewSpecObject: *spec.object, Origin: spec.objectOrigin}
	}
	if p := spec.proposal; p != nil {
		view.Proposal = &reviewSpecProposalView{State: p.State, Identity: p.Identity, Object: p.Object, IdentityAccepted: p.IdentityAccepted,
			ObjectAccepted: p.ObjectAccepted, Rejected: append([]string{}, p.Rejected...)}
	}
	proposing, failed := b.reviewSpecProposalState(key)
	if view.Proposal == nil && failed {
		view.Proposal = &reviewSpecProposalView{State: reviewRejectModelUnavailable, Rejected: []string{reviewRejectModelUnavailable}}
	}
	switch {
	case spec.complete(kind):
		view.Status = reviewSpecStatusReady
		return view
	case proposing:
		view.Status = reviewSpecStatusProposing
		return view
	}
	view.Status = reviewSpecStatusNeedsAnswer
	view.Questions = reviewSpecQuestionsFor(spec, kind)
	view.Choices = b.reviewSpecChoicesFor(job.ID, obs.attemptRef)
	return view
}

// reviewSpecQuestionsFor는 못 정한 칸의 운영자 질문이다. 못 정한 칸마다 질문이 적어도 하나 있어야 하고 전체는 상한 안이다. 뒤 칸
// 몫을 남겨 두고 모델 질문을 싣고, 그 칸 모델 질문이 없으면 고정 질문을 싣는다(모델이 한 칸에 상한만큼 물었어도 다른 칸 질문이
// 밀려나지 않게).
func reviewSpecQuestionsFor(spec effectiveReviewSpec, kind string) []reviewSpecQuestion {
	type need struct{ field, fixed string }
	var needs []need
	if spec.identity == nil {
		needs = append(needs, need{"identity", reviewSpecIdentityQuestion})
	}
	if kind == accessPolicyObject && spec.object == nil {
		needs = append(needs, need{"object", reviewSpecObjectQuestion})
	}
	out := []reviewSpecQuestion{}
	for i, n := range needs {
		room := reviewSpecMaxQuestions - len(out) - (len(needs) - i - 1)
		asked := 0
		if spec.proposal != nil {
			for _, q := range spec.proposal.Questions {
				if q.Field == n.field && asked < room {
					out = append(out, q)
					asked++
				}
			}
		}
		if asked == 0 {
			out = append(out, reviewSpecQuestion{Field: n.field, Text: n.fixed})
		}
	}
	return out
}

// reviewSpecChoicesFor는 원래 회차 기록에서 선택지를 만든다(끝난 회차라 바뀌지 않아 메모리에 둔다).
func (b *urlPreparationRuntime) reviewSpecChoicesFor(jobID, attempt string) reviewSpecChoices {
	cacheKey := jobID + "/" + attempt
	b.reviewSpecMu.Lock()
	if c, ok := b.reviewSpecChoiceCache[cacheKey]; ok {
		b.reviewSpecMu.Unlock()
		return c
	}
	b.reviewSpecMu.Unlock()
	ctx := b.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	stored := readReviewStoredRun(ctx, b.config.RunsDir, jobID, attempt)
	paths := stored.identityPaths()
	if len(paths) > reviewSpecMaxIdentityChoices {
		// 응답을 받은 계정 수가 많은 경로부터다(identityPaths 순서). 넘친 경로도 운영자가 직접 적을 수 있다.
		paths = paths[:reviewSpecMaxIdentityChoices]
	}
	out := reviewSpecChoices{IdentityPaths: paths, Fields: []string{}}
	if stored.original != nil && stored.original.complete {
		out.Fields = append(out.Fields, reviewJSONFieldPaths(stored.original.root, reviewSpecMaxFieldChoices)...)
	}
	b.reviewSpecMu.Lock()
	defer b.reviewSpecMu.Unlock()
	if b.reviewSpecChoiceCache == nil || len(b.reviewSpecChoiceCache) >= reviewSpecChoiceCacheSize {
		b.reviewSpecChoiceCache = map[string]reviewSpecChoices{}
	}
	b.reviewSpecChoiceCache[cacheKey] = out
	return out
}

// reviewSpecAnswerInScope는 운영자 답의 신원 경로·조회 경로가 대상 승인 범위(GET) 안인지다.
func reviewSpecAnswerInScope(rec productTargetRecord, identity *reviewSpecIdentity, object *reviewSpecObject, objectPath string) bool {
	if !slices.Contains(rec.Target.Methods, "GET") {
		return false
	}
	if identity != nil && !targetPathWithin(rec, identity.Path) {
		return false
	}
	if object != nil {
		p := objectPath
		if object.ReadPathTemplate != "" {
			p = strings.Replace(object.ReadPathTemplate, e3contract.IDPlaceholder, "0", 1)
		}
		if !targetPathWithin(rec, p) {
			return false
		}
	}
	return true
}
