// Package e3fake는 e3contract 계약의 가짜 구현이다. 세 갈래가 상대 쪽 없이 개발하고, 계약 시험이 실패 상태를 하나씩
// 만들어 CONFIRMED로 이어지지 않음을 고정하는 데 쓴다. 제품 코드에서 쓰지 않는다.
package e3fake

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/oracle"
)

// Key는 가짜 대상 응답을 고르는 열쇠다. 신원 요청의 Type은 빈 값이다.
type Key struct {
	Purpose e3contract.Purpose
	Role    e3contract.Role
	Type    string
}

// AccountKey는 ByAccount 열쇠다(세션 없음 요청은 Account가 빈 값이다).
type AccountKey struct {
	Key     Key
	Account string
}

// Behavior는 요청 하나에 대한 가짜 E²·대상 동작이다. 영값은 정상 응답(200, 정상, 표식 검사 완료)이다.
type Behavior struct {
	// Err는 Transport가 돌려줄 오류다(결과 불명이나 권한 철회).
	Err error
	// NotSent는 보내지 않은 사유다.
	NotSent e3contract.NotSentReason
	// Incomplete는 보냈지만 응답을 다 받지 못한 경우다.
	Incomplete bool
	// TimedOut은 보낸 뒤 확정 요청 시간 상한이 지나 끊긴 경우다(Incomplete와 같이 결과 불명).
	TimedOut bool
	Status   int
	Normal   oracle.CheckState
	// MarkerStatus·Presence는 조회 응답의 표식 검사 결과다. 영값이면 complete·present다.
	MarkerStatus e3contract.MarkerStatus
	Presence     e3contract.MarkerPresence
	// MarkerInRequest는 보낸 조회 요청에 표식이 들어갔다고 E²가 본 경우다(반사 배제 실패).
	MarkerInRequest bool
	// NoObjectID는 생성 응답에서 객체 ID를 꺼내지 못한 경우다.
	NoObjectID bool
	// SubjectID는 신원 응답의 사용자 식별자다. 빈 값이면 식별자를 못 찾은 경우다.
	SubjectID string
	// Data는 기능 조회 응답의 데이터 위치 값이다(같은 값이면 같은 digest). 빈 값이면 위치에 값이 없는 경우다. 객체 조회(R1)에서는
	// 소유자 전용 칸 값 전체다.
	Data string
	// OwnerID는 객체 조회 응답의 소유자 칸 값이다(신원 SubjectID와 같은 값이면 같은 digest). 빈 값이면 소유자 칸을 못 찾은 경우다.
	OwnerID string
	// Reflected는 객체 조회의 소유자 전용 값에 요청 객체 ID가 들어 있었다고 E²가 본 경우다.
	Reflected bool
}

// Call은 Transport가 받은 요청 기록이다(표식 값은 남기지 않는다).
type Call struct {
	Key     Key
	Account string
	// ObjectID는 생성·조회 요청이 실은 요청 본문 칸 ID다(id_field). Path는 조회면 경로 틀의 {id}에 ID를 넣은 경로다.
	ObjectID string
	Path     string
	// Timeout은 요청이 가져온 확정 요청 시간 상한이다.
	Timeout time.Duration
	// FunctionRef는 기능 조회가 가리킨 선택 기능 참조다(기능 조회만).
	FunctionRef string
}

