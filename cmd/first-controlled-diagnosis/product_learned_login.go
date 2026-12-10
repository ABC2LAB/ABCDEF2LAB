package main

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/learnedlogin"
	"github.com/Autumn-27/artex/oracle"
	"github.com/Autumn-27/artex/server"
)

// 확정 단계 학습 로그인 재사용(docs/contracts/model-login-attempts.md §6·§6-1·§6-2).
//   - 담당(2026-11-26 #969 정정): 배운 방법의 저장(learned, 계정 저널 login_method_learned)과 계정 목록 API는 모델 로그인
//     PR(⑤-B, 최민준)이 하고, 이 파일은 E③ 재사용과 그 성공의 verified 줄(login_method_verified)만 쓴다.
//   - 재사용: 확정 단계 직전 다시 로그인은 이 회차 성공 방법을 먼저, 없으면 저장된 방법(⑤-B가 productLearnedMethodReader를
//     구현해야 쓸 수 있음)을 쓴다. 둘 다 없으면 지금 로그인 설정(9칸)으로 다시 로그인한다(전환 기간 호환). 배운 방법이 있는데
//     실패하면 로그인 설정으로 대신하지 않는다.
//   - 형제 검증 방법: 자기 방법이 없거나 낡은 검증 전용 계정은 같은 대상 다른 계정의 verified 방법 모양을 빌린다
//     (product_sibling_login_method.go). 빌린 방법의 성공은 verified 줄로 남기지 않는다.
//   - 검증: 프로그램 로그인 세션으로 연 확정 단계 신원 응답이 열림이고 같은 경로의 세션 없는 대조 응답이 막힘이며, 두 계정의
//     신원이 다르고, 그 사이 세션이 바뀌지 않았고, 확정 단계가 끝까지 돌았을 때만 succeeded이고 verified 줄을 남긴다.

// verifySelection은 고른 이 회차 성공 행의 transport_ref를 감사 근거와 대조하고 출처 확인 수준을 남긴다. 감사 조회가
// 연결되지 않았으면 진단 행은 대조할 수 없다.
func (ll *productLearnedLogin) verifySelection(label string, sel learnedlogin.Selection) learnedlogin.Reason {
	ll.mu.Lock()
	audit := ll.audit
	evidence, evidencePresent, evidenceErr := ll.explorationEvidence, ll.explorationEvidencePresent, ll.explorationEvidenceErr
	ll.mu.Unlock()
	provenance, reason := learnedlogin.Provenance(""), learnedlogin.Reason("")
	if sel.Row.Stage == learnedlogin.StageExploration && (ll.explorationEvidenceRequired || evidencePresent || evidenceErr != nil) {
		if ll.invalidExplorationEvidence() || evidenceErr != nil || evidence == nil || sel.Row.RunRef != ll.runRef {
			reason = learnedlogin.ReasonTransportUnverified
		} else {
			provenance, reason = learnedlogin.VerifyExplorationEvidence(sel.Row, *evidence, ll.jobID, ll.targetID, ll.revision)
		}
	} else {
		// Prior runs have no boundary projection. Keep their explicit
		// exploration_unaudited status until the team decides migration policy.
		provenance, reason = learnedlogin.VerifyTransport(sel.Row, ll.runRef, audit)
	}
	if reason == "" {
		if sourceReason := learnedlogin.VerifyFieldSources(sel.Row, ll.runRef, evidence, audit); sourceReason != "" {
			reason = sourceReason
		}
	}
	ll.mu.Lock()
	defer ll.mu.Unlock()
	if ll.provenance == nil {
		ll.provenance = map[string]learnedlogin.Provenance{}
	}
	if reason != "" {
		delete(ll.provenance, label)
		return reason
	}
	if ll.provenance[label] != provenance {
		log.Printf("[e3-confirmation] 회차 %s 배운 방법 출처: %s", ll.jobID, provenance)
	}
	ll.provenance[label] = provenance
	return ""
}

// The protected projection and the login rows are separate inputs. Compare
// both with the current run policy even when a v2 file appears in a legacy run.
func (ll *productLearnedLogin) invalidExplorationEvidence() bool {
	if ll.explorationEvidenceErr != nil {
		return true
	}
	if !ll.explorationEvidencePresent {
		return ll.explorationEvidenceRequired
	}
	e := ll.explorationEvidence
	if e == nil || e.RunRef != ll.runRef || e.JobID != ll.jobID || e.TargetRef != ll.targetID || e.TargetRevision != ll.revision {
		return true
	}
	if e.Schema == learnedlogin.ExplorationEvidenceSchema {
		return ll.taskID <= 0 || e.TaskID != strconv.FormatInt(ll.taskID, 10) || ll.sourceDigest == "" || e.SourceDigest != ll.sourceDigest
	}
	return ll.explorationEvidenceRequired
}

// setAudit은 이 실행의 E② 감사 결과 조회를 붙인다(확정 단계가 실행을 받은 뒤).
func (ll *productLearnedLogin) setAudit(lookup func(callRef, attemptID string) (learnedlogin.AuditedSend, bool)) {
	ll.mu.Lock()
	defer ll.mu.Unlock()
	ll.audit = lookup
}

