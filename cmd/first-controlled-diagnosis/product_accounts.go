package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/learnedlogin"
)

// 대상 계정(C14 결정 1·2, docs/account-login-decision.md). 계정은 대상 등록에 붙고 다른 대상에서 쓸 수 없다.
// 계정 분류 폐지(사용자 결정 2026-11-26, CLAUDE.md 절대규칙 2, docs/contracts/model-login-attempts.md §0): 프로그램은 계정을
// 시험·실계정으로 나누지 않고, 자격이 저장된 등록 계정을 회차에 결속한다. 시험 계정 표시·해제는 새로 받지 않는다.
// 이 저널이 감사 기록이다: 누가·언제·어느 대상 판·어느 라벨을 등록했고 자격·로그인 방식을 바꿨는지. 자격 값은 넣지 않는다.
// 예전 저널의 표시(mark_test)·해제(unmark) 줄은 그대로 다시 읽는다 — 해제 줄은 그때처럼 자격 해시를 지운다(그 뒤 자격을 다시
// 넣지 않았으면 그 계정은 자격 없음이다).

// productAccountStatement는 예전 시험 계정 표시 진술이다. 이 문장으로 남은 표시 줄(mark_test)을 다시 읽을 때만 쓴다.
const productAccountStatement = "이 계정은 우리 조직이 소유한 일회용 시험 계정이고 실제 사용자 데이터가 없으며, 대상 운영 주체가 이 계정으로 시험하는 것을 허락했다."

// productExternalConsentStatementV2는 11/23~11/26 회차별 동의 진술이다(초안 입력 external_test_accounts). 2026-11-26부터
// 동의는 설치 단위 문장(productExternalTransferStatement)이고, 이 문장은 이미 계정 저널에 남은 동의 줄을 다시 읽을 때만 받는다.
const productExternalConsentStatementV2 = "이 점검 회차에서 시험 계정 세션(대상이 발급한 쿠키·토큰)을 외부 모델 제공자에게 보내는 것을 대상 운영 주체에게 사전 공지했고 승인을 받았습니다. 대상 응답·도구 출력(대상이 돌려준 비밀번호·개인정보 등 포함)이 외부 모델 제공자로 전송되며, 외부 전송된 정보에 대한 책임은 사용자에게 있습니다. 로그인 비밀번호는 프로그램이 입력하며 모델에 넣지 않습니다."

// productExternalConsentStatementV1은 11/23 전 진술이다. 이미 계정 저널에 남은 동의 줄을 다시 읽을 때만 받고 새로 남기지 않는다.
const productExternalConsentStatementV1 = "이 점검 회차에서 시험 계정 세션(대상이 발급한 쿠키·토큰)을 외부 모델 제공자에게 보내는 것을 대상 운영 주체에게 사전 공지했고 승인을 받았다. 비밀번호는 보내지 않는다."

// productExternalConsentStatementSHA256은 회차 감사 줄(external_consent)에 남기는 문장 해시다 — 지금은 설치 단위 문장이다.
func productExternalConsentStatementSHA256() string {
	return productExternalTransferStatementSHA256()
}

func statementSHA256(statement string) string {
	sum := sha256.Sum256([]byte(statement))
	return hex.EncodeToString(sum[:])
}

// productExternalTransferStatementHistory는 예전 설치 단위 동의 문장들의 SHA-256이다. 설치 문장을 바꾸면 바꾸기 전 해시를 여기에
// 남긴다 — 그 문장으로 남은 회차 감사 줄(external_consent)을 재생할 수 있어야 대상 레지스트리가 열린다(#965 리뷰 최민준 P2).
// 지금 문장 해시는 시험(TestExternalTransferStatementPinned)이 고정해, 문장만 바꾸고 여기를 빠뜨리면 시험이 먼저 깨진다.
var productExternalTransferStatementHistory = []string{}

// knownExternalConsentStatementSHA256은 저널 재생이 받는 동의 진술 해시다(지금 · 예전 설치 단위 문장 + 이전 회차별 진술 둘).
func knownExternalConsentStatementSHA256(digest string) bool {
	if digest == productExternalConsentStatementSHA256() || digest == statementSHA256(productExternalConsentStatementV2) ||
		digest == statementSHA256(productExternalConsentStatementV1) {
		return true
	}
	for _, old := range productExternalTransferStatementHistory {
		if digest == old {
			return true
		}
	}
	return false
}

func productAccountStatementSHA256() string {
	sum := sha256.Sum256([]byte(productAccountStatement))
	return hex.EncodeToString(sum[:])
}

type productAccountEvent struct {
	TargetID        string    `json:"target_id"`
	Label           string    `json:"label"`
	Action          string    `json:"action"`
	Actor           string    `json:"actor"`
	At              time.Time `json:"at"`
	TargetRevision  uint64    `json:"target_revision"`
	StatementSHA256 string    `json:"statement_sha256,omitempty"`
	// Login은 login_config 줄의 대상 로그인 방식(자격 값 없음), CredentialSHA256은 credential 줄의 보호 파일 해시다.
	Login            *diagnosisprep.TargetLogin `json:"login,omitempty"`
	CredentialSHA256 string                     `json:"credential_sha256,omitempty"`
	// Role은 역할 진술 줄(accountRole)의 값이다(member·admin). 다른 줄에는 없다. 역할 진술 줄의 CredentialSHA256은 그 진술이
	// 가리키는 자격 판(진술 때 저장 자격의 보호 파일 해시)이다.
	Role string `json:"role,omitempty"`
	// JobRef는 external_consent 줄의 진단 작업이다(그 실행에서 동의를 확인함).
	JobRef string `json:"job_ref,omitempty"`
	// login_method_verified 줄의 칸이다(모델 로그인 계약 §6-1-2, 값 없음). 이 줄의 CredentialSHA256은 그 회차에 결속된 자격
	// 해시, TargetRevision은 그 회차의 대상 판이다.
	MethodSHA256 string `json:"method_sha256,omitempty"`
	// LoginMethod는 login_method_learned 줄의 방법 객체다(§6-1-2, 값 없음).
	LoginMethod *learnedlogin.Method `json:"login_method,omitempty"`
	RunRef      string               `json:"run_ref,omitempty"`
	Stage       string               `json:"stage,omitempty"`
	AttemptRef  string               `json:"attempt_ref,omitempty"`
	Evidence    string               `json:"evidence,omitempty"`
	// ReservationRef는 선택 후보 학습 로그인 예약·종료·verified 해제 줄의 예약 참조다(candidate_login_reservation.go, 값 없음).
	ReservationRef string `json:"reservation_ref,omitempty"`
}

