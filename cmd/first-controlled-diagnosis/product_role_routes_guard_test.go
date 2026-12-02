//go:build linux

package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// productRouterFiles는 제품 설치에서 관리 API(product_api)와 준비 서비스(product_runtime)가 받는 HTTP 경로를 정하는
// 파일이다. 관리 API의 제품 경로·작업 경로 허용 목록·준비 서비스 다리·저장 보고서 mux·실행 중 화면 경로가 여기 있다.
// 새 제품 경로 파일을 만들면 여기에 더한다(아래 TestProductRouterFilesListed가 "/api/product/" 파일 누락을 잡는다).
var productRouterFiles = []string{
	"../../server/product_http.go",
	"../../server/product_release_http.go",
	"../../server/product_workflow_http.go",
	"../../server/product_targets_http.go",
	"../../server/diagnosis_url_management.go",
	"../../server/diagnosis_management_bridge.go",
	"../../server/diagnosis_management_operations.go",
	"../../server/first_diagnosis_report.go",
	"../../server/first_diagnosis_startup.go",
	"../../server/first_diagnosis_run.go",
	"../../server/report_graph_read.go",
	"../../server/saved_request_approvals.go",
	"../../server/request_approvals_api.go",
	"../../server/product_access_map_route.go",
	"../../server/finding_verdict_detail_route.go",
	"../../server/product_verdict_list_route.go",
	"../../server/product_candidate_read.go",
	"../../server/remediation_followup.go",
	"../../server/remediation_followup_execution_http.go",
	"../../server/candidate_verification_http.go",
	"../../server/candidate_verification_cancel.go",
	"url_preparation_runtime.go",
	"url_live_views.go",
	"url_request_details.go",
}

