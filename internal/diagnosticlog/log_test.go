package diagnosticlog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"syscall"
	"testing"
)

type memoryWriter struct {
	bytes.Buffer
	writeErr, errorSync, errorClose, errorTruncate error
	short                                          bool
}

func (m *memoryWriter) Write(p []byte) (int, error) {
	if m.writeErr != nil {
		return 0, m.writeErr
	}
	if m.short {
		return m.Buffer.Write(p[:len(p)/2])
	}
	return m.Buffer.Write(p)
}
func (m *memoryWriter) Sync() error  { return m.errorSync }
func (m *memoryWriter) Close() error { return m.errorClose }
func (m *memoryWriter) Truncate(n int64) error {
	if m.errorTruncate != nil {
		return m.errorTruncate
	}
	m.Buffer.Truncate(int(n))
	return nil
}
func testEvent() Event {
	return Event{Component: "cli", Event: "stage_finished", Stage: "configuration", Status: "succeeded"}
}
func TestAccountAuthEventRejectsUnboundedLabels(t *testing.T) {
	e := Event{Component: "server", Event: "account_auth_checked", Stage: "execution", Status: "failed",
		ReasonCode: "auth_session_unavailable", AccountLabel: "tester_a"}
	if !valid(e) {
		t.Fatal("fixed account auth event rejected")
	}
	for _, label := range []string{"tester@example", "tester\nvalue", "Tester", strings.Repeat("a", 33)} {
		e.AccountLabel = label
		if valid(e) {
			t.Fatal("unbounded account label accepted")
		}
	}
}

// 빌린 로그인 방법의 출처 라벨(민준 #1270 조건 3)은 계정 인증 이벤트에만, 그 계정과 다른 고정 라벨로만 싣는다.
func TestAccountAuthEventLoginMethodFrom(t *testing.T) {
	e := Event{Component: "server", Event: "account_auth_checked", Stage: "e3_confirmation", Status: "succeeded",
		AccountLabel: "admin-v", LoginMethodFrom: "tester-a"}
	if !valid(e) {
		t.Fatal("borrowed login event rejected")
	}
	for _, from := range []string{"admin-v", "Tester", "tester\nvalue", strings.Repeat("a", 33)} {
		e.LoginMethodFrom = from
		if valid(e) {
			t.Fatalf("login method source %q accepted", from)
		}
	}
	other := testEvent()
	other.LoginMethodFrom = "tester-a"
	if valid(other) {
		t.Fatal("login method source accepted outside account_auth_checked")
	}
}