// e2AuditLookup은 실행의 감사 완료 사건(기록기에 쓴 뒤에만 메모리 목록에 들어감)에서 시도 하나의 결과 사건을 찾는다.
func e2AuditLookup(execution *e2proxy.Execution) func(callRef, attemptID string) (learnedlogin.AuditedSend, bool) {
	return func(callRef, attemptID string) (learnedlogin.AuditedSend, bool) {
		if execution == nil {
			return learnedlogin.AuditedSend{}, false
		}
		var after uint64
		for {
			page := execution.Events(after, 0)
			if len(page) == 0 {
				return learnedlogin.AuditedSend{}, false
			}
			for _, ev := range page {
				after = ev.Index
				if ev.Stage != "result" || ev.CallRef != callRef || ev.AttemptID != attemptID {
					continue
				}
				return learnedlogin.AuditedSend{CallRef: ev.CallRef, AttemptID: ev.AttemptID, RunRef: ev.Scope.RunRef,
					ModelCall: ev.Program == "" && ev.E3Audit == nil && ev.IntentID > 0, Method: ev.Method, Allowed: ev.Decision == "allowed",
					RequestWritten: ev.RequestWritten, ResponseReceived: ev.ResponseReceived, ResponseComplete: ev.ResponseComplete,
					StatusCode: ev.StatusCode, AuditComplete: ev.AuditComplete}, true
			}
		}
	}
}

// productLearnedLoginMaxFailures는 같은 아이디의 회차당 연속 실패 상한이다(계약 §5 기본 3, 사용자 결정 2026-11-26).
const productLearnedLoginMaxFailures = 3

// login_method_verified 줄의 고정 값이다(계약 §6-1-2).
const (
	productLoginVerifiedStage    = learnedlogin.StageConfirmation
	productLoginVerifiedEvidence = "e3_relogin"
)

// productLearnedMethodReader는 대상 계정 저널의 배운 방법(learned)을 읽는 경계다. 저장은 모델 로그인 PR(⑤-B)이 하므로 그
// PR이 레지스트리에 구현한다. 구현이 없으면(지금 dev) 저장된 방법은 쓰지 않는다. 결속한 대상 판·자격 판과 같은 방법만 준다.
type productLearnedMethodReader interface {
	learnedLoginMethod(targetID, label string, revision uint64, credentialSHA256 string) (learnedlogin.Learned, learnedlogin.Reason)
}

// productLoginVerified는 계정의 마지막 login_method_verified 줄이다. 값은 없다.
type productLoginVerified struct {
	methodSHA256     string
	targetRevision   uint64
	credentialSHA256 string
	runRef           string
	attemptRef       string
	at               time.Time
	// cleared는 선택 후보 로그인 실패·결과 불명으로 이 검증의 현재 유효성을 해제했다는 뜻이다(login_method_verified_cleared,
	// candidate_login_reservation.go). 줄 자체는 남고 상태 계산에서만 빠진다. 같은 방법의 새 검증 줄이 오면 새 값으로 바뀐다.
	cleared       bool
	clearedReason string
}

var (
	productLoginRunRef     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	productLoginAttemptRef = regexp.MustCompile(`^` + learnedlogin.StageConfirmation + `-[1-9][0-9]{0,8}$`)
)

// replayLoginMethodVerified는 login_method_verified 줄을 반영한다. 그때 계정이 있고, 그때 자격 판에 묶였으며, 칸이 계약
// 모양이어야 한다. learned 방법과의 대조는 상태를 계산할 때 한다(계약 §6-1-2: "지금 learned 방법의 해시와 같을 때만 상태에
// 반영"). 그래서 learned 저장이 아직 없거나 다른 방법이어도 줄 자체는 받는다. 같은 방법의 앞선 줄보다 대상 판·시각이 앞서면
// 쓰는 쪽(recordLoginMethodVerified)이 만들지 않는 줄이라 저널 손상이다.
func (r *productTargetRegistry) replayLoginMethodVerified(rec productTargetRecord, e productAccountEvent) error {
	st := r.accounts[e.TargetID][e.Label]
	if st == nil || !urlDigestValid(e.MethodSHA256) || !urlDigestValid(e.CredentialSHA256) || e.CredentialSHA256 != st.credentialSHA256 ||
		!productLoginRunRef.MatchString(e.RunRef) || e.Stage != productLoginVerifiedStage || !productLoginAttemptRef.MatchString(e.AttemptRef) ||
		e.Evidence != productLoginVerifiedEvidence || e.Login != nil || e.StatementSHA256 != "" || e.JobRef != "" {
		return errPreparation
	}
	if cur := st.loginVerified[e.MethodSHA256]; cur != nil && (e.TargetRevision < cur.targetRevision || e.At.Before(cur.at)) {
		return errPreparation
	}
	if st.loginVerified == nil {
		st.loginVerified = map[string]*productLoginVerified{}
	}
	st.loginVerified[e.MethodSHA256] = &productLoginVerified{methodSHA256: e.MethodSHA256, targetRevision: e.TargetRevision, credentialSHA256: e.CredentialSHA256,
		runRef: e.RunRef, attemptRef: e.AttemptRef, at: e.At}
	return nil
}

