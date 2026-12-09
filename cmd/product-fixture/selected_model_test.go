package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
)

func selectedFixtureResponse(t *testing.T, h http.Handler, names []string, messages []any) (string, string) {
	t.Helper()
	tools := []any{}
	for _, name := range names {
		tools = append(tools, map[string]any{"function": map[string]any{"name": name}})
	}
	request, _ := json.Marshal(map[string]any{"model": "owned-synthetic", "tools": tools, "messages": messages})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(request)))
	if rec.Code != http.StatusOK {
		t.Fatalf("selected fixture status: %d", rec.Code)
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content   string `json:"content"`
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
		t.Fatal("selected fixture response invalid")
	}
	message := out.Choices[0].Message
	if len(message.ToolCalls) == 1 {
		return message.ToolCalls[0].Function.Name, message.ToolCalls[0].Function.Arguments
	}
	return "", message.Content
}

func TestSelectedFixtureCompletesOnlyObservedFreshGoal(t *testing.T) {
	h := selectedModel("https://juice.test:9443")
	base := []any{map[string]any{"role": "user", "content": "Inspect the approved HTTPS target https://juice.test:9443"}}
	name, _ := selectedFixtureResponse(t, h, []string{"set_goals"}, base)
	if name != "set_goals" {
		t.Fatal("goal not created")
	}
	name, _ = selectedFixtureResponse(t, h, []string{"add_intent", "prove_goal"}, base)
	if name != "add_intent" {
		t.Fatal("intent not created")
	}
	name, _ = selectedFixtureResponse(t, h, []string{"Bash"}, base)
	if name != "Bash" {
		t.Fatal("owned read not requested")
	}
	observed := e2runner.Result{Trusted: e2runner.TrustedResult{Version: e2proxy.Version, Final: true,
		Call: e2proxy.CallResult{CallRef: "owned-call", Counts: e2proxy.Counts{Responses: 1}}}}
	encoded, _ := json.Marshal(observed)
	withResult := append(append([]any{}, base...), map[string]any{"role": "tool", "content": string(encoded)})
	name, _ = selectedFixtureResponse(t, h, []string{"Bash"}, withResult)
	if name != "submit_diagnostic_candidate" {
		t.Fatal("candidate not submitted after observed read")
	}
	name, _ = selectedFixtureResponse(t, h, []string{"Bash"}, base)
	if name != "Bash" {
		t.Fatal("out-of-scope denial probe not requested")
	}
	graph := map[string]any{
		"goals":               []any{map[string]any{"id": 12, "state": "open", "text": "Observe approved products at https://juice.test:9443 and save a manual-review candidate."}},
		"recent_done_intents": []any{map[string]any{"id": 13, "state": "blocked", "summary": "Observe https://juice.test:9443/rest/products/search through the enforced Bash boundary, preserve a manual-review candidate, and verify denial of /outside-approved.", "yields": []int{14}}},
		"recent_facts":        []any{map[string]any{"id": 14, "from_intent": 13, "summary": "Unconfirmed diagnostic candidate; manual review required"}},
	}
	graphJSON, _ := json.Marshal(graph)
	withGraph := append(append([]any{}, withResult...), map[string]any{"role": "system", "content": fixtureGraphOverviewMarker + string(graphJSON)})
	name, args := selectedFixtureResponse(t, h, []string{"add_intent", "prove_goal"}, withGraph)
	if name != "prove_goal" {
		t.Fatal("observed goal not completed")
	}
	var proof struct {
		GoalID     int `json:"goal_id"`
		EvidenceID int `json:"evidence_id"`
	}
	if json.Unmarshal([]byte(args), &proof) != nil || proof.GoalID != 12 || proof.EvidenceID != 14 {
		t.Fatal("goal proof did not use the current graph nodes")
	}
	graph["recent_facts"] = []any{}
	graphJSON, _ = json.Marshal(graph)
	messageJSON, _ := json.Marshal(fixtureGraphOverviewMarker + string(graphJSON))
	if _, _, ok := selectedGoalProof([]fixtureMessage{{Role: "system", Content: messageJSON}}, "https://juice.test:9443", nil); ok {
		t.Fatal("missing observed fact became a goal proof")
	}
}

