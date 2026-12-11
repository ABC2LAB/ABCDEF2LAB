package server

import (
	"strings"
	"testing"

	"github.com/Autumn-27/artex/candidateverify"
)

// 저장 관찰은 후보당 하나다(작업 73 D5): 한 호출에 서로 다른 후보의 고른 행은 여럿 둘 수 있지만, 고르지 않은 행과 섞이거나 같은
// 후보에 행이 둘이면 읽기가 기록을 믿지 않는다.
func TestObservationCallGroups(t *testing.T) {
	row := func(call, pick string, candidate int64) candidateverify.StoredObservationV2 {
		r := candidateverify.StoredObservationV2{Revision: 2, EvidencePick: pick, EvidenceCandidateID: candidate}
		r.Source.CallRef = call
		return r
	}
	picked := func(call string, candidate int64) candidateverify.StoredObservationV2 {
		return row(call, candidateverify.EvidencePickPair, candidate)
	}
	unpicked := func(call string) candidateverify.StoredObservationV2 { return row(call, "", 0) }
	passive := unpicked("call-p")
	passive.Revision = 1
	oldPicked := picked("call-o", 9)
	oldPicked.Revision = 1
	for name, tc := range map[string]struct {
		rows []candidateverify.StoredObservationV2
		ok   bool
	}{
		"one unpicked row per call":           {rows: []candidateverify.StoredObservationV2{unpicked("call-1"), unpicked("call-2"), passive}, ok: true},
		"picked rows of different candidates": {rows: []candidateverify.StoredObservationV2{picked("call-1", 7), picked("call-1", 8), picked("call-2", 7)}, ok: true},
		"two unpicked rows in a call":         {rows: []candidateverify.StoredObservationV2{unpicked("call-1"), unpicked("call-1")}},
		"unpicked then picked":                {rows: []candidateverify.StoredObservationV2{unpicked("call-1"), picked("call-1", 7)}},
		"picked then unpicked":                {rows: []candidateverify.StoredObservationV2{picked("call-1", 7), unpicked("call-1")}},
		"same candidate twice in a call":      {rows: []candidateverify.StoredObservationV2{picked("call-1", 7), picked("call-1", 7)}},
		"picked row without candidate":        {rows: []candidateverify.StoredObservationV2{picked("call-1", 0)}},
		"picked row of an older revision":     {rows: []candidateverify.StoredObservationV2{oldPicked}},
	} {
		groups, ok := observationCallGroups{}, true
		for _, r := range tc.rows {
			ok = ok && groups.add(r)
		}
		if ok != tc.ok {
			t.Errorf("%s: add=%v, want %v", name, ok, tc.ok)
		}
	}
}

// DB 제약(db/diagnostic_candidate_verification.sql): 옛 UNIQUE(task_id, run_ref, call_ref)를 정의로 찾아 지우고, (호출, 결속 후보)와
// 시도마다 한 행만 받는다.
func TestCandidateObservationRowConstraintsPostgres(t *testing.T) {
	s, finding, _ := trafficEvidenceServer(t)
	stored, err := s.m.pg.GetFinding(finding.FindingID)
	if err != nil || stored.TaskID == nil {
		t.Fatal(err)
	}
	taskID := *stored.TaskID
	var oldConstraints int
	if err := s.m.pg.DB.QueryRowContext(t.Context(), `SELECT count(*) FROM pg_constraint WHERE conrelid='diagnostic_candidate_observations_v2'::regclass
AND contype='u' AND pg_get_constraintdef(oid)='UNIQUE (task_id, run_ref, call_ref)'`).Scan(&oldConstraints); err != nil || oldConstraints != 0 {
		t.Fatalf("옛 호출 고유 제약 %d개 err=%v", oldConstraints, err)
	}
	insert := func(call, attempt, source string) error {
		_, err := s.m.pg.DB.ExecContext(t.Context(), `INSERT INTO diagnostic_candidate_observations_v2(task_id,run_ref,call_ref,attempt_ref,source,source_digest)
VALUES($1,'run-rows',$2,$3,$4::jsonb,$5)`, taskID, call, attempt, source, strings.Repeat("0", 64))
		return err
	}
	for _, tc := range []struct {
		name, call, attempt, source string
		ok                          bool
	}{
		{"first picked row", "call-1", "a1", `{"evidence_candidate_id":7}`, true},
		{"second candidate in the same call", "call-1", "a2", `{"evidence_candidate_id":8}`, true},
		{"same candidate again", "call-1", "a3", `{"evidence_candidate_id":8}`, false},
		{"unpicked row", "call-2", "a4", `{}`, true},
		{"second unpicked row in the call", "call-2", "a5", `{}`, false},
		{"same attempt in another call", "call-3", "a1", `{}`, false},
	} {
		if err := insert(tc.call, tc.attempt, tc.source); (err == nil) != tc.ok {
			t.Fatalf("%s: err=%v, want ok=%v", tc.name, err, tc.ok)
		}
	}
}
