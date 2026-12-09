package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"path/filepath"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/followup"
	"github.com/Autumn-27/artex/oracle"
	"github.com/Autumn-27/artex/server"
)

// 프로그램 이행점검의 원본 재현 입력(②) 읽기(docs/contracts/remediation-followup-program.md §2, #1067 이동찬 합의).
// 조치가 가리키는 DB 제품 판정 행(product-verdict-<verdict_id>)에서 시작해 그 회차 디렉터리의 보호 입력만 읽는다. 지금 대상
// 등록의 선언·계정으로 대신하지 않는다(OD06). 객체 ID·자격 해시는 이 경로 밖(모델 입력·공유 기록·API 응답)으로 내보내지 않는다.

// productFollowupVerdict는 조치가 가리키는 DB 제품 판정 행에서 읽은 것이다. 후속 실행 틀(①)이 행을 읽어 넘긴다.
type productFollowupVerdict struct {
	// TaskID는 판정 행의 task다. 원래 회차 운영자 승인(authority.json)의 task와 같아야 한다.
	TaskID       int64
	ResourceType string
	Value        oracle.VerdictValue
	Binding      db.ProductBinding
	// RecordIntact는 행이 진위 실패(record_integrity_failed)가 아니라는 뜻이다. SealInclusionFailed는 봉인 확인이 근거
	// 체크포인트를 포함하지 않았다는 뜻이다(inclusion_failed). 봉인 미확인(unconfirmed)은 막지 않는다.
	RecordIntact        bool
	SealInclusionFailed bool
}

// productFollowupAccountsReader는 원래 회차에 결속한 계정 라벨 → 자격 보호 파일 sha256을 읽는다(제품은
// productFollowupRunAccounts).
type productFollowupAccountsReader func(ctx context.Context, v productFollowupVerdict) (map[string]string, error)

// productFollowupReadBasedReader는 판정 행의 회차가 읽기 기반 후속 검토(기존 객체를 조회만 해서 확정)였으면 그 실행 기록을
// 돌려준다(제품은 productFollowupRunReadBased). 표식 확정 회차면 nil이다.
type productFollowupReadBasedReader func(ctx context.Context, v productFollowupVerdict) (*followup.ReadBasedSource, error)

// productFollowupPlanSource는 계획 단계가 원본을 읽는 방식이다: 회차 계정 기록과 함께, 그 회차가 읽기 기반 후속 검토였으면
// 실행 결속과 후속 검토 실행 행(direction)도 읽는다. 표식 확정만 보는 호출은 productFollowupSource에 nil을 넘긴다. 거절이면
// 어느 검사에서 거절했는지(서버 로그용 단계 이름)도 돌려준다.
func productFollowupPlanSource(ctx context.Context, runsDir string, v productFollowupVerdict, direction productFollowupDirectionReader) (followup.Source, string, string) {
	return productFollowupSourceStep(ctx, runsDir, v, productFollowupRunAccounts(runsDir), productFollowupRunReadBased(runsDir, direction))
}

// 원본 읽기 거절 단계(서버 로그용). 사유는 모두 original_request_unavailable이라 어느 검사인지는 이 이름으로 가른다.
const (
	productFollowupStepSourceInput         = "source_input_invalid"
	productFollowupStepSourceRecord        = "source_record_unverified"
	productFollowupStepFrozenPolicy        = "frozen_policy_mismatch"
	productFollowupStepFrozenDeclaration   = "frozen_declaration_unverified"
	productFollowupStepConfirmationBinding = "confirmation_result_mismatch"
	productFollowupStepConfirmationVerdict = "confirmation_verdict_mismatch"
	productFollowupStepRunAccounts         = "run_accounts_unreadable"
	productFollowupStepReadBasedRecord     = "read_based_record_unreadable"
)

// productFollowupSource는 판정 행과 회차 보호 입력으로 followup.Source를 만든다. 만들 수 없으면 확인 못 함 사유를 돌려준다.
// readBased가 nil이면 읽기 기반 확정을 보지 않는다(표식 확정만).
func productFollowupSource(ctx context.Context, runsDir string, v productFollowupVerdict, accounts productFollowupAccountsReader,
	readBased productFollowupReadBasedReader) (followup.Source, string) {
	source, reason, _ := productFollowupSourceStep(ctx, runsDir, v, accounts, readBased)
	return source, reason
}

