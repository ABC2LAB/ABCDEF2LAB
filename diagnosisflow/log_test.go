package diagnosisflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/e2proxy"
)

// sendObserved는 흐름이 본 요청 결과 하나(kind=request)를 남긴다. 요청을 보낸 줄이라 E② 호출·시도 식별자가 붙는다.
func sendObserved(t *testing.T, c *Controller, attempt, path string) error {
	t.Helper()
	return c.After(t.Context(), e2proxy.RequestView{Method: "GET", URL: "https://owned.test" + path},
		e2proxy.Receipt{AttemptID: attempt, CallRef: "owned-call", Decision: "allowed", ForwardAttempted: true, RequestWritten: true, ResponseReceived: true, ResponseComplete: true, StatusCode: 200})
}

// checkLedger는 저장된 원장이 1부터 빈 칸 없이 기록의 마지막 순번까지 이어지는지 본다.
func checkLedger(t *testing.T, store *memoryStore, job string) []LogEntry {
	t.Helper()
	store.mu.Lock()
	defer store.mu.Unlock()
	log := store.log[job]
	record := store.records[job]
	for i, e := range log {
		if e.Seq != uint64(i+1) || e.Revision == 0 || e.Revision > record.Snapshot.Revision || e.Stage == "" {
			t.Fatalf("원장 줄 %d가 어긋남: %+v", i, e)
		}
	}
	if uint64(len(log)) != record.Snapshot.LogSeq {
		t.Fatalf("원장 %d줄, 기록의 마지막 순번 %d", len(log), record.Snapshot.LogSeq)
	}
	return append([]LogEntry(nil), log...)
}

// S1: 32줄을 넘는 사건도 원장에는 모두 남고, 스냅숏 미리보기만 최근 32줄이다.
func TestLedgerKeepsEveryEventBeyondPreview(t *testing.T) {
	c, store := flowFixture(t, Auto)
	const sent = 90
	for i := range sent {
		if err := sendObserved(t, c, fmt.Sprintf("attempt-%03d", i), "/read/item"); err != nil {
			t.Fatal(err)
		}
	}
	log := checkLedger(t, store, "prep-owned")
	// created 한 줄 + 요청 90줄
	if len(log) != sent+1 || log[0].Kind != "created" {
		t.Fatalf("원장 %d줄(기대 %d)", len(log), sent+1)
	}
	s, _ := c.Snapshot()
	if len(s.Events) != maxPreviewEvents || s.LogSeq != uint64(sent+1) || s.Events[len(s.Events)-1].Seq != s.LogSeq {
		t.Fatalf("미리보기 %d줄, log_seq %d", len(s.Events), s.LogSeq)
	}
	attempts := map[string]bool{}
	for _, e := range log[1:] {
		if e.Kind != "request" || e.AttemptID == "" || attempts[e.AttemptID] {
			t.Fatalf("요청 줄이 빠지거나 겹침: %+v", e)
		}
		attempts[e.AttemptID] = true
	}
}