// Transport는 e3contract.Transport와 e3contract.Journal의 가짜 구현이다. 받은 요청마다 관찰을 만들고, 같은 값을
// 저널에 봉인한다. E²처럼 승인 미리보기·로그·영수증·평가 내보내기에 기록을 쓰되 등록한 표식은 가린다.
type Transport struct {
	mu        sync.Mutex
	Behaviors map[Key]Behavior
	// Later는 같은 열쇠의 두 번째 요청부터 쓰는 동작이다(교차 거부 뒤 B 신원 재확인처럼 같은 요청이 다시 올 때). 없으면
	// Behaviors 그대로다.
	Later map[Key]Behavior
	// ByAccount는 열쇠와 계정 라벨이 같은 요청의 동작이다. 있으면 Behaviors·Later보다 먼저 쓴다(같은 역할을 다른 계정이 맡는
	// 시험 — 읽기 기반 비교의 역할 바꾸기처럼 실제 E²는 역할이 아니라 계정 세션으로 응답이 갈린다).
	ByAccount map[AccountKey]Behavior
	// LaterByAccount는 같은 열쇠·계정의 두 번째 요청부터 쓰는 동작이다. 있으면 ByAccount보다 먼저 쓴다(역할 바꾸기가 한 번만
	// 일어나는지 볼 때 — 바꾸기를 되풀이하는 결함이 무한히 돌지 않고 다른 요청 순서로 드러나게 한다).
	LaterByAccount map[AccountKey]Behavior
	// RegisterErr는 RegisterMarker가 돌려줄 오류다(ErrNotImplemented 등).
	RegisterErr error
	// Tamper는 돌려줄 관찰을 바꾼다. 저널에는 바꾸기 전 값이 봉인된다(저널 대조 실패를 만든다).
	Tamper func(Call, *e3contract.Observation)
	// TamperBoth는 돌려줄 관찰과 저널 모두를 바꾼다(결속 불일치를 만든다).
	TamperBoth func(Call, *e3contract.Observation)
	// DropJournal이 참이면 그 요청의 저널 이벤트를 남기지 않는다.
	DropJournal func(Call) bool
	// SealedErr가 있으면 Sealed가 그 오류를 돌려준다(검증 실패 등, v3 계약 §5).
	SealedErr error
	// Clock은 관찰 시각이다. 없으면 고정 시각에서 1초씩 늘린다.
	Clock func() time.Time

	registered map[string][][]byte
	objectIDs  map[string]string
	journal    map[string]e3contract.Observation
	calls      []Call
	seq        uint64
	base       time.Time
	sinks      map[string]*bytes.Buffer
	seen       map[Key]int
	seenBy     map[AccountKey]int
}

// New는 빈 가짜 E²다.
func New() *Transport {
	return &Transport{Behaviors: map[Key]Behavior{}, registered: map[string][][]byte{}, objectIDs: map[string]string{},
		journal: map[string]e3contract.Observation{}, base: time.Date(2026, 11, 18, 3, 0, 0, 0, time.UTC),
		sinks: map[string]*bytes.Buffer{"journal": {}, "receipts": {}, "approval_preview": {}, "log": {}, "export": {}}}
}

// Calls는 받은 요청 기록의 사본이다.
func (t *Transport) Calls() []Call {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]Call(nil), t.calls...)
}

// Sinks는 가짜 E²가 쓴 기록 바이트다(저널·영수증·승인 미리보기·로그·평가 내보내기).
func (t *Transport) Sinks() map[string][]byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := map[string][]byte{}
	for name, b := range t.sinks {
		out[name] = bytes.Clone(b.Bytes())
	}
	return out
}

func (t *Transport) RegisterMarker(_ context.Context, b e3contract.RunBinding, m e3contract.Marker) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.RegisterErr != nil {
		return t.RegisterErr
	}
	if !m.Valid() {
		return e3contract.ErrMarkerInvalid
	}
	t.registered[b.RunRef] = append(t.registered[b.RunRef], e3contract.MarkerForms(m)...)
	return nil
}

func (t *Transport) Identity(_ context.Context, req e3contract.IdentityRequest) (e3contract.Observation, error) {
	return t.do(Call{Key: Key{e3contract.PurposeIdentity, req.Role, ""}, Account: req.AccountLabel, Timeout: req.Timeout}, req.Binding,
		e3contract.CallRef{}, "", nil)
}

func (t *Transport) Create(_ context.Context, req e3contract.CreateRequest) (e3contract.Observation, error) {
	// 본문은 확정 단계가 본문 틀에 표식(과 ID)을 넣어 만든 것이다. 실제 E²처럼 그대로 보낸다(본문 검사는 do에서 표식 등록 뒤).
	return t.do(Call{Key: Key{e3contract.PurposeCreate, e3contract.RoleOwner, req.ResourceType}, Account: req.AccountLabel,
		ObjectID: req.ObjectID, Path: req.Spec.Path, Timeout: req.Timeout}, req.Binding, e3contract.CallRef{}, "", req.Body.Reveal())
}

