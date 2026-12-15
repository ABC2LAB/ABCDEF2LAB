package main

import (
	"net/url"
	"sort"
	"strconv"

	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/oracle"
	"github.com/Autumn-27/artex/report"
	"github.com/Autumn-27/artex/server"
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
	// accessWaitAnonymousOpenPolicy는 선언 재사용 정책으로 돈 후속 검토가 세션 없는 요청에도 열림(object_public_response)으로
	// 끝나, 선언만으로는 다시 고르지 않고 운영자에게 그 경로의 정책을 다시 묻는 상태다(결정안 unauthenticated-owner-data-decision
	// §3-4·§5). 운영자가 owner_only라고 답하면 다음 고르기는 운영자 정책으로 돌아 '인증 없이 열림' 확정을 볼 수 있고, public이라고
	// 답하면 정상 공개다.
	accessWaitAnonymousOpenPolicy = "anonymous_open_policy_needed"
	// 기능 수준(BFLA D1) 후속 검토만의 대기 사유다.
	// function_not_read_only: 운영자가 이 기능을 조회 전용이라고 진술하지 않았다(D1은 읽기 전용 비교만 허용).
	// policy_not_admin_only: 정책 답이 일반 회원에게 허용(정상 허용 접근)이라 수직 비교가 필요 없다.
	// admin_account_missing: 지금 자격 판에 관리자로 진술된 시험 계정이 없다.
	// function_path_unsupported: 관찰 요청이 GET이 아니거나 경로에 가변 조각·질의가 있어 정확한 기능 하나로 묶을 수 없다.
	accessWaitFunctionNotReadOnly = "function_not_read_only"
	accessWaitPolicyNotAdminOnly  = "policy_not_admin_only"
	accessWaitAdminMissing        = "admin_account_missing"
	accessWaitFunctionPath        = "function_path_unsupported"
	// function_data_path_unobserved: 정책 답의 관리자 전용 데이터 위치가 이 후보의 원본 응답 구조 근거에 없다(R4, 다른 후보에서 다시 쓴
	// 정책이거나 근거가 기록되지 않은 이전 행). 위치를 추측하거나 본문 전체로 바꾸지 않는다.
	accessWaitFunctionDataPath = "function_data_path_unobserved"
)

// functionQueryOf는 기능 관찰의 정준 쿼리 원문이다(R4). 원문을 기록했고, url.Values.Encode 정준 모양이며, 그 키 목록이 감사된 진단
// 관찰의 키 목록과 같을 때만 돌려준다. 그 밖은 빈 값(쿼리 없는 기능이거나 재현 불가)이다.
func functionQueryOf(obs *candidateAccessObservationView) string {
	if obs == nil || obs.query == "" || len(obs.queryKeys) == 0 {
		return ""
	}
	values, err := url.ParseQuery(obs.query)
	if err != nil || values.Encode() != obs.query || len(values) != len(obs.queryKeys) {
		return ""
	}
	seen := make(map[string]bool, len(obs.queryKeys))
	for _, key := range obs.queryKeys {
		if seen[key] || len(values[key]) != 1 {
			return ""
		}
		seen[key] = true
	}
	return obs.query
}

// accessPolicyFromDeclarationPrefix는 지금 E③ 선언의 그 종류 owner_only를 재사용한 정책 표시 ID의 머리다(운영자가 선언에서 이미
// 확인한 규칙). 뒤는 선언 digest 앞 32자리다. 정책 저널 판(ap-…)이 아니므로 그 답을 바꿀 때 supersedes로 쓰지 않는다.
const accessPolicyFromDeclarationPrefix = "decl-"