func TestConcurrentJSONLAndCorrelation(t *testing.T) {
	w := &memoryWriter{}
	l := &Logger{writer: w, task: 42, run: "raw-private-run"}
	ctx := With(context.Background(), l)
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 80; j++ {
				e := testEvent()
				e.IntentID = 7
				e.CallRef = "raw-private-call"
				e.AttemptRef = "raw-private-attempt"
				if err := Emit(ctx, e); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	lines := bytes.Split(bytes.TrimSpace(w.Bytes()), []byte("\n"))
	if len(lines) != 960 {
		t.Fatal(len(lines))
	}
	for i, line := range lines {
		var e Event
		if json.Unmarshal(line, &e) != nil || e.Version != 1 || e.Sequence != uint64(i+1) || e.TaskID != 42 || e.IntentID != 7 || len(e.RunRef) != 64 || len(e.CallRef) != 64 || len(e.AttemptRef) != 64 || e.Timestamp.IsZero() {
			t.Fatalf("invalid row %d", i)
		}
	}
	if bytes.Contains(w.Bytes(), []byte("raw-private")) {
		t.Fatal("raw reference leak")
	}
}
func TestFiniteFieldsRejectRawSecrets(t *testing.T) {
	for _, field := range []string{"component", "event", "stage", "status", "reason", "tool", "role", "model", "provider", "level"} {
		t.Run(field, func(t *testing.T) {
			w := &memoryWriter{}
			l := &Logger{writer: w}
			e := testEvent()
			secret := "Authorization: Bearer secret-value"
			switch field {
			case "component":
				e.Component = secret
			case "event":
				e.Event = secret
			case "stage":
				e.Stage = secret
			case "status":
				e.Status = secret
			case "reason":
				e.ReasonCode = secret
			case "tool":
				e.Tool = secret
			case "role":
				e.Role = secret
			case "model":
				e.Model = secret
			case "provider":
				e.Provider = secret
			case "level":
				e.Level = secret
			}
			if !errors.Is(l.Record(e), ErrEvent) || w.Len() != 0 {
				t.Fatal("invalid event accepted")
			}
			if !errors.Is(l.Record(testEvent()), ErrEvent) {
				t.Fatal("failure not sticky")
			}
		})
	}
}
func TestWriteFailureAndLimits(t *testing.T) {
	for _, kind := range []string{"disk_full", "short_write", "sync", "events", "bytes", "close"} {
		t.Run(kind, func(t *testing.T) {
			w := &memoryWriter{}
			l := &Logger{writer: w}
			if err := l.Record(testEvent()); err != nil {
				t.Fatal(err)
			}
			prefix := w.Len()
			want := ErrWrite
			switch kind {
			case "disk_full":
				w.writeErr = syscall.ENOSPC
			case "short_write":
				w.short = true
			case "sync":
				w.errorSync = io.ErrClosedPipe
			case "events":
				l.count = MaxEvents
				want = ErrLimit
			case "bytes":
				l.size = MaxBytes
				want = ErrLimit
			case "close":
				w.errorClose = io.ErrClosedPipe
				if !errors.Is(l.Close(), ErrWrite) {
					t.Fatal("close ignored")
				}
				return
			}
			if !errors.Is(l.Record(testEvent()), want) {
				t.Fatal("missing failure")
			}
			if !errors.Is(l.Err(), want) {
				t.Fatal("sticky missing")
			}
			if kind == "short_write" && w.Len() != prefix {
				t.Fatal("partial row retained")
			}
			if !errors.Is(l.Record(testEvent()), want) {
				t.Fatal("recovered incorrectly")
			}
		})
	}
}
func TestBindingAndContext(t *testing.T) {
	w := &memoryWriter{}
	l := &Logger{writer: w}
	if l.BindTask(42) != nil || l.BindRun("run") != nil || l.BindTask(43) == nil || l.BindRun("other") == nil {
		t.Fatal("binding")
	}
	e := testEvent()
	e.TaskID = 43
	if !errors.Is(l.Record(e), ErrEvent) {
		t.Fatal("task mismatch")
	}
	if Emit(context.Background(), e) != nil {
		t.Fatal("optional observer")
	}
	if RoleFrom(WithRole(context.Background(), "secret")) != "unknown" {
		t.Fatal("role")
	}
	if strings.Contains(l.String(), "run") {
		t.Fatal("string leak")
	}
}

func TestIncompleteDistinctFromFailure(t *testing.T) {
	for _, field := range []string{"status", "flag"} {
		t.Run(field, func(t *testing.T) {
			l := &Logger{writer: &memoryWriter{}}
			e := testEvent()
			if field == "status" {
				e.Status = "incomplete"
			} else {
				v := false
				e.ObservationComplete = &v
			}
			if l.Record(e) != nil || !l.Incomplete() || l.Err() != nil {
				t.Fatal("observation incorrectly classified")
			}
			if l.Record(testEvent()) != nil || !l.Incomplete() {
				t.Fatal("incomplete lost")
			}
		})
	}
}

func TestFailureNotification(t *testing.T) {
	for _, kind := range []string{"write", "limit", "late_subscriber", "binding", "close"} {
		t.Run(kind, func(t *testing.T) {
			w := &memoryWriter{}
			l := &Logger{writer: w}
			var notification <-chan struct{}
			if kind != "late_subscriber" {
				notification = l.Failed()
				if l.Failed() != notification {
					t.Fatal("channel replaced")
				}
				select {
				case <-notification:
					t.Fatal("success notified")
				default:
				}
			}
			if l.Record(testEvent()) != nil {
				t.Fatal("success failed")
			}
			switch kind {
			case "write", "late_subscriber":
				w.writeErr = syscall.ENOSPC
				_ = l.Record(testEvent())
			case "limit":
				l.count = MaxEvents
				_ = l.Record(testEvent())
			case "binding":
				_ = l.BindTask(-1)
			case "close":
				w.errorClose = io.ErrClosedPipe
				_ = l.Close()
			}
			if notification == nil {
				notification = l.Failed()
			}
			select {
			case <-notification:
			default:
				t.Fatal("failure not notified")
			}
			original := l.Err()
			if original == nil {
				t.Fatal("missing error")
			}
			for i := 0; i < 3; i++ {
				_ = l.Record(testEvent())
				_ = l.Close()
				if l.Failed() != notification || l.Err() != original {
					t.Fatal("failure changed")
				}
			}
		})
	}
}

// 누락 건수는 기록 장애로 남지 못한 기록만 센다: 장애를 낸 기록과 그 뒤 거부된 기록. 바인딩·닫기 실패는 기록이 아니다.
func TestDroppedCountsOnlyLostRecords(t *testing.T) {
	w := &memoryWriter{}
	l := &Logger{writer: w}
	if err := l.Record(testEvent()); err != nil || l.Dropped() != 0 {
		t.Fatalf("healthy record dropped=%d err=%v", l.Dropped(), err)
	}
	w.writeErr = errors.New("synthetic write failure")
	for i := 0; i < 3; i++ {
		_ = l.Record(testEvent())
	}
	if l.Err() == nil || l.Dropped() != 3 {
		t.Fatalf("dropped=%d err=%v", l.Dropped(), l.Err())
	}
	bind := &Logger{writer: &memoryWriter{}}
	_ = bind.BindTask(-1)
	if bind.Err() == nil || bind.Dropped() != 0 {
		t.Fatalf("binding failure counted as a lost record: %d", bind.Dropped())
	}
	invalid := &Logger{writer: &memoryWriter{}}
	bad := testEvent()
	bad.Component = "unknown-component"
	_ = invalid.Record(bad)
	_ = invalid.Record(testEvent())
	if invalid.Dropped() != 2 {
		t.Fatalf("invalid record then rejected record: dropped=%d", invalid.Dropped())
	}
}

// E③ 확정 단계는 감독자 단계 어휘에 있다. 어휘에 없으면 로거가 기록 전체를 장애로 바꾼다.
func TestE3ConfirmationStageIsInVocabulary(t *testing.T) {
	for _, status := range []string{"started", "succeeded", "failed"} {
		if !valid(Event{Component: "supervisor", Event: "stage_finished", Stage: "e3_confirmation", Status: status}) {
			t.Fatal("e3_confirmation stage rejected:", status)
		}
	}
	if valid(Event{Component: "supervisor", Event: "stage_finished", Stage: "e3-confirmation"}) {
		t.Fatal("raw supervisor stage accepted")
	}
}

// 요청 한도 응답의 제공자 이름·원문 오류는 정한 형식(다듬은 값)만 받는다. Retry-After는 0 이상이다.
func TestProviderDetailFieldsBounded(t *testing.T) {
	e := testEvent()
	e.RetryAfterMS, e.ProviderName, e.ProviderError = 7000, "PrimeIntellect", "rate limited, retry later"
	if !valid(e) {
		t.Fatal("다듬은 제공자 상세를 거부")
	}
	for name, change := range map[string]func(*Event){
		"negative wait":  func(e *Event) { e.RetryAfterMS = -1 },
		"name newline":   func(e *Event) { e.ProviderName = "Prime\nIntellect" },
		"name too long":  func(e *Event) { e.ProviderName = strings.Repeat("a", 65) },
		"name symbols":   func(e *Event) { e.ProviderName = "Prime<Intellect>" },
		"error control":  func(e *Event) { e.ProviderError = "line\nbreak" },
		"error too long": func(e *Event) { e.ProviderError = strings.Repeat("가", 200) },
		"error invalid":  func(e *Event) { e.ProviderError = "bad \xff byte" },
		"error padded":   func(e *Event) { e.ProviderError = " padded " },
	} {
		bad := e
		change(&bad)
		if valid(bad) {
			t.Fatalf("%s: 다듬지 않은 값을 받음", name)
		}
	}
	if got := ProviderErrorText(strings.Repeat("가", 200)); len(got) > maxProviderErrorBytes || !strings.HasPrefix(strings.Repeat("가", 200), got) {
		t.Fatalf("글자 단위로 자르지 않음: %d", len(got))
	}
	if ProviderNameText("  Prime<Intellect>/fp8 ") != "PrimeIntellect/fp8" || ProviderErrorText("a\tb\x00c") != "a b c" {
		t.Fatal("다듬기 규칙")
	}
}

// 목표 닫기 사건과 회차 요약의 목표 칸은 고정 어휘·맞는 합만 받는다.
func TestGoalFieldsBounded(t *testing.T) {
	closed := Event{Component: "server", Event: "goal_closed", Stage: "planning", Status: "blocked", ReasonCode: "test_accounts_unavailable", GoalClass: "idor", Count: 1}
	if !valid(closed) {
		t.Fatal("goal_closed event rejected")
	}
	// 진단 Planner 멈춤으로 닫은 목표(server planner_stall.go, 작업 63).
	stalled := closed
	stalled.ReasonCode, stalled.Count = "planner_no_direction", 2
	if !valid(stalled) || !validGoalSummary(&GoalSummary{Total: 1, Unresolved: 1, UnresolvedGoals: []UnresolvedGoal{{Class: "idor", Reason: "planner_no_direction"}}}) {
		t.Fatal("planner_no_direction goal_closed event or summary rejected")
	}
	// 그 밖 유형 목표·세션·설정 목표(작업 73 A4)의 시험 범위 반복 거절(agent prove_goal, 작업 54)과 그 사유가 든 회차 요약.
	for _, class := range []string{"other", "session_config"} {
		for _, reason := range []string{"coverage_record_incomplete", "coverage_check_unavailable"} {
			e := Event{Component: "agent", Event: "goal_closed", Stage: "planning", Status: "blocked", ReasonCode: reason, GoalClass: class, Count: 3}
			if !valid(e) {
				t.Fatalf("%s %s goal_closed event rejected", class, reason)
			}
			if !validGoalSummary(&GoalSummary{Total: 1, Unresolved: 1, UnresolvedGoals: []UnresolvedGoal{{Class: class, Reason: reason}}}) {
				t.Fatalf("%s %s goal summary rejected", class, reason)
			}
		}
	}
	for _, class := range []string{"IDOR", "Broken Access Control", "sqli"} {
		e := closed
		e.GoalClass = class
		if valid(e) {
			t.Fatalf("goal class %q accepted", class)
		}
	}
	summary := Event{Component: "supervisor", Event: "run_summary", Stage: "result_storage", Status: "succeeded",
		Goals: &GoalSummary{Total: 3, Met: 1, Unresolved: 2, Open: 0, UnresolvedGoals: []UnresolvedGoal{{Class: "idor", Reason: "test_accounts_unavailable"}, {Class: "access_control", Reason: "unknown"}}}}
	if !valid(summary) {
		t.Fatal("goal summary rejected")
	}
	full := summary
	full.Goals = &GoalSummary{Total: MaxGoalSummaryGoals, Unresolved: MaxGoalSummaryGoals, UnresolvedGoals: manyGoals(MaxGoalSummaryGoals)}
	if !valid(full) {
		t.Fatal("goal summary at the list limit rejected")
	}
	for name, g := range map[string]GoalSummary{
		"sum":            {Total: 4, Met: 1, Unresolved: 2},
		"negative":       {Total: 0, Met: 1, Unresolved: -1},
		"more listed":    {Total: 1, Unresolved: 1, UnresolvedGoals: []UnresolvedGoal{{"idor", "test_accounts_unavailable"}, {"other", "unknown"}}},
		"free reason":    {Total: 1, Unresolved: 1, UnresolvedGoals: []UnresolvedGoal{{"idor", "accounts locked by model"}}},
		"free class":     {Total: 1, Unresolved: 1, UnresolvedGoals: []UnresolvedGoal{{"IDOR", "test_accounts_unavailable"}}},
		"empty reason":   {Total: 1, Unresolved: 1, UnresolvedGoals: []UnresolvedGoal{{"idor", ""}}},
		"too many goals": {Total: MaxGoalSummaryGoals + 1, Unresolved: MaxGoalSummaryGoals + 1, UnresolvedGoals: manyGoals(MaxGoalSummaryGoals + 1)},
	} {
		e := summary
		e.Goals = &g
		if valid(e) {
			t.Fatalf("%s: invalid goal summary accepted", name)
		}
	}
}

func manyGoals(n int) []UnresolvedGoal {
	out := make([]UnresolvedGoal, n)
	for i := range out {
		out[i] = UnresolvedGoal{Class: "idor", Reason: "test_accounts_unavailable"}
	}
	return out
}