// S2: 끝점이 많아 공개 투영이 48KiB를 넘으면 스냅숏의 사건은 0줄까지 줄지만 원장은 줄지 않는다. 끝점 수가 아니라 실제
// 직렬화 크기로 잰다.
func TestLedgerSurvivesProjectionCompaction(t *testing.T) {
	c, store := flowFixture(t, Auto)
	c.binding.Limits.MaxEndpoints = MaxWorkflowEndpoints
	c.mu.Lock()
	var paths []string
	for i := 0; i < MaxWorkflowEndpoints; i++ {
		path := fmt.Sprintf("/read/%s/%d", strings.Repeat("p", 100), i)
		if c.addLocked("GET", path, "link", "html_link", path) != nil {
			paths = append(paths, path)
		}
	}
	c.mu.Unlock()
	// 받은 끝점마다 실제 요청 결과가 붙으면(요청·응답 요약·호출 참조) 공개 투영이 상한을 넘는다.
	sent := len(paths)
	for i, path := range paths {
		if err := sendObserved(t, c, fmt.Sprintf("attempt-%03d", i), path); err != nil {
			t.Fatal(err)
		}
	}
	store.mu.Lock()
	stored := store.records["prep-owned"].Snapshot
	store.mu.Unlock()
	raw, _ := json.Marshal(stored)
	if !stored.DetailTruncated || len(raw) > MaxProjectionBytes || len(stored.Events) >= sent {
		t.Fatalf("압축이 일어나지 않은 시험: truncated=%v bytes=%d events=%d", stored.DetailTruncated, len(raw), len(stored.Events))
	}
	t.Logf("저장 스냅숏 %d바이트, 미리보기 사건 %d줄", len(raw), len(stored.Events))
	if log := checkLedger(t, store, "prep-owned"); len(log) != sent+1 {
		t.Fatalf("압축 뒤 원장 %d줄(기대 %d)", len(log), sent+1)
	}
}

// S9: 관찰 저장이 한 번 실패하면 그 사건은 다음 저장에 같이 들어가고(빠지지 않음), 두 번 들어가지 않는다.
func TestLedgerDeferredObservationIsWrittenOnce(t *testing.T) {
	c, store := flowFixture(t, Auto)
	if err := sendObserved(t, c, "attempt-ok-1", "/read/item"); err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	store.fail = true
	store.mu.Unlock()
	if err := sendObserved(t, c, "attempt-deferred", "/read/item"); !errors.Is(err, ErrProjection) {
		t.Fatal("저장 실패가 숨겨짐", err)
	}
	// 저장 실패 동안 원장에는 그 줄이 없다(저장하지 못한 것을 저장했다고 하지 않음).
	store.mu.Lock()
	if n := len(store.log["prep-owned"]); n != 2 {
		store.mu.Unlock()
		t.Fatalf("실패한 저장이 원장에 남음: %d줄", n)
	}
	store.fail = false
	store.mu.Unlock()
	if err := sendObserved(t, c, "attempt-ok-2", "/read/item"); err != nil {
		t.Fatal(err)
	}
	log := checkLedger(t, store, "prep-owned")
	if len(log) != 4 || log[2].AttemptID != "attempt-deferred" || log[3].AttemptID != "attempt-ok-2" || log[2].Revision != log[3].Revision {
		t.Fatalf("미룬 사건이 다음 저장에 같이 들어가지 않음: %+v", log)
	}
	if len(c.pendingLog) != 0 {
		t.Fatal("저장한 줄이 대기열에 남음")
	}
}

// 판 충돌(커밋 결과를 모르는 실패 뒤 다른 판이 이미 있음)은 원장 줄을 넣지 않고 이후 저장을 막는다(C13).
func TestLedgerConflictWritesNothing(t *testing.T) {
	c, store := flowFixture(t, Auto)
	store.mu.Lock()
	r := store.records["prep-owned"]
	r.Snapshot.Revision++
	store.records["prep-owned"] = r
	before := len(store.log["prep-owned"])
	store.mu.Unlock()
	if err := sendObserved(t, c, "attempt-conflict", "/read/item"); !errors.Is(err, ErrProjection) {
		t.Fatal("판 충돌이 숨겨짐", err)
	}
	store.mu.Lock()
	defer store.mu.Unlock()
	if len(store.log["prep-owned"]) != before {
		t.Fatal("충돌한 저장이 원장 줄을 남김")
	}
}

