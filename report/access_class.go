package report

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// 접근통제 분류(보고서 D4, 계약 selected-access-review §6). 원본 후보 하나가 발견 하나이고 분류도 하나다. 객체 수준 권한 위반(BOLA)과
// 기능 수준 권한 위반(BFLA)이 기본 유형이고, IDOR는 BOLA가 직접 객체 참조로 일어났다는 세부 표시다 — BOLA 1건과 IDOR 1건으로 따로
// 세지 않는다. 범용 CWE·OWASP 분류 체계는 만들지 않는다(대응 참고표는 계약 문서에만 둔다).
const (
	AccessClassBOLA = "bola"
	AccessClassBFLA = "bfla"
	// AccessClassFromCandidate는 최초 후보 표기(모델이 붙인 유형·주장·이름)에서 유도한 분류다(미검증).
	AccessClassFromCandidate = "candidate"
	// AccessClassFromProgram은 사용자가 고른 후속 검토(e3/v1)가 실제로 비교한 종류다(후속 실행 결속 행에 저장).
	AccessClassFromProgram = "program"
	// 적용 정책 출처: 운영자가 정책 확인에서 답한 판, 또는 E③ 선언의 소유자 전용 진술(객체 수준만).
	AccessPolicyOriginOperator    = "operator"
	AccessPolicyOriginDeclaration = "declaration"
	// AccessClassAnonymousOpen은 보고서·화면에 보이는 분류 값이다: 후속 검토 판정 사유에 AccessAnonymousOpenReason이 있으면 결속
	// 분류(무엇을 비교했나, bola)와 상관없이 이 분류로 보이고 세고, BOLA로 부르지 않는다(결정안 unauthenticated-owner-data-decision
	// §3·§7). 결속 칸(후속 실행 결속 행 access_class)에는 쓰지 않는다 — 결속은 판정 전에 비교 방식을 적는 칸이다.
	AccessClassAnonymousOpen = "anonymous_open"
	// AccessAnonymousOpenReason은 oracle.ReasonObjectAnonymousOwnerDataExposed와 같은 값이다(report는 oracle을 가져오지 않는다,
	// access_class_test.go가 같은지 본다).
	AccessAnonymousOpenReason = "object_anonymous_owner_data_exposed"
)

// AccessClassShown은 보고서·화면에 보이는 분류다. 판정 사유에 인증 없이 열림 사유가 있으면 AccessClassAnonymousOpen(출처는 결속
// 분류의 출처 그대로)이고, 그 밖에는 결속 분류 그대로다. base가 nil이면 nil이다(접근통제 후보가 아님).
func AccessClassShown(base *DiagnosticAccessClass, oracleReasons []string) *DiagnosticAccessClass {
	if base == nil {
		return nil
	}
	shown := *base
	if slices.Contains(oracleReasons, AccessAnonymousOpenReason) {
		shown = DiagnosticAccessClass{Class: AccessClassAnonymousOpen, Source: base.Source}
	}
	return &shown
}

// DiagnosticAccessClass는 원본 후보 항목에 붙는 접근통제 분류 하나다.
type DiagnosticAccessClass struct {
	Class                 string
	DirectObjectReference bool
	Source                string
}

func (c DiagnosticAccessClass) Valid() bool {
	return (c.Class == AccessClassBOLA || c.Class == AccessClassBFLA && !c.DirectObjectReference) &&
		(c.Source == AccessClassFromCandidate || c.Source == AccessClassFromProgram)
}

// Label은 분류 이름이다(세부 표시 포함, 출처 없음). 집계 열쇠와 작업대 딱지가 같은 말을 쓴다.
func (c DiagnosticAccessClass) Label() string {
	if c.Class == AccessClassAnonymousOpen {
		// 재상님 문구 확정(#1218, 2026-12-09): 괄호·덧말 없이 이것만
		return "인증 없이 열림"
	}
	if c.Class == AccessClassBFLA {
		return "BFLA(기능 수준 권한 위반)"
	}
	if c.DirectObjectReference {
		return "BOLA(객체 수준 권한 위반) · 세부 IDOR(직접 객체 참조)"
	}
	return "BOLA(객체 수준 권한 위반)"
}

