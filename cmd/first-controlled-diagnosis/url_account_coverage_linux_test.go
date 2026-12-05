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
	"github.com/Autumn-27/artex/server"
)

// 계정별 진단 현황·접근 행렬(계약 multi-account-authorization §3-1): 결속 계정·탐색 요약 v2·검증된 E② 저널·시도 기록만으로 만든다.
// 칸은 관찰이고 판정이 아니다(2xx = response_observed). 같은 경로 틀이라도 객체 ID가 다르면 다른 행이다. 세션이 섞이거나 귀속 기록이
// 없는 요청은 어느 계정 열에도 넣지 않는다. 프로그램 호출(로그인 대조·E③)은 행렬에 넣지 않는다. 한 계정만 쓰인 회차는 다중 계정
// 진단 완료가 아니다.
func TestAccountCoverageViewMatrixAndUnverified(t *testing.T) {
	sha := map[string]string{"tester-a": strings.Repeat("a", 64), "tester-b": strings.Repeat("b", 64), "svc-admin": strings.Repeat("c", 64)}
	ref := func(label string) string { return server.CandidateAccountRevision(label, sha[label]) }
	id := func(c string) string { return strings.Repeat(c, 32) }
	type attempt struct {
		id, method, path, ctx, account string
		status                         int
		forward, complete              bool
		program                        e2proxy.ProgramCallKind
		noRow                          bool
	}
	attempts := []attempt{
		{id: id("1"), method: "GET", path: "/api/orders/1", ctx: "cookie", account: ref("tester-a"), status: 200, forward: true, complete: true},
		{id: id("2"), method: "GET", path: "/api/orders/1", ctx: "authorization", account: ref("tester-b"), status: 200, forward: true, complete: true},
		{id: id("3"), method: "GET", path: "/api/orders/2", ctx: "authorization", account: ref("tester-b"), status: 403, forward: true, complete: true},
		{id: id("4"), method: "GET", path: "/api/admin/users", ctx: "none", status: 401, forward: true, complete: true},
		{id: id("5"), method: "GET", path: "/api/orders/1", ctx: "cookie", status: 200, forward: true, complete: true}, // 섞인 세션
		{id: id("6"), method: "DELETE", path: "/api/orders/1"},                                                         // E② 차단
		{id: id("7"), method: "GET", path: "/api/orders/3", status: 200, forward: true, complete: true, noRow: true},   // 귀속 기록 없음
		{id: id("8"), method: "GET", path: "/api/orders/1", ctx: "cookie", account: ref("tester-a"), forward: true},    // 결과 불명
		{id: id("9"), method: "GET", path: "/api/orders/1", ctx: "none", status: 200, forward: true, complete: true, program: e2proxy.ProgramLoginContrast},
		{id: id("a"), method: "GET", path: "/api/admin/users", ctx: "cookie", account: ref("svc-admin"), status: 200, forward: true, complete: true},
		{id: id("b"), method: "GET", path: "/api/orders/4", ctx: "unknown", account: ref("tester-a"), status: 200, forward: true, complete: true},    // 알 수 없는 자격 헤더
		{id: id("c"), method: "GET", path: "/api/orders/5", ctx: "none", account: ref("tester-a"), status: 200, forward: true, complete: true},       // 모순된 표시 기록
		{id: id("d"), method: "GET", path: "/api/orders/6", ctx: "unexpected", account: ref("tester-a"), status: 200, forward: true, complete: true}, // 형식 밖의 인증 문맥
	}
	runsDir, _ := liveRunFixtureWith(t, func(record func(e2proxy.Event)) {
		for i, a := range attempts {
			e := liveEvent("result", "call-"+a.id[:4], a.id, uint64(i+1), "allowed", e2proxy.Complete)
			e.Method, e.StatusCode, e.ForwardAttempted, e.RequestWritten, e.ResponseReceived, e.ResponseComplete, e.AuditComplete = a.method, a.status, a.forward, a.forward, a.complete, a.complete, a.complete
			if !a.forward {
				e.Decision, e.Reason, e.NotSent, e.RuleRef, e.StatusCode = "denied", e2proxy.PolicyDenied, true, "", 0
			} else if !a.complete {
				e.Reason = e2proxy.Unknown
			}
			if a.program != "" {
				e.Program, e.IntentID = a.program, 0
			}
			record(e)
		}
	}, func(p *server.E2HTTPFilePolicy) {
		p.Auth.Accounts = []server.E2HTTPFileAuthAccount{
			{Label: "tester-a", Role: diagnosisprep.AccountRoleMember, Credential: server.E2HTTPFilePin{File: "account-a.json", SHA256: sha["tester-a"]}},
			{Label: "tester-b", Role: diagnosisprep.AccountRoleMember, Credential: server.E2HTTPFilePin{File: "account-b.json", SHA256: sha["tester-b"]}},
			{Label: "svc-admin", RoleReconfirmRequired: true, Credential: server.E2HTTPFilePin{File: "account-c.json", SHA256: sha["svc-admin"]}},
		}
	})
	state := filepath.Join(runsDir, liveJob, "state")
	var rows []byte
	for _, a := range attempts {
		if a.noRow {
			continue
		}
		line, _ := json.Marshal(server.E2AttemptPatternRow{AttemptID: a.id, ObservedPath: a.path, DisplayVersion: server.E2AttemptObservedDisplayVersion,
			RequestAuthContext: a.ctx, RequestAccountRef: a.account})
		rows = append(append(rows, line...), '\n')
	}
	writeState(t, state, server.E2AttemptPatternsFile, rows)
	summary := loginSummary{Format: loginSummaryFormat, Exploration: map[string]string{"tester-a": "authenticated"}, ExplorationStatus: "COMPLETED", CoverageKnown: true,
		Anonymous: &loginSummaryCoverage{Requests: 5, ConfirmedRequests: 0, Paths: 4},
		Accounts: map[string]loginSummaryAccount{
			"tester-a":  {Role: "member", Auth: "authenticated", State: explorationAccountExplored, loginSummaryCoverage: loginSummaryCoverage{Requests: 7, ConfirmedRequests: 7, Paths: 5}},
			"tester-b":  {Role: "member", Auth: "not_attempted", State: explorationAccountNotExplored},
			"svc-admin": {Auth: "login_failed", State: explorationAccountNotExplored},
		}}
	raw, _ := json.Marshal(summary)
	writeState(t, state, loginSummaryFile, raw)

	view := accountCoverageGet(t, runsDir, map[string]string{"tester-a": "authenticated", "tester-b": "authenticated", "svc-admin": "login_failed"})
	if view.Journal != "verified" || strings.Join(view.Matrix.Columns, ",") != anonymousColumn+",svc-admin,tester-a,tester-b,"+notSentColumn {
		t.Fatalf("journal/columns: %s %v", view.Journal, view.Matrix.Columns)
	}
	cell := func(method, path, column string) map[string]uint64 {
		for _, r := range view.Matrix.Rows {
			if r.Method == method && r.Path == path {
				return r.Cells[column].Counts
			}
		}
		return nil
	}
	if c := cell("GET", "/api/orders/1", "tester-a"); c[accessCellResponse] != 1 || c[accessCellUnknown] != 1 {
		t.Fatalf("A orders/1: %+v", c)
	}
	if c := cell("GET", "/api/orders/1", "tester-b"); c[accessCellResponse] != 1 {
		t.Fatalf("B orders/1: %+v", c)
	}
	if c := cell("GET", "/api/orders/2", "tester-b"); c[accessCellDenied] != 1 {
		t.Fatalf("B orders/2: %+v", c)
	}
	if c := cell("GET", "/api/orders/2", "tester-a"); c != nil {
		t.Fatalf("A never requested orders/2: %+v", c)
	}
	if c := cell("GET", "/api/admin/users", anonymousColumn); c[accessCellDenied] != 1 {
		t.Fatalf("anonymous admin: %+v", c)
	}
	if c := cell("DELETE", "/api/orders/1", notSentColumn); c[accessCellBlocked] != 1 {
		t.Fatalf("blocked delete: %+v", c)
	}
	if c := cell("DELETE", "/api/orders/1", anonymousColumn); c != nil {
		t.Fatalf("blocked request shown as anonymous: %+v", c)
	}
	if c := cell("GET", "/api/orders/3", anonymousColumn); c != nil {
		t.Fatal("attempt without attribution placed in a column")
	}
	for _, r := range view.Matrix.Rows {
		for column, c := range r.Cells {
			if column == anonymousColumn && r.Path == "/api/orders/1" && r.Method == "GET" && c.Counts[accessCellResponse] != 0 {
				t.Fatalf("mixed session or program call counted as anonymous: %+v", c)
			}
		}
	}
	if view.Diagnosis.Unattributed != 3 || view.Diagnosis.AttributionUnknown != 2 || view.Matrix.PathUnavailable != 1 {
		t.Fatalf("diagnosis totals: %+v", view.Diagnosis)
	}
	if cell("GET", "/api/orders/4", "tester-a") != nil || cell("GET", "/api/orders/5", anonymousColumn) != nil || cell("GET", "/api/orders/6", "tester-a") != nil {
		t.Fatal("unknown or contradictory attribution entered the matrix")
	}
	accounts := map[string]accountCoverageAccount{}
	for _, a := range view.Accounts {
		accounts[a.Label] = a
	}
	if a := accounts["tester-a"]; a.Diagnosis.Requests != 2 || a.Diagnosis.Responses != 1 || a.Diagnosis.Unknown != 1 || a.Diagnosis.Paths != 1 ||
		a.Exploration == nil || a.Exploration.State != explorationAccountExplored || len(a.Unverified) != 0 {
		t.Fatalf("tester-a: %+v", a)
	}
	if a := accounts["tester-b"]; a.Diagnosis.Requests != 2 || a.Diagnosis.Denied != 1 || strings.Join(a.Unverified, ",") != unverifiedNotExplored {
		t.Fatalf("tester-b: %+v", a)
	}
	// 재확인 필요 역할·로그인 실패 계정의 영역은 미검증이다(관리자 응답을 관찰했어도).
	if a := accounts["svc-admin"]; a.Role != "" || !a.RoleReconfirmRequired || strings.Join(a.Unverified, ",") != unverifiedRoleReconfirm+","+unverifiedLoginFailed+","+unverifiedNotExplored {
		t.Fatalf("svc-admin: %+v", a)
	}
	if s := view.Summary; s.Entered != 3 || s.Explored != 1 || s.Diagnosed != 3 || s.Authenticated != 2 || s.AllAccountsCovered {
		t.Fatalf("summary: %+v", s)
	}
	if view.Anonymous.Exploration == nil || view.Anonymous.Exploration.Requests != 5 || view.Anonymous.Diagnosis.Requests != 1 || view.Anonymous.Diagnosis.Denied != 1 {
		t.Fatalf("anonymous: %+v", view.Anonymous)
	}
	// 응답은 판정 어휘를 쓰지 않는다(접근 성공·위반·취약점 없음).
	body, _ := json.Marshal(view)
	for _, word := range []string{`"confirmed"`, `"vulnerable"`, `"access_success"`, `"no_vulnerability"`, `"violation"`} {
		if strings.Contains(string(body), word) {
			t.Fatalf("judgement word %q in observation view", word)
		}
	}
}

