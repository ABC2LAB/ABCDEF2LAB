package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/Autumn-27/artex/diagnosisprep"
)

// 점검 단위 시험 계정 자격(사용자 결정 2026-12-15: "점검이 끝나면 자격을 자동으로 지우고, 매번 새로 넣게 하기", 같은 날 "이행
// 점검까지는 그 저장된 계정으로 하고 새 점검에는 새로운 계정을 등록").
// 점검 하나는 최초 회차(탐색 · 진단)와 그 뒤 운영자가 고르는 재현 · 검증(선택 후보 검증 · 접근통제 후속 검토 · 이행점검)이다. 자격은
// 대상별로 저장돼 다음 점검에도 결속됐다(#967). 이제는 최초 회차가 시작될 때(attachRun) 그 회차가 결속을 고를 때 본 대상의 저장
// 자격(검증 전용 포함, 라벨 · 자격 해시, 값 없음)을 그 점검의 자격으로 적어 두고, 같은 대상에 새 점검을 만들 때(준비 서비스
// Create, PrepareNewInspection) 그 자격이 아직 그대로면 지운다. 재현 · 검증 실행은 그 사이 같은 자격으로 모델이 다시 로그인한다.
// 새 점검에는 운영자가 새로 넣은 자격만 쓴다. 그때 대상에 묶인 실행(이전 점검의 재현 · 검증)이 있으면 그 실행을 멈추지 않게 바로
// 지우지 않고 물린 자격(retired)으로 두어 어떤 새 결속도 고르지 않게 하고, 대상의 마지막 실행이 풀릴 때 지운다.
// 지우는 방법은 운영자 철회(clearAccountCredential)와 같다: 계정 저널에 credential_clear 줄(행위자 system, 단계 new_inspection,
// 그 자격을 쓴 최초 회차 참조, 값 없음)을 남기고 자격 파일과 결속 · 실행 디렉터리 사본을 지운다. 역할 진술은 운영자 철회처럼 재확인
// 필요가 된다(multi-account-authorization §2-1). 점검 자격 기록은 재시작 뒤에도 남도록 StateDir에 파일로 둔다.

const (
	// productSystemActor는 새 점검 자동 철회 줄의 행위자다. 운영자 줄과는 단계 칸으로 가른다.
	productSystemActor = "system"
	// credentialClearNewInspection은 같은 대상에 새 점검을 만들어 이전 점검의 자격을 지운 줄의 단계다.
	credentialClearNewInspection = "new_inspection"

	credentialRoundFileName = "credential-rounds.json"
	credentialRoundFormat   = "abc2lab.credential-rounds/v1"
	// maxCredentialRoundBytes는 점검 자격 기록 파일 상한이다. 한 줄은 200바이트 안팎이고 대상 · 계정 수가 작아 넉넉하다.
	maxCredentialRoundBytes = 1 << 20
)

func systemCredentialClearStage(stage string) bool { return stage == credentialClearNewInspection }

// systemClearRunRef는 자동 철회 줄의 실행 참조다(다른 저널 줄과 같은 "run-<작업>" 모양). 그 자격을 쓴 최초 회차를 가리킨다.
func systemClearRunRef(jobID string) string { return "run-" + jobID }

func validSystemClearRunRef(ref string) bool {
	job, ok := strings.CutPrefix(ref, "run-")
	return ok && managementReference.MatchString(job)
}

// replaySystemCredentialClear는 자동 철회 줄을 다시 읽는다. 줄의 자격 해시는 그때 지운 자격 판이라 지금 저장 해시와 같아야 한다.
func (r *productTargetRegistry) replaySystemCredentialClear(e productAccountEvent) error {
	if e.Action != accountCredentialClear || !diagnosisprep.ValidAccountLabel(e.Label) || !validSystemClearRunRef(e.RunRef) || !urlDigestValid(e.CredentialSHA256) ||
		e.StatementSHA256 != "" || e.Login != nil || e.Role != "" || e.JobRef != "" || e.MethodSHA256 != "" || e.AttemptRef != "" || e.Evidence != "" ||
		e.ReservationRef != "" || e.LoginMethod != nil {
		return errPreparation
	}
	st := r.accounts[e.TargetID][e.Label]
	if st == nil || st.credentialSHA256 == "" || st.credentialSHA256 != e.CredentialSHA256 {
		return errPreparation
	}
	st.credentialSHA256 = ""
	st.invalidateRole()
	return nil
}

