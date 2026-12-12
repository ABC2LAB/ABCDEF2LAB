// Package e2host는 제품 실행과 분리된 E② v3 감사 게시자다.
package e2host

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/artex/e2checkpoint"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/transmit"
)

var ErrUnavailable = errors.New("e2host: product audit host unavailable")
var ErrEventMissing = errors.New("e2host: verified event missing")
var ErrBindingMismatch = errors.New("e2host: verified event binding mismatch")

// ErrNotReady는 근거 조회에 아직 답할 수 없다는 뜻이다(같은 저널의 다른 시도가 송신 중이거나, 찾는 시도의 결과가 아직
// 기록되지 않음). 무결성 문제가 아니므로 Host는 기록 연결을 끊지 않고, 부른 쪽은 시한 안에서 다시 묻는다(2026-12-01 사용자
// 결정: 조회 하나의 거부가 기록 연결을 통째로 끊어 감사 잠금으로 회차 마감을 확인하지 못한 crAPI 실제 회차).
var ErrNotReady = errors.New("e2host: verification not ready")

// ErrProofLimit은 이 실행이 내줄 수 있는 근거 체크포인트 수(실행을 열 때 받은 상한)를 다 썼다는 뜻이다. 다시 물어도 같으므로 부른
// 쪽은 그 근거만 없는 것으로 친다. 기록 연결은 끊지 않는다.
var ErrProofLimit = errors.New("e2host: evidence checkpoint limit reached")

// ErrRecoveryRequired는 이전 실행의 열린 저널(복구 기록 없음)이 남아 새 실행을 열 수 없다는 뜻이다. 오프라인 운영자 복구
// (product-e2-recover)가 필요하다. 결과 불명 시도를 숨기지 않으려고 자동으로 풀지 않는다(2026-12-01 사용자 결정).
// ErrUnavailable로도 보인다.
var ErrRecoveryRequired = fmt.Errorf("%w: open run needs operator recovery", ErrUnavailable)

// AdmissionStatus는 Host가 지금 새 실행을 열 수 있는지다(읽기 전용, 실행 참조·MAC·시도 ID 같은 값은 싣지 않는다).
// 회차 시작 전에 막혀 있으면 탐색 비용을 쓰기 전에 시작을 거절하려고 쓴다(2026-12-01 사용자 결정, VAmPI 4·5회차).
type AdmissionStatus struct {
	// ActiveRuns는 지금 이 Host에 열린 실행 수다(0이 아니면 새 실행을 열 수 없다).
	ActiveRuns int `json:"active_runs"`
	// OpenAllowed는 지금 새 실행을 열 수 있는지다(활성 실행 없음, 남은 저널 검사 통과).
	OpenAllowed bool `json:"open_allowed"`
	// RecoveryRequired는 이전 실행의 열린 저널이 남아 운영자 복구가 필요하다는 뜻이다.
	RecoveryRequired bool `json:"recovery_required"`
}

// Host는 보관소 접속과 감사 키를 실행 프로세스에 넘기지 않는다.
type Host struct {
	scanMu sync.Mutex
	mu     sync.Mutex
	db     *sql.DB
	store  *e2checkpoint.Store
	epoch  e2checkpoint.Epoch
	key    []byte
	keyRef string
	root   string
	active map[string]*run
}

type run struct {
	mu          sync.Mutex
	owner       *Host
	recorder    *e2checkpoint.Recorder
	scope       transmit.Scope
	directory   string
	revision    string
	binding     e2checkpoint.Binding
	closed      bool
	sealOK      bool
	interruptOK bool
	fenced      bool
	// issued는 이 세션이 Verified로 내준 근거 체크포인트다(내준 순서). 봉인 때 봉인 head에 포함되는지 확인한다.
	issued     []e2proxy.JournalCheckpoint
	issuedSet  map[e2proxy.JournalCheckpoint]bool
	proofLimit int
	// issueBroken은 발급 목록 덧붙이기가 실패하고 되돌리지도 못한 상태다. 그 뒤로는 근거를 내주지 않는다.
	issueBroken bool
	ctx         context.Context
	cancel      context.CancelFunc
}

