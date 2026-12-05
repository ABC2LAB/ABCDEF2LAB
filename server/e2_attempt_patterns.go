package server

import (
	"encoding/json"
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Autumn-27/artex/e2proxy"
)

// E2AttemptPatternsFile은 제품 실행의 시도별 화면용 경로 기록이다(작업대 e2-flow의 path_pattern·요청 목록의 path, 계약
// docs/contracts/workbench-live-data.md §4). 실행 상태 디렉터리에 감사 저널과 따로 쓴다. 감사 기록이 아니라 표시용이며,
// 행마다 시도 ID와 그 시도의 실제 요청 경로 원문(EscapedPath)과 쿼리 원문(R1 쿼리 ID 결속용, 보호 값이면 사유만)을 남긴다(헤더·본문 없음). 쓰지 못한 행은 빠지고
// 화면은 그 시도의 경로를 비운다. 평가 회차(Evaluation)에는 만들지 않는다(평가 경로 투영은 E2AttemptPathsFile).
const E2AttemptPatternsFile = "attempt-patterns.jsonl"

// E2AcquireRecordFile은 실행이 E②를 잡았다는 기록이다(계약 docs/contracts/workbench-live-data.md §4, 2026-11-27 결정). E②를
// 잡을 때 화면용 저널(events.jsonl)보다 먼저 상태 디렉터리에 배타 생성·fsync하고, 남기지 못하면 E②를 잡지 않는다. 작업대
// e2-flow는 이 기록이 없을 때만 '저널 없음(none)'으로 답하고, 기록은 있는데 저널이 없으면(지워졌거나 만들지 못함) 무효로
// 본다. 감사 기록이 아니고 허용 판단·송신·계수에 영향이 없다.
const E2AcquireRecordFile = "e2-acquire.json"

// e2AcquireRecordVersion은 E2AcquireRecordFile의 형식이다.
const e2AcquireRecordVersion = "e2-acquire/v1"

// E2AttemptObservedDisplayVersion은 실제 경로 원문을 observed_path에 담는 행의 표시 버전이다. 이전 버전(2: 승인 틀의 이름
// 조각만 남긴 가림 패턴, 없음: 더 이전 형식)의 path_pattern은 원문이 아니므로 이 버전으로 다시 해석하지 않는다.
const E2AttemptObservedDisplayVersion = 3

// 원문을 싣지 않은 v3 행의 고정 사유다(path_withheld). 화면은 경로를 표시 불가로 둔다.
const (
	// E2PathWithheldProtected는 경로(원문 또는 percent 디코드 모양)에 우리 보호 값(제어 비밀·E③ 표식)이 있었다는 뜻이다.
	E2PathWithheldProtected = "protected"
	// E2PathWithheldTooLong은 경로가 ObservedPathMaxBytes를 넘었다는 뜻이다.
	E2PathWithheldTooLong = "too_long"
	// E2PathWithheldInvalid는 원문으로 받을 수 없는 모양이었다는 뜻이다(ObservedPathValid).
	E2PathWithheldInvalid = "invalid"
)

// E2AttemptPatternRow는 E2AttemptPatternsFile 한 줄이다. v3은 ObservedPath(원문) 또는 PathWithheld(싣지 않은 사유) 중
// 하나만 채운다. PathPattern은 이전 버전 행을 읽을 때만 쓴다.
type E2AttemptPatternRow struct {
	AttemptID      string `json:"attempt_id"`
	PathPattern    string `json:"path_pattern,omitempty"`
	ObservedPath   string `json:"observed_path,omitempty"`
	PathWithheld   string `json:"path_withheld,omitempty"`
	DisplayVersion int    `json:"display_version,omitempty"`
	// RequestAuthContext·RequestAccountRef는 그 시도가 실은 자격의 종류(헤더 이름만 본 고정 값)와 계정 귀속(보호 계정의
	// 비밀 아닌 판 참조, CandidateAccountRevision)이다. 진단 관찰과 같은 값이고(e2proxy.AttemptObservation), 전달을 시도하지
	// 않았으면 없다. 계정 귀속이 없는 인증 문맥은 한 계정에 묶지 못한 것이다(계약 multi-account-authorization §3-1).
	RequestAuthContext string `json:"request_auth_context,omitempty"`
	RequestAccountRef  string `json:"request_account_ref,omitempty"`
	// ObservedQuery는 그 시도의 쿼리 원문이다(읽기 기반 쿼리 ID 객체 결속, R1). 쿼리가 없으면 QueryAbsent를 세우고, 원문을 싣지 못하면
	// QueryWithheld가 사유(경로와 같은 어휘)다. 경로를 싣지 못한 행에는 쿼리도 싣지 않는다. 이 칸 전 행은 쿼리 기록이 없다(모름).
	ObservedQuery string `json:"observed_query,omitempty"`
	QueryWithheld string `json:"query_withheld,omitempty"`
	// QueryAbsent는 원래 요청에 쿼리가 없었음을 새 기록에서 명시한다. 이전 v3 행은 이 근거가 없으므로 경로 ID 객체 결속에 쓰지 않는다.
	QueryAbsent bool `json:"query_absent,omitempty"`
}