// 저널이 없으면 진단 요청 없음(none), 저널 검증에 실패하면 진단 칸을 모른다(invalid — 미검증 사유). 탐색 요약이 없으면 탐색 칸은
// 모름(null)이고 탐색했다고 하지 않는다.
func TestAccountCoverageViewWithoutRecords(t *testing.T) {
	runsDir, _ := liveRunFixture(t, nil)
	view := accountCoverageGet(t, runsDir, nil)
	if view.Journal != "none" || view.Exploration.Known || len(view.Accounts) != 1 || view.Accounts[0].Exploration != nil {
		t.Fatalf("no records: %+v", view)
	}
	if got := strings.Join(view.Accounts[0].Unverified, ","); got != strings.Join([]string{unverifiedRoleUnstated, unverifiedLoginFailed, unverifiedCoverageUnknown, unverifiedNotDiagnosed}, ",") {
		t.Fatalf("unverified: %s", got)
	}
	writeState(t, filepath.Join(runsDir, liveJob, "state"), "events.jsonl", []byte("{\"broken\":true}\n"))
	if view := accountCoverageGet(t, runsDir, nil); view.Journal != "invalid" || !strings.Contains(strings.Join(view.Accounts[0].Unverified, ","), unverifiedDiagnosisUnknown) {
		t.Fatalf("invalid journal: %+v", view)
	}
	// 형식이 다른 요약(v1)은 읽지 않는다.
	writeState(t, filepath.Join(runsDir, liveJob, "state"), loginSummaryFile, []byte(`{"format":"abc2lab.login-summary/v1","exploration":{}}`))
	if view := accountCoverageGet(t, runsDir, nil); view.Exploration.Known {
		t.Fatal("v1 summary read as v2")
	}
	// v2 표식만 맞고 확인 요청 없이 탐색 완료를 주장한 표시 파일도 모름으로 둔다.
	bad := loginSummary{Format: loginSummaryFormat, CoverageKnown: true, Accounts: map[string]loginSummaryAccount{
		"tester-a": {Auth: "authenticated", State: explorationAccountExplored, loginSummaryCoverage: loginSummaryCoverage{Requests: 1}},
	}}
	raw, _ := json.Marshal(bad)
	writeState(t, filepath.Join(runsDir, liveJob, "state"), loginSummaryFile, raw)
	if view := accountCoverageGet(t, runsDir, nil); view.Exploration.Known || view.Accounts[0].Exploration != nil {
		t.Fatal("contradictory v2 summary read as explored")
	}
	unknown := accountCoverageAccount{Exploration: &accountCoverageExploreStats{State: explorationAccountUnknown}, Diagnosis: accountCoverageDiagStats{}}
	if got := strings.Join(accountUnverified(unknown, "none"), ","); !strings.Contains(got, unverifiedCoverageUnknown) || strings.Contains(got, unverifiedNotExplored) {
		t.Fatalf("unknown exploration classified as not explored: %s", got)
	}
}

func accountCoverageGet(t *testing.T, runsDir string, auth map[string]string) accountCoverageViewBody {
	t.Helper()
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/api/tasks/9/account-coverage", nil)
	r = r.WithContext(withJobAccountAuth(r.Context(), auth))
	serveLiveData(w, r, runsDir, liveJob, liveDataView("/api/tasks/9/account-coverage"))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body.String())
	}
	var out accountCoverageViewBody
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func writeState(t *testing.T, dir, name string, raw []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}
