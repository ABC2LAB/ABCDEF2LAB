//go:build linux

package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/loginattempt"
	"github.com/Autumn-27/artex/server"
)

// D3 계정별 요청 편중 측정(계약 multi-account-authorization §7): 회차 요청 분할, 예산 소진 차단 수, 계정·단계별 로그인 요청 수,
// 모델 요청·토큰을 기록에서만 센다. 강제 한도는 없고 모르는 수는 null·known=false다.
func TestAccountSplitMeasuresRecordedRequests(t *testing.T) {
	runsDir, _ := liveRunFixtureWith(t, func(record func(e2proxy.Event)) {
		record(liveEvent("result", "call-a", strings.Repeat("a", 32), 1, "allowed", e2proxy.Complete))
		record(liveEvent("result", "call-b", strings.Repeat("b", 32), 2, "allowed", e2proxy.Complete))
		// 예산 소진으로 보내지 않은 모델 시도와 프로그램 로그인 시도는 둘 다 '예산으로 못 본 몫'이다.
		record(liveEvent("result", "call-c", strings.Repeat("c", 32), 3, "denied", e2proxy.BudgetExhausted))
		login := liveEvent("result", "call-d", strings.Repeat("d", 32), 4, "denied", e2proxy.BudgetExhausted)
		login.IntentID, login.Program = 0, e2proxy.ProgramAuthPrep
		record(login)
		// 정책 거부는 예산 몫이 아니다.
		record(liveEvent("result", "call-e", strings.Repeat("e", 32), 5, "denied", e2proxy.PolicyDenied))
	}, func(p *server.E2HTTPFilePolicy) {
		requests, timeout := uint64(16), int64(160000)
		p.Limits.E3ConfirmationRequests, p.Limits.E3ConfirmationTimeoutMS = &requests, &timeout
		p.Auth.Accounts = []server.E2HTTPFileAuthAccount{
			{Label: "tester-a", Role: diagnosisprep.AccountRoleMember, Credential: server.E2HTTPFilePin{File: "account-a.json", SHA256: strings.Repeat("a", 64)}},
			{Label: "tester-b", Role: diagnosisprep.AccountRoleMember, Credential: server.E2HTTPFilePin{File: "account-b.json", SHA256: strings.Repeat("b", 64)}},
		}
	})
	state := filepath.Join(runsDir, liveJob, "state")
	closed := explorationKnown(explorationClosed, 20)
	limit := uint64(24)
	closed.RequestCap = &limit
	recordExplorationStage(state, closed)
	row := func(ref, stage, label, transport string, probes int) loginattempt.Row {
		return loginattempt.Row{Schema: loginattempt.Schema, AttemptRef: ref, RunRef: "run-live", Stage: stage, Actor: loginattempt.ActorModel, AccountLabel: label,
			Method: http.MethodPost, Path: "/login", Transport: transport, ContrastProbes: probes}
	}
	borrowedRow := row("x7", loginattempt.StageConfirmation, "tester-b", loginattempt.TransportSent, 0)
	borrowedRow.Actor, borrowedRow.MethodFrom = loginattempt.ActorProgram, "tester-a"
	writeLoginRows(t, state,
		row("x1", loginattempt.StageExploration, "tester-a", loginattempt.TransportUnknown, 0),
		row("x1", loginattempt.StageExploration, "tester-a", loginattempt.TransportSent, 0), // 같은 시도의 다음 행: 한 번만 센다
		row("x2", loginattempt.StageDiagnosis, "tester-a", loginattempt.TransportUnknown, 2),
		row("x3", loginattempt.StageExploration, "tester-b", loginattempt.TransportNotSent, 0), // 보내지 않음
		row("x4", loginattempt.StageDiagnosis, "", loginattempt.TransportSent, 0),
		row("x5", loginattempt.StageConfirmation, "ghost", loginattempt.TransportSent, 0),
		row("x6", loginattempt.StageConfirmation, "tester-b", loginattempt.TransportSent, 0),
		borrowedRow, // 빌린 형제 검증 방법으로 한 확정 로그인(민준 #1270 조건 3)
	)
	job := &diagnosisprep.Job{ModelUsage: &diagnosisprep.ModelUsage{Requests: 41, InputTokens: 120000, OutputTokens: 9000, UnknownUsageCalls: 1},
		Scope: &diagnosisprep.Scope{Budget: diagnosisprep.Budget{ModelRequests: 60, InputTokens: 200000, OutputTokens: 20000}}}

	split := accountSplitGet(t, runsDir, job)
	r := split.Requests
	if r.RunRequests != 64 || r.ConfirmationCap != 16 || r.ExplorationCap == nil || *r.ExplorationCap != 24 || r.ExplorationRequests == nil || *r.ExplorationRequests != 20 ||
		r.DiagnosisRequests == nil || *r.DiagnosisRequests != 2 || r.ConfirmationRequests == nil || *r.ConfirmationRequests != 0 {
		t.Fatalf("request split: %+v", r)
	}
	if split.BudgetBlocked == nil || *split.BudgetBlocked != 2 {
		t.Fatalf("budget blocked: %v", split.BudgetBlocked)
	}
	if !split.LoginKnown || split.LoginUnmatched != 2 || len(split.Login) != 2 ||
		split.Login["tester-a"] != (accountLoginRequests{Exploration: 1, Diagnosis: 1, ContrastProbes: 2}) ||
		split.Login["tester-b"] != (accountLoginRequests{Confirmation: 2, ConfirmationBorrowed: 1}) {
		t.Fatalf("login: known=%v unmatched=%d %+v", split.LoginKnown, split.LoginUnmatched, split.Login)
	}
	m := split.Model
	if m == nil || m.Requests != 41 || m.InputTokens != 120000 || m.OutputTokens != 9000 || m.UsageKnown || m.UnknownUsageCalls != 1 ||
		m.BudgetRequests == nil || *m.BudgetRequests != 60 || m.BudgetInputTokens == nil || *m.BudgetInputTokens != 200000 || m.BudgetOutputTokens == nil || *m.BudgetOutputTokens != 20000 {
		t.Fatalf("model: %+v", m)
	}

	// 탐색 로그인 기록 인계가 확인되지 않으면(표지가 남음) 탐색 몫이 빠졌을 수 있어 로그인 수를 모른다.
	writeState(t, state, server.E2HTTPLoginHistoryUnavailableFile, []byte("unavailable\n"))
	if split := accountSplitGet(t, runsDir, job); split.LoginKnown || len(split.Login) != 0 || split.LoginUnmatched != 0 {
		t.Fatalf("login counted without handover: %+v", split)
	}
	if err := os.Remove(filepath.Join(state, server.E2HTTPLoginHistoryUnavailableFile)); err != nil {
		t.Fatal(err)
	}
	// 모르는 칸·모르는 단계가 든 행이 있으면 수를 지어내지 않는다.
	for _, bad := range []string{
		`{"schema":"` + loginattempt.Schema + `","attempt_ref":"y1","stage":"diagnosis","transport":"sent","extra":1}`,
		`{"schema":"` + loginattempt.Schema + `","attempt_ref":"y2","stage":"replay","account_label":"tester-a","transport":"sent"}`,
		`{"schema":"` + loginattempt.Schema + `","attempt_ref":"y3","stage":"replay","account_label":"ghost","transport":"not_sent"}`,
		`{"schema":"` + loginattempt.Schema + `","attempt_ref":"y4","stage":"diagnosis","account_label":"tester-a","transport":"future"}`,
		`{"schema":"` + loginattempt.Schema + `","attempt_ref":"y5","stage":"diagnosis","account_label":"tester-a","transport":"sent","contrast_probes":-1}`,
		` `,
		`not json`,
	} {
		writeLoginRows(t, state, row("x1", loginattempt.StageExploration, "tester-a", loginattempt.TransportSent, 0))
		appendState(t, state, server.E2HTTPLoginAttemptsFile, []byte(bad+"\n"))
		if split := accountSplitGet(t, runsDir, job); split.LoginKnown {
			t.Fatalf("login counted from a bad row %q: %+v", bad, split.Login)
		}
	}
	// 마지막 행으로 합산하더라도 앞의 모르는 단계가 있으면 기록 전체를 모른다.
	writeLoginRows(t, state,
		row("x1", "replay", "tester-a", loginattempt.TransportNotSent, 0),
		row("x1", loginattempt.StageDiagnosis, "tester-a", loginattempt.TransportSent, 0))
	if split := accountSplitGet(t, runsDir, job); split.LoginKnown {
		t.Fatalf("login counted after unknown earlier stage: %+v", split.Login)
	}
	// 작업 상태에 모델 사용량이 없으면 모름(null)이다.
	if split := accountSplitGet(t, runsDir, nil); split.Model != nil {
		t.Fatalf("model usage invented: %+v", split.Model)
	}
}

