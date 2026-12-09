package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

// 쓰기 승인 회차의 제안 함수 흉내. 파괴 단어 경로는 E²처럼 아무 메서드도 제안하지 않는다.
func writeRunSuggestions(asked *[]string) E2HTTPMethodSuggestions {
	return func(path string) []string {
		*asked = append(*asked, path)
		if strings.Contains(path, "delete") {
			return nil
		}
		return []string{"GET", "PATCH", "POST", "PUT"}
	}
}

func methodGapEndpoints() []db.EndpointAsset {
	return []db.EndpointAsset{
		{ID: 1, URL: "https://t.test/api/users/1", Method: "GET"},
		{ID: 2, URL: "https://t.test/api/users/2", Method: "GET"},
		{ID: 3, URL: "https://t.test/api/orders", Method: "POST"},
		{ID: 4, URL: "https://t.test/api/books/%7Bid%7D", Method: "GET"},
		{ID: 5, URL: "https://t.test/api/users/1/delete", Method: "GET"},
		{ID: 6, URL: "https://t.test/api/misc", Method: ""},
		{ID: 7, URL: "http://[::1", Method: "GET"},
		{ID: 9, URL: "https://t.test/api/accounts/alice@example.com", Method: "GET"},
	}
}

// 다른 메서드 제안(B 12번): 경로 틀마다 제안 메서드에서 발견한 메서드와 이 회차에 보낸 메서드를 뺀다. 같은 틀의 다른 ID로 보낸
// 요청도 보낸 것으로 친다. 쓰기로만 발견한 경로가 먼저 온다.
func TestMethodGapsWriteRun(t *testing.T) {
	sent := []E2HTTPSentRequest{
		{Method: "GET", Path: "/api/users/7"},                  // 같은 틀의 다른 ID
		{Method: "PUT", Path: "/api/users/1"},                  // 같은 경로
		{Method: "PUT", Path: "/api/users/1"},                  // 중복 송신은 sent 한 번
		{Method: "get", Path: "/api/orders"},                   // 소문자 메서드
		{Method: "PATCH", Path: "/api/books/9"},                // 틀 조각 자산
		{Method: "POST", Path: ""},                             // 경로를 남기지 못한 송신은 어느 경로에도 붙이지 않는다
		{Method: "PUT", Path: "/api/accounts/bob@example.com"}, // 같은 틀(이메일 조각)의 다른 값
	}
	var asked []string
	rows, omitted := methodGaps(methodGapEndpoints(), sent, writeRunSuggestions(&asked))
	want := []methodGapPath{
		{Path: "/api/orders", Discovered: []string{"POST"}, Sent: []string{"GET"}, Untried: []string{"PATCH", "PUT"}},
		{Path: "/api/accounts/{email}", Discovered: []string{"GET"}, Sent: []string{"PUT"}, Untried: []string{"PATCH", "POST"}},
		{Path: "/api/books/%7Bid%7D", Discovered: []string{"GET"}, Sent: []string{"PATCH"}, Untried: []string{"POST", "PUT"}},
		{Path: "/api/misc", Untried: []string{"GET", "PATCH", "POST", "PUT"}},
		{Path: "/api/users/{number}", Discovered: []string{"GET"}, Sent: []string{"GET", "PUT"}, Untried: []string{"PATCH", "POST"}},
	}
	gotJSON, _ := json.Marshal(rows)
	wantJSON, _ := json.Marshal(want)
	if string(gotJSON) != string(wantJSON) || omitted != 0 {
		t.Fatalf("행:\n got=%s\nwant=%s omitted=%d", gotJSON, wantJSON, omitted)
	}
	// 제안 판정은 틀이 아니라 실제 경로 표본으로 묻는다(자리 표시는 대상 경로가 아니다). 틀 조각 자산만 있으면 그 경로다.
	for _, p := range []string{"/api/users/1", "/api/orders", "/api/books/%7Bid%7D", "/api/users/1/delete", "/api/misc"} {
		if !slices.Contains(asked, p) {
			t.Errorf("제안 판정을 %s로 묻지 않음: %v", p, asked)
		}
	}
	if slices.Contains(asked, "/api/users/{number}") {
		t.Errorf("자리 표시 틀로 제안 판정을 물음: %v", asked)
	}
}

