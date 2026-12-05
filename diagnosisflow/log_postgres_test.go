package diagnosisflow

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
)

func ledgerPostgres(t *testing.T) (*db.DB, string) {
	t.Helper()
	dsn := os.Getenv("ARTEX_FIRST_DIAGNOSIS_ROLE_TEST_DSN")
	if dsn == "" || os.Getenv("ARTEX_FIRST_DIAGNOSIS_ROLE_TEST_OWNED") != "1" {
		t.Skip("owned PostgreSQL 16 required")
	}
	pool, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pool.Close() })
	if err = Migrate(t.Context(), pool.DB); err != nil {
		t.Fatal(err)
	}
	return pool, dsn
}

func ledgerBinding(t *testing.T, pool *db.DB, name string) Binding {
	t.Helper()
	row, err := pool.CreateTask("Owned workflow ledger "+name, "Synthetic events only", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	template, _ := flowFixture(t, Auto)
	b := template.binding
	b.TaskID = strconv.FormatInt(row.ID, 10)
	b.JobID = "ledger-" + name + "-" + b.TaskID
	b.RunRef = "run-" + b.JobID
	return b
}

// readAll은 최근 쪽에서 before로 끝까지 내려가며 모든 줄을 모은다. 쪽마다 직렬화 크기를 재 둔다.
func readAll(t *testing.T, store Postgres, job string, limit int) (map[uint64]int, EventPage, []int) {
	t.Helper()
	seen := map[uint64]int{}
	var sizes []int
	page, err := store.ReadEvents(t.Context(), "ARTEX", job, EventQuery{Limit: limit})
	if err != nil {
		t.Fatal("최근 쪽", err)
	}
	newest := page
	for {
		raw, _ := json.Marshal(page)
		sizes = append(sizes, len(raw))
		if !ValidEventPage(page, job) {
			t.Fatalf("쪽 모양이 계약과 다름: %+v", page)
		}
		for _, e := range page.Events {
			seen[e.Seq]++
		}
		if !page.HasOlder {
			return seen, newest, sizes
		}
		if page, err = store.ReadEvents(t.Context(), "ARTEX", job, EventQuery{Before: page.OlderCursor, Limit: limit}); err != nil {
			t.Fatal("이전 쪽", err)
		}
	}
}

// S1·S2·S5·S8·S12: 32줄·48KiB를 넘긴 회차를 마감하고 Controller 없이 새 연결로 읽어도 원장 줄이 빠짐·겹침 없이 다 나온다.
func TestPostgresLedgerSurvivesCompactionAndRestart(t *testing.T) {
	pool, dsn := ledgerPostgres(t)
	b := ledgerBinding(t, pool, "compaction")
	b.Limits.MaxEndpoints = MaxWorkflowEndpoints
	c, err := New(t.Context(), b, Postgres{DB: pool.DB})
	if err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	var paths []string
	for i := 0; i < MaxWorkflowEndpoints; i++ {
		path := fmt.Sprintf("/read/%s/%d", strings.Repeat("p", 100), i)
		if c.addLocked("GET", path, "link", "html_link", path) != nil {
			paths = append(paths, path)
		}
	}
	c.mu.Unlock()
	started := time.Now()
	for i, path := range paths {
		if err := sendObserved(t, c, fmt.Sprintf("attempt-%03d", i), path); err != nil {
			t.Fatal(err)
		}
	}
	// 탐색 상한 직전 관찰과 마감 사건(#1049·#1063 조건)도 원장에 남아야 한다.
	c.mu.Lock()
	err = c.saveRefLocked(t.Context(), false, "exploration_observed", "GET", paths[0], 200, eventRef{session: "explore-session-ledger", seq: 1})
	c.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Close(t.Context(), "completed"); err != nil {
		t.Fatal(err)
	}
	writeTook := time.Since(started)
	generated := len(paths) + 3 // created + 요청 + 탐색 관찰 + completed
	stored, err := (Postgres{DB: pool.DB}).Read(t.Context(), "ARTEX", b.JobID)
	if err != nil {
		t.Fatal(err)
	}
	snapshotRaw, _ := json.Marshal(stored.Snapshot)
	if !stored.Snapshot.DetailTruncated || len(stored.Snapshot.Events) >= generated || len(snapshotRaw) > MaxProjectionBytes {
		t.Fatalf("압축 조건이 아님: truncated=%v events=%d bytes=%d", stored.Snapshot.DetailTruncated, len(stored.Snapshot.Events), len(snapshotRaw))
	}
	// Controller 없는 새 연결(서버 재시작 뒤 조회와 같다). 실행 권한을 되살리지 않고 원장만 읽는다.
	reopened, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	store := Postgres{DB: reopened.DB}
	readStarted := time.Now()
	seen, newest, sizes := readAll(t, store, b.JobID, 25)
	readTook := time.Since(readStarted)
	missing, duplicated := 0, 0
	for seq := uint64(1); seq <= uint64(generated); seq++ {
		switch seen[seq] {
		case 0:
			missing++
		case 1:
		default:
			duplicated++
		}
	}
	if missing != 0 || duplicated != 0 || len(seen) != generated || newest.Total != uint64(generated) || newest.HistoryState != HistoryComplete {
		t.Fatalf("원장 조회: 생성 %d, 조회 %d, 누락 %d, 중복 %d, 상태 %s", generated, len(seen), missing, duplicated, newest.HistoryState)
	}
	last := newest.Events[len(newest.Events)-1]
	beforeLast := newest.Events[len(newest.Events)-2]
	if last.Kind != "completed" || beforeLast.Kind != "exploration_observed" || beforeLast.ExplorationSessionRef != "explore-session-ledger" {
		t.Fatalf("마지막 사건이 원장에 없음: %+v %+v", beforeLast, last)
	}
	for _, n := range sizes {
		if n > MaxEventPageBytes {
			t.Fatalf("쪽 %d바이트가 상한을 넘음", n)
		}
	}
	t.Logf("생성 %d · 저장 %d · 조회 %d · 누락 %d · 중복 %d · 스냅숏 %dB(미리보기 %d줄) · 쪽 %d개 %v바이트 · 저장 %v · 조회 %v",
		generated, newest.Total, len(seen), missing, duplicated, len(snapshotRaw), len(stored.Snapshot.Events), len(sizes), sizes, writeTook, readTook)
	if _, err = store.ReadEvents(t.Context(), "other-owner", b.JobID, EventQuery{}); err == nil {
		t.Fatal("다른 소유자가 원장을 읽음")
	}
}

// S8: 조회하는 사이 새 사건이 생겨도 after로 빠짐없이 받고, 다른 회차 커서는 받지 않는다.
func TestPostgresLedgerAfterCursorWhileRunning(t *testing.T) {
	pool, _ := ledgerPostgres(t)
	a := ledgerBinding(t, pool, "running-a")
	store := Postgres{DB: pool.DB}
	c, err := New(t.Context(), a, store)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 5 {
		if err = sendObserved(t, c, fmt.Sprintf("attempt-a-%d", i), "/read/item"); err != nil {
			t.Fatal(err)
		}
	}
	first, err := c.Events(t.Context(), "ARTEX", EventQuery{})
	if err != nil || len(first.Events) != 6 || first.HasNewer {
		t.Fatalf("최근 쪽: %+v %v", first, err)
	}
	for i := range 3 {
		if err = sendObserved(t, c, fmt.Sprintf("attempt-a-new-%d", i), "/read/item"); err != nil {
			t.Fatal(err)
		}
	}
	newer, err := c.Events(t.Context(), "ARTEX", EventQuery{After: first.NewerCursor})
	if err != nil || len(newer.Events) != 3 || newer.Events[0].Seq != 7 || newer.Events[2].AttemptID != "attempt-a-new-2" {
		t.Fatalf("새 사건: %+v %v", newer, err)
	}
	b := ledgerBinding(t, pool, "running-b")
	other, err := New(t.Context(), b, store)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = other.Events(t.Context(), "ARTEX", EventQuery{After: first.NewerCursor}); !errors.Is(err, ErrEventCursorBinding) {
		t.Fatal("다른 회차 커서를 받음", err)
	}
	page, err := other.Events(t.Context(), "ARTEX", EventQuery{})
	if err != nil || len(page.Events) != 1 || page.JobID != b.JobID {
		t.Fatalf("다른 회차 사건이 섞임: %+v %v", page, err)
	}
}

// S9: 판 충돌이면 원장 줄도 들어가지 않고, 원장 INSERT가 실패하면 상태 판도 되돌린다(같은 트랜잭션).
func TestPostgresLedgerAtomicWithState(t *testing.T) {
	pool, _ := ledgerPostgres(t)
	b := ledgerBinding(t, pool, "atomic")
	store := Postgres{DB: pool.DB}
	c, err := New(t.Context(), b, store)
	if err != nil {
		t.Fatal(err)
	}
	count := func() (entries, revisions int, revision uint64) {
		t.Helper()
		var rev int64
		if pool.QueryRow(`SELECT (SELECT count(*) FROM diagnosis_workflow_log_entries WHERE job_id=$1),(SELECT count(*) FROM diagnosis_workflow_events WHERE job_id=$1),(SELECT revision FROM diagnosis_workflows WHERE job_id=$1)`, b.JobID).Scan(&entries, &revisions, &rev) != nil {
			t.Fatal("세기 실패")
		}
		return entries, revisions, uint64(rev)
	}
	// 판 1은 만들기(INSERT)라 판 충돌 경로가 아니다. 한 번 더 저장해 판 2부터 본다.
	if err = sendObserved(t, c, "attempt-atomic", "/read/item"); err != nil {
		t.Fatal(err)
	}
	saved, err := store.Read(t.Context(), "ARTEX", b.JobID)
	if err != nil {
		t.Fatal(err)
	}
	e0, r0, v0 := count()
	// 앞 판을 기준으로 쓰는 늦은 저장(커밋 결과를 모르는 실패 뒤 다시 쓴 것과 같은 모양)
	stale := clone(saved)
	stale.Snapshot.LogSeq++
	staleEntry := LogEntry{Event: Event{At: time.Now().UTC(), Kind: "request", Method: "GET", Path: "/read/item", Seq: stale.Snapshot.LogSeq}, Stage: "crawling", Revision: stale.Snapshot.Revision}
	if err = store.Save(t.Context(), saved.Snapshot.Revision-1, stale, []LogEntry{staleEntry}); !errors.Is(err, ErrConflict) {
		t.Fatal("판 충돌을 받음", err)
	}
	next := clone(saved)
	next.Snapshot.Revision++
	next.Snapshot.LogSeq++
	entry := LogEntry{Event: Event{At: time.Now().UTC(), Kind: "request", Method: "GET", Path: "/read/item", Seq: next.Snapshot.LogSeq}, Stage: "crawling", Revision: next.Snapshot.Revision}
	if e, r, v := count(); e != e0 || r != r0 || v != v0 {
		t.Fatal("충돌한 저장이 흔적을 남김")
	}
	// 호출자가 줄을 빼고 log_seq만 올리거나, 이전 순번을 건너뛴 줄을 보내도 저장 판을 바꾸지 않는다.
	withoutEntry := clone(next)
	if err = store.Save(t.Context(), saved.Snapshot.Revision, withoutEntry, nil); !errors.Is(err, ErrConflict) {
		t.Fatal("원장 없이 늘어난 순번을 받음", err)
	}
	skipped := clone(next)
	skipped.Snapshot.LogSeq++
	skippedEntry := entry
	skippedEntry.Seq = skipped.Snapshot.LogSeq
	if err = store.Save(t.Context(), saved.Snapshot.Revision, skipped, []LogEntry{skippedEntry}); !errors.Is(err, ErrConflict) {
		t.Fatal("앞 순번을 건너뛴 저장을 받음", err)
	}
	if e, r, v := count(); e != e0 || r != r0 || v != v0 {
		t.Fatal("순번 검사에 실패한 저장이 흔적을 남김")
	}
	// 같은 순번 줄이 이미 있으면(다른 기록이 끼어든 경우) INSERT가 실패하고 판도 되돌린다.
	if _, err = pool.Exec(`INSERT INTO diagnosis_workflow_log_entries(job_id,seq,owner_ref,task_id,run_ref,revision,format,at,kind,stage) VALUES($1,$2,'ARTEX',$3,$4,1,$5,now(),'created','crawling')`, b.JobID, int64(entry.Seq), b.TaskID, b.RunRef, LogFormat); err != nil {
		t.Fatal(err)
	}
	if err = store.Save(t.Context(), saved.Snapshot.Revision, next, []LogEntry{entry}); err == nil {
		t.Fatal("겹친 순번 저장을 받음")
	}
	if e, r, v := count(); e != e0+1 || r != r0 || v != v0 {
		t.Fatalf("원장 실패에도 상태 판이 남음: entries %d→%d revisions %d→%d revision %d→%d", e0, e, r0, r, v0, v)
	}
	// 순번이 이어지지 않는 묶음은 보내기 전에 거부한다.
	gap := entry
	gap.Seq += 5
	if err = store.Save(t.Context(), saved.Snapshot.Revision, next, []LogEntry{gap}); err == nil {
		t.Fatal("빈 순번 묶음을 받음")
	}
}

// 원장 행이 빠지면(빈 순번) 완전 이력이라고 하지 않는다.
func TestPostgresLedgerGapIsIncomplete(t *testing.T) {
	pool, _ := ledgerPostgres(t)
	b := ledgerBinding(t, pool, "gap")
	store := Postgres{DB: pool.DB}
	c, err := New(t.Context(), b, store)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 4 {
		if err = sendObserved(t, c, fmt.Sprintf("attempt-gap-%d", i), "/read/item"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = pool.Exec(`DELETE FROM diagnosis_workflow_log_entries WHERE job_id=$1 AND seq=3`, b.JobID); err != nil {
		t.Fatal(err)
	}
	page, err := store.ReadEvents(t.Context(), "ARTEX", b.JobID, EventQuery{})
	if err != nil || page.HistoryState != HistoryIncomplete || page.HistoryReason != HistoryLedgerGap || len(page.Events) != 4 {
		t.Fatalf("빈 순번을 숨김: %+v %v", page, err)
	}
}

// S10: 원장 전 회차는 판마다 저장한 기록에 남은 사건만 모으고(같은 사건은 하나로), 부분 이력이라고 밝힌다. 원장 표가 없는
// 설치는 까닭을 ledger_not_installed로 가른다.
func TestPostgresRecoveredHistoryForLegacyRun(t *testing.T) {
	pool, _ := ledgerPostgres(t)
	b := ledgerBinding(t, pool, "legacy")
	store := Postgres{DB: pool.DB}
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	ev := func(i int) Event {
		return Event{At: at.Add(time.Duration(i) * time.Millisecond), Kind: "request", Method: "GET", Path: "/read/item", Status: 200}
	}
	record := Record{Owner: "ARTEX", Commands: map[string]commandReceipt{}, Snapshot: Snapshot{Format: Version, JobID: b.JobID, TaskID: b.TaskID, RunRef: b.RunRef, SourceDigest: b.SourceDigest, Mode: b.Mode, Stage: "crawling", Limits: b.Limits, Commands: []Command{}, Endpoints: []Endpoint{}}}
	// 옛 방식: 판마다 최근 3줄만 남기고(앞이 잘림), 판 4는 압축으로 사건이 0줄, 판 5는 다시 최근 줄.
	windows := [][]int{{0}, {0, 1}, {0, 1, 2}, {}, {3, 4, 5}}
	for i, window := range windows {
		record.Snapshot.Revision = uint64(i + 1)
		record.Snapshot.Events = []Event{}
		for _, n := range window {
			record.Snapshot.Events = append(record.Snapshot.Events, ev(n))
		}
		if i == 0 {
			err := store.Create(t.Context(), record, nil)
			if err != nil {
				t.Fatal(err)
			}
			continue
		}
		if err := store.Save(t.Context(), uint64(i), record, nil); err != nil {
			t.Fatal(err)
		}
	}
	page, err := store.ReadEvents(t.Context(), "ARTEX", b.JobID, EventQuery{})
	if err != nil || page.HistoryState != HistoryPartial || page.HistoryReason != HistoryLegacyRun || !ValidEventPage(page, b.JobID) {
		t.Fatalf("옛 회차: %+v %v", page, err)
	}
	if len(page.Events) != 6 || page.Total != 6 {
		t.Fatalf("모은 사건 %d줄(기대 6, 지어내거나 겹치면 안 됨)", len(page.Events))
	}
	for i, e := range page.Events {
		if !e.At.Equal(ev(i).At) || e.Seq != uint64(i+1) || e.Stage != "" {
			t.Fatalf("모은 줄 %d: %+v", i, e)
		}
	}
	// 원장 커서로는 부분 이력을 읽지 못한다.
	if _, err = store.ReadEvents(t.Context(), "ARTEX", b.JobID, EventQuery{After: encodeEventCursor(eventBinding(b.JobID, b.TaskID, b.RunRef), false, 1)}); !errors.Is(err, ErrEventCursorBinding) {
		t.Fatal("원장 커서를 부분 이력에 받음", err)
	}
	// 원장 표가 없는 설치(update.sh만 한 기존 설치): 표를 잠시 다른 이름으로 바꿔 본다.
	if _, err = pool.Exec(`ALTER TABLE diagnosis_workflow_log_entries RENAME TO diagnosis_workflow_log_entries_hidden`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(`ALTER TABLE diagnosis_workflow_log_entries_hidden RENAME TO diagnosis_workflow_log_entries`); err != nil {
			t.Error("원장 표 이름을 되돌리지 못함", err)
		}
	})
	if ok, err := store.LogAvailable(t.Context()); err != nil || ok {
		t.Fatal("없는 원장 표를 쓸 수 있다고 봄", ok, err)
	}
	page, err = store.ReadEvents(t.Context(), "ARTEX", b.JobID, EventQuery{})
	if err != nil || page.HistoryReason != HistoryLedgerNotInstalled || len(page.Events) != 6 {
		t.Fatalf("원장 없는 설치: %+v %v", page, err)
	}
	// 원장 없이 새 회차를 시작해도 지금처럼 돈다(순번 없음).
	nb := ledgerBinding(t, pool, "not-installed")
	c, err := New(t.Context(), nb, store)
	if err != nil {
		t.Fatal("원장 없는 설치에서 흐름을 시작하지 못함", err)
	}
	if err = sendObserved(t, c, "attempt-ni", "/read/item"); err != nil {
		t.Fatal(err)
	}
	if s, _ := c.Snapshot(); s.LogSeq != 0 {
		t.Fatal("원장 없는 회차가 순번을 매김")
	}
}

// 원장 전 회차에 복원 가능한 줄이 아주 많아도 최근 쪽은 실제 최근 줄을 돌려줘야 한다.
func TestPostgresRecoveredHistoryBeyondOldReadCap(t *testing.T) {
	pool, _ := ledgerPostgres(t)
	b := ledgerBinding(t, pool, "long-legacy")
	store := Postgres{DB: pool.DB}
	const total = 20001
	start := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	record := Record{Owner: "ARTEX", Commands: map[string]commandReceipt{}, Snapshot: Snapshot{
		Format: Version, JobID: b.JobID, TaskID: b.TaskID, RunRef: b.RunRef, Stage: "crawling",
	}}
	for first := 0; first < total; first += maxPreviewEvents {
		record.Snapshot.Revision++
		record.Snapshot.Events = make([]Event, 0, maxPreviewEvents)
		for i := first; i < total && i < first+maxPreviewEvents; i++ {
			record.Snapshot.Events = append(record.Snapshot.Events, Event{
				At: start.Add(time.Duration(i) * time.Microsecond), Kind: "request", Method: "GET", Path: "/read/item",
			})
		}
		if first == 0 {
			if err := store.Create(t.Context(), record, nil); err != nil {
				t.Fatal(err)
			}
		} else if err := store.Save(t.Context(), record.Snapshot.Revision-1, record, nil); err != nil {
			t.Fatal(err)
		}
	}
	page, err := store.ReadEvents(t.Context(), "ARTEX", b.JobID, EventQuery{Limit: 25})
	if err != nil || page.HistoryState != HistoryPartial || page.Total != total || len(page.Events) != 25 ||
		page.Events[0].Seq != total-24 || page.Events[24].Seq != total || !page.HasOlder {
		t.Fatalf("긴 옛 회차 최근 쪽: %+v %v", page, err)
	}
	older, err := store.ReadEvents(t.Context(), "ARTEX", b.JobID, EventQuery{Before: page.OlderCursor, Limit: 25})
	if err != nil || len(older.Events) != 25 || older.Events[24].Seq+1 != page.Events[0].Seq {
		t.Fatalf("긴 옛 회차 이전 쪽: %+v %v", older, err)
	}
}

// S11: 원장 권한이 없는 역할은 원장 없이 돌고, 실행 역할(SELECT·INSERT)은 원장 줄을 고치거나 지우지 못한다.
func TestPostgresLedgerRolePrivileges(t *testing.T) {
	pool, dsn := ledgerPostgres(t)
	exec := func(q string) {
		t.Helper()
		if _, err := pool.Exec(q); err != nil {
			t.Fatal(q, err)
		}
	}
	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	writer, reader := "ledger_writer_"+suffix, "ledger_none_"+suffix
	for _, role := range []string{writer, reader} {
		exec("CREATE ROLE " + role + " LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS")
		exec("GRANT USAGE ON SCHEMA public TO " + role)
		exec("GRANT SELECT,INSERT,UPDATE ON diagnosis_workflows TO " + role)
		exec("GRANT SELECT,INSERT ON diagnosis_workflow_events TO " + role)
		exec("GRANT SELECT ON tasks TO " + role)
	}
	exec("GRANT SELECT,INSERT ON diagnosis_workflow_log_entries TO " + writer)
	t.Cleanup(func() {
		for _, role := range []string{writer, reader} {
			_, _ = pool.Exec("DROP OWNED BY " + role)
			_, _ = pool.Exec("DROP ROLE " + role)
		}
	})
	open := func(role string) Postgres {
		t.Helper()
		roleDSN := strings.Replace(dsn, "user=ci", "user="+role, 1)
		if roleDSN == dsn {
			t.Skip("시험 DSN에서 역할을 바꿀 수 없음")
		}
		// db.Open은 스키마를 적용하려 하므로(설치자 몫) 실행 역할은 드라이버로 바로 연다.
		conn, err := sql.Open("pgx", roleDSN)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return Postgres{DB: conn}
	}
	writerStore, readerStore := open(writer), open(reader)
	if ok, err := readerStore.LogAvailable(t.Context()); err != nil || ok {
		t.Fatal("원장 권한 없는 역할을 원장 가능으로 봄", ok, err)
	}
	b := ledgerBinding(t, pool, "role")
	c, err := New(t.Context(), b, writerStore)
	if err != nil {
		t.Fatal(err)
	}
	if err = sendObserved(t, c, "attempt-role", "/read/item"); err != nil {
		t.Fatal(err)
	}
	if page, err := writerStore.ReadEvents(t.Context(), "ARTEX", b.JobID, EventQuery{}); err != nil || len(page.Events) != 2 || page.HistoryState != HistoryComplete {
		t.Fatalf("실행 역할 조회: %+v %v", page, err)
	}
	for _, q := range []string{
		`UPDATE diagnosis_workflow_log_entries SET path='/forged' WHERE job_id='` + b.JobID + `'`,
		`DELETE FROM diagnosis_workflow_log_entries WHERE job_id='` + b.JobID + `'`,
		`TRUNCATE diagnosis_workflow_log_entries`,
	} {
		if _, err := writerStore.DB.ExecContext(context.Background(), q); err == nil {
			t.Fatal("실행 역할이 원장을 고침", q)
		}
	}
	nb := ledgerBinding(t, pool, "role-none")
	other, err := New(t.Context(), nb, readerStore)
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := other.Snapshot(); s.LogSeq != 0 {
		t.Fatal("원장 권한 없는 역할이 원장에 쓰려 함")
	}
	if page, err := readerStore.ReadEvents(t.Context(), "ARTEX", nb.JobID, EventQuery{}); err != nil ||
		page.HistoryState != HistoryPartial || page.HistoryReason != HistoryLedgerNotInstalled {
		t.Fatalf("표는 있지만 권한 없는 설치를 구분하지 못함: %+v %v", page, err)
	}
}
