package e2host

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"github.com/Autumn-27/artex/e2checkpoint"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/transmit"
)

// ProductSocketPath는 제품 설치와 실행에서 사용하는 감사 Host 소켓 경로다.
const ProductSocketPath = "/run/e2-host/audit.sock"

const maxMessage = 32 << 10

type message struct {
	Operation      string                 `json:"operation"`
	Scope          transmit.Scope         `json:"scope,omitempty"`
	PolicyRevision string                 `json:"policy_revision,omitempty"`
	Event          *e2proxy.Event         `json:"event,omitempty"`
	Binding        *e3contract.RunBinding `json:"binding,omitempty"`
	Ref            *e3contract.CallRef    `json:"ref,omitempty"`
	Observation    *ObservationRef        `json:"observation,omitempty"`
}
type reply struct {
	OK       bool `json:"ok"`
	Missing  bool `json:"missing,omitempty"`
	Mismatch bool `json:"mismatch,omitempty"`
	// NotReady·Limit은 근거 조회(observed·verified)만 쓴다. 무결성 문제가 아니므로 연결을 끊지 않는다(ErrNotReady·ErrProofLimit).
	NotReady   bool                       `json:"not_ready,omitempty"`
	Limit      bool                       `json:"limit,omitempty"`
	Event      *e2proxy.Event             `json:"event,omitempty"`
	Checkpoint *e2proxy.JournalCheckpoint `json:"checkpoint,omitempty"`
	Seal       *SealResult                `json:"seal,omitempty"`
	// Status는 status 연산(세션 없는 읽기 전용 Admission)의 응답만 싣는다.
	Status *AdmissionStatus `json:"status,omitempty"`
}

func decodeLine(reader *bufio.Reader, target any) error {
	line, err := reader.ReadSlice('\n')
	if err != nil || len(line) > maxMessage {
		return ErrUnavailable
	}
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.DisallowUnknownFields()
	if decoder.Decode(target) != nil || decoder.Decode(new(any)) != io.EOF {
		return ErrUnavailable
	}
	return nil
}

// Serve는 Host 비밀 볼륨 밖의 단일 소켓에만 노출된다. 호출자 UID는
// 커널 자격으로 확인하고 접속마다 실행을 하나씩 결속한다.
func (h *Host) Serve(ctx context.Context, socket string, expectedUID uint32) error {
	if h == nil || ctx == nil || socket == "" || expectedUID == uint32(os.Geteuid()) {
		return ErrUnavailable
	}
	if _, err := os.Lstat(socket); !errors.Is(err, os.ErrNotExist) {
		return ErrUnavailable
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return ErrUnavailable
	}
	defer listener.Close()
	defer os.Remove(socket)
	if err := os.Chmod(socket, 0660); err != nil {
		return ErrUnavailable
	}
	go func() { <-ctx.Done(); _ = listener.Close() }()
	for {
		conn, err := listener.AcceptUnix()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return ErrUnavailable
		}
		go h.serveConn(ctx, conn, expectedUID)
	}
}