// 읽기 회차는 GET만 제안한다. GET으로 발견했거나 이미 GET을 보낸 경로는 빠지고, 쓰기로만 발견한 경로의 GET이 남는다.
func TestMethodGapsReadRun(t *testing.T) {
	readOnly := func(string) []string { return []string{"GET"} }
	endpoints := append(methodGapEndpoints(), db.EndpointAsset{ID: 8, URL: "https://t.test/api/profile", Method: "PUT"})
	rows, _ := methodGaps(endpoints, []E2HTTPSentRequest{{Method: "GET", Path: "/api/orders"}}, readOnly)
	var got []string
	for _, r := range rows {
		got = append(got, r.Path+" "+strings.Join(r.Untried, ","))
	}
	if want := []string{"/api/profile GET", "/api/misc GET"}; !slices.Equal(got, want) {
		t.Fatalf("읽기 회차 행: %v, 기대 %v", got, want)
	}
	// 사용자 승인 모드(제안 없음)는 행이 없다.
	if rows, omitted := methodGaps(endpoints, nil, func(string) []string { return nil }); len(rows) != 0 || omitted != 0 {
		t.Fatalf("제안 없음: %v %d", rows, omitted)
	}
}

// 범위 기록의 넓은 ID 일치는 숫자↔UUID, {id}↔/search도 맞춘다. 다른 기능의 송신을 같은 틀의
// 완료로 세면 안 보낸 메서드가 목록에서 사라지므로 method_gaps는 ID 종류와 틀 조각 값을 좁혀 본다.
func TestMethodGapsSentKeepsDistinctFunctions(t *testing.T) {
	endpoints := []db.EndpointAsset{
		{URL: "https://t.test/api/users/12", Method: "GET"},
		{URL: "https://t.test/api/books/%7Bid%7D", Method: "GET"},
	}
	sent := []E2HTTPSentRequest{
		{Method: "PUT", Path: "/api/users/0b6c4f5e-3f1a-4d8c-9f3e-1a2b3c4d5e6f"},
		{Method: "PUT", Path: "/api/books/search"},
	}
	suggest := func(string) []string { return []string{"PUT"} }
	rows, _ := methodGaps(endpoints, sent, suggest)
	if len(rows) != 2 || rows[0].Path != "/api/books/%7Bid%7D" || rows[1].Path != "/api/users/{number}" ||
		!slices.Equal(rows[0].Untried, []string{"PUT"}) || !slices.Equal(rows[1].Untried, []string{"PUT"}) {
		t.Fatalf("다른 기능 송신 뒤 남은 제안: %#v", rows)
	}
	sent = append(sent, E2HTTPSentRequest{Method: "PUT", Path: "/api/books/9"}, E2HTTPSentRequest{Method: "PUT", Path: "/api/users/13"})
	if rows, _ := methodGaps(endpoints, sent, suggest); len(rows) != 0 {
		t.Fatalf("같은 ID 종류 송신 뒤 남은 제안: %#v", rows)
	}
}

func TestMethodGapsTemplatedPathKeepsConcreteIDKind(t *testing.T) {
	endpoints := []db.EndpointAsset{{URL: "https://t.test/api/users/12/%7Bid%7D", Method: "GET"}}
	suggest := func(string) []string { return []string{"PUT"} }
	otherKind := []E2HTTPSentRequest{{Method: "PUT", Path: "/api/users/0b6c4f5e-3f1a-4d8c-9f3e-1a2b3c4d5e6f/13"}}
	rows, _ := methodGaps(endpoints, otherKind, suggest)
	if len(rows) != 1 || !slices.Equal(rows[0].Untried, []string{"PUT"}) {
		t.Fatalf("UUID request filled numeric segment: %#v", rows)
	}
	rows, _ = methodGaps(endpoints, []E2HTTPSentRequest{{Method: "PUT", Path: "/api/users/14/13"}}, suggest)
	if len(rows) != 0 {
		t.Fatalf("same numeric kind did not fill templated path: %#v", rows)
	}
}

func TestMethodGapsHeadDiscoveryIsNotWriteOnly(t *testing.T) {
	endpoints := []db.EndpointAsset{
		{URL: "https://t.test/a-head", Method: "HEAD"},
		{URL: "https://t.test/z-write", Method: "POST"},
		{URL: "https://t.test/b-read", Method: "GET"},
	}
	rows, _ := methodGaps(endpoints, nil, func(string) []string { return []string{"GET", "PUT"} })
	if len(rows) != 3 || rows[0].Path != "/z-write" || rows[1].Path != "/a-head" || rows[2].Path != "/b-read" {
		t.Fatalf("HEAD was ranked as a write-only discovery: %#v", rows)
	}
}

