package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
)

const claimFilled = `,"claimed_method":"get","claimed_path":"/books/v1/quartz-atlas"`

// claimFixture는 후보 도구와 진단 로그를 묶은 시험 틀이다. submit은 후보 하나를 내고 (오류 여부, 도구 글)을 준다. 후보는
// vulnClass가 다르면 다른 후보다(같은 호출·같은 근거).
type claimFixture struct {
	t         *testing.T
	ctx       context.Context
	log       *diagnosticlog.Logger
	store     *candidateMemoryStore
	state     *e2HTTPToolState
	tool      actool.CoreTool
	execution *e2proxy.Execution
	binding   E2HTTPExecution
}

func newClaimFixture(t *testing.T) *claimFixture {
	return newClaimFixtureWithLog(t, true)
}

func newClaimFixtureWithoutLog(t *testing.T) *claimFixture {
	return newClaimFixtureWithLog(t, false)
}

func newClaimFixtureWithLog(t *testing.T, withLog bool) *claimFixture {
	t.Helper()
	execution, _, binding := e2WorkerFixture(t)
	var log *diagnosticlog.Logger
	if withLog {
		var err error
		log, err = diagnosticlog.Create(t.TempDir(), "run", binding.TaskID, binding.RunRef)
		if err != nil {
			t.Fatal(err)
		}
	}
	f := &claimFixture{t: t, log: log, store: &candidateMemoryStore{}, state: &e2HTTPToolState{}, execution: execution, binding: binding}
	ctx := t.Context()
	if log != nil {
		ctx = diagnosticlog.With(ctx, log)
	}
	f.ctx = WithRunInfo(ctx, RunInfo{TaskID: binding.TaskID, IntentID: binding.IntentID})
	// multi-call은 요청 2건, single-call은 요청 1건인 Bash 호출이다.
	request := func(sequence uint64, path string) e2proxy.HTTPObservation {
		return e2proxy.HTTPObservation{Sequence: sequence, AttemptRef: "attempt-" + path, Method: "GET", Endpoint: "/books/{resource}", RuleRef: "approved-rule",
			Decision: "allowed", StatusCode: 200, ResponseComplete: true, ForwardAttempted: true, AuditComplete: true, RequestPath: path}
	}
	for ref, observations := range map[string][]e2proxy.HTTPObservation{
		"multi-call":  {request(1, "/books/v1/quartz-atlas"), request(2, "/books/v1/other-book")},
		"single-call": {request(3, "/books/v1/quartz-atlas")},
	} {
		f.state.observeDiagnostic(execution, binding.IntentID, "curl", e2runner.Result{ToolOutput: "responses", Trusted: e2runner.TrustedResult{
			Execution: execution.SnapshotForIntent(binding.IntentID), Classification: "completed",
			Call: e2proxy.CallResult{IntentID: binding.IntentID, CallRef: ref, Final: true, AuditComplete: true, Observations: observations}}})
	}
	f.tool = newE2DiagnosticCandidateTool(f.store, binding, f.state)
	return f
}

func claimInput(vulnClass, summary, extra string) string {
	return `{"call_ref":"multi-call","vulnclass":"` + vulnClass + `","name":"합성 후보","summary":"` + summary + `"` + extra + `}`
}

func (f *claimFixture) submit(vulnClass, extra string) (bool, string) {
	f.t.Helper()
	result, err := f.tool.Call(f.ctx, json.RawMessage(claimInput(vulnClass, "관찰", extra)), nil)
	if err != nil {
		f.t.Fatal(err)
	}
	return result.IsError, result.Flatten()
}

// saved는 지금까지 저장된 후보 수가 want인지 보고 마지막 후보를 준다(유효성 포함).
func (f *claimFixture) saved(want int) db.DiagnosticCandidate {
	f.t.Helper()
	if len(f.store.candidates) != want {
		f.t.Fatalf("저장된 후보 %d건, 기대 %d건", len(f.store.candidates), want)
	}
	c := f.store.candidates[want-1]
	if c.Validate() != nil {
		f.t.Fatalf("저장된 후보가 유효하지 않음: %+v", c)
	}
	return c
}

// claimReasons는 진단 로그를 닫고 candidate_claim_checked 줄의 사유 코드를 남은 순서대로 준다. 로그 자체가 불완전·오류로
// 표시되면 실패다.
func (f *claimFixture) claimReasons() []string {
	f.t.Helper()
	if err := f.log.Close(); err != nil || f.log.Err() != nil || f.log.Incomplete() {
		f.t.Fatalf("진단 로그 상태: close=%v err=%v incomplete=%v", err, f.log.Err(), f.log.Incomplete())
	}
	raw, err := os.ReadFile(f.log.Path())
	if err != nil {
		f.t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var e diagnosticlog.Event
		if json.Unmarshal([]byte(line), &e) != nil {
			f.t.Fatal("진단 로그 줄이 JSON이 아님")
		}
		if e.Event != "candidate_claim_checked" {
			continue
		}
		// 호출 참조는 로그에 digest로 남는다(후보 단위로 묶어 셀 때 쓴다).
		if e.Status != "completed" || e.Stage != "candidate_storage" || e.CallRef == "" || strings.HasSuffix(e.CallRef, "-call") || e.Tool != "submit_diagnostic_candidate" {
			f.t.Fatalf("candidate_claim_checked 줄: %+v", e)
		}
		out = append(out, strings.TrimPrefix(e.ReasonCode, "candidate_claim_"))
	}
	return out
}

