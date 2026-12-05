package diagnosisflow

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"mime"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	SourceBrowserNavigation = "browser_navigation"
	SourceBrowserXHR        = "browser_xhr"
	SourceBrowserForm       = "browser_form"
	SourceAPIReconRuntime   = "api_recon_runtime"
	// EventExplorationObservedSkipped는 보낸 탐색 요청의 경로를 흐름 표기로 담지 못해 발견 목록에 올리지 않은 기록이다
	// (고정 사유: 형식 밖 경로, 건수는 Counts.InvalidPaths).
	EventExplorationObservedSkipped = "exploration_observed_skipped"
	// 승인·요청 상한과 다른 저장 상한이다. 공개 선택 목록이 차도 발견 근거를 따로 보존한다.
	maxDiscoveryInventory      = 256
	maxDiscoveryInventoryBytes = 64 << 10
)

var ErrExplorationBinding = errors.New("exploration_binding_invalid")
var ErrExplorationObservation = errors.New("exploration_observation_invalid")
var ErrExplorationClosed = errors.New("exploration_session_closed")

// ErrExplorationReaderClosed는 관찰을 읽으려는데 경계 세션을 읽지 못한 경우다(닫힘·철회·장애). 결속 오류(ErrExplorationBinding)로도
// 보이며, 부른 쪽이 "경계가 상한으로 먼저 닫아 못 읽음"과 순번·결속·관찰·저장 실패를 가르는 데만 쓴다(#1039 리뷰).
var ErrExplorationReaderClosed = errors.New("exploration_reader_session_unavailable")

// ErrExplorationPaused는 흐름이 일시정지 중이라 마감 단계의 관찰 싣기를 건너뛰었다는 뜻이다(ReportCapCloseObserved).
var ErrExplorationPaused = errors.New("exploration_paused")

// ExplorationBinding은 모델 입력이 아니라 호스트가 연 세션의 결속이다.
type ExplorationBinding struct {
	SessionRef     string `json:"session_ref"`
	RunRef         string `json:"run_ref"`
	JobID          string `json:"job_id"`
	TaskID         string `json:"task_id"`
	TargetRef      string `json:"target_ref"`
	TargetRevision uint64 `json:"target_revision"`
	SourceDigest   string `json:"source_digest"`
}

// ExplorationObservation에는 헤더·본문·query 값이 없다. private 경계 reader가 실제 요청에서 만든다.
// 운영 기록의 가린 path_pattern만으로 이 자료를 복원하거나 모델 보고를 승격하지 않는다.
type ExplorationObservation struct {
	Binding             ExplorationBinding `json:"binding"`
	Seq                 uint64             `json:"seq"`
	At                  time.Time          `json:"at"`
	Method              string             `json:"method"`
	Path                string             `json:"path"`
	Source              string             `json:"source"`
	Kind                string             `json:"kind"`
	Transport           string             `json:"transport"`
	Status              int                `json:"status"`
	Forwarded           bool               `json:"forwarded"`
	ResponseReceived    bool               `json:"response_received"`
	QueryKeys           []string           `json:"query_keys,omitempty"`
	BodyKeys            []string           `json:"body_keys,omitempty"`
	ContentType         string             `json:"content_type,omitempty"`
	ResponseContentType string             `json:"-"`
	ResponseSHA256      [32]byte           `json:"-"`
}

// ExplorationReader는 공개 도구가 아니며 경계 프로세스의 사적 자료 채널에 연결한다.
// Session은 현재 활성 결속을 반환하고, 닫힘·철회·장애는 오류로 돌려줘야 한다.
type ExplorationReader interface {
	Session(context.Context) (ExplorationBinding, error)
	ReadObservation(context.Context, ExplorationBinding, uint64) (ExplorationObservation, error)
}

