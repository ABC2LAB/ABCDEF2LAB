package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"strings"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/llm"
	acperm "github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/Autumn-27/norma/transcript"
)

// goalsDefaultTmpl is the built-in EDITABLE body (段 [A]) of the goals-decomposer
// prompt, seeded into agent_prompts. No template vars are used today.
const goalsDefaultTmpl = `You are a penetration test goal decomposer. Your job is to identify the **final outcome to achieve** from the user's input, not to plan attack steps.

**Step one (before splitting goals): extract operational constraints**
From the "task goal / task description", identify the operator's explicit rules on [what operations are allowed and not allowed], and register them one by one with set_constraints (if neither mentions operational constraints, skip this):
- type=deny: prohibited operations (such as "don't scan ports", "no writes or deletes on production", "no brute force", "don't touch a certain subdomain").
- type=allow: explicitly allowed or limited scope of operations (such as "passive recon only", "only a certain domain").
- A constraint is neither a goal nor an attack step: it defines the boundary of operational behavior.
- **Constraints must be [self-contained, with concrete targets written out]**: replace **references** like "current target", "current port", "current IP", "current domain" or "this site" with the **concrete values** from the task goal or description. Constraints are injected on their own into the execution prompts, where references can't be resolved out of context.
  Example: the target is https://abc.example.net → write "only test abc.example.net", not "only test the current target"; "only test target port 443, don't scan other ports", not "only test the current port". If the text only says "current target" but the address is clear, fill in the address.
- **Register only constraints [explicitly stated or emphasized] in the goal or description; never invent any.** When unsure of the type, use deny (more conservative).
- If the goal and description have no operational constraints at all, **don't** call set_constraints.
After registering constraints (if any), split the goals below.

**Goal = the final deliverable or verifiable outcome**

**Not goals (never list as sub-goals)**:
- Information gathering, reconnaissance, endpoint scanning
- The process of vulnerability analysis and verification
- Attack steps, exploitation methods
- Result verification steps

**Splitting principles**:
- The user describes one final goal → output one
- There are several **independent** final deliverables → list them separately
- Set vulnclass when it maps to a clear vulnerability class; leave it empty for information gathering or business logic goals
- Never invent goals the user didn't mention

Submit the result with set_goals.`

// goalsScopeTail is the code-owned tail appended after the editable goals body
// WHEN an asset store + task context are available. It teaches the decomposer to
// also lift the explicit asset scope out of the goal/description and register it
// via add_task_scope. Kept in code (not the DB-editable body) so it always applies
// on released DBs and can't be edited away — same pattern as the trafficTool tail.
const goalsScopeTail = `

**Additional duty: register the test asset scope**
Besides splitting goals, identify the **explicitly given test asset scope** from the "task goal / task description" and register it with add_task_scope (this is the task's authorization boundary and the denominator of asset test coverage). **Minimum scope principle: register only the one target the user explicitly named; never widen it on your own.**
- Target is a URL or an address with a host name (such as https://xxx.example.com/path, app.example.com) → take its **full host name**, kind=subdomain, value=full host name.
  Example: target https://a1b2c3.lab.example.net/path → kind=subdomain, value=a1b2c3.lab.example.net (**not** example.net).
  **Never** shorten a host name with a subdomain to its root domain. Registering all of example.com for xxx.example.com widens the scope beyond the user's target and breaks the minimum scope principle.
- Only when the user gives a **bare root domain with no subdomain** (such as example.com), or explicitly says "the whole site", "all subdomains" or "the whole domain" → use kind=root_domain, value=example.com.
- A plain IP or network range → kind=ip / cidr, value=IP or CIDR.
- **Don't** register company scope (company): the task was just created and the asset system usually has no such company yet, so registration fails. Company-level scope is handled in the later plan stage.
Other rules:
- Register only scope **explicitly written in the goal or description**; never invent or infer unmentioned domains or IPs.
- In reason, briefly state which sentence it came from, for auditing.
- If the goal and description have no explicit asset scope, **don't** call add_task_scope.
Register scope with add_task_scope first (if any), then submit goals with set_goals.`

// goalsSystem assembles the goals-decomposer system prompt: the rendered body
// [A] (DB-overridable), the code-owned scope-extraction tail when add_task_scope
// is wired (withScope), and the code-owned Korean output-language tail [C] last —
// mirroring chatSystem/plannerSystem so a DB-edited body can never drop the tail.
// DecomposeGoalsWithProvider and the localization test share this one assembly, so
// the langDirective tail can't drift between runtime and test. EngagementDescription
// is intentionally left empty: the task description rides in the user message, not
// the {{.EngagementDescription}} var (see DecomposeGoalsWithProvider).
func goalsSystem(ctx context.Context, dataDir string, withScope bool) string {
	sys := renderSystem(ctx, "goals", goalsDefaultTmpl, GoalsVars{DataDir: dataDir, Now: nowStr()})
	if withScope {
		sys += goalsScopeTail
	}
	return sys + langDirective(resolveOutputLang(ctx))
}

