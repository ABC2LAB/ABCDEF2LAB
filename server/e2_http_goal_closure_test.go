package server

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/artex/loginattempt"
	"github.com/Autumn-27/artex/report"
)

// 인증 가능 계정 수로 이룰 수 없는 목표 유형을 고른다(계약 model-login-attempts §5-1): 2 미만이면 IDOR, 0이면서 승인 범위에
// 쓰기 메서드가 없으면 접근통제. 세션을 얻었던 계정은 잠겨도 센다.
func TestUnresolvableGoalClasses(t *testing.T) {
	ever := loginattempt.AccountAvailability{Label: "a", EverAuthenticated: true, Locked: true}
	open := loginattempt.AccountAvailability{Label: "b"}
	locked := loginattempt.AccountAvailability{Label: "c", Locked: true}
	for _, tc := range []struct {
		name     string
		accounts []loginattempt.AccountAvailability
		write    bool
		want     []string
		count    int
	}{
		{"two not locked", []loginattempt.AccountAvailability{open, {Label: "d"}}, false, nil, 2},
		{"one ever authenticated then locked, one open", []loginattempt.AccountAvailability{ever, open}, false, nil, 2},
		{"one open, one locked", []loginattempt.AccountAvailability{open, locked}, false, []string{agent.GoalClassIDOR}, 1},
		{"one ever authenticated, one locked", []loginattempt.AccountAvailability{ever, locked}, false, []string{agent.GoalClassIDOR}, 1},
		{"both locked", []loginattempt.AccountAvailability{locked, {Label: "d", Locked: true}}, false, []string{agent.GoalClassIDOR, agent.GoalClassAccessControl}, 0},
		{"both locked, writes approved", []loginattempt.AccountAvailability{locked, {Label: "d", Locked: true}}, true, []string{agent.GoalClassIDOR}, 0},
		{"no accounts", nil, false, []string{agent.GoalClassIDOR, agent.GoalClassAccessControl}, 0},
	} {
		got, count := unresolvableGoalClasses(tc.accounts, tc.write)
		if count != tc.count || len(got) != len(tc.want) {
			t.Errorf("%s: got %v (%d) want %v (%d)", tc.name, got, count, tc.want, tc.count)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
			}
		}
	}
}

func TestE2HTTPWriteMethods(t *testing.T) {
	for _, tc := range []struct {
		methods []string
		want    bool
	}{{nil, false}, {[]string{"GET", "HEAD", "OPTIONS"}, false}, {[]string{"get"}, false}, {[]string{"GET", "POST"}, true}, {[]string{"put"}, true}, {[]string{"DELETE"}, true}, {[]string{"PATCH"}, true}} {
		if got := e2HTTPWriteMethods(tc.methods); got != tc.want {
			t.Errorf("%v: got %v", tc.methods, got)
		}
	}
}

// lockAccount는 판정기에서 등록 계정 하나를 연속 실패 상한까지 실패시킨다(세션 없이 잠김).
func lockAccount(t *testing.T, tr *loginattempt.Tracker, username, password string) {
	t.Helper()
	for i := 0; i < 3; i++ {
		req := loginattempt.Request{Method: "POST", Path: "/users/v1/login", ContentType: "application/json",
			Body: []byte(`{"username":"` + username + `","password":"` + password + `"}`), Header: http.Header{}}
		tr.Complete(tr.Prepare(req, true), "lock-"+username+strconv.Itoa(i), req, loginattempt.Response{Status: 401, Header: http.Header{}})
	}
}