// 주장 자원 칸(claimed_method·claimed_path, 사용자 결정 2026-12-07): 후보가 어느 요청에 관한 것인지 모델이 적는다. 요청이 여러 건인
// 호출을 근거로 칸 없이 온 객체 수준 후보는 저장 전에 한 번만 붙잡고 칸을 채워 다시 내게 한다. 다시 낸 판은 칸이 있든 없든 저장한다. 어떤 경우에도 후보를
// 잃지 않는다. 내용이 맞는지는 도구가 보지 않는다(회차 마감이 E② 짝 기록과 맞춰 본다).
func TestCandidateClaimHeldOnceThenSaved(t *testing.T) {
	f := newClaimFixture(t)
	// 처음부터 채운 객체 수준 후보: 바로 저장한다. 메서드는 대문자로 맞춘다.
	if isErr, text := f.submit("IDOR/BOLA first", claimFilled); isErr || strings.Contains(text, "claimed_") {
		t.Fatalf("칸을 채운 후보: %s", text)
	}
	if c := f.saved(1); c.ClaimedMethod != "GET" || c.ClaimedPath != "/books/v1/quartz-atlas" {
		t.Fatalf("주장 자원이 저장되지 않음: %q %q", c.ClaimedMethod, c.ClaimedPath)
	}
	// 칸 없이 옴: 붙잡고(아직 저장 안 함) 다시 내라고 한다. 칸을 채워 다시 내면 그 판을 저장한다.
	isErr, text := f.submit("IDOR/BOLA refill", ``)
	if !isErr || len(f.store.candidates) != 1 || !strings.Contains(text, "diagnostic_candidate_claim_needed") ||
		!strings.Contains(text, "claimed_method") || !strings.Contains(text, "claimed_path") || !strings.Contains(text, "request_path") {
		t.Fatalf("칸 없는 객체 수준 후보를 붙잡지 않음: isErr=%v n=%d text=%s", isErr, len(f.store.candidates), text)
	}
	if isErr, text := f.submit("IDOR/BOLA refill", claimFilled); isErr || strings.Contains(text, "claimed_") {
		t.Fatalf("칸을 채워 다시 낸 후보: %s", text)
	}
	if c := f.saved(2); c.ClaimedMethod != "GET" || c.ClaimedPath != "/books/v1/quartz-atlas" {
		t.Fatalf("다시 낸 판의 주장 자원: %+v", c)
	}
	// 다시 냈는데 또 칸이 없음: 그 판을 주장 없이 저장한다(후보당 한 번만 붙잡는다).
	if isErr, _ := f.submit("IDOR/BOLA never", ``); !isErr {
		t.Fatal("칸 없는 객체 수준 후보를 붙잡지 않음")
	}
	if isErr, text := f.submit("IDOR/BOLA never", ``); isErr || !strings.Contains(text, "cannot continue to follow-up review") || !strings.Contains(text, "will not add them") {
		t.Fatalf("또 칸 없이 낸 후보: isErr=%v text=%s", isErr, text)
	}
	if c := f.saved(3); c.ClaimedMethod != "" || c.ClaimedPath != "" {
		t.Fatalf("주장 없이 저장돼야 함: %+v", c)
	}
	// 주장 없이 저장한 뒤 칸을 채워 또 냄: 저장소 중복 검사가 옛 후보를 돌려주므로 바뀌지 않았다고 알린다(#1155 윤재상 봇 P2).
	if isErr, text := f.submit("IDOR/BOLA never", claimFilled); isErr || !strings.Contains(text, "already recorded") || !strings.Contains(text, "was not changed") {
		t.Fatalf("저장 뒤 칸을 채워 다시 낸 후보: isErr=%v text=%s", isErr, text)
	}
	// 형식이 틀린 칸도 같다: 한 번 붙잡고, 또 틀리면 주장 없이 저장한다.
	if isErr, text := f.submit("IDOR/BOLA invalid", `,"claimed_method":"GET","claimed_path":"/books/v1/x?id=1"`); !isErr || !strings.Contains(text, "diagnostic_candidate_claim_needed") {
		t.Fatalf("형식 틀린 칸을 붙잡지 않음: %s", text)
	}
	before := len(f.store.candidates)
	if isErr, text := f.submit("IDOR/BOLA invalid", `,"claimed_method":"GET"`); isErr || !strings.Contains(text, "cannot continue to follow-up review") {
		t.Fatalf("또 형식 틀린 칸: isErr=%v text=%s", isErr, text)
	}
	if c := f.saved(before + 1); c.ClaimedMethod != "" || c.ClaimedPath != "" {
		t.Fatalf("형식 틀린 주장이 남음: %+v", c)
	}
	// 그 밖 유형은 붙잡지 않는다: 칸이 없으면 아무 말 없이 저장하고, 있으면 남기고, 형식이 틀리면 칸만 버린다.
	n := len(f.store.candidates)
	if isErr, text := f.submit("sql_injection none", ``); isErr || strings.Contains(text, "claimed_") {
		t.Fatalf("그 밖 유형 후보(칸 없음): isErr=%v text=%s", isErr, text)
	}
	if isErr, text := f.submit("sql_injection filled", `,"claimed_method":"POST","claimed_path":"/users/v1/login"`); isErr {
		t.Fatalf("그 밖 유형 후보(칸 있음): %s", text)
	}
	if c := f.saved(n + 2); c.ClaimedMethod != "POST" || c.ClaimedPath != "/users/v1/login" {
		t.Fatalf("그 밖 유형 후보의 주장 자원: %+v", c)
	}
	if isErr, text := f.submit("sql_injection invalid", `,"claimed_method":"GET","claimed_path":7`); isErr || !strings.Contains(text, "were not recorded") {
		t.Fatalf("그 밖 유형 후보(형식 틀림): isErr=%v text=%s", isErr, text)
	}
	if c := f.saved(n + 3); c.ClaimedMethod != "" || c.ClaimedPath != "" {
		t.Fatalf("형식 틀린 주장이 남음: %+v", c)
	}
	// 요청이 1건인 호출을 근거로 한 객체 수준 후보는 칸이 없어도 붙잡지 않는다(그 관찰이 그대로 원본이라 주장이 쓰이지 않는다).
	result, err := f.tool.Call(f.ctx, json.RawMessage(`{"call_ref":"single-call","vulnclass":"IDOR/BOLA","name":"합성 후보","summary":"관찰"}`), nil)
	if err != nil || result.IsError || strings.Contains(result.Flatten(), "claimed_") {
		t.Fatalf("요청 1건 호출의 객체 수준 후보: err=%v isError=%v text=%s", err, result.IsError, result.Flatten())
	}
	if c := f.saved(n + 4); c.CallRef != "single-call" || c.ClaimedMethod != "" {
		t.Fatalf("요청 1건 호출의 후보: %+v", c)
	}
	// 이미 저장한 후보를 다시 내면 저장소는 처음 기록을 돌려준다. 응답은 실제 보관 상태를 알린다: 주장을 바꿔 냈으면(없던 것을
	// 채웠든, 다른 값으로 바꿨든, 뺐든) 바뀌지 않았다고 알리고, 그대로 또 냈으면 아무 말도 덧붙이지 않는다(이동찬 리뷰).
	for name, tc := range map[string]struct {
		vulnClass, extra string
		late             bool
	}{
		"그 밖 유형: 없던 주장을 채움":    {"sql_injection none", `,"claimed_method":"GET","claimed_path":"/users/v1/x"`, true},
		"그 밖 유형: 주장을 다른 값으로":   {"sql_injection filled", `,"claimed_method":"GET","claimed_path":"/users/v1/other"`, true},
		"그 밖 유형: 주장을 뺌":        {"sql_injection filled", ``, true},
		"그 밖 유형: 그대로 또 냄":      {"sql_injection filled", `,"claimed_method":"POST","claimed_path":"/users/v1/login"`, false},
		"객체 수준: 처음 주장을 다른 값으로": {"IDOR/BOLA first", `,"claimed_method":"GET","claimed_path":"/books/v1/other-book"`, true},
		"객체 수준: 그대로 또 냄":       {"IDOR/BOLA first", claimFilled, false},
	} {
		isErr, text := f.submit(tc.vulnClass, tc.extra)
		if isErr || strings.Contains(text, "stored record was not changed") != tc.late {
			t.Fatalf("%s: isErr=%v 안내=%v text=%s", name, isErr, !tc.late, text)
		}
	}
	f.store.candidates = f.store.candidates[:n+4] // 메모리 저장소는 중복을 거르지 않는다(실제 저장소는 처음 기록을 돌려준다).
	// Worker 끝에 붙잡아 둔 후보가 없다(전부 다시 냈다).
	f.state.flushHeldCandidates(f.ctx)
	if len(f.store.candidates) != n+4 {
		t.Fatalf("다시 낸 후보를 끝에 또 저장함: %d건", len(f.store.candidates))
	}
	// 도구 스키마가 두 칸을 문자열로 알리고, 필수 목록에는 넣지 않는다. 객체 수준 후보는 꼭 채우라고 설명에 적는다.
	schema := f.tool.InputSchema()
	for _, key := range []string{"claimed_method", "claimed_path"} {
		property, ok := schema["properties"].(map[string]any)[key].(map[string]any)
		if !ok || property["type"] != "string" || !strings.Contains(property["description"].(string), "For IDOR/BOLA candidates") ||
			!strings.Contains(property["description"].(string), "claimed_attempt_ref instead") {
			t.Fatalf("스키마에 %s 칸이 없거나 안내가 없음: %+v", key, property)
		}
	}
	for _, required := range schema["required"].([]string) {
		if strings.HasPrefix(required, "claimed_") {
			t.Fatalf("주장 자원 칸이 스키마 필수 목록에 들어감: %v", schema["required"])
		}
	}
	if description := f.tool.Description(); !strings.Contains(description, "For IDOR/BOLA candidates, name the object request") {
		t.Fatalf("도구 설명에 안내가 없음: %s", description)
	}
	// 진단 로그: 붙잡음(held_*)·다시 냄(refilled·still_*)·늦게 채움(late)을 사유 코드로 나눠 남긴다.
	// 끝의 다시 내기 여섯 건은 맵 순서라 따로 센다: 주장을 바꾼 넷은 late(그 밖 유형 셋, 객체 수준 하나), 그대로 낸 둘은 세지 않는다.
	want := "object_filled,object_held_missing,object_refilled,object_held_missing,object_still_missing,object_late," +
		"object_held_invalid,object_still_invalid,other_missing,other_filled,other_invalid,object_not_needed"
	got := f.claimReasons()
	if len(got) != 16 || strings.Join(got[:12], ",") != want {
		t.Fatalf("주장 칸 진단 로그 사유:\n got %s\nwant %s + late 넷", strings.Join(got, ","), want)
	}
	late := map[string]int{}
	for _, reason := range got[12:] {
		late[reason]++
	}
	if late["other_late"] != 3 || late["object_late"] != 1 {
		t.Fatalf("다시 낸 후보의 사유: %v", late)
	}
}

