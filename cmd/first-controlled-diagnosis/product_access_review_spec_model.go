package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/server"
)

// 검토 명세 모델 제안(계약 selected-access-review §4-3). 운영자가 고른 e3/v1 요청이 명세 때문에 대기하면 그 요청의 설치 예산 예약
// 안에서 모델을 한 번 부른다. 입력은 후보 글, 원본 관찰, 원래 회차 화면용 응답 기록(대상 응답·시험 계정 라벨 — 규칙 2상 넣을 수
// 있음)이다. 승인 ID·E③ 표식·제어 비밀은 넣지 않는다(화면용 기록이 보호 값을 싣지 않고, 예산의 보내기 전 검사가 다시 본다).
// 출력은 칸 값과 운영자 질문뿐이고, 프로그램이 저장 응답과 대조해 맞는 칸만 받는다.

const (
	// reviewSpecModelTimeout은 제안 호출 한 번의 시간 상한이다(선택 후보 분석과 같은 크기).
	reviewSpecModelTimeout = selectedCandidateAnalysisTimeout
	// reviewSpecModelCostMicros는 제안 호출 비용 상한이다(선택 후보 분석과 같은 크기).
	reviewSpecModelCostMicros = 200000
	// reviewSpecOutputMaxBytes는 받는 출력 크기 상한이다.
	reviewSpecOutputMaxBytes = 16 << 10
	// reviewSpecCandidateTextBytes는 모델 입력에 싣는 후보 요약·근거 길이 상한이다.
	reviewSpecCandidateTextBytes = 4 << 10
)

const reviewSpecSystem = `You help a security testing program re-check ONE access-control candidate (IDOR/BOLA or BFLA) that was found during an earlier, authorized test run against the operator's own web service.
Later, the program itself will repeat read-only GET requests with the registered test accounts and compare the responses. Your only job is to say WHERE to look in the responses. The program checks every field you propose against the stored responses shown below and asks the human operator about anything it cannot verify. You cannot send requests, choose accounts, set the access policy, or decide whether the candidate is a vulnerability.

Fields to propose:
- identity: a GET path that returns the logged-in account's own profile, copied exactly from identity_candidates[].path, and subject_id_path: the dot-separated field path in that response holding the account's unique identifier (for example a username, email, or user id). Its value must differ between accounts.
- object (only when kind is "object"; otherwise null):
  - read_path_template: original_request.path with exactly one object-ID path segment replaced by {id}; or id_query: the query key that carries the object ID when the ID is in the query string (then omit read_path_template).
  - owner_path: the dot-separated field path in original_request.response_body whose value identifies the owning account. It must hold the same kind of value as the identity subject (so the program can compare them).
  - owner_only_fields: 1 to 16 sorted, unique, dot-separated field paths in original_request.response_body that hold data only the owner should see. They must not overlap owner_path.
- Field paths walk JSON objects only: no array indexes, no leading dot.
- questions: at most 3 short questions to the operator, written in Korean (Hangul, no Chinese characters), only about fields you could not determine from the data. field is "identity" or "object".

Use null for a field group you cannot determine. Never invent paths that do not appear in the data.
Reply with exactly one JSON object and nothing else:
{"identity":{"path":"...","subject_id_path":"..."} or null,"object":{"read_path_template":"...","id_query":"...","owner_path":"...","owner_only_fields":["..."]} or null,"questions":[{"field":"identity","text":"..."}]}`

type reviewSpecModelResponse struct {
	Account       string `json:"account"`
	Status        int    `json:"status"`
	Body          string `json:"body"`
	BodyTruncated bool   `json:"body_truncated,omitempty"`
}

type reviewSpecModelInput struct {
	Kind      string `json:"kind"`
	Candidate struct {
		ID                int64  `json:"id"`
		VulnClass         string `json:"vuln_class"`
		Name              string `json:"name"`
		Summary           string `json:"summary"`
		Evidence          string `json:"evidence"`
		EvidenceTruncated bool   `json:"evidence_truncated,omitempty"`
	} `json:"candidate"`
	OriginalRequest struct {
		Method            string   `json:"method"`
		Path              string   `json:"path"`
		Query             string   `json:"query,omitempty"`
		QueryKeys         []string `json:"query_keys,omitempty"`
		Account           string   `json:"account,omitempty"`
		Status            int      `json:"status"`
		ResponseAvailable bool     `json:"response_available"`
		ResponseBody      string   `json:"response_body,omitempty"`
		ResponseTruncated bool     `json:"response_body_truncated,omitempty"`
	} `json:"original_request"`
	IdentityCandidates []struct {
		Path      string                    `json:"path"`
		Responses []reviewSpecModelResponse `json:"responses"`
	} `json:"identity_candidates"`
}

