package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"

	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/artex/loginattempt"
	"github.com/Autumn-27/artex/server"
)

// 계정별 요청 편중 측정(결정 D3 "측정만", 계약 docs/contracts/multi-account-authorization.md §7). 계정별 현황 조회의 split 칸이다.
// 회차가 실제로 어느 계정에 요청을 몰았는지 보이려고 수만 모은다. 계정별 강제 한도·균등 분할은 두지 않고, 기존 탐색·진단·확정
// 요청 예산과 모델 예산도 바꾸지 않는다. 모르는 수는 null(또는 known=false)로 두고 0으로 바꾸지 않는다. 계정별 탐색·진단 요청 수와
// 경로 수, 탐색 상태(미탐색·일부 탐색·상한으로 못 함)는 같은 응답의 accounts·anonymous 칸을 그대로 쓴다(여기서 다시 세지 않는다).
// accountSplitView는 D3 측정 칸이다.
type accountSplitView struct {
	// Requests는 회차 대상 요청 수 분할(진단 로그 run_summary request_split과 같은 계산)이다.
	Requests accountSplitRequests `json:"requests"`
	// BudgetBlocked는 E②가 예산 소진으로 보내지 않은 시도 수다(모델·프로그램 호출 포함). 저널을 검증하지 못하면 null이다.
	BudgetBlocked *uint64 `json:"budget_blocked"`
	// LoginKnown이 거짓이면 로그인 수를 모른다(기록을 못 읽었거나 탐색 로그인 기록 인계가 확인되지 않음). 그때 Login은 비어 있다.
	LoginKnown bool `json:"login_known"`
	// Login은 결속 계정마다의 로그인 요청 수다. 결속 계정은 요청이 없어도 0으로 싣는다.
	Login map[string]accountLoginRequests `json:"login"`
	// LoginUnmatched는 결속 계정에 묶이지 않은(아이디가 등록 계정과 다르거나 계정을 못 정한) 로그인 시도 수다.
	LoginUnmatched uint64 `json:"login_unmatched"`
	// Model은 이 작업의 모델 요청 정산 값이다. 한 호출이 여러 계정을 다루므로 계정별로 나누지 않는다. 모르면 null이다.
	Model *accountSplitModel `json:"model"`
}

// accountSplitRequests는 회차 대상 요청 수 N과 탐색·진단·확정 몫이다. 쓴 수는 기록을 확인했을 때만 있다(모르면 null).
type accountSplitRequests struct {
	RunRequests          uint64  `json:"run_requests"`
	ConfirmationCap      uint64  `json:"confirmation_cap"`
	ExplorationCap       *uint64 `json:"exploration_cap"`
	ExplorationRequests  *uint64 `json:"exploration_requests"`
	DiagnosisRequests    *uint64 `json:"diagnosis_requests"`
	ConfirmationRequests *uint64 `json:"confirmation_requests"`
}

// accountLoginRequests는 계정 하나의 단계별 로그인 시도 수(요청을 쓴 시도: sent·result_unknown)와 그 시도의 로그인 성공 확인용
// 프로그램 대조 시도 수다. ContrastProbes는 판정기가 대조 요청을 꺼낸 횟수라 실제 송신 확정 수가 아니다.
type accountLoginRequests struct {
	Exploration    uint64 `json:"exploration"`
	Diagnosis      uint64 `json:"diagnosis"`
	Confirmation   uint64 `json:"confirmation"`
	ContrastProbes uint64 `json:"contrast_probes"`
	// ConfirmationBorrowed는 Confirmation 가운데 형제 검증 방법을 빌려 보낸 로그인 수다(시도 행 method_from, 계약
	// model-login-attempts §6-2). 자기 방법 로그인과 구별해 보이려는 수이고, 없으면 칸을 싣지 않는다.
	ConfirmationBorrowed uint64 `json:"confirmation_borrowed,omitempty"`
}

// accountSplitModel은 모델 요청 수·토큰과 범위 예산이다. UsageKnown이 거짓이면 UnknownUsageCalls 호출은 예약 상한으로 정산한
// 값이라 토큰은 실제 사용의 상한이다(diagnosisprep.ModelUsage와 같은 뜻).
type accountSplitModel struct {
	Requests           int64  `json:"requests"`
	InputTokens        int64  `json:"input_tokens"`
	OutputTokens       int64  `json:"output_tokens"`
	UsageKnown         bool   `json:"usage_known"`
	UnknownUsageCalls  int64  `json:"unknown_usage_calls"`
	BudgetRequests     *int64 `json:"budget_requests"`
	BudgetInputTokens  *int64 `json:"budget_input_tokens"`
	BudgetOutputTokens *int64 `json:"budget_output_tokens"`
}

