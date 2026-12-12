package server

import (
	"context"
	"database/sql"
	"fmt"
	"log"

	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/report"
)

// attachCandidateOriginalRequests는 끝난 사용자 선택형 회차의 후보 항목에 저장 원본 관찰 하나의 메서드·경로를 붙인다. 후속 검토의
// 정책 확인(ReadCandidateAccessObservation)과 같은 규칙으로 고른다: 요청 한 건 호출의 관찰이거나, 요청 여러 건 호출에서 그 후보가
// 고른 관찰이다. 관찰이 없거나 둘이거나 경로가 기록되지 않았으면(질의가 붙은 요청) 비워 둔다 — 호출의 다른 요청으로 채우지 않는다.
// 표시일 뿐이라 저장 관찰을 읽지 못해도 보고서를 막지 않고 칸만 비운다.
func attachCandidateOriginalRequests(ctx context.Context, tx *sql.Tx, taskID int64, candidates []db.DiagnosticReportCandidate, out *report.DiagnosticReport) {
	run := out.Run
	if run == nil || run.VerificationVersion != diagnosisVerificationSelected || run.State != report.DiagnosticRunCompleted || !run.VerificationObservationsStored {
		return
	}
	observations, err := readCandidateObservations(ctx, tx, taskID, run.RunRef)
	if err != nil || len(observations) != run.VerificationObservationsCount {
		log.Printf("diagnostic report original requests unavailable: task=%d reason=stored_observations_unreadable", taskID)
		return
	}
	digest, err := candidateObservationsDigest(observations)
	if err != nil || digest != run.VerificationObservationsDigest {
		log.Printf("diagnostic report original requests unavailable: task=%d reason=stored_observations_digest_mismatch", taskID)
		return
	}
	type originalRequest struct{ request, pickReason string }
	requests := make(map[string]originalRequest, len(candidates))
	for _, row := range candidates {
		c := row.Candidate
		if row.Unavailable || c.RunRef != run.RunRef {
			continue
		}
		objectLevel, found := candidateObjectLevel(c), originalRequest{}
		matched, ambiguous := false, false
		for i := range observations {
			if !candidateverify.CandidateOwnsStoredObservation(c, observations[i], objectLevel) {
				continue
			}
			if matched {
				// 같은 호출의 관찰이 둘이면 어느 쪽이 후보의 근거인지 모른다.
				ambiguous = true
				break
			}
			matched = true
			o := observations[i].Source.Observation
			if o.Method != "" && o.RequestPath != "" {
				found.request = o.Method + " " + o.RequestPath
			}
			found.pickReason = anonymousClaimPickReason(observations[i].EvidencePick)
		}
		if matched && !ambiguous && (found.request != "" || found.pickReason != "") {
			requests[fmt.Sprintf("candidate-%d", c.ID)] = found
		}
	}
	for i := range out.Entries {
		if out.Entries[i].Kind == "candidate" {
			original := requests[out.Entries[i].ID]
			out.Entries[i].OriginalRequest = original.request
			out.Entries[i].OriginalPickReason = original.pickReason
		}
	}
}

func anonymousClaimPickReason(by string) string {
	switch by {
	case candidateverify.EvidencePickAnonymousClaimPair:
		return "세션 없는 시도를 지목한 후보라 같은 호출의 교차 계정 짝을 원본으로 골랐습니다."
	case candidateverify.EvidencePickAnonymousClaimPairRepeat:
		return "세션 없는 시도를 지목한 후보라 같은 호출에서 반복된 교차 계정 짝의 첫 요청을 원본으로 골랐습니다."
	case candidateverify.EvidencePickAnonymousClaimRequest:
		return "세션 없는 시도를 지목한 후보라 같은 호출의 선언 객체 경로에 맞는 귀속 요청을 원본으로 골랐습니다."
	}
	return ""
}