// 근거 체크포인트 상한(2026-12-04). 실행 하나가 내줄 수 있는 서로 다른 체크포인트 수는 실행을 열 때 받은 상한(실행 요청 수
// N + E③ 확정 단계 최대치, 서버 e2HTTPProofLimit)이다. 근거는 송신을 마친 시도마다 많아야 하나라 N을 넘지 않고, E③ 확정
// 단계의 검증은 서로 다른 head마다 하나라 확정 몫 요청(다시 로그인 5 + 신원 2 + 종류(최대 16)×4) + 첫 head 1을 넘지 않는다. 처음 상한 128(#810)은 E③만 근거를 쓸 때 잡은 값이었는데 #950부터
// 모델 단계 호출 마감마다 같은 목록에서 근거를 받아, 긴 회차에서 E③ 몫이 남지 않았다(12/4 VAmPI product_journal_proof_limit).
const (
	// MaxProofLimit은 실행을 열 때 받을 수 있는 상한의 최대치다. 제품 대상 요청 코드 상한(diagnosisprep.MaxTargetRequests 4000,
	// 2026-12-12)에 E③ 최대치 72를 더한 4072보다 크게 둔다. 봉인 확인 시간·메모리가 이 수에 비례한다(근거 4072개·저널 약
	// 9 MB를 한 번 훑는 대조가 0.2초 안팎, 2026-12-12 측정).
	MaxProofLimit = 4096
	// legacyProofLimit은 상한을 남기지 않던 v1 발급 목록(실행마다 128)의 상한이다. 예전 기록을 읽을 때만 쓴다.
	legacyProofLimit = 128
	// sealCheckPage는 봉인 확인 결과를 IPC로 한 번에 넘기는 수다. 한 줄(maxMessage 32 KiB) 안에 든다(근거 하나 JSON 약 110바이트).
	sealCheckPage = 128
)

// Verification은 검증한 결과 사건과 그 사건을 검증한 현재 head 체크포인트다. 판정은 이 체크포인트를 근거로
// 저장하고, 봉인 뒤 그 체크포인트가 봉인 저널 앞부분에 있는지 따로 확인한다(E1, 2026-11-20 결정).
type Verification struct {
	Event      e2proxy.Event
	Checkpoint e2proxy.JournalCheckpoint
}

// ObservationRef identifies one ordinary E² result. It grants no E③
// ownership verdict; the Host only attests that this exact completed event
// exists in the currently authenticated journal prefix.
type ObservationRef struct {
	CallRef   string `json:"call_ref"`
	AttemptID string `json:"attempt_id"`
	Sequence  uint64 `json:"sequence"`
	// Program is empty for ordinary candidate observations. Only the separate
	// followup_observed operation accepts a follow-up program attribution.
	Program e2proxy.ProgramCallKind `json:"program,omitempty"`
}

// SealCheck는 내준 근거 체크포인트 하나의 봉인 포함 결과다. 같은 저널의 체크포인트라 저널 ID·범위는 Head와 같다.
type SealCheck struct {
	Sequence uint64 `json:"sequence"`
	MAC      string `json:"mac"`
	Included bool   `json:"included"`
}

// SealResult는 마감 head와 근거 체크포인트별 포함 결과다. Included=false는 마감 저널이 그 체크포인트를 앞부분으로
// 갖지 않는다는 뜻이다(되감기·다른 분기). Phase는 마감 종류다. 봉인 응답은 늘 sealed이고, 연결이 끊겨 Host가
// interrupted로 마감한 저널은 Host 볼륨 기록에만 interrupted로 남는다 — 포함돼도 정상 봉인으로 보지 않는다.
type SealResult struct {
	Phase e2checkpoint.Phase        `json:"phase"`
	Head  e2proxy.JournalCheckpoint `json:"head"`
	// Limit은 이 실행의 근거 상한이다(실행을 열 때 받은 값, 예전 v1 기록은 128). len(Checks) <= Limit.
	Limit  int         `json:"limit"`
	Checks []SealCheck `json:"checks"`
}

const (
	sealChecksVersion = "jindo.e2host-seal-checks/v1"
	issuedVersion     = "jindo.e2host-evidence-checkpoints/v1"
	issuedLogVersion  = "jindo.e2host-evidence-checkpoints/v2"
	sealChecksFile    = "seal-checks"
	issuedFile        = "evidence-checkpoints"
	// issuedLogFile은 v2 발급 목록이다. 첫 줄은 판·상한, 그 뒤 근거 하나에 한 줄을 덧붙인다.
	issuedLogFile = "evidence-checkpoints.jsonl"
)

type lease struct{ run *run }

