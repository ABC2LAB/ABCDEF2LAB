package server

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func canonicalNatural(s string) bool {
	n, err := strconv.ParseInt(s, 10, 64)
	return err == nil && n >= 0 && strconv.FormatInt(n, 10) == s
}

// 명시적 task 없이는 Manager.ResolveTask의 현재 작업 기본값에 도달하지 않는다.
func managementOperationsTask(r *http.Request) (string, bool) {
	if firstDiagnosisControlRoute(r) && r.URL.RawQuery == "" {
		tail := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/tasks/"), "/control")
		return tail, canonicalNatural(tail) && tail != "0"
	}
	if r.Method != http.MethodGet {
		return "", false
	}
	allowed := map[string]bool{"task": true}
	switch r.URL.Path {
	case "/api/exploration/activity", "/api/exploration/activity/stream":
		allowed["since"], allowed["limit"] = true, true
	case "/api/exploration/activity/history":
		allowed["session"], allowed["before"], allowed["limit"] = true, true, true
	default:
		seq, ok := strings.CutPrefix(r.URL.Path, "/api/exploration/activity/")
		if !ok || !canonicalNatural(seq) || seq == "0" {
			return "", false
		}
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return "", false
	}
	for key, values := range q {
		if !allowed[key] || len(values) != 1 {
			return "", false
		}
		if key != "session" && !canonicalNatural(values[0]) {
			return "", false
		}
	}
	// 다른 task에서 상속한 의도 세션은 공개하지 않는다. main/plan만 조회한다.
	if s := q.Get("session"); s != "" && s != "main" && s != "plan" {
		return "", false
	}
	task := q.Get("task")
	return task, task != "" && task != "0" && canonicalNatural(task)
}

// 공개 활동(운영자 화면의 에이전트 활동, 계약 docs/contracts/public-activity.md).
//
// 엔진 활동 기록 가운데 종류 · 도구 이름 · 한 줄 요약만 싣는다. 대상 응답과 시험 계정 값은 제품 기록에서 가리지 않으므로
// (절대 규칙 2, 2026-11-26 DLP 폐기) 요약 원문을 그대로 보인다. 요약은 엔진이 기록할 때 이미 우리 제어 비밀 · E③ 표식을 가린
// 글에서 자른 것이고(agent/capture.go), 실행 서버가 그 요약을 보호 값 목록과 한 번 더 대조해 걸린 줄에 protected 표시를
// 단다(Server.taskActivityDTO) — 그런 줄은 요약을 싣지 않는다.
// 상세 원문(도구 인자 전체 · 출력 전체 · 프롬프트) · metadata · 토큰 수 · 다른 task에서 이어받은 기록은 지금처럼 싣지 않는다.
const (
	publicActivityFixedSummary    = "진단 활동 기록"
	publicActivityWithheldSummary = "보호 값이 들어 있어 요약을 싣지 않습니다"
	// 엔진 요약은 200자(최종 답은 400자)에서 자른다. 그보다 긴 값이 오면 여기서 다시 자른다.
	publicActivitySummaryRunes = 400
)

// 요약을 보여도 되는 종류다(엔진이 남기는 종류: agent/capture.go · agent/e2_http.go · server의 emitActivity).
// 그 밖(내부 추론 · 사용자 글 · 모르는 종류)은 고정 표시(status)로 접는다.
var publicActivityKinds = map[string]bool{
	"text": true, "tool_use": true, "tool_result": true, "result": true,
	"round": true, "e2_prompt": true, "e2_execution": true, "llm_switch": true,
}

var (
	// 도구 이름은 등록된 식별자 모양만 싣는다(내장 도구 · mcp__서버__도구).
	publicActivityTool = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:-]{0,63}$`)
	// 작업자 이름은 엔진이 붙인 work#N만 그대로 싣는다(server/engine.go). 그 밖의 이름은 worker로 접는다.
	// 자산 탐색 에이전트(exploration, server/exploration_pipeline.go)는 고정 이름이라 그대로 싣는다 — worker로 접으면 화면이
	// 작업자와 가르지 못해 탐색 기록이 이름 없는 '작업자'로 보인다(2026-12-02 사용자).
	publicActivityWorkName = regexp.MustCompile(`^work#[1-9][0-9]{0,3}$`)
)

func publicActivityWorker(name string) string {
	switch name {
	case "planner", "mainagent", "system", "exploration":
		return name
	}
	if publicActivityWorkName.MatchString(name) {
		return name
	}
	return "worker"
}

