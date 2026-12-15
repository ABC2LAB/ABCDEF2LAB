//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Autumn-27/artex/diagnosisprep"
)

// 점검 단위 시험 계정 자격 시험(사용자 결정 2026-12-15, product_credential_end.go): 점검의 재현 · 검증까지 같은 자격을 쓰고,
// 같은 대상에 새 점검을 만들 때 이전 점검 자격을 지운다.

// accountJournalBytes는 계정 저널 파일(자격 보호 파일 디렉터리 제외)을 이어 붙인 바이트다.
func accountJournalBytes(t *testing.T, cfg urlPreparationInstallation) []byte {
	t.Helper()
	root, err := productTargetDirectory(cfg.StateDir)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "accounts")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []byte
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, raw...)
	}
	return out
}

func readRounds(t *testing.T, cfg urlPreparationInstallation) []credentialRound {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(cfg.StateDir, credentialRoundFileName))
	if err != nil {
		t.Fatal(err)
	}
	var file credentialRoundFile
	if err := json.Unmarshal(raw, &file); err != nil || file.Format != credentialRoundFormat {
		t.Fatalf("round file: %v %s", err, raw)
	}
	return file.Rounds
}

// seedInspectionAccounts는 일반 회원 두 계정과 검증 전용 관리자 계정에 자격을 넣는다.
func seedInspectionAccounts(t *testing.T, runtime *productRuntime, target diagnosisprep.ProductTarget) {
	t.Helper()
	r := runtime.targets
	for _, label := range []string{"tester-a", "tester-b", "admin-c"} {
		if _, err := r.registerAccount("ARTEX", target.ID, label); err != nil {
			t.Fatal(err)
		}
		if _, err := r.setAccountCredential("ARTEX", target.ID, label, diagnosisprep.AccountCredential{Username: "user-" + label, Password: "secret-pass-" + label}); err != nil {
			t.Fatal(err)
		}
		role := "member"
		if label == "admin-c" {
			role = "admin"
			if _, err := r.setAccountVerificationOnly("ARTEX", target.ID, label); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := r.setAccountRole("ARTEX", target.ID, label, role); err != nil {
			t.Fatal(err)
		}
	}
}

// listedAccounts는 제품 제어 경로(화면이 읽는 계정 목록)로 계정을 읽는다. 응답은 계약 검사를 통과해야 한다.
func listedAccounts(t *testing.T, runtime *productRuntime, targetID string) map[string]diagnosisprep.ProductAccount {
	t.Helper()
	req := diagnosisprep.Request{Version: diagnosisprep.Version, RequestID: "product-control", Principal: "ARTEX", Command: diagnosisprep.ProductControl,
		Product: &diagnosisprep.ProductRequest{Operation: "accounts", TargetID: targetID}}
	resp, err := productPreparationEndpoint{product: runtime}.Call(t.Context(), req)
	if err != nil || resp.Error != "" || diagnosisprep.ValidateResponse(req, resp) != nil || resp.Product == nil || resp.Product.Reason != "" {
		t.Fatalf("accounts: %v %+v", err, resp)
	}
	out := map[string]diagnosisprep.ProductAccount{}
	for _, a := range resp.Product.Accounts {
		out[a.Label] = a
	}
	return out
}

func boundLabels(accounts []productRunAccount) map[string]bool {
	out := map[string]bool{}
	for _, a := range accounts {
		out[a.Label] = true
	}
	return out
}

// 최초 회차가 시작되면 결속을 고를 때 본 저장 자격(검증 전용 포함)을 그 점검의 자격으로 적는다. 회차가 끝나도 지우지 않아 재현 ·
// 검증이 같은 자격으로 결속한다. 같은 대상에 새 점검을 만들면 아직 그대로인 이전 점검 자격만 지운다(시스템 철회 줄, 값 없음, 역할
// 재확인, 결속 사본 삭제). 그 사이 다시 넣은 자격은 남는다. 대상에 도는 실행이 있으면 그 실행을 멈추지 않게 바로 지우지 않고
// 물려서 새 점검이 고르지 않게 하고, 대상의 마지막 실행이 풀릴 때 지운다.
func TestInspectionCredentialsKeptUntilNewInspection(t *testing.T) {
	runtime, cfg, target, input := accountRunFixture(t)
	r := runtime.targets
	seedInspectionAccounts(t, runtime, target)
	for label, a := range listedAccounts(t, runtime, target.ID) {
		if !a.CredentialConfigured || a.CredentialUsedByInspection {
			t.Fatalf("%s before the first run: %+v", label, a)
		}
	}
	loaded, err := runtime.load("ARTEX", input, false, "")
	if err != nil {
		t.Fatal(err)
	}
	defer loaded.clearMaterials()
	if got := boundLabels(loaded.productAccounts); len(got) != 2 || !got["tester-a"] || !got["tester-b"] {
		t.Fatalf("main run bound: %v", got)
	}
	release, refusal := runtime.attachRun(t.Context(), *loaded.productTarget, "job-one", cfg.RunsDir, loaded.inspectionCredentials, func() {})
	if refusal != "" {
		t.Fatal(refusal)
	}
	if rounds := readRounds(t, cfg); len(rounds) != 3 || rounds[0].Job != "job-one" || rounds[0].Target != target.ID {
		t.Fatalf("rounds after the main run started: %+v", rounds)
	}
	if raw, _ := os.ReadFile(filepath.Join(cfg.StateDir, credentialRoundFileName)); bytes.Contains(raw, []byte("secret-pass")) || bytes.Contains(raw, []byte("user-")) {
		t.Fatal("round file holds a credential value")
	}
	for label, a := range listedAccounts(t, runtime, target.ID) {
		if !a.CredentialConfigured || !a.CredentialUsedByInspection {
			t.Fatalf("%s while the inspection runs: %+v", label, a)
		}
	}
	journal := accountJournalBytes(t, cfg)
	release()
	if !bytes.Equal(journal, accountJournalBytes(t, cfg)) {
		t.Fatal("run end wrote the account journal")
	}
	// 재현 · 검증(모델 없는 프로그램 실행 포함)은 같은 자격을 결속한다.
	followUp, err := runtime.loadProgram("ARTEX", input)
	if err != nil {
		t.Fatal(err)
	}
	if got := boundLabels(followUp.productAccounts); len(got) != 3 {
		t.Fatalf("follow-up after the main run bound: %v", got)
	}
	followUp.clearMaterials()
	// 운영자가 다음 점검용으로 tester-a만 다시 넣었다.
	if _, err := r.setAccountCredential("ARTEX", target.ID, "tester-a", diagnosisprep.AccountCredential{Username: "user-next", Password: "secret-pass-next"}); err != nil {
		t.Fatal(err)
	}
	listed := listedAccounts(t, runtime, target.ID)
	if listed["tester-a"].CredentialUsedByInspection || !listed["tester-b"].CredentialUsedByInspection || !listed["admin-c"].CredentialUsedByInspection {
		t.Fatalf("flags after re-entering tester-a: %+v", listed)
	}
	backend := &urlPreparationRuntime{product: runtime}
	// 이전 점검의 재현 · 검증이 아직 돌면 새 점검을 만들어도 지우지 않는다.
	review, err := runtime.attach(*loaded.productTarget, "job-review", func() {})
	if err != nil {
		t.Fatal(err)
	}
	journal = accountJournalBytes(t, cfg)
	if err := backend.PrepareNewInspection(t.Context(), "ARTEX", input); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(journal, accountJournalBytes(t, cfg)) || !accountByLabel(t, r, target.ID, "tester-b").CredentialConfigured {
		t.Fatal("new inspection cleared credentials while a run on the target was active")
	}
	// 물린 이전 점검 자격은 새 점검을 포함한 어떤 새 결속도 고르지 않는다.
	during, err := runtime.load("ARTEX", input, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := boundLabels(during.productAccounts); len(got) != 1 || !got["tester-a"] {
		t.Fatalf("new inspection bound a retired credential: %v", got)
	}
	during.clearMaterials()
	duringProgram, err := runtime.loadProgram("ARTEX", input)
	if err != nil {
		t.Fatal(err)
	}
	if got := boundLabels(duringProgram.productAccounts); len(got) != 1 || !got["tester-a"] {
		t.Fatalf("follow-up bound a retired credential: %v", got)
	}
	duringProgram.clearMaterials()
	// 대상의 마지막 실행이 풀리면 물린 자격을 지운다.
	review()
	listed = listedAccounts(t, runtime, target.ID)
	if a := listed["tester-a"]; !a.CredentialConfigured || a.CredentialUsedByInspection {
		t.Fatalf("re-entered tester-a after the new inspection: %+v", a)
	}
	for _, label := range []string{"tester-b", "admin-c"} {
		a := listed[label]
		if a.CredentialConfigured || a.CredentialUsedByInspection || a.Role != "" || !a.RoleReconfirmRequired || a.PreviousRole == "" {
			t.Fatalf("%s after the new inspection: %+v", label, a)
		}
		if _, err := os.Stat(r.credentialPath(target.ID, label)); !os.IsNotExist(err) {
			t.Fatalf("%s credential file left", label)
		}
		if copies, _ := filepath.Glob(filepath.Join(cfg.StateDir, "bindings", "*", "account-"+target.ID+"."+label+".*")); len(copies) != 0 {
			t.Fatalf("%s binding copy left: %v", label, copies)
		}
	}
	journal = accountJournalBytes(t, cfg)
	if bytes.Count(journal, []byte(`"stage":"new_inspection"`)) != 2 || bytes.Count(journal, []byte(`"actor":"system"`)) != 2 || bytes.Count(journal, []byte(`"run_ref":"run-job-one"`)) != 2 {
		t.Fatal("system clear lines missing from the journal")
	}
	if bytes.Contains(journal, []byte("secret-pass")) || bytes.Contains(journal, []byte("user-")) {
		t.Fatal("journal holds a credential value")
	}
	if rounds := readRounds(t, cfg); len(rounds) != 0 {
		t.Fatalf("rounds after the new inspection: %+v", rounds)
	}
	// 새 점검은 다시 넣은 자격만 결속한다. 한 번 더 만들어도 지울 것이 없다.
	next, err := runtime.load("ARTEX", input, false, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := boundLabels(next.productAccounts); len(got) != 1 || !got["tester-a"] {
		t.Fatalf("new inspection bound: %v", got)
	}
	next.clearMaterials()
	if err := backend.PrepareNewInspection(t.Context(), "ARTEX", input); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(journal, accountJournalBytes(t, cfg)) {
		t.Fatal("second new inspection wrote again")
	}
}

// 최초 회차는 결속을 고를 때 본 자격을 적는다. 고른 뒤 묶이기 전에 운영자가 다시 넣은 자격은 이 점검 자격이 아니라서 새 점검 때
// 지우지 않는다.
func TestInspectionRecordsSelectedCredentials(t *testing.T) {
	runtime, cfg, target, input := accountRunFixture(t)
	seedInspectionAccounts(t, runtime, target)
	loaded, err := runtime.load("ARTEX", input, false, "")
	if err != nil {
		t.Fatal(err)
	}
	loaded.clearMaterials()
	if len(loaded.inspectionCredentials) != 3 {
		t.Fatalf("selection snapshot: %+v", loaded.inspectionCredentials)
	}
	if _, err := runtime.targets.setAccountCredential("ARTEX", target.ID, "tester-a", diagnosisprep.AccountCredential{Username: "user-next", Password: "secret-pass-next"}); err != nil {
		t.Fatal(err)
	}
	release, refusal := runtime.attachRun(t.Context(), *loaded.productTarget, "job-one", cfg.RunsDir, loaded.inspectionCredentials, func() {})
	if refusal != "" {
		t.Fatal(refusal)
	}
	release()
	listed := listedAccounts(t, runtime, target.ID)
	if listed["tester-a"].CredentialUsedByInspection || !listed["tester-b"].CredentialUsedByInspection || !listed["admin-c"].CredentialUsedByInspection {
		t.Fatalf("flags after re-entering before attach: %+v", listed)
	}
	if err := (&urlPreparationRuntime{product: runtime}).PrepareNewInspection(t.Context(), "ARTEX", input); err != nil {
		t.Fatal(err)
	}
	if !accountByLabel(t, runtime.targets, target.ID, "tester-a").CredentialConfigured || accountByLabel(t, runtime.targets, target.ID, "tester-b").CredentialConfigured {
		t.Fatal("new inspection cleared the credential entered before attach or kept the selected one")
	}
}

// 점검 자격 기록은 재시작 뒤에도 남는다: 다시 연 준비 서비스도 이전 점검 자격을 표시하고 새 점검 때 지운다. 그다음 시작은
// 자동 철회 줄을 재생한다.
func TestInspectionCredentialsSurviveRestart(t *testing.T) {
	runtime, cfg, target, input := accountRunFixture(t)
	seedInspectionAccounts(t, runtime, target)
	loaded, err := runtime.load("ARTEX", input, false, "")
	if err != nil {
		t.Fatal(err)
	}
	loaded.clearMaterials()
	if _, refusal := runtime.attachRun(t.Context(), *loaded.productTarget, "job-before-restart", cfg.RunsDir, loaded.inspectionCredentials, func() {}); refusal != "" {
		t.Fatal(refusal)
	}
	if err := runtime.targets.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := newProductRuntime(cfg, runtime.installationPin)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.targets.Close() })
	for label, a := range listedAccounts(t, reopened, target.ID) {
		if !a.CredentialUsedByInspection {
			t.Fatalf("%s lost the inspection mark across restart: %+v", label, a)
		}
	}
	if err := (&urlPreparationRuntime{product: reopened}).PrepareNewInspection(t.Context(), "ARTEX", input); err != nil {
		t.Fatal(err)
	}
	if err := reopened.targets.Close(); err != nil {
		t.Fatal(err)
	}
	again, err := newProductRuntime(cfg, runtime.installationPin)
	if err != nil {
		t.Fatal(err)
	}
	defer again.targets.Close()
	for label, a := range listedAccounts(t, again, target.ID) {
		if a.CredentialConfigured {
			t.Fatalf("%s came back after restart: %+v", label, a)
		}
	}
	if !bytes.Contains(accountJournalBytes(t, cfg), []byte(`"run_ref":"run-job-before-restart"`)) {
		t.Fatal("system clear line missing")
	}
}

// 도는 실행 때문에 물린 자격은 그 실행이 끝나기 전에 준비 서비스가 재시작되면 다음 시작 때 지운다(이전 프로세스의 실행은 끝났다).
func TestRetiredCredentialsClearedOnRestart(t *testing.T) {
	runtime, cfg, target, input := accountRunFixture(t)
	seedInspectionAccounts(t, runtime, target)
	loaded, err := runtime.load("ARTEX", input, false, "")
	if err != nil {
		t.Fatal(err)
	}
	loaded.clearMaterials()
	if _, refusal := runtime.attachRun(t.Context(), *loaded.productTarget, "job-one", cfg.RunsDir, loaded.inspectionCredentials, func() {}); refusal != "" {
		t.Fatal(refusal)
	}
	if err := (&urlPreparationRuntime{product: runtime}).PrepareNewInspection(t.Context(), "ARTEX", input); err != nil {
		t.Fatal(err)
	}
	if rounds := readRounds(t, cfg); len(rounds) != 3 || !rounds[0].Retired {
		t.Fatalf("rounds after a new inspection while the run was active: %+v", rounds)
	}
	if err := runtime.targets.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := newProductRuntime(cfg, runtime.installationPin)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.targets.Close()
	for label, a := range listedAccounts(t, reopened, target.ID) {
		if a.CredentialConfigured {
			t.Fatalf("%s retired credential left after restart: %+v", label, a)
		}
	}
	if rounds := readRounds(t, cfg); len(rounds) != 0 {
		t.Fatalf("rounds after restart: %+v", rounds)
	}
	if bytes.Count(accountJournalBytes(t, cfg), []byte(`"stage":"new_inspection"`)) != 3 {
		t.Fatal("restart did not write the system clear lines")
	}
}

// 점검 자격 기록 파일을 쓸 수 없어도 회차는 묶이고, 이 프로세스 안에서는 새 점검 때 지운다. 형식이 깨진 파일은 시작을 막지 않는다.
func TestInspectionRoundFileFailuresDoNotBlock(t *testing.T) {
	runtime, cfg, target, input := accountRunFixture(t)
	seedInspectionAccounts(t, runtime, target)
	if err := os.Mkdir(filepath.Join(cfg.StateDir, credentialRoundFileName), 0o700); err != nil {
		t.Fatal(err)
	}
	loaded, err := runtime.load("ARTEX", input, false, "")
	if err != nil {
		t.Fatal(err)
	}
	loaded.clearMaterials()
	release, refusal := runtime.attachRun(t.Context(), *loaded.productTarget, "job-one", cfg.RunsDir, loaded.inspectionCredentials, func() {})
	if refusal != "" {
		t.Fatalf("main run refused when the round file is unwritable: %s", refusal)
	}
	release()
	if err := (&urlPreparationRuntime{product: runtime}).PrepareNewInspection(t.Context(), "ARTEX", input); err != nil {
		t.Fatal(err)
	}
	if accountByLabel(t, runtime.targets, target.ID, "tester-a").CredentialConfigured {
		t.Fatal("credential left when the round file is unwritable")
	}
	if err := os.Remove(filepath.Join(cfg.StateDir, credentialRoundFileName)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfg.StateDir, credentialRoundFileName), []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runtime.targets.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := newProductRuntime(cfg, runtime.installationPin)
	if err != nil {
		t.Fatalf("broken round file blocked start: %v", err)
	}
	_ = reopened.targets.Close()
}

// 실행 디렉터리에 남은 이전 점검 자격 사본도 새 점검 때 지운다.
func TestNewInspectionRemovesRunDirectoryCopies(t *testing.T) {
	runtime, cfg, target, input := accountRunFixture(t)
	seedInspectionAccounts(t, runtime, target)
	loaded, err := runtime.load("ARTEX", input, false, "")
	if err != nil {
		t.Fatal(err)
	}
	loaded.clearMaterials()
	var sha string
	for _, a := range loaded.productAccounts {
		if a.Label == "tester-a" {
			sha = a.CredentialSHA256
		}
	}
	copyPath := filepath.Join(cfg.RunsDir, "job-one", bindingCredentialName(target.ID, "tester-a", sha))
	if os.MkdirAll(filepath.Dir(copyPath), 0o700) != nil || os.WriteFile(copyPath, []byte("{}"), 0o600) != nil {
		t.Fatal("run copy fixture")
	}
	release, refusal := runtime.attachRun(t.Context(), *loaded.productTarget, "job-one", cfg.RunsDir, loaded.inspectionCredentials, func() {})
	if refusal != "" {
		t.Fatal(refusal)
	}
	release()
	if _, err := os.Stat(copyPath); err != nil {
		t.Fatal("run end removed the run directory copy")
	}
	if err := (&urlPreparationRuntime{product: runtime}).PrepareNewInspection(context.Background(), "ARTEX", input); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(copyPath); !os.IsNotExist(err) {
		t.Fatal("run directory credential copy left after the new inspection")
	}
}