// dedupingCandidateStore는 실제 저장소처럼 같은 후보(실행·호출·유형·이름·증거)를 다시 받으면 처음 기록과 그 ID를 돌려주고,
// 저장된 주장 자원을 다시 읽게 해 준다.
type dedupingCandidateStore struct {
	candidates []db.DiagnosticCandidate
	byKey      map[string]int64
}

func (s *dedupingCandidateStore) RecordDiagnosticCandidate(_ context.Context, c db.DiagnosticCandidate) (int64, error) {
	key := candidateLanguageKey(c)
	if id, ok := s.byKey[key]; ok {
		return id, nil
	}
	if s.byKey == nil {
		s.byKey = map[string]int64{}
	}
	s.candidates = append(s.candidates, c)
	s.byKey[key] = int64(len(s.candidates))
	return int64(len(s.candidates)), nil
}

func (s *dedupingCandidateStore) DiagnosticCandidateClaim(_ context.Context, _, id int64) (string, string, string, error) {
	if id < 1 || id > int64(len(s.candidates)) {
		return "", "", "", db.ErrDiagnosticCandidate
	}
	c := s.candidates[id-1]
	return c.ClaimedMethod, c.ClaimedPath, c.ClaimedAttemptRef, nil
}

// Worker 경계를 넘는 중복 제출(#1155 이동찬 리뷰): 앞선 도구 인스턴스가 저장한 후보를 새 도구 인스턴스가 주장만 바꿔 내면
// 저장소는 처음 기록과 그 ID를 돌려준다. 새 인스턴스의 기억은 비어 있지만, 저장 뒤 실제 보관된 기록을 다시 읽어 견주므로 응답이
// "바뀌지 않았다"고 알린다. 처음 기록은 그대로다.
func TestCandidateClaimDuplicateAcrossToolInstances(t *testing.T) {
	f := newClaimFixture(t)
	store := &dedupingCandidateStore{}
	submit := func(vulnClass, callRef, extra string) string {
		t.Helper()
		// 제출마다 새 도구 인스턴스(다른 Worker)다. 저장소만 같다.
		tool := newE2DiagnosticCandidateTool(store, f.binding, f.state)
		result, err := tool.Call(f.ctx, json.RawMessage(`{"call_ref":"`+callRef+`","vulnclass":"`+vulnClass+`","name":"합성 후보","summary":"관찰"`+extra+`}`), nil)
		if err != nil || result.IsError {
			t.Fatalf("제출 실패: %v %s", err, result.Flatten())
		}
		return result.Flatten()
	}
	const unchanged = "stored record was not changed"
	// 그 밖 유형: 주장 없이 저장 → 다른 인스턴스가 채워 냄.
	if text := submit("sql_injection", "multi-call", ``); strings.Contains(text, unchanged) {
		t.Fatalf("처음 저장에 안내가 붙음: %s", text)
	}
	if text := submit("sql_injection", "multi-call", `,"claimed_method":"GET","claimed_path":"/users/v1/x"`); !strings.Contains(text, unchanged) || !strings.Contains(text, ": 1.") {
		t.Fatalf("다른 인스턴스가 주장을 채워 낸 중복 제출에 안내가 없거나 기존 ID가 아님: %s", text)
	}
	// 객체 수준(요청 1건 호출): 주장을 채워 저장 → 다른 인스턴스가 다른 값·빈 값으로 냄.
	if text := submit("IDOR/BOLA", "single-call", claimFilled); strings.Contains(text, unchanged) {
		t.Fatalf("처음 저장에 안내가 붙음: %s", text)
	}
	if text := submit("IDOR/BOLA", "single-call", `,"claimed_method":"GET","claimed_path":"/books/v1/other-book"`); !strings.Contains(text, unchanged) {
		t.Fatalf("다른 값으로 낸 중복 제출에 안내가 없음: %s", text)
	}
	if text := submit("IDOR/BOLA", "single-call", ``); !strings.Contains(text, unchanged) {
		t.Fatalf("주장을 뺀 중복 제출에 안내가 없음: %s", text)
	}
	// 그대로 또 낸 중복 제출은 보관된 기록과 같으므로 안내를 붙이지 않는다.
	if text := submit("IDOR/BOLA", "single-call", claimFilled); strings.Contains(text, unchanged) {
		t.Fatalf("같은 주장으로 낸 중복 제출에 안내가 붙음: %s", text)
	}
	// 처음 기록은 그대로다: 레코드 둘, 주장은 처음 저장한 값.
	if len(store.candidates) != 2 || store.candidates[0].ClaimedPath != "" || store.candidates[1].ClaimedPath != "/books/v1/quartz-atlas" {
		t.Fatalf("처음 기록이 바뀜: %d건 %q %q", len(store.candidates), store.candidates[0].ClaimedPath, store.candidates[1].ClaimedPath)
	}
	want := "other_missing,other_late,object_filled,object_late,object_late,object_filled"
	if got := strings.Join(f.claimReasons(), ","); got != want {
		t.Fatalf("진단 로그 사유:\n got %s\nwant %s", got, want)
	}
}