func goalClosureTracker(t *testing.T, onLocked func()) *loginattempt.Tracker {
	t.Helper()
	origin, _ := url.Parse("http://target.test:5000")
	tr, err := loginattempt.New(loginattempt.Config{RunRef: "fixture-run", Stage: loginattempt.StageDiagnosis, Origin: origin,
		Accounts:               []loginattempt.Account{{Label: "tester-a", Username: "alice", Password: "alpha-pass-1"}, {Label: "tester-b", Username: "bob", Password: "bravo-pass-2"}},
		MaxConsecutiveFailures: 3, MaxContrastProbes: 3, TokenMinBytes: 16, Now: time.Now, Sink: func(loginattempt.Row) {}, OnAccountLocked: onLocked})
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

// 실제 목표 저장소에서: 모델 직접 로그인 회차의 등록 계정이 잠기면 이룰 수 없는 목표만 abandoned + test_accounts_unavailable로
// 닫고 엔진을 깨운다. 그 밖의 유형 목표·이미 달성한 목표는 그대로다. 같은 목표를 두 번 닫지 않는다. 목표 결론 요약(진단 로그
// run_summary·보고서)은 달성·미결·열린 수와 미결 사유를 센다.
func TestCloseUnresolvableGoalsPostgres(t *testing.T) {
	dsn := os.Getenv("ARTEX_PG_DSN")
	if dsn == "" {
		t.Skip("synthetic PostgreSQL not configured")
	}
	d, err := db.Open(dsn)
	if err != nil {
		t.Fatal("configured PostgreSQL unavailable")
	}
	defer d.Close()
	for _, tc := range []struct {
		name       string
		write      bool
		wantClosed []string
	}{
		{"both locked, no writes", false, []string{agent.GoalClassIDOR, agent.GoalClassAccessControl}},
		{"both locked, writes approved", true, []string{agent.GoalClassIDOR}},
		{"one locked", false, nil}, // 아래에서 tester-b만 잠근다
	} {
		t.Run(tc.name, func(t *testing.T) {
			row, err := d.CreateTask("synthetic goal closure", "synthetic", nil, 0, 300)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_, _ = d.Exec("DELETE FROM tasks WHERE id=$1", row.ID)
				_, _ = d.Exec("DELETE FROM explorations WHERE id=$1", row.ExplorationID)
			})
			store := d.Exploration(row.ExplorationID)
			if got := agent.DecomposeWithFixedGoals(context.Background(), nil, "", "synthetic", "", nil, store, row.ID, false, 0, nil, []agent.GoalSpec{
				{VulnClass: agent.GoalClassIDOR, Text: "Test IDOR."}, {VulnClass: agent.GoalClassAccessControl, Text: "Test access control."}, {Text: "Test other types."}}); len(got) != 3 {
				t.Fatalf("fixed goals %d", len(got))
			}
			runtime, _ := e2HTTPRuntimeFixture(t, func(o *E2HTTPRuntimeOptions) { o.ModelWriteApproved = tc.write })
			task := &Task{ID: strconv.FormatInt(row.ID, 10), ExpID: row.ExplorationID, Store: store, notify: make(chan struct{}, 1)}
			if err := runtime.AdmitTask(context.Background(), task); err != nil {
				t.Fatal(err)
			}
			rt := runtime.task
			// 판정기가 없으면(host 로그인·실행 전) 아무것도 닫지 않는다.
			if runtime.closeUnresolvableGoals(context.Background(), rt) {
				t.Fatal("판정기 없이 목표를 닫음")
			}
			tr := goalClosureTracker(t, nil)
			runtime.loginAttempts = tr
			if runtime.closeUnresolvableGoals(context.Background(), rt) {
				t.Fatal("잠긴 계정 없이 목표를 닫음")
			}
			lockAccount(t, tr, "bob", "bravo-pass-2")
			if tc.name != "one locked" {
				lockAccount(t, tr, "alice", "alpha-pass-1")
			}
			closedAny := runtime.closeUnresolvableGoals(context.Background(), rt)
			want := map[string]bool{}
			for _, c := range tc.wantClosed {
				want[c] = true
			}
			if tc.name == "one locked" {
				want[agent.GoalClassIDOR] = true // 인증 가능 1 < 2
			}
			if closedAny != (len(want) > 0) {
				t.Fatalf("닫음 %v, 기대 %v", closedAny, want)
			}
			select {
			case <-task.notify:
			default:
				t.Fatal("목표를 닫고 엔진을 깨우지 않음")
			}
			goals, err := store.ListByKind(db.KindGoal, 10)
			if err != nil {
				t.Fatal(err)
			}
			for _, g := range goals {
				class := goalVulnClassForTest(g.Payload)
				wantState := "open"
				if want[class] {
					wantState = db.GoalStateAbandoned
				}
				if g.State != wantState {
					t.Fatalf("%q 목표 %s, 기대 %s", class, g.State, wantState)
				}
				if wantState == db.GoalStateAbandoned && g.BlockedReason != "test_accounts_unavailable" {
					t.Fatalf("%q 미결 사유 %q", class, g.BlockedReason)
				}
			}
			if runtime.closeUnresolvableGoals(context.Background(), rt) {
				t.Fatal("같은 목표를 두 번 닫음")
			}
			conclusions, err := readTaskGoalConclusions(context.Background(), d.DB, row.ID)
			if err != nil {
				t.Fatal(err)
			}
			summary := goalLogSummary(conclusions)
			if summary.Total != 3 || summary.Met != 0 || summary.Unresolved != len(want) || summary.Open != 3-len(want) || len(summary.UnresolvedGoals) != len(want) {
				t.Fatalf("목표 요약 %+v", summary)
			}
			for _, u := range summary.UnresolvedGoals {
				if u.Reason != "test_accounts_unavailable" || (u.Class != "idor" && u.Class != "access_control") {
					t.Fatalf("미결 목표 %+v", u)
				}
			}
			if r := reportGoals(conclusions); r == nil || r.Unresolved != len(want) || len(r.UnresolvedGoals) != len(want) {
				t.Fatalf("보고서 목표 %+v", r)
			}
		})
	}
}

