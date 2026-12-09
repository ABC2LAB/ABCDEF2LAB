package followup

import "github.com/Autumn-27/artex/oracle"

// Login은 계정 하나의 로그인 결과다(③ 계정 로그인이 채운다).
type Login string

const (
	// LoginOK는 검증된 방법으로 로그인해 새 세션을 받았다는 뜻이다.
	LoginOK Login = "ok"
	// LoginMethodUnverified는 그 계정에 검증된(verified) 로그인 방법이 없어 보내지 않았다는 뜻이다.
	LoginMethodUnverified Login = "method_unverified"
	// LoginFailed는 로그인 실패·결과 불명·연속 실패 상한이다.
	LoginFailed Login = "failed"
)

// Step은 E② 송신 하나의 사실이다(①이 E② 관찰·감사에서 채운다). 본문은 없다.
type Step struct {
	// Sent는 대상으로 송신했다는 뜻이다. 확실히 보내지 않았으면 거짓이다.
	Sent bool
	// Unknown은 보냈는지·응답을 받았는지 모르는 결과 불명이다(다시 보내지 않는다).
	Unknown          bool
	AuditComplete    bool
	ResponseComplete bool
	Truncated        bool
	Status           int
}

// Identity는 신원 확인 GET 하나다. Matches는 응답의 신원 칸이 그 계정의 신원과 같다는 뜻이다(③이 판정).
type Identity struct {
	Step
	Matches bool
}

// Read는 원래 객체 조회 하나다. E②가 E③ 조회와 같은 규칙(e2proxy inspectRead)으로 채운다: Normal은 2xx·JSON이고
// 선언 status_path가 있으면 그 값이 normal_value일 때 예, 2xx가 아니거나 상태 값이 다르면 아니오, JSON이 아니거나 상태 칸이
// 없으면 모름이다. FieldDigest는 응답 data_path 아래 표식 칸(문자열) 값의 실행 키 digest이고, 칸이 없으면 FieldPresent가
// 거짓이다. 값 원문은 E² 밖으로 나오지 않는다.
//
// 읽기 기반 계획(Plan.ReadBased)에서는 비교하는 칸이 다르다. FieldDigest는 소유자 전용 칸들 값의 실행 키 digest이고(칸이 하나라도
// 없거나 요청한 ID만 되돌린 값이면 FieldPresent가 거짓), OwnerMatches는 응답의 소유자 칸 값이 **소유 계정**의 신원 값과 같다는
// 뜻이다(E②가 E③ 읽기 기반 조회와 같은 규칙으로 판정, 배열 응답은 ID가 같은 원소가 정확히 하나일 때만). 표식 계획에서는 쓰지 않는다.
type Read struct {
	Step
	Normal       oracle.CheckState
	FieldPresent bool
	FieldDigest  string
	OwnerMatches bool `json:",omitempty"`
}

// Evidence는 조치 하나의 후속 실행 사실이다.
type Evidence struct {
	// BudgetExhausted는 이 조치에 쓸 후속 예산이 모자라 (일부를) 보내지 않았다는 뜻이다.
	BudgetExhausted        bool
	OwnerLogin, CrossLogin Login
	OwnerIdentity          Identity
	CrossIdentity          Identity
	Owner, Cross           Read
	// CrossRecheck는 B 조회가 거부된 뒤 B 세션으로 다시 한 신원 확인이다. 거부가 세션 만료 때문이 아님을 보인다.
	CrossRecheck *Identity
	// Anonymous는 인증 없이 열림 계획(Plan.AnonymousRead)에서 소유 조회 뒤 세션을 붙이지 않고 보낸 같은 조회다. 그 밖의 계획에서는
	// nil이다(근거 digest 바이트가 이 칸이 생기기 전과 같다).
	Anonymous *Read `json:",omitempty"`
}

// Result는 조치 하나의 프로그램 판정이다.
type Result struct {
	Outcome string `json:"result"`
	Reason  string `json:"reason"`
	Version string `json:"rule_version"`
}

func inconclusive(reason string) Result {
	return Result{Outcome: Inconclusive, Reason: reason, Version: Version}
}

// stepReason은 송신 하나를 판정에 쓸 수 없는 까닭이다. 쓸 수 있으면 빈 문자열이다.
func stepReason(s Step) string {
	switch {
	case s.Unknown:
		return ReasonResultUnknown
	case !s.Sent:
		return ReasonRequestNotSent
	case !s.AuditComplete:
		return ReasonAuditIncomplete
	case s.Truncated:
		return ReasonResponseTruncated
	case !s.ResponseComplete || s.Status <= 0 || s.Status >= 500:
		return ReasonTargetError
	}
	return ""
}

func identityReason(id Identity) string {
	if r := stepReason(id.Step); r != "" {
		return r
	}
	if id.Status < 200 || id.Status >= 300 || !id.Matches {
		return ReasonAccountIdentityUnverified
	}
	return ""
}

func loginReason(l Login) string {
	switch l {
	case LoginOK:
		return ""
	case LoginMethodUnverified:
		return ReasonLoginMethodUnverified
	default:
		return ReasonAccountLoginFailed
	}
}

func denied(status int) bool { return status == 401 || status == 403 || status == 404 }

