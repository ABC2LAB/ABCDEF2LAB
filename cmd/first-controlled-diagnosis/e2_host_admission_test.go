package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2host"
)

func swapE2HostAdmission(t *testing.T, fn func(context.Context, string) (e2host.AdmissionStatus, error)) {
	t.Helper()
	old := queryE2HostAdmission
	queryE2HostAdmission = fn
	t.Cleanup(func() { queryE2HostAdmission = old })
}

// 감사 Host 상태별 시작 거절 사유. 열린 기록이 남았으면 'E② 복구 필요', 묻지 못했거나 다른 실행이 Host를 쥐고 있으면
// 'E② Host 사용 불가', 열 수 있으면 거절하지 않는다. Host를 쓰지 않는 실행(소켓 없음)은 묻지 않는다.
func TestE2HostAdmissionReason(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status e2host.AdmissionStatus
		err    error
		want   string
	}{
		{"open allowed", e2host.AdmissionStatus{OpenAllowed: true}, nil, ""},
		{"recovery required", e2host.AdmissionStatus{RecoveryRequired: true}, nil, diagnosisprep.BusyE2HostRecoveryRequired},
		{"active run", e2host.AdmissionStatus{ActiveRuns: 1}, nil, diagnosisprep.BusyE2HostUnavailable},
		{"query failed", e2host.AdmissionStatus{}, e2host.ErrUnavailable, diagnosisprep.BusyE2HostUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var asked string
			swapE2HostAdmission(t, func(ctx context.Context, socket string) (e2host.AdmissionStatus, error) {
				if _, ok := ctx.Deadline(); !ok {
					return e2host.AdmissionStatus{}, errors.New("no deadline")
				}
				asked = socket
				return tc.status, tc.err
			})
			if got := e2HostAdmissionReason(t.Context(), "/run/e2-host/audit.sock"); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
			if asked != "/run/e2-host/audit.sock" {
				t.Fatal("Host 소켓을 묻지 않음", asked)
			}
			if tc.want != "" && !diagnosisprep.ValidBusyReason(tc.want) {
				t.Fatal("닫힌 목록에 없는 사유", tc.want)
			}
		})
	}
	swapE2HostAdmission(t, func(context.Context, string) (e2host.AdmissionStatus, error) {
		t.Fatal("Host 없는 실행인데 물음")
		return e2host.AdmissionStatus{}, nil
	})
	if got := e2HostAdmissionReason(t.Context(), ""); got != "" {
		t.Fatal("Host 없는 실행 거절", got)
	}
}

// 해제 상태의 "E② 복구 남음"은 제품 설치이고 Host 소켓이 있을 때만 묻고, 묻지 못하면 거짓이다.
func TestE2HostRecoveryRequiredForRelease(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "audit.sock")
	old := productE2HostSocket
	productE2HostSocket = socket
	t.Cleanup(func() { productE2HostSocket = old })
	status, err := e2host.AdmissionStatus{RecoveryRequired: true}, error(nil)
	swapE2HostAdmission(t, func(context.Context, string) (e2host.AdmissionStatus, error) { return status, err })
	product := &urlPreparationRuntime{product: &productRuntime{}}
	if product.E2HostRecoveryRequired(t.Context()) {
		t.Fatal("소켓이 없는데 복구 남음")
	}
	if err := os.WriteFile(socket, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if !product.E2HostRecoveryRequired(t.Context()) {
		t.Fatal("Host 복구 남음을 싣지 않음")
	}
	if (&urlPreparationRuntime{}).E2HostRecoveryRequired(t.Context()) {
		t.Fatal("제품 설치가 아닌데 복구 남음")
	}
	err = e2host.ErrUnavailable
	if product.E2HostRecoveryRequired(t.Context()) {
		t.Fatal("묻지 못했는데 복구 남음")
	}
	status, err = e2host.AdmissionStatus{OpenAllowed: true}, nil
	if product.E2HostRecoveryRequired(t.Context()) {
		t.Fatal("열 수 있는데 복구 남음")
	}
}
