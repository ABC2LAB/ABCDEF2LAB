package main

import (
	"testing"

	"github.com/Autumn-27/artex/diagnosisprep"
)

// 검증 전용 계정(계약 multi-account-authorization §2-2)은 모델 실행 결속(load)의 실행 정책·자격 사본에 들어가지 않고, 모델 없는
// 프로그램 실행 결속(loadProgram)에만 들어간다. 두 결속은 다른 결속 디렉터리이고, 저장 보고서는 원본 요약으로 프로그램 결속도
// 다시 찾는다.
func TestProductVerificationOnlyAccountBoundOnlyToProgramRuns(t *testing.T) {
	runtime, _, target, input := accountRunFixture(t)
	r := runtime.targets
	for _, label := range []string{"admin-v", "member-a"} {
		if _, err := r.registerAccount("ARTEX", target.ID, label); err != nil {
			t.Fatal(err)
		}
		if _, err := r.setAccountCredential("ARTEX", target.ID, label, diagnosisprep.AccountCredential{Username: "u-" + label, Password: "seeded-" + label}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.setAccountVerificationOnly("ARTEX", target.ID, "admin-v"); err != nil {
		t.Fatal(err)
	}
	model, err := runtime.load("ARTEX", input, false, "")
	if err != nil {
		t.Fatal(err)
	}
	modelPolicy := model.launch.HTTP.PolicyFile
	if auth := model.policy.Auth; auth == nil || len(auth.Accounts) != 1 || auth.Accounts[0].Label != "member-a" ||
		len(model.productAccounts) != 1 || model.productAccounts[0].Label != "member-a" {
		t.Fatalf("model binding: auth=%+v accounts=%+v", model.policy.Auth, model.productAccounts)
	}
	for path := range model.materials {
		if path == r.credentialPath(target.ID, "admin-v") {
			t.Fatal("model binding copied the verification-only credential")
		}
	}
	model.clearMaterials()
	program, err := runtime.loadProgram("ARTEX", input)
	if err != nil {
		t.Fatal(err)
	}
	labels := map[string]bool{}
	if program.policy.Auth != nil {
		for _, a := range program.policy.Auth.Accounts {
			labels[a.Label] = program.materials[a.Credential.File] != nil
		}
	}
	if len(labels) != 2 || !labels["admin-v"] || !labels["member-a"] || len(program.productAccounts) != 2 {
		t.Fatalf("program binding: copies=%v accounts=%+v", labels, program.productAccounts)
	}
	if program.launch.HTTP.PolicyFile == modelPolicy {
		t.Fatal("program binding shares the model binding")
	}
	source := diagnosisprep.SourceDigest(input, program.inspection.InstallationDigest)
	programPolicy := program.launch.HTTP.PolicyFile
	program.clearMaterials()
	report, err := runtime.load("ARTEX", input, true, target.ID, source)
	if err != nil {
		t.Fatal(err)
	}
	defer report.clearMaterials()
	if report.launch.HTTP.PolicyFile != programPolicy {
		t.Fatalf("report reopened another binding: %s != %s", report.launch.HTTP.PolicyFile, programPolicy)
	}
}