// 명시적 username 틀은 숫자·UUID가 아닌 이름도 같은 자리로 본다. 실제 이름 자산도 그 틀로 묶어
// 보낸 PUT 뒤에 이미 보낸 쓰기를 다시 untried로 안내하지 않는다.
func TestMethodGapsUsernameTemplateCountsSentName(t *testing.T) {
	endpoints := []db.EndpointAsset{
		{URL: "https://t.test/users/v1/%7Busername%7D", Method: "GET"},
		{URL: "https://t.test/users/v1/name1", Method: "GET"},
		{URL: "https://t.test/users/v1/name2", Method: "GET"},
	}
	suggest := func(string) []string { return []string{"PUT"} }
	rows, omitted := methodGaps(endpoints, nil, suggest)
	if len(rows) != 1 || omitted != 0 || rows[0].Path != "/users/v1/%7Busername%7D" {
		t.Fatalf("concrete usernames did not group under the explicit template: %#v omitted=%d", rows, omitted)
	}
	for _, sentName := range []string{"name1", "name2"} {
		rows, _ = methodGaps(endpoints, []E2HTTPSentRequest{{Method: "PUT", Path: "/users/v1/" + sentName}}, suggest)
		if len(rows) != 0 {
			t.Fatalf("PUT for %s remained untried: %#v", sentName, rows)
		}
	}
}

// 명시적 이름 틀 옆에 로그인·가입처럼 다른 메서드로 발견된 정적 경로가 있으면
// 그 경로를 이름 틀에 묶거나 그 경로의 송신으로 틀의 제안을 지우지 않는다.
func TestMethodGapsUsernameTemplateKeepsStaticSiblings(t *testing.T) {
	endpoints := []db.EndpointAsset{
		{URL: "https://t.test/users/v1/_debug", Method: "GET"},
		{URL: "https://t.test/users/v1/login", Method: "POST"},
		{URL: "https://t.test/users/v1/register", Method: "POST"},
		{URL: "https://t.test/users/v1/%7Busername%7D", Method: "GET"},
		{URL: "https://t.test/users/v1/%7Busername%7D", Method: "DELETE"},
		{URL: "https://t.test/users/v1/name1", Method: "GET"},
	}
	suggest := func(string) []string { return []string{"GET", "POST", "PUT"} }
	sent := []E2HTTPSentRequest{{Method: "POST", Path: "/users/v1/login"}, {Method: "PUT", Path: "/users/v1/register"}}
	rows, omitted := methodGaps(endpoints, sent, suggest)
	if len(rows) != 5 || omitted != 0 {
		t.Fatalf("static siblings were merged into username template: %#v omitted=%d", rows, omitted)
	}
	byPath := map[string]methodGapPath{}
	for _, row := range rows {
		byPath[row.Path] = row
	}
	for _, path := range []string{"/users/v1/_debug", "/users/v1/login", "/users/v1/register", "/users/v1/name1"} {
		if _, ok := byPath[path]; !ok {
			t.Fatalf("static or concrete path disappeared: %s, rows=%#v", path, rows)
		}
	}
	template := "/users/v1/%7Busername%7D"
	if row, ok := byPath[template]; !ok || !slices.Contains(row.Untried, "PUT") || slices.Contains(row.Sent, "PUT") || slices.Contains(row.Discovered, "POST") {
		t.Fatalf("another function's PUT or POST changed username gap: %#v", row)
	}
	if row := byPath["/users/v1/register"]; !slices.Contains(row.Sent, "PUT") || slices.Contains(row.Untried, "PUT") {
		t.Fatalf("register PUT was not counted in its own row: %#v", row)
	}
	sent = append(sent, E2HTTPSentRequest{Method: "PUT", Path: "/users/v1/name1"})
	rows, _ = methodGaps(endpoints, sent, suggest)
	for _, row := range rows {
		if row.Path == template && (!slices.Contains(row.Sent, "PUT") || slices.Contains(row.Untried, "PUT")) {
			t.Fatalf("username PUT did not count in explicit template: %#v", row)
		}
	}
}

