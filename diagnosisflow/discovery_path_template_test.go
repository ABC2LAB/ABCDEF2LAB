package diagnosisflow

import (
	"context"
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// 경로 틀은 {name}·:name·<name>·<conv:name> 조각을 {name}으로 바꾸고, 검사용 경로에는 값 자리 표시를 넣는다. 값 자리가 없거나
// 리터럴 조각에 틀 글자가 섞였거나 경로 모양이 아니면 받지 않는다(작업 74).
func TestParsePathTemplate(t *testing.T) {
	for raw, want := range map[string][2]string{
		"/read/users/{username}":          {"/read/users/{username}", "/read/users/x"},
		"/read/orders/:orderId/items":     {"/read/orders/{orderId}/items", "/read/orders/x/items"},
		"/read/books/<int:id>":            {"/read/books/{id}", "/read/books/x"},
		"/read/books/<title>/{book.part}": {"/read/books/{title}/{book.part}", "/read/books/x/x"},
	} {
		canonical, probe, ok := parsePathTemplate(raw)
		if !ok || canonical != want[0] || probe != want[1] {
			t.Fatalf("%s → %q %q %v, want %v", raw, canonical, probe, ok, want)
		}
		if !canonicalPathTemplate(canonical) || !pathHasTemplateSyntax(raw) {
			t.Fatalf("%s must be recognized as a template", raw)
		}
	}
	for _, raw := range []string{
		"/read/users",                 // 값 자리 없음
		"/read/{}",                    // 빈 이름
		"/read/{a b}",                 // 이름 형식
		"/read/x{id}",                 // 리터럴과 섞임
		"/read/:",                     // 이름 없음
		"/read/{id}}",                 // 괄호 짝
		"read/{id}",                   // 상대 경로
		"//evil.test/{id}",            // 다른 host
		"/read/{id}?q=1",              // 질의
		"/read/{id}#f",                // 조각
		"/read/" + longTemplatePath(), // 경로 상한
		// 값 자리가 있어도 리터럴 조각에 틀 글자가 섞이면 뒤의 resolve에 기대지 않고 버린다.
		"/read/x{id}/{name}",
		"/read/a}/{id}",
		"/read/<b/{id}",
		"/read/b>/{id}",
		"/read/:a-b/{id}",
	} {
		if _, _, ok := parsePathTemplate(raw); ok {
			t.Fatalf("%s must be rejected", raw)
		}
	}
	if canonicalPathTemplate("/read/users/x") || canonicalPathTemplate("/read/orders/:id") {
		t.Fatal("only the canonical {name} form counts as a stored template")
	}
}

func longTemplatePath() string { return "{" + strings.Repeat("a", 60) + "}/" + strings.Repeat("b", 80) }

func inventoryByRoute(c *Controller) map[string]DiscoveryEvidence {
	out := map[string]DiscoveryEvidence{}
	for _, f := range c.DiscoveryInventory() {
		out[f.Method+" "+f.Path] = f
	}
	return out
}

// 틀 보고는 요청 끝점을 만들지 않고 보호 발견 목록에 추정 근거로 남는다. 같은 틀을 다시 보고하면 이름을 합친다. 리터럴 조각이
// 승인 범위 밖·제외 경로·승인 메서드 밖·인코딩·점 조각이면 구체 경로처럼 버린다(작업 74).
func TestReportStaticStoresPathTemplatesAsInputEvidence(t *testing.T) {
	c, store := flowFixture(t, Auto)
	ctx := context.Background()
	before, _ := c.Snapshot()
	n, err := c.ReportStatic(ctx, []Discovery{
		{Method: "GET", Path: "/read/users/{username}"},
		{Method: "POST", Path: "/read/orders/:orderId/items", BodyKeys: []string{"qty"}, ContentType: "application/json"},
		{Method: "GET", Path: "/read/books/<int:id>", QueryKeys: []string{"fields"}},
	})
	if err != nil || n != 3 {
		t.Fatalf("accepted=%d err=%v", n, err)
	}
	if n, err := c.ReportStatic(ctx, []Discovery{{Method: "GET", Path: "/read/users/{username}", QueryKeys: []string{"expand"}}}); err != nil || n != 1 {
		t.Fatalf("second report accepted=%d err=%v", n, err)
	}
	after, _ := c.Snapshot()
	if len(after.Endpoints) != len(before.Endpoints) || after.Counts.DiscoveriesDropped != 0 {
		t.Fatalf("templates must not become request endpoints: endpoints %d→%d dropped %d", len(before.Endpoints), len(after.Endpoints), after.Counts.DiscoveriesDropped)
	}
	inv := inventoryByRoute(c)
	if f, ok := inv["POST /read/orders/{orderId}/items"]; !ok || f.Confidence != "inferred" || !f.InScope || f.Kind != discoveryKind || strings.Join(f.BodyKeys, ",") != "qty" || f.ContentType != "application/json" {
		t.Fatalf("stored template: %+v (%v)", f, ok)
	}
	if f, ok := inv["GET /read/users/{username}"]; !ok || strings.Join(f.QueryKeys, ",") != "expand" {
		t.Fatalf("a repeated template report must merge: %+v (%v)", f, ok)
	}
	if _, ok := inv["GET /read/books/{id}"]; !ok {
		t.Fatalf("angle template must be stored canonically: %v", inv)
	}
	if len(store.records["prep-owned"].DiscoveryInventory) != len(inv) {
		t.Fatal("templates must be persisted with the record")
	}

	bad := []Discovery{
		{Method: "GET", Path: "/other/{id}"},                           // 승인 경로 밖
		{Method: "GET", Path: "/read/excluded/{id}"},                   // 제외 경로
		{Method: "DELETE", Path: "/read/items/{id}"},                   // 승인 메서드 밖
		{Method: "GET", Path: "/read/%2e%2e/{id}"},                     // 인코딩
		{Method: "GET", Path: "/read/../admin/{id}"},                   // 점 조각
		{Method: "GET", Path: "/read/x{id}"},                           // 틀 모양 아님
		{Method: "GET", Path: "/read/{a b}"},                           // 이름 형식
		{Method: "GET", Path: "/read/{id}", BodyKeys: []string{`"q"`}}, // 키 형식
	}
	n, err = c.ReportStatic(ctx, bad)
	if err != nil || n != 0 {
		t.Fatalf("bad templates accepted=%d err=%v", n, err)
	}
	if s, _ := c.Snapshot(); s.Counts.DiscoveriesDropped != uint64(len(bad)) {
		t.Fatalf("dropped=%d want %d", s.Counts.DiscoveriesDropped, len(bad))
	}
	if got := inventoryByRoute(c); len(got) != len(inv) {
		t.Fatalf("rejected templates stored: %v", got)
	}
}

func diagnosingWithTemplates(t *testing.T, mode string) *Controller {
	t.Helper()
	c, _ := flowFixture(t, mode)
	if n, err := c.ReportStatic(context.Background(), []Discovery{
		{Method: "GET", Path: "/read/users/{username}", QueryKeys: []string{"expand"}},
		{Method: "GET", Path: "/read/users/{username}", Source: SourceAPIReconRuntime, QueryKeys: []string{"fields"}},
		{Method: "POST", Path: "/read/orders/:orderId/items", BodyKeys: []string{"qty"}},
		{Method: "GET", Path: "/read/ws/{room}", Transport: "websocket"},
		{Method: "GET", Path: "/read/files/{name}"},
	}); err != nil || n != 5 {
		t.Fatalf("accepted=%d err=%v", n, err)
	}
	c.mu.Lock()
	c.record.Snapshot.Stage = "diagnosing"
	c.record.Snapshot.Endpoints = append(c.record.Snapshot.Endpoints,
		Endpoint{ID: endpointID(c.origin, "GET", "/read/items/42"), Method: "GET", Path: "/read/items/42", Kind: "api", Source: SourceAPIReconRuntime, InScope: true, Change: "possible", Selected: true},
		Endpoint{ID: endpointID(c.origin, "GET", "/read/users/alice"), Method: "GET", Path: "/read/users/alice", Kind: "api", Source: SourceAPIReconRuntime, InScope: true, Change: "possible", Selected: true})
	c.mu.Unlock()
	return c
}

func countSelected(c *Controller) int {
	n := 0
	for _, e := range c.record.Snapshot.Endpoints {
		if e.Selected {
			n++
		}
	}
	return n
}

// 자동 모드 진단의 모델 끝점 데이터는 끝점 행 뒤에 틀 행(끝점 참조 없음, 같은 틀의 보고는 합침, HTTP 아닌 틀 뺌)을 싣고, 객체
// ID 모양 조각이 있는 끝점 행에 path_template을 붙인다. 지시 문장은 틀 행을 고른 끝점 참조에 넣지 않고 path_template이
// 입력이라는 것을 알린다(작업 74).
func TestModelInputShowsPathTemplatesInAutoMode(t *testing.T) {
	c := diagnosingWithTemplates(t, Auto)
	instructions, data := c.ModelInput(func(b []byte) []byte { return b })
	var rows []map[string]any
	if err := json.Unmarshal([]byte(data), &rows); err != nil {
		t.Fatal(err)
	}
	var templates []string
	for i, row := range rows {
		if _, ok := row["endpoint_ref"]; ok {
			if len(templates) > 0 {
				t.Fatalf("endpoint row %d after template rows", i)
			}
			if row["path"] == "/read/items/42" && row["path_template"] != "/read/items/{number}" {
				t.Fatalf("object ID segment must be marked: %v", row)
			}
			if _, ok := row["path_template"]; ok && row["path"] == "/read/users/alice" {
				t.Fatalf("a name segment is not an object ID shape; the template row carries it: %v", row)
			}
			continue
		}
		templates = append(templates, row["method"].(string)+" "+row["path_template"].(string))
		if row["path_template"] == "/read/users/{username}" && !reflect.DeepEqual(row["query_keys"], []any{"expand", "fields"}) {
			t.Fatalf("reports of the same template must merge: %v", row)
		}
	}
	want := []string{"GET /read/files/{name}", "POST /read/orders/{orderId}/items", "GET /read/users/{username}"}
	if !reflect.DeepEqual(templates, want) {
		t.Fatalf("template rows = %v, want %v", templates, want)
	}
	if !strings.Contains(instructions, "path_template marks path segments that take a value") || !strings.Contains(instructions, "Rows with path_template but no endpoint_ref are route shapes") {
		t.Fatalf("instructions must explain path_template: %s", instructions)
	}
	refs := instructions[strings.Index(instructions, "Selected endpoint references (JSON): "):]
	if strings.Count(refs, "endpoint-") != countSelected(c) {
		t.Fatalf("template rows must not be listed as selected endpoints: %s", refs)
	}
}

// 수동 모드는 고른 끝점만 시험하므로 틀 행·틀 자산을 싣지 않는다. 객체 ID 조각 표시는 같은 범위 규칙(같은 종류의 ID 조각)이라
// 싣는다.
func TestModelInputOmitsPathTemplatesInManualMode(t *testing.T) {
	c := diagnosingWithTemplates(t, Manual)
	instructions, data := c.ModelInput(func(b []byte) []byte { return b })
	if strings.Contains(data, "{username}") || strings.Contains(instructions, "Rows with path_template but no endpoint_ref") {
		t.Fatalf("manual mode must not carry template rows: %s", data)
	}
	if !strings.Contains(data, `"path_template":"/read/items/{number}"`) || !strings.Contains(instructions, "path_template marks path segments") {
		t.Fatalf("object ID marking stays in manual mode: %s", data)
	}
	for _, e := range c.CoverageEndpoints() {
		if strings.Contains(e.URL, "{") {
			t.Fatalf("manual mode must not add template coverage assets: %+v", e)
		}
	}
}

// path_template 칸이 실린 행이 없으면 지시 문장에 설명을 붙이지 않는다.
func TestInstructionsOmitPathTemplateNoticeWithoutMarkedRows(t *testing.T) {
	c, _ := flowFixture(t, Manual)
	if strings.Contains(c.Instructions(), "path_template") {
		t.Fatal("no marked rows, no notice")
	}
}

// 탐색 중 보호 목록에 쌓인 틀은 진단 단계 전에는 모델 목록과 시험 범위에 나타나지 않는다.
func TestPathTemplatesAppearOnlyDuringDiagnosis(t *testing.T) {
	c, _ := flowFixture(t, Auto)
	if n, err := c.ReportStatic(context.Background(), []Discovery{{Method: "GET", Path: "/read/items/{id}"}}); err != nil || n != 1 {
		t.Fatalf("report: %d %v", n, err)
	}
	if strings.Contains(c.SelectedData(), "path_template") || len(c.CoverageEndpoints()) != 0 {
		t.Fatal("template exposed before diagnosis")
	}
	c.mu.Lock()
	c.record.Snapshot.Stage = "diagnosing"
	c.mu.Unlock()
	if !strings.Contains(c.SelectedData(), "path_template") || len(c.CoverageEndpoints()) != 1 {
		t.Fatal("template missing during diagnosis")
	}
}

// 틀 보고는 보호 목록의 틀 몫(수·바이트 4분의 1)까지만 들어간다. 넘친 틀은 틀 빠짐으로 따로 세고, 형식 오류나 목록 빠짐으로
// 세지 않으며 탐색을 부분으로 만들지 않는다.
func TestReportPathTemplateInventoryShare(t *testing.T) {
	longKeys := make([]string, maxDiscoveryKeys)
	for i := range longKeys {
		longKeys[i] = "q" + strconv.Itoa(i) + strings.Repeat("x", 56)
	}
	for _, tc := range []struct {
		name, suffix string
		keys         []string
		wantCountCap bool
	}{
		{name: "count", suffix: "", wantCountCap: true},
		{name: "bytes", suffix: "/" + strings.Repeat("a", 20), keys: longKeys},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _ := flowFixture(t, Auto)
			accepted := reportTemplates(t, c, 320, tc.suffix, tc.keys)
			s, _ := c.Snapshot()
			inv := c.DiscoveryInventory()
			raw, _ := json.Marshal(inv)
			if accepted != len(inv) || s.Counts.InventoryStored != len(inv) || s.Counts.PathTemplatesOmitted != uint64(320-accepted) || s.Counts.InventoryOmitted != 0 || s.Counts.DiscoveriesDropped != 0 || s.ExplorationPartial || len(raw) > maxPathTemplateInventoryBytes {
				t.Fatalf("accepted=%d stored=%d template_omitted=%d omitted=%d dropped=%d partial=%v bytes=%d", accepted, s.Counts.InventoryStored, s.Counts.PathTemplatesOmitted, s.Counts.InventoryOmitted, s.Counts.DiscoveriesDropped, s.ExplorationPartial, len(raw))
			}
			if tc.wantCountCap && len(inv) != maxPathTemplateInventory || !tc.wantCountCap && (len(inv) >= maxPathTemplateInventory || s.Counts.PathTemplatesOmitted == 0) {
				t.Fatalf("unexpected share: stored=%d template_omitted=%d", len(inv), s.Counts.PathTemplatesOmitted)
			}
		})
	}
}

