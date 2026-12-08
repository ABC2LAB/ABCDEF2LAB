//go:build linux

package main

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/server"
	"github.com/Autumn-27/artex/transmit"
)

// 발급된 후속 검토 정책을 다시 읽는 검사(checkAccessReviewAuthority)는 승인 방식이 사전 승인이 아니면 실행을 열지 않는다.
// openAccessReviewApproval이 바뀌어 사용자 승인 방식이 그대로 발급돼도 여기서 막힌다. 실행 경로와 같은 순서(원본 정책 열기 →
// 모양 맞추기 → 발급)로 만든 실제 발급 정책에서 승인 방식 칸만 바꾼 반례로 본다(#1164 재상·민준 리뷰).
func TestCheckAccessReviewAuthorityRequiresPreauthorizedMode(t *testing.T) {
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