func (t *Transport) Read(_ context.Context, req e3contract.ReadRequest) (e3contract.Observation, error) {
	// 경로 틀의 {id}(또는 쿼리 ID 키)에 ID를 넣는다(id_field면 요청의 ID, 아니면 생성 관찰의 참조로 가짜 ID).
	id := req.ObjectID
	if id == "" {
		id = "obj-" + req.Create.CallRef
	}
	path := strings.Replace(req.Spec.PathTemplate, e3contract.IDPlaceholder, url.PathEscape(id), 1)
	// 쿼리 ID 조회는 고정 경로에 키 하나만 붙인다(실제 E²와 같은 모양).
	if req.Spec.IDQuery != "" {
		path = req.Spec.PathTemplate + "?" + req.Spec.IDQuery + "=" + url.QueryEscape(id)
	}
	return t.do(Call{Key: Key{e3contract.PurposeRead, req.Role, req.ResourceType}, Account: req.AccountLabel, ObjectID: req.ObjectID,
		Path: path, Timeout: req.Timeout}, req.Binding, req.Create, req.MarkerField, req.Marker.Reveal())
}

// FunctionRead는 수직 비교의 기능 조회다. 세션 없음 문맥은 계정 라벨이 비어 있다.
func (t *Transport) FunctionRead(_ context.Context, req e3contract.FunctionReadRequest) (e3contract.Observation, error) {
	return t.do(Call{Key: Key{e3contract.PurposeFunctionRead, req.Role, ""}, Account: req.AccountLabel, Path: req.Spec.Path,
		Timeout: req.Timeout, FunctionRef: req.Spec.Ref}, req.Binding, e3contract.CallRef{}, "", nil)
}

// ObjectRead는 읽기 기반 수평 비교(R1)의 객체 조회다. 세션 없음 문맥은 계정 라벨이 비어 있다.
func (t *Transport) ObjectRead(_ context.Context, req e3contract.ObjectReadRequest) (e3contract.Observation, error) {
	return t.do(Call{Key: Key{e3contract.PurposeObjectRead, req.Role, req.Spec.ResourceType}, Account: req.AccountLabel, ObjectID: req.Spec.ObjectID,
		Path: req.Spec.Path, Timeout: req.Timeout, FunctionRef: req.Spec.Ref}, req.Binding, e3contract.CallRef{}, "", nil)
}