// ObservedQueryValid는 시도 기록에 싣는 쿼리 원문 모양이다: 상한 안 UTF-8이고 제어 문자·공백·조각 표시가 없으며 쿼리로 풀 수 있다.
func ObservedQueryValid(q string) bool {
	if q == "" || len(q) > ObservedPathMaxBytes || !utf8.ValidString(q) || strings.ContainsAny(q, "# ") {
		return false
	}
	for _, r := range q {
		if unicode.IsControl(r) {
			return false
		}
	}
	_, err := url.ParseQuery(q)
	return err == nil
}

// observedQueryProtected는 쿼리 방식의 반복 디코드(+ → 공백 포함)마다 보호 값이 생기는지 본다. 대상이 값을 다시 풀 때도
// 우리 제어 비밀을 화면용 파일에 남기지 않는다. 보호 판단이 불가능하거나 깊이 상한을 넘으면 원문을 싣지 않는다.
func observedQueryProtected(q string, protected func(string) bool) bool {
	const maxDecodeRounds = 16
	form := q
	for round := 0; ; round++ {
		if protected(form) {
			return true
		}
		decoded, err := url.QueryUnescape(form)
		if err != nil {
			return true
		}
		if decoded == form {
			return false
		}
		if round == maxDecodeRounds {
			return true
		}
		form = decoded
	}
}

// e2AttemptPatternLine은 시도 하나의 v3 행이다. 요청 URL을 만들지 못한 시도(escaped "")는 행을 남기지 않는다(경로를
// 지어내지 않는다). protected가 참이면 원문 대신 사유만 남긴다. protected가 없으면 보호 값을 확인할 수 없으므로 원문을
// 싣지 않는다.
func e2AttemptPatternLine(r e2proxy.Receipt, o e2proxy.AttemptObservation, protected func(string) bool) ([]byte, bool) {
	escaped := o.EscapedPath
	if escaped == "" || r.AttemptID == "" {
		return nil, false
	}
	row := E2AttemptPatternRow{AttemptID: r.AttemptID, DisplayVersion: E2AttemptObservedDisplayVersion}
	if r.ForwardAttempted && e2AttemptAuthContextValid(o.AuthContext) {
		row.RequestAuthContext = o.AuthContext
		if candidateAccountRevision.MatchString(o.AccountRef) {
			row.RequestAccountRef = o.AccountRef
		}
	}
	switch {
	case len(escaped) > ObservedPathMaxBytes:
		row.PathWithheld = E2PathWithheldTooLong
	case !ObservedPathValid(escaped):
		row.PathWithheld = E2PathWithheldInvalid
	case protected == nil || protected(escaped):
		row.PathWithheld = E2PathWithheldProtected
	default:
		row.ObservedPath = escaped
	}
	if row.ObservedPath != "" && o.RawQuery == "" && !o.QueryPresent {
		row.QueryAbsent = true
	}
	if q := o.RawQuery; (q != "" || o.QueryPresent) && row.ObservedPath != "" {
		switch {
		case q == "":
			row.QueryWithheld = E2PathWithheldInvalid
		case len(q) > ObservedPathMaxBytes:
			row.QueryWithheld = E2PathWithheldTooLong
		case !ObservedQueryValid(q):
			row.QueryWithheld = E2PathWithheldInvalid
		case observedQueryProtected(q, protected):
			// 보호 값(제어 비밀·E③ 표식)이 원문이나 반복해서 푼 모양에 있으면 쿼리 전체를 싣지 않는다.
			row.QueryWithheld = E2PathWithheldProtected
		default:
			row.ObservedQuery = q
		}
	}
	line, err := json.Marshal(row)
	if err != nil {
		return nil, false
	}
	return append(line, '\n'), true
}

// E2ProtectedPathPlaceholder는 보호 값이 들어 있어 원문을 싣지 않은 시도의 화면 자리 표시다(pathmask.LongPath처럼
// unavailable과 함께 간다). EscapedPath는 `{`를 %7B로 내므로 실제 경로와 겹치지 않는다.
const E2ProtectedPathPlaceholder = "/{protected}"

// e2AttemptAuthContextValid는 진단 관찰의 인증 문맥 값(e2proxy requestAuthContext)인지다. 다른 값은 싣지 않는다.
func e2AttemptAuthContextValid(v string) bool {
	switch v {
	case "none", "authorization", "cookie", "authorization_and_cookie", "custom", "unknown":
		return true
	}
	return false
}