const (
	accountRegister = "register"
	// accountMarkTest · accountUnmark는 예전 시험 계정 표시·해제 줄이다. 다시 읽기만 하고 새로 쓰지 않는다.
	accountMarkTest    = "mark_test"
	accountUnmark      = "unmark"
	accountLoginConfig = "login_config"
	accountCredential  = "credential"
	// accountCredentialClear는 그 계정만 저장 자격을 철회한 줄이다(#982 이동찬 P2). 그 뒤 자격을 다시 넣기 전까지 결속하지 않는다.
	// 운영자 철회 말고도 같은 대상에 새 점검을 만들 때 이전 점검 자격에 시스템이 같은 줄을 남긴다(행위자 system, 단계
	// new_inspection, product_credential_end.go).
	accountCredentialClear = "credential_clear"
	// accountExternalConsent는 외부 API 실행의 시험 계정 동의다(감사만, 계정 상태는 바꾸지 않음).
	accountExternalConsent = "external_consent"
	// accountLoginMethodVerified는 배운 로그인 방법을 확정 단계 프로그램 로그인으로 검증한 줄이다(product_learned_login.go).
	accountLoginMethodVerified = "login_method_verified"
	// accountRole·accountRoleClear는 운영자의 계정 역할 진술과 그 철회다(docs/contracts/multi-account-authorization.md §2).
	// 진술은 그때 저장된 자격 판(자격 해시)에 묶인다. 자격을 바꾸거나 철회하면 그 진술은 새 신원으로 넘어가지 않고 재확인
	// 필요가 된다(§2-1). 진술은 결속 때 실행 정책에 동결되므로, 진행 중인 회차는 그 회차가 결속한 역할을 쓴다.
	accountRole      = "role"
	accountRoleClear = "role_clear"
	// accountVerificationOnly·accountVerificationOnlyClear는 운영자의 검증 전용 진술과 그 철회다(multi-account-authorization §2-2).
	// 신원이 아니라 쓰임새에 대한 진술이라 자격 판에 묶지 않는다: 자격을 바꿔도 검증 전용은 그대로다(모델 입력에 넣지 않는 쪽).
	accountVerificationOnly      = "verification_only"
	accountVerificationOnlyClear = "verification_only_clear"
)

type productAccountState struct {
	label        string
	registeredBy string
	registeredAt time.Time
	// marked는 예전 표시 줄 재생 검증용이다(해제 줄은 표시된 계정에만 있었다). 응답·결속에는 쓰지 않는다.
	marked bool
	// credentialSHA256은 마지막으로 쓴 자격 보호 파일의 해시다. 파일이 지금도 이 해시일 때만 자격이 있다고 본다.
	credentialSHA256 string
	// loginVerified는 방법 해시별 마지막 login_method_verified 줄이다. 지금 배운 방법(learned)·그 방법이 지금 것이 된 뒤·
	// 대상 판·자격 판과 모두 같을 때만 상태에 반영한다(계약 §6-1-1·§6-1-2, loginMethodVerifiedFor). 다른 방법의 검증 줄이
	// 지금 방법의 검증을 덮지 않게 방법마다 따로 둔다.
	loginVerified map[string]*productLoginVerified
	// loginLearned는 마지막 login_method_learned 줄이다(product_login_method.go).
	loginLearned *productLoginLearned
	// candidateLogin은 열린 선택 후보 학습 로그인 예약이다(candidate_login_reservation.go). 있으면 그 계정의 다른 선택 로그인을
	// 막는다.
	candidateLogin *productCandidateLoginReservation
	// role·roleBy·roleAt은 지금 자격 판에 유효한 마지막 역할 진술이다. 철회되거나 자격이 바뀌면 비운다.
	role   string
	roleBy string
	roleAt time.Time
	// roleRevision은 이 계정의 역할 진술·철회 순서다. 같은 역할을 다시 진술해도 진행 중 결속은 이를 감지한다.
	roleRevision uint64
	// roleReconfirm은 역할을 진술한 뒤 자격이 바뀌거나 철회되어 그 진술이 지금 자격의 신원에 대한 것인지 모른다는 뜻이다
	// (계약 §2-1). 같은 아이디의 비밀번호만 바꿨는지는 저널(난수 섞인 보호 파일 해시)로 가릴 수 없어 늘 재확인한다.
	// previousRole은 무효가 된 진술 값이다(운영자에게 다시 물을 때 보여 주는 용도, 결속·판정에는 쓰지 않는다). 새 진술이나
	// 철회로 둘 다 비운다.
	roleReconfirm bool
	previousRole  string
	// verificationOnly·verificationOnlyBy·verificationOnlyAt은 지금 유효한 검증 전용 진술이다. 철회하면 비운다.
	verificationOnly   bool
	verificationOnlyBy string
	verificationOnlyAt time.Time
}