// 이미 달성한 목표는 닫지 않고, 닫은 뒤 open 목표가 없으면 계획 준비가 이번 라운드를 계획하지 않는다(엔진의 목표 없음 분기가
// 도는 의도를 기다렸다 작업을 끝낸다). 세션을 얻었던 계정은 잠겨도 센다.
func TestPreparePlanningClosesUnresolvableGoalsPostgres(t *testing.T) {
	dsn := os.Getenv("ARTEX_PG_DSN")
	if dsn == "" {
		t.Skip("synthetic PostgreSQL not configured")
	}
	d, err := db.Open(dsn)
	if err != nil {
		t.Fatal("configured PostgreSQL unavailable")
	}
	defer d.Close()
	row, err := d.CreateTask("synthetic goal closure planning", "synthetic", nil, 0, 300)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec("DELETE FROM tasks WHERE id=$1", row.ID)
		_, _ = d.Exec("DELETE FROM explorations WHERE id=$1", row.ExplorationID)
	})
	store := d.Exploration(row.ExplorationID)
	agent.DecomposeWithFixedGoals(context.Background(), nil, "", "synthetic", "", nil, store, row.ID, false, 0, nil, []agent.GoalSpec{
		{VulnClass: agent.GoalClassIDOR, Text: "Test IDOR."}, {VulnClass: agent.GoalClassAccessControl, Text: "Test access control."}, {Text: "Test other types."}})
	goals, _ := store.ListByKind(db.KindGoal, 10)
	var other int64
	for _, g := range goals {
		if goalVulnClassForTest(g.Payload) == "" {
			other = g.ID
		}
	}
	if err := store.SetNodeState(other, "met"); err != nil {
		t.Fatal(err)
	}
	runtime, _ := e2HTTPRuntimeFixture(t, func(o *E2HTTPRuntimeOptions) { o.MaxPlannerRounds = 5 })
	task := &Task{ID: strconv.FormatInt(row.ID, 10), ExpID: row.ExplorationID, Store: store, notify: make(chan struct{}, 1)}
	if err := runtime.AdmitTask(context.Background(), task); err != nil {
		t.Fatal(err)
	}
	tr := goalClosureTracker(t, nil)
	runtime.loginAttempts = tr
	lockAccount(t, tr, "bob", "bravo-pass-2")
	// 인증 가능 1(alice는 안 잠김): IDOR만 닫히고 접근통제가 열려 있어 라운드는 계획한다.
	if _, err := runtime.PreparePlanning(context.Background(), task); err != nil {
		t.Fatalf("열린 목표가 남았는데 계획 라운드를 막음: %v", err)
	}
	lockAccount(t, tr, "alice", "alpha-pass-1")
	if _, err := runtime.PreparePlanning(context.Background(), task); !errors.Is(err, ErrE2HTTPBusy) {
		t.Fatalf("남은 목표를 다 닫은 뒤에도 계획함: %v", err)
	}
	if open, err := store.HasOpenGoal(); err != nil || open {
		t.Fatalf("열린 목표 남음 %v %v", open, err)
	}
	if n, _ := store.GetNode(other); n.State != "met" {
		t.Fatalf("달성한 목표가 바뀜: %s", n.State)
	}
}