func (h *Host) serveConn(ctx context.Context, conn *net.UnixConn, expectedUID uint32) {
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	uid, err := peerUID(conn)
	if err != nil || uid != expectedUID {
		return
	}
	reader := bufio.NewReaderSize(conn, maxMessage)
	var session *Session
	var sealed bool
	defer func() {
		if session != nil {
			abortErr := session.Abort()
			// 연결이 사라져 추가 송신 ACK는 불가능하다. 현재 Host가 살아
			// 있으면 미완료 시도가 없는 저널만 별도로 검증해 마감한다.
			if !sealed && abortErr == nil && ctx.Err() == nil {
				_ = h.RecoverDisconnectedHeads(ctx)
			}
		}
	}()
	for ctx.Err() == nil {
		var request message
		if decodeLine(reader, &request) != nil {
			return
		}
		var actionErr error
		var responseEvent *e2proxy.Event
		var responseCheckpoint *e2proxy.JournalCheckpoint
		var responseSeal *SealResult
		var responseStatus *AdmissionStatus
		switch request.Operation {
		case "open":
			if session != nil || request.Event != nil || request.Binding != nil || request.Ref != nil || request.Observation != nil || request.PolicyRevision == "" {
				actionErr = ErrUnavailable
			} else {
				session, actionErr = h.Open(ctx, request.Scope, request.PolicyRevision)
			}
		case "record":
			if session == nil || request.Event == nil || request.Binding != nil || request.Ref != nil || request.Observation != nil ||
				request.Scope != (transmit.Scope{}) || request.PolicyRevision != "" {
				actionErr = ErrUnavailable
			} else {
				actionErr = session.Record(ctx, *request.Event)
			}
		case "seal":
			if session == nil || request.Event != nil || request.Binding != nil || request.Ref != nil || request.Observation != nil ||
				request.Scope != (transmit.Scope{}) || request.PolicyRevision != "" {
				actionErr = ErrUnavailable
			} else {
				responseSeal, actionErr = session.SealChecked(ctx)
			}
		case "observed", "followup_observed":
			if session == nil || request.Event != nil || request.Binding != nil || request.Ref != nil || request.Observation == nil ||
				request.Scope != (transmit.Scope{}) || request.PolicyRevision != "" {
				actionErr = ErrUnavailable
			} else {
				var observed Verification
				if request.Operation == "followup_observed" {
					observed, actionErr = session.FollowupObservedAt(ctx, *request.Observation)
				} else {
					observed, actionErr = session.ObservedAt(ctx, *request.Observation)
				}
				if actionErr == nil {
					responseEvent, responseCheckpoint = &observed.Event, &observed.Checkpoint
				}
			}
		case "verified":
			if session == nil || request.Event != nil || request.Scope != (transmit.Scope{}) ||
				request.PolicyRevision != "" || request.Binding == nil || request.Ref == nil || request.Observation != nil {
				actionErr = ErrUnavailable
			} else {
				var verified Verification
				verified, actionErr = session.VerifiedAt(ctx, *request.Binding, *request.Ref)
				if actionErr == nil {
					responseEvent, responseCheckpoint = &verified.Event, &verified.Checkpoint
				}
			}
		case "status":
			// 회차 시작 전 확인(새 실행을 열 수 있는지). 세션 없이 한 번 묻고 연결을 닫는다. 실행을 만들거나 저널을 바꾸지 않는다.
			if session != nil || request.Event != nil || request.Scope != (transmit.Scope{}) || request.PolicyRevision != "" ||
				request.Binding != nil || request.Ref != nil || request.Observation != nil {
				actionErr = ErrUnavailable
			} else {
				var status AdmissionStatus
				status, actionErr = h.Admission(ctx)
				if actionErr == nil {
					responseStatus = &status
				}
			}
		default:
			actionErr = ErrUnavailable
		}
		if request.Operation == "seal" && actionErr == nil {
			sealed = true
		}
		readOnly := request.Operation == "observed" || request.Operation == "followup_observed" || request.Operation == "verified"
		response := reply{OK: actionErr == nil, Missing: errors.Is(actionErr, ErrEventMissing),
			Mismatch: errors.Is(actionErr, ErrBindingMismatch), NotReady: readOnly && errors.Is(actionErr, ErrNotReady),
			Limit: readOnly && errors.Is(actionErr, ErrProofLimit), Event: responseEvent, Checkpoint: responseCheckpoint, Seal: responseSeal,
			Status: responseStatus}
		// 근거 조회의 "아직 못 답함"·근거 상한은 기록 연결을 살려 둔다. 끊으면 같은 연결의 송신 중 시도 결과를 기록하지 못해
		// 감사 잠금이 된다(2026-12-01 crAPI 실제 회차). 저널 짝 깨짐·체크포인트 불일치·범위 다름 같은 무결성 문제만 끊는다.
		// status는 한 번 답하고 닫는다.
		if json.NewEncoder(conn).Encode(response) != nil ||
			actionErr != nil && !response.Missing && !response.Mismatch && !response.NotReady && !response.Limit ||
			request.Operation == "seal" || request.Operation == "status" {
			return
		}
	}
}

