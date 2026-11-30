//go:build linux

package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"testing"
)

// B2: 결과를 저장하고 자원을 닫은 회차는 보고서 조회를 열지 못해도 마감 오류가 아니다. 진단 서비스는 Close 오류를
// unknown(closure_unconfirmed)으로 싣기 때문에, 조회 장애가 저장된 결과를 덮지 않아야 한다. 실패는 진단 로그
// report_service 단계에 남고, 보고서는 다음 조회 때 다시 연다(맵에 남기지 않음).
func TestURLClosureReportOpenFailureKeepsStoredOutcome(t *testing.T) {
	for _, tc := range []struct {
		name      string
		stored    bool
		openErr   error
		wantOpens int
	}{
		{"report-open-failed", true, errPreparation, 1},
		{"report-opened", true, nil, 1},
		{"result-not-stored", false, nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if err := os.Chmod(root, 0700); err != nil {
				t.Fatal(err)
			}
			ctx, d, err := beginLaunchDiagnostics(t.Context(), launchConfig{DataDir: root}, "preparation", 42, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			opened := &savedReportService{handler: http.NotFoundHandler(), close: func() error { return nil }}
			opens := 0
			backend := &urlPreparationRuntime{
				ctx:      t.Context(),
				live:     map[string]*urlLiveHandler{},
				recovery: map[string]*urlGatewayRunner{},
				reports:  map[string]*savedReportService{},
				openReport: func(context.Context, *urlLoadedProfile, int64) (*savedReportService, error) {
					opens++
					if tc.openErr != nil {
						return nil, tc.openErr
					}
					return opened, nil
				},
			}
			runner := &urlGatewayRunner{
				backend: backend,
				taskID:  "42",
				launch:  &launchedDiagnosis{runtime: &savedRunRuntime{closed: true}},
				persist: func(context.Context, error, bool) (bool, error) { return tc.stored, nil },
			}
			closure, err := runner.Close(ctx)
			code := 0
			d.finish(&code)
			if err != nil || !closure.DrainComplete || closure.ResultReady != tc.stored || opens != tc.wantOpens {
				t.Fatalf("closure drain=%v ready=%v err=%v opens=%d", closure.DrainComplete, closure.ResultReady, err, opens)
			}
			wantReport := tc.stored && tc.openErr == nil
			if got := backend.reports["42"]; (got == opened) != wantReport || (got == nil) == wantReport {
				t.Fatalf("report attached %v, want %v", got != nil, wantReport)
			}
			var rows []string
			for _, row := range diagnosticRows(t, root) {
				if row.Component == "cli" && row.Stage == "report_service" {
					rows = append(rows, row.Event+"/"+row.Status+"/"+row.ReasonCode)
				}
			}
			if tc.openErr != nil {
				if len(rows) != 1 || rows[0] != "stage_finished/failed/report_service_failed" {
					t.Fatalf("report_service rows %v", rows)
				}
			} else if len(rows) != 0 {
				t.Fatalf("unexpected report_service rows %v", rows)
			}
		})
	}
}