// 틀 보고가 먼저 와도 관찰(observed) 근거는 틀 몫을 뺀 나머지 수만큼 빠짐 없이 들어간다(#1303 감독 리뷰 P3). 목록이 관찰로 찬
// 뒤 온 틀은 틀 빠짐으로만 센다.
func TestPathTemplatesLeaveInventoryRoomForObservations(t *testing.T) {
	c, _ := flowFixture(t, Auto)
	reportTemplates(t, c, 320, "", nil)
	rest := maxDiscoveryInventory - maxPathTemplateInventory
	c.mu.Lock()
	for i := range rest {
		ev := observedEvidence(i)
		if i == 0 {
			// 관찰 경로가 틀 모양이어도 틀 몫으로 세지 않는다(틀은 추정 보고로만 들어온다).
			ev.Path = "/seen/{id}"
		}
		if !c.inventoryLocked(ev) {
			c.mu.Unlock()
			t.Fatalf("observation %d omitted after templates", i)
		}
	}
	extra := c.inventoryLocked(observedEvidence(rest))
	c.mu.Unlock()
	s, _ := c.Snapshot()
	if extra || len(c.DiscoveryInventory()) != maxDiscoveryInventory || s.Counts.InventoryOmitted != 1 || !s.ExplorationPartial {
		t.Fatalf("total cap not kept: extra=%v stored=%d omitted=%d partial=%v", extra, len(c.DiscoveryInventory()), s.Counts.InventoryOmitted, s.ExplorationPartial)
	}

	// 관찰이 목록을 다 채운 뒤 온 틀은 탐색 부분 표시를 바꾸지 않고 틀 빠짐으로만 센다.
	full, _ := flowFixture(t, Auto)
	full.mu.Lock()
	for i := range maxDiscoveryInventory {
		full.inventoryLocked(observedEvidence(i))
	}
	full.mu.Unlock()
	if reportTemplates(t, full, 1, "", nil) != 0 {
		t.Fatal("template stored over the total cap")
	}
	s, _ = full.Snapshot()
	if s.Counts.PathTemplatesOmitted != 1 || s.Counts.InventoryOmitted != 0 || s.ExplorationPartial {
		t.Fatalf("template over total cap counted as observation loss: template_omitted=%d omitted=%d partial=%v", s.Counts.PathTemplatesOmitted, s.Counts.InventoryOmitted, s.ExplorationPartial)
	}
}

