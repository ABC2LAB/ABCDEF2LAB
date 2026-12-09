package server

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/oracle"
	"github.com/Autumn-27/artex/report"
)

// 보이는 분류(결정안 unauthenticated-owner-data-decision §3·§7): 현재 판정 근거 시도의 오라클 사유에 인증 없이 열림 사유가 있으면
// 작업대 분류 칸(access_class)과 보고서 항목·집계가 BOLA가 아니라 anonymous_open으로 보인다. 결속 칸(실행 행 access_class)은
// 그대로 bola다(판정 전 비교 방식 기록).
func TestAccessClassShownAnonymousOpenPostgres(t *testing.T) {
	c := seedAccessReview(t, "confirmed")
	if page := c.history(t); page.AccessClass.Class != report.AccessClassBOLA {
		t.Fatalf("교차 계정 확정이 BOLA로 보이지 않음: %+v", page.AccessClass)
	}
	request := c.selectReview(t, "anonymous-open-1")
	_, _, run := c.startExecution(t, request)
	result := &report.DiagnosticAccessResult{OracleValue: "confirmed", TargetObserved: true, TargetSent: true,
		OracleReasons:  []string{"policy_deny_resolved", "read_subjects_member_verified", report.AccessAnonymousOpenReason},
		ProductReasons: []string{}}
	if err := FinishAccessReview(t.Context(), c.server.m.pg.DB, request, run, "completed", "confirmed", AccessReviewReasonConfirmed, result); err != nil {
		t.Fatal("인증 없이 열림 사유 결과를 저장하지 못함:", err)
	}
	page := c.history(t)
	if got := page.AccessClass; got.Class != report.AccessClassAnonymousOpen || got.DirectObjectReference || got.Source != report.AccessClassFromProgram ||
		got.ReadDirection == nil || got.ReadDirection.Direction != report.AccessReadDirectionDeclaration {
		t.Fatalf("작업대 분류 칸 = %+v %+v", got, got.ReadDirection)
	}
	var binding string
	if err := c.server.m.pg.QueryRowContext(t.Context(), `SELECT access_class FROM diagnostic_candidate_access_review_executions WHERE request_id=$1`, request).Scan(&binding); err != nil ||
		binding != report.AccessClassBOLA {
		t.Fatalf("결속 칸이 바뀜: %q err=%v", binding, err)
	}
	snap := c.snapshot(t, "anonymous-open")
	if shown := snap.entry.AccessShown(); shown == nil || shown.Class != report.AccessClassAnonymousOpen {
		t.Fatalf("보고서 항목 분류 = %+v", shown)
	}
	text := report.DiagnosticAccessClass{Class: report.AccessClassAnonymousOpen, Source: report.AccessClassFromProgram}.Text()
	bola := report.DiagnosticAccessClass{Class: report.AccessClassBOLA, DirectObjectReference: true, Source: report.AccessClassFromProgram}.Text()
	if !strings.Contains(snap.html, text) || strings.Contains(snap.html, bola) {
		t.Fatal("보고서 HTML이 인증 없이 열림 확정을 BOLA로 보임")
	}
}

// 제품 E③ 판정 행의 유형 집계도 그 행의 오라클 사유로 보이는 분류를 고른다: 저장된 사유가 보고서 입력까지 실려야 한다.
func TestProductConfirmedAnonymousOpenTypePostgres(t *testing.T) {
	s, fixture, _ := trafficEvidenceServer(t)
	finding, err := s.m.pg.GetFinding(fixture.FindingID)
	if err != nil || finding.TaskID == nil {
		t.Fatal("fixture finding is missing its task")
	}
	task := *finding.TaskID
	v := db.ProductVerdict{TaskID: task,
		Binding: db.ProductBinding{JobRef: productListJob, RunRef: "product-run-list", E2PolicyRef: "e2-policy-synthetic", GenerationRef: "generation-synthetic",
			InstanceRef: "instance-synthetic", Policy: db.ProductPolicySource{Ref: "declaration-" + productListJob,
				DigestSHA256: productListDeclaration(), TargetApprovalRevision: "revision-1"}},
		Checkpoint:   &db.ProductCheckpoint{JournalID: "journal-synthetic", Sequence: 12, MAC: strings.Repeat("c", 64)},
		ResourceType: "document", ResourceRef: "document:" + strings.Repeat("b", 64), ModelTag: "synthetic-model",
		Value: oracle.Confirmed, PolicyCheck: oracle.StateYes, IdentityCheck: oracle.StateYes, DataCheck: oracle.StateYes,
		OracleReasons:  []oracle.JudgeReason{oracle.ReasonPolicyDenyResolved, oracle.ReasonObjectAnonymousOwnerDataExposed},
		ProductReasons: []string{}, CandidateRefs: []string{"candidate-1"},
		Evidence:   []db.ProductEvidence{{CallRef: "call-document", AttemptID: "attempt-document", Sequence: 1}},
		ObservedAt: time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)}
	if out, err := s.m.pg.RecordProductVerdict(t.Context(), v); err != nil || !out.Created {
		t.Fatal("제품 판정 저장", err)
	}
	ctx := context.WithValue(t.Context(), diagnosticProductContextKey{}, diagnosticProductBinding{
		taskID: strconv.FormatInt(task, 10), jobID: productListJob, reader: fixedProductContext{productListContext(matchedProductSource(), nil)},
	})
	in, err := loadDiagnosticReport(ctx, s.m.pg, task, time.Now())
	if err != nil || len(in.ProductConfirmed) != 1 {
		t.Fatalf("제품 확정 판정 읽기: %d err=%v", len(in.ProductConfirmed), err)
	}
	prepared, err := report.PrepareDiagnostic(in)
	if err != nil {
		t.Fatal(err)
	}
	anonymous := report.DiagnosticAccessClass{Class: report.AccessClassAnonymousOpen}.Label()
	bola := report.DiagnosticAccessClass{Class: report.AccessClassBOLA, DirectObjectReference: true}.Label()
	if prepared.ByType["제품 접근통제 "+anonymous] != 1 || prepared.ByType["제품 접근통제 "+bola] != 0 {
		t.Fatalf("제품 확정 유형 집계 = %v", prepared.ByType)
	}
}
