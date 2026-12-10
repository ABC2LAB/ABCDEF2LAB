package db

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/followup"
	"github.com/Autumn-27/artex/oracle"
)

// 결과 표 검사는 followup 패키지의 결과 사유 목록과 같다(인증 없이 열림 이행점검의 새 사유 포함). 이미 설치된 표에도 바꿔 건
// 검사를 본다(시험 DB는 스키마를 다시 적용한 표다). 같은 검사를 가진 임시 표에 넣어 본다(실행 상태 결속 트리거는 따로 시험한다).
func TestRemediationFollowupResultCheckMatchesReasons(t *testing.T) {
	d := e3TestDB(t)
	tx, err := d.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(t.Context(), `CREATE TEMP TABLE followup_result_check (LIKE remediation_followup_execution_results INCLUDING CONSTRAINTS INCLUDING DEFAULTS) ON COMMIT DROP`); err != nil {
		t.Fatal(err)
	}
	insert := func(outcome, reason string) error {
		if _, err := tx.ExecContext(t.Context(), `SAVEPOINT row`); err != nil {
			t.Fatal(err)
		}
		_, err := tx.ExecContext(t.Context(), `INSERT INTO followup_result_check(request_id,position,outcome,reason,rule_version,evidence_digest,audit_refs) VALUES(1,1,$1,$2,'v1',$3,'[{"call_ref":"c","attempt_ref":"a"}]'::jsonb)`,
			outcome, reason, strings.Repeat("a", 64))
		if _, rbErr := tx.ExecContext(t.Context(), `ROLLBACK TO SAVEPOINT row`); rbErr != nil {
			t.Fatal(rbErr)
		}
		return err
	}
	for _, reason := range followup.ReproducedReasons {
		if err := insert(followup.Reproduced, reason); err != nil {
			t.Errorf("재현됨 %s 거절: %v", reason, err)
		}
		if insert(followup.Inconclusive, reason) == nil {
			t.Errorf("재현됨 사유 %s를 확인 못 함으로 받음", reason)
		}
	}
	for _, reason := range followup.InconclusiveReasons {
		if err := insert(followup.Inconclusive, reason); err != nil {
			t.Errorf("확인 못 함 %s 거절: %v", reason, err)
		}
		if insert(followup.Reproduced, reason) == nil {
			t.Errorf("확인 못 함 사유 %s를 재현됨으로 받음", reason)
		}
	}
	if insert(followup.Fixed, followup.ReasonAnonymousReadExposed) == nil || insert(followup.Reproduced, "anonymous_open_unknown") == nil {
		t.Error("목록 밖 사유를 받음")
	}
}

// 인증 없이 열림 이행점검의 재현됨 사유는 저장 검사(Go)도 받는다.
func TestCompleteRemediationFollowupAcceptsAnonymousReasons(t *testing.T) {
	d := e3TestDB(t)
	f := e3FixtureFor(t, d, oracle.Confirmed, true)
	// 실행 참조는 DB 전체에서 한 번만 쓰인다. 시험 DB를 다시 써도 겹치지 않게 시각을 붙인다.
	stamp := strconv.FormatInt(time.Now().UnixNano(), 36)
	for i, reason := range []string{followup.ReasonAnonymousReadExposed, followup.ReasonCrossReadExposedAfterAnonymousDenied} {
		run := "followup-anon-run-" + strconv.Itoa(i)
		verdict, err := d.RecordProductVerdict(t.Context(), productVerdictFor(f.taskID, run, "book", oracle.Confirmed))
		if err != nil {
			t.Fatal(err)
		}
		entry := "product-verdict-" + strconv.FormatInt(verdict.VerdictID, 10)
		source, err := LoadDiagnosticRemediationSource(t.Context(), d.DB, f.taskID, entry)
		if err != nil {
			t.Fatal(err)
		}
		record, err := d.SaveDiagnosticRemediation(t.Context(), f.taskID, entry, source.SourceDigest, nil)
		if err != nil {
			t.Fatal(err)
		}
		created, err := d.CreateRemediationFollowupRequest(t.Context(), f.taskID, "ARTEX", "synthetic-anon-"+strconv.Itoa(i),
			[]FollowupSelection{{RecordID: record.ID, EntryID: entry, OriginalDigest: record.Bundle.InputDigest}})
		if err != nil {
			t.Fatal(err)
		}
		plan := FollowupPlan{Digest: strings.Repeat("a", 64), ScopeDigest: strings.Repeat("b", 64),
			MaxRequests: 10, RequestTimeoutMS: 10000, ExpiresAt: time.Now().Add(time.Hour)}
		if err := d.PlanRemediationFollowup(t.Context(), created.ID, plan); err != nil {
			t.Fatal(err)
		}
		// 후속 실행 task 하나는 이행점검 하나만 돈다.
		other, err := d.CreateTask("followup run", "synthetic only", nil, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		approval := "approval-anon-" + strconv.Itoa(i)
		if err := d.AppendRemediationFollowupEvent(t.Context(), created.ID, "approved", "approved", approval, 0, ""); err != nil {
			t.Fatal(err)
		}
		if err := d.AppendRemediationFollowupEvent(t.Context(), created.ID, "running", "running", approval, other.ID, "run-anon-"+stamp+"-"+strconv.Itoa(i)); err != nil {
			t.Fatal(err)
		}
		result := FollowupResult{Position: 1, Outcome: followup.Reproduced, Reason: reason, RuleVersion: followup.Version,
			EvidenceDigest: strings.Repeat("c", 64), AuditRefs: []FollowupAuditRef{{CallRef: "call_synthetic", AttemptRef: "attempt_synthetic"}}}
		bad := result
		bad.Outcome = followup.Fixed
		if err := d.CompleteRemediationFollowup(t.Context(), created.ID, []FollowupResult{bad}); !errors.Is(err, ErrRemediationFollowupInput) {
			t.Fatalf("고쳐짐에 %s: %v", reason, err)
		}
		if err := d.CompleteRemediationFollowup(t.Context(), created.ID, []FollowupResult{result}); err != nil {
			t.Fatalf("%s: %v", reason, err)
		}
		read, err := d.RemediationFollowupRequest(t.Context(), f.taskID, "ARTEX", "synthetic-anon-"+strconv.Itoa(i))
		if err != nil || len(read.Results) != 1 || read.Results[0].Reason != reason || read.Results[0].Outcome != followup.Reproduced {
			t.Fatalf("저장된 결과 %+v err=%v", read.Results, err)
		}
	}
}
