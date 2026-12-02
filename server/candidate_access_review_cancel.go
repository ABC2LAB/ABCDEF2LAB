package server

import (
	"context"
	"database/sql"
	"net/http"
	"strconv"

	"github.com/Autumn-27/artex/diagnosisprep"
)

// AccessReviewCancelOperation은 실행 중인 후속 검토의 실행 문맥을 끊으라는 준비 서비스 제품 명령이다(R3).
const AccessReviewCancelOperation = "access_review_cancel"

// cancelAccessReview는 사용자 선택형 접근통제 후속 검토(e3/v1)의 취소다(열린 결정 R3, 계약 selected-access-review §4-2). tx는 요청 행을
// 잠근 상태다(실행 시작 StartAccessReviewExecution과 같은 행 잠금으로 순서가 정해진다).
//   - 선택 대기(step 1 requested): 관리 API가 step 2 cancelled·user_cancelled로 바로 닫는다. 송신이 없고, 조건을 기다리거나 시작 직전인
//     예약 작업이 있으면 그 문맥도 끊는다(이미 step 2가 있어 실행 시작이 거절된다). 다시 고르려면 새 선택이 필요하다.
//   - 실행 중(step 2 running): 저장은 바꾸지 않고 준비 서비스에 그 요청의 실행 문맥을 끊으라고 보낸다. 실행 역할이 step 3
//     cancelled·user_cancelled로 마감한다. 이미 보내는 중이던 요청은 끝까지 가고, 결과 불명 요청을 다시 보내지 않는다.
//   - 이미 취소로 끝났으면 같은 응답(멱등), 그 밖의 종료(완료·실패·만료)는 취소할 수 없다.
//
// 취소는 판정이 아니다: 후보는 취약 의심으로 남고 보고서는 '판정 없이 끝남'으로 보인다.
func cancelAccessReview(ctx context.Context, w http.ResponseWriter, tx *sql.Tx, endpoint diagnosisprep.Endpoint, owner string, requestID int64,
	digest, planDigest string, step int, state string) {
	if planDigest != "" && planDigest != digest {
		candidateVerificationError(w, 409, "verification_plan_changed")
		return
	}
	id := strconv.FormatInt(requestID, 10)
	runtimeCancel := func() (string, bool) {
		command := diagnosisprep.Request{Version: diagnosisprep.Version, RequestID: "access-review-cancel", Command: diagnosisprep.ProductControl,
			Principal: owner, Product: &diagnosisprep.ProductRequest{Operation: AccessReviewCancelOperation, JobID: id, CommandKey: digest}}
		response, err := endpoint.Call(ctx, command)
		if err != nil || diagnosisprep.ValidateResponse(command, response) != nil || response.Error != "" || response.Product == nil || response.Product.Reason == "" {
			return "", false
		}
		return response.Product.Reason, true
	}
	switch {
	case step == 1 && state == "requested":
		if _, err := tx.ExecContext(ctx, `INSERT INTO diagnostic_candidate_verification_events(request_id,step,process_state,reason,sources,sources_digest,rule_version) VALUES($1,2,'cancelled',$2,'[]'::json,$3,$4)`,
			requestID, AccessReviewReasonUserCancelled, emptyAccessReviewSourcesDigest, accessReviewRuleVersion); err != nil || tx.Commit() != nil {
			candidateVerificationError(w, 503, "verification_storage_unavailable")
			return
		}
		// 예약 작업이 없으면 준비 서비스는 할 일이 없다. 저장이 먼저 닫혔으므로 이 호출이 실패해도 송신은 열리지 않는다.
		_, _ = runtimeCancel()
		writeJSON(w, 200, map[string]string{"request_id": id, "process_state": "cancelled"})
	case step == 2 && state == "running":
		if tx.Commit() != nil {
			candidateVerificationError(w, 503, "verification_storage_unavailable")
			return
		}
		reason, ok := runtimeCancel()
		if !ok {
			candidateVerificationError(w, 503, "verification_cancel_unavailable")
			return
		}
		if reason == "not_cancellable" {
			candidateVerificationError(w, 409, "verification_cancel_unavailable")
			return
		}
		if reason != "cancelling" && reason != "cancelled" {
			candidateVerificationError(w, 503, "verification_cancel_unavailable")
			return
		}
		writeJSON(w, 200, map[string]string{"request_id": id, "process_state": reason})
	case state == "cancelled":
		if tx.Commit() != nil {
			candidateVerificationError(w, 503, "verification_storage_unavailable")
			return
		}
		writeJSON(w, 200, map[string]string{"request_id": id, "process_state": "cancelled"})
	default:
		candidateVerificationError(w, 409, "verification_cancel_unavailable")
	}
}
