package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2export"
	"github.com/Autumn-27/artex/server"
	"time"
)

func ptr[T any](v T) *T { return &v }

// runtime_limits가 없으면 설치 기본값이다(C32 결정안 §8: 원본 ARTEX·공식 평가 정책 값 근거, 측정 전 기본값 고정 원칙은 §7에서
// 철회). 안전 통제가 아닌 상한(Bash 호출·턴·라운드·Worker 시간)이 요청 예산·실행 시간·동시성·모델 예산보다 먼저 걸리지
// 않게 둔다. 본문 상한은 C16 결정안 3대로 공식 평가 정책 템플릿과 같은 16MiB다.
func TestProductPolicyBoundsDefaults(t *testing.T) {
	product, ok := productPolicyBounds(productInstallInput{})
	want := server.E2HTTPFilePolicy{MaxRequests: 400, Limits: server.E2HTTPFileLimits{MaxAttempts: 400, MaxCalls: 1000, MaxConcurrent: 16, MaxBodyBytes: 16 << 20, RequestTimeoutMS: 60000, CallTimeoutMS: 600000, MaxDenials: 16, MaxTransient: 4, MaxUnknown: 1, MaxUnansweredCalls: 3},
		Proxy:   server.E2HTTPFileProxy{HeaderTimeoutMS: 1000, RequestTimeoutMS: 60000, MaxHeaderBytes: 32768, MaxConnections: 16},
		Runtime: server.E2HTTPFileRuntime{MaxWorkerTurns: 1000, MaxToolCalls: 1000, WorkerTimeoutMS: 1200000, MaxPlannerRounds: 100, MaxIntentRuns: 1, DrainTimeoutMS: 10000, OutputLimit: 32768}}
	if !ok || product.MaxRequests != want.MaxRequests || product.Limits != want.Limits || product.Proxy != want.Proxy || product.Runtime != want.Runtime {
		t.Fatalf("product defaults: %d %+v %+v %+v", product.MaxRequests, product.Limits, product.Proxy, product.Runtime)
	}
	// 워크플로 모드는 응답 크기만 워크플로 칸을 따르고 나머지는 제품 모드와 같다.
	flow := productInstallInput{TargetPolicy: productTargetPolicy{Workflow: &diagnosisflow.Limits{MaxResponseBytes: 65536}}}
	workflow, ok := productPolicyBounds(flow)
	wantFlow := want
	wantFlow.Limits.MaxBodyBytes, wantFlow.Runtime.OutputLimit = 65536, 65536+8192
	if !ok || workflow.Limits != wantFlow.Limits || workflow.Proxy != wantFlow.Proxy || workflow.Runtime != wantFlow.Runtime {
		t.Fatalf("workflow defaults: %+v %+v %+v", workflow.Limits, workflow.Proxy, workflow.Runtime)
	}
	// 송신 시도 상한과 정책 요청 상한은 대상 정책의 회차 요청 상한을 따른다(시도 상한이 요청 예산보다 먼저 걸리지 않게).
	for _, requests := range []int64{1, 400, 1000} {
		p, ok := productPolicyBounds(productInstallInput{TargetPolicy: productTargetPolicy{MaxRequests: requests}})
		if !ok || p.MaxRequests != uint64(requests) || p.Limits.MaxAttempts != uint64(requests) {
			t.Fatalf("requests %d: policy %d attempts %d", requests, p.MaxRequests, p.Limits.MaxAttempts)
		}
	}
}

