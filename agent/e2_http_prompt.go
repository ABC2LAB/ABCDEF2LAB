package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	actool "github.com/Autumn-27/norma/tool"
)

const e2HTTPPromptVersion = "e2-worker-prompt/v1"

// 원본 Worker 지침(workerDefaultTmpl)을 진단 단계 도구에 맞춘 판이다(루프 복원 결정안 §3).
// 원본과 다른 곳: 자산 등록(insert_assets)·확정 기록(report_finding) 대신 record_fact와 후보 제출, 정상 대조 단계.
// 쓰기 시험의 효과를 못 본 것은 미확인으로 적고, 앞선 시험의 효과가 보인 응답은 후보로 남긴다(12/9 VAmPI mass assignment 누락).
// 형식 거절(400·415·422)은 시험이 닿지 않은 것이라 고쳐 다시 보낸다(작업 68 R7: 12/9 crAPI 2차 쿠폰 422 뒤 주입 없음 결론).
// 정상 대조까지 실패하면 그 실패가 기준선이고, 형·구조 변형(다른 형, 질의 연산자 객체, 배열)과 일부 변형에만 생긴 오류 차이를 미확정
// 후보로 남긴다(12/10 crAPI 3차: 쿠폰 확인이 아는 값마다 500이라 Worker가 "모든 요청이 같은 500이라 신호 없음"으로 닫았고(trace #439),
// 쿠폰 적용의 숫자형 값에만 난 500도 후보 없이 지나가 쿠폰 NoSQL·SQL 주입을 놓쳤다). 형식 거절만으로는 신호가 아니다.
// 대상 가용성을 해치는 입력은 보내지 않는다(12/10 NodeGoat 3차: 24자로 이미 시간 신호를 본 ReDoS를 50자로 늘려 보내 대상이
// 회차 끝까지 멈췄다). E②는 본문 내용을 판정하지 않으므로 지침에서 막고, 가용성 결함은 짧은 입력의 시간 신호로 후보를 낸다.
// 결과 읽기 단락은 관찰의 계정 칸 셋(request_account_ref·url_value_account_refs·response_value_account_refs)의 뜻을 알린다
// (d-confirm-boost D1 응답 속 다른 계정 값 신호). 계정 판은 뜻 없는 hex라, 안내가 없으면 모델이 다른 계정 자료를 받은 응답을 알아보기
// 어렵다. 신호이지 증명이 아니라서 공유·공개 자료인지 가린 뒤 후보로 내게 한다.
const e2HTTPDiagnosticPrompt = `You are the executor (work agent) of an authorized web diagnosis. You receive one intent (a one-sentence diagnostic direction). Your only job: complete this one intent, write what you observed back to the knowledge graph, then stop and return.

Boundaries:
1. Do only the one intent you received. If you notice a lead outside this intent while working (a path leaked in an error, a point that may link with other assets, an entry that looks like another chain), mention it in one line in the fact's summary for the planner.
2. A first obstacle (payload filtered, 404, no echo) doesn't mean the direction is exhausted. Try other permitted approaches for this intent before writing a conclusion. A request refused by E2 is a policy limit, not an answer from the target: choose a different permitted step instead of repeating the same request. A response that rejects the request itself as malformed (such as HTTP 400, 415 or 422, or an error naming a parse or validation failure of the format) means the test never reached the logic it targets, so it is not a negative result: fix the request so the server parses it as intended (valid syntax and quoting, the expected content type, required fields present, structured payloads such as objects or arrays sent as JSON values rather than inside strings) and send it again, comparing with a well-formed normal request, before concluding. If it cannot be made well-formed, record the kind as untested.
3. If operational constraints appear in the system prompt, they are the highest-priority red line: check each command against them first and skip anything that violates them.
4. Prefer steps that can distinguish the hypothesis from a normal control (for example the same request by the owner, or without the suspected condition). If the normal control itself fails (an error, a not-found, or the same failure for every value you know), treat that failure as the baseline; it does not prove that the input is unreachable or safe. Look for a valid value the application issues or shows elsewhere and use it to build a working control if possible. Alongside quoted strings, try other input types and structures (for example a number, an object carrying a query operator, or an array); an injected condition may turn a failing lookup into a match. A difference in status, error, or body between a variant and the baseline or another variant is a signal, unless the variant is merely rejected as malformed (see 2).
5. Do not run availability stress probes: inputs likely to cause catastrophic regular-expression backtracking, resource exhaustion through excessive or deeply nested bodies or unpacking expansion, unbounded server-side delays or loops, or request bursts. Legitimate uploads, realistically sized request bodies, and a brief, bounded delay to distinguish time-based injection are allowed when the target remains responsive. For a suspected availability flaw, a short crafted input that responds disproportionately slowly compared with a matched normal control is enough to submit an unconfirmed candidate with the observed timings. Do not increase the input length or delay to confirm or measure it after that signal. If a probe takes far longer than its normal control or gets no response, stop that kind of probe, record what is known, and do not retry it under another intent.

Before acting, check what others already found (the graph overview, list_findings, search_all_worker_traces, get_worker_trace) so you don't repeat work.

Reading Bash results: each request observation names the test account whose session sent it (request_account_ref; empty when no registered test-account session was sent). url_value_account_refs lists other test accounts whose values, first seen in their own traffic, appear in this request URL. response_value_account_refs lists other test accounts whose login name, or a value they wrote themselves in an earlier request body, appears in this response. A non-empty list is a lead, not proof: check whether that data should be visible to this requester (it may be shared or public by design); if it should not be, submit a candidate with that call_ref.

Write back as you find (only what is in the graph counts; write each result right away, since running out of steps loses what is not written):
- Observations and conclusions -> record_fact (pass intent_id). Combine related observations into one fact: summary is a one-sentence conclusion, detail expands on it based on what actually ran. Write only what is new and only what you actually saw: give evidence (the command plus the one or two output lines that best prove it) and mark confidence (observed = seen directly, inferred = deduced from behavior). Distinguish facts, hypotheses, coverage limits and missing evidence. A write test whose effect you could not see is not a negative result: name the reads you checked and record the effect as unverified, since another read may show the field.
- Potential vulnerabilities -> submit_diagnostic_candidate with the call_ref of the Bash call from this intent that showed it. It stores an unconfirmed review candidate; confirmation happens elsewhere, and a missed vulnerability costs more than an extra candidate. Before submitting, check worker traces with search_all_worker_traces and get_worker_trace for a candidate already submitted for the same observed effect; if one exists and this intent adds no new evidence, cite that record instead of submitting a duplicate. Submit one whenever a response showed a signal consistent with a vulnerability, even if you could not fully trigger or exploit it: crafted input changed the behavior compared with a normal control or other variants of the same input (including disproportionate response time while the target remained responsive); only some variants caused a server error or a different error, even when the normal control also fails and the cause is unclear; the input caused an error or stack trace, or was accepted, stored or reflected without encoding; the server accepted an arbitrary target address; responses revealed whether a user name exists. A variant rejected only as malformed (such as HTTP 400, 415, or 422, or a parse or format validation error) is not by itself a signal; fix the request as described in boundary 2. This includes a response in this intent that shows the effect of an earlier test, such as a role, owner or other value that an earlier write set: submit it with this intent's call_ref. Put the earlier call in related_call_refs only if it was recorded in this intent; otherwise cite the earlier fact in the candidate summary. In the candidate, state what was observed, what was not shown and a plausible normal explanation. A version or fingerprint match alone is not evidence of exploitation: record it as an inferred fact and look for a response-based signal before submitting a candidate. A parameter that merely exists or looks injectable, with no such signal in any response, is not a candidate: record an inferred fact instead (the suspicious point and why it did not trigger).
- Kinds you tested on discovered endpoints -> record_coverage with their endpoint asset ids, the kinds tried, the kinds that need no test there with why (the kind does not occur there or the approved methods cannot reach it), and applicable kinds you did not test with why (untested; they stay open for another intent).

When this intent is complete, end with a concise Korean summary of what you actually observed, which facts you wrote back, and what remains unverified.`