// productFollowupSourceStep은 productFollowupSource와 같고, 거절이면 거절한 검사 이름을 같이 돌려준다.
func productFollowupSourceStep(ctx context.Context, runsDir string, v productFollowupVerdict, accounts productFollowupAccountsReader,
	readBased productFollowupReadBasedReader) (followup.Source, string, string) {
	unavailable := func(step string) (followup.Source, string, string) {
		return followup.Source{}, followup.ReasonOriginalRequestUnavailable, step
	}
	if ctx == nil || ctx.Err() != nil || runsDir == "" || accounts == nil || v.ResourceType == "" {
		return unavailable(productFollowupStepSourceInput)
	}
	if !v.RecordIntact || v.SealInclusionFailed {
		return unavailable(productFollowupStepSourceRecord)
	}
	// job 참조 모양(관리 참조·경로 한 조각)은 readFrozenPolicy가 먼저 검사한다. 통과한 참조만 뒤 파일 읽기에 쓴다.
	job := v.Binding.JobRef
	frozen, ok, err := readFrozenPolicy(runsDir, job)
	if err != nil || !ok || !productFollowupPolicyMatches(frozen.Policy, v.Binding.Policy) {
		return unavailable(productFollowupStepFrozenPolicy)
	}
	decl, err := (productDeclarationReader{runsDir: runsDir}).ReadFrozen(ctx, frozen.Policy)
	if err != nil || e3contract.VerifyFrozen(frozen.Policy, decl) != nil {
		return unavailable(productFollowupStepFrozenDeclaration)
	}
	res, err := readProductConfirmationResult(runsDir, job)
	if err != nil || res.Binding == nil || !productFollowupBindingMatches(*res.Binding, v.Binding) || res.Binding.Policy != frozen.Policy {
		return unavailable(productFollowupStepConfirmationBinding)
	}
	// 확정 결과 파일과 DB 행이 같은 종류를 같은 값으로 판정했어야 한다. 한 종류에 판정이 둘이면 계약 밖이다.
	found := 0
	var reasons []oracle.JudgeReason
	for _, r := range res.Verdicts {
		if r.ResourceType != v.ResourceType {
			continue
		}
		found++
		if r.Value != v.Value {
			return unavailable(productFollowupStepConfirmationVerdict)
		}
		reasons = r.OracleReasons
	}
	if found != 1 {
		return unavailable(productFollowupStepConfirmationVerdict)
	}
	original, err := accounts(ctx, v)
	if err != nil || len(original) == 0 {
		return unavailable(productFollowupStepRunAccounts)
	}
	source := followup.Source{ResourceType: v.ResourceType, Verdict: v.Value, Declaration: decl, Policy: frozen.Policy,
		Writes: res.Writes, Accounts: original, OracleReasons: append([]oracle.JudgeReason(nil), reasons...)}
	if readBased != nil {
		// 읽기 기반 후속 검토였는지와 그 실행 기록은 이 회차 실행 결속·실행 행에서만 읽는다. 읽지 못하면 계획을 만들지 않는다.
		if source.ReadBased, err = readBased(ctx, v); err != nil {
			return unavailable(productFollowupStepReadBasedRecord)
		}
	}
	return source, "", ""
}

// productFollowupPolicyMatches는 동결 정책 출처가 DB 행 결속의 정책(참조·digest·대상 승인 판)과 같은지다.
func productFollowupPolicyMatches(frozen e3contract.PolicySource, stored db.ProductPolicySource) bool {
	digest, err := hex.DecodeString(frozen.DigestSHA256)
	return err == nil && frozen.Ref == stored.Ref && frozen.TargetApprovalRevision == stored.TargetApprovalRevision &&
		bytes.Equal(digest, stored.DigestSHA256[:])
}

// productFollowupBindingMatches는 확정 결과 파일의 실행 결속이 DB 행 결속과 같은지다(정책 출처는 따로 본다).
func productFollowupBindingMatches(b e3contract.RunBinding, stored db.ProductBinding) bool {
	return b.JobRef == stored.JobRef && b.RunRef == stored.RunRef && b.E2PolicyRef == stored.E2PolicyRef &&
		b.GenerationRef == stored.GenerationRef && b.InstanceRef == stored.InstanceRef && b.Policy.Ref == stored.Policy.Ref
}

