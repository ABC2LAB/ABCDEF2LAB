//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/e3contract/e3fake"
	"github.com/Autumn-27/artex/followup"
	"github.com/Autumn-27/artex/oracle"
	"github.com/Autumn-27/artex/server"
)

// followupSourceFixture는 실제 동결 파일·확정 단계 결과 파일을 회차 디렉터리에 두고, 제품 판정 저장(storeVerdicts)과 같은 방식으로
// 만든 DB 결속을 돌려준다. 선언 종류는 클라이언트가 ID를 정하는(id_field) 소유자 전용 종류다.
func followupSourceFixture(t *testing.T) (runs string, v productFollowupVerdict, res e3contract.RunResult) {
	t.Helper()
	r, _, target, _ := declarationTestTarget(t)
	input := declarationTestInput()
	for i := range input.Types {
		if input.Types[i].Type == "note" {
			input.Types[i].Create.IDPath, input.Types[i].Create.IDField = "", "slug"
		}
	}
	decl, err := r.putDeclaration("ARTEX", target.ID, target.Revision, input)
	if err != nil {
		t.Fatal(err)
	}
	runs = t.TempDir()
	if os.Chmod(runs, 0700) != nil || os.Mkdir(filepath.Join(runs, "job-e3"), 0700) != nil {
		t.Fatal("fixture")
	}
	now := time.Now().UTC()
	frozen, frozenPolicy, err := freezeDeclaration(*decl.Declaration, "job-e3", now.Add(-time.Minute), now.Add(time.Hour), target.ApprovedAt, target.ExpiresAt)
	if err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{productFrozenDeclarationFile: frozen, productFrozenPolicyFile: frozenPolicy} {
		if os.WriteFile(filepath.Join(runs, "job-e3", name), raw, 0600) != nil {
			t.Fatal("write")
		}
	}
	policy, ok, err := readFrozenPolicy(runs, "job-e3")
	if err != nil || !ok {
		t.Fatal(err)
	}
	fake := e3fake.New()
	fake.Clock = func() time.Time { return time.Now().UTC() }
	fake.Behaviors[e3fake.Key{Purpose: e3contract.PurposeIdentity, Role: e3contract.RoleOwner}] = e3fake.Behavior{SubjectID: "user-a"}
	fake.Behaviors[e3fake.Key{Purpose: e3contract.PurposeIdentity, Role: e3contract.RoleCross}] = e3fake.Behavior{SubjectID: "user-b"}
	refs, err := r.issueTargetRefs(target.ID, "job-e3", rand.Reader)
	if err != nil || !refs.GenerationKnown || !refs.InstanceKnown {
		t.Fatalf("세대·인스턴스 참조: %+v %v", refs, err)
	}
	binding := e3contract.RunBinding{JobRef: "job-e3", RunRef: "run-job-e3", TaskRef: "42", E2PolicyRef: "policy-job-e3",
		GenerationRef: refs.GenerationRef, InstanceRef: refs.InstanceRef, Policy: policy.Policy}
	in := e3contract.Input{Binding: binding, TargetRef: target.ID, WriteConsent: true,
		Owner: e3contract.Account{Label: "tester-a", Authenticated: true}, Cross: e3contract.Account{Label: "tester-b", Authenticated: true},
		PolicyValidFrom: policy.ValidFrom, PolicyValidUntil: policy.ValidUntil, AdmittedTypes: e3contract.MaxDeclarationTypes, RequestTimeout: 10 * time.Second}
	deps := e3contract.Deps{Transport: fake, Journal: fake, Declarations: productDeclarationReader{runsDir: runs},
		Reset: productResetGate{registry: r}, Writes: productWriteRecorder{registry: r, targetID: target.ID, jobID: "job-e3"}, Logger: slog.New(slog.DiscardHandler)}
	res = e3contract.Run(t.Context(), deps, in)
	if res.Status != e3contract.StatusCompleted || len(res.Verdicts) != 1 || res.Verdicts[0].Value != oracle.Confirmed ||
		len(res.Writes) != 1 || res.Writes[0].ObjectID == "" {
		t.Fatalf("확정 단계: %+v", res)
	}
	// 제품과 같은 방식으로 결과 파일을 쓰고 DB 결속을 만든다(product_e3_confirmation.go).
	raw, err := json.Marshal(res)
	if err != nil || writeRunPrivateFile(runs, "job-e3", productE3ConfirmationFile, raw) != nil {
		t.Fatal("결과 파일")
	}
	b := res.Binding
	stored := db.ProductBinding{JobRef: b.JobRef, RunRef: b.RunRef, E2PolicyRef: b.E2PolicyRef, GenerationRef: b.GenerationRef, InstanceRef: b.InstanceRef,
		Policy: db.ProductPolicySource{Ref: b.Policy.Ref, TargetApprovalRevision: b.Policy.TargetApprovalRevision}}
	digest, err := hex.DecodeString(b.Policy.DigestSHA256)
	if err != nil {
		t.Fatal(err)
	}
	copy(stored.Policy.DigestSHA256[:], digest)
	return runs, productFollowupVerdict{ResourceType: "note", Value: oracle.Confirmed, Binding: stored, RecordIntact: true}, res
}

