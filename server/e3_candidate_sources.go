package server

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
)

// E3CandidateSource는 확정 단계 입력(e3contract.Input.Candidates)으로 넘길 모델 후보 하나의 근거다(개발 계획 '모델 후보를 확정
// 단계에 넘기기', 계약 e3-product-confirmation-interface §9 후보 연결). 후보가 저장한 E② 관찰(신뢰 결과)에서 메서드·시도 ID만
// 꺼낸다 — 경로는 부르는 쪽이 같은 회차의 화면용 시도 기록에서 시도 ID로 찾는다. 후보 연결은 확정이 아니다(판정은 오라클만).
type E3CandidateSource struct {
	ID                int64
	VulnClass         string
	VerificationClaim string
	Name              string
	// AccessKind는 후보 도구의 종류 칸 값이다(없으면 빈 값).
	AccessKind string
	Method     string
	AttemptRef string
}

// Kind는 후보의 종류다(CandidateAccessPolicyKind: 종류 칸이 먼저, 칸이 없으면 유형 낱말). 확정 단계는 객체 수준 후보만 잇는다.
func (s E3CandidateSource) Kind() string {
	return CandidateAccessPolicyKind(db.DiagnosticCandidate{VulnClass: s.VulnClass, VerificationClaim: s.VerificationClaim, Name: s.Name, AccessKind: s.AccessKind})
}

// ErrE3CandidateSources는 후보 저장소를 읽지 못했다는 뜻이다. 확정 단계는 후보 없이(연결 없이) 진행한다.
var ErrE3CandidateSources = errors.New("e3 candidate sources unavailable")

// maxE3CandidateSources는 확정 단계가 한 회에 받는 후보 상한이다(후보 저장 상한보다 작다 — 연결은 후보마다 선언 종류만큼 비교).
const maxE3CandidateSources = 256

// E3CandidateSources는 이 회차(task·run)의 모델 후보 가운데 E② 관찰 하나로 남은 것의 메서드·시도 ID를 읽는다. 관찰이 없거나
// 여럿이거나 호출 참조가 어긋난 후보는 넣지 않는다(지어내지 않는다). 상한을 넘으면 앞에서부터 상한까지만 준다.
func (r *FirstDiagnosisHTTPRuntime) E3CandidateSources(ctx context.Context, taskID int64, runRef string) ([]E3CandidateSource, error) {
	if r == nil || r.server == nil || r.server.m == nil || r.server.m.pg == nil || taskID <= 0 || runRef == "" {
		return nil, ErrE3CandidateSources
	}
	var exploration int64
	if err := r.server.m.pg.QueryRowContext(ctx, `SELECT exploration_id FROM tasks WHERE id=$1 AND deleted_at IS NULL`, taskID).Scan(&exploration); err != nil {
		return nil, ErrE3CandidateSources
	}
	candidates, err := db.ListDiagnosticCandidatesQuery(ctx, r.server.m.pg.DB, exploration, taskID, runRef, maxE3CandidateSources)
	if err != nil {
		return nil, ErrE3CandidateSources
	}
	out := make([]E3CandidateSource, 0, len(candidates))
	for _, c := range candidates {
		if s, ok := e3CandidateSource(c); ok {
			out = append(out, s)
		}
	}
	return out, nil
}

func e3CandidateSource(c db.DiagnosticCandidate) (E3CandidateSource, bool) {
	var evidence struct {
		Trusted struct {
			Call e2proxy.CallResult `json:"call"`
		} `json:"trusted"`
	}
	// 저장소 읽기(decodeDiagnosticCandidate)가 후보 전체를 이미 검증했다. 여기서는 근거 digest와 관찰 모양만 다시 본다.
	if c.EvidenceDigest != db.DiagnosticEvidenceDigest(c.Evidence) || json.Unmarshal([]byte(c.Evidence), &evidence) != nil || evidence.Trusted.Call.CallRef != c.CallRef ||
		len(evidence.Trusted.Call.Observations) != 1 {
		return E3CandidateSource{}, false
	}
	o := evidence.Trusted.Call.Observations[0]
	if o.AttemptRef == "" || o.Method == "" || !o.ForwardAttempted {
		return E3CandidateSource{}, false
	}
	return E3CandidateSource{ID: c.ID, VulnClass: c.VulnClass, VerificationClaim: c.VerificationClaim, Name: c.Name, AccessKind: c.AccessKind,
		Method: o.Method, AttemptRef: o.AttemptRef}, true
}
