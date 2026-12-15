package diagnosisflow

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// 엔진 끝점 목록과 화면·저장 투영 분리(2026-12-15): 엔진 목록은 개수 상한(256)으로만 자르고, 공개 투영 바이트
// (48KiB)는 투영에서만 자른다. 받은 끝점에 나중에 붙을 수 있는 칸이 최악으로 다 붙고, 명령 영수증 32개·활동·계획·
// 사건·긴 현재 경로·인벤토리 상한까지 차도, 공개 투영은 MaxProjectionBytes 안이고 저장 기록은 128KiB 안이다. 엔진 목록은
// 256개 그대로이고 요청 모양도 지워지지 않는다. 투영에서 뺀 수는 projection_omitted, 개수 상한으로 못 받은 수는 omitted다.
func TestEngineEndpointListNotCutByProjectionBytes(t *testing.T) {
	pad := func(prefix string, i int, n int) string {
		id := fmt.Sprintf("/%d", i)
		return prefix + strings.Repeat("p", max(0, n-len(prefix)-len(id))) + id
	}
	for _, tc := range []struct {
		name string
		path func(int) string
	}{
		{"short", func(i int) string { return fmt.Sprintf("/read/e%d", i) }},
		{"128-byte", func(i int) string { return pad("/read/", i, 128) }},
		// JSON이 &으로 늘리는 문자(&)만으로 된 경로도 바이트로 잰다.
		{"json-escaped", func(i int) string { return "/read/" + strings.Repeat("&", 100) + fmt.Sprintf("/%d", i) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, store := flowFixture(t, Auto)
			c.binding.Limits.MaxEndpoints = MaxWorkflowEndpoints
			c.mu.Lock()
			defer c.mu.Unlock()
			// 시작 페이지 끝점이 이미 하나 있다.
			attempts := MaxWorkflowEndpoints + 16
			for i := 0; i < attempts; i++ {
				c.addLocked("GET", tc.path(i), "link", "html_link", tc.path(i))
			}
			s := &c.record.Snapshot
			if len(s.Endpoints) != MaxWorkflowEndpoints || s.Counts.Omitted != uint64(attempts+1-MaxWorkflowEndpoints) {
				t.Fatalf("engine list %d, omitted %d (attempts %d)", len(s.Endpoints), s.Counts.Omitted, attempts)
			}
			names := make([]string, maxDiscoveryKeys)
			for i := range names {
				names[i] = strings.Repeat("k", 60) + fmt.Sprint(i)
			}
			for i := range s.Endpoints {
				e := &s.Endpoints[i]
				e.Visited, e.Status, e.Selected, e.Duplicates = true, 599, true, 1<<30
				e.CallRef = "call-" + strings.Repeat("f", 32)
				e.DiscoveryConfidence = "observed"
				e.ExplorationSessionRef, e.ExplorationSeq = "explore-session-"+strings.Repeat("f", 64), 1<<62
				e.Transport, e.ObservationError = "websocket", "response_too_large"
				e.Kind, e.Source = "script", SourceAPIReconRuntime
				e.Request, e.Response = strings.Repeat("q", 4096), strings.Repeat("r", 4096)
				e.QueryKeys, e.BodyKeys, e.ContentType = names, names, "application/"+strings.Repeat("x", 60)
			}
			for i := 0; i < 32; i++ {
				key := fmt.Sprintf("%0128d", i)
				c.record.Commands[key] = commandReceipt{Fingerprint: strings.Repeat("f", 64), Operation: "selection"}
				s.Commands = append(s.Commands, Command{Key: key, Operation: "selection", Revision: 1 << 40})
			}
			for i := 0; i < 64; i++ {
				s.Activity = append(s.Activity, Activity{ID: int64(i), At: time.Now(), Worker: "worker", Kind: "bash", Summary: strings.Repeat("a", 200)})
				s.Plan = append(s.Plan, Plan{ID: int64(i), State: "open", Title: strings.Repeat("t", 200)})
				s.Events = append(s.Events, Event{At: time.Now(), Kind: "request", Method: "GET", Path: tc.path(i), Status: 599})
			}
			s.CurrentPath = "/read/" + strings.Repeat("&", 120)
			s.ExplorationReason = "exploration_budget_exhausted"
			for i := 0; ; i++ {
				before := len(c.record.DiscoveryInventory)
				c.inventoryLocked(DiscoveryEvidence{Method: "GET", Path: pad("/read/inv", i, 128), Kind: "api", Source: SourceAPIReconRuntime, Confidence: "observed", SessionRef: strings.Repeat("s", 64), Seq: uint64(i), InScope: true, At: time.Now()})
				if len(c.record.DiscoveryInventory) == before {
					break
				}
			}
			// 저장(writeLocked)이 건수를 다시 세므로 투영 전에 한 번 저장한다.
			if err := c.saveLocked(t.Context(), false, "probe", "", "", 0); err != nil {
				t.Fatal(err)
			}
			projected := compactProjection(Project(clone(c.record).Snapshot))
			raw, _ := json.Marshal(projected)
			if len(raw) > MaxProjectionBytes {
				t.Fatalf("public projection %d bytes > %d", len(raw), MaxProjectionBytes)
			}
			if projected.Counts.ProjectionOmitted == 0 || len(projected.Endpoints)+int(projected.Counts.ProjectionOmitted) != MaxWorkflowEndpoints {
				t.Fatalf("projection kept %d and counted %d hidden of %d", len(projected.Endpoints), projected.Counts.ProjectionOmitted, MaxWorkflowEndpoints)
			}
			if projected.Counts.Omitted != s.Counts.Omitted || projected.Counts.Found != MaxWorkflowEndpoints {
				t.Fatalf("projection changed the engine counts: omitted %d found %d", projected.Counts.Omitted, projected.Counts.Found)
			}
			// 범위·선택에 쓰는 칸과 크롤 문서 기준(From)은 투영에 남은 끝점에서 지워지지 않는다.
			for _, e := range projected.Endpoints {
				if e.ID == "" || e.Path == "" || !e.Selected || !e.Visited || e.From == "" || e.Source != SourceAPIReconRuntime || e.DiscoveryConfidence != "observed" {
					t.Fatalf("compaction removed a scope field: %+v", e)
				}
			}
			// 저장 기록은 투영 크기, 엔진 기록은 그대로다.
			stored := store.records[c.binding.JobID]
			record, _ := json.Marshal(stored)
			if len(record) > 128<<10 {
				t.Fatalf("stored record %d bytes > 128KiB", len(record))
			}
			if stored.Snapshot.Counts.Found != MaxWorkflowEndpoints || len(stored.Snapshot.Endpoints)+int(stored.Snapshot.Counts.ProjectionOmitted) != MaxWorkflowEndpoints {
				t.Fatalf("stored found %d, endpoints %d, hidden %d", stored.Snapshot.Counts.Found, len(stored.Snapshot.Endpoints), stored.Snapshot.Counts.ProjectionOmitted)
			}
			if len(s.Endpoints) != MaxWorkflowEndpoints || s.DetailTruncated || s.Counts.ProjectionOmitted != 0 {
				t.Fatal("saving compacted the engine record")
			}
			for _, e := range s.Endpoints {
				if len(e.QueryKeys) != maxDiscoveryKeys || e.CallRef == "" {
					t.Fatalf("saving stripped engine endpoint detail: %s", e.Path)
				}
			}
			t.Logf("%s: engine %d, projection %d, hidden %d, stored %d bytes", tc.name, len(s.Endpoints), len(projected.Endpoints), projected.Counts.ProjectionOmitted, len(record))
		})
	}
}