// 제품 판정 행 → 회차 보호 입력 → followup.Prepare까지 이어져 원래 객체의 실제 조회 경로가 나온다.
func TestProductFollowupSourceFromConfirmedRun(t *testing.T) {
	runs, v, res := followupSourceFixture(t)
	original := map[string]string{"tester-a": "sha-a", "tester-b": "sha-b"}
	var asked productFollowupVerdict
	src, reason := productFollowupSource(t.Context(), runs, v, func(_ context.Context, got productFollowupVerdict) (map[string]string, error) {
		asked = got
		return original, nil
	}, nil)
	if reason != "" {
		t.Fatal(reason)
	}
	if asked != v || src.ResourceType != "note" || src.Verdict != oracle.Confirmed || len(src.Writes) != 1 || src.Accounts["tester-a"] != "sha-a" {
		t.Fatalf("Source: %+v", src)
	}
	// 오라클 사유는 결과 파일의 그 판정에서 그대로 온다(인증 없이 열림 확정이면 계획을 거절하는 근거, followup.PrepareDetail).
	if len(src.OracleReasons) == 0 || !slices.Equal(src.OracleReasons, res.Verdicts[0].OracleReasons) {
		t.Fatalf("오라클 사유: %v, 결과 파일 %v", src.OracleReasons, res.Verdicts[0].OracleReasons)
	}
	plan, reason := followup.Prepare(src, followup.Current{Accounts: map[string]string{"tester-a": "sha-a", "tester-b": "sha-b"},
		Allows: func(method, path string) bool { return method == "GET" }})
	if reason != "" {
		t.Fatal(reason)
	}
	if plan.ObjectID != res.Writes[0].ObjectID || plan.Path != "/app/notes/"+url.PathEscape(res.Writes[0].ObjectID) ||
		plan.OwnerLabel != "tester-a" || plan.CrossLabel != "tester-b" || plan.MarkerField != "body" || plan.Identity.Path != "/app/me" {
		t.Fatalf("계획: %+v", plan)
	}
	// 지금 자격 판이 다르면 같은 원본에서도 account_changed다.
	if _, reason := followup.Prepare(src, followup.Current{Accounts: map[string]string{"tester-a": "sha-a", "tester-b": "sha-b2"},
		Allows: func(string, string) bool { return true }}); reason != followup.ReasonAccountChanged {
		t.Fatal(reason)
	}
}

