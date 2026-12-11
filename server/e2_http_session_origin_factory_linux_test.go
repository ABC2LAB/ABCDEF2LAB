//go:build linux

package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/e2proxy"
)

// 실제 실행 공장이 세션 출처 훅을 E②에 붙인다(docs/contracts/session-origin-writes.md): 운영자가 관리자로 진술한 계정의 보호
// 세션을 실은 모델 쓰기는 대상에 닿지 않고 write_admin_session으로 막히며, 일반 계정으로 진술한 같은 세션의 쓰기는 나간다.
func TestE2HTTPFactoryRefusesAdminSessionWrites(t *testing.T) {
	for _, tc := range []struct {
		role string
		want e2proxy.Denial
	}{
		{"admin", e2proxy.DenialWriteAdminSession},
		{"member", ""},
	} {
		t.Run(tc.role, func(t *testing.T) {
			var writes atomic.Int64
			login := (&authLoginTarget{token: "seeded-session-cookie-99aa"}).handler(t)
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/login" {
					login.ServeHTTP(w, r)
					return
				}
				if r.Method == http.MethodPost {
					writes.Add(1)
				}
				io.WriteString(w, "owned")
			}))
			defer target.Close()
			cfg, _, policy := e2HostPolicyFixture(t)
			policy.Rules[0].Origin = target.URL
			policy.Rules[0].Methods = []string{"GET", "POST"}
			policy.Rules = append(policy.Rules, E2HTTPFileRule{Ref: "auth-login", Origin: target.URL, ConnectIP: "127.0.0.1", PathPrefix: "/login", PathScopeRef: "auth-login", Methods: []string{"POST"}, Purpose: e2proxy.PurposeAuthPrep})
			policy.HeaderMode = e2proxy.HeaderTestAccountPassthrough
			auth := cookieAuth(E2HTTPFileAuthAccount{Label: "tester-a", Role: tc.role, Credential: authCredentialPin(t, cfg.AuthorityRoot, "tester-a.json", "tester@owned.test", "seeded-pass-88ff")})
			policy.Auth = &auth
			raw, err := json.Marshal(policy)
			if err != nil || os.WriteFile(cfg.PolicyFile, raw, 0o600) != nil {
				t.Fatal("합성 정책 준비 실패")
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			options, err := LoadE2HTTPRuntimeOptions(ctx, E2HTTPFileOptions{PolicyFile: cfg.PolicyFile, Authority: &e2HTTPPolicyAuthorityFixture{ctx: ctx}, Supervisor: &e2HTTPSupervisorFixture{}})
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
			if lease.AccountAuth["tester-a"] != E2HTTPAuthAuthenticated || len(lease.Sessions) != 1 {
				t.Fatalf("인증 준비 결과=%v 세션=%d", lease.AccountAuth, len(lease.Sessions))
			}
			call, err := lease.Execution.BeginCall(ctx, "model-write")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				cleanup, done := context.WithTimeout(context.Background(), time.Second)
				defer done()
				_, _ = call.Close(cleanup)
			})
			request, _ := http.NewRequest("POST", target.URL+"/items", nil)
			for key, values := range lease.Sessions["tester-a"] {
				request.Header[key] = append([]string(nil), values...)
			}
			response, receipt, _ := call.Do(ctx, request)
			if response != nil {
				response.Body.Close()
			}
			if tc.want == "" {
				if receipt.Reason != e2proxy.Complete || writes.Load() != 1 {
					t.Fatalf("일반 계정 쓰기가 나가지 않음: %+v 수신=%d", receipt, writes.Load())
				}
				return
			}
			if receipt.Reason != e2proxy.PolicyDenied || receipt.DenialDetail != tc.want || writes.Load() != 0 {
				t.Fatalf("관리자 세션 쓰기: %+v 수신=%d", receipt, writes.Load())
			}
		})
	}
}
