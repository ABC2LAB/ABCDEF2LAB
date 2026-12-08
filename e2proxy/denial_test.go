package e2proxy

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Autumn-27/artex/loginattempt"
)

// outcomeApproval은 거절·만료를 나눠 돌려주는 확인 경계다.
type outcomeApproval RequestApprovalOutcome

func (o outcomeApproval) AwaitRequestApproval(context.Context, RequestApprovalProposal) (bool, error) {
	return RequestApprovalOutcome(o) == RequestApprovalAllowed, nil
}
func (o outcomeApproval) AwaitRequestApprovalOutcome(context.Context, RequestApprovalProposal) (RequestApprovalOutcome, error) {
	return RequestApprovalOutcome(o), nil
}

// errorBoundary는 모든 요청을 주어진 오류로 막는다.
type errorBoundary struct {
	countingBoundary
	err error
}

func (b *errorBoundary) Before(context.Context, RequestView) error { return b.err }

// policy_denied 거부 결과 행은 막은 갈래의 세부 사유를 싣는다. 사유 값·결정·송신 표시는 그대로라 모델 결과 문구와 평가
// 사유 어휘가 바뀌지 않고, 세부 사유가 있는 기록도 감사 검증을 통과한다.
func TestPolicyDeniedResultsCarryDenialDetail(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "ok") }))
	defer target.Close()
	cases := []struct {
		name   string
		setup  func(*Config)
		method string
		url    string
		reason Reason
		want   Denial
	}{
		{name: "origin", method: "GET", url: "http://127.0.0.1:1/allowed", reason: PolicyDenied, want: DenialOriginOutOfScope},
		{name: "origin before unsafe path", method: "GET", url: "http://127.0.0.1:1/allowed%2fextra", reason: PolicyDenied, want: DenialOriginOutOfScope},
		{name: "path", method: "GET", url: target.URL + "/other", reason: PolicyDenied, want: DenialPathOutOfScope},
		{name: "unsafe path", method: "GET", url: target.URL + "/allowed%2fextra", reason: PolicyDenied, want: DenialPathOutOfScope},
		{name: "method", method: "POST", url: target.URL + "/allowed", reason: PolicyDenied, want: DenialMethodOutOfScope},
		{name: "excluded", setup: func(c *Config) { c.ExcludedPaths = []string{"/allowed/admin"} }, method: "GET", url: target.URL + "/allowed/admin", reason: PolicyDenied, want: DenialExcludedPath},
		{name: "flow detail", setup: func(c *Config) { c.RequestBoundary = &errorBoundary{err: DenyWith(DenialRiskyRequest, ErrDenied)} }, method: "GET", url: target.URL + "/allowed", reason: PolicyDenied, want: DenialRiskyRequest},
		{name: "flow plain", setup: func(c *Config) { c.RequestBoundary = &errorBoundary{err: ErrDenied} }, method: "GET", url: target.URL + "/allowed", reason: PolicyDenied, want: DenialFlowBoundary},
		{name: "workflow paused", setup: func(c *Config) {
			c.RequestBoundary = &errorBoundary{err: DenyWith(DenialFlowUnavailable, errors.Join(ErrWorkflowPaused, context.Canceled))}
		}, method: "GET", url: target.URL + "/allowed", reason: WorkflowPaused, want: ""},
		{name: "approval denied", setup: func(c *Config) {
			c.ApprovalMode, c.RequestApproval = ApprovalConfirmEveryRequest, outcomeApproval(RequestApprovalDenied)
		}, method: "GET", url: target.URL + "/allowed", reason: PolicyDenied, want: DenialApprovalDenied},
		{name: "approval expired", setup: func(c *Config) {
			c.ApprovalMode, c.RequestApproval = ApprovalConfirmEveryRequest, outcomeApproval(RequestApprovalExpired)
		}, method: "GET", url: target.URL + "/allowed", reason: PolicyDenied, want: DenialApprovalExpired},
		{name: "approval not granted", setup: func(c *Config) {
			c.ApprovalMode = ApprovalConfirmEveryRequest
			c.RequestApproval = requestApprovalFunc(func(context.Context, RequestApprovalProposal) (bool, error) { return false, nil })
		}, method: "GET", url: target.URL + "/allowed", reason: PolicyDenied, want: DenialApprovalNotGranted},
		{name: "allowed", method: "GET", url: target.URL + "/allowed", reason: Complete, want: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := &coreRecorder{}
			cfg := coreConfig(t, target.URL, recorder, 10)
			if tc.setup != nil {
				tc.setup(&cfg)
			}
			_, c := coreOpen(t, cfg)
			resp, r, _ := c.Do(t.Context(), coreRequest(t, tc.method, tc.url))
			if resp != nil {
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}
			recorder.mu.Lock()
			defer recorder.mu.Unlock()
			var result *Event
			for i := range recorder.events {
				ev := recorder.events[i]
				if !validJournalEvent(ev, ev.Version) {
					t.Fatalf("감사 검증 실패: %+v", ev)
				}
				if ev.Stage == "result" {
					result = &recorder.events[i]
				}
			}
			if result == nil {
				t.Fatal("결과 행 없음")
			}
			if result.Reason != tc.reason || result.DenialDetail != tc.want {
				t.Fatalf("결과 행 사유 %s·세부 %q, 기대 %s·%q", result.Reason, result.DenialDetail, tc.reason, tc.want)
			}
			// 호출자(모델 결과 문구)는 일시정지도 policy_denied로 받는다. 세부 사유는 감사 행과 같다.
			callerReason := tc.reason
			if callerReason == WorkflowPaused {
				callerReason = PolicyDenied
			}
			if r.Reason != callerReason || r.DenialDetail != tc.want {
				t.Fatalf("영수증 사유 %s·세부 %q, 기대 %s·%q", r.Reason, r.DenialDetail, callerReason, tc.want)
			}
		})
	}
}