// Client는 실행 프로세스가 보유하는 유일한 Host 권한이다. DB 자격·키·저널
// 파일에는 접근하지 않는다. 응답 ACK 불명 시 영구 실패한다.
type Client struct {
	mu     sync.Mutex
	conn   net.Conn
	reader *bufio.Reader
	failed bool
	closed bool
}

func OpenClient(ctx context.Context, socket string, scope transmit.Scope, policyRevision string) (*Client, error) {
	if ctx == nil || ctx.Err() != nil || socket == "" {
		return nil, ErrUnavailable
	}
	conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, ErrUnavailable
	}
	c := &Client{conn: conn, reader: bufio.NewReaderSize(conn, maxMessage)}
	if c.exchange(ctx, message{Operation: "open", Scope: scope, PolicyRevision: policyRevision}) != nil {
		conn.Close()
		return nil, ErrUnavailable
	}
	return c, nil
}

func (c *Client) exchange(ctx context.Context, request message) error {
	_, err := c.exchangeReply(ctx, request)
	return err
}

func (c *Client) exchangeReply(ctx context.Context, request message) (reply, error) {
	if c.failed || c.closed || ctx == nil || ctx.Err() != nil {
		return reply{}, ErrUnavailable
	}
	deadline := time.Now().Add(20 * time.Second)
	if userDeadline, ok := ctx.Deadline(); ok && userDeadline.Before(deadline) {
		deadline = userDeadline
	}
	_ = c.conn.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { _ = c.conn.SetDeadline(time.Now()) })
	defer stop()
	if err := json.NewEncoder(c.conn).Encode(request); err != nil {
		c.failed = true
		return reply{}, ErrUnavailable
	}
	var response reply
	readOnly := request.Operation == "verified" || request.Operation == "observed" || request.Operation == "followup_observed"
	if decodeLine(c.reader, &response) != nil || ctx.Err() != nil {
		c.failed = true
		return reply{}, ErrUnavailable
	}
	refusals := 0
	for _, flag := range []bool{response.Missing, response.Mismatch, response.NotReady, response.Limit} {
		if flag {
			refusals++
		}
	}
	if !readOnly && (!response.OK || refusals != 0 || response.Event != nil || response.Checkpoint != nil) ||
		request.Operation != "seal" && response.Seal != nil || response.Status != nil ||
		request.Operation == "seal" && response.Seal != nil && !validSealResult(*response.Seal) ||
		readOnly && (!response.OK && refusals != 1 ||
			response.OK && (refusals != 0 || response.Event == nil || response.Checkpoint == nil ||
				!validCheckpoint(*response.Checkpoint) || response.Checkpoint.Sequence == 0) ||
			!response.OK && (response.Event != nil || response.Checkpoint != nil)) {
		c.failed = true
		return reply{}, ErrUnavailable
	}
	switch {
	case response.Missing:
		return reply{}, ErrEventMissing
	case response.Mismatch:
		return reply{}, ErrBindingMismatch
	case response.NotReady:
		return reply{}, ErrNotReady
	case response.Limit:
		return reply{}, ErrProofLimit
	}
	return response, nil
}

// Verified는 같은 Host 세션의 현재 head를 인증한 결과만 받는다.
func (c *Client) Verified(ctx context.Context, binding e3contract.RunBinding, ref e3contract.CallRef) (e2proxy.Event, error) {
	v, err := c.VerifiedAt(ctx, binding, ref)
	return v.Event, err
}

// VerifiedAt은 Verified와 같고, Host가 검증에 쓴 현재 head 체크포인트를 함께 받는다.
func (c *Client) VerifiedAt(ctx context.Context, binding e3contract.RunBinding, ref e3contract.CallRef) (Verification, error) {
	return c.verification(ctx, message{Operation: "verified", Binding: &binding, Ref: &ref})
}

func (c *Client) ObservedAt(ctx context.Context, ref ObservationRef) (Verification, error) {
	return c.verification(ctx, message{Operation: "observed", Observation: &ref})
}