// failingClaimStore는 저장은 되지만 보관된 주장을 다시 읽지 못하는 저장소다.
type failingClaimStore struct{ dedupingCandidateStore }

func (s *failingClaimStore) DiagnosticCandidateClaim(context.Context, int64, int64) (string, string, string, error) {
	return "", "", "", errors.New("synthetic read failure")
}

// 한 도구 인스턴스에서 '다른 주장 → 보관된 주장' 순서로 내는 경우(#1155 이동찬 리뷰): 보관된 주장을 다시 읽었으면 그 실제 값과의
// 비교가 최종 판단이다. 다른 주장으로 냈을 때는 바뀌지 않았다고 알리고, 이어서 보관된 값으로 내면 알리지 않는다. 앞선 제출의
// 입력값을 기억해 견주지 않는다. 처음 기록은 그대로다.
func TestCandidateClaimDuplicateFollowsStoredValue(t *testing.T) {
	const unchanged = "stored record was not changed"
	other := `,"claimed_method":"GET","claimed_path":"/books/v1/other-book"`
	for name, tc := range map[string]struct {
		vulnClass, callRef string
	}{
		"객체 수준":  {"IDOR/BOLA", "single-call"},
		"그 밖 유형": {"sql_injection", "multi-call"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newClaimFixture(t)
			store := &dedupingCandidateStore{}
			input := func(extra string) json.RawMessage {
				return json.RawMessage(`{"call_ref":"` + tc.callRef + `","vulnclass":"` + tc.vulnClass + `","name":"합성 후보","summary":"관찰"` + extra + `}`)
			}
			// 다른 Worker의 도구가 주장을 채워 처음 저장한다.
			if result, err := newE2DiagnosticCandidateTool(store, f.binding, f.state).Call(f.ctx, input(claimFilled), nil); err != nil || result.IsError {
				t.Fatalf("처음 저장: %v %s", err, result.Flatten())
			}
			// 새 도구 인스턴스 하나가 이어서 낸다.
			tool := newE2DiagnosticCandidateTool(store, f.binding, f.state)
			for i, step := range []struct {
				extra string
				late  bool
			}{{other, true}, {claimFilled, false}, {other, true}, {``, true}, {claimFilled, false}} {
				result, err := tool.Call(f.ctx, input(step.extra), nil)
				if err != nil || result.IsError || strings.Contains(result.Flatten(), unchanged) != step.late {
					t.Fatalf("%d번째 제출: err=%v isError=%v 바뀌지 않음 안내 기대=%v text=%s", i+1, err, result.IsError, step.late, result.Flatten())
				}
			}
			if len(store.candidates) != 1 || store.candidates[0].ClaimedPath != "/books/v1/quartz-atlas" {
				t.Fatalf("처음 기록이 바뀜: %+v", store.candidates)
			}
			// 진단 로그도 보관 값에 맞는다: 처음 저장(채움), 그 뒤 다른 주장으로 낸 세 번만 late. 보관된 값 그대로 다시 낸 두 번은
			// 이미 본 후보의 중복이라 세지 않는다.
			kind := map[string]string{"IDOR/BOLA": "object", "sql_injection": "other"}[tc.vulnClass]
			want := kind + "_filled," + kind + "_late," + kind + "_late," + kind + "_late"
			if got := strings.Join(f.claimReasons(), ","); got != want {
				t.Fatalf("진단 로그 사유:\n got %s\nwant %s", got, want)
			}
		})
	}
}