// invalidateRole은 자격이 바뀌거나 철회된 계정의 역할 진술을 새 신원으로 넘기지 않고 재확인 필요로 바꾼다(계약 §2-1).
// 진술이 없던 계정은 그대로다. 이미 재확인 필요면 처음 무효가 된 진술 값을 그대로 둔다.
func (st *productAccountState) invalidateRole() {
	if st.role == "" {
		return
	}
	st.roleReconfirm, st.previousRole = true, st.role
	st.role, st.roleBy, st.roleAt = "", "", time.Time{}
}

// replayAccount는 저널 한 줄을 상태에 반영한다. 대상 저널을 먼저 다 읽은 뒤에 부른다.
func (r *productTargetRegistry) replayAccount(e productAccountEvent) error {
	rec, ok := r.records[e.TargetID]
	if !ok || e.At.IsZero() || e.TargetRevision < 1 || e.TargetRevision > rec.Target.Revision {
		return errPreparation
	}
	// 새 점검 자동 철회 줄만 운영자가 아닌 시스템이 남긴다(product_credential_end.go). 단계 칸으로 운영자 줄과 가른다.
	if e.Actor == productSystemActor && systemCredentialClearStage(e.Stage) {
		return r.replaySystemCredentialClear(e)
	}
	if e.Actor != rec.Principal {
		return errPreparation
	}
	// 역할 값은 역할 진술 줄에만 있다. 진술 줄은 진술할 수 있는 값만 담는다.
	if (e.Role != "") != (e.Action == accountRole) || e.Role != "" && !diagnosisprep.ValidAccountRole(e.Role) {
		return errPreparation
	}
	if e.Action == accountLoginMethodVerified {
		if e.ReservationRef != "" || e.LoginMethod != nil {
			return errPreparation
		}
		return r.replayLoginMethodVerified(rec, e)
	}
	switch e.Action {
	case accountCandidateLoginReserved, accountCandidateLoginFinished, accountLoginVerifiedCleared:
		if e.LoginMethod != nil {
			return errPreparation
		}
		return r.replayCandidateLogin(e)
	case accountLoginMethodLearned:
		if e.ReservationRef != "" {
			return errPreparation
		}
		return r.replayLoginMethodLearned(e)
	}
	if e.MethodSHA256 != "" || e.RunRef != "" || e.Stage != "" || e.AttemptRef != "" || e.Evidence != "" || e.ReservationRef != "" || e.LoginMethod != nil {
		return errPreparation
	}
	if e.Action == accountExternalConsent {
		if e.Label != "" || e.Login != nil || e.CredentialSHA256 != "" || !knownExternalConsentStatementSHA256(e.StatementSHA256) || !managementReference.MatchString(e.JobRef) {
			return errPreparation
		}
		return nil
	}
	if e.JobRef != "" {
		return errPreparation
	}
	if e.Action == accountLoginConfig {
		if e.Label != "" || e.Login == nil || !validTargetLoginFor(rec, *e.Login) || e.StatementSHA256 != "" || e.CredentialSHA256 != "" {
			return errPreparation
		}
		login := *e.Login
		login.Cookies = append([]string(nil), login.Cookies...)
		r.logins[e.TargetID] = login
		return nil
	}
	// 자격 해시는 자격 줄과 역할 진술 줄(그 진술이 가리키는 자격 판)에만 있다.
	if !diagnosisprep.ValidAccountLabel(e.Label) || e.Login != nil || (e.CredentialSHA256 != "") != (e.Action == accountCredential || e.Action == accountRole) {
		return errPreparation
	}
	byTarget := r.accounts[e.TargetID]
	if byTarget == nil {
		byTarget = map[string]*productAccountState{}
		r.accounts[e.TargetID] = byTarget
	}
	st := byTarget[e.Label]
	switch e.Action {
	case accountRegister:
		if st != nil || len(byTarget) >= diagnosisprep.MaxTargetAccounts || e.StatementSHA256 != "" {
			return errPreparation
		}
		byTarget[e.Label] = &productAccountState{label: e.Label, registeredBy: e.Actor, registeredAt: e.At}
	case accountMarkTest:
		if st == nil || e.StatementSHA256 != productAccountStatementSHA256() {
			return errPreparation
		}
		st.marked = true
	case accountUnmark:
		if st == nil || !st.marked || e.StatementSHA256 != "" {
			return errPreparation
		}
		// 예전 해제는 자격도 지웠다(그때 기록 그대로 재생한다).
		st.marked, st.credentialSHA256 = false, ""
		st.invalidateRole()
	case accountCredential:
		if st == nil || !urlDigestValid(e.CredentialSHA256) || e.StatementSHA256 != "" {
			return errPreparation
		}
		// 보호 파일 해시는 쓸 때마다 새 난수가 섞여, 같은 아이디의 비밀번호 변경과 다른 신원으로의 교체를 저널로 가릴 수 없다.
		// 그래서 자격을 다시 쓰면 늘 역할을 재확인한다(계약 §2-1).
		st.credentialSHA256 = e.CredentialSHA256
		st.invalidateRole()
	case accountCredentialClear:
		if st == nil || st.credentialSHA256 == "" || e.StatementSHA256 != "" {
			return errPreparation
		}
		st.credentialSHA256 = ""
		st.invalidateRole()
	case accountRole:
		// 진술은 그때 저장된 자격 판에만 붙는다. 자격이 없거나 다른 판을 가리키는 진술은 받지 않는다.
		if st == nil || e.StatementSHA256 != "" || st.credentialSHA256 == "" || e.CredentialSHA256 != st.credentialSHA256 {
			return errPreparation
		}
		st.role, st.roleBy, st.roleAt = e.Role, e.Actor, e.At
		st.roleRevision++
		st.roleReconfirm, st.previousRole = false, ""
	case accountRoleClear:
		if st == nil || st.role == "" && !st.roleReconfirm || e.StatementSHA256 != "" {
			return errPreparation
		}
		st.role, st.roleBy, st.roleAt = "", "", time.Time{}
		st.roleRevision++
		st.roleReconfirm, st.previousRole = false, ""
	case accountVerificationOnly:
		// 이미 검증 전용이어도 다시 진술한 줄은 받는다(진술 주체·시각이 바뀐다).
		if st == nil || e.StatementSHA256 != "" {
			return errPreparation
		}
		st.verificationOnly, st.verificationOnlyBy, st.verificationOnlyAt = true, e.Actor, e.At
	case accountVerificationOnlyClear:
		if st == nil || !st.verificationOnly || e.StatementSHA256 != "" {
			return errPreparation
		}
		st.verificationOnly, st.verificationOnlyBy, st.verificationOnlyAt = false, "", time.Time{}
	default:
		return errPreparation
	}
	return nil
}

