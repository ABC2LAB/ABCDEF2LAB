package report

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 결정안 §5: 후속 검토 완료 결과의 사유 어휘는 E③가 실제로 내는 코드와 같아야 한다. 오라클(oracle.JudgeReason)·제품
// (e3contract.ProductReason) 상수를 소스에서 읽어 두 표와 양쪽으로 맞춘다 — 새 코드가 생기면 저장이 거절되고, 없어진 코드가
// 표에 남지 않게.
func TestAccessResultVocabularyMatchesSources(t *testing.T) {
	for _, c := range []struct {
		dir, typ string
		table    map[string]string
	}{
		{filepath.Join("..", "oracle"), "JudgeReason", accessOracleReasonText},
		{filepath.Join("..", "e3contract"), "ProductReason", accessProductReasonText},
	} {
		got := typedStringConsts(t, c.dir, c.typ)
		if len(got) == 0 {
			t.Fatalf("%s: %s 상수를 찾지 못함", c.dir, c.typ)
		}
		want := slices.Sorted(maps.Keys(c.table))
		if !slices.Equal(got, want) {
			t.Errorf("%s %s 어휘가 보고서 표와 다름\n소스 %v\n표   %v", c.dir, c.typ, got, want)
		}
		for code, text := range c.table {
			if strings.TrimSpace(text) == "" {
				t.Errorf("%s: 문구 없음", code)
			}
		}
	}
	// 저장소의 직접 INSERT도 같은 닫힌 어휘를 받는다. SQL 목록이 Go 표와 달라지면 마이그레이션 전에 잡는다.
	sqlSource, err := os.ReadFile(filepath.Join("..", "db", "diagnostic_candidate_verification.sql"))
	if err != nil {
		t.Fatal(err)
	}
	arrays := regexp.MustCompile(`(?s)<> ALL \(ARRAY\[(.*?)\]\)`).FindAllStringSubmatch(string(sqlSource), -1)
	if len(arrays) != 2 {
		t.Fatalf("DB 사유 어휘 배열 %d개, 원함 2개", len(arrays))
	}
	code := regexp.MustCompile(`'([a-z][a-z0-9_]*)'`)
	for i, table := range []map[string]string{accessOracleReasonText, accessProductReasonText} {
		found := map[string]bool{}
		for _, match := range code.FindAllStringSubmatch(arrays[i][1], -1) {
			if found[match[1]] {
				t.Errorf("DB 사유 중복: %s", match[1])
			}
			found[match[1]] = true
		}
		if got, want := slices.Sorted(maps.Keys(found)), slices.Sorted(maps.Keys(table)); !slices.Equal(got, want) {
			t.Errorf("DB 사유 어휘가 Go 표와 다름\nDB %v\nGo %v", got, want)
		}
	}
}

// typedStringConsts는 dir의 시험 아닌 Go 파일에서 typ 형 문자열 상수 값을 모은다.
func typedStringConsts(t *testing.T, dir, typ string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	fset := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			for _, spec := range gen.Specs {
				vs := spec.(*ast.ValueSpec)
				ident, ok := vs.Type.(*ast.Ident)
				if !ok || ident.Name != typ {
					continue
				}
				for _, value := range vs.Values {
					lit, ok := value.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						t.Fatalf("%s: %s 상수가 문자열 글자가 아님", name, typ)
					}
					code, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatal(err)
					}
					seen[code] = true
				}
			}
		}
	}
	return slices.Sorted(maps.Keys(seen))
}