// 저널이 없는 회차는 예산으로 막힌 진단 시도도 0건이고, 로그인 기록이 없으면 결속 계정마다 0건이다. 저널 검증에 실패하면 예산
// 차단 수를 모른다(null).
func TestAccountSplitWithoutRecords(t *testing.T) {
	runsDir, _ := liveRunFixture(t, nil)
	split := accountSplitGet(t, runsDir, nil)
	if split.BudgetBlocked == nil || *split.BudgetBlocked != 0 || !split.LoginKnown || len(split.Login) != 1 || split.Login["tester-a"] != (accountLoginRequests{}) {
		t.Fatalf("no records: %+v", split)
	}
	if split.Requests.RunRequests != 64 || split.Requests.ExplorationRequests != nil || split.Requests.DiagnosisRequests == nil || *split.Requests.DiagnosisRequests != 0 {
		t.Fatalf("no-journal requests: %+v", split.Requests)
	}
	writeState(t, filepath.Join(runsDir, liveJob, "state"), "events.jsonl", []byte("{\"broken\":true}\n"))
	split = accountSplitGet(t, runsDir, nil)
	if split.BudgetBlocked != nil || split.Requests.DiagnosisRequests != nil {
		t.Fatalf("invalid journal counted: %+v", split)
	}
	// 응답에 계정별 한도·판정 어휘가 없다(측정만).
	w := accountCoverageRecorder(t, runsDir, nil)
	for _, word := range []string{`"limit"`, `"quota"`, `"biased"`, `"confirmed"`} {
		if strings.Contains(w.Body.String(), word) {
			t.Fatalf("enforcement or judgement word %q in measurement", word)
		}
	}
}