// buildReviewSpecModelInput은 모델 입력 글이다. 길이는 칸마다 자른다(자른 표시를 남긴다).
func buildReviewSpecModelInput(kind string, read server.CandidateAccessObservation, obs *candidateAccessObservationView, stored reviewStoredRun) (string, error) {
	var in reviewSpecModelInput
	in.Kind = kind
	c := read.Candidate
	in.Candidate.ID, in.Candidate.VulnClass, in.Candidate.Name = c.ID, c.VulnClass, c.Name
	in.Candidate.Summary = truncateUTF8(c.Summary, reviewSpecCandidateTextBytes)
	in.Candidate.Evidence = truncateUTF8(c.Evidence, reviewSpecCandidateTextBytes)
	in.Candidate.EvidenceTruncated = len(in.Candidate.Evidence) != len(c.Evidence)
	in.OriginalRequest.Method, in.OriginalRequest.Path, in.OriginalRequest.Status = obs.Method, obs.Path, obs.StatusCode
	in.OriginalRequest.Query, in.OriginalRequest.QueryKeys, in.OriginalRequest.Account = obs.query, obs.queryKeys, obs.AccountLabel
	if o := stored.original; o != nil {
		body := reviewCompactJSON(o.body)
		in.OriginalRequest.ResponseAvailable = true
		in.OriginalRequest.ResponseBody = truncateUTF8(body, reviewOriginalBodyBytes)
		in.OriginalRequest.ResponseTruncated = len(in.OriginalRequest.ResponseBody) != len(body) || !o.complete
	}
	for i, path := range stored.identityPaths() {
		if i >= reviewIdentityMaxPaths {
			break
		}
		byAccount := stored.identities[path]
		labels := make([]string, 0, len(byAccount))
		for label := range byAccount {
			labels = append(labels, label)
		}
		sort.Strings(labels)
		entry := struct {
			Path      string                    `json:"path"`
			Responses []reviewSpecModelResponse `json:"responses"`
		}{Path: path}
		for _, label := range labels {
			r := byAccount[label]
			body := reviewCompactJSON(r.body)
			shown := truncateUTF8(body, reviewIdentityBodyBytes)
			entry.Responses = append(entry.Responses, reviewSpecModelResponse{Account: label, Status: r.status, Body: shown, BodyTruncated: len(shown) != len(body)})
		}
		in.IdentityCandidates = append(in.IdentityCandidates, entry)
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// reviewSpecModelOutput은 모델 출력 모양이다(모르는 칸이 있으면 출력 전체를 버린다).
type reviewSpecModelOutput struct {
	Identity  *reviewSpecIdentity  `json:"identity"`
	Object    *reviewSpecObject    `json:"object"`
	Questions []reviewSpecQuestion `json:"questions"`
}

var errReviewSpecOutput = errors.New(reviewRejectModelOutput)

// parseReviewSpecOutput은 모델 출력을 해석한다. 코드 울타리(```) 하나로 감싼 출력만 벗기고, 그 밖의 글이 섞이면 버린다. 칸 모양
// (경로·칸 규칙, 질문 한국어)이 틀리면 출력 전체를 버린다(일부만 받지 않는다).
func parseReviewSpecOutput(text, kind string) (reviewSpecModelOutput, error) {
	var out reviewSpecModelOutput
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "```") {
		text = strings.TrimPrefix(strings.TrimPrefix(text, "```json"), "```")
		text = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(text), "```"))
	}
	if text == "" || len(text) > reviewSpecOutputMaxBytes || !utf8.ValidString(text) {
		return out, errReviewSpecOutput
	}
	decoder := json.NewDecoder(bytes.NewReader([]byte(text)))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&out) != nil || decoder.Decode(new(any)) != io.EOF {
		return reviewSpecModelOutput{}, errReviewSpecOutput
	}
	if kind != accessPolicyObject {
		// 기능 수준 후보는 객체 칸·객체 질문을 쓰지 않는다. 그 칸을 냈다고 신원까지 버리지는 않는다.
		out.Object = nil
		questions := out.Questions[:0]
		for _, q := range out.Questions {
			if q.Field != "object" {
				questions = append(questions, q)
			}
		}
		out.Questions = questions
	}
	if out.Object != nil {
		fields := append([]string{}, out.Object.OwnerOnlyFields...)
		sort.Strings(fields)
		out.Object.OwnerOnlyFields = fields
	}
	if out.Identity != nil && !validReviewIdentity(out.Identity) || out.Object != nil && !validReviewObject(out.Object) ||
		!validReviewQuestions(out.Questions, kind) {
		return reviewSpecModelOutput{}, errReviewSpecOutput
	}
	return out, nil
}