// 틀 몫 초과만 있었고 실제 탐색 관찰이 저장되었다면 완료 마감은 그대로 COMPLETED다.
func TestPathTemplateOmissionKeepsCompletedExploration(t *testing.T) {
	c, _, reader, binding := explorationFixture(t, Auto)
	if reportTemplates(t, c, 320, "", nil) == 0 {
		t.Fatal("no path templates stored")
	}
	reader.rows[1] = observationFor(binding, 1, "/read")
	if _, err := c.ReportObserved(t.Context(), binding, 1); err != nil {
		t.Fatal(err)
	}
	if err := c.FinishExploration(t.Context(), binding, "completed"); err != nil {
		t.Fatal(err)
	}
	s, _ := c.Snapshot()
	if s.Counts.PathTemplatesOmitted == 0 || s.Counts.InventoryOmitted != 0 || s.ExplorationPartial || s.ExplorationStatus != "COMPLETED" {
		t.Fatalf("template omission changed exploration closure: status=%s partial=%v template_omitted=%d inventory_omitted=%d", s.ExplorationStatus, s.ExplorationPartial, s.Counts.PathTemplatesOmitted, s.Counts.InventoryOmitted)
	}
}

// 이미 있는 틀에 키를 합쳐 틀 몫 바이트를 넘으면 합치지 않고 틀 빠짐으로 센다.
func TestPathTemplateMergeKeepsShareBytes(t *testing.T) {
	c, _ := flowFixture(t, Auto)
	keys := make([]string, maxDiscoveryKeys)
	for i := range keys {
		keys[i] = "k" + strconv.Itoa(i) + strings.Repeat("y", 56)
	}
	stored := reportTemplates(t, c, maxPathTemplateInventory, "", nil)
	before := c.DiscoveryInventory()
	grown := 0
	for i := range stored {
		n, err := c.ReportStatic(context.Background(), []Discovery{{Method: "GET", Path: "/read/t" + strconv.Itoa(i) + "/{id}", QueryKeys: keys}})
		if err != nil {
			t.Fatal(err)
		}
		grown += n
	}
	s, _ := c.Snapshot()
	inv := c.DiscoveryInventory()
	raw, _ := json.Marshal(inv)
	if grown == 0 || grown == stored || len(inv) != len(before) || s.Counts.PathTemplatesOmitted != uint64(stored-grown) || s.Counts.InventoryOmitted != 0 || s.ExplorationPartial || len(raw) > maxPathTemplateInventoryBytes {
		t.Fatalf("merge share: stored=%d grown=%d len=%d template_omitted=%d omitted=%d partial=%v bytes=%d", stored, grown, len(inv), s.Counts.PathTemplatesOmitted, s.Counts.InventoryOmitted, s.ExplorationPartial, len(raw))
	}
}