// 로그인 시도 기록이 크기 상한을 넘으면 읽지 않고 로그인 수를 모름으로 둔다(시도 없음 0으로 바꾸지 않음, #1075 재상 리뷰).
func TestAccountSplitOversizedLoginRecordIsUnknown(t *testing.T) {
	runsDir, _ := liveRunFixture(t, nil)
	writeState(t, filepath.Join(runsDir, liveJob, "state"), server.E2HTTPLoginAttemptsFile, []byte(strings.Repeat("x", maxRunLoginAttempts+1)))
	split := accountSplitGet(t, runsDir, nil)
	if split.LoginKnown || len(split.Login) != 0 || split.LoginUnmatched != 0 {
		t.Fatalf("oversized login record counted: %+v", split)
	}
}

func accountCoverageRecorder(t *testing.T, runsDir string, job *diagnosisprep.Job) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/api/tasks/9/account-coverage", nil)
	r = r.WithContext(withJobModelUse(withJobAccountAuth(r.Context(), nil), job))
	serveLiveData(w, r, runsDir, liveJob, liveDataView("/api/tasks/9/account-coverage"))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	return w
}

func accountSplitGet(t *testing.T, runsDir string, job *diagnosisprep.Job) accountSplitView {
	t.Helper()
	var out accountCoverageViewBody
	if err := json.Unmarshal(accountCoverageRecorder(t, runsDir, job).Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.Split
}

func writeLoginRows(t *testing.T, state string, rows ...loginattempt.Row) {
	t.Helper()
	var raw []byte
	for _, r := range rows {
		line, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		raw = append(append(raw, line...), '\n')
	}
	writeState(t, state, server.E2HTTPLoginAttemptsFile, raw)
}

func appendState(t *testing.T, dir, name string, raw []byte) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}
