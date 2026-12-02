//go:build linux

package e2proxy

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/artex/transmit/budget"
)

func readDiagnosticEvents(t *testing.T, l *diagnosticlog.Logger) []diagnosticlog.Event {
	t.Helper()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(l.Path())
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"secret-query", "secret-body", "secret-run", "secret-command"} {
		if strings.Contains(string(raw), secret) {
			t.Fatal("untrusted value leaked")
		}
	}
	scan := bufio.NewScanner(strings.NewReader(string(raw)))
	var out []diagnosticlog.Event
	for scan.Scan() {
		var e diagnosticlog.Event
		if json.Unmarshal(scan.Bytes(), &e) != nil {
			t.Fatal("invalid JSONL")
		}
		out = append(out, e)
	}
	if err := scan.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}
func diagnosticExecution(t *testing.T, l *diagnosticlog.Logger, origin string, rec Recorder) (*Execution, *Call) {
	t.Helper()
	cfg := coreConfig(t, origin, rec, 10)
	cfg.Scope.TaskRef = "42"
	cfg.Scope.RunRef = "secret-run"
	cfg.Budget.Key.TaskRef = "42"
	if err := cfg.Budget.Ledger.Register(budget.Grant{Key: cfg.Budget.Key, Binding: cfg.Budget.Binding, MaxRequests: 10, ValidFrom: time.Now().Add(-time.Minute), ValidUntil: time.Now().Add(time.Hour)}, time.Now()); err != nil {
		t.Fatal(err)
	}
	ctx := diagnosticlog.With(context.Background(), l)
	e, err := NewExecution(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	c, err := e.BeginCall(ctx, "secret-command")
	if err != nil {
		t.Fatal(err)
	}
	return e, c
}

// Go Client가 해석하지 못하는 Location이어도 대상은 끝까지 답했다. 리다이렉트는 따르지 않으므로 그 302를 그대로 완결
// 응답으로 돌려주고 결과 불명으로 세지 않는다(12/2 NodeGoat task 3 intent 96, #1096 리뷰).
func TestDiagnosticUnparsableRedirectLocationIsCompleteResponse(t *testing.T) {
	for _, location := range []string{"http://example.com'%20AND%20SLEEP(5)--", "http://[::1"} {
		t.Run(location, func(t *testing.T) {
			var sent atomic.Int64
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				sent.Add(1)
				w.Header().Set("Location", location)
				w.WriteHeader(http.StatusFound)
				_, _ = w.Write([]byte("redirect-body"))
			}))
			defer target.Close()
			l, err := diagnosticlog.Create(t.TempDir(), "run", 42, "secret-run")
			if err != nil {
				t.Fatal(err)
			}
			e, c := diagnosticExecution(t, l, target.URL, &coreRecorder{})
			resp, receipt, err := c.Do(t.Context(), coreRequest(t, "GET", target.URL+"/allowed"))
			if err != nil || resp == nil {
				t.Fatalf("redirect response dropped: err=%v reason=%s", err, receipt.Reason)
			}
			body, readErr := io.ReadAll(resp.Body)
			resp.Body.Close()
			if readErr != nil || resp.StatusCode != http.StatusFound || resp.Header.Get("Location") != location || string(body) != "redirect-body" {
				t.Fatalf("redirect not forwarded as received: status=%d location=%q body=%q err=%v", resp.StatusCode, resp.Header.Get("Location"), body, readErr)
			}
			if receipt.Reason != Complete || !receipt.ResponseReceived || !receipt.ResponseComplete || receipt.StatusCode != http.StatusFound {
				t.Fatalf("redirect receipt: %+v", receipt)
			}
			if _, err := c.Close(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := e.Stop(t.Context()); err != nil {
				t.Fatal(err)
			}
			if sent.Load() != 1 {
				t.Fatalf("redirect sends=%d", sent.Load())
			}
			var received, completed, unknown int
			for _, event := range readDiagnosticEvents(t, l) {
				if event.Event == "http_response_received" && event.HTTPStatus == http.StatusFound {
					received++
				}
				if event.Event == "http_finished" && event.Status == "completed" && event.HTTPStatus == http.StatusFound {
					completed++
				}
				if event.Event == "http_finished" && event.Status == "unknown" {
					unknown++
				}
			}
			if received != 1 || completed != 1 || unknown != 0 {
				t.Fatalf("redirect diagnostic events: received=%d completed=%d unknown=%d", received, completed, unknown)
			}
		})
	}
}

