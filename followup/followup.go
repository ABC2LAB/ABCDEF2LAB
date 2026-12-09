// Package followup은 프로그램 이행점검(별도 후속 실행)의 원본 재현 입력(②)과 판정(④)이다(설계
// docs/implementation/programmatic-remediation-followup-design.md §21 결정, 사용자 결정 2026-12-01: 별도 후속 실행).
//
// v1은 E③로 확정된(CONFIRMED) 소유자 전용 종류의 조회만 다룬다. 다시 보내는 것은 원래 회차의 동결 선언 조회
// (read.path_template)와 그 회차 쓰기 기록의 객체 ID로 만든 GET 하나이고, 쓰기·표식 생성은 하지 않는다. 그래서 E③
// 리셋 게이트를 거치지 않는다. 대상이 리셋돼 원래 객체가 없으면 object_missing(확인 못 함)이다.
//
// 후속 검토가 기존 객체를 조회만 해서 확정한 후보(읽기 기반 수평 확정)는 만든 객체가 없다. 그 후보는 그 확정을 한 후속 검토
// 실행 기록(Source.ReadBased)에서 원래 객체와 계정 방향을 읽어 같은 조회를 다시 보내고, 표식 칸 대신 소유자 칸·소유자 전용 칸으로
// 비교한다(결정안 docs/remediation-followup-read-based-decision.md, 사용자 결정 2026-12-08). 표식 확정 쪽은 그대로다.
//
// 이 패키지는 송신하지 않는다. 후속 실행 틀(①)·계정 로그인(③)·결과 저장(⑤)이 이 입력·출력으로 붙는다. 응답 본문이나
// 표식 원문은 받지 않는다: 표식 칸 값 비교는 E②가 메모리에서 digest로 하고, 판정기는 그 사실만 본다.
package followup

import (
	"net/url"
	"slices"
	"strings"

	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/oracle"
)

// Version은 판정 규칙 판이다. 결과 이력에 같이 남긴다.
const Version = "remediation-followup-program/v1"

// 예산(§21-5, 이동찬 리뷰로 10건): 조치당 대상 요청 최대 10건(계정당 CSRF 준비 GET+로그인 POST, 신원 확인 2, A·B 조회 2,
// B 거부 뒤 신원 재확인 1, 인증 없이 열림 확정이면 세션 없는 조회 1), 실행당 조치 최대 8개. 로그인은 실행에 한 번이라 조치가
// 하나일 때 가장 빠듯하다(4+6=10, 여유 없음). 모자라면 E②가 보내지 않고 budget_exhausted(확인 못 함)다. 다시 보내기는 없다.
const (
	MaxRequestsPerItem = 10
	MaxItemsPerRun     = 8
)

// 결과(이행점검 계약의 items[].result와 같은 어휘).
const (
	Fixed        = "fixed"
	Reproduced   = "reproduced"
	Inconclusive = "inconclusive"
)