func (h *Host) Acquire(_ context.Context, access e2checkpoint.Access) (e2checkpoint.Lease, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.active[access.Binding.Scope.RunRef]
	if r == nil || r.binding != (e2checkpoint.Binding{}) && r.binding != access.Binding ||
		access.Epoch != h.epoch || access.Binding.KeyRef != h.keyRef || access.Binding.Scope != r.scope ||
		access.Binding.PublisherRef != "product-e2-host" || r.ctx.Err() != nil {
		return nil, ErrUnavailable
	}
	if access.Purpose != e2checkpoint.PublishAccess && access.Purpose != e2checkpoint.HeadAccess && access.Purpose != e2checkpoint.VerifyAccess {
		return nil, ErrUnavailable
	}
	// 등록의 journal ID는 Recorder가 생성한다. 등록 직후에만 처음 결속한다.
	if r.binding == (e2checkpoint.Binding{}) {
		if access.Purpose != e2checkpoint.PublishAccess || access.Publication.Kind != e2checkpoint.Register {
			return nil, ErrUnavailable
		}
		r.binding = access.Binding
	}
	if access.Purpose == e2checkpoint.PublishAccess &&
		(r.fenced && access.Publication.Kind != e2checkpoint.Seal && access.Publication.Kind != e2checkpoint.Interrupt ||
			access.Publication.Kind == e2checkpoint.Seal && !r.sealOK ||
			access.Publication.Kind == e2checkpoint.Interrupt && !r.interruptOK) {
		return nil, ErrUnavailable
	}
	return lease{r}, nil
}
func (l lease) Context() context.Context  { return l.run.ctx }
func (l lease) Epoch() e2checkpoint.Epoch { return l.run.owner.epoch }
func (l lease) ResolveKey(_ context.Context, binding e2checkpoint.Binding) ([]byte, error) {
	h := l.run.owner
	h.mu.Lock()
	defer h.mu.Unlock()
	if l.run.ctx.Err() != nil || l.run.binding != binding {
		return nil, ErrUnavailable
	}
	return append([]byte(nil), h.key...), nil
}
func (l lease) Release() {}

// New는 Host 전용 DB 연결과 비밀을 받는다. 제품 실행 측은 이 값을 볼 수 없다.
func New(db *sql.DB, epoch e2checkpoint.Epoch, keyRef string, key []byte, root string) (*Host, error) {
	if db == nil || epoch.StoreRef == "" || epoch.EpochRef == "" || epoch.Generation == 0 ||
		epoch.AnchorDigest == ([sha256.Size]byte{}) || len(key) < 32 || keyRef == "" || root == "" {
		return nil, ErrUnavailable
	}
	h := &Host{db: db, epoch: epoch, key: append([]byte(nil), key...), keyRef: keyRef, root: root, active: make(map[string]*run)}
	store, err := e2checkpoint.New(db, h, 256<<20, 10*time.Second)
	if err != nil {
		return nil, ErrUnavailable
	}
	h.store = store
	return h, nil
}

// CheckEpoch는 Host 전용 anchor와 DB epoch의 일치를 시작 전에 확인한다.
func (h *Host) CheckEpoch(ctx context.Context, db *sql.DB) error {
	if h == nil || ctx == nil || db == nil {
		return ErrUnavailable
	}
	var ref string
	var generation int64
	var digest []byte
	if err := db.QueryRowContext(ctx, `SELECT epoch_ref,generation,anchor_digest FROM e2_http_audit_epochs WHERE store_ref=$1`, h.epoch.StoreRef).
		Scan(&ref, &generation, &digest); err != nil || ref != h.epoch.EpochRef || generation != int64(h.epoch.Generation) ||
		len(digest) != sha256.Size || string(digest) != string(h.epoch.AnchorDigest[:]) {
		return ErrUnavailable
	}
	return nil
}

// Admission은 새 실행을 열 수 있는지 본다(Open과 같은 검사, 실행은 만들지 않음). 이전 실행의 열린 저널이 남아 있으면
// RecoveryRequired, 그 밖에 검사를 통과하지 못하면 오류다.
func (h *Host) Admission(ctx context.Context) (AdmissionStatus, error) {
	if h == nil || ctx == nil || ctx.Err() != nil {
		return AdmissionStatus{}, ErrUnavailable
	}
	h.mu.Lock()
	active := len(h.active)
	h.mu.Unlock()
	if active != 0 {
		return AdmissionStatus{ActiveRuns: active}, nil
	}
	h.scanMu.Lock()
	defer h.scanMu.Unlock()
	switch err := h.checkRestoredHeads(ctx, false, "", nil); {
	case err == nil:
		return AdmissionStatus{OpenAllowed: true}, nil
	case errors.Is(err, ErrRecoveryRequired):
		return AdmissionStatus{RecoveryRequired: true}, nil
	default:
		return AdmissionStatus{}, err
	}
}