// 설치 회차 예산의 대상 요청은 모드와 상관없이 대상 정책 상한이다. 예전에는 일반 HTTP 모드가 4로 고정돼, 대상을 더 큰
// 요청 수로 등록하면 회차 불러오기의 총량 검사(urlBudgetWithin)를 넘었다.
func TestProductRunBudgetFollowsTargetPolicy(t *testing.T) {
	for _, tc := range []struct {
		policy productTargetPolicy
		want   int64
	}{
		{productTargetPolicy{}, 400},
		{productTargetPolicy{MaxRequests: 700}, 700},
		{productTargetPolicy{MaxRequests: 700, Workflow: &diagnosisflow.Limits{MaxResponseBytes: 65536}}, 700},
	} {
		b := productRunBudget(tc.policy, 128, 4096, 1800)
		if b.Requests != tc.want || b.ModelRequests != 200 || b.InputTokens != 200*128*1024 || b.OutputTokens != 200*4096 || b.DurationSeconds != 1800 {
			t.Fatalf("budget for %+v: %+v", tc.policy, b)
		}
		registered := diagnosisprep.Budget{Requests: tc.want, ModelRequests: 1, InputTokens: 1, OutputTokens: 1, DurationSeconds: 1}
		if !urlBudgetWithin(registered, b) {
			t.Fatalf("registration at the target policy limit exceeds the run budget: %+v", b)
		}
	}
	if withTargetPolicyDefaults(productTargetPolicy{}).MaxRequests != 400 || withTargetPolicyDefaults(productTargetPolicy{Workflow: &diagnosisflow.Limits{}}).MaxRequests != 400 {
		t.Fatal("target policy default request limit")
	}
}

// 프록시 연결 수가 동시 송신 수보다 작으면 동시 송신 상한을 쓸 수 없어 설치를 거부한다. 같으면 받는다.
func TestProductPolicyTemplateProxyConnectionsCoverConcurrency(t *testing.T) {
	p, ok := productPolicyBounds(productInstallInput{})
	if !ok || p.Proxy.MaxConnections < p.Limits.MaxConcurrent {
		t.Fatalf("defaults: connections %d concurrent %d", p.Proxy.MaxConnections, p.Limits.MaxConcurrent)
	}
	p.Proxy.MaxConnections = p.Limits.MaxConcurrent - 1
	if validProductPolicyTemplate(p) {
		t.Fatal("proxy connections below concurrent sends accepted")
	}
	p.Proxy.MaxConnections = p.Limits.MaxConcurrent
	if !validProductPolicyTemplate(p) {
		t.Fatal("proxy connections equal to concurrent sends rejected")
	}
}

// 고른 모드의 칸만 덮어쓰고, 요청 시간은 E② 한도와 프록시에, 호출 수는 E② 호출 상한과 Worker 도구 호출 상한에 같이 들어간다.
func TestProductPolicyBoundsAppliesSelectedMode(t *testing.T) {
	limits := &productRuntimeLimits{
		Product:  &productRuntimeLimitSet{RequestTimeoutMS: ptr(int64(20000)), CallTimeoutMS: ptr(int64(40000)), MaxCalls: ptr(32), MaxAttempts: ptr(uint64(64)), WorkerTurns: ptr(20), WorkerTimeoutMS: ptr(int64(120000)), PlannerRounds: ptr(uint64(10)), IntentRuns: ptr(uint64(2))},
		Workflow: &productRuntimeLimitSet{WorkerTurns: ptr(30)},
	}
	p, ok := productPolicyBounds(productInstallInput{RuntimeLimits: limits})
	if !ok || p.Limits.RequestTimeoutMS != 20000 || p.Proxy.RequestTimeoutMS != 20000 || p.Limits.CallTimeoutMS != 40000 || p.Limits.MaxCalls != 32 || p.Runtime.MaxToolCalls != 32 ||
		p.Limits.MaxAttempts != 64 || p.Runtime.MaxWorkerTurns != 20 || p.Runtime.WorkerTimeoutMS != 120000 || p.Runtime.MaxPlannerRounds != 10 || p.Runtime.MaxIntentRuns != 2 {
		t.Fatalf("product overrides: %+v %+v %+v", p.Limits, p.Proxy, p.Runtime)
	}
	w, ok := productPolicyBounds(productInstallInput{RuntimeLimits: limits, TargetPolicy: productTargetPolicy{Workflow: &diagnosisflow.Limits{MaxResponseBytes: 65536}}})
	if !ok || w.Runtime.MaxWorkerTurns != 30 || w.Limits.RequestTimeoutMS != 60000 || w.Limits.MaxCalls != 1000 {
		t.Fatalf("workflow mode took product overrides: %+v %+v", w.Limits, w.Runtime)
	}
}