// 판정 사유. fixed·reproduced는 하나씩이고, 나머지는 확인 못 함(inconclusive)의 고정 사유다.
const (
	ReasonCrossReadDenied  = "cross_read_denied"
	ReasonCrossReadExposed = "cross_read_exposed"
	// 아래 둘은 인증 없이 열림 확정(oracle object_anonymous_owner_data_exposed)의 이행점검에서만 나오는 재현됨 사유다(결정안
	// unauthenticated-owner-data-decision §3-6). 세션 없는 조회가 여전히 소유자 전용 데이터를 받으면 앞의 것, 세션 없는 조회는
	// 막혔는데 교차 계정 조회가 받으면 뒤의 것이다. 뒤의 것은 인증 없는 접근만 막히고 객체 수준 권한 위반은 남은 것이라 고쳐짐이 아니다.
	ReasonAnonymousReadExposed                 = "anonymous_read_exposed"
	ReasonCrossReadExposedAfterAnonymousDenied = "cross_read_exposed_after_anonymous_denied"

	ReasonOriginalRequestUnavailable = "original_request_unavailable"
	ReasonOriginalNotReadOnly        = "original_not_read_only"
	ReasonClassNotSupported          = "class_not_supported"
	ReasonAccountChanged             = "account_changed"
	ReasonLoginMethodUnverified      = "login_method_unverified"
	ReasonAccountLoginFailed         = "account_login_failed"
	ReasonAccountIdentityUnverified  = "account_identity_unverified"
	ReasonObjectMissing              = "object_missing"
	ReasonOwnerReadFailed            = "owner_read_failed"
	ReasonCrossResponseAmbiguous     = "cross_response_ambiguous"
	ReasonProtectedDataUncomparable  = "protected_data_uncomparable"
	ReasonScopeChanged               = "scope_changed"
	ReasonBudgetExhausted            = "budget_exhausted"
	ReasonRequestNotSent             = "request_not_sent"
	ReasonResultUnknown              = "result_unknown"
	ReasonResponseTruncated          = "response_truncated"
	ReasonTargetError                = "target_error"
	ReasonAuditIncomplete            = "audit_incomplete"
	// ReasonAnonymousResponseAmbiguous는 세션 없는 조회가 막히지도(401·403·404) 소유자 전용 데이터를 그대로 주지도 않았을 때다
	// (공개용 요약·다른 값·리다이렉트 등). 막혔다고 볼 수 없으니 고쳐짐으로 가지 않는다.
	ReasonAnonymousResponseAmbiguous = "anonymous_response_ambiguous"
)

// ReasonObjectIDNotSupported는 원래 객체가 기록에 있는데 그 ID를 그대로 다시 보낼 수 없을 때다(이스케이프가 필요한 글자).
// 기록이 없어서 못 만드는 original_request_unavailable과 운영자가 가를 수 있게 따로 둔다. 계획 단계에서만 나온다.
const ReasonObjectIDNotSupported = "object_id_not_supported"

// InconclusiveReasons는 결과로 저장되는 확인 못 함 사유 전체다(화면 문구 표·저장 검사·DB 결과 표 CHECK가 같은 목록이다).
var InconclusiveReasons = []string{
	ReasonOriginalRequestUnavailable, ReasonOriginalNotReadOnly, ReasonClassNotSupported, ReasonAccountChanged,
	ReasonLoginMethodUnverified, ReasonAccountLoginFailed, ReasonAccountIdentityUnverified, ReasonObjectMissing,
	ReasonOwnerReadFailed, ReasonCrossResponseAmbiguous, ReasonProtectedDataUncomparable, ReasonScopeChanged,
	ReasonBudgetExhausted, ReasonRequestNotSent, ReasonResultUnknown, ReasonResponseTruncated, ReasonTargetError,
	ReasonAuditIncomplete, ReasonAnonymousResponseAmbiguous,
}

// ReproducedReasons는 재현됨 사유 전체다(저장 검사·DB 결과 표 CHECK·화면 문구 표가 같은 목록이다).
var ReproducedReasons = []string{ReasonCrossReadExposed, ReasonAnonymousReadExposed, ReasonCrossReadExposedAfterAnonymousDenied}

// PlanReasons는 계획(Prepare)을 거절할 때 운영자에게 돌려주는 사유 전체다. 결과 사유에 계획 단계에서만 나오는 사유를 더한
// 것이다. 계획이 거절되면 실행도 결과 저장도 없으므로 계획 전용 사유는 InconclusiveReasons(저장 검사)에 넣지 않는다.
var PlanReasons = append(append([]string(nil), InconclusiveReasons...), ReasonObjectIDNotSupported)