// accessReviewPlan은 준비가 끝난 후보의 후속 검토 입력이다. kind가 기능 수준이면 수직 비교 칸(function·계정·정책)을 쓴다.
type accessReviewPlan struct {
	kind              string
	record            productTargetRecord
	declaration       e3contract.Declaration
	declarationDigest string
	policyDigest      string
	candidate         e3contract.Candidate
	// 기능 수준(BFLA D1)만: 비교할 정확한 기능, 관리자·일반 사용자 계정 라벨(운영자 역할 진술), 판정 입력 정책.
	function     e3contract.FunctionSpec
	privileged   string
	unprivileged string
	vertical     e3contract.VerticalPolicy
	// object는 읽기 기반 수평 확정(R1)으로 비교할 기존 객체다. 비어 있지 않으면 표식 생성 없이 그 객체를 A·B·세션 없음으로 읽어
	// 비교하고(쓰기 동의·리셋 게이트 불필요), 비어 있으면 기존 표식 수평 확정이다.
	object e3contract.ObjectSpec
	// 객체 수준만: 비교 방향과 소유·교차 계정 라벨(결정안 §1). 읽기 비교는 원본 관찰로 방향을 고를 수 있고, 표식 확정은 늘 선언 방향이다.
	direction    e3contract.ReadDirection
	owner, cross string
	// applied는 실행 결속 행에 함께 남길 적용 분류·정책 요약이다(보고서 D4). 이 실행이 실제로 비교하는 종류와 그때 쓴 정책 판이다.
	applied server.AccessReviewApplied
}

// appliedOperatorPolicy는 정책 확인 저널 판에서 적용 요약을 만든다. 이 후보·회차가 아닌 곳에서 받은 답이면 재사용이다.
func appliedOperatorPolicy(class string, direct bool, job *diagnosisprep.Job, candidateID int64, journal *productAccessPolicy) server.AccessReviewApplied {
	return server.AccessReviewApplied{Class: class, DirectObjectReference: direct, PolicyChoice: journal.Choice,
		PolicyOrigin: report.AccessPolicyOriginOperator, PolicyReadOnly: journal.ReadOnly,
		PolicyReused:   journal.Source.TaskID != job.TaskID || journal.Source.CandidateID != candidateID,
		PolicyStatedBy: journal.StatedBy, PolicyStatedAt: journal.StatedAt}
}

// reviewReadiness는 후보 종류에 맞는 후속 검토 준비 조건이다.
func (b *urlPreparationRuntime) reviewReadiness(kind string, job *diagnosisprep.Job, obs *candidateAccessObservationView, candidateID int64, journal *productAccessPolicy) ([]string, *accessReviewPlan) {
	if kind == accessPolicyFunction {
		return b.functionReviewReadiness(job, obs, candidateID, journal)
	}
	return b.accessReviewReadiness(job, obs, candidateID, journal)
}

