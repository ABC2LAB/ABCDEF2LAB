package claimverify

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// 엔진 코드가 취약점 유형 이름으로 갈래를 만들거나 유형 낱말 목록을 키우지 않는지 지킨다(지시서 §2.1, §24 질문 1·2).
// 유형 낱말이 문자열로 들어가거나 후보 유형 칸을 읽는 코드가 생기면 실패한다. 새 주장은 술어 목록으로 다뤄야 한다.
func TestEngineHasNoVulnerabilityTypeBranches(t *testing.T) {
	// 낱말 경계로 맞춘다("sources"의 rce 같은 우연한 겹침 제외). 앞뒤 공백을 붙인 정규화 문자열에서 찾는다.
	words := []string{"sqli", "sql injection", "injection", "xss", "cross site", "ssrf", "traversal", "ssti", "xxe", "rce",
		"csrf", "open redirect", "idor", "bola", "bfla", "clickjacking", "deserialization", "lfi", "rfi", "mass assignment"}
	normalize := func(s string) string {
		return " " + strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9')
		}), " ") + " "
	}
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("glob: %v", err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.BasicLit:
				if x.Kind != token.STRING {
					return true
				}
				value, err := strconv.Unquote(x.Value)
				if err != nil {
					value = x.Value
				}
				normalized := normalize(value)
				for _, w := range words {
					if strings.Contains(normalized, " "+w+" ") {
						t.Errorf("%s: vulnerability word %q in literal", fset.Position(x.Pos()), w)
					}
				}
			case *ast.SelectorExpr:
				if x.Sel.Name == "VulnClass" || x.Sel.Name == "VerificationClaim" {
					t.Errorf("%s: engine reads the candidate type label", fset.Position(x.Pos()))
				}
			}
			return true
		})
	}
}
