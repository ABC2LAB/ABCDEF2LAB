package main

import (
	"context"
	"sort"

	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2config"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/server"
)

// 계정별 진단 현황·접근 행렬 조회(GET /api/tasks/{id}/account-coverage, 계약 docs/contracts/multi-account-authorization.md
// §3-1). 실행 결속 디렉터리의 기록만 읽어 만든다(결속 계정·역할, 탐색 로그인 요약 v2, 검증된 E② 저널, 화면용 시도 기록).
// 새 송신·모델 호출이 없고 판정을 만들지 않는다. 행렬 칸은 "관찰"이지 접근 성공·정책 위반 판정이 아니다: HTTP 200은
// response_observed로만 적고, 접근 성공·위반은 E③(정책·신원·데이터 근거)만 정한다. 계정 귀속은 E②가 실제로 실은 자격으로
// 정한 값(진단 관찰과 같은 값)이고 모델 주장으로 정하지 않는다.
const (
	accountCoverageView   = "account-coverage"
	accountCoverageFormat = "jindo.workbench-account-coverage/v1"
	// accountMatrixMaxRows는 행렬 행 상한이다. 넘는 행은 세기만 한다(RowsOmitted).
	accountMatrixMaxRows = 256
	// maxRunLoginSummary는 탐색 로그인 요약 파일 읽기 상한이다(계정 8개 × 고정 칸).
	maxRunLoginSummary = 64 << 10
	// anonymousColumn은 행렬의 세션 없는 요청 열 키다(계정 라벨은 소문자로 시작하므로 겹치지 않는다).
	anonymousColumn = "(anonymous)"
	// notSentColumn은 E②가 보내지 않은(거부·미지원) 시도의 열 키다. 대상에 닿지 않았고 어느 자격을 실으려 했는지 기록이
	// 없어 계정·세션 없음 열에 넣지 않는다. 그런 시도가 있을 때만 열에 나온다.
	notSentColumn = "(not_sent)"
)

// 행렬 칸 상태(계약 §3-1). 순서는 화면에서 한 칸에 여러 시도가 있을 때 우선순위가 아니다 — 칸은 상태별 수를 모두 싣는다.
const (
	accessCellResponse = "response_observed" // 전달·완결 응답 2xx(접근 성공 판정 아님)
	accessCellDenied   = "denied_observed"   // 전달·완결 응답 401·403
	accessCellOther    = "other_status"      // 그 밖의 완결 응답(3xx·4xx·5xx)
	accessCellBlocked  = "blocked"           // E②가 보내지 않음(거부·미지원)
	accessCellUnknown  = "result_unknown"    // 보냈지만 완결 응답·감사 확인 없음(결과 불명)
)

// 계정 미검증 사유(계약 §3-1). 화면은 이 값을 한국어 문구로 바꾼다. 미검증은 "취약점 없음"이 아니다.
const (
	unverifiedRoleUnstated     = "role_not_stated"
	unverifiedRoleReconfirm    = "role_reconfirm_required"
	unverifiedLoginFailed      = "login_not_authenticated"
	unverifiedNotExplored      = "not_explored"
	unverifiedCoverageUnknown  = "coverage_unknown"
	unverifiedNotDiagnosed     = "not_diagnosed"
	unverifiedDiagnosisUnknown = "diagnosis_record_unavailable"
)

type accountCoverageViewBody struct {
	Format string `json:"format"`
	// Journal은 진단 쪽 기록 상태다: verified(검증된 E② 저널), none(E②를 잡지 않음), invalid(검증 실패 — 진단 칸 모름).
	Journal     string                   `json:"journal"`
	Accounts    []accountCoverageAccount `json:"accounts"`
	Anonymous   accountCoverageAnonymous `json:"anonymous"`
	Exploration accountCoverageExplore   `json:"exploration"`
	Diagnosis   accountCoverageDiagnosis `json:"diagnosis"`
	Matrix      accountAccessMatrix      `json:"matrix"`
	Summary     accountCoverageSummary   `json:"summary"`
	// Split은 계정별 요청 편중 측정(D3)이다. 측정만 하고 계정별 한도를 두지 않는다(url_account_split.go).
	Split accountSplitView `json:"split"`
}