// Text는 분류와 그 출처 한 줄이다. 최초 후보 표기(미검증)는 '위반'을 단정하지 않게 '권한 위반 의심'으로 적는다(#1074 경준·재상
// 리뷰). 집계 열쇠(Label)는 유형 이름이라 그대로 둔다.
func (c DiagnosticAccessClass) Text() string {
	if c.Class == AccessClassAnonymousOpen {
		// 판정 사유에서 나온 분류라 늘 재현 검증 판정이다(최초 후보 표기에서는 나오지 않는다).
		return c.Label() + " — 재현 검증 판정"
	}
	if c.Source == AccessClassFromProgram {
		return c.Label() + " — 재현 검증이 실제로 비교한 종류"
	}
	return strings.ReplaceAll(c.Label(), "권한 위반)", "권한 위반 의심)") + " — 최초 후보 표기(미검증)"
}

// DiagnosticAccessReview는 사용자 선택형 후속 검토(e3/v1)가 실제 실행을 열 때 남긴 결속과 적용 정책 요약이다. 실행을 열지 않았으면
// (조건 대기·시작 전 종료) 없다.
type DiagnosticAccessReview struct {
	FollowupTaskID               int64
	PolicyChoice, PolicyOrigin   string
	PolicyReadOnly, PolicyReused bool
	PolicyStatedBy               string
	PolicyStatedAt               time.Time
	// Recorded는 적용 분류·정책 칸이 저장된 실행인지다(그 칸이 생기기 전 시험 판에서 만든 행은 거짓이고 정책 칸이 비어 있다).
	Recorded bool
	// 객체 수준(bola)만: 비교 방향과 소유·교차 계정 라벨(결정안 §1). 이 칸이 생기기 전 실행·기능 수준은 셋 다 비어 있다.
	ReadDirection                        string
	OwnerAccountLabel, CrossAccountLabel string
	// RolesSwapped는 읽기 기반 비교가 대상 응답의 소유자 칸을 보고 소유·교차 역할을 바꿨는지다(후보 162). 참이면 두 라벨은 바꾼
	// 뒤 짝(실제로 비교한 짝)이다.
	RolesSwapped bool
}

// 비교 방향(결정안 §1, e3contract.ReadDirection과 같은 닫힌 값).
const (
	AccessReadDirectionDeclaration = "declaration"
	AccessReadDirectionObservation = "observation"
)

// accessAccountLabel은 시험 계정 라벨 모양이다(diagnosisprep.ValidAccountLabel과 같은 규칙, 저장소 CHECK와 같다).
var accessAccountLabel = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// directionValid는 비교 방향 칸이 분류에 맞는지다. 셋 다 비었거나(옛 행·기능 수준), 객체 수준에서 닫힌 방향과 서로 다른 두 라벨이다.
func (r DiagnosticAccessReview) directionValid(class string) bool {
	if r.ReadDirection == "" && r.OwnerAccountLabel == "" && r.CrossAccountLabel == "" {
		return !r.RolesSwapped
	}
	return r.Recorded && class == AccessClassBOLA &&
		(r.ReadDirection == AccessReadDirectionDeclaration || r.ReadDirection == AccessReadDirectionObservation) &&
		accessAccountLabel.MatchString(r.OwnerAccountLabel) && accessAccountLabel.MatchString(r.CrossAccountLabel) &&
		r.OwnerAccountLabel != r.CrossAccountLabel
}

