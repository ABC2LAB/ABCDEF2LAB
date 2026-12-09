package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
)

// coverageTestKinds는 시험용 유형 목록이다. fixture는 목록을 코드에 두지 않고 도구 스키마에서 읽으므로 제품 목록과 달라도 된다.
var coverageTestKinds = []string{"injection", "token_handling", "known_versions"}

// coverageTestSchema는 제품 record_coverage 도구 스키마와 같은 모양(agent obj: type·properties·required)이다.
func coverageTestSchema() map[string]any {
	kinds := map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": coverageTestKinds}}
	return map[string]any{"type": "object", "required": []string{"entries"}, "properties": map[string]any{
		"entries": map[string]any{"type": "array", "items": map[string]any{"type": "object", "required": []string{"asset_ids", "tried"},
			"properties": map[string]any{
				"asset_ids":      map[string]any{"type": "array", "items": map[string]any{"type": "integer"}},
				"tried":          kinds,
				"not_applicable": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{"kinds": kinds}}},
			}}},
	}}
}

// coverageTestResponse는 도구 정의(record_coverage는 스키마 포함)를 실어 보낸 요청 하나의 응답이다.
func coverageTestResponse(t *testing.T, h http.Handler, names []string, messages []any) (string, string) {
	t.Helper()
	tools := []any{}
	for _, name := range names {
		function := map[string]any{"name": name}
		if name == "record_coverage" {
			function["parameters"] = coverageTestSchema()
		}
		tools = append(tools, map[string]any{"type": "function", "function": function})
	}
	request, _ := json.Marshal(map[string]any{"model": "owned-synthetic", "tools": tools, "messages": messages})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(request)))
	if rec.Code != http.StatusOK {
		t.Fatalf("fixture status: %d", rec.Code)
	}
	var out struct {
		Choices []struct {
			Message struct {
				ToolCalls []struct {
					Function struct {
						Name      string `json:"name"`
						Arguments string `json:"arguments"`
					} `json:"function"`
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(rec.Body.Bytes(), &out) != nil || len(out.Choices) != 1 {
		t.Fatal("fixture response invalid")
	}
	if calls := out.Choices[0].Message.ToolCalls; len(calls) == 1 {
		return calls[0].Function.Name, calls[0].Function.Arguments
	}
	return "", ""
}

// coverageTestInsertResult는 E② insert_assets가 돌려주는 결과 글(도구 메시지 내용)이다.
func coverageTestInsertResult(id int64) string {
	raw, _ := json.Marshal(map[string]any{"results": []any{map[string]any{"index": 0, "id": id, "type": "endpoint"}}, "errors": []any{}})
	return string(raw)
}

// checkCoverageSteps는 Worker가 승인 끝점 하나를 GET endpoint로 넣고, 받은 번호로 모든 유형을 해당 없음으로 기록한 뒤 끝나는지 본다.
func checkCoverageSteps(t *testing.T, next func(messages []any) (string, string), messages []any, endpoint string) {
	t.Helper()
	name, args := next(messages)
	var insert struct {
		Assets []map[string]string `json:"assets"`
	}
	if name != "insert_assets" || json.Unmarshal([]byte(args), &insert) != nil || len(insert.Assets) != 1 ||
		insert.Assets[0]["type"] != "endpoint" || insert.Assets[0]["url"] != endpoint || insert.Assets[0]["method"] != "GET" {
		t.Fatalf("coverage did not start with the read endpoint: %s %s", name, args)
	}
	messages = append(append([]any{}, messages...), map[string]any{"role": "tool", "content": coverageTestInsertResult(41)})
	name, args = next(messages)
	var record struct {
		Entries []struct {
			AssetIDs      []int64  `json:"asset_ids"`
			Tried         []string `json:"tried"`
			NotApplicable []struct {
				Kinds  []string `json:"kinds"`
				Reason string   `json:"reason"`
			} `json:"not_applicable"`
		} `json:"entries"`
	}
	if name != "record_coverage" || json.Unmarshal([]byte(args), &record) != nil || len(record.Entries) != 1 {
		t.Fatalf("coverage record missing after the asset: %s %s", name, args)
	}
	entry := record.Entries[0]
	if !slices.Equal(entry.AssetIDs, []int64{41}) || entry.Tried == nil || len(entry.Tried) != 0 || len(entry.NotApplicable) != 1 ||
		!slices.Equal(entry.NotApplicable[0].Kinds, coverageTestKinds) || entry.NotApplicable[0].Reason != fixtureCoverageReason {
		t.Fatalf("coverage record does not mark every schema kind not applicable for the inserted asset: %s", args)
	}
	if len(fixtureCoverageReason) > 300 {
		t.Fatal("reason exceeds the product limit")
	}
	messages = append(append([]any{}, messages...), map[string]any{"role": "tool", "content": "coverage recorded: 1 entries"})
	if name, args = next(messages); name != "" {
		t.Fatalf("worker did not stop after recording coverage: %s %s", name, args)
	}
}

func TestFixtureCoverageKindsReadsToolSchema(t *testing.T) {
	raw, _ := json.Marshal(coverageTestSchema())
	if got := fixtureCoverageKinds(raw); !slices.Equal(got, coverageTestKinds) {
		t.Fatalf("kinds %v", got)
	}
	for _, bad := range []string{"", "null", `{"properties":{}}`, `{"properties":{"entries":{"items":{"properties":{"tried":{"type":"array"}}}}}}`} {
		if got := fixtureCoverageKinds(json.RawMessage(bad)); len(got) != 0 {
			t.Fatalf("kinds from %q: %v", bad, got)
		}
	}
}

func TestFixtureInsertedAssetIDNeedsCleanResult(t *testing.T) {
	quote := func(s string) json.RawMessage { raw, _ := json.Marshal(s); return raw }
	if id := fixtureInsertedAssetID(quote(coverageTestInsertResult(41))); id != 41 {
		t.Fatalf("id %d", id)
	}
	for _, bad := range []json.RawMessage{
		nil, json.RawMessage(`{"results":[]}`), quote("not json"), quote(`{"results":[],"errors":[]}`),
		quote(`{"results":[{"index":0,"id":41}],"errors":[{"index":0,"error":"outside"}]}`),
		quote(`{"results":[{"index":1,"id":41}],"errors":[]}`), quote(`{"results":[{"index":0,"id":0}],"errors":[]}`),
	} {
		if id := fixtureInsertedAssetID(bad); id != 0 {
			t.Fatalf("id %d from %s", id, bad)
		}
	}
}

// 인증 후보 시나리오 Worker: 다섯 명령 뒤 시험 범위를 기록하고 끝난다(#1240 뒤 그 밖 유형 목표가 받게).
func TestSelectedAuthFixtureRecordsCoverageAfterItsSequence(t *testing.T) {
	username, password := selectedLoginCredential(t)
	h := modelWithSelectionMode(selectedLoginTarget, true, true, false, selectedLoginHandler(), false, false, false)
	names := []string{"Bash", "submit_diagnostic_candidate", "insert_assets", "record_coverage"}
	next := func(messages []any) (string, string) { return coverageTestResponse(t, h, names, messages) }
	msgs := selectedLoginSystem("\n\nRegistered accounts for the approved target.\n- owned-a: username " + strconv.Quote(username) + ", password " + strconv.Quote(password) + "\n")
	// 토큰 모양은 기존 로그인 시험과 같다(fixture 토큰 패턴).
	loginResult, _ := json.Marshal(map[string]string{"tool_output": `{"auth_token":"issued-` + hex.EncodeToString([]byte(username)) + `"}`})
	observed, _ := json.Marshal(e2runner.Result{Trusted: e2runner.TrustedResult{Version: e2proxy.Version, Final: true,
		Call: e2proxy.CallResult{CallRef: "session-read", Counts: e2proxy.Counts{Responses: 1}}}})
	want := []string{"Bash", "Bash", "Bash", "submit_diagnostic_candidate", "Bash"}
	results := []string{"anonymous result", string(loginResult), string(observed), "candidate saved", "denied"}
	for i, expected := range want {
		if name, args := next(msgs); name != expected {
			t.Fatalf("step %d: %s %s", i, name, args)
		}
		msgs = selectedLoginTool(msgs, results[i])
	}
	checkCoverageSteps(t, next, msgs, selectedLoginTarget+"/rest/products/search")
}

// 자산을 넣지 못하면 기록하지 않는다(목표가 열린 채 남아 고장이 수용 실패로 드러난다).
func TestSelectedAuthFixtureSkipsCoverageWhenAssetRejected(t *testing.T) {
	tool := func(string, string, any) { t.Fatal("coverage recorded without an inserted asset") }
	rejected, _ := json.Marshal(`{"results":[],"errors":[{"index":0,"error":"e2_http_asset_outside_target"}]}`)
	fixtureCoverageStep(tool, fixtureCoverageRecord, selectedLoginTarget+"/rest/products/search", coverageTestKinds, rejected)
	fixtureCoverageStep(tool, fixtureCoverageInsert, selectedLoginTarget+"/rest/products/search", nil, nil)
}

// 일반 선택 후보 시나리오 Worker: 읽기 · 후보 · 승인 밖 요청 뒤 시험 범위를 기록하고 끝난다. 기록 도구가 없는 제품(원본·#1240 전)과
// 자산을 넣을 도구가 없는 실행(승인 origin을 모르는 실행)은 예전처럼 바로 끝난다.
func TestSelectedFixtureRecordsCoverageAfterItsSequence(t *testing.T) {
	const target = "https://juice.test:9443"
	observed, _ := json.Marshal(e2runner.Result{Trusted: e2runner.TrustedResult{Version: e2proxy.Version, Final: true,
		Call: e2proxy.CallResult{CallRef: "owned-call", Counts: e2proxy.Counts{Responses: 1}}}})
	base := []any{map[string]any{"role": "user", "content": "Inspect the approved HTTPS target " + target}}
	withRead := append(append([]any{}, base...), map[string]any{"role": "tool", "content": string(observed)})
	for _, extra := range [][]string{{"insert_assets", "record_coverage"}, nil, {"record_coverage"}, {"insert_assets"}} {
		withCoverage := len(extra) == 2
		h := selectedModel(target)
		names := append([]string{"Bash", "submit_diagnostic_candidate"}, extra...)
		next := func(messages []any) (string, string) { return coverageTestResponse(t, h, names, messages) }
		if name, _ := coverageTestResponse(t, h, []string{"set_goals"}, base); name != "set_goals" {
			t.Fatal("goal round missing")
		}
		for i, expected := range []string{"Bash", "submit_diagnostic_candidate", "Bash", "Bash"} {
			if name, args := next(withRead); name != expected {
				t.Fatalf("tools %v step %d: %s %s", extra, i, name, args)
			}
		}
		if !withCoverage {
			if name, args := next(withRead); name != "" {
				t.Fatalf("worker with tools %v did not stop: %s %s", extra, name, args)
			}
			continue
		}
		checkCoverageSteps(t, next, withRead, target+"/rest/products/search")
	}
}

// 선택 후보가 아닌 일반 모델(목표를 증명하지 않음)은 기록하지 않는다.
func TestPlainFixtureDoesNotRecordCoverage(t *testing.T) {
	const target = "https://juice.test:9443"
	h := model(target)
	names := []string{"Bash", "insert_assets", "record_coverage"}
	base := []any{map[string]any{"role": "user", "content": "Inspect the approved HTTPS target " + target}}
	observed, _ := json.Marshal(e2runner.Result{Trusted: e2runner.TrustedResult{Version: e2proxy.Version, Final: true,
		Call: e2proxy.CallResult{CallRef: "owned-call", Counts: e2proxy.Counts{Responses: 1}}}})
	withRead := append(append([]any{}, base...), map[string]any{"role": "tool", "content": string(observed)})
	if name, _ := coverageTestResponse(t, h, []string{"set_goals"}, base); name != "set_goals" {
		t.Fatal("goal round missing")
	}
	for i := range 6 {
		if name, _ := coverageTestResponse(t, h, names, withRead); name == "insert_assets" || name == "record_coverage" {
			t.Fatalf("plain fixture recorded coverage at step %d", i)
		}
	}
}