// S7: 시각·종류·메서드·경로가 같아도 다른 사건은 다른 순번이다(시각으로 가리지 않는다).
func TestLedgerSameTimeAndPathStayDistinct(t *testing.T) {
	c, store := flowFixture(t, Auto)
	at := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	c.mu.Lock()
	for _, attempt := range []string{"attempt-a", "attempt-b"} {
		c.record.Snapshot.UpdatedAt = at
		if _, err := c.writeLocked(t.Context(), false, "request", "GET", "/read/item", 200, eventRef{call: "owned-call", attempt: attempt}); err != nil {
			c.mu.Unlock()
			t.Fatal(err)
		}
	}
	c.mu.Unlock()
	log := checkLedger(t, store, "prep-owned")
	a, b := log[len(log)-2], log[len(log)-1]
	if a.Seq == b.Seq || a.Kind != b.Kind || a.Path != b.Path || a.AttemptID == b.AttemptID {
		t.Fatalf("다른 사건이 하나로 합쳐짐: %+v %+v", a, b)
	}
}

// 탐색 관찰 줄은 원래 관찰을 확인할 탐색 경계 기록(세션·순번)을 원장에만 남긴다(공개 스냅숏 사건 모양은 그대로).
func TestLedgerExplorationObservationCarriesBoundaryReference(t *testing.T) {
	c, store := flowFixture(t, Auto)
	c.mu.Lock()
	if err := c.saveRefLocked(t.Context(), false, "exploration_observed", "GET", "/read/item", 200, eventRef{session: "explore-session-1", seq: 7}); err != nil {
		c.mu.Unlock()
		t.Fatal(err)
	}
	c.mu.Unlock()
	log := checkLedger(t, store, "prep-owned")
	last := log[len(log)-1]
	if last.ExplorationSessionRef != "explore-session-1" || last.ExplorationSeq != 7 || last.CallRef != "" {
		t.Fatalf("탐색 참조가 원장에 없음: %+v", last)
	}
	raw, _ := json.Marshal(c.record.Snapshot.Events[len(c.record.Snapshot.Events)-1])
	if strings.Contains(string(raw), "explore-session-1") {
		t.Fatal("공개 스냅숏 사건 모양이 바뀜", string(raw))
	}
}

// 원장을 받을 수 없는 저장소(기존 설치)는 순번 없이 지금처럼 돈다.
type noLedgerStore struct{ *memoryStore }

func (noLedgerStore) LogAvailable(context.Context) (bool, error) { return false, nil }

func TestNoLedgerStoreRunsWithoutSequence(t *testing.T) {
	base, _ := flowFixture(t, Auto)
	store := &memoryStore{records: map[string]Record{}}
	c, err := New(t.Context(), base.binding, noLedgerStore{store})
	if err != nil {
		t.Fatal(err)
	}
	if err := sendObserved(t, c, "attempt-1", "/read/item"); err != nil {
		t.Fatal(err)
	}
	s, _ := c.Snapshot()
	if s.LogSeq != 0 || len(store.log["prep-owned"]) != 0 || len(s.Events) != 2 || s.Events[0].Seq != 0 {
		t.Fatalf("원장 없는 회차가 순번을 매김: %+v", s.Events)
	}
}

func ledgerList(n int) []LogEntry {
	at := time.Date(2026, 12, 4, 1, 0, 0, 0, time.UTC)
	out := make([]LogEntry, n)
	for i := range out {
		out[i] = LogEntry{Event: Event{At: at.Add(time.Duration(i) * time.Second), Kind: "request", Method: "GET", Path: "/read/item", Seq: uint64(i + 1)}, Stage: "crawling", Revision: uint64(i + 2)}
	}
	return out
}

