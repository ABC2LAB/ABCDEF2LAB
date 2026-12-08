package server

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/report"
)

// ErrCandidateAccessObservation은 후보나 그 종료 기록을 읽지 못했다는 뜻이다(저장소 장애·손상). 후보가 없으면 found가 거짓이다.
var ErrCandidateAccessObservation = errors.New("candidate access observation unavailable")

// CandidateAccessObservation은 접근통제 정책 확인(계약 access-policy-confirmation §2)이 쓰는 후보와 그 원본 관찰이다.
// Original은 끝난 selected 회차의 저장 관찰 가운데 후보 call_ref와 같은 호출의 관찰이다. 없거나 회차가 끝나지 않았거나 판이 다르면
// nil이다(범위를 지어내지 않는다). 응답 본문·자격·세션 값은 없다.
type CandidateAccessObservation struct {
	Candidate db.DiagnosticCandidate
	Original  *candidateverify.StoredObservationV2
	// RunCompleted는 원본 회차가 정상 완료로 저장됐는지다.
	RunCompleted bool
	// CrossAccountReferenceAbsent는 Original이 없는 까닭이 '그 호출에 다른 계정 객체를 가리킨 요청 없음'이라는 회차 끝 기록이다
	// (report.CandidateAssessment). Original이 있으면 늘 거짓이다.
	CrossAccountReferenceAbsent bool
}

// ReadCandidateAccessObservation은 작업의 후보 하나와 원본 관찰을 한 읽기 전용 snapshot에서 읽는다. 대상·모델 송신이 없다.
// 작업 소유권 검사는 부르는 쪽(준비 서비스 AuthorizeTask)이 한다.
func ReadCandidateAccessObservation(ctx context.Context, pool *sql.DB, taskID, candidateID int64) (CandidateAccessObservation, bool, error) {
	if pool == nil || taskID <= 0 || candidateID <= 0 {
		return CandidateAccessObservation{}, false, ErrCandidateAccessObservation
	}
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return CandidateAccessObservation{}, false, ErrCandidateAccessObservation
	}
	defer tx.Rollback()
	var exploration int64
	err = tx.QueryRowContext(ctx, `SELECT exploration_id FROM tasks WHERE id=$1 AND deleted_at IS NULL`, taskID).Scan(&exploration)
	if errors.Is(err, sql.ErrNoRows) {
		return CandidateAccessObservation{}, false, nil
	}
	if err != nil {
		return CandidateAccessObservation{}, false, ErrCandidateAccessObservation
	}
	candidate, found, err := db.ReadDiagnosticCandidate(ctx, tx, exploration, taskID, candidateID)
	if err != nil {
		return CandidateAccessObservation{}, false, ErrCandidateAccessObservation
	}
	if !found {
		return CandidateAccessObservation{}, false, nil
	}
	if candidate.Validate() != nil {
		return CandidateAccessObservation{}, false, ErrCandidateAccessObservation
	}
	out := CandidateAccessObservation{Candidate: candidate}
	run, err := readDiagnosticRun(ctx, tx, taskID)
	if err != nil {
		return CandidateAccessObservation{}, false, ErrCandidateAccessObservation
	}
	if run != nil && run.State == report.DiagnosticRunCompleted && run.RunRef == candidate.RunRef {
		// 회차 끝 기록의 '다른 계정 참조 없음'은 저장 관찰이 하나도 없는 회차에도 남는다(그 호출의 관찰은 원래 저장하지 않는다).
		for _, a := range run.CandidateAssessments {
			if a.CandidateID == candidate.ID && a.EvidenceDigest == candidate.EvidenceDigest {
				out.CrossAccountReferenceAbsent = a.CrossAccountReferenceAbsent
			}
		}
	}
	if run == nil || run.State != report.DiagnosticRunCompleted || run.RunRef != candidate.RunRef || !run.VerificationObservationsStored {
		return out, true, nil
	}
	out.RunCompleted = true
	observations, err := readCandidateObservations(ctx, tx, taskID, run.RunRef)
	if err != nil || len(observations) != run.VerificationObservationsCount {
		return CandidateAccessObservation{}, false, ErrCandidateAccessObservation
	}
	objectLevel := candidateObjectLevel(candidate)
	for i := range observations {
		// 요청이 여러 건인 호출에서 고른 관찰은 이 후보가 고른 것일 때만 원본이다(같은 호출의 다른 후보가 고른 시도를 물려받지 않음).
		if candidateverify.CandidateOwnsStoredObservation(candidate, observations[i], objectLevel) {
			if out.Original != nil {
				// 같은 호출의 관찰이 둘이면 어느 쪽이 후보의 근거인지 모른다.
				out.Original = nil
				break
			}
			o := observations[i]
			out.Original = &o
		}
	}
	if out.Original != nil {
		// 고른 관찰이 있으면 까닭 기록은 쓰지 않는다(기록이 어긋났으면 관찰 쪽이 맞다).
		out.CrossAccountReferenceAbsent = false
	}
	return out, true, tx.Commit()
}