// 워크플로 모드의 request_timeout_ms는 E② 요청 시간만 바꾼다. 프록시는 운영자 확인을 기다리는 동안 요청을 쥐고
// 있어야 해서 워크플로 값(60초)을 그대로 둔다(#445 재상 지적).
func TestProductPolicyBoundsWorkflowRequestTimeoutKeepsProxy(t *testing.T) {
	limits := &productRuntimeLimits{Workflow: &productRuntimeLimitSet{RequestTimeoutMS: ptr(int64(10000))}}
	w, ok := productPolicyBounds(productInstallInput{RuntimeLimits: limits, TargetPolicy: productTargetPolicy{Workflow: &diagnosisflow.Limits{MaxResponseBytes: 65536}}})
	if !ok || w.Limits.RequestTimeoutMS != 10000 || w.Proxy.RequestTimeoutMS != 60000 {
		t.Fatalf("workflow request timeout: limits=%d proxy=%d", w.Limits.RequestTimeoutMS, w.Proxy.RequestTimeoutMS)
	}
}

// 응답 전달 상한·검사 상한은 E② 정책에 들어가고, 상한 사이 조건을 어기면 설치를 거부한다(C16 결정안 3).
func TestProductPolicyBoundsResponseLimits(t *testing.T) {
	limits := &productRuntimeLimits{Product: &productRuntimeLimitSet{MaxResponseBodyBytes: ptr(int64(32 << 20)), MaxResponseScanBytes: ptr(int64(33 << 20))}}
	p, ok := productPolicyBounds(productInstallInput{RuntimeLimits: limits})
	if !ok || p.Limits.MaxResponseBodyBytes != 32<<20 || p.Limits.MaxResponseScanBytes != 33<<20 || p.Limits.MaxBodyBytes != 16<<20 {
		t.Fatalf("response limits: %+v ok=%v", p.Limits, ok)
	}
	for name, set := range map[string]*productRuntimeLimitSet{
		"scan below response": {MaxResponseBodyBytes: ptr(int64(32 << 20)), MaxResponseScanBytes: ptr(int64(1 << 20))},
		"zero response":       {MaxResponseBodyBytes: ptr(int64(0))},
		"response over cap":   {MaxResponseBodyBytes: ptr(int64(1 << 40))},
	} {
		if _, ok := productPolicyBounds(productInstallInput{RuntimeLimits: &productRuntimeLimits{Product: set}}); ok {
			t.Errorf("%s accepted", name)
		}
	}
	// 워크플로 모드는 대상 정책의 max_response_bytes를 넘겨 받지 않는다.
	flow := productTargetPolicy{Workflow: &diagnosisflow.Limits{MaxResponseBytes: 65536}}
	if w, ok := productPolicyBounds(productInstallInput{TargetPolicy: flow, RuntimeLimits: &productRuntimeLimits{Workflow: &productRuntimeLimitSet{MaxResponseBodyBytes: ptr(int64(32768))}}}); !ok || w.Limits.MaxResponseBodyBytes != 32768 {
		t.Fatalf("workflow response limit within target policy: %+v ok=%v", w.Limits, ok)
	}
	if _, ok := productPolicyBounds(productInstallInput{TargetPolicy: flow, RuntimeLimits: &productRuntimeLimits{Workflow: &productRuntimeLimitSet{MaxResponseBodyBytes: ptr(int64(65537))}}}); ok {
		t.Fatal("workflow response limit above the target policy accepted")
	}
}

