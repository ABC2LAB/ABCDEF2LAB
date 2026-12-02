package server

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/modelguard"
)

func publicActivityOf(t *testing.T, raw string) map[string]any {
	t.Helper()
	out, ok := publicActivity(json.RawMessage(raw))
	if !ok {
		t.Fatalf("활동을 버림: %s", raw)
	}
	return out
}

// 공개 활동은 종류 · 도구 이름 · 한 줄 요약만 싣는다(계약 docs/contracts/public-activity.md). 상세 원문 · metadata ·
// 토큰 수 · 도구 호출 ID는 어느 종류에서도 나가지 않는다.
func TestPublicActivityCarriesKindToolAndSummaryOnly(t *testing.T) {
	const secret = `,"detail":"detail-raw-body","metadata":{"k":"metadata-raw"},"tool_use_id":"toolu_raw","input_tokens":11,"output_tokens":12`
	for _, test := range []struct{ kind, tool, summary, wantTool, wantSummary string }{
		{"text", "", "주문 조회 경로를 다른 계정으로 다시 확인한다", "", "주문 조회 경로를 다른 계정으로 다시 확인한다"},
		{"tool_use", "E2HTTP", `E2HTTP {"method":"GET","path":"/api/orders/1012"}`, "E2HTTP", `E2HTTP {"method":"GET","path":"/api/orders/1012"}`},
		{"tool_result", "mcp__assets__insert_assets", "HTTP 200 · {\"id\":1012,\"owner\":\"user-b\"}", "mcp__assets__insert_assets", "HTTP 200 · {\"id\":1012,\"owner\":\"user-b\"}"},
		{"result", "", "다른 계정의 주문이 조회됨", "", "다른 계정의 주문이 조회됨"},
		{"round", "", "계획 3회차", "", "계획 3회차"},
		{"e2_prompt", "E2HTTP", "E② 워커 프롬프트 적용", "E2HTTP", "E② 워커 프롬프트 적용"},
		{"e2_execution", "E2HTTP", "E2 execution completed", "E2HTTP", "E2 execution completed"},
		{"llm_switch", "", "모델 전환", "", "모델 전환"},
		// 도구 이름이 식별자 모양이 아니면 싣지 않는다(요약은 그대로)
		{"tool_use", "Bash; rm -rf /", "Bash ls", "", "Bash ls"},
	} {
		raw, _ := json.Marshal(map[string]any{"seq": 7, "ts": "2026-12-01T00:00:00Z", "worker": "work#2", "intent_id": "31",
			"kind": test.kind, "tool": test.tool, "summary": test.summary})
		out := publicActivityOf(t, strings.TrimSuffix(string(raw), "}")+secret+"}")
		if out["kind"] != test.kind || out["tool"] != test.wantTool || out["summary"] != test.wantSummary ||
			out["worker"] != "work#2" || out["intent_id"] != "31" || out["detail"] != "" || out["seq"] != int64(7) {
			t.Fatalf("%s: 공개 모양이 다름: %v", test.kind, out)
		}
		sent, _ := json.Marshal(out)
		for _, leak := range []string{"detail-raw-body", "metadata-raw", "toolu_raw", "input_tokens", "output_tokens", "metadata"} {
			if strings.Contains(string(sent), leak) {
				t.Fatalf("%s: %s 가 공개 활동에 실림", test.kind, leak)
			}
		}
	}
}

// 보여도 되는 종류가 아니면(내부 추론 · 사용자 글 · 모르는 종류) 요약을 싣지 않고 고정 표시로 접는다. 토큰 사용량 행은
// 종류만 알린다(쪽의 행 수를 지키고 화면은 줄로 그리지 않는다).
func TestPublicActivityFoldsOtherKinds(t *testing.T) {
	for _, kind := range []string{"thinking", "user", "observation", "tool", "", "TEXT", "text "} {
		raw, _ := json.Marshal(map[string]any{"seq": 3, "worker": "planner", "kind": kind, "tool": "Bash", "summary": "raw-summary-text"})
		out := publicActivityOf(t, string(raw))
		if out["kind"] != "status" || out["summary"] != publicActivityFixedSummary || out["tool"] != "" {
			t.Fatalf("%q: 고정 표시가 아님: %v", kind, out)
		}
	}
	out := publicActivityOf(t, `{"seq":4,"worker":"work#1","kind":"usage","summary":"raw-summary-text","input_tokens":99}`)
	sent, _ := json.Marshal(out)
	if out["kind"] != "usage" || out["summary"] != "" || strings.Contains(string(sent), "raw-summary-text") || strings.Contains(string(sent), "99") {
		t.Fatalf("토큰 사용량 행 공개 모양이 다름: %s", sent)
	}
}