// Judge는 재현 계획과 후속 실행 사실로 조치 하나를 판정한다(④). 401·403·404 하나만으로 고쳐짐이 아니다: A가 같은 실행에서
// 원래 객체를 정상 조회해 표식 칸을 읽었고, B의 신원이 확인됐고, B 거부 뒤 B 세션의 신원도 다시 확인돼야 fixed다. B가 2xx로
// A와 같은 표식 칸 값을 받았으면 reproduced다. 그 밖은 모두 확인 못 함이고 실패를 정상으로 올리지 않는다.
//
// 읽기 기반 계획도 뼈대는 같고 비교하는 칸만 다르다(결정안 §3-3): A 조회가 여전히 성공해 소유자 칸이 A이고 소유자 전용 칸을 읽었을
// 때만 B 거부를 fixed로 본다. A 조회가 실패하면(대상이 죽었거나 객체가 없어짐) 확인 못 함이지 fixed가 아니다.
//
// 인증 없이 열림 계획(Plan.AnonymousRead, 결정안 unauthenticated-owner-data-decision §3-6)은 A 조회 뒤 세션 없는 조회를 먼저 본다.
// 세션 없는 조회가 A와 같은 소유자 전용 데이터를 받으면 reproduced(anonymous_read_exposed)다. 막혔으면(401·403·404) B 조회로
// 넘어가 B가 받으면 reproduced(cross_read_exposed_after_anonymous_denied), B도 막혔으면 표식·읽기 기반과 같은 조건으로 fixed다.
// 그 밖의 세션 없는 응답은 확인 못 함이다.
func Judge(p Plan, e Evidence) Result {
	if p.Path == "" || p.OwnerLabel == "" || p.CrossLabel == "" {
		return inconclusive(ReasonOriginalRequestUnavailable)
	}
	if p.ReadBased {
		if p.MarkerField != "" || p.Read.OwnerPath == "" || len(p.OwnerOnlyFields) == 0 {
			return inconclusive(ReasonOriginalRequestUnavailable)
		}
	} else if p.MarkerField == "" {
		return inconclusive(ReasonOriginalRequestUnavailable)
	}
	if e.BudgetExhausted {
		return inconclusive(ReasonBudgetExhausted)
	}
	for _, l := range []Login{e.OwnerLogin, e.CrossLogin} {
		if r := loginReason(l); r != "" {
			return inconclusive(r)
		}
	}
	for _, id := range []Identity{e.OwnerIdentity, e.CrossIdentity} {
		if r := identityReason(id); r != "" {
			return inconclusive(r)
		}
	}
	if r := stepReason(e.Owner.Step); r != "" {
		return inconclusive(r)
	}
	switch {
	case e.Owner.Status == 404 || e.Owner.Status == 410:
		return inconclusive(ReasonObjectMissing)
	case e.Owner.Status < 200 || e.Owner.Status >= 300 || e.Owner.Normal == oracle.StateNo:
		return inconclusive(ReasonOwnerReadFailed)
	case e.Owner.Normal != oracle.StateYes || !readCompared(p, e.Owner):
		return inconclusive(ReasonProtectedDataUncomparable)
	}
	exposed := ReasonCrossReadExposed
	if p.AnonymousRead {
		if !p.ReadBased {
			return inconclusive(ReasonOriginalRequestUnavailable)
		}
		if e.Anonymous == nil {
			return inconclusive(ReasonRequestNotSent)
		}
		if r := stepReason(e.Anonymous.Step); r != "" {
			return inconclusive(r)
		}
		switch {
		case sameOwnerData(p, e.Owner, *e.Anonymous):
			return Result{Outcome: Reproduced, Reason: ReasonAnonymousReadExposed, Version: Version}
		case !denied(e.Anonymous.Status):
			return inconclusive(ReasonAnonymousResponseAmbiguous)
		}
		exposed = ReasonCrossReadExposedAfterAnonymousDenied
	}
	if r := stepReason(e.Cross.Step); r != "" {
		return inconclusive(r)
	}
	switch {
	case e.Cross.Status >= 200 && e.Cross.Status < 300:
		if sameOwnerData(p, e.Owner, e.Cross) {
			return Result{Outcome: Reproduced, Reason: exposed, Version: Version}
		}
		return inconclusive(ReasonCrossResponseAmbiguous)
	case denied(e.Cross.Status):
		if e.CrossRecheck == nil {
			return inconclusive(ReasonAccountIdentityUnverified)
		}
		if r := identityReason(*e.CrossRecheck); r != "" {
			return inconclusive(r)
		}
		return Result{Outcome: Fixed, Reason: ReasonCrossReadDenied, Version: Version}
	}
	return inconclusive(ReasonCrossResponseAmbiguous)
}

// readCompared는 조회 응답에서 비교할 칸을 읽었는지다. 읽기 기반 계획은 거기에 더해 소유자 칸이 소유 계정이어야 한다: A 응답이면
// 그 객체가 여전히 A 것임을, B 응답이면 B가 받은 것이 A의 객체임을 뜻한다.
func readCompared(p Plan, r Read) bool {
	return r.FieldPresent && r.FieldDigest != "" && (!p.ReadBased || r.OwnerMatches)
}

// sameOwnerData는 다른 문맥(B 세션·세션 없음) 조회가 2xx·정상으로 A가 읽은 것과 같은 비교 칸 값을 받았는지다.
func sameOwnerData(p Plan, owner, other Read) bool {
	return other.Status >= 200 && other.Status < 300 && other.Normal == oracle.StateYes && readCompared(p, other) &&
		other.FieldDigest == owner.FieldDigest
}
