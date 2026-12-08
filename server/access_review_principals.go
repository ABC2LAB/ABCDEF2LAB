package server

import (
	"context"
	"database/sql"
	"errors"

	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/report"
)

// 후속 회차 지도·판정 목록의 소유·교차 주체(결정안 §1). 읽기 기반 비교가 원본 관찰 방향으로 돌았으면 그 회차 판정의 교차 쪽은
// 동결 선언의 소유 계정이다. 지도·목록은 주체 라벨을 동결본에서만 읽으므로, 같은 읽기 transaction에서 그 task의 실행 기록 방향을
// 읽어 선언 digest와 라벨 짝을 맞춘다. 축(종류·공유·확정 가능)과 진위 확인은 동결본 그대로이고, 기록이 동결본과 맞지 않으면 보이지 않는다.

// accessReviewPrincipals는 한 후속 task의 실행 기록 비교 방향이다. present가 거짓이면 기록이 없다(후속 검토 task가 아님·기능 수준·
// 이 칸이 생기기 전 실행) — 동결본 라벨 그대로다.
type accessReviewPrincipals struct {
	present, broken         bool
	direction, owner, cross string
	declarationDigest       string
}

func loadAccessReviewPrincipals(ctx context.Context, q reportReadQuery, taskID int64) (accessReviewPrincipals, error) {
	var c accessReviewDirectionColumns
	var digest string
	err := q.QueryRowContext(ctx, `SELECT read_direction,owner_account_label,cross_account_label,declaration_digest
FROM diagnostic_candidate_access_review_executions WHERE followup_task_id=$1`, taskID).Scan(&c.direction, &c.owner, &c.cross, &digest)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return accessReviewPrincipals{}, nil
	case err != nil:
		return accessReviewPrincipals{}, err
	case !c.consistent():
		return accessReviewPrincipals{broken: true}, nil
	case !c.direction.Valid:
		return accessReviewPrincipals{}, nil
	}
	return accessReviewPrincipals{present: true, direction: c.direction.String, owner: c.owner.String, cross: c.cross.String,
		declarationDigest: digest}, nil
}

// apply는 동결본 라벨 짝을 실행 기록 방향에 맞춘 사본을 돌려준다. 관찰 방향만 짝을 뒤집을 수 있고, 기록의 선언 digest나 라벨 짝이
// 동결본과 맞지 않으면 거짓이다(무결성 실패). 동결본이 없거나 읽지 못했으면 지금처럼 부르는 쪽 검사에 맡긴다.
func (p accessReviewPrincipals) apply(src *diagnosisprep.ProductPolicySource) (*diagnosisprep.ProductPolicySource, bool) {
	if p.broken {
		return src, false
	}
	if !p.present || src == nil || !src.Present {
		return src, true
	}
	if src.SHA256 != p.declarationDigest {
		return src, false
	}
	switch {
	case src.OwnerAccountLabel == p.owner && src.CrossAccountLabel == p.cross:
		return src, true
	case p.direction == report.AccessReadDirectionObservation && src.OwnerAccountLabel == p.cross && src.CrossAccountLabel == p.owner:
		swapped := *src
		swapped.OwnerAccountLabel, swapped.CrossAccountLabel = p.owner, p.cross
		return &swapped, true
	}
	return src, false
}

// AccessReviewDirection은 후속 검토 실행 하나가 비교한 계정 방향 기록이다. 이행점검이 읽기 기반으로 확정된 후보를 다시 볼 때
// 같은 방향·같은 계정으로 조회하려고 읽는다(결정안 docs/remediation-followup-read-based-decision.md §3-1).
type AccessReviewDirection struct {
	Direction, OwnerLabel, CrossLabel string
	// DeclarationDigest는 그 실행이 동결한 선언의 digest다.
	DeclarationDigest string
}

// ReadAccessReviewDirection은 후속 task의 실행 행에서 비교 방향 기록을 읽는다. 행이 없거나 방향 칸이 비었으면(후속 검토 task가
// 아님·기능 수준·이 칸이 생기기 전 실행) found가 거짓이다. 칸이 일부만 있는 행은 무결성 실패라 오류다.
func ReadAccessReviewDirection(ctx context.Context, pool *sql.DB, followupTaskID int64) (AccessReviewDirection, bool, error) {
	if ctx == nil || pool == nil || followupTaskID <= 0 {
		return AccessReviewDirection{}, false, ErrAccessReviewDirection
	}
	p, err := loadAccessReviewPrincipals(ctx, pool, followupTaskID)
	if err != nil {
		return AccessReviewDirection{}, false, err
	}
	return p.readDirection()
}

// readDirection은 읽은 실행 기록을 이행점검 준비가 쓰는 방향 기록으로 옮긴다. 칸이 일부만 있는 행은 저장소 CHECK가 막지만,
// 그런 행이 읽히면 "기록 없음"으로 넘기지 않고 오류로 돌려준다.
func (p accessReviewPrincipals) readDirection() (AccessReviewDirection, bool, error) {
	if p.broken {
		return AccessReviewDirection{}, false, ErrAccessReviewDirection
	}
	if !p.present {
		return AccessReviewDirection{}, false, nil
	}
	return AccessReviewDirection{Direction: p.direction, OwnerLabel: p.owner, CrossLabel: p.cross, DeclarationDigest: p.declarationDigest}, true, nil
}

// ErrAccessReviewDirection은 후속 검토 실행 행의 비교 방향 기록을 믿을 수 없을 때다(칸이 일부만 있음, 잘못된 인자).
var ErrAccessReviewDirection = errors.New("access_review_direction_invalid")