// Planner 라운드는 기본값(100)보다 크게 코드 상한까지 설치 입력으로 올릴 수 있다(2026-12-14, 비교표 crAPI가 실행 시간
// 7200초 전에 라운드 101로 마감됨). 받은 값은 E② 정책 지문 검사도 통과한다.
func TestProductPolicyBoundsPlannerRoundsAboveDefault(t *testing.T) {
	for _, rounds := range []uint64{productPlannerRounds + 1, e2export.MaxPlannerRoundsLimit} {
		set := &productRuntimeLimitSet{PlannerRounds: ptr(rounds)}
		// 새 설치는 탐색 흐름(workflow 칸)만 받는다(결정안 §10). 옛 제품 모드 칸도 같은 검사를 지난다.
		workflow, okWorkflow := productPolicyBounds(productInstallInput{RuntimeLimits: &productRuntimeLimits{Workflow: set},
			TargetPolicy: productTargetPolicy{Workflow: &diagnosisflow.Limits{MaxResponseBytes: 65536}}})
		product, okProduct := productPolicyBounds(productInstallInput{RuntimeLimits: &productRuntimeLimits{Product: set}})
		if !okWorkflow || workflow.Runtime.MaxPlannerRounds != rounds || !okProduct || product.Runtime.MaxPlannerRounds != rounds {
			t.Fatalf("planner rounds %d rejected or changed: workflow=%v/%d product=%v/%d", rounds, okWorkflow, workflow.Runtime.MaxPlannerRounds, okProduct, product.Runtime.MaxPlannerRounds)
		}
	}
	over := &productRuntimeLimitSet{PlannerRounds: ptr(uint64(e2export.MaxPlannerRoundsLimit + 1))}
	if _, ok := productPolicyBounds(productInstallInput{RuntimeLimits: &productRuntimeLimits{Workflow: over},
		TargetPolicy: productTargetPolicy{Workflow: &diagnosisflow.Limits{MaxResponseBytes: 65536}}}); ok {
		t.Fatal("workflow planner rounds over the code limit accepted")
	}
}

// 지금 코드의 검사 상한 밖이거나 0 이하이면 설치를 거부한다(잘라서 받지 않는다).
func TestProductPolicyBoundsRejectsOutOfRange(t *testing.T) {
	for name, set := range map[string]*productRuntimeLimitSet{
		"worker-turns-over":    {WorkerTurns: ptr(1001)},
		"planner-rounds-over":  {PlannerRounds: ptr(uint64(e2export.MaxPlannerRoundsLimit + 1))},
		"intent-runs-over":     {IntentRuns: ptr(uint64(11))},
		"worker-timeout-over":  {WorkerTimeoutMS: ptr(int64(3600001))},
		"request-timeout-over": {RequestTimeoutMS: ptr(int64(60001))},
		"max-calls-over":       {MaxCalls: ptr(1001)},
		"zero-turns":           {WorkerTurns: ptr(0)},
		"negative-timeout":     {RequestTimeoutMS: ptr(int64(-1))},
		"zero-rounds":          {PlannerRounds: ptr(uint64(0))},
		"zero-calls":           {MaxCalls: ptr(0)},
		// 밀리초 → Duration 곱셈이 넘쳐 짧은 시간(약 10초·60초)으로 도는 값(#445 이동찬 재현값).
		"call-timeout-overflow":   {CallTimeoutMS: ptr(int64(18446744083710))},
		"worker-timeout-overflow": {WorkerTimeoutMS: ptr(int64(18446744133710))},
		"call-timeout-max-int":    {CallTimeoutMS: ptr(int64(math.MaxInt64))},
	} {
		if _, ok := productPolicyBounds(productInstallInput{RuntimeLimits: &productRuntimeLimits{Product: set}}); ok {
			t.Fatalf("%s accepted", name)
		}
	}
}

// 설치 입력의 runtime_limits는 닫힌 형식이다. 모르는 칸·null은 거부한다.
func TestProductInstallInputRuntimeLimitsStrict(t *testing.T) {
	base := `{"format":"abc2lab.product-install/v2","runtime_limits":%s}`
	for _, block := range []string{`{"product":{"worker_turns":12}}`, `{}`, `{"workflow":{"run_seconds":300}}`, `{"product":{"model_concurrency":2}}`, `{"workflow":{"planner_turns_per_plan":40,"planner_seconds_per_plan":300}}`, `{"product":{"status_read_retries":3}}`} {
		var c productInstallInput
		if decodeLaunchJSON([]byte(fmt.Sprintf(base, block)), &c) != nil {
			t.Fatalf("valid block rejected: %s", block)
		}
	}
	for _, block := range []string{`{"product":{"max_workers":3}}`, `{"product":null}`, `{"other":{}}`, `{"product":{"worker_turns":"12"}}`, `{"product":{"model_requests":30}}`, `{"product":{"run_seconds":1.5}}`} {
		var c productInstallInput
		if decodeLaunchJSON([]byte(fmt.Sprintf(base, block)), &c) == nil {
			t.Fatalf("invalid block accepted: %s", block)
		}
	}
}