// CONNECT 단계 거부는 승인 origin 밖이면 범위 밖, call이 이미 막혔으면 운영상 멈춤으로 남는다.
func TestCONNECTDenialSeparatesScopeFromBlockedCall(t *testing.T) {
	cfg := coreConfig(t, "https://fixture.invalid", &coreRecorder{}, 10)
	_, c := coreOpen(t, cfg)
	if d := c.connectDenial("fixture.invalid:443"); d != "" {
		t.Fatalf("승인 origin CONNECT 거부: %q", d)
	}
	if d := c.connectDenial("other.invalid:443"); d != DenialOriginOutOfScope {
		t.Fatalf("범위 밖 CONNECT 세부 사유 %q", d)
	}
	r, _ := c.Reject(t.Context(), http.MethodConnect, PolicyDenied, c.connectDenial("other.invalid:443"))
	if r.Decision != "denied" || r.Reason != PolicyDenied || r.DenialDetail != DenialOriginOutOfScope {
		t.Fatalf("CONNECT 거부 영수증 %+v", r)
	}
	c.e.mu.Lock()
	c.e.controlPending = true
	c.e.mu.Unlock()
	if d := c.connectDenial("fixture.invalid:443"); d != DenialPolicyUpdating {
		t.Fatalf("정책 갱신 중 CONNECT 세부 사유 %q", d)
	}
	c.e.mu.Lock()
	c.e.controlPending = false
	c.e.mu.Unlock()
	c.Block()
	if d := c.connectDenial("fixture.invalid:443"); d != DenialCallUnavailable {
		t.Fatalf("닫힌 call CONNECT 세부 사유 %q", d)
	}
}