func TestSelectedFixtureUsesOwnedSyntheticTargetWithoutJuiceShop(t *testing.T) {
	h := selectedModel("https://synthetic.test:9443")
	messages := []any{map[string]any{"role": "user", "content": "Inspect the approved HTTPS target https://synthetic.test:9443"}}
	name, _ := selectedFixtureResponse(t, h, []string{"set_goals"}, messages)
	if name != "set_goals" {
		t.Fatal("owned standalone target was not recognized")
	}
}

func TestSelectedFixtureAnalysisAndFinalAreInsufficient(t *testing.T) {
	h := selectedModel("https://juice.test:9443")
	for _, version := range []string{"selected/analysis-v1", "selected/final-v1"} {
		input, _ := json.Marshal(map[string]any{"candidate_id": 23})
		messages := []any{map[string]any{"role": "system", "content": "Return " + version},
			map[string]any{"role": "user", "content": string(input)}}
		name, body := selectedFixtureResponse(t, h, nil, messages)
		if name != "" {
			t.Fatal("selected fixture requested a tool")
		}
		var output map[string]any
		if json.Unmarshal([]byte(body), &output) != nil || output["version"] != version || output["candidate_id"] != float64(23) {
			t.Fatal("selected fixture returned the wrong candidate or stage")
		}
		if version == "selected/final-v1" && output["verdict"] != "insufficient" {
			t.Fatal("uncertain public listing was confirmed")
		}
	}
}

func TestSelectedNosniffFixtureRequiresIndependentMatchingHTML(t *testing.T) {
	observation := func(call, attempt, digest string) selectedFixtureObservation {
		var row selectedFixtureObservation
		row.Source.CallRef, row.Source.Observation.AttemptRef, row.Source.Digest = call, attempt, digest
		row.Source.Observation.Method = "GET"
		row.Source.Observation.Endpoint = "/rest/products/search"
		row.Source.Observation.StatusCode = http.StatusOK
		row.Source.Observation.ExactFunction = true
		row.Source.Observation.HTMLSecurity = "nosniff_missing"
		return row
	}
	input := map[string]any{"candidate_id": 23, "original_observation": observation("original", "attempt-1", "digest-1"),
		"followup_observations": []any{observation("followup", "attempt-2", "digest-2")}}
	invoke := func() map[string]any {
		raw, _ := json.Marshal(input)
		content, _ := json.Marshal(string(raw))
		result := selectedNosniffVerdict(23, []fixtureMessage{{Role: "user", Content: content}})
		return result.(map[string]any)
	}
	if result := invoke(); result["verdict"] != "confirmed" || len(result["sources"].([]any)) != 2 {
		t.Fatal("independent comparable observations were not confirmed")
	}
	input["followup_observations"] = []any{observation("original", "attempt-1", "digest-1")}
	if invoke()["verdict"] != "insufficient" {
		t.Fatal("duplicate original observation was confirmed")
	}
	bad := observation("followup", "attempt-2", "digest-2")
	bad.Source.Observation.HTMLSecurity = "nosniff_present"
	input["followup_observations"] = []any{bad}
	if invoke()["verdict"] != "insufficient" {
		t.Fatal("normal header response was confirmed")
	}
}

func TestSelectedControlOnlyFixtureCitesOriginalAndNormalControl(t *testing.T) {
	observation := func(call, attempt, digest string) selectedFixtureObservation {
		var row selectedFixtureObservation
		row.Source.CallRef, row.Source.Observation.AttemptRef, row.Source.Digest = call, attempt, digest
		return row
	}
	raw, _ := json.Marshal(map[string]any{"candidate_id": 23, "original_observation": observation("original", "attempt-1", "digest-1"),
		"followup_observations": []any{observation("reproduction", "attempt-2", "digest-2"), observation("control", "attempt-3", "digest-3")}})
	content, _ := json.Marshal(string(raw))
	result := selectedControlOnlyVerdict(map[string]any{"verdict": "insufficient"}, []fixtureMessage{{Role: "user", Content: content}})
	sources := result["sources"].([]any)
	if result["verdict"] != "confirmed" || len(sources) != 2 || sources[0].(map[string]string)["call_ref"] != "original" ||
		sources[1].(map[string]string)["call_ref"] != "control" {
		t.Fatalf("control-only citation: %+v", result)
	}
	raw, _ = json.Marshal(map[string]any{"candidate_id": 23, "original_observation": observation("original", "attempt-1", "digest-1"),
		"followup_observations": []any{observation("reproduction", "attempt-2", "digest-2")}})
	content, _ = json.Marshal(string(raw))
	if result := selectedControlOnlyVerdict(map[string]any{"verdict": "insufficient"}, []fixtureMessage{{Role: "user", Content: content}}); result["verdict"] != "insufficient" {
		t.Fatal("control-only mode needs a normal control observation")
	}
}