// Open은 실행 하나를 연다. proofLimit은 이 실행이 내줄 근거 체크포인트 수의 상한이다(1..MaxProofLimit). 상한은 발급 목록
// 첫 줄에 남겨, 연결이 끊긴 실행을 다른 run 객체·재기동 뒤 interrupted로 마감할 때도 같은 상한으로 목록을 읽는다.
func (h *Host) Open(ctx context.Context, scope transmit.Scope, policyRevision string, proofLimit int) (*Session, error) {
	if h == nil || ctx == nil || ctx.Err() != nil || scope.RunRef == "" || policyRevision == "" || proofLimit < 1 || proofLimit > MaxProofLimit {
		return nil, ErrUnavailable
	}
	h.scanMu.Lock()
	defer h.scanMu.Unlock()
	// 검증과 새 실행 등록을 직렬화하여 종료 복구와 새 송신이 경합하지 않게 한다. 열린 저널이 남아 운영자 복구가 필요하면
	// 그 오류(ErrRecoveryRequired, ErrUnavailable로도 보임)를 그대로 돌려준다.
	if err := h.checkRestoredHeads(ctx, false, "", nil); err != nil {
		if errors.Is(err, ErrRecoveryRequired) {
			return nil, ErrRecoveryRequired
		}
		return nil, ErrUnavailable
	}
	h.mu.Lock()
	if len(h.active) != 0 || h.active[scope.RunRef] != nil {
		h.mu.Unlock()
		return nil, ErrUnavailable
	}
	rctx, cancel := context.WithCancel(context.Background())
	r := &run{owner: h, scope: scope, revision: policyRevision, ctx: rctx, cancel: cancel,
		issuedSet: map[e2proxy.JournalCheckpoint]bool{}, proofLimit: proofLimit}
	h.active[scope.RunRef] = r
	h.mu.Unlock()
	directory, err := createRunDirectory(h.root, scope.RunRef)
	if err != nil {
		h.remove(r)
		return nil, ErrUnavailable
	}
	r.directory = directory
	if createIssuedLog(directory, proofLimit) != nil {
		h.remove(r)
		return nil, ErrUnavailable
	}
	recorder, err := e2checkpoint.OpenRecorder(ctx, e2checkpoint.RecorderConfig{
		Store: h.store, Epoch: h.epoch, PublisherRef: "product-e2-host", Directory: directory,
		Filename: "events.jsonl", Scope: scope, KeyRef: h.keyRef, Key: h.key,
	})
	if err != nil {
		h.remove(r)
		return nil, ErrUnavailable
	}
	r.recorder = recorder
	if r.persistHead(ctx) != nil {
		_ = recorder.Abort()
		h.remove(r)
		return nil, ErrUnavailable
	}
	return &Session{run: r}, nil
}

func (h *Host) remove(r *run) {
	h.mu.Lock()
	delete(h.active, r.scope.RunRef)
	r.cancel()
	h.mu.Unlock()
}

// Session은 한 실행만 소유하며 Record 실패 뒤 같은 실행에서 재시도하지 않는다.
type Session struct{ run *run }

// Verified는 현재 저장소 head와 같은 저널 스냅샷에서 마지막 E③ 결과만 돌려준다.
// 호출자 제공 참조나 이전 ACK는 현재성의 근거로 사용하지 않는다.
func (s *Session) Verified(ctx context.Context, binding e3contract.RunBinding, ref e3contract.CallRef) (e2proxy.Event, error) {
	v, err := s.VerifiedAt(ctx, binding, ref)
	return v.Event, err
}

// VerifiedAt은 Verified와 같고, 검증에 쓴 현재 head 체크포인트를 함께 돌려준다. 돌려준 체크포인트는 봉인 때 포함
// 여부를 확인할 목록에 남긴다.
func (s *Session) VerifiedAt(ctx context.Context, binding e3contract.RunBinding, ref e3contract.CallRef) (Verification, error) {
	event, checkpoint, err := s.verified(ctx, binding, ref)
	if err != nil {
		return Verification{}, err
	}
	return Verification{Event: event, Checkpoint: checkpoint}, nil
}

func (s *Session) ObservedAt(ctx context.Context, ref ObservationRef) (Verification, error) {
	if ref.Program != "" {
		return Verification{}, ErrBindingMismatch
	}
	return s.observedAt(ctx, ref, "")
}

// FollowupObservedAt authenticates one read-only follow-up program result
// under its fresh plan-bound journal. It cannot verify an ordinary result or
// an E③ result and does not grant E③ authority.
func (s *Session) FollowupObservedAt(ctx context.Context, ref ObservationRef) (Verification, error) {
	if ref.Program != e2proxy.ProgramFollowupLogin && ref.Program != e2proxy.ProgramFollowupRead &&
		ref.Program != e2proxy.ProgramFollowupAnonymousRead {
		return Verification{}, ErrBindingMismatch
	}
	return s.observedAt(ctx, ref, ref.Program)
}

