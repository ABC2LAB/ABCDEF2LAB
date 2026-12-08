//go:build linux

package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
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

// readReviewRunFixture는 읽기 기반 후속 검토(R1) 회차 하나가 남기는 보호 입력을 회차 디렉터리에 그대로 만든다: 실행 결속
// (policy.json — 신원 GET·객체 조회 GET 규칙, 해시가 맞는 authority.json), 동결 선언·정책, 실제 읽기 기반 비교가 낸 결과 파일.
// 표식 생성이 없으므로 결과에 쓰기 기록이 없다. direction은 그 실행 행에 남는 비교 방향이다.
func readReviewRunFixture(t *testing.T, direction e3contract.ReadDirection) (runs string, v productFollowupVerdict, recorded server.AccessReviewDirection) {
	t.Helper()
	sha := func(c string) string { return strings.Repeat(c, 64) }
	r, _, target, _ := declarationTestTarget(t)
	input := declarationTestInput()
	// 생성 요청이 없는 읽기 전용 종류(소유자 칸·소유자 전용 칸을 선언).
	input.Types = append(input.Types, e3contract.TypeDeclaration{Type: "order", Sharing: e3contract.SharingOwnerOnly,
		OwnerOnlyFields: []string{"address", "phone"},
		Read:            e3contract.ReadSpec{PathTemplate: "/app/orders/{id}", DataPath: ".", OwnerPath: "UserId"}})
	decl, err := r.putDeclaration("ARTEX", target.ID, target.Revision, input)
	if err != nil {
		t.Fatal(err)
	}
	runs, _ = liveRunFixtureWith(t, nil, func(p *server.E2HTTPFilePolicy) {
		p.RunRef, p.PolicyRef = "run-"+liveJob, "policy-"+liveJob
		p.Auth.Accounts = []server.E2HTTPFileAuthAccount{
			{Label: "tester-a", Credential: server.E2HTTPFilePin{File: "account-a.json", SHA256: sha("e")}},
			{Label: "tester-b", Credential: server.E2HTTPFilePin{File: "account-b.json", SHA256: sha("f")}}}
		// 실행 정책 검증은 E③ 목적 규칙이 Worker 규칙의 승인 경로 안에 있기를 요구한다.
		p.Rules[0].PathPrefix = "/app"
		base := p.Rules[0]
		for _, rule := range []struct{ ref, purpose, path string }{
			{"e3-identity", e2proxy.PurposeE3Identity, "/app/me"},
			{"e3-object", e2proxy.PurposeE3ObjectRead, "/app/orders/17"},
		} {
			p.Rules = append(p.Rules, server.E2HTTPFileRule{Ref: rule.ref, Purpose: rule.purpose, Origin: base.Origin, ConnectIP: base.ConnectIP,
				TLSSPKISHA256: base.TLSSPKISHA256, PathPrefix: rule.path, PathScopeRef: rule.ref + "-path", Methods: []string{"GET"},
				ApprovalDisplay: server.RequestApprovalDisplay{QueryKeys: []string{}, JSONFields: []string{}}})
		}
	})
	now := time.Now().UTC()
	frozen, frozenPolicy, err := freezeDeclaration(*decl.Declaration, liveJob, now.Add(-time.Minute), now.Add(time.Hour), target.ApprovedAt, target.ExpiresAt)
	if err != nil {
		t.Fatal(err)
	}
	for name, raw := range map[string][]byte{productFrozenDeclarationFile: frozen, productFrozenPolicyFile: frozenPolicy} {
		if os.WriteFile(filepath.Join(runs, liveJob, name), raw, 0600) != nil {
			t.Fatal("write")
		}
	}
	policy, ok, err := readFrozenPolicy(runs, liveJob)
	if err != nil || !ok {
		t.Fatal(err)
	}
	// 소유 계정이 읽은 소유자 전용 값을 교차 계정도 그대로 받고, 익명은 막힌다 → 읽기 기반 확정.
	fake := e3fake.New()
	fake.Clock = func() time.Time { return time.Now().UTC() }
	fake.Behaviors[e3fake.Key{Purpose: e3contract.PurposeIdentity, Role: e3contract.RoleOwner}] = e3fake.Behavior{SubjectID: "user-a"}
	fake.Behaviors[e3fake.Key{Purpose: e3contract.PurposeIdentity, Role: e3contract.RoleCross}] = e3fake.Behavior{SubjectID: "user-b"}
	fake.Behaviors[e3fake.Key{Purpose: e3contract.PurposeObjectRead, Role: e3contract.RoleOwner, Type: "order"}] = e3fake.Behavior{Data: "addr-a", OwnerID: "user-a"}
	fake.Behaviors[e3fake.Key{Purpose: e3contract.PurposeObjectRead, Role: e3contract.RoleCross, Type: "order"}] = e3fake.Behavior{Data: "addr-a", OwnerID: "user-a"}
	fake.Behaviors[e3fake.Key{Purpose: e3contract.PurposeObjectRead, Role: e3contract.RoleAnonymous, Type: "order"}] = e3fake.Behavior{Status: 401, Normal: oracle.StateNo}
	refs, err := r.issueTargetRefs(target.ID, liveJob, rand.Reader)
	if err != nil || !refs.GenerationKnown || !refs.InstanceKnown {
		t.Fatalf("세대·인스턴스 참조: %+v %v", refs, err)
	}
	owner := e3contract.Account{Label: "tester-a", Authenticated: true, Role: e3contract.AccountRoleMember}
	cross := e3contract.Account{Label: "tester-b", Authenticated: true, Role: e3contract.AccountRoleMember}
	if direction == e3contract.ReadDirectionObservation {
		owner, cross = cross, owner
	}
	res := e3contract.RunReadHorizontal(t.Context(), e3contract.ReadDeps{Transport: fake, Journal: fake,
		Declarations: productDeclarationReader{runsDir: runs}, Random: rand.Reader, Now: func() time.Time { return time.Now().UTC() }},
		e3contract.ReadInput{
			Binding: e3contract.RunBinding{JobRef: liveJob, RunRef: "run-" + liveJob, TaskRef: "9", E2PolicyRef: "policy-" + liveJob,
				GenerationRef: refs.GenerationRef, InstanceRef: refs.InstanceRef, Policy: policy.Policy},
			TargetRef: target.ID, Owner: owner, Cross: cross, Direction: direction,
			Object: e3contract.ObjectSpec{Ref: "candidate-19", ResourceType: "order", Path: "/app/orders/17", RawPath: "/app/orders/17", ObjectID: "17",
				OwnerPath: "UserId", OwnerOnlyFields: []string{"address", "phone"}, DataPath: "."},
			Candidate:       e3contract.Candidate{Ref: "candidate-19", Method: "GET", PathPattern: "/app/orders/{id}"},
			PolicyValidFrom: policy.ValidFrom, PolicyValidUntil: policy.ValidUntil, RequestTimeout: 10 * time.Second})
	if res.Status != e3contract.StatusCompleted || len(res.Verdicts) != 1 || res.Verdicts[0].Value != oracle.Confirmed ||
		res.Verdicts[0].ResourceType != "order" || len(res.Writes) != 0 {
		t.Fatalf("읽기 기반 비교: %+v", res)
	}
	raw, err := json.Marshal(res)
	if err != nil || writeRunPrivateFile(runs, liveJob, productE3ConfirmationFile, raw) != nil {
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
	return runs, productFollowupVerdict{TaskID: 9, ResourceType: "order", Value: oracle.Confirmed, Binding: stored, RecordIntact: true},
		server.AccessReviewDirection{Direction: string(direction), OwnerLabel: owner.Label, CrossLabel: cross.Label, DeclarationDigest: b.Policy.DigestSHA256}
}

// 읽기 기반으로 확정된 후보의 판정 행 → 그 회차 실행 결속·실행 기록 → followup.Prepare까지 이어져 원래 객체의 조회 계획이
// 나온다(결정안 docs/remediation-followup-read-based-decision.md). 실행 기록을 읽지 않던 때에는 같은 회차가 만든 객체가 없다는
// 까닭으로 original_request_unavailable이었다(12/8 실제 회차에서 이행점검 계획이 409로 거절된 자리).
func TestProductFollowupReadBasedFromReviewRun(t *testing.T) {
	current := func(runs string, v productFollowupVerdict) followup.Current {
		accounts, err := productFollowupRunAccounts(runs)(t.Context(), v)
		if err != nil {
			t.Fatal(err)
		}
		return followup.Current{Accounts: accounts, Allows: func(method, path string) bool {
			return method == "GET" && (path == "/app/me" || path == "/app/orders/17")
		}}
	}
	record := func(d server.AccessReviewDirection, found bool) productFollowupDirectionReader {
		return func(context.Context, int64) (server.AccessReviewDirection, bool, error) { return d, found, nil }
	}
	for name, tc := range map[string]struct {
		direction    e3contract.ReadDirection
		owner, cross string
	}{
		"declaration direction": {e3contract.ReadDirectionDeclaration, "tester-a", "tester-b"},
		// 원본 관찰 방향: 교차 계정이 가진 객체를 소유 계정이 읽은 비교였으면 이행점검도 같은 방향으로 돈다.
		"observation direction": {e3contract.ReadDirectionObservation, "tester-b", "tester-a"},
	} {
		t.Run(name, func(t *testing.T) {
			runs, v, recorded := readReviewRunFixture(t, tc.direction)
			// 계획 단계가 쓰는 원본 읽기 그대로다(실행 행 읽기만 대역).
			src, reason, step := productFollowupPlanSource(t.Context(), runs, v, record(recorded, true))
			if reason != "" || step != "" || src.ReadBased == nil || len(src.Writes) != 0 {
				t.Fatalf("원본: %q %q %+v", reason, step, src.ReadBased)
			}
			plan, reason := followup.Prepare(src, current(runs, v))
			if reason != "" {
				t.Fatalf("계획 거절: %s", reason)
			}
			if !plan.ReadBased || plan.ResourceType != "order" || plan.ObjectID != "17" || plan.Path != "/app/orders/17" || plan.MarkerField != "" ||
				plan.OwnerLabel != tc.owner || plan.CrossLabel != tc.cross || plan.Identity.Path != "/app/me" || plan.Read.OwnerPath != "UserId" ||
				!slices.Equal(plan.OwnerOnlyFields, []string{"address", "phone"}) || plan.MaxRequests != followup.MaxRequestsPerItem {
				t.Fatalf("계획: %+v", plan)
			}

			// 실행 기록을 읽지 않으면(이 변경 전 동작) 계획을 못 만든다. 생성 요청이 없는 종류라 표식 갈래는 class_not_supported로
			// 거절한다(생성 요청이 있는 종류는 만든 객체가 없어 original_request_unavailable — followup 패키지 시험이 고정).
			old, reason := productFollowupSource(t.Context(), runs, v, productFollowupRunAccounts(runs), nil)
			if reason != "" {
				t.Fatal(reason)
			}
			if _, reason := followup.Prepare(old, current(runs, v)); reason != followup.ReasonClassNotSupported {
				t.Fatalf("실행 기록 없이 계획이 나옴: %q", reason)
			}
			// 방향 칸이 없는 실행(이 칸이 생기기 전)은 어느 계정이 소유 쪽이었는지 몰라 거절한다.
			blank, reason := productFollowupSource(t.Context(), runs, v, productFollowupRunAccounts(runs),
				productFollowupRunReadBased(runs, record(server.AccessReviewDirection{}, false)))
			if reason != "" {
				t.Fatal(reason)
			}
			if _, reason, step := followup.PrepareDetail(blank, current(runs, v)); reason != followup.ReasonOriginalRequestUnavailable ||
				step != followup.StepReadDirectionMissing {
				t.Fatalf("방향 없는 기록으로 계획이 나옴: %q %q", reason, step)
			}
			// 실행 기록의 선언 digest가 이 회차 동결 선언과 다르면 원본을 만들지 않는다. 거절한 검사는 실행 기록 읽기다.
			other := recorded
			other.DeclarationDigest = strings.Repeat("0", 64)
			if _, reason, step := productFollowupPlanSource(t.Context(), runs, v, record(other, true)); reason != followup.ReasonOriginalRequestUnavailable ||
				step != productFollowupStepReadBasedRecord {
				t.Fatalf("다른 선언의 실행 기록을 받음: %q %q", reason, step)
			}
			// 지금 승인 범위가 그 객체 조회를 덮지 않으면 scope_changed다.
			narrow := current(runs, v)
			narrow.Allows = func(method, path string) bool { return method == "GET" && path == "/app/me" }
			if _, reason := followup.Prepare(src, narrow); reason != followup.ReasonScopeChanged {
				t.Fatalf("범위 밖 객체에 계획이 나옴: %q", reason)
			}
		})
	}
}
