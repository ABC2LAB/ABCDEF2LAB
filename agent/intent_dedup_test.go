package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
)

// 비교용 요약은 대소문자·일반 문장부호·공백만 다른 요약을 같게 보고, 경로 구분자와 글자·숫자가 다르면 다르게 본다(한글 포함).
func TestIntentSummaryKey(t *testing.T) {
	same := [][2]string{
		{"Enumerate /users/v1 endpoints for IDOR", "  enumerate /USERS/v1 ENDPOINTS, for idor!"},
		{"로그인 API 응답 확인", "로그인  API 응답 확인."},
	}
	for _, c := range same {
		if intentSummaryKey(c[0]) != intentSummaryKey(c[1]) {
			t.Errorf("%q and %q differ", c[0], c[1])
		}
	}
	for _, c := range [][2]string{
		{"Test user 1 orders", "Test user 2 orders"},
		{"로그인 응답", "가입 응답"},
		{"Read the userlist", "Read the user list"},
		{"Test IDOR on /api/user-profile", "Test IDOR on /api/user/profile"},
		{"Test IDOR on /api/v1/orders", "Test IDOR on /api/v1-orders"},
		{"Test IDOR on /api/user_profile", "Test IDOR on /api/user/profile"},
		{"Test IDOR on /api/user-profile", "Test IDOR on /api/user.profile"},
		{"Test IDOR on /api/user_profile", "Test IDOR on /api/user.profile"},
		{"Test IDOR on /api/user/profile", "Test IDOR on /api/user.profile"},
	} {
		if intentSummaryKey(c[0]) == intentSummaryKey(c[1]) {
			t.Errorf("%q and %q are the same", c[0], c[1])
		}
	}
	if intentSummaryKey(" ?! ") != "" {
		t.Error("punctuation-only summary is not empty")
	}
	if intentAssetKey([]int64{3, 1, 3}) != intentAssetKey([]int64{1, 3}) || intentAssetKey([]int64{1}) == intentAssetKey([]int64{1, 2}) || intentAssetKey(nil) != intentAssetKey([]int64{}) {
		t.Error("asset key is not an order-free set")
	}
}

// add_intent는 같은 작업에 요약·자산이 같은 진행 중(open·running·paused) 의도가 있으면 만들지 않고 그 의도 번호를 알린다.
// 한 묶음 안의 같은 의도도 둘째부터 막는다. 자산이 다르거나 앞 의도가 끝났으면 만든다(12/11 gpt-oss 회차: 28개 중 고유 11개).
func TestAddIntentRejectsActiveDuplicate(t *testing.T) {
	d := testDB(t)
	defer d.Close()
	task, err := d.CreateTask("intent dedup", "synthetic only", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	assets := d.Assets()
	assetID, err := assets.UpsertRootDomain(db.UpsertRootDomainReq{Domain: fmt.Sprintf("intent-dedup-%d.invalid", time.Now().UnixNano())})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = assets.DeleteByIDs([]int64{assetID}) })
	store := d.Exploration(task.ExplorationID)
	tools := NewToolSet(store, "planner")
	tools.SetTaskID(task.ID)
	add := tools.addIntent()
	call := func(input any) (string, bool) {
		raw, _ := json.Marshal(input)
		r, err := add.Call(context.Background(), raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r.Flatten(), r.IsError
	}
	out, isErr := call(map[string]any{"intents": []map[string]any{
		{"summary": "Check the order API for IDOR"},
		{"summary": "check the ORDER api, for idor."},
		{"summary": "Check the order API for IDOR", "asset_ids": []int64{assetID}},
		{"summary": "Check the profile API for IDOR"},
	}})
	var batch struct {
		IDs    []int64           `json:"ids"`
		Errors map[string]string `json:"errors"`
	}
	if isErr || json.Unmarshal([]byte(out), &batch) != nil || len(batch.IDs) != 4 {
		t.Fatal(out)
	}
	first := batch.IDs[0]
	if first == 0 || batch.IDs[1] != 0 || batch.IDs[2] == 0 || batch.IDs[3] == 0 || len(batch.Errors) != 1 ||
		!strings.Contains(batch.Errors["1"], fmt.Sprintf("intent %d with the same summary and asset_ids is still open", first)) {
		t.Fatalf("batch: %s", out)
	}
	// 메인 에이전트 채팅의 직접 추가도 같은 경로를 써서 진행 중인 작업을 중복 배정하지 않는다.
	human := NewToolSet(store, "human").addIntent()
	raw, _ := json.Marshal(map[string]any{"summary": "Check the order API for IDOR"})
	result, err := human.Call(context.Background(), raw, nil)
	if err != nil || !result.IsError || !strings.Contains(result.Flatten(), fmt.Sprintf("intent %d", first)) {
		t.Fatalf("human duplicate: result=%v err=%v", result, err)
	}
	for _, state := range []string{"running", "paused"} {
		if err := store.SetIntentState(first, state); err != nil {
			t.Fatal(err)
		}
		if out, isErr := call(map[string]any{"summary": "Check the order API for IDOR"}); !isErr || !strings.Contains(out, "is still "+state) {
			t.Fatalf("%s duplicate was added: %s", state, out)
		}
	}
	// 끝난 의도와 같은 방향은 다시 시험일 수 있어 막지 않는다.
	if err := store.SetIntentState(first, "done"); err != nil {
		t.Fatal(err)
	}
	if out, isErr := call(map[string]any{"summary": "Check the order API for IDOR"}); isErr || !strings.HasPrefix(out, "intent created: ") {
		t.Fatalf("finished intent blocked a new one: %s", out)
	}
	// 자산 id 없이 경로만 적은 의도도 다른 경로라면 진행 중 중복으로 묶지 않는다.
	for _, summary := range []string{"Test IDOR on /api/user-profile", "Test IDOR on /api/user/profile"} {
		if out, isErr := call(map[string]any{"summary": summary}); isErr || !strings.HasPrefix(out, "intent created: ") {
			t.Fatalf("distinct path %q was blocked: %s", summary, out)
		}
	}
	intents, _ := store.ListByKind(db.KindIntent, 20)
	if len(intents) != 6 {
		t.Fatalf("intents stored = %d, want 6", len(intents))
	}
}

// 완료 기록이 최근 500칸을 채워도 더 오래된 진행 중 의도를 찾는다.
func TestAddIntentFindsOlderActiveIntent(t *testing.T) {
	d := testDB(t)
	defer d.Close()
	task, err := d.CreateTask("older active intent dedup", "synthetic only", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteTask(task.ID) })
	store := d.Exploration(task.ExplorationID)
	first, err := store.AddIntent(map[string]any{"summary": "Check the order API for IDOR"}, 5, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	for i := range intentDedupScan + 1 {
		id, err := store.AddIntent(map[string]any{"summary": fmt.Sprintf("Completed direction %d", i)}, 5, nil, "planner")
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SetIntentState(id, "done"); err != nil {
			t.Fatal(err)
		}
	}
	tools := NewToolSet(store, "planner")
	if dup, ok := tools.activeDuplicateIntent("check the ORDER api, for idor.", nil); !ok || dup.ID != first {
		t.Fatalf("older active intent %d was missed: duplicate=%v found=%t", first, dup, ok)
	}
}