func (s *Session) observedAt(ctx context.Context, ref ObservationRef, expected e2proxy.ProgramCallKind) (Verification, error) {
	if s == nil || s.run == nil || ctx == nil || ref.CallRef == "" || ref.AttemptID == "" || ref.Sequence == 0 {
		return Verification{}, ErrBindingMismatch
	}
	r := s.run
	if expected != "" {
		caseRef := r.scope.CaseRef
		if !strings.HasPrefix(caseRef, "followup-") || len(caseRef) != len("followup-")+64 {
			return Verification{}, ErrBindingMismatch
		}
		if digest, err := hex.DecodeString(strings.TrimPrefix(caseRef, "followup-")); err != nil || len(digest) != 32 || hex.EncodeToString(digest) != strings.TrimPrefix(caseRef, "followup-") {
			return Verification{}, ErrBindingMismatch
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.owner.mu.Lock()
	fenced := r.fenced
	r.owner.mu.Unlock()
	if r.closed || fenced || r.recorder == nil || r.ctx.Err() != nil {
		return Verification{}, ErrUnavailable
	}
	events, head, err := r.verifiedEvents(ctx)
	// 다른 호출의 시도가 아직 송신 중이어도(intent만 있음) 근거를 낸다. 찾는 결과 행이 그 시도가 끝났다는 근거이고, 내준
	// 체크포인트는 봉인 때 최종 저널의 앞부분인지 따로 확인한다. 저널 전체가 끝나기를 요구하면 동시 Worker가 있는 회차에서
	// 근거 조회가 거부되고, 그 거부가 기록 연결을 끊어 송신 중이던 시도의 결과 기록이 실패한다(감사 잠금 → 마감 미확인,
	// 2026-12-01 crAPI 실제 회차). 짝이 깨진 저널은 지금처럼 거부한다.
	pending, paired := unfinishedAttempts(events)
	if err != nil || head.Phase != e2checkpoint.Open || !paired ||
		head.Checkpoint.Version != e2proxy.JournalVersionV3 || head.Checkpoint.Scope != r.scope {
		return Verification{}, ErrUnavailable
	}
	var matched e2proxy.Event
	for _, event := range events {
		if event.Stage == "result" && event.CallRef == ref.CallRef && event.AttemptID == ref.AttemptID && event.Sequence == ref.Sequence {
			if matched.Stage != "" {
				return Verification{}, ErrBindingMismatch
			}
			matched = event
		}
	}
	if matched.Stage == "" {
		// 찾는 시도가 송신 중이면(intent만 있음) 결과가 곧 기록된다. 없는 이벤트가 아니라 아직 못 답하는 것이다.
		for _, attempt := range pending {
			if attempt == ref.AttemptID {
				return Verification{}, ErrNotReady
			}
		}
		return Verification{}, ErrEventMissing
	}
	if matched.Scope != r.scope || matched.PolicyRevision != r.revision || matched.Program != expected || matched.E3Audit != nil ||
		matched.Decision != "allowed" || !matched.ForwardAttempted || !matched.ResponseComplete || !matched.AuditComplete ||
		matched.NotSent || matched.ResponseTruncated {
		return Verification{}, ErrBindingMismatch
	}
	if err := r.issue(head.Checkpoint); err != nil {
		return Verification{}, err
	}
	return Verification{Event: matched, Checkpoint: head.Checkpoint}, nil
}

func (s *Session) verified(ctx context.Context, binding e3contract.RunBinding, ref e3contract.CallRef) (e2proxy.Event, e2proxy.JournalCheckpoint, error) {
	none := e2proxy.JournalCheckpoint{}
	if s == nil || s.run == nil || ctx == nil {
		return e2proxy.Event{}, none, ErrUnavailable
	}
	if binding.Validate() != nil || ref.CallRef == "" || ref.AttemptID == "" || ref.Sequence == 0 {
		return e2proxy.Event{}, none, ErrBindingMismatch
	}
	r := s.run
	r.mu.Lock()
	defer r.mu.Unlock()
	r.owner.mu.Lock()
	fenced := r.fenced
	r.owner.mu.Unlock()
	if r.closed || fenced || r.recorder == nil || r.ctx.Err() != nil {
		return e2proxy.Event{}, none, ErrUnavailable
	}
	if binding.RunRef != r.scope.RunRef || binding.TaskRef != r.scope.TaskRef ||
		binding.E2PolicyRef != r.scope.PolicyRef {
		return e2proxy.Event{}, none, ErrBindingMismatch
	}
	events, head, err := r.verifiedEvents(ctx)
	if err != nil || head.Phase != e2checkpoint.Open ||
		head.Checkpoint.Version != e2proxy.JournalVersionV3 || head.Checkpoint.Scope != r.scope {
		return e2proxy.Event{}, none, ErrUnavailable
	}
	// 확정 결과는 "지금 head의 마지막 E③ 결과"라 송신 중 시도가 있으면 답하지 않는다(더 새 결과가 생길 수 있음). 다만
	// 그것은 상태이지 무결성 문제가 아니므로 연결을 끊지 않고 ErrNotReady다. 짝이 깨진 저널만 무결성 실패다.
	if pending, paired := unfinishedAttempts(events); !paired {
		return e2proxy.Event{}, none, ErrUnavailable
	} else if len(pending) != 0 {
		return e2proxy.Event{}, none, ErrNotReady
	}
	var latest e2proxy.Event
	for _, event := range events {
		if event.CallRef == ref.CallRef && event.Stage == "result" {
			latest = event
		}
	}
	if latest.Stage == "" {
		return e2proxy.Event{}, none, ErrEventMissing
	}
	if latest.AttemptID != ref.AttemptID || latest.Sequence != ref.Sequence ||
		latest.PolicyRevision != r.revision || latest.E3Audit == nil ||
		latest.E3Audit.E3.JobRef != binding.JobRef ||
		latest.E3Audit.E3.GenerationRef != binding.GenerationRef ||
		latest.E3Audit.E3.InstanceRef != binding.InstanceRef ||
		latest.E3Audit.E3.Policy != binding.Policy {
		return e2proxy.Event{}, none, ErrBindingMismatch
	}
	if err := r.issue(head.Checkpoint); err != nil {
		return e2proxy.Event{}, none, err
	}
	return latest, head.Checkpoint, nil
}

// issue는 내줄 체크포인트를 봉인 확인 목록에 넣는다. 같은 head면 한 번만 넣고, 상한을 넘는 새 체크포인트는 내주지
// 않는다(봉인 때 확인하지 못할 근거를 주지 않는다). 목록은 내주기 전에 Host 볼륨의 발급 목록에 한 줄 덧붙여(Sync), 연결이
// 끊겨 Host가 interrupted로 마감할 때(다른 run 객체·재기동 뒤)도 같은 목록으로 대조한다. 호출자는 run 잠금을 보유한다.
// 상한에 닿으면 ErrProofLimit(연결 유지), 목록을 남기지 못하면 ErrUnavailable(Host 저장 장애)이다.
func (r *run) issue(checkpoint e2proxy.JournalCheckpoint) error {
	if r.issuedSet[checkpoint] {
		return nil
	}
	if r.issueBroken {
		return ErrUnavailable
	}
	if len(r.issued) >= r.proofLimit {
		return ErrProofLimit
	}
	line, err := json.Marshal(checkpoint)
	if err != nil {
		return ErrUnavailable
	}
	if err := appendIssued(r.directory, append(line, '\n')); err != nil {
		if errors.Is(err, errIssuedTorn) {
			r.issueBroken = true
		}
		return ErrUnavailable
	}
	r.issued = append(r.issued, checkpoint)
	r.issuedSet[checkpoint] = true
	return nil
}

// errIssuedTorn은 덧붙이기가 실패한 뒤 파일을 원래 길이로 되돌리지 못한 것이다.
var errIssuedTorn = errors.New("e2host: evidence checkpoint log not restored")

type issuedLogHeader struct {
	Version string `json:"version"`
	Limit   int    `json:"limit"`
}

// createIssuedLog는 새 실행의 발급 목록을 판·상한 한 줄로 만든다(Sync, 디렉터리 Sync).
func createIssuedLog(directory string, limit int) error {
	header, err := json.Marshal(issuedLogHeader{Version: issuedLogVersion, Limit: limit})
	if err != nil {
		return ErrUnavailable
	}
	path := filepath.Join(directory, issuedLogFile)
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return ErrUnavailable
	}
	_, writeErr := file.Write(append(header, '\n'))
	syncErr := file.Sync()
	closeErr := file.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		return ErrUnavailable
	}
	return syncDirectory(directory)
}