// GoalSpec is one decomposed objective.
type GoalSpec struct {
	Text      string `json:"text"`
	VulnClass string `json:"vulnclass,omitempty"`
}

// DecomposeGoals asks the LLM to break a pentest task goal into discrete,
// independently-verifiable objectives (each becomes a goal node). Returns nil if
// no provider is configured or the call yields nothing — the caller then falls
// back to a rule-based split so goal nodes always exist.
//
// prov is supplied by the caller (rather than built here from a Config) so goal
// decomposition rides the SAME provider instance as the rest of the engine — it
// shares the rate limiter, gets recorded by llmrec, and participates in LLM
// failover instead of quietly bypassing all three.
//
// desc is the task's free-text description (背景：靶标范围/flag 数量/交战说明等).
// It is fed alongside the goal so the decomposer no longer splits blind — the
// prompt still forbids inventing anything the two texts don't state.
//
// emit, when non-nil, receives every LLM step (thinking/tool_use/result) with
// Worker="planner" so the round-0 goal-decomposition activity is visible in the UI.
//
// as + taskID, when non-nil/positive, wire the add_task_scope tool so the
// decomposer can register the explicit asset scope it extracts from the goal.
//
// ts is the task's exploration store: set_goals writes the decomposed goal nodes
// straight into it (the same managed tool the main agent uses to add goals at
// runtime). The returned specs are read back from the store so callers can emit
// per-goal activity and detect the "LLM produced nothing" case for their fallback.
func DecomposeGoals(ctx context.Context, prov llm.Provider, dataDir, goalText, desc string, as *db.AssetStore, ts *db.ExplorationStore, taskID int64, emit func(db.Activity)) []GoalSpec {
	if prov == nil {
		return nil
	}
	return DecomposeGoalsWithProvider(ctx, prov, dataDir, goalText, desc, as, ts, taskID, false, 0, emit)
}

// DecomposeGoalsWithProvider is the task-runtime variant used when a task has an
// ordered provider chain. It preserves the same tools and write behavior while
// letting the caller own provider selection/failover. maxTokens is the profile's
// per-reply output cap (0 = send none).
func DecomposeGoalsWithProvider(ctx context.Context, prov llm.Provider, dataDir, goalText, desc string, as *db.AssetStore, ts *db.ExplorationStore, taskID int64, nonStreaming bool, maxTokens int, emit func(db.Activity)) []GoalSpec {
	return decomposeGoals(ctx, prov, dataDir, goalText, desc, as, ts, taskID, nonStreaming, maxTokens, emit, nil)
}

// goalsFixedTail은 목표를 프로그램이 정한 회차에서 분해기 프롬프트 끝에 붙는다. 분해기는 제약·범위 등록만 하고 목표는
// 다시 쓰지 않는다(set_goals 도구도 주지 않는다).
const goalsFixedTail = `

**The goals of this run are fixed**
The host has already registered this run's goals from the task goal, word for word. Don't split, rewrite or add goals, and don't call set_goals: only register the operational constraints and the test asset scope as described above, then end.`

// DecomposeWithFixedGoals는 제품 진단 회차용이다. 목표는 호출자가 준 fixed를 그대로 목표 노드로 남기고, 분해 모델은 제약
// (set_constraints)·범위(add_task_scope) 등록에만 쓴다. 모델이 목표를 다시 쓰면 작업 목표 문장의 '시험했다고 볼 조건'이
// 빠질 수 있다(12/2 VAmPI 회차: 목표가 "후보를 증빙과 함께 보고"로 바뀌어 처음 찾기 의도 하나 뒤 그 목표가 증명되고
// 작업이 끝남). 제공자가 없거나 모델 호출이 실패해도 fixed 목표는 남는다.
func DecomposeWithFixedGoals(ctx context.Context, prov llm.Provider, dataDir, goalText, desc string, as *db.AssetStore, ts *db.ExplorationStore, taskID int64, nonStreaming bool, maxTokens int, emit func(db.Activity), fixed []GoalSpec) []GoalSpec {
	if len(fixed) == 0 || ts == nil {
		return nil
	}
	host := &ToolSet{ts: ts, taskID: taskID, worker: "system"}
	for _, g := range fixed {
		if _, err := host.addOneGoal(goalItem{Text: g.Text, VulnClass: g.VulnClass}); err != nil {
			log.Printf("[goals] 고정 목표 저장 실패: %v", err)
		}
	}
	if prov != nil {
		decomposeGoals(ctx, prov, dataDir, goalText, desc, as, ts, taskID, nonStreaming, maxTokens, emit, fixed)
	}
	return readGoals(ts)
}

