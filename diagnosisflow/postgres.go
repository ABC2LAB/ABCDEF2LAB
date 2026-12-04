package diagnosisflow

import (
	"context"
	"database/sql"
	"encoding/json"
	"strconv"
	"time"
)

type Postgres struct{ DB *sql.DB }

const maxWorkflowWriteDuration = 5 * time.Second

// 이미 소유한 저장은 호출 취소와 분리하되, 보호 마감의 명시적 시간 상한은 늘리지 않는다.
func workflowWriteContext(ctx context.Context) (context.Context, context.CancelFunc) {
	deadline := time.Now().Add(maxWorkflowWriteDuration)
	if requested, ok := ctx.Deadline(); ok && requested.Before(deadline) {
		deadline = requested
	}
	return context.WithDeadline(context.WithoutCancel(ctx), deadline)
}

// Migrate는 설치자만 호출한다. API·실행 프로세스는 DDL 권한을 받지 않는다.
func Migrate(ctx context.Context, pool *sql.DB) error {
	if pool == nil {
		return ErrUnavailable
	}
	_, err := pool.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS diagnosis_workflows (
 job_id text PRIMARY KEY, owner_ref text NOT NULL, task_id bigint NOT NULL REFERENCES tasks(id), revision bigint NOT NULL CHECK(revision>0), record jsonb NOT NULL);
 CREATE UNIQUE INDEX IF NOT EXISTS diagnosis_workflows_task_idx ON diagnosis_workflows(task_id);
 CREATE TABLE IF NOT EXISTS diagnosis_workflow_events (job_id text NOT NULL REFERENCES diagnosis_workflows(job_id), revision bigint NOT NULL, record jsonb NOT NULL, PRIMARY KEY(job_id,revision));
 `+logEntriesDDL)
	return err
}

// logEntriesDDL은 사건 원장 표다(log.go). diagnosis_workflow_events는 판마다 기록 전체(압축 뒤)를 남기는 표라 뜻을 바꾸지
// 않고 따로 둔다. 회차 안 순번이 열쇠이고, 실행 역할은 SELECT·INSERT만 받는다(고치거나 지우지 못한다).
const logEntriesDDL = `CREATE TABLE IF NOT EXISTS diagnosis_workflow_log_entries (
 job_id text NOT NULL REFERENCES diagnosis_workflows(job_id),
 seq bigint NOT NULL CHECK (seq > 0),
 owner_ref text NOT NULL,
 task_id bigint NOT NULL REFERENCES tasks(id),
 run_ref text NOT NULL,
 revision bigint NOT NULL CHECK (revision > 0),
 format text NOT NULL CHECK (format = '` + LogFormat + `'),
 at timestamptz NOT NULL,
 kind text NOT NULL CHECK (kind <> '' AND octet_length(kind) <= 64),
 method text NOT NULL DEFAULT '' CHECK (octet_length(method) <= 16),
 path text NOT NULL DEFAULT '' CHECK (octet_length(path) <= 512),
 status integer NOT NULL DEFAULT 0 CHECK (status BETWEEN 0 AND 599),
 call_ref text NOT NULL DEFAULT '' CHECK (octet_length(call_ref) <= 128),
 attempt_id text NOT NULL DEFAULT '' CHECK (octet_length(attempt_id) <= 128),
 stage text NOT NULL CHECK (stage <> '' AND octet_length(stage) <= 32),
 exploration_session_ref text NOT NULL DEFAULT '' CHECK (octet_length(exploration_session_ref) <= 128),
 exploration_seq bigint NOT NULL DEFAULT 0 CHECK (exploration_seq >= 0),
 PRIMARY KEY (job_id, seq),
 CHECK ((call_ref = '') = (attempt_id = '')));`

func (p Postgres) Create(ctx context.Context, r Record, log []LogEntry) error {
	return p.write(ctx, 0, r, log)
}
func (p Postgres) Save(ctx context.Context, old uint64, r Record, log []LogEntry) error {
	return p.write(ctx, old, r, log)
}

// validLogBatch는 한 저장에 같이 넣을 원장 줄을 본다. 순번은 빈 칸 없이 이어져 기록의 마지막 순번(LogSeq)에서 끝나고,
// 모두 이 저장 판에 묶인다. 첫 순번의 직전 값은 아래 상태 CAS에서 저장된 LogSeq와 대조한다.
func validLogBatch(r Record, log []LogEntry) bool {
	if r.Snapshot.LogSeq < uint64(len(log)) || r.Snapshot.LogSeq > uint64(1<<63-1) {
		return false
	}
	next := r.Snapshot.LogSeq - uint64(len(log)) + 1
	for i, e := range log {
		if e.Seq != next+uint64(i) || e.Revision != r.Snapshot.Revision || !validLogEntry(e, false) {
			return false
		}
	}
	return true
}

func (p Postgres) write(ctx context.Context, old uint64, r Record, log []LogEntry) error {
	if p.DB == nil || r.Snapshot.Revision != old+1 || r.Owner == "" || !validLogBatch(r, log) {
		return ErrUnavailable
	}
	n, err := strconv.ParseInt(r.Snapshot.TaskID, 10, 64)
	if err != nil || n <= 0 {
		return ErrUnavailable
	}
	previousLogSeq := int64(r.Snapshot.LogSeq - uint64(len(log)))
	if old == 0 && previousLogSeq != 0 {
		return ErrUnavailable
	}
	raw, err := json.Marshal(r)
	if err != nil || len(raw) > 128<<10 {
		return ErrUnavailable
	}
	call, cancel := workflowWriteContext(ctx)
	defer cancel()
	tx, err := p.DB.BeginTx(call, nil)
	if err != nil {
		return ErrUnavailable
	}
	defer tx.Rollback()
	var result sql.Result
	if old == 0 {
		result, err = tx.ExecContext(call, `INSERT INTO diagnosis_workflows(job_id,owner_ref,task_id,revision,record) VALUES($1,$2,$3,$4,$5::jsonb)`, r.Snapshot.JobID, r.Owner, n, r.Snapshot.Revision, string(raw))
	} else {
		result, err = tx.ExecContext(call, `UPDATE diagnosis_workflows SET revision=$1,record=$2::jsonb WHERE job_id=$3 AND owner_ref=$4 AND task_id=$5 AND revision=$6 AND COALESCE((record->'snapshot'->>'log_seq')::bigint,0)=$7`, r.Snapshot.Revision, string(raw), r.Snapshot.JobID, r.Owner, n, old, previousLogSeq)
	}
	if err != nil {
		return ErrUnavailable
	}
	affected, err := result.RowsAffected()
	if err != nil || affected != 1 {
		return ErrConflict
	}
	if _, err = tx.ExecContext(call, `INSERT INTO diagnosis_workflow_events(job_id,revision,record) VALUES($1,$2,$3::jsonb)`, r.Snapshot.JobID, r.Snapshot.Revision, string(raw)); err != nil {
		return ErrUnavailable
	}
	// 원장 줄은 위 판 CAS가 성공한 같은 트랜잭션에서만 들어간다. 커밋 결과를 모르는 실패 뒤 같은 판을 다시 쓰면 CAS가 먼저
	// 막으므로(ErrConflict) 같은 순번이 두 번 들어가지 않고, 커밋되지 않았으면 미룬 줄이 다음 저장에 다시 들어간다.
	for _, e := range log {
		if _, err = tx.ExecContext(call, `INSERT INTO diagnosis_workflow_log_entries(job_id,seq,owner_ref,task_id,run_ref,revision,format,at,kind,method,path,status,call_ref,attempt_id,stage,exploration_session_ref,exploration_seq) VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)`,
			r.Snapshot.JobID, int64(e.Seq), r.Owner, n, r.Snapshot.RunRef, int64(e.Revision), LogFormat, e.At, e.Kind, e.Method, e.Path, e.Status, e.CallRef, e.AttemptID, e.Stage, e.ExplorationSessionRef, int64(e.ExplorationSeq)); err != nil {
			return ErrUnavailable
		}
	}
	if tx.Commit() != nil {
		return ErrUnavailable
	}
	return nil
}
func (p Postgres) Read(ctx context.Context, owner, id string) (Record, error) {
	if p.DB == nil {
		return Record{}, ErrUnavailable
	}
	return readRecord(ctx, p.DB, owner, id)
}

type rowQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readRecord(ctx context.Context, q rowQueryer, owner, id string) (Record, error) {
	var r Record
	var raw []byte
	if q.QueryRowContext(ctx, `SELECT record FROM diagnosis_workflows WHERE job_id=$1 AND owner_ref=$2`, id, owner).Scan(&raw) != nil || len(raw) > 128<<10 || json.Unmarshal(raw, &r) != nil || r.Owner != owner || r.Snapshot.JobID != id || r.Snapshot.Format != Version {
		return r, ErrUnavailable
	}
	return r, nil
}

// LogAvailable은 이 연결 역할이 원장 표에 쓰고 읽을 수 있는지 본다. 표가 없으면 권한 함수를 부르지 않는다(없는 표 이름은
// 오류다).
func (p Postgres) LogAvailable(ctx context.Context) (bool, error) {
	if p.DB == nil {
		return false, ErrUnavailable
	}
	var ok bool
	err := p.DB.QueryRowContext(ctx, `SELECT CASE WHEN to_regclass('public.diagnosis_workflow_log_entries') IS NULL THEN false
 ELSE has_table_privilege('public.diagnosis_workflow_log_entries','INSERT') AND has_table_privilege('public.diagnosis_workflow_log_entries','SELECT') END`).Scan(&ok)
	if err != nil {
		return false, ErrUnavailable
	}
	return ok, nil
}

// ReadEvents는 회차의 사건 이력 한 쪽을 읽는다. 기록과 원장을 한 스냅숏(REPEATABLE READ, 읽기 전용)에서 읽어 기록의 마지막
// 순번과 원장 줄 수를 맞춰 본다. 대상 송신·모델 호출은 없다.
func (p Postgres) ReadEvents(ctx context.Context, owner, id string, q EventQuery) (EventPage, error) {
	if p.DB == nil || !ValidEventQuery(q) {
		return EventPage{}, ErrUnavailable
	}
	tx, err := p.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return EventPage{}, ErrUnavailable
	}
	defer tx.Rollback()
	r, err := readRecord(ctx, tx, owner, id)
	if err != nil {
		return EventPage{}, err
	}
	s := r.Snapshot
	base := EventPage{JobID: s.JobID, TaskID: s.TaskID, RunRef: s.RunRef}
	binding := eventBinding(s.JobID, s.TaskID, s.RunRef)
	var page EventPage
	if s.LogSeq == 0 {
		page, err = readRecoveredEvents(ctx, tx, owner, id, base, binding, q)
	} else {
		page, err = readLedgerEvents(ctx, tx, r, base, binding, q)
	}
	if err != nil {
		return EventPage{}, err
	}
	return page, nil
}

// readLedgerEvents는 원장에서 쪽을 읽는다. 원장 줄 수·마지막 순번이 기록의 LogSeq와 다르면 빈 칸이 있다는 뜻이다.
func readLedgerEvents(ctx context.Context, tx *sql.Tx, r Record, base EventPage, binding string, q EventQuery) (EventPage, error) {
	s := r.Snapshot
	task, err := strconv.ParseInt(s.TaskID, 10, 64)
	if err != nil || task <= 0 {
		return EventPage{}, ErrUnavailable
	}
	var count, first, last int64
	if tx.QueryRowContext(ctx, `SELECT count(*),COALESCE(min(seq),0),COALESCE(max(seq),0) FROM diagnosis_workflow_log_entries WHERE job_id=$1 AND owner_ref=$2 AND task_id=$3 AND run_ref=$4`,
		s.JobID, r.Owner, task, s.RunRef).Scan(&count, &first, &last) != nil || count < 0 || first < 0 || last < 0 {
		return EventPage{}, ErrUnavailable
	}
	base.HistoryState = HistoryComplete
	if uint64(count) != s.LogSeq || uint64(last) != s.LogSeq || count > 0 && first != 1 {
		base.HistoryState, base.HistoryReason = HistoryIncomplete, HistoryLedgerGap
	}
	w, err := resolveEventQuery(q, binding, false, uint64(last), uint64(count))
	if err != nil {
		return EventPage{}, err
	}
	query := `SELECT seq,revision,format,at,kind,method,path,status,call_ref,attempt_id,stage,exploration_session_ref,exploration_seq FROM diagnosis_workflow_log_entries
 WHERE job_id=$1 AND owner_ref=$2 AND task_id=$3 AND run_ref=$4 AND seq < $5 ORDER BY seq DESC LIMIT $6`
	bound := int64(1<<63 - 1)
	switch w.direction {
	case eventsBefore:
		bound = int64(w.anchor)
	case eventsAfter:
		query = `SELECT seq,revision,format,at,kind,method,path,status,call_ref,attempt_id,stage,exploration_session_ref,exploration_seq FROM diagnosis_workflow_log_entries
 WHERE job_id=$1 AND owner_ref=$2 AND task_id=$3 AND run_ref=$4 AND seq > $5 ORDER BY seq ASC LIMIT $6`
		bound = int64(w.anchor)
	}
	rows, err := tx.QueryContext(ctx, query, s.JobID, r.Owner, task, s.RunRef, bound, w.limit)
	if err != nil {
		return EventPage{}, ErrUnavailable
	}
	defer rows.Close()
	out := make([]LogEntry, 0, w.limit)
	for rows.Next() {
		var e LogEntry
		var seq, revision, explorationSeq int64
		var format string
		if rows.Scan(&seq, &revision, &format, &e.At, &e.Kind, &e.Method, &e.Path, &e.Status, &e.CallRef, &e.AttemptID, &e.Stage, &e.ExplorationSessionRef, &explorationSeq) != nil ||
			format != LogFormat || seq <= 0 || revision <= 0 || explorationSeq < 0 {
			return EventPage{}, ErrUnavailable
		}
		e.Seq, e.Revision, e.ExplorationSeq, e.At = uint64(seq), uint64(revision), uint64(explorationSeq), eventTime(e.At)
		if !validLogEntry(e, false) {
			return EventPage{}, ErrUnavailable
		}
		out = append(out, e)
	}
	if rows.Err() != nil {
		return EventPage{}, ErrUnavailable
	}
	return w.page(base, out, uint64(first)), nil
}

// recoveredEventsCTE는 압축 뒤 revision 이력에 실제로 남은 사건만 한 번씩 센다. 값이 같은 줄이 한 판 안에서
// 여러 번 나타났다면 그 판에서 본 최대 개수까지 남긴다. 최초로 보인 판·판 안 순서가 안정적인 복원 순번이다.
const recoveredEventsCTE = `WITH raw AS (
 SELECT e.revision, x.value, x.ord FROM diagnosis_workflow_events e
 JOIN diagnosis_workflows w ON w.job_id=e.job_id AND w.owner_ref=$2
 CROSS JOIN LATERAL jsonb_array_elements(CASE WHEN jsonb_typeof(e.record->'snapshot'->'events')='array' THEN e.record->'snapshot'->'events' ELSE '[]'::jsonb END) WITH ORDINALITY AS x(value, ord)
 WHERE e.job_id=$1),