// 판정 행과 회차 보호 입력이 서로 맞지 않거나 읽을 수 없으면 송신 없이 original_request_unavailable이다.
func TestProductFollowupSourceRefusals(t *testing.T) {
	ok := func(context.Context, productFollowupVerdict) (map[string]string, error) {
		return map[string]string{"tester-a": "sha-a", "tester-b": "sha-b"}, nil
	}
	write := func(t *testing.T, runs, name string, edit func([]byte) []byte) {
		t.Helper()
		path := filepath.Join(runs, "job-e3", name)
		raw, err := os.ReadFile(path)
		if err != nil || os.WriteFile(path, edit(raw), 0600) != nil {
			t.Fatal("rewrite")
		}
	}
	for name, tc := range map[string]struct {
		edit     func(t *testing.T, runs string, v *productFollowupVerdict)
		accounts productFollowupAccountsReader
	}{
		"record integrity failed": {edit: func(_ *testing.T, _ string, v *productFollowupVerdict) { v.RecordIntact = false }},
		"seal inclusion failed":   {edit: func(_ *testing.T, _ string, v *productFollowupVerdict) { v.SealInclusionFailed = true }},
		"job ref escapes":         {edit: func(_ *testing.T, _ string, v *productFollowupVerdict) { v.Binding.JobRef = ".." }},
		"job ref with path":       {edit: func(_ *testing.T, _ string, v *productFollowupVerdict) { v.Binding.JobRef = "job-e3/../job-e3" }},
		"other job":               {edit: func(_ *testing.T, _ string, v *productFollowupVerdict) { v.Binding.JobRef = "job-other" }},
		"policy ref": {edit: func(_ *testing.T, _ string, v *productFollowupVerdict) {
			v.Binding.Policy.Ref = "declaration-job-other"
		}},
		"policy digest": {edit: func(_ *testing.T, _ string, v *productFollowupVerdict) { v.Binding.Policy.DigestSHA256[0] ^= 1 }},
		"approval revision": {edit: func(_ *testing.T, _ string, v *productFollowupVerdict) {
			v.Binding.Policy.TargetApprovalRevision += "x"
		}},
		"run ref":         {edit: func(_ *testing.T, _ string, v *productFollowupVerdict) { v.Binding.RunRef = "run-other" }},
		"e2 policy ref":   {edit: func(_ *testing.T, _ string, v *productFollowupVerdict) { v.Binding.E2PolicyRef = "policy-other" }},
		"generation":      {edit: func(_ *testing.T, _ string, v *productFollowupVerdict) { v.Binding.GenerationRef = "gen-other" }},
		"instance":        {edit: func(_ *testing.T, _ string, v *productFollowupVerdict) { v.Binding.InstanceRef = "inst-other" }},
		"value differs":   {edit: func(_ *testing.T, _ string, v *productFollowupVerdict) { v.Value = oracle.Suspected }},
		"type not judged": {edit: func(_ *testing.T, _ string, v *productFollowupVerdict) { v.ResourceType = "post" }},
		"empty type":      {edit: func(_ *testing.T, _ string, v *productFollowupVerdict) { v.ResourceType = "" }},
		"declaration tampered": {edit: func(t *testing.T, runs string, _ *productFollowupVerdict) {
			write(t, runs, productFrozenDeclarationFile, func(b []byte) []byte { return bytes.Replace(b, []byte("/app/me"), []byte("/app/xx"), 1) })
		}},
		"result unknown field": {edit: func(t *testing.T, runs string, _ *productFollowupVerdict) {
			write(t, runs, productE3ConfirmationFile, func(b []byte) []byte {
				return bytes.Replace(b, []byte(`{"version"`), []byte(`{"extra":1,"version"`), 1)
			})
		}},
		"result trailing value": {edit: func(t *testing.T, runs string, _ *productFollowupVerdict) {
			write(t, runs, productE3ConfirmationFile, func(b []byte) []byte { return append(b, []byte(` {}`)...) })
		}},
		"result other version": {edit: func(t *testing.T, runs string, _ *productFollowupVerdict) {
			write(t, runs, productE3ConfirmationFile, func(b []byte) []byte {
				return bytes.Replace(b, []byte(e3contract.RunResultVersion), []byte("e3-run-result/v0"), 1)
			})
		}},
		"result missing": {edit: func(t *testing.T, runs string, _ *productFollowupVerdict) {
			if os.Remove(filepath.Join(runs, "job-e3", productE3ConfirmationFile)) != nil {
				t.Fatal("remove")
			}
		}},
		"accounts unreadable": {accounts: func(context.Context, productFollowupVerdict) (map[string]string, error) { return nil, errors.New("x") }},
		"accounts empty": {accounts: func(context.Context, productFollowupVerdict) (map[string]string, error) {
			return map[string]string{}, nil
		}},
	} {
		t.Run(name, func(t *testing.T) {
			runs, v, _ := followupSourceFixture(t)
			if tc.edit != nil {
				tc.edit(t, runs, &v)
			}
			accounts := ok
			if tc.accounts != nil {
				accounts = tc.accounts
			}
			if _, reason := productFollowupSource(t.Context(), runs, v, accounts, nil); reason != followup.ReasonOriginalRequestUnavailable {
				t.Fatalf("사유 %q", reason)
			}
			// 사유는 모두 같고, 거절한 검사는 단계 이름으로 가른다(서버 로그).
			want, ok := sourceRefusalSteps[name]
			if _, reason, step := productFollowupSourceStep(t.Context(), runs, v, accounts, nil); !ok || reason != followup.ReasonOriginalRequestUnavailable || step != want {
				t.Fatalf("단계 %q, 기대 %q(표에 있음 %v)", step, want, ok)
			}
		})
	}
	runs, v, _ := followupSourceFixture(t)
	if _, reason, step := productFollowupSourceStep(t.Context(), runs, v, nil, nil); reason != followup.ReasonOriginalRequestUnavailable ||
		step != productFollowupStepSourceInput {
		t.Fatal("계정 읽기 없음")
	}
}