// S8: 최근 쪽에서 before로 끝까지 내려가면 모든 줄이 한 번씩 나오고, 그 사이 새로 생긴 줄은 after로 빠짐없이 받는다.
func TestEventPagesCoverEveryEntryOnce(t *testing.T) {
	binding := eventBinding("job-a", "7", "run-job-a")
	base := EventPage{JobID: "job-a", TaskID: "7", RunRef: "run-job-a", HistoryState: HistoryComplete}
	all := ledgerList(257)
	first, err := pageFromList(base, all[:250], binding, false, EventQuery{Limit: 40})
	if err != nil || len(first.Events) != 40 || first.Events[0].Seq != 211 || !first.HasOlder || first.HasNewer {
		t.Fatalf("최근 쪽: %+v %v", first, err)
	}
	seen := map[uint64]int{}
	for _, e := range first.Events {
		seen[e.Seq]++
	}
	page := first
	for page.HasOlder {
		page, err = pageFromList(base, all[:250], binding, false, EventQuery{Before: page.OlderCursor, Limit: 40})
		if err != nil || !ValidEventPage(page, "job-a") {
			t.Fatal("이전 쪽", err)
		}
		for _, e := range page.Events {
			seen[e.Seq]++
		}
	}
	// 읽는 사이 7줄이 새로 생김
	newer, err := pageFromList(base, all, binding, false, EventQuery{After: first.NewerCursor, Limit: 40})
	if err != nil || len(newer.Events) != 7 || newer.HasNewer {
		t.Fatalf("새 쪽: %+v %v", newer, err)
	}
	for _, e := range newer.Events {
		seen[e.Seq]++
	}
	for seq := uint64(1); seq <= 257; seq++ {
		if seen[seq] != 1 {
			t.Fatalf("순번 %d가 %d번 나옴", seq, seen[seq])
		}
	}
	// 마지막 순번 뒤 after는 빈 쪽이고 같은 자리에 머문다.
	empty, err := pageFromList(base, all, binding, false, EventQuery{After: newer.NewerCursor})
	if err != nil || len(empty.Events) != 0 || empty.NewerCursor != newer.NewerCursor || !empty.HasOlder || !ValidEventPage(empty, "job-a") {
		t.Fatalf("빈 쪽: %+v %v", empty, err)
	}
	none, err := pageFromList(base, nil, binding, false, EventQuery{})
	if err != nil || len(none.Events) != 0 || none.HasOlder || none.NewerCursor != encodeEventCursor(binding, false, 0) || !ValidEventPage(none, "job-a") {
		t.Fatalf("빈 원장: %+v %v", none, err)
	}
}

