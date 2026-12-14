package main

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Autumn-27/artex/claimverify"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/server"
)

// 세션 상한은 설정값이 설치 예산을 넘지 못하게 깎는다. 깎은 값이 최소 상한(모델 호출 2·60초)을 못 채우면 세션을 시작하지 않는다.
func TestCandidateSessionBudgetClampsToInstalledBudget(t *testing.T) {
	env := map[string]string{}
	old := candidateSessionLookup
	candidateSessionLookup = func(name string) (string, bool) { v, ok := env[name]; return v, ok }
	t.Cleanup(func() { candidateSessionLookup = old })

	installed := diagnosisprep.Budget{Requests: 4, ModelRequests: 3, DurationSeconds: 600}
	b, err := candidateSessionBudget(installed)
	if err != nil || b.MaxTargetRequests != 4 || b.MaxModelCalls != 3 || b.MaxDurationSeconds != 600 ||
		b.MaxRounds != claimverify.DefaultMaxRounds || b.MaxSameRequest != claimverify.DefaultMaxSameRequest {
		t.Fatalf("clamped budget: %+v %v", b, err)
	}
	env[claimverify.EnvMaxTargetRequests], env[claimverify.EnvMaxModelCalls] = "2", "2"
	if b, err := candidateSessionBudget(installed); err != nil || b.MaxTargetRequests != 2 || b.MaxModelCalls != 2 {
		t.Fatalf("configured budget below installation: %+v %v", b, err)
	}
	if _, err := candidateSessionBudget(diagnosisprep.Budget{Requests: 4, ModelRequests: 1, DurationSeconds: 600}); !errors.Is(err, claimverify.ErrBudgetConfig) {
		t.Fatalf("one model call cannot review a round: %v", err)
	}
	if _, err := candidateSessionBudget(diagnosisprep.Budget{Requests: 4, ModelRequests: 3, DurationSeconds: 30}); !errors.Is(err, claimverify.ErrBudgetConfig) {
		t.Fatalf("installation below minimum session time: %v", err)
	}
	env[claimverify.EnvMaxModelCalls] = "many"
	if _, err := candidateSessionBudget(installed); !errors.Is(err, claimverify.ErrBudgetConfig) {
		t.Fatalf("malformed setting accepted: %v", err)
	}
}

// 단계 하나의 모델 요청 예산은 둘(처음 + 429 뒤 한 번)이고, 세션 예약에 남은 요청이 그보다 적으면 그만큼, 없으면 시작하지 않는다.
func TestCandidateSessionStepRequestsBoundedByReservation(t *testing.T) {
	for left, want := range map[int64]int64{1: 1, 2: server.CandidateSessionStepModelRequests, 6: server.CandidateSessionStepModelRequests} {
		if got, err := candidateSessionStepRequests(left); err != nil || got != want {
			t.Fatalf("left %d: got %d %v, want %d", left, got, err, want)
		}
	}
	for _, left := range []int64{0, -1} {
		if _, err := candidateSessionStepRequests(left); !errors.Is(err, diagnosisprep.ErrCandidateBudget) {
			t.Fatalf("left %d started a step: %v", left, err)
		}
	}
}

func TestCandidateSessionStepFailureReasons(t *testing.T) {
	wrap := func(err error) error { return fmt.Errorf("step: %w", err) }
	for _, tc := range []struct {
		err, ctxErr error
		want        string
	}{
		{errors.New("x"), context.DeadlineExceeded, server.CandidateSessionModelTimeout},
		{wrap(server.ErrCandidateSessionOutput), context.Canceled, server.CandidateSessionModelInterrupted},
		{wrap(diagnosisprep.ErrCandidateBudget), nil, "budget_unavailable"},
		{wrap(claimverify.ErrBudgetConfig), nil, "budget_unavailable"},
		{wrap(server.ErrCandidateSessionOutput), nil, server.CandidateSessionOutputInvalid},
		{wrap(server.ErrCandidateSessionProposal), nil, server.CandidateSessionProposalRejected},
		{wrap(server.ErrCandidateSessionBoundary), nil, server.CandidateSessionScopeChanged},
		{wrap(server.ErrCandidateSession), nil, server.CandidateSessionStateUnavailable},
		{errors.New("provider refused"), nil, server.CandidateSessionModelUnavailable},
	} {
		if got := candidateSessionStepFailure(tc.err, tc.ctxErr); got != tc.want {
			t.Errorf("%v/%v: %s, want %s", tc.err, tc.ctxErr, got, tc.want)
		}
	}
}

func TestCandidateSessionAdmissionHonorsRemainingBudget(t *testing.T) {
	b := claimverify.DefaultBudget()
	b.MaxDurationSeconds = 60
	b.MaxTargetRequests = 2
	b.MaxModelCalls = 2
	for _, tc := range []struct {
		name    string
		usage   claimverify.Usage
		planned int
		want    time.Duration
	}{
		{"one second left", claimverify.Usage{ModelCalls: 1, ElapsedSeconds: 59}, 1, time.Second},
		{"time spent", claimverify.Usage{ModelCalls: 1, ElapsedSeconds: 60}, 1, 0},
		{"requests spent", claimverify.Usage{ModelCalls: 1, TargetRequests: 2}, 1, 0},
		{"review call spent", claimverify.Usage{ModelCalls: 2}, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := candidateSessionRoundAllowance(b, tc.usage, tc.planned); got != tc.want {
				t.Fatalf("round allowance = %s, want %s", got, tc.want)
			}
			if tc.usage.ElapsedSeconds >= b.MaxDurationSeconds && candidateSessionTimeLeft(b, tc.usage) != 0 {
				t.Fatal("model call allowed after active time cap")
			}
		})
	}
}
