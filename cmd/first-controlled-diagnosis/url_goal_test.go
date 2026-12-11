package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/diagnosisflow"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/server"
)

// 작업 목표는 승인 기록의 메서드·작업 방식으로 만든다. 읽기만 승인된 범위는 읽기 전용이라고 적는다. 쓰기가 승인된 범위는 그
// 메서드를 적고, 건별 확인 흐름이면 확인을 지어내지 말라고, 자동 모드면 사전 승인 범위라고 적는다(C21). 어느 방식이든 결과
// 불명 요청을 다시 보내지 말라고 적는다(루프 복원 결정안 §3).
func TestURLDiagnosisGoalFollowsApprovedMethods(t *testing.T) {
	const target = "https://owned.example"
	for name, tc := range map[string]struct {
		mode    string
		methods []string
		want    []string
		absent  []string
	}{
		"read-only":          {"", []string{"GET", "HEAD"}, []string{"approved read-only HTTPS target " + target, "Approved methods: GET, HEAD.", "Do not request state changes or other origins."}, []string{"Write methods", "per request"}},
		"read-only-workflow": {diagnosisflow.Auto, []string{"GET"}, []string{"approved read-only HTTPS target", "Workbench workflow mode: " + diagnosisflow.Auto + ".", "First prepare an initial discovery intent", "plan deep diagnostic intents from the endpoints the server lists", "State-changing requests require separately granted scope"}, []string{"Write methods", "exact selected endpoints"}},
		"selective-writes":   {diagnosisflow.Manual, []string{"GET", "POST", "PATCH"}, []string{"Inspect the approved HTTPS target " + target, "Approved methods: GET, POST, PATCH.", "Write methods (POST, PATCH) are approved only per request", "Never invent that confirmation", "never resend a request whose result is unknown", "Do not request other origins."}, []string{"read-only", "State-changing requests require separately granted scope", "pre-approved"}},
		"auto-writes":        {diagnosisflow.Auto, []string{"GET", "POST"}, []string{"Inspect the approved HTTPS target " + target, "Write methods (POST) are pre-approved for this automatic run", "without per-request confirmation", "Never resend a request whose result is unknown"}, []string{"read-only", "approved only per request", "operator confirms", "State-changing requests require separately granted scope"}},
		"cli-writes":         {"", []string{"GET", "PUT"}, []string{"Write methods (PUT) are approved only per request", "Do not request other origins."}, []string{"pre-approved", "Do not request state changes"}},
	} {
		t.Run(name, func(t *testing.T) {
			got := urlDiagnosisGoal(target, tc.mode, tc.methods, nil, nil)
			for _, w := range tc.want {
				if !strings.Contains(got, w) {
					t.Fatalf("missing %q in %q", w, got)
				}
			}
			for _, a := range tc.absent {
				if strings.Contains(got, a) {
					t.Fatalf("unexpected %q in %q", a, got)
				}
			}
		})
	}
}

// 목표의 목적은 취약점 찾기다. 관찰·후보 모으기만 말하면 목표 분해기가 "엔드포인트 정리"를 목표로 만들고 Planner가 탐색이
// 끝나자마자 달성으로 마감한다(2026-11-14 소유 Juice Shop 회차). 인가(IDOR·접근통제)를 먼저 적고, 탐색은 수단이라고 적는다.
func TestURLDiagnosisGoalStatesVulnerabilityObjective(t *testing.T) {
	for _, mode := range []string{"", diagnosisflow.Auto, diagnosisflow.Manual} {
		for _, methods := range [][]string{{"GET", "HEAD"}, {"GET", "POST"}} {
			got := urlDiagnosisGoal("https://owned.example", mode, methods, nil, nil)
			for _, w := range []string{"find its security vulnerabilities", "Objective: find vulnerabilities", "actual request evidence", "Test authorization first", "IDOR", "broken access control", "other web vulnerability types", "Endpoint discovery and mapping are a means, not the objective", "not when it has been mapped", "unconfirmed review candidate"} {
				if !strings.Contains(got, w) {
					t.Fatalf("mode %q methods %v: missing %q in %q", mode, methods, w, got)
				}
			}
			// 관찰·후보만 모으라는 옛 문장(결정안 §3에서 지우기로 한 "후보만" 고정)이 남지 않는다.
			for _, a := range []string{"Collect only", "observations and manual-review candidates only", "labels:"} {
				if strings.Contains(got, a) {
					t.Fatalf("mode %q methods %v: unexpected %q", mode, methods, a)
				}
			}
			// 제품 fixture 모델(cmd/product-fixture)이 목표에서 대상을 찾는 문장 머리는 그대로다.
			if !regexp.MustCompile(`Inspect the approved (?:read-only )?HTTPS target (https://owned\.example)`).MatchString(got) {
				t.Fatalf("goal prefix changed: %q", got)
			}
		}
	}
}

