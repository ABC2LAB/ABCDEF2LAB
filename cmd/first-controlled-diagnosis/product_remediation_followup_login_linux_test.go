//go:build linux

package main

import (
	"strings"
	"testing"
	"time"
)

func TestVerifiedFollowupLoginMethod(t *testing.T) {
	r, _, rec := learnedAccountTarget(t)
	id, revision := rec.Target.ID, rec.Target.Revision
	credential := credentialOf(r, id, "tester-a")
	when := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	selectMethod := func(label string, rev uint64, cred string) (string, string) {
		t.Helper()
		method, reason, err := r.verifiedFollowupLoginMethod(id, label, rev, cred)
		if err != nil {
			t.Fatalf("selection error: %v", err)
		}
		return method.Method.Path, reason
	}
	if path, reason := selectMethod("tester-a", revision, credential); path != "" || reason != "login_method_unverified" {
		t.Fatalf("no method: %q %q", path, reason)
	}
	if ok, err := r.recordLoginMethodLearned(id, "tester-a", revision, credential, learnedAt("/login", "run-job1", when), productLoginEvidenceObserved); !ok || err != nil {
		t.Fatalf("learn method: %v", err)
	}
	if path, reason := selectMethod("tester-a", revision, credential); path != "" || reason != "login_method_unverified" {
		t.Fatalf("learned without verified: %q %q", path, reason)
	}
	if ok, err := r.recordLoginMethodVerified(id, "tester-a", revision, credential, learnedMethod("/login").Digest(), "run-job2", "confirmation-1", when.Add(time.Hour)); !ok || err != nil {
		t.Fatalf("verify method: %v", err)
	}
	if path, reason := selectMethod("tester-a", revision, credential); path != "/login" || reason != "" {
		t.Fatalf("verified method: %q %q", path, reason)
	}
	if path, reason := selectMethod("tester-a", revision+1, credential); path != "" || reason != "account_changed" {
		t.Fatalf("target revision changed: %q %q", path, reason)
	}
	if path, reason := selectMethod("tester-a", revision, strings.Repeat("0", 64)); path != "" || reason != "account_changed" {
		t.Fatalf("credential changed: %q %q", path, reason)
	}
	if path, reason := selectMethod("tester-b", revision, credentialOf(r, id, "tester-b")); path != "" || reason != "login_method_unverified" {
		t.Fatalf("other account: %q %q", path, reason)
	}
	if ok, err := r.recordLoginMethodLearned(id, "tester-a", revision, credential, learnedAt("/new-login", "run-job3", when.Add(2*time.Hour)), productLoginEvidenceObserved); !ok || err != nil {
		t.Fatalf("change method: %v", err)
	}
	if path, reason := selectMethod("tester-a", revision, credential); path != "" || reason != "login_method_unverified" {
		t.Fatalf("new method is not verified: %q %q", path, reason)
	}
}