type accountCoverageAccount struct {
	Label                 string                       `json:"label"`
	Role                  string                       `json:"role,omitempty"`
	RoleReconfirmRequired bool                         `json:"role_reconfirm_required,omitempty"`
	Exploration           *accountCoverageExploreStats `json:"exploration"`
	Diagnosis             accountCoverageDiagStats     `json:"diagnosis"`
	// Unverified는 이 계정 영역이 미검증으로 남은 사유다(없으면 빈 목록).
	Unverified []string `json:"unverified"`
}

type accountCoverageExploreStats struct {
	Auth              string `json:"auth"`
	State             string `json:"state"`
	Requests          uint64 `json:"requests"`
	ConfirmedRequests uint64 `json:"confirmed_requests"`
	Paths             uint64 `json:"paths"`
	PathsCapped       bool   `json:"paths_capped,omitempty"`
	Denied            uint64 `json:"denied"`
}

type accountCoverageDiagStats struct {
	// Auth는 점검 상태의 계정별 인증 결과(account_auth)다. 없으면 빈 값.
	Auth string `json:"auth,omitempty"`
	accountCoverageCounts
}

type accountCoverageCounts struct {
	// Requests는 이 계정 세션 하나만 실어 전달을 시도한 진단 요청 수(시도 단위)다.
	Requests  uint64 `json:"requests"`
	Responses uint64 `json:"responses"`
	Denied    uint64 `json:"denied"`
	Unknown   uint64 `json:"unknown"`
	// Paths는 그 요청들의 서로 다른 (메서드, 실제 경로) 수다(경로를 표시할 수 없는 시도는 세지 않음).
	Paths int `json:"paths"`
}

type accountCoverageAnonymous struct {
	Exploration *accountCoverageExploreStats `json:"exploration"`
	Diagnosis   accountCoverageCounts        `json:"diagnosis"`
}

type accountCoverageExplore struct {
	// Known은 탐색 로그인 요약 v2를 읽었는지다. 거짓이면 계정별 탐색 칸은 모름(null)이다.
	Known         bool   `json:"known"`
	Status        string `json:"status,omitempty"`
	Reason        string `json:"reason,omitempty"`
	CoverageKnown bool   `json:"coverage_known"`
	MixedSessions uint64 `json:"mixed_sessions"`
}

type accountCoverageDiagnosis struct {
	// Unattributed는 인증 문맥이 있는데 한 계정에 묶지 못한 진단 요청 수다(세션 섞임·미확인 세션·알 수 없는 헤더).
	// 어느 계정 열에도 넣지 않는다.
	Unattributed uint64 `json:"unattributed"`
	// AttributionUnknown은 계정 귀속 기록이 없는 시도 수다(전달을 시도했지만 화면용 기록이 없거나 계정 칸을 싣기 전 형식).
	AttributionUnknown uint64 `json:"attribution_unknown"`
}

type accountAccessMatrix struct {
	// Columns는 열 순서다: 세션 없음(anonymous), 결속 계정 라벨 순, 보내지 않은 시도가 있으면 마지막에 not_sent.
	Columns     []string           `json:"columns"`
	Rows        []accountAccessRow `json:"rows"`
	RowsOmitted int                `json:"rows_omitted"`
	// PathUnavailable은 경로를 원문으로 표시할 수 없어(보호 값·너무 긺·형식 밖·기록 없음) 행에 넣지 않은 시도 수다.
	PathUnavailable uint64 `json:"path_unavailable"`
}

type accountAccessRow struct {
	Method string `json:"method"`
	// Path는 실제 요청 경로 원문(EscapedPath)이다. 같은 경로 틀이라도 객체 ID가 다르면 다른 행이다.
	Path string `json:"path"`
	// Cells는 열 키(anonymous 또는 라벨) → 칸이다. 요청하지 않은 열은 없다(화면은 '요청하지 않음').
	Cells map[string]accountAccessCell `json:"cells"`
}

type accountAccessCell struct {
	// Counts는 칸 상태별 시도 수다.
	Counts     map[string]uint64 `json:"counts"`
	LastStatus int               `json:"last_status,omitempty"`
}

