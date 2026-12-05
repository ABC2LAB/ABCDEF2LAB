package learnedlogin

import "testing"

func TestReplayFailureCounts(t *testing.T) {
	const identifier = "user-a"
	row := func(ref, outcome string) Row {
		return Row{Schema: RowSchema, RunRef: run, AttemptRef: ref, Identifier: identifier, Outcome: outcome}
	}
	pending := row("exploration-1", OutcomeUnconfirmed)
	lateSuccess := row("exploration-1", OutcomeSucceeded)
	lateFailure := row("exploration-1", OutcomeFailed)
	failed := []Row{row("diagnosis-2", OutcomeFailed), row("diagnosis-3", OutcomeFailed), row("diagnosis-4", OutcomeFailed)}
	laterSuccess := row("diagnosis-5", OutcomeSucceeded)
	refused := row("diagnosis-6", OutcomeNotSent)
	refused.Transport, refused.Refusal = TransportNotSent, string(ReasonAttemptsExhausted)
	recordedLimit := row("diagnosis-7", OutcomeUnknown)
	recordedLimit.ConsecutiveFailures = 3
	otherRun := refused
	otherRun.RunRef = "run-other"
	// 404·405 실패(endpoint_rejected)는 세지 않는다(모델 로그인 계약 §4·§5, 사용자 결정 2026-12-05).
	var rejected []Row
	for _, ref := range []string{"diagnosis-8", "diagnosis-9", "diagnosis-10", "diagnosis-11"} {
		r := row(ref, OutcomeFailed)
		r.EndpointRejected = true
		rejected = append(rejected, r)
	}

	for _, tc := range []struct {
		name           string
		rows           []Row
		count, guarded int
	}{
		{"늦게 확정된 실패를 한 번만 집계", []Row{pending, laterSuccess, lateFailure, lateFailure}, 1, 1},
		{"늦게 확정된 성공 뒤에도 기존 상한 유지", []Row{pending, failed[0], failed[1], failed[2], lateSuccess}, 0, 3},
		{"중간에 닿은 상한 유지", []Row{failed[0], failed[1], failed[2], laterSuccess}, 0, 3},
		{"기존 거부 기록 유지", []Row{refused, laterSuccess}, 0, 3},
		{"행에 저장된 상한 유지", []Row{recordedLimit, laterSuccess}, 0, 3},
		{"상한 미만에서도 전송 제한을 완화하지 않음", []Row{pending, failed[0], failed[1], lateSuccess}, 0, 2},
		{"다른 회차의 차단은 제외", []Row{otherRun, failed[0]}, 1, 1},
		{"404·405 실패는 세지 않음", rejected, 0, 0},
		{"404·405 실패는 앞 실패 수도 되돌리지 않음", []Row{failed[0], rejected[0], rejected[1], failed[1]}, 2, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			counts, guard := ReplayFailureCounts(tc.rows, run, 3)
			if counts[identifier] != tc.count || guard[identifier] != tc.guarded {
				t.Fatalf("기록 집계 %d, 차단 판단용 집계 %d, 기대 %d·%d", counts[identifier], guard[identifier], tc.count, tc.guarded)
			}
		})
	}
}

// 등록 안 된 아이디(라벨 없음·등록 비밀번호 아님)의 404·405 실패도 연속 실패에 세지 않고, 401은 센다(#1135 동찬 리뷰 P2).
// 판정기 Seed와 같은 규칙이다.
func TestReplayFailureCountsUnregisteredEndpointRejected(t *testing.T) {
	const identifier = "guest"
	row := func(ref string, status int) Row {
		r := Row{Schema: RowSchema, RunRef: run, AttemptRef: ref, Identifier: identifier, Transport: TransportSent, Outcome: OutcomeFailed, Status: status}
		r.EndpointRejected = status == 404 || status == 405
		return r
	}
	rows := []Row{row("exploration-1", 404), row("exploration-2", 405), row("diagnosis-3", 404), row("diagnosis-4", 404), row("diagnosis-5", 401)}
	counts, guard := ReplayFailureCounts(rows, run, 3)
	if counts[identifier] != 1 || guard[identifier] != 1 {
		t.Fatalf("기록 집계 %d, 차단 판단용 집계 %d, 기대 1·1", counts[identifier], guard[identifier])
	}
	if got := FailureCounts(rows, run)[identifier]; got != 1 {
		t.Fatalf("연속 실패 %d", got)
	}
}