// 보관된 주장을 다시 읽지 못하면 최초 입력이 실제 보관 값이라고 추정하지 않는다.
func TestCandidateClaimReadFailureDoesNotAssumeStoredValue(t *testing.T) {
	f := newClaimFixture(t)
	store := &failingClaimStore{}
	input := func(extra string) json.RawMessage {
		return json.RawMessage(`{"call_ref":"multi-call","vulnclass":"sql_injection","name":"합성 후보","summary":"관찰"` + extra + `}`)
	}
	tool := newE2DiagnosticCandidateTool(store, f.binding, f.state)
	for i, extra := range []string{
		claimFilled,
		`,"claimed_method":"GET","claimed_path":"/books/v1/other-book"`,
		claimFilled,
	} {
		result, err := tool.Call(f.ctx, input(extra), nil)
		if err != nil || result.IsError || !strings.Contains(result.Flatten(), "could not be verified") ||
			strings.Contains(result.Flatten(), "stored record was not changed") {
			t.Fatalf("%d번째 제출: err=%v isError=%v text=%s", i+1, err, result.IsError, result.Flatten())
		}
	}
	// 이전 Worker가 저장한 후보를 새 도구가 다시 내는 경우에도 재조회 실패를 숨기지 않는다.
	tool = newE2DiagnosticCandidateTool(store, f.binding, f.state)
	result, err := tool.Call(f.ctx, input(`,"claimed_method":"GET","claimed_path":"/books/v1/other-book"`), nil)
	if err != nil || result.IsError || !strings.Contains(result.Flatten(), "could not be verified") {
		t.Fatalf("새 도구의 중복 제출: err=%v isError=%v text=%s", err, result.IsError, result.Flatten())
	}
	if len(store.candidates) != 1 || store.candidates[0].ClaimedPath != "/books/v1/quartz-atlas" {
		t.Fatalf("최초 보관 기록이 바뀜: %+v", store.candidates)
	}
}