func TestMethodGapsLimit(t *testing.T) {
	var endpoints []db.EndpointAsset
	for i := 0; i < methodGapsMaxPaths+5; i++ {
		endpoints = append(endpoints, db.EndpointAsset{ID: int64(i + 1), URL: fmt.Sprintf("https://t.test/api/r%02d", i), Method: "GET"})
	}
	var asked []string
	rows, omitted := methodGaps(endpoints, nil, writeRunSuggestions(&asked))
	if len(rows) != methodGapsMaxPaths || omitted != 5 || rows[0].Path != "/api/r00" {
		t.Fatalf("상한: 행 %d omitted %d 첫 행 %v", len(rows), omitted, rows[0])
	}
	block := boundedMethodGapsBlock(rows, omitted, false)
	if block["omitted"] != 5 || len(block["paths"].([]methodGapPath)) != methodGapsMaxPaths {
		t.Fatalf("행 상한이 블록에 전파되지 않음: %#v", block)
	}
}

func TestMethodGapsByteLimit(t *testing.T) {
	rows := []methodGapPath{{Path: "/api/" + strings.Repeat("x", methodGapsMaxBytes), Untried: []string{"GET"}}}
	block := boundedMethodGapsBlock(rows, 0, true)
	raw, err := json.Marshal(block)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > methodGapsMaxBytes || block["omitted"] != 1 || block["endpoints_truncated"] != true {
		t.Fatalf("바이트 상한 뒤 블록: %d %#v", len(raw), block)
	}
	paths, ok := block["paths"].([]methodGapPath)
	if !ok || len(paths) != 0 {
		t.Fatalf("긴 행이 남음: %#v", block["paths"])
	}
	partial := boundedMethodGapsBlock(nil, 0, true)
	partialJSON, _ := json.Marshal(partial)
	if !strings.Contains(string(partialJSON), `"paths":[]`) || !strings.Contains(string(partialJSON), `"endpoints_truncated":true`) ||
		!strings.Contains(string(partialJSON), "does not prove") {
		t.Fatalf("잘린 자산 목록의 빈 앞부분: %s", partialJSON)
	}
}

// method_gaps는 진단 Planner 문맥(제안·송신 기록 함수)이 있을 때만 생긴다. 송신 기록이나 endpoint 자산을 읽지 못하면 0건 대신
// 빠진 칸으로 표시한다. Worker 보기에는 블록도 빠진 칸 이름도 싣지 않는다.
func TestGraphOverviewMethodGapsUnavailable(t *testing.T) {
	closed := closedOverviewDB(t)
	tools := NewToolSet(closed.Exploration(4242), "planner")
	tools.as = closed.Assets()
	tools.taskID = 1
	suggest := WithE2HTTPMethodSuggestions(context.Background(), func(string) []string { return []string{"GET"} })
	for name, tc := range map[string]struct {
		ctx  context.Context
		miss bool
	}{
		"문맥 없음":      {context.Background(), false},
		"제안만":        {suggest, false},
		"송신 기록 못 읽음": {WithE2HTTPSentRequests(suggest, func() ([]E2HTTPSentRequest, bool) { return nil, false }), true},
		"자산 못 읽음":    {WithE2HTTPSentRequests(suggest, func() ([]E2HTTPSentRequest, bool) { return nil, true }), true},
	} {
		overview := tools.graphOverviewData(tc.ctx)
		if _, ok := overview["method_gaps"]; ok {
			t.Errorf("%s: 읽지 못했는데 method_gaps가 있음", name)
		}
		fields, _ := overview["unavailable"].(map[string]any)["fields"].([]string)
		if slices.Contains(fields, "method_gaps") != tc.miss {
			t.Errorf("%s: 빠진 칸 %v", name, fields)
		}
		if tc.miss {
			worker := renderWorkerGraphOverview(tools.graphOverviewData(tc.ctx))
			if strings.Contains(worker, "method_gaps") {
				t.Errorf("%s: Worker 보기에 method_gaps 이름", name)
			}
		}
	}
}