// DirectionText는 후속 검토가 비교한 계정 방향 한 줄이다(기록이 없으면 빈 문자열). 값 주인 기록은 역할을 고르는 데만 썼고 소유
// 근거가 아니라는 점을 같이 적는다.
func (r DiagnosticAccessReview) DirectionText() string {
	if r.RolesSwapped {
		// 바꾼 뒤에는 '원본 요청 URL 값의 주인' 같은 역할 고른 까닭이 거꾸로 되므로 적지 않는다. 소유는 바꾼 뒤 소유 계정의 응답
		// 소유자 칸으로 다시 확인했다. 앞부분은 안 바꾼 경우와 같게 두고, 바꾼 까닭(처음 소유로 본 계정 = 바꾼 뒤 교차 계정의 응답
		// 소유자가 바꾼 뒤 소유 계정)은 실제 라벨로 뒤에 붙인다(문구 #1249 재상님 확정).
		start := map[string]string{AccessReadDirectionDeclaration: "선언 방향", AccessReadDirectionObservation: "원본 관찰 방향"}[r.ReadDirection]
		if start == "" {
			return ""
		}
		return start + " · 소유 계정 " + r.OwnerAccountLabel + " · 교차 계정 " + r.CrossAccountLabel +
			" · 역할 바꿈(처음 소유로 본 " + r.CrossAccountLabel + " 응답의 소유자가 " + r.OwnerAccountLabel + ")"
	}
	switch r.ReadDirection {
	case AccessReadDirectionDeclaration:
		return "선언 방향 · 소유 계정 " + r.OwnerAccountLabel + " · 교차 계정 " + r.CrossAccountLabel
	case AccessReadDirectionObservation:
		return "원본 관찰 방향 · 소유 계정 " + r.OwnerAccountLabel + "(원본 요청 URL 값의 주인) · 교차 계정 " + r.CrossAccountLabel +
			"(원본 요청 계정) · 값 주인 기록은 역할 선택에만 쓰고 소유는 대상 응답의 소유자 칸으로 확인"
	}
	return ""
}

var accessPolicyChoiceText = map[string]string{
	"owner_only": "소유자만 볼 수 있음", "same_org": "같은 조직의 사용자도 볼 수 있음",
	"delegated": "지정된 관리자 또는 위임받은 사용자도 볼 수 있음", "public": "누구나 볼 수 있음", "other": "다른 정책이 적용됨",
	"admin_only": "관리자만 사용할 수 있음", "role_specific": "특정 역할의 일반 회원도 사용할 수 있음",
	"any_authenticated": "로그인한 모든 사용자가 사용할 수 있음",
}

func accessPolicyChoiceValid(class, choice string) bool {
	switch class {
	case AccessClassBOLA:
		switch choice {
		case "owner_only", "same_org", "delegated", "public", "other":
			return true
		}
	case AccessClassBFLA:
		switch choice {
		case "admin_only", "role_specific", "any_authenticated", "public", "other":
			return true
		}
	}
	return false
}

func (r DiagnosticAccessReview) Valid(class DiagnosticAccessClass) bool {
	if r.FollowupTaskID <= 0 {
		return false
	}
	if !r.directionValid(class.Class) {
		return false
	}
	if !r.Recorded {
		return r.PolicyChoice == "" && r.PolicyOrigin == "" && !r.PolicyReadOnly && !r.PolicyReused && r.PolicyStatedBy == "" && r.PolicyStatedAt.IsZero()
	}
	return accessPolicyChoiceValid(class.Class, r.PolicyChoice) && class.Source == AccessClassFromProgram && r.PolicyStatedBy != "" && len(r.PolicyStatedBy) <= 128 && !r.PolicyStatedAt.IsZero() &&
		(class.Class == AccessClassBFLA && r.PolicyReadOnly || class.Class == AccessClassBOLA && !r.PolicyReadOnly) &&
		(r.PolicyOrigin == AccessPolicyOriginOperator ||
			r.PolicyOrigin == AccessPolicyOriginDeclaration && class.Class == AccessClassBOLA && r.PolicyChoice == "owner_only" && r.PolicyReused)
}