func (r *productTargetRegistry) appendAccount(e productAccountEvent) error {
	raw, err := json.Marshal(e)
	if err != nil || r.check() != nil {
		return errPreparation
	}
	if err = r.accountJournal.Append(raw); err != nil {
		return err
	}
	return r.replayAccount(e)
}

// accountTarget은 운영자 소유 대상과 그 계정 묶음을 찾는다. r.mu를 잡은 채로 부른다.
func (r *productTargetRegistry) accountTarget(principal, id string) (productTargetRecord, map[string]*productAccountState, error) {
	if r.check() != nil {
		return productTargetRecord{}, nil, errPreparation
	}
	rec, ok := r.records[id]
	if !ok || rec.Principal != principal {
		return productTargetRecord{}, nil, errors.New("target_not_found")
	}
	return rec, r.accounts[id], nil
}

func (r *productTargetRegistry) listAccounts(principal, id string) ([]diagnosisprep.ProductAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, byTarget, err := r.accountTarget(principal, id)
	if err != nil {
		return nil, err
	}
	out := make([]diagnosisprep.ProductAccount, 0, len(byTarget))
	for _, st := range byTarget {
		out = append(out, r.accountResponse(rec, st))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Label < out[j].Label })
	return out, nil
}

// 계정 API 응답 시점의 자격을 같은 잠금 안에서 읽는다. login_method_missing은 9칸-1부터 내지 않는다: 자격이 있으면 로그인
// 방식(9칸)이 없어도 결속하고 모델이 직접 로그인하므로 "로그인 방식이 없어 익명으로 점검"이 맞지 않는다(계약
// workbench-live-data §계정). 실제 로그인 결과는 회차의 account_auth다. 칸을 읽는 화면 정리는 9칸-2다.
func (r *productTargetRegistry) accountResponse(rec productTargetRecord, st *productAccountState) diagnosisprep.ProductAccount {
	view := diagnosisprep.ProductAccount{Label: st.label, RegisteredBy: st.registeredBy, RegisteredAt: st.registeredAt}
	view.CredentialConfigured = r.credentialConfigured(rec.Target.ID, st)
	view.LoginMethod = loginMethodView(rec, st)
	if st.role != "" {
		at := st.roleAt
		view.Role, view.RoleStatedBy, view.RoleStatedAt = st.role, st.roleBy, &at
	}
	view.RoleReconfirmRequired, view.PreviousRole = st.roleReconfirm, st.previousRole
	if st.verificationOnly {
		at := st.verificationOnlyAt
		view.VerificationOnly, view.VerificationOnlyStatedBy, view.VerificationOnlyStatedAt = true, st.verificationOnlyBy, &at
	}
	return view
}

// setAccountVerificationOnly는 그 계정을 검증 전용으로 진술한 줄을 남긴다(multi-account-authorization §2-2). 검증 전용 계정은
// 모델이 자격을 받는 실행에 결속하지 않는다(runAccounts). 자격이 없어도 진술할 수 있다(자격을 넣기 전에 먼저 막아 두는 순서도
// 받는다). 철회된 대상에는 남기지 않는다. 진행 중인 회차는 결속 때 고른 계정을 그대로 쓴다.
func (r *productTargetRegistry) setAccountVerificationOnly(principal, id, label string) (diagnosisprep.ProductAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, byTarget, err := r.accountTarget(principal, id)
	if err != nil {
		return diagnosisprep.ProductAccount{}, err
	}
	switch {
	case !diagnosisprep.ValidAccountLabel(label):
		return diagnosisprep.ProductAccount{}, errors.New("invalid_account_request")
	case rec.Target.State == "revoked":
		return diagnosisprep.ProductAccount{}, errors.New("target_not_approved")
	case byTarget[label] == nil:
		return diagnosisprep.ProductAccount{}, errors.New("account_not_found")
	}
	if err := r.appendAccount(productAccountEvent{TargetID: id, Label: label, Action: accountVerificationOnly, Actor: principal, At: r.now(), TargetRevision: rec.Target.Revision}); err != nil {
		return diagnosisprep.ProductAccount{}, errPreparation
	}
	return r.accountResponse(rec, byTarget[label]), nil
}

// clearAccountVerificationOnly는 검증 전용 진술을 철회한다. 진술이 없으면 바꿀 것이 없어 그대로 돌려준다. 철회 뒤 시작하는
// 회차부터 그 계정이 모델 실행에도 결속된다.
func (r *productTargetRegistry) clearAccountVerificationOnly(principal, id, label string) (diagnosisprep.ProductAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, byTarget, err := r.accountTarget(principal, id)
	if err != nil {
		return diagnosisprep.ProductAccount{}, err
	}
	st := byTarget[label]
	switch {
	case !diagnosisprep.ValidAccountLabel(label):
		return diagnosisprep.ProductAccount{}, errors.New("invalid_account_request")
	case st == nil:
		return diagnosisprep.ProductAccount{}, errors.New("account_not_found")
	case !st.verificationOnly:
		return r.accountResponse(rec, st), nil
	}
	if err := r.appendAccount(productAccountEvent{TargetID: id, Label: label, Action: accountVerificationOnlyClear, Actor: principal, At: r.now(), TargetRevision: rec.Target.Revision}); err != nil {
		return diagnosisprep.ProductAccount{}, errPreparation
	}
	return r.accountResponse(rec, st), nil
}

