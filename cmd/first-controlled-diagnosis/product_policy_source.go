package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"

	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e3contract"
)

// policySource는 판정 상세·목록 조회(OD06, 제품 판정 목록 결정 2·3)가 제품 판정의 당시 정책 동결본을 대조할 때 쓰는 IPC다.
// 회차 소유는 기본 준비 서비스의 상태 조회(Principal·Job)로 확인하고, 동결본(runs/<job>/e3-declaration.json) 바이트의
// SHA-256과 그 동결본이 정한 계정 라벨 둘·종류 요약(이름·공유 여부·확정 가능 여부), 확정 단계 결과 파일
// (e3-confirmation.json)의 상태·사유·건너뛴 종류만 돌려준다. 원문·경로·본문 틀·표식 칸·판정은 내보내지 않는다. 동결본이
// 없으면(선언 없이 시작한 회차) present=false다.
func (e productPreparationEndpoint) policySource(ctx context.Context, r diagnosisprep.Request) (*diagnosisprep.ProductPolicySource, *diagnosisprep.ProductConfirmationState, error) {
	bound, err := e.base.Call(ctx, diagnosisprep.Request{Version: diagnosisprep.Version, RequestID: r.RequestID, Principal: r.Principal,
		Command: diagnosisprep.Status, JobID: r.Product.JobID})
	if err != nil {
		return nil, nil, errors.New("policy_source_unavailable")
	}
	jobID := ""
	if bound.Error == "" && bound.Job != nil && bound.Job.ID == r.Product.JobID {
		jobID = bound.Job.ID
	} else {
		// 사용자가 고른 후속 검토 회차는 기본 준비 서비스 작업 목록에 없다(실행 결속으로만 있다). 원래 작업 소유를 확인할 수 있을
		// 때만 그 회차 동결본을 읽는다(작업 16: 원래 작업 지도에서 후속 E③ 판정을 보인다).
		review, err := e.accessReviewPolicyJob(ctx, r)
		if err != nil {
			return nil, nil, err
		}
		jobID = review
	}
	source, err := readPolicySource(e.product.config.RunsDir, jobID)
	if err != nil {
		return nil, nil, errors.New("policy_source_unavailable")
	}
	return source, readConfirmationState(e.product.config.RunsDir, jobID), nil
}

// accessReviewJobPattern은 후속 검토 회차 job 모양이다(executeAccessReview가 "e3-review-<요청>-<원본 digest 16자>"로 만든다).
var accessReviewJobPattern = regexp.MustCompile(`^e3-review-([1-9][0-9]{0,18})-[0-9a-f]{16}$`)

// accessReviewPolicyJob은 후속 검토 job을 그 실행 결속(요청 ID·run_ref)으로 원래 작업에 잇고, 요청자가 원래 작업을 AuthorizeTask로
// 통과할 때만 그 job을 돌려준다. 모양이 아니거나 결속이 없거나 원래 작업 승인이 없으면 not_found다(있는지를 응답으로 가르지 않는다).
func (e productPreparationEndpoint) accessReviewPolicyJob(ctx context.Context, r diagnosisprep.Request) (string, error) {
	match := accessReviewJobPattern.FindStringSubmatch(r.Product.JobID)
	if match == nil {
		return "", errors.New("not_found")
	}
	requestID, err := strconv.ParseInt(match[1], 10, 64)
	if err != nil || requestID <= 0 || e.backend == nil {
		return "", errors.New("not_found")
	}
	pool, err := e.backend.candidateDatabase(ctx)
	if err != nil {
		return "", errors.New("policy_source_unavailable")
	}
	defer pool.Close()
	var sourceTask int64
	err = pool.QueryRowContext(ctx, `SELECT q.task_id FROM diagnostic_candidate_access_review_executions x
		JOIN diagnostic_candidate_verification_requests q ON q.id=x.request_id
		WHERE x.request_id=$1 AND x.run_ref=$2 AND q.method='e3/v1'`, requestID, "run-"+r.Product.JobID).Scan(&sourceTask)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("not_found")
	}
	if err != nil || sourceTask <= 0 {
		return "", errors.New("policy_source_unavailable")
	}
	owner := diagnosisprep.Request{Version: diagnosisprep.Version, RequestID: r.RequestID, Principal: r.Principal,
		Command: diagnosisprep.AuthorizeTask, TaskID: strconv.FormatInt(sourceTask, 10)}
	auth, err := e.base.Call(ctx, owner)
	if err != nil {
		return "", errors.New("policy_source_unavailable")
	}
	if diagnosisprep.ValidateResponse(owner, auth) != nil || auth.Authorized == nil || !*auth.Authorized || auth.Job == nil ||
		auth.Job.TaskID != owner.TaskID {
		return "", errors.New("not_found")
	}
	return r.Product.JobID, nil
}

// productE3ConfirmationMaxBytes는 확정 단계 결과 파일을 읽는 상한이다. 결과는 종류 16·후보 64·쓰기 기록으로 이보다 훨씬
// 작다. 넘으면 읽지 않고 unreadable이다.
const productE3ConfirmationMaxBytes = 1 << 20

