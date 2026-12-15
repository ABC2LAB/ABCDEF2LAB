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
	"../../server/candidate_session_http.go",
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
	"role":                                   "대상 시험 계정 역할 진술: 준비 서비스 IPC만, DB 없음",
	"verification-only":                      "대상 시험 계정 검증 전용 진술: 준비 서비스 IPC만, DB 없음",
	"declaration":                            "대상 정책 선언: 준비 서비스 IPC만, DB 없음",
	"login":                                  "대상 로그인 방식: 준비 서비스 IPC만, DB 없음",
	"reset-confirmation":                     "대상 리셋 확인: 준비 서비스 IPC만, DB 없음",
	"approve":                                "대상 승인: 준비 서비스 IPC만, DB 없음",
	"revoke":                                 "대상 승인 철회: 준비 서비스 IPC만, DB 없음",
	"/api/product/workflows/":                "흐름 상태: 준비 서비스 IPC만, DB 없음",
	"pause":                                  "흐름 일시정지: 준비 서비스 IPC만, DB 없음",
	"resume":                                 "흐름 재개: 준비 서비스 IPC만, DB 없음",
	"selection":                              "흐름 범위 선택: 준비 서비스 IPC만, DB 없음",
	"events":                                 "흐름 사건 이력: 관리 API는 준비 서비스 IPC만, DB 없음(준비 서비스의 product_runtime 원장 조회는 TestWorkflowEventsInstalledRuntimeRole)",
	"/api/product/external-transfer-consent": "외부 전송 동의: 준비 서비스 IPC만, DB 없음",
	"/api/product/preparation/release":       "멈춘 작업 해제: 준비 서비스 IPC만, DB 없음",
	// 실행 중 회차만: 관리 API 다리가 실행 중 엔진(newURLLiveHandler)이나 실행 결속 디렉터리 파일로 넘긴다. 실행 중 엔진의
	// DB 권한은 일반 실행 역할 검사(CheckFirstDiagnosisHTTPRuntimeDatabase)와 실제·합성 회차가 본다.
	"control":                           "작업 일시정지·재개: 실행 중 엔진 제어",
	"access-policy":                     "후보 정책 확인: 준비 서비스 handler가 설치 DSN 파일로 연 product_runtime 연결을 써 경로째 못 부름 — SQL은 '후보 정책 확인 판독(준비 서비스)' 단계가 같은 역할로 부름",
	"access-review-spec":                "후보 검토 명세 답: 정책 확인과 같은 준비 서비스 handler·DSN 연결(후보 관찰 판독 SQL 같음, DB 쓰기 없음 — 답은 보호 저널) — SQL은 '후보 정책 확인 판독(준비 서비스)' 단계가 같은 역할로 부름",
	"account-coverage":                  "계정별 진단 현황: 실행 결속 디렉터리 파일, DB 없음",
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
	"/api/health":     "저장 보고서 handler 상태: DB 없음(관리 API는 /api/product/health를 씀)",
	"GET /api/health": "저장 보고서 handler 상태: DB 없음(관리 API는 /api/product/health를 씀)",
	"declaration-":    "판정 상세의 정책 참조 접두어(경로 아님)",
}

// 경로 조각의 종류다. 역할 시험의 결속 판정(productRouteTokenMatches)이 실제로 부른 경로와 맞추는 방식을 정한다.
// 모두 경로 마디 경계에 고정한다: 정확 경로는 처음부터 끝까지, 앞부분·뒷부분은 마디 경계까지, 마디는 마디 하나 전체다.
const (
	productRouteExact   = "exact"   // mux 패턴·"/api/…" 문자열·…Path 상수: 경로 전체({id}는 한 마디, {rest...}는 남은 마디)
	productRoutePrefix  = "prefix"  // …Prefix 상수·"/"로 끝나는 "/api/…" 문자열: 경로 앞부분(마디 경계)
	productRouteSuffix  = "suffix"  // …Suffix 상수·HasSuffix·CutSuffix 인자: 경로 뒷부분(마디 경계)
	productRouteSegment = "segment" // …Segment 상수·parts[i] 비교: 경로 마디 하나
)

// productRouteToken은 조각이 처음 나온 파일:줄과 조각 종류다.
type productRouteToken struct{ At, Kind string }

// productRouteTokens는 라우터 파일에서 경로 조각을 모은다: "/api/" 문자열, mux 패턴, 이름이 Prefix·Suffix·Path·Segment로
// 끝나는 경로 상수, parts[i]와 비교하는 문자열, r.URL.Path의 HasSuffix·CutSuffix 인자. 메서드가 붙은 mux 패턴
// ("DELETE /api/…")은 메서드를 남긴다: 같은 경로의 다른 메서드는 다른 조각이다(#1081 이동찬 P2).
func productRouteTokens(t *testing.T) map[string]productRouteToken {
	return productRouteTokensFrom(t, productRouterFiles)
}