// productRouteExclusions는 시험 표(productRoleRouteTable)에서 부르지 않는 경로 조각과 그 이유다. DB를 읽지 않거나,
// 제품 설치에서 열리지 않거나, 실행 중 회차의 엔진만 응답해 이 DB 시험으로 부를 수 없는 경로다.
var productRouteExclusions = map[string]string{
	// 경로 접두어: 조각 자체는 경로가 아니고 개별 경로를 표가 덮는다.
	"/api/":       "관리 API가 /api/ 전체를 관리 mux로 넘기는 접두어",
	"/api/tasks/": "작업 경로 접두어(개별 작업 경로는 표가 덮음)",
	// 준비 서비스 IPC만 부르는 관리 API 경로(productTargetsHTTP·productWorkflowHTTP·동의·해제는 pool을 받지 않음).
	"/api/product/targets":                   "대상 목록·등록: 준비 서비스 IPC만, DB 없음",
	"/api/product/targets/":                  "대상 하나: 준비 서비스 IPC만, DB 없음",
	"/api/product/targets/resolve":           "대상 주소 찾기: 준비 서비스 IPC만, DB 없음",
	"accounts":                               "대상 시험 계정: 준비 서비스 IPC만, DB 없음",
	"credential":                             "대상 시험 계정 자격: 준비 서비스 IPC만, DB 없음",
	"declaration":                            "대상 정책 선언: 준비 서비스 IPC만, DB 없음",
	"login":                                  "대상 로그인 방식: 준비 서비스 IPC만, DB 없음",
	"reset-confirmation":                     "대상 리셋 확인: 준비 서비스 IPC만, DB 없음",
	"approve":                                "대상 승인: 준비 서비스 IPC만, DB 없음",
	"revoke":                                 "대상 승인 철회: 준비 서비스 IPC만, DB 없음",
	"/api/product/workflows/":                "흐름 상태: 준비 서비스 IPC만, DB 없음",
	"pause":                                  "흐름 일시정지: 준비 서비스 IPC만, DB 없음",
	"resume":                                 "흐름 재개: 준비 서비스 IPC만, DB 없음",
	"selection":                              "흐름 범위 선택: 준비 서비스 IPC만, DB 없음",
	"/api/product/external-transfer-consent": "외부 전송 동의: 준비 서비스 IPC만, DB 없음",
	"/api/product/preparation/release":       "멈춘 작업 해제: 준비 서비스 IPC만, DB 없음",
	// 실행 중 회차만: 관리 API 다리가 실행 중 엔진(newURLLiveHandler)이나 실행 결속 디렉터리 파일로 넘긴다. 실행 중 엔진의
	// DB 권한은 일반 실행 역할 검사(CheckFirstDiagnosisHTTPRuntimeDatabase)와 실제·합성 회차가 본다.
	"control":                           "작업 일시정지·재개: 실행 중 엔진 제어",
	"control-policy":                    "통제 정책: 실행 결속 디렉터리 파일(liveDataView), DB 없음",
	"e2-flow":                           "전송 통제 흐름: 실행 결속 디렉터리·Host 저널 파일, DB 없음",
	"/e2-flow":                          "전송 통제 흐름: 실행 결속 디렉터리·Host 저널 파일, DB 없음",
	"requests":                          "전송 통제 흐름 요청 목록·상세: 실행 결속 디렉터리 파일, DB 없음",
	"request-approvals":                 "실행 중 승인 대기: 실행 중 엔진만 응답(저장 승인은 saved-request-approvals가 덮음)",
	"decision":                          "실행 중 승인 결정: 실행 중 엔진만 응답(후보 결정은 /decision이 덮음)",
	"stop":                              "실행 중 승인 멈춤: 실행 중 엔진만 응답",
	"/api/exploration/activity/stream":  "실행 중 활동 스트림: 실행 중 엔진만 응답(저장 활동은 /api/exploration/activity가 덮음)",
	"/api/exploration/activity/history": "실행 중 활동 이력: 실행 중 엔진만 응답",
	"/api/exploration/activity/":        "실행 중 활동 한 건: 실행 중 엔진만 응답",
	// 실행 엔진 내부 읽기 허용 목록(firstDiagnosisReadRoute): 관리 API 다리(managementBridgeTask)가 넘기지 않아 제품 경로가 아니다.
	"/api/tasks":                           "실행 엔진 내부 읽기 허용 목록(관리 API가 넘기지 않음)",
	"/api/exploration/findings":            "실행 엔진 내부 읽기 허용 목록(관리 API가 넘기지 않음)",
	"/api/exploration/findings/":           "실행 엔진 내부 읽기 허용 목록(관리 API가 넘기지 않음)",
	"/api/exploration/findings/groups":     "실행 엔진 내부 읽기 허용 목록(관리 API가 넘기지 않음)",
	"/api/exploration/findings/asset-tree": "실행 엔진 내부 읽기 허용 목록(관리 API가 넘기지 않음)",
	"/api/exploration/findings/stats":      "실행 엔진 내부 읽기 허용 목록(관리 API가 넘기지 않음)",
	"lineage":                              "실행 엔진 내부 읽기 허용 목록(관리 API가 넘기지 않음)",
	// 그 밖.
	"/api/health":  "저장 보고서 handler 상태: DB 없음(관리 API는 /api/product/health를 씀)",
	"declaration-": "판정 상세의 정책 참조 접두어(경로 아님)",
}

