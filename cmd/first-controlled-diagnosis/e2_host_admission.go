package main

import (
	"context"
	"log"
	"os"
	"time"

	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2host"
)

// e2HostAdmissionTimeout은 회차 시작 전 E② 감사 Host에 새 실행을 열 수 있는지 묻는 시간 상한이다. Host는 남은 저널을
// 검증해 답한다. 준비 서비스는 이 동안 명령 잠금을 쥐므로(시작 검사의 다른 예산 조회와 같음) 길게 두지 않는다.
const e2HostAdmissionTimeout = 10 * time.Second

// e2HostRecoveryCheckTimeout은 멈춘 작업 해제 상태·결과에 "E② 복구 남음"을 싣기 위해 묻는 시간 상한이다. 표시용이라
// 시작 검사보다 짧다(못 받으면 칸을 비운다).
const e2HostRecoveryCheckTimeout = 5 * time.Second

// queryE2HostAdmission은 감사 Host 상태 조회다(시험이 바꾼다).
var queryE2HostAdmission = e2host.QueryAdmission

// E2HostAdmission은 새 회차가 쓸 E② 감사 Host가 지금 새 실행을 열 수 있는지 본다(diagnosisprep.E2HostAdmission).
// 이전 회차의 열린 기록이 남아 있으면 e2_host_recovery_required, 묻지 못했거나 다른 실행이 Host를 쥐고 있으면
// e2_host_unavailable이다. Host를 쓰지 않는 실행(감사 Host 소켓 없음)과 프로필을 읽지 못한 경우는 여기서 막지 않는다
// (프로필 오류는 실행 준비가 지금처럼 다룬다). 2026-12-01 VAmPI 4·5회차는 Host가 막힌 채 시작해 탐색 비용만 쓰고
// 진단 첫 의도에서 e2_http_host_unavailable로 끝났다.
func (b *urlPreparationRuntime) E2HostAdmission(ctx context.Context, e diagnosisprep.Execution) string {
	if b == nil || ctx == nil {
		return ""
	}
	l, err := b.load(e.Principal, e.Job.Input)
	if err != nil {
		return ""
	}
	socket := l.launch.E2HostSocket
	l.clearMaterials()
	return e2HostAdmissionReason(ctx, socket)
}

// e2HostAdmissionReason은 감사 Host 소켓에 새 실행을 열 수 있는지 묻고 시작 거절 사유를 고른다. 소켓이 없으면(Host를
// 쓰지 않는 실행) 막지 않는다.
func e2HostAdmissionReason(ctx context.Context, socket string) string {
	if socket == "" {
		return ""
	}
	call, cancel := context.WithTimeout(ctx, e2HostAdmissionTimeout)
	defer cancel()
	status, err := queryE2HostAdmission(call, socket)
	switch {
	case err != nil:
		log.Print("[e2-host] 회차 시작 전 감사 Host 상태를 확인하지 못함")
		return diagnosisprep.BusyE2HostUnavailable
	case status.RecoveryRequired:
		return diagnosisprep.BusyE2HostRecoveryRequired
	case !status.OpenAllowed:
		return diagnosisprep.BusyE2HostUnavailable
	}
	return ""
}

// productE2HostSocket은 제품 설치의 E② 감사 Host 소켓이다(시험이 바꾼다). 제품 설치는 모델 프로필마다 같은 소켓을 쓴다.
var productE2HostSocket = e2host.ProductSocketPath

// E2HostRecoveryRequired는 멈춘 작업 해제 상태·결과에 싣는 "E② 복구 남음"이다(diagnosisprep.E2HostRecoveryReporter).
// 제품 설치이고 감사 Host 소켓이 있을 때만 묻는다. 묻지 못하면 거짓이다(모르는 것을 복구 필요로 보이지 않는다).
func (b *urlPreparationRuntime) E2HostRecoveryRequired(ctx context.Context) bool {
	if b == nil || ctx == nil || b.product == nil {
		return false
	}
	if _, err := os.Stat(productE2HostSocket); err != nil {
		return false
	}
	call, cancel := context.WithTimeout(ctx, e2HostRecoveryCheckTimeout)
	defer cancel()
	status, err := queryE2HostAdmission(call, productE2HostSocket)
	return err == nil && status.RecoveryRequired
}
