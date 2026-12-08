package oracle

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"testing"
)

// 패키지 소스에 선언된 JudgeReason 상수가 모두 KnownReason이고, 목록에 상수 밖의 값이 없다. 판정기에 사유를 새로 만들고 목록에
// 안 넣으면 저장된 판정을 읽는 쪽이 그 판정을 진위 실패로 읽는다.
func TestKnownReasonCoversEveryDeclaredReason(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	declared := map[JudgeReason]bool{}
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.CONST {
				continue
			}
			for _, spec := range gen.Specs {
				v := spec.(*ast.ValueSpec)
				if ident, ok := v.Type.(*ast.Ident); !ok || ident.Name != "JudgeReason" {
					continue
				}
				for _, value := range v.Values {
					lit, ok := value.(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						t.Fatalf("%s: JudgeReason 상수가 문자열 글자가 아님", fset.Position(value.Pos()))
					}
					s, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatal(err)
					}
					declared[JudgeReason(s)] = true
				}
			}
		}
	}
	if len(declared) == 0 {
		t.Fatal("선언된 사유를 못 찾음")
	}
	for r := range declared {
		if !KnownReason(r) {
			t.Errorf("선언된 사유 %q가 KnownReason 목록에 없음", r)
		}
	}
	for r := range knownReasons {
		if !declared[r] {
			t.Errorf("목록의 %q가 선언된 상수가 아님", r)
		}
	}
	if KnownReason("made_up_reason") || KnownReason("") {
		t.Fatal("선언 밖 사유를 받음")
	}
}

// 세 판정기의 확정 판정 사유가 모두 알려진 사유다(실제 판정기 출력으로 본다).
func TestKnownReasonAcceptsEveryEvaluatorConfirmation(t *testing.T) {
	read, readAt := readBase()
	vertical, verticalAt := verticalBase()
	for name, v := range map[string]OracleVerdict{
		"marker":   Evaluate(baseCase(), observedAt),
		"read":     EvaluateRead(read, readAt),
		"vertical": EvaluateVertical(vertical, verticalAt),
	} {
		if v.Value != Confirmed || len(v.ReasonCodes) == 0 {
			t.Fatalf("%s: 확정이 아님 %+v", name, v)
		}
		for _, r := range v.ReasonCodes {
			if !KnownReason(r) {
				t.Errorf("%s: %q", name, r)
			}
		}
	}
}