type accountCoverageSummary struct {
	// Entered는 실행에 결속한 계정 수, Authenticated는 탐색 또는 진단에서 인증이 확인된 계정 수다.
	Entered       int `json:"entered"`
	Authenticated int `json:"authenticated"`
	Explored      int `json:"explored"`
	Diagnosed     int `json:"diagnosed"`
	// AllAccountsCovered는 결속 계정 모두가 탐색과 진단 양쪽에서 그 계정 세션으로 요청됐는지다. 세 계정을 넣고 하나만 썼으면
	// 거짓이다(다중 계정 진단 완료로 보이지 않게).
	AllAccountsCovered bool `json:"all_accounts_covered"`
}

// accountCoverageOf는 결속 디렉터리 기록으로 계정별 현황·접근 행렬을 만든다. jobAuth는 점검 상태의 account_auth(없으면 nil)다.
func accountCoverageOf(ctx context.Context, b *runBinding, jobAuth map[string]string) accountCoverageViewBody {
	out := accountCoverageViewBody{Format: accountCoverageFormat, Accounts: []accountCoverageAccount{},
		Matrix: accountAccessMatrix{Columns: []string{anonymousColumn}, Rows: []accountAccessRow{}}}
	var bound []server.E2HTTPFileAuthAccount
	if b.policy.Auth != nil {
		bound = append(bound, b.policy.Auth.Accounts...)
	}
	sort.Slice(bound, func(i, j int) bool { return bound[i].Label < bound[j].Label })
	refLabel := map[string]string{}
	for _, a := range bound {
		refLabel[server.CandidateAccountRevision(a.Label, a.Credential.SHA256)] = a.Label
		out.Matrix.Columns = append(out.Matrix.Columns, a.Label)
	}

	summary, summaryOK := readRunLoginSummary(b)
	out.Exploration.Known = summaryOK
	if summaryOK {
		out.Exploration.Status, out.Exploration.Reason = summary.ExplorationStatus, summary.ExplorationReason
		out.Exploration.CoverageKnown, out.Exploration.MixedSessions = summary.CoverageKnown, summary.MixedSessions
		if summary.Anonymous != nil {
			out.Anonymous.Exploration = &accountCoverageExploreStats{Requests: summary.Anonymous.Requests, ConfirmedRequests: summary.Anonymous.ConfirmedRequests,
				Paths: summary.Anonymous.Paths, PathsCapped: summary.Anonymous.PathsCapped, Denied: summary.Anonymous.Denied}
		}
	}

	// 저널은 한 번만 읽어 진단 칸과 D3 측정이 같은 시점을 본다.
	events, eventsOK, eventsErr := e2FlowEvents(ctx, b)
	diag, journal := accountDiagnosisFrom(b, events, eventsOK, eventsErr, refLabel)
	out.Journal = journal
	out.Anonymous.Diagnosis = diag.perColumn[anonymousColumn].counts()
	out.Diagnosis = diag.totals
	out.Matrix.Rows, out.Matrix.RowsOmitted, out.Matrix.PathUnavailable = diag.rows()
	if diag.notSent {
		out.Matrix.Columns = append(out.Matrix.Columns, notSentColumn)
	}

	for _, a := range bound {
		row := accountCoverageAccount{Label: a.Label, Role: a.Role, RoleReconfirmRequired: a.RoleReconfirmRequired, Unverified: []string{}}
		if summaryOK {
			if s, ok := summary.Accounts[a.Label]; ok {
				row.Exploration = &accountCoverageExploreStats{Auth: s.Auth, State: s.State, Requests: s.Requests, ConfirmedRequests: s.ConfirmedRequests,
					Paths: s.Paths, PathsCapped: s.PathsCapped, Denied: s.Denied}
			}
		}
		row.Diagnosis.Auth = jobAuth[a.Label]
		row.Diagnosis.accountCoverageCounts = diag.perColumn[a.Label].counts()
		row.Unverified = accountUnverified(row, journal)
		out.Accounts = append(out.Accounts, row)
	}
	out.Summary = accountCoverageSummaryOf(out.Accounts)
	out.Split = accountSplitOf(ctx, b, bound, requestSplitOf(b, events, eventsOK, eventsErr), diag.budgetBlocked, journal)
	return out
}

