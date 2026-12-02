package server

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/oracle"
)

var ErrFollowupProductVerdictUnavailable = errors.New("followup_original_unavailable")

// FollowupProductVerdict is the verified, private E③ source for a read-only
// remediation run. It contains no request body, object ID, or credential.
type FollowupProductVerdict struct {
	ResourceType string
	Value        oracle.VerdictValue
	Binding      db.ProductBinding
}

// ReadFollowupProductVerdict reuses the product verdict detail integrity and
// seal checks. A report item name or a matching status string alone is not a
// source of execution authority. The frozen policy and run result are checked
// separately by the preparation service before issuing a new E② lease.
func ReadFollowupProductVerdict(ctx context.Context, pool *sql.DB, taskID, verdictID int64, jobID string) (FollowupProductVerdict, error) {
	var out FollowupProductVerdict
	if ctx == nil || pool == nil || taskID <= 0 || verdictID <= 0 || jobID == "" {
		return out, ErrFollowupProductVerdictUnavailable
	}
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	loaded, status, _ := loadVerdictDetail(ctx, tx, taskID, verdictDetailSelector{kind: verdictDetailByVerdict, id: verdictID})
	if status != 200 || loaded.row.issSource.String != db.E3SourceProduct || loaded.row.linkID.Valid {
		return out, ErrFollowupProductVerdictUnavailable
	}
	verified, ok := verifyProductVerdictDetail(taskID, loaded.exploration, loaded.row)
	if !ok || !verified.complete || verified.value != oracle.Confirmed || verified.policyReq == nil || verified.policyReq.JobRef != jobID {
		return out, ErrFollowupProductVerdictUnavailable
	}
	seals, err := loadProductSealChecks(ctx, tx, taskID, []string{verified.runRef})
	if err != nil {
		return out, err
	}
	if _, failed := productEvidenceSealFor(verified, seals); failed {
		return out, ErrFollowupProductVerdictUnavailable
	}
	var binding verdictDetailProductBinding
	if strictJSON(loaded.row.issBinding, &binding) != nil {
		return out, ErrFollowupProductVerdictUnavailable
	}
	policyDigest, err := hex.DecodeString(binding.Policy.DigestSHA256)
	if err != nil || len(policyDigest) != 32 {
		return out, ErrFollowupProductVerdictUnavailable
	}
	var digest [32]byte
	copy(digest[:], policyDigest)
	record, ok := verified.record.(verdictDetailProductRecord)
	if !ok || record.ResourceType == "" || record.OracleValue != string(oracle.Confirmed) {
		return out, ErrFollowupProductVerdictUnavailable
	}
	out = FollowupProductVerdict{ResourceType: record.ResourceType, Value: oracle.Confirmed,
		Binding: db.ProductBinding{JobRef: binding.JobRef, RunRef: binding.RunRef,
			E2PolicyRef: binding.E2PolicyRef, GenerationRef: binding.GenerationRef, InstanceRef: binding.InstanceRef,
			Policy: db.ProductPolicySource{Ref: binding.Policy.Ref, DigestSHA256: digest,
				TargetApprovalRevision: binding.Policy.TargetApprovalRevision}}}
	if err := tx.Commit(); err != nil {
		return FollowupProductVerdict{}, err
	}
	return out, nil
}
