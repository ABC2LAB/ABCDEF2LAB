package server

import (
	"strings"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
)

// Planner 계정 요약(계약 multi-account-authorization §6): 결속 정책의 라벨·역할·재확인 필요와 지금 인증 상태, E②가 그 계정 세션으로
// 귀속한 진단 요청 수만 싣는다. 귀속되지 않은 요청(섞임·세션 없음)·보내지 않은 요청은 어느 계정에도 세지 않는다. 결속 계정이
// 없으면 요약이 없다(Planner 입력 불변).
func TestE2HTTPPlannerAccountsFromBindingAndResults(t *testing.T) {
	auth := &E2HTTPFileAuth{Accounts: []E2HTTPFileAuthAccount{
		{Label: "tester-a", Role: diagnosisprep.AccountRoleMember, Credential: E2HTTPFilePin{SHA256: strings.Repeat("a", 64)}},
		{Label: "tester-b", RoleReconfirmRequired: true, Credential: E2HTTPFilePin{SHA256: strings.Repeat("b", 64)}},
	}}
	bindings := e2HTTPPlannerAccountBindings(auth)
	if len(bindings) != 2 || bindings[0].Ref != CandidateAccountRevision("tester-a", strings.Repeat("a", 64)) || !bindings[1].RoleReconfirmRequired {
		t.Fatalf("bindings: %+v", bindings)
	}
	if e2HTTPPlannerAccountBindings(nil) != nil {
		t.Fatal("no auth must give no planner accounts")
	}
	r := &E2HTTPRuntime{options: E2HTTPRuntimeOptions{Accounts: bindings}}
	obs := func(ref string, status int, forward bool) e2proxy.HTTPObservation {
		return e2proxy.HTTPObservation{RequestAccountRef: ref, StatusCode: status, ForwardAttempted: forward, ResponseComplete: forward}
	}
	refA := bindings[0].Ref
	task := &e2HTTPRuntimeTask{results: []e2runner.TrustedResult{
		{Call: e2proxy.CallResult{Observations: []e2proxy.HTTPObservation{obs(refA, 200, true), obs(refA, 403, true)}}},
		{Call: e2proxy.CallResult{Observations: []e2proxy.HTTPObservation{obs("", 200, true), obs(refA, 0, false), obs(strings.Repeat("f", 64), 200, true)}}},
	}}
	got := r.plannerAccountsLocked(task, map[string]string{"tester-a": E2HTTPAuthAuthenticated})
	want := []agent.E2HTTPPlannerAccount{
		{Label: "tester-a", Role: "member", Auth: E2HTTPAuthAuthenticated, Requests: 2, Denied: 1},
		{Label: "tester-b", RoleReconfirmRequired: true},
	}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("planner accounts: %+v", got)
	}
	if (&E2HTTPRuntime{}).plannerAccountsLocked(task, nil) != nil {
		t.Fatal("runtime without bound accounts produced a summary")
	}
}
