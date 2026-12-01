//go:build linux

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/server"
)

// fixtureRunBudget은 탐색 옵션 시험의 발급 정책 값이다. 기본 비율(절반)이면 탐색 상한 20으로, 고정 시험 상한(10)을 줄이지 않는다.
var fixtureRunBudget = explorationRunBudget{Requests: 40}

// 탐색 상한 = (N − 확정 몫) × 비율(내림). 셋(탐색·진단·확정)의 합이 N을 넘지 않는다(2026-12-01 사용자 결정, NodeGoat 실제
// 회차에서 탐색이 400건 가운데 396·400건을 써서 진단이 4·0건이었다).
func TestExplorationRequestCapReservesConfirmationThenShares(t *testing.T) {
	for _, tc := range []struct {
		name    string
		run     explorationRunBudget
		percent uint64
		want    uint64
	}{
		{"half of run", explorationRunBudget{Requests: 400}, 50, 200},
		{"confirmation share first", explorationRunBudget{Requests: 400, Confirmation: 100}, 50, 150},
		{"whole rest", explorationRunBudget{Requests: 400, Confirmation: 100}, 100, 300},
		{"floor", explorationRunBudget{Requests: 3}, 50, 1},
		{"nothing left", explorationRunBudget{Requests: 1}, 50, 0},
		{"confirmation takes all", explorationRunBudget{Requests: 8, Confirmation: 8}, 50, 0},
		{"confirmation over run", explorationRunBudget{Requests: 8, Confirmation: 9}, 50, 0},
		{"unknown run budget", explorationRunBudget{}, 50, 0},
		{"zero share", explorationRunBudget{Requests: 400}, 0, 0},
		{"share over limit", explorationRunBudget{Requests: 400}, 101, 0},
	} {
		if got := explorationRequestCap(tc.run, tc.percent); got != tc.want {
			t.Errorf("%s: cap %d, want %d", tc.name, got, tc.want)
		}
	}
	for n := uint64(1); n <= 1000; n++ {
		for _, confirmation := range []uint64{0, n / 4} {
			for _, percent := range []uint64{1, 33, 50, 99, 100} {
				exploration := explorationRequestCap(explorationRunBudget{Requests: n, Confirmation: confirmation}, percent)
				if exploration+confirmation > n {
					t.Fatalf("N=%d confirmation=%d percent=%d: exploration %d leaves no room", n, confirmation, percent, exploration)
				}
				if want := (n - confirmation) * percent / 100; exploration != want {
					t.Fatalf("N=%d confirmation=%d percent=%d: exploration %d, want %d", n, confirmation, percent, exploration, want)
				}
			}
		}
	}
}

// 실행 옵션의 탐색 상한은 발급 정책 N·확정 몫·설치 비율을 따른다. 남는 몫이 없으면 탐색을 열지 않는다.
func TestProductExplorationOptionsLeaveDiagnosisShare(t *testing.T) {
	runtime, loaded, execution, flow := productExplorationFixture(t, "target-owned", "7", 1)
	loaded.profile.Budget.Requests, loaded.productTarget.Target.Requests = 400, 400
	run := explorationRunBudget{Requests: 400, Confirmation: 100}
	options, ok := runtime.productExplorationOptions(loaded, execution, "7", flow, run)
	if !ok || options.Binding.Limits.MaxRequests != 150 || options.Binding.Validate() != nil {
		t.Fatalf("default share: %+v", options.Binding.Limits)
	}
	runtime.product = &productRuntime{exploration: &productExplorationHost{requestSharePercent: 25}}
	options, ok = runtime.productExplorationOptions(loaded, execution, "7", flow, run)
	if !ok || options.Binding.Limits.MaxRequests != 75 {
		t.Fatalf("installed share: %+v", options.Binding.Limits)
	}
	// 설치 칸이 빈 이전 설치는 기본 비율이다.
	runtime.product.exploration = &productExplorationHost{}
	if options, ok = runtime.productExplorationOptions(loaded, execution, "7", flow, run); !ok || options.Binding.Limits.MaxRequests != 150 {
		t.Fatalf("empty installed share: %+v", options.Binding.Limits)
	}
	// 고정 상한이 비율보다 작으면 그대로다.
	loaded.profile.Budget.Requests = 10
	if options, ok = runtime.productExplorationOptions(loaded, execution, "7", flow, run); !ok || options.Binding.Limits.MaxRequests != 10 {
		t.Fatalf("profile cap: %+v", options.Binding.Limits)
	}
	if _, ok = runtime.productExplorationOptions(loaded, execution, "7", flow, explorationRunBudget{Requests: 1}); ok {
		t.Fatal("exploration opened without a share")
	}
	if _, ok = runtime.productExplorationOptions(loaded, execution, "7", flow, explorationRunBudget{}); ok {
		t.Fatal("exploration opened without the issued run budget")
	}
}

