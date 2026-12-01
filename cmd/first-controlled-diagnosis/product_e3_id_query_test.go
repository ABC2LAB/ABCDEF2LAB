package main

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/server"
)

// 조회 쿼리 ID(read.id_query, docs/contracts/e3-read-query-id-decision.md §3.2). note 종류를 고정 경로 + 쿼리 키 조회로 바꾼다.
func idQueryDeclarationInput() diagnosisprep.DeclarationInput {
	in := declarationTestInput()
	in.Types[1].Read = e3contract.ReadSpec{PathTemplate: "/app/note_report", IDQuery: "report_id", DataPath: "."}
	return in
}

// 저장 검사: 쿼리 ID 조회의 고정 경로는 자리표시 없이 그대로 승인 범위와 대조한다. 키 모양·자격 모양도 칸 이름으로만 알린다.
func TestProductDeclarationIDQuerySaveChecks(t *testing.T) {
	r, _, target, _ := declarationTestTarget(t)
	stored, err := r.putDeclaration("ARTEX", target.ID, target.Revision, idQueryDeclarationInput())
	if err != nil {
		t.Fatal(err)
	}
	if got := stored.Declaration.Types[0].Read; got.PathTemplate != "/app/note_report" || got.IDQuery != "report_id" {
		t.Fatalf("저장본에 쿼리 키가 없음: %+v", got)
	}
	again, err := r.declaration("ARTEX", target.ID)
	if err != nil || again.Declaration == nil || again.Declaration.Types[0].Read.IDQuery != "report_id" {
		t.Fatalf("다시 읽은 선언: %+v %v", again, err)
	}
	cases := map[string]struct {
		read  e3contract.ReadSpec
		field string
	}{
		"out_of_scope":   {e3contract.ReadSpec{PathTemplate: "/other/note_report", IDQuery: "report_id", DataPath: "."}, "types[0].read.path_template"},
		"prefix_lookali": {e3contract.ReadSpec{PathTemplate: "/apps/note_report", IDQuery: "report_id", DataPath: "."}, "types[0].read.path_template"},
		"path_with_id":   {e3contract.ReadSpec{PathTemplate: "/app/notes/{id}", IDQuery: "report_id", DataPath: "."}, "types[0].read.path_template"},
		"bad_key":        {e3contract.ReadSpec{PathTemplate: "/app/note_report", IDQuery: "report id", DataPath: "."}, "types[0].read.id_query"},
		"credential_key": {e3contract.ReadSpec{PathTemplate: "/app/note_report", IDQuery: "Bearer hunter2-secret-value", DataPath: "."}, "types[0].read.id_query"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			r, root, target, _ := declarationTestTarget(t)
			in := idQueryDeclarationInput()
			in.Types[1].Read = c.read
			_, err := r.putDeclaration("ARTEX", target.ID, target.Revision, in)
			if got := declarationField(t, err); got != c.field {
				t.Fatalf("칸 %q, 기대 %q", got, c.field)
			}
			if strings.Contains(err.Error(), "hunter2") {
				t.Fatal("오류에 입력 값이 들어감")
			}
			if v, _ := r.declaration("ARTEX", target.ID); v.State != diagnosisprep.DeclarationNone {
				t.Fatal("거부한 선언이 저장됨")
			}
			assertNoFileContains(t, filepath.Join(root, "declarations"), "hunter2")
		})
	}
}

// 목적 규칙: 쿼리 ID 조회는 조회 규칙에 키를 싣고, Worker 규칙이 고정 경로를 쿼리가 붙은 채로 덮는 접두 규칙일 때만 발급한다.
func TestProductE3PolicyRulesCarryIDQuery(t *testing.T) {
	registry, _, target, _ := declarationTestTarget(t)
	stored, err := registry.putDeclaration("ARTEX", target.ID, target.Revision, idQueryDeclarationInput())
	if err != nil {
		t.Fatal(err)
	}
	rec := productTargetRecord{Target: target, SelectedIP: "10.200.1.10", ReversibleWrites: true, WriteConsent: productWriteConsentAuto}
	worker := func(path, match string, methods ...string) server.E2HTTPFileRule {
		return server.E2HTTPFileRule{Ref: "worker-" + strings.Join(methods, "-") + strings.ReplaceAll(path, "/", "-"), Origin: target.Origin,
			ConnectIP: rec.SelectedIP, TLSSPKISHA256: target.TLSSPKISHA256, PathPrefix: path, PathMatch: match, Methods: methods}
	}
	policy := server.E2HTTPFilePolicy{Auth: &server.E2HTTPFileAuth{Accounts: []server.E2HTTPFileAuthAccount{{Label: "tester-a"}, {Label: "tester-b"}}},
		Rules: []server.E2HTTPFileRule{worker("/app", "", "GET", "POST")}}
	got, types := productE3PolicyRules(policy, rec, *stored.Declaration)
	if types != 1 || len(got.Rules) != 4 {
		t.Fatalf("목적 규칙 발급 실패: kinds=%d rules=%d", types, len(got.Rules))
	}
	for _, rule := range got.Rules {
		switch rule.Purpose {
		case e2proxy.PurposeE3Read:
			if rule.PathPrefix != "/app/note_report" || rule.IDQuery != "report_id" || len(rule.Methods) != 1 || rule.Methods[0] != "GET" {
				t.Fatalf("조회 규칙: %+v", rule)
			}
		default:
			if rule.IDQuery != "" {
				t.Fatalf("조회가 아닌 규칙에 쿼리 키: %+v", rule)
			}
		}
	}
	// 정확 규칙은 가변 ID 쿼리를 덮지 못한다: 확정 몫만 닫고 Worker 규칙은 그대로다.
	exact := server.E2HTTPFilePolicy{Auth: policy.Auth, Rules: []server.E2HTTPFileRule{worker("/app/me", "exact", "GET"),
		worker("/app/notes", "exact", "POST"), worker("/app/note_report", "exact", "GET")}}
	if got, count := productE3PolicyRules(exact, rec, *stored.Declaration); count != 0 || len(got.Rules) != 3 {
		t.Fatalf("정확 규칙으로 쿼리 ID 조회를 발급: count=%d rules=%d", count, len(got.Rules))
	}
	// 경로 {id} 선언은 지금처럼 키 없는 조회 규칙이다.
	plain, err := registry.putDeclaration("ARTEX", target.ID, target.Revision, declarationTestInput())
	if err != nil {
		t.Fatal(err)
	}
	got, types = productE3PolicyRules(policy, rec, *plain.Declaration)
	if types != 1 || got.Rules[3].PathPrefix != "/app/notes/{id}" || got.Rules[3].IDQuery != "" {
		t.Fatalf("경로 {id} 조회 규칙: %+v", got.Rules)
	}
}
