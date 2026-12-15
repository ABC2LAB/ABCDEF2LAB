//go:build linux

package main

import (
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/server"
	"github.com/Autumn-27/artex/transmit"
)

// 검토 명세 시험용 원래 회차: 두 회원이 신원 GET(/app/me)을 받았고, tester-b가 tester-a 소유 주문(/app/orders/5)을 읽었다.
// 공유 목록(/app/shop)은 신원 칸이 없는 2xx JSON이다. 시도 경로 기록·화면용 요청/응답 기록·서명 사건을 실제 형식으로 쓴다.
const (
	reviewShaA = "aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111aaaa1111"
	reviewShaB = "bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222bbbb2222"
)

type reviewFixtureAttempt struct {
	id, account, path, body string
}

var reviewFixtureAttempts = []reviewFixtureAttempt{
	{strings.Repeat("a1", 16), "tester-a", "/app/me", `{"user":{"email":"a@x.test","role":"user"}}`},
	{strings.Repeat("b1", 16), "tester-b", "/app/me", `{"user":{"email":"b@x.test","role":"user"}}`},
	{strings.Repeat("c1", 16), "tester-b", "/app/orders/5", `{"order":{"id":5,"owner":"a@x.test","address":"Seoul 1","note":""}}`},
	{strings.Repeat("d1", 16), "tester-a", "/app/shop", `{"items":[]}`},
}

