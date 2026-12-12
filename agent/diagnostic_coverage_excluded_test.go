package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/llm"
)

type excludedPlannerProof struct {
	goalProofOnce
	sawExcluded bool
	sawMethods  bool
}

func (p *excludedPlannerProof) Complete(ctx context.Context, request llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	for _, message := range request.Messages {
		if message.Role == llm.RoleUser && strings.Contains(message.Text(), "[Operator-excluded paths]") &&
			strings.Contains(message.Text(), "/api/users/*/password") {
			p.sawExcluded = true
		}
		if message.Role == llm.RoleUser && strings.Contains(message.Text(), "[Approved methods]") &&
			strings.Contains(message.Text(), "only these HTTP methods: GET, PUT") {
			p.sawMethods = true
		}
	}
	return p.goalProofOnce.Complete(ctx, request)
}

// 실제 진단 Planner가 문맥의 제외 경로를 목표 판정과 모델 입력 두 곳에 전달한다.
func TestPlannerProveGoalUsesExcludedPathsAndShowsThem(t *testing.T) {
	dsn := os.Getenv("ARTEX_PG_DSN")
	if dsn == "" {
		t.Skip("owned synthetic PostgreSQL required")
	}
	pg, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	task, err := pg.CreateTask("excluded coverage planner", "synthetic only", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	assets := pg.Assets()
	domain := fmt.Sprintf("excluded-coverage-%d.invalid", task.ID)
	if _, err := assets.AddAgentScope(task.ID, "root_domain", domain, "test", "agent"); err != nil {
		t.Fatal(err)
	}
	endpoint, err := assets.UpsertEndpoint(db.UpsertEndpointReq{URL: "http://" + domain + "/api/users/alice/password", Method: "PUT", TaskID: task.ID})
	if err != nil {
		t.Fatal(err)
	}
	deleteEndpoint, err := assets.UpsertEndpoint(db.UpsertEndpointReq{URL: "http://" + domain + "/api/users/alice", Method: "DELETE", TaskID: task.ID})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = pg.DeleteTask(task.ID)
		_, _ = assets.DeleteByIDs([]int64{endpoint, deleteEndpoint})
		_, _ = pg.Exec("DELETE FROM explorations WHERE id=$1", task.ExplorationID)
		_ = pg.Close()
	})
	store := pg.Exploration(task.ExplorationID)
	DecomposeWithFixedGoals(t.Context(), nil, "", "synthetic task goal", "", nil, store, task.ID, false, 0, nil,
		[]GoalSpec{{VulnClass: GoalClassOtherTypes, Text: "Test other web vulnerability types."}})
	goals, err := store.ListByKind(db.KindGoal, 10)
	if err != nil || len(goals) != 1 {
		t.Fatalf("goal setup: %v goals=%d", err, len(goals))
	}
	fact, err := store.AddNode(db.KindFact, map[string]any{"summary": "outside excluded path tested"}, 5, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	input, _ := json.Marshal(map[string]any{"goal_id": goals[0].ID, "evidence_id": fact, "reason": "tested"})
	provider := &excludedPlannerProof{goalProofOnce: goalProofOnce{input: input}}
	planner := NewPlanner(provider, "owned-probe", t.TempDir(), nil, 8192, 4)
	planner.SetNonStreaming(func() bool { return true })
	ctx := WithE2HTTPPlanning(t.Context())
	ctx = WithE2HTTPGoalEvidence(ctx, func(string) string { return "" })
	ctx = WithE2HTTPSentRequests(ctx, func() ([]E2HTTPSentRequest, bool) { return nil, true })
	ctx = WithE2HTTPExcludedPaths(ctx, func() []string { return []string{"/api/users/*/password"} })
	ctx = WithE2HTTPModelMethods(ctx, func() []string { return []string{"GET", "PUT"} })
	met, _, err := planner.Plan(ctx, task.ID, assets, store, "synthetic task goal", nil, nil)
	goal, readErr := store.GetNode(goals[0].ID)
	if err != nil || readErr != nil || !met || goal.State != "met" || provider.calls < 2 {
		t.Fatalf("excluded coverage goal not met: plan=%v read=%v met=%v goal=%+v calls=%d", err, readErr, met, goal, provider.calls)
	}
	if !provider.sawExcluded {
		t.Fatal("actual Planner model request omitted operator-excluded paths")
	}
	if !provider.sawMethods {
		t.Fatal("actual Planner model request omitted approved methods")
	}
}

