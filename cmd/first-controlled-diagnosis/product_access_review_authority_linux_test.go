//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2config"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/server"
	"github.com/Autumn-27/artex/transmit"
)

// issuedAccessReviewLaunch는 실행 경로와 같은 순서(원본 정책 열기 → 모양 맞추기 → 발급)로 후속 검토 실행 정책 하나를 발급하고,
// 발급 정책 검사(checkAccessReviewAuthority)에 넘길 실행 범위와 동결 선언 digest를 돌려준다.
func issuedAccessReviewLaunch(t *testing.T) (launchConfig, transmit.Scope, string) {
	t.Helper()
	registry, _, target, _ := declarationTestTarget(t)
	stored, err := registry.putDeclaration("ARTEX", target.ID, target.Revision, declarationTestInput())
	if err != nil {
		t.Fatal(err)
	}
	declarationDigest, err := stored.Declaration.Digest()
	if err != nil {
		t.Fatal(err)
	}
	rec, err := registry.lookup("ARTEX", target.Origin+"/app", "")
	if err != nil {
		t.Fatal(err)
	}
	registry.lookupIP = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("10.200.1.20")}, nil
	}
	registry.probe = func(context.Context, string, string, int) (string, time.Time, error) {
		return strings.Repeat("b", 64), time.Now().Add(time.Hour), nil
	}
	const job = "job-e3-authority"
	loaded := connectionTestProfile(registry, rec)
	loaded.policy.Rules[0].PathPrefix = "/app"
	loaded.policy.Rules[0].Methods = []string{"GET", "POST"}
	// 실제 발급 규칙처럼 빈 목록을 적는다(발급 정책 검사는 null 칸을 받지 않는다).
	loaded.policy.Rules[0].ApprovalDisplay = server.RequestApprovalDisplay{QueryKeys: []string{}, JSONFields: []string{}}
	loaded.policy.ApprovalMode = e2proxy.ApprovalPreauthorizedScope
	loaded.policy.MaxRequests = 100
	loaded.policy.Auth = &server.E2HTTPFileAuth{Accounts: []server.E2HTTPFileAuthAccount{{Label: "tester-a"}, {Label: "tester-b"}}}
	loaded.launch.E2HostSocket = "/run/e2-host/audit.sock"
	loaded.launch.ShutdownTimeoutSeconds = 1
	loaded.profile = urlPreparationProfile{ValidFrom: time.Now().Add(-time.Minute), ValidUntil: time.Now().Add(time.Hour),
		Budget: diagnosisprep.Budget{DurationSeconds: 600}}
	if err := loaded.prepareTargetConnection(t.Context(), nil, job); err != nil {
		t.Fatal(err)
	}
	plan := &accessReviewPlan{kind: accessPolicyObject}
	if _, reason := openAccessReviewFor(&loaded.policy, plan, *loaded.productTarget); reason != "" {
		t.Fatalf("사전 승인 원본을 열지 못함: %s", reason)
	}
	evidence := strings.Repeat("c", 64)
	if shapeAccessReviewPolicy(loaded, evidence) < 1 {
		t.Fatal("후속 검토 정책 모양 맞추기 실패")
	}
	runs := t.TempDir()
	if err := os.Chmod(runs, 0700); err != nil {
		t.Fatal(err)
	}
	runtime := &urlPreparationRuntime{config: urlPreparationInstallation{RunsDir: runs}}
	launch, err := runtime.issueAccessReview(loaded, job, server.FirstDiagnosisPreparedTask{TaskID: 42, ExplorationID: 43}, plan)
	if err != nil {
		t.Fatal(err)
	}
	scope := transmit.Scope{TaskRef: "42", RunRef: "run-" + job, CaseRef: evidence, ResetRef: loaded.policy.ResetRef, PolicyRef: "policy-" + job}
	if err := checkAccessReviewAuthority(launch, scope, declarationDigest, nil); err != nil {
		t.Fatalf("기준 발급 정책을 거부함: %v", err)
	}
	return launch, scope, declarationDigest
}