func reviewSpecRunFixture(t *testing.T) string {
	t.Helper()
	runsDir, _ := liveRunFixtureWith(t, func(add func(e2proxy.Event)) {
		for _, a := range reviewFixtureAttempts {
			e := liveEvent("result", "call-"+a.id[:4], a.id, 1, "allowed", e2proxy.Complete)
			e.Method = "GET"
			add(e)
		}
	}, func(p *server.E2HTTPFilePolicy) {
		p.Auth.Accounts = []server.E2HTTPFileAuthAccount{
			{Label: "tester-a", Role: diagnosisprep.AccountRoleMember, Credential: server.E2HTTPFilePin{File: "a.json", SHA256: reviewShaA}},
			{Label: "tester-b", Role: diagnosisprep.AccountRoleMember, Credential: server.E2HTTPFilePin{File: "b.json", SHA256: reviewShaB}}}
	})
	state := filepath.Join(runsDir, liveJob, "state")
	sha := map[string]string{"tester-a": reviewShaA, "tester-b": reviewShaB}
	var rows []byte
	exchanges := filepath.Join(state, server.E2AttemptExchangesDir)
	if err := os.Mkdir(exchanges, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, a := range reviewFixtureAttempts {
		row, _ := json.Marshal(server.E2AttemptPatternRow{AttemptID: a.id, ObservedPath: a.path, QueryAbsent: true,
			DisplayVersion: server.E2AttemptObservedDisplayVersion, RequestAuthContext: "cookie",
			RequestAccountRef: server.CandidateAccountRevision(a.account, sha[a.account])})
		rows = append(append(rows, row...), '\n')
		ex, _ := json.Marshal(server.E2AttemptExchangeRow{Version: server.E2AttemptExchangeVersion, AttemptID: a.id, Method: "GET", Target: a.path,
			RequestHeaders: server.E2ExchangeHeaders{Lines: []server.E2ExchangeHeader{}}, ResponseShown: true,
			ResponseHeaders: &server.E2ExchangeHeaders{Lines: []server.E2ExchangeHeader{{Name: "Content-Type", Value: "application/json; charset=utf-8"}}},
			ResponseBody:    &server.E2ExchangeBody{Text: a.body, Size: len(a.body)}})
		if err := os.WriteFile(filepath.Join(exchanges, a.id+".json"), ex, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeState(t, state, server.E2AttemptPatternsFile, rows)
	return runsDir
}

func reviewOrderObservation() *candidateAccessObservationView {
	return &candidateAccessObservationView{Method: "GET", Path: "/app/orders/5", Template: "/app/orders/{id}", queryAbsent: true,
		AccountLabel: "tester-b", attemptRef: reviewFixtureAttempts[2].id, evidenceDigest: strings.Repeat("d", 64)}
}

// 모델 제안은 원래 회차 저장 응답과 대조해 맞을 때만 받는다(계약 selected-access-review §4-3, 규칙 4): 신원은 신원 후보 경로이고
// 계정별 값이 비지 않고 서로 다를 때, 객체는 조회 틀이 관찰에 맞고 칸이 원본 응답에 있으며 소유자 값이 어떤 회원의 저장 신원 값과
// 같을 때다. 못 받은 까닭은 닫힌 코드로만 남는다.
func TestReviewProposalCheckedAgainstStoredResponses(t *testing.T) {
	runsDir := reviewSpecRunFixture(t)
	stored := readReviewStoredRun(t.Context(), runsDir, liveJob, reviewFixtureAttempts[2].id)
	if len(stored.identities["/app/me"]) != 2 || len(stored.identities["/app/shop"]) != 1 || stored.original == nil || !stored.original.complete ||
		len(stored.identities["/app/orders/5"]) != 1 {
		t.Fatalf("저장 재료: %+v", stored)
	}
	if paths := stored.identityPaths(); paths[0] != "/app/me" {
		t.Fatalf("신원 후보 순서(계정 많은 경로 먼저): %v", paths)
	}
	obs := reviewOrderObservation()
	identity := &reviewSpecIdentity{Path: "/app/me", SubjectIDPath: "user.email"}
	object := &reviewSpecObject{ReadPathTemplate: "/app/orders/{id}", OwnerPath: "order.owner", OwnerOnlyFields: []string{"order.address"}}
	got := checkReviewProposal(accessPolicyObject, identity, object, stored, obs)
	if !got.identityAccepted || !got.objectAccepted || got.ownerAccount != "tester-a" || len(got.rejected) != 0 {
		t.Fatalf("맞는 제안: %+v", got)
	}
	for name, tc := range map[string]struct {
		identity *reviewSpecIdentity
		object   *reviewSpecObject
		want     string
		identOK  bool
	}{
		"신원 경로 관찰 없음": {&reviewSpecIdentity{Path: "/app/profile", SubjectIDPath: "user.email"}, object, reviewRejectIdentityUnobserved, false},
		"계정마다 같은 값":   {&reviewSpecIdentity{Path: "/app/me", SubjectIDPath: "user.role"}, object, reviewRejectIdentityNotDistinct, false},
		"신원 칸 없음":     {&reviewSpecIdentity{Path: "/app/shop", SubjectIDPath: "user.email"}, object, reviewRejectIdentitySubject, false},
		"소유자 값 불일치":   {identity, &reviewSpecObject{ReadPathTemplate: "/app/orders/{id}", OwnerPath: "order.id", OwnerOnlyFields: []string{"order.address"}}, reviewRejectOwnerValue, true},
		"빈 소유자 전용 칸":  {identity, &reviewSpecObject{ReadPathTemplate: "/app/orders/{id}", OwnerPath: "order.owner", OwnerOnlyFields: []string{"order.note"}}, reviewRejectObjectFields, true},
		"없는 칸":        {identity, &reviewSpecObject{ReadPathTemplate: "/app/orders/{id}", OwnerPath: "order.owner", OwnerOnlyFields: []string{"order.card"}}, reviewRejectObjectFields, true},
		"조회 틀 불일치":    {identity, &reviewSpecObject{ReadPathTemplate: "/app/items/{id}", OwnerPath: "order.owner", OwnerOnlyFields: []string{"order.address"}}, reviewRejectObjectTemplate, true},
	} {
		got := checkReviewProposal(accessPolicyObject, tc.identity, tc.object, stored, obs)
		if got.objectAccepted || got.identityAccepted != tc.identOK || !containsString(got.rejected, tc.want) {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// 원본 응답을 못 읽으면 객체 칸을 받지 않는다(운영자 질문으로 간다).
	noOriginal := stored
	noOriginal.original = nil
	if got := checkReviewProposal(accessPolicyObject, identity, object, noOriginal, obs); got.objectAccepted || !containsString(got.rejected, reviewRejectResponse) {
		t.Fatalf("원본 응답 없음: %+v", got)
	}
	// 운영자 답은 모양·관찰 맞춤·칸 존재만 보고, 소유자 값 대조는 진술로 대신한다.
	if !validateReviewAnswer(accessPolicyObject, nil, &reviewSpecObject{ReadPathTemplate: "/app/orders/{id}", OwnerPath: "order.id", OwnerOnlyFields: []string{"order.address"}}, stored, obs) {
		t.Fatal("운영자 객체 답을 거부함")
	}
	if validateReviewAnswer(accessPolicyObject, nil, &reviewSpecObject{ReadPathTemplate: "/app/orders/{id}", OwnerPath: "order.owner", OwnerOnlyFields: []string{"order.card"}}, stored, obs) ||
		validateReviewAnswer(accessPolicyFunction, nil, object, stored, obs) ||
		validateReviewAnswer(accessPolicyObject, &reviewSpecIdentity{Path: "/app/me?x=1", SubjectIDPath: "user.email"}, nil, stored, obs) {
		t.Fatal("규칙 밖 운영자 답을 받음")
	}
	// 선택지는 값 없이 칸 경로만이다.
	fields := reviewJSONFieldPaths(stored.original.root, reviewSpecMaxFieldChoices)
	if strings.Join(fields, ",") != "order,order.address,order.id,order.note,order.owner" {
		t.Fatalf("칸 선택지: %v", fields)
	}
}

// 모델 출력은 데이터다(규칙 4): 정해진 칸만, 경로·칸 모양 규칙, 질문은 한국어(한자 없음). 하나라도 틀리면 출력 전체를 버린다.
func TestParseReviewSpecOutput(t *testing.T) {
	good := "```json\n{\"identity\":{\"path\":\"/app/me\",\"subject_id_path\":\"user.email\"},\"object\":{\"read_path_template\":\"/app/orders/{id}\"," +
		"\"owner_path\":\"order.owner\",\"owner_only_fields\":[\"order.phone\",\"order.address\"]},\"questions\":[{\"field\":\"object\",\"text\":\"주문 주인 칸이 맞나요?\"}]}\n```"
	out, err := parseReviewSpecOutput(good, accessPolicyObject)
	if err != nil || out.Identity == nil || out.Object == nil || strings.Join(out.Object.OwnerOnlyFields, ",") != "order.address,order.phone" || len(out.Questions) != 1 {
		t.Fatalf("맞는 출력: %+v %v", out, err)
	}
	if out, err := parseReviewSpecOutput(good, accessPolicyFunction); err != nil || out.Object != nil || out.Identity == nil {
		t.Fatalf("기능 수준은 객체 칸을 버림: %+v %v", out, err)
	}
	for name, raw := range map[string]string{
		"모르는 칸":    `{"identity":null,"object":null,"questions":[],"verdict":"confirmed"}`,
		"영어 질문":    `{"identity":null,"object":null,"questions":[{"field":"identity","text":"Which path?"}]}`,
		"한자 질문":    `{"identity":null,"object":null,"questions":[{"field":"identity","text":"身元 경로는?"}]}`,
		"질문 넷":     `{"identity":null,"object":null,"questions":[{"field":"identity","text":"가"},{"field":"identity","text":"나"},{"field":"identity","text":"다"},{"field":"identity","text":"라"}]}`,
		"질의 붙은 신원": `{"identity":{"path":"/app/me?x=1","subject_id_path":"id"},"object":null,"questions":[]}`,
		"틀에 ID 둘":  `{"identity":null,"object":{"read_path_template":"/a/{id}/{id}","owner_path":"o","owner_only_fields":["x"]},"questions":[]}`,
		"겹치는 칸":    `{"identity":null,"object":{"read_path_template":"/a/{id}","owner_path":"o","owner_only_fields":["o.x"]},"questions":[]}`,
		"글 섞임":     `여기 있어요 {"identity":null,"object":null,"questions":[]}`,
	} {
		if _, err := parseReviewSpecOutput(raw, accessPolicyObject); err == nil {
			t.Errorf("%s: 받음", name)
		}
	}
}

// 선언 없는 대상의 객체 수준 후보(계약 §4-3): 모델 제안이 대조를 통과하고 운영자 정책이 소유자 전용이면, 한 종류짜리 선언을 합성해
// 관찰 방향(소유 = 소유자 값이 맞은 회원, 교차 = 요청 계정)으로 읽기 비교 계획을 만든다. 운영자가 신원 답을 바꾸면 모델 객체 칸은
// 이어 받지 않고(대조가 끊김), 감독자 대조도 계획이 바뀐 것으로 본다.
func TestReviewSpecReadinessSynthesizesDeclaration(t *testing.T) {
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
	runsDir := reviewSpecRunFixture(t)
	b := &urlPreparationRuntime{product: &productRuntime{targets: r}, config: urlPreparationInstallation{RunsDir: runsDir}}
	job := &diagnosisprep.Job{ID: liveJob, TaskID: "9", Scope: &diagnosisprep.Scope{TargetRef: target.ID}}
	original := &candidateverify.StoredObservationV2{Source: candidateverify.SourceV2{CallRef: "call-1",
		Observation: e2proxy.HTTPObservation{AttemptRef: reviewFixtureAttempts[2].id, Method: "GET", StatusCode: 200, RequestAuthContext: "cookie",
			RequestAccountRef: server.CandidateAccountRevision("tester-b", reviewShaB)}}}
	read := server.CandidateAccessObservation{Candidate: db.DiagnosticCandidate{ID: 1, VulnClass: "idor", Name: "주문 조회", CallRef: "call-1",
		EvidenceDigest: strings.Repeat("d", 64)}, Original: original}

	v, scope := b.candidateAccessView(job, read)
	if scope == nil || v.ReviewSpec == nil || v.ReviewSpec.Status != reviewSpecStatusNeedsAnswer || !containsAll(v.Missing, accessWaitReviewSpec) ||
		len(v.ReviewSpec.Questions) != 2 || !containsString(v.ReviewSpec.Choices.IdentityPaths, "/app/me") ||
		!containsString(v.ReviewSpec.Choices.Fields, "order.owner") {
		t.Fatalf("명세 대기: %+v %+v", v, v.ReviewSpec)
	}
	obs := v.Observation
	// 모델 제안(실제 모델 대신 같은 해석·대조 경로)과 운영자 정책 답.
	text := `{"identity":{"path":"/app/me","subject_id_path":"user.email"},"object":{"read_path_template":"/app/orders/{id}","owner_path":"order.owner",` +
		`"owner_only_fields":["order.address"]},"questions":[]}`
	out, err := parseReviewSpecOutput(text, accessPolicyObject)
	if err != nil {
		t.Fatal(err)
	}
	stored := readReviewStoredRun(t.Context(), runsDir, liveJob, obs.attemptRef)
	check := checkReviewProposal(accessPolicyObject, out.Identity, out.Object, stored, obs)
	src := accessPolicySource{TaskID: "9", CandidateID: 1, EvidenceDigest: strings.Repeat("d", 64), CallRef: "call-1"}
	if _, err := r.putAccessReviewSpec("ARTEX", target.ID, productAccessReviewSpec{Kind: accessPolicyObject, Entry: reviewSpecEntryProposal, Source: src,
		State: reviewProposalChecked, Identity: out.Identity, Object: out.Object, IdentityAccepted: check.identityAccepted, ObjectAccepted: check.objectAccepted,
		OwnerAccount: check.ownerAccount}); err != nil {
		t.Fatal(err)
	}
	// 같은 후보·근거에 제안은 하나다(다시 부르지 않음).
	if _, err := r.putAccessReviewSpec("ARTEX", target.ID, productAccessReviewSpec{Kind: accessPolicyObject, Entry: reviewSpecEntryProposal, Source: src,
		State: reviewProposalOutputInvalid, Rejected: []string{reviewRejectModelOutput}}); err == nil {
		t.Fatal("두 번째 제안을 받음")
	}
	// 정책 답 전: 명세는 다 찼지만 정책 질문이 남는다.
	if v, _ := b.candidateAccessView(job, read); v.VerificationReady || v.ReviewSpec.Status != reviewSpecStatusReady || !containsAll(v.Missing, accessMissingPolicy) ||
		v.ReviewSpec.Identity == nil || v.ReviewSpec.Identity.Origin != reviewSpecOriginModel {
		t.Fatalf("정책 전: %+v %+v", v, v.ReviewSpec)
	}
	policy, err := r.putAccessPolicy("ARTEX", target.ID, accessPolicyInput{Scope: *scope, Choice: "owner_only", Source: src})
	if err != nil {
		t.Fatal(err)
	}
	v, _ = b.candidateAccessView(job, read)
	if !v.VerificationReady || len(v.Missing) != 0 || v.Policy == nil || v.Policy.ID != policy.ID {
		t.Fatalf("준비: %+v", v)
	}
	w, plan := b.accessReviewReadiness(job, obs, 1, &policy)
	if len(w) != 0 || plan == nil {
		t.Fatalf("계획 없음: %v", w)
	}
	d := plan.declaration
	if len(d.Types) != 1 || d.Types[0].Type != "candidate_1" || d.Types[0].Sharing != e3contract.SharingOwnerOnly || d.Types[0].Read.OwnerPath != "order.owner" ||
		d.Types[0].Read.PathTemplate != "/app/orders/{id}" || d.Types[0].Create != (e3contract.CreateSpec{}) || d.Identity.Path != "/app/me" ||
		d.OwnerAccountLabel != "tester-b" || d.CrossAccountLabel != "tester-a" || !d.AccountsSamePrivilege || d.DeclaredBy != reviewSpecDeclaredBy {
		t.Fatalf("합성 선언: %+v", d)
	}
	if plan.direction != e3contract.ReadDirectionObservation || plan.owner != "tester-a" || plan.cross != "tester-b" || plan.object.ObjectID != "5" ||
		plan.candidate.PathPattern != "/app/orders/{id}" || plan.policyDigest != policy.Digest || plan.declarationDigest != accessDeclarationDigest(d) ||
		plan.applied.PolicyOrigin == "" || plan.applied.OwnerAccountLabel != "tester-a" {
		t.Fatalf("계획: %+v", plan)
	}
	if !b.accessReviewPlanCurrent(job, obs, 1, plan) {
		t.Fatal("바뀌지 않은 계획을 거부함")
	}
	// 운영자가 신원 답을 바꾸면 모델 객체 칸은 이어 받지 않는다 → 명세 대기, 이전 계획은 더 이상 현재가 아니다.
	if _, err := r.putAccessReviewSpec("ARTEX", target.ID, productAccessReviewSpec{Kind: accessPolicyObject, Entry: reviewSpecEntryAnswer, Source: src,
		Identity: &reviewSpecIdentity{Path: "/app/me", SubjectIDPath: "user.role"}}); err != nil {
		t.Fatal(err)
	}
	if w, again := b.accessReviewReadiness(job, obs, 1, &policy); again != nil || !containsAll(w, accessWaitReviewSpec) {
		t.Fatalf("신원 답 뒤: %v %+v", w, again)
	}
	if b.accessReviewPlanCurrent(job, obs, 1, plan) {
		t.Fatal("명세가 바뀐 계획을 현재로 봄")
	}
	// 객체 칸도 운영자가 답하면 다시 준비되고, 주인을 모르므로 선언 방향(A = 요청 계정)이다.
	if _, err := r.putAccessReviewSpec("ARTEX", target.ID, productAccessReviewSpec{Kind: accessPolicyObject, Entry: reviewSpecEntryAnswer, Source: src,
		Identity: &reviewSpecIdentity{Path: "/app/me", SubjectIDPath: "user.role"},
		Object:   &reviewSpecObject{ReadPathTemplate: "/app/orders/{id}", OwnerPath: "order.owner", OwnerOnlyFields: []string{"order.address"}}}); err != nil {
		t.Fatal(err)
	}
	w, plan = b.accessReviewReadiness(job, obs, 1, &policy)
	if len(w) != 0 || plan == nil || plan.direction != e3contract.ReadDirectionDeclaration || plan.owner != "tester-b" || plan.cross != "tester-a" {
		t.Fatalf("운영자 답 계획: %v %+v", w, plan)
	}
	// 다른 후보는 같은 대상 판의 운영자 신원 답을 재사용한다(객체 칸은 아님).
	other := reviewSpecKey{revision: target.Revision, taskID: "9", candidateID: 2, evidenceDigest: strings.Repeat("e", 64)}
	if spec := r.reviewSpecFor("ARTEX", target.ID, other, accessPolicyObject); spec.identity == nil || spec.identityOrigin != reviewSpecOriginReused || spec.object != nil {
		t.Fatalf("신원 재사용: %+v", spec)
	}
	// 같은 답을 다시 보내면 새 판을 만들지 않는다(멱등).
	before := len(r.accessReviewSpecs[target.ID].entries)
	if _, err := r.putAccessReviewSpec("ARTEX", target.ID, productAccessReviewSpec{Kind: accessPolicyObject, Entry: reviewSpecEntryAnswer, Source: src,
		Identity: &reviewSpecIdentity{Path: "/app/me", SubjectIDPath: "user.role"},
		Object:   &reviewSpecObject{ReadPathTemplate: "/app/orders/{id}", OwnerPath: "order.owner", OwnerOnlyFields: []string{"order.address"}}}); err != nil ||
		len(r.accessReviewSpecs[target.ID].entries) != before {
		t.Fatalf("멱등 답: %v", err)
	}
	// 범위 밖 신원 경로는 합성하지 않는다(대상 승인 경로 밖).
	if reviewSpecAnswerInScope(r.records[target.ID], &reviewSpecIdentity{Path: "/other/me", SubjectIDPath: "id"}, nil, "") {
		t.Fatal("승인 범위 밖 신원 경로를 받음")
	}
}

// 기능 수준(BFLA D1)도 선언 없이 검토 명세의 신원만으로 계획이 생긴다. 일반 회원 쪽은 후보 관찰 계정이다.
func TestFunctionReviewSpecReadiness(t *testing.T) {
	r, _, target, _ := declarationTestTarget(t)
	for label, role := range map[string]string{"admin-a": diagnosisprep.AccountRoleAdmin, "tester-a": diagnosisprep.AccountRoleMember, "tester-b": diagnosisprep.AccountRoleMember} {
		if _, err := r.registerAccount("ARTEX", target.ID, label); err != nil {
			t.Fatal(err)
		}
		if _, err := r.setAccountCredential("ARTEX", target.ID, label, diagnosisprep.AccountCredential{Username: "u-" + label, Password: "p-" + label}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.setAccountRole("ARTEX", target.ID, label, role); err != nil {
			t.Fatal(err)
		}
	}
	b := &urlPreparationRuntime{product: &productRuntime{targets: r}}
	job := &diagnosisprep.Job{ID: "job-x", TaskID: "9", Scope: &diagnosisprep.Scope{TargetRef: target.ID}}
	obs := &candidateAccessObservationView{Method: "GET", Path: "/app/admin/users", Template: "/app/admin/users", queryAbsent: true,
		AccountLabel: "tester-b", evidenceDigest: strings.Repeat("d", 64)}
	scope := accessPolicyScope{Kind: accessPolicyFunction, Method: "GET", PathTemplate: "/app/admin/users"}
	src := accessPolicySource{TaskID: "9", CandidateID: 11, EvidenceDigest: strings.Repeat("d", 64), CallRef: "call-1"}
	policy, err := r.putAccessPolicy("ARTEX", target.ID, accessPolicyInput{Scope: scope, Choice: "admin_only", ReadOnly: true, Source: src})
	if err != nil {
		t.Fatal(err)
	}
	if w, plan := b.reviewReadiness(accessPolicyFunction, job, obs, 11, &policy); plan != nil || !containsAll(w, accessWaitReviewSpec) {
		t.Fatalf("명세 없음: %v %+v", w, plan)
	}
	if _, err := r.putAccessReviewSpec("ARTEX", target.ID, productAccessReviewSpec{Kind: accessPolicyFunction, Entry: reviewSpecEntryAnswer, Source: src,
		Identity: &reviewSpecIdentity{Path: "/app/me", SubjectIDPath: "user.email"}}); err != nil {
		t.Fatal(err)
	}
	w, plan := b.reviewReadiness(accessPolicyFunction, job, obs, 11, &policy)
	if len(w) != 0 || plan == nil || plan.privileged != "admin-a" || plan.unprivileged != "tester-b" || plan.declaration.Identity.Path != "/app/me" ||
		len(plan.declaration.Types) != 1 || plan.declaration.Types[0].Sharing != e3contract.SharingShared || plan.declaration.OwnerAccountLabel != "" {
		t.Fatalf("기능 계획: %v %+v", w, plan)
	}
	if !b.accessReviewPlanCurrent(job, obs, 11, plan) {
		t.Fatal("바뀌지 않은 기능 계획을 거부함")
	}
}

// 검토 명세 저널은 재시작 뒤에도 같은 현재 명세를 낸다(제안 줄·답 줄 재생, digest 대조). 대상 철회 뒤에는 쓰지 않는다.
func TestReviewSpecJournalReplay(t *testing.T) {
	r, root, target := accountTestTarget(t, true)
	src := accessPolicySource{TaskID: "9", CandidateID: 1, EvidenceDigest: strings.Repeat("d", 64), CallRef: "call-1"}
	key := reviewSpecKey{revision: target.Revision, taskID: "9", candidateID: 1, evidenceDigest: strings.Repeat("d", 64)}
	object := &reviewSpecObject{ReadPathTemplate: "/read/items/{id}", OwnerPath: "owner", OwnerOnlyFields: []string{"secret"}}
	if _, err := r.putAccessReviewSpec("ARTEX", target.ID, productAccessReviewSpec{Kind: accessPolicyObject, Entry: reviewSpecEntryProposal, Source: src,
		State: reviewProposalChecked, Identity: &reviewSpecIdentity{Path: "/read/me", SubjectIDPath: "name"}, Object: object, IdentityAccepted: true,
		ObjectAccepted: true, OwnerAccount: "tester-a", Rejected: []string{}, Questions: []reviewSpecQuestion{{Field: "object", Text: "주인 칸이 맞나요?"}}}); err != nil {
		t.Fatal(err)
	}
	// 받지 않은 칸을 받았다고 적은 줄, 한국어가 아닌 질문은 저장 전에 거절한다.
	for name, bad := range map[string]productAccessReviewSpec{
		"신원 없이 객체 받음": {Kind: accessPolicyObject, Entry: reviewSpecEntryProposal, Source: accessPolicySource{TaskID: "9", CandidateID: 2, EvidenceDigest: strings.Repeat("d", 64), CallRef: "call-1"},
			State: reviewProposalChecked, Object: object, ObjectAccepted: true},
		"영어 질문": {Kind: accessPolicyObject, Entry: reviewSpecEntryProposal, Source: accessPolicySource{TaskID: "9", CandidateID: 3, EvidenceDigest: strings.Repeat("d", 64), CallRef: "call-1"},
			State: reviewProposalChecked, Questions: []reviewSpecQuestion{{Field: "identity", Text: "which path"}}},
		"빈 답": {Kind: accessPolicyObject, Entry: reviewSpecEntryAnswer, Source: src},
	} {
		if _, err := r.putAccessReviewSpec("ARTEX", target.ID, bad); err == nil {
			t.Errorf("%s: 저장됨", name)
		}
	}
	want := r.reviewSpecFor("ARTEX", target.ID, key, accessPolicyObject)
	if !want.complete(accessPolicyObject) || want.ownerAccount != "tester-a" || want.identityOrigin != reviewSpecOriginModel {
		t.Fatalf("현재 명세: %+v", want)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := newProductTargetRegistry(root, r.policy, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got := reopened.reviewSpecFor("ARTEX", target.ID, key, accessPolicyObject)
	if !got.complete(accessPolicyObject) || got.ownerAccount != want.ownerAccount || *got.identity != *want.identity || !sameReviewObject(got.object, want.object) ||
		len(got.used) != len(want.used) || got.used[0].Digest != want.used[0].Digest {
		t.Fatalf("재시작 뒤 명세: %+v", got)
	}
	if !reopened.reviewSpecProposed("ARTEX", target.ID, key) {
		t.Fatal("재시작 뒤 제안 줄을 잃음")
	}
	if _, err := reopened.revoke("ARTEX", target.ID); err != nil {
		t.Fatal(err)
	}
	if spec := reopened.reviewSpecFor("ARTEX", target.ID, key, accessPolicyObject); spec.identity != nil {
		t.Fatalf("철회 뒤 명세를 씀: %+v", spec)
	}
}

// 검토 명세 경로의 발급(계약 §4-3): 계획의 합성 선언을 그대로 동결하고 발급 정책 검사가 그 digest를 대조한다. 계획 선언 digest가
// 어긋나거나, 선언 없이 표식(쓰기) 계획이면 발급하지 않는다.
func TestIssueAccessReviewFreezesSpecDeclaration(t *testing.T) {
	registry, _, target, _ := declarationTestTarget(t)
	rec, err := registry.lookup("ARTEX", target.Origin+"/app", "")
	if err != nil {
		t.Fatal(err)
	}
	registry.lookupIP = func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("10.200.1.20")}, nil
	}
	registry.probe = func(context.Context, string, string, int) (string, time.Time, error) {
		return strings.Repeat("b", 64), time.Now().Add(time.Hour), nil
	}
	const job = "job-e3-spec"
	loaded := connectionTestProfile(registry, rec)
	loaded.policy.Rules[0].PathPrefix = "/app"
	loaded.policy.Rules[0].Methods = []string{"GET", "POST"}
	loaded.policy.Rules[0].ApprovalDisplay = server.RequestApprovalDisplay{QueryKeys: []string{}, JSONFields: []string{}}
	loaded.policy.ApprovalMode = e2proxy.ApprovalPreauthorizedScope
	loaded.policy.MaxRequests = 100
	loaded.policy.Auth = &server.E2HTTPFileAuth{Accounts: []server.E2HTTPFileAuthAccount{{Label: "tester-a"}, {Label: "tester-b"}}}
	loaded.launch.E2HostSocket = "/run/e2-host/audit.sock"
	loaded.launch.ShutdownTimeoutSeconds = 1
	loaded.profile = urlPreparationProfile{ValidFrom: time.Now().Add(-time.Minute), ValidUntil: time.Now().Add(time.Hour),
		Budget: diagnosisprep.Budget{DurationSeconds: 600}}
	if err := loaded.prepareTargetConnection(t.Context(), nil, job); err != nil {
		t.Fatal(err)
	}
	spec := effectiveReviewSpec{identity: &reviewSpecIdentity{Path: "/app/me", SubjectIDPath: "user.email"},
		object: &reviewSpecObject{ReadPathTemplate: "/app/orders/{id}", OwnerPath: "order.owner", OwnerOnlyFields: []string{"order.address"}},
		used:   []productAccessReviewSpec{{StatedAt: time.Now().UTC().Truncate(time.Microsecond)}}}
	decl, ok := reviewSpecDeclaration(*loaded.productTarget, spec, accessPolicyObject, "/app/orders/5", 1, "tester-b", "tester-a")
	if !ok {
		t.Fatal("합성 선언 실패")
	}
	obs := &candidateAccessObservationView{Method: "GET", Path: "/app/orders/5", Template: "/app/orders/{id}", queryAbsent: true}
	plan := &accessReviewPlan{kind: accessPolicyObject, record: *loaded.productTarget, declaration: decl, declarationDigest: accessDeclarationDigest(decl),
		candidate: e3contract.Candidate{Ref: accessReviewCandidateRef(1), Method: "GET", PathPattern: "/app/orders/{id}"},
		object:    readComparableObject(decl.Types, obs, 1), direction: e3contract.ReadDirectionObservation, owner: "tester-a", cross: "tester-b"}
	if plan.object.Ref == "" {
		t.Fatal("명세 조회 틀로 객체를 고르지 못함")
	}
	if _, reason := openAccessReviewFor(&loaded.policy, plan, *loaded.productTarget); reason != "" {
		t.Fatalf("후속 검토를 열지 못함: %s", reason)
	}
	evidence := strings.Repeat("c", 64)
	if shapeAccessReviewPolicy(loaded, evidence) < 1 {
		t.Fatal("후속 검토 정책 모양 맞추기 실패")
	}
	runs := t.TempDir()
	if err := os.Chmod(runs, 0700); err != nil {
		t.Fatal(err)
	}
	runtime := &urlPreparationRuntime{config: urlPreparationInstallation{RunsDir: runs}}
	actual := server.FirstDiagnosisPreparedTask{TaskID: 42, ExplorationID: 43}
	// 계획 digest가 선언과 어긋나면 발급하지 않는다.
	forged := *plan
	forged.declarationDigest = strings.Repeat("0", 64)
	if _, err := runtime.issueAccessReview(loaded, job, actual, &forged); err == nil {
		t.Fatal("digest가 어긋난 계획을 발급함")
	}
	// 선언 없는 대상의 표식(쓰기) 계획은 발급하지 않는다.
	marker := *plan
	marker.object = e3contract.ObjectSpec{}
	if _, err := runtime.issueAccessReview(loaded, job, actual, &marker); err == nil {
		t.Fatal("선언 없는 표식 계획을 발급함")
	}
	launch, err := runtime.issueAccessReview(loaded, job, actual, plan)
	if err != nil {
		t.Fatal(err)
	}
	scope := transmit.Scope{TaskRef: "42", RunRef: "run-" + job, CaseRef: evidence, ResetRef: loaded.policy.ResetRef, PolicyRef: "policy-" + job}
	if err := checkAccessReviewAuthority(launch, scope, plan.declarationDigest, nil); err != nil {
		t.Fatalf("합성 선언 동결을 거부함: %v", err)
	}
	frozen, err := productDeclarationReader{runsDir: runs}.ReadFrozen(t.Context(), e3contract.PolicySource{Kind: e3contract.PolicyProductDeclaration,
		Ref: productFrozenPolicyRefPrefix + job})
	if err != nil || accessDeclarationDigest(frozen) != plan.declarationDigest || frozen.Types[0].Type != "candidate_1" {
		t.Fatalf("동결본: %+v %v", frozen, err)
	}
}

// 부분 답 멱등(Codex 리뷰 12/15): 신원 답 I → 객체 답 O → 같은 I 다시 보내기에서 새 줄을 남기지 않아 진술 시각·합성 선언 digest가
// 그대로다. 실제로 바꾼 답은 새 줄이다.
func TestReviewSpecPartialAnswerIdempotent(t *testing.T) {
	r, _, target := accountTestTarget(t, true)
	defer r.Close()
	src := accessPolicySource{TaskID: "9", CandidateID: 1, EvidenceDigest: strings.Repeat("d", 64), CallRef: "call-1"}
	key := reviewSpecKey{revision: target.Revision, taskID: "9", candidateID: 1, evidenceDigest: strings.Repeat("d", 64)}
	identity := &reviewSpecIdentity{Path: "/read/me", SubjectIDPath: "name"}
	object := &reviewSpecObject{ReadPathTemplate: "/read/items/{id}", OwnerPath: "owner", OwnerOnlyFields: []string{"secret"}}
	answer := func(i *reviewSpecIdentity, o *reviewSpecObject) productAccessReviewSpec {
		t.Helper()
		got, err := r.putAccessReviewSpec("ARTEX", target.ID, productAccessReviewSpec{Kind: accessPolicyObject, Entry: reviewSpecEntryAnswer,
			Source: src, Identity: i, Object: o})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	entries := func() int { return len(r.accessReviewSpecs[target.ID].entries) }
	answer(identity, nil)
	objectLine := answer(nil, object)
	before, n := r.reviewSpecFor("ARTEX", target.ID, key, accessPolicyObject), entries()
	if !before.complete(accessPolicyObject) {
		t.Fatalf("두 부분 답 뒤 명세: %+v", before)
	}
	again := answer(&reviewSpecIdentity{Path: "/read/me", SubjectIDPath: "name"}, nil)
	sameObject := answer(nil, &reviewSpecObject{ReadPathTemplate: "/read/items/{id}", OwnerPath: "owner", OwnerOnlyFields: []string{"secret"}})
	both := answer(identity, object)
	after := r.reviewSpecFor("ARTEX", target.ID, key, accessPolicyObject)
	if entries() != n || again.ID != objectLine.ID || sameObject.ID != objectLine.ID || both.ID != objectLine.ID || len(after.used) != len(before.used) {
		t.Fatalf("같은 부분 답이 새 줄을 남김: 줄 %d→%d, %s %s %s", n, entries(), again.ID, sameObject.ID, both.ID)
	}
	for i := range after.used {
		if after.used[i].ID != before.used[i].ID {
			t.Fatalf("명세가 쓰는 줄이 바뀜: %s → %s", before.used[i].ID, after.used[i].ID)
		}
	}
	answer(&reviewSpecIdentity{Path: "/read/me", SubjectIDPath: "email"}, nil)
	if entries() != n+1 {
		t.Fatalf("바꾼 답이 새 줄이 아님: %d", entries())
	}
}

// 질문 상한(Codex 리뷰 12/15): 모델이 한 칸에 상한만큼 물어도 다른 못 정한 칸 질문이 밀려나지 않고 전체는 상한 안이다.
func TestReviewSpecQuestionsCapped(t *testing.T) {
	q := func(field string, n int) []reviewSpecQuestion {
		out := make([]reviewSpecQuestion, n)
		for i := range out {
			out[i] = reviewSpecQuestion{Field: field, Text: "질문 " + strconv.Itoa(i)}
		}
		return out
	}
	identity := &reviewSpecIdentity{Path: "/read/me", SubjectIDPath: "name"}
	for name, tc := range map[string]struct {
		spec          effectiveReviewSpec
		kind          string
		identity, obj int
	}{
		"모델이 신원만 셋, 둘 다 못 정함": {spec: effectiveReviewSpec{proposal: &productAccessReviewSpec{Questions: q("identity", 3)}}, kind: accessPolicyObject, identity: 2, obj: 1},
		"모델 질문 없음":            {spec: effectiveReviewSpec{proposal: &productAccessReviewSpec{}}, kind: accessPolicyObject, identity: 1, obj: 1},
		"신원 정함, 객체 셋":         {spec: effectiveReviewSpec{identity: identity, proposal: &productAccessReviewSpec{Questions: q("object", 3)}}, kind: accessPolicyObject, obj: 3},
		"기능 수준은 신원만":          {spec: effectiveReviewSpec{proposal: &productAccessReviewSpec{Questions: q("identity", 3)}}, kind: accessPolicyFunction, identity: 3},
	} {
		got := reviewSpecQuestionsFor(tc.spec, tc.kind)
		counts := map[string]int{}
		for _, x := range got {
			counts[x.Field]++
		}
		if len(got) > reviewSpecMaxQuestions || counts["identity"] != tc.identity || counts["object"] != tc.obj {
			t.Errorf("%s: %+v", name, got)
		}
	}
}