// 운영자 제외 경로에 걸리는 endpoint 자산은 시험 범위 목표의 분모에서 뺀다(작업 84). 12/12 VAmPI 회차에서 제외 경로의 입력 있는
// 자산 하나(PUT 비밀번호 변경)는 E②가 거부해 '시도함'이 될 수 없고 주입 '해당 없음'도 거절돼, 두 목표가 미결로 끝났다.
func TestCoverageGoalSkipsOperatorExcludedAssets(t *testing.T) {
	withoutCoverageProvenance(t)
	full := coverageRecord{Version: coverageRecordVersion, Entries: []coverageEntry{
		{AssetIDs: []int64{11}, Tried: []string{"injection", "mass_assignment"}, NotApplicable: allKindsExcept("injection", "mass_assignment")},
		{AssetIDs: []int64{12}, Tried: []string{"user_enumeration"}, NotApplicable: allKindsExcept("user_enumeration")},
		{AssetIDs: []int64{13}, Tried: []string{}, NotApplicable: allKindsExcept()},
	}}
	endpoints := append(coverageTestEndpoints(), db.EndpointAsset{ID: 14, URL: "http://target.invalid/api/users/%7Busername%7D/password", Method: "PUT"})
	store := &fakeCoverageStore{endpoints: endpoints, facts: []*db.Node{coverageFact(t, full)}}
	sent := sentRequests(E2HTTPSentRequest{Method: "GET", Path: "/api/items/7"}, E2HTTPSentRequest{Method: "POST", Path: "/api/login"})
	excluded := func(patterns ...string) E2HTTPExcludedPaths {
		return func() []string { return patterns }
	}

	// 제외 판정이 없으면 지금처럼 그 자산을 빈칸으로 센다.
	if v := coverageGoalCheck(store, 7, sent); !strings.Contains(v.refusal, "asset 14 PUT /api/users/%7Busername%7D/password") {
		t.Fatalf("제외 판정 없이 제외 자산을 세지 않음: %q", v.refusal)
	}
	// 제외 경로(문서 경로 틀 자리를 *로 맞춤)에 걸리면 빼고 받는다.
	if v := coverageGoalCheckExcluding(store, 7, sent, excluded("/api/users/*/password")); v.refusal != "" || v.signature != "" {
		t.Fatalf("제외 자산 때문에 거절함: %q", v.refusal)
	}
	// 다른 경로의 제외는 이 자산을 빼지 않는다.
	if v := coverageGoalCheckExcluding(store, 7, sent, excluded("/api/admin")); !strings.Contains(v.refusal, "asset 14") || strings.Contains(v.refusal, "operator-excluded") {
		t.Fatalf("걸리지 않는 제외로 자산을 뺌: %q", v.refusal)
	}
	// 다른 빈칸이 남아 거절할 때는 뺀 자산 수를 알려 모델이 그 자산을 기록하려 애쓰지 않게 한다.
	gap := &fakeCoverageStore{endpoints: endpoints}
	v := coverageGoalCheckExcluding(gap, 7, sent, excluded("/api/users/*/password"))
	for _, w := range []string{"3 of 3 endpoint assets", "Operator-excluded endpoint assets not counted: 1"} {
		if !strings.Contains(v.refusal, w) {
			t.Fatalf("거절 글에 %q 없음: %q", w, v.refusal)
		}
	}
	if strings.Contains(v.refusal, "asset 14") {
		t.Fatalf("제외 자산을 빈칸으로 알림: %q", v.refusal)
	}
}

// Planner 상황 입력은 운영자 제외 경로를 알린다. 목록이 없으면 입력 바이트를 바꾸지 않고, 길면 잘라 남은 수를 적는다.
func TestRenderE2HTTPExcludedPaths(t *testing.T) {
	if got := renderE2HTTPExcludedPaths(nil); got != "" {
		t.Fatalf("빈 목록에 안내를 붙임: %q", got)
	}
	got := renderE2HTTPExcludedPaths([]string{"/users/v1/*/password", "/admin"})
	for _, w := range []string{"[Operator-excluded paths]", "paths and their descendants", "do not plan tests on them", "/users/v1/*/password, /admin"} {
		if !strings.Contains(got, w) {
			t.Fatalf("안내에 %q 없음: %q", w, got)
		}
	}
	many := make([]string, e2HTTPExcludedPathsShown+3)
	for i := range many {
		many[i] = "/p"
	}
	if got := renderE2HTTPExcludedPaths(many); !strings.HasSuffix(got, " and 3 more") {
		t.Fatalf("긴 목록을 자르지 않음: %q", got)
	}
}