// accountUnverified는 계정 영역이 미검증인 사유를 모은다. 사유가 있으면 그 계정이 낀 비교는 확정 근거가 아니다.
func accountUnverified(a accountCoverageAccount, journal string) []string {
	out := []string{}
	switch {
	case a.RoleReconfirmRequired:
		out = append(out, unverifiedRoleReconfirm)
	case a.Role == "":
		out = append(out, unverifiedRoleUnstated)
	}
	if !accountAuthenticated(a) {
		out = append(out, unverifiedLoginFailed)
	}
	switch {
	case a.Exploration == nil:
		out = append(out, unverifiedCoverageUnknown)
	case a.Exploration.State == explorationAccountUnknown:
		out = append(out, unverifiedCoverageUnknown)
	case a.Exploration.State != explorationAccountExplored && a.Exploration.State != explorationAccountPartial:
		out = append(out, unverifiedNotExplored)
	}
	switch {
	case journal == "invalid":
		out = append(out, unverifiedDiagnosisUnknown)
	case a.Diagnosis.Requests == 0:
		out = append(out, unverifiedNotDiagnosed)
	}
	return out
}

// accountAuthenticated는 탐색이나 진단에서 그 계정 로그인 성공이 확인됐는지다(로그인 계약의 authenticated만, HTTP 200·쿠키 발급은 아님).
func accountAuthenticated(a accountCoverageAccount) bool {
	return a.Diagnosis.Auth == server.E2HTTPAuthAuthenticated || a.Exploration != nil && a.Exploration.Auth == server.E2HTTPAuthAuthenticated
}

func accountCoverageSummaryOf(accounts []accountCoverageAccount) accountCoverageSummary {
	s := accountCoverageSummary{Entered: len(accounts), AllAccountsCovered: len(accounts) > 0}
	for _, a := range accounts {
		explored := a.Exploration != nil && (a.Exploration.State == explorationAccountExplored || a.Exploration.State == explorationAccountPartial)
		if accountAuthenticated(a) {
			s.Authenticated++
		}
		if explored {
			s.Explored++
		}
		if a.Diagnosis.Requests > 0 {
			s.Diagnosed++
		}
		if !explored || a.Diagnosis.Requests == 0 {
			s.AllAccountsCovered = false
		}
	}
	return s
}

// readRunLoginSummary는 상태 디렉터리의 탐색 로그인 요약 v2를 읽는다. 없거나 v2가 아니거나 형식이 틀리면 ok가 거짓이다.
func readRunLoginSummary(b *runBinding) (loginSummary, bool) {
	raw, err := readRunFile(b.root, "state/"+loginSummaryFile, maxRunLoginSummary)
	if err != nil {
		return loginSummary{}, false
	}
	var s loginSummary
	if e2config.StrictJSON(raw, &s) != nil || s.Format != loginSummaryFormat {
		return loginSummary{}, false
	}
	if !validCoverageLoginSummary(s) {
		return loginSummary{}, false
	}
	return s, true
}

// 표시 파일은 감사 저널이 아니다. v2 표식만 맞고 상태·수의 짝이 틀린 요약을 탐색 완료로 표시하지 않는다.
func validCoverageLoginSummary(s loginSummary) bool {
	validAuth := func(v string) bool {
		switch v {
		case "authenticated", "login_failed", "session_not_found", "result_unknown", "not_sent", "not_attempted", "unconfirmed", loginSummaryAuthUnavailable:
			return true
		}
		return false
	}
	validCounts := func(c loginSummaryCoverage) bool {
		return c.ConfirmedRequests <= c.Requests && c.Denied <= c.Requests && c.Paths <= c.Requests
	}
	for label, auth := range s.Exploration {
		if !diagnosisprep.ValidAccountLabel(label) || !validAuth(auth) {
			return false
		}
	}
	for label, a := range s.Accounts {
		if !diagnosisprep.ValidAccountLabel(label) || !validAuth(a.Auth) || !validCounts(a.loginSummaryCoverage) {
			return false
		}
		switch a.State {
		case explorationAccountExplored, explorationAccountPartial:
			if !s.CoverageKnown || a.ConfirmedRequests == 0 {
				return false
			}
		case explorationAccountUnconfirmed, explorationAccountNotExplored, explorationAccountBudget,
			explorationAccountNotRun, explorationAccountUnknown:
		default:
			return false
		}
		if !s.CoverageKnown && a.State != explorationAccountNotRun && a.State != explorationAccountUnknown {
			return false
		}
	}
	if s.Anonymous != nil && (!s.CoverageKnown || !validCounts(*s.Anonymous)) {
		return false
	}
	return true
}

