package main

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/report"
	"github.com/Autumn-27/artex/server"
)

// readTestInput은 기본 시험 선언에 생성 요청 없는 읽기 전용 종류(order, 소유자 칸 UserId)를 더한 것이다.
func readTestInput() diagnosisprep.DeclarationInput {
	in := declarationTestInput()
	in.Types = append(in.Types, e3contract.TypeDeclaration{Type: "order", Sharing: e3contract.SharingOwnerOnly,
		OwnerOnlyFields: []string{"address", "phone"},
		Read:            e3contract.ReadSpec{PathTemplate: "/app/orders/{id}", DataPath: ".", OwnerPath: "UserId"}})
	return in
}

// 읽기 기반 수평 확정(R1, 계약 selected-access-review §4-1) 준비 조건: 맞는 종류가 소유자 칸을 선언했고 관찰이 그 조회 틀의 정확한
// 객체 경로 GET이면, 쓰기 동의·표식 칸 없이 그 기존 객체로 실행 입력을 만든다. 표식 종류 후보는 쓰기 동의를 그대로 요구한다.
func TestObjectReadReviewReadiness(t *testing.T) {
	r, _, target, _ := declarationTestTarget(t)
	for _, label := range []string{"tester-a", "tester-b"} {
		if _, err := r.registerAccount("ARTEX", target.ID, label); err != nil {
			t.Fatal(err)
		}
		if _, err := r.setAccountCredential("ARTEX", target.ID, label, diagnosisprep.AccountCredential{Username: "u-" + label, Password: "p-" + label}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.setAccountRole("ARTEX", target.ID, label, diagnosisprep.AccountRoleMember); err != nil {
			t.Fatal(err)
		}
	}
	// 이 판에서 실행하지 않는 쿼리 ID 조회라도, 읽기 전용 종류의 조회 틀은 승인 범위 밖에 저장하지 않는다.
	outOfScope := readTestInput()
	read := &outOfScope.Types[len(outOfScope.Types)-1].Read
	read.PathTemplate, read.IDQuery = "/outside/orders", "id"
	if _, err := r.putDeclaration("ARTEX", target.ID, target.Revision, outOfScope); err == nil || declarationField(t, err) != "types[1].read.path_template" {
		t.Fatalf("범위 밖 읽기 전용 선언을 받음: %v", err)
	}
	if _, err := r.putDeclaration("ARTEX", target.ID, target.Revision, readTestInput()); err != nil {
		t.Fatal(err)
	}
	b := &urlPreparationRuntime{product: &productRuntime{targets: r}}
	job := &diagnosisprep.Job{ID: "job-x", TaskID: "9", Scope: &diagnosisprep.Scope{TargetRef: target.ID}}
	obs := &candidateAccessObservationView{Method: "GET", Path: "/app/orders/41", Template: "/app/orders/{id}", queryAbsent: true}
	w, plan := b.accessReviewReadiness(job, obs, 7, nil)
	want := e3contract.ObjectSpec{Ref: "candidate-7", ResourceType: "order", Path: "/app/orders/41", RawPath: "/app/orders/41", ObjectID: "41", OwnerPath: "UserId",
		OwnerOnlyFields: []string{"address", "phone"}, DataPath: "."}
	if len(w) != 0 || plan == nil || !reflect.DeepEqual(plan.object, want) || plan.kind != accessPolicyObject ||
		plan.candidate.PathPattern != "/app/orders/{id}" || plan.applied.Class != report.AccessClassBOLA || !plan.applied.DirectObjectReference {
		t.Fatalf("읽기 기반 준비: %v %+v", w, plan)
	}
	if !b.accessReviewPlanCurrent(job, obs, 7, plan) {
		t.Fatal("바뀌지 않은 읽기 계획을 거부")
	}
	// 다른 객체 경로로 바뀌면 실행 중이던 계획이 멈춘다.
	if b.accessReviewPlanCurrent(job, &candidateAccessObservationView{Method: "GET", Path: "/app/orders/42", Template: "/app/orders/{id}"}, 7, plan) {
		t.Fatal("다른 객체로 바뀐 계획이 지금 계획으로 남음")
	}
	// 쓰기 동의가 없는 대상: 읽기 기반 후보는 준비되고, 표식 종류 후보는 쓰기 동의를 기다린다.
	rec, ok := r.approvedRecord("ARTEX", target.ID)
	if !ok {
		t.Fatal("승인 기록 없음")
	}
	r.mu.Lock()
	stored := r.records[target.ID]
	stored.WriteConsent = ""
	r.records[target.ID] = stored
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.records[target.ID] = rec
		r.mu.Unlock()
	}()
	if w, plan := b.accessReviewReadiness(job, obs, 7, nil); len(w) != 0 || plan == nil || plan.object.Ref == "" {
		t.Fatalf("쓰기 동의 없는 읽기 기반 후보: %v %+v", w, plan)
	}
	note := &candidateAccessObservationView{Method: "GET", Path: "/app/notes/5", Template: "/app/notes/{id}"}
	if w, plan := b.accessReviewReadiness(job, note, 7, nil); plan != nil || !containsAll(w, accessWaitWriteConsent) {
		t.Fatalf("쓰기 동의 없는 표식 후보: %v %+v", w, plan)
	}
	// 정준 인코딩 ID는 디코드한 ID·경로와 관찰 원문(보낼 바이트)으로 묶는다(R1 인코딩 ID).
	enc := &candidateAccessObservationView{Method: "GET", Path: "/app/orders/a%20b", Template: "/app/orders/{id}", queryAbsent: true}
	if w, plan := b.accessReviewReadiness(job, enc, 7, nil); len(w) != 0 || plan == nil || plan.object.ObjectID != "a b" ||
		plan.object.Path != "/app/orders/a b" || plan.object.RawPath != "/app/orders/a%20b" {
		t.Fatalf("인코딩 ID: %v %+v", w, plan)
	}
	// 관찰이 조회 틀 모양이 아니거나, 비정준 · 위험 인코딩이거나, 경로 ID인데 원래 요청에 쿼리가 있었으면 읽기 기반으로 묶지 않는다
	// (같은 객체를 증명할 수 없음 — 표식 종류도 아니므로 종류 불일치 대기).
	for _, o := range []*candidateAccessObservationView{
		{Method: "GET", Path: "/app/orders/%61", Template: "/app/orders/{id}"},
		{Method: "GET", Path: "/app/orders/a%2Fb", Template: "/app/orders/{id}"},
		{Method: "GET", Path: "/app/orders/41/items", Template: "/app/orders/{id}"},
		{Method: "GET", Path: "/app/orders/41", Template: "/app/orders/{id}", query: "fields=all", queryKeys: []string{"fields"}},
		{Method: "GET", Path: "/app/orders/41", Template: "/app/orders/{id}", queryKeys: []string{"fields"}},
		{Method: "GET", Path: "/app/orders/41", Template: "/app/orders/{id}"}, // 이전 v3: 쿼리 부재를 증명하지 못함
		{Method: "GET", Path: "/app/orders/41", Template: "/app/orders/{id}", query: "", queryAbsent: false},
	} {
		if w, plan := b.accessReviewReadiness(job, o, 7, nil); plan != nil || !containsAll(w, accessWaitDeclarationType) {
			t.Fatalf("%+v: %v %+v", o, w, plan)
		}
	}
}

