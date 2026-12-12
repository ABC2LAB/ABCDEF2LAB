package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2host"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
)

// 근거 상한 = 실행 요청 수 N + E③ 확정 단계 최대치(2026-12-04). N=800이면 872. 제품 대상 요청 코드 상한(4000, 2026-12-12)도
// Host 최대치 안이다(4072 ≤ 4096).
func TestE2HTTPProofLimitFollowsRunRequests(t *testing.T) {
	// E③ 확정 단계 최대치: 확정 몫 요청 최대치(다시 로그인 5 + 신원 2 + 종류 16 × 4) + 첫 송신 전 head 1.
	if e2HTTPProofReserve != 72 || e2HTTPProofReserve < E3ConfirmationIdentityRequests+3*e3contract.MaxDeclarationTypes {
		t.Fatal("E③ 최대치", e2HTTPProofReserve)
	}
	for _, tc := range []struct {
		n    uint64
		want int
		ok   bool
	}{
		{800, 872, true},
		{1, 73, true},
		{diagnosisprep.MaxTargetRequests, diagnosisprep.MaxTargetRequests + 72, true},
		{uint64(e2host.MaxProofLimit - 72), e2host.MaxProofLimit, true},
		{uint64(e2host.MaxProofLimit - 71), 0, false},
		{0, 0, false},
	} {
		got, err := e2HTTPProofLimit(tc.n)
		if got != tc.want || (err == nil) != tc.ok {
			t.Fatalf("N=%d: %d %v", tc.n, got, err)
		}
	}
	// DB가 받는 상한 최대치는 Host가 실행을 열 때 받는 상한 최대치와 같다.
	if db.MaxSealCheckLimit != e2host.MaxProofLimit {
		t.Fatal("DB·Host 상한 최대치가 다름")
	}
}

// 근거 조회가 실행 상한으로 거절되면 진단 로그에 단계·내준 근거 수(상한)를 남긴다. 그 밖의 오류·성공은 남기지 않는다.
func TestE2HTTPProofLimitReachedLogged(t *testing.T) {
	logger, err := diagnosticlog.Create(t.TempDir(), "run", 1, "synthetic-run")
	if err != nil {
		t.Fatal(err)
	}
	ctx := diagnosticlog.With(t.Context(), logger)
	lease := &E2HTTPRunOptions{ProofLimit: 872}
	for _, err := range []error{nil, e2host.ErrNotReady, e2host.ErrUnavailable, e2host.ErrEventMissing} {
		e2HTTPProofLimitReached(ctx, lease, err, e2HTTPProofStageWorker)
	}
	for _, stage := range []string{e2HTTPProofStageWorker, e2HTTPProofStageCandidate, e2HTTPProofStageFollowup} {
		e2HTTPProofLimitReached(ctx, lease, fmt.Errorf("wrapped: %w", e2host.ErrProofLimit), stage)
	}
	if logger.Close() != nil {
		t.Fatal("로그 닫기")
	}
	raw, err := os.ReadFile(logger.Path())
	if err != nil {
		t.Fatal(err)
	}
	var stages []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var event diagnosticlog.Event
		if json.Unmarshal([]byte(line), &event) != nil {
			t.Fatal("진단 사건 모양")
		}
		if event.Event != e2HTTPProofLimitReachedEvent {
			continue
		}
		if event.Component != "server" || event.Status != "denied" || event.ReasonCode != "proof_limit" || event.Count != 872 {
			t.Fatalf("상한 도달 사건: %+v", event)
		}
		stages = append(stages, event.Stage)
	}
	if strings.Join(stages, ",") != "worker,candidate_verification,remediation_followup" {
		t.Fatal("상한 도달 사건 단계", stages)
	}
}

// N=800 회차 크기(근거 850개, 상한 872)의 봉인 확인을 DB에 남기고, 보고서·작업대 봉인 표시가 근거마다 같은 규칙으로
// 나온다: 목록에 있고 포함이면 "확인됨", 포함 실패(되감기)는 그 근거만 포함 실패, 목록에 없는 근거는 포함 실패.
func TestSealCheckLargeRunStoredAndDisplayed(t *testing.T) {
	s, _, _ := trafficEvidenceServer(t)
	pg := s.m.pg
	task := productListTask(t, pg)
	const limit, issued = 872, 850
	head := e2host.SealResult{Phase: "sealed", Limit: limit}
	head.Head.JournalID, head.Head.Sequence, head.Head.MAC = "journal-synthetic", 1800, strings.Repeat("e", 64)
	for i := range issued {
		head.Checks = append(head.Checks, e2host.SealCheck{Sequence: uint64(2 * (i + 1)), MAC: fmt.Sprintf("%064x", i+1), Included: i != 400})
	}
	if err := pg.RecordSealCheck(t.Context(), e2HTTPSealCheckRecord(E2HTTPSealCheck{TaskID: task, RunRef: "product-run-list", Result: head})); err != nil {
		t.Fatal("850개 봉인 확인 저장", err)
	}
	// 상한을 넘는 기록은 받지 않는다.
	over := head
	over.Limit = issued - 1
	if err := pg.RecordSealCheck(t.Context(), e2HTTPSealCheckRecord(E2HTTPSealCheck{TaskID: task, RunRef: "product-run-over", Result: over})); !errors.Is(err, db.ErrSealCheckInput) {
		t.Fatal("상한을 넘는 봉인 확인을 저장함", err)
	}
	seals, err := loadProductSealChecks(t.Context(), pg.DB, task, []string{"product-run-list"})
	if err != nil || seals["product-run-list"].record == nil || seals["product-run-list"].record.Limit != limit || len(seals["product-run-list"].record.Checks) != issued {
		t.Fatal("봉인 확인 읽기", err)
	}
	for name, tc := range map[string]struct {
		checkpoint db.ProductCheckpoint
		status     string
	}{
		"last issued":   {db.ProductCheckpoint{JournalID: "journal-synthetic", Sequence: 2 * issued, MAC: fmt.Sprintf("%064x", issued)}, productEvidenceSealConfirmed},
		"past old cap":  {db.ProductCheckpoint{JournalID: "journal-synthetic", Sequence: 2 * 200, MAC: fmt.Sprintf("%064x", 200)}, productEvidenceSealConfirmed},
		"rewound one":   {db.ProductCheckpoint{JournalID: "journal-synthetic", Sequence: 2 * 401, MAC: fmt.Sprintf("%064x", 401)}, productEvidenceSealInclusionFailed},
		"not in list":   {db.ProductCheckpoint{JournalID: "journal-synthetic", Sequence: 2 * 300, MAC: strings.Repeat("f", 64)}, productEvidenceSealInclusionFailed},
		"other journal": {db.ProductCheckpoint{JournalID: "journal-other", Sequence: 2, MAC: fmt.Sprintf("%064x", 1)}, productEvidenceSealInclusionFailed},
	} {
		cp := tc.checkpoint
		got, failed := productEvidenceSealFor(verdictDetailVerified{evidence: 1, checkpoint: &cp, runRef: "product-run-list"}, seals)
		if got == nil || got.Status != tc.status || failed != (tc.status == productEvidenceSealInclusionFailed) {
			t.Fatalf("%s: %+v %v", name, got, failed)
		}
	}
}