// 결속된 시험 계정이 있으면 Planner가 계정을 바꿔 보는 인가 intent를 세울 수 있게 라벨(이름만)을 적는다. 세션·자격 값은 없다.
func TestURLDiagnosisGoalNamesBoundTestAccounts(t *testing.T) {
	auth := &server.E2HTTPFileAuth{RuleRef: "auth-prep", Accounts: []server.E2HTTPFileAuthAccount{
		{Label: "tester-b", Credential: server.E2HTTPFilePin{File: "/run/credential-b", SHA256: strings.Repeat("b", 64)}},
		{Label: "tester-a", Credential: server.E2HTTPFilePin{File: "/run/credential-a", SHA256: strings.Repeat("a", 64)}},
	}}
	labels := urlGoalAccountLabels(auth)
	if !slices.Equal(labels, []string{"tester-a", "tester-b"}) || urlGoalAccountLabels(nil) != nil {
		t.Fatalf("labels %v", labels)
	}
	got := urlDiagnosisGoal("https://owned.example", diagnosisflow.Auto, []string{"GET"}, nil, labels)
	if !strings.Contains(got, "labels: tester-a, tester-b") || !strings.Contains(got, "compare what each account can access") {
		t.Fatalf("accounts not named: %q", got)
	}
	for _, a := range []string{"/run/credential", strings.Repeat("a", 64), "auth-prep"} {
		if strings.Contains(got, a) {
			t.Fatalf("goal carries account binding detail %q", a)
		}
	}
}

// 목표 문장은 승인 경로 전체를 같은 origin의 절대 URL로 점검 주소 뒤에 알리고, 점검 주소는 그중 한 시작점이라고 적는다
// (VAmPI 2차 회차: 모델이 점검 주소 경로를 대상 전체로 여겨 다른 승인 경로를 한 번도 요청하지 않았다).
func TestURLDiagnosisGoalListsApprovedPaths(t *testing.T) {
	paths := []string{"/api/v1", "/openapi.json", "/static/main.js", "=/"}
	for _, mode := range []string{"", diagnosisflow.Auto, diagnosisflow.Manual} {
		got := urlDiagnosisGoal("https://owned.example:8443/api/v1", mode, []string{"GET", "HEAD"}, paths, nil)
		for _, w := range []string{
			"Approved paths on this origin, space-separated: https://owned.example:8443/api/v1 https://owned.example:8443/openapi.json https://owned.example:8443/static/main.js https://owned.example:8443/ (exact) .",
			"except a URL marked (exact), which covers only that path without a query string",
			"not the whole target: explore and test every approved path",
		} {
			if !strings.Contains(got, w) {
				t.Fatalf("mode=%q missing %q", mode, w)
			}
		}
		if strings.Index(got, "https://owned.example:8443/api/v1 through") > strings.Index(got, "Approved paths") {
			t.Fatal("the target URL must come before the approved path list")
		}
	}
	if strings.Contains(urlDiagnosisGoal("https://owned.example", "", []string{"GET"}, nil, nil), "Approved paths") {
		t.Fatal("no approved paths must not produce an empty list sentence")
	}
}

// 실행 단계 감독자가 유효 선언의 경로 ID 조회 틀을 받아야 회차 마감의 주장 요청 고르기에 쓸 수 있다.
// 선언이 없는 회차에는 이 설정을 건너뛴다. 준비 단계 감독자 설정만으로는 회차 기록에 닿지 않는다.
func TestURLExecutionSupervisorBindsDeclaredObjectPaths(t *testing.T) {
	r, _, target, _ := declarationTestTarget(t)
	l := connectionTestProfile(r, r.records[target.ID])
	book := "/app/notes/" + e3contract.IDPlaceholder
	newBindings := func() urlSupervisorBindings {
		return newURLSupervisorBindings(strings.Repeat("a", 64), strings.Repeat("b", 64), l)
	}
	configure := func(bindings urlSupervisorBindings) *server.FirstDiagnosisSupervisor {
		t.Helper()
		supervisor := &server.FirstDiagnosisSupervisor{}
		d := &launchedDiagnosis{supervisor: supervisor}
		if err := bindings.configureExecutionSupervisor(d, time.Now().Add(time.Minute), 0, server.FirstDiagnosisE3Hooks{}); err != nil {
			t.Fatalf("실행 감독자 설정: %v", err)
		}
		return supervisor
	}
	if err := configure(newBindings()).SetDeclaredObjectPaths([]string{book}); err != nil {
		t.Fatalf("선언 없는 실행 감독자에 경로 틀이 설정됨: %v", err)
	}
	if _, err := r.putDeclaration("ARTEX", target.ID, target.Revision, declarationTestInput()); err != nil {
		t.Fatal(err)
	}
	bindings := newBindings()
	if !slices.Equal(bindings.objectPaths, []string{book}) {
		t.Fatalf("유효 선언의 경로 ID 조회 틀 = %v", bindings.objectPaths)
	}
	// 준비 뒤 선언이 만료돼도 실행 감독자는 준비 때 붙잡은 경로 틀을 쓴다.
	r.now = func() time.Time { return target.ExpiresAt }
	if got := urlDeclaredObjectPaths(l); got != nil {
		t.Fatalf("만료된 선언이 새 실행에 남음: %v", got)
	}
	if err := configure(bindings).SetDeclaredObjectPaths([]string{book}); err == nil {
		t.Fatal("준비 때 붙잡은 경로 ID 조회 틀이 실행 감독자에 설정되지 않음")
	}
	// Execute 전체는 외부 설치·모델이 필요하므로, 준비 때 만든 결속을 실행 감독자 호출에 그대로 쓰는 지점도 묶는다.
	source, err := os.ReadFile("url_preparation_runtime.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range []string{
		"bindings := newURLSupervisorBindings(goalCommonSHA, goalProductSHA, l)",
		"bindings.configureExecutionSupervisor(d, closeAt, drain, e3Confirmation)",
	} {
		if !strings.Contains(string(source), call) {
			t.Fatalf("Execute에서 준비·실행 감독자 결속이 끊김: %q", call)
		}
	}
}