// PolicyText는 후속 검토에 적용한 서비스 권한 규칙 한 줄이다(진술일 뿐 송신 승인·확정이 아님).
func (r DiagnosticAccessReview) PolicyText() string {
	if !r.Recorded {
		return "적용 정책 기록 없음(이 칸이 생기기 전 실행)"
	}
	text := accessPolicyChoiceText[r.PolicyChoice]
	if r.PolicyReadOnly {
		text += " · 조회 전용 기능으로 확인"
	}
	if r.PolicyOrigin == AccessPolicyOriginDeclaration {
		text += " · E③ 선언의 소유자 전용 진술을 다시 씀"
	} else if r.PolicyReused {
		text += " · 이전에 확인한 같은 범위의 정책을 다시 씀"
	}
	return text + " · 확인 " + r.PolicyStatedBy + " " + r.PolicyStatedAt.UTC().Format(time.RFC3339)
}

// AccessShown은 이 항목에 보이는 접근통제 분류다(AccessClassShown): 현재 판정 근거인 e3/v1 완료 결과의 오라클 사유를 본다.
// 보고서 항목 딱지·문서 내보내기·분류별 집계가 이 값을 쓴다(결속 분류 e.Access는 검사·적용 정책 대조에만 쓴다).
func (e DiagnosticEntry) AccessShown() *DiagnosticAccessClass {
	var reasons []string
	if v := e.LatestVerification; v != nil && v.Method == "e3/v1" && v.AccessResult != nil {
		reasons = v.AccessResult.OracleReasons
	}
	return AccessClassShown(e.Access, reasons)
}

// AccessDirectionText는 보고서 '비교한 계정 방향' 줄이다. 보이는 분류가 인증 없이 열림이면 그리지 않는다: 근거가 세션 없는
// 요청인데 '교차 계정 B'가 보이면 'B 계정으로 읽힘'처럼 읽힌다(#1218 재상님 확정, 2026-12-09). 기록은 그대로다.
func (e DiagnosticEntry) AccessDirectionText() string {
	if e.AccessReview == nil {
		return ""
	}
	if shown := e.AccessShown(); shown != nil && shown.Class == AccessClassAnonymousOpen {
		return ""
	}
	return e.AccessReview.DirectionText()
}

// AccessStateText는 접근통제 후보의 보고서 상태다(지시 §27 표): 미선택은 취약 의심·미재현, 선택 뒤 진행 중은 검토 중, 완료는 프로그램
// 판정, 끝났지만 판정이 없으면 판단 불가다. 접근통제 후보가 아니면 빈 문자열이다.
func (e DiagnosticEntry) AccessStateText() string {
	if e.Access == nil {
		return ""
	}
	v := e.LatestVerification
	if v == nil || v.Method != "e3/v1" {
		if e.Outcome != "review" {
			return "재현 검증을 고르지 않음 · 현재 판정 그대로"
		}
		return "취약 의심 · 미재현(재현 검증을 고르지 않음)"
	}
	switch v.State {
	case "requested":
		return "검토 중 · 정책·조건 확인 대기"
	case "running":
		return "검토 중 · 후속 실행 진행"
	case "completed":
		switch v.Verdict {
		case "confirmed":
			return "확정 · 프로그램(E③)"
		case "negative":
			return "정책상 허용 · 프로그램(E③)"
		}
		return "판단 불가 · 근거 부족"
	case "cancelled":
		if v.Reason == "user_cancelled" {
			// 운영자 취소(R3)는 판정이 아니다. 후보는 의심 그대로다.
			return "취약 의심 · 미재현(운영자가 재현 검증을 취소함)"
		}
	}
	return "판단 불가 · 재현 검증이 판정 없이 끝남(취약 의심 유지)"
}