// appendIssued는 발급 목록 끝에 근거 한 줄을 덧붙이고 Sync한다. 쓰기·Sync가 실패하면 원래 길이로 되돌린다(되돌리지 못하면
// errIssuedTorn). 되돌린 뒤의 목록은 내준 근거만 담는다. 프로세스가 덧붙이는 도중 죽어 끝 줄이 끊기면 그 근거는 내주지
// 않은 것이고, 읽는 쪽(readIssued)이 끊긴 끝 줄을 버린다.
func appendIssued(directory string, line []byte) error {
	file, err := os.OpenFile(filepath.Join(directory, issuedLogFile), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return ErrUnavailable
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		return ErrUnavailable
	}
	_, writeErr := file.Write(line)
	if syncErr := file.Sync(); writeErr != nil || syncErr != nil {
		if file.Truncate(info.Size()) != nil || file.Sync() != nil {
			return errIssuedTorn
		}
		return ErrUnavailable
	}
	return nil
}

func syncDirectory(directory string) error {
	dir, err := os.Open(directory)
	if err != nil {
		return ErrUnavailable
	}
	err = dir.Sync()
	_ = dir.Close()
	if err != nil {
		return ErrUnavailable
	}
	return nil
}

type issuedRecord struct {
	Version     string                      `json:"version"`
	Checkpoints []e2proxy.JournalCheckpoint `json:"checkpoints"`
}

