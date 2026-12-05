//go:build linux

package main

import (
	"fmt"
	"sort"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/server"
)

// shapeProductFollowupPolicy narrows a fresh task to exact, approved read and
// learned-login paths. It never carries the original E③ grant or reset gate.
func shapeProductFollowupPolicy(l *urlLoadedProfile, prepared productFollowupPrepared, stored db.FollowupPlan) (int64, error) {
	if l == nil || l.productTarget == nil || l.productConnection == nil || l.policy.Auth == nil ||
		len(prepared.plans) < 1 || prepared.allowMethod == nil || stored.Digest == "" ||
		stored.MaxRequests != len(prepared.plans)*10 || stored.RequestTimeoutMS != 10000 ||
		!time.Now().Before(stored.ExpiresAt) {
		return 0, errPreparation
	}
	need := map[string]bool{}
	for _, plan := range prepared.plans {
		need[plan.OwnerLabel], need[plan.CrossLabel] = true, true
	}
	if len(need) != 2 || len(prepared.methods) != 2 {
		return 0, errPreparation
	}
	var accounts []server.E2HTTPFileAuthAccount
	var productAccounts []productRunAccount
	for _, account := range l.policy.Auth.Accounts {
		if need[account.Label] {
			accounts = append(accounts, account)
		} else if raw := l.materials[account.Credential.File]; raw != nil {
			clear(raw)
			delete(l.materials, account.Credential.File)
		}
	}
	for _, account := range l.productAccounts {
		if need[account.Label] {
			productAccounts = append(productAccounts, account)
		}
	}
	if len(accounts) != 2 || len(productAccounts) != 2 || accounts[0].Label == accounts[1].Label {
		return 0, errPreparation
	}
	for _, account := range accounts {
		matched := false
		for _, current := range productAccounts {
			matched = matched || current.Label == account.Label && current.CredentialSHA256 == account.Credential.SHA256
		}
		if !matched {
			return 0, errPreparation
		}
	}
	l.productAccounts = productAccounts
	l.policy.Auth.Accounts = accounts
	l.policy.Auth.Login = nil
	l.policy.Auth.RuleRef = ""
	l.policy.Auth.ModelLogin = true
	l.policy.Auth.PasswordResponse = e2proxy.PasswordResponseModelVisible
	l.policy.LoginAttempts = nil
	l.policy.FollowupOnly = true
	// 이행점검 후속은 워크플로가 없는 프로그램 실행이다. 원본 회차가 워크플로 모드면 운영자 제외 경로만 최상위 칸으로 이어받아
	// E②가 송신마다 거부하게 한다(그냥 지우면 제외 경로 집행이 빠졌다 — 작업 16 종단에서 발견).
	detachFollowupWorkflow(&l.policy)
	l.policy.Evaluation = nil
	l.policy.ExplorationLoginEvidence, l.policy.ExplorationSourceDigest = "", ""
	l.policy.E3WriteConsent, l.policy.E3Resettable = false, false
	l.policy.SelectedAccountRef = ""
	l.policy.ApprovalMode = e2proxy.ApprovalPreauthorizedScope
	l.policy.HeaderMode = e2proxy.HeaderTestAccountPassthrough
	l.policy.CaseRef = "followup-" + stored.Digest
	l.policy.Rules = nil
	seen := map[string]bool{}
	add := func(method, path string) error {
		if !prepared.allowMethod(method, path) || seen[method+" "+path] {
			if seen[method+" "+path] {
				return nil
			}
			return errPreparation
		}
		seen[method+" "+path] = true
		ref := fmt.Sprintf("followup-%d", len(l.policy.Rules)+1)
		l.policy.Rules = append(l.policy.Rules, server.E2HTTPFileRule{Ref: ref, Origin: l.productTarget.Target.Origin,
			ConnectIP: l.productConnection.IP, TLSSPKISHA256: l.productConnection.SPKI,
			PathPrefix: path, PathMatch: "exact", PathScopeRef: ref, Methods: []string{method},
			ApprovalDisplay: server.RequestApprovalDisplay{QueryKeys: []string{}, JSONFields: []string{}}})
		return nil
	}
	labels := make([]string, 0, len(prepared.methods))
	for label := range prepared.methods {
		labels = append(labels, label)
	}
	sort.Strings(labels)
	for _, label := range labels {
		method := prepared.methods[label]
		if method.NeedsPrep() && add("GET", method.PrepPath()) != nil || add("POST", method.Path) != nil {
			return 0, errPreparation
		}
	}
	for _, plan := range prepared.plans {
		if add("GET", plan.Identity.Path) != nil || add("GET", plan.Path) != nil {
			return 0, errPreparation
		}
	}
	if len(l.policy.Rules) > 64 || l.profile.Budget.Requests < int64(stored.MaxRequests) ||
		l.policy.MaxRequests < uint64(stored.MaxRequests) || l.policy.Limits.MaxAttempts < uint64(stored.MaxRequests) ||
		l.policy.Limits.MaxCalls < stored.MaxRequests || l.policy.Limits.CallTimeoutMS < stored.RequestTimeoutMS ||
		l.profile.Budget.DurationSeconds < 1 {
		return 0, errPreparation
	}
	seconds := min(l.profile.Budget.DurationSeconds, int64(time.Until(stored.ExpiresAt).Seconds()))
	seconds = min(seconds, int64(stored.MaxRequests*10))
	if seconds < 1 {
		return 0, errPreparation
	}
	l.profile.Budget.Requests = int64(stored.MaxRequests)
	l.profile.Budget.ModelRequests, l.profile.Budget.InputTokens, l.profile.Budget.OutputTokens, l.profile.Budget.CostUSDMicros = 0, 0, 0, 0
	l.profile.Budget.DurationSeconds = seconds
	if l.profile.ValidUntil.After(stored.ExpiresAt) {
		l.profile.ValidUntil = stored.ExpiresAt
	}
	l.policy.MaxRequests = uint64(stored.MaxRequests)
	l.policy.Limits.MaxAttempts = uint64(stored.MaxRequests)
	l.policy.Limits.MaxCalls = stored.MaxRequests
	l.policy.Limits.MaxConcurrent = 1
	l.policy.Limits.RequestTimeoutMS = stored.RequestTimeoutMS
	l.policy.Limits.CallTimeoutMS = min(l.policy.Limits.CallTimeoutMS, int64(30*time.Second/time.Millisecond))
	l.policy.Runtime.MaxIntentRuns = 1
	l.policy.Runtime.WorkerTimeoutMS = seconds * 1000
	return seconds, nil
}

func (b *urlPreparationRuntime) issueRemediationFollowup(l *urlLoadedProfile, jobID string,
	actual server.FirstDiagnosisPreparedTask) (launchConfig, error) {
	if l == nil || !l.policy.FollowupOnly || l.policy.Auth == nil || l.policy.E3WriteConsent || l.policy.E3Resettable ||
		l.policy.CaseRef == "" || len(l.policy.Rules) < 2 {
		return launchConfig{}, errPreparation
	}
	return b.issueForPurpose(l, jobID, actual, issueRemediationFollowupRun, "", nil)
}
