//go:build linux

package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/modelguard"
)

// 제품 실행의 화면용 요청/응답 기록(attempt-exchanges, 계약 workbench-live-data §4.1)을 실제 factory 연결로 남겼을 때,
// 회차 모델 입력 보호 목록에 든 값(우리 제어 비밀)은 헤더 값이면 "[REDACTED]", 본문이면 사유(protected)만 남는다.
// 보호 목록에만 넣고 실행 가림 값(RedactRecord)에는 없는 값을 써서, factory의 보호 판단(guard.Find)이 빠지면 원문이
// 파일에 남아 실패한다(#1367 리뷰 P3 ④). 대상 값(보통 헤더, 응답 본문)은 그대로 남는다(절대 규칙 2, 2026-11-26 DLP 폐기).
func TestE2HTTPFactoryAttemptExchangesWithholdControlSecrets(t *testing.T) {
	const control = "Synthetic-Admin-Pass-77"
	guard := modelguard.NewList()
	if err := guard.Add(modelguard.SourceAdminPasswordEnv, []byte(control)); err != nil {
		t.Fatal(err)
	}
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		if r.URL.Path == "/allowed/echo" {
			w.Header().Set("X-Echo", "echo "+control)
			io.WriteString(w, "echo "+control)
			return
		}
		w.Header().Set("X-Target", "target-value")
		io.WriteString(w, "owned-by-target")
	}))
	defer target.Close()
	cfg, _, policy := e2HostPolicyFixture(t)
	if policy.Evaluation != nil {
		t.Fatal("fixture is not a product policy")
	}
	policy.Rules[0].Origin = target.URL
	policy.Rules[0].PathPrefix = "/allowed"
	policy.MaxRequests = 8
	raw, err := json.Marshal(policy)
	if err != nil || os.WriteFile(cfg.PolicyFile, raw, 0600) != nil {
		t.Fatal("합성 정책 준비 실패")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	options, err := LoadE2HTTPRuntimeOptions(ctx, E2HTTPFileOptions{PolicyFile: cfg.PolicyFile, Authority: &e2HTTPPolicyAuthorityFixture{ctx: ctx}, Supervisor: &e2HTTPSupervisorFixture{}, ModelGuard: guard})
	if err != nil {
		t.Fatal("호스트 준비 실패", err)
	}
	lease, err := options.Acquire(ctx, E2HTTPRequest{TaskID: "11", TaskIDNumber: 11, ExplorationID: 27, IntentID: 31})
	if err != nil {
		t.Fatal("실제 실행 획득 실패", err)
	}
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		if lease.Runner != nil {
			_ = lease.Runner.Close(cleanup)
		}
		if lease.Execution != nil {
			_ = lease.Execution.Stop(cleanup)
		}
		if lease.Release != nil {
			_ = lease.Release(cleanup)
		}
	})
	call, err := lease.Execution.BeginCall(ctx, "attempt-exchange-guard")
	if err != nil {
		t.Fatal(err)
	}
	send := func(path string, header http.Header) e2proxy.Receipt {
		t.Helper()
		request := mustRequest(t, "GET", target.URL+path)
		for name, values := range header {
			request.Header[name] = values
		}
		response, receipt, err := call.Do(ctx, request)
		if err != nil || response == nil || !receipt.RequestWritten {
			t.Fatalf("요청 실패 %s: %+v %v", path, receipt, err)
		}
		response.Body.Close()
		return receipt
	}
	plain := send("/allowed/plain", http.Header{"X-Probe": {"probe " + control}, "X-Note": {"note-value"}})
	echo := send("/allowed/echo", nil)
	closeCtx, done := context.WithTimeout(context.Background(), time.Second)
	defer done()
	_, _ = call.Close(closeCtx)

	dir := filepath.Join(policy.StateDir, E2AttemptExchangesDir)
	if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatal("exchange dir not private", err)
	}
	read := func(r e2proxy.Receipt) E2AttemptExchangeRow {
		t.Helper()
		path := filepath.Join(dir, r.AttemptID+".json")
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatal("exchange file missing or not private", err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(data), control) {
			t.Fatalf("control secret written to %s", filepath.Base(path))
		}
		var row E2AttemptExchangeRow
		if err := json.Unmarshal(data, &row); err != nil || row.AttemptID != r.AttemptID || !row.ResponseShown || row.ResponseBody == nil || row.ResponseHeaders == nil {
			t.Fatalf("exchange row %s: %v", filepath.Base(path), err)
		}
		return row
	}
	header := func(h E2ExchangeHeaders, name string) (string, bool) {
		for _, line := range h.Lines {
			if strings.EqualFold(line.Name, name) {
				return line.Value, true
			}
		}
		return "", false
	}

	row := read(plain)
	if v, ok := header(row.RequestHeaders, "X-Probe"); !ok || v != "[REDACTED]" {
		t.Fatalf("protected request header kept: %q %v", v, ok)
	}
	if v, ok := header(row.RequestHeaders, "X-Note"); !ok || v != "note-value" {
		t.Fatalf("ordinary request header dropped: %q %v", v, ok)
	}
	if v, ok := header(*row.ResponseHeaders, "X-Target"); !ok || v != "target-value" {
		t.Fatalf("target response header dropped: %q %v", v, ok)
	}
	if row.ResponseBody.Text != "owned-by-target" || row.ResponseBody.Withheld != "" {
		t.Fatalf("target response body: %+v", *row.ResponseBody)
	}

	row = read(echo)
	if v, ok := header(*row.ResponseHeaders, "X-Echo"); !ok || v != "[REDACTED]" {
		t.Fatalf("protected response header kept: %q %v", v, ok)
	}
	if row.ResponseBody.Withheld != E2ExchangeWithheldProtected || row.ResponseBody.Text != "" || row.ResponseBody.Size != len("echo "+control) {
		t.Fatalf("protected response body: %+v", *row.ResponseBody)
	}
}