// clearRunCredential은 점검에 쓴 자격이 지금도 저장 자격이면 자동 철회 줄을 남기고 자격 파일을 지운다. 그 사이 운영자가
// 자격을 다시 넣었거나(해시 다름) 이미 지워졌으면 아무것도 하지 않는다(cleared 거짓, 오류 없음). 철회된 대상에도 지운다(더 안전한 쪽).
func (r *productTargetRegistry) clearRunCredential(targetID, label, credentialSHA256, jobID, stage string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.check() != nil {
		return false, errPreparation
	}
	rec, ok := r.records[targetID]
	if !ok {
		return false, nil
	}
	st := r.accounts[targetID][label]
	if st == nil || st.credentialSHA256 == "" || st.credentialSHA256 != credentialSHA256 {
		return false, nil
	}
	if err := r.appendAccount(productAccountEvent{TargetID: targetID, Label: label, Action: accountCredentialClear, Actor: productSystemActor, At: r.now(),
		TargetRevision: rec.Target.Revision, CredentialSHA256: credentialSHA256, RunRef: systemClearRunRef(jobID), Stage: stage}); err != nil {
		return false, errPreparation
	}
	if err := r.removeCredential(targetID, label); err != nil {
		log.Printf("[preparation] 새 점검 자격 철회 때 자격 파일 삭제 실패: 대상=%s", targetID)
	}
	return true, nil
}

// storedCredentials는 대상에 지금 저장된 자격(라벨 → 자격 해시)이다. 검증 전용 계정도 들어간다. 값은 없다.
func (r *productTargetRegistry) storedCredentials(targetID string) map[string]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[string]string{}
	for label, st := range r.accounts[targetID] {
		if st.credentialSHA256 != "" {
			out[label] = st.credentialSHA256
		}
	}
	return out
}

// productBoundCredential은 저장 자격 하나(라벨 · 자격 해시)다. 값은 없다.
type productBoundCredential struct {
	Label            string
	CredentialSHA256 string
}

// credentialRound는 최초 회차가 시작될 때 대상에 저장돼 있던 자격 하나다(작업 · 대상 · 라벨 · 자격 해시, 값 없음).
type credentialRound struct {
	Job              string `json:"job"`
	Target           string `json:"target"`
	Label            string `json:"label"`
	CredentialSHA256 string `json:"credential_sha256"`
	// Retired는 새 점검이 물렸지만 대상에 묶인 실행이 있어 아직 지우지 못한 자격이다. 새 결속은 이 자격을 고르지 않는다.
	Retired bool `json:"retired,omitempty"`
}

type credentialRoundFile struct {
	Format string            `json:"format"`
	Rounds []credentialRound `json:"rounds"`
}

func (c credentialRound) valid() bool {
	return managementReference.MatchString(c.Job) && managementReference.MatchString(c.Target) && diagnosisprep.ValidAccountLabel(c.Label) && urlDigestValid(c.CredentialSHA256)
}

func (p *productRuntime) roundPath() string {
	if p.config.StateDir == "" {
		return ""
	}
	return filepath.Join(p.config.StateDir, credentialRoundFileName)
}

