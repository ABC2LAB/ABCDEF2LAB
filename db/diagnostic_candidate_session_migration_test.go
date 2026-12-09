package db

import (
	"testing"
)

// 기존 설치의 63자에서 잘린 자동 CHECK를 실제 스키마 재적용으로 교체하고 다시 적용해 본다.
func TestCandidateSessionVerdictConstraintUpgrade(t *testing.T) {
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
	if _, err := tx.Exec(`DO $$
	DECLARE c record;
	BEGIN
		FOR c IN SELECT conname FROM pg_constraint
			WHERE conrelid='diagnostic_candidate_verification_verdicts'::regclass
			  AND contype='c' AND pg_get_constraintdef(oid) LIKE '%model_requests%'
		LOOP
			EXECUTE format('ALTER TABLE diagnostic_candidate_verification_verdicts DROP CONSTRAINT %I', c.conname);
		END LOOP;
	END $$;
	ALTER TABLE diagnostic_candidate_verification_verdicts ADD CHECK (model_requests = 1)`); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if _, err := tx.Exec(candidateVerificationSchemaSQL + "\n" + candidateSessionSchemaSQL); err != nil {
			t.Fatalf("schema application %d: %v", i+1, err)
		}
		var oldCount, newCount int
		if err := tx.QueryRow(`SELECT
			count(*) FILTER (WHERE pg_get_constraintdef(oid) LIKE '%model_requests = 1%'),
			count(*) FILTER (WHERE pg_get_constraintdef(oid) LIKE '%model_requests%')
			FROM pg_constraint WHERE conrelid='diagnostic_candidate_verification_verdicts'::regclass AND contype='c'`).
			Scan(&oldCount, &newCount); err != nil {
			t.Fatal(err)
		}
		if oldCount != 0 || newCount != 1 {
			t.Fatalf("schema application %d: old=%d model_requests checks=%d", i+1, oldCount, newCount)
		}
	}
}