// 러너 작업 본문 검사(scripts/eval/runner_engine.py task_request)와 같은 정규식으로 볼 때, 점이 든 경로가 있어도 본문의
// URL은 모두 점검 주소와 같은 origin이고 URL 밖에는 IP·도메인 꼴이 없다. 원본 parseTarget(server/server.go)이 잡는 첫
// URL은 점검 주소다(엔진은 설명+" "+목표에서 첫 URL로 대상을 심는다).
func TestURLDiagnosisGoalTargetParsing(t *testing.T) {
	reURL := regexp.MustCompile(`https?://[^\s'"]+`)
	reIP := regexp.MustCompile(`\b((?:\d{1,3}\.){3}\d{1,3})(?::(\d{1,5}))?`)
	reDomain := regexp.MustCompile(`\b((?:[a-zA-Z0-9-]+\.)+[a-zA-Z]{2,})(?::(\d{1,5}))?`)
	target := "https://owned.example:8443/api/v1"
	paths := []string{"/api/v1", "/openapi.json", "/static/main.js", "/docs/v2.0", "=/"}
	for _, mode := range []string{"", diagnosisflow.Auto} {
		goal := urlDiagnosisGoal(target, mode, []string{"GET", "HEAD"}, paths, []string{"tester-a", "tester-b"})
		text := "승인된 URL 진단 " + goal
		urls := reURL.FindAllString(text, -1)
		if len(urls) == 0 || urls[0] != target {
			t.Fatalf("mode=%q first URL %q, want the target URL", mode, urls)
		}
		for _, raw := range urls {
			if urlGoalOrigin(raw) != "https://owned.example:8443" {
				t.Fatalf("mode=%q URL %q is not on the target origin", mode, raw)
			}
		}
		rest := reURL.ReplaceAllString(text, " ")
		if m := reIP.FindString(rest); m != "" {
			t.Fatalf("mode=%q IP-like text outside URLs: %q", mode, m)
		}
		if m := reDomain.FindString(rest); m != "" {
			t.Fatalf("mode=%q domain-like text outside URLs: %q", mode, m)
		}
		// 맨 경로로 렌더하면 이 검사에 걸린다는 것을 함께 고정한다(회귀 방지).
		if reDomain.FindString(" /openapi.json ") == "" {
			t.Fatal("bare dotted path must look like a domain to the runner regex")
		}
	}
}

// 시험했다고 볼 범위를 일반 문장으로 적는다(판정 아님, IDOR 확정은 E③ 몫). 대상 특정 경로·이름은 넣지 않는다.
func TestURLDiagnosisGoalStatesAuthorizationTestScope(t *testing.T) {
	got := urlDiagnosisGoal("https://owned.example", diagnosisflow.Auto, []string{"GET"}, []string{"/"}, []string{"tester-a", "tester-b"})
	for _, w := range []string{
		"IDOR is tested when the same object on an endpoint that requires authentication is requested with each test account's session and the responses are compared",
		"broken access control is tested when a function meant for another role is requested with a session that lacks that role and with no session",
		"Reading data that any unauthenticated client can read does not by itself test IDOR or access control",
	} {
		if !strings.Contains(got, w) {
			t.Fatalf("missing %q", w)
		}
	}
}