// setAccountRole은 운영자의 계정 역할 진술을 저널에 남긴다(docs/contracts/multi-account-authorization.md §2). 역할은 라벨·
// 아이디로 추론하지 않고 이 진술로만 정한다. 진술은 지금 저장된 자격 판에 묶이므로 자격이 있어야 하고, 그 자격 해시를 줄에
// 같이 남긴다(§2-1). 같은 값을 다시 진술해도 줄을 남긴다(진술 주체·시각이 바뀐다). 철회된 대상에는 남기지 않는다. 진행 중인
// 회차는 결속 때 동결한 역할을 쓴다.
func (r *productTargetRegistry) setAccountRole(principal, id, label, role string) (diagnosisprep.ProductAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, byTarget, err := r.accountTarget(principal, id)
	if err != nil {
		return diagnosisprep.ProductAccount{}, err
	}
	switch {
	case !diagnosisprep.ValidAccountLabel(label) || !diagnosisprep.ValidAccountRole(role):
		return diagnosisprep.ProductAccount{}, errors.New("invalid_account_role")
	case rec.Target.State == "revoked":
		return diagnosisprep.ProductAccount{}, errors.New("target_not_approved")
	case byTarget[label] == nil:
		return diagnosisprep.ProductAccount{}, errors.New("account_not_found")
	case !r.credentialConfigured(id, byTarget[label]):
		// 역할은 그 자격의 신원에 대한 진술이다. 자격이 없거나 보호 파일이 저널과 어긋나면 무엇에 대한 진술인지 정할 수 없다.
		return diagnosisprep.ProductAccount{}, errors.New("account_credential_required")
	}
	if err := r.appendAccount(productAccountEvent{TargetID: id, Label: label, Action: accountRole, Role: role, Actor: principal, At: r.now(), TargetRevision: rec.Target.Revision,
		CredentialSHA256: byTarget[label].credentialSHA256}); err != nil {
		return diagnosisprep.ProductAccount{}, errPreparation
	}
	return r.accountResponse(rec, byTarget[label]), nil
}

// clearAccountRole은 그 계정의 역할 진술(또는 재확인 필요 상태)을 철회한다. 둘 다 없으면 바꿀 것이 없어 그대로 돌려준다.
func (r *productTargetRegistry) clearAccountRole(principal, id, label string) (diagnosisprep.ProductAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, byTarget, err := r.accountTarget(principal, id)
	if err != nil {
		return diagnosisprep.ProductAccount{}, err
	}
	st := byTarget[label]
	switch {
	case !diagnosisprep.ValidAccountLabel(label):
		return diagnosisprep.ProductAccount{}, errors.New("invalid_account_request")
	case st == nil:
		return diagnosisprep.ProductAccount{}, errors.New("account_not_found")
	case st.role == "" && !st.roleReconfirm:
		return r.accountResponse(rec, st), nil
	}
	if err := r.appendAccount(productAccountEvent{TargetID: id, Label: label, Action: accountRoleClear, Actor: principal, At: r.now(), TargetRevision: rec.Target.Revision}); err != nil {
		return diagnosisprep.ProductAccount{}, errPreparation
	}
	return r.accountResponse(rec, st), nil
}

// registerAccount는 대상에 계정 라벨을 붙인다. 철회된 대상에는 붙이지 않는다.
func (r *productTargetRegistry) registerAccount(principal, id, label string) (diagnosisprep.ProductAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, byTarget, err := r.accountTarget(principal, id)
	if err != nil {
		return diagnosisprep.ProductAccount{}, err
	}
	switch {
	case !diagnosisprep.ValidAccountLabel(label):
		return diagnosisprep.ProductAccount{}, errors.New("invalid_account_label")
	case rec.Target.State == "revoked":
		return diagnosisprep.ProductAccount{}, errors.New("target_not_approved")
	case byTarget[label] != nil:
		return diagnosisprep.ProductAccount{}, errors.New("account_exists")
	case len(byTarget) >= diagnosisprep.MaxTargetAccounts:
		return diagnosisprep.ProductAccount{}, errors.New("account_capacity")
	}
	if err := r.appendAccount(productAccountEvent{TargetID: id, Label: label, Action: accountRegister, Actor: principal, At: r.now(), TargetRevision: rec.Target.Revision}); err != nil {
		return diagnosisprep.ProductAccount{}, errPreparation
	}
	return r.accountResponse(rec, r.accounts[id][label]), nil
}

// recordExternalConsent는 외부 모델 실행이 시험 계정을 썼다는 감사 줄을 대상 계정 저널에 남긴다(설치 단위 동의 문장 해시·
// 주체·시각·작업). 동의 자체는 설치 단위 기록이 정하고(product_external_consent.go), 이 줄은 어느 회차가 그 동의로 계정을
// 썼는지 남긴다. 남길 수 있는 주체는 대상 승인자(등록 운영자, accountTarget)뿐이고 대상은 지금 승인 상태여야 한다.
// 남기지 못하면 그 실행은 시작하지 않는다(#552 윤재상 리뷰).
func (r *productTargetRegistry) recordExternalConsent(principal, id, jobRef string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, _, err := r.accountTarget(principal, id)
	if err != nil {
		return err
	}
	if rec.Target.State != "approved" || !r.now().Before(rec.Target.ExpiresAt) || !managementReference.MatchString(jobRef) {
		return errors.New("target_not_approved")
	}
	return r.appendAccount(productAccountEvent{TargetID: id, Action: accountExternalConsent, Actor: principal, At: r.now(), TargetRevision: rec.Target.Revision,
		StatementSHA256: productExternalConsentStatementSHA256(), JobRef: jobRef})
}