// 실제 PostgreSQL 작업 범위의 endpoint 자산으로 graph_overview에 method_gaps가 실리고, Worker 보기에는 빠진다.
func TestGraphOverviewMethodGapsPostgres(t *testing.T) {
	pg := coveragePG(t)
	task, err := pg.CreateTask("method gaps", "synthetic only", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	assets := pg.Assets()
	domain := fmt.Sprintf("method-gaps-%d.invalid", task.ID)
	if _, err := assets.AddAgentScope(task.ID, "root_domain", domain, "test", "agent"); err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, ep := range []struct{ path, method string }{{"/api/orders", "POST"}, {"/api/users/3", "GET"}} {
		id, err := assets.UpsertEndpoint(db.UpsertEndpointReq{URL: "http://" + domain + ep.path, Method: ep.method, TaskID: task.ID})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	t.Cleanup(func() {
		_ = pg.DeleteTask(task.ID)
		_, _ = assets.DeleteByIDs(ids)
		_, _ = pg.Exec("DELETE FROM explorations WHERE id=$1", task.ExplorationID)
	})
	tools := NewToolSet(pg.Exploration(task.ExplorationID), "planner")
	tools.as = assets
	tools.taskID = task.ID
	ctx := WithE2HTTPSentRequests(WithE2HTTPMethodSuggestions(t.Context(), func(string) []string { return []string{"GET", "PUT"} }),
		func() ([]E2HTTPSentRequest, bool) {
			return []E2HTTPSentRequest{{Method: "GET", Path: "/api/users/4"}}, true
		})
	overview := tools.graphOverviewData(ctx)
	raw, err := json.Marshal(overview["method_gaps"])
	if err != nil {
		t.Fatal(err)
	}
	want := `{"note":"` + methodGapsNote + `","paths":[{"path":"/api/orders","discovered":["POST"],"untried":["GET","PUT"]},` +
		`{"path":"/api/users/{number}","discovered":["GET"],"sent":["GET"],"untried":["PUT"]}]}`
	if string(raw) != want {
		t.Fatalf("method_gaps:\n got=%s\nwant=%s", raw, want)
	}
	if worker := renderWorkerGraphOverview(tools.graphOverviewData(ctx)); strings.Contains(worker, "method_gaps") || strings.Contains(worker, "untried") {
		t.Fatal("Worker 보기에 method_gaps가 실림")
	}
	// 자산은 읽히는데 송신 기록만 못 읽으면 "아무것도 안 보냄"으로 계산하지 않고 빠진 칸으로 남긴다.
	lost := WithE2HTTPSentRequests(WithE2HTTPMethodSuggestions(t.Context(), func(string) []string { return []string{"GET", "PUT"} }),
		func() ([]E2HTTPSentRequest, bool) { return nil, false })
	overview = tools.graphOverviewData(lost)
	fields, _ := overview["unavailable"].(map[string]any)["fields"].([]string)
	if _, ok := overview["method_gaps"]; ok || !slices.Contains(fields, "method_gaps") {
		t.Fatalf("송신 기록 못 읽음: method_gaps=%v 빠진 칸=%v", overview["method_gaps"], fields)
	}
}

// 잘린 자산 목록의 앞 5000개에 제안할 빈칸이 없어도 목록이 불완전하다는 블록은 남아야 한다.
func TestGraphOverviewMethodGapsTruncatedWithoutRowsPostgres(t *testing.T) {
	pg := coveragePG(t)
	task, err := pg.CreateTask("truncated method gaps", "synthetic only", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	assets := pg.Assets()
	domain := fmt.Sprintf("method-gaps-truncated-%d.invalid", task.ID)
	if _, err := assets.AddAgentScope(task.ID, "root_domain", domain, "test", "agent"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = pg.DeleteTask(task.ID)
		_, _ = pg.Exec(`DELETE FROM assets WHERE type='endpoint' AND root_domain=$1`, domain)
		_, _ = pg.Exec("DELETE FROM explorations WHERE id=$1", task.ExplorationID)
	})
	if _, err := pg.Exec(`INSERT INTO assets(type,domain,root_domain,url,method,task_ids)
		SELECT 'endpoint',$1,$1,'https://' || $1 || '/api/r' || n::text,'GET',ARRAY[$2]::bigint[]
		FROM generate_series(1,$3) AS n`, domain, task.ID, coverageMaxEndpoints+1); err != nil {
		t.Fatal(err)
	}
	tools := NewToolSet(pg.Exploration(task.ExplorationID), "planner")
	tools.as = assets
	tools.taskID = task.ID
	ctx := WithE2HTTPSentRequests(WithE2HTTPMethodSuggestions(t.Context(), func(string) []string { return []string{"GET"} }),
		func() ([]E2HTTPSentRequest, bool) { return nil, true })
	overview := tools.graphOverviewData(ctx)
	block, ok := overview["method_gaps"].(map[string]any)
	if !ok || block["endpoints_truncated"] != true || !strings.Contains(block["note"].(string), "does not prove") {
		t.Fatalf("truncated empty inventory disappeared: %#v", overview["method_gaps"])
	}
	paths, ok := block["paths"].([]methodGapPath)
	if !ok || len(paths) != 0 {
		t.Fatalf("truncated inventory has unexpected rows: %#v", block["paths"])
	}
}