// readConfirmationState는 확정 단계 결과 파일의 상태·사유·건너뛴 종류만 읽는다(판정·쓰기 기록·결속은 읽지 않는다). 파일이 없으면
// present=false, 있는데 읽지 못하거나 결과 형식·상태 값이 계약 밖이면 unreadable이다(없음과 섞지 않는다).
func readConfirmationState(runsDir, jobID string) *diagnosisprep.ProductConfirmationState {
	path := filepath.Join(runsDir, jobID, productE3ConfirmationFile)
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return &diagnosisprep.ProductConfirmationState{}
	}
	unreadable := &diagnosisprep.ProductConfirmationState{Present: true, Status: diagnosisprep.ConfirmationUnreadable}
	raw, err := readPrivateFile(path, productE3ConfirmationMaxBytes)
	if err != nil {
		return unreadable
	}
	var head struct {
		Version string                   `json:"version"`
		Status  string                   `json:"status"`
		Reason  string                   `json:"reason"`
		Skipped []e3contract.SkippedType `json:"skipped"`
	}
	if json.Unmarshal(raw, &head) != nil || head.Version != e3contract.RunResultVersion {
		return unreadable
	}
	state := diagnosisprep.ProductConfirmationState{Present: true, Status: head.Status, Reason: head.Reason}
	// 건너뛴 종류는 결과 파일 그대로 옮긴다(종류·사유 코드만). 모양이 계약 밖이면 일부만 싣지 않고 전체를 unreadable로 둔다.
	for _, s := range head.Skipped {
		state.Skipped = append(state.Skipped, diagnosisprep.ProductSkippedType{ResourceType: s.ResourceType, Reason: s.Reason})
	}
	if state.Status == diagnosisprep.ConfirmationUnreadable || !diagnosisprep.ValidProductConfirmationState(state) {
		return unreadable
	}
	return &state
}

// readPolicySource는 회차 디렉터리의 동결본 바이트 SHA-256과 종류 요약을 만든다. 회차 디렉터리나 동결본이 없으면
// present=false, 있는데 읽지 못하면(권한·모양·크기·선언 형식) 오류다. 읽기 규칙은 확정 단계가 쓰는 productDeclarationReader와 같다.
func readPolicySource(runsDir, jobID string) (*diagnosisprep.ProductPolicySource, error) {
	if runsDir == "" || !managementReference.MatchString(jobID) || filepath.Base(jobID) != jobID || jobID == "." || jobID == ".." {
		return nil, errPreparation
	}
	path := filepath.Join(runsDir, jobID, productFrozenDeclarationFile)
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return &diagnosisprep.ProductPolicySource{}, nil
	} else if err != nil {
		return nil, errPreparation
	}
	raw, err := readPrivateFile(path, e3contract.MaxDeclarationEncodedBytes)
	if err != nil {
		return nil, errPreparation
	}
	// 종류 요약은 이 동결본에서만 만든다(현재 선언·등록으로 대신하지 않는다). 동결본을 풀 수 없거나 요약이 계약 모양이
	// 아니면(종류 없음·순서·공유 값·확정 가능 여부 어긋남) 일부만 싣지 않고 동결본을 읽지 못한 것으로 다룬다.
	var d e3contract.Declaration
	if decodeFrozen(raw, &d) != nil {
		return nil, errPreparation
	}
	sum := sha256.Sum256(raw)
	source := &diagnosisprep.ProductPolicySource{Present: true, SHA256: hex.EncodeToString(sum[:])}
	// 검토 명세 동결본(계약 selected-access-review §4-3)은 표식 생성 칸이 없는 소유자 전용 종류 하나다. 그 종류는 읽기 기반
	// 비교(R1)로 시험하므로 지도·판정 목록에는 시험 대상으로 싣는다. 운영자 선언 동결본은 지금처럼 표식 생성 가능 여부 그대로다.
	reviewSpec := d.DeclaredBy == reviewSpecDeclaredBy
	if reviewSpec {
		source.Basis = diagnosisprep.PolicyBasisReviewSpec
	}
	for _, t := range d.Types {
		testable := t.Confirmable() || reviewSpec && t.Sharing == e3contract.SharingOwnerOnly
		source.Types = append(source.Types, diagnosisprep.ProductDeclaredType{Type: t.Type, Sharing: string(t.Sharing), Confirmable: testable})
	}
	if !diagnosisprep.ValidProductPolicySourceValue(*source) {
		return nil, errPreparation
	}
	// 계정 라벨도 이 동결본에서만 읽는다. 라벨이 계약 모양이 아니면 라벨 없이 digest·종류만 준다(digest 대조는 그대로
	// 진위를 가린다).
	if d.OwnerAccountLabel != "" && d.CrossAccountLabel != "" {
		labeled := *source
		labeled.OwnerAccountLabel, labeled.CrossAccountLabel = d.OwnerAccountLabel, d.CrossAccountLabel
		if diagnosisprep.ValidProductPolicySourceValue(labeled) {
			source = &labeled
		}
	}
	return source, nil
}