// accountDiagnosis는 진단 시도를 열(세션 없음·계정)과 (메서드, 경로)로 모은 것이다.
type accountDiagnosis struct {
	perColumn map[string]*accountColumnStats
	cells     map[accountRowKey]map[string]*accountAccessCell
	totals    accountCoverageDiagnosis
	unavail   uint64
	notSent   bool
	// budgetBlocked는 E②가 예산 소진(budget_exhausted)으로 보내지 않은 시도 수다(D3 측정, 프로그램 호출 포함).
	budgetBlocked uint64
}

type accountRowKey struct{ method, path string }

type accountColumnStats struct {
	c     accountCoverageCounts
	paths map[accountRowKey]bool
}

func (s *accountColumnStats) counts() accountCoverageCounts {
	if s == nil {
		return accountCoverageCounts{}
	}
	out := s.c
	out.Paths = len(s.paths)
	return out
}

// accountDiagnosisFrom은 검증된 E② 저널의 Worker 시도(프로그램 호출 제외)를 화면용 시도 기록의 경로·계정 귀속과 잇는다.
// events·ok·err는 e2FlowEvents 결과다. 저널이 없으면 journal none(진단 요청 없음), 검증에 실패하면 invalid(진단 칸 모름)다.
func accountDiagnosisFrom(b *runBinding, events []e2proxy.Event, ok bool, err error, refLabel map[string]string) (accountDiagnosis, string) {
	d := accountDiagnosis{perColumn: map[string]*accountColumnStats{}, cells: map[accountRowKey]map[string]*accountAccessCell{}}
	switch {
	case err != nil && err == errRunNotBound:
		return d, "none"
	case err != nil || !ok:
		return d, "invalid"
	}
	rows := attemptRows(b)
	seen := map[string]bool{}
	for _, e := range events {
		if e.Stage != "result" || e.AttemptID == "" || seen[e.AttemptID] {
			continue
		}
		seen[e.AttemptID] = true
		// D3: 예산 소진으로 보내지 않은 시도는 모델·프로그램 호출을 가리지 않고 센다(예산 부족으로 확인하지 못한 몫).
		if !e.ForwardAttempted && e.Reason == e2proxy.BudgetExhausted {
			d.budgetBlocked++
		}
		if e.Program != "" || e.IntentID <= 0 {
			continue
		}
		d.add(e.Receipt, rows[e.AttemptID], refLabel)
	}
	return d, "verified"
}

func (d *accountDiagnosis) add(r e2proxy.Receipt, row *server.E2AttemptPatternRow, refLabel map[string]string) {
	state := accessCellState(r)
	// 경로 표시 불가 수는 계정 귀속과 독립이다. 귀속 기록까지 없거나 섞인 요청도 빠뜨리지 않는다.
	var path string
	pathExact := false
	if row != nil {
		if p, ok := attemptPathOf(*row); ok && p.State == server.PathDetailExact && r.Method != "" {
			path, pathExact = p.Path, true
		}
	}
	if !pathExact {
		d.unavail++
	}
	column := ""
	switch {
	case !r.ForwardAttempted:
		// 보내지 않은 요청은 어떤 자격도 대상에 닿지 않았고, 실으려던 자격은 기록하지 않는다(화면용 기록은 전달 시도가 없으면
		// 계정 칸이 없다). 그래서 세션 없음·계정 열이 아니라 not_sent 열에 '차단'으로만 둔다. 계정별 요청 수에는 넣지 않는다.
		column, d.notSent = notSentColumn, true
	case row == nil || row.DisplayVersion != server.E2AttemptObservedDisplayVersion || !validCoverageAuthContext(row.RequestAuthContext):
		d.totals.AttributionUnknown++
		return
	case row.RequestAuthContext == "none":
		if row.RequestAccountRef != "" {
			d.totals.Unattributed++
			return
		}
		column = anonymousColumn
	case row.RequestAuthContext == "unknown":
		d.totals.Unattributed++
		return
	case refLabel[row.RequestAccountRef] != "":
		column = refLabel[row.RequestAccountRef]
	default:
		d.totals.Unattributed++
		return
	}
	stats := d.perColumn[column]
	if stats == nil {
		stats = &accountColumnStats{paths: map[accountRowKey]bool{}}
		d.perColumn[column] = stats
	}
	if r.ForwardAttempted {
		stats.c.Requests++
		switch state {
		case accessCellResponse, accessCellOther:
			stats.c.Responses++
		case accessCellDenied:
			stats.c.Responses++
			stats.c.Denied++
		case accessCellUnknown:
			stats.c.Unknown++
		}
	}
	if !pathExact {
		return
	}
	key := accountRowKey{method: r.Method, path: path}
	if r.ForwardAttempted {
		stats.paths[key] = true
	}
	cells := d.cells[key]
	if cells == nil {
		cells = map[string]*accountAccessCell{}
		d.cells[key] = cells
	}
	cell := cells[column]
	if cell == nil {
		cell = &accountAccessCell{Counts: map[string]uint64{}}
		cells[column] = cell
	}
	cell.Counts[state]++
	if r.StatusCode != 0 && r.ResponseComplete {
		cell.LastStatus = r.StatusCode
	}
}