// do는 요청 하나를 처리한다. markerBytes는 생성이면 보낼 본문, 조회면 검사할 표식이다.
func (t *Transport) do(c Call, b e3contract.RunBinding, create e3contract.CallRef, field string,
	markerBytes []byte) (e3contract.Observation, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.calls = append(t.calls, c)
	if c.Key.Purpose != e3contract.PurposeIdentity && len(t.registered[b.RunRef]) == 0 {
		return e3contract.Observation{}, e3contract.ErrMarkerNotRegistered
	}
	if c.Key.Purpose == e3contract.PurposeCreate && len(markerBytes) == 0 {
		return e3contract.Observation{}, errors.New("e3fake: 생성 본문 없음")
	}
	be := t.Behaviors[c.Key]
	if t.seen == nil {
		t.seen = map[Key]int{}
	}
	t.seen[c.Key]++
	if later, ok := t.Later[c.Key]; ok && t.seen[c.Key] > 1 {
		be = later
	}
	account := AccountKey{c.Key, c.Account}
	if t.seenBy == nil {
		t.seenBy = map[AccountKey]int{}
	}
	t.seenBy[account]++
	if byAccount, ok := t.ByAccount[account]; ok {
		be = byAccount
	}
	if later, ok := t.LaterByAccount[account]; ok && t.seenBy[account] > 1 {
		be = later
	}
	if be.Err != nil {
		return e3contract.Observation{}, be.Err
	}
	// 조회가 생성 때와 다른 ID로 오면 그 객체는 없다(404). 실제 대상의 404 본문에는 표식 칸이 없으므로 표식 검사는
	// failed다(실제 VAmPI 회차, 2026-11-20).
	if c.Key.Purpose == e3contract.PurposeRead && c.ObjectID != "" && t.objectIDs[create.CallRef] != c.ObjectID {
		be = Behavior{Status: 404, Normal: oracle.StateNo, MarkerStatus: e3contract.MarkerFailed}
	}
	t.seq++
	ref := e3contract.CallRef{CallRef: fmt.Sprintf("fake-call-%d", t.seq), AttemptID: fmt.Sprintf("fake-attempt-%d", t.seq),
		Sequence: t.seq}
	o := e3contract.Observation{Binding: b, Purpose: c.Key.Purpose, Role: c.Key.Role, AccountLabel: c.Account,
		ResourceType: c.Key.Type, Ref: ref, Create: create, FunctionRef: c.FunctionRef, At: t.now()}
	if c.Key.Purpose == e3contract.PurposeCreate {
		// 승인 미리보기에는 보내려던 본문이 들어간다. 실제 E²처럼 등록한 표식을 가린 뒤 쓴다.
		t.write("approval_preview", markerBytes)
		// 공유 로그에는 본문(표식·요청 칸 ID)을 남기지 않는다. 보낼 본문을 보여 주는 곳은 승인 미리보기다.
		t.write("log", []byte("create "+c.Key.Type))
		if c.ObjectID != "" {
			t.objectIDs[ref.CallRef] = c.ObjectID
		}
	}
	switch {
	case be.NotSent != "":
		o.NotSent = be.NotSent
	case be.TimedOut:
		o.Sent, o.TimedOut = true, true
	case be.Incomplete:
		// Status를 주면 상태 줄은 받았고 본문이 끊긴 경우다(결과 불명).
		o.Sent, o.StatusCode = true, be.Status
	default:
		t.respond(&o, be, b, field)
	}
	sealed := o
	if t.TamperBoth != nil {
		t.TamperBoth(c, &o)
		sealed = o
	}
	if t.Tamper != nil {
		t.Tamper(c, &o)
	}
	if t.DropJournal == nil || !t.DropJournal(c) {
		t.journal[sealed.Ref.CallRef+"\x00"+sealed.Ref.AttemptID] = sealed
		receipt, _ := json.Marshal(sealed)
		t.write("journal", receipt)
		t.write("receipts", receipt)
		t.write("export", receipt)
	}
	return o, nil
}

func (t *Transport) respond(o *e3contract.Observation, be Behavior, b e3contract.RunBinding, field string) {
	o.Sent, o.ResponseComplete = true, true
	o.StatusCode, o.Normal = 200, oracle.StateYes
	if be.Status != 0 {
		o.StatusCode = be.Status
	}
	if be.Normal != "" {
		o.Normal = be.Normal
	}
	o.BodyComplete = true
	o.BodyDigestSHA256 = digest("body", o.Ref.CallRef)
	switch o.Purpose {
	case e3contract.PurposeIdentity:
		if be.SubjectID != "" {
			o.SubjectDigest = digest(b.RunRef, be.SubjectID)
		}
		o.RequestMarkerFree = true
	case e3contract.PurposeFunctionRead:
		o.RequestMarkerFree = true
		if be.Data != "" {
			o.DataDigest, o.DataPresent = digest(b.RunRef, "data", be.Data), true
		}
	case e3contract.PurposeObjectRead:
		o.RequestMarkerFree = true
		if be.Data != "" {
			o.DataDigest, o.DataPresent, o.DataReflected = digest(b.RunRef, "data", be.Data), true, be.Reflected
		}
		if be.OwnerID != "" && o.Normal == oracle.StateYes {
			// 신원 digest와 같은 계산이다(같은 값이면 같은 digest).
			o.OwnerDigest = digest(b.RunRef, be.OwnerID)
		}
	case e3contract.PurposeCreate:
		if !be.NoObjectID {
			// 요청 본문 칸 ID면 그 ID로, 아니면 응답에서 꺼낸 ID(가짜는 호출 참조)로 digest를 만든다.
			id := o.Ref.CallRef
			if objectID := t.objectIDs[o.Ref.CallRef]; objectID != "" {
				id = objectID
			}
			o.ObjectIDDigest = digest(b.RunRef, id)
		}
	case e3contract.PurposeRead:
		o.RequestMarkerFree = !be.MarkerInRequest
		status := be.MarkerStatus
		if status == "" {
			status = e3contract.MarkerComplete
		}
		o.Marker = e3contract.MarkerCheck{Status: status, Field: field}
		if status == e3contract.MarkerComplete {
			o.Marker.Presence = be.Presence
			if o.Marker.Presence == "" {
				o.Marker.Presence = e3contract.MarkerPresent
			}
			if o.Marker.Presence == e3contract.MarkerPresent {
				o.Marker.Method = e3contract.MatchExact
			}
		} else {
			o.BodyComplete = status != e3contract.MarkerPartial
		}
	}
}