func (c *Client) FollowupObservedAt(ctx context.Context, ref ObservationRef) (Verification, error) {
	if ref.Program != e2proxy.ProgramFollowupLogin && ref.Program != e2proxy.ProgramFollowupRead {
		return Verification{}, ErrBindingMismatch
	}
	return c.verification(ctx, message{Operation: "followup_observed", Observation: &ref})
}

// 근거 조회가 ErrNotReady면 다시 묻는 간격·시한이다. 다른 시도의 결과 기록은 보통 수 밀리초 안에 오므로 짧게 시작해 늘린다.
const (
	notReadyFirstWait = 20 * time.Millisecond
	notReadyMaxWait   = 400 * time.Millisecond
	notReadyDeadline  = 5 * time.Second
	// notReadyReplyMargin은 다시 묻기 전에 시한까지 남아 있어야 하는 응답 여유다. 다시 묻는 조회가 시한에 끊기면 클라이언트를
	// 실패로 두므로, Host가 저널을 검증해 답하는 시간(부하 때 포함)보다 넉넉히 둔다.
	notReadyReplyMargin = time.Second
)

// verification은 근거 조회 하나다. Host가 아직 못 답하면(ErrNotReady) 시한 안에서 다시 묻는다. 묻는 동안만 연결 잠금을
// 잡아, 그 사이 송신 중이던 시도의 결과 기록(Record)이 같은 연결로 나갈 수 있게 한다. 시한 안에 못 받으면 ErrNotReady를
// 돌려주고, 부른 쪽은 그 근거만 없는 것으로 친다. 응답을 모두 읽은 경우에는 연결도 그대로 쓴다.
//
// 시한(notReadyDeadline)은 다시 묻는 조회가 진행 중일 때도 지킨다(#1043 이동찬 P2: Host 응답이 늦으면 소켓 시한 20초까지
// 기다려 6초 넘게 걸렸다). 다시 묻는 조회가 시한에 끊기면 응답을 다 못 읽은 연결이라 클라이언트를 실패로 두고 다시 쓰지
// 않는다. 다만 근거 판정에는 ErrNotReady로 알려 저널 손상과 구별한다. 첫 조회는 이 PR 전처럼 부른 쪽 시한(소켓 시한
// 20초 안)으로 묻는다.
func (c *Client) verification(ctx context.Context, request message) (Verification, error) {
	if c == nil || ctx == nil {
		return Verification{}, ErrUnavailable
	}
	deadline := time.Now().Add(notReadyDeadline)
	retryCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	call := ctx
	wait := notReadyFirstWait
	for {
		c.mu.Lock()
		response, err := c.exchangeReply(call, request)
		if err == nil && (response.Event == nil || response.Checkpoint == nil) {
			c.failed = true
			err = ErrUnavailable
		}
		c.mu.Unlock()
		if err == nil {
			return Verification{Event: *response.Event, Checkpoint: *response.Checkpoint}, nil
		}
		if !errors.Is(err, ErrNotReady) {
			// 이미 not_ready였던 조회의 재시도가 자체 시한에 걸린 경우다. 응답을 다 읽지 못한
			// 연결은 exchangeReply가 실패 상태로 두지만, 근거 판정에는 저널 손상이 아닌
			// 확인 대기 종료로 전한다. 부른 쪽 취소나 시한 전 전송 오류는 그대로 실패다.
			// 소켓의 SetDeadline이 먼저 만료되고 context의 Done 신호는 아직 전달되지
			// 않은 경계에서도, 재시도 시한이 지났으면 같은 대기 종료로 분류한다.
			if call == retryCtx && errors.Is(err, ErrUnavailable) &&
				!time.Now().Before(deadline) && ctx.Err() == nil {
				return Verification{}, ErrNotReady
			}
			return Verification{}, err
		}
		// 다음 조회가 시한(전체 시한과 부른 쪽 시한 중 이른 쪽) 안에 끝날 여유가 없으면 다시 묻지 않는다. 조회 도중에 시한이
		// 끝나면 응답을 못 읽은 연결이 실패로 굳기 때문이다.
		end := deadline
		if callerEnd, ok := ctx.Deadline(); ok && callerEnd.Before(end) {
			end = callerEnd
		}
		if time.Until(end) < wait+notReadyReplyMargin {
			return Verification{}, ErrNotReady
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return Verification{}, ErrNotReady
		case <-timer.C:
		}
		call = retryCtx
		wait = min(2*wait, notReadyMaxWait)
	}
}

