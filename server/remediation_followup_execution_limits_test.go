package server

import (
	"errors"
	"testing"
	"time"
)

func TestFollowupExecutionBudget(t *testing.T) {
	for _, tc := range []struct {
		items, requests int
		valid           bool
	}{
		{0, 0, false}, {1, 10, true}, {8, 80, true}, {9, 0, false},
	} {
		budget, err := newFollowupExecutionBudget(tc.items, E3ConfirmationRequestTimeoutDefault)
		if (err == nil) != tc.valid || (tc.valid && (budget.MaxRequests != tc.requests || budget.ReservedTime != time.Duration(tc.requests)*E3ConfirmationRequestTimeoutDefault || budget.MaxModelMicros != 0)) {
			t.Fatalf("items=%d: budget=%+v err=%v", tc.items, budget, err)
		}
	}
	if _, err := newFollowupExecutionBudget(8, 0); !errors.Is(err, errFollowupExecutionBudget) {
		t.Fatalf("zero request timeout: %v", err)
	}
	if _, err := newFollowupExecutionBudget(8, time.Duration(1<<62)); !errors.Is(err, errFollowupExecutionBudget) {
		t.Fatalf("overflow request timeout: %v", err)
	}
}

func TestFollowupExecutionDeadline(t *testing.T) {
	now := time.Unix(1700000000, 0)
	budget, err := newFollowupExecutionBudget(1, E3ConfirmationRequestTimeoutDefault)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		approval time.Time
		lease    time.Time
		want     time.Time
		wantErr  bool
	}{
		{"reserve", now.Add(time.Hour), now.Add(time.Hour), now.Add(100 * time.Second), false},
		{"approval", now.Add(30 * time.Second), now.Add(time.Hour), now.Add(30 * time.Second), false},
		{"lease", now.Add(time.Hour), now.Add(20 * time.Second), now.Add(20 * time.Second), false},
		{"expired", now, now.Add(time.Hour), time.Time{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := budget.deadline(now, tc.approval, tc.lease)
			if (err != nil) != tc.wantErr || !got.Equal(tc.want) {
				t.Fatalf("deadline=%v err=%v; want %v err=%v", got, err, tc.want, tc.wantErr)
			}
		})
	}
	budget.ReservedTime++
	if _, err := budget.deadline(now, now.Add(time.Hour), now.Add(time.Hour)); !errors.Is(err, errFollowupExecutionBudget) {
		t.Fatalf("tampered reserve: %v", err)
	}
}
