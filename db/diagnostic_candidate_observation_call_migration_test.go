package db

import (
	"testing"
)

// 작업 73 D5: 기존 설치의 UNIQUE(task_id, run_ref, call_ref)(자동 이름이 63자에서 잘림)를 스키마 재적용이 정의로 찾아 지우고,
// (호출, 결속 후보) 고유 인덱스를 둔다. 두 번 적용해도 같다.
func TestCandidateObservationCallConstraintUpgrade(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v)", err)
	}
	defer d.Close()
	tx, err := d.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	// 다른 시험이 같은 호출에 후보별 행을 남겼을 수 있어 옛 제약을 걸기 전에 비운다(트랜잭션째 되돌림).
	if _, err := tx.Exec(`DELETE FROM diagnostic_candidate_observations_v2;
	ALTER TABLE diagnostic_candidate_observations_v2 ADD UNIQUE (task_id, run_ref, call_ref)`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := tx.Exec(candidateVerificationSchemaSQL + "\n" + candidateSessionSchemaSQL); err != nil {
			t.Fatalf("schema application %d: %v", i+1, err)
		}
		var oldCount, indexCount int
		if err := tx.QueryRow(`SELECT count(*) FROM pg_constraint WHERE conrelid='diagnostic_candidate_observations_v2'::regclass
			AND contype='u' AND pg_get_constraintdef(oid)='UNIQUE (task_id, run_ref, call_ref)'`).Scan(&oldCount); err != nil {
			t.Fatal(err)
		}
		if err := tx.QueryRow(`SELECT count(*) FROM pg_indexes WHERE tablename='diagnostic_candidate_observations_v2'
			AND indexname='diagnostic_candidate_observations_call_candidate_key'`).Scan(&indexCount); err != nil {
			t.Fatal(err)
		}
		if oldCount != 0 || indexCount != 1 {
			t.Fatalf("schema application %d: old call constraints=%d call-candidate index=%d", i+1, oldCount, indexCount)
		}
	}
}