// 실행 서버가 보호 값이 걸렸다고 표시한 줄은 요약을 싣지 않는다(종류 · 도구 이름 · 주체는 그대로).
func TestPublicActivityWithholdsProtectedSummary(t *testing.T) {
	out := publicActivityOf(t, `{"seq":5,"worker":"work#1","kind":"tool_result","tool":"E2HTTP","summary":"Authorization: Bearer control-secret-value","protected":true}`)
	sent, _ := json.Marshal(out)
	if out["kind"] != "tool_result" || out["tool"] != "E2HTTP" || out["summary"] != publicActivityWithheldSummary ||
		out["summary_withheld"] != true || strings.Contains(string(sent), "control-secret-value") {
		t.Fatalf("보호 값 줄 공개 모양이 다름: %s", sent)
	}
	// 표시가 없는 줄에는 summary_withheld 칸을 두지 않는다
	if _, has := publicActivityOf(t, `{"seq":6,"kind":"text","summary":"ok"}`)["summary_withheld"]; has {
		t.Fatal("보호 값이 없는 줄에 summary_withheld")
	}
}

// 주체 이름은 planner · mainagent · system · exploration · work#N만 그대로, 그 밖은 worker. 이어받은 기록 · 잘못된 순번은 버린다.
func TestPublicActivityWorkerNamesAndDrops(t *testing.T) {
	for name, want := range map[string]string{"planner": "planner", "mainagent": "mainagent", "system": "system", "exploration": "exploration", "work#1": "work#1",
		"work#12": "work#12", "work#0": "worker", "work#12345": "worker", "work#1 ": "worker", "idor-agent": "worker", "": "worker", "user": "worker", "exploration ": "worker", "Exploration": "worker", "explorer": "worker"} {
		raw, _ := json.Marshal(map[string]any{"seq": 1, "worker": name, "kind": "text", "summary": "x"})
		if got := publicActivityOf(t, string(raw))["worker"]; got != want {
			t.Fatalf("주체 %q → %v, 기대 %q", name, got, want)
		}
	}
	for _, raw := range []string{`{"seq":0,"kind":"text"}`, `{"seq":-1,"kind":"text"}`, `{"seq":8,"inherited":true,"kind":"text","summary":"x"}`,
		`{"seq":9,"source_task_id":"41","kind":"text","summary":"x"}`, `not json`} {
		if _, ok := publicActivity(json.RawMessage(raw)); ok {
			t.Fatalf("버려야 할 활동을 실음: %s", raw)
		}
	}
	// 시각 · 의도 번호는 모양이 맞을 때만
	out := publicActivityOf(t, `{"seq":2,"ts":"어제","intent_id":"07","kind":"text","summary":"x"}`)
	if out["ts"] != "" || out["intent_id"] != "" {
		t.Fatalf("모양이 틀린 시각 · 의도 번호를 실음: %v", out)
	}
}

// 요약은 한 줄로(제어 문자는 빈칸), 상한을 넘으면 자르고 말줄임표를 붙인다.
func TestPublicActivitySummaryIsOneBoundedLine(t *testing.T) {
	raw, _ := json.Marshal(map[string]any{"seq": 1, "kind": "tool_result", "summary": "  첫 줄\r\n둘째 줄\t끝\x1b[31m  "})
	if got := publicActivityOf(t, string(raw))["summary"]; got != "첫 줄  둘째 줄 끝 [31m" {
		t.Fatalf("제어 문자 처리: %q", got)
	}
	long := strings.Repeat("가", publicActivitySummaryRunes+50)
	raw, _ = json.Marshal(map[string]any{"seq": 1, "kind": "text", "summary": long})
	got, _ := publicActivityOf(t, string(raw))["summary"].(string)
	if []rune(got)[publicActivitySummaryRunes] != '…' || len([]rune(got)) != publicActivitySummaryRunes+1 {
		t.Fatalf("긴 요약을 자르지 않음: %d자", len([]rune(got)))
	}
	exact := strings.Repeat("나", publicActivitySummaryRunes)
	raw, _ = json.Marshal(map[string]any{"seq": 1, "kind": "text", "summary": exact})
	if got := publicActivityOf(t, string(raw))["summary"]; got != exact {
		t.Fatal("상한에 딱 맞는 요약을 건드림")
	}
}