// 투영이 끝점을 뺄 때는 남기는 순서가 낮은 끝점부터 뺀다: 뺀 끝점의 순서는 남은 어느 끝점보다 높지 않다. 고른 범위 안
// 끝점은 범위 밖·정적·추정 끝점보다 오래 남고, 남은 끝점은 엔진 목록 순서 그대로다.
func TestProjectionDropsLowPriorityEndpointsFirst(t *testing.T) {
	c, _ := flowFixture(t, Auto)
	c.binding.Limits.MaxEndpoints = MaxWorkflowEndpoints
	long := strings.Repeat("x", 90)
	c.mu.Lock()
	for i := 0; i < 60; i++ {
		c.addLocked("GET", fmt.Sprintf("/outside/%s/%d", long, i), "link", "html_link", "/read")
		c.addLocked("GET", fmt.Sprintf("/read/assets/%s/%d.png", long, i), "link", "html_link", "/read")
		c.addLocked("GET", fmt.Sprintf("/read/guess/%s/%d", long, i), "api", "script_guess", "/read")
		if e := c.addLocked("GET", fmt.Sprintf("/read/api/%s/%d", long, i), "api", "browser_xhr", "/read"); e != nil {
			e.Selected, e.Visited = true, true
		}
	}
	engine := clone(c.record).Snapshot
	c.mu.Unlock()
	projected := compactProjection(Project(clone(c.record).Snapshot))
	raw, _ := json.Marshal(projected)
	if len(raw) > MaxProjectionBytes || projected.Counts.ProjectionOmitted == 0 {
		t.Fatalf("fixture must overflow the projection: %d bytes, hidden %d", len(raw), projected.Counts.ProjectionOmitted)
	}
	kept := map[string]bool{}
	lowestKept := 1 << 30
	for _, e := range projected.Endpoints {
		kept[e.ID] = true
		lowestKept = min(lowestKept, projectionKeepRank(e, projected.ReversibleWrites))
	}
	selected, next := 0, 0
	for _, e := range engine.Endpoints {
		if e.Selected {
			selected++
		}
		if !kept[e.ID] {
			if r := projectionKeepRank(e, projected.ReversibleWrites); r > lowestKept {
				t.Fatalf("hidden %s (rank %d) while rank %d stays", e.Path, r, lowestKept)
			}
			continue
		}
		if projected.Endpoints[next].ID != e.ID {
			t.Fatal("projection reordered endpoints")
		}
		next++
	}
	for _, e := range engine.Endpoints {
		if e.Selected && !kept[e.ID] {
			t.Fatalf("selected endpoint hidden: %s", e.Path)
		}
	}
	if selected != 60 || len(projected.Endpoints)+int(projected.Counts.ProjectionOmitted) != len(engine.Endpoints) {
		t.Fatalf("selected %d, projected %d + hidden %d != engine %d", selected, len(projected.Endpoints), projected.Counts.ProjectionOmitted, len(engine.Endpoints))
	}
}

