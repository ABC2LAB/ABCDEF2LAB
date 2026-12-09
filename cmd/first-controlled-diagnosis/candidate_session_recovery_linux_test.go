//go:build linux

package main

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/server"
)

func (f *sessionFixture) latest(id int64) (string, string) {
	f.t.Helper()
	var state, reason string
	if err := f.roles.installer.QueryRowContext(f.t.Context(), `SELECT process_state,reason FROM diagnostic_candidate_verification_events
		WHERE request_id=$1 ORDER BY step DESC LIMIT 1`, id).Scan(&state, &reason); err != nil {
		f.t.Fatal(err)
	}
	return state, reason
}

// planned는 세션을 라운드 1 계획 승인까지 진행하고 계획 digest와 승인 사건 id를 돌려준다.
func (f *sessionFixture) planned(key string, expires time.Time) (int64, string, int64) {
	f.t.Helper()
	id := f.request("llm/v2", key)
	f.mustEvent(f.roles.runtime, id, "checking_stored_evidence", 0, "", "", "")
	if err := f.hypothesis(f.roles.runtime, id, 1, 1, hypothesisJSON(1)); err != nil {
		f.t.Fatal(err)
	}
	review, err := f.review(f.roles.runtime, id, 1, 0, 1, "plan_round", 7)
	if err != nil {
		f.t.Fatal(err)
	}
	f.mustEvent(f.roles.runtime, id, "analysis_ready", 0, "", "", "")
	plan, err := f.plan(f.roles.api, id, 1, 1, review, expires)
	if err != nil {
		f.t.Fatal(err)
	}
	f.mustEvent(f.roles.api, id, "awaiting_approval", 1, "", "", "")
	if err := f.decide(f.roles.api, id, 1, plan, "approved", "operator-a"); err != nil {
		f.t.Fatal(err)
	}
	return id, plan, f.mustEvent(f.roles.api, id, "approved", 1, "", "approval-round-1", "")
}

// 재시작 복구를 설치 실행 역할로 돈다. 모델 호출 중·송신 중이던 세션은 다시 보내지 않고 실패로 끝내고 후속 task를 푼다. 실행
// 결속 전 승인이 만료됐으면 만료로 끝낸다. 아직 아무것도 보내지 않은 단계(요청됨, 운영자 답 뒤 재검토 전)만 다시 예약하고,
// 답을 기다리는 세션은 건드리지 않는다.
func TestCandidateSessionRecoveryInstalledRoles(t *testing.T) {
	f := newSessionFixture(t)
	runtime := f.roles.runtime

	requested := f.request("llm/v2", "session-recovery-requested")
	checking := f.request("llm/v2", "session-recovery-checking")
	f.mustEvent(runtime, checking, "checking_stored_evidence", 0, "", "", "")

	const question = "Is this endpoint meant to be public?"
	waiting := f.request("llm/v2", "session-recovery-waiting")
	answered := f.request("llm/v2", "session-recovery-answered")
	for _, id := range []int64{waiting, answered} {
		f.mustEvent(runtime, id, "checking_stored_evidence", 0, "", "", "")
		if err := f.hypothesis(runtime, id, 1, 1, hypothesisJSON(1, question)); err != nil {
			t.Fatal(err)
		}
		if _, err := f.review(runtime, id, 1, 0, 1, "await_operator", 7); err != nil {
			t.Fatal(err)
		}
		f.mustEvent(runtime, id, "analysis_ready", 0, "", "", "")
	}
	if err := f.answer(f.roles.api, answered, 1, 1, 1, question, "No.", "operator-a"); err != nil {
		t.Fatal(err)
	}

	running, runningPlan, runningApproval := f.planned("session-recovery-running", time.Now().Add(time.Hour))
	followup := f.followupTask()
	if err := f.execution(runtime, running, 1, followup, runningApproval, runningPlan, "run-session-recovery"); err != nil {
		t.Fatal(err)
	}
	f.mustEvent(runtime, running, "running", 1, "run-session-recovery", "", "")
	if _, err := f.roles.installer.ExecContext(t.Context(), `UPDATE tasks SET paused=false,queued=true WHERE id=$1`, followup); err != nil {
		t.Fatal(err)
	}
	expired, _, _ := f.planned("session-recovery-expired", time.Now().Add(2*time.Second))
	time.Sleep(2200 * time.Millisecond)

	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	// 실행 일꾼 없이 복구만 돈다: 다시 예약할 세션은 예약 실패 기록으로 드러나고 상태는 그대로다.
	if err := (&urlPreparationRuntime{}).recoverCandidateSessions(t.Context(), runtime); err != nil {
		t.Fatal(err)
	}
	log.SetOutput(os.Stderr)
	scheduled := func(id int64) bool {
		return strings.Contains(logs.String(), fmt.Sprintf("[candidate-session] request %d recovery schedule unavailable", id))
	}
	for _, tc := range []struct {
		id            int64
		state, reason string
		reschedule    bool
	}{
		{requested, "requested", "session_requested", true},
		{checking, "failed", server.CandidateSessionModelInterrupted, false},
		{waiting, "analysis_ready", "session_analysis_ready", false},
		{answered, "analysis_ready", "session_analysis_ready", true},
		{running, "failed", "candidate_execution_unavailable", false},
		{expired, "expired", "candidate_execution_timeout", false},
	} {
		state, reason := f.latest(tc.id)
		if state != tc.state || reason != tc.reason || scheduled(tc.id) != tc.reschedule {
			t.Errorf("request %d: %s/%s rescheduled=%v, want %s/%s rescheduled=%v", tc.id, state, reason, scheduled(tc.id), tc.state, tc.reason, tc.reschedule)
		}
	}
	var paused, queued bool
	if err := f.roles.installer.QueryRowContext(t.Context(), `SELECT paused,queued FROM tasks WHERE id=$1`, followup).Scan(&paused, &queued); err != nil ||
		!paused || queued {
		t.Fatalf("interrupted round task not released: paused=%v queued=%v %v", paused, queued, err)
	}
	// 두 번째 복구는 끝난 세션을 건드리지 않는다.
	if err := (&urlPreparationRuntime{}).recoverCandidateSessions(t.Context(), runtime); err != nil {
		t.Fatal(err)
	}
	if state, _ := f.latest(checking); state != "failed" {
		t.Fatalf("second recovery changed a finished session: %s", state)
	}
	f.roles.requireNoRoleFailures(t)
}