// 공통 부분(승인 경로·목적·보고)은 원본(B) 작업 본문에도 바이트까지 같게 들어간다. 제품 목표 = 제품 전용 앞부분 + 공통 +
// 제품 전용 끝 문장이고, 공통 부분은 E②·워크플로·메서드 같은 제품 전용 문장을 담지 않으며, 예시 입력의 결과가 고정 파일과
// 같다(평가 러너가 같은 파일로 대조).
func TestURLDiagnosisCommonGoalIsSharedAndPinned(t *testing.T) {
	target, paths, labels := "https://owned.example:8443/api/v1", []string{"/api/v1", "/openapi.json", "=/"}, []string{"tester-a", "tester-b"}
	for _, mode := range []string{"", diagnosisflow.Auto, diagnosisflow.Manual} {
		for _, methods := range [][]string{{"GET", "HEAD"}, {"GET", "POST"}} {
			full, common, product := urlDiagnosisGoalParts(target, mode, methods, paths, labels, false)
			if common != urlDiagnosisCommonGoal("https://owned.example:8443", paths, labels, false) || !strings.Contains(full, common) || strings.Replace(full, common, "", 1) != product {
				t.Fatalf("mode=%q methods=%v: goal is not product prefix + shared text + product tail", mode, methods)
			}
			for _, only := range []string{"E2", "Workbench", "workflow", "Approved methods"} {
				if strings.Contains(common, only) {
					t.Fatalf("shared text carries product-only text %q", only)
				}
			}
		}
	}
	want, err := os.ReadFile(filepath.Join("testdata", "goal-common-example.txt"))
	if got := urlDiagnosisCommonGoal("https://owned.example:8443", paths, labels, false); err != nil || string(want) != got+"\n" {
		t.Fatalf("shared goal text differs from testdata/goal-common-example.txt (update both the file and the evaluation runner's B task text together): err=%v", err)
	}
}

// 계정 문장은 로그인 방식을 따른다. 프로그램 로그인 회차는 host가 세션을 준다는 원본(B)과 같은 문장이고, 모델 직접 로그인
// 회차(Auth.ModelLogin)는 host가 로그인하지 않으므로 Worker가 등록 계정으로 직접 로그인한다는 문장과 Planner 계정 요약 제목을
// 쓴다. 모델 직접 로그인 판도 고정 파일로 바이트를 잡는다. 계정이 없으면 두 판이 같다(공식 측정 회차 불변).
func TestURLDiagnosisCommonGoalAccountSentenceFollowsLoginMode(t *testing.T) {
	paths, labels := []string{"/api/v1", "/openapi.json", "=/"}, []string{"tester-a", "tester-b"}
	host := urlDiagnosisCommonGoal("https://owned.example:8443", paths, labels, false)
	model := urlDiagnosisCommonGoal("https://owned.example:8443", paths, labels, true)
	if !strings.Contains(host, "The host logs in owned disposable test accounts (labels: tester-a, tester-b)") || strings.Contains(host, "Workers log in themselves") {
		t.Fatalf("program-login sentence changed: %q", host)
	}
	for _, w := range []string{"Workers log in themselves with the registered test accounts (labels: tester-a, tester-b)", "the host does not log them in", "[Registered test accounts for this run]", "compare what each account can access"} {
		if !strings.Contains(model, w) {
			t.Fatalf("model-login sentence missing %q: %q", w, model)
		}
	}
	if strings.Contains(model, "gives Workers their sessions") {
		t.Fatal("model-login run still says the host gives sessions")
	}
	want, err := os.ReadFile(filepath.Join("testdata", "goal-common-model-login-example.txt"))
	if err != nil || string(want) != model+"\n" {
		t.Fatalf("model-login shared goal differs from testdata/goal-common-model-login-example.txt: err=%v", err)
	}
	if urlDiagnosisCommonGoal("https://owned.example:8443", paths, nil, true) != urlDiagnosisCommonGoal("https://owned.example:8443", paths, nil, false) {
		t.Fatal("login mode changed the goal of a run without accounts")
	}
	full, common, _ := urlDiagnosisGoalParts("https://owned.example:8443/api/v1", diagnosisflow.Auto, []string{"GET"}, paths, labels, true)
	if common != model || !strings.Contains(full, model) {
		t.Fatal("goal parts do not carry the model-login shared text")
	}
	auth := &server.E2HTTPFileAuth{ModelLogin: true}
	if !urlGoalModelLogin(auth) || urlGoalModelLogin(&server.E2HTTPFileAuth{}) || urlGoalModelLogin(nil) {
		t.Fatal("model login flag not read from the bound auth")
	}
	// 실행 준비가 쓰는 함수: 결속 인증 하나에서 라벨과 로그인 방식을 같이 읽는다.
	var job diagnosisprep.Job
	job.Input.TargetURL, job.Input.WorkflowMode = "https://owned.example:8443/api/v1", diagnosisflow.Auto
	job.Scope = &diagnosisprep.Scope{Methods: []string{"GET"}, PathPrefixes: paths}
	accounts := []server.E2HTTPFileAuthAccount{{Label: "tester-b"}, {Label: "tester-a"}}
	if _, common, _ := urlDiagnosisGoalForRun(job, &server.E2HTTPFileAuth{ModelLogin: true, Accounts: accounts}); common != model {
		t.Fatal("run goal ignores the model-login binding")
	}
	if _, common, _ := urlDiagnosisGoalForRun(job, &server.E2HTTPFileAuth{RuleRef: "auth-prep", Accounts: accounts}); common != host {
		t.Fatal("run goal of a program-login binding changed")
	}
}