// functionReviewReadiness는 기능 수준 후보의 수직 비교(BFLA D1) 대기 사유와(없으면) 실행 입력을 만든다. 정책은 정책 확인 저널의
// 지금 판만 쓴다(선언에 기능 정책이 없다). 정책 답이 없거나 모름이면 그 사유는 policy_unresolved로 이미 보인다. 쓰기가 없으므로
// 쓰기 동의·리셋 가능 표시는 보지 않는다. 신원 확인 경로는 지금 유효 선언에서, 선언이 없으면 후보별 검토 명세(계약 §4-3)에서 온다.
func (b *urlPreparationRuntime) functionReviewReadiness(job *diagnosisprep.Job, obs *candidateAccessObservationView, candidateID int64, journal *productAccessPolicy) ([]string, *accessReviewPlan) {
	var waiting []string
	if job == nil || job.Scope == nil || b.product == nil || b.product.targets == nil {
		return []string{accessWaitTargetNotApproved}, nil
	}
	rec, approved := b.product.targets.approvedRecord("ARTEX", job.Scope.TargetRef)
	if !approved {
		return []string{accessWaitTargetNotApproved}, nil
	}
	decl, active := b.product.targets.activeDeclaration(rec)
	var spec effectiveReviewSpec
	if !active {
		// 선언 화면 제거(2026-12-15): 선언이 없으면 신원 확인 칸은 후보별 검토 명세다(계약 §4-3).
		spec, _ = b.currentReviewSpec(rec, job, obs, candidateID, accessPolicyFunction)
		if !spec.complete(accessPolicyFunction) {
			waiting = append(waiting, accessWaitReviewSpec)
		}
	}
	function := e3contract.FunctionSpec{Ref: accessReviewCandidateRef(candidateID), DataPath: "."}
	if obs != nil {
		function.Path = obs.Path
		// 쿼리가 있던 기능(R4)은 관찰한 정준 쿼리 원문 그대로 한 모양만 다시 읽는다. 감사된 진단 관찰의 키 목록과 원문의 키가 같아야 한다.
		function.Query = functionQueryOf(obs)
	}
	// 정확한 기능 하나만 비교한다(R4): GET이고, 관찰한 구체 경로(가변 조각이 있어도 그 값 그대로 — 틀로 일반화하지 않음)와 정준 쿼리
	// 원문 그대로다. 쿼리 키가 감사됐는데 원문을 기록하지 못했거나 정준 모양이 아니면 같은 요청이라고 증명할 수 없어 대기다.
	if obs == nil || obs.Method != "GET" || obs.Path == "" || (function.Query == "") != obs.queryAbsent ||
		function.Query == "" && (obs.query != "" || len(obs.queryKeys) != 0) || !function.Valid() {
		waiting = append(waiting, accessWaitFunctionPath)
	}
	// 관리자 전용 보호 데이터 위치(R4): 정책 답에 위치가 있으면 원본 관찰 응답 구조에 있는 위치여야 한다(정책을 다른 후보에서 다시 쓸 때도).
	if journal != nil && journal.DataPath != "" {
		function.DataPath = journal.DataPath
		if obs == nil || !containsString(obs.dataPaths, journal.DataPath) {
			waiting = append(waiting, accessWaitFunctionDataPath)
		}
	}
	switch {
	case journal == nil || journal.Choice == "unknown" || journal.Structured.MemberAccess == "unknown":
		// 정책 질문(policy_unresolved)이 이미 보인다.
	case journal.Structured.MemberAccess != "deny":
		waiting = append(waiting, accessWaitPolicyNotAdminOnly)
	case !journal.ReadOnly:
		waiting = append(waiting, accessWaitFunctionNotReadOnly)
	}
	admins, members := b.product.targets.verticalAccountLabels(rec.Target.ID)
	if len(admins) == 0 {
		waiting = append(waiting, accessWaitAdminMissing)
	}
	member := ""
	if active && containsString(members, decl.OwnerAccountLabel) {
		member = decl.OwnerAccountLabel
	} else if !active && obs != nil && containsString(members, obs.AccountLabel) {
		// 검토 명세 경로는 후보 관찰을 만든 계정이 일반 회원이면 그 계정을 일반 사용자 쪽으로 쓴다(그 계정이 실제로 부른 기능이다).
		member = obs.AccountLabel
	} else if len(members) > 0 {
		member = members[0]
	}
	if member == "" {
		waiting = append(waiting, accessWaitAccountsUnconfirmed)
	}
	if len(waiting) != 0 || journal == nil || journal.Structured.MemberAccess != "deny" || !journal.ReadOnly {
		return waiting, nil
	}
	if !active {
		synth, ok := reviewSpecDeclaration(rec, spec, accessPolicyFunction, "", candidateID, "", "")
		if !ok {
			return []string{accessWaitReviewSpec}, nil
		}
		decl = synth
	}
	digest := accessDeclarationDigest(decl)
	if digest == "" {
		return []string{accessWaitDeclarationMissing}, nil
	}
	exception := oracle.ResolutionUnknown
	if journal.Structured.Exception == "resolved_none" {
		exception = oracle.ResolvedNone
	}
	return nil, &accessReviewPlan{kind: accessPolicyFunction, record: rec, declaration: decl, declarationDigest: digest,
		// 기능 후보의 결속 경로는 관찰한 구체 정확 경로다(가변 조각을 틀로 일반화하지 않는다, R4).
		policyDigest: journal.Digest, candidate: e3contract.Candidate{Ref: function.Ref, Method: obs.Method, PathPattern: function.Path},
		function: function, privileged: admins[0], unprivileged: member,
		vertical: e3contract.VerticalPolicy{MemberAccess: oracle.AccessDeny, Exception: exception, ReadOnly: true, Registered: true},
		applied:  appliedOperatorPolicy(report.AccessClassBFLA, false, job, candidateID, journal)}
}