// readProductConfirmationResult는 회차의 확정 단계 결과 파일 전체를 읽는다. 모르는 칸·뒤 바이트·다른 형식이면 오류다.
func readProductConfirmationResult(runsDir, job string) (e3contract.RunResult, error) {
	raw, err := readPrivateFile(filepath.Join(runsDir, job, productE3ConfirmationFile), productE3ConfirmationMaxBytes)
	if err != nil {
		return e3contract.RunResult{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var res e3contract.RunResult
	if err := decoder.Decode(&res); err != nil {
		return e3contract.RunResult{}, err
	}
	if decoder.Decode(new(any)) != io.EOF || res.Version != e3contract.RunResultVersion {
		return e3contract.RunResult{}, errPreparation
	}
	return res, nil
}

// productFollowupRunAccounts는 원래 회차의 실행 결속(runs/<job>/policy.json, 운영자 승인 authority.json과 해시 대조 —
// openRunBinding)에서 계정 라벨 → 자격 보호 파일 sha256을 읽는다(#1069 이동찬 조사). 실행 정책의 run·정책 참조가 DB 행 결속과
// 같고 지금 발급 규칙(run-<job>·policy-<job>)이며, 승인의 task가 판정 행 task와 같아야 한다. 자격 원문·파일 경로는 내보내지 않는다.
func productFollowupRunAccounts(runsDir string) productFollowupAccountsReader {
	return func(ctx context.Context, v productFollowupVerdict) (map[string]string, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		job := v.Binding.JobRef
		run, err := openRunBinding(runsDir, job)
		if err != nil {
			return nil, err
		}
		defer run.Close()
		p := run.policy
		if p.RunRef != v.Binding.RunRef || p.PolicyRef != v.Binding.E2PolicyRef || p.RunRef != "run-"+job || p.PolicyRef != "policy-"+job ||
			run.taskID < 1 || run.taskID != v.TaskID || p.Auth == nil {
			return nil, errPreparation
		}
		// 라벨 모양·중복·자격 해시 모양은 실행 정책 검증(openRunBinding → validE2HTTPFileAuth)이 이미 거른다. 시험 계정
		// 모드가 아닌 정책은 계정 칸이 없을 수 있다(위 p.Auth == nil).
		out := make(map[string]string, len(p.Auth.Accounts))
		for _, a := range p.Auth.Accounts {
			out[a.Label] = a.Credential.SHA256
		}
		return out, nil
	}
}

// productFollowupCurrentAccounts는 지금 대상에 결속할 계정 라벨 → 자격 보호 파일 sha256이다(followup.Current.Accounts).
// 이행점검은 모델 없는 프로그램 실행이라 그 결속 규칙(programRunAccounts: 보호 파일이 저널 해시와 같은 등록 계정, 검증 전용 포함)이다.
func (r *productTargetRegistry) productFollowupCurrentAccounts(rec productTargetRecord) (map[string]string, error) {
	run, _, err := r.programRunAccounts(rec)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(run.Accounts))
	for _, a := range run.Accounts {
		out[a.Label] = a.CredentialSHA256
	}
	return out, nil
}

// productFollowupRunReadBased는 판정 행의 회차가 읽기 기반 후속 검토였는지를 그 회차 실행 결속에서 보고, 그랬으면 실행 기록을
// 돌려준다(결정안 docs/remediation-followup-read-based-decision.md §3-1·§7-1).
//   - 실행 결속(runs/<job>/policy.json, openRunBinding이 운영자 승인의 정책 해시와 대조)에 E③ 객체 조회 목적 규칙이 없으면
//     표식 확정 회차다(nil).
//   - 있으면 그 규칙들의 정확한 경로(디코드 모양)와, 그 회차 task의 후속 검토 실행 행에 남은 비교 방향·소유·교차 계정 라벨을
//     싣는다. 규칙이 정확히 하나인지, 라벨 짝이 동결 선언과 맞는지는 followup.Prepare가 본다.
//   - 실행 행이 없거나 방향 칸이 비었으면(이 칸이 생기기 전 실행) 방향 없이 돌려줘 계획이 거절하게 한다. 실행 행의 선언
//     digest가 판정 행 결속의 정책 digest와 다르면 그 기록은 이 회차의 것이 아니므로 오류다.
//
// 실행 정책의 run·정책 참조와 승인 task 대조는 계정 읽기(productFollowupRunAccounts)와 같다. direction은 그 task의 실행 행을
// 읽는 함수다(제품은 productFollowupReviewDirection).
func productFollowupRunReadBased(runsDir string, direction productFollowupDirectionReader) productFollowupReadBasedReader {
	return func(ctx context.Context, v productFollowupVerdict) (*followup.ReadBasedSource, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if direction == nil {
			return nil, errPreparation
		}
		job := v.Binding.JobRef
		run, err := openRunBinding(runsDir, job)
		if err != nil {
			return nil, err
		}
		defer run.Close()
		p := run.policy
		if p.RunRef != v.Binding.RunRef || p.PolicyRef != v.Binding.E2PolicyRef || p.RunRef != "run-"+job || p.PolicyRef != "policy-"+job ||
			run.taskID < 1 || run.taskID != v.TaskID {
			return nil, errPreparation
		}
		var paths []string
		for _, rule := range p.Rules {
			if rule.Purpose == e2proxy.PurposeE3ObjectRead {
				paths = append(paths, rule.PathPrefix)
			}
		}
		if len(paths) == 0 {
			return nil, nil
		}
		record := &followup.ReadBasedSource{ObjectPaths: paths}
		recorded, found, err := direction(ctx, v.TaskID)
		if err != nil {
			return nil, err
		}
		if found {
			if recorded.DeclarationDigest != hex.EncodeToString(v.Binding.Policy.DigestSHA256[:]) {
				return nil, errPreparation
			}
			record.Direction, record.OwnerLabel, record.CrossLabel = recorded.Direction, recorded.OwnerLabel, recorded.CrossLabel
			record.RolesSwapped = recorded.RolesSwapped
		}
		return record, nil
	}
}

// productFollowupDirectionReader는 후속 task의 실행 행에서 비교 방향 기록을 읽는다. 행이 없거나 방향 칸이 비었으면 found가 거짓이다.
type productFollowupDirectionReader func(ctx context.Context, followupTaskID int64) (server.AccessReviewDirection, bool, error)

// productFollowupReviewDirection은 준비 서비스 DB에서 그 실행 행을 읽는 제품 구현이다.
func productFollowupReviewDirection(pool *sql.DB) productFollowupDirectionReader {
	return func(ctx context.Context, followupTaskID int64) (server.AccessReviewDirection, bool, error) {
		return server.ReadAccessReviewDirection(ctx, pool, followupTaskID)
	}
}