// accountSplitOf는 D3 측정 칸을 만든다. split은 requestSplitOf 결과, budgetBlocked는 검증한 저널에서 센 수, journal은 저널 상태다.
func accountSplitOf(ctx context.Context, b *runBinding, bound []server.E2HTTPFileAuthAccount, split *diagnosticlog.RequestSplit, budgetBlocked uint64, journal string) accountSplitView {
	out := accountSplitView{Login: map[string]accountLoginRequests{}}
	if split != nil {
		out.Requests = accountSplitRequests{RunRequests: split.RunRequests, ConfirmationCap: split.ConfirmationCap, ExplorationCap: split.ExplorationCap,
			ExplorationRequests: split.ExplorationRequests, DiagnosisRequests: split.DiagnosisRequests, ConfirmationRequests: split.ConfirmationRequests}
	}
	switch journal {
	case "verified":
		n := budgetBlocked
		out.BudgetBlocked = &n
	case "none":
		// E②를 한 번도 잡지 않은 회차다. 예산으로 막힌 진단 시도도 없다.
		zero := uint64(0)
		out.BudgetBlocked = &zero
	}
	labels := make([]string, 0, len(bound))
	for _, a := range bound {
		labels = append(labels, a.Label)
	}
	if login, unmatched, ok := runLoginRequests(b, labels); ok {
		out.LoginKnown, out.Login, out.LoginUnmatched = true, login, unmatched
	}
	if use, ok := jobModelUseOf(ctx); ok {
		out.Model = &accountSplitModel{Requests: use.usage.Requests, InputTokens: use.usage.InputTokens, OutputTokens: use.usage.OutputTokens,
			UsageKnown: use.usage.UsageKnown, UnknownUsageCalls: use.usage.UnknownUsageCalls}
		if use.budget != nil {
			requests, input, output := use.budget.ModelRequests, use.budget.InputTokens, use.budget.OutputTokens
			out.Model.BudgetRequests, out.Model.BudgetInputTokens, out.Model.BudgetOutputTokens = &requests, &input, &output
		}
	}
	return out
}

// runLoginRequests는 회차 상태 디렉터리의 로그인 시도 기록(탐색·진단·확정 단계 공통, server.E2HTTPLoginAttemptsFile)으로 계정별
// 로그인 요청 수를 센다. 행은 결과가 바뀔 때마다 다시 남으므로 시도(attempt_ref)마다 마지막 행만 본다. 기록이 없으면 로그인
// 시도가 없던 것이다. 읽지 못한 줄이 있거나, 크기 상한(maxRunLoginAttempts)을 넘거나, 탐색 로그인 기록 인계 실패 표지가 남아
// 있으면(탐색 몫이 빠짐) 모름이다.
func runLoginRequests(b *runBinding, labels []string) (map[string]accountLoginRequests, uint64, bool) {
	if _, err := b.root.Lstat("state/" + server.E2HTTPLoginHistoryUnavailableFile); err == nil || !errors.Is(err, fs.ErrNotExist) {
		return nil, 0, false
	}
	out := map[string]accountLoginRequests{}
	for _, label := range labels {
		out[label] = accountLoginRequests{}
	}
	raw, err := readRunFile(b.root, "state/"+server.E2HTTPLoginAttemptsFile, maxRunLoginAttempts)
	if errors.Is(err, fs.ErrNotExist) {
		return out, 0, true
	}
	if err != nil {
		return nil, 0, false
	}
	if len(raw) == 0 {
		return out, 0, true
	}
	latest := map[string]loginattempt.Row{}
	var order []string
	lines := bytes.Split(raw, []byte{'\n'})
	for i, line := range lines {
		if i == len(lines)-1 && len(line) == 0 {
			continue
		}
		if len(bytes.TrimSpace(line)) == 0 {
			return nil, 0, false
		}
		var row loginattempt.Row
		// 판정기는 행을 json.Marshal로 쓴다. 작업대 거절 사유 판독(loginRefusals)과 같이 모르는 칸·덧붙은 값은 거부한다.
		decoder := json.NewDecoder(bytes.NewReader(line))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&row) != nil || decoder.Decode(new(any)) != io.EOF || row.Schema != loginattempt.Schema || row.AttemptRef == "" ||
			(row.Stage != loginattempt.StageExploration && row.Stage != loginattempt.StageDiagnosis && row.Stage != loginattempt.StageConfirmation) ||
			(row.Transport != loginattempt.TransportSent && row.Transport != loginattempt.TransportUnknown && row.Transport != loginattempt.TransportNotSent) ||
			row.ContrastProbes < 0 {
			return nil, 0, false
		}
		if _, seen := latest[row.AttemptRef]; !seen {
			order = append(order, row.AttemptRef)
		}
		latest[row.AttemptRef] = row
	}
	var unmatched uint64
	for _, ref := range order {
		row := latest[ref]
		written := row.Transport == loginattempt.TransportSent || row.Transport == loginattempt.TransportUnknown
		if !written && row.ContrastProbes == 0 {
			continue
		}
		counts, registered := out[row.AccountLabel]
		if !registered || row.AccountLabel == "" {
			if written {
				unmatched++
			}
			continue
		}
		if written {
			switch row.Stage {
			case loginattempt.StageExploration:
				counts.Exploration++
			case loginattempt.StageDiagnosis:
				counts.Diagnosis++
			case loginattempt.StageConfirmation:
				counts.Confirmation++
				if row.MethodFrom != "" {
					counts.ConfirmationBorrowed++
				}
			}
		}
		if row.ContrastProbes > 0 {
			counts.ContrastProbes += uint64(row.ContrastProbes)
		}
		out[row.AccountLabel] = counts
	}
	return out, unmatched, true
}
