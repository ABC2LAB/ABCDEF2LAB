//go:build linux

package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/server"
)

func TestProductFollowupOriginalAccountsAuthorityBinding(t *testing.T) {
	runsDir, policy := liveRunFixtureWith(t, nil, func(p *server.E2HTTPFilePolicy) {
		p.Auth.Accounts = append(p.Auth.Accounts, server.E2HTTPFileAuthAccount{
			Label: "tester-b", Credential: server.E2HTTPFilePin{File: "account-b.json", SHA256: strings.Repeat("f", 64)}})
	})
	binding := db.ProductBinding{JobRef: liveJob, RunRef: policy.RunRef, E2PolicyRef: policy.PolicyRef}
	read := func(task int64, b db.ProductBinding) (map[string]string, error) {
		t.Helper()
		return productFollowupOriginalAccounts(t.Context(), runsDir, task, b)
	}
	accounts, err := read(9, binding)
	if err != nil || accounts["tester-a"] != strings.Repeat("e", 64) || accounts["tester-b"] != strings.Repeat("f", 64) {
		t.Fatalf("bound original account revisions missing: %v", err)
	}
	if _, err := read(10, binding); err == nil {
		t.Fatal("other task read original account revisions")
	}
	changed := binding
	changed.E2PolicyRef = "other-policy"
	if _, err := read(9, changed); err == nil {
		t.Fatal("other E2 policy read original account revisions")
	}
	changed = binding
	changed.RunRef = "other-run"
	if _, err := read(9, changed); err == nil {
		t.Fatal("other E2 run read original account revisions")
	}
	if _, err := productFollowupOriginalAccounts(context.Background(), runsDir, 9,
		db.ProductBinding{JobRef: "../escape", RunRef: binding.RunRef, E2PolicyRef: binding.E2PolicyRef}); err == nil {
		t.Fatal("path traversal job accepted")
	}
	if err := os.WriteFile(filepath.Join(runsDir, liveJob, "authority.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := read(9, binding); err == nil {
		t.Fatal("broken authority accepted")
	}
}
