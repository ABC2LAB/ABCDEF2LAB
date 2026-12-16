package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/oracle"
	"github.com/Autumn-27/artex/report"
)

// 팀 결정 2026-12-02(B): 접근통제 후속 검토는 대상을 실제로 다시 본 시도(결정 시도)만 현재 판정을 바꾼다. 관찰 없이 끝났거나
// 진행 중인 재시도는 앞선 판정을 지우지 않고 '그 뒤 재현 검증'으로 따로 보인다. 보고서 투영·작업대 분류·자동 이행점검 입력·후속
// 검토 지도가 같은 시도를 고르는지 한 후보의 시도 사슬로 본다.

type accessReviewSnapshot struct {
	entry     report.DiagnosticEntry
	confirmed int
	html      string
}

func (c confirmedAccessReview) snapshot(t *testing.T, stage string) accessReviewSnapshot {
	t.Helper()
	data, err := loadDiagnosticReport(t.Context(), c.server.m.pg, c.taskID, time.Now())
	if err != nil {
		t.Fatalf("%s: report: %v", stage, err)
	}
	prepared, err := report.PrepareDiagnostic(data)
	if err != nil {
		t.Fatalf("%s: prepare: %v", stage, err)
	}
	html, err := report.DiagnosticHTML(data)
	if err != nil {
		t.Fatalf("%s: html: %v", stage, err)
	}
	if _, err := report.DiagnosticDOCX(data); err != nil {
		t.Fatalf("%s: docx: %v", stage, err)
	}
	id := "candidate-" + strconv.FormatInt(c.candidate, 10)
	for _, e := range prepared.Entries {
		if e.ID == id {
			if e.LatestVerification == nil || e.LatestVerification.Method != AccessReviewMethod {
				t.Fatalf("%s: no e3/v1 projection: %+v", stage, e)
			}
			return accessReviewSnapshot{entry: e, confirmed: prepared.Confirmed, html: string(html)}
		}
	}
	t.Fatalf("%s: entry %s missing", stage, id)
	return accessReviewSnapshot{}
}

// mapFollowupTask는 후속 검토 지도 목록이 그 후보에 고른 후속 task다(없으면 0).
func (c confirmedAccessReview) mapFollowupTask(t *testing.T) int64 {
	t.Helper()
	rows, err := c.server.m.pg.QueryContext(t.Context(), productAccessMapFollowupsSQL, c.taskID, productAccessMapMaxFollowups+1)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var found int64
	for rows.Next() {
		var candidate, task int64
		var runRef string
		var at time.Time
		if err := rows.Scan(&candidate, &task, &runRef, &at); err != nil {
			t.Fatal(err)
		}
		if candidate == c.candidate {
			found = task
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return found
}

func (c confirmedAccessReview) history(t *testing.T) candidateVerificationPage {
	t.Helper()
	got := c.invoke(c.candidate, "")
	var page candidateVerificationPage
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &page) != nil || page.AccessClass == nil {
		t.Fatalf("history: status=%d body=%s", got.Code, got.Body.String())
	}
	return page
}

func (c confirmedAccessReview) accessClassSource(t *testing.T) string {
	t.Helper()
	return c.history(t).AccessClass.Source
}

// historyDecisive는 이력 응답이 화면에 주는 현재 판정 근거 시도 ID(전송 이름 access_decisive_id)를 본다.
func (c confirmedAccessReview) historyDecisive(t *testing.T, stage string, want int64) {
	t.Helper()
	got := c.invoke(c.candidate, "")
	var wire map[string]json.RawMessage
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &wire) != nil {
		t.Fatalf("%s: history status=%d", stage, got.Code)
	}
	if raw := wire["access_decisive_id"]; string(raw) != strconv.Quote(strconv.FormatInt(want, 10)) {
		t.Fatalf("%s: history access_decisive_id=%s want %d", stage, raw, want)
	}
}

func assertAccessDecisiveOmitted(t *testing.T, stage string, got *httptest.ResponseRecorder) {
	t.Helper()
	var wire map[string]json.RawMessage
	if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &wire) != nil {
		t.Fatalf("%s: history status=%d body=%s", stage, got.Code, got.Body.String())
	}
	if raw, present := wire["access_decisive_id"]; present {
		t.Fatalf("%s: unexpected access_decisive_id=%s", stage, raw)
	}
}