// 쓰기 승인이 없는 사용자 모드에서 투영이 넘치면, 방문한 범위 안 끝점(possible, 고를 수 없음)이 많아도 실제로 고를 수 있는
// 읽기 확인 끝점(attested_read)은 화면에 남는다. 나중에 받아 동점이면 먼저 빠질 자리에 둔다(Codex 리뷰 P1, 2026-12-15).
func TestProjectionKeepsManuallySelectableEndpoints(t *testing.T) {
	c, _ := flowFixture(t, Manual)
	c.binding.Limits.MaxEndpoints = MaxWorkflowEndpoints
	c.binding.ReadonlyPrefixes = []string{"/read/ro"}
	c.binding.ReversibleWrites = false
	long := strings.Repeat("o", 90)
	c.mu.Lock()
	c.record.Snapshot.ReversibleWrites = false
	for i := len(c.record.Snapshot.Endpoints); i < MaxWorkflowEndpoints-1; i++ {
		if e := c.addLocked("GET", fmt.Sprintf("/read/other/%s/%d", long, i), "link", "html_link", "/read"); e != nil {
			e.Visited = true
		}
	}
	read := c.addLocked("GET", "/read/ro/entry", "link", "html_link", "/read")
	if read == nil || read.Change != "attested_read" || !read.InScope {
		c.mu.Unlock()
		t.Fatalf("fixture: read endpoint %+v", read)
	}
	id := read.ID
	c.mu.Unlock()
	projected := compactProjection(Project(clone(c.record).Snapshot))
	if projected.Counts.ProjectionOmitted == 0 {
		t.Fatal("fixture must overflow the projection")
	}
	for _, e := range projected.Endpoints {
		if e.ID == id {
			return
		}
	}
	t.Fatalf("selectable attested_read endpoint hidden behind %d unselectable ones", len(projected.Endpoints))
}