// S8: 다른 회차·다른 이력 방식의 커서, 범위를 넘는 커서, 모양이 틀린 커서는 받지 않는다.
func TestEventCursorRejectsForeignAndOutOfRange(t *testing.T) {
	binding := eventBinding("job-a", "7", "run-job-a")
	other := eventBinding("job-b", "8", "run-job-b")
	base := EventPage{JobID: "job-a", TaskID: "7", RunRef: "run-job-a", HistoryState: HistoryComplete}
	all := ledgerList(10)
	for name, tc := range map[string]struct {
		q    EventQuery
		want error
	}{
		"다른 회차":     {EventQuery{After: encodeEventCursor(other, false, 3)}, ErrEventCursorBinding},
		"부분 이력 커서":  {EventQuery{Before: encodeEventCursor(binding, true, 3)}, ErrEventCursorBinding},
		"마지막 넘음":    {EventQuery{After: encodeEventCursor(binding, false, 11)}, ErrEventCursor},
		"before 0":  {EventQuery{Before: encodeEventCursor(binding, false, 0)}, ErrEventCursor},
		"before 넘음": {EventQuery{Before: encodeEventCursor(binding, false, 12)}, ErrEventCursor},
		"모양":        {EventQuery{After: "w1.l.zz.3"}, ErrEventCursor},
		"둘 다":       {EventQuery{After: encodeEventCursor(binding, false, 1), Before: encodeEventCursor(binding, false, 3)}, ErrEventCursor},
		"쪽 상한":      {EventQuery{Limit: MaxEventPageSize + 1}, ErrEventCursor},
	} {
		if _, err := pageFromList(base, all, binding, false, tc.q); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// 쪽은 줄 수가 아니라 직렬화 크기로도 끊고(IPC 봉투 안), 끊은 줄은 다음 쪽으로 넘긴다.
func TestEventPageByteCap(t *testing.T) {
	binding := eventBinding("job-a", "7", "run-job-a")
	base := EventPage{JobID: "job-a", TaskID: "7", RunRef: "run-job-a", HistoryState: HistoryComplete}
	all := ledgerList(MaxEventPageSize * 3)
	for i := range all {
		all[i].Path = "/" + strings.Repeat("p", 511)
		all[i].Kind = strings.Repeat("k", 64)
		all[i].CallRef, all[i].AttemptID = strings.Repeat("c", 128), strings.Repeat("a", 128)
		all[i].ExplorationSessionRef = strings.Repeat("s", 128)
	}
	page, err := pageFromList(base, all, binding, false, EventQuery{Limit: MaxEventPageSize})
	raw, _ := json.Marshal(page)
	if err != nil || len(page.Events) == 0 || len(page.Events) >= MaxEventPageSize || len(raw) > MaxEventPageBytes || !page.HasOlder || !ValidEventPage(page, "job-a") {
		t.Fatalf("바이트 상한: %d줄 %d바이트 %v", len(page.Events), len(raw), err)
	}
	t.Logf("최대 크기 줄 %d개, %d바이트", len(page.Events), len(raw))
	next, err := pageFromList(base, all, binding, false, EventQuery{Before: page.OlderCursor, Limit: MaxEventPageSize})
	if err != nil || next.Events[len(next.Events)-1].Seq+1 != page.Events[0].Seq {
		t.Fatal("끊은 줄이 다음 쪽에서 빠짐", err)
	}
}

// S10: 원장 없는 회차는 판마다 실린 사건을 하나로 모으고 지어내지 않는다. 같은 값은 판 안에서 센 수까지만 남긴다.
func TestRecoveredEntriesDeduplicateAcrossRevisions(t *testing.T) {
	at := time.Date(2026, 12, 4, 2, 0, 0, 0, time.UTC)
	ev := func(i int) Event {
		return Event{At: at.Add(time.Duration(i) * time.Second), Kind: "request", Method: "GET", Path: "/read/item"}
	}
	// 판 2에 사건 0·1, 판 3에 사건 1·2(앞이 잘림). 판 4는 같은 값 사건 3이 둘(다른 두 사건).
	found := []recoveredEvent{{ev(0), 2, 1}, {ev(1), 2, 2}, {ev(2), 3, 2}, {ev(3), 4, 1}, {ev(3), 4, 2}}
	all := recoveredEntries(found)
	if len(all) != 5 || all[0].Seq != 1 || all[4].Seq != 5 || all[0].Stage != "" || all[2].Revision != 3 {
		t.Fatalf("모은 사건: %+v", all)
	}
	for _, e := range all {
		if !validLogEntry(e, true) {
			t.Fatalf("모은 줄 모양: %+v", e)
		}
	}
}

func TestEventPageValidation(t *testing.T) {
	binding := eventBinding("job-a", "7", "run-job-a")
	base := EventPage{JobID: "job-a", TaskID: "7", RunRef: "run-job-a", HistoryState: HistoryComplete}
	page, _ := pageFromList(base, ledgerList(3), binding, false, EventQuery{})
	if !ValidEventPage(page, "job-a") || ValidEventPage(page, "job-b") {
		t.Fatal("회차 결속 검사")
	}
	bad := page
	bad.Events = append([]LogEntry(nil), page.Events...)
	bad.Events[1].Seq = bad.Events[0].Seq
	if ValidEventPage(bad, "job-a") {
		t.Fatal("겹친 순번을 받음")
	}
	bad = page
	bad.HistoryState, bad.HistoryReason = HistoryPartial, HistoryLegacyRun
	if ValidEventPage(bad, "job-a") {
		t.Fatal("원장 줄(단계 있음)을 부분 이력으로 받음")
	}
	bad = page
	bad.HistoryReason = HistoryLedgerGap
	if ValidEventPage(bad, "job-a") {
		t.Fatal("완전 이력에 까닭을 받음")
	}
}