// saveRoundsLocked는 점검 자격 기록을 파일에 쓴다. activeMu를 잡고 부른다. 못 쓰면 로그만 남긴다: 이 프로세스 동안은 메모리 기록으로
// 지우고, 재시작하면 그 자격은 다음 점검에 한 번 더 쓰인 뒤 그다음 점검 때 지워진다(예전처럼 남는 쪽).
func (p *productRuntime) saveRoundsLocked() {
	path := p.roundPath()
	if path == "" {
		return
	}
	raw, err := json.Marshal(credentialRoundFile{Format: credentialRoundFormat, Rounds: append([]credentialRound{}, p.rounds...)})
	if err == nil {
		err = writePrivateFileAtomic(path, raw)
	}
	if err != nil {
		log.Print("[preparation] 점검 자격 기록을 쓰지 못함(재시작하면 이전 점검 자격이 다음 점검에 한 번 더 쓰일 수 있음)")
	}
}

// loadCredentialRounds는 준비 서비스가 시작할 때 점검 자격 기록을 읽는다. 없으면 빈 기록이다. 읽지 못하면 로그만 남기고 빈
// 기록으로 시작한다(그 자격은 다음 점검에 한 번 더 쓰인 뒤 그다음 점검 때 지워진다).
func (p *productRuntime) loadCredentialRounds() {
	path := p.roundPath()
	if path == "" {
		return
	}
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return
	}
	raw, err := readPrivateFile(path, maxCredentialRoundBytes)
	var file credentialRoundFile
	if err == nil {
		err = decodeLaunchJSON(raw, &file)
	}
	if err != nil || file.Format != credentialRoundFormat {
		log.Print("[preparation] 점검 자격 기록을 읽지 못함(이전 점검 자격이 다음 점검에 한 번 더 쓰일 수 있음)")
		return
	}
	p.activeMu.Lock()
	defer p.activeMu.Unlock()
	p.rounds = nil
	retired := map[string]bool{}
	for _, c := range file.Rounds {
		if !c.valid() {
			log.Print("[preparation] 형식 밖 점검 자격 기록을 버림")
			continue
		}
		p.rounds = append(p.rounds, c)
		if c.Retired {
			retired[c.Target] = true
		}
	}
	// 이전 프로세스의 실행은 끝났다(아직 묶인 실행이 없다). 그 실행 때문에 남긴 물린 자격을 지운다.
	for targetID := range retired {
		p.clearRetiredLocked(targetID)
	}
}

// recordInspectionCredentials는 최초 회차가 대상에 묶인 뒤 그 회차가 결속을 고를 때 본 저장 자격(credentials)을 이 점검의 자격으로
// 적는다. 고른 뒤 운영자가 다시 넣은 자격은 그 판이 아니라서 적히지 않는다. 같은 대상의 예전 점검 기록은 바꾸고, 물린 자격은 둔다.
// activeMu를 잡고 부른다(attachRun이 묶는 잠금 안에서).
func (p *productRuntime) recordInspectionCredentialsLocked(targetID, jobID string, credentials []productBoundCredential) {
	kept := p.rounds[:0]
	for _, c := range p.rounds {
		if c.Target != targetID || c.Retired {
			kept = append(kept, c)
		}
	}
	p.rounds = kept
	for _, c := range credentials {
		p.rounds = append(p.rounds, credentialRound{Job: jobID, Target: targetID, Label: c.Label, CredentialSHA256: c.CredentialSHA256})
	}
	p.saveRoundsLocked()
}

// retiredCredentials는 대상의 물린 자격(라벨 → 자격 해시)이다. 결속을 고를 때 뺀다.
func (p *productRuntime) retiredCredentials(targetID string) map[string]string {
	p.activeMu.Lock()
	defer p.activeMu.Unlock()
	var out map[string]string
	for _, c := range p.rounds {
		if c.Target == targetID && c.Retired {
			if out == nil {
				out = map[string]string{}
			}
			out[c.Label] = c.CredentialSHA256
		}
	}
	return out
}