// 제품 진단 고정 목표는 작업 목표 문장(공통 부분)의 '시험했다고 볼 조건'을 바이트 그대로 담는다. IDOR은 계정 둘 이상,
// 접근통제는 하나 이상일 때만 두고, 그 밖의 유형 목표는 늘 있다(계정 없는 회차가 증명할 수 없는 목표 때문에 시간 상한까지
// 가지 않게).
func TestURLDiagnosisGoalSpecsCarryTaskGoalConditions(t *testing.T) {
	common := urlDiagnosisCommonGoal("https://owned.example", []string{"/"}, []string{"tester-a", "tester-b"}, false)
	for _, piece := range []string{goalIDORTested, goalAccessControlTested, goalPublicReadNotTested, goalTestedOnlyWhen, goalIDORDefinition, goalAccessControlDefinition, goalOtherTypes} {
		if !strings.Contains(common, piece) {
			t.Fatalf("task goal does not contain the shared piece %q", piece)
		}
	}
	for _, tc := range []struct {
		name     string
		accounts []string
		classes  []string
	}{
		{"two-accounts", []string{"tester-a", "tester-b"}, []string{"IDOR", "Broken Access Control", agent.GoalClassOtherTypes, agent.GoalClassSessionConfig}},
		{"one-account", []string{"tester-a"}, []string{"Broken Access Control", agent.GoalClassOtherTypes, agent.GoalClassSessionConfig}},
		{"no-accounts", nil, []string{agent.GoalClassOtherTypes, agent.GoalClassSessionConfig}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			goals := urlDiagnosisGoalSpecs(tc.accounts)
			var classes []string
			for _, g := range goals {
				classes = append(classes, g.VulnClass)
				// 준비 서버는 상한을 넘는 고정 목표가 있으면 실행을 거절한다(validFirstDiagnosisGoals).
				if len(g.Text) > server.MaxFirstDiagnosisGoalTextBytes {
					t.Fatalf("%q goal exceeds preparation limit: %d bytes", g.VulnClass, len(g.Text))
				}
				// 목표는 '시험했다'가 조건이지 '취약점을 찾았다'가 아니다(발견이 없어도 닫힌다).
				if !strings.Contains(g.Text, "This goal is met once that testing has been done, whether or not a vulnerability is found.") {
					t.Fatalf("goal can only close on a finding: %q", g.Text)
				}
				// 접근통제 목표는 대상에 해당 기능이 없을 때 확인 범위를 적은 사실로 닫을 수 있다(늘 시간 상한까지 가지 않게).
				// 그 길은 실제 보낸 요청·응답 근거로만, 탐색 전이나 처음 찾기 결과만으로는 안 된다고 적혀 있어야 한다. IDOR 목표는
				// 프로그램이 교차 계정 요청 기록으로만 받으므로(2026-12-03) 그 길이 없고, 받는 조건을 적는다.
				if g.VulnClass == agent.GoalClassIDOR && (strings.Contains(g.Text, "none of them") || !strings.Contains(g.Text, "request records show a cross-account object request")) {
					t.Fatalf("IDOR goal does not state the recorded-proof condition: %q", g.Text)
				}
				// E② 값 주인 규칙(직접 가입 계정 = 세션 없음, 앞서 URL에 넣은 값)을 목표에도 알린다(12/9 NodeGoat 거절 10번).
				// 세션 없는 대조(D9, 2026-12-11): 짝의 URL이 세션 없이 막혀야 받는다는 조건을 값 주인 규칙 앞에 둔다.
				if g.VulnClass == agent.GoalClassIDOR && (!strings.Contains(g.Text, goalIDORSessionlessProof+" "+goalIDORValueRules) || strings.Contains(common, goalIDORSessionlessProof) ||
					!strings.Contains(goalIDORSessionlessProof, "refused with no session (401, 403, a redirect, or 404 while the account got 200)") ||
					!strings.Contains(goalIDORSessionlessProof, "a 2xx with no session means the object is public")) {
					t.Fatalf("IDOR goal does not state the session-less contrast: %q", g.Text)
				}
				if g.VulnClass == agent.GoalClassIDOR && (!strings.HasSuffix(g.Text, goalIDORValueRules) ||
					!strings.Contains(goalIDORValueRules, "has no registered account reference") ||
					!strings.Contains(goalIDORValueRules, "never count as evidence, even if a registered account sees them later") ||
					!strings.Contains(goalIDORValueRules, "first exact request (method and URL)") ||
					!strings.Contains(goalIDORValueRules, "or repeats of that request")) {
					t.Fatalf("IDOR goal does not state the value-owner rules: %q", g.Text)
				}
				if g.VulnClass == "Broken Access Control" && (!strings.Contains(g.Text, "actually requested with the test account sessions and their responses show that none of them") ||
					!strings.Contains(g.Text, "Not having explored or tested yet, or the results of the first discovery intent alone, never meet it.")) {
					t.Fatalf("authorization goal not-applicable closure is not narrowed: %q", g.Text)
				}
				switch g.VulnClass {
				case "IDOR":
					if !strings.Contains(g.Text, goalTestedOnlyWhen+": "+goalIDORTested+". "+goalPublicReadNotTested) || strings.Contains(g.Text, goalAccessControlTested) {
						t.Fatalf("IDOR goal lost its tested condition: %q", g.Text)
					}
					for _, label := range tc.accounts {
						if !strings.Contains(g.Text, label) {
							t.Fatalf("IDOR goal does not name account %q", label)
						}
					}
				case "Broken Access Control":
					if !strings.Contains(g.Text, goalTestedOnlyWhen+": "+goalAccessControlTested+". "+goalPublicReadNotTested) || strings.Contains(g.Text, goalIDORTested) {
						t.Fatalf("access control goal lost its tested condition: %q", g.Text)
					}
					// 같은 역할 계정끼리 같은 응답·관리자 경로 없음만으로 '다른 역할 기능 없음'을 닫지 않게, 기능이 하는 일로 판단한다
					// (12/10 NodeGoat 3차). 접근통제 목표 끝에만 붙고 원본(B)과 같은 작업 목표 문장에는 없다.
					if !strings.HasSuffix(g.Text, " "+goalAccessControlRoleJudgement) || strings.Contains(common, goalAccessControlRoleJudgement) {
						t.Fatalf("access control goal role judgement: %q", g.Text)
					}
					// prove_goal은 이 목표를 admin 아닌 시험 계정 세션과 세션 없는(막힌) 요청이 같은 URL에 있을 때만 받는다(server
					// goalEvidence, D9 2026-12-11). 목표 문장도 그 조건을 말하고, 작업 목표 문장(원본(B)과 같은 본문)에는 없다.
					if !strings.Contains(g.Text, " "+goalAccessControlRecordedProof+" "+goalAccessControlRoleJudgement) || strings.Contains(common, goalAccessControlRecordedProof) ||
						!strings.Contains(goalAccessControlRecordedProof, "non-admin test session") || !strings.Contains(goalAccessControlRecordedProof, "refused with no session") {
						t.Fatalf("access control goal recorded proof: %q", g.Text)
					}
					for _, want := range []string{
						"Matching responses from test accounts with the same role do not show that a function is meant for that role",
						"the absence of an admin path does not show that no function for another role exists",
						"Judge each discovered function by its normal purpose",
						"intended to list or manage records across accounts, edit another account's records, or change application-wide settings",
						"include any such function used by a test account in this run",
						"solely by changing an object ID in an own-record endpoint is an object-level IDOR observation",
						"not by itself evidence that the function is meant for another role",
						"Test a suspected function for another role with a session lacking that role and with no session",
						"If a required write is denied by policy, record that function and denial as untested, then move to another function instead of retrying",
					} {
						if !strings.Contains(goalAccessControlRoleJudgement, want) {
							t.Fatalf("access control role judgement lacks %q", want)
						}
					}
				case agent.GoalClassOtherTypes:
					// 계정 없는 회차(평가 포함)에도 남는 목표라 계정·세션이 있어야 닫히는 조건이 없다.
					if !strings.Contains(g.Text, goalOtherTypes) || strings.Contains(g.Text, "IDOR") || strings.Contains(g.Text, "session") || strings.Contains(g.Text, "account") {
						t.Fatalf("other-type goal: %q", g.Text)
					}
					// 표면별 시험 목록은 제품 고정 목표에만 있다. 작업 목표 문장(원본(B)과 같은 본문)에는 없어야 한다.
					if !strings.Contains(g.Text, goalOtherTypesCoverage+" "+goalMetWithoutFinding) || strings.Contains(common, goalOtherTypesCoverage) {
						t.Fatalf("other-type goal coverage list: %q", g.Text)
					}
					// prove_goal은 이 목표를 시험 범위 기록·E② 전송 기록으로 확인한 뒤에만 받는다(최민준 리뷰 2026-12-09, 작업 54).
					// 목표 문장은 그 확인과 같은 조건을 말해야 한다.
					if !strings.Contains(g.Text, goalOtherTypesClosure) || !strings.Contains(g.Text, "record_coverage covers every endpoint asset") ||
						!strings.Contains(g.Text, "an endpoint recorded as tried needs a request in this run") {
						t.Fatalf("other-type goal closure: %q", g.Text)
					}
					// mass assignment 효과는 같은 경로 조회만이 아니라 그 기록을 보여 주는 모든 읽기에서 찾는다(12/9 VAmPI 누락).
					if !strings.Contains(g.Text, "mass assignment of fields that only reads show, checked in every read of that record, not just one") ||
						strings.Contains(g.Text, "matching read response") {
						t.Fatalf("other-type goal mass assignment check: %q", g.Text)
					}
				case agent.GoalClassSessionConfig:
					// 세션 처리·요청 위조·보안 설정·데이터 노출(작업 73 A4). 장부 네 유형을 표면별로 적고, 같은 장부로 닫힌다는
					// 조건을 그 밖 유형 목표와 같은 문장으로 말한다. 작업 목표 문장(원본(B)과 같은 본문)에는 없다. 세션 처리는 받은
					// 응답의 쿠키 속성만 보고 로그아웃·새 로그인을 보내지 말라고 한다(공유 세션, 윤재상 #1298 P2). 응답 헤더 사실 칸(A4b)을
					// 가리킨다.
					if !strings.Contains(g.Text, goalSessionConfig) || !strings.Contains(g.Text, goalSessionConfigCoverage+" "+goalOtherTypesClosure+" "+goalMetWithoutFinding) ||
						strings.Contains(common, goalSessionConfigCoverage) || strings.Contains(g.Text, "IDOR") || strings.Contains(g.Text, "after logout") ||
						strings.Contains(g.Text, "changes at login") {
						t.Fatalf("session and configuration goal: %q", g.Text)
					}
					for _, piece := range []string{"(session handling;", "(request forgery)", "(security configuration)", "(data exposure)",
						"do not send logout or extra login requests", "response_headers in each Bash result"} {
						if !strings.Contains(g.Text, piece) {
							t.Fatalf("session and configuration goal lacks %q: %q", piece, g.Text)
						}
					}
				default:
					t.Fatalf("unexpected goal class %q", g.VulnClass)
				}
			}
			if !slices.Equal(classes, tc.classes) {
				t.Fatalf("goal classes %v, want %v", classes, tc.classes)
			}
		})
	}
}