// validTargetLoginFor는 로그인 방식이 형식에 맞고 경로가 그 대상의 승인 경로 접두 안이며 정규 경로인지 본다.
func validTargetLoginFor(rec productTargetRecord, l diagnosisprep.TargetLogin) bool {
	if !diagnosisprep.ValidTargetLogin(l) {
		return false
	}
	v, err := diagnosisprep.CanonicalInput(diagnosisprep.Input{TargetURL: rec.Target.Origin + l.Path, ProfileID: "target"})
	if err != nil || v.TargetURL != rec.Target.Origin+l.Path {
		return false
	}
	for _, prefix := range rec.Target.PathPrefixes {
		if urlPathWithin(l.Path, prefix) {
			return true
		}
	}
	return false
}

func (r *productTargetRegistry) credentialPath(targetID, label string) string {
	return filepath.Join(r.accountDir, "credentials", targetID+"."+label+".json")
}

// credentialConfigured는 보호 파일이 저널의 마지막 해시와 같은지 본다. 읽지 못하거나 다르면 자격이 없다고 본다.
func (r *productTargetRegistry) credentialConfigured(targetID string, st *productAccountState) bool {
	if st.credentialSHA256 == "" {
		return false
	}
	raw, err := readPrivateFile(r.credentialPath(targetID, st.label), maxCredentialFileBytes)
	if err != nil {
		return false
	}
	sum := sha256.Sum256(raw)
	clear(raw)
	return hex.EncodeToString(sum[:]) == st.credentialSHA256
}

// maxCredentialFileBytes는 자격 보호 파일 상한이다. 허용 길이(사용자명 256·비밀번호 512바이트)의 모든 바이트가 JSON에서
// 6바이트(\u00XX)로 늘어나도(768×6) 난수·칸 이름을 더해 넘지 않는다. 쓰기 전에 같은 상한으로 검사한다.
const maxCredentialFileBytes = 8 << 10

// credentialFile은 보호 파일 내용이다. Nonce는 쓸 때마다 새로 뽑아, 저널의 파일 해시로 흔한 사용자명·비밀번호를
// 대조하지 못하게 한다(파일 = 저널 해시 무결성 검사는 그대로).
type credentialFile struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Nonce    string `json:"nonce"`
}

func encodeCredentialFile(c diagnosisprep.AccountCredential) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(credentialFile{Username: c.Username, Password: c.Password, Nonce: productRandom(32)}); err != nil {
		return nil, err
	}
	if b.Len() > maxCredentialFileBytes {
		clear(b.Bytes())
		return nil, errors.New("invalid_account_credential")
	}
	return b.Bytes(), nil
}