func goalVulnClassForTest(payload json.RawMessage) string {
	var p struct {
		VulnClass string `json:"vulnclass"`
	}
	_ = json.Unmarshal(payload, &p)
	return p.VulnClass
}

// AbandonOpenGoal은 열린 목표만 닫는다(같은 순간 prove_goal이 met으로 닫은 목표를 덮지 않는다). 다른 사유로 닫힌 미결 목표는
// 진단 로그·보고서에 unknown으로 센다.
func TestAbandonOpenGoalGuardsPostgres(t *testing.T) {
	dsn := os.Getenv("ARTEX_PG_DSN")
	if dsn == "" {
		t.Skip("synthetic PostgreSQL not configured")
	}
	d, err := db.Open(dsn)
	if err != nil {
		t.Fatal("configured PostgreSQL unavailable")
	}
	defer d.Close()
	row, err := d.CreateTask("synthetic goal guard", "synthetic", nil, 0, 300)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec("DELETE FROM tasks WHERE id=$1", row.ID)
		_, _ = d.Exec("DELETE FROM explorations WHERE id=$1", row.ExplorationID)
	})
	store := d.Exploration(row.ExplorationID)
	if got := agent.DecomposeWithFixedGoals(context.Background(), nil, "", "synthetic", "", nil, store, row.ID, false, 0, nil, []agent.GoalSpec{
		{VulnClass: agent.GoalClassIDOR, Text: "Test IDOR."}, {Text: "Test other types."}}); len(got) != 2 {
		t.Fatalf("fixed goals %d", len(got))
	}
	nodes, err := store.ListByKind(db.KindGoal, 10)
	if err != nil || len(nodes) != 2 {
		t.Fatalf("goal nodes %d %v", len(nodes), err)
	}
	goals := []int64{nodes[0].ID, nodes[1].ID}
	if goalVulnClassForTest(nodes[0].Payload) != agent.GoalClassIDOR {
		goals[0], goals[1] = goals[1], goals[0]
	}
	if err := store.SetNodeState(goals[0], "met"); err != nil {
		t.Fatal(err)
	}
	if won, err := store.AbandonOpenGoal(goals[0], unresolvedReasonTestAccounts); err != nil || won {
		t.Fatalf("met 목표를 닫음 %v %v", won, err)
	}
	// 목표 없음 분기의 활동 요약(재상 봇 P2): 열린 목표가 남은 상태는 달성을 말하지 않는다.
	if got := goallessTaskDoneText(store); got != goallessTaskUnknownSummary {
		t.Fatalf("열린 목표가 남았을 때 요약 %q", got)
	}
	if won, err := store.AbandonOpenGoal(goals[1], "other_reason"); err != nil || !won {
		t.Fatalf("열린 목표를 못 닫음 %v %v", won, err)
	}
	if won, err := store.AbandonOpenGoal(goals[1], unresolvedReasonTestAccounts); err != nil || won {
		t.Fatalf("닫힌 목표를 다시 닫음 %v %v", won, err)
	}
	conclusions, err := readTaskGoalConclusions(context.Background(), d.DB, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	summary := goalLogSummary(conclusions)
	if summary.Total != 2 || summary.Met != 1 || summary.Unresolved != 1 || summary.Open != 0 || len(summary.UnresolvedGoals) != 1 ||
		summary.UnresolvedGoals[0] != (diagnosticlog.UnresolvedGoal{Class: "other", Reason: "unknown"}) {
		t.Fatalf("목표 요약 %+v", summary)
	}
	// 미결이 섞이면 '모든 목표 달성'이 아니라 달성·판단 불가 수를 남긴다.
	got := goallessTaskDoneText(store)
	if got != fmt.Sprintf(goallessTaskSettledSummaryFmt, 1, 1) || strings.Contains(got, "모든 목표를 달성") {
		t.Fatalf("미결이 섞인 목표 없음 요약 %q", got)
	}
	assertKoreanError(t, "goalless_settled", got)
	if err := store.SetNodeState(goals[1], "met"); err != nil {
		t.Fatal(err)
	}
	if got := goallessTaskDoneText(store); got != goallessTaskDoneSummary {
		t.Fatalf("모두 달성한 목표 없음 요약 %q", got)
	}
}