// 문서 틀의 인코딩은 한 번 풀어서 *와 비교하고, 조각 수나 끝 글자가 다른 일반 경로는 남긴다.
func TestCoverageWithoutExcludedPathBoundaries(t *testing.T) {
	endpoints := []db.EndpointAsset{
		{ID: 1, URL: "http://target.invalid/api/users/%7Busername%7D/password"},
		{ID: 2, URL: "http://target.invalid/api/users/alice/password"},
		{ID: 3, URL: "http://target.invalid/api/users/alice/passwords"},
		{ID: 4, URL: "http://target.invalid/api/users/alice/profile/password"},
		{ID: 5, URL: "http://target.invalid/api/users/alice/password-other"},
		{ID: 6, URL: "http://target.invalid/api/users/%invalid"},
	}
	kept, excluded := coverageWithoutExcluded(endpoints, func() []string { return []string{"/api/users/*/password"} })
	if excluded != 2 || len(kept) != 4 {
		t.Fatalf("제외 수=%d 남은 자산=%v", excluded, kept)
	}
	for i, want := range []int64{3, 4, 5, 6} {
		if kept[i].ID != want {
			t.Fatalf("남은 자산 %d=%d, want %d", i, kept[i].ID, want)
		}
	}
}

// 모든 자산이 제외돼도 E②가 보낸 다른 진단 요청이 있으면 등록되지 않은 표면으로 거절한다.
func TestCoverageGoalAllAssetsExcludedWithUnregisteredRequest(t *testing.T) {
	store := &fakeCoverageStore{endpoints: []db.EndpointAsset{{ID: 67, URL: "http://target.invalid/users/v1/%7Busername%7D/password", Method: "PUT"}}}
	excluded := func() []string { return []string{"/users/v1/*/password"} }
	if v := coverageGoalCheckExcluding(store, 7, sentRequests(), excluded); v.refusal != "" {
		t.Fatalf("제외 자산만 있고 요청도 없는데 거절함: %q", v.refusal)
	}
	v := coverageGoalCheckExcluding(store, 7, sentRequests(E2HTTPSentRequest{Method: "GET", Path: "/other", Status: 200}), excluded)
	if !strings.Contains(v.refusal, "GET /other") || !strings.Contains(v.refusal, "Operator-excluded endpoint assets not counted: 1") || v.signature == "" {
		t.Fatalf("등록되지 않은 요청을 놓침: %+v", v)
	}
}

