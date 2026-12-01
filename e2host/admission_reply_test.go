package e2host

import (
	"bufio"
	"context"
	"errors"
	"net"
	"path/filepath"
	"testing"
	"time"
)

// QueryAdmission은 status 응답 칸만 받는다. 근거 조회 거절 표시(not_ready·limit)나 앞뒤가 안 맞는 상태가 붙은 응답은
// 열 수 있다는 답으로 읽지 않고 ErrUnavailable로 둔다(#1046 재상 봇 P3: 충돌 풀이 때 더한 not_ready·limit 거부를 고정).
func TestQueryAdmissionRejectsMalformedStatusReplies(t *testing.T) {
	for name, tc := range map[string]struct {
		line string
		want AdmissionStatus
		ok   bool
	}{
		// 가짜 Host가 제대로 답하면 그대로 읽는다(아래 거부가 가짜 Host 탓이 아님을 보이는 대조).
		"well_formed":           {`{"ok":true,"status":{"active_runs":0,"open_allowed":true,"recovery_required":false}}`, AdmissionStatus{OpenAllowed: true}, true},
		"with_not_ready":        {`{"ok":true,"not_ready":true,"status":{"active_runs":0,"open_allowed":true,"recovery_required":false}}`, AdmissionStatus{}, false},
		"with_limit":            {`{"ok":true,"limit":true,"status":{"active_runs":0,"open_allowed":true,"recovery_required":false}}`, AdmissionStatus{}, false},
		"without_status":        {`{"ok":true}`, AdmissionStatus{}, false},
		"open_and_recovery":     {`{"ok":true,"status":{"active_runs":0,"open_allowed":true,"recovery_required":true}}`, AdmissionStatus{}, false},
		"open_with_active_runs": {`{"ok":true,"status":{"active_runs":1,"open_allowed":true,"recovery_required":false}}`, AdmissionStatus{}, false},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "status.sock")
			listener, err := net.Listen("unix", path)
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			go func() {
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				defer conn.Close()
				var request message
				if decodeLine(bufio.NewReader(conn), &request) != nil || request.Operation != "status" {
					return
				}
				_, _ = conn.Write([]byte(tc.line + "\n"))
			}()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			got, err := QueryAdmission(ctx, path)
			if tc.ok {
				if err != nil || got != tc.want {
					t.Fatalf("정상 status 응답을 못 읽음: %+v, %v", got, err)
				}
				return
			}
			if !errors.Is(err, ErrUnavailable) || got != (AdmissionStatus{}) {
				t.Fatalf("계약 밖 status 응답을 받음: %+v, %v", got, err)
			}
		})
	}
}
