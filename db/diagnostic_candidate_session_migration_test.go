package db

import (
	"database/sql"
	"strings"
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

// reviewRequestsChecks는 검토 표의 model_requests CHECK 정의를 돌려준다.
func reviewRequestsChecks(t *testing.T, tx *sql.Tx) []string {
	t.Helper()
	rows, err := tx.Query(`SELECT conname || ' ' || pg_get_constraintdef(oid) FROM pg_constraint
		WHERE conrelid='diagnostic_candidate_verification_reviews'::regclass AND contype='c' AND pg_get_constraintdef(oid) LIKE '%model_requests%'
		ORDER BY conname`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var def string
		if err := rows.Scan(&def); err != nil {
			t.Fatal(err)
		}
		out = append(out, def)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// 세션 검토 행 model_requests는 1~2다(429 뒤 한 번 다시 보내기, D-57 (가)). 옛 설치의 자동 이름 CHECK(model_requests = 1)는
// 스키마 재적용이 정의로 찾아 바꾸고, 두 번 적용해도 같은 CHECK 하나만 남는다. 새로 만든 표도 같은 CHECK다.
func TestCandidateSessionReviewRequestsConstraintUpgrade(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v)", err)
	}
	defer d.Close()
	const want = "candidate_review_model_requests_check CHECK ((model_requests = ANY (ARRAY[1, 2])))"
	t.Run("upgrade", func(t *testing.T) {
		tx, err := d.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		// 옛 CHECK는 NOT VALID로 둔다: 다시 쓰는 시험 DB에 다른 시험이 남긴 model_requests 2 행이 있어도 넣을 수 있게. 정의
		// 문자열은 옛 설치와 같고(뒤에 NOT VALID만 붙음), 마이그레이션은 정의로 찾는다.
		if _, err := tx.Exec(`DO $$
		DECLARE c record;
		BEGIN
			FOR c IN SELECT conname FROM pg_constraint
				WHERE conrelid='diagnostic_candidate_verification_reviews'::regclass
				  AND contype='c' AND pg_get_constraintdef(oid) LIKE '%model_requests%'
			LOOP
				EXECUTE format('ALTER TABLE diagnostic_candidate_verification_reviews DROP CONSTRAINT %I', c.conname);
			END LOOP;
		END $$;
		ALTER TABLE diagnostic_candidate_verification_reviews ADD CHECK (model_requests = 1) NOT VALID`); err != nil {
			t.Fatal(err)
		}
		if got := reviewRequestsChecks(t, tx); len(got) != 1 || !strings.Contains(got[0], "(model_requests = 1)") {
			t.Fatalf("old constraint not in place: %q", got)
		}
		for i := 0; i < 2; i++ {
			if _, err := tx.Exec(candidateVerificationSchemaSQL + "\n" + candidateSessionSchemaSQL); err != nil {
				t.Fatalf("schema application %d: %v", i+1, err)
			}
			if got := reviewRequestsChecks(t, tx); len(got) != 1 || got[0] != want {
				t.Fatalf("schema application %d: review model_requests checks %q", i+1, got)
			}
		}
	})
	t.Run("fresh_table", func(t *testing.T) {
		tx, err := d.BeginTx(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err := tx.Exec(`DROP TABLE diagnostic_candidate_verification_reviews CASCADE`); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(candidateVerificationSchemaSQL + "\n" + candidateSessionSchemaSQL); err != nil {
			t.Fatal(err)
		}
		if got := reviewRequestsChecks(t, tx); len(got) != 1 || got[0] != want {
			t.Fatalf("fresh table review model_requests checks %q", got)
		}
	})
}