func productRouteTokensFrom(t *testing.T, files []string) map[string]productRouteToken {
	t.Helper()
	out := map[string]productRouteToken{}
	explicit := map[string]bool{}
	rank := map[string]int{productRouteExact: 0, productRoutePrefix: 1, productRouteSuffix: 2, productRouteSegment: 3}
	fset := token.NewFileSet()
	// strong은 이름·쓰임새로 종류가 정해진 조각이다. "/api/…" 문자열의 기본 종류(정확 경로)보다 앞선다. 같은 세기끼리는 더
	// 좁은 종류를 남긴다.
	add := func(tok string, pos token.Pos, kind string, strong bool) {
		if i := strings.IndexByte(tok, '?'); i >= 0 {
			tok = tok[:i]
		}
		tok = strings.TrimSpace(tok)
		if method, rest, ok := strings.Cut(tok, " "); ok && method == strings.ToUpper(method) && strings.HasPrefix(strings.TrimSpace(rest), "/") {
			tok, kind, strong = method+" "+strings.TrimSpace(rest), productRouteExact, true
		}
		if tok == "" {
			return
		}
		prev, seen := out[tok]
		switch {
		case !seen:
			p := fset.Position(pos)
			out[tok] = productRouteToken{At: filepath.Base(p.Filename) + ":" + strconv.Itoa(p.Line), Kind: kind}
		case strong && !explicit[tok], strong == explicit[tok] && rank[kind] < rank[prev.Kind]:
			prev.Kind = kind
			out[tok] = prev
		default:
			return
		}
		explicit[tok] = explicit[tok] || strong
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
	for _, path := range files {
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch v := n.(type) {
			case *ast.BasicLit:
				if s, ok := literal(v); ok && (strings.HasPrefix(s, "/api/") || strings.Contains(s, " /api/")) {
					kind := productRouteExact
					if strings.HasSuffix(s, "/") {
						kind = productRoutePrefix
					}
					add(s, v.Pos(), kind, false)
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
					for suffix, kind := range map[string]string{"Prefix": productRoutePrefix, "Suffix": productRouteSuffix, "Path": productRouteExact, "Segment": productRouteSegment} {
						if strings.HasSuffix(name.Name, suffix) {
							add(s, v.Pos(), kind, true)
						}
					}
				}
			case *ast.BinaryExpr:
				if v.Op != token.EQL && v.Op != token.NEQ {
					return true
				}
				if s, ok := literal(v.Y); ok && isParts(v.X) {
					add(s, v.Pos(), productRouteSegment, true)
				}
				if s, ok := literal(v.X); ok && isParts(v.Y) {
					add(s, v.Pos(), productRouteSegment, true)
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
					add(s, v.Pos(), productRouteSuffix, true)
				}
			}
			return true
		})
	}
	return out
}