// 발급된 후속 검토 정책을 다시 읽는 검사(checkAccessReviewAuthority)는 승인 방식이 사전 승인이 아니면 실행을 열지 않는다.
// openAccessReviewApproval이 바뀌어 사용자 승인 방식이 그대로 발급돼도 여기서 막힌다. 실제 발급 정책에서 승인 방식 칸만 바꾼
// 반례로 본다(#1164 재상·민준 리뷰).
func TestCheckAccessReviewAuthorityRequiresPreauthorizedMode(t *testing.T) {
	launch, scope, declarationDigest := issuedAccessReviewLaunch(t)

	raw, err := os.ReadFile(launch.HTTP.PolicyFile)
	if err != nil {
		t.Fatal(err)
	}
	preauthorized := []byte(`"approval_mode":"` + string(e2proxy.ApprovalPreauthorizedScope) + `"`)
	if bytes.Count(raw, preauthorized) != 1 {
		t.Fatal("발급 정책에 사전 승인 방식 칸이 하나가 아님")
	}
	for _, mode := range []e2proxy.ApprovalMode{e2proxy.ApprovalWorkbenchV1, e2proxy.ApprovalConfirmEveryRequest} {
		changed := bytes.Replace(raw, preauthorized, []byte(`"approval_mode":"`+string(mode)+`"`), 1)
		if err := os.WriteFile(launch.HTTP.PolicyFile, changed, 0600); err != nil {
			t.Fatal(err)
		}
		if err := checkAccessReviewAuthority(launch, scope, declarationDigest, nil); !errors.Is(err, errPreparation) {
			t.Errorf("승인 방식 %s 발급 정책을 받음: %v", mode, err)
		}
	}
	// 반례 뒤 원래 바이트로 되돌리면 다시 통과한다(다른 칸은 손대지 않았다).
	if err := os.WriteFile(launch.HTTP.PolicyFile, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := checkAccessReviewAuthority(launch, scope, declarationDigest, nil); err != nil {
		t.Fatalf("되돌린 발급 정책을 거부함: %v", err)
	}
}

// 발급 정책 검사의 나머지 조건도 하나씩 반례로 본다: 워크플로 칸, 운영자 제외 경로, E③ 몫(없음·0), 실행 범위 참조 넷, 동결 선언 digest. 이 PR이
// 사용자 승인 회차의 읽기 후속 검토를 건별 승인 없이 여는 만큼 이 검사가 마지막 방어선이다(#1164 민준 리뷰 D2~D6). 반례 정책은
// 엄격한 읽기를 통과하는 모양으로만 바꿔, 막힌 까닭이 그 칸 하나이게 한다.
func TestCheckAccessReviewAuthorityRejectsEachMismatch(t *testing.T) {
	launch, scope, declarationDigest := issuedAccessReviewLaunch(t)
	raw, err := os.ReadFile(launch.HTTP.PolicyFile)
	if err != nil {
		t.Fatal(err)
	}
	var issued server.E2HTTPFilePolicy
	if err := e2config.StrictJSON(raw, &issued); err != nil {
		t.Fatal(err)
	}
	rewrite := func(edit func(*server.E2HTTPFilePolicy)) {
		t.Helper()
		policy := issued
		if edit != nil {
			edit(&policy)
		}
		out, err := json.Marshal(policy)
		if err != nil {
			t.Fatal(err)
		}
		var strict server.E2HTTPFilePolicy
		if err := e2config.StrictJSON(out, &strict); err != nil {
			t.Fatalf("반례 정책이 엄격한 읽기부터 실패함: %v", err)
		}
		if err := os.WriteFile(launch.HTTP.PolicyFile, out, 0600); err != nil {
			t.Fatal(err)
		}
	}
	// 다시 쓴 기준 정책이 통과해야 반례가 바꾼 칸 탓인지 안다.
	rewrite(nil)
	if err := checkAccessReviewAuthority(launch, scope, declarationDigest, nil); err != nil {
		t.Fatalf("다시 쓴 기준 정책을 거부함: %v", err)
	}
	zero := uint64(0)
	for _, c := range []struct {
		name     string
		policy   func(*server.E2HTTPFilePolicy)
		scope    func(*transmit.Scope)
		excluded []string
		digest   string
	}{
		{name: "workflow", policy: func(p *server.E2HTTPFilePolicy) {
			p.Workflow = &server.E2HTTPWorkflowPolicy{Format: diagnosisflow.Version, Mode: diagnosisflow.Auto, InputSHA256: strings.Repeat("e", 64)}
		}},
		{name: "excluded paths issued", policy: func(p *server.E2HTTPFilePolicy) { p.ExcludedPaths = []string{"/logout"} }},
		{name: "excluded paths expected", excluded: []string{"/logout"}},
		{name: "e3 share missing", policy: func(p *server.E2HTTPFilePolicy) { p.Limits.E3ConfirmationRequests = nil }},
		{name: "e3 share zero", policy: func(p *server.E2HTTPFilePolicy) { p.Limits.E3ConfirmationRequests = &zero }},
		{name: "case ref", scope: func(s *transmit.Scope) { s.CaseRef = strings.Repeat("d", 64) }},
		{name: "run ref", scope: func(s *transmit.Scope) { s.RunRef = "run-other" }},
		{name: "reset ref", scope: func(s *transmit.Scope) { s.ResetRef = "reset-other" }},
		{name: "policy ref", scope: func(s *transmit.Scope) { s.PolicyRef = "policy-other" }},
		{name: "declaration digest", digest: strings.Repeat("f", 64)},
	} {
		t.Run(c.name, func(t *testing.T) {
			rewrite(c.policy)
			got := scope
			if c.scope != nil {
				c.scope(&got)
			}
			digest := declarationDigest
			if c.digest != "" {
				digest = c.digest
			}
			if err := checkAccessReviewAuthority(launch, got, digest, c.excluded); !errors.Is(err, errPreparation) {
				t.Fatalf("후속 검토 모양이 아닌 발급 정책을 받음: %v", err)
			}
		})
	}
}