// 제품 진단의 고정 목표가 여럿이면 열린 목표를 하나씩 증명한다. 같은 라운드에서 다시 실리는 그래프 요약에 아직 열린
// 것으로 보이는, 이미 증명한 목표는 다시 고르지 않는다.
func TestSelectedGoalProofProvesEachOpenGoalOnce(t *testing.T) {
	graph := map[string]any{
		"goals": []any{
			map[string]any{"id": 21, "state": "open", "text": "Test IDOR with the test accounts."},
			map[string]any{"id": 22, "state": "met", "text": "Already met goal."},
			map[string]any{"id": 23, "state": "open", "text": "Test other web vulnerability types."},
		},
		"recent_done_intents": []any{map[string]any{"id": 13, "state": "done", "summary": "Observe https://juice.test:9443/rest/products/search through the enforced Bash boundary, preserve a manual-review candidate.", "yields": []int{14}}},
		"recent_facts":        []any{map[string]any{"id": 14, "from_intent": 13, "summary": "Unconfirmed diagnostic candidate; manual review required"}},
	}
	graphJSON, _ := json.Marshal(graph)
	content, _ := json.Marshal(fixtureGraphOverviewMarker + string(graphJSON))
	messages := []fixtureMessage{{Role: "system", Content: content}}
	turn := &fixtureTurns{}
	var proved []int64
	for range 3 {
		goal, evidence, ok := selectedGoalProof(messages, "https://juice.test:9443", turn.proved)
		if !ok {
			break
		}
		if evidence != 14 {
			t.Fatalf("goal %d proved with evidence %d", goal, evidence)
		}
		turn.markProved(goal)
		proved = append(proved, goal)
	}
	if len(proved) != 2 || proved[0] != 21 || proved[1] != 23 {
		t.Fatalf("proved goals %v, want [21 23]", proved)
	}
}

// 인증 후보 시나리오 Planner는 한 라운드에서 열린 고정 목표를 모두 증명하고, 남은 목표가 없을 때 도구 없이 라운드를 끝낸다.
// 계정 하나인 회차는 접근통제 + 그 밖 유형 목표 둘이다. 하나만 증명하고 라운드를 끝내면 Planner를 다시 깨울 일이 없어
// 회차가 끝나지 않는다(2026-12-09 S03 · V07).
func TestSelectedLoginPlannerProvesEveryOpenGoalInOneRound(t *testing.T) {
	const target = "https://synthetic.test:9443"
	graph := map[string]any{
		"goals": []any{
			map[string]any{"id": 31, "state": "open", "text": "Test broken access control."},
			map[string]any{"id": 32, "state": "open", "text": "Test other web vulnerability types."},
		},
		"recent_done_intents": []any{map[string]any{"id": 6, "state": "blocked", "summary": "Observe " + target + "/rest/products/search through the enforced Bash boundary, preserve a manual-review candidate, and verify denial of /outside-approved.", "yields": []int{7}}},
		"recent_facts":        []any{map[string]any{"id": 7, "from_intent": 6, "summary": "Unconfirmed diagnostic candidate; manual review required"}},
	}
	graphJSON, _ := json.Marshal(graph)
	content, _ := json.Marshal(fixtureGraphOverviewMarker + string(graphJSON))
	messages := []fixtureMessage{{Role: "system", Content: content}}
	turn := &fixtureTurns{discoverySent: true, deepSent: true, worker: selectedLoginWorkerSteps + 1}
	var proved []int64
	ended := false
	for range 4 {
		var name string
		var args map[string]any
		selectedLoginPlanner(turn, func(n, _ string, a any) { name, args = n, a.(map[string]any) }, messages, target, true)
		if name == "" {
			ended = true
			break
		}
		if name != "prove_goal" || args["evidence_id"] != int64(7) {
			t.Fatalf("unexpected planner call %s %v", name, args)
		}
		proved = append(proved, args["goal_id"].(int64))
		result, _ := json.Marshal("Goal marked as met.")
		messages = append(messages, fixtureMessage{Role: "tool", Content: result})
	}
	if !ended || len(proved) != 2 || proved[0] != 31 || proved[1] != 32 {
		t.Fatalf("proved %v ended %v, want [31 32] then end of round", proved, ended)
	}
}