// productRouteTokens는 라우터 파일에서 경로 조각을 모은다: "/api/" 문자열, mux 패턴, 이름이 Prefix·Suffix·Path·Segment로
// 끝나는 경로 상수, parts[i]와 비교하는 문자열, r.URL.Path의 HasSuffix·CutSuffix 인자. 값은 처음 나온 파일:줄이다.
func productRouteTokens(t *testing.T) map[string]string {
	t.Helper()
	out := map[string]string{}
	fset := token.NewFileSet()
	add := func(tok string, pos token.Pos) {
		if i := strings.IndexByte(tok, '?'); i >= 0 {
			tok = tok[:i]
		}
		if method, rest, ok := strings.Cut(tok, " "); ok && method == strings.ToUpper(method) && strings.HasPrefix(rest, "/") {
			tok = rest
		}
		tok = strings.TrimSpace(tok)
		if tok == "" {
			return
		}
		if _, seen := out[tok]; !seen {
			p := fset.Position(pos)
			out[tok] = filepath.Base(p.Filename) + ":" + strconv.Itoa(p.Line)
		}
	}
	literal := func(e ast.Expr) (string, bool) {
		lit, ok := e.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(lit.Value)
		return s, err == nil
	}
	isParts := func(e ast.Expr) bool {
		index, ok := e.(*ast.IndexExpr)
		if !ok {
			return false
		}
		id, ok := index.X.(*ast.Ident)
		return ok && id.Name == "parts"
	}
	for _, path := range productRouterFiles {
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch v := n.(type) {
			case *ast.BasicLit:
				if s, ok := literal(v); ok && (strings.HasPrefix(s, "/api/") || strings.Contains(s, " /api/")) {
					add(s, v.Pos())
				}
			case *ast.ValueSpec:
				for i, name := range v.Names {
					if i >= len(v.Values) {
						break
					}
					s, ok := literal(v.Values[i])
					if !ok {
						continue
					}
					for _, suffix := range []string{"Prefix", "Suffix", "Path", "Segment"} {
						if strings.HasSuffix(name.Name, suffix) {
							add(s, v.Pos())
						}
					}
				}
			case *ast.BinaryExpr:
				if v.Op != token.EQL && v.Op != token.NEQ {
					return true
				}
				if s, ok := literal(v.Y); ok && isParts(v.X) {
					add(s, v.Pos())
				}
				if s, ok := literal(v.X); ok && isParts(v.Y) {
					add(s, v.Pos())
				}
			case *ast.CallExpr:
				sel, ok := v.Fun.(*ast.SelectorExpr)
				if !ok || len(v.Args) != 2 {
					return true
				}
				if pkg, ok := sel.X.(*ast.Ident); !ok || pkg.Name != "strings" ||
					sel.Sel.Name != "HasSuffix" && sel.Sel.Name != "CutSuffix" {
					return true
				}
				if s, ok := literal(v.Args[1]); ok && strings.HasPrefix(s, "/") {
					add(s, v.Pos())
				}
			}
			return true
		})
	}
	return out
}

// 라우터 파일의 경로 조각이 모두 시험 표(설치 역할로 실제 호출) 또는 이유가 있는 제외 목록에 있어야 한다. 새 경로가
// 설치 역할 시험 없이 들어오는 것을 막는다(사용자 결정 12/2). 표와 제외 목록에 남은 조각이 소스에 없으면 그것도 실패한다.
func TestProductRouteTokensCovered(t *testing.T) {
	found := productRouteTokens(t)
	covered := map[string]bool{}
	for _, route := range productRoleRouteTable {
		for _, tok := range route.Tokens {
			covered[tok] = true
		}
	}
	var missing, stale []string
	for tok, at := range found {
		if !covered[tok] && productRouteExclusions[tok] == "" {
			missing = append(missing, tok+" ("+at+")")
		}
	}
	for tok := range covered {
		if _, ok := found[tok]; !ok {
			stale = append(stale, "표: "+tok)
		}
	}
	for tok := range productRouteExclusions {
		if _, ok := found[tok]; !ok {
			stale = append(stale, "제외: "+tok)
		}
	}
	sort.Strings(missing)
	sort.Strings(stale)
	if len(missing) > 0 {
		t.Errorf("설치 역할 시험 표에도 제외 목록에도 없는 제품 경로 조각 %d개(시험을 더하거나 이유와 함께 제외):\n%s", len(missing), strings.Join(missing, "\n"))
	}
	if len(stale) > 0 {
		t.Errorf("소스에 없는 표·제외 조각 %d개(경로가 바뀌었으면 표를 고침):\n%s", len(stale), strings.Join(stale, "\n"))
	}
}

