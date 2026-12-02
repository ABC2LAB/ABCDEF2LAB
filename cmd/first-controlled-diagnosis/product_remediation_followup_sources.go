package main

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/server"
)

// followupSources keeps report-wide reads inside the preparation process's
// product_runtime role. The management API receives only verified entry IDs.
func (e productPreparationEndpoint) followupSources(ctx context.Context, r diagnosisprep.Request) (*diagnosisprep.ProductFollowupSources, error) {
	if e.base == nil || e.backend == nil || r.Product == nil {
		return nil, errPreparation
	}
	pool, err := e.backend.candidateDatabase(ctx)
	if err != nil {
		return nil, errors.New("followup_source_unavailable")
	}
	defer pool.Close()
	return e.followupSourcesWithPool(ctx, r, pool)
}

func (e productPreparationEndpoint) followupSourcesWithPool(ctx context.Context, r diagnosisprep.Request, pool *sql.DB) (*diagnosisprep.ProductFollowupSources, error) {
	if e.base == nil || e.product == nil || pool == nil || r.Principal != "ARTEX" ||
		diagnosisprep.ValidateRequest(r) != nil || r.Product.Operation != "followup_sources" {
		return nil, errPreparation
	}
	status := diagnosisprep.Request{Version: diagnosisprep.Version, RequestID: r.RequestID,
		Command: diagnosisprep.Status, Principal: r.Principal, JobID: r.Product.JobID}
	bound, err := e.base.Call(ctx, status)
	if err != nil || diagnosisprep.ValidateResponse(status, bound) != nil || bound.Error != "" || bound.Job == nil ||
		bound.Job.ID != r.Product.JobID {
		return nil, errors.New("followup_source_unavailable")
	}
	taskID, err := strconv.ParseInt(bound.Job.TaskID, 10, 64)
	if err != nil || taskID <= 0 || strconv.FormatInt(taskID, 10) != bound.Job.TaskID {
		return nil, errors.New("followup_source_unavailable")
	}
	reader := productPreparationEndpoint{base: e.base, product: e.product, backend: e.backend}
	sources, err := server.ReadRemediationFollowupSources(ctx, pool, taskID, bound.Job.ID, reader)
	if err != nil {
		return nil, errors.New("followup_source_unavailable")
	}
	return &sources, nil
}
