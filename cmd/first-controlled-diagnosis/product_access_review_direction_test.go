package main

import (
	"testing"

	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/report"
)

// directionTestRuntime은 선언 in을 둔 승인 대상과 두 일반 회원 시험 계정(tester-a 소유·tester-b 교차 선언)이다.
func directionTestRuntime(t *testing.T, in diagnosisprep.DeclarationInput) (*urlPreparationRuntime, *diagnosisprep.Job, *productTargetRegistry, string) {
	t.Helper()
	r, _, target, _ := declarationTestTarget(t)
	for _, label := range []string{"tester-a", "tester-b"} {
		if _, err := r.registerAccount("ARTEX", target.ID, label); err != nil {
			t.Fatal(err)
		}
		if _, err := r.setAccountCredential("ARTEX", target.ID, label, diagnosisprep.AccountCredential{Username: "u-" + label, Password: "p-" + label}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.setAccountRole("ARTEX", target.ID, label, diagnosisprep.AccountRoleMember); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.putDeclaration("ARTEX", target.ID, target.Revision, in); err != nil {
		t.Fatal(declarationField(t, err))
	}
	return &urlPreparationRuntime{product: &productRuntime{targets: r}},
		&diagnosisprep.Job{ID: "job-x", TaskID: "9", Scope: &diagnosisprep.Scope{TargetRef: target.ID}}, r, target.ID
}

// directionObs는 경로 ID 객체 GET 관찰이다. requester는 원본 요청 계정, owners는 값 주인 기록을 푼 라벨이다.
func directionObs(path, requester string, owners ...string) *candidateAccessObservationView {
	return &candidateAccessObservationView{Method: "GET", Path: path, Template: accessPolicyTemplate(path), queryAbsent: true,
		AccountLabel: requester, valueOwners: owners}
}

// 결정안 §1: 읽기 비교의 소유·교차 역할을 원본 관찰에서 정한다. 값 주인 기록이 정확히 한 계정이고, 요청 계정과 다르고, 둘이 선언의
// 두 계정일 때만 관찰 방향이다. 하나라도 안 맞으면 선언 방향 그대로다(추측해서 뒤집지 않음).
func TestReadReviewRolesFromObservation(t *testing.T) {
	decl := e3contract.Declaration{OwnerAccountLabel: "tester-a", CrossAccountLabel: "tester-b"}
	for name, tc := range map[string]struct {
		obs          *candidateAccessObservationView
		direction    e3contract.ReadDirection
		owner, cross string
	}{
		"A reads B's object":       {directionObs("/x/1", "tester-a", "tester-b"), e3contract.ReadDirectionObservation, "tester-b", "tester-a"},
		"B reads A's object":       {directionObs("/x/1", "tester-b", "tester-a"), e3contract.ReadDirectionObservation, "tester-a", "tester-b"},
		"no value owner record":    {directionObs("/x/1", "tester-a"), e3contract.ReadDirectionDeclaration, "tester-a", "tester-b"},
		"two value owners":         {directionObs("/x/1", "tester-a", "tester-b", "tester-a"), e3contract.ReadDirectionDeclaration, "tester-a", "tester-b"},
		"unresolved value owner":   {directionObs("/x/1", "tester-a", ""), e3contract.ReadDirectionDeclaration, "tester-a", "tester-b"},
		"owner equals requester":   {directionObs("/x/1", "tester-b", "tester-b"), e3contract.ReadDirectionDeclaration, "tester-a", "tester-b"},
		"value owner outside pair": {directionObs("/x/1", "tester-a", "tester-c"), e3contract.ReadDirectionDeclaration, "tester-a", "tester-b"},
		"requester outside pair":   {directionObs("/x/1", "tester-c", "tester-b"), e3contract.ReadDirectionDeclaration, "tester-a", "tester-b"},
		"requester unknown":        {directionObs("/x/1", "", "tester-b"), e3contract.ReadDirectionDeclaration, "tester-a", "tester-b"},
		"no observation":           {nil, e3contract.ReadDirectionDeclaration, "tester-a", "tester-b"},
	} {
		direction, owner, cross := readReviewRoles(decl, tc.obs)
		if direction != tc.direction || owner != tc.owner || cross != tc.cross {
			t.Errorf("%s: %s %s/%s, 기대 %s %s/%s", name, direction, owner, cross, tc.direction, tc.owner, tc.cross)
		}
	}
}

func TestObjectReadReviewDirectionPlan(t *testing.T) {
	b, job, r, targetID := directionTestRuntime(t, readTestInput())
	obs := directionObs("/app/orders/41", "tester-a", "tester-b")
	w, plan := b.accessReviewReadiness(job, obs, 7, nil)
	if len(w) != 0 || plan == nil || plan.object.Ref == "" || plan.direction != e3contract.ReadDirectionObservation ||
		plan.owner != "tester-b" || plan.cross != "tester-a" || plan.applied.ReadDirection != report.AccessReadDirectionObservation ||
		plan.applied.OwnerAccountLabel != "tester-b" || plan.applied.CrossAccountLabel != "tester-a" {
		t.Fatalf("관찰 방향 읽기 계획: %v %+v", w, plan)
	}
	if !b.accessReviewPlanCurrent(job, obs, 7, plan) {
		t.Fatal("바뀌지 않은 관찰 방향 계획을 거부")
	}
	// 같은 객체라도 방향이 바뀌면(값 주인 기록이 달라짐) 실행 중이던 계획이 멈춘다.
	if b.accessReviewPlanCurrent(job, directionObs("/app/orders/41", "tester-a"), 7, plan) {
		t.Fatal("방향이 바뀐 계획이 지금 계획으로 남음")
	}
	// 값 주인 기록이 없으면 지금처럼 선언 방향이고, 그것도 적용 기록에 남는다.
	if w, plan := b.accessReviewReadiness(job, directionObs("/app/orders/41", "tester-a"), 7, nil); len(w) != 0 || plan == nil ||
		plan.direction != e3contract.ReadDirectionDeclaration || plan.owner != "tester-a" || plan.cross != "tester-b" ||
		plan.applied.ReadDirection != report.AccessReadDirectionDeclaration {
		t.Fatalf("선언 방향 읽기 계획: %v %+v", w, plan)
	}
	// 표식 확정은 값 주인 기록이 있어도 늘 선언 방향이다(선언의 소유 계정이 시험 객체를 만든다).
	if w, plan := b.accessReviewReadiness(job, directionObs("/app/notes/5", "tester-a", "tester-b"), 8, nil); len(w) != 0 || plan == nil ||
		plan.object.Ref != "" || plan.direction != e3contract.ReadDirectionDeclaration || plan.owner != "tester-a" || plan.cross != "tester-b" {
		t.Fatalf("표식 계획 방향: %v %+v", w, plan)
	}
	// 한쪽이 지금 일반 회원 진술이 아니면 값 주인 기록과 상관없이 지금처럼 계정 확인 대기다(방향으로 우회하지 않는다).
	if _, err := r.setAccountRole("ARTEX", targetID, "tester-b", diagnosisprep.AccountRoleAdmin); err != nil {
		t.Fatal(err)
	}
	with, planWith := b.accessReviewReadiness(job, obs, 7, nil)
	without, planWithout := b.accessReviewReadiness(job, directionObs("/app/orders/41", "tester-a"), 7, nil)
	if planWith != nil || planWithout != nil || !containsAll(with, accessWaitAccountsUnconfirmed) || len(with) != len(without) {
		t.Fatalf("일반 회원 아님: %v / %v", with, without)
	}
}

// 실행 때 계획의 방향대로 동결 선언의 두 계정을 놓고, 계획 라벨이 동결 짝과 안 맞으면 요청 없이 끄도록 빈 계정을 넘긴다.
func TestReadPlanAccounts(t *testing.T) {
	a := e3contract.Account{Label: "tester-a", Authenticated: true, Role: e3contract.AccountRoleMember}
	b := e3contract.Account{Label: "tester-b", Authenticated: true, Role: e3contract.AccountRoleMember}
	for name, tc := range map[string]struct {
		plan         accessReviewPlan
		owner, cross string
	}{
		"declaration":          {accessReviewPlan{direction: e3contract.ReadDirectionDeclaration, owner: "tester-a", cross: "tester-b"}, "tester-a", "tester-b"},
		"observation same":     {accessReviewPlan{direction: e3contract.ReadDirectionObservation, owner: "tester-a", cross: "tester-b"}, "tester-a", "tester-b"},
		"observation reversed": {accessReviewPlan{direction: e3contract.ReadDirectionObservation, owner: "tester-b", cross: "tester-a"}, "tester-b", "tester-a"},
		"declaration reversed": {accessReviewPlan{direction: e3contract.ReadDirectionDeclaration, owner: "tester-b", cross: "tester-a"}, "", ""},
		"outside frozen pair":  {accessReviewPlan{direction: e3contract.ReadDirectionObservation, owner: "tester-c", cross: "tester-a"}, "", ""},
	} {
		owner, cross := readPlanAccounts(a, b, &tc.plan)
		if owner.Label != tc.owner || cross.Label != tc.cross || tc.owner == "" && (owner.Authenticated || cross.Authenticated) {
			t.Errorf("%s: %+v / %+v", name, owner, cross)
		}
	}
}

// 결정안 §3·§4 보류(지금 동작을 고정하는 회귀, §8-4). 값 주인 기록은 종류 맞춤·정책 범위를 넓히지 않는다.
func TestWordIDMatchingRegressionWithValueOwnerRecord(t *testing.T) {
	// 표식 종류만 선언 + 낱말 ID 관찰 + 값 주인 기록 → 종류에 맞지 않는다. 맞는 선언 종류가 없으면 2026-12-15부터 후보별 검토
	// 명세 경로라(계약 selected-access-review §4-3) 명세가 없는 동안 계획 없이 review_spec_needed로 기다린다.
	b, job, _, _ := directionTestRuntime(t, declarationTestInput())
	for _, path := range []string{"/app/notes/noteAlpha", "/app/notes/featured"} {
		obs := directionObs(path, "tester-a", "tester-b")
		if obs.Template != path {
			t.Fatalf("틀 추정이 바뀜(시험 전제): %s → %s", path, obs.Template)
		}
		if w, plan := b.accessReviewReadiness(job, obs, 7, nil); plan != nil || !containsAll(w, accessWaitReviewSpec) {
			t.Fatalf("%s: 표식 종류로 맞춤 %v %+v", path, w, plan)
		}
	}
	// 같은 고정 형제 경로 + 읽기 비교 종류 → 대체 맞춤으로 읽기 계획은 생기지만(표식 계획 아님), 확정 여부는 실행 때 소유 쪽 응답의
	// 소유자 칸 확인이 정한다(e3contract TestReadHorizontalFixedSiblingPathOwnershipUnverified).
	b, job, _, _ = directionTestRuntime(t, readTestInput())
	w, plan := b.accessReviewReadiness(job, directionObs("/app/orders/featured", "tester-a", "tester-b"), 7, nil)
	if len(w) != 0 || plan == nil || plan.object.ResourceType != "order" || plan.object.ObjectID != "featured" ||
		plan.candidate.PathPattern != "/app/orders/{id}" {
		t.Fatalf("고정 형제 경로 읽기 비교 맞춤: %v %+v", w, plan)
	}
}

func TestWordIDPolicyScopeRegression(t *testing.T) {
	r, _, target := accountTestTarget(t, true)
	answered := accessPolicyScope{Kind: accessPolicyObject, Method: "GET", PathTemplate: accessPolicyTemplate("/app/orders/orderAlpha")}
	if answered.PathTemplate != "/app/orders/orderAlpha" {
		t.Fatalf("낱말 ID 정책 범위 전제: %s", answered.PathTemplate)
	}
	if _, err := r.putAccessPolicy("ARTEX", target.ID, accessPolicyInput{Scope: answered, Choice: "owner_only", Source: accessPolicySourceFixture()}); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := r.currentAccessPolicy("ARTEX", target.ID, answered); err != nil || !ok {
		t.Fatalf("답한 범위: %v %v", ok, err)
	}
	// 낱말 ID 객체마다 범위가 따로이고, 고정 형제 경로에 같은 답을 다시 쓰지 않는다.
	for _, path := range []string{"/app/orders/orderBeta", "/app/orders/featured"} {
		scope := accessPolicyScope{Kind: accessPolicyObject, Method: "GET", PathTemplate: accessPolicyTemplate(path)}
		if _, ok, err := r.currentAccessPolicy("ARTEX", target.ID, scope); err != nil || ok {
			t.Fatalf("%s: 다른 낱말 ID 범위에 답을 재사용 %v %v", path, ok, err)
		}
	}
}