func TestAccessReviewDecisiveAttemptPostgres(t *testing.T) {
	c := seedAccessReview(t, "confirmed")
	pool := c.server.m.pg.DB
	ref := "candidate-" + strconv.FormatInt(c.candidate, 10)
	verdict := c.recordReviewVerdictKind(t, "note", oracle.Confirmed, []string{ref})
	resolves := func() bool {
		t.Helper()
		review, err := ResolveFollowupAccessReviewVerdict(t.Context(), pool, c.taskID, c.candidate)
		if errors.Is(err, ErrFollowupProductVerdictUnavailable) {
			return false
		}
		if err != nil || review.VerdictID != verdict.VerdictID || review.ReviewTask != c.followupTaskID {
			t.Fatalf("resolver: %+v err=%v", review, err)
		}
		return true
	}
	// keepsConfirmed는 관찰 없는 재시도 뒤에도 첫 확정이 현재 판정·이행점검 원본·지도 회차·분류 출처로 남는지 본다.
	keepsConfirmed := func(stage, retryState, retryReason string, retryTask int64) {
		t.Helper()
		got := c.snapshot(t, stage)
		e := got.entry
		if e.Outcome != "confirmed" || e.Verification != report.AccessReviewVerification || got.confirmed != 1 ||
			e.LatestVerification.State != "completed" || e.LatestVerification.Reason != AccessReviewReasonConfirmed ||
			e.AccessReview == nil || e.AccessReview.FollowupTaskID != c.followupTaskID || e.LatestVerification.AccessPrevious != nil {
			t.Fatalf("%s: confirmed verdict not kept: %+v latest=%+v", stage, e, e.LatestVerification)
		}
		r := e.LatestVerification.AccessRetry
		if r == nil || r.State != retryState || r.Reason != retryReason || r.FollowupTaskID != retryTask {
			t.Fatalf("%s: retry line: %+v", stage, r)
		}
		for _, text := range []string{"확정 · 프로그램(E③)", "그 뒤 재현 검증 (현재 판정 안 바꿈)", "현재 판정을 바꾸지 않음"} {
			if !strings.Contains(got.html, report.NoMiddleDot(text)) {
				t.Fatalf("%s: html lacks %q", stage, text)
			}
		}
		if !resolves() {
			t.Fatalf("%s: confirmed source dropped for the remediation follow-up", stage)
		}
		if task := c.mapFollowupTask(t); task != c.followupTaskID {
			t.Fatalf("%s: access map picked task %d", stage, task)
		}
		if source := c.accessClassSource(t); source != report.AccessClassFromProgram {
			t.Fatalf("%s: access class source %s", stage, source)
		}
		c.historyDecisive(t, stage, c.requestID)
	}
	finish := func(request int64, run, state, verdict, reason string) {
		t.Helper()
		if err := FinishAccessReview(t.Context(), pool, request, run, state, verdict, reason, testAccessResult(state, reason)); err != nil {
			t.Fatalf("finish %d %s/%s: %v", request, state, reason, err)
		}
	}

	// 1) 다시 고르기만 함(대기) → 2) 실행 중 → 실행 실패.
	r2 := c.selectReview(t, "decisive-2")
	keepsConfirmed("retry requested", "requested", "selected_by_user", 0)
	t2, _, run2 := c.startExecution(t, r2)
	keepsConfirmed("retry running", "running", "execution_started", t2)
	finish(r2, run2, "failed", "", AccessReviewReasonFailed)
	keepsConfirmed("retry failed", "failed", AccessReviewReasonFailed, t2)
	// 3) 실행을 열기 전에 끝남(리셋 확인 없음, 송신 0).
	r3 := c.selectReview(t, "decisive-3")
	if err := FailAccessReviewBeforeStart(t.Context(), pool, r3, "reset_confirmation_missing"); err != nil {
		t.Fatal(err)
	}
	keepsConfirmed("retry failed before start", "failed", "reset_confirmation_missing", 0)
	// 4) 끝났지만 확정 단계가 못 돎·후보가 선언과 안 이어짐·B 거부 뒤 신원 재확인 실패(#1103 리뷰 2026-12-05).
	for i, reason := range []string{AccessReviewReasonNotRun, AccessReviewReasonUnlinked, AccessReviewReasonRecheckSessionExpired,
		AccessReviewReasonRecheckUnverified} {
		r := c.selectReview(t, fmt.Sprintf("decisive-4-%d", i))
		task, _, run := c.startExecution(t, r)
		finish(r, run, "completed", "insufficient", reason)
		keepsConfirmed("retry "+reason, "completed", reason, task)
	}
	// 4b) 요청은 보냈지만 소유 회원 객체임을 확인하지 못해 B 비교까지 가지 못한 판단 불가(결정안 §5·§7.4): 사유는 e3_undecidable이어도
	// 완료 결과가 관찰 거짓이라 결정 시도가 아니다. 그 실제 사유가 보고서·이력에 실린다.
	r4b := c.selectReview(t, "decisive-4b")
	t4b, _, run4b := c.startExecution(t, r4b)
	sentOnly := &report.DiagnosticAccessResult{OracleValue: "undecidable", TargetSent: true,
		OracleReasons: []string{"read_subjects_member_verified", "object_ownership_unverified"}, ProductReasons: []string{}}
	if err := FinishAccessReview(t.Context(), pool, r4b, run4b, "completed", "insufficient", AccessReviewReasonUndecidable, sentOnly); err != nil {
		t.Fatal(err)
	}
	keepsConfirmed("retry sent but unobserved", "completed", AccessReviewReasonUndecidable, t4b)
	if got := c.snapshot(t, "retry sent but unobserved"); got.entry.LatestVerification.AccessRetry.AccessResult == nil ||
		!strings.Contains(got.html, "요청을 보냈지만 비교 조회까지 가지 못함") || !strings.Contains(got.html, "object_ownership_unverified") {
		t.Fatalf("unobserved result not rendered: %+v", got.entry.LatestVerification.AccessRetry)
	}
	var unobservedSeen bool
	for _, v := range c.history(t).Verifications {
		if v.ID == strconv.FormatInt(r4b, 10) {
			a := v.Latest.AccessResult
			unobservedSeen = a != nil && !a.TargetObserved && a.TargetSent && a.OracleValue == "undecidable" &&
				strings.Join(a.OracleReasons, ",") == "read_subjects_member_verified,object_ownership_unverified"
		}
	}
	if !unobservedSeen {
		t.Fatal("history lacks the unobserved access_result")
	}
	// 5) 운영자 취소.
	r5 := c.selectReview(t, "decisive-5")
	t5, _, run5 := c.startExecution(t, r5)
	finish(r5, run5, "cancelled", "", AccessReviewReasonUserCancelled)
	keepsConfirmed("retry cancelled", "cancelled", AccessReviewReasonUserCancelled, t5)

	// 6) 대상을 다시 보고 접근 거부 → 현재 판정이 바뀌고 첫 확정은 '이전 재현 검증 판정'으로 남는다.
	r6 := c.selectReview(t, "decisive-6")
	t6, _, run6 := c.startExecution(t, r6)
	finish(r6, run6, "completed", "insufficient", AccessReviewReasonAccessDenied)
	got := c.snapshot(t, "access denied")
	e := got.entry
	if e.Outcome != "review" || got.confirmed != 0 || e.LatestVerification.Reason != AccessReviewReasonAccessDenied ||
		e.AccessReview == nil || e.AccessReview.FollowupTaskID != t6 || e.LatestVerification.AccessRetry != nil {
		t.Fatalf("access denied not projected: %+v latest=%+v", e, e.LatestVerification)
	}
	if p := e.LatestVerification.AccessPrevious; p == nil || p.Verdict != "confirmed" || p.Reason != AccessReviewReasonConfirmed || p.FollowupTaskID != c.followupTaskID {
		t.Fatalf("previous decisive attempt: %+v", p)
	}
	if !strings.Contains(got.html, "이전 재현 검증 판정") || !strings.Contains(got.html, "이후 재현 검증으로 현재 집계에서 제외") {
		t.Fatal("html lacks the previous verdict line")
	}
	if resolves() {
		t.Fatal("remediation source kept after a newer observation")
	}
	if task := c.mapFollowupTask(t); task != t6 {
		t.Fatalf("access map after access denied: %d", task)
	}
	c.historyDecisive(t, "access denied", r6)
	// 7) 정상 허용 → 8) 그 뒤 시작 전 실패: 현재는 정상 허용, 앞 결정은 접근 거부, 최근은 실패.
	r7 := c.selectReview(t, "decisive-7")
	t7, _, run7 := c.startExecution(t, r7)
	finish(r7, run7, "completed", "negative", AccessReviewReasonAllowed)
	r8 := c.selectReview(t, "decisive-8")
	if err := FailAccessReviewBeforeStart(t.Context(), pool, r8, "target_not_approved"); err != nil {
		t.Fatal(err)
	}
	got = c.snapshot(t, "allowed then failed")
	e = got.entry
	if e.Outcome != "negative" || e.LatestVerification.Reason != AccessReviewReasonAllowed || e.AccessReview.FollowupTaskID != t7 ||
		e.LatestVerification.AccessRetry == nil || e.LatestVerification.AccessRetry.Reason != "target_not_approved" ||
		e.LatestVerification.AccessPrevious == nil || e.LatestVerification.AccessPrevious.Reason != AccessReviewReasonAccessDenied {
		t.Fatalf("allowed with retry and previous: %+v latest=%+v", e, e.LatestVerification)
	}
	if task := c.mapFollowupTask(t); task != t7 {
		t.Fatalf("access map after allowed: %d", task)
	}
	c.historyDecisive(t, "allowed then failed", r7)
}

