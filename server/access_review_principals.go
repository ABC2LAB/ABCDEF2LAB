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
	// swapped는 그 task의 읽기 기반 비교가 대상 응답의 소유자 칸을 보고 역할을 바꿨는지다. 참이면 owner·cross는 이미 뒤집은
	// 짝(실제로 비교한 짝)이다.
	swapped bool
}

// accessReviewRolesSwappedSQL은 실행 행(별칭 x)의 후속 task 제품 판정 중 읽기 기반 비교가 소유·교차 역할을 바꾼 판정이 있는지다
// (판정 정본 read_roles_swapped, 후보 162 민준 2026-12-09). 실행 행은 실행 시작 때의 방향·라벨이고 INSERT만 하므로, 실제로 비교한
// 짝은 이 값으로 뒤집어 읽는다(지도·판정 목록·이행점검 방향·보고서가 같은 식을 쓴다). 판정 표는 불변 트리거로 막혀 있다.
const accessReviewRolesSwappedSQL = `EXISTS(SELECT 1 FROM e3_verdict_issuances i JOIN e3_oracle_verdicts v ON v.id=i.verdict_id
WHERE i.task_id=x.followup_task_id AND i.source_kind='product' AND v.payload @> '{"read_roles_swapped":true}'::jsonb)`

func loadAccessReviewPrincipals(ctx context.Context, q reportReadQuery, taskID int64) (accessReviewPrincipals, error) {
	var c accessReviewDirectionColumns
	var digest string
	err := q.QueryRowContext(ctx, `SELECT x.read_direction,x.owner_account_label,x.cross_account_label,x.declaration_digest,`+
		accessReviewRolesSwappedSQL+`
FROM diagnostic_candidate_access_review_executions x WHERE x.followup_task_id=$1`, taskID).Scan(&c.direction, &c.owner, &c.cross, &digest, &c.swapped)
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
	owner, cross := c.labels()
	return accessReviewPrincipals{present: true, direction: c.direction.String, owner: owner, cross: cross,
		declarationDigest: digest, swapped: c.swapped}, nil
}

// apply는 동결본 라벨 짝을 실행 기록 방향에 맞춘 사본을 돌려준다. 관찰 방향이나 역할을 바꾼 비교만 짝을 뒤집을 수 있고, 기록의 선언 digest나 라벨 짝이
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
	case (p.direction == report.AccessReadDirectionObservation || p.swapped) && src.OwnerAccountLabel == p.cross && src.CrossAccountLabel == p.owner:
		swapped := *src
		swapped.OwnerAccountLabel, swapped.CrossAccountLabel = p.owner, p.cross
		return &swapped, true
	}
	return src, false
}

// AccessReviewDirection은 후속 검토 실행 하나가 비교한 계정 방향 기록이다. 이행점검이 읽기 기반으로 확정된 후보를 다시 볼 때
// 같은 방향·같은 계정으로 조회하려고 읽는다(결정안 docs/remediation-followup-read-based-decision.md §3-1).
type AccessReviewDirection struct {
	// OwnerLabel·CrossLabel은 실제로 비교한 짝이다(RolesSwapped면 실행 행 라벨을 뒤집은 값).
	Direction, OwnerLabel, CrossLabel string
	// DeclarationDigest는 그 실행이 동결한 선언의 digest다.
	DeclarationDigest string
	// RolesSwapped는 그 비교가 대상 응답의 소유자 칸을 보고 소유·교차 역할을 바꿨는지다(판정 정본 read_roles_swapped).
	RolesSwapped bool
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
	return AccessReviewDirection{Direction: p.direction, OwnerLabel: p.owner, CrossLabel: p.cross, DeclarationDigest: p.declarationDigest,
		RolesSwapped: p.swapped}, true, nil
}

// ErrAccessReviewDirection은 후속 검토 실행 행의 비교 방향 기록을 믿을 수 없을 때다(칸이 일부만 있음, 잘못된 인자).
var ErrAccessReviewDirection = errors.New("access_review_direction_invalid")