// reportTemplates는 서로 다른 틀 n개를 32개씩 보고하고 받은 수를 돌려준다.
func reportTemplates(t *testing.T, c *Controller, n int, suffix string, keys []string) int {
	t.Helper()
	accepted := 0
	for start := 0; start < n; start += 32 {
		items := make([]Discovery, 0, 32)
		for i := start; i < n && i < start+32; i++ {
			items = append(items, Discovery{Method: "GET", Path: "/read/t" + strconv.Itoa(i) + suffix + "/{id}", QueryKeys: keys})
		}
		got, err := c.ReportStatic(context.Background(), items)
		if err != nil {
			t.Fatal(err)
		}
		accepted += got
	}
	return accepted
}

// observedEvidence는 탐색 경계가 기록한 관찰 근거 하나다(서로 다른 경로).
func observedEvidence(i int) DiscoveryEvidence {
	return DiscoveryEvidence{Method: "GET", Path: "/seen/" + strconv.Itoa(i), Kind: discoveryKind, Source: "browser_xhr", Confidence: "observed", InScope: true, SessionRef: "session-1", Seq: uint64(i + 1)}
}

// 틀 행은 끝점 행을 다 넣고 남는 자리에만 싣는다. 자리가 모자라면 틀부터 빠지고 끝점 빠짐 수는 늘지 않는다.
func TestModelInputPathTemplatesYieldToEndpoints(t *testing.T) {
	c := diagnosingWithTemplates(t, Auto)
	c.mu.Lock()
	for i := range 400 {
		path := "/read/doc/" + strconv.Itoa(i) + "/" + strings.Repeat("s", 60) + "/{item}"
		c.record.DiscoveryInventory = append(c.record.DiscoveryInventory, DiscoveryEvidence{Method: "GET", Path: path, Kind: discoveryKind, Source: SourceAPIReconStatic, Confidence: "inferred", InScope: true, QueryKeys: []string{"a", "b"}})
	}
	endpoints := countSelected(c)
	c.recordModelOmittedLocked()
	omitted := c.record.Snapshot.Counts.ModelOmitted
	c.mu.Unlock()
	_, data := c.ModelInput(func(b []byte) []byte { return b })
	var rows []map[string]any
	if err := json.Unmarshal([]byte(data), &rows); err != nil || len(data) > MaxSelectedDataBytes {
		t.Fatalf("data over limit (%d bytes) or invalid: %v", len(data), err)
	}
	refs, templates := 0, 0
	for _, row := range rows {
		if _, ok := row["endpoint_ref"]; ok {
			refs++
		} else {
			templates++
		}
	}
	if refs != endpoints || templates == 0 || templates >= 400 {
		t.Fatalf("endpoint rows %d/%d, template rows %d", refs, endpoints, templates)
	}
	if omitted != 0 {
		t.Fatalf("dropped templates must not count as omitted endpoints: %d", omitted)
	}
}

