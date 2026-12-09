package server

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
)

func newPromptReseedServer(t *testing.T) (*Server, *db.DB) {
	t.Helper()
	dsn, _, err := db.DSN()
	if err != nil {
		t.Skipf("no database config (%v) — skipping", err)
	}
	pg, err := db.Open(dsn)
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	t.Cleanup(func() { pg.Close() })
	return &Server{ctx: context.Background(), m: &Manager{pg: pg}}, pg
}

// clearSetting 은 시험 전에 1회성 플래그를 지워, 앞선 시험이나 기동 시드가 세운 값과 무관하게 돌게 한다.
func clearSetting(t *testing.T, pg *db.DB, key string) {
	t.Helper()
	if err := pg.SetSetting(key, "false"); err != nil {
		t.Fatal(err)
	}
}

// 기존 DB의 옛 본문은 새 버전으로 바뀌고 이전 본문은 버전 기록에 남아야 한다. 두 번째 호출은
// 플래그로 막혀 버전을 더 만들지 않아야 한다.
func TestReseedBuiltinPromptsReplacesOldBodyOnce(t *testing.T) {
	s, pg := newPromptReseedServer(t)
	seedPrompts(pg)
	const oldBody = legacyPlannerPromptFixture
	a, err := pg.GetAgentByKey("planner")
	if err != nil || a == nil {
		t.Fatalf("planner agent: %v, %v", a, err)
	}
	if _, err := pg.SavePrompt(a.ID, oldBody, "test", ""); err != nil {
		t.Fatal(err)
	}
	clearSetting(t, pg, "builtin_prompts_english_v1")

	s.reseedBuiltinPrompts()

	cur, err := pg.CurrentPrompt(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cur != agent.BuiltinPromptSeeds()["planner"] {
		t.Fatalf("planner prompt not refreshed: %q", cur[:40])
	}
	versions, err := pg.ListPromptVersions(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	kept := false
	for _, v := range versions {
		kept = kept || v.Template == oldBody
	}
	if !kept {
		t.Fatal("old prompt body must stay in version history")
	}

	if _, err := pg.SavePrompt(a.ID, oldBody, "test", ""); err != nil {
		t.Fatal(err)
	}
	s.reseedBuiltinPrompts()
	cur, err = pg.CurrentPrompt(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cur != oldBody {
		t.Fatal("reseed must run once: the flag should keep a later edit")
	}
	if _, err := pg.ResetPromptToDefault(a.ID, agent.BuiltinPromptSeeds()["planner"]); err != nil {
		t.Fatal(err)
	}
}

// 옛 기본값과 본문이 완전히 같아도 화면이나 다른 주체가 저장한 버전은 보존한다.
func TestReseedBuiltinPromptsPreservesAuthoredLegacyBody(t *testing.T) {
	s, pg := newPromptReseedServer(t)
	seedPrompts(pg)
	a, err := pg.GetAgentByKey("planner")
	if err != nil || a == nil {
		t.Fatalf("planner agent: %v, %v", a, err)
	}
	t.Cleanup(func() {
		if _, err := pg.ResetPromptToDefault(a.ID, agent.BuiltinPromptSeeds()["planner"]); err != nil {
			t.Error(err)
		}
	})
	for _, author := range []string{"ui", "other"} {
		if _, err := pg.SavePrompt(a.ID, legacyPlannerPromptFixture, "운영자 저장", author); err != nil {
			t.Fatal(err)
		}
		before, err := pg.ListPromptVersions(a.ID)
		if err != nil {
			t.Fatal(err)
		}
		clearSetting(t, pg, "builtin_prompts_english_v1")
		s.reseedBuiltinPrompts()
		cur, gotAuthor, err := pg.CurrentPromptWithAuthor(a.ID)
		if err != nil || cur != legacyPlannerPromptFixture || gotAuthor != author {
			t.Fatalf("authored legacy body changed: author=%q err=%v", gotAuthor, err)
		}
		after, err := pg.ListPromptVersions(a.ID)
		if err != nil || len(after) != len(before) {
			t.Fatalf("authored legacy body created a version: %d -> %d (err=%v)", len(before), len(after), err)
		}
	}
}

// 프로그램이 쓴 옛 기본값(시드·복원·갱신)은 1회성 플래그와 무관하게 기동마다 현재 기본값으로 오르고, 이전 본문은 버전 기록에
// 남는다. 이미 오른 뒤에는 버전을 더 만들지 않는다. 화면에서 저장한 본문은 같은 글이어도 보존한다.
func TestReseedBuiltinPromptsRefreshesProgramWrittenOldDefault(t *testing.T) {
	s, pg := newPromptReseedServer(t)
	seedPrompts(pg)
	a, err := pg.GetAgentByKey("planner")
	if err != nil || a == nil {
		t.Fatalf("planner agent: %v, %v", a, err)
	}
	t.Cleanup(func() {
		if _, err := pg.ResetPromptToDefault(a.ID, agent.BuiltinPromptSeeds()["planner"]); err != nil {
			t.Error(err)
		}
	})
	const olderDefault = "an earlier built-in planner body that a later release replaced"
	if _, err := pg.SavePrompt(a.ID, olderDefault, "내장 기본값", db.PromptAuthorSystem); err != nil {
		t.Fatal(err)
	}
	if err := pg.SetSetting("builtin_prompts_english_v1", "true"); err != nil {
		t.Fatal(err)
	}

	s.reseedBuiltinPrompts()

	cur, author, err := pg.CurrentPromptWithAuthor(a.ID)
	if err != nil || cur != agent.BuiltinPromptSeeds()["planner"] || author != db.PromptAuthorSystem {
		t.Fatalf("program-written old default not refreshed: author=%q err=%v", author, err)
	}
	versions, err := pg.ListPromptVersions(a.ID)
	if err != nil || len(versions) < 2 || versions[1].Template != olderDefault || versions[0].Note != "내장 기본값 갱신" {
		t.Fatalf("old default must stay in history under a refresh version: err=%v", err)
	}
	s.reseedBuiltinPrompts()
	again, err := pg.ListPromptVersions(a.ID)
	if err != nil || len(again) != len(versions) {
		t.Fatalf("refresh must be idempotent: %d -> %d (err=%v)", len(versions), len(again), err)
	}

	if _, err := pg.SavePrompt(a.ID, olderDefault, "운영자 저장", "ui"); err != nil {
		t.Fatal(err)
	}
	s.reseedBuiltinPrompts()
	if cur, author, err := pg.CurrentPromptWithAuthor(a.ID); err != nil || cur != olderDefault || author != "ui" {
		t.Fatalf("operator-saved body changed: author=%q err=%v", author, err)
	}
	if ver, err := pg.RefreshPromptToDefault(a.ID, agent.BuiltinPromptSeeds()["planner"], ""); err != nil || ver != 0 {
		t.Fatalf("stale refresh must leave UI version untouched: version=%d err=%v", ver, err)
	}
}

// 새 설치가 SeedPromptIfEmpty로 심은 기본값도 다음 버전 기동에서 새 코드 기본값으로 올라야 한다.
func TestReseedBuiltinPromptsRefreshesSeededOldDefault(t *testing.T) {
	s, pg := newPromptReseedServer(t)
	seedPrompts(pg)
	a, err := pg.GetAgentByKey("planner")
	if err != nil || a == nil {
		t.Fatalf("planner agent: %v", err)
	}
	t.Cleanup(func() {
		if _, err := pg.ResetPromptToDefault(a.ID, agent.BuiltinPromptSeeds()["planner"]); err != nil {
			t.Error(err)
		}
	})
	if _, err := pg.Exec(`UPDATE agents SET current_prompt_id=NULL WHERE id=$1`, a.ID); err != nil {
		t.Fatal(err)
	}
	const olderDefault = "built-in planner body from an earlier installation"
	if err := pg.SeedPromptIfEmpty(a.ID, olderDefault); err != nil {
		t.Fatal(err)
	}
	if cur, author, err := pg.CurrentPromptWithAuthor(a.ID); err != nil || cur != olderDefault || author != db.PromptAuthorSystem {
		t.Fatalf("seeded default: author=%q err=%v", author, err)
	}
	if err := pg.SetSetting("builtin_prompts_english_v1", "true"); err != nil {
		t.Fatal(err)
	}

	s.reseedBuiltinPrompts()

	cur, author, err := pg.CurrentPromptWithAuthor(a.ID)
	if err != nil || cur != agent.BuiltinPromptSeeds()["planner"] || author != db.PromptAuthorSystem {
		t.Fatalf("seeded old default not refreshed: author=%q err=%v", author, err)
	}
	versions, err := pg.ListPromptVersions(a.ID)
	if err != nil || len(versions) < 2 || versions[1].Template != olderDefault || versions[0].Note != "내장 기본값 갱신" {
		t.Fatalf("seeded old default not kept in version history: err=%v", err)
	}
}

// 기동 갱신은 내장 시드에 더해 따로 시드하는 보고서 작성·재검증 에이전트의 기본값도 본다.
func TestBuiltinPromptDefaultsCoverSeparatelySeededAgents(t *testing.T) {
	got := builtinPromptDefaults()
	if got["reporter"] != agent.ReporterDefaultPrompt || got[db.FindingRetestAgentKey] != agent.RetesterDefaultPrompt {
		t.Fatal("reporter or retester default missing")
	}
	for key, tmpl := range agent.BuiltinPromptSeeds() {
		if got[key] != tmpl {
			t.Fatalf("builtin seed %s missing", key)
		}
	}
}

// 재검증 에이전트는 내장 기본 시드와 별도로 생성된다. 실제 시드 경로로 만든 옛 본문도 기동 갱신 대상이다.
func TestReseedBuiltinPromptsRefreshesFindingRetester(t *testing.T) {
	s, pg := newPromptReseedServer(t)
	if err := pg.DeleteAgent(db.FindingRetestAgentKey); err != nil {
		t.Fatal(err)
	}
	clearSetting(t, pg, "finding_retester_seed_v1")
	if err := s.seedFindingRetester(); err != nil {
		t.Fatal(err)
	}
	a, err := pg.GetAgentByKey(db.FindingRetestAgentKey)
	if err != nil || a == nil {
		t.Fatalf("retester agent: %v", err)
	}
	t.Cleanup(func() {
		if _, err := pg.ResetPromptToDefault(a.ID, agent.RetesterDefaultPrompt); err != nil {
			t.Error(err)
		}
	})
	if current, author, err := pg.CurrentPromptWithAuthor(a.ID); err != nil || current != agent.RetesterDefaultPrompt || author != db.PromptAuthorSystem {
		t.Fatalf("retester seed must record program author: author=%q err=%v", author, err)
	}
	const olderDefault = "earlier built-in retester prompt"
	if _, err := pg.Exec(`UPDATE agent_prompts SET template_text=$1 WHERE id=(SELECT current_prompt_id FROM agents WHERE id=$2)`, olderDefault, a.ID); err != nil {
		t.Fatal(err)
	}
	s.reseedBuiltinPrompts()
	if current, author, err := pg.CurrentPromptWithAuthor(a.ID); err != nil || current != agent.RetesterDefaultPrompt || author != db.PromptAuthorSystem {
		t.Fatalf("separately seeded retester not refreshed: author=%q err=%v", author, err)
	}
}

// 화면 저장 여러 건은 버전 번호를 직렬화해야 한다. 기동 갱신도 마지막 UI 버전을 덮지 않는다.
func TestConcurrentPromptSavesRemainAuthoredAfterReseed(t *testing.T) {
	s, pg := newPromptReseedServer(t)
	seedPrompts(pg)
	a, err := pg.GetAgentByKey("planner")
	if err != nil || a == nil {
		t.Fatalf("planner agent: %v", err)
	}
	t.Cleanup(func() {
		if _, err := pg.ResetPromptToDefault(a.ID, agent.BuiltinPromptSeeds()["planner"]); err != nil {
			t.Error(err)
		}
	})
	before, err := pg.ListPromptVersions(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	const writers = 12
	start := make(chan struct{})
	results := make(chan error, writers)
	for i := range writers {
		go func() {
			<-start
			_, err := pg.SavePrompt(a.ID, fmt.Sprintf("operator prompt %d", i), "운영자 저장", "ui")
			results <- err
		}()
	}
	close(start)
	for range writers {
		if err := <-results; err != nil {
			t.Fatalf("concurrent UI save: %v", err)
		}
	}
	after, err := pg.ListPromptVersions(a.ID)
	if err != nil || len(after) != len(before)+writers {
		t.Fatalf("concurrent versions: %d -> %d (err=%v)", len(before), len(after), err)
	}
	s.reseedBuiltinPrompts()
	if current, author, err := pg.CurrentPromptWithAuthor(a.ID); err != nil || author != "ui" || !strings.HasPrefix(current, "operator prompt ") {
		t.Fatalf("last UI version changed after reseed: author=%q err=%v", author, err)
	}
}

// 갱신이 에이전트 행 잠금을 기다린 뒤 UI 저장을 다시 읽어야, 동시에 저장된 운영자 본문을 덮지 않는다.
func TestRefreshPromptWaitsForConcurrentOperatorEdit(t *testing.T) {
	_, pg := newPromptReseedServer(t)
	seedPrompts(pg)
	a, err := pg.GetAgentByKey("planner")
	if err != nil || a == nil {
		t.Fatalf("planner agent: %v", err)
	}
	t.Cleanup(func() {
		if _, err := pg.ResetPromptToDefault(a.ID, agent.BuiltinPromptSeeds()["planner"]); err != nil {
			t.Error(err)
		}
	})
	if _, err := pg.SavePrompt(a.ID, "old system prompt", "내장 기본값", db.PromptAuthorSystem); err != nil {
		t.Fatal(err)
	}
	tx, err := pg.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var id, promptID int64
	var version int
	if err := tx.QueryRow(`SELECT id FROM agents WHERE id=$1 FOR UPDATE`, a.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(`SELECT COALESCE(max(version),0)+1 FROM agent_prompts WHERE agent_id=$1`, a.ID).Scan(&version); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(`INSERT INTO agent_prompts(agent_id,version,template_text,note,updated_by)
		VALUES ($1,$2,'operator concurrent edit','운영자 저장','ui') RETURNING id`, a.ID, version).Scan(&promptID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`UPDATE agents SET current_prompt_id=$1 WHERE id=$2`, promptID, a.ID); err != nil {
		t.Fatal(err)
	}
	type result struct {
		version int
		err     error
	}
	done := make(chan result, 1)
	go func() {
		version, err := pg.RefreshPromptToDefault(a.ID, agent.BuiltinPromptSeeds()["planner"], "")
		done <- result{version, err}
	}()
	// SELECT ... FOR UPDATE 또는 잘못된 INSERT가 실제로 잠금 대기에 닿은 뒤 UI 트랜잭션을 끝낸다.
	deadline := time.Now().Add(3 * time.Second)
	for {
		var waiting int
		if err := pg.QueryRow(`SELECT count(*) FROM pg_stat_activity
			WHERE datname=current_database() AND state='active' AND wait_event_type='Lock'
			AND query LIKE '%agent_prompts%' AND pid<>pg_backend_pid()`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("prompt refresh did not reach the concurrent row lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	got := <-done
	if got.err != nil || got.version != 0 {
		t.Fatalf("refresh overwrote concurrent edit: version=%d err=%v", got.version, got.err)
	}
	if current, author, err := pg.CurrentPromptWithAuthor(a.ID); err != nil || current != "operator concurrent edit" || author != "ui" {
		t.Fatalf("concurrent UI edit changed: author=%q err=%v", author, err)
	}
}

// 이미 기본값이면 버전을 늘리지 않아야 한다(새 DB에서 시드 직후 호출되는 경로).
func TestReseedBuiltinPromptsSkipsCurrentDefault(t *testing.T) {
	s, pg := newPromptReseedServer(t)
	seedPrompts(pg)
	a, err := pg.GetAgentByKey("worker")
	if err != nil || a == nil {
		t.Fatalf("worker agent: %v, %v", a, err)
	}
	if _, err := pg.ResetPromptToDefault(a.ID, agent.BuiltinPromptSeeds()["worker"]); err != nil {
		t.Fatal(err)
	}
	before, err := pg.ListPromptVersions(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	clearSetting(t, pg, "builtin_prompts_english_v1")

	s.reseedBuiltinPrompts()

	after, err := pg.ListPromptVersions(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(after) != len(before) {
		t.Fatalf("versions %d -> %d, want unchanged", len(before), len(after))
	}
}

// 정확한 옛 기본값만 바뀌고, 사용자 문구와 다른 도구의 트리거는 그대로여야 한다.
func TestUpgradeReporterTriggerMessageReplacesKnownDefaultsOnly(t *testing.T) {
	s, pg := newPromptReseedServer(t)
	const edited = "운영자가 고친 문구"
	legacy, err := pg.CreateTrigger(&db.AgentTrigger{AgentKey: "reporter", Enabled: false, OnToolCall: true,
		ToolNames: []string{"report_finding"}, ToolCallMessage: legacyReporterTriggerFixtures[0]})
	if err != nil {
		t.Fatal(err)
	}
	type preservedTrigger struct {
		id      int64
		message string
	}
	var preserved []preservedTrigger
	for _, input := range []struct {
		message string
		tools   []string
	}{
		{"漏洞已登记", []string{"report_finding"}},
		{legacyReporterTriggerFixtures[1], []string{"other_tool"}},
	} {
		row, err := pg.CreateTrigger(&db.AgentTrigger{AgentKey: "reporter", Enabled: false, OnToolCall: true, ToolNames: input.tools, ToolCallMessage: input.message})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = pg.DeleteTrigger(row.ID) })
		preserved = append(preserved, preservedTrigger{row.ID, input.message})
	}
	custom, err := pg.CreateTrigger(&db.AgentTrigger{AgentKey: "reporter", Enabled: false, OnToolCall: true,
		ToolNames: []string{"report_finding"}, ToolCallMessage: edited})
	if err != nil {
		t.Fatal(err)
	}
	clearSetting(t, pg, "reporter_trigger_english_v1")

	s.upgradeReporterTriggerMessage()

	got := map[int64]string{}
	triggers, err := pg.ListTriggersFor("reporter")
	if err != nil {
		t.Fatal(err)
	}
	for _, tr := range triggers {
		got[tr.ID] = tr.ToolCallMessage
	}
	if got[legacy.ID] != reporterToolCallMessage {
		t.Fatalf("legacy message not upgraded: %q", got[legacy.ID])
	}
	if got[custom.ID] != edited {
		t.Fatalf("edited message changed: %q", got[custom.ID])
	}
	for _, row := range preserved {
		if got[row.id] != row.message {
			t.Fatalf("custom or unrelated trigger %d changed", row.id)
		}
	}
}

func TestReseedBuiltinPromptsPreservesCustomCurrentBody(t *testing.T) {
	s, pg := newPromptReseedServer(t)
	seedPrompts(pg)
	a, err := pg.GetAgentByKey("planner")
	if err != nil || a == nil {
		t.Fatalf("planner: %v", err)
	}
	previous, err := pg.CurrentPrompt(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pg.SavePrompt(a.ID, previous, "restore test fixture", "test"); err != nil {
			t.Error(err)
		}
	})
	for _, body := range []string{"OLD PROMPT BODY", "운영자가 저장한 프롬프트", "用户自定义提示"} {
		if _, err := pg.SavePrompt(a.ID, body, "test", "test"); err != nil {
			t.Fatal(err)
		}
		before, err := pg.ListPromptVersions(a.ID)
		if err != nil {
			t.Fatal(err)
		}
		clearSetting(t, pg, "builtin_prompts_english_v1")
		s.reseedBuiltinPrompts()
		cur, err := pg.CurrentPrompt(a.ID)
		if err != nil || cur != body {
			t.Fatalf("custom current changed: %q err=%v", cur, err)
		}
		after, err := pg.ListPromptVersions(a.ID)
		if err != nil || len(after) != len(before) {
			t.Fatal("custom prompt created a replacement version")
		}
	}
}

func TestLegacyPromptAndTriggerIdentity(t *testing.T) {
	if !isLegacyPromptDefault("planner", legacyPlannerPromptFixture) || isLegacyPromptDefault("worker", legacyPlannerPromptFixture) || isLegacyPromptDefault("planner", "OLD PROMPT BODY") {
		t.Fatal("legacy prompt identity mismatch")
	}
	for _, value := range legacyReporterTriggerFixtures {
		if !isLegacyReporterTrigger(value) || isLegacyReporterTrigger(value+" ") {
			t.Fatal("legacy trigger match is not exact")
		}
	}
	if isLegacyReporterTrigger("漏洞已登记") {
		t.Fatal("custom Han trigger was considered a default")
	}
}

func TestReporterToolCallMessageIsEnglish(t *testing.T) {
	if containsHan(reporterToolCallMessage) {
		t.Fatalf("trigger message must not contain Han: %q", reporterToolCallMessage)
	}
}