// reviewSpecProposalState는 진행 중·실패한 제안이다(메모리, 저널에 남기지 않음 — 다음 예약 때 다시 부른다).
func (b *urlPreparationRuntime) reviewSpecProposalState(key reviewSpecKey) (proposing, failed bool) {
	b.reviewSpecMu.Lock()
	defer b.reviewSpecMu.Unlock()
	return b.reviewSpecProposing[key], b.reviewSpecFailed[key]
}

func (b *urlPreparationRuntime) markReviewSpecProposal(key reviewSpecKey, proposing, failed bool) {
	b.reviewSpecMu.Lock()
	defer b.reviewSpecMu.Unlock()
	if b.reviewSpecProposing == nil {
		b.reviewSpecProposing, b.reviewSpecFailed = map[reviewSpecKey]bool{}, map[reviewSpecKey]bool{}
	}
	if proposing {
		b.reviewSpecProposing[key] = true
	} else {
		delete(b.reviewSpecProposing, key)
	}
	if failed {
		b.reviewSpecFailed[key] = true
	} else {
		delete(b.reviewSpecFailed, key)
	}
}

// proposeAccessReviewSpec은 고른 e3/v1 요청 하나의 검토 명세 제안을 모델에 한 번 묻고 저장 응답과 대조해 저널에 남긴다. 이미
// 제안 줄이 있으면 부르지 않는다. 모델·예산을 못 쓰면 남기지 않는다(운영자 질문은 그대로 보이고, 다음 예약 때 다시 부른다).
func (b *urlPreparationRuntime) proposeAccessReviewSpec(ctx context.Context, pool *sql.DB, requestID int64, owner diagnosisprep.Request,
	job *diagnosisprep.Job, read server.CandidateAccessObservation, kind string, obs *candidateAccessObservationView) error {
	if b.product == nil || b.product.targets == nil || job == nil || job.Scope == nil || read.Original == nil || obs == nil {
		return errPreparation
	}
	rec, ok := b.product.targets.approvedRecord("ARTEX", job.Scope.TargetRef)
	if !ok {
		return errPreparation
	}
	key := reviewSpecKey{revision: rec.Target.Revision, taskID: job.TaskID, candidateID: read.Candidate.ID, evidenceDigest: read.Candidate.EvidenceDigest}
	if b.product.targets.reviewSpecProposed("ARTEX", rec.Target.ID, key) {
		return nil
	}
	if proposing, _ := b.reviewSpecProposalState(key); proposing {
		return nil
	}
	b.markReviewSpecProposal(key, true, false)
	failed := true
	defer func() { b.markReviewSpecProposal(key, false, failed) }()
	stored := readReviewStoredRun(ctx, b.config.RunsDir, job.ID, read.Original.Source.Observation.AttemptRef)
	input, err := buildReviewSpecModelInput(kind, read, obs, stored)
	if err != nil {
		return errPreparation
	}
	text, err := b.callReviewSpecModel(ctx, pool, requestID, owner, job, read, input)
	if errors.Is(err, diagnosisprep.ErrCandidateBudget) {
		// 예산 예약을 못 잡았다(다른 후보 실행 중 등). 모델을 부르지 않았으니 실패 표시 없이 다음 예약을 기다린다.
		failed = false
		return err
	}
	if err != nil {
		return err
	}
	entry := productAccessReviewSpec{Kind: kind, Entry: reviewSpecEntryProposal, Source: accessPolicySource{TaskID: job.TaskID,
		CandidateID: read.Candidate.ID, EvidenceDigest: read.Candidate.EvidenceDigest, CallRef: read.Candidate.CallRef}}
	if out, parseErr := parseReviewSpecOutput(text, kind); parseErr != nil {
		entry.State, entry.Rejected = reviewProposalOutputInvalid, []string{reviewRejectModelOutput}
	} else {
		check := checkReviewProposal(kind, out.Identity, out.Object, stored, obs)
		entry.State, entry.Identity, entry.Object, entry.Questions = reviewProposalChecked, out.Identity, out.Object, out.Questions
		entry.IdentityAccepted, entry.ObjectAccepted, entry.OwnerAccount, entry.Rejected = check.identityAccepted, check.objectAccepted, check.ownerAccount, check.rejected
	}
	if _, err := b.product.targets.putAccessReviewSpec("ARTEX", rec.Target.ID, entry); err != nil {
		log.Printf("[access-review] 요청 %d 검토 명세 제안을 남기지 못함", requestID)
		return errPreparation
	}
	failed = false
	return nil
}