// "/api/product/" 경로를 다루는 server·cmd 파일은 모두 라우터 파일 목록에 있어야 한다(목록 밖 파일의 새 경로를 놓치지 않게).
// 준비 서비스 상태를 묻는 클라이언트 쪽 코드처럼 경로를 받지 않는 파일만 이유와 함께 뺀다.
func TestProductRouterFilesListed(t *testing.T) {
	listed := map[string]bool{}
	for _, path := range productRouterFiles {
		listed[filepath.Clean(path)] = true
	}
	notRouters := map[string]string{
		"shared_network.go": "설치 점검이 /api/product/health를 부르는 클라이언트 쪽",
	}
	var unlisted []string
	for _, dir := range []string{"../../server", "."} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || notRouters[name] != "" {
				continue
			}
			path := filepath.Clean(filepath.Join(dir, name))
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(raw), `"/api/product/`) && !listed[path] {
				unlisted = append(unlisted, path)
			}
		}
	}
	if len(unlisted) > 0 {
		t.Errorf("제품 경로를 다루지만 라우터 파일 목록에 없는 파일: %v", unlisted)
	}
}

// 표 조각은 실제 호출과 결속돼야 한다(#1081 이동찬 P2). 라우터에 새 경로가 생겼는데 표 아무 항목에 조각만 적고 부르지
// 않으면, 또는 업무 거절 경로가 SQL 전에 돌아가면 역할 시험이 실패해야 한다. PG 없이 결속 판정만 본다.
func TestProductRouteBindingRejectsUncalledTokens(t *testing.T) {
	const test = "TestProductRoutesInstalledRoles"
	table := []productRoleRoute{
		{"작업 조회", "product_api", []string{"/api/tasks/{id}/diagnosis-run", "/diagnosis-run"}},
		{"후보 결정", "product_api", []string{"/decision"}},
	}
	calls := []productRouteCall{
		{"작업 조회", "GET", "/api/tasks/12/diagnosis-run"},
		{"후보 결정", "POST", "/api/product/tasks/12/candidates/3/verifications/4/decision"},
	}
	sql := func(name string) map[string]int { return map[string]int{"product_api": 1} }
	if got := productRouteBindingProblems(table, test, calls, sql); len(got) != 0 {
		t.Fatalf("결속된 표가 실패: %v", got)
	}
	for _, c := range []struct {
		name  string
		table []productRoleRoute
		calls []productRouteCall
		sql   func(string) map[string]int
	}{
		{"부르지 않은 새 조각", append(slices.Clone(table), productRoleRoute{"작업 조회", "product_api", []string{"/api/product/new-thing"}}), calls, sql},
		{"기존 항목에 덧붙인 조각", []productRoleRoute{{"작업 조회", "product_api", []string{"/diagnosis-run", "/api/product/new-thing"}}, table[1]}, calls, sql},
		{"부르지 않은 항목", append(slices.Clone(table), productRoleRoute{"새 경로", "product_api", []string{"/api/product/new-thing"}}), calls, sql},
		{"자리 밖 마디", []productRoleRoute{{"작업 조회", "product_api", []string{"/api/tasks/{id}/other"}}, table[1]}, calls, sql},
		{"SQL 전에 돌아감", table, calls, func(name string) map[string]int {
			if name == "후보 결정" {
				return map[string]int{}
			}
			return map[string]int{"product_api": 1}
		}},
		{"다른 역할만 SQL", []productRoleRoute{{"작업 조회", "product_api+product_runtime", table[0].Tokens}, table[1]}, calls, sql},
	} {
		if got := productRouteBindingProblems(c.table, test, c.calls, c.sql); len(got) == 0 {
			t.Errorf("%s: 결속 검사가 통과함", c.name)
		}
	}
	// 다른 시험이 맡은 항목은 그 시험 이름으로만 본다.
	elsewhere := []productRoleRoute{{"프로그램 이행점검 흐름", "product_api+product_runtime", []string{"/remediation-followups"}}}
	if got := productRouteBindingProblems(elsewhere, test, nil, sql); len(got) != 0 {
		t.Errorf("다른 시험 항목을 이 시험에서 봄: %v", got)
	}
	if got := productRouteBindingProblems(elsewhere, "TestProductFollowupFlowInstalledRoles", nil, nil); len(got) == 0 {
		t.Error("이행점검 흐름 항목을 부르지 않았는데 통과함")
	}
}