// loginMethodVerifiedFor는 계정 목록 API(⑤-B)가 상태를 계산할 때 쓴다. 지금 배운 방법의 해시(learnedMethodSHA256)로 그 방법의
// verified 줄을 찾고, 그 줄이 지금 대상 판·지금 자격 판과 같으며 그 방법이 지금 것이 된 뒤(methodSince, ⑤-B가 다른 방법에서
// 이 방법으로 바꾼 시각. 같은 방법을 다시 배우면 바뀌지 않음)에 검증됐을 때만 준다. 아니면 nil(verified 아님)이다. 그래서
// "A 검증 → B 배움 → A 다시 배움"에서 옛 A 검증은 다시 보이지 않는다(§6-1-1: 방법이 바뀌면 이전 검증 표시는 버림).
func loginMethodVerifiedFor(rec productTargetRecord, st *productAccountState, learnedMethodSHA256 string, methodSince time.Time) *productLoginVerified {
	v := st.loginVerified[learnedMethodSHA256]
	// 같은 시각의 검증은 그 방법이 지금 것이 된 뒤라고 단정할 수 없어 인정하지 않는다(시각이 같으면 순서를 추정하지 않음).
	if v == nil || v.cleared || learnedMethodSHA256 == "" || v.targetRevision != rec.Target.Revision || st.credentialSHA256 == "" ||
		v.credentialSHA256 != st.credentialSHA256 || !v.at.After(methodSince) {
		return nil
	}
	out := *v
	return &out
}

