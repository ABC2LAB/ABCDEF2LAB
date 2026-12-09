package followup

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/oracle"
)

// 결정안 docs/unauthenticated-owner-data-decision.md §3-6·§10 시험 6: 인증 없이 열림 확정의 이행점검(합성 입력).

func anonymousSource(t *testing.T) Source {
	t.Helper()
	src := readSource(t, "book", DirectionDeclaration, "acct-a", "acct-b", "/books/v1/quartz-atlas")
	src.OracleReasons = []oracle.JudgeReason{oracle.ReasonPolicyDenyResolved, oracle.ReasonReadRolesStatedVerified,
		oracle.ReasonObjectAnonymousOwnerDataExposed}
	return src
}

func anonymousPlan(t *testing.T) Plan {
	t.Helper()
	p, reason := Prepare(anonymousSource(t), readCurrent())
	if reason != "" {
		t.Fatal(reason)
	}
	return p
}

// 인증 없이 열림 확정은 읽기 기반 실행 기록이 있으면 세션 없는 조회를 더한 계획이 된다. 그 밖의 읽기 기반·표식 계획은 그 칸이 없고
// 직렬화 바이트도 그대로다. 실행 기록이 없으면 지금처럼 계획하지 않는다(시험 TestPrepareRefusals "anonymous open").
func TestPrepareAnonymousOpenAddsAnonymousRead(t *testing.T) {
	p := anonymousPlan(t)
	if !p.AnonymousRead || !p.ReadBased || p.Path != "/books/v1/quartz-atlas" || p.MaxRequests != MaxRequestsPerItem {
		t.Fatalf("인증 없이 열림 계획: %+v", p)
	}
	if plain := readPlan(t); plain.AnonymousRead {
		t.Fatalf("교차 확정 읽기 기반 계획에 세션 없는 조회: %+v", plain)
	}
	raw, err := json.Marshal(readPlan(t))
	if err != nil || strings.Contains(string(raw), "AnonymousRead") {
		t.Fatalf("세션 없는 조회 칸이 다른 계획 바이트에 들어감: %s %v", raw, err)
	}
	// 계획 거절은 세션 없는 조회 칸을 남기지 않는다.
	src := anonymousSource(t)
	src.ReadBased.ObjectPaths = nil
	if p, reason := Prepare(src, readCurrent()); reason == "" || p.AnonymousRead {
		t.Fatalf("거절된 계획: %q %+v", reason, p)
	}
}