// productRouteTokenMatches는 조각 하나가 실제로 부른 요청(메서드·쿼리 뺀 경로)과 맞는지 본다. 메서드가 붙은 조각은
// 메서드도 같아야 한다. 경로는 마디 경계에 고정한다: 정확 경로가 더 긴 경로의 부분 문자열이어도 맞지 않는다.
func productRouteTokenMatches(tok, kind, method, path string) bool {
	if m, rest, ok := strings.Cut(tok, " "); ok && strings.HasPrefix(rest, "/") {
		if m != method {
			return false
		}
		tok, kind = rest, productRouteExact
	}
	switch kind {
	case productRoutePrefix:
		base := strings.TrimSuffix(tok, "/")
		return path == base || strings.HasPrefix(path, base+"/")
	case productRouteSuffix:
		at := len(path) - len(tok)
		return strings.HasSuffix(path, tok) && (strings.HasPrefix(tok, "/") || at == 0 || path[at-1] == '/')
	case productRouteSegment:
		return !strings.Contains(tok, "/") && slices.Contains(strings.Split(path, "/"), tok)
	}
	want, got := strings.Split(tok, "/"), strings.Split(path, "/")
	for i, seg := range want {
		if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "...}") {
			return i == len(want)-1 && len(got) > i
		}
		if i >= len(got) {
			return false
		}
		if strings.HasPrefix(seg, "{") && strings.HasSuffix(seg, "}") {
			if got[i] == "" {
				return false
			}
			continue
		}
		if seg != got[i] {
			return false
		}
	}
	return len(got) == len(want)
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
			missing = append(missing, tok+" ("+at.At+", "+at.Kind+")")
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
	kinds := map[string]productRouteToken{
		"/api/tasks/{id}/diagnosis-run": {Kind: productRouteExact}, "/diagnosis-run": {Kind: productRouteSuffix},
		"/decision": {Kind: productRouteSuffix}, "candidates": {Kind: productRouteSegment}, "/api/product/tasks/": {Kind: productRoutePrefix},
	}
	table := []productRoleRoute{
		{"작업 조회", "product_api", []string{"/api/tasks/{id}/diagnosis-run", "/diagnosis-run"}},
		{"후보 결정", "product_api", []string{"/decision", "candidates", "/api/product/tasks/"}},
	}
	calls := []productRouteCall{
		{"작업 조회", "GET", "/api/tasks/12/diagnosis-run"},
		{"후보 결정", "POST", "/api/product/tasks/12/candidates/3/verifications/4/decision"},
	}
	sql := func(name string) map[string]int { return map[string]int{"product_api": 1} }
	if got := productRouteBindingProblems(table, test, calls, sql, kinds); len(got) != 0 {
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
		{"정확 경로 뒤 마디 더 있음", []productRoleRoute{{"작업 조회", "product_api", []string{"/api/tasks/{id}"}}, table[1]}, calls, sql},
		{"마디 일부만 같은 뒷부분", table, []productRouteCall{calls[0], {"후보 결정", "POST", "/api/product/tasks/12/candidates/3/verifications/4/redecision"}}, sql},
		{"마디 일부만 같은 앞부분", table, []productRouteCall{calls[0], {"후보 결정", "POST", "/api/product/tasks-old/12/candidates/3/decision"}}, sql},
		{"SQL 전에 돌아감", table, calls, func(name string) map[string]int {
			if name == "후보 결정" {
				return map[string]int{}
			}
			return map[string]int{"product_api": 1}
		}},
		{"다른 역할만 SQL", []productRoleRoute{{"작업 조회", "product_api+product_runtime", table[0].Tokens}, table[1]}, calls, sql},
	} {
		if got := productRouteBindingProblems(c.table, test, c.calls, c.sql, kinds); len(got) == 0 {
			t.Errorf("%s: 결속 검사가 통과함", c.name)
		}
	}
	// 다른 시험이 맡은 항목은 그 시험 이름으로만 본다.
	elsewhere := []productRoleRoute{{"프로그램 이행점검 흐름", "product_api+product_runtime", []string{"/remediation-followups"}}}
	if got := productRouteBindingProblems(elsewhere, test, nil, sql, kinds); len(got) != 0 {
		t.Errorf("다른 시험 항목을 이 시험에서 봄: %v", got)
	}
	if got := productRouteBindingProblems(elsewhere, "TestProductFollowupFlowInstalledRoles", nil, nil, kinds); len(got) == 0 {
		t.Error("이행점검 흐름 항목을 부르지 않았는데 통과함")
	}
}

// #1081 이동찬 P2 반례 두 개를 재현한 모양 그대로 본다. 라우터 AST에 새 경로·새 메서드를 더하고 표에는 조각만 적은 채
// 기존 호출만 있으면, 경로 대조와 결속 판정 중 하나는 실패해야 한다.
//  1. 새 정확 경로 /api/product/model을 기존 '모델 자격 등록' 행에 조각만 더함(기존 POST /api/product/model-credentials의 부분 문자열).
//  2. 라우터에 DELETE /api/product/model-credentials를 더함(기존 POST 호출만 있음).
func TestProductRouteBindingRejectsReviewCounterexamples(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "router.go")
	if err := os.WriteFile(src, []byte(`package server

import "net/http"

func routes(mux *http.ServeMux, h http.HandlerFunc) {
	mux.HandleFunc("POST /api/product/model-credentials", h)
	mux.HandleFunc("GET /api/product/model", h)
	mux.HandleFunc("DELETE /api/product/model-credentials", h)
}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	found := productRouteTokensFrom(t, []string{src})
	for _, tok := range []string{"POST /api/product/model-credentials", "GET /api/product/model", "DELETE /api/product/model-credentials"} {
		if found[tok].Kind != productRouteExact {
			t.Fatalf("라우터 조각 %q를 메서드가 붙은 정확 경로로 모으지 않음: %v", tok, found)
		}
	}
	const test = "TestProductRoutesInstalledRoles"
	calls := []productRouteCall{{"모델 자격 등록", "POST", "/api/product/model-credentials"}}
	sql := func(string) map[string]int { return map[string]int{"product_model_writer": 1} }
	ok := []productRoleRoute{{"모델 자격 등록", "product_model_writer", []string{"POST /api/product/model-credentials"}}}
	if got := productRouteBindingProblems(ok, test, calls, sql, found); len(got) != 0 {
		t.Fatalf("실제로 부른 경로가 실패: %v", got)
	}
	for name, tokens := range map[string][]string{
		"반례 1: 새 정확 경로를 기존 행에 조각만": {"POST /api/product/model-credentials", "GET /api/product/model"},
		"반례 1(메서드 없는 문자열 조각)":      {"POST /api/product/model-credentials", "/api/product/model"},
		"반례 2: 같은 경로 새 메서드":        {"POST /api/product/model-credentials", "DELETE /api/product/model-credentials"},
	} {
		table := []productRoleRoute{{"모델 자격 등록", "product_model_writer", tokens}}
		if got := productRouteBindingProblems(table, test, calls, sql, found); len(got) == 0 {
			t.Errorf("%s: 결속 검사가 통과함", name)
		}
	}
}