// 쿼리 ID 종류(R1): 고정 경로 관찰 + 감사된 쿼리 키가 정확히 그 키 하나 + 시도 기록 쿼리 원문이 <키>=<정준 값>일 때만 객체로 묶는다.
// 쿼리 원문을 기록하지 못한 이전 회차 후보는 키만으로 값을 추측하지 않는다.
func TestObjectReadQueryIDReadiness(t *testing.T) {
	r, _, target, _ := declarationTestTarget(t)
	for _, label := range []string{"tester-a", "tester-b"} {
		if _, err := r.registerAccount("ARTEX", target.ID, label); err != nil {
			t.Fatal(err)
		}
		if _, err := r.setAccountCredential("ARTEX", target.ID, label, diagnosisprep.AccountCredential{Username: "u-" + label, Password: "p-" + label}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.setAccountRole("ARTEX", target.ID, label, diagnosisprep.AccountRoleMember); err != nil {
			t.Fatal(err)
		}
	}
	in := declarationTestInput()
	in.Types = append(in.Types, e3contract.TypeDeclaration{Type: "receipt", Sharing: e3contract.SharingOwnerOnly, OwnerOnlyFields: []string{"total"},
		Read: e3contract.ReadSpec{PathTemplate: "/app/receipts", IDQuery: "id", DataPath: ".", OwnerPath: "owner", ItemPath: "items", ItemIDField: "rid"}})
	stored, err := r.putDeclaration("ARTEX", target.ID, target.Revision, in)
	if err != nil {
		t.Fatal(err)
	}
	b := &urlPreparationRuntime{product: &productRuntime{targets: r}}
	job := &diagnosisprep.Job{ID: "job-x", TaskID: "9", Scope: &diagnosisprep.Scope{TargetRef: target.ID}}
	obs := &candidateAccessObservationView{Method: "GET", Path: "/app/receipts", Template: "/app/receipts", query: "id=r+1", queryKeys: []string{"id"}}
	w, plan := b.accessReviewReadiness(job, obs, 9, nil)
	if len(w) != 0 || plan == nil || plan.object.IDQuery != "id" || plan.object.ObjectID != "r 1" || plan.object.Path != "/app/receipts" ||
		plan.object.ItemPath != "items" || plan.object.ItemIDField != "rid" {
		t.Fatalf("쿼리 ID 준비: %v %+v", w, plan)
	}
	rec := productTargetRecord{Target: target, SelectedIP: "10.200.1.10"}
	policy := server.E2HTTPFilePolicy{Auth: &server.E2HTTPFileAuth{Accounts: []server.E2HTTPFileAuthAccount{{Label: "tester-a"}, {Label: "tester-b"}}},
		Rules: []server.E2HTTPFileRule{{Ref: "worker", Origin: target.Origin, ConnectIP: rec.SelectedIP, TLSSPKISHA256: target.TLSSPKISHA256, PathPrefix: "/app", Methods: []string{"GET"}}}}
	got, count := productE3ObjectRules(policy, rec, *stored.Declaration, plan)
	if count != 1 || len(got.Rules) != 3 || got.Rules[2].Purpose != "e3_object_read" || got.Rules[2].PathPrefix != "/app/receipts" || got.Rules[2].IDQuery != "id" {
		t.Fatalf("쿼리 ID 규칙: count=%d rules=%+v", count, got.Rules)
	}
	// 쿼리 ID 규칙은 쿼리가 붙은 고정 경로를 덮는 접두 Worker 규칙만 인정한다(정확 규칙은 가변 쿼리를 덮지 못한다).
	exact := policy
	exact.Rules = []server.E2HTTPFileRule{{Ref: "worker", Origin: target.Origin, ConnectIP: rec.SelectedIP, TLSSPKISHA256: target.TLSSPKISHA256,
		PathPrefix: "/app/receipts", PathMatch: "exact", Methods: []string{"GET"}},
		{Ref: "worker-me", Origin: target.Origin, ConnectIP: rec.SelectedIP, TLSSPKISHA256: target.TLSSPKISHA256, PathPrefix: "/app/me", PathMatch: "exact", Methods: []string{"GET"}}}
	if _, n := productE3ObjectRules(exact, rec, *stored.Declaration, plan); n != 0 {
		t.Fatal("정확 Worker 규칙이 쿼리 ID 객체 조회를 덮음")
	}
	for name, o := range map[string]*candidateAccessObservationView{
		"query not recorded": {Method: "GET", Path: "/app/receipts", Template: "/app/receipts", queryKeys: []string{"id"}},
		"extra key":          {Method: "GET", Path: "/app/receipts", Template: "/app/receipts", query: "id=r1&x=1", queryKeys: []string{"id", "x"}},
		"keys disagree":      {Method: "GET", Path: "/app/receipts", Template: "/app/receipts", query: "id=r1", queryKeys: []string{"x"}},
		"non-canonical":      {Method: "GET", Path: "/app/receipts", Template: "/app/receipts", query: "id=r%201", queryKeys: []string{"id"}},
		"other path":         {Method: "GET", Path: "/app/receipts/1", Template: "/app/receipts/{id}", query: "id=r1", queryKeys: []string{"id"}},
	} {
		if _, plan := b.accessReviewReadiness(job, o, 9, nil); plan != nil && plan.object.Ref != "" {
			t.Errorf("%s: 쿼리 ID 객체로 묶음 %+v", name, plan.object)
		}
	}
}

// 시도 기록 v3의 쿼리 원문: 경로를 실은 행에만, 사유와 같이 오지 않고, 모양이 맞을 때만 받는다.
func TestAttemptPathCarriesQuery(t *testing.T) {
	ok := server.E2AttemptPatternRow{AttemptID: strings.Repeat("a", 32), ObservedPath: "/app/receipts", ObservedQuery: "id=r+1", DisplayVersion: server.E2AttemptObservedDisplayVersion}
	if p, valid := attemptPathOf(ok); !valid || p.Query != "id=r+1" || p.Path != "/app/receipts" {
		t.Fatalf("query row: %+v %v", p, valid)
	}
	absent := server.E2AttemptPatternRow{AttemptID: strings.Repeat("a", 32), ObservedPath: "/app/orders/7", QueryAbsent: true,
		DisplayVersion: server.E2AttemptObservedDisplayVersion}
	if p, valid := attemptPathOf(absent); !valid || !p.QueryAbsent || p.Query != "" {
		t.Fatalf("query absent row: %+v %v", p, valid)
	}
	absent.QueryAbsent = false
	if p, valid := attemptPathOf(absent); !valid || p.QueryAbsent {
		t.Fatalf("legacy v3 row falsely proved absent query: %+v %v", p, valid)
	}
	for name, row := range map[string]server.E2AttemptPatternRow{
		"query and withheld":  {ObservedPath: "/x", ObservedQuery: "a=1", QueryWithheld: server.E2PathWithheldProtected},
		"query without path":  {PathWithheld: server.E2PathWithheldProtected, ObservedQuery: "a=1"},
		"invalid query":       {ObservedPath: "/x", ObservedQuery: "a=%zz"},
		"absent and query":    {ObservedPath: "/x", ObservedQuery: "a=1", QueryAbsent: true},
		"absent and withheld": {ObservedPath: "/x", QueryWithheld: server.E2PathWithheldProtected, QueryAbsent: true},
		"unknown withheld":    {ObservedPath: "/x", QueryWithheld: "unknown"},
	} {
		row.AttemptID, row.DisplayVersion = strings.Repeat("b", 32), server.E2AttemptObservedDisplayVersion
		if _, valid := attemptPathOf(row); valid {
			t.Errorf("%s: 받으면 안 되는 행을 받음", name)
		}
	}
}

// R1 목적 규칙은 신원 GET과 고른 객체의 정확한 GET 둘뿐이고 쓰기 동의 표시가 없다. 객체가 선언과 다르거나 범위 밖이면 몫 0이다.
func TestProductE3ObjectRulesReadOnly(t *testing.T) {
	registry, _, target, _ := declarationTestTarget(t)
	stored, err := registry.putDeclaration("ARTEX", target.ID, target.Revision, readTestInput())
	if err != nil {
		t.Fatal(err)
	}
	rec := productTargetRecord{Target: target, SelectedIP: "10.200.1.10"}
	policy := server.E2HTTPFilePolicy{Auth: &server.E2HTTPFileAuth{Accounts: []server.E2HTTPFileAuthAccount{{Label: "tester-a"}, {Label: "tester-b"}}},
		Rules: []server.E2HTTPFileRule{{Ref: "worker", Origin: target.Origin, ConnectIP: rec.SelectedIP, TLSSPKISHA256: target.TLSSPKISHA256, PathPrefix: "/app", Methods: []string{"GET"}}}}
	plan := &accessReviewPlan{kind: accessPolicyObject,
		object: e3contract.ObjectSpec{Ref: "candidate-7", ResourceType: "order", Path: "/app/orders/41", RawPath: "/app/orders/41", ObjectID: "41", OwnerPath: "UserId",
			OwnerOnlyFields: []string{"address", "phone"}, DataPath: "."},
		candidate: e3contract.Candidate{Ref: "candidate-7", Method: "GET", PathPattern: "/app/orders/{id}"}}
	got, count := productE3ObjectRules(policy, rec, *stored.Declaration, plan)
	if count != 1 || len(got.Rules) != 3 || got.E3WriteConsent || got.E3Resettable ||
		got.Rules[1].Purpose != "e3_identity" || got.Rules[1].PathPrefix != "/app/me" ||
		got.Rules[2].Purpose != "e3_object_read" || got.Rules[2].PathPrefix != "/app/orders/41" || got.Rules[2].IDQuery != "" ||
		!reflect.DeepEqual(got.Rules[2].Methods, []string{"GET"}) {
		t.Fatalf("읽기 비교 규칙: count=%d rules=%+v", count, got.Rules)
	}
	for _, rule := range got.Rules {
		if rule.Purpose == "e3_create" || rule.Purpose == "e3_read" {
			t.Fatalf("표식 경로 규칙 발급: %+v", rule)
		}
	}
	for name, change := range map[string]func(*server.E2HTTPFilePolicy, *accessReviewPlan){
		"object outside worker scope": func(p *server.E2HTTPFilePolicy, _ *accessReviewPlan) { p.Rules[0].PathPrefix = "/app/me" },
		"cross not bound":             func(p *server.E2HTTPFilePolicy, _ *accessReviewPlan) { p.Auth.Accounts = p.Auth.Accounts[:1] },
		"function plan":               func(_ *server.E2HTTPFilePolicy, p *accessReviewPlan) { p.kind = accessPolicyFunction },
		"marker type":                 func(_ *server.E2HTTPFilePolicy, p *accessReviewPlan) { p.object.ResourceType = "note" },
		"other object path":           func(_ *server.E2HTTPFilePolicy, p *accessReviewPlan) { p.object.Path = "/app/orders/42" },
		"owner path changed":          func(_ *server.E2HTTPFilePolicy, p *accessReviewPlan) { p.object.OwnerPath = "owner" },
		"candidate ref changed":       func(_ *server.E2HTTPFilePolicy, p *accessReviewPlan) { p.candidate.Ref = "candidate-8" },
		"candidate template changed":  func(_ *server.E2HTTPFilePolicy, p *accessReviewPlan) { p.candidate.PathPattern = "/app/notes/{id}" },
		"rule ref collision":          func(p *server.E2HTTPFilePolicy, _ *accessReviewPlan) { p.Rules[0].Ref = "e3-object" },
		"write consent present":       func(p *server.E2HTTPFilePolicy, _ *accessReviewPlan) { p.E3WriteConsent = true },
	} {
		t.Run(name, func(t *testing.T) {
			p := policy
			p.Rules = append([]server.E2HTTPFileRule(nil), policy.Rules...)
			auth := *policy.Auth
			auth.Accounts = append([]server.E2HTTPFileAuthAccount(nil), policy.Auth.Accounts...)
			p.Auth = &auth
			pl := *plan
			pl.object.OwnerOnlyFields = append([]string(nil), plan.object.OwnerOnlyFields...)
			change(&p, &pl)
			result, n := productE3ObjectRules(p, rec, *stored.Declaration, &pl)
			if n != 0 || len(result.Rules) != len(p.Rules) {
				t.Fatalf("범위 밖 읽기 비교 규칙 발급: count=%d rules=%d", n, len(result.Rules))
			}
		})
	}
	// 읽기 전용 종류의 조회 틀이 대상 승인 범위 밖이면 선언 자체를 받지 않는다.
	outside := readTestInput()
	outside.Types[len(outside.Types)-1].Read.PathTemplate = "/elsewhere/orders/{id}"
	if _, err := registry.putDeclaration("ARTEX", target.ID, target.Revision, outside); err == nil || declarationField(t, err) == "" {
		t.Fatalf("범위 밖 읽기 전용 종류를 받음: %v", err)
	}
}

// 관찰 틀 추정(숫자·UUID·16진·긴 토큰만 {id})이 낱말·인코딩 ID를 {id}로 바꾸지 못해도, 선언한 조회 틀의 {id} 자리에 정준 인코딩
// 조각 하나로 들어가면 그 종류의 객체로 묶는다(R1). 고정 경로 형제(쿼리 ID 종류)가 틀로 맞으면 그쪽이 먼저고, 쿼리가 있던
// 요청·위험 인코딩 조각은 경로 ID 객체로 묶지 않는다. 관찰 틀은 실제 추정 함수로 만든다.
func TestObjectReadDeclaredTemplateMatchesWordAndEncodedIDs(t *testing.T) {
	r, _, target, _ := declarationTestTarget(t)
	for _, label := range []string{"tester-a", "tester-b"} {
		if _, err := r.registerAccount("ARTEX", target.ID, label); err != nil {
			t.Fatal(err)
		}
		if _, err := r.setAccountCredential("ARTEX", target.ID, label, diagnosisprep.AccountCredential{Username: "u-" + label, Password: "p-" + label}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.setAccountRole("ARTEX", target.ID, label, diagnosisprep.AccountRoleMember); err != nil {
			t.Fatal(err)
		}
	}
	in := readTestInput()
	in.Types = append(in.Types, e3contract.TypeDeclaration{Type: "orderlookup", Sharing: e3contract.SharingOwnerOnly, OwnerOnlyFields: []string{"address"},
		Read: e3contract.ReadSpec{PathTemplate: "/app/orders/lookup", IDQuery: "ref", DataPath: ".", OwnerPath: "UserId"}})
	if _, err := r.putDeclaration("ARTEX", target.ID, target.Revision, in); err != nil {
		t.Fatal(declarationField(t, err))
	}
	b := &urlPreparationRuntime{product: &productRuntime{targets: r}}
	job := &diagnosisprep.Job{ID: "job-x", TaskID: "9", Scope: &diagnosisprep.Scope{TargetRef: target.ID}}
	observed := func(path, query string, keys ...string) *candidateAccessObservationView {
		return &candidateAccessObservationView{Method: "GET", Path: path, Template: accessPolicyTemplate(path), query: query, queryKeys: keys, queryAbsent: query == ""}
	}
	for path, id := range map[string]string{"/app/orders/a%20b": "a b", "/app/orders/orderAlpha": "orderAlpha"} {
		obs := observed(path, "")
		if obs.Template != path {
			t.Fatalf("틀 추정이 바뀜(시험 전제): %s → %s", path, obs.Template)
		}
		w, plan := b.accessReviewReadiness(job, obs, 7, nil)
		if len(w) != 0 || plan == nil || plan.object.ResourceType != "order" || plan.object.ObjectID != id || plan.object.RawPath != path ||
			plan.candidate.PathPattern != "/app/orders/{id}" {
			t.Fatalf("%s: %v %+v", path, w, plan)
		}
		if !b.accessReviewPlanCurrent(job, obs, 7, plan) {
			t.Fatalf("%s: 바뀌지 않은 계획을 거부", path)
		}
	}
	// 고정 경로 형제(쿼리 ID 종류)가 틀로 맞으면 그 종류다(경로 ID 종류의 'lookup' 객체로 보지 않는다).
	w, plan := b.accessReviewReadiness(job, observed("/app/orders/lookup", "ref=a+b", "ref"), 8, nil)
	if len(w) != 0 || plan == nil || plan.object.ResourceType != "orderlookup" || plan.object.ObjectID != "a b" || plan.candidate.PathPattern != "/app/orders/lookup" {
		t.Fatalf("쿼리 ID 형제: %v %+v", w, plan)
	}
	for _, obs := range []*candidateAccessObservationView{observed("/app/orders/lookup", ""), observed("/app/orders/lookup", "wrong=1", "wrong")} {
		if got := declaredReadTypes(in.Types, obs); len(got) != 0 {
			t.Fatalf("ID 없는 고정 조회를 선언 종류로 묶음: %+v", got)
		}
	}
	// 숫자형 고정 경로는 관찰 틀이 일반화되어도 실제 경로와 정확히 같은 선언이 우선이다.
	numeric := e3contract.TypeDeclaration{Type: "ordernumericlookup", Sharing: e3contract.SharingOwnerOnly, OwnerOnlyFields: []string{"address"},
		Read: e3contract.ReadSpec{PathTemplate: "/app/orders/123", IDQuery: "ref", DataPath: ".", OwnerPath: "UserId"}}
	numericObs := observed("/app/orders/123", "ref=a+b", "ref")
	if numericObs.Template != "/app/orders/{id}" {
		t.Fatalf("숫자형 고정 경로의 관찰 틀 전제: %s", numericObs.Template)
	}
	got := declaredReadTypes(append(in.Types, numeric), numericObs)
	if len(got) != 1 || got[0].Type != numeric.Type || readComparableObject(got, numericObs, 9).ResourceType != numeric.Type {
		t.Fatalf("숫자형 고정 경로 형제가 우선하지 않음: %+v", got)
	}
	if got := declaredReadTypes(append(in.Types, numeric), observed("/app/orders/123", "")); len(got) != 0 {
		t.Fatalf("쿼리 없는 숫자형 고정 조회를 일반 경로 ID로 묶음: %+v", got)
	}
	if got := declaredReadTypes(append(in.Types, numeric, numeric), numericObs); len(got) != 2 || readComparableObject(got, numericObs, 9).Ref != "" {
		t.Fatalf("같은 고정 조회 종류 둘을 하나로 선택: %+v", got)
	}
	// 위험 인코딩 조각·쿼리가 붙은 경로 ID 요청은 선언 종류로 묶지 않는다(맞는 종류가 없어 검토 명세 경로로 기다린다, §4-3).
	for _, obs := range []*candidateAccessObservationView{observed("/app/orders/a%2fb", ""), observed("/app/orders/orderAlpha", "x=1", "x"), observed("/app/orders/a/b", "")} {
		if w, plan := b.accessReviewReadiness(job, obs, 9, nil); plan != nil || !containsAll(w, accessWaitReviewSpec) {
			t.Fatalf("%s?%s: %v %+v", obs.Path, obs.query, w, plan)
		}
	}
	if got := declaredReadTypes(in.Types, observed("/app/orders/orderAlpha", "x=1", "x")); len(got) != 0 {
		t.Fatalf("쿼리 붙은 경로를 대체 종류 맞춤으로 받음: %+v", got)
	}
	if got := declaredReadTypes([]e3contract.TypeDeclaration{in.Types[2], in.Types[2]}, observed("/app/orders/orderAlpha", "")); len(got) != 2 {
		t.Fatalf("같은 틀의 두 종류를 단일 종류로 축소: %+v", got)
	} else if object := readComparableObject(got, observed("/app/orders/orderAlpha", ""), 9); object.Ref != "" {
		t.Fatalf("같은 틀의 두 종류를 객체로 묶음: %+v", object)
	}
}
