// Package followup은 프로그램 이행점검(별도 후속 실행)의 원본 재현 입력(②)과 판정(④)이다(설계
// docs/implementation/programmatic-remediation-followup-design.md §21 결정, 사용자 결정 2026-12-01: 별도 후속 실행).
//
// v1은 E③로 확정된(CONFIRMED) 소유자 전용 종류의 조회만 다룬다. 다시 보내는 것은 원래 회차의 동결 선언 조회
// (read.path_template)와 그 회차 쓰기 기록의 객체 ID로 만든 GET 하나이고, 쓰기·표식 생성은 하지 않는다. 그래서 E③
// 리셋 게이트를 거치지 않는다. 대상이 리셋돼 원래 객체가 없으면 object_missing(확인 못 함)이다.
//
// 이 패키지는 송신하지 않는다. 후속 실행 틀(①)·계정 로그인(③)·결과 저장(⑤)이 이 입력·출력으로 붙는다. 응답 본문이나
// 표식 원문은 받지 않는다: 표식 칸 값 비교는 E②가 메모리에서 digest로 하고, 판정기는 그 사실만 본다.
package followup

import (
	"net/url"
	"strings"

	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/oracle"
)

// Version은 판정 규칙 판이다. 결과 이력에 같이 남긴다.
const Version = "remediation-followup-program/v1"

// 예산(§21-5, 이동찬 리뷰로 10건): 조치당 대상 요청 최대 10건(계정당 CSRF 준비 GET+로그인 POST, 무세션 대조 1, 신원 확인 2,
// A·B 조회 2, B 거부 뒤 신원 재확인 1), 실행당 조치 최대 8개. 다시 보내기는 없다.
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
)

// InconclusiveReasons는 확인 못 함 사유 전체다(화면 문구 표·저장 검사가 쓴다).
var InconclusiveReasons = []string{
	ReasonOriginalRequestUnavailable, ReasonOriginalNotReadOnly, ReasonClassNotSupported, ReasonAccountChanged,
	ReasonLoginMethodUnverified, ReasonAccountLoginFailed, ReasonAccountIdentityUnverified, ReasonObjectMissing,
	ReasonOwnerReadFailed, ReasonCrossResponseAmbiguous, ReasonProtectedDataUncomparable, ReasonScopeChanged,
	ReasonBudgetExhausted, ReasonRequestNotSent, ReasonResultUnknown, ReasonResponseTruncated, ReasonTargetError,
	ReasonAuditIncomplete,
}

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
}

// Prepare는 원본과 지금 조건으로 재현 계획을 만든다(②). 만들 수 없으면 확인 못 함 사유를 돌려준다.
func Prepare(src Source, cur Current) (Plan, string) {
	if src.Verdict != oracle.Confirmed {
		return Plan{}, ReasonClassNotSupported
	}
	if err := e3contract.VerifyFrozen(src.Policy, src.Declaration); err != nil {
		return Plan{}, ReasonOriginalRequestUnavailable
	}
	var decl *e3contract.TypeDeclaration
	for i := range src.Declaration.Types {
		if src.Declaration.Types[i].Type == src.ResourceType {
			decl = &src.Declaration.Types[i]
			break
		}
	}
	if decl == nil {
		return Plan{}, ReasonOriginalRequestUnavailable
	}
	if !decl.Confirmable() {
		return Plan{}, ReasonClassNotSupported
	}
	owner, cross := src.Declaration.OwnerAccountLabel, src.Declaration.CrossAccountLabel
	if owner == "" || cross == "" || owner == cross || !src.Declaration.AccountsSamePrivilege {
		return Plan{}, ReasonOriginalRequestUnavailable
	}
	ownerRev, crossRev := src.Accounts[owner], src.Accounts[cross]
	if ownerRev == "" || crossRev == "" {
		return Plan{}, ReasonOriginalRequestUnavailable
	}
	if cur.Accounts[owner] != ownerRev || cur.Accounts[cross] != crossRev {
		return Plan{}, ReasonAccountChanged
	}
	// 객체 ID 원문은 요청 본문 칸 ID(id_field) 종류에만 남는다. 응답 경로 ID(id_path)는 E² 밖으로 나오지 않는다.
	if decl.Create.IDField == "" {
		return Plan{}, ReasonOriginalRequestUnavailable
	}
	objectID := ""
	for _, w := range src.Writes {
		if w.ResourceType != src.ResourceType || w.Outcome != e3contract.WriteCreated || w.ObjectID == "" {
			continue
		}
		if objectID != "" && objectID != w.ObjectID {
			return Plan{}, ReasonOriginalRequestUnavailable
		}
		objectID = w.ObjectID
	}
	// E② exact-path authority deliberately rejects percent escapes. Refuse an
	// object ID that would need escaping while planning, before approval or send.
	if objectID == "" || strings.ContainsAny(objectID, "/?#;{}") || url.PathEscape(objectID) != objectID {
		return Plan{}, ReasonOriginalRequestUnavailable
	}
	path := strings.Replace(decl.Read.PathTemplate, e3contract.IDPlaceholder, url.PathEscape(objectID), 1)
	if path == decl.Read.PathTemplate || !strings.HasPrefix(path, "/") {
		return Plan{}, ReasonOriginalRequestUnavailable
	}
	if cur.Allows == nil || !cur.Allows("GET", path) || !cur.Allows("GET", src.Declaration.Identity.Path) {
		return Plan{}, ReasonScopeChanged
	}
	return Plan{ResourceType: src.ResourceType, OwnerLabel: owner, OwnerRevision: ownerRev, CrossLabel: cross, CrossRevision: crossRev,
		Identity: src.Declaration.Identity, Read: decl.Read, ObjectID: objectID, Path: path, MarkerField: decl.Create.MarkerField,
		PolicyDigest: src.Policy.DigestSHA256, MaxRequests: MaxRequestsPerItem}, ""
}