// 실행을 잡을 때 판정기에 잠김 알림을 건다: 실행 중 계정이 잠기면 계획 라운드를 기다리지 않고 바로 닫는다. 판정기가 런타임에
// 들어오기 전에 잠긴 계정(앞 단계 기록 Seed)은 판정기를 받은 직후 한 번 더 보고 닫는다.
func TestAcquireWiresGoalClosurePostgres(t *testing.T) {
	dsn := os.Getenv("ARTEX_PG_DSN")
	if dsn == "" {
		t.Skip("synthetic PostgreSQL not configured")
	}
	d, err := db.Open(dsn)
	if err != nil {
		t.Fatal("configured PostgreSQL unavailable")
	}
	defer d.Close()
	for _, lockBeforeStore := range []bool{false, true} {
		t.Run(map[bool]string{false: "lock after acquire", true: "locked before store"}[lockBeforeStore], func(t *testing.T) {
			row, err := d.CreateTask("synthetic goal wiring", "synthetic", nil, 0, 300)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_, _ = d.Exec("DELETE FROM tasks WHERE id=$1", row.ID)
				_, _ = d.Exec("DELETE FROM explorations WHERE id=$1", row.ExplorationID)
			})
			store := d.Exploration(row.ExplorationID)
			if got := agent.DecomposeWithFixedGoals(context.Background(), nil, "", "synthetic", "", nil, store, row.ID, false, 0, nil, []agent.GoalSpec{
				{VulnClass: agent.GoalClassIDOR, Text: "Test IDOR."}, {Text: "Test other types."}}); len(got) != 2 {
				t.Fatalf("fixed goals %d", len(got))
			}
			intentID, err := store.AddIntent(map[string]any{"summary": "synthetic intent"}, 1, nil, "system")
			if err != nil {
				t.Fatal(err)
			}
			intent, err := store.GetNode(intentID)
			if err != nil {
				t.Fatal(err)
			}
			var tr *loginattempt.Tracker
			runtime, _ := e2HTTPRuntimeFixture(t, func(o *E2HTTPRuntimeOptions) {
				o.RunRequests = budgetFixtureRunRequests
				o.Exploration = func(context.Context, *Task) (ExplorationCharge, error) { return ExplorationCharge{Known: true}, nil }
				o.Acquire = func(_ context.Context, req E2HTTPRequest) (E2HTTPRunOptions, error) {
					if lockBeforeStore {
						// 판정기를 만들며 이어받은 기록으로 이미 잠겼다: 그 알림은 런타임에 판정기가 없을 때 나갔다.
						tr = goalClosureTracker(t, nil)
						lockAccount(t, tr, "alice", "alpha-pass-1")
						lockAccount(t, tr, "bob", "bravo-pass-2")
					} else {
						tr = goalClosureTracker(t, req.OnAccountLocked)
					}
					return E2HTTPRunOptions{LoginAttempts: tr}, ErrE2HTTPHost
				}
			})
			task := &Task{ID: strconv.FormatInt(row.ID, 10), ExpID: row.ExplorationID, Store: store, notify: make(chan struct{}, 1)}
			if err := runtime.AdmitTask(context.Background(), task); err != nil {
				t.Fatal(err)
			}
			if _, _, err := runtime.PrepareWork(t.Context(), task, intent); !errors.Is(err, ErrE2HTTPHost) {
				t.Fatalf("실행 획득 %v", err)
			}
			if !lockBeforeStore {
				// 판정기를 받은 직후의 한 번 더 보기(고루틴)가 잠기기 전에 끝나게 잠깐 둔다. 그래야 아래 닫힘이 잠김 알림 덕인지 본다
				// (늦게 돌면 알림이 없어도 닫혀 시험이 알림 연결을 못 가린다 — 시험이 틀리게 실패하지는 않는다).
				time.Sleep(300 * time.Millisecond)
				lockAccount(t, tr, "alice", "alpha-pass-1")
				lockAccount(t, tr, "bob", "bravo-pass-2")
			}
			deadline := time.Now().Add(5 * time.Second)
			for {
				goals, err := store.ListByKind(db.KindGoal, 10)
				if err != nil {
					t.Fatal(err)
				}
				states := map[string]string{}
				for _, g := range goals {
					states[goalVulnClassForTest(g.Payload)] = g.State
				}
				if states[agent.GoalClassIDOR] == db.GoalStateAbandoned {
					if states[""] != "open" {
						t.Fatalf("그 밖의 유형 목표 %s", states[""])
					}
					return
				}
				if time.Now().After(deadline) {
					t.Fatalf("잠긴 계정의 IDOR 목표를 닫지 않음: %v", states)
				}
				time.Sleep(20 * time.Millisecond)
			}
		})
	}
}