// 같은 범위·방문이면 관찰한 API가 링크 페이지보다 오래 남는다. 추정 출처 이름이라도 실제 관찰한 끝점은 관찰 근거로 본다
// (Codex 리뷰 P2, 2026-12-15).
func TestProjectionKeepsObservedAPIsOverPages(t *testing.T) {
	c, _ := flowFixture(t, Auto)
	c.binding.Limits.MaxEndpoints = MaxWorkflowEndpoints
	long := strings.Repeat("q", 80)
	c.mu.Lock()
	for i := 0; i < 128; i++ {
		if e := c.addLocked("GET", fmt.Sprintf("/read/page/%s/%d", long, i), "link", "html_link", "/read"); e != nil {
			e.Visited = true
		}
	}
	var apis []string
	for i := 0; i < 64; i++ {
		for _, src := range []string{"browser_xhr", SourceAPIReconRuntime} {
			if e := c.addLocked("GET", fmt.Sprintf("/read/%s/%s/%d", src, long, i), "api", src, "/read"); e != nil {
				e.Visited, e.DiscoveryConfidence = true, "observed"
				apis = append(apis, e.ID)
			}
		}
	}
	c.mu.Unlock()
	projected := compactProjection(Project(clone(c.record).Snapshot))
	if projected.Counts.ProjectionOmitted == 0 {
		t.Fatal("fixture must overflow the projection")
	}
	kept := map[string]bool{}
	pages := 0
	for _, e := range projected.Endpoints {
		kept[e.ID] = true
		if e.Kind != "api" {
			pages++
		}
	}
	for _, id := range apis {
		if !kept[id] && pages > 0 {
			t.Fatalf("observed API %s hidden while %d pages stay", id, pages)
		}
	}
}

// 투영에서 빠진 끝점도 진단 대상이다: 시험 범위 자산(CoverageEndpoints)과 모델 목록(행 + 빠진 수)은 엔진 목록 전부를
// 본다. 모델 목록은 자기 상한(MaxSelectedDataBytes) 안이다.
func TestEngineListFeedsCoverageAndModelBeyondProjection(t *testing.T) {
	c, _ := flowFixture(t, Auto)
	c.binding.Limits.MaxEndpoints = MaxWorkflowEndpoints
	long := strings.Repeat("y", 100)
	const n = 220
	c.mu.Lock()
	for i := 0; i < n; i++ {
		if e := c.addLocked("GET", fmt.Sprintf("/read/api/%s/%d", long, i), "api", "browser_xhr", "/read"); e != nil {
			e.Selected, e.Visited, e.QueryKeys = true, true, []string{"page", "sort"}
		}
	}
	c.record.Snapshot.Stage = "diagnosing"
	rows, modelOmitted := c.modelEndpointsLocked(nil)
	c.mu.Unlock()
	projected := compactProjection(Project(clone(c.record).Snapshot))
	if projected.Counts.ProjectionOmitted == 0 {
		t.Fatal("fixture must overflow the projection")
	}
	apis := 0
	for _, e := range c.CoverageEndpoints() {
		if strings.HasPrefix(e.URL, "https://owned.test/read/api/") {
			apis++
		}
	}
	if apis != n {
		t.Fatalf("coverage endpoints %d of %d (projection kept %d)", apis, n, len(projected.Endpoints))
	}
	raw, _ := json.Marshal(rows)
	if len(raw) > MaxSelectedDataBytes || len(rows)+modelOmitted < n || len(rows) <= len(projected.Endpoints) {
		t.Fatalf("model rows %d + omitted %d (bytes %d), projection %d", len(rows), modelOmitted, len(raw), len(projected.Endpoints))
	}
}