// 붙잡아 둔 후보를 모델이 다시 내지 않으면 Worker 끝에서 주장 없이 저장한다. 실행 문맥이 이미 끝났어도 저장하고 두 번 저장하지
// 않는다.
func TestCandidateClaimHeldSavedAtWorkerEnd(t *testing.T) {
	f := newClaimFixture(t)
	if isErr, _ := f.submit("IDOR/BOLA", ``); !isErr || len(f.store.candidates) != 0 {
		t.Fatal("칸 없는 객체 수준 후보를 붙잡지 않음")
	}
	ended, cancel := context.WithCancel(f.ctx)
	cancel()
	f.state.flushHeldCandidates(ended)
	if c := f.saved(1); c.ClaimedMethod != "" || c.ClaimedPath != "" || c.CallRef != "multi-call" {
		t.Fatalf("끝에 저장한 후보: %+v", c)
	}
	f.state.flushHeldCandidates(f.ctx)
	if len(f.store.candidates) != 1 {
		t.Fatal("붙잡은 후보를 두 번 저장함")
	}
	if got := strings.Join(f.claimReasons(), ","); got != "object_held_missing,object_unanswered" {
		t.Fatalf("진단 로그 사유: %s", got)
	}
}

// 언어 섞임 다시 쓰기와 함께 걸릴 때: 붙잡아 둔 것은 늘 가장 나중 제출 하나이고, 끝에 한 번만 저장한다.
func TestCandidateClaimHoldWithLanguageRewrite(t *testing.T) {
	mixed := "권한 검사가 " + hanStrict + "하지 않습니다."
	call := func(f *claimFixture, summary, extra string) (bool, string) {
		t.Helper()
		result, err := f.tool.Call(f.ctx, json.RawMessage(claimInput("IDOR/BOLA", summary, extra)), nil)
		if err != nil {
			t.Fatal(err)
		}
		return result.IsError, result.Flatten()
	}
	t.Run("언어 고친 뒤 칸을 채움", func(t *testing.T) {
		f := newClaimFixture(t)
		if isErr, text := call(f, mixed, ``); !isErr || !strings.Contains(text, "diagnostic_candidate_language_mixed") {
			t.Fatalf("언어 섞임을 먼저 붙잡지 않음: %s", text)
		}
		if isErr, text := call(f, "권한 검사가 엄격하지 않습니다.", ``); !isErr || !strings.Contains(text, "diagnostic_candidate_claim_needed") {
			t.Fatalf("언어를 고친 판에서 칸을 묻지 않음: %s", text)
		}
		if isErr, text := call(f, "권한 검사가 엄격하지 않습니다.", claimFilled); isErr {
			t.Fatalf("칸을 채운 판: %s", text)
		}
		f.state.flushHeldCandidates(f.ctx)
		if c := f.saved(1); c.ClaimedPath != "/books/v1/quartz-atlas" || c.LanguageMixed || c.LanguageRewrites != 1 {
			t.Fatalf("저장된 후보: claim=%q mixed=%v rewrites=%d", c.ClaimedPath, c.LanguageMixed, c.LanguageRewrites)
		}
	})
	t.Run("칸을 채운 판이 언어 섞임으로 붙잡힌 채 끝남", func(t *testing.T) {
		f := newClaimFixture(t)
		if isErr, _ := call(f, "권한 검사가 엄격하지 않습니다.", ``); !isErr {
			t.Fatal("칸 없는 후보를 붙잡지 않음")
		}
		if isErr, text := call(f, mixed, claimFilled); !isErr || !strings.Contains(text, "diagnostic_candidate_language_mixed") {
			t.Fatalf("칸을 채운 판의 언어 섞임: %s", text)
		}
		f.state.flushHeldCandidates(f.ctx)
		if c := f.saved(1); c.ClaimedPath != "/books/v1/quartz-atlas" || !c.LanguageMixed {
			t.Fatalf("끝에 저장한 후보는 가장 나중 제출이어야 함: claim=%q mixed=%v", c.ClaimedPath, c.LanguageMixed)
		}
		if got := strings.Join(f.claimReasons(), ","); got != "object_held_missing,object_filled" {
			t.Fatalf("진단 로그 사유: %s", got)
		}
	})
	t.Run("요청 1건 호출의 후보가 언어 섞임으로 붙잡힌 채 끝남", func(t *testing.T) {
		f := newClaimFixture(t)
		input := `{"call_ref":"single-call","vulnclass":"IDOR/BOLA","name":"합성 후보","summary":"` + mixed + `"}`
		result, err := f.tool.Call(f.ctx, json.RawMessage(input), nil)
		if err != nil || !result.IsError || !strings.Contains(result.Flatten(), "diagnostic_candidate_language_mixed") {
			t.Fatalf("언어 섞임을 붙잡지 않음: %v %s", err, result.Flatten())
		}
		f.state.flushHeldCandidates(f.ctx)
		if c := f.saved(1); c.CallRef != "single-call" || c.ClaimedMethod != "" || !c.LanguageMixed {
			t.Fatalf("끝에 저장한 후보: %+v", c)
		}
		// 요청 1건 호출은 주장이 쓰이지 않으므로 '다시 내지 않음'이 아니라 '필요 없음'으로 센다.
		if got := strings.Join(f.claimReasons(), ","); got != "object_not_needed" {
			t.Fatalf("진단 로그 사유: %s", got)
		}
	})
}