// 목표 결론 읽기는 그 밖 유형 목표의 시험 범위 반복 거절 사유(작업 54)를 어휘로 받고, 어휘 밖 사유는 unknown으로 센다. 진단 로그
// 요약·보고서가 같은 값을 쓴다.
func TestReadTaskGoalConclusionsCoverageReasons(t *testing.T) {
	dsn := os.Getenv("ARTEX_PG_DSN")
	if dsn == "" {
		t.Skip("synthetic PostgreSQL not configured")
	}
	d, err := db.Open(dsn)
	if err != nil {
		t.Fatal("configured PostgreSQL unavailable")
	}
	defer d.Close()
	row, err := d.CreateTask("synthetic coverage goal reasons", "synthetic", nil, 0, 300)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec("DELETE FROM tasks WHERE id=$1", row.ID)
		_, _ = d.Exec("DELETE FROM explorations WHERE id=$1", row.ExplorationID)
	})
	store := d.Exploration(row.ExplorationID)
	reasons := []string{agent.GoalUnresolvedCoverageIncomplete, agent.GoalUnresolvedCoverageUnavailable, unresolvedReasonPlannerNoDirection, "free_text_reason"}
	var specs []agent.GoalSpec
	for i := range reasons {
		specs = append(specs, agent.GoalSpec{VulnClass: agent.GoalClassOtherTypes, Text: "Test other types " + strconv.Itoa(i) + "."})
	}
	if got := agent.DecomposeWithFixedGoals(context.Background(), nil, "", "synthetic", "", nil, store, row.ID, false, 0, nil, specs); len(got) != len(reasons) {
		t.Fatalf("fixed goals %d", len(got))
	}
	goals, err := store.ListByKind(db.KindGoal, 10)
	if err != nil || len(goals) != len(reasons) {
		t.Fatalf("goals %d %v", len(goals), err)
	}
	slices.SortFunc(goals, func(a, b *db.Node) int { return cmp.Compare(a.ID, b.ID) })
	// 첫 목표에는 시험하지 못한 것 목록을, 둘째에는 판이 다른 목록을 남긴다(읽지 않고 버려야 함).
	record := agent.CoverageGapRecord{Version: agent.CoverageGapVersion, Reason: agent.GoalUnresolvedCoverageIncomplete, Repeats: 3,
		Uncovered: []agent.CoverageGapSurface{{AssetID: 11, Method: "GET", Path: "/api/items/42", Missing: []string{"injection"}}}, UncoveredTotal: 7,
		Unsent: []agent.CoverageGapSurface{}, Unregistered: []agent.CoverageGapRequest{}}
	good, _ := json.Marshal(record)
	stale := record
	stale.Version, stale.Reason = "coverage-gaps/v0", agent.GoalUnresolvedCoverageUnavailable
	staleRaw, _ := json.Marshal(stale)
	for i, g := range goals {
		var won bool
		switch i {
		case 0:
			won, err = store.AbandonOpenGoalWithPayload(g.ID, reasons[i], agent.CoverageGapPayloadKey, good)
		case 1:
			won, err = store.AbandonOpenGoalWithPayload(g.ID, reasons[i], agent.CoverageGapPayloadKey, staleRaw)
		default:
			won, err = store.AbandonOpenGoal(g.ID, reasons[i])
		}
		if err != nil || !won {
			t.Fatalf("abandon %d: %v %v", g.ID, won, err)
		}
	}
	if won, err := store.AbandonOpenGoalWithPayload(goals[0].ID, reasons[0], agent.CoverageGapPayloadKey, good); err != nil || won {
		t.Fatalf("closed goal closed again: %v %v", won, err)
	}
	if _, err := store.AbandonOpenGoalWithPayload(goals[0].ID, reasons[0], agent.CoverageGapPayloadKey, []byte("{")); !errors.Is(err, db.ErrCoverageGoalPayload) {
		t.Fatalf("invalid payload accepted: %v", err)
	}
	conclusions, err := readTaskGoalConclusions(context.Background(), d.DB, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{agent.GoalUnresolvedCoverageIncomplete, agent.GoalUnresolvedCoverageUnavailable, unresolvedReasonPlannerNoDirection, "unknown"}
	if len(conclusions) != len(want) {
		t.Fatalf("conclusions %+v", conclusions)
	}
	for i, c := range conclusions {
		if c.state != db.GoalStateAbandoned || c.class != goalLogClassOther || c.reason != want[i] || (c.gaps != nil) != (i == 0) {
			t.Fatalf("conclusion %d %+v", i, c)
		}
	}
	if g := conclusions[0].gaps; g.UncoveredTotal != 7 || g.Uncovered[0].Path != "/api/items/42" {
		t.Fatalf("gaps %+v", g)
	}
	// 회차 기록(진단 실행 조회)의 목표 칸에 목록이 실린다.
	run, err := json.Marshal(diagnosisRunGoalsOf(conclusions))
	if err != nil || !strings.Contains(string(run), `"unresolved_coverage":[{"class":"other","version":"coverage-gaps/v1"`) || !strings.Contains(string(run), `"path":"/api/items/42"`) || !strings.Contains(string(run), `"uncovered_total":7`) {
		t.Fatalf("run goals %s", run)
	}
	if summary := goalLogSummary(conclusions); summary.Unresolved != 4 || len(summary.UnresolvedGoals) != 4 || summary.UnresolvedGoals[0].Reason != agent.GoalUnresolvedCoverageIncomplete ||
		summary.UnresolvedGoals[2].Reason != unresolvedReasonPlannerNoDirection {
		t.Fatalf("진단 로그 목표 요약 %+v", summary)
	}
	r := reportGoals(conclusions)
	if r == nil || !strings.Contains(report.DiagnosticGoalText(r), "시험 범위 기록 미완") || !strings.Contains(report.DiagnosticGoalText(r), "시험 범위 확인 불가") ||
		!strings.Contains(report.DiagnosticGoalText(r), "계획자가 새 진단 방향 없이 멈춤") {
		t.Fatalf("보고서 목표 %+v", r)
	}
	if sections := report.DiagnosticCoverageGapSections(r); len(sections) != 1 || sections[0].Omitted != 6 || !strings.HasPrefix(sections[0].Items[0], "GET /api/items/42") {
		t.Fatalf("보고서 시험하지 못한 것 %+v", sections)
	}
}