// run_seconds: 없으면 지금 기본값(제품 180초·워크플로 1800초), 고른 모드의 칸만 쓰고, 1 이상 urlMaxRunSeconds 이하만
// 받는다(C32 2단계). model_requests는 로컬 모델 상한이 코드에 없어 아직 칸을 열지 않는다(결정안 2-4).
func TestProductRunSecondsFor(t *testing.T) {
	for _, tc := range []struct {
		name     string
		limits   *productRuntimeLimits
		workflow bool
		want     int64
		ok       bool
	}{
		{"product-default", nil, false, 1800, true},
		{"workflow-default", nil, true, 1800, true},
		{"product-set", &productRuntimeLimits{Product: &productRuntimeLimitSet{RunSeconds: ptr(int64(300))}}, false, 300, true},
		{"workflow-ignores-product", &productRuntimeLimits{Product: &productRuntimeLimitSet{RunSeconds: ptr(int64(300))}}, true, 1800, true},
		{"workflow-set", &productRuntimeLimits{Workflow: &productRuntimeLimitSet{RunSeconds: ptr(int64(120))}}, true, 120, true},
		{"at-limit", &productRuntimeLimits{Product: &productRuntimeLimitSet{RunSeconds: ptr(int64(urlMaxRunSeconds))}}, false, urlMaxRunSeconds, true},
		{"over-limit", &productRuntimeLimits{Product: &productRuntimeLimitSet{RunSeconds: ptr(int64(urlMaxRunSeconds + 1))}}, false, 0, false},
		// 코드 상한 값 자체를 고정한다(C32, 2026-11-14 600초에서 3600초로, 2026-12-11 7200초로 올림).
		{"hour", &productRuntimeLimits{Workflow: &productRuntimeLimitSet{RunSeconds: ptr(int64(3600))}}, true, 3600, true},
		{"over-hour", &productRuntimeLimits{Workflow: &productRuntimeLimitSet{RunSeconds: ptr(int64(3601))}}, true, 3601, true},
		{"two-hours", &productRuntimeLimits{Workflow: &productRuntimeLimitSet{RunSeconds: ptr(int64(7200))}}, true, 7200, true},
		{"over-two-hours", &productRuntimeLimits{Workflow: &productRuntimeLimitSet{RunSeconds: ptr(int64(7201))}}, true, 0, false},
		{"zero", &productRuntimeLimits{Workflow: &productRuntimeLimitSet{RunSeconds: ptr(int64(0))}}, true, 0, false},
		{"negative", &productRuntimeLimits{Product: &productRuntimeLimitSet{RunSeconds: ptr(int64(-1))}}, false, 0, false},
	} {
		got, ok := productRunSecondsFor(tc.limits, tc.workflow)
		if ok != tc.ok || ok && got != tc.want {
			t.Fatalf("%s: seconds=%d ok=%v", tc.name, got, ok)
		}
	}
}