func TestAccessResultValidFor(t *testing.T) {
	observed := func(value string, oracle ...string) DiagnosticAccessResult {
		return DiagnosticAccessResult{OracleValue: value, TargetObserved: true, TargetSent: true, OracleReasons: oracle, ProductReasons: []string{}}
	}
	sentOnly := DiagnosticAccessResult{OracleValue: "undecidable", TargetSent: true,
		OracleReasons: []string{"read_subjects_member_verified", "object_ownership_unverified"}, ProductReasons: []string{}}
	notSent := DiagnosticAccessResult{OracleValue: "undecidable", OracleReasons: []string{},
		ProductReasons: []string{"product_write_record_unavailable"}}
	recheck := DiagnosticAccessResult{OracleValue: "undecidable", TargetSent: true, OracleReasons: []string{},
		ProductReasons: []string{"product_session_expired"}}
	for _, c := range []struct {
		name, reason string
		result       DiagnosticAccessResult
		ok           bool
	}{
		{"확정", "e3_confirmed", observed("confirmed", "policy_deny_resolved", "subjects_distinct_verified", "data_nontrivial_match"), true},
		{"허용", "e3_allowed", observed("allowed", "policy_allows"), true},
		{"거부 관찰", "e3_access_denied", observed("undecidable", "object_access_denied"), true},
		{"관찰한 판단 불가", "e3_undecidable", observed("undecidable", "data_unverifiable"), true},
		{"정책 내용 불명으로 의심", "e3_undecidable", observed("suspected", "expected_access_unknown"), true},
		{"보냈지만 소유 확인 안 됨", "e3_undecidable", sentOnly, true},
		{"송신 0", "e3_not_run", notSent, true},
		{"재확인 실패", "e3_recheck_session_expired", recheck, true},
		{"재확인 실패(신원)", "e3_recheck_unverified", recheck, true},
		// 사유와 맞지 않는 모양
		{"관찰 없는 확정", "e3_confirmed", DiagnosticAccessResult{OracleValue: "confirmed", TargetSent: true}, false},
		{"값이 다른 확정", "e3_confirmed", observed("undecidable"), false},
		{"송신 0인 판단 불가", "e3_undecidable", notSent, false},
		{"보낸 e3_not_run", "e3_not_run", sentOnly, false},
		{"관찰한 재확인 실패", "e3_recheck_unverified", observed("undecidable"), false},
		{"보내지 않은 관찰", "e3_undecidable", DiagnosticAccessResult{OracleValue: "undecidable", TargetObserved: true}, false},
		{"결과 받지 않는 사유", "e3_candidate_unlinked", notSent, false},
		{"모르는 값", "e3_undecidable", DiagnosticAccessResult{OracleValue: "maybe", TargetSent: true}, false},
		// 어휘
		{"모르는 오라클 사유", "e3_undecidable", observed("undecidable", "made_up"), false},
		{"제품 사유를 오라클 칸에", "e3_undecidable", observed("undecidable", "product_request_timeout"), false},
		{"겹친 사유", "e3_undecidable", observed("undecidable", "data_unverifiable", "data_unverifiable"), false},
		{"상한 넘음", "e3_undecidable", observed("undecidable", slices.Repeat([]string{"data_unverifiable"}, MaxAccessResultReasons+1)...), false},
	} {
		if got := c.result.ValidFor(c.reason); got != c.ok {
			t.Errorf("%s: ValidFor(%s)=%v", c.name, c.reason, got)
		}
	}
}

// 결정안 §5·§7.4: 요청을 보냈지만 소유 확인에서 멈춘 e3_undecidable은 비결정 완료라 앞선 확정을 덮지 않고, 그 실제 사유가 '그 뒤
// 재현 검증' 줄에 실린다. 같은 사유라도 비교 조회를 관찰한 결과면 결정 시도라 그 자리에 올 수 없다.
func TestAccessReviewSentUndecidableKeepsVerdict(t *testing.T) {
	in := accessAttemptFixture()
	v := in.Entries[0].LatestVerification
	*v.AccessRetry = DiagnosticAccessAttempt{State: "completed", Verdict: "insufficient", Reason: "e3_undecidable",
		RequestedAt: v.RequestedAt.Add(time.Hour), FollowupTaskID: 47,
		AccessResult: &DiagnosticAccessResult{OracleValue: "undecidable", TargetSent: true,
			OracleReasons: []string{"read_subjects_member_verified", "object_ownership_unverified"}, ProductReasons: []string{}}}
	prepared, err := PrepareDiagnostic(in)
	if err != nil || prepared.Confirmed != 1 {
		t.Fatalf("confirmed=%d err=%v", prepared.Confirmed, err)
	}
	html, err := DiagnosticHTML(in)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := DiagnosticDOCX(in)
	if err != nil {
		t.Fatal(err)
	}
	word := string(readWord(t, doc)["word/document.xml"])
	want := "끝남 · 요청을 보냈지만 비교 조회까지 가지 못함 · 두 일반 회원 신원 확인·역할 진술 일치 (read_subjects_member_verified) · " +
		"대상 응답으로 소유 회원의 객체임을 확인하지 못함 (object_ownership_unverified) · " +
		"프로그램 확정 단계가 끝났지만 판단에 필요한 근거가 모자람 (e3_undecidable) · 요청 2026-12-02 04:00:00 UTC · 후속 작업 #47 — " +
		"비교 조회까지 관찰한 결과가 아니라 현재 판정을 바꾸지 않음"
	for name, got := range map[string]string{"HTML": string(html), "DOCX": word} {
		if !strings.Contains(got, NoMiddleDot(want)) {
			t.Errorf("%s에 %q 없음", name, want)
		}
		if !strings.Contains(got, NoMiddleDot("확정 · 프로그램(E③)")) {
			t.Errorf("%s: 앞선 확정이 사라짐", name)
		}
	}

	// 비교 조회를 관찰한 판단 불가는 결정 시도라 '그 뒤' 줄에 올 수 없다.
	v.AccessRetry.AccessResult.TargetObserved = true
	if _, err := PrepareDiagnostic(in); !errors.Is(err, ErrExportBlocked) {
		t.Fatalf("관찰한 판단 불가를 관찰 없는 최근 시도로 받음: %v", err)
	}
	// 관찰 못 한 판단 불가는 현재 판정 근거가 될 수 없다.
	in = accessAttemptFixture()
	e := &in.Entries[2]
	e.LatestVerification.Reason = "e3_undecidable"
	e.AssessmentReason = "e3_undecidable"
	e.LatestVerification.AccessResult = &DiagnosticAccessResult{OracleValue: "undecidable", TargetSent: true,
		OracleReasons: []string{"object_ownership_unverified"}, ProductReasons: []string{}}
	if _, err := PrepareDiagnostic(in); !errors.Is(err, ErrExportBlocked) {
		t.Fatalf("관찰 못 한 판단 불가를 현재 판정 근거로 받음: %v", err)
	}
}