// 회차 마감의 주장 요청 고르기에 넘길 선언 틀은 경로 ID 조회 틀만이다(질의 ID 조회·빈 틀 제외, 같은 틀은 한 번).
func TestDeclaredObjectReadPaths(t *testing.T) {
	book, user := "/books/v1/"+e3contract.IDPlaceholder, "/users/v1/"+e3contract.IDPlaceholder
	d := e3contract.Declaration{Types: []e3contract.TypeDeclaration{
		{Type: "book", Read: e3contract.ReadSpec{PathTemplate: book}},
		{Type: "book-copy", Read: e3contract.ReadSpec{PathTemplate: book}},
		{Type: "order", Read: e3contract.ReadSpec{PathTemplate: "/orders", IDQuery: "order_id"}},
		{Type: "empty"},
		{Type: "user", Read: e3contract.ReadSpec{PathTemplate: user}},
	}}
	if got := declaredObjectReadPaths(d); !slices.Equal(got, []string{book, user}) {
		t.Fatalf("선언 객체 조회 틀 = %v", got)
	}
	if got := declaredObjectReadPaths(e3contract.Declaration{}); got != nil {
		t.Fatalf("선언 종류 없음 = %v", got)
	}
	if got := urlDeclaredObjectPaths(&urlLoadedProfile{}); got != nil {
		t.Fatalf("제품 대상 아님 = %v", got)
	}
	r, _, target, _ := declarationTestTarget(t)
	l := connectionTestProfile(r, r.records[target.ID])
	if got := urlDeclaredObjectPaths(l); got != nil {
		t.Fatalf("선언 전 대상 = %v", got)
	}
	if _, err := r.putDeclaration("ARTEX", target.ID, target.Revision, declarationTestInput()); err != nil {
		t.Fatal(err)
	}
	if got := urlDeclaredObjectPaths(l); !slices.Equal(got, []string{"/app/notes/" + e3contract.IDPlaceholder}) {
		t.Fatalf("유효 선언의 경로 ID 조회 틀 = %v", got)
	}
	r.now = func() time.Time { return target.ExpiresAt }
	if got := urlDeclaredObjectPaths(l); got != nil {
		t.Fatalf("만료된 대상의 선언 틀 = %v", got)
	}
}

