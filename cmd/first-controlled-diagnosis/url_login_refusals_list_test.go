package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// 판정기(loginattempt)가 보내기 전에 막는 고정 사유(Refusal*)는 모두 화면 상세 사유 목록에 있다. 새 사유를 판정기에만 더하면
// 화면이 그 거절을 policy_denied로만 보인다(2026-12-03 login_password_unregistered).
func TestWorkbenchLoginRefusalsCoverTrackerRefusals(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), filepath.Join("..", "..", "loginattempt", "tracker.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var declared []string
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			vs := spec.(*ast.ValueSpec)
			for i, name := range vs.Names {
				if !strings.HasPrefix(name.Name, "Refusal") || i >= len(vs.Values) {
					continue
				}
				lit, ok := vs.Values[i].(*ast.BasicLit)
				if !ok {
					t.Fatalf("%s 값이 문자열 상수가 아님", name.Name)
				}
				value, _ := strconv.Unquote(lit.Value)
				declared = append(declared, value)
			}
		}
	}
	sort.Strings(declared)
	var listed []string
	for reason := range workbenchLoginRefusals {
		listed = append(listed, reason)
	}
	sort.Strings(listed)
	if len(declared) == 0 || strings.Join(declared, ",") != strings.Join(listed, ",") {
		t.Fatalf("판정기 거절 사유 %v, 화면 목록 %v", declared, listed)
	}
}