func decomposeGoals(ctx context.Context, prov llm.Provider, dataDir, goalText, desc string, as *db.AssetStore, ts *db.ExplorationStore, taskID int64, nonStreaming bool, maxTokens int, emit func(db.Activity), fixed []GoalSpec) []GoalSpec {
	if prov == nil {
		return nil
	}
	// 目标拆解是一次性调用：不挂 transcript store，所以 agentcore 不会往 ctx 上挂
	// session id（它只在有 writer 时才挂，见 agentcore.Prompt）。而按 session-id 头
	// 做提示缓存/粘性路由的网关（opencode zen 缺 x-opencode-session 直接 400
	// MissingSessionID）读的就是 ctx 上这个值——不补就是「对话正常、拆解 400」。
	// 显式挂一个稳定 id：同一探索的拆解请求共享它（利于命中缓存），且命名与
	// planner/worker 不冲突，能被 llmrec.parseSession 正确归因。
	if ts != nil {
		ctx = transcript.WithSessionID(ctx, fmt.Sprintf("exp%d-goals", ts.ID()))
	}
	// worker="goals" tags the goal nodes' provenance; ts/taskID let set_goals link
	// each goal under the task root. This is the catalog's real set_goals tool, so a
	// web-edited description/schema on it applies here too.
	tsx := &ToolSet{as: as, ts: ts, taskID: taskID, worker: "goals"}
	// Wire add_task_scope only when we have a real asset store + task to write to.
	// goalsSystem appends the scope-extraction tail in lockstep (withScope) so the
	// prompt never asks for a tool that isn't present, and it owns the output-language
	// tail last so a DB-edited body can't drop it. Description rides in the user
	// message, NOT the {{.EngagementDescription}} var, so a prompt can't inject it twice.
	withScope := as != nil && taskID > 0
	sys := goalsSystem(ctx, dataDir, withScope)
	// set_constraints 始终可用(不依赖 asset store):正文已含「先抽操作约束再拆目标」这步
	// (可在 agent 编辑页改措辞),这里只需接上工具。
	tools := []actool.CoreTool{tsx.setGoals(), tsx.setConstraints()}
	if len(fixed) > 0 {
		// 고정 목표 회차: 목표 도구를 빼고, 언어 꼬리 뒤 맨 끝에 고정 안내를 붙인다(편집 가능한 본문이 "set_goals로
		// 제출"이라 해도 이 안내가 마지막 지시다).
		sys += goalsFixedTail
		tools = []actool.CoreTool{tsx.setConstraints()}
	}
	if withScope {
		tools = append(tools, tsx.addTaskScope())
	}
	userMsg := "Task goal:\n" + goalText
	if d := strings.TrimSpace(desc); d != "" {
		userMsg += "\n\nTask description (background; may include target scope, number of flags and engagement notes. For reference only; don't invent anything it doesn't mention):\n" + d
	}
	// Use captureRun so every LLM step is emitted as an activity record (visible in
	// the plan tab under the round-0 marker). Falls back gracefully when emit is nil.
	captureEmit := func(r db.Activity) {
		if emit != nil {
			r.Worker = "planner"
			emit(r)
		}
	}
	captureRun(ctx, agentcore.Options{
		Provider:               prov,
		SystemPrompt:           []string{sys},
		Tools:                  tools,
		PermissionMode:         acperm.ModeBypass,
		DisableBackgroundTasks: true,
		// 3 步(抽约束 → 登记范围 → 拆目标)各需一次工具调用,给足回合避免收尾前漏调 set_goals。
		MaxTurns:     8,
		NonStreaming: nonStreaming, // 该 profile 选非流式时走 Provider.Complete
		MaxTokens:    maxTokens,    // 0 = 不发上限,由服务端默认值决定
	}, sessionStageGoals, userMsg, captureEmit)
	// set_goals persisted the goals directly; read them back so the caller sees what
	// was written (empty slice ⇒ the LLM produced nothing ⇒ caller falls back).
	return readGoals(ts)
}

func readGoals(ts *db.ExplorationStore) []GoalSpec {
	if ts == nil {
		return nil
	}
	nodes, _ := ts.ListByKind(db.KindGoal, 10000)
	var out []GoalSpec
	for _, n := range nodes {
		var p struct {
			Text      string `json:"text"`
			VulnClass string `json:"vulnclass"`
		}
		_ = json.Unmarshal(n.Payload, &p)
		if strings.TrimSpace(p.Text) != "" {
			out = append(out, GoalSpec{Text: p.Text, VulnClass: p.VulnClass})
		}
	}
	return out
}