// model_concurrency: 없으면 1, 로컬 모델이 설치에 있으면 1만, OpenRouter만이면 승인 max_concurrent 이하만 받는다(C32).
func TestProductModelConcurrencyFor(t *testing.T) {
	set := func(n int) *productRuntimeLimits {
		return &productRuntimeLimits{Product: &productRuntimeLimitSet{ModelConcurrency: ptr(n)}}
	}
	for _, tc := range []struct {
		name          string
		limits        *productRuntimeLimits
		workflow      bool
		local         bool
		openRouterMax int64
		want          int
		ok            bool
	}{
		{"default-local", nil, false, true, 0, 1, true},
		// OpenRouter launch 기본값은 Worker 3 + Planner 1이고 승인 max_concurrent를 넘지 않는다(설치 결정안 §9).
		{"default-openrouter", nil, false, false, 16, 4, true},
		{"default-openrouter-workflow", nil, true, false, 16, 4, true},
		{"default-openrouter-capped", nil, false, false, 2, 2, true},
		{"default-openrouter-unread", nil, false, false, 0, 1, true},
		{"default-mixed-local-launch", nil, false, true, 16, 1, true},
		{"openrouter-within", set(3), false, false, 4, 3, true},
		{"openrouter-over", set(5), false, false, 4, 0, false},
		{"local-wide", set(2), false, true, 0, 0, false},
		{"mixed-install-wide", set(2), false, true, 4, 0, false},
		{"zero", set(0), false, false, 4, 0, false},
		{"workflow-ignores-product", set(3), true, true, 0, 1, true},
	} {
		got, ok := productModelConcurrencyFor(tc.limits, tc.workflow, tc.local, tc.openRouterMax)
		if ok != tc.ok || ok && got != tc.want {
			t.Fatalf("%s: %d %v", tc.name, got, ok)
		}
	}
}

// planner_turns_per_plan·planner_seconds_per_plan(C26·C32 5단계): 없으면 0(agent 기본값), 고른 모드의 칸만 쓰고,
// 1 이상 코드 상한(1000턴·3600초) 이하만 받는다.
func TestProductPlannerLimitsFor(t *testing.T) {
	set := func(turns *int, seconds *int64) *productRuntimeLimits {
		return &productRuntimeLimits{Product: &productRuntimeLimitSet{PlannerTurnsPerPlan: turns, PlannerSecondsPerPlan: seconds}}
	}
	for _, tc := range []struct {
		name     string
		limits   *productRuntimeLimits
		workflow bool
		turns    int
		seconds  int64
		ok       bool
	}{
		{"default", nil, false, 0, 0, true},
		{"set", set(ptr(40), ptr(int64(300))), false, 40, 300, true},
		{"turns-only", set(ptr(40), nil), false, 40, 0, true},
		{"workflow-ignores-product", set(ptr(40), ptr(int64(300))), true, 0, 0, true},
		{"at-limit", set(ptr(1000), ptr(int64(3600))), false, 1000, 3600, true},
		{"turns-over", set(ptr(1001), nil), false, 0, 0, false},
		{"seconds-over", set(nil, ptr(int64(3601))), false, 0, 0, false},
		{"turns-zero", set(ptr(0), nil), false, 0, 0, false},
		{"seconds-zero", set(nil, ptr(int64(0))), false, 0, 0, false},
	} {
		got, ok := productPlannerLimitsFor(tc.limits, tc.workflow)
		if ok != tc.ok || ok && (got.PlannerTurnsPerPlan != tc.turns || got.PlannerSecondsPerPlan != tc.seconds) {
			t.Fatalf("%s: %+v %v", tc.name, got, ok)
		}
	}
}