// verticalAccountLabels는 지금 자격 판에 관리자·일반 사용자로 진술되고(재확인 대기 아님) 자격이 있는 계정 라벨이다(이름순).
// 역할은 운영자 진술만 쓴다(D2). 자격을 바꾸면 진술이 재확인 대기가 되어 빠진다(D5).
func (r *productTargetRegistry) verticalAccountLabels(targetID string) (admins, members []string) {
	if r == nil {
		return nil, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.check() != nil {
		return nil, nil
	}
	for label, st := range r.accounts[targetID] {
		if st == nil || st.roleReconfirm || !r.credentialConfigured(targetID, st) {
			continue
		}
		switch st.role {
		case e3contract.AccountRoleAdmin:
			admins = append(admins, label)
		case e3contract.AccountRoleMember:
			members = append(members, label)
		}
	}
	sort.Strings(admins)
	sort.Strings(members)
	return admins, members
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
	decl, matched, active := b.objectDeclarationMatched(rec, obs)
	if !active {
		// 선언이 없거나 선언 종류가 후보와 맞지 않으면 후보별 검토 명세 경로다(계약 §4-3, 2026-12-15 선언 화면 제거).
		return b.specObjectReviewReadiness(job, rec, obs, candidateID, journal)
	}
	// 읽기 기반 수평 확정(R1, 계약 §4-1): 맞는 종류가 소유자 칸을 선언했고 관찰이 그 조회 틀의 정확한 객체 경로 GET이면, 표식을
	// 만들지 않고 그 기존 객체를 읽기만 해서 비교한다. 쓰기가 없으므로 쓰기 동의·리셋 가능 표시를 보지 않는다.
	object := readComparableObject(matched, obs, candidateID)
	if object.Ref == "" && (!rec.ReversibleWrites || rec.WriteConsent == "") {
		// 표식 생성은 상태 변경이다: 쓰기 동의·리셋 가능 표시가 있는 소유·폐기 가능 환경에서만 돈다(계약 §4).
		waiting = append(waiting, accessWaitWriteConsent)
	}
	if object.Ref == "" && (len(matched) != 1 || !matched[0].Confirmable()) {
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
	case journal == nil && obs != nil && obs.declarationPublic:
		// 선언의 소유자 전용 진술만으로 돈 검토가 세션 없는 요청에도 열렸다. 선언이 틀렸을 수 있어(공개 자원) 선언 재사용으로 다시
		// 고르지 않고 운영자 답을 기다린다(§5 첫째 방어).
		waiting = append(waiting, accessWaitAnonymousOpenPolicy)
	}
	for _, label := range []string{decl.OwnerAccountLabel, decl.CrossAccountLabel} {
		role, _, reconfirm, ok := b.product.targets.accountRoleState(rec.Target.ID, label)
		// D2·D5: 같은 등급 확인은 선언 칸만으로 받지 않고, 지금 자격 판에 두 계정 모두 일반 회원으로 진술돼 있어야 한다.
		if label == "" || decl.OwnerAccountLabel == decl.CrossAccountLabel || !ok || reconfirm || role != "member" {
			waiting = append(waiting, accessWaitAccountsUnconfirmed)
			break
		}
	}
	if len(waiting) != 0 || obs == nil || obs.Template == "" || journal != nil && journal.Choice == "unknown" {
		return waiting, nil
	}
	digest := accessDeclarationDigest(decl)
	if digest == "" {
		return []string{accessWaitDeclarationMissing}, nil
	}
	// 객체 수평 확정은 그 객체를 {id} 경로로 읽어 비교하므로 BOLA·세부 IDOR(직접 객체 참조)다. 정책 답이 없으면 선언의 소유자 전용
	// 진술을 그대로 쓴다(정책 확인 화면의 decl- 재사용과 같은 판).
	// 읽기 기반 비교(R1)의 후보 경로 틀은 맞은 선언 조회 틀이다(관찰 틀 추정이 낱말·인코딩 ID를 {id}로 바꾸지 못해도 같은 종류에
	// 묶인다). 표식 생성 비교는 지금처럼 관찰 틀이다.
	pattern := obs.Template
	direction, owner, cross := e3contract.ReadDirectionDeclaration, decl.OwnerAccountLabel, decl.CrossAccountLabel
	if object.Ref != "" {
		pattern = matched[0].Read.PathTemplate
		direction, owner, cross = readReviewRoles(decl, obs)
	}
	plan := &accessReviewPlan{kind: accessPolicyObject, record: rec, declaration: decl, declarationDigest: digest, policyDigest: digest,
		candidate: e3contract.Candidate{Ref: accessReviewCandidateRef(candidateID), Method: obs.Method, PathPattern: pattern},
		object:    object, direction: direction, owner: owner, cross: cross,
		applied: server.AccessReviewApplied{Class: report.AccessClassBOLA, DirectObjectReference: true, PolicyChoice: "owner_only",
			PolicyOrigin: report.AccessPolicyOriginDeclaration, PolicyReused: true, PolicyStatedBy: decl.DeclaredBy, PolicyStatedAt: decl.DeclaredAt}}
	if journal != nil {
		plan.policyDigest = journal.Digest
		plan.applied = appliedOperatorPolicy(report.AccessClassBOLA, true, job, candidateID, journal)
	}
	plan.applied.ReadDirection, plan.applied.OwnerAccountLabel, plan.applied.CrossAccountLabel = string(direction), owner, cross
	return nil, plan
}

// objectDeclarationMatched는 객체 수준 후보가 선언 경로(이전 호환)인지다: 지금 유효 선언이 있고 그 종류 하나 이상이 관찰과 맞는다.
// 아니면(선언 없음·맞는 종류 없음) 후보별 검토 명세 경로다(계약 §4-3).
func (b *urlPreparationRuntime) objectDeclarationMatched(rec productTargetRecord, obs *candidateAccessObservationView) (e3contract.Declaration, []e3contract.TypeDeclaration, bool) {
	decl, active := b.product.targets.activeDeclaration(rec)
	if !active {
		return e3contract.Declaration{}, nil, false
	}
	if obs == nil || obs.Method != "GET" || obs.Template == "" {
		// 조회 관찰이 아니면 어느 경로로도 읽기 비교가 열리지 않는다. 선언이 있으면 지금처럼 선언 경로의 종류 불일치로 남긴다.
		return decl, nil, true
	}
	matched := declaredReadTypes(decl.Types, obs)
	return decl, matched, len(matched) != 0
}

// specObjectReviewReadiness는 선언 없이 후보별 검토 명세(계약 §4-3)로 도는 객체 수준 읽기 비교(R1)의 대기 사유와 실행 입력이다.
// 정책은 정책 저널의 운영자 답만 쓴다(선언 재사용 없음). 명세로 한 종류짜리 선언을 합성하고, 그 뒤 동결·E② 목적 규칙·E③ 실행·
// 감독자 대조는 선언 경로와 같다. 표식(쓰기) 확정은 이 경로로 열지 않는다.
func (b *urlPreparationRuntime) specObjectReviewReadiness(job *diagnosisprep.Job, rec productTargetRecord, obs *candidateAccessObservationView, candidateID int64, journal *productAccessPolicy) ([]string, *accessReviewPlan) {
	var waiting []string
	if journal != nil && journal.Choice != "unknown" && journal.Structured.ExpectedAccess != "owner_only" {
		waiting = append(waiting, accessWaitPolicyNotOwnerOnly)
	}
	if obs == nil || obs.Method != "GET" || obs.Template == "" {
		return append(waiting, accessWaitReviewSpec), nil
	}
	spec, _ := b.currentReviewSpec(rec, job, obs, candidateID, accessPolicyObject)
	if !spec.complete(accessPolicyObject) {
		waiting = append(waiting, accessWaitReviewSpec)
	}
	_, members := b.product.targets.verticalAccountLabels(rec.Target.ID)
	roles := reviewSpecRolesFor(obs, spec.ownerAccount, members)
	if !roles.ok {
		waiting = append(waiting, accessWaitAccountsUnconfirmed)
	}
	if len(waiting) != 0 || journal == nil || journal.Choice == "unknown" {
		return waiting, nil
	}
	decl, ok := reviewSpecDeclaration(rec, spec, accessPolicyObject, obs.Path, candidateID, roles.declOwner, roles.declCross)
	if !ok {
		return []string{accessWaitReviewSpec}, nil
	}
	// 명세 조회 틀로 관찰한 그 객체를 고른다(쓰기 없음). 틀이 관찰과 맞지 않으면 명세를 다시 묻는다.
	object := readComparableObject(decl.Types, obs, candidateID)
	digest := accessDeclarationDigest(decl)
	if object.Ref == "" || digest == "" {
		return []string{accessWaitReviewSpec}, nil
	}
	plan := &accessReviewPlan{kind: accessPolicyObject, record: rec, declaration: decl, declarationDigest: digest, policyDigest: journal.Digest,
		candidate: e3contract.Candidate{Ref: accessReviewCandidateRef(candidateID), Method: obs.Method, PathPattern: decl.Types[0].Read.PathTemplate},
		object:    object, direction: roles.direction, owner: roles.owner, cross: roles.cross,
		applied: appliedOperatorPolicy(report.AccessClassBOLA, true, job, candidateID, journal)}
	plan.applied.ReadDirection, plan.applied.OwnerAccountLabel, plan.applied.CrossAccountLabel = string(roles.direction), roles.owner, roles.cross
	return nil, plan
}

// reviewSpecRoles는 검토 명세 경로의 선언 짝(A·B)과 실행 역할이다.
type reviewSpecRoles struct {
	declOwner, declCross string
	direction            e3contract.ReadDirection
	owner, cross         string
	ok                   bool
}

// reviewSpecRolesFor는 검토 명세 경로의 계정 짝을 고른다. 짝은 지금 자격 판 일반 회원 진술 계정(이름순)에서만 고른다(D2·D5).
// 선언 짝의 A는 후보 관찰을 만든 계정(회원일 때), B는 다른 회원이다 — 객체 주인이 알려진 회원(모델 제안 대조에서 소유자 값이 그
// 계정 저장 신원과 같았음, 아니면 원본 관찰의 값 주인 기록 하나)이면 그 계정을 B로 두고 관찰 방향(소유 = 그 계정, 교차 = 요청
// 계정)으로 돈다. 주인을 모르면 선언 방향(A가 소유)이다. 주인 판단은 역할 고르기에만 쓰고, 소유 근거는 실행 때 E③가 확인한다.
func reviewSpecRolesFor(obs *candidateAccessObservationView, ownerAccount string, members []string) reviewSpecRoles {
	member := func(label string) bool { return label != "" && containsString(members, label) }
	other := func(not string) string {
		for _, m := range members {
			if m != not {
				return m
			}
		}
		return ""
	}
	requester, known := "", ""
	if obs != nil && member(obs.AccountLabel) {
		requester = obs.AccountLabel
	}
	switch {
	case member(ownerAccount):
		known = ownerAccount
	case obs != nil && len(obs.valueOwners) == 1 && member(obs.valueOwners[0]):
		known = obs.valueOwners[0]
	}
	var r reviewSpecRoles
	switch {
	case requester != "" && known != "" && known != requester:
		r = reviewSpecRoles{declOwner: requester, declCross: known, direction: e3contract.ReadDirectionObservation, owner: known, cross: requester}
	case requester != "":
		r = reviewSpecRoles{declOwner: requester, declCross: other(requester), direction: e3contract.ReadDirectionDeclaration}
	case known != "":
		r = reviewSpecRoles{declOwner: known, declCross: other(known), direction: e3contract.ReadDirectionDeclaration}
	case len(members) >= 2:
		r = reviewSpecRoles{declOwner: members[0], declCross: members[1], direction: e3contract.ReadDirectionDeclaration}
	}
	if r.direction == e3contract.ReadDirectionDeclaration {
		r.owner, r.cross = r.declOwner, r.declCross
	}
	r.ok = r.declOwner != "" && r.declCross != "" && r.declOwner != r.declCross
	return r
}

// readReviewRoles는 읽기 기반 비교(R1)의 소유·교차 계정을 정한다(결정안 §1). 원본 관찰의 값 주인 기록이 계정 하나이고, 그 계정과
// 요청 계정이 서로 다르며 둘이 선언의 두 계정이면 소유 = 값 주인, 교차 = 요청 계정(관찰 방향)이다. 하나라도 안 맞으면(기록 없음·
// 둘 이상·풀리지 않은 판·요청 계정과 같음·선언 밖 계정) 추측하지 않고 선언 방향 그대로다. 두 계정의 지금 역할 판(일반 회원·재확인
// 아님)은 준비 조건(accessWaitAccountsUnconfirmed)이 선언 두 라벨에 대해 이미 본다 — 관찰 방향은 같은 짝 안에서만 고르므로 그
// 확인이 두 역할에 그대로 적용된다. 값 주인 기록은 역할 선택에만 쓰고, 소유 근거는 실행 때 소유 쪽 응답의 소유자 칸 확인이다.
func readReviewRoles(decl e3contract.Declaration, obs *candidateAccessObservationView) (e3contract.ReadDirection, string, string) {
	owner, cross := decl.OwnerAccountLabel, decl.CrossAccountLabel
	if obs == nil || len(obs.valueOwners) != 1 {
		return e3contract.ReadDirectionDeclaration, owner, cross
	}
	valueOwner, requester := obs.valueOwners[0], obs.AccountLabel
	if valueOwner == "" || requester == "" || valueOwner == requester ||
		!(valueOwner == owner && requester == cross || valueOwner == cross && requester == owner) {
		return e3contract.ReadDirectionDeclaration, owner, cross
	}
	return e3contract.ReadDirectionObservation, valueOwner, requester
}

// declaredReadTypes는 관찰에 맞는 선언 종류다. 고정 조회 경로를 우선하고, 관찰 경로 틀(숫자·UUID·16진·긴 토큰 조각만 {id})로 맞춘다. 하나도 맞지 않으면
// 운영자가 선언한 조회 틀로 관찰한 구체 경로를 직접 맞춘다(R1). 정확한 고정 조회 경로는 그보다 먼저 고른다. 낱말·인코딩 ID(예: `bookTitle77`, `a%20book`)는 틀 추정이 {id}로
// 바꾸지 못하지만, 선언 틀의 {id} 자리에 정준 인코딩 조각 하나로 들어가면(`ObjectIDFromPath`) 그 종류의 객체 경로다. 이 대체 맞춤은
// 읽기 기반 비교가 가능한 경로 ID 종류만 본다(쿼리 ID 종류는 고정 경로라 틀 맞춤에서 이미 맞고, 쿼리가 있던 요청은
// readComparableObject가 경로 ID 객체로 묶지 않는다). 틀 맞춤이 하나라도 있으면 대체 맞춤을 하지 않는다(고정 경로 형제 우선).
func declaredReadTypes(types []e3contract.TypeDeclaration, obs *candidateAccessObservationView) []e3contract.TypeDeclaration {
	var matched []e3contract.TypeDeclaration
	// 숫자형 고정 경로도 관찰 틀 추정에서 {id}로 바뀐다. 실제 경로가 고정 조회 선언과 정확히 같으면
	// 일반 객체 틀보다 그 선언을 먼저 본다(쿼리 ID 조회의 고정 경로 형제). 고정 경로가 있는데 쿼리 ID가
	// 유효하지 않으면 종류를 고르지 않는다. 고정 조회를 일반 경로 ID 객체로 다시 해석하지 않는다.
	var fixed []e3contract.TypeDeclaration
	for _, t := range types {
		if t.Read.IDQuery != "" && t.Read.PathTemplate == obs.Path {
			fixed = append(fixed, t)
		}
	}
	if len(fixed) != 0 {
		for _, t := range fixed {
			if _, ok := e3contract.ObjectIDFromQuery(t.Read.IDQuery, obs.query); ok && len(obs.queryKeys) == 1 && obs.queryKeys[0] == t.Read.IDQuery {
				matched = append(matched, t)
			}
		}
		return matched
	}
	for _, t := range types {
		if t.Read.IDQuery == "" && e3contract.PathPatternMatches(obs.Template, t.Read.PathTemplate) {
			matched = append(matched, t)
		}
	}
	if len(matched) != 0 {
		return matched
	}
	// 관찰에 쿼리가 있으면 경로 ID 한 개의 읽기와 같은 요청이라고 증명할 수 없다.
	// 대체 종류 맞춤이 표식 쓰기 계획까지 넓히지 않도록 여기서 멈춘다.
	if !obs.queryAbsent || obs.query != "" || len(obs.queryKeys) != 0 {
		return nil
	}
	for _, t := range types {
		if t.Read.IDQuery != "" || !t.ReadComparable() {
			continue
		}
		if _, _, ok := e3contract.ObjectIDFromPath(t.Read.PathTemplate, obs.Path); ok {
			matched = append(matched, t)
		}
	}
	return matched
}

// readComparableObject는 맞는 선언 종류가 하나이고 읽기 기반 비교(R1)가 가능하면 관찰한 그 객체를 돌려준다. 관찰이 조회 틀과 다른
// 모양이거나, 경로 ID가 정준 인코딩이 아니거나, 쿼리 ID인데 쿼리 원문을 기록하지 못했거나(이전 회차 포함) 정확히 그 키 하나가 아니면
// 빈 값이다 — 같은 객체를 증명할 수 없으므로 추측하지 않고 표식 경로 조건으로 돌아간다(쓰기 동의가 없으면 대기로 남는다).
func readComparableObject(matched []e3contract.TypeDeclaration, obs *candidateAccessObservationView, candidateID int64) e3contract.ObjectSpec {
	if len(matched) != 1 || !matched[0].ReadComparable() || obs == nil || obs.Method != "GET" {
		return e3contract.ObjectSpec{}
	}
	t := matched[0]
	object := e3contract.ObjectSpec{Ref: accessReviewCandidateRef(candidateID), ResourceType: t.Type, IDQuery: t.Read.IDQuery,
		OwnerPath: t.Read.OwnerPath, OwnerOnlyFields: append([]string(nil), t.OwnerOnlyFields...), DataPath: t.Read.DataPath,
		StatusPath: t.Read.StatusPath, NormalValue: t.Read.NormalValue, ItemPath: t.Read.ItemPath, ItemIDField: t.Read.ItemIDField}
	if t.Read.IDQuery != "" {
		// 쿼리 키는 감사된 진단 관찰의 키 목록(정확히 그 키 하나)과, 값은 시도 기록의 쿼리 원문과 맞아야 한다.
		id, ok := e3contract.ObjectIDFromQuery(t.Read.IDQuery, obs.query)
		if !ok || obs.Path != t.Read.PathTemplate || len(obs.queryKeys) != 1 || obs.queryKeys[0] != t.Read.IDQuery {
			return e3contract.ObjectSpec{}
		}
		object.Path, object.RawPath, object.ObjectID = obs.Path, obs.Path, id
	} else {
		if !obs.queryAbsent || obs.query != "" || len(obs.queryKeys) != 0 {
			// 경로 ID 객체인데 원래 요청에 쿼리가 있었다. 쿼리 없이 다시 읽으면 같은 요청이라고 증명할 수 없다.
			return e3contract.ObjectSpec{}
		}
		id, path, ok := e3contract.ObjectIDFromPath(t.Read.PathTemplate, obs.Path)
		if !ok {
			return e3contract.ObjectSpec{}
		}
		object.Path, object.RawPath, object.ObjectID = path, obs.Path, id
	}
	if !object.MatchesType(t) {
		return e3contract.ObjectSpec{}
	}
	return object
}

// accessReviewCandidateRef는 확정 단계 후보 참조다(모델 후보 연결과 같은 모양, 판정 행 candidate_refs).
func accessReviewCandidateRef(candidateID int64) string {
	return "candidate-" + strconv.FormatInt(candidateID, 10)
}