// 구체 끝점 행이 하나라도 빠졌다면 남는 바이트가 있어도 틀 행을 싣지 않는다.
func TestModelInputOmitsTemplatesAfterEndpointTruncation(t *testing.T) {
	c := diagnosingWithTemplates(t, Auto)
	c.mu.Lock()
	for i := range MaxWorkflowEndpoints - countSelected(c) {
		path := "/read/large/" + strconv.Itoa(i) + "/" + strings.Repeat("x", 100)
		c.record.Snapshot.Endpoints = append(c.record.Snapshot.Endpoints, Endpoint{
			ID: endpointID(c.origin, "GET", path), Method: "GET", Path: path, Kind: "api",
			Source: SourceAPIReconRuntime, InScope: true, Change: "possible", Selected: true,
		})
	}
	wantEndpoints := countSelected(c)
	c.mu.Unlock()
	_, data := c.ModelInput(func(b []byte) []byte { return b })
	var rows []map[string]any
	if err := json.Unmarshal([]byte(data), &rows); err != nil {
		t.Fatal(err)
	}
	endpointRows := 0
	for _, row := range rows {
		if _, ok := row["endpoint_ref"]; ok {
			endpointRows++
		} else {
			t.Fatalf("구체 끝점이 빠졌는데 틀 행이 실림: %v", row)
		}
	}
	if endpointRows >= wantEndpoints {
		t.Fatalf("시험 전제: 구체 끝점이 빠지지 않음 (%d/%d)", endpointRows, wantEndpoints)
	}
}