// claimUnrelatedCall은 모델이 없는 호출 참조로 후보 도구를 부르는 왕복이다(거절되고 아무것도 저장·붙잡지 않는다).
func claimUnrelatedCall(yield func(llm.StreamEvent, error) bool) {
	for _, event := range []llm.StreamEvent{
		{Type: llm.SEToolUseStart, ToolID: "unrelated-call", ToolName: "submit_diagnostic_candidate"},
		{Type: llm.SEToolInputJSON, Text: `{"call_ref":"invented","vulnclass":"note","name":"합성","summary":"관찰"}`},
		{Type: llm.SEMessageDelta, StopReason: "tool_use"},
	} {
		if !yield(event, nil) {
			return
		}
	}
}

// Worker가 어떻게 끝나든(정상 종료, 왕복 상한, 시간 상한, 취소, 모델 오류) 붙잡아 둔 후보는 세션 끝(runE2HTTPSession)에서 주장
// 없이 저장된다. 후보는 잃지 않는다(사용자 결정 2026-12-07). 경우마다 세션이 실제로 그 사유로 끝났는지도 본다. 예산 상한은
// E②가 도구 호출을 거절하는 식으로 오고 세션은 이 다섯 가운데 하나로 끝난다(저장은 세션이 돌아온 뒤 한 자리에서 한다).
func TestE2HTTPSessionSavesClaimHeldCandidateOnEveryEnd(t *testing.T) {
	for _, tc := range []struct {
		name        string
		end         string // 세션이 끝난 사유(harness.TerminalReason)
		maxTurns    int
		maxDuration time.Duration
		// second는 후보를 붙잡힌 다음 왕복에서 모델이 하는 일이다. cancel은 세션 문맥을 끊는다.
		second func(ctx context.Context, cancel context.CancelFunc, yield func(llm.StreamEvent, error) bool)
	}{
		{"정상 종료", "completed", 3, 3 * time.Second, func(_ context.Context, _ context.CancelFunc, yield func(llm.StreamEvent, error) bool) {
			if yield(llm.StreamEvent{Type: llm.SETextDelta, Text: "done"}, nil) {
				yield(llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: "end_turn"}, nil)
			}
		}},
		// 상한은 왕복 경계에서 본다. 모델이 저장되지 않는 도구 호출(없는 호출 참조)만 되풀이하다 상한에 닿는다.
		{"왕복 상한", "max_turns", 2, 3 * time.Second, func(_ context.Context, _ context.CancelFunc, yield func(llm.StreamEvent, error) bool) {
			claimUnrelatedCall(yield)
		}},
		{"시간 상한", "timeout", 50, 300 * time.Millisecond, func(_ context.Context, _ context.CancelFunc, yield func(llm.StreamEvent, error) bool) {
			time.Sleep(400 * time.Millisecond)
			claimUnrelatedCall(yield)
		}},
		{"취소", "aborted_streaming", 5, 5 * time.Second, func(ctx context.Context, cancel context.CancelFunc, yield func(llm.StreamEvent, error) bool) {
			cancel()
			<-ctx.Done()
			yield(llm.StreamEvent{}, ctx.Err())
		}},
		{"모델 오류", "model_error", 5, 3 * time.Second, func(_ context.Context, _ context.CancelFunc, yield func(llm.StreamEvent, error) bool) {
			yield(llm.StreamEvent{}, errors.New("synthetic provider failure"))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newClaimFixture(t)
			ctx, cancel := context.WithCancel(f.ctx)
			defer cancel()
			turn := 0
			provider := captureUsageProvider{stream: func(streamCtx context.Context, yield func(llm.StreamEvent, error) bool) {
				turn++
				if turn > 1 {
					if tc.second != nil {
						tc.second(streamCtx, cancel, yield)
					}
					return
				}
				for _, event := range []llm.StreamEvent{
					{Type: llm.SEToolUseStart, ToolID: "candidate-call", ToolName: f.tool.Name()},
					{Type: llm.SEToolInputJSON, Text: claimInput("IDOR/BOLA", "관찰", ``)},
					{Type: llm.SEMessageDelta, StopReason: "tool_use"},
				} {
					if !yield(event, nil) {
						return
					}
				}
			}}
			opts := agentcore.Options{
				Provider: provider, Tools: []actool.CoreTool{&diagnosticTool{CoreTool: f.tool}},
				PermissionMode: permission.ModeBypass, DisableBackgroundTasks: true, MaxTurns: tc.maxTurns, MaxDuration: tc.maxDuration,
			}
			w := &Worker{}
			reason, _, _ := w.runE2HTTPSession(ctx, "worker-claim", &db.Node{ID: f.binding.IntentID}, nil, opts, "synthetic", f.execution, f.state, nil)
			if string(reason) != tc.end {
				t.Fatalf("세션이 %q로 끝남, 이 경우는 %q여야 함(시험 전제)", reason, tc.end)
			}
			if turn < 1 {
				t.Fatal("모델이 후보를 내지 않음")
			}
			if c := f.saved(1); c.ClaimedMethod != "" || c.ClaimedPath != "" || c.CallRef != "multi-call" {
				t.Fatalf("세션 끝에 저장한 후보: %+v", c)
			}
			f.state.flushHeldCandidates(f.ctx)
			if len(f.store.candidates) != 1 {
				t.Fatal("붙잡은 후보를 두 번 저장함")
			}
			if got := strings.Join(f.claimReasons(), ","); got != "object_held_missing,object_unanswered" {
				t.Fatalf("진단 로그 사유: %s", got)
			}
		})
	}
}