// sourceRefusalSteps는 TestProductFollowupSourceRefusals 경우마다 거절한 검사 이름이다.
var sourceRefusalSteps = map[string]string{
	"record integrity failed": productFollowupStepSourceRecord,
	"seal inclusion failed":   productFollowupStepSourceRecord,
	"job ref escapes":         productFollowupStepFrozenPolicy,
	"job ref with path":       productFollowupStepFrozenPolicy,
	"other job":               productFollowupStepFrozenPolicy,
	"policy ref":              productFollowupStepFrozenPolicy,
	"policy digest":           productFollowupStepFrozenPolicy,
	"approval revision":       productFollowupStepFrozenPolicy,
	"run ref":                 productFollowupStepConfirmationBinding,
	"e2 policy ref":           productFollowupStepConfirmationBinding,
	"generation":              productFollowupStepConfirmationBinding,
	"instance":                productFollowupStepConfirmationBinding,
	"value differs":           productFollowupStepConfirmationVerdict,
	"type not judged":         productFollowupStepConfirmationVerdict,
	"empty type":              productFollowupStepSourceInput,
	"declaration tampered":    productFollowupStepFrozenDeclaration,
	"result unknown field":    productFollowupStepConfirmationBinding,
	"result trailing value":   productFollowupStepConfirmationBinding,
	"result other version":    productFollowupStepConfirmationBinding,
	"result missing":          productFollowupStepConfirmationBinding,
	"accounts unreadable":     productFollowupStepRunAccounts,
	"accounts empty":          productFollowupStepRunAccounts,
}