// removeCredential은 계정의 자격 보호 파일을 지운다. 없으면 이미 지워진 것이다.
func (r *productTargetRegistry) removeCredential(targetID, label string) error {
	if err := os.Remove(r.credentialPath(targetID, label)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// targetLogin은 대상의 로그인 방식이다. 설정하지 않았으면 nil이다.
func (r *productTargetRegistry) targetLogin(principal, id string) (*diagnosisprep.TargetLogin, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, _, err := r.accountTarget(principal, id); err != nil {
		return nil, err
	}
	login, ok := r.logins[id]
	if !ok {
		return nil, nil
	}
	login.Cookies = append([]string(nil), login.Cookies...)
	return &login, nil
}

// setTargetLogin은 대상의 로그인 방식을 정한다(대상 승인자, 철회 안 된 대상). 자격 값은 없다.
func (r *productTargetRegistry) setTargetLogin(principal, id string, login diagnosisprep.TargetLogin) (*diagnosisprep.TargetLogin, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, _, err := r.accountTarget(principal, id)
	if err != nil {
		return nil, err
	}
	if rec.Target.State == "revoked" {
		return nil, errors.New("target_not_approved")
	}
	if !validTargetLoginFor(rec, login) {
		return nil, errors.New("invalid_target_login")
	}
	login.Cookies = append([]string(nil), login.Cookies...)
	if err := r.appendAccount(productAccountEvent{TargetID: id, Action: accountLoginConfig, Actor: principal, At: r.now(), TargetRevision: rec.Target.Revision, Login: &login}); err != nil {
		return nil, errPreparation
	}
	out := r.logins[id]
	out.Cookies = append([]string(nil), out.Cookies...)
	return &out, nil
}

// setAccountCredential은 계정 자격을 보호 파일(0600)에 원자적으로 쓰고 저널에 해시만 남긴다. 값은 돌려주지 않는다.
func (r *productTargetRegistry) setAccountCredential(principal, id, label string, cred diagnosisprep.AccountCredential) (diagnosisprep.ProductAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, byTarget, err := r.accountTarget(principal, id)
	if err != nil {
		return diagnosisprep.ProductAccount{}, err
	}
	st := byTarget[label]
	switch {
	case st == nil:
		return diagnosisprep.ProductAccount{}, errors.New("account_not_found")
	case rec.Target.State == "revoked":
		return diagnosisprep.ProductAccount{}, errors.New("target_not_approved")
	case !diagnosisprep.ValidAccountCredential(cred):
		return diagnosisprep.ProductAccount{}, errors.New("invalid_account_credential")
	}
	raw, err := encodeCredentialFile(cred)
	if err != nil {
		return diagnosisprep.ProductAccount{}, errors.New("invalid_account_credential")
	}
	defer clear(raw)
	sum := sha256.Sum256(raw)
	if err := writePrivateFileAtomic(r.credentialPath(id, label), raw); err != nil {
		return diagnosisprep.ProductAccount{}, errPreparation
	}
	if err := r.appendAccount(productAccountEvent{TargetID: id, Label: label, Action: accountCredential, Actor: principal, At: r.now(), TargetRevision: rec.Target.Revision,
		CredentialSHA256: hex.EncodeToString(sum[:])}); err != nil {
		return diagnosisprep.ProductAccount{}, errPreparation
	}
	return r.accountResponse(rec, st), nil
}

// clearAccountCredential은 그 계정만 저장 자격을 철회한다(#982 이동찬 P2 — 표시 해제가 하던 '계정 하나 자격 철회'를 분류 없이
// 남긴다). 철회 사건을 저널에 남기고 자격 파일을 지운다. 결속 사본(실행 · 결속 디렉터리)은 부르는 쪽(제품 제어)이 지우고,
// 저널 해시가 빠지므로 그 계정을 결속한 실행은 다음 확인에서 멈춘다(errAccountBindingChanged). 더 안전한 쪽이라 철회된 대상에도
// 받고, 파일을 못 지워도 기록한다(해시가 빠져 남은 파일은 쓰이지 않음). 자격이 없으면 기록하지 않는다.
func (r *productTargetRegistry) clearAccountCredential(principal, id, label string) (diagnosisprep.ProductAccount, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	rec, byTarget, err := r.accountTarget(principal, id)
	if err != nil {
		return diagnosisprep.ProductAccount{}, err
	}
	st := byTarget[label]
	if st == nil {
		return diagnosisprep.ProductAccount{}, errors.New("account_not_found")
	}
	if st.credentialSHA256 == "" {
		return r.accountResponse(rec, st), nil
	}
	if err := r.appendAccount(productAccountEvent{TargetID: id, Label: label, Action: accountCredentialClear, Actor: principal, At: r.now(), TargetRevision: rec.Target.Revision}); err != nil {
		return diagnosisprep.ProductAccount{}, errPreparation
	}
	if err := r.removeCredential(id, label); err != nil {
		log.Printf("[preparation] 계정 자격 철회 때 자격 파일 삭제 실패: 대상=%s", id)
	}
	return r.accountResponse(rec, st), nil
}

// writePrivateFileAtomic은 같은 디렉터리의 새 임시 파일(0600)에 쓰고 fsync한 뒤 이름을 바꾸고 디렉터리를 fsync한다.
func writePrivateFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".credential-*")
	if err != nil {
		return err
	}
	// CreateTemp는 0600으로 만든다.
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

// productRunAccount는 실행에 결속하는 시험 계정 하나다(라벨·자격 보호 파일·그 해시). 자격 값은 없다.
type productRunAccount struct {
	Label            string `json:"label"`
	CredentialSHA256 string `json:"credential_sha256"`
	// Role은 결속 때 동결한 운영자 역할 진술이다. 진술이 없으면 칸이 없어 결속 요약이 역할을 넣기 전과 같다.
	Role string `json:"role,omitempty"`
	// RoleRevision은 진술이 있는 결속에서만 싣는다. 진술 없는 기존 결속 바이트는 그대로다.
	RoleRevision uint64 `json:"role_revision,omitempty"`
	// RoleReconfirmRequired는 역할을 진술했지만 그 뒤 자격이 바뀌어 지금 자격의 역할을 모른다는 것이다(Role은 비어 있음,
	// 계약 §2-1). 확정 단계는 이 계정이 낀 권한 비교를 끈다. 거짓이면 칸이 없다.
	RoleReconfirmRequired bool `json:"role_reconfirm_required,omitempty"`
	credentialPath        string
}

// productRunAccounts는 실행 시작 때 고른 인증 준비 대상이다(C14 구현 설계 5).
type productRunAccounts struct {
	PasswordResponse string
	Login            *diagnosisprep.TargetLogin
	Accounts         []productRunAccount
	// stored는 고를 때 같은 잠금 안에서 본 대상의 저장 자격 전체(검증 전용 포함, 제외한 자격 빼고)다. 최초 회차가 그 점검의
	// 자격으로 적는다(product_credential_end.go). 결속 요약에는 들어가지 않는다.
	stored []productBoundCredential
}

// runAccounts는 실행에 결속할 계정을 고른다: 자격 파일이 저널 해시와 같은 등록 계정이다. 로그인 방식(9칸)이 없어도
// 결속한다(9칸-1, 계약 docs/contracts/model-login-attempts.md §7): 모델이 Worker 지침의 자격으로 직접 로그인한다. 로그인
// 방식이 있으면 같이 싣고, E③ 확정 단계의 프로그램 다시 로그인이 그것을 쓴다. 계정을 시험·실계정으로 따로 분류하지
// 않는다(사용자 결정 2026-11-26, CLAUDE.md 절대규칙 2: 시험 계정만 등록하라는 공지는 사용자 책임). 두 번째 값은 결속
// 디렉터리 이름에 넣는 요약(없으면 빈 값)이다. 검증 전용 계정은 고르지 않는다: 이 결속은 모델이 자격을 받는 실행(최초 회차의
// 탐색·진단, 선택 후보 모델 검증)도 쓴다(multi-account-authorization §2-2).
func (r *productTargetRegistry) runAccounts(rec productTargetRecord) (productRunAccounts, string, error) {
	return r.selectRunAccounts(rec, false, nil)
}

// programRunAccounts는 모델 없는 프로그램 실행(접근통제 후속 검토·이행점검)의 결속 계정이다. runAccounts에 검증 전용 계정을
// 더한다. 그 실행은 모델 예산이 0이라 자격이 모델 입력에 들어가지 않는다.
func (r *productTargetRegistry) programRunAccounts(rec productTargetRecord) (productRunAccounts, string, error) {
	return r.selectRunAccounts(rec, true, nil)
}

// excluded(라벨 → 자격 해시)는 새 점검이 물린 이전 점검 자격이다. 그 자격은 고르지 않는다(product_credential_end.go).
func (r *productTargetRegistry) selectRunAccounts(rec productTargetRecord, withVerificationOnly bool, excluded map[string]string) (productRunAccounts, string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.check() != nil {
		return productRunAccounts{}, "", errPreparation
	}
	current, ok := r.records[rec.Target.ID]
	if !ok || productTargetDigest(current) != productTargetDigest(rec) {
		return productRunAccounts{}, "", errPreparation
	}
	login, hasLogin := r.logins[rec.Target.ID]
	labels := make([]string, 0, len(r.accounts[rec.Target.ID]))
	for label := range r.accounts[rec.Target.ID] {
		labels = append(labels, label)
	}
	sort.Strings(labels)
	out := productRunAccounts{}
	for _, label := range labels {
		st := r.accounts[rec.Target.ID][label]
		if !r.credentialConfigured(rec.Target.ID, st) || excluded[label] == st.credentialSHA256 {
			continue
		}
		out.stored = append(out.stored, productBoundCredential{Label: label, CredentialSHA256: st.credentialSHA256})
		if st.verificationOnly && !withVerificationOnly {
			continue
		}
		roleRevision := uint64(0)
		if st.role != "" {
			roleRevision = st.roleRevision
		}
		out.Accounts = append(out.Accounts, productRunAccount{Label: label, CredentialSHA256: st.credentialSHA256, Role: st.role, RoleRevision: roleRevision, RoleReconfirmRequired: st.roleReconfirm,
			credentialPath: r.credentialPath(rec.Target.ID, label)})
	}
	if len(out.Accounts) == 0 {
		return productRunAccounts{stored: out.stored}, "", nil
	}
	if hasLogin {
		login.Cookies = append([]string(nil), login.Cookies...)
		out.Login = &login
	}
	// 대상이 응답으로 비춘 비밀번호는 모델에 주고 저장 기록에서만 가린다(사용자 결정 2026-11-23, 동의 문장으로 공지).
	out.PasswordResponse = e2proxy.PasswordResponseModelVisible
	digest, err := runAccountsDigest(out)
	if err != nil {
		return productRunAccounts{}, "", errPreparation
	}
	return out, digest, nil
}

// runAccountsDigest는 결속 계정 요약이다(로그인 방식 + 라벨·자격 해시). 저장 보고서가 결속 정책에서 같은 값을 다시 만든다.
// 로그인 방식이 있는 결속의 요약은 이 변경 전과 같다(칸이 있으면 같은 바이트). 없으면 login 칸 없이 센다.
func runAccountsDigest(a productRunAccounts) (string, error) {
	if len(a.Accounts) == 0 || a.PasswordResponse != "" && a.PasswordResponse != e2proxy.PasswordResponseMaskSpans && a.PasswordResponse != e2proxy.PasswordResponseModelVisible {
		return "", errPreparation
	}
	raw, err := json.Marshal(struct {
		Login            *diagnosisprep.TargetLogin `json:"login,omitempty"`
		Accounts         []productRunAccount        `json:"accounts"`
		PasswordResponse string                     `json:"password_response,omitempty"`
	}{a.Login, a.Accounts, a.PasswordResponse})
	if err != nil {
		return "", err
	}
	return urlSHA(raw), nil
}

// errAccountBindingChanged는 실행에 결속한 시험 계정이 더는 그 자격의 test가 아니라는 뜻이다(해제·만료·판 변경·자격
// 교체). 실행의 새 송신은 멈춘다(권한 철회와 같은 사건).
var errAccountBindingChanged = errors.New("account_binding_changed")

// accountsCurrent는 결속한 계정 각각이 지금도 같은 자격으로 골라지는지 본다. 결속 뒤 새로 표시한 계정은 이 실행과
// 상관없다(그 실행은 계속). 검증 전용 진술은 자격 신원이 아니라 쓰임새라, 프로그램 실행 결속(programRunAccounts)과 같은
// 집합으로 본다: 진행 중에 검증 전용으로 바꿔도 그 실행의 송신은 멈추지 않고(역할 진술처럼 결속 때 동결), 다음 결속부터 빠진다.
func (r *productTargetRegistry) accountsCurrent(rec productTargetRecord, bound []productRunAccount) error {
	if len(bound) == 0 {
		return nil
	}
	now, _, err := r.programRunAccounts(rec)
	if err != nil {
		return err
	}
	selected := map[string]string{}
	for _, a := range now.Accounts {
		selected[a.Label] = a.CredentialSHA256
	}
	for _, a := range bound {
		if selected[a.Label] != a.CredentialSHA256 {
			return errAccountBindingChanged
		}
	}
	return nil
}

// accountRoleState는 계정의 지금 역할 상태(진술 값, 재확인 필요)를 읽는다. 확정 단계가 결속한 역할이 그 뒤 바뀌었는지 볼 때
// 쓴다(계약 §2-1). 계정이 없거나 대상을 읽지 못하면 ok가 거짓이다.
func (r *productTargetRegistry) accountRoleState(targetID, label string) (role string, revision uint64, reconfirm, ok bool) {
	if r == nil {
		return "", 0, false, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.check() != nil {
		return "", 0, false, false
	}
	st := r.accounts[targetID][label]
	if st == nil {
		return "", 0, false, false
	}
	return st.role, st.roleRevision, st.roleReconfirm, true
}

// bindingCredentialName은 실행 결속 디렉터리에 고정하는 자격 사본의 이름이다. 대상·라벨로 찾아 지울 수 있게 접두를 둔다.
func bindingCredentialName(targetID, label, sha string) string {
	return bindingCredentialPrefix(targetID, label) + sha[:16] + ".json"
}

func bindingCredentialPrefix(targetID, label string) string {
	return bindingCredentialTargetPrefix(targetID) + label + "."
}

// bindingCredentialTargetPrefix는 그 대상의 결속 자격 사본 이름 앞부분이다(계정 라벨 앞까지).
func bindingCredentialTargetPrefix(targetID string) string {
	return "account-" + targetID + "."
}
