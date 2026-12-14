package agent

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"strings"
	"sync"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/llm"
)

// openSignalPlannerProbe는 Planner 모델 요청에 열린 신호가 실렸는지만 보고 한 라운드를 끝낸다.
type openSignalPlannerProbe struct {
	mu    sync.Mutex
	note  string
	saw   bool
	calls int
}

func (p *openSignalPlannerProbe) Complete(_ context.Context, request llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	for _, message := range request.Messages {
		if message.Role == llm.RoleUser && strings.Contains(message.Text(), "[Open signals]") && strings.Contains(message.Text(), p.note) {
			p.saw = true
		}
	}
	return llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("Round finished.")}}, "end_turn", llm.Usage{InputTokens: 10, OutputTokens: 10}, nil
}

func (*openSignalPlannerProbe) Stream(context.Context, llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{}, errors.New("non-streaming fixture"))
	}
}

// 실제 진단 Planner(Plan)가 저장된 시험 범위 기록의 열린 신호를 그 라운드 모델 입력에 싣는다.
func TestPlannerPlanShowsOpenCoverageSignals(t *testing.T) {
	t.Setenv(CoverageTriedProvenanceEnv, "off")
	pg := coveragePG(t)
	task, err := pg.CreateTask("open signal planner", "synthetic only", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	assets := pg.Assets()
	domain := fmt.Sprintf("open-signal-planner-%d.invalid", task.ID)
	if _, err := assets.AddAgentScope(task.ID, "root_domain", domain, "test", "agent"); err != nil {
		t.Fatal(err)
	}
	endpoint, err := assets.UpsertEndpoint(db.UpsertEndpointReq{URL: "http://" + domain + "/api/profile", Method: "GET", TaskID: task.ID})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = pg.DeleteTask(task.ID)
		_, _ = assets.DeleteByIDs([]int64{endpoint})
		_, _ = pg.Exec("DELETE FROM explorations WHERE id=$1", task.ExplorationID)
	})
	store := pg.Exploration(task.ExplorationID)
	DecomposeWithFixedGoals(t.Context(), nil, "", "synthetic task goal", "", nil, store, task.ID, false, 0, nil,
		[]GoalSpec{{VulnClass: GoalClassOtherTypes, Text: "Test other web vulnerability types."}})
	const note = "Check whether the internal URL is needed"
	entry := signalTestEntry("data_exposure", note, 1)
	entry.AssetIDs = []int64{endpoint}
	entry.SignalSent = map[int64]int{endpoint: 1}
	if _, err := store.AddNode(db.KindFact, map[string]any{"summary": "coverage", coveragePayloadKey: provenanceRecord(5, entry)}, 5, "confirmed", "worker", nil); err != nil {
		t.Fatal(err)
	}
	provider := &openSignalPlannerProbe{note: note}
	planner := NewPlanner(provider, "owned-probe", t.TempDir(), nil, 8192, 4)
	planner.SetNonStreaming(func() bool { return true })
	ctx := WithE2HTTPPlanning(t.Context())
	ctx = WithE2HTTPGoalEvidence(ctx, func(string) string { return "" })
	ctx = WithE2HTTPSentRequests(ctx, func() ([]E2HTTPSentRequest, bool) {
		return []E2HTTPSentRequest{{Method: "GET", Path: "/api/profile", Status: 200, Account: "tester", IntentID: 5}}, true
	})
	_, _, planErr := planner.Plan(ctx, task.ID, assets, store, "synthetic task goal", nil, nil)
	if provider.calls == 0 || !provider.saw {
		t.Fatalf("actual Planner model request omitted the open signal: plan=%v calls=%d", planErr, provider.calls)
	}
}
