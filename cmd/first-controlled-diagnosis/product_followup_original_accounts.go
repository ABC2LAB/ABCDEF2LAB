package main

import (
	"context"
	"path/filepath"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisprep"
)

// productFollowupOriginalAccounts reads only credential-file revision hashes from
// the original, authority-bound E② policy. Expired authority is never reused for
// transmission; it is historical evidence of which credentials the original run had.
func productFollowupOriginalAccounts(ctx context.Context, runsDir string, originalTask int64, binding db.ProductBinding) (map[string]string, error) {
	if ctx == nil || ctx.Err() != nil || originalTask <= 0 || runsDir == "" ||
		!managementReference.MatchString(binding.JobRef) || filepath.Base(binding.JobRef) != binding.JobRef ||
		checkDirectory(runsDir, true) != nil || checkDirectory(filepath.Join(runsDir, binding.JobRef), true) != nil {
		return nil, errPreparation
	}
	opened, err := openRunBinding(runsDir, binding.JobRef)
	if err != nil {
		return nil, errPreparation
	}
	defer opened.Close()
	p := opened.policy
	if ctx.Err() != nil || opened.taskID != originalTask || p.RunRef != binding.RunRef || p.PolicyRef != binding.E2PolicyRef ||
		p.Auth == nil || len(p.Auth.Accounts) < 2 || len(p.Auth.Accounts) > diagnosisprep.MaxTargetAccounts {
		return nil, errPreparation
	}
	out := make(map[string]string, len(p.Auth.Accounts))
	for _, account := range p.Auth.Accounts {
		if !diagnosisprep.ValidAccountLabel(account.Label) || !urlDigestValid(account.Credential.SHA256) ||
			account.Credential.File == "" || out[account.Label] != "" {
			return nil, errPreparation
		}
		out[account.Label] = account.Credential.SHA256
	}
	return out, nil
}