// validCheckpoint는 v3 체크포인트 모양만 본다(저널 ID·범위 있음, MAC은 소문자 16진 64자). 인증은 Host 몫이다.
func validCheckpoint(c e2proxy.JournalCheckpoint) bool {
	return c.Version == e2proxy.JournalVersionV3 && c.JournalID != "" && c.Scope.RunRef != "" && validMAC(c.MAC)
}

func validMAC(mac string) bool {
	if len(mac) != 64 {
		return false
	}
	for _, ch := range mac {
		if (ch < '0' || ch > '9') && (ch < 'a' || ch > 'f') {
			return false
		}
	}
	return true
}

func validSealResult(s SealResult) bool {
	if s.Phase != e2checkpoint.Sealed || !validCheckpoint(s.Head) || s.Checks == nil || len(s.Checks) > maxSealChecks {
		return false
	}
	for _, check := range s.Checks {
		if check.Sequence == 0 || check.Sequence > s.Head.Sequence && check.Included || !validMAC(check.MAC) {
			return false
		}
	}
	return true
}

func (c *Client) Record(ctx context.Context, event e2proxy.Event) error {
	if c == nil {
		return ErrUnavailable
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.exchange(ctx, message{Operation: "record", Event: &event})
}
func (c *Client) Seal(ctx context.Context) error {
	_, err := c.SealChecked(ctx)
	return err
}

// SealChecked는 Seal과 같고, Host가 봉인 뒤 확인한 근거 체크포인트별 포함 결과를 함께 받는다. 봉인 ACK가 왔지만
// 결과가 없으면 nil 결과다(호출자는 "봉인 미확인"). 봉인 ACK 자체가 불명이면 오류다.
func (c *Client) SealChecked(ctx context.Context) (*SealResult, error) {
	if c == nil {
		return nil, ErrUnavailable
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	response, err := c.exchangeReply(ctx, message{Operation: "seal"})
	if err != nil {
		c.conn.Close()
		c.closed = true
		return nil, ErrUnavailable
	}
	c.closed = true
	return response.Seal, c.conn.Close()
}
func (c *Client) Abort() {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failed, c.closed = true, true
	_ = c.conn.Close()
}

// QueryAdmission은 감사 Host에 새 실행을 열 수 있는지 한 번 묻는다(status 연산, 읽기 전용). 실행 세션을 열지 않으므로
// Host 쪽 복구·마감이 돌지 않는다. 응답 모양이 틀리면 오류다.
func QueryAdmission(ctx context.Context, socket string) (AdmissionStatus, error) {
	if ctx == nil || ctx.Err() != nil || socket == "" {
		return AdmissionStatus{}, ErrUnavailable
	}
	conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", socket)
	if err != nil {
		return AdmissionStatus{}, ErrUnavailable
	}
	defer conn.Close()
	deadline := time.Now().Add(20 * time.Second)
	if userDeadline, ok := ctx.Deadline(); ok && userDeadline.Before(deadline) {
		deadline = userDeadline
	}
	_ = conn.SetDeadline(deadline)
	if err := json.NewEncoder(conn).Encode(message{Operation: "status"}); err != nil {
		return AdmissionStatus{}, ErrUnavailable
	}
	var response reply
	if decodeLine(bufio.NewReaderSize(conn, maxMessage), &response) != nil || !response.OK || response.Status == nil ||
		response.Missing || response.Mismatch || response.NotReady || response.Limit || response.Event != nil || response.Checkpoint != nil || response.Seal != nil ||
		response.Status.ActiveRuns < 0 || response.Status.OpenAllowed && (response.Status.RecoveryRequired || response.Status.ActiveRuns != 0) {
		return AdmissionStatus{}, ErrUnavailable
	}
	return *response.Status, nil
}