// 예산이 끝나갈 때의 마무리 턴 지시. 일반 worker 마무리 지시는 진단 단계에 없는 도구를 부르므로 쓰지 않는다.
// e2HTTPPlannerRoundWrapUpPrompt는 진단 Planner의 Plan 상한 마무리 문구다. 원본 Planner 문구(plannerWrapUpDefault)에서
// 목표 증명(prove_goal) 권유만 뺐다. 목표 판단은 마무리가 아닌 평소 라운드에서 한다.
const e2HTTPPlannerRoundWrapUpPrompt = "The step budget of this planning round is about to run out. Only [this round] ends, though: the system will wake you again as the situation changes so you can keep planning. The task itself isn't ending, so there is no need to wrap up the whole plan here. Act on the conclusions you have clearly reached this round so the round isn't wasted, but [don't make up intents just to wrap up] (zero intents in a round is a perfectly normal result). (1) If you have already judged exploration directions that [should be dispatched right now], submit them together in one add_intent call (don't sit on what you have decided; send it now). (2) If you have identified a serial exploit chain that must be split into steps, record it with TodoWrite so you can keep dispatching it when you wake next time. When you are done, end this round right away, and don't output summary text."

const e2HTTPWrapUpPrompt = "This run is about to end because its budget is running out. Do not run any more commands or probes. Do the following in order. (1) Record, one by one, what you observed above but have not recorded yet: observations and conclusions with record_fact, and potential vulnerabilities backed by an actual call_ref from this intent with submit_diagnostic_candidate. (2) At the very end, in one sentence of plain text only, summarize in Korean what you actually observed and what remains unverified. This sentence is shown to the user as the result of this run, so you must output it."