// callReviewSpecModel은 요청의 설치 예산 예약 안에서 모델을 한 번 부른다(선택 후보 분석과 같은 예산·결속 모양).
func (b *urlPreparationRuntime) callReviewSpecModel(ctx context.Context, pool *sql.DB, requestID int64, owner diagnosisprep.Request,
	job *diagnosisprep.Job, read server.CandidateAccessObservation, input string) (string, error) {
	task, err := strconv.ParseInt(job.TaskID, 10, 64)
	if err != nil {
		return "", errPreparation
	}
	l, err := b.load("ARTEX", job.Input)
	if err != nil || l == nil {
		return "", errPreparation
	}
	defer l.clearMaterials()
	if l.productTarget == nil || l.current() != nil {
		return "", errPreparation
	}
	ledger, ok := b.endpoint.(interface {
		ReserveCandidateBudget(context.Context, string, int64, string) error
		FinishCandidateBudget(int64)
	})
	if !ok || ledger.ReserveCandidateBudget(ctx, job.TaskID, requestID, read.Candidate.EvidenceDigest) != nil {
		return "", errors.Join(errPreparation, diagnosisprep.ErrCandidateBudget)
	}
	defer ledger.FinishCandidateBudget(requestID)
	jobID := "access-spec-" + strconv.FormatInt(requestID, 10)
	bounded, cancel := context.WithTimeout(ctx, reviewSpecModelTimeout)
	defer cancel()
	release, err := b.product.attach(*l.productTarget, jobID, cancel)
	if err != nil {
		return "", errPreparation
	}
	defer release()
	if l.hold() != nil {
		return "", errPreparation
	}
	defer l.releaseInputs()
	if l.current() != nil {
		return "", errPreparation
	}
	limits := l.profile.Budget
	limits.ModelRequests = 1
	limits.InputTokens = l.profile.InputTokensPerCall
	limits.OutputTokens = l.profile.OutputTokensPerCall
	if limits.CostUSDMicros > reviewSpecModelCostMicros {
		limits.CostUSDMicros = reviewSpecModelCostMicros
	}
	if limits.DurationSeconds > int64(reviewSpecModelTimeout/time.Second) {
		limits.DurationSeconds = int64(reviewSpecModelTimeout / time.Second)
	}
	observe := func(diagnosisprep.ModelUsage) error { return nil }
	var budget *server.FirstDiagnosisModelBudget
	if l.launch.ModelExecutionMode == "openrouter" {
		budget, err = server.NewFirstDiagnosisOpenRouterRunBudget(limits, l.profile.InputTokensPerCall, l.profile.OutputTokensPerCall, l.launch.OpenRouterManifestPath, jobID, observe)
	} else {
		limits.CostUSDMicros = 0
		budget, err = server.NewFirstDiagnosisModelBudget(limits, l.profile.InputTokensPerCall, l.profile.OutputTokensPerCall, observe)
	}
	if err != nil {
		return "", errPreparation
	}
	options, err := l.launch.modelOptions()
	if err != nil {
		return "", errPreparation
	}
	options.Budget = budget
	model, err := server.NewSelectedCandidateModel(bounded, pool, l.launch.ModelProfileID, options)
	if err != nil {
		return "", errPreparation
	}
	admit := func(call context.Context) error {
		if l.current() != nil || call.Err() != nil {
			return errPreparation
		}
		// 보내기 직전에 요청이 아직 선택 대기(step 1)이고 근거가 같으며 작업 소유가 유효한지 다시 본다.
		req, found, err := server.ReadAccessReviewRequest(call, pool, requestID)
		if err != nil || !found || req.Step != 1 || req.State != "requested" || req.EvidenceDigest != read.Candidate.EvidenceDigest {
			return errPreparation
		}
		fresh, err := b.endpoint.Call(call, owner)
		if err != nil || diagnosisprep.ValidateResponse(owner, fresh) != nil || fresh.Authorized == nil || !*fresh.Authorized || fresh.Job == nil || fresh.Job.TaskID != owner.TaskID {
			return errPreparation
		}
		return nil
	}
	return model.AccessReviewSpec(bounded, task, requestID, reviewSpecSystem, input, admit)
}