// 목록 · 이력 · 상세 응답: 목록 · 이력은 공개 모양으로 바꿔 싣고, 상세(seq)는 지금처럼 원문을 싣지 않는다.
func TestServePublicActivityListHistoryAndDetail(t *testing.T) {
	page := `{"items":[` +
		`{"seq":7,"ts":"2026-12-01T00:00:00Z","worker":"work#1","intent_id":"3","kind":"tool_use","tool":"E2HTTP","summary":"E2HTTP GET /api/orders/1012","detail":"detail-raw-body"},` +
		`{"seq":8,"worker":"work#1","kind":"usage","input_tokens":5},` +
		`{"seq":9,"worker":"planner","kind":"text","summary":"token control-secret-value","protected":true},` +
		`{"seq":10,"inherited":true,"kind":"text","summary":"inherited-row"}` +
		`],"cursor":10,"snapshot_cursor":10,"earliest_cursor":7,"has_more":true}`
	serve := func(path, body string) (int, string) {
		t.Helper()
		b := &diagnosisManagementBridge{}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		b.servePublicActivity(rec, req, &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, "owner", "42")
		return rec.Code, rec.Body.String()
	}
	for _, path := range []string{"/api/exploration/activity?task=42", "/api/exploration/activity/history?task=42&session=plan"} {
		code, raw := serve(path, page)
		var out struct {
			Items []struct {
				Seq             int64  `json:"seq"`
				Kind            string `json:"kind"`
				Tool            string `json:"tool"`
				Summary         string `json:"summary"`
				Detail          string `json:"detail"`
				SummaryWithheld bool   `json:"summary_withheld"`
			} `json:"items"`
			Cursor   int64 `json:"cursor"`
			Snapshot int64 `json:"snapshot_cursor"`
			Earliest int64 `json:"earliest_cursor"`
			More     bool  `json:"has_more"`
		}
		if code != 200 || json.Unmarshal([]byte(raw), &out) != nil || len(out.Items) != 3 {
			t.Fatalf("%s: 응답 %d %s", path, code, raw)
		}
		if out.Items[0].Seq != 7 || out.Items[0].Kind != "tool_use" || out.Items[0].Tool != "E2HTTP" || out.Items[0].Summary != "E2HTTP GET /api/orders/1012" || out.Items[0].Detail != "" ||
			out.Items[1].Kind != "usage" || out.Items[1].Summary != "" ||
			out.Items[2].Kind != "text" || !out.Items[2].SummaryWithheld || out.Items[2].Summary != publicActivityWithheldSummary {
			t.Fatalf("%s: 공개 모양이 다름: %s", path, raw)
		}
		for _, leak := range []string{"detail-raw-body", "control-secret-value", "inherited-row", "input_tokens"} {
			if strings.Contains(raw, leak) {
				t.Fatalf("%s: %s 가 실림", path, leak)
			}
		}
		if strings.Contains(path, "/history") {
			if out.Snapshot != 10 || out.Earliest != 7 || !out.More {
				t.Fatalf("이력 커서가 다름: %s", raw)
			}
		} else if out.Cursor != 10 {
			t.Fatalf("목록 커서가 다름: %s", raw)
		}
	}
	code, raw := serve("/api/exploration/activity/7?task=42", `{"detail":"detail-raw-body"}`)
	if code != 200 || strings.Contains(raw, "detail-raw-body") {
		t.Fatalf("상세 원문이 실림: %d %s", code, raw)
	}
}