// Source는 원래 회차에서 읽은 것이다. 준비 서비스가 그 회차 디렉터리(동결 선언·정책 출처·E③ 결과)와 그 회차 정책의
// 계정 자격 판에서 채운다.
type Source struct {
	// ResourceType·Verdict는 조치가 가리키는 E③ 판정이다.
	ResourceType string
	Verdict      oracle.VerdictValue
	// Declaration·Policy는 원래 회차의 동결 선언과 정책 출처(digest)다. VerifyFrozen으로 대조한다.
	Declaration e3contract.Declaration
	Policy      e3contract.PolicySource
	// Writes는 원래 회차 E③ 결과의 쓰기 기록이다(RunResult.Writes).
	Writes []e3contract.ConfirmationWrite
	// Accounts는 원래 회차 계정 라벨 → 자격 판(비밀 아님)이다.
	Accounts map[string]string
	// ReadBased는 그 후보를 확정한 후속 검토가 읽기 기반 비교였을 때 그 실행 기록에서 읽은 것이다. nil이면 표식 확정이다.
	ReadBased *ReadBasedSource
	// OracleReasons는 원래 회차 E③ 결과 파일에서 그 종류 판정의 오라클 사유다(판정 행과 값이 맞는 한 판정).
	OracleReasons []oracle.JudgeReason
}

// 읽기 기반 후속 검토 실행이 비교한 계정 방향이다(실행 행 read_direction과 같은 값).
const (
	DirectionDeclaration = "declaration"
	DirectionObservation = "observation"
)

// ReadBasedSource는 후보를 읽기 기반으로 확정한 후속 검토 실행 기록이다. 준비 서비스가 그 실행 행과 그 회차 실행 결속에서만
// 채운다. 지금 대상 등록의 선언·계정이나 후보 관찰을 다시 해석한 값으로 대신하지 않는다.
type ReadBasedSource struct {
	// Direction·OwnerLabel·CrossLabel은 그 실행 행의 비교 방향과 실제로 비교한 소유·교차 계정 라벨이다.
	Direction  string
	OwnerLabel string
	CrossLabel string
	// RolesSwapped는 그 비교가 대상 응답의 소유자 칸을 보고 소유·교차 역할을 바꿨는지다(판정 정본 read_roles_swapped, 후보
	// 162). 참이면 두 라벨은 실행 행 라벨을 뒤집은 짝이다.
	RolesSwapped bool
	// ObjectPaths는 그 회차 실행 결속(policy.json)의 E③ 객체 조회 목적 규칙에 있는 정확한 경로(디코드 모양)다. 규칙이 정확히
	// 하나여야 원래 객체를 안다고 본다(이동찬 판단 2026-12-08).
	ObjectPaths []string
}

// Current는 후속 실행을 계획하는 지금의 조건이다. 후속 실행 틀(①)이 새 lease를 받기 전에 채운다.
type Current struct {
	// Accounts는 지금 등록된 계정 라벨 → 자격 판이다.
	Accounts map[string]string
	// Allows는 지금 승인 범위·제외 경로·대상 판으로 그 메서드·경로(query 포함, 원문)를 보낼 수 있는지다. nil이면 막힌 것으로 본다.
	Allows func(method, pathAndQuery string) bool
}

// Plan은 조치 하나의 재현 계획이다. 송신은 ①이 새 E② 권한으로, 로그인·신원 확인은 ③이 한다.
type Plan struct {
	ResourceType string
	// Owner·Cross는 원래 회차 선언의 소유·교차 계정 라벨과 그 자격 판이다(같은 판이 지금도 등록돼 있음을 확인했다).
	OwnerLabel, OwnerRevision string
	CrossLabel, CrossRevision string
	// Identity는 원래 선언의 신원 확인 GET이다.
	Identity e3contract.IdentitySpec
	// Read는 원래 선언 조회 틀과 원래 객체 ID다. Path는 E²가 채우는 것과 같은 규칙(url.PathEscape)으로 만든 실제 경로다.
	Read     e3contract.ReadSpec
	ObjectID string
	Path     string
	// MarkerField는 표식을 넣었던 소유자 전용 칸이다. 응답의 data_path 아래 이 칸 값을 A·B 사이에서 비교한다.
	MarkerField string
	// PolicyDigest는 원래 회차 동결 선언 digest다(결과 이력에 남김).
	PolicyDigest string
	MaxRequests  int
	// 아래 둘은 읽기 기반 계획에만 있다. 비어 있으면 직렬화에서 빠져서, 표식 확정 계획의 바이트(계획 digest)는 이 칸이 생기기
	// 전과 같다. 새 칸을 더할 때도 이 규칙을 지킨다(시험 TestMarkerPlanBytesUnchanged).
	//
	// ReadBased가 참이면 표식 칸 대신 소유자 칸(Read.OwnerPath)과 소유자 전용 칸(OwnerOnlyFields)으로 비교한다. MarkerField는
	// 비어 있다. Path는 그 후보를 확정한 실행 결속에 남은 원래 객체 경로다.
	ReadBased       bool     `json:",omitempty"`
	OwnerOnlyFields []string `json:",omitempty"`
	// AnonymousRead는 인증 없이 열림 확정의 계획이다(읽기 기반 계획에만). 소유 조회 뒤 같은 경로를 세션 없이 한 번 더 보내고,
	// 세션 없는 조회가 막혔을 때만 교차 조회로 고쳐짐을 가린다.
	AnonymousRead bool `json:",omitempty"`
}