func (t *Transport) now() time.Time {
	if t.Clock != nil {
		return t.Clock()
	}
	return t.base.Add(time.Duration(t.seq) * time.Second)
}

// write는 등록한 표식(모든 인코딩 모양)을 가린 뒤 기록에 쓴다. 실제 E²의 실행 가림을 흉내 낸다.
func (t *Transport) write(sink string, data []byte) {
	masked := data
	for _, forms := range t.registered {
		for _, f := range forms {
			masked = replaceFold(masked, f, []byte("[REDACTED]"))
		}
	}
	t.sinks[sink].Write(masked)
	t.sinks[sink].WriteByte('\n')
}

// Sealed는 저널의 봉인된 이벤트를 돌려준다.
func (t *Transport) Sealed(_ context.Context, _ e3contract.RunBinding, ref e3contract.CallRef) (e3contract.Observation, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.SealedErr != nil {
		return e3contract.Observation{}, t.SealedErr
	}
	o, ok := t.journal[ref.CallRef+"\x00"+ref.AttemptID]
	if !ok {
		return e3contract.Observation{}, e3contract.ErrJournalEventMissing
	}
	return o, nil
}

func digest(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:])
}

func replaceFold(data, old, repl []byte) []byte {
	if len(old) == 0 {
		return data
	}
	// ASCII만 소문자로 바꿔 바이트 위치가 원문과 같게 한다(표식 모양은 ASCII다).
	lower, lowOld := asciiLower(data), asciiLower(old)
	var out []byte
	for {
		i := bytes.Index(lower, lowOld)
		if i < 0 {
			return append(out, data...)
		}
		out = append(append(out, data[:i]...), repl...)
		data, lower = data[i+len(old):], lower[i+len(old):]
	}
}

// Declarations는 DeclarationReader의 가짜 구현이다. 저장된 동결본을 그대로 돌려준다.
type Declarations struct {
	Stored map[string]e3contract.Declaration
	Err    error
}

func (d Declarations) ReadFrozen(_ context.Context, p e3contract.PolicySource) (e3contract.Declaration, error) {
	if d.Err != nil {
		return e3contract.Declaration{}, d.Err
	}
	decl, ok := d.Stored[p.Ref]
	if !ok {
		return e3contract.Declaration{}, e3contract.ErrPolicyUnavailable
	}
	return decl, nil
}

// Reset은 ResetGate의 가짜 구현이다.
type Reset struct {
	State e3contract.ResetState
	Err   error
}

func (r Reset) Check(context.Context, e3contract.RunBinding, string) (e3contract.ResetState, error) {
	return r.State, r.Err
}

func asciiLower(b []byte) []byte {
	out := bytes.Clone(b)
	for i, c := range out {
		if 'A' <= c && c <= 'Z' {
			out[i] = c + ('a' - 'A')
		}
	}
	return out
}