func TestValidCandidateClaim(t *testing.T) {
	for _, tc := range []struct {
		method, path string
		want         bool
	}{
		{"GET", "/books/v1/quartz-atlas", true}, {"DELETE", "/a", true}, {"GET", "/books/v1/Quartz%20Atlas", true}, {"GET", "/", true},
		{"", "/a", false}, {"GET", "", false}, {"get", "/a", false}, {"GET ", "/a", false}, {"G3T", "/a", false},
		{"GET", "a", false}, {"GET", "/a b", false}, {"GET", "/a?b=1", false}, {"GET", "/a#b", false}, {"GET", "/a\n", false},
		{"GET", "/a\x00", false}, {"GET", "/" + strings.Repeat("a", db.MaxCandidateClaimPathBytes), false},
	} {
		if got := db.ValidCandidateClaim(tc.method, tc.path); got != tc.want {
			t.Fatalf("ValidCandidateClaim(%q, %q) = %v, 기대 %v", tc.method, tc.path, got, tc.want)
		}
	}
}

// 실제 저장소(PostgreSQL)로 같은 경계를 본다: 앞선 도구 인스턴스가 주장 없이 저장한 후보를 새 인스턴스가 주장을 채워 내면 저장소는
// 처음 기록과 그 ID를 돌려주고, 응답은 바뀌지 않았다고 알린다. 보관된 기록은 하나이고 주장은 비어 있다.
func TestCandidateClaimDuplicateAcrossToolInstancesPostgres(t *testing.T) {
	dsn := os.Getenv("ARTEX_PG_DSN")
	if dsn == "" {
		t.Skip("synthetic PostgreSQL not configured")
	}
	pg, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	task, err := pg.CreateTask("synthetic candidate claim", "synthetic only", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Exec("DELETE FROM tasks WHERE id=$1", task.ID)
	defer pg.Exec("DELETE FROM explorations WHERE id=$1", task.ExplorationID)
	store := pg.Exploration(task.ExplorationID)
	intent, err := store.AddIntent(map[string]any{"summary": "synthetic observation"}, 5, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	execution, _, binding := e2WorkerFixture(t, task.ID, intent)
	state := &e2HTTPToolState{}
	state.observeDiagnostic(execution, intent, "curl", e2runner.Result{ToolOutput: "response", Trusted: e2runner.TrustedResult{
		Execution: execution.SnapshotForIntent(intent), Classification: "completed",
		Call: e2proxy.CallResult{IntentID: intent, CallRef: "pg-claim-call", Final: true, AuditComplete: true}}})
	submit := func(extra string) (bool, string) {
		t.Helper()
		// 제출마다 새 도구 인스턴스(다른 Worker)다. 저장소만 같다.
		result, err := newE2DiagnosticCandidateTool(store, binding, state).Call(t.Context(),
			json.RawMessage(`{"call_ref":"pg-claim-call","vulnclass":"sql_injection","name":"합성 후보","summary":"관찰"`+extra+`}`), nil)
		if err != nil {
			t.Fatal(err)
		}
		return result.IsError, result.Flatten()
	}
	const unchanged = "stored record was not changed"
	isErr, first := submit(``)
	if isErr || strings.Contains(first, unchanged) {
		t.Fatalf("처음 저장: isErr=%v %s", isErr, first)
	}
	isErr, second := submit(`,"claimed_method":"GET","claimed_path":"/users/v1/x"`)
	if isErr || !strings.Contains(second, unchanged) || strings.TrimSuffix(second, candidateClaimLateNote) != first {
		t.Fatalf("주장을 채워 낸 중복 제출: isErr=%v\n first %s\nsecond %s", isErr, first, second)
	}
	if isErr, third := submit(``); isErr || third != first {
		t.Fatalf("그대로 또 낸 중복 제출: isErr=%v %s", isErr, third)
	}
	candidates, err := store.ListDiagnosticCandidates(task.ID, binding.RunRef, 10)
	if err != nil || len(candidates) != 1 || candidates[0].ClaimedMethod != "" || candidates[0].ClaimedPath != "" {
		t.Fatalf("처음 기록이 바뀌었거나 기록이 늘어남: %v %+v", err, candidates)
	}
	if method, path, attemptRef, err := store.DiagnosticCandidateClaim(t.Context(), task.ID, candidates[0].ID); err != nil || method != "" || path != "" || attemptRef != "" {
		t.Fatalf("보관된 주장 읽기: %q %q %q %v", method, path, attemptRef, err)
	}
	if _, _, _, err := store.DiagnosticCandidateClaim(t.Context(), task.ID, candidates[0].ID+1000); err == nil {
		t.Fatal("없는 후보의 주장을 읽음")
	}
}