// 시험 6: 세션 없음 막힘 + 교차 막힘 + 소유 읽힘 → 고쳐짐, 세션 없음 열림 → 재현됨, 세션 없음 막힘 + 교차 열림 → 재현됨 + 새 사유,
// 소유 조회 실패 → 확인 못 함.
func TestJudgeAnonymousOpen(t *testing.T) {
	plan := anonymousPlan(t)
	recheck := Identity{Step: okStep(200), Matches: true}
	denied := func(status int) Read { return Read{Step: okStep(status), Normal: oracle.StateNo} }
	exposed := Read{Step: okStep(200), Normal: oracle.StateYes, FieldPresent: true, FieldDigest: "digest-owner-data", OwnerMatches: true}
	anon := func(r Read) *Read { return &r }
	for name, tc := range map[string]struct {
		edit            func(*Evidence)
		outcome, reason string
	}{
		"anonymous 401, cross 403": {func(e *Evidence) {
			e.Anonymous, e.Cross, e.CrossRecheck = anon(denied(401)), denied(403), &recheck
		}, Fixed, ReasonCrossReadDenied},
		"anonymous 404, cross 404": {func(e *Evidence) {
			e.Anonymous, e.Cross, e.CrossRecheck = anon(denied(404)), denied(404), &recheck
		}, Fixed, ReasonCrossReadDenied},
		"anonymous still reads owner data": {func(e *Evidence) { e.Anonymous = anon(exposed) }, Reproduced, ReasonAnonymousReadExposed},
		// 교차가 막혀도 세션 없는 조회가 열려 있으면 고쳐짐이 아니다.
		"anonymous reads, cross denied": {func(e *Evidence) {
			e.Anonymous, e.Cross, e.CrossRecheck = anon(exposed), denied(403), &recheck
		}, Reproduced, ReasonAnonymousReadExposed},
		"anonymous denied, cross reads": {func(e *Evidence) {
			e.Anonymous, e.Cross = anon(denied(401)), exposed
		}, Reproduced, ReasonCrossReadExposedAfterAnonymousDenied},
		// 소유 계정 조회가 실패하면 세션 없음·교차가 다 막혀도 확인 못 함이다.
		"owner 404": {func(e *Evidence) {
			e.Owner, e.Anonymous, e.Cross, e.CrossRecheck = denied(404), anon(denied(401)), denied(403), &recheck
		}, Inconclusive, ReasonObjectMissing},
		"owner 403": {func(e *Evidence) {
			e.Owner, e.Anonymous, e.Cross, e.CrossRecheck = denied(403), anon(denied(401)), denied(403), &recheck
		}, Inconclusive, ReasonOwnerReadFailed},
		// 세션 없는 조회를 못 봤으면 교차가 막혀도 고쳐짐이 아니다.
		"anonymous missing": {func(e *Evidence) {
			e.Anonymous, e.Cross, e.CrossRecheck = nil, denied(403), &recheck
		}, Inconclusive, ReasonRequestNotSent},
		"anonymous not sent": {func(e *Evidence) {
			e.Anonymous, e.Cross, e.CrossRecheck = anon(Read{}), denied(403), &recheck
		}, Inconclusive, ReasonRequestNotSent},
		"anonymous 500": {func(e *Evidence) {
			e.Anonymous, e.Cross, e.CrossRecheck = anon(Read{Step: okStep(500)}), denied(403), &recheck
		}, Inconclusive, ReasonTargetError},
		"anonymous audit incomplete": {func(e *Evidence) {
			r := denied(401)
			r.AuditComplete = false
			e.Anonymous, e.Cross, e.CrossRecheck = &r, denied(403), &recheck
		}, Inconclusive, ReasonAuditIncomplete},
		// 세션 없는 2xx가 소유자 전용 데이터를 주지 않았다(공개용 요약·다른 값·소유자 칸 다름): 막힌 것도 아니다.
		"anonymous 200 summary": {func(e *Evidence) {
			e.Anonymous, e.Cross, e.CrossRecheck = anon(Read{Step: okStep(200), Normal: oracle.StateYes, OwnerMatches: true}), denied(403), &recheck
		}, Inconclusive, ReasonAnonymousResponseAmbiguous},
		"anonymous 200 other data": {func(e *Evidence) {
			r := exposed
			r.FieldDigest = "digest-other"
			e.Anonymous, e.Cross, e.CrossRecheck = &r, denied(403), &recheck
		}, Inconclusive, ReasonAnonymousResponseAmbiguous},
		"anonymous 200 other owner": {func(e *Evidence) {
			r := exposed
			r.OwnerMatches = false
			e.Anonymous, e.Cross, e.CrossRecheck = &r, denied(403), &recheck
		}, Inconclusive, ReasonAnonymousResponseAmbiguous},
		"anonymous 200 not normal": {func(e *Evidence) {
			r := exposed
			r.Normal = oracle.StateNo
			e.Anonymous, e.Cross, e.CrossRecheck = &r, denied(403), &recheck
		}, Inconclusive, ReasonAnonymousResponseAmbiguous},
		"anonymous redirect": {func(e *Evidence) {
			e.Anonymous, e.Cross, e.CrossRecheck = anon(Read{Step: okStep(302)}), denied(403), &recheck
		}, Inconclusive, ReasonAnonymousResponseAmbiguous},
		// 예산이 모자라 일부를 못 보냈으면 고쳐짐으로 가지 않는다(조치 하나 10건, 여유 없음).
		"budget exhausted": {func(e *Evidence) {
			e.BudgetExhausted = true
			e.Anonymous, e.Cross, e.CrossRecheck = anon(denied(401)), denied(403), &recheck
		}, Inconclusive, ReasonBudgetExhausted},
		"anonymous denied, cross denied without recheck": {func(e *Evidence) {
			e.Anonymous, e.Cross, e.CrossRecheck = anon(denied(401)), denied(403), nil
		}, Inconclusive, ReasonAccountIdentityUnverified},
	} {
		t.Run(name, func(t *testing.T) {
			e := readEvidence()
			tc.edit(&e)
			if got := Judge(plan, e); got.Outcome != tc.outcome || got.Reason != tc.reason || got.Version != Version {
				t.Fatalf("판정 %+v, 기대 %s/%s", got, tc.outcome, tc.reason)
			}
		})
	}
	// 세션 없는 조회 계획이 읽기 기반이 아니면 판정하지 않는다.
	broken := plan
	broken.ReadBased, broken.MarkerField = false, "secret"
	e := readEvidence()
	e.Anonymous, e.Cross, e.CrossRecheck = anon(denied(401)), denied(403), &recheck
	if got := Judge(broken, e); got.Outcome != Inconclusive || got.Reason != ReasonOriginalRequestUnavailable {
		t.Fatalf("표식 모양 세션 없는 조회 계획: %+v", got)
	}
	// 교차 확정 계획은 세션 없는 조회 사실을 보지 않는다(지금 판정 그대로).
	plain := readPlan(t)
	e = readEvidence()
	e.Anonymous, e.Cross, e.CrossRecheck = anon(exposed), denied(403), &recheck
	if got := Judge(plain, e); got.Outcome != Fixed || got.Reason != ReasonCrossReadDenied {
		t.Fatalf("교차 확정 계획 판정이 바뀜: %+v", got)
	}
}

// 새 사유는 결과 목록에 들어가고 서로·기존 사유와 겹치지 않는다(저장 검사·DB CHECK·화면 문구가 이 목록을 따른다).
func TestAnonymousFollowupReasonsListed(t *testing.T) {
	for _, r := range []string{ReasonAnonymousReadExposed, ReasonCrossReadExposedAfterAnonymousDenied} {
		if !slices.Contains(ReproducedReasons, r) || slices.Contains(InconclusiveReasons, r) {
			t.Errorf("재현됨 사유 %s", r)
		}
	}
	if !slices.Contains(InconclusiveReasons, ReasonAnonymousResponseAmbiguous) || slices.Contains(ReproducedReasons, ReasonAnonymousResponseAmbiguous) {
		t.Error("anonymous_response_ambiguous는 확인 못 함 사유")
	}
	if !slices.Contains(ReproducedReasons, ReasonCrossReadExposed) || len(ReproducedReasons) != 3 {
		t.Fatalf("재현됨 사유 목록: %v", ReproducedReasons)
	}
}