// AccessSendText는 사용자가 고른 뒤 새 재현 요청을 보냈는지다. e3/v1은 저장 근거만으로 판정하지 않는다.
func (e DiagnosticEntry) AccessSendText() string {
	if e.LatestVerification == nil || e.LatestVerification.Method != "e3/v1" {
		return "새 재현 요청 없음(최초 진단의 저장 관찰만 있음)"
	}
	if e.AccessReview == nil {
		return "새 재현 요청 없음(후속 실행을 열지 않음)"
	}
	return "후속 작업 #" + strconv.FormatInt(e.AccessReview.FollowupTaskID, 10) + "에서 새 실행으로 다시 확인(저장 근거만으로 판정하지 않음, 요청·감사 근거는 그 작업의 E② 기록)"
}

// accessReasonText는 후속 검토(e3/v1) 사유 코드의 보고서 문구다(작업대 candidateVerification.ts와 같은 뜻). 모르는 코드는 그대로 보인다.
var accessReasonText = map[string]string{
	"selected_by_user":      "운영자가 재현 검증을 고름",
	"execution_started":     "후속 실행 시작",
	"e3_confirmed":          "프로그램 확정 단계가 정책상 허용되지 않은 계정의 실제 접근을 확인함",
	"e3_allowed":            "프로그램 확정 단계에서 그 접근이 정책상 허용된 범위로 확인됨",
	"e3_access_denied":      "프로그램 비교에서 일반 회원 접근이 거부로 관찰됨(취약점 없음 확정은 아님)",
	"e3_undecidable":        "프로그램 확정 단계가 끝났지만 판단에 필요한 근거가 모자람",
	"e3_not_run":            "확정 단계에서 대상 응답을 관찰하지 못함(조건·계정·대상 상태)",
	"e3_candidate_unlinked": "후보가 정책 선언 종류와 이어지지 않아 이 후보 판정이 없음",
	// B 거부 뒤 신원 재확인 실패는 거부가 대상 때문인지 몰라 판정을 바꾸지 않는다(#1103 리뷰 2026-12-05).
	"e3_recheck_session_expired": "비교 계정 접근이 거부된 뒤 신원 재확인이 세션 만료로 실패해 거부 원인을 가리지 못함",
	"e3_recheck_unverified":      "비교 계정 접근이 거부된 뒤 신원을 다시 확인하지 못해 거부 원인을 가리지 못함",
	"execution_failed":           "후속 실행을 마치지 못함(자동으로 다시 보내지 않음)",
	"execution_interrupted":      "후속 실행이 끊김(자동으로 다시 보내지 않음)",
	"user_cancelled":             "운영자가 재현 검증을 취소함(보내는 중이던 요청은 끊겨 결과를 알 수 없고 다시 보내지 않음)",
}

// AccessReasonText는 접근통제 후속 검토의 최종 사유 한 줄이다(코드와 문구를 함께 남긴다).
func (e DiagnosticEntry) AccessReasonText() string {
	v := e.LatestVerification
	if v == nil || v.Method != "e3/v1" {
		return ""
	}
	return accessReasonLine(v.Reason)
}

func accessReasonLine(reason string) string {
	if text, ok := accessReasonText[reason]; ok {
		return text + " (" + reason + ")"
	}
	return reason
}

// DiagnosticAccessAttempt는 현재 판정 근거가 아닌 e3/v1 시도 한 건의 요약이다. FollowupTaskID는 실행을 열었을 때만 0보다 크다.
// AccessResult는 그 시도의 완료 기록에 남긴 E③ 결과다(없으면 nil).
type DiagnosticAccessAttempt struct {
	State, Verdict, Reason string
	RequestedAt            time.Time
	FollowupTaskID         int64
	AccessResult           *DiagnosticAccessResult
}