// clearRoundsLocked는 대상의 점검 자격 기록 중 고른 것(pick)을 지우고 기록에서 뺀다. 지우지 못한 것(저널 쓰기 실패)은 남긴다.
// activeMu를 잡고 부른다.
func (p *productRuntime) clearRoundsLocked(targetID string, pick func(credentialRound) bool) error {
	picked := false
	for _, c := range p.rounds {
		if c.Target == targetID && pick(c) {
			picked = true
			break
		}
	}
	// 지울 것이 없으면 파일을 다시 쓰지 않는다(실행이 풀릴 때마다 불린다).
	if !picked {
		return nil
	}
	var cleared []string
	var failed error
	kept := p.rounds[:0]
	for _, c := range p.rounds {
		if c.Target != targetID || !pick(c) {
			kept = append(kept, c)
			continue
		}
		done, err := p.targets.clearRunCredential(targetID, c.Label, c.CredentialSHA256, c.Job, credentialClearNewInspection)
		if err != nil {
			kept = append(kept, c)
			failed = err
			continue
		}
		if done {
			cleared = append(cleared, c.Label)
		}
	}
	p.rounds = kept
	p.saveRoundsLocked()
	for _, label := range cleared {
		p.removeBindingCredentials(targetID, label)
	}
	if len(cleared) > 0 {
		log.Printf("[preparation] 새 점검: 이전 점검 시험 계정 자격 %d개를 지움: 대상=%s", len(cleared), targetID)
	}
	if failed != nil {
		log.Printf("[preparation] 새 점검: 이전 점검 자격을 지우지 못함: 대상=%s", targetID)
	}
	return failed
}

// clearRetiredLocked는 대상의 마지막 실행이 풀릴 때 물린 자격을 지운다. 실패는 로그만 남긴다(다음 새 점검 때 다시 지운다).
func (p *productRuntime) clearRetiredLocked(targetID string) {
	_ = p.clearRoundsLocked(targetID, func(c credentialRound) bool { return c.Retired })
}

// retirePreviousInspection은 같은 대상에 새 점검을 만들 때 이전 점검의 자격 중 아직 그대로인 것을 지운다. 그 대상에 아직 묶인
// 실행(이전 점검의 재현 · 검증 등)이 있으면 도는 실행을 account_binding_changed로 멈추지 않게 지우지 않고 물린 자격으로 둔다 —
// 새 점검을 포함한 새 결속은 그 자격을 고르지 않고, 대상의 마지막 실행이 풀릴 때 지운다. 승인 대상이 아니면 아무것도 하지 않는다
// (점검 만들기는 Inspect가 거절한다). 저널을 쓰지 못하면 오류다(점검을 만들지 않는다).
func (p *productRuntime) retirePreviousInspection(principal, targetURL string) error {
	rec, err := p.targets.lookup(principal, targetURL, "")
	if err != nil {
		return nil
	}
	targetID := rec.Target.ID
	p.activeMu.Lock()
	defer p.activeMu.Unlock()
	if len(p.active[targetID]) > 0 {
		retired := 0
		for i := range p.rounds {
			if p.rounds[i].Target == targetID && !p.rounds[i].Retired {
				p.rounds[i].Retired = true
				retired++
			}
		}
		if retired > 0 {
			p.saveRoundsLocked()
			log.Printf("[preparation] 새 점검: 같은 대상에 도는 실행이 있어 이전 점검 자격 %d개를 물리고 그 실행이 끝날 때 지움: 대상=%s", retired, targetID)
		}
		return nil
	}
	return p.clearRoundsLocked(targetID, func(credentialRound) bool { return true })
}

// markInspectionCredentials는 계정 목록에서 이미 점검에 쓴 자격(새 점검에는 쓰지 않고 새 점검을 만들 때 지움)을 표시한다.
func (p *productRuntime) markInspectionCredentials(targetID string, accounts []diagnosisprep.ProductAccount) {
	stored := p.targets.storedCredentials(targetID)
	p.activeMu.Lock()
	defer p.activeMu.Unlock()
	for i := range accounts {
		if !accounts[i].CredentialConfigured {
			continue
		}
		sha := stored[accounts[i].Label]
		for _, c := range p.rounds {
			if c.Target == targetID && c.Label == accounts[i].Label && sha != "" && c.CredentialSHA256 == sha {
				accounts[i].CredentialUsedByInspection = true
				break
			}
		}
	}
}