// 현재 판정 근거 시도의 결과도 보고서 HTML·DOCX에 같은 글로 실린다. 결과가 사유와 맞지 않거나 e3/v1이 아니면 내보내지 않는다.
func TestAccessReviewResultRenderedAndValidated(t *testing.T) {
	in := accessReportFixture()
	in.Entries[0].LatestVerification.AccessResult = &DiagnosticAccessResult{OracleValue: "confirmed", TargetObserved: true, TargetSent: true,
		OracleReasons: []string{"policy_deny_resolved", "subjects_distinct_verified", "data_nontrivial_match"}, ProductReasons: []string{}}
	if _, err := PrepareDiagnostic(in); err != nil {
		t.Fatal(err)
	}
	html, err := DiagnosticHTML(in)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := DiagnosticDOCX(in)
	if err != nil {
		t.Fatal(err)
	}
	word := string(readWord(t, doc)["word/document.xml"])
	want := "비교 조회까지 관찰함 · 정책상 교차 계정 접근 금지 (policy_deny_resolved) · 두 계정이 서로 다른 사용자임을 확인 " +
		"(subjects_distinct_verified) · 다른 계정이 소유자 데이터를 읽음 (data_nontrivial_match)"
	for name, got := range map[string]string{"HTML": string(html), "DOCX": word} {
		if !strings.Contains(got, "재현 검증 근거 (E③)") || !strings.Contains(got, NoMiddleDot(want)) {
			t.Errorf("%s에 결과 줄 없음", name)
		}
	}

	for name, change := range map[string]func(*DiagnosticReport){
		"사유와 값이 어긋남": func(r *DiagnosticReport) { r.Entries[0].LatestVerification.AccessResult.OracleValue = "allowed" },
		"모르는 사유": func(r *DiagnosticReport) {
			r.Entries[0].LatestVerification.AccessResult.OracleReasons = []string{"made_up"}
		},
		"완료 아닌 시도에 결과": func(r *DiagnosticReport) {
			*r.Entries[0].LatestVerification.AccessRetry = DiagnosticAccessAttempt{State: "failed", Reason: "execution_failed",
				RequestedAt:  r.Entries[0].LatestVerification.RequestedAt.Add(time.Hour),
				AccessResult: &DiagnosticAccessResult{OracleValue: "undecidable", OracleReasons: []string{}, ProductReasons: []string{}}}
		},
		"e3/v1 아닌 검증에 결과": func(r *DiagnosticReport) {
			r.Entries[1].LatestVerification = &DiagnosticLatestVerification{State: "completed", Verdict: "insufficient", Reason: "model_insufficient",
				Method: "llm/v1", EvidenceDigest: r.Entries[1].Digest, RequestedAt: r.GeneratedAt,
				AccessResult: &DiagnosticAccessResult{OracleValue: "undecidable", OracleReasons: []string{}, ProductReasons: []string{}}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			in := accessAttemptFixture()
			in.Entries[0].LatestVerification.AccessResult = &DiagnosticAccessResult{OracleValue: "confirmed", TargetObserved: true, TargetSent: true,
				OracleReasons: []string{"policy_deny_resolved"}, ProductReasons: []string{}}
			change(&in)
			if _, err := PrepareDiagnostic(in); !errors.Is(err, ErrExportBlocked) {
				t.Fatalf("어긋난 결과를 받음: %v", err)
			}
		})
	}
}