func validCoverageAuthContext(v string) bool {
	switch v {
	case "none", "authorization", "cookie", "authorization_and_cookie", "custom", "unknown":
		return true
	}
	return false
}

// accessCellState는 시도 하나의 칸 상태다. 상태 코드만으로 접근 성공을 정하지 않는다(2xx는 응답 관찰).
func accessCellState(r e2proxy.Receipt) string {
	switch {
	case !r.ForwardAttempted:
		return accessCellBlocked
	case !r.ResponseComplete || !r.AuditComplete || r.StatusCode == 0:
		return accessCellUnknown
	case r.StatusCode == 401 || r.StatusCode == 403:
		return accessCellDenied
	case r.StatusCode >= 200 && r.StatusCode < 300:
		return accessCellResponse
	}
	return accessCellOther
}

// rows는 행렬 행을 (경로, 메서드) 순으로 상한까지 낸다.
func (d *accountDiagnosis) rows() ([]accountAccessRow, int, uint64) {
	keys := make([]accountRowKey, 0, len(d.cells))
	for k := range d.cells {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].path != keys[j].path {
			return keys[i].path < keys[j].path
		}
		return keys[i].method < keys[j].method
	})
	omitted := 0
	if len(keys) > accountMatrixMaxRows {
		omitted = len(keys) - accountMatrixMaxRows
		keys = keys[:accountMatrixMaxRows]
	}
	out := make([]accountAccessRow, 0, len(keys))
	for _, k := range keys {
		row := accountAccessRow{Method: k.method, Path: k.path, Cells: map[string]accountAccessCell{}}
		for column, cell := range d.cells[k] {
			row.Cells[column] = *cell
		}
		out = append(out, row)
	}
	return out, omitted, d.unavail
}

// attemptRows는 화면용 시도 기록을 시도 ID별 행으로 읽는다. 같은 ID가 두 번 나오면 그 시도의 기록 전체를 불신한다
// (attemptPatterns와 같은 규칙).
func attemptRows(b *runBinding) map[string]*server.E2AttemptPatternRow {
	out := map[string]*server.E2AttemptPatternRow{}
	raw, err := readRunFile(b.root, "state/"+server.E2AttemptPatternsFile, maxRunAttemptPatterns)
	if err != nil {
		return out
	}
	seen := map[string]bool{}
	for _, line := range splitLines(raw) {
		var row server.E2AttemptPatternRow
		if len(line) == 0 || e2config.StrictJSON(line, &row) != nil || !attemptRefValid(row.AttemptID) {
			continue
		}
		if seen[row.AttemptID] {
			delete(out, row.AttemptID)
			continue
		}
		seen[row.AttemptID] = true
		r := row
		out[row.AttemptID] = &r
	}
	return out
}

func splitLines(raw []byte) [][]byte {
	var out [][]byte
	start := 0
	for i, c := range raw {
		if c == '\n' {
			out = append(out, raw[start:i])
			start = i + 1
		}
	}
	if start < len(raw) {
		out = append(out, raw[start:])
	}
	return out
}
