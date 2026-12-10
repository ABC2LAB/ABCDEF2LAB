//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2config"
	"github.com/Autumn-27/artex/server"
)

// 이행점검 계획은 원본 자료가 없어 뒤에서 거절되더라도, 그 전에 검증 전용 계정을
// 포함하는 프로그램 결속을 만든다. 모델 결속으로 바꾸면 발급 정책의 tester-b가 빠진다.
func TestPrepareProductFollowupBindsVerificationOnlyAccount(t *testing.T) {
	roles := newProductRoleDB(t, "followup_program_binding")
	profileID, err := roles.installer.SaveProfile(&db.LLMProfile{Name: "followup-program-binding", Format: "openai", BaseURL: "http://127.0.0.1:1/v1", Model: "synthetic-model"})
	if err != nil {
		t.Fatal(err)
	}
	x := newAccessReviewExecFixture(t, roles, profileID, true)
	if _, err := x.registry.setAccountVerificationOnly("ARTEX", x.target.ID, "tester-b"); err != nil {
		t.Fatal(err)
	}
	row, err := roles.installer.CreateTask("followup binding source", "synthetic", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = roles.installer.DeleteTask(row.ID) })
	job := x.job
	job.TaskID = strconv.FormatInt(row.ID, 10)
	x.endpoint.jobs[job.TaskID] = job
	request := db.FollowupRequest{ID: 1, SourceTask: row.ID, Requester: "ARTEX", Latest: db.FollowupEvent{State: "requested"},
		Items: []db.FollowupSelection{{RecordID: 1, EntryID: "missing-verdict", OriginalDigest: "missing"}}}
	_, reason := x.b.prepareProductFollowup(t.Context(), roles.installer.DB, request)
	if reason == "" {
		t.Fatal("missing original verdict unexpectedly produced a plan")
	}
	root := filepath.Join(x.b.config.StateDir, "bindings")
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 {
		t.Fatalf("program binding not created: entries=%v err=%v reason=%s", entries, err, reason)
	}
	raw, err := os.ReadFile(filepath.Join(root, entries[0].Name(), "policy.json"))
	if err != nil {
		t.Fatal(err)
	}
	var policy server.E2HTTPFilePolicy
	if err := e2config.StrictJSON(raw, &policy); err != nil {
		t.Fatal(err)
	}
	labels := map[string]bool{}
	if policy.Auth != nil {
		for _, account := range policy.Auth.Accounts {
			labels[account.Label] = true
		}
	}
	if len(labels) != 2 || !labels["tester-a"] || !labels["tester-b"] {
		t.Fatalf("followup plan used model binding: accounts=%v reason=%s", labels, reason)
	}
}

// 실행 단계는 승인 뒤 원본을 다시 확인하며 프로그램 결속을 새로 연다.
// 이 자리를 모델 결속으로 바꾸면 검증 전용 계정이 실행 정책에서 빠진다.
func TestLoadProductFollowupExecutionBindsVerificationOnlyAccount(t *testing.T) {
	roles := newProductRoleDB(t, "followup_execution_program_binding")
	profileID, err := roles.installer.SaveProfile(&db.LLMProfile{Name: "followup-execution-program-binding", Format: "openai", BaseURL: "http://127.0.0.1:1/v1", Model: "synthetic-model"})
	if err != nil {
		t.Fatal(err)
	}
	x := newAccessReviewExecFixture(t, roles, profileID, true)
	if _, err := x.registry.setAccountVerificationOnly("ARTEX", x.target.ID, "tester-b"); err != nil {
		t.Fatal(err)
	}
	row, err := roles.installer.CreateTask("followup execution source", "synthetic", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = roles.installer.DeleteTask(row.ID) })
	job := x.job
	job.TaskID = strconv.FormatInt(row.ID, 10)
	x.endpoint.jobs[job.TaskID] = job
	loaded, err := x.b.loadProductFollowupExecution(t.Context(), row.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer loaded.clearMaterials()
	labels := map[string]bool{}
	if loaded.policy.Auth != nil {
		for _, account := range loaded.policy.Auth.Accounts {
			labels[account.Label] = true
		}
	}
	if len(labels) != 2 || !labels["tester-a"] || !labels["tester-b"] {
		t.Fatalf("followup execution used model binding: %v", labels)
	}
}
