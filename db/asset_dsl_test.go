package db

import (
	"reflect"
	"strings"
	"testing"
)

func dslWhere(t *testing.T, dsl string) (string, []any) {
	t.Helper()
	node, err := ParseDSL(dsl)
	if err != nil {
		t.Fatalf("ParseDSL(%q): %v", dsl, err)
	}
	clause, args, err := buildDSLWhere(node)
	if err != nil {
		t.Fatalf("buildDSLWhere(%q): %v", dsl, err)
	}
	return clause, args
}

// 연산자 양옆 공백·작은따옴표·CONTAINS·~ 는 붙여 쓴 기본 모양과 같은 SQL이 된다. 12/11 gpt-oss 회차에서 url == "/users/v1" 같은
// 공백 모양이 낱말 셋으로 갈라져 "unexpected content 'BARE'" 오류가 약 20번 났다.
func TestParseDSLAcceptsSpacedAndAliasedOperators(t *testing.T) {
	for spaced, canonical := range map[string]string{
		`url == "/users/v1"`:                      `url=="/users/v1"`,
		`url ==/users/v1`:                         `url==/users/v1`,
		"url\t!=  /static":                        `url!=/static`,
		`url = '/users/v1' OR url == "/books/v1"`: `url="/users/v1" OR url=="/books/v1"`,
		`url contains "vampi"`:                    `url="vampi"`,
		`url CONTAINS 'login page'`:               `url="login page"`,
		`url ~ /api`:                              `url=/api`,
		`url !~ /api`:                             `url!=/api`,
		`port >= 8000 AND status_code < 500`:      `port>=8000 AND status_code<500`,
		`( port == 80 OR port == 443 ) AND technology = nginx`: `(port==80 OR port==443) AND technology=nginx`,
		`title='admin panel'`: `title="admin panel"`,
		`METHOD == POST`:      `method==POST`,
	} {
		gotClause, gotArgs := dslWhere(t, spaced)
		wantClause, wantArgs := dslWhere(t, canonical)
		if gotClause != wantClause || !reflect.DeepEqual(gotArgs, wantArgs) {
			t.Errorf("%q → %s %v, 기대 %q → %s %v", spaced, gotClause, gotArgs, canonical, wantClause, wantArgs)
		}
	}
}

// 연산자가 없는 낱말은 지금처럼 전체 글자 검색이다. 아는 필드 이름만 있는 낱말, 따옴표로 감싼 연산자 글자도 낱말이다.
func TestParseDSLBareWordsUnchanged(t *testing.T) {
	for dsl, value := range map[string]string{
		`nginx`:       "nginx",
		`url`:         "url",
		`"a=b"`:       "a=b",
		`'path==/x'`:  "path==/x",
		`/users/v1`:   "/users/v1",
		`containsall`: "containsall",
		`"AND"`:       "AND",
	} {
		node, err := ParseDSL(dsl)
		if err != nil || node == nil || node.kind != "leaf" || node.expr.Field != "" || node.expr.Value != value {
			t.Errorf("%q: %+v %v", dsl, node, err)
		}
	}
}

// 모르는 필드에 연산자를 쓰면 낱말 검색(오류 없이 0건)으로 넘기지 않고, 아는 필드 목록이 든 오류를 준다. type·path는 어디에
// 써야 하는지 덧붙인다. 값이 빈 식, 끝난 식 뒤의 남는 낱말, 식이 와야 할 자리의 AND도 원문 조각과 문법 안내가 든 오류다.
func TestParseDSLErrorsNameTheProblem(t *testing.T) {
	for dsl, wants := range map[string][]string{
		`path=='/users/v1/login'`: {`unknown field "path"`, "there is no path field", `url="/users/v1"`, "known fields: ", "url"},
		`type == endpoint`:        {`unknown field "type"`, "separate type parameter"},
		`id=5`:                    {`unknown field "id"`, `quote it as a bare word ("a=b")`},
		`url ==`:                  {`missing value after "url =="`, dslSyntaxHint},
		`url == "/a" login`:       {`unexpected "login" after a complete clause`, dslSyntaxHint},
		`url=="/a" url=="/b"`:     {`unexpected "url==\"/b\"" after a complete clause`},
		`AND url==/a`:             {`unexpected "AND" where a clause should start`, dslSyntaxHint},
		`(url==/a`:                {"missing closing parenthesis"},
		// CONTAINS는 뒤에 공백·따옴표가 와야 연산자다. 붙은 글자는 낱말이라 url 다음 남는 낱말 오류다.
		`url containsfoo`:    {`unexpected "containsfoo" after a complete clause`},
		`url == 'unfinished`: {"unterminated quoted value", dslSyntaxHint},
		`"unfinished`:        {"unterminated quoted value", dslSyntaxHint},
		`url == AND`:         {`"AND" is a clause operator, not a value`, "quote it to search"},
		`url == OR`:          {`"OR" is a clause operator, not a value`, "quote it to search"},
		`url == ""`:          {`missing value after "url =="`, dslSyntaxHint},
		`''`:                 {"empty quoted value", dslSyntaxHint},
		`()`:                 {`unexpected ")" where a clause should start`, dslSyntaxHint},
		`url == )`:           {`missing value after "url =="`, dslSyntaxHint},
	} {
		_, err := ParseDSL(dsl)
		if err == nil {
			t.Errorf("%q: 오류 없음", dsl)
			continue
		}
		for _, want := range wants {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%q: 오류 %q에 %q 없음", dsl, err, want)
			}
		}
		if strings.Contains(err.Error(), "BARE") || strings.Contains(err.Error(), "FIELD") {
			t.Errorf("%q: 내부 토큰 이름이 오류에 나옴: %v", dsl, err)
		}
	}
}

func TestParseDSLQuotedKeywordsAndSQLParameters(t *testing.T) {
	for _, dsl := range []string{`url=="AND"`, `url=='OR'`, `url=="(x)"`} {
		if err := ValidateDSL(dsl); err != nil {
			t.Errorf("ValidateDSL(%q): %v", dsl, err)
		}
	}
	value := `' OR 1=1 --`
	clause, args := dslWhere(t, `url == "`+value+`" OR url CONTAINS "`+value+`"`)
	if strings.Contains(clause, value) || !reflect.DeepEqual(args, []any{value, "%" + value + "%"}) {
		t.Errorf("SQL did not keep values in parameters: %s %v", clause, args)
	}
}

// 오류 문장의 아는 필드 목록은 DSL이 실제로 받는 이름 전체(별칭 포함)이고 정렬돼 있다.
func TestKnownFieldNamesListsEveryField(t *testing.T) {
	names := knownFieldNames()
	for _, name := range names {
		if !isKnownField(name) {
			t.Errorf("목록의 %q를 DSL이 받지 않음", name)
		}
	}
	for _, m := range []map[string]string{knownStringFields, knownArrayFields, knownNumericFields} {
		for name := range m {
			if !strings.Contains(","+strings.Join(names, ",")+",", ","+name+",") {
				t.Errorf("%q가 목록에 없음", name)
			}
		}
	}
	for _, name := range []string{"company_id", "task_id"} {
		if !strings.Contains(strings.Join(names, ","), name) {
			t.Errorf("%q가 목록에 없음", name)
		}
	}
	for i := 1; i < len(names); i++ {
		if names[i-1] > names[i] {
			t.Fatalf("정렬 안 됨: %v", names)
		}
	}
}