func publicActivitySummary(text string) string {
	// 한 줄 요약이다. 줄바꿈 · 제어 문자는 빈칸으로 바꿔 화면 줄을 깨지 않게 한다.
	text = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, text)
	text = strings.TrimSpace(text)
	if runes := []rune(text); len(runes) > publicActivitySummaryRunes {
		return string(runes[:publicActivitySummaryRunes]) + "…"
	}
	return text
}

func publicActivity(raw json.RawMessage) (map[string]any, bool) {
	var a struct {
		Seq          int64  `json:"seq"`
		TS           string `json:"ts"`
		IsError      bool   `json:"is_error"`
		IntentID     string `json:"intent_id"`
		Worker       string `json:"worker"`
		Kind         string `json:"kind"`
		Tool         string `json:"tool"`
		Summary      string `json:"summary"`
		Protected    bool   `json:"protected"`
		Inherited    bool   `json:"inherited"`
		SourceTaskID string `json:"source_task_id"`
	}
	if json.Unmarshal(raw, &a) != nil || a.Seq <= 0 || a.Inherited || a.SourceTaskID != "" {
		return nil, false
	}
	if _, err := time.Parse(time.RFC3339Nano, a.TS); err != nil {
		a.TS = ""
	}
	if !canonicalNatural(a.IntentID) {
		a.IntentID = ""
	}
	out := map[string]any{"seq": a.Seq, "ts": a.TS, "intent_id": a.IntentID, "worker": publicActivityWorker(a.Worker),
		"kind": "status", "tool": "", "is_error": a.IsError, "summary": publicActivityFixedSummary, "detail": ""}
	switch {
	case a.Kind == "usage":
		// 토큰 사용량 행이다. 수는 싣지 않고 종류만 알려 화면이 줄로 그리지 않게 한다(쪽의 행 수는 그대로다).
		out["kind"], out["summary"] = "usage", ""
	case publicActivityKinds[a.Kind]:
		out["kind"] = a.Kind
		if publicActivityTool.MatchString(a.Tool) {
			out["tool"] = a.Tool
		}
		if a.Protected {
			out["summary"], out["summary_withheld"] = publicActivityWithheldSummary, true
		} else {
			out["summary"] = publicActivitySummary(a.Summary)
		}
	}
	return out, true
}

func (b *diagnosisManagementBridge) servePublicActivity(w http.ResponseWriter, r *http.Request, response *http.Response, owner, task string) {
	if response.StatusCode != http.StatusOK {
		writeErr(w, response.StatusCode, "활동 조회 결과를 확인할 수 없습니다")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.Path == "/api/exploration/activity/stream" {
		flusher, ok := w.(http.Flusher)
		if !ok || !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
			writeErr(w, 502, "활동 스트림을 확인할 수 없습니다")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher.Flush()
		scanner := bufio.NewScanner(response.Body)
		scanner.Buffer(make([]byte, 4096), managementBridgeRequestLimit)
		for scanner.Scan() {
			current, err := b.authenticate(r)
			if err != nil || current != owner || !b.authorized(r.Context(), current, task) {
				return
			}
			line := scanner.Text()
			if strings.HasPrefix(line, "data: ") {
				if a, ok := publicActivity(json.RawMessage(strings.TrimPrefix(line, "data: "))); ok {
					raw, _ := json.Marshal(a)
					fmt.Fprintf(w, "id: %v\ndata: %s\n\n", a["seq"], raw)
					flusher.Flush()
				}
			} else if strings.HasPrefix(line, ":") {
				_, _ = io.WriteString(w, ": ping\n\n")
				flusher.Flush()
			}
		}
		return
	}
	var page struct {
		Items    []json.RawMessage `json:"items"`
		Cursor   int64             `json:"cursor"`
		Snapshot int64             `json:"snapshot_cursor"`
		Earliest int64             `json:"earliest_cursor"`
		More     bool              `json:"has_more"`
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, managementBridgeResponseLimit+1))
	if err != nil || len(raw) > managementBridgeResponseLimit || json.Unmarshal(raw, &page) != nil {
		writeErr(w, 502, "활동 응답을 확인할 수 없습니다")
		return
	}
	if r.URL.Path != "/api/exploration/activity" && r.URL.Path != "/api/exploration/activity/history" {
		writeJSON(w, 200, map[string]string{"detail": "원문 상세는 공개 활동 API에 포함하지 않습니다"})
		return
	}
	items := []map[string]any{}
	for _, item := range page.Items {
		if a, ok := publicActivity(item); ok {
			items = append(items, a)
		}
	}
	if r.URL.Path == "/api/exploration/activity/history" {
		writeJSON(w, 200, map[string]any{"items": items, "snapshot_cursor": page.Snapshot, "earliest_cursor": page.Earliest, "has_more": page.More})
		return
	}
	writeJSON(w, 200, map[string]any{"items": items, "cursor": page.Cursor})
}