// readIssued는 Host 볼륨의 근거 목록과 그 실행의 상한을 읽는다. v2(한 줄씩 덧붙인 목록)가 있으면 그것을, 없으면 예전 v1
// 파일(전체를 다시 쓴 목록, 상한 128)을 읽는다. 둘 다 없으면 내준 근거가 없다(예전 실행, 상한 128). v2 끝 줄이 줄바꿈 없이 끊겼으면
// 덧붙이다 죽은 것이라(그 근거는 내주지 않음) 버린다. 그 밖의 손상·상한 초과는 ErrUnavailable이다.
func readIssued(directory string) ([]e2proxy.JournalCheckpoint, int, error) {
	path := filepath.Join(directory, issuedLogFile)
	if _, err := os.Lstat(path); err == nil {
		return readIssuedLog(path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, 0, ErrUnavailable
	}
	path = filepath.Join(directory, issuedFile+".json")
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return nil, legacyProofLimit, nil
	}
	raw, err := readSnapshot(path)
	if err != nil {
		return nil, 0, ErrUnavailable
	}
	var record issuedRecord
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&record) != nil || record.Version != issuedVersion || len(record.Checkpoints) > legacyProofLimit {
		return nil, 0, ErrUnavailable
	}
	return record.Checkpoints, legacyProofLimit, nil
}

func readIssuedLog(path string) ([]e2proxy.JournalCheckpoint, int, error) {
	raw, err := readSnapshot(path)
	if err != nil {
		return nil, 0, ErrUnavailable
	}
	defer clear(raw)
	lines := bytes.SplitAfter(raw, []byte("\n"))
	if last := lines[len(lines)-1]; len(last) == 0 || last[len(last)-1] != '\n' {
		lines = lines[:len(lines)-1] // 빈 꼬리이거나 끊긴 끝 줄
	}
	strict := func(line []byte, target any) bool {
		decoder := json.NewDecoder(bytes.NewReader(line))
		decoder.DisallowUnknownFields()
		return decoder.Decode(target) == nil && decoder.Decode(new(any)) == io.EOF
	}
	var header issuedLogHeader
	if len(lines) == 0 || !strict(lines[0], &header) || header.Version != issuedLogVersion ||
		header.Limit < 1 || header.Limit > MaxProofLimit || len(lines)-1 > header.Limit {
		return nil, 0, ErrUnavailable
	}
	out := make([]e2proxy.JournalCheckpoint, 0, len(lines)-1)
	seen := map[e2proxy.JournalCheckpoint]bool{}
	for _, line := range lines[1:] {
		var checkpoint e2proxy.JournalCheckpoint
		if !strict(line, &checkpoint) || seen[checkpoint] {
			return nil, 0, ErrUnavailable
		}
		seen[checkpoint] = true
		out = append(out, checkpoint)
	}
	return out, header.Limit, nil
}

func (s *Session) Record(ctx context.Context, event e2proxy.Event) error {
	if s == nil || s.run == nil || ctx == nil {
		return ErrUnavailable
	}
	r := s.run
	r.mu.Lock()
	defer r.mu.Unlock()
	r.owner.mu.Lock()
	fenced := r.fenced
	r.owner.mu.Unlock()
	if r.closed || fenced || r.recorder == nil || event.Version != e2proxy.JournalVersionV3 ||
		event.Scope != r.scope || event.PolicyRevision != r.revision {
		return ErrUnavailable
	}
	if err := r.recorder.Record(ctx, event); err != nil {
		r.owner.mu.Lock()
		r.fenced = true
		r.owner.mu.Unlock()
		return ErrUnavailable
	}
	if r.persistHead(ctx) != nil {
		r.owner.mu.Lock()
		r.fenced = true
		r.owner.mu.Unlock()
		return ErrUnavailable
	}
	return nil
}

// Seal은 실행 측의 drain 완료 통지를 받은 뒤에만 요청된다.
func (s *Session) Seal(ctx context.Context) error {
	_, err := s.SealChecked(ctx)
	return err
}