// DiscoveryEvidence는 전체 발견의 작은 영속 목록이다. 공개 Snapshot과 구분하며 값은 보존하지 않는다.
type DiscoveryEvidence struct {
	InScope          bool      `json:"in_scope"`
	Method           string    `json:"method"`
	Path             string    `json:"path"`
	Kind             string    `json:"kind"`
	Source           string    `json:"source"`
	Confidence       string    `json:"confidence"`
	SessionRef       string    `json:"session_ref,omitempty"`
	Seq              uint64    `json:"seq,omitempty"`
	FirstSeq         uint64    `json:"first_seq,omitempty"`
	FirstAt          time.Time `json:"first_at,omitzero"`
	ObservationCount uint64    `json:"observation_count,omitempty"`
	At               time.Time `json:"at,omitempty"`
	Transport        string    `json:"transport,omitempty"`
	Status           int       `json:"status,omitempty"`
	QueryKeys        []string  `json:"query_keys,omitempty"`
	BodyKeys         []string  `json:"body_keys,omitempty"`
	ContentType      string    `json:"content_type,omitempty"`
}
type explorationState struct {
	Binding      ExplorationBinding `json:"binding"`
	ClosedReason string             `json:"closed_reason,omitempty"`
	LastSequence uint64             `json:"last_sequence,omitempty"`
	LastDigest   string             `json:"last_digest,omitempty"`
}

func (c *Controller) matchingExploration(b ExplorationBinding) bool {
	return b.SessionRef != "" && len(b.SessionRef) <= 256 && b.RunRef != "" && b.RunRef == c.binding.RunRef && b.JobID == c.binding.JobID && b.TaskID == c.binding.TaskID && b.SourceDigest != "" && b.SourceDigest == c.binding.SourceDigest && c.binding.TargetRef != "" && b.TargetRef == c.binding.TargetRef && b.TargetRevision > 0 && b.TargetRevision == c.binding.TargetRevision
}