func TestValidJournalEventDenialDetail(t *testing.T) {
	denied := journalTestEvent()
	denied.Decision, denied.Reason, denied.RuleRef, denied.NotSent = "denied", PolicyDenied, "", true
	denied.ForwardAttempted, denied.RequestWritten, denied.ResponseReceived, denied.ResponseComplete, denied.StatusCode = false, false, false, false, 0
	if !validJournalEvent(denied, denied.Version) {
		t.Fatal("세부 사유 없는 거부 행 거부(이 칸 전 기록)")
	}
	for _, version := range []string{Version, JournalVersionV3} {
		ok := denied
		ok.Version, ok.DenialDetail = version, DenialPathOutOfScope
		// v3 행은 저장 검증(validJournalRecordEvent)이 v2 규칙으로 옮겨 본다.
		if !validJournalRecordEvent(ok, version) {
			t.Fatalf("%s 세부 사유 거부 행 거부", version)
		}
	}
	for name, change := range map[string]func(*Event){
		"unknown":  func(e *Event) { e.DenialDetail = "not_a_detail" },
		"v1":       func(e *Event) { e.Version = VersionV1 },
		"reason":   func(e *Event) { e.Reason = Closed },
		"paused":   func(e *Event) { e.Reason = WorkflowPaused },
		"decision": func(e *Event) { e.Decision, e.Reason = "unsupported", Unsupported },
		"intent": func(e *Event) {
			e.Stage, e.Decision, e.Reason, e.RuleRef, e.NotSent = "intent", "allowed", Complete, "rule-1", false
		},
		"control":   func(e *Event) { e.Stage, e.AttemptID, e.Sequence, e.Decision = "control", "", 0, "" },
		"allowed":   func(e *Event) { e.Decision, e.RuleRef = "allowed", "rule-1" },
		"collision": func(e *Event) { e.DenialDetail = Denial(PolicyDenied) },
	} {
		changed := denied
		changed.DenialDetail = DenialPathOutOfScope
		change(&changed)
		if validJournalEvent(changed, changed.Version) {
			t.Fatalf("%s: 잘못된 세부 사유 행 허용", name)
		}
	}
}

func TestDenialHelpers(t *testing.T) {
	for refusal, want := range map[string]Denial{
		loginattempt.RefusalExhausted:            DenialLoginAttemptsExhausted,
		loginattempt.RefusalPending:              DenialLoginVerificationPending,
		loginattempt.RefusalHistoryUnavailable:   DenialLoginHistoryUnavailable,
		loginattempt.RefusalPasswordUnregistered: DenialLoginPasswordUnregistered,
		loginattempt.RefusalEndpointRejections:   DenialLoginEndpointRejections,
		loginattempt.RefusalContextInUse:         DenialLoginRefused,
		"login_new_future_refusal":               DenialLoginRefused,
		string(DenialPathOutOfScope):             DenialLoginRefused,
	} {
		if got := loginDenial(refusal); got != want {
			t.Fatalf("로그인 거절 %q → %q, 기대 %q", refusal, got, want)
		}
	}
	for outcome, want := range map[RequestApprovalOutcome]Denial{
		RequestApprovalDenied: DenialApprovalDenied, RequestApprovalExpired: DenialApprovalExpired,
		RequestApprovalUndecided: DenialApprovalNotGranted, "": DenialApprovalNotGranted,
	} {
		if got := approvalDenial(outcome); got != want {
			t.Fatalf("승인 결과 %q → %q, 기대 %q", outcome, got, want)
		}
	}
	wrapped := DenyWith(DenialFlowStage, ErrWorkflowPaused)
	if !errors.Is(wrapped, ErrWorkflowPaused) || DenialOf(wrapped) != DenialFlowStage || wrapped.Error() != ErrWorkflowPaused.Error() {
		t.Fatal("세부 사유를 붙인 오류가 원래 오류 판정을 잃음")
	}
	if DenialOf(DenyWith("not_a_detail", ErrDenied)) != "" || DenyWith(DenialFlowStage, nil) != nil || boundaryDenial(ErrDenied) != DenialFlowBoundary {
		t.Fatal("목록 밖 세부 사유·빈 오류 처리 불일치")
	}
	if got := resultDenial(Receipt{Decision: "denied", Reason: PolicyDenied}); got != DenialUnclassified {
		t.Fatalf("세부 사유 빠진 policy_denied → %q", got)
	}
	if got := resultDenial(Receipt{Decision: "denied", Reason: Closed, DenialDetail: DenialPathOutOfScope}); got != "" {
		t.Fatalf("policy_denied 밖 행에 세부 사유 %q", got)
	}
}