// 개수 상한에 닿은 뒤에도 범위 안 발견은 범위 밖·미방문·미선택 끝점 자리를 쓸 수 있다. 빈 자리가 없으면 받지 않는다.
func TestEndpointCountCapKeepsInScopeReplacement(t *testing.T) {
	c, _ := flowFixture(t, Auto)
	c.binding.Limits.MaxEndpoints = 4
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.addLocked("GET", "/outside/x", "link", "html_link", "/read"); e == nil || e.InScope {
		t.Fatal("out-of-scope fixture")
	}
	c.addLocked("GET", "/read/a", "link", "html_link", "/read")
	c.addLocked("GET", "/read/b", "link", "html_link", "/read")
	if len(c.record.Snapshot.Endpoints) != 4 || c.record.Snapshot.Counts.Omitted != 0 {
		t.Fatal("fixture must fill the count cap")
	}
	if e := c.addLocked("GET", "/read/c", "link", "html_link", "/read"); e == nil || !e.InScope || c.endpointLocked("GET", "/outside/x") != nil || c.record.Snapshot.Counts.Omitted != 1 {
		t.Fatal("in-scope replacement after the count cap not admitted or not counted")
	}
	if c.addLocked("GET", "/read/d", "link", "html_link", "/read") != nil || c.record.Snapshot.Counts.Omitted != 2 {
		t.Fatal("no out-of-scope slot left but endpoint admitted beyond the count cap")
	}
}

// From이 다시 발견돼 길어지면(`&`는 JSON에서 6바이트) 엔진은 바꾸고, 투영은 바이트 안으로 줄인다(#639 반례).
func TestEndpointFromEscapeGrowthStaysWithinProjection(t *testing.T) {
	c, _ := flowFixture(t, Auto)
	c.binding.Limits.MaxEndpoints = MaxWorkflowEndpoints
	c.mu.Lock()
	plain, escaped := "/read/"+strings.Repeat("a", 122), "/read/"+strings.Repeat("&", 121)
	for i := 0; i < 200; i++ {
		c.addLocked("GET", fmt.Sprintf("/read/f%d", i), "form", "html_form", plain)
	}
	for i := 0; i < 200; i++ {
		c.addLocked("GET", fmt.Sprintf("/read/f%d", i), "form", "html_form", escaped)
	}
	if e := c.endpointLocked("GET", "/read/f7"); e == nil || e.From != escaped {
		c.mu.Unlock()
		t.Fatal("From change refused")
	}
	c.mu.Unlock()
	raw, _ := json.Marshal(compactProjection(Project(clone(c.record).Snapshot)))
	if len(raw) > MaxProjectionBytes {
		t.Fatalf("public projection %d bytes > %d after From re-discovery", len(raw), MaxProjectionBytes)
	}
}

// 투영은 다시 투영해도 같다(끝난 회차는 저장 투영을 다시 Project한다). 화면 조회가 붙이는 활동·계획은 끝점보다 먼저
// 빠지므로 끝점·빠진 수가 늘지 않는다.
func TestProjectionIdempotentAndDisplayTrimsActivityFirst(t *testing.T) {
	c, _ := flowFixture(t, Auto)
	c.binding.Limits.MaxEndpoints = MaxWorkflowEndpoints
	long := strings.Repeat("z", 110)
	c.mu.Lock()
	for i := 0; i < 240; i++ {
		c.addLocked("GET", fmt.Sprintf("/read/api/%s/%d", long, i), "api", "browser_xhr", "/read")
	}
	c.mu.Unlock()
	first, err := c.Snapshot()
	if err != nil || first.Counts.ProjectionOmitted == 0 {
		t.Fatal("fixture must overflow the projection", err)
	}
	again := Project(first)
	if len(again.Endpoints) != len(first.Endpoints) || again.Counts.ProjectionOmitted != first.Counts.ProjectionOmitted {
		t.Fatal("re-projection changed the endpoint list")
	}
	display := first
	for i := 0; i < 20; i++ {
		display.Activity = append(display.Activity, Activity{ID: int64(i), At: time.Now(), Worker: "worker", Kind: "bash", Summary: strings.Repeat("a", 200)})
		display.Plan = append(display.Plan, Plan{ID: int64(i), State: "open", Title: strings.Repeat("t", 200)})
	}
	display = compactProjection(display)
	raw, _ := json.Marshal(display)
	if len(raw) > MaxProjectionBytes || len(display.Endpoints) != len(first.Endpoints) || display.Counts.ProjectionOmitted != first.Counts.ProjectionOmitted {
		t.Fatalf("display trimmed endpoints before activity: %d bytes, %d endpoints", len(raw), len(display.Endpoints))
	}
}