// 탐색 단계는 실제로 준 상한을 기록에 남긴다. 탐색을 열지 않으면 상한 없이 none이다.
func TestProductExplorationStageRecordsRequestCap(t *testing.T) {
	runtime, loaded, execution, flow := productExplorationFixture(t, "target-owned", "7", 1)
	runtime.config.RunsDir = t.TempDir()
	stateDir := filepath.Join(runtime.config.RunsDir, execution.Job.ID, "state")
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	read := func() explorationRequestsRecord {
		raw, err := os.ReadFile(filepath.Join(stateDir, explorationRequestsFile))
		var r explorationRequestsRecord
		if err != nil || json.Unmarshal(raw, &r) != nil || !r.valid() {
			t.Fatalf("exploration record: %v %s", err, raw)
		}
		return r
	}
	stage := runtime.productExplorationStage(loaded, execution, "7", flow, explorationRunBudget{Requests: 16})
	if stage == nil {
		t.Fatal("stage not connected")
	}
	if _, err := stage(&server.Server{})(t.Context(), &server.Task{ID: "7"}); err != nil {
		t.Fatal(err)
	}
	if r := read(); r.State != explorationNotRun || r.RequestCap == nil || *r.RequestCap != 8 {
		t.Fatalf("NOT_RUN record without the share: %+v", r)
	}
	if runtime.productExplorationStage(loaded, execution, "7", flow, explorationRunBudget{Requests: 1}) != nil {
		t.Fatal("stage opened without a share")
	}
	if r := read(); r.State != explorationNone || r.RequestCap != nil {
		t.Fatalf("no-exploration record: %+v", r)
	}
	over := explorationKnown(explorationClosed, 9)
	limit := uint64(8)
	over.RequestCap = &limit
	if over.valid() {
		t.Fatal("record accepted more requests than the cap")
	}
}

// 회차 요약은 발급 정책 N·확정 몫, 탐색 상한·쓴 수, 저널에서 센 진단·확정 요청 수를 싣는다.
func TestRunRequestSplitCountsEachPhase(t *testing.T) {
	runsDir, _ := liveRunFixtureWith(t, func(record func(e2proxy.Event)) {
		record(liveEvent("result", "call-a", strings.Repeat("a", 32), 1, "allowed", e2proxy.Complete))
		record(liveEvent("result", "call-b", strings.Repeat("b", 32), 2, "allowed", e2proxy.Complete))
		record(liveEvent("result", "call-c", strings.Repeat("c", 32), 3, "denied", e2proxy.BudgetExhausted))
		// 확정 단계 투영(Host 모드 화면 사본) 한 건은 확정 몫으로 센다.
		confirm := liveEvent("result", "call-e3", strings.Repeat("e", 32), 4, "allowed", e2proxy.Complete)
		confirm.IntentID, confirm.Program, confirm.Method, confirm.RuleRef = 0, e2proxy.ProgramE3Identity, "GET", "e3-rule"
		confirm.E3Audit = &e2proxy.E3Audit{AccountLabel: "tester-a", ResourceType: "book"}
		record(e2proxy.E3ScreenProjection(confirm))
	}, func(p *server.E2HTTPFilePolicy) {
		requests, timeout := uint64(16), int64(160000)
		p.Limits.E3ConfirmationRequests, p.Limits.E3ConfirmationTimeoutMS = &requests, &timeout
	})
	stateDir := filepath.Join(runsDir, liveJob, "state")
	closed := explorationKnown(explorationClosed, 20)
	limit := uint64(24)
	closed.RequestCap = &limit
	recordExplorationStage(stateDir, closed)
	split := runRequestSplit(t.Context(), runsDir, liveJob)
	if split == nil || split.RunRequests != 64 || split.ConfirmationCap != 16 || split.ExplorationCap == nil || *split.ExplorationCap != 24 ||
		split.ExplorationRequests == nil || *split.ExplorationRequests != 20 || split.DiagnosisRequests == nil || *split.DiagnosisRequests != 2 ||
		split.ConfirmationRequests == nil || *split.ConfirmationRequests != 1 {
		t.Fatalf("request split: %+v", split)
	}

	// E②를 잡지 않은 회차(저널·취득 기록 없음)는 진단·확정 0건이다. 탐색 기록이 없으면 탐색 칸은 비운다.
	noJournal, _ := liveRunFixture(t, nil)
	split = runRequestSplit(t.Context(), noJournal, liveJob)
	if split == nil || split.ExplorationCap != nil || split.ExplorationRequests != nil || split.DiagnosisRequests == nil || *split.DiagnosisRequests != 0 ||
		split.ConfirmationRequests == nil || *split.ConfirmationRequests != 0 {
		t.Fatalf("no-journal split: %+v", split)
	}
	if runRequestSplit(t.Context(), t.TempDir(), liveJob) != nil {
		t.Fatal("split invented without an issued policy")
	}
}

// 설치 칸이 비면(이전 설치 포함) 기본 절반을 보호 정책에 적고, 넣은 값은 그대로 둔다. 상한(100%)까지는 받는다.
func TestExplorationRequestShareInstallDefaults(t *testing.T) {
	if p := withExplorationDefaults(productExplorationPolicy{}); p.RequestSharePercent != explorationRequestShareDefault {
		t.Fatalf("empty share default: %d", p.RequestSharePercent)
	}
	if p := withExplorationDefaults(productExplorationPolicy{RequestSharePercent: 30}); p.RequestSharePercent != 30 {
		t.Fatalf("installed share changed: %d", p.RequestSharePercent)
	}
	good := productExplorationPolicy{ControlSocket: "/run/explore-control/control.sock", DirectProxy: "http://explore-boundary:3129", BoundaryCAFile: "/run/explore-ca/ca.pem",
		BoundaryCASHA256: strings.Repeat("a", 64), MCPURL: "http://explore-mcp:8931/mcp", RequestSharePercent: explorationRequestShareMax}
	if good.validate() != nil {
		t.Fatal("whole-share policy rejected")
	}
}