// AccessDecisiveReasons는 대상을 실제로 다시 볼 수 있는 완료 사유다(DB 함수 diagnostic_candidate_access_review_decisive와 같은
// 목록). 이 사유의 완료라도 결과 기록이 B 비교를 관찰하지 못했다고 하면(TargetObserved 거짓 — 요청을 보냈지만 소유 확인에서 멈춘
// e3_undecidable 등) 결정 시도가 아니다(결정안 §5).
var AccessDecisiveReasons = []string{"e3_confirmed", "e3_allowed", "e3_access_denied", "e3_undecidable"}

// AccessDecisive는 완료 상태·사유·결과 기록이 결정 시도인지다. 결과 기록이 없으면(이 칸이 생기기 전 완료) 사유만으로 정한다 — 그때의
// e3_undecidable은 늘 B 비교를 관찰한 완료였다.
func AccessDecisive(state, reason string, result *DiagnosticAccessResult) bool {
	return state == "completed" && slices.Contains(AccessDecisiveReasons, reason) && (result == nil || result.TargetObserved)
}

func (a DiagnosticAccessAttempt) where() string {
	text := "요청 " + a.RequestedAt.UTC().Format("2006-01-02 15:04:05") + " UTC"
	if a.FollowupTaskID > 0 {
		text += " · 후속 작업 #" + strconv.FormatInt(a.FollowupTaskID, 10)
	}
	return text
}

// AccessRetryText는 현재 판정 근거 뒤의 관찰 없는 최근 시도 한 줄이다. 없으면 빈 문자열이다.
func (e DiagnosticEntry) AccessRetryText() string {
	v := e.LatestVerification
	if v == nil || v.Method != "e3/v1" || v.AccessRetry == nil {
		return ""
	}
	r := *v.AccessRetry
	state := "판정 없이 끝남"
	switch r.State {
	case "requested":
		state = "정책·조건 확인 대기"
	case "running":
		state = "후속 실행 진행 중"
	case "completed":
		state = "끝났지만 대상을 다시 보지 못함"
		if r.AccessResult != nil {
			state = "끝남 · " + accessResultLine(*r.AccessResult)
		}
	case "cancelled":
		if r.Reason == "user_cancelled" {
			state = "운영자가 취소함"
		}
	}
	return state + " · " + accessReasonLine(r.Reason) + " · " + r.where() + " — 비교 조회까지 관찰한 결과가 아니라 현재 판정을 바꾸지 않음"
}

// AccessPreviousText는 현재 판정 근거 앞의 마지막 결정 시도 한 줄이다. 없으면 빈 문자열이다.
func (e DiagnosticEntry) AccessPreviousText() string {
	v := e.LatestVerification
	if v == nil || v.Method != "e3/v1" || v.AccessPrevious == nil {
		return ""
	}
	p := *v.AccessPrevious
	verdict := "판단 불가 · 근거 부족"
	switch p.Verdict {
	case "confirmed":
		verdict = "확정 · 프로그램(E③)"
	case "negative":
		verdict = "정책상 허용 · 프로그램(E③)"
	}
	return verdict + " · " + accessReasonLine(p.Reason) + " · " + p.where() + " — 이후 재현 검증으로 현재 집계에서 제외"
}

// DiagnosticAccessClassCount는 분류별 원본 후보 수와 그중 프로그램 확정 수다.
type DiagnosticAccessClassCount struct {
	Label            string
	Total, Confirmed int
}

// DiagnosticFollowupOrigin은 이 작업이 어느 원본 후보의 후속 검토인지다. 판정은 원본 보고서의 그 후보 항목에 한 번만 센다.
type DiagnosticFollowupOrigin struct{ TaskID, CandidateID int64 }

// ProductFunctionResourceType은 기능 수준 비교(BFLA D1) E③ 판정 행의 자원 종류다(e3contract.FunctionResourceType과 같은 값).
const ProductFunctionResourceType = "function"

// AccessReviewVerification은 사용자가 고른 접근통제 후속 검토(e3/v1)의 프로그램 확정을 원본 후보에 투영한 검증 방법이다.
const AccessReviewVerification = "selected_access_review_e3"