// recordLoginMethodVerified는 확정 단계 프로그램 로그인이 그 방법(methodSHA256)으로 성공했다고 남긴다. at은 성공을 판정한
// 시각이다. 회차를 시작할 때 결속한 대상 판·자격 판이 지금도 같을 때만 쓴다(재현 도중 판이 바뀐 오래된 결과는 남기지 않음).
// 같은 방법·판·자격의 verified가 이미 있거나 같은 방법의 더 뒤 결과가 있으면 다시 쓰지 않는다. 레지스트리 잠금 안에서
// 확인하고 쓴다.
func (r *productTargetRegistry) recordLoginMethodVerified(targetID, label string, boundRevision uint64, boundCredential, methodSHA256, runRef, attemptRef string, at time.Time) (bool, error) {
	if !urlDigestValid(methodSHA256) || !productLoginRunRef.MatchString(runRef) || !productLoginAttemptRef.MatchString(attemptRef) || at.IsZero() {
		return false, errPreparation
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.check() != nil {
		return false, errPreparation
	}
	rec, ok := r.records[targetID]
	if !ok {
		return false, errPreparation
	}
	st := r.accounts[targetID][label]
	if st == nil || rec.Target.Revision != boundRevision || st.credentialSHA256 == "" || st.credentialSHA256 != boundCredential {
		return false, nil
	}
	// 해제된 검증(login_method_verified_cleared)은 같은 판·자격이어도 다시 검증할 수 있다.
	if cur := st.loginVerified[methodSHA256]; cur != nil && (!cur.cleared && cur.targetRevision == boundRevision && cur.credentialSHA256 == boundCredential ||
		at.UTC().Before(cur.at)) {
		return false, nil
	}
	if err := r.appendAccount(productAccountEvent{TargetID: targetID, Label: label, Action: accountLoginMethodVerified, Actor: rec.Principal, At: at.UTC(),
		TargetRevision: boundRevision, CredentialSHA256: boundCredential, MethodSHA256: methodSHA256, RunRef: runRef, Stage: productLoginVerifiedStage,
		AttemptRef: attemptRef, Evidence: productLoginVerifiedEvidence}); err != nil {
		return false, errPreparation
	}
	return true, nil
}

// usableLearnedAccounts는 확정 단계 계정 역할에 배운 방법을 반영한다(계약 §6·§6-1: 이 회차 성공이나 저장된 방법이 있으면 그
// 계정을 확정 단계에 쓰고, 둘 다 없을 때만 쓰지 않는다). 인증 결과가 authenticated가 아니어도 쓸 수 있는 배운 방법이 있으면
// Authenticated로 둔다. 실제 인증은 확정 직전 다시 로그인과 바로 뒤의 신원 확인이 정한다(실패하면 신원 미확인 UNDECIDABLE).
func usableLearnedAccounts(owner, cross e3contract.Account, usable func(label string) bool) (e3contract.Account, e3contract.Account) {
	for _, acct := range []*e3contract.Account{&owner, &cross} {
		if acct.Label != "" && !acct.Authenticated && usable != nil && usable(acct.Label) {
			acct.Authenticated = true
		}
	}
	return owner, cross
}

// productLearnedLogin은 회차 하나의 확정 단계 학습 로그인 재사용 상태다.
type productLearnedLogin struct {
	registry *productTargetRegistry
	// stored는 저장된 배운 방법을 읽는 경계다(⑤-B가 레지스트리에 구현). 없으면 이 회차 방법만 쓴다.
	stored   productLearnedMethodReader
	runsDir  string
	jobID    string
	targetID string
	// revision은 회차를 시작할 때 결속한 대상 판이다.
	revision     uint64
	taskID       int64
	sourceDigest string
	runRef       string
	// credentials는 실행 정책에 결속한 계정별 자격 판이다.
	credentials map[string]string
	selections  map[string]learnedlogin.Selection
	rows        []learnedlogin.Row
	rowsErr     error
	failures    map[string]int
	// failureGuard는 기록 집계가 바뀌어도 줄여서는 안 되는 재로그인 차단용 수다.
	failureGuard map[string]int
	// borrowFailed는 이 회차에 실패한 빌린 방법(계정·방법 해시)이다. 같은 회차에서 다시 빌리지 않는다.
	borrowFailed map[string]bool
	nextAttempt  int
	// identityPath는 동결 선언의 신원 경로다. 세션 없는 대조 요청을 이 경로로 한 번 보낸다.
	identityPath string

	mu sync.Mutex
	// audit은 이 실행의 E② 감사 결과 조회다(transport_ref 대조). provenance는 계정별 출처 확인 수준이다.
	audit      func(callRef, attemptID string) (learnedlogin.AuditedSend, bool)
	provenance map[string]learnedlogin.Provenance
	// Boundary observations are handed over independently from login-attempt
	// rows. A damaged present file blocks reuse; absent means a legacy run.
	explorationEvidence         *learnedlogin.ExplorationEvidence
	explorationEvidencePresent  bool
	explorationEvidenceErr      error
	explorationEvidenceRequired bool
	contrast                    *server.E2HTTPLoginContrastResult
	attempts                    map[string]*productProgramLogin
	identity                    map[string]e3contract.Observation
}

// productProgramLogin은 확정 단계에서 계정 하나를 배운 방법으로 다시 로그인한 결과다.
type productProgramLogin struct {
	learned learnedlogin.Learned
	result  server.E2HTTPLearnedLoginResult
	row     learnedlogin.Row
	// contrastProbes는 이 시도 동안 보낸 대조 요청 수다.
	contrastProbes int
	// from은 형제 계정의 verified 방법을 빌린 시도일 때 그 계정 라벨이다(자기 방법이면 빈 값). 빌린 시도는 성공해도
	// verified 줄을 쓰지 않고, 시도 행(method_from)과 진단 로그(login_method_from)에 빌린 방법으로 따로 남는다.
	from string
}

// newProductLearnedLogin은 회차 기록과 실행 정책에서 다시 로그인할 때 필요한 제한을 모은다.
// 이력 오류나 인계 실패가 있으면 저장된 방법과 기존 로그인 설정을 모두 거부한다.
func newProductLearnedLogin(registry *productTargetRegistry, runsDir, jobID string, target productTargetRecord, runRef string, credentials map[string]string, identityPath string) *productLearnedLogin {
	ll := &productLearnedLogin{registry: registry, runsDir: runsDir, jobID: jobID, targetID: target.Target.ID, revision: target.Target.Revision,
		runRef: runRef, credentials: credentials, identityPath: identityPath, attempts: map[string]*productProgramLogin{}, identity: map[string]e3contract.Observation{}}
	if reader, ok := any(registry).(productLearnedMethodReader); ok && registry != nil {
		ll.stored = reader
	}
	labels := make([]string, 0, len(credentials))
	for label := range credentials {
		labels = append(labels, label)
	}
	var skipped int
	ll.rows, skipped, ll.rowsErr = learnedlogin.ReadConfirmationHistory(filepath.Join(runsDir, jobID, "state"))
	if evidence, found, err := learnedlogin.ReadExplorationEvidence(filepath.Join(runsDir, jobID, "state")); err != nil {
		ll.explorationEvidencePresent, ll.explorationEvidenceErr = found, err
	} else if found {
		ll.explorationEvidencePresent, ll.explorationEvidence = true, &evidence
	}
	if ll.rowsErr != nil {
		log.Printf("[e3-confirmation] 회차 %s 로그인 시도 기록을 읽지 못함 (%s, 형식 오류 %d건)", jobID, learnedlogin.ReasonRecordInvalid, skipped)
	} else {
		ll.selections = learnedlogin.Select(ll.rows, runRef, labels)
	}
	ll.failures, ll.failureGuard = learnedlogin.ReplayFailureCounts(ll.rows, runRef, productLearnedLoginMaxFailures)
	ll.nextAttempt = learnedlogin.NextAttemptNumber(ll.rows)
	return ll
}

// plan은 계정의 확정 단계 로그인 방법이다: 이 회차 적격 성공 → 저장된 방법 → 없음(사유).
func (ll *productLearnedLogin) plan(label string) (learnedlogin.Learned, string, learnedlogin.Reason) {
	if ll.rowsErr != nil {
		return learnedlogin.Learned{}, "", learnedlogin.ReasonRecordInvalid
	}
	if ll.invalidExplorationEvidence() {
		return learnedlogin.Learned{}, "", learnedlogin.ReasonTransportUnverified
	}
	credential, bound := ll.credentials[label]
	if !bound {
		return learnedlogin.Learned{}, "", learnedlogin.ReasonCredentialUnavailable
	}
	if sel, ok := ll.selections[label]; ok {
		if sel.Reason == "" {
			// 이 회차 성공 행이 실제로 나간 요청인지 감사 근거와 대조한다(§6-2 출처 결속). 대조하지 못하면 그 방법을 쓰지 않고
			// 저장 방법·로그인 설정으로 넘어가지도 않는다(신뢰할 수 없는 기록).
			if reason := ll.verifySelection(label, sel); reason != "" {
				return learnedlogin.Learned{}, "", reason
			}
			return sel.Learned, "current_run", ""
		}
		if sel.Reason != learnedlogin.ReasonNone {
			return learnedlogin.Learned{}, "", sel.Reason
		}
	}
	if ll.stored == nil {
		return learnedlogin.Learned{}, "", learnedlogin.ReasonNone
	}
	stored, reason := ll.stored.learnedLoginMethod(ll.targetID, label, ll.revision, credential)
	if reason == "" {
		return stored, "stored", ""
	}
	// 자기 방법이 없거나 낡은 검증 전용 계정은 같은 대상 다른 계정의 verified 방법 모양을 빌린다(§6-2 형제 검증 방법).
	// 검증 전용이 아니면 형제 쪽은 learned_login_none이라 원래 사유를 그대로 돌려준다.
	if sibling, ok := ll.stored.(productSiblingMethodReader); ok && siblingFallback(reason) {
		borrowed, from, siblingReason := sibling.siblingVerifiedLoginMethod(ll.targetID, label, ll.revision, credential)
		switch {
		case siblingReason == "":
			return borrowed, productSiblingLoginSource + ":" + from, ""
		case siblingReason != learnedlogin.ReasonNone:
			return learnedlogin.Learned{}, "", siblingReason
		}
	}
	return learnedlogin.Learned{}, "", reason
}

// usable은 그 계정에 확정 단계에서 쓸 배운 방법(이 회차 성공 또는 저장된 방법)이 있는지다.
func (ll *productLearnedLogin) usable(label string) bool {
	_, _, reason := ll.plan(label)
	return reason == ""
}

// relogin은 확정 단계 직전 다시 로그인이다. 이력이 불명확하면 차단하고 배운 방법이 없는 경우에만 기존 설정을 검토한다.
// 대상에 보낸 요청 수를 돌려준다.
func (ll *productLearnedLogin) relogin(ctx context.Context, label string, learned server.E2HTTPLearnedRelogin, legacy server.E2HTTPAccountRelogin) int {
	plan, source, reason := ll.plan(label)
	if reason != "" {
		log.Printf("[e3-confirmation] 회차 %s 배운 로그인 방법 없음: %s", ll.jobID, reason)
		// 형제 방법이 모호해 못 고른 것은 배운 방법이 없는 것과 같아 로그인 설정을 검토한다.
		if reason != learnedlogin.ReasonNone && reason != learnedlogin.ReasonSiblingAmbiguous || legacy == nil {
			return 0
		}
		if refusal := ll.reloginRefusal(label, true); refusal != "" {
			log.Printf("[e3-confirmation] 회차 %s 기존 설정으로 다시 로그인 차단: %s", ll.jobID, refusal)
			return 0
		}
		result := legacy.Relogin(ctx, label)
		log.Printf("[e3-confirmation] 회차 %s 확정 전 다시 로그인(로그인 설정): %s", ll.jobID, result)
		if server.E2HTTPAuthSent(result) {
			return 1
		}
		return 0
	}
	if learned == nil {
		return 0
	}
	if refusal := ll.reloginRefusal(label, false); refusal != "" {
		log.Printf("[e3-confirmation] 회차 %s 배운 방법으로 다시 로그인 차단: %s", ll.jobID, refusal)
		return 0
	}
	from, borrowed := strings.CutPrefix(source, productSiblingLoginSource+":")
	if !borrowed {
		from = ""
	}
	if borrowed && ll.borrowedFailed(label, plan.Method) {
		log.Printf("[e3-confirmation] 회차 %s 빌린 로그인 방법이 이 회차에 이미 실패해 다시 보내지 않음", ll.jobID)
		return 0
	}
	requests, probes := 0, 0
	ll.mu.Lock()
	tryContrast := ll.contrast == nil && ll.identityPath != ""
	ll.mu.Unlock()
	if tryContrast {
		res := learned.LoginContrast(ctx, ll.identityPath)
		ll.mu.Lock()
		ll.contrast = &res
		ll.mu.Unlock()
		if res.Sent {
			requests++
			probes++
		}
	}
	res := learned.LearnedRelogin(ctx, server.E2HTTPLearnedLoginRequest{Label: label, Method: plan.Method, PriorFailures: ll.failureGuardCopy(),
		MaxFailures: productLearnedLoginMaxFailures, MethodFrom: from})
	requests += res.Requests
	log.Printf("[e3-confirmation] 회차 %s 확정 전 다시 로그인(배운 방법·%s): %s %s 요청 %d", ll.jobID, source, res.Result, res.Reason, res.Requests)
	attempt := &productProgramLogin{learned: plan, result: res, contrastProbes: probes, from: from}
	attempt.row = ll.programRow(label, attempt)
	ll.mu.Lock()
	ll.attempts[label] = attempt
	if borrowed && attempt.row.Outcome == learnedlogin.OutcomeFailed {
		if ll.borrowFailed == nil {
			ll.borrowFailed = map[string]bool{}
		}
		ll.borrowFailed[label+"\x00"+plan.Method.Digest()] = true
	}
	if attempt.row.Outcome == learnedlogin.OutcomeFailed && !attempt.row.EndpointRejected && res.Identifier != "" {
		ll.failures[res.Identifier]++
		ll.failureGuard[res.Identifier]++
	}
	ll.mu.Unlock()
	ll.appendRow(attempt.row)
	return requests
}

// borrowedFailed는 이 회차에서 이 계정이 같은 모양의 빌린 방법으로 이미 실패했는지다. 빌린 방법은 그 계정이 써 본 적이 없는
// 모양이고, 같은 모양·같은 자격이면 결과도 같아 다시 보내도 근거는 늘지 않고 같은 아이디 연속 실패만 쌓인다(관리자 계정을
// 잠그는 대상이면 시험 계정이 잠길 수 있음, jsang01 #1270). 경로·메서드 거절(404·405)도 모양이 맞지 않는다는 뜻이라 같이 본다.
// 프로세스가 다시 떠도 지키도록 회차 시도 기록(ll.rows)도 본다.
func (ll *productLearnedLogin) borrowedFailed(label string, m learnedlogin.Method) bool {
	ll.mu.Lock()
	defer ll.mu.Unlock()
	if ll.borrowFailed[label+"\x00"+m.Digest()] {
		return true
	}
	for _, row := range ll.rows {
		if row.RunRef == ll.runRef && row.Stage == learnedlogin.StageConfirmation && row.Actor == learnedlogin.ActorProgram &&
			row.AccountLabel == label && row.Outcome == learnedlogin.OutcomeFailed && rowLoginShape(row, m) {
			return true
		}
	}
	return false
}

// rowLoginShape는 시도 행이 방법 m의 요청 모양(메서드·경로·형식·칸 이름)으로 보낸 것인지다. 행에는 방법 해시가 없어 칸으로 맞춘다.
func rowLoginShape(row learnedlogin.Row, m learnedlogin.Method) bool {
	return row.Method == m.Method && row.Path == m.Path && row.Format == m.Format && row.IdentifierField == m.IdentifierField &&
		row.PasswordField == m.PasswordField && slices.Equal(row.OtherFields, m.OtherFields) && slices.Equal(row.FieldsFromResponse, m.FieldsFromResponse)
}

// reloginRefusal은 결과 불명 시도를 다시 보내지 않는다. 기존 설정 경로에는 아이디별 상한 전달 경계가
// 없으므로 다른 아이디라고 확인할 수 없는 회차 차단도 풀지 않는다.
func (ll *productLearnedLogin) reloginRefusal(label string, legacy bool) learnedlogin.Reason {
	ll.mu.Lock()
	defer ll.mu.Unlock()
	if legacy {
		for _, count := range ll.failureGuard {
			if count >= productLearnedLoginMaxFailures {
				return learnedlogin.ReasonAttemptsExhausted
			}
		}
	}
	for _, row := range ll.rows {
		if row.RunRef == ll.runRef && (row.Outcome == learnedlogin.OutcomeUnknown || row.Transport == learnedlogin.TransportUnknown) &&
			(legacy || row.AccountLabel == "" || row.AccountLabel == label) {
			return learnedlogin.ReasonResultUnknown
		}
	}
	if prior := ll.attempts[label]; prior != nil && prior.row.Outcome == learnedlogin.OutcomeUnknown {
		return learnedlogin.ReasonResultUnknown
	}
	return ""
}

func (ll *productLearnedLogin) failureGuardCopy() map[string]int {
	ll.mu.Lock()
	defer ll.mu.Unlock()
	return maps.Clone(ll.failureGuard)
}

// programRow는 확정 단계 프로그램 로그인 한 행이다(§3, actor program·stage confirmation). 로그인 응답만 본 결과이고,
// 성공 여부(대조)는 확정 단계 뒤 finish가 같은 시도 행을 덧붙여 정한다.
func (ll *productLearnedLogin) programRow(label string, a *productProgramLogin) learnedlogin.Row {
	m, res := a.learned.Method, a.result
	ll.mu.Lock()
	n := ll.nextAttempt
	ll.nextAttempt++
	prior := ll.failures[res.Identifier]
	ll.mu.Unlock()
	at := res.At
	if at.IsZero() {
		at = time.Now().UTC()
	}
	row := learnedlogin.Row{Schema: learnedlogin.RowSchema, AttemptRef: learnedlogin.StageConfirmation + "-" + strconv.Itoa(n), RunRef: ll.runRef,
		Stage: learnedlogin.StageConfirmation, Actor: learnedlogin.ActorProgram, TransportRef: "", At: at.Format(time.RFC3339Nano),
		AccountLabel: label, Identifier: res.Identifier, PasswordRegistered: res.Identifier != "", Method: m.Method, Path: m.Path,
		QueryKeys: []string{}, Format: m.Format, IdentifierField: m.IdentifierField, PasswordField: m.PasswordField,
		OtherFields: append([]string{}, m.OtherFields...), FieldsFromResponse: append([]string{}, m.FieldsFromResponse...),
		Status: res.Status, RedirectPath: res.RedirectPath, LoginFormReturned: res.LoginFormReturned, SessionSource: learnedlogin.SourceNone,
		SessionNames: []string{}, SessionSeenAnonymous: []string{}, Followup: learnedlogin.FollowupNone, ContrastProbes: a.contrastProbes,
		ConsecutiveFailures: prior, MethodFrom: a.from}
	switch res.Transport {
	case learnedlogin.TransportSent:
		row.Transport, row.TransportRef = learnedlogin.TransportSent, res.TransportRef
	case learnedlogin.TransportUnknown:
		row.Transport, row.TransportRef, row.Outcome = learnedlogin.TransportUnknown, res.TransportRef, learnedlogin.OutcomeUnknown
		return row
	default:
		row.Transport, row.Outcome, row.Refusal = learnedlogin.TransportNotSent, learnedlogin.OutcomeNotSent, string(res.Reason)
		if row.Refusal == "" {
			row.Refusal = string(learnedlogin.ReasonNotSent)
		}
		return row
	}
	switch {
	case res.Result == server.E2HTTPAuthAuthenticated:
		row.SessionSource, row.SessionNames, row.SessionSentAs = m.SessionSource, append([]string{}, m.SessionNames...), m.SessionSentAs
		row.Outcome = learnedlogin.OutcomeUnconfirmed
	case res.Reason == learnedlogin.ReasonAuthUnconfirmed:
		// 응답을 끝까지 판정하지 못했다(보류). 실패 신호를 본 것이 아니므로 연속 실패에 세지 않는다.
		row.Outcome = learnedlogin.OutcomeUnconfirmed
	case res.Status == http.StatusNotFound || res.Status == http.StatusMethodNotAllowed:
		// 경로·메서드 거절은 자격을 확인하기 전 응답이라 연속 실패에 세지 않는다(모델 로그인 계약 §4).
		row.Outcome, row.EndpointRejected = learnedlogin.OutcomeFailed, true
	default:
		row.Outcome = learnedlogin.OutcomeFailed
		row.ConsecutiveFailures = prior + 1
	}
	return row
}

// observeIdentity는 확정 단계 신원 관찰을 받는다(Transport 감싸기). 계정마다 처음 관찰만 쓴다.
func (ll *productLearnedLogin) observeIdentity(label string, obs e3contract.Observation) {
	ll.mu.Lock()
	defer ll.mu.Unlock()
	// 두 계정 신원이 다른지도 보므로 배운 방법을 쓰지 않은 계정의 신원도 받는다. 확정 단계 신원은 다시 로그인 뒤에만 나간다.
	if _, seen := ll.identity[label]; !seen {
		ll.identity[label] = obs
	}
}

// finish는 확정 단계가 끝난 뒤 프로그램 로그인 성공을 판정하고(행 덧붙이기), 이 회차 배운 방법과 검증 결과를 계정 저널에
// 남긴다. bindingRef는 지금 계정 결속 참조다(다시 로그인 뒤 세션이 바뀌었는지 본다). accepted는 확정 단계가 끝까지 돌아
// (completed) 신원 확인을 통과시킨 판정의 근거 호출이다(E② 봉인 대조·관찰 검증을 지난 신원 관찰만 든다). 신원 탭은 그
// 검증 전에 관찰을 받으므로, 근거에 들지 않은 관찰(진위 실패·봉인 조회 시한 끝·중단·꺼진 회차)로는 성공을 세우지 않는다
// (Codex 2·3차 리뷰).
func (ll *productLearnedLogin) finish(bindingRef func(label string) string, accepted map[productEvidenceKey]bool) {
	ll.mu.Lock()
	attempts := make(map[string]*productProgramLogin, len(ll.attempts))
	for k, v := range ll.attempts {
		attempts[k] = v
	}
	identity := make(map[string]e3contract.Observation, len(ll.identity))
	for k, v := range ll.identity {
		identity[k] = v
	}
	contrast := ll.contrast
	ll.mu.Unlock()
	loginPaths := map[string]bool{}
	for _, a := range attempts {
		for _, p := range a.result.LoginPaths {
			loginPaths[p] = true
		}
	}
	paths := make([]string, 0, len(loginPaths))
	for p := range loginPaths {
		paths = append(paths, p)
	}
	// 세션 없는 대조 요청은 동결 선언의 신원 경로로 나가므로 신원 관찰과 같은 URL이다. 막힘이거나, 404이고 그 계정의 신원 응답이
	// 200이면 대조다(learnedlogin.Contrasts, 모델 로그인 판정과 같은 §4 규칙). 404 짝을 빼면 자원을 404로 숨기는 API는 확정이 나도
	// verified가 남지 않아 이행점검이 login_method_unverified로 막힌다(12/10 crAPI 체인).
	contrastSent := contrast != nil && contrast.Sent && contrast.Reason == ""
	// 두 계정(A·B) 신원이 다르다는 근거는 정상 신원 관찰이 둘 이상 있고 그 값이 서로 다를 때만이다. 상대 계정 관찰이 없으면
	// 값이 "하나뿐"이어도 다르다는 근거가 아니다(Codex 리뷰).
	normalIdentity := func(label string, obs e3contract.Observation) bool {
		// 신원 관찰에는 리다이렉트 목적지가 없으므로 2xx만 열림으로 본다(로그인 화면으로 가는 3xx를 열림으로 세지 않게).
		return accepted[evidenceKey(obs.Ref)] && obs.AccountLabel == label && obs.Sent && obs.ResponseComplete && obs.Normal == oracle.StateYes && obs.SubjectDigest != "" &&
			obs.StatusCode >= 200 && obs.StatusCode <= 299 && learnedlogin.Open(obs.StatusCode, "", paths)
	}
	digests, subjects := map[string]int{}, 0
	for label, obs := range identity {
		if normalIdentity(label, obs) {
			digests[obs.SubjectDigest]++
			subjects++
		}
	}
	verified := map[string]*productProgramLogin{}
	for label, a := range attempts {
		if a.row.Outcome != learnedlogin.OutcomeUnconfirmed || a.result.Result != server.E2HTTPAuthAuthenticated {
			continue
		}
		obs, ok := identity[label]
		open := ok && normalIdentity(label, obs) && subjects >= 2 && digests[obs.SubjectDigest] == 1
		same := bindingRef != nil && a.result.BindingRef != "" && bindingRef(label) == a.result.BindingRef
		row := a.row
		contrasted := contrastSent && learnedlogin.Contrasts(contrast.Status, contrast.RedirectPath, obs.StatusCode, paths)
		if open && contrasted && same {
			row.Outcome, row.Followup, row.ContrastSource, row.ConsecutiveFailures = learnedlogin.OutcomeSucceeded, learnedlogin.FollowupContrast, learnedlogin.ContrastProbe, 0
			verified[label] = a
		} else {
			log.Printf("[e3-confirmation] 회차 %s 프로그램 로그인 성공 근거 부족: %s", ll.jobID, learnedlogin.ReasonAuthUnconfirmed)
			if ok && obs.Sent && obs.Normal == oracle.StateYes {
				row.Followup = "no_login_form"
			}
		}
		if row.Outcome != a.row.Outcome || row.Followup != a.row.Followup {
			ll.appendRow(row)
		}
	}
	// 배운 방법(learned) 저장은 모델 로그인 PR(⑤-B)이 한다. 여기서는 프로그램 재현 성공(verified)만 남긴다.
	if ll.registry == nil {
		return
	}
	// verified 줄의 at은 성공을 판정한 시각이다(계약 §6-1-2). 행의 at(로그인을 보낸 시각)과 다르다.
	judged := time.Now().UTC()
	for label, a := range verified {
		if a.from != "" {
			// 빌린 방법은 이 계정의 learned가 아니고, 그 verified를 세운 자격은 형제 계정의 것이라 남기지 않는다.
			log.Printf("[e3-confirmation] 회차 %s 형제 방법 로그인 성공은 검증 기록으로 남기지 않음", ll.jobID)
			continue
		}
		if _, err := ll.registry.recordLoginMethodVerified(ll.targetID, label, ll.revision, ll.credentials[label], a.learned.Method.Digest(), ll.runRef,
			a.row.AttemptRef, judged); err != nil {
			log.Printf("[e3-confirmation] 회차 %s 로그인 방법 검증 저장 실패", ll.jobID)
		}
	}
}

// appendRow는 회차 상태 디렉터리의 로그인 시도 기록에 한 행을 덧붙인다(0600, 링크 아님). 쓰지 못해도 확정 단계는 멈추지
// 않는다(감사 기록이 아님, 판정기와 같은 처리). 디렉터리 밖은 가리키지 못한다(os.Root).
func (ll *productLearnedLogin) appendRow(row learnedlogin.Row) {
	if err := appendLoginAttemptRow(ll.runsDir, ll.jobID, row); err != nil {
		log.Printf("[e3-confirmation] 회차 %s 로그인 시도 기록을 쓰지 못함", ll.jobID)
	}
}

func appendLoginAttemptRow(runsDir, jobID string, row learnedlogin.Row) error {
	raw, err := json.Marshal(row)
	if err != nil || !managementReference.MatchString(jobID) || filepath.Base(jobID) != jobID {
		return errPreparation
	}
	parent, err := os.OpenRoot(runsDir)
	if err != nil {
		return errPreparation
	}
	defer parent.Close()
	root, err := parent.OpenRoot(filepath.Join(jobID, "state"))
	if err != nil {
		return errPreparation
	}
	defer root.Close()
	if info, statErr := root.Lstat(learnedlogin.AttemptsFile); statErr == nil && (!info.Mode().IsRegular() || info.Mode().Perm() != 0o600) {
		return errPreparation
	} else if statErr != nil && !errors.Is(statErr, fs.ErrNotExist) {
		return errPreparation
	}
	f, err := root.OpenFile(learnedlogin.AttemptsFile, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return errPreparation
	}
	_, writeErr := f.Write(append(raw, '\n'))
	return errors.Join(writeErr, f.Close())
}

// productEvidenceKey는 확정 단계 근거 호출 하나다(호출·시도 참조).
type productEvidenceKey struct{ callRef, attemptID string }

func evidenceKey(ref e3contract.CallRef) productEvidenceKey {
	return productEvidenceKey{callRef: ref.CallRef, attemptID: ref.AttemptID}
}

// acceptedIdentityEvidence는 확정 단계가 completed로 끝났을 때 신원 확인이 통과한(identity_check yes) 판정의 근거 호출이다.
// 그 밖의 결과(진위 실패·중단·꺼짐)는 빈 집합이다.
func acceptedIdentityEvidence(res e3contract.RunResult) map[productEvidenceKey]bool {
	out := map[productEvidenceKey]bool{}
	if res.Status != e3contract.StatusCompleted {
		return out
	}
	for _, v := range res.Verdicts {
		if v.IdentityCheck != oracle.StateYes {
			continue
		}
		for _, ref := range v.Evidence {
			out[evidenceKey(ref)] = true
		}
	}
	return out
}

// productIdentityTap은 확정 단계 Transport를 감싸 신원 관찰을 학습 로그인 판정에 넘긴다. 요청·관찰은 바꾸지 않는다.
type productIdentityTap struct {
	e3contract.Transport
	observe func(label string, obs e3contract.Observation)
}

// FunctionRead는 수직 비교(BFLA D1)의 기능 조회를 그대로 넘긴다. 감싼 Transport가 기능 조회를 못 하면 보내지 않는다.
func (t productIdentityTap) FunctionRead(ctx context.Context, req e3contract.FunctionReadRequest) (e3contract.Observation, error) {
	vertical, ok := t.Transport.(e3contract.VerticalTransport)
	if !ok {
		return e3contract.Observation{}, e3contract.ErrNotImplemented
	}
	return vertical.FunctionRead(ctx, req)
}

// ObjectRead는 읽기 기반 수평 비교(R1)의 객체 조회를 그대로 넘긴다. 감싼 Transport가 객체 조회를 못 하면 보내지 않는다.
func (t productIdentityTap) ObjectRead(ctx context.Context, req e3contract.ObjectReadRequest) (e3contract.Observation, error) {
	reader, ok := t.Transport.(e3contract.ReadTransport)
	if !ok {
		return e3contract.Observation{}, e3contract.ErrNotImplemented
	}
	return reader.ObjectRead(ctx, req)
}

func (t productIdentityTap) Identity(ctx context.Context, req e3contract.IdentityRequest) (e3contract.Observation, error) {
	obs, err := t.Transport.Identity(ctx, req)
	if err == nil && t.observe != nil {
		t.observe(req.AccountLabel, obs)
	}
	return obs, err
}