// 자동 모드 진단의 시험 범위 자산에 틀이 들어간다: 프로그램 소유 ID, origin+틀 URL, 값 조각 이름. HTTP 아닌 틀은 뺀다.
func TestCoverageEndpointsIncludePathTemplates(t *testing.T) {
	c := diagnosingWithTemplates(t, Auto)
	c.mu.Lock()
	c.record.DiscoveryInventory = append(c.record.DiscoveryInventory, DiscoveryEvidence{
		Method: "GET", Path: "/read/static/{file}/main.css", Kind: discoveryKind,
		Source: SourceAPIReconStatic, Confidence: "inferred", InScope: true,
	})
	c.mu.Unlock()
	got := map[string]CoverageEndpoint{}
	for _, e := range c.CoverageEndpoints() {
		got[e.Method+" "+e.URL] = e
	}
	users, ok := got["GET https://owned.test/read/users/{username}"]
	if !ok || users.ID != endpointID(c.origin, "GET", "/read/users/{username}") || !reflect.DeepEqual(users.PathParams, []string{"username"}) || !reflect.DeepEqual(users.QueryKeys, []string{"expand", "fields"}) {
		t.Fatalf("template coverage asset: %+v (%v)", users, ok)
	}
	orders := got["POST https://owned.test/read/orders/{orderId}/items"]
	if !reflect.DeepEqual(orders.PathParams, []string{"orderId"}) || !reflect.DeepEqual(orders.BodyKeys, []string{"qty"}) {
		t.Fatalf("template body keys: %+v", orders)
	}
	if _, ok := got["GET https://owned.test/read/ws/{room}"]; ok {
		t.Fatal("non-HTTP template must not become a coverage asset")
	}
	if _, ok := got["GET https://owned.test/read/static/{file}/main.css"]; ok {
		t.Fatal("static resource template must not become a coverage asset")
	}
	if concrete, ok := got["GET https://owned.test/read/items/42"]; !ok || concrete.PathParams != nil {
		t.Fatalf("concrete endpoints carry no template params: %+v (%v)", concrete, ok)
	}
}