// 설치가 launch 설정에 넣는 칸: 고른 모드의 동시 모델 호출 수와 Plan당 상한이 그대로 들어가고, 범위 밖이면 launch를
// 바꾸지 않고 거부한다.
func TestApplyProductLaunchLimits(t *testing.T) {
	c := productInstallInput{RuntimeLimits: &productRuntimeLimits{Product: &productRuntimeLimitSet{PlannerTurnsPerPlan: ptr(40), PlannerSecondsPerPlan: ptr(int64(300))}}}
	var launch launchConfig
	if !applyProductLaunchLimits(&launch, c, "local_only") || launch.ModelConcurrency != 1 || launch.PlannerTurnsPerPlan != 40 || launch.PlannerSecondsPerPlan != 300 {
		t.Fatalf("launch 칸이 설치 입력과 다름: %+v", launch)
	}
	limits, ok := launch.plannerLimits()
	if !ok || limits.MaxTurns != 40 || limits.MaxDuration != 300*time.Second {
		t.Fatal("launch의 Plan당 상한을 읽지 못함")
	}
	var defaults launchConfig
	if !applyProductLaunchLimits(&defaults, productInstallInput{}, "local_only") || defaults.ModelConcurrency != 1 || defaults.PlannerTurnsPerPlan != 0 || defaults.PlannerSecondsPerPlan != 0 {
		t.Fatalf("runtime_limits가 없는 launch가 기본값이 아님: %+v", defaults)
	}
	retried := launchConfig{ShutdownTimeoutSeconds: productShutdownTimeoutSeconds}
	if !applyProductLaunchLimits(&retried, productInstallInput{RuntimeLimits: &productRuntimeLimits{Product: &productRuntimeLimitSet{StatusReadRetries: ptr(3)}}}, "local_only") || retried.StatusReadRetries != 3 {
		t.Fatalf("상태 조회 재시도가 launch에 안 들어감: %+v", retried)
	}
	for _, bad := range []*productRuntimeLimitSet{{PlannerTurnsPerPlan: ptr(1001)}, {ModelConcurrency: ptr(2)}, {StatusReadRetries: ptr(-1)}} {
		var untouched launchConfig
		if applyProductLaunchLimits(&untouched, productInstallInput{RuntimeLimits: &productRuntimeLimits{Product: bad}}, "local_only") || untouched != (launchConfig{}) {
			t.Fatalf("범위 밖 runtime_limits를 launch에 넣음: %+v", untouched)
		}
	}
}

// status_read_retries(C10·C32 3단계): 없으면 0(지금처럼 첫 실패에서 멈춤), 고른 모드의 칸만 쓰고, 다시 묻는 시간이 제품
// 정리 시간 상한 안인 값만 받는다.
func TestProductStatusReadRetriesFor(t *testing.T) {
	upper := urlMaxStatusReadRetries(productShutdownTimeoutSeconds)
	set := func(n int) *productRuntimeLimits {
		return &productRuntimeLimits{Product: &productRuntimeLimitSet{StatusReadRetries: ptr(n)}}
	}
	for _, tc := range []struct {
		name     string
		limits   *productRuntimeLimits
		workflow bool
		want     int
		ok       bool
	}{
		{"default", nil, false, 0, true},
		{"set", set(3), false, 3, true},
		{"zero", set(0), false, 0, true},
		{"workflow-ignores-product", set(3), true, 0, true},
		{"at-limit", set(upper), false, upper, true},
		{"over-limit", set(upper + 1), false, 0, false},
		{"negative", set(-1), false, 0, false},
	} {
		got, ok := productStatusReadRetriesFor(tc.limits, tc.workflow)
		if ok != tc.ok || ok && got != tc.want {
			t.Fatalf("%s: %d %v", tc.name, got, ok)
		}
	}
}

// 일반 HTTP 모드의 본문 상한 기본값은 공식 평가 정책 템플릿의 max_body_bytes와 같다(C16 결정안 3). 템플릿이 바뀌면
// 제품 기본값도 같이 본다.
func TestProductBodyDefaultMatchesOfficialTemplate(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "evaluation", "profiles", "official-e2-policy.json"))
	if err != nil {
		t.Fatal(err)
	}
	var template struct {
		Limits struct {
			MaxBodyBytes int64 `json:"max_body_bytes"`
		} `json:"limits"`
	}
	if err := json.Unmarshal(raw, &template); err != nil || template.Limits.MaxBodyBytes <= 0 {
		t.Fatalf("official template max_body_bytes unreadable: %v", err)
	}
	product, ok := productPolicyBounds(productInstallInput{})
	if !ok || product.Limits.MaxBodyBytes != template.Limits.MaxBodyBytes || productMaxBodyBytes != template.Limits.MaxBodyBytes {
		t.Fatalf("product body default %d differs from official template %d", product.Limits.MaxBodyBytes, template.Limits.MaxBodyBytes)
	}
}