// 원래 계정 판은 그 회차 실행 결속(policy.json + 해시가 맞는 authority.json)에서만 읽는다. 결속이 판정 행과 다르거나 지금 발급
// 규칙(run-<job>·policy-<job>)이 아니면 읽지 않는다.
func TestProductFollowupRunAccounts(t *testing.T) {
	sha := func(c string) string { return strings.Repeat(c, 64) }
	issued := func(p *server.E2HTTPFilePolicy) {
		p.RunRef, p.PolicyRef = "run-"+liveJob, "policy-"+liveJob
		p.Auth.Accounts = []server.E2HTTPFileAuthAccount{
			{Label: "tester-a", Credential: server.E2HTTPFilePin{File: "account-a.json", SHA256: sha("e")}},
			{Label: "tester-b", Credential: server.E2HTTPFilePin{File: "account-b.json", SHA256: sha("f")}}}
	}
	verdict := productFollowupVerdict{TaskID: 9, ResourceType: "note", Value: oracle.Confirmed, RecordIntact: true,
		Binding: db.ProductBinding{JobRef: liveJob, RunRef: "run-" + liveJob, E2PolicyRef: "policy-" + liveJob}}
	runs, _ := liveRunFixtureWith(t, nil, issued)
	got, err := productFollowupRunAccounts(runs)(t.Context(), verdict)
	if err != nil || len(got) != 2 || got["tester-a"] != sha("e") || got["tester-b"] != sha("f") {
		t.Fatalf("계정 판: %v %v", got, err)
	}
	for name, tc := range map[string]struct {
		change func(*server.E2HTTPFilePolicy)
		edit   func(t *testing.T, runs string, v *productFollowupVerdict)
	}{
		"task differs":      {edit: func(_ *testing.T, _ string, v *productFollowupVerdict) { v.TaskID = 8 }},
		"run ref differs":   {edit: func(_ *testing.T, _ string, v *productFollowupVerdict) { v.Binding.RunRef = "run-other" }},
		"e2 policy differs": {edit: func(_ *testing.T, _ string, v *productFollowupVerdict) { v.Binding.E2PolicyRef = "policy-other" }},
		"other job":         {edit: func(_ *testing.T, _ string, v *productFollowupVerdict) { v.Binding.JobRef = "job-other" }},
		"job escapes":       {edit: func(_ *testing.T, _ string, v *productFollowupVerdict) { v.Binding.JobRef = ".." }},
		"run ref not issued": {change: func(p *server.E2HTTPFilePolicy) { issued(p); p.RunRef = "run-live" },
			edit: func(_ *testing.T, _ string, v *productFollowupVerdict) { v.Binding.RunRef = "run-live" }},
		"policy ref not issued": {change: func(p *server.E2HTTPFilePolicy) { issued(p); p.PolicyRef = "policy-live" },
			edit: func(_ *testing.T, _ string, v *productFollowupVerdict) { v.Binding.E2PolicyRef = "policy-live" }},
		// 시험 계정 모드가 아닌 정책은 계정 칸 없이도 실행 정책 검증을 지난다.
		"no accounts": {change: func(p *server.E2HTTPFilePolicy) { issued(p); p.HeaderMode, p.Auth = e2proxy.HeaderPreserve, nil }},
		// 라벨 중복·해시 모양은 실행 정책 검증이 거른다(여기서도 읽지 않음을 고정).
		"bad credential hash": {change: func(p *server.E2HTTPFilePolicy) { issued(p); p.Auth.Accounts[1].Credential.SHA256 = "x" }},
		"duplicate label":     {change: func(p *server.E2HTTPFilePolicy) { issued(p); p.Auth.Accounts[1].Label = "tester-a" }},
		"policy not approved": {edit: func(t *testing.T, runs string, _ *productFollowupVerdict) {
			path := filepath.Join(runs, liveJob, "policy.json")
			raw, err := os.ReadFile(path)
			if err != nil || os.WriteFile(path, bytes.Replace(raw, []byte(sha("f")), []byte(sha("a")), 1), 0o600) != nil {
				t.Fatal("rewrite")
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			change := tc.change
			if change == nil {
				change = issued
			}
			runs, _ := liveRunFixtureWith(t, nil, change)
			v := verdict
			if tc.edit != nil {
				tc.edit(t, runs, &v)
			}
			if got, err := productFollowupRunAccounts(runs)(t.Context(), v); err == nil {
				t.Fatalf("읽음: %v", got)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := productFollowupRunAccounts(runs)(ctx, verdict); err == nil {
		t.Fatal("끝난 문맥에서 읽음")
	}
}