// 실행 서버는 활동 요약 · 도구 이름을 보호 값 목록과 대조해 걸린 줄에만 protected 표시를 단다.
func TestTaskActivityDTOMarksProtectedSummary(t *testing.T) {
	guard := modelguard.NewList()
	if err := guard.Add(modelguard.SourceE2JournalKey, []byte("journal-key-0123456789abcdef")); err != nil {
		t.Fatal(err)
	}
	s := &Server{modelGuard: guard}
	rows := s.taskActivityDTOs([]db.Activity{
		{ID: 1, Worker: "work#1", Kind: "tool_result", Summary: "HTTP 200 · 주문 1012"},
		{ID: 2, Worker: "planner", Kind: "text", Summary: "key=journal-key-0123456789abcdef 를 봤다"},
		{ID: 3, Worker: "work#1", Kind: "tool_use", Tool: "journal-key-0123456789abcdef", Summary: "ok"},
	})
	if len(rows) != 3 || rows[0].Protected || !rows[1].Protected || !rows[2].Protected {
		t.Fatalf("보호 값 표시가 다름: %+v", rows)
	}
	// 표시는 값이 아니라 여부만 싣는다. 걸리지 않은 줄의 JSON에는 칸이 없다
	clean, _ := json.Marshal(rows[0])
	if strings.Contains(string(clean), "protected") {
		t.Fatalf("걸리지 않은 줄에 protected 칸: %s", clean)
	}
	// 보호 값 목록이 없는 서버(회차 밖)는 표시 없이 그대로다
	if rows := (&Server{}).taskActivityDTOs([]db.Activity{{ID: 1, Kind: "text", Summary: "journal-key-0123456789abcdef"}}); rows[0].Protected {
		t.Fatal("보호 값 목록이 없는데 표시함")
	}
}

// 실행 서버의 활동 목록 · 이력 · 스트림은 모두 같은 보호 값 대조를 거친다(HTTP 처리기 배선). 전용 PostgreSQL이 필요하다.
func TestActivityHandlersMarkProtectedSummary(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("전용 PostgreSQL 필요: %v", err)
	}
	t.Cleanup(func() { _ = m.Close() })
	task, err := m.CreateTaskWithOptions("activity protected", "fixture", db.TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = m.DeleteTask(task.ID, DeleteTaskOptions{}) })
	s := newTestServer(t, t.Context(), m, t.TempDir(), t.TempDir(), t.TempDir())
	const protectedValue = "synthetic-activity-journal-key-0123"
	if err := s.modelInputGuard().Add(modelguard.SourceE2JournalKey, []byte(protectedValue)); err != nil {
		t.Fatal(err)
	}
	cleanID, err := task.Store.AppendActivity(db.Activity{Worker: "planner", Kind: "text", Summary: "계획을 세운다"})
	if err != nil {
		t.Fatal(err)
	}
	hitID, err := task.Store.AppendActivity(db.Activity{Worker: "planner", Kind: "text", Summary: "본 값 " + protectedValue})
	if err != nil {
		t.Fatal(err)
	}
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	api := httptest.NewServer(s.Handler())
	t.Cleanup(api.Close)
	type row struct {
		Seq       int64 `json:"seq"`
		Protected bool  `json:"protected"`
	}
	check := func(where string, rows []row) {
		t.Helper()
		marks := map[int64]bool{}
		for _, r := range rows {
			marks[r.Seq] = r.Protected
		}
		if got, has := marks[cleanID]; !has || got {
			t.Fatalf("%s: 보호 값이 없는 줄 표시가 다름: %+v", where, rows)
		}
		if got, has := marks[hitID]; !has || !got {
			t.Fatalf("%s: 보호 값이 든 줄에 표시가 없음: %+v", where, rows)
		}
	}
	for _, path := range []string{"/api/exploration/activity?task=" + task.ID, "/api/exploration/activity/history?session=plan&task=" + task.ID} {
		req, _ := http.NewRequest(http.MethodGet, api.URL+path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := api.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var page struct {
			Items []row `json:"items"`
		}
		err = json.NewDecoder(resp.Body).Decode(&page)
		resp.Body.Close()
		if resp.StatusCode != 200 || err != nil {
			t.Fatalf("%s: %d %v", path, resp.StatusCode, err)
		}
		check(path, page.Items)
	}
	// 스트림: 저장된 줄을 먼저 다시 보낸다. 두 줄을 받으면 끊는다
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, api.URL+"/api/exploration/activity/stream?since=0&task="+task.ID, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := api.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var streamed []row
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for len(streamed) < 2 && scanner.Scan() {
		if data, ok := strings.CutPrefix(scanner.Text(), "data: "); ok {
			var r row
			if json.Unmarshal([]byte(data), &r) != nil {
				t.Fatalf("스트림 줄을 읽지 못함: %s", data)
			}
			streamed = append(streamed, r)
		}
	}
	cancel()
	check("stream", streamed)
}
