package db

import (
	"encoding/json"
	"errors"
	"strings"
)

// 진단 시험 범위 기록(agent record_coverage)과 그 밖 유형 목표 확인(prove_goal)이 읽는 자료다(작업 54, 최민준 #1221 리뷰
// 2026-12-09). 작업 범위의 endpoint 자산과, 이 탐색에서 프로그램이 쓴 시험 범위 기록 fact를 돌려준다.

// ErrCoverageQueryLimit는 상한이 0 이하일 때다.
var ErrCoverageQueryLimit = errors.New("coverage_query_limit")

// EndpointAsset은 작업 범위(이 작업과 직접 연결된 원천 작업)의 endpoint 자산이다.
type EndpointAsset struct {
	ID     int64
	URL    string
	Method string
}

// TaskEndpointAssets는 작업 범위의 endpoint 자산을 id 순으로 최대 limit개 돌려준다. 더 있으면 truncated가 참이다.
// 범위는 list_untested_assets와 같은 정의(contextCoverageCTE)다.
func (s *AssetStore) TaskEndpointAssets(taskID int64, limit int) (out []EndpointAsset, truncated bool, err error) {
	if limit <= 0 {
		return nil, false, ErrCoverageQueryLimit
	}
	rows, err := s.db.Query(`WITH `+contextCoverageCTE+`
SELECT a.id, COALESCE(a.url,''), COALESCE(a.method,'') FROM target JOIN assets a ON a.id=target.id
WHERE target.type='endpoint' ORDER BY a.id LIMIT $2`, taskID, limit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	for rows.Next() {
		var e EndpointAsset
		if err := rows.Scan(&e.ID, &e.URL, &e.Method); err != nil {
			return nil, false, err
		}
		e.Method = strings.ToUpper(strings.TrimSpace(e.Method))
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(out) > limit {
		return out[:limit], true, nil
	}
	return out, false, nil
}

// ListFactsWithPayloadKey는 이 탐색의 fact 가운데 payload에 key 칸이 있는 것을 오래된 순으로 최대 limit개 돌려준다. 더 있으면
// truncated가 참이다. key 칸은 프로그램이 쓰는 칸이어야 한다(모델이 쓰는 record_fact는 summary·detail·evidence·confidence만 쓴다).
func (s *ExplorationStore) ListFactsWithPayloadKey(key string, limit int) (out []*Node, truncated bool, err error) {
	if limit <= 0 || key == "" {
		return nil, false, ErrCoverageQueryLimit
	}
	rows, err := s.db.Query(`SELECT `+nodeCols+` FROM exploration_nodes
WHERE exploration_id=$1 AND kind=$2 AND payload ? $3 ORDER BY id LIMIT $4`, s.expID, KindFact, key, limit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out, err = scanNodes(rows)
	if err != nil {
		return nil, false, err
	}
	if len(out) > limit {
		return out[:limit], true, nil
	}
	return out, false, nil
}

// AbandonOpenGoalWithPayload는 AbandonOpenGoal처럼 열린(open) 목표 하나를 abandoned로 닫고 사유를 남기면서, payload의 칸 key를
// value(JSON)로 같은 UPDATE에서 쓴다(작업 54: 미결로 닫힌 그 밖 유형 목표의 "시험하지 못한 것" 목록). 닫기와 목록이 따로
// 저장되어 한쪽만 남지 않게 한다. 이미 met·abandoned면 바꾸지 않고 false다.
func (s *ExplorationStore) AbandonOpenGoalWithPayload(id int64, reason, key string, value []byte) (bool, error) {
	if key == "" || !json.Valid(value) {
		return false, ErrCoverageGoalPayload
	}
	res, err := s.db.Exec(`UPDATE exploration_nodes
SET state='abandoned', blocked_reason=NULLIF($3,''), payload=payload || jsonb_build_object($4::text, $5::jsonb), content_version=content_version+1, completed_at=now()
WHERE id=$1 AND exploration_id=$2 AND kind='goal' AND state='open'`, id, s.expID, reason, key, string(value))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// ErrCoverageGoalPayload는 미결 목표에 남길 칸 이름이 비었거나 값이 JSON이 아닐 때다.
var ErrCoverageGoalPayload = errors.New("coverage_goal_payload_invalid")