// SealChecked는 Seal과 같고, 봉인한 뒤 이 세션이 내준 근거 체크포인트마다 봉인 head에 포함되는지 확인한 결과를
// Host 볼륨(seal-checks.json)에 남기고 돌려준다. 확인 자체를 못 하면(읽기 실패 등) 봉인은 성공으로 두고 결과만
// nil이다 — 호출자는 이를 "봉인 미확인"으로 다룬다.
func (s *Session) SealChecked(ctx context.Context) (*SealResult, error) {
	if s == nil || s.run == nil || ctx == nil {
		return nil, ErrUnavailable
	}
	r := s.run
	r.mu.Lock()
	defer r.mu.Unlock()
	r.owner.mu.Lock()
	fenced := r.fenced
	if !fenced {
		r.sealOK = true
	}
	r.owner.mu.Unlock()
	if r.closed || r.recorder == nil || fenced {
		return nil, ErrUnavailable
	}
	// 호출자의 drain 주장만 믿지 않는다. 모든 송신 의도에 결과가 있고
	// 현재 DB head와 Host 저널이 일치해야 감사 봉인을 허용한다.
	if r.completeAudit(ctx, e2checkpoint.Open) != nil {
		return nil, ErrUnavailable
	}
	if err := r.recorder.Seal(ctx); err != nil {
		r.owner.mu.Lock()
		r.fenced = true
		r.owner.mu.Unlock()
		return nil, ErrUnavailable
	}
	if r.persistHead(ctx) != nil {
		r.owner.mu.Lock()
		r.fenced = true
		r.owner.mu.Unlock()
		return nil, ErrUnavailable
	}
	// 확인을 못 해도(읽기·기록 실패) 봉인은 이미 저장소에 게시됐다. 결과 없음으로 돌려줘 호출자가 "봉인 미확인"으로
	// 남기게 한다(봉인 실패·ACK 불명과는 오류 여부로 갈린다).
	result, err := r.phaseChecks(ctx, e2checkpoint.Sealed, r.issued, r.proofLimit)
	if err != nil {
		result = nil
	}
	r.closed = true
	r.owner.remove(r)
	return result, nil
}

// phaseChecks는 신뢰 저장소가 인증한 현재 마감 head(VerifyCurrent)와 같은 스냅샷에서 근거 체크포인트마다
// VerifyJournalV3Extension(근거 → 마감 head)과 같은 판정을 한 번 훑기(VerifyJournalV3Inclusions)로 내고 Host 볼륨에 남긴다. 인증 체인이 맞지 않으면
// (ErrJournalIntegrity) 포함 실패이고, 그 밖의 오류는 확인 불가다. 호출자는 run 잠금을 보유한다(복구 중의 새
// run은 다른 호출자가 볼 수 없다).
func (r *run) phaseChecks(ctx context.Context, phase e2checkpoint.Phase, issued []e2proxy.JournalCheckpoint, limit int) (*SealResult, error) {
	snapshot, current, err := r.verifiedSnapshot(ctx)
	if err != nil {
		return nil, err
	}
	defer clear(snapshot)
	if current.Phase != phase || current.Checkpoint.Version != e2proxy.JournalVersionV3 || current.Checkpoint.Scope != r.scope {
		return nil, ErrUnavailable
	}
	if len(issued) > limit {
		return nil, ErrUnavailable
	}
	// 근거마다 저널을 처음부터 다시 검증하지 않고 한 번 훑으며 모두 대조한다(결과·오류 의미는 근거별
	// VerifyJournalV3Extension과 같다).
	included, err := e2proxy.VerifyJournalV3Inclusions(ctx, bytes.NewReader(snapshot), r.owner.key, issued, current.Checkpoint)
	if err != nil {
		return nil, ErrUnavailable
	}
	out := &SealResult{Phase: phase, Head: current.Checkpoint, Limit: limit, Checks: make([]SealCheck, 0, len(issued))}
	for i, checkpoint := range issued {
		out.Checks = append(out.Checks, SealCheck{Sequence: checkpoint.Sequence, MAC: checkpoint.MAC, Included: included[i]})
	}
	data, err := json.Marshal(struct {
		Version string `json:"version"`
		*SealResult
	}{sealChecksVersion, out})
	if err != nil || writePrivateFile(r.directory, sealChecksFile, data) != nil {
		return nil, ErrUnavailable
	}
	return out, nil
}

func (s *Session) Abort() error {
	if s == nil || s.run == nil {
		return ErrUnavailable
	}
	r := s.run
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.closed {
		r.closed = true
		r.owner.mu.Lock()
		r.fenced = true
		r.owner.mu.Unlock()
		var closeErr error
		if r.recorder != nil {
			closeErr = r.recorder.Abort()
		}
		r.owner.remove(r)
		if closeErr != nil {
			return ErrUnavailable
		}
	}
	return nil
}
