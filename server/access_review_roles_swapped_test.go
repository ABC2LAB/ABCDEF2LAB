package server

import (
	"strconv"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/oracle"
	"github.com/Autumn-27/artex/report"
)

// 후보 162(민준 2026-12-09): 선언 방향(소유 tester-a·교차 tester-b)으로 시작한 읽기 기반 비교가 대상 응답의 소유자 칸을 보고
// 역할을 바꿨으면, 판정 정본의 read_roles_swapped 하나로 지도 주체·이행점검 방향·작업대 방향 칸·보고서 '비교한 계정 방향'이 모두
// 뒤집은 짝(소유 tester-b·교차 tester-a)을 본다. 실행 행은 실행 시작 때 값 그대로다. 바꾸지 않은 판정은 지금처럼 읽힌다.
func TestAccessReviewRolesSwappedPostgres(t *testing.T) {
	c := seedAccessReview(t, "confirmed")
	if p, err := loadAccessReviewPrincipals(t.Context(), c.server.m.pg.DB, c.followupTaskID); err != nil || p.swapped ||
		p.owner != "tester-a" || p.cross != "tester-b" {
		t.Fatalf("판정 전 주체: %+v %v", p, err)
	}
	// 같은 task의 바꾸지 않은 판정은 짝을 바꾸지 않는다.
	ref := "candidate-" + strconv.FormatInt(c.candidate, 10)
	c.recordReviewVerdictRoles(t, "document", oracle.Undecidable, []string{ref}, false)
	if p, err := loadAccessReviewPrincipals(t.Context(), c.server.m.pg.DB, c.followupTaskID); err != nil || p.swapped || p.owner != "tester-a" {
		t.Fatalf("바꾸지 않은 판정으로 주체가 바뀜: %+v %v", p, err)
	}
	swapped := c.recordReviewVerdictRoles(t, "note", oracle.Confirmed, []string{ref}, true)
	var raw string
	if err := c.server.m.pg.QueryRowContext(t.Context(), `SELECT convert_from(payload_canonical,'UTF8') FROM e3_oracle_verdicts WHERE id=$1`,
		swapped.VerdictID).Scan(&raw); err != nil || !strings.HasSuffix(raw, `,"read_roles_swapped":true}`) {
		t.Fatalf("정본에 바꿈 칸 없음: %s %v", raw, err)
	}
	// 판정 정본 검증(이행점검·지도가 쓰는 읽기)은 바꾼 판정도 받는다.
	if got, err := ReadFollowupProductVerdict(t.Context(), c.server.m.pg.DB, c.followupTaskID, swapped.VerdictID, c.jobID); err != nil || got.Value != oracle.Confirmed {
		t.Fatalf("바꾼 판정 정본 검증: %+v %v", got, err)
	}
	// 다른 후속 task(같은 후보의 다음 선택)는 이 판정과 상관없다: 바꿈 표시는 그 task의 판정에서만 읽는다.
	other, _, _ := c.startExecution(t, c.selectReview(t, "roles-swapped-other"))
	if p, err := loadAccessReviewPrincipals(t.Context(), c.server.m.pg.DB, other); err != nil || p.swapped || p.owner != "tester-a" {
		t.Fatalf("다른 후속 task가 바뀜: %+v %v", p, err)
	}
	p, err := loadAccessReviewPrincipals(t.Context(), c.server.m.pg.DB, c.followupTaskID)
	if err != nil || !p.present || p.broken || !p.swapped || p.direction != report.AccessReadDirectionDeclaration ||
		p.owner != "tester-b" || p.cross != "tester-a" {
		t.Fatalf("바꾼 주체: %+v %v", p, err)
	}
	if got, ok := p.apply(productMapSource()); !ok || got.OwnerAccountLabel != "tester-b" || got.CrossAccountLabel != "tester-a" {
		t.Fatalf("지도 주체: %+v %v", got, ok)
	}
	if d, found, err := ReadAccessReviewDirection(t.Context(), c.server.m.pg.DB, c.followupTaskID); err != nil || !found || !d.RolesSwapped ||
		d.Direction != report.AccessReadDirectionDeclaration || d.OwnerLabel != "tester-b" || d.CrossLabel != "tester-a" {
		t.Fatalf("이행점검 방향: %+v %v %v", d, found, err)
	}
	var owner, cross string
	if err := c.server.m.pg.QueryRowContext(t.Context(), `SELECT owner_account_label,cross_account_label FROM diagnostic_candidate_access_review_executions
WHERE followup_task_id=$1`, c.followupTaskID).Scan(&owner, &cross); err != nil || owner != "tester-a" || cross != "tester-b" {
		t.Fatalf("실행 행이 바뀜: %s %s %v", owner, cross, err)
	}
	if got := c.history(t).AccessClass.ReadDirection; got == nil || *got != (candidateAccessDirectionView{Direction: report.AccessReadDirectionDeclaration,
		OwnerAccountLabel: "tester-b", CrossAccountLabel: "tester-a", RolesSwapped: true}) {
		t.Fatalf("작업대 방향 칸: %+v", got)
	}
	snap := c.snapshot(t, "roles-swapped")
	want := "선언 방향 · 소유 계정 tester-b · 교차 계정 tester-a · 역할 바꿈(처음 소유로 본 tester-a 응답의 소유자가 tester-b)"
	if snap.entry.AccessReview == nil || !snap.entry.AccessReview.RolesSwapped || !strings.Contains(snap.html, report.NoMiddleDot(want)) {
		t.Fatalf("보고서 비교한 계정 방향: %+v", snap.entry.AccessReview)
	}
}