// 승인 메서드 밖 메서드의 endpoint 자산도 분모에서 뺀다(작업 84 2바퀴). 12/12 VAmPI 2바퀴에서 쓰기 승인이 POST/PUT/PATCH라
// E②가 보내지 않는 DELETE 자산 하나가 'tried'(요청 없음)도 주입 'not_applicable'(입력 있음)도 될 수 없어 두 목표를 막았다.
func TestCoverageGoalSkipsUnapprovedMethodAssets(t *testing.T) {
	withoutCoverageProvenance(t)
	full := coverageRecord{Version: coverageRecordVersion, Entries: []coverageEntry{
		{AssetIDs: []int64{11}, Tried: []string{"injection", "mass_assignment"}, NotApplicable: allKindsExcept("injection", "mass_assignment")},
		{AssetIDs: []int64{12}, Tried: []string{"user_enumeration"}, NotApplicable: allKindsExcept("user_enumeration")},
		{AssetIDs: []int64{13}, Tried: []string{}, NotApplicable: allKindsExcept()},
	}}
	endpoints := append(coverageTestEndpoints(), db.EndpointAsset{ID: 15, URL: "http://target.invalid/api/users/%7Busername%7D", Method: "DELETE"})
	store := &fakeCoverageStore{endpoints: endpoints, facts: []*db.Node{coverageFact(t, full)}}
	sent := sentRequests(E2HTTPSentRequest{Method: "GET", Path: "/api/items/7"}, E2HTTPSentRequest{Method: "POST", Path: "/api/login"})
	methods := func(m ...string) E2HTTPModelMethods { return func() []string { return m } }

	// 승인 메서드를 모르면(실행 전·연결 없음) 지금처럼 센다.
	for _, read := range []E2HTTPModelMethods{nil, methods()} {
		if v := coverageGoalCheckReach(store, 7, sent, nil, read); !strings.Contains(v.refusal, "asset 15 DELETE /api/users/%7Busername%7D") {
			t.Fatalf("승인 메서드를 모르는데 DELETE 자산을 뺌: %q", v.refusal)
		}
	}
	// DELETE가 승인 밖이면 빼고 받는다.
	if v := coverageGoalCheckReach(store, 7, sent, nil, methods("GET", "HEAD", "PATCH", "POST", "PUT")); v.refusal != "" || v.signature != "" {
		t.Fatalf("승인 밖 메서드 자산 때문에 거절함: %q", v.refusal)
	}
	// DELETE가 승인이면 센다.
	if v := coverageGoalCheckReach(store, 7, sent, nil, methods("DELETE", "GET", "POST")); !strings.Contains(v.refusal, "asset 15") {
		t.Fatalf("승인 메서드 자산을 뺌: %q", v.refusal)
	}
	// 다른 빈칸이 남아 거절할 때는 뺀 수와 승인 메서드를 알린다.
	v := coverageGoalCheckReach(&fakeCoverageStore{endpoints: endpoints}, 7, sent, nil, methods("GET", "POST"))
	for _, w := range []string{"3 of 3 endpoint assets", "a method E2 does not allow in this run (allowed: GET, POST) not counted: 1"} {
		if !strings.Contains(v.refusal, w) {
			t.Fatalf("거절 글에 %q 없음: %q", w, v.refusal)
		}
	}
	// 남은 자산이 0이어도 등록되지 않은 송신이 있으면 제외 수를 함께 알려야 한다.
	allExcluded := &fakeCoverageStore{endpoints: []db.EndpointAsset{{ID: 16, URL: "http://target.invalid/api/users/alice", Method: "DELETE"}}}
	v = coverageGoalCheckReach(allExcluded, 7, sentRequests(E2HTTPSentRequest{Method: "GET", Path: "/other", Status: 200}), nil, methods("GET"))
	if !strings.Contains(v.refusal, "not counted: 1") || !strings.Contains(v.refusal, "allowed: GET") {
		t.Fatalf("남은 자산이 0일 때 메서드 제외 수 누락: %q", v.refusal)
	}
}

// 메서드가 비었거나 구체 메서드가 아닌 자산은 보낼 수 없다고 확신할 수 없어 그대로 센다.
func TestCoverageWithoutUnapprovedMethodsKeepsUnknownMethods(t *testing.T) {
	endpoints := []db.EndpointAsset{{ID: 1, Method: "delete"}, {ID: 2, Method: ""}, {ID: 3, Method: "*"}, {ID: 4, Method: "GET"}, {ID: 5, Method: "PROPFIND"}}
	kept, n, allowed := coverageWithoutUnapprovedMethods(endpoints, func() []string { return []string{"GET", "POST"} })
	if n != 1 || len(kept) != 4 || kept[0].ID != 2 || strings.Join(allowed, ",") != "GET,POST" {
		t.Fatalf("메서드 거르기 틀림: n=%d kept=%v allowed=%v", n, kept, allowed)
	}
}

// Planner 상황 입력은 승인 메서드를 알린다. 목록이 없으면 입력 바이트를 바꾸지 않는다.
func TestRenderE2HTTPModelMethods(t *testing.T) {
	if got := renderE2HTTPModelMethods(nil); got != "" {
		t.Fatalf("빈 목록에 안내를 붙임: %q", got)
	}
	got := renderE2HTTPModelMethods([]string{"GET", "HEAD", "POST"})
	for _, w := range []string{"[Approved methods]", "only these HTTP methods: GET, HEAD, POST", "E2 refuses any other method", "not counted for the coverage goals"} {
		if !strings.Contains(got, w) {
			t.Fatalf("안내에 %q 없음: %q", w, got)
		}
	}
}