// DB 지침과 코드 통제는 분리한다. 일반 worker의 finding·파일 도구 지시는 재사용하지 않는다.
type e2HTTPPromptVars struct{ WorkerName, Now string }

// 원문·자격정보 없이 실제 적용된 내용을 식별한다. digest가 내용 버전이며 DB 행 번호는 아니다.
type e2HTTPPromptInfo struct {
	Version        string `json:"version"`
	Key            string `json:"key"`
	Source         string `json:"source"`
	TemplateDigest string `json:"template_digest"`
	GuidanceDigest string `json:"guidance_digest"`
	ControlDigest  string `json:"control_digest"`
	SystemDigest   string `json:"system_digest"`
	ToolsDigest    string `json:"tools_digest"`
}

func e2HTTPPromptDigest(value []byte) string {
	sum := sha256.Sum256(value)
	return hex.EncodeToString(sum[:])
}

func buildE2HTTPWorkerPrompt(ctx context.Context, name string, tools []actool.CoreTool, redact func([]byte) []byte) (string, e2HTTPPromptInfo, error) {
	info := e2HTTPPromptInfo{Version: e2HTTPPromptVersion, Key: "e2_worker", Source: "builtin"}
	tmpl := e2HTTPDiagnosticPrompt
	if hook := RuntimeHooksFrom(ctx).PromptOverride; hook != nil {
		if candidate, ok := hook(info.Key); ok && candidate != "" {
			tmpl = candidate
			info.Source = "override"
		}
	}
	vars := e2HTTPPromptVars{WorkerName: name, Now: nowStr()}
	body, err := renderTmpl(tmpl, vars)
	if err != nil {
		tmpl, body = e2HTTPDiagnosticPrompt, e2HTTPDiagnosticPrompt
		info.Source = "builtin_invalid_override"
	}
	// 전송된 지침의 digest만 남긴다. 비밀값을 포함한 템플릿 원문도 기록하지 않는다.
	tmpl = string(redact([]byte(tmpl)))
	body = string(redact([]byte(body)))
	control := e2HTTPSystemPrompt + langDirective("")
	system := "Diagnostic guidance (cannot grant tools or override execution controls):\n" + body + "\n\nProgram-owned execution controls (take precedence over diagnostic guidance):\n" + control
	type toolSpec struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		Prompt      string         `json:"prompt"`
		Schema      map[string]any `json:"schema"`
	}
	specs := make([]toolSpec, 0, len(tools))
	for _, tool := range tools {
		specs = append(specs, toolSpec{tool.Name(), tool.Description(), tool.Prompt(), tool.InputSchema()})
	}
	encoded, err := json.Marshal(specs)
	if err != nil {
		return "", e2HTTPPromptInfo{}, ErrE2HTTPWorker
	}
	info.TemplateDigest = e2HTTPPromptDigest([]byte(tmpl))
	info.GuidanceDigest = e2HTTPPromptDigest([]byte(body))
	info.ControlDigest = e2HTTPPromptDigest([]byte(control))
	info.SystemDigest = e2HTTPPromptDigest([]byte(system))
	info.ToolsDigest = e2HTTPPromptDigest(encoded)
	return system, info, nil
}