// 인가 목표 문장은 준비 서버가 받는 크기여야 한다(server.ValidFirstDiagnosisGoals — 넘으면 실행 시작이 실패한다). IDOR 목표는 계정
// 라벨을 실어 계정이 많을수록 길어진다. D9(2026-12-11) 세션 없는 대조 문장은 넣어도 상한 안일 때만 넣으므로, D9 전에 시작되던
// 계정 구성(32자 라벨 13개까지)은 그대로 시작돼야 한다(#1322 이동찬 P2: 늘 넣으면 9개부터 막힘). 평가 회차처럼 짧은 라벨 둘이면
// 문장이 들어간다. 접근통제 목표는 라벨을 싣지 않아 계정 수와 무관하게 상한 안이다.
func TestAuthorizationGoalTextsWithinPreparationLimit(t *testing.T) {
	sessionless := goalIDORSessionlessProof + " "
	accepted := 0
	var sizes []string
	for n := 1; n <= diagnosisprep.MaxTargetAccounts; n++ {
		labels := make([]string, n)
		for i := range labels {
			labels[i] = fmt.Sprintf("%c%031d", 'a'+i, i)
			if !diagnosisprep.ValidAccountLabel(labels[i]) || len(labels[i]) != 32 {
				t.Fatalf("label %q is not a valid 32-byte label", labels[i])
			}
		}
		var idor, access string
		goals := urlDiagnosisGoalSpecs(labels)
		for _, g := range goals {
			switch g.VulnClass {
			case agent.GoalClassIDOR:
				idor = g.Text
			case agent.GoalClassAccessControl:
				access = g.Text
			}
		}
		if access == "" || len(access) > server.MaxFirstDiagnosisGoalTextBytes {
			t.Fatalf("%d labels: access control goal is %d bytes", n, len(access))
		}
		if n < goalIDORMinAccounts {
			if idor != "" {
				t.Fatalf("IDOR goal with %d account", n)
			}
			continue
		}
		// D9 전 IDOR 목표 = 세션 없는 대조 문장이 없는 문장.
		before := strings.Replace(idor, sessionless, "", 1)
		with := strings.Contains(idor, sessionless)
		if !with && len(before)+len(sessionless) <= server.MaxFirstDiagnosisGoalTextBytes {
			t.Fatalf("%d labels: session-less sentence dropped although it fits (%d bytes)", n, len(before)+len(sessionless))
		}
		if len(before) <= server.MaxFirstDiagnosisGoalTextBytes {
			// D9 전에 받던 구성은 지금도 받아야 한다.
			if !server.ValidFirstDiagnosisGoals(goals) {
				t.Fatalf("%d labels: preparation server refuses goals it accepted before D9 (IDOR %d bytes)", n, len(idor))
			}
			accepted = n
		}
		if with && len(idor) > server.MaxFirstDiagnosisGoalTextBytes {
			t.Fatalf("%d labels: IDOR goal with the session-less sentence is %d bytes", n, len(idor))
		}
		sizes = append(sizes, fmt.Sprintf("%d:%d/%d/%t", n, len(before), len(idor), with))
	}
	t.Logf("labels:before/now/sentence %s; access control %d bytes", strings.Join(sizes, " "), len(urlDiagnosisGoalSpecs([]string{"a"})[0].Text))
	// 32자 라벨 13개까지 D9 전에도 받았다(이동찬 P2 재현: 9개부터 2066바이트로 막힘).
	if accepted != 13 {
		t.Fatalf("accepted up to %d labels of 32 bytes, want 13", accepted)
	}
	for _, labels := range [][]string{{"rh_tester_a", "rh_tester_b"}, {"crapi_a", "crapi_b"}, {"user1", "user2"}} {
		goals := urlDiagnosisGoalSpecs(labels)
		if !server.ValidFirstDiagnosisGoals(goals) || !strings.Contains(goals[0].Text, sessionless+goalIDORValueRules) {
			t.Fatalf("labels %v: IDOR goal lacks the session-less sentence: %q", labels, goals[0].Text)
		}
	}
}

