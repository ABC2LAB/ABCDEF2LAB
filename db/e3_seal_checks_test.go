package db

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/oracle"
)

func sealRecordFor(taskID int64) SealCheckRecord {
	return SealCheckRecord{TaskID: taskID, RunRef: "product-run-seal",
		Head:   ProductCheckpoint{JournalID: "journal-synthetic", Sequence: 20, MAC: strings.Repeat("e", 64)},
		Limit:  sealTestLimit,
		Checks: []SealCheck{{Sequence: 12, MAC: strings.Repeat("c", 64), Included: true}, {Sequence: 15, MAC: strings.Repeat("d", 64), Included: false}}}
}

// 봉인 확인 기록은 회차마다 한 번만 INSERT하고 바꾸지 않는다(E1 계약 §6). 같은 기록을 다시 쓰면 그대로, 다른 기록이면 거부한다.
func TestRecordSealCheck(t *testing.T) {
	d := e3TestDB(t)
	f := e3FixtureFor(t, d, oracle.Allowed, true)
	if _, ok, err := d.SealCheck(t.Context(), f.taskID, "product-run-seal"); ok || err != nil {
		t.Fatal("기록 전", ok, err)
	}
	rec := sealRecordFor(f.taskID)
	if err := d.RecordSealCheck(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	got, ok, err := d.SealCheck(t.Context(), f.taskID, rec.RunRef)
	if err != nil || !ok || got.Head != rec.Head || !equalSealChecks(got.Checks, rec.Checks) || got.RecordedAt.IsZero() {
		t.Fatalf("읽기: %+v %v %v", got, ok, err)
	}
	if err := d.RecordSealCheck(t.Context(), rec); err != nil {
		t.Fatal("같은 기록 다시 쓰기", err)
	}
	changed := sealRecordFor(f.taskID)
	changed.Checks[1].Included = true
	if err := d.RecordSealCheck(t.Context(), changed); !errors.Is(err, ErrSealCheckInput) {
		t.Fatal("다른 기록으로 바꿈", err)
	}
	if got, _, _ := d.SealCheck(t.Context(), f.taskID, rec.RunRef); got.Checks[1].Included {
		t.Fatal("기록이 바뀜")
	}
	for name, stmt := range map[string]string{
		"update":   `UPDATE e3_seal_checks SET head_sequence=21 WHERE task_id=$1`,
		"delete":   `DELETE FROM e3_seal_checks WHERE task_id=$1`,
		"truncate": `TRUNCATE e3_seal_checks`,
	} {
		args := []any{f.taskID}
		if name == "truncate" {
			args = nil
		}
		if _, err := d.ExecContext(t.Context(), stmt, args...); err == nil || !strings.Contains(err.Error(), "e3_immutable_record") {
			t.Fatalf("%s가 막히지 않음: %v", name, err)
		}
	}
}

func TestRecordSealCheckRejectsInvalid(t *testing.T) {
	d := e3TestDB(t)
	f := e3FixtureFor(t, d, oracle.Allowed, true)
	for name, mutate := range map[string]func(*SealCheckRecord){
		"no task":            func(r *SealCheckRecord) { r.TaskID = 0 },
		"bad run":            func(r *SealCheckRecord) { r.RunRef = "../run" },
		"bad journal":        func(r *SealCheckRecord) { r.Head.JournalID = "" },
		"upper head mac":     func(r *SealCheckRecord) { r.Head.MAC = strings.Repeat("E", 64) },
		"nil checks":         func(r *SealCheckRecord) { r.Checks = nil },
		"zero check":         func(r *SealCheckRecord) { r.Checks[0].Sequence = 0 },
		"bad check mac":      func(r *SealCheckRecord) { r.Checks[0].MAC = "x" },
		"included past head": func(r *SealCheckRecord) { r.Checks[0].Sequence = 21 },
		"duplicate check":    func(r *SealCheckRecord) { r.Checks[1].Sequence = r.Checks[0].Sequence },
		"no limit":           func(r *SealCheckRecord) { r.Limit = 0 },
		"negative limit":     func(r *SealCheckRecord) { r.Limit = -1 },
		"limit over max":     func(r *SealCheckRecord) { r.Limit = MaxSealCheckLimit + 1 },
		"too many": func(r *SealCheckRecord) {
			r.Checks = make([]SealCheck, sealTestLimit+1)
			for i := range r.Checks {
				r.Checks[i] = SealCheck{Sequence: uint64(i + 1), MAC: strings.Repeat("c", 64)}
			}
		},
	} {
		rec := sealRecordFor(f.taskID)
		mutate(&rec)
		if err := d.RecordSealCheck(t.Context(), rec); !errors.Is(err, ErrSealCheckInput) {
			t.Fatalf("%s 받음: %v", name, err)
		}
	}
	// 포함되지 않은 체크포인트는 봉인 head보다 뒤여도 기록할 수 있다(다른 분기).
	rec := sealRecordFor(f.taskID)
	rec.Checks = []SealCheck{{Sequence: 30, MAC: strings.Repeat("c", 64), Included: false}}
	if err := d.RecordSealCheck(t.Context(), rec); err != nil {
		t.Fatal(err)
	}
	// 저장된 기록이 계약 모양이 아니면(위조) 읽을 때 따로 알린다.
	tx, err := d.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(t.Context(), `SET LOCAL session_replication_role=replica`); err != nil {
		t.Fatal(err)
	}
	for _, forged := range []string{`[{"sequence":0,"mac":"x","included":true}]`, `[{"sequence":3,"mac":"` + strings.Repeat("c", 64) + `","included":true,"extra":1}]`} {
		if _, err := tx.ExecContext(t.Context(), `UPDATE e3_seal_checks SET checks=$2::jsonb WHERE task_id=$1`, f.taskID, forged); err != nil {
			t.Fatal(err)
		}
		if _, ok, err := ReadSealCheck(t.Context(), tx, f.taskID, rec.RunRef); ok || !errors.Is(err, ErrSealCheckStored) {
			t.Fatalf("위조 기록 %s: %v %v", forged, ok, err)
		}
	}
}

// 상한 칸(check_limit)이 생기기 전 기록(NULL, 128개 이하)은 그대로 읽는다(상한 128). 새 기록은 회차 상한까지 받는다.
func TestSealCheckLimitPerRunAndLegacyRows(t *testing.T) {
	d := e3TestDB(t)
	f := e3FixtureFor(t, d, oracle.Allowed, true)
	checks := func(n int) string {
		out := make([]SealCheck, n)
		for i := range out {
			out[i] = SealCheck{Sequence: uint64(i + 1), MAC: strings.Repeat("c", 64), Included: true}
		}
		raw, err := json.Marshal(out)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	insert := func(run string, limit any, n int) {
		t.Helper()
		if _, err := d.ExecContext(t.Context(), `INSERT INTO e3_seal_checks(task_id,run_ref,journal_id,head_sequence,head_mac,check_limit,checks)
VALUES($1,$2,'journal-synthetic',2000,$3,$4,$5::jsonb)`, f.taskID, run, strings.Repeat("e", 64), limit, checks(n)); err != nil {
			t.Fatal(err)
		}
	}
	insert("legacy-128", nil, legacySealCheckLimit)
	insert("legacy-129", nil, legacySealCheckLimit+1)
	insert("limited-850", 872, 850)
	insert("limited-over", 10, 11)
	if got, ok, err := d.SealCheck(t.Context(), f.taskID, "legacy-128"); err != nil || !ok || got.Limit != 0 || len(got.Checks) != legacySealCheckLimit {
		t.Fatal("예전 기록 읽기", got.Limit, len(got.Checks), err)
	}
	if got, ok, err := d.SealCheck(t.Context(), f.taskID, "limited-850"); err != nil || !ok || got.Limit != 872 || len(got.Checks) != 850 {
		t.Fatal("상한 있는 기록 읽기", got.Limit, len(got.Checks), err)
	}
	for _, run := range []string{"legacy-129", "limited-over"} {
		if _, ok, err := d.SealCheck(t.Context(), f.taskID, run); ok || !errors.Is(err, ErrSealCheckStored) {
			t.Fatal("상한을 넘는 저장 기록을 읽음", run, err)
		}
	}
	if _, err := d.ExecContext(t.Context(), `INSERT INTO e3_seal_checks(task_id,run_ref,journal_id,head_sequence,head_mac,check_limit,checks)
VALUES($1,'limit-over-max','journal-synthetic',1,$2,4097,'[]'::jsonb)`, f.taskID, strings.Repeat("e", 64)); err == nil {
		t.Fatal("DB가 최대치를 넘는 상한을 받음")
	}
	rec := sealRecordFor(f.taskID)
	rec.RunRef, rec.Limit = "record-850", 872
	rec.Head.Sequence = 2000
	rec.Checks = nil
	for i := range 850 {
		rec.Checks = append(rec.Checks, SealCheck{Sequence: uint64(i + 1), MAC: strings.Repeat("d", 64), Included: i%2 == 0})
	}
	if err := d.RecordSealCheck(t.Context(), rec); err != nil {
		t.Fatal("850개 기록", err)
	}
	other := rec
	other.Limit = 900
	if err := d.RecordSealCheck(t.Context(), other); !errors.Is(err, ErrSealCheckInput) {
		t.Fatal("상한만 다른 기록으로 바꿈", err)
	}
}

// 근거 체크포인트가 없는 판정도 저장한다(manifest의 evidence_checkpoint는 null).
func TestRecordProductVerdictWithoutCheckpoint(t *testing.T) {
	d := e3TestDB(t)
	f := e3FixtureFor(t, d, oracle.Allowed, true)
	v := productVerdictFor(f.taskID, "product-run-nocp", "document", oracle.Undecidable)
	v.Checkpoint = nil
	out, err := d.RecordProductVerdict(t.Context(), v)
	if err != nil || !out.Created {
		t.Fatal(err)
	}
	var manifest string
	if err := d.QueryRowContext(t.Context(), `SELECT convert_from(canonical,'UTF8') FROM e3_evidence_manifests WHERE id=$1`, out.ManifestID).Scan(&manifest); err != nil {
		t.Fatal(err)
	}
	if manifest != `{"format":"e3-product-manifest/v2","run_ref":"product-run-nocp","evidence_checkpoint":null}` {
		t.Fatal("manifest", manifest)
	}
}

// sealTestLimit은 시험 회차의 근거 상한이다.
const sealTestLimit = 128
