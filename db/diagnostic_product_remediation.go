package db

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/remediation"
)

// 제품 E③ 판정의 조치 원본은 평가 발급(verdict-*)과 별도로 읽는다.
// 화면 ID는 verdict_id이고 발급 ID가 아니다. 정본 세 묶음과 결속을 다시 대조한다.
func loadDiagnosticProductRemediationSource(ctx context.Context, q DiagnosticRemediationQueryer, in *remediation.Input, taskID, verdictID int64) error {
	var payload, payloadDigest, binding, manifest, manifestDigest, policyDigest []byte
	var version int
	var value, runRef, resourceRef, policyRef string
	err := q.QueryRowContext(ctx, `SELECT v.record_version,v.payload_canonical,v.payload_digest,v.oracle_value,
		i.binding_canonical,i.execution_ref,i.resource_ref,i.policy_source_ref,i.policy_source_digest,
		m.canonical,m.digest
		FROM e3_verdict_issuances i
		JOIN tasks t ON t.id=i.task_id AND t.exploration_id=i.exploration_id AND t.deleted_at IS NULL
		JOIN e3_oracle_verdicts v ON v.id=i.verdict_id
		JOIN e3_evidence_manifests m ON m.id=i.manifest_id AND m.task_id=i.task_id
		WHERE i.task_id=$1 AND i.verdict_id=$2 AND i.source_kind='product'
		AND octet_length(v.payload_canonical)+octet_length(i.binding_canonical)+octet_length(m.canonical)<=$3`,
		taskID, verdictID, diagnosticRemediationByteLimit).Scan(&version, &payload, &payloadDigest, &value,
		&binding, &runRef, &resourceRef, &policyRef, &policyDigest, &manifest, &manifestDigest)
	if err != nil {
		return err
	}
	ph, mh := sha256.Sum256(payload), sha256.Sum256(manifest)
	if version != productVerdictRecordVersion || value != "confirmed" || !bytes.Equal(ph[:], payloadDigest) ||
		!bytes.Equal(mh[:], manifestDigest) || len(policyDigest) != sha256.Size {
		return ErrDiagnosticRemediation
	}
	var p productPayloadJSON
	var b productBindingJSON
	var m productManifestJSON
	if json.Unmarshal(payload, &p) != nil || json.Unmarshal(binding, &b) != nil || json.Unmarshal(manifest, &m) != nil ||
		p.Format != productVerdictFormat || p.SourceKind != E3SourceProduct || p.OracleValue != value ||
		p.ResourceRef != resourceRef || p.ResourceType == "" || p.CaseRef != productCaseRef(p.ResourceType) ||
		p.Policy.Kind != productPolicyKind || p.Policy.Ref != policyRef || p.Policy.DigestSHA256 != hex.EncodeToString(policyDigest) ||
		p.PolicyCheck != "yes" || p.IdentityCheck != "yes" || p.DataCheck != "yes" || len(p.ProductReasons) != 0 || len(p.Evidence) == 0 ||
		b.Format != productBindingFormat || b.TaskID != taskID || b.RunRef != runRef || b.JobRef == "" || b.E2PolicyRef == "" ||
		b.Policy != p.Policy || m.Format != productManifestFormat || m.RunRef != runRef {
		return ErrDiagnosticRemediation
	}
	if _, err := time.Parse(time.RFC3339Nano, p.ObservedAt); err != nil {
		return ErrDiagnosticRemediation
	}
	if m.Checkpoint != nil {
		checkpoint := ProductCheckpoint{JournalID: m.Checkpoint.JournalID, Sequence: m.Checkpoint.Sequence, MAC: m.Checkpoint.MAC}
		if !ValidProductCheckpoint(checkpoint) {
			return ErrDiagnosticRemediation
		}
		seal, exists, err := ReadSealCheck(ctx, q, taskID, runRef)
		if errors.Is(err, ErrSealCheckStored) {
			return ErrDiagnosticRemediation
		}
		if err != nil {
			return err
		}
		if exists {
			included := false
			if seal.Head.JournalID != checkpoint.JournalID {
				return ErrDiagnosticRemediation
			}
			for _, check := range seal.Checks {
				if check.Sequence == checkpoint.Sequence && check.MAC == checkpoint.MAC {
					included = check.Included
					break
				}
			}
			if !included {
				return ErrDiagnosticRemediation
			}
		}
	}
	in.Status = "confirmed"
	in.VulnClass = "idor"
	in.EvidenceVersion = strconv.Itoa(version)
	in.EvidenceDigest = hex.EncodeToString(payloadDigest)
	in.EvidenceCount = len(p.Evidence)
	in.SourceDigest = diagnosticSourceHash([]any{taskID, in.FindingID, json.RawMessage(payload), json.RawMessage(binding), json.RawMessage(manifest)})
	in.Context.Observations = append(in.Context.Observations, remediation.ContextObservation{
		Source: "observed", Observation: "저장된 제품 E③ 판정: confirmed. 요청·응답의 상세 근거는 제품 판정 목록에서 확인한다.",
		EvidenceRef: in.FindingID, ObservedAt: p.ObservedAt, RunID: runRef, StepID: "product-e3-verdict",
	})
	return nil
}