// CheckExplorationTarget은 세션 factory 전의 보호 결속 확인이다. URL을 정규화해 승인 대상을 넓히지 않는다.
func (c *Controller) CheckExplorationTarget(ctx context.Context, b ExplorationBinding, targetURL string) error {
	if c == nil || ctx == nil || ctx.Err() != nil {
		return ErrExplorationBinding
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.record.Snapshot
	if c.poisoned || c.claimed || c.record.Exploration != nil || !c.matchingExploration(b) || c.binding.Current() != nil || s.Stage != "crawling" || s.Paused || s.InitialCompleted || targetURL != c.binding.TargetURL {
		return ErrExplorationBinding
	}
	return nil
}

// BindExploration은 호출자가 주장한 세션 대신 고정한 host reader에서 결속을 읽는다.
func (c *Controller) BindExploration(ctx context.Context, reader ExplorationReader) (ExplorationBinding, error) {
	if c == nil || reader == nil || ctx == nil || ctx.Err() != nil {
		return ExplorationBinding{}, ErrExplorationBinding
	}
	b, err := reader.Session(ctx)
	if err != nil {
		return b, ErrUnavailable
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.poisoned || c.claimed || !c.matchingExploration(b) || c.binding.Current() != nil || c.record.Snapshot.Stage != "crawling" {
		return b, ErrExplorationBinding
	}
	if c.record.Exploration != nil {
		return b, ErrConflict
	}
	c.explorationReader = reader
	c.record.Exploration = &explorationState{Binding: b}
	c.record.Snapshot.ExplorationStatus = "RUNNING"
	c.record.Snapshot.ExplorationReason = ""
	if err = c.saveLocked(ctx, false, "exploration_bound", "", "", 0); err != nil {
		return b, err
	}
	return b, nil
}

// RecordExplorationUnavailable은 호스트가 실행 전 확인한 미가용을 남긴다. E② 정적 fallback의 권한은 만들지 않는다.
func (c *Controller) RecordExplorationUnavailable(ctx context.Context, reason string) error {
	if c == nil || ctx == nil || ctx.Err() != nil || reason != "boundary_unavailable" && reason != "model_unavailable" && reason != "runtime_unavailable" && reason != "browser_unavailable" {
		return ErrDenied
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s := &c.record.Snapshot
	if c.poisoned || c.record.Exploration != nil || c.claimed || c.binding.Current() != nil || s.Stage != "crawling" || s.InitialCompleted {
		return ErrExplorationBinding
	}
	if s.ExplorationStatus == "NOT_RUN" {
		if s.ExplorationReason == reason {
			return nil
		}
		return ErrConflict
	}
	s.ExplorationStatus = "NOT_RUN"
	s.ExplorationReason = reason
	s.ExplorationPartial = true
	return c.saveLocked(ctx, false, "exploration_not_run", "", "", 0)
}

func (c *Controller) explorationReaderFor(ctx context.Context, b ExplorationBinding) (ExplorationReader, error) {
	if c == nil || ctx == nil || ctx.Err() != nil {
		return nil, ErrExplorationBinding
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	state := c.record.Exploration
	if c.poisoned || state == nil || b != state.Binding || !c.matchingExploration(b) || c.binding.Current() != nil || c.explorationReader == nil {
		return nil, ErrExplorationBinding
	}
	if state.ClosedReason != "" || c.record.Snapshot.Stage != "crawling" {
		return nil, ErrExplorationClosed
	}
	return c.explorationReader, nil
}
func (c *Controller) readExploration(ctx context.Context, b ExplorationBinding, seq uint64) (ExplorationObservation, error) {
	return c.readExplorationAt(ctx, b, seq, true)
}

// readExplorationAt은 결속된 host reader로 관찰 하나를 읽고 검증한다. requireOpen이면 경계 세션이 열려 있어야 한다. 상한 마감
// 관찰(ReportCapCloseObserved)만 닫힌 세션을 읽는다: 결속·순번·전달·출처 검사는 그대로다.
func (c *Controller) readExplorationAt(ctx context.Context, b ExplorationBinding, seq uint64, requireOpen bool) (ExplorationObservation, error) {
	reader, err := c.explorationReaderFor(ctx, b)
	if err != nil {
		return ExplorationObservation{}, err
	}
	if requireOpen {
		active, err := reader.Session(ctx)
		if err != nil {
			return ExplorationObservation{}, errors.Join(ErrExplorationBinding, ErrExplorationReaderClosed)
		}
		if active != b {
			return ExplorationObservation{}, ErrExplorationBinding
		}
	}
	if seq == 0 {
		return ExplorationObservation{}, ErrExplorationObservation
	}
	o, err := reader.ReadObservation(ctx, b, seq)
	if err != nil {
		return o, ErrUnavailable
	}
	if o.Binding != b || o.Seq != seq || !o.Forwarded || o.At.IsZero() || o.At.After(time.Now().Add(time.Second)) {
		return o, ErrExplorationObservation
	}
	if o.Source != SourceBrowserNavigation && o.Source != SourceBrowserXHR && o.Source != SourceBrowserForm && o.Source != SourceAPIReconRuntime {
		return o, ErrExplorationObservation
	}
	if o.Kind != "page" && o.Kind != "api" && o.Kind != "form" && o.Kind != "script" {
		return o, ErrExplorationObservation
	}
	if o.Transport != "http" && o.Transport != "sse" && o.Transport != "websocket" {
		return o, ErrExplorationObservation
	}
	if normalizedMethod(o.Method) != o.Method || o.Method == "UNKNOWN" || o.ResponseReceived && boundedStatus(o.Status) == 0 || !o.ResponseReceived && o.Status != 0 {
		return o, ErrExplorationObservation
	}
	if _, ok := discoveryKeys(o.QueryKeys); !ok {
		return o, ErrExplorationObservation
	}
	if _, ok := discoveryKeys(o.BodyKeys); !ok {
		return o, ErrExplorationObservation
	}
	if _, ok := discoveryMediaType(o.ContentType); !ok {
		return o, ErrExplorationObservation
	}
	return o, nil
}
func observationDigest(o ExplorationObservation) string {
	b, _ := json.Marshal([]any{o, o.ResponseContentType, hex.EncodeToString(o.ResponseSHA256[:])})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// ReportObserved는 고정된 host reader만 읽는다. 모델 JSON에 seq를 붙여도 이 경로로 승격되지 않는다.
func (c *Controller) ReportObserved(ctx context.Context, b ExplorationBinding, seq uint64) (int, error) {
	o, err := c.readExploration(ctx, b, seq)
	if err != nil {
		return 0, err
	}
	return c.reportObservedRecord(ctx, b, seq, o)
}

// ReportCapCloseObserved는 경계가 상한으로 닫히기 전에 끝난 승인 대상 관찰을 발견 목록에 싣는다(#1049 후속, 사용자 결정
// 2026-12-01). 상한 마감 순간 도구 결과를 싣던 관찰 싣기는 닫힌 세션을 읽지 못해(ErrExplorationReaderClosed) 마지막
// 관찰이 빠졌다. 경계 세션은 닫혀 있으므로 열린 세션 확인만 하지 않고, 같은 결속의 관찰을 같은 검증으로 읽어 같은 길로
// 싣는다(같은 경로면 기존 발견에 합침, 이미 실은 순번은 건너뜀). 순번은 서버가 경계의 상한 마감 행(마감 전에 끝난 승인
// 대상 전달 행)에서만 준다. 실제로 보낸 요청이라 흐름 탐색 요청 수에도 평소처럼 더해 경계 수와 맞춘다(사용자 결정 2026-12-01).
// 예산·요청 상한은 흐름 수가 아니라 경계 몫(탐색 파이프라인 Charge)으로 계산하므로 바뀌지 않는다.
func (c *Controller) ReportCapCloseObserved(ctx context.Context, b ExplorationBinding, seq uint64) (int, error) {
	o, err := c.readExplorationAt(ctx, b, seq, false)
	if err != nil {
		return 0, err
	}
	// 마감의 일부라 일시정지가 풀리기를 기다리지 않는다(#1063 재상 봇 P2): 기다리면 마감 시간 몫을 다 써 탐색 실패로 끝난다.
	// 멈춰 있으면 싣지 않고(이 PR 전과 같음) 부른 쪽이 남은 순번을 건너뛰고 마감을 이어 간다.
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.record.Snapshot.Paused {
		return 0, ErrExplorationPaused
	}
	return c.recordObservedLocked(ctx, b, seq, o)
}
func (c *Controller) reportObservedRecord(ctx context.Context, b ExplorationBinding, seq uint64, o ExplorationObservation) (int, error) {
	// 진행 중 응답은 버리지 않고 재개를 기다린다. 일시정지는 결속 실패가 아니다.
	for {
		if err := c.Wait(ctx); err != nil {
			return 0, err
		}
		c.mu.Lock()
		if !c.record.Snapshot.Paused {
			break
		}
		c.mu.Unlock()
	}
	defer c.mu.Unlock()
	return c.recordObservedLocked(ctx, b, seq, o)
}

// recordObservedLocked는 검증한 관찰 하나를 발견 목록에 싣는다. c.mu를 잡고 부른다.
func (c *Controller) recordObservedLocked(ctx context.Context, b ExplorationBinding, seq uint64, o ExplorationObservation) (int, error) {
	if c.poisoned || c.record.Exploration == nil || c.record.Exploration.Binding != b || c.record.Exploration.ClosedReason != "" || c.record.Snapshot.Stage != "crawling" || c.record.Snapshot.Paused || c.binding.Current() != nil {
		return 0, ErrExplorationBinding
	}
	state := c.record.Exploration
	digest := observationDigest(o)
	if seq <= state.LastSequence {
		if seq == state.LastSequence && digest == state.LastDigest {
			return 0, nil
		}
		return 0, ErrConflict
	}
	if !has(c.binding.Methods, o.Method) {
		return 0, ErrExplorationObservation
	}
	path, ok := c.resolve(o.Path, "/")
	if !ok || path != o.Path || strings.ContainsAny(o.Path, "?#") {
		if !c.unrepresentableObservedPath(o.Path) || !c.allowedPath(o.Method, o.Path) {
			return 0, ErrExplorationObservation
		}
		// 경계는 보낸 요청의 경로를 경계 표기로 남긴다. 흐름 표기(canonicalPath)로 담지 못하는 경로(Go가 다시 인코딩하는
		// `*`·괄호·작은따옴표 등, 흐름 경로 길이 상한을 넘는 경로. 셸 글롭이 안 풀린 모델 명령이 흔한 출처)는 그 한 건만
		// 발견 목록에 올리지 않는다. 흐름 범위·메서드 검사는 그대로 해서, 어긋나면 지금처럼 관찰 오류다. 요청은
		// 이미 나갔고 경계 기록에 남아 있으므로 탐색 세션·회차는 계속한다. 흐름 경로 규칙은 넓히지 않는다(승인 경로와 보낸
		// 경로가 어긋날 틈이 생김). 사용자 결정 2026-11-26 (가), NodeGoat 회차 1에서 이 관찰 하나로 회차가 실패했다.
		// 크롤도 같은 경로를 형식 밖 경로(invalid_paths)로 센다.
		state.LastSequence, state.LastDigest = seq, digest
		c.record.Snapshot.Counts.ExplorationRequests++
		c.record.Snapshot.Counts.InvalidPaths++
		return 0, c.saveRefLocked(ctx, false, EventExplorationObservedSkipped, o.Method, "", o.Status, eventRef{session: b.SessionRef, seq: seq})
	}
	if !c.allowedPath(o.Method, path) {
		return 0, ErrExplorationObservation
	}
	state.LastSequence, state.LastDigest = seq, digest
	fact := DiscoveryEvidence{Method: o.Method, Path: path, Kind: o.Kind, Source: o.Source, Confidence: "observed", InScope: true, SessionRef: b.SessionRef, Seq: seq, FirstSeq: seq, FirstAt: o.At, ObservationCount: 1, At: o.At, Transport: o.Transport, Status: o.Status, QueryKeys: mergeDiscoveryKeys(nil, o.QueryKeys), BodyKeys: mergeDiscoveryKeys(nil, o.BodyKeys), ContentType: o.ContentType}
	c.inventoryLocked(fact)
	e := c.addLocked(o.Method, path, o.Kind, o.Source, "/")
	accepted := 0
	if e != nil {
		if e.DiscoveryConfidence != "observed" {
			e.QueryKeys = nil
			e.BodyKeys = nil
			e.ContentType = ""
		}
		e.Source = o.Source
		e.DiscoveryConfidence = "observed"
		e.ExplorationSessionRef = b.SessionRef
		e.ExplorationSeq = seq
		e.Transport = o.Transport
		e.QueryKeys = mergeDiscoveryKeys(e.QueryKeys, o.QueryKeys)
		e.BodyKeys = mergeDiscoveryKeys(e.BodyKeys, o.BodyKeys)
		if e.ContentType == "" {
			e.ContentType = o.ContentType
		}
		e.Visited = e.Visited || o.ResponseReceived
		e.Status = boundedStatus(o.Status)
		e.InScope, e.Change = c.endpointScope(o.Method, path, e.Kind, o.Source)
		accepted = 1
	}
	c.record.Snapshot.Counts.ExplorationRequests++
	return accepted, c.saveRefLocked(ctx, false, "exploration_observed", o.Method, path, o.Status, eventRef{session: b.SessionRef, seq: seq})
}

// unrepresentableObservedPath는 경계가 보낸 경로가 흐름 표기(canonicalPath)로 담기지 않는 까닭이 표기 차이(Go 표준 경로
// 인코딩이 다시 인코딩하는 문자, RawPath)나 흐름 경로 길이 상한(maxPathBytes)뿐인지 본다. 경계는 퍼센트 인코딩·빈 조각·
// 점 조각·제어 문자가 든 경로를 보내기 전에 막으므로, 관찰에 그런 경로가 있으면 경계와 흐름의 판정이 어긋난 것이라 지금처럼
// 관찰 오류다. 이 origin의 경로가 경계 표기 그대로 되돌아와야 해서 질의·조각·공백·역슬래시처럼 Go가 다시 인코딩하거나
// 경로 밖으로 떼는 것도 여기서 걸린다.
func (c *Controller) unrepresentableObservedPath(raw string) bool {
	if !strings.HasPrefix(raw, "/") || strings.Contains(raw, "//") || strings.Contains(raw, "%") || !utf8.ValidString(raw) {
		return false
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return false
		}
	}
	for _, segment := range strings.Split(raw, "/") {
		if segment == "." || segment == ".." {
			return false
		}
	}
	u, err := url.Parse(c.origin + raw)
	if err != nil || u.EscapedPath() != raw {
		return false
	}
	return u.RawPath == raw || len(raw) > maxPathBytes
}
func (c *Controller) inventoryLocked(fact DiscoveryEvidence) {
	fact.QueryKeys = mergeDiscoveryKeys(nil, fact.QueryKeys)
	fact.BodyKeys = mergeDiscoveryKeys(nil, fact.BodyKeys)
	old := c.record.DiscoveryInventory
	for i, entry := range old {
		if entry.Confidence == fact.Confidence && entry.Method == fact.Method && entry.Path == fact.Path && entry.Source == fact.Source && entry.Kind == fact.Kind && entry.Transport == fact.Transport && (fact.Confidence == "inferred" || fact.Confidence == "observed" && entry.SessionRef == fact.SessionRef && entry.ContentType == fact.ContentType) {
			if fact.Confidence == "observed" {
				fact.FirstSeq = entry.FirstSeq
				fact.FirstAt = entry.FirstAt
				if fact.FirstAt.IsZero() {
					fact.FirstAt = entry.At
				}
				if fact.FirstSeq == 0 {
					fact.FirstSeq = entry.Seq
				}
				fact.ObservationCount += entry.ObservationCount
				if entry.ObservationCount == 0 {
					fact.ObservationCount++
				}
			}
			fact.QueryKeys = mergeDiscoveryKeys(entry.QueryKeys, fact.QueryKeys)
			fact.BodyKeys = mergeDiscoveryKeys(entry.BodyKeys, fact.BodyKeys)
			if fact.ContentType == "" {
				fact.ContentType = entry.ContentType
			}
			old = append([]DiscoveryEvidence(nil), old...)
			old[i] = fact
			raw, _ := json.Marshal(old)
			if len(raw) > maxDiscoveryInventoryBytes {
				c.record.Snapshot.ExplorationPartial = true
				c.record.Snapshot.Counts.InventoryOmitted++
				return
			}
			c.record.DiscoveryInventory = old
			return
		}
	}
	next := append(append([]DiscoveryEvidence(nil), old...), fact)
	raw, _ := json.Marshal(next)
	if len(next) > maxDiscoveryInventory || len(raw) > maxDiscoveryInventoryBytes {
		c.record.Snapshot.ExplorationPartial = true
		c.record.Snapshot.Counts.InventoryOmitted++
		return
	}
	c.record.DiscoveryInventory = next
	c.record.Snapshot.Counts.InventoryStored = len(next)
}

// DiscoveryInventory는 공개 Snapshot과 구분한 보호 자료다. 반환 배열은 저장 상태에서 분리한다.
func (c *Controller) DiscoveryInventory() []DiscoveryEvidence {
	c.mu.Lock()
	defer c.mu.Unlock()
	return clone(c.record).DiscoveryInventory
}
func explorationCloseReason(reason string) bool {
	return reason == "completed" || reason == "cap_exhausted" || reason == "boundary_unavailable" || reason == "cancelled" || reason == "target_ended" || reason == "time_budget" || reason == "page_limit" || reason == "model_error" || reason == "model_timeout" || reason == "runtime_unavailable"
}

// FinishExploration은 부분 발견을 보존하고 E② 진단 결과를 만들지 않은 채 선택 단계로 간다.
func (c *Controller) FinishExploration(ctx context.Context, b ExplorationBinding, reason string) error {
	if c == nil || ctx == nil || !explorationCloseReason(reason) {
		return ErrDenied
	}
	if ctx.Err() != nil && reason != "cancelled" && reason != "target_ended" {
		return ErrExplorationBinding
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.poisoned || c.record.Exploration == nil || c.record.Exploration.Binding != b || !c.matchingExploration(b) || c.record.Exploration.ClosedReason != "" || c.record.Snapshot.Stage != "crawling" {
		return ErrExplorationBinding
	}
	if c.binding.Current() != nil && reason != "cancelled" && reason != "target_ended" {
		return ErrExplorationBinding
	}
	c.record.Exploration.ClosedReason = reason
	s := &c.record.Snapshot
	s.ExplorationReason = reason
	s.ExplorationPartial = s.ExplorationPartial || reason != "completed" || c.unvisitedExplorationLocked()
	s.ExplorationStatus = "COMPLETED"
	if s.ExplorationPartial {
		s.ExplorationStatus = "PARTIAL"
	}
	s.InitialCompleted = true
	s.CurrentPath = ""
	if reason == "cancelled" || reason == "target_ended" {
		s.Paused = false
		s.ExplorationStatus = "STOPPED"
		s.Stage = "stopped"
	} else if c.binding.Mode == Manual {
		s.Stage = "awaiting_selection"
	} else {
		s.Stage = "diagnosing"
		for i := range s.Endpoints {
			e := &s.Endpoints[i]
			e.Selected = c.autoSelectableLocked(e)
		}
		c.recordModelOmittedLocked()
	}
	return c.saveLocked(ctx, false, "exploration_finished", "", "", 0)
}

type ExplorationFetchResult struct {
	Seq      uint64
	Body     []byte
	Complete bool
	Reason   string
}
type ExplorationFetch func(context.Context, string) (ExplorationFetchResult, error)

func (c *Controller) unvisitedExplorationLocked() bool {
	for _, e := range c.record.Snapshot.Endpoints {
		if e.InScope && e.Change == "attested_read" && !e.Visited {
			return true
		}
	}
	return false
}

// 실패를 성공 마감으로 덮지 못하게 같은 회차의 부분 상태를 먼저 저장한다. 철회 뒤에도 새 권한은 만들지 않는다.
func (c *Controller) explorationPartial(ctx context.Context, b ExplorationBinding) error {
	if c == nil || ctx == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.record.Exploration == nil || c.record.Exploration.Binding != b || c.record.Exploration.ClosedReason != "" {
		return nil
	}
	if c.poisoned {
		c.record.Snapshot.ExplorationPartial = true
		return ErrProjection
	}
	if c.record.Snapshot.Stage != "crawling" {
		return nil
	}
	c.record.Snapshot.ExplorationPartial = true
	c.record.Snapshot.CurrentPath = ""
	return c.saveLocked(ctx, false, "exploration_partial", "", "", 0)
}

func explorationFetchCloseReason(reason string) bool {
	return reason != "completed" && explorationCloseReason(reason)
}

// CrawlExploration은 기존 Crawl과 별도 입구이며 E② receipt·감사·attempt를 탐색 증거로 받지 않는다.
func (c *Controller) CrawlExploration(ctx context.Context, b ExplorationBinding, fetch ExplorationFetch) (handled bool, failure error) {
	defer func() {
		if failure != nil {
			failure = errors.Join(failure, c.explorationPartial(ctx, b))
		}
	}()
	if fetch == nil {
		return true, ErrUnavailable
	}
	if _, err := c.explorationReaderFor(ctx, b); err != nil {
		return true, err
	}
	c.mu.Lock()
	if c.claimed {
		c.mu.Unlock()
		return false, nil
	}
	c.claimed = true
	c.mu.Unlock()
	attempted := map[string]bool{}
	for page := 0; page < c.binding.Limits.MaxPages; page++ {
		if err := c.Wait(ctx); err != nil {
			return true, err
		}
		c.mu.Lock()
		if c.record.Snapshot.Paused {
			c.mu.Unlock()
			page--
			continue
		}
		path, id, rank, source, kind := "", "", 0, "", ""
		for _, e := range c.record.Snapshot.Endpoints {
			if e.Method == "GET" && e.InScope && e.Change == "attested_read" && !e.Visited && !attempted[e.ID] {
				r := crawlRank(e)
				if id == "" || r < rank {
					path, id, rank, source, kind = e.Path, e.ID, r, e.Source, e.Kind
				}
			}
		}
		if path == "" {
			c.mu.Unlock()
			return true, nil
		}
		attempted[id] = true
		c.record.Snapshot.CurrentPath = path
		c.mu.Unlock()
		result, err := fetch(ctx, c.origin+path)
		if result.Reason != "" {
			clear(result.Body)
			if !explorationFetchCloseReason(result.Reason) {
				return true, ErrExplorationObservation
			}
			return true, c.FinishExploration(ctx, b, result.Reason)
		}
		if err != nil {
			clear(result.Body)
			if ctx.Err() != nil {
				return true, ctx.Err()
			}
			c.mu.Lock()
			if e := c.endpointLocked("GET", path); e != nil {
				e.ObservationError = "request_failed"
			}
			c.record.Snapshot.ExplorationPartial = true
			err = c.saveLocked(ctx, false, "exploration_request_failed", "GET", path, 0)
			c.mu.Unlock()
			if err != nil {
				return true, err
			}
			continue
		}
		o, err := c.readExploration(ctx, b, result.Seq)
		if err != nil {
			clear(result.Body)
			return true, err
		}
		if o.Method != "GET" || o.Path != path {
			clear(result.Body)
			return true, ErrExplorationObservation
		}
		// 이 순번은 서버 자신이 가져온 요청이다(경계가 그 응답에 붙인 순번, 대상이 보낸 같은 이름은 경계가 지움). 서버 fetch는
		// 경계의 직접 입구로 나가서 경계 관찰의 출처가 API Recon 실행(추정)으로 붙지만, 실제로는 발견한 끝점을 서버가 방문한
		// 것이므로 그 끝점의 발견 출처·종류를 유지한다. 그래야 실제로 받은 페이지의 읽기 근거가 내려가지 않는다(#503 리뷰).
		o.Source, o.Kind = source, kind
		pageError := ""
		if !result.Complete || len(result.Body) > c.binding.Limits.MaxResponseBytes {
			pageError = "body_incomplete"
		} else if !o.ResponseReceived || o.Status >= 400 {
			pageError = "http_error"
		} else if o.ResponseSHA256 == ([32]byte{}) || sha256.Sum256(result.Body) != o.ResponseSHA256 {
			clear(result.Body)
			return true, ErrExplorationObservation
		}
		if _, err = c.reportObservedRecord(ctx, b, result.Seq, o); err != nil {
			clear(result.Body)
			return true, err
		}
		c.mu.Lock()
		if c.poisoned || c.record.Exploration == nil || c.record.Exploration.Binding != b || c.record.Exploration.ClosedReason != "" || c.record.Snapshot.Stage != "crawling" || c.binding.Current() != nil {
			c.mu.Unlock()
			clear(result.Body)
			return true, ErrExplorationBinding
		}
		if pageError == "" {
			ct, _, _ := mime.ParseMediaType(o.ResponseContentType)
			c.discoverBodyLocked(result.Body, ct, path)
		} else {
			c.record.Snapshot.ExplorationPartial = true
			if e := c.endpointLocked("GET", path); e != nil {
				e.ObservationError = pageError
			}
		}
		clear(result.Body)
		err = c.saveLocked(ctx, false, "exploration_page", "GET", path, o.Status)
		c.mu.Unlock()
		if err != nil {
			return true, err
		}
	}
	c.mu.Lock()
	c.record.Snapshot.CurrentPath = ""
	if c.unvisitedExplorationLocked() {
		c.record.Snapshot.ExplorationPartial = true
	}
	err := c.saveLocked(ctx, false, "exploration_static_finished", "", "", 0)
	c.mu.Unlock()
	return true, err
}