// 세션 없는 대조 문장을 넣은 IDOR 목표가 정확히 상한(2048바이트)이면 준비 서버가 받으므로 문장을 넣는다(감독 #1322 변이 G23:
// 경계 사례가 없어 `<=`를 `<`로 바꿔도 안 잡혔다). 32자 라벨 여덟에 라벨 하나를 더해, 문장을 넣은 목표가 정확히 상한이 되게 맞춘다.
func TestIDORGoalSessionlessSentenceAtExactLimit(t *testing.T) {
	labels := make([]string, 8)
	for i := range labels {
		labels[i] = fmt.Sprintf("%c%031d", 'a'+i, i)
	}
	eight := idorGoalText(labels)
	if !strings.Contains(eight, goalIDORSessionlessProof) {
		t.Fatalf("eight 32-byte labels lost the session-less sentence (%d bytes)", len(eight))
	}
	// 라벨 하나를 더하면 ", " + 라벨만큼 늘어난다.
	need := server.MaxFirstDiagnosisGoalTextBytes - len(eight) - len(", ")
	if need < 1 || need > 32 {
		t.Fatalf("cannot reach the limit with one more label: need %d bytes (goal text changed; adjust the label count)", need)
	}
	last := "z" + strings.Repeat("9", need-1)
	if !diagnosisprep.ValidAccountLabel(last) {
		t.Fatalf("label %q is not valid", last)
	}
	labels = append(labels, last)
	text := idorGoalText(labels)
	if len(text) != server.MaxFirstDiagnosisGoalTextBytes || !strings.Contains(text, goalIDORSessionlessProof+" "+goalIDORValueRules) {
		t.Fatalf("goal at the limit: %d bytes, sentence=%t", len(text), strings.Contains(text, goalIDORSessionlessProof))
	}
	if !server.ValidFirstDiagnosisGoals(urlDiagnosisGoalSpecs(labels)) {
		t.Fatal("preparation server refuses the goal at exactly the limit")
	}
	// 한 바이트 넘으면 문장을 뺀다.
	labels[len(labels)-1] += "9"
	if over := idorGoalText(labels); strings.Contains(over, goalIDORSessionlessProof) || len(over) > server.MaxFirstDiagnosisGoalTextBytes {
		t.Fatalf("goal one byte over the limit kept the sentence: %d bytes", len(over))
	}
}
