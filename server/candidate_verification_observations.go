package server

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/Autumn-27/artex/candidateverify"
)

var errCandidateStoredObservations = errors.New("candidate stored observations invalid")

func candidateObservationsDigest(rows []candidateverify.StoredObservationV2) (string, error) {
	raw, err := json.Marshal(rows)
	if err != nil {
		return "", errCandidateStoredObservations
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// The finalized run record and these bounded projections commit together.
func storeCandidateObservations(ctx context.Context, tx *sql.Tx, taskID int64, runRef string, observations []candidateverify.StoredObservationV2) error {
	for _, observation := range observations {
		raw, err := json.Marshal(observation)
		if err != nil || len(raw) > 4096 {
			return errCandidateStoredObservations
		}
		sum := sha256.Sum256(raw)
		_, err = tx.ExecContext(ctx, `INSERT INTO diagnostic_candidate_observations_v2(task_id,run_ref,call_ref,attempt_ref,source,source_digest) VALUES($1,$2,$3,$4,$5::jsonb,$6)`,
			taskID, runRef, observation.Source.CallRef, observation.Source.Observation.AttemptRef, raw, hex.EncodeToString(sum[:]))
		if err != nil {
			return errCandidateStoredObservations
		}
	}
	return nil
}

func readCandidateObservations(ctx context.Context, tx *sql.Tx, taskID int64, runRef string) ([]candidateverify.StoredObservationV2, error) {
	rows, err := tx.QueryContext(ctx, `SELECT call_ref,attempt_ref,source,source_digest FROM diagnostic_candidate_observations_v2 WHERE task_id=$1 AND run_ref=$2 ORDER BY id LIMIT $3`, taskID, runRef, candidateverify.MaxStoredObservationsV2+1)
	if err != nil {
		return nil, errCandidateStoredObservations
	}
	defer rows.Close()
	out := make([]candidateverify.StoredObservationV2, 0)
	calls, seenAttempts := observationCallGroups{}, map[string]bool{}
	for rows.Next() {
		if len(out) >= candidateverify.MaxStoredObservationsV2 {
			return nil, errCandidateStoredObservations
		}
		var callRef, attemptRef, digest string
		var raw []byte
		if rows.Scan(&callRef, &attemptRef, &raw, &digest) != nil || len(raw) > 4096 {
			return nil, errCandidateStoredObservations
		}
		var observation candidateverify.StoredObservationV2
		if json.Unmarshal(raw, &observation) != nil || observation.Source.CallRef != callRef || observation.Source.Observation.AttemptRef != attemptRef ||
			observation.Source.TaskRef != strconv.FormatInt(taskID, 10) || observation.Source.RunRef != runRef || seenAttempts[attemptRef] {
			return nil, errCandidateStoredObservations
		}
		if !calls.add(observation) {
			return nil, errCandidateStoredObservations
		}
		if observation.Revision == 2 && !candidateverify.ValidSelectedStoredObservation(taskID, runRef, observation) {
			return nil, errCandidateStoredObservations
		}
		canonical, _ := json.Marshal(observation)
		sum := sha256.Sum256(canonical)
		if hex.EncodeToString(sum[:]) != digest {
			return nil, errCandidateStoredObservations
		}
		seenAttempts[attemptRef] = true
		out = append(out, observation)
	}
	if rows.Err() != nil {
		return nil, errCandidateStoredObservations
	}
	return out, nil
}

// observationCallGroups는 읽은 저장 행의 호출별 모양을 본다(작업 73 D5: 저장 관찰은 호출당 하나가 아니라 후보당 하나). 호출 하나에는
// 고르지 않은 행(EvidencePick 없음) 하나만 있거나, 서로 다른 후보에 결속된 고른 행(선택 후보 행, revision 2)들만 있다. 둘이 섞이거나
// 같은 후보에 행이 둘이면 어느 행이 그 후보의 원본인지 모르므로 기록을 믿지 않는다.
type observationCallGroups map[string]*observationCallRows

type observationCallRows struct {
	unpicked   bool
	candidates map[int64]bool
}

// add는 행 하나를 더하고, 위 모양을 지키면 참이다.
func (g observationCallGroups) add(row candidateverify.StoredObservationV2) bool {
	group := g[row.Source.CallRef]
	if group == nil {
		group = &observationCallRows{candidates: map[int64]bool{}}
		g[row.Source.CallRef] = group
	}
	picked := row.EvidencePick != ""
	if group.unpicked || !picked && len(group.candidates) > 0 ||
		picked && (row.Revision != 2 || row.EvidenceCandidateID <= 0 || group.candidates[row.EvidenceCandidateID]) {
		return false
	}
	if picked {
		group.candidates[row.EvidenceCandidateID] = true
	} else {
		group.unpicked = true
	}
	return true
}
