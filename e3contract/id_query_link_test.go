package e3contract_test

import (
	"net/url"
	"sort"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/e3contract/e3fake"
	"github.com/Autumn-27/artex/oracle"
)

// 후보 연결 회귀 시험(결정안 §8-6). 쿼리 ID 종류는 경로와 E② 관찰의 쿼리 키 근거가 함께 맞을 때만 잇는다.
func TestRunCandidateLinkingIDQuery(t *testing.T) {
	f := newFixture(t)
	decl := idQueryDeclaration()
	src, err := e3contract.Freeze(decl, frozenRef)
	if err != nil {
		t.Fatal(err)
	}
	f.decls.Stored[frozenRef] = decl
	f.in.Binding.Policy = src
	// 상한을 넘는 근거(모양은 맞음)는 근거가 없는 것으로 본다.
	tooMany := []string{queryReadKey}
	for i := 0; len(tooMany) <= e3contract.MaxCandidateQueryKeys; i++ {
		tooMany = append(tooMany, "k"+strings.Repeat("x", i+1))
	}
	sort.Strings(tooMany)
	f.in.Candidates = []e3contract.Candidate{
		// 연결된다
		{Ref: "only_key", Method: "GET", PathPattern: queryReadPath, QueryKeys: []string{queryReadKey}},
		{Ref: "with_other", Method: "GET", PathPattern: queryReadPath, QueryKeys: []string{"page", queryReadKey, "sort"}},
		// link_none
		{Ref: "no_query", Method: "GET", PathPattern: queryReadPath, QueryKeys: []string{}},
		{Ref: "other_only", Method: "GET", PathPattern: queryReadPath, QueryKeys: []string{"page"}},
		{Ref: "old", Method: "GET", PathPattern: queryReadPath},
		{Ref: "prefix_key", Method: "GET", PathPattern: queryReadPath, QueryKeys: []string{"report_id2"}},
		{Ref: "unsorted", Method: "GET", PathPattern: queryReadPath, QueryKeys: []string{queryReadKey, "page"}},
		{Ref: "duplicate", Method: "GET", PathPattern: queryReadPath, QueryKeys: []string{queryReadKey, queryReadKey}},
		{Ref: "bad_name", Method: "GET", PathPattern: queryReadPath, QueryKeys: []string{"a b", queryReadKey}},
		{Ref: "too_many", Method: "GET", PathPattern: queryReadPath, QueryKeys: tooMany},
		{Ref: "post", Method: "POST", PathPattern: queryReadPath, QueryKeys: []string{queryReadKey}},
		{Ref: "longer", Method: "GET", PathPattern: queryReadPath + "/x", QueryKeys: []string{queryReadKey}},
		{Ref: "masked", Method: "GET", PathPattern: "/api/{id}", QueryKeys: []string{queryReadKey}},
		{Ref: "old_template", Method: "GET", PathPattern: "/api/secrets/{id}", QueryKeys: []string{queryReadKey}},
		// 경로 {id} 종류는 지금 규칙 그대로다(쿼리 키 근거를 보지 않는다).
		{Ref: "note", Method: "GET", PathPattern: "/api/notes/{id}"},
		{Ref: "note_with_key", Method: "GET", PathPattern: "/api/notes/{id}", QueryKeys: []string{queryReadKey}},
	}
	res := f.run(t)
	if v := verdictOf(t, res, "secret"); v.Value != oracle.Confirmed {
		t.Fatalf("쿼리 ID 종류 판정: %+v", v)
	}
	linked := func(ref, typ string) e3contract.CandidateConfirmation {
		return e3contract.CandidateConfirmation{CandidateRef: ref, Level: oracle.Confirmed, ResourceType: typ}
	}
	none := func(ref string) e3contract.CandidateConfirmation {
		return e3contract.CandidateConfirmation{CandidateRef: ref, Level: oracle.Suspected, Reason: "link_none"}
	}
	want := map[string]e3contract.CandidateConfirmation{
		"only_key": linked("only_key", "secret"), "with_other": linked("with_other", "secret"),
		"no_query": none("no_query"), "other_only": none("other_only"), "old": none("old"),
		"prefix_key": none("prefix_key"), "unsorted": none("unsorted"), "duplicate": none("duplicate"),
		"bad_name": none("bad_name"), "too_many": none("too_many"), "post": none("post"), "longer": none("longer"),
		"masked": none("masked"), "old_template": none("old_template"),
		"note": linked("note", "note"), "note_with_key": linked("note_with_key", "note"),
	}
	if len(res.Candidates) != len(want) {
		t.Fatalf("후보 수: %d", len(res.Candidates))
	}
	for _, c := range res.Candidates {
		if c != want[c.CandidateRef] {
			t.Fatalf("%s: %+v", c.CandidateRef, c)
		}
	}
	// 판정에는 이어진 후보만 들어간다. 이어지지 않은 후보는 suspected로 남고 CONFIRMED 판정에 참조되지 않는다.
	if got := verdictOf(t, res, "secret").CandidateRefs; len(got) != 2 || got[0] != "only_key" || got[1] != "with_other" {
		t.Fatalf("secret 판정 후보: %v", got)
	}
	if got := verdictOf(t, res, "note").CandidateRefs; len(got) != 2 {
		t.Fatalf("note 판정 후보: %v", got)
	}
	// 조회는 고정 경로에 키 하나만 붙인 모양이다(가짜 E²도 실제 E²와 같은 모양).
	for _, c := range f.fake.Calls() {
		if c.Key.Purpose == e3contract.PurposeRead && c.Key.Type == "secret" {
			path, query, ok := strings.Cut(c.Path, "?")
			name, value, _ := strings.Cut(query, "=")
			id, err := url.QueryUnescape(value)
			if !ok || path != queryReadPath || name != queryReadKey || err != nil || id == "" || url.QueryEscape(id) != value {
				t.Fatalf("쿼리 ID 조회 모양: %q", c.Path)
			}
		}
	}

	t.Run("unconfirmed_verdict_keeps_linked_suspected", func(t *testing.T) {
		g := newFixture(t)
		g.decls.Stored[frozenRef] = decl
		g.in.Binding.Policy = src
		g.in.Candidates = []e3contract.Candidate{{Ref: "only_key", Method: "GET", PathPattern: queryReadPath, QueryKeys: []string{queryReadKey}}}
		g.fake.Behaviors[key(e3contract.PurposeRead, e3contract.RoleCross, "secret")] = e3fake.Behavior{Presence: e3contract.MarkerAbsent}
		res := g.run(t)
		if len(res.Candidates) != 1 || res.Candidates[0] != (e3contract.CandidateConfirmation{CandidateRef: "only_key",
			Level: oracle.Suspected, ResourceType: "secret"}) {
			t.Fatalf("%+v", res.Candidates)
		}
	})
}