func TestDiagnosticHTTPEventsReflectActualTransmission(t *testing.T) {
	var sent atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent.Add(1)
		if r.URL.Path == "/allowed/drop" {
			conn, _, _ := w.(http.Hijacker).Hijack()
			conn.Close()
			return
		}
		w.WriteHeader(503)
		_, _ = w.Write([]byte("secret-body"))
	}))
	defer target.Close()
	l, err := diagnosticlog.Create(t.TempDir(), "run", 42, "secret-run")
	if err != nil {
		t.Fatal(err)
	}
	e, c := diagnosticExecution(t, l, target.URL, &coreRecorder{})
	for _, path := range []string{"/allowed?token=secret-query", "/denied", "/allowed/drop"} {
		resp, _, _ := c.Do(context.Background(), coreRequest(t, "GET", target.URL+path))
		if resp != nil {
			resp.Body.Close()
		}
	}
	_, _ = c.Close(context.Background())
	_ = e.Stop(context.Background())
	events := readDiagnosticEvents(t, l)
	if sent.Load() != 2 {
		t.Fatalf("actual requests=%d", sent.Load())
	}
	counts := map[string]int{}
	var finished []diagnosticlog.Event
	for _, event := range events {
		counts[event.Event]++
		if event.TaskID != 42 || len(event.RunRef) != 64 {
			t.Fatal("lost task/run correlation")
		}
		if event.Event == "http_finished" {
			finished = append(finished, event)
			if event.IntentID != 1 || len(event.CallRef) != 64 || len(event.AttemptRef) != 64 {
				t.Fatal("lost intent/call/attempt correlation")
			}
		}
	}
	if counts["http_forward_attempted"] != 2 || counts["http_dispatch_authorized"] != 2 || counts["http_response_received"] != 1 || len(finished) != 3 {
		t.Fatalf("wrong events: %+v", counts)
	}
	if finished[0].Status != "completed" || finished[0].HTTPStatus != 503 || finished[1].Status != "denied" || finished[1].ReasonCode != "policy_denied" || finished[2].Status != "unknown" {
		t.Fatalf("wrong result semantics: %+v", finished)
	}
}
func TestDiagnosticFailureDoesNotGrantOrAlterAudit(t *testing.T) {
	var sent atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { sent.Add(1) }))
	defer target.Close()
	l, err := diagnosticlog.Create(t.TempDir(), "run", 42, "secret-run")
	if err != nil {
		t.Fatal(err)
	}
	if err = l.Record(diagnosticlog.Event{Component: "e2proxy", Event: "raw-secret-invalid"}); !errors.Is(err, diagnosticlog.ErrEvent) {
		t.Fatal(err)
	}
	_, c := diagnosticExecution(t, l, target.URL, &coreRecorder{})
	resp, r, err := c.Do(context.Background(), coreRequest(t, "GET", target.URL+"/allowed"))
	if resp != nil {
		resp.Body.Close()
	}
	if err != nil || !r.ResponseComplete || !r.AuditComplete || sent.Load() != 1 {
		t.Fatalf("logging changed allowed execution: %v %+v", err, r)
	}
	_, r, err = c.Do(context.Background(), coreRequest(t, "GET", target.URL+"/denied"))
	if err == nil || r.ForwardAttempted || sent.Load() != 1 {
		t.Fatal("logging granted disallowed request")
	}
	_, _ = c.Close(context.Background())
	if !errors.Is(l.Close(), diagnosticlog.ErrEvent) {
		t.Fatal("logging failure disappeared")
	}
}
func TestDiagnosticAuditFailureRemainsSeparate(t *testing.T) {
	var sent atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { sent.Add(1) }))
	defer target.Close()
	l, err := diagnosticlog.Create(t.TempDir(), "run", 42, "secret-run")
	if err != nil {
		t.Fatal(err)
	}
	_, c := diagnosticExecution(t, l, target.URL, &coreRecorder{failStage: "intent"})
	_, r, err := c.Do(context.Background(), coreRequest(t, "GET", target.URL+"/allowed"))
	if !errors.Is(err, ErrAudit) || r.ForwardAttempted || sent.Load() != 0 {
		t.Fatal("audit failure did not block")
	}
	events := readDiagnosticEvents(t, l)
	found := false
	for _, e := range events {
		if e.Event == "audit_event_failed" && e.ReasonCode == "audit_failed" {
			found = true
		}
	}
	if !found {
		t.Fatal("missing audit failure")
	}
}

func TestDiagnosticCancelledDialReceiptRace(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { time.Sleep(time.Millisecond) }))
	defer target.Close()
	l, err := diagnosticlog.Create(t.TempDir(), "run", 42, "secret-run")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 32; i++ {
		_, c := diagnosticExecution(t, l, target.URL, &coreRecorder{})
		ctx, cancel := context.WithCancel(context.Background())
		timer := time.AfterFunc(time.Microsecond, cancel)
		resp, _, _ := c.Do(ctx, coreRequest(t, "GET", target.URL+"/allowed"))
		if resp != nil {
			resp.Body.Close()
		}
		timer.Stop()
		cancel()
		_, _ = c.Close(context.Background())
	}
	readDiagnosticEvents(t, l)
}

// 보류(C16)한 응답은 진단 로그에서 결과 불명이 아니라 대상이 답한 요청(completed)이고 사유는 withheld다. 사유가 어휘
// 밖이라 invalid로, 상태가 unknown으로 찍히던 것(11/13 실제 모델 점검)을 막는다.
func TestDiagnosticWithheldResponseIsNotUnknown(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "session", Value: "secret-body"})
		_, _ = w.Write([]byte("ok"))
	}))
	defer target.Close()
	l, err := diagnosticlog.Create(t.TempDir(), "run", 42, "secret-run")
	if err != nil {
		t.Fatal(err)
	}
	e, c := diagnosticExecution(t, l, target.URL, &coreRecorder{})
	resp, _, err := c.Do(context.Background(), coreRequest(t, "GET", target.URL+"/allowed"))
	if resp != nil {
		resp.Body.Close()
	}
	if !errors.Is(err, ErrWithheld) {
		t.Fatalf("credential response was not withheld: %v", err)
	}
	_, _ = c.Close(context.Background())
	_ = e.Stop(context.Background())
	if l.Incomplete() {
		t.Fatal("withheld reason rejected by the diagnostic vocabulary")
	}
	var finished []diagnosticlog.Event
	for _, event := range readDiagnosticEvents(t, l) {
		if event.Event == "http_finished" {
			finished = append(finished, event)
		}
	}
	if len(finished) != 1 || finished[0].Status != "completed" || finished[0].ReasonCode != "withheld" {
		t.Fatalf("withheld projection: %+v", finished)
	}
}