numbered AS (SELECT revision, ord, value, row_number() OVER (PARTITION BY revision, value ORDER BY ord) AS k FROM raw),
distinct_events AS (SELECT DISTINCT ON (value, k) value, revision, ord FROM numbered ORDER BY value, k, revision, ord),
ordered AS (SELECT value, revision, ord, row_number() OVER (ORDER BY revision, ord) AS seq FROM distinct_events)
`

// readRecoveredEvents는 원장 없는 회차에서 판마다 저장한 기록에 실제로 남은 사건만 읽는다. 복원 가능한 줄이
// 많아도 가장 최근 쪽부터 DB 커서로 읽어, 앞쪽 임의 개수 제한 때문에 최근 줄이 사라지지 않게 한다.
func readRecoveredEvents(ctx context.Context, tx *sql.Tx, owner, id string, base EventPage, binding string, q EventQuery) (EventPage, error) {
	var installed bool
	if tx.QueryRowContext(ctx, `SELECT to_regclass('public.diagnosis_workflow_log_entries') IS NOT NULL`).Scan(&installed) != nil {
		return EventPage{}, ErrUnavailable
	}
	base.HistoryState, base.HistoryReason = HistoryPartial, HistoryLegacyRun
	if !installed {
		base.HistoryReason = HistoryLedgerNotInstalled
	}
	var total int64
	if tx.QueryRowContext(ctx, recoveredEventsCTE+`SELECT count(*) FROM ordered`, id, owner).Scan(&total) != nil || total < 0 {
		return EventPage{}, ErrUnavailable
	}
	w, err := resolveEventQuery(q, binding, true, uint64(total), uint64(total))
	if err != nil {
		return EventPage{}, err
	}
	comparison, order := "<", "DESC"
	bound := int64(1<<63 - 1)
	if w.direction == eventsBefore {
		bound = int64(w.anchor)
	} else if w.direction == eventsAfter {
		comparison, order, bound = ">", "ASC", int64(w.anchor)
	}
	rows, err := tx.QueryContext(ctx, recoveredEventsCTE+`SELECT value::text, revision, ord, seq FROM ordered WHERE seq `+comparison+` $3 ORDER BY seq `+order+` LIMIT $4`, id, owner, bound, w.limit)
	if err != nil {
		return EventPage{}, ErrUnavailable
	}
	defer rows.Close()
	out := make([]LogEntry, 0, w.limit)
	for rows.Next() {
		var raw string
		var revision, ord, seq int64
		var e Event
		if rows.Scan(&raw, &revision, &ord, &seq) != nil || revision <= 0 || ord <= 0 || seq <= 0 || json.Unmarshal([]byte(raw), &e) != nil {
			return EventPage{}, ErrUnavailable
		}
		e.Seq = uint64(seq)
		e.At = eventTime(e.At)
		entry := LogEntry{Event: e, Revision: uint64(revision)}
		if !validLogEntry(entry, true) {
			return EventPage{}, ErrUnavailable
		}
		out = append(out, entry)
	}
	if rows.Err() != nil {
		return EventPage{}, ErrUnavailable
	}
	first := uint64(0)
	if total > 0 {
		first = 1
	}
	return w.page(base, out, first), nil
}

// Display는 workflow가 결속한 실제 task에서 제한된 계획·활동만 조회한다.
// 도구 입력/원문 detail/자격값은 공개 projection으로 복사하지 않는다.
func (p Postgres) Display(ctx context.Context, owner, id string) ([]Plan, []Activity, error) {
	plans := []Plan{}
	activities := []Activity{}
	rows, err := p.DB.QueryContext(ctx, `SELECT n.id,n.state,COALESCE(n.payload->>'summary',n.payload->>'description',n.payload->>'title','설명 미제공') FROM diagnosis_workflows w JOIN tasks t ON t.id=w.task_id JOIN exploration_nodes n ON n.exploration_id=t.exploration_id WHERE w.job_id=$1 AND w.owner_ref=$2 AND n.kind='intent' ORDER BY n.id LIMIT 20`, id, owner)
	if err != nil {
		return nil, nil, ErrUnavailable
	}
	for rows.Next() {
		var v Plan
		if rows.Scan(&v.ID, &v.State, &v.Title) != nil {
			rows.Close()
			return nil, nil, ErrUnavailable
		}
		v.Title = displayText(v.Title, 240)
		plans = append(plans, v)
	}
	if rows.Err() != nil {
		rows.Close()
		return nil, nil, ErrUnavailable
	}
	rows.Close()
	rows, err = p.DB.QueryContext(ctx, `SELECT a.id,a.created_at,COALESCE(a.worker,''),COALESCE(a.kind,''),COALESCE(a.tool,'') FROM diagnosis_workflows w JOIN tasks t ON t.id=w.task_id JOIN activity a ON a.exploration_id=t.exploration_id WHERE w.job_id=$1 AND w.owner_ref=$2 ORDER BY a.id DESC LIMIT 20`, id, owner)
	if err != nil {
		return nil, nil, ErrUnavailable
	}
	defer rows.Close()
	for rows.Next() {
		var v Activity
		var tool string
		if rows.Scan(&v.ID, &v.At, &v.Worker, &v.Kind, &tool) != nil {
			return nil, nil, ErrUnavailable
		}
		v.Worker = publicWorker(v.Worker)
		v.Kind, v.Summary = publicActivity(v.Kind, tool)
		activities = append(activities, v)
	}
	return plans, activities, rows.Err()
}

func displayText(raw string, limit int) string {
	// 활동 글은 가리지 않는다(절대규칙 2, 2026-11-26 DLP 폐기). 길이 · JSON 크기 상한만 건다.
	r := []rune(raw)
	if len(r) > limit {
		return string(r[:limit]) + "…"
	}
	out := string(r)
	for {
		encoded, _ := json.Marshal(out)
		if len(encoded) <= 512 || len(out) == 0 {
			return out
		}
		r = []rune(out)
		out = string(r[:len(r)-1])
	}
}

// Activity summaries can contain serialized tool input or output. Never publish them,
// even after pattern redaction: escaped JSON and credentials need not be recognizable.
func publicWorker(worker string) string {
	if worker == "planner" || worker == "goals" {
		return worker
	}
	if len(worker) > 5 && len(worker) <= 14 && worker[:5] == "work#" {
		if n, err := strconv.Atoi(worker[5:]); err == nil && n >= 0 && strconv.Itoa(n) == worker[5:] {
			return worker
		}
	}
	return "engine"
}
func publicActivity(kind, tool string) (string, string) {
	if tool != "" {
		switch tool {
		case "Bash", "add_intent", "set_goals", "submit_diagnostic_candidate", "graph_overview":
			return "tool", tool + " 도구 활동 기록 (원문 비공개)"
		}
		return "tool", "도구 활동 기록 (원문 비공개)"
	}
	switch kind {
	case "plan", "planner", "plan_start", "plan_end":
		return "plan", "Planner 계획 활동 기록"
	case "intent", "intent_done", "intent_start", "intent_finish":
		return "intent", "Worker 의도 상태 기록"
	case "text", "message", "assistant", "llm", "thought":
		return "model", "모델 메시지 기록 (원문 비공개)"
	default:
		return "event", "엔진 활동 기록 (원문 비공개)"
	}
}