// Prepare는 원본과 지금 조건으로 재현 계획을 만든다(②). 만들 수 없으면 확인 못 함 사유를 돌려준다.
func Prepare(src Source, cur Current) (Plan, string) {
	plan, reason, _ := PrepareDetail(src, cur)
	return plan, reason
}

// PrepareDetail은 Prepare와 같고, 거절이면 어느 검사에서 거절했는지(Step* 이름)를 같이 돌려준다. 거절 단계는 서버 로그용이다.
// API·결과 이력에는 사유(PlanReasons)만 나간다 — 사유를 읽는 쪽(러너 대본·화면·채점)은 그대로다.
func PrepareDetail(src Source, cur Current) (Plan, string, string) {
	refuse := func(reason, step string) (Plan, string, string) { return Plan{}, reason, step }
	if src.Verdict != oracle.Confirmed {
		return refuse(ReasonClassNotSupported, StepVerdictNotConfirmed)
	}
	anonymousOpen := slices.Contains(src.OracleReasons, oracle.ReasonObjectAnonymousOwnerDataExposed)
	if anonymousOpen && src.ReadBased == nil {
		return refuse(ReasonClassNotSupported, StepAnonymousOpenNotSupported)
	}
	if err := e3contract.VerifyFrozen(src.Policy, src.Declaration); err != nil {
		return refuse(ReasonOriginalRequestUnavailable, StepDeclarationUnverified)
	}
	var decl *e3contract.TypeDeclaration
	for i := range src.Declaration.Types {
		if src.Declaration.Types[i].Type == src.ResourceType {
			decl = &src.Declaration.Types[i]
			break
		}
	}
	if decl == nil {
		return refuse(ReasonOriginalRequestUnavailable, StepTypeNotDeclared)
	}
	if src.ReadBased != nil {
		plan, reason, step := prepareReadBased(src, cur, *decl)
		if reason == "" {
			plan.AnonymousRead = anonymousOpen
		}
		return plan, reason, step
	}
	if !decl.Confirmable() {
		return refuse(ReasonClassNotSupported, StepTypeNotConfirmable)
	}
	owner, cross := src.Declaration.OwnerAccountLabel, src.Declaration.CrossAccountLabel
	if owner == "" || cross == "" || owner == cross || !src.Declaration.AccountsSamePrivilege {
		return refuse(ReasonOriginalRequestUnavailable, StepDeclarationPairInvalid)
	}
	ownerRev, crossRev := src.Accounts[owner], src.Accounts[cross]
	if ownerRev == "" || crossRev == "" {
		return refuse(ReasonOriginalRequestUnavailable, StepOriginalAccountUnknown)
	}
	if cur.Accounts[owner] != ownerRev || cur.Accounts[cross] != crossRev {
		return refuse(ReasonAccountChanged, StepAccountRevisionChanged)
	}
	// 객체 ID 원문은 요청 본문 칸 ID(id_field) 종류에만 남는다. 응답 경로 ID(id_path)는 E² 밖으로 나오지 않는다.
	if decl.Create.IDField == "" {
		return refuse(ReasonOriginalRequestUnavailable, StepCreateIDFieldMissing)
	}
	objectID := ""
	for _, w := range src.Writes {
		if w.ResourceType != src.ResourceType || w.Outcome != e3contract.WriteCreated || w.ObjectID == "" {
			continue
		}
		if objectID != "" && objectID != w.ObjectID {
			return refuse(ReasonOriginalRequestUnavailable, StepCreatedObjectConflict)
		}
		objectID = w.ObjectID
	}
	if objectID == "" {
		return refuse(ReasonOriginalRequestUnavailable, StepCreatedObjectMissing)
	}
	// E② exact-path authority deliberately rejects percent escapes. Refuse an
	// object ID that would need escaping while planning, before approval or send.
	if strings.ContainsAny(objectID, "/?#;{}") || url.PathEscape(objectID) != objectID {
		return refuse(ReasonOriginalRequestUnavailable, StepCreatedObjectNeedsEscape)
	}
	path := strings.Replace(decl.Read.PathTemplate, e3contract.IDPlaceholder, url.PathEscape(objectID), 1)
	if path == decl.Read.PathTemplate || !strings.HasPrefix(path, "/") {
		return refuse(ReasonOriginalRequestUnavailable, StepReadPathInvalid)
	}
	if cur.Allows == nil || !cur.Allows("GET", path) || !cur.Allows("GET", src.Declaration.Identity.Path) {
		return refuse(ReasonScopeChanged, StepScopeNotAllowed)
	}
	return Plan{ResourceType: src.ResourceType, OwnerLabel: owner, OwnerRevision: ownerRev, CrossLabel: cross, CrossRevision: crossRev,
		Identity: src.Declaration.Identity, Read: decl.Read, ObjectID: objectID, Path: path, MarkerField: decl.Create.MarkerField,
		PolicyDigest: src.Policy.DigestSHA256, MaxRequests: MaxRequestsPerItem}, "", ""
}