// 고른 끝점이 길이 상한을 넘으면 요청 모양을 덜어도 넘칠 때 뒤쪽 행의 path_template부터 빼서 끝점 행을 지킨다.
// path_template은 경로에서 다시 읽을 수 있는 보조 칸이라 끝점보다 먼저 덜어도 된다.
func TestModelInputDropsEndpointPathTemplatesBeforeRows(t *testing.T) {
	c, _ := flowFixture(t, Auto)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.binding.Limits.MaxEndpoints = MaxWorkflowEndpoints
	c.record.Snapshot.Endpoints = nil
	var want []map[string]any
	size := func(withTemplate bool) int {
		rows := make([]map[string]any, 0, len(want))
		for _, row := range want {
			copied := map[string]any{}
			for k, v := range row {
				if k != "path_template" || withTemplate {
					copied[k] = v
				}
			}
			rows = append(rows, copied)
		}
		raw, _ := json.Marshal(rows)
		return len(raw)
	}
	for i := 0; size(true) <= MaxSelectedDataBytes; i++ {
		if i >= MaxWorkflowEndpoints {
			t.Fatal("시험 전제: 끝점 상한 안에서 길이 상한을 넘겨야 함")
		}
		path := "/read/" + strings.Repeat("s", 90) + "/" + strconv.Itoa(100000+i)
		e := Endpoint{ID: endpointID(c.origin, "GET", path), Method: "GET", Path: path, Kind: "api", Source: SourceAPIReconRuntime, InScope: true, Change: "possible", Selected: true}
		c.record.Snapshot.Endpoints = append(c.record.Snapshot.Endpoints, e)
		want = append(want, map[string]any{"endpoint_ref": e.ID, "method": e.Method, "path": e.Path, "path_template": PathTemplate(e.Path)})
	}
	if size(false) > MaxSelectedDataBytes || want[0]["path_template"] == want[0]["path"] {
		t.Fatal("시험 전제: path_template을 빼면 들어가야 하고 끝점 행에 path_template이 있어야 함")
	}
	rows, omitted := c.modelEndpointsLocked(nil)
	if omitted != 0 || len(rows) != len(want) {
		t.Fatalf("끝점 행이 빠짐: omitted=%d rows=%d/%d", omitted, len(rows), len(want))
	}
	if _, ok := rows[0]["path_template"]; !ok {
		t.Fatal("앞쪽 행의 path_template까지 뺌")
	}
	if _, ok := rows[len(rows)-1]["path_template"]; ok {
		t.Fatal("뒤쪽 행의 path_template을 빼지 않음")
	}
}