// 판단 불가(대상을 봤지만 근거 부족)도 결정 시도다. 그 뒤 관찰 없는 재시도는 판단 불가를 '판정 없이 끝남'으로 바꾸지 않는다.
func TestAccessReviewUndecidableKeptAfterRetryPostgres(t *testing.T) {
	c := seedAccessReview(t, "insufficient")
	r := c.selectReview(t, "undecidable-2")
	if err := FailAccessReviewBeforeStart(t.Context(), c.server.m.pg.DB, r, "reset_confirmation_missing"); err != nil {
		t.Fatal(err)
	}
	got := c.snapshot(t, "undecidable then failed")
	e := got.entry
	if e.Outcome != "review" || e.AssessmentReason != AccessReviewReasonUndecidable || e.LatestVerification.State != "completed" ||
		e.LatestVerification.AccessRetry == nil || e.LatestVerification.AccessPrevious != nil || e.AccessStateText() != "판단 불가 · 근거 부족" {
		t.Fatalf("undecidable not kept: %+v latest=%+v", e, e.LatestVerification)
	}
	if task := c.mapFollowupTask(t); task != c.followupTaskID {
		t.Fatalf("access map: %d", task)
	}
	c.historyDecisive(t, "undecidable kept", c.requestID)
}

// 현재 판정에는 더 최근의 다른 방법 요청이 끼면 이전 e3/v1을 쓰지 않는다. 다만 현재 e3/v1 결정 시도가 다시 생기면
// before 조회는 방법이 섞인 이력을 건너 이전 결정 시도를 찾아 보고서의 이전 판정 줄에 싣는다.
func TestAccessReviewPreviousDecisionAcrossMethodPostgres(t *testing.T) {
	c := seedAccessReview(t, "confirmed")
	pool := c.server.m.pg.DB
	var llmID int64
	if err := pool.QueryRowContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_requests
		(task_id,candidate_id,original_run_ref,original_evidence_version,original_evidence_digest,requester,request_key,method)
		SELECT task_id,candidate_id,original_run_ref,original_evidence_version,original_evidence_digest,requester,
			'intervening-llm','llm/v1' FROM diagnostic_candidate_verification_requests WHERE id=$1 RETURNING id`, c.requestID).Scan(&llmID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_events
		(request_id,step,process_state,reason,sources,sources_digest,rule_version)
		VALUES($1,1,'requested','selected_by_user','[]'::json,$2,'selected/llm-v1')`, llmID, emptyAccessReviewSourcesDigest); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_events
		(request_id,step,process_state,reason,sources,sources_digest,rule_version)
		VALUES($1,2,'failed','analysis_unavailable','[]'::json,$2,'selected/llm-v1')`, llmID, emptyAccessReviewSourcesDigest); err != nil {
		t.Fatal(err)
	}
	if current, err := accessReviewDecisive(t.Context(), pool, c.taskID, c.candidate, 0); err != nil || current != 0 {
		t.Fatalf("other method must hide prior e3/v1: id=%d err=%v", current, err)
	}
	assertAccessDecisiveOmitted(t, "other method is latest", c.invoke(c.candidate, ""))
	var next int64
	if err := pool.QueryRowContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_requests
		(task_id,candidate_id,original_run_ref,original_evidence_version,original_evidence_digest,requester,request_key,method)
		SELECT task_id,candidate_id,original_run_ref,original_evidence_version,original_evidence_digest,requester,
			'after-intervening-llm','e3/v1' FROM diagnostic_candidate_verification_requests WHERE id=$1 RETURNING id`, c.requestID).Scan(&next); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_events
		(request_id,step,process_state,reason,sources,sources_digest,rule_version)
		VALUES($1,1,'requested','selected_by_user','[]'::json,$2,'selected/e3-v1')`, next, emptyAccessReviewSourcesDigest); err != nil {
		t.Fatal(err)
	}
	task, _, run := c.startExecution(t, next)
	if err := FinishAccessReview(t.Context(), pool, next, run, "completed", "insufficient", AccessReviewReasonAccessDenied, testAccessResult("completed", AccessReviewReasonAccessDenied)); err != nil {
		t.Fatal(err)
	}
	if current, err := accessReviewDecisive(t.Context(), pool, c.taskID, c.candidate, 0); err != nil || current != next {
		t.Fatalf("current e3/v1 decision: id=%d err=%v", current, err)
	}
	if previous, err := accessReviewDecisive(t.Context(), pool, c.taskID, c.candidate, next); err != nil || previous != c.requestID {
		t.Fatalf("previous decision across method: id=%d err=%v", previous, err)
	}
	got := c.snapshot(t, "decision after other method")
	if got.entry.AccessReview == nil || got.entry.AccessReview.FollowupTaskID != task ||
		got.entry.LatestVerification.AccessPrevious == nil || got.entry.LatestVerification.AccessPrevious.Reason != AccessReviewReasonConfirmed {
		t.Fatalf("previous decision not projected: %+v", got.entry.LatestVerification)
	}
}

// 결정 사유 목록은 Go(보고서 검증)와 DB 함수가 같다.
func TestAccessReviewDecisiveReasonsMatchSQL(t *testing.T) {
	want := []string{AccessReviewReasonConfirmed, AccessReviewReasonAllowed, AccessReviewReasonAccessDenied, AccessReviewReasonUndecidable}
	if strings.Join(report.AccessDecisiveReasons, ",") != strings.Join(want, ",") {
		t.Fatalf("report decisive reasons %v", report.AccessDecisiveReasons)
	}
	for _, reason := range []string{AccessReviewReasonNotRun, AccessReviewReasonUnlinked, AccessReviewReasonFailed, AccessReviewReasonInterrupted,
		AccessReviewReasonUserCancelled, AccessReviewReasonRecheckSessionExpired, AccessReviewReasonRecheckUnverified} {
		if report.AccessDecisive("completed", reason, nil) {
			t.Fatalf("%s counted as decisive", reason)
		}
	}
	if report.AccessDecisive("failed", AccessReviewReasonConfirmed, nil) {
		t.Fatal("non-completed attempt counted as decisive")
	}
	// 결정안 §5: 요청을 보냈지만 B 비교를 관찰하지 못한 e3_undecidable은 결과 기록으로 비결정 완료다(사유만으로 정하지 않는다).
	unobserved := &report.DiagnosticAccessResult{OracleValue: "undecidable", TargetSent: true, OracleReasons: []string{"object_ownership_unverified"}, ProductReasons: []string{}}
	if report.AccessDecisive("completed", AccessReviewReasonUndecidable, unobserved) {
		t.Fatal("unobserved undecidable counted as decisive")
	}
	if !report.AccessDecisive("completed", AccessReviewReasonUndecidable, nil) {
		t.Fatal("legacy undecidable without result no longer decisive")
	}
	sqlText := strings.Join(strings.Fields(candidateVerificationSchemaForTest(t)), " ")
	if !strings.Contains(sqlText, "e.reason IN ('e3_confirmed','e3_allowed','e3_access_denied','e3_undecidable') AND e.e3_target_observed IS NOT FALSE") {
		t.Fatal("DB decisive function differs from report.AccessDecisive")
	}
}

func candidateVerificationSchemaForTest(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "db", "diagnostic_candidate_verification.sql"))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// 결정안 §5 저장 규칙: 완료 결과는 저장소 트리거·제약이 다시 본다. 후보가 선언과 이어진 완료(e3_not_run·후보 미연결 말고)는 결과가
// 있어야 하고, 결과는 사유와 맞고 닫힌 모양이어야 하며 완료에만 있다. 관리 API 경로(FinishAccessReview)를 거치지 않은 직접 기록으로 본다.
func TestAccessReviewResultStorageRulesPostgres(t *testing.T) {
	c := seedAccessReview(t, "confirmed")
	pool := c.server.m.pg.DB
	request := c.selectReview(t, "result-rules")
	_, _, run := c.startExecution(t, request)
	insert := func(state string, verdict any, reason string, observed any, result any) error {
		_, err := pool.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_verification_events(request_id,step,process_state,verdict,reason,sources,sources_digest,rule_version,execution_ref,e3_target_observed,e3_result) VALUES($1,3,$2,$3,$4,'[]'::json,$5,$6,$7,$8,$9::jsonb)`,
			request, state, verdict, reason, emptyAccessReviewSourcesDigest, accessReviewRuleVersion, run, observed, result)
		return err
	}
	const sentOnly = `{"oracle_value":"undecidable","target_sent":true,"oracle_reasons":["object_ownership_unverified"],"product_reasons":[]}`
	for name, c := range map[string]struct {
		state         string
		verdict       any
		reason        string
		observed, res any
	}{
		"결과 없는 판단 불가":   {"completed", "insufficient", AccessReviewReasonUndecidable, nil, nil},
		"결과 없는 확정":      {"completed", "confirmed", AccessReviewReasonConfirmed, nil, nil},
		"관찰 없는 확정":      {"completed", "confirmed", AccessReviewReasonConfirmed, false, `{"oracle_value":"confirmed","target_sent":true,"oracle_reasons":[],"product_reasons":[]}`},
		"보내지 않은 관찰":     {"completed", "insufficient", AccessReviewReasonUndecidable, true, `{"oracle_value":"undecidable","target_sent":false,"oracle_reasons":[],"product_reasons":[]}`},
		"보낸 e3_not_run": {"completed", "insufficient", AccessReviewReasonNotRun, false, sentOnly},
		"덧붙은 칸":         {"completed", "insufficient", AccessReviewReasonUndecidable, false, `{"oracle_value":"undecidable","target_sent":true,"oracle_reasons":[],"product_reasons":[],"body":"x"}`},
		"사유 모양 틀림":      {"completed", "insufficient", AccessReviewReasonUndecidable, false, `{"oracle_value":"undecidable","target_sent":true,"oracle_reasons":["Bad Code"],"product_reasons":[]}`},
		"어휘 밖 오라클 사유":   {"completed", "insufficient", AccessReviewReasonUndecidable, false, `{"oracle_value":"undecidable","target_sent":true,"oracle_reasons":["invented_reason"],"product_reasons":[]}`},
		"어휘 밖 제품 사유":    {"completed", "insufficient", AccessReviewReasonUndecidable, false, `{"oracle_value":"undecidable","target_sent":true,"oracle_reasons":[],"product_reasons":["product_invented_reason"]}`},
		"사유 칸 바뀜":       {"completed", "insufficient", AccessReviewReasonUndecidable, false, `{"oracle_value":"undecidable","target_sent":true,"oracle_reasons":["product_identity_unverified"],"product_reasons":[]}`},
		"사유 중복":         {"completed", "insufficient", AccessReviewReasonUndecidable, false, `{"oracle_value":"undecidable","target_sent":true,"oracle_reasons":["object_ownership_unverified","object_ownership_unverified"],"product_reasons":[]}`},
		"관찰 칸만 있음":      {"completed", "insufficient", AccessReviewReasonUndecidable, false, nil},
		"완료 아닌 종료에 결과":  {"failed", nil, AccessReviewReasonFailed, false, sentOnly},
		"후보 미연결에 결과":    {"completed", "insufficient", AccessReviewReasonUnlinked, false, sentOnly},
	} {
		if err := insert(c.state, c.verdict, c.reason, c.observed, c.res); err == nil {
			t.Fatalf("%s: stored", name)
		}
	}
	// 대조: 같은 칸으로 맞는 결과는 받는다.
	if err := insert("completed", "insufficient", AccessReviewReasonUndecidable, false, sentOnly); err != nil {
		t.Fatalf("valid unobserved result rejected: %v", err)
	}
	var decisive any
	if err := pool.QueryRowContext(t.Context(), `SELECT diagnostic_candidate_access_review_decisive($1,$2,NULL)`, c.taskID, c.candidate).Scan(&decisive); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(decisive) != strconv.FormatInt(c.requestID, 10) {
		t.Fatalf("decisive moved to unobserved attempt: %v (first %d)", decisive, c.requestID)
	}
	var suspectedValid bool
	if err := pool.QueryRowContext(t.Context(), `SELECT diagnostic_candidate_access_review_result_valid(
		'e3_undecidable',true,'{"oracle_value":"suspected","target_sent":true,"oracle_reasons":["expected_access_unknown"],"product_reasons":[]}'::jsonb)`).Scan(&suspectedValid); err != nil || !suspectedValid {
		t.Fatalf("suspected oracle result rejected: %v valid=%v", err, suspectedValid)
	}
}