// prepareReadBased는 읽기 기반으로 확정된 후보의 재현 계획이다. 원래 객체와 계정 방향은 그 확정을 한 후속 검토 실행 기록에서만
// 온다. 기록이 동결 선언과 어긋나면 보내지 않고 original_request_unavailable이다. 생성 선언을 쓰지 않으므로 조회 전용 종류도
// 되고(Confirmable 대신 ReadComparable), 객체 ID가 질의 값인 종류는 실행 결속에 값이 남지 않아 안 된다. 기록은 맞는데 객체
// ID에 이스케이프가 필요한 글자가 있으면 object_id_not_supported다.
func prepareReadBased(src Source, cur Current, decl e3contract.TypeDeclaration) (Plan, string, string) {
	refuse := func(reason, step string) (Plan, string, string) { return Plan{}, reason, step }
	rb := *src.ReadBased
	if !decl.ReadComparable() {
		return refuse(ReasonOriginalRequestUnavailable, StepReadNotComparable)
	}
	if decl.Read.IDQuery != "" {
		return refuse(ReasonOriginalRequestUnavailable, StepReadQueryID)
	}
	declOwner, declCross := src.Declaration.OwnerAccountLabel, src.Declaration.CrossAccountLabel
	if declOwner == "" || declCross == "" || declOwner == declCross || !src.Declaration.AccountsSamePrivilege {
		return refuse(ReasonOriginalRequestUnavailable, StepDeclarationPairInvalid)
	}
	// 라벨 짝은 동결 선언의 짝이어야 한다. 뒤집은 짝은 원본 관찰로 방향을 고른 실행(observation)일 때만 받는다. 선언 방향
	// 실행이 대상 응답을 보고 역할을 바꿨으면(RolesSwapped) 그 짝은 꼭 뒤집은 짝이다.
	owner, cross := rb.OwnerLabel, rb.CrossLabel
	declared := owner == declOwner && cross == declCross
	reversed := owner == declCross && cross == declOwner
	switch rb.Direction {
	case DirectionDeclaration:
		if rb.RolesSwapped && !reversed || !rb.RolesSwapped && !declared {
			return refuse(ReasonOriginalRequestUnavailable, StepReadDirectionPairMismatch)
		}
	case DirectionObservation:
		if !declared && !reversed {
			return refuse(ReasonOriginalRequestUnavailable, StepReadDirectionPairMismatch)
		}
	default:
		return refuse(ReasonOriginalRequestUnavailable, StepReadDirectionMissing)
	}
	ownerRev, crossRev := src.Accounts[owner], src.Accounts[cross]
	if ownerRev == "" || crossRev == "" {
		return refuse(ReasonOriginalRequestUnavailable, StepOriginalAccountUnknown)
	}
	if cur.Accounts[owner] != ownerRev || cur.Accounts[cross] != crossRev {
		return refuse(ReasonAccountChanged, StepAccountRevisionChanged)
	}
	if len(rb.ObjectPaths) != 1 {
		return refuse(ReasonOriginalRequestUnavailable, StepReadObjectPathCount)
	}
	// 실행 결속의 경로는 디코드 모양이다. 조회 틀로 객체 ID를 꺼낸 뒤 E③와 같은 규칙으로 정확한 경로와 보낼 경로를 다시 만들어,
	// 기록의 경로와 글자 그대로 같을 때만 그 객체로 본다(인코딩이 필요한 ID도 정준 형태 하나로만 복원된다).
	id, ok := objectIDFromExactPath(decl.Read.PathTemplate, rb.ObjectPaths[0])
	if !ok {
		return refuse(ReasonOriginalRequestUnavailable, StepReadObjectPathShape)
	}
	exact, raw := e3contract.ObjectPath(decl.Read.PathTemplate, id)
	if exact == "" || raw == "" || exact != rb.ObjectPaths[0] {
		return refuse(ReasonOriginalRequestUnavailable, StepReadObjectPathShape)
	}
	// 이행점검 실행은 계획 경로를 E② 정확 경로 규칙으로 보내고, 그 규칙은 이스케이프가 필요한 글자를 받지 않는다. 이스케이프가
	// 필요한 객체 ID(보낼 경로가 디코드 경로와 다름)는 승인·송신 전에 여기서 거절한다. 실행 기록은 온전히 있으므로 기록이 없을
	// 때의 사유와 구별한다(알려진 한계).
	if raw != exact || strings.ContainsAny(id, "/?#;{}") {
		return refuse(ReasonObjectIDNotSupported, StepReadObjectIDNeedsEscape)
	}
	if cur.Allows == nil || !cur.Allows("GET", exact) || !cur.Allows("GET", src.Declaration.Identity.Path) {
		return refuse(ReasonScopeChanged, StepScopeNotAllowed)
	}
	return Plan{ResourceType: src.ResourceType, OwnerLabel: owner, OwnerRevision: ownerRev, CrossLabel: cross, CrossRevision: crossRev,
		Identity: src.Declaration.Identity, Read: decl.Read, ObjectID: id, Path: exact, PolicyDigest: src.Policy.DigestSHA256,
		MaxRequests: MaxRequestsPerItem, ReadBased: true, OwnerOnlyFields: append([]string(nil), decl.OwnerOnlyFields...)}, "", ""
}

// objectIDFromExactPath는 정확한 경로(디코드 모양)에서 조회 틀 {id} 자리의 객체 ID를 꺼낸다. 고정 조각은 글자 그대로 같아야
// 한다. 후속 검토는 인코딩한 /가 든 ID를 받지 않으므로 디코드한 ID에 /가 없고, 조각 수가 틀과 같다.
func objectIDFromExactPath(template, exact string) (string, bool) {
	if !strings.HasPrefix(template, "/") || !strings.HasPrefix(exact, "/") {
		return "", false
	}
	want, got := strings.Split(template[1:], "/"), strings.Split(exact[1:], "/")
	if len(want) != len(got) {
		return "", false
	}
	id, found := "", false
	for i := range want {
		if want[i] == e3contract.IDPlaceholder {
			if found || got[i] == "" {
				return "", false
			}
			id, found = got[i], true
			continue
		}
		if want[i] != got[i] {
			return "", false
		}
	}
	return id, found
}