// 탐색이 보고한 구체 경로(틀 아님)는 추정·범위 안이어도 틀 행·틀 자산이 되지 않는다. 틀 행이면 틀 안내
// 문장과 location: path 자산 쪽으로 섞인다.
func TestConcreteInferredDiscoveryIsNotPathTemplate(t *testing.T) {
	c, _ := flowFixture(t, Auto)
	if n, err := c.ReportStatic(context.Background(), []Discovery{
		{Method: "GET", Path: "/read/plain", QueryKeys: []string{"q"}},
		{Method: "GET", Path: "/read/users/{username}"},
	}); err != nil || n != 2 {
		t.Fatalf("accepted=%d err=%v", n, err)
	}
	if f, ok := inventoryByRoute(c)["GET /read/plain"]; !ok || f.Confidence != "inferred" || !f.InScope {
		t.Fatalf("시험 전제: 구체 경로가 범위 안 추정 근거로 저장돼야 함: %+v", f)
	}
	c.mu.Lock()
	c.record.Snapshot.Stage = "diagnosing"
	selectedConcrete := false
	for i := range c.record.Snapshot.Endpoints {
		if c.record.Snapshot.Endpoints[i].Path == "/read/plain" {
			c.record.Snapshot.Endpoints[i].Selected = true
			selectedConcrete = true
		}
	}
	templates := c.diagnosisPathTemplatesLocked()
	c.mu.Unlock()
	if !selectedConcrete {
		t.Fatal("시험 전제: 구체 보고가 요청 끝점을 만들어야 함")
	}
	if len(templates) != 1 || templates[0].Path != "/read/users/{username}" {
		t.Fatalf("틀 행은 틀만이어야 함: %+v", templates)
	}
	_, data := c.ModelInput(func(b []byte) []byte { return b })
	var rows []map[string]any
	if err := json.Unmarshal([]byte(data), &rows); err != nil {
		t.Fatal(err)
	}
	modelTemplate, modelConcrete := false, false
	for _, row := range rows {
		if row["path_template"] == "/read/users/{username}" {
			modelTemplate = true
		}
		if row["path"] == "/read/plain" && row["endpoint_ref"] != nil {
			modelConcrete = true
		}
		if _, ref := row["endpoint_ref"]; !ref && row["path_template"] == "/read/plain" {
			t.Fatalf("구체 경로가 틀 행으로 실림: %v", row)
		}
	}
	if !modelTemplate || !modelConcrete {
		t.Fatalf("시험 전제: 모델에 틀 행과 구체 끝점 행이 있어야 함: template=%v concrete=%v rows=%v", modelTemplate, modelConcrete, rows)
	}
	concreteAsset := false
	for _, e := range c.CoverageEndpoints() {
		if strings.HasSuffix(e.URL, "/read/plain") {
			concreteAsset = true
			if len(e.PathParams) != 0 {
				t.Fatalf("구체 경로가 틀 자산으로 오름: %+v", e)
			}
		}
	}
	if !concreteAsset {
		t.Fatal("시험 전제: 구체 경로가 시험 범위 자산이어야 함")
	}
}
