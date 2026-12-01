package main

import (
	"encoding/json"
	"strings"
	"testing"
)

// 경로 틀(계약 access-policy-confirmation §2): 식별자 모양 조각만 {id}로 바꾼다. 이름·버전 같은 일반 조각은 그대로다.
func TestAccessPolicyTemplate(t *testing.T) {
	for in, want := range map[string]string{
		"/api/Orders/5":         "/api/Orders/{id}",
		"/rest/basket/12/items": "/rest/basket/{id}/items",
		"/api/v1/users/0f8fad5b-d9cb-469f-a165-70867728950e": "/api/v1/users/{id}",
		"/files/deadbeef42":                     "/files/{id}",
		"/api/Products":                         "/api/Products",
		"/admin/application-configuration":      "/admin/application-configuration",
		"/api/reports/abcdefghijklmnopqrstuvwx": "/api/reports/abcdefghijklmnopqrstuvwx", // 숫자 없는 긴 이름은 식별자로 보지 않는다
		"/":                                     "/",
		"api/Orders/5":                          "",
		"/api/Orders/5?x=1":                     "",
		"/api/{id}":                             "",
	} {
		if got := accessPolicyTemplate(in); got != want {
			t.Errorf("%s → %q, want %q", in, got, want)
		}
	}
	for labels, want := range map[string]string{
		"idor":                           accessPolicyObject,
		"BOLA order access":              accessPolicyObject,
		"access_control":                 accessPolicyObject,
		"bfla admin":                     accessPolicyFunction,
		"privilege escalation":           accessPolicyFunction,
		"sql_injection":                  "",
		"server version banner exposure": "",
	} {
		if got := accessPolicyKindOf(labels); got != want {
			t.Errorf("%s → %q, want %q", labels, got, want)
		}
	}
}

func accessPolicySourceFixture() accessPolicySource {
	return accessPolicySource{TaskID: "9", CandidateID: 3, EvidenceDigest: strings.Repeat("a", 64), CallRef: "call-1"}
}

// 정책 판(§4): 같은 답은 멱등, 다른 답은 지금 판을 가리켜야만 새 판, 다시 열어도 같고, 대상 판이 바뀌면 지금 정책이 없다.
// '잘 모르겠어요'도 한 판으로 남는다. 위조 줄은 재생이 받지 않는다.
func TestAccessPolicyVersionsAndReuse(t *testing.T) {
	r, root, target := accountTestTarget(t, true)
	scope := accessPolicyScope{Kind: accessPolicyObject, Method: "GET", PathTemplate: "/api/Orders/{id}"}
	if _, ok, err := r.currentAccessPolicy("ARTEX", target.ID, scope); err != nil || ok {
		t.Fatalf("policy before any answer: %v %v", ok, err)
	}
	unknown, err := r.putAccessPolicy("ARTEX", target.ID, accessPolicyInput{Scope: scope, Choice: "unknown", Source: accessPolicySourceFixture()})
	if err != nil || unknown.Structured.ExpectedAccess != "unknown" {
		t.Fatalf("unknown answer: %+v %v", unknown, err)
	}
	// 지금 판과 다른 답은 앞 판을 가리켜야 한다
	if _, err := r.putAccessPolicy("ARTEX", target.ID, accessPolicyInput{Scope: scope, Choice: "owner_only", Source: accessPolicySourceFixture()}); err != errAccessPolicyConflict {
		t.Fatalf("silent overwrite: %v", err)
	}
	owner, err := r.putAccessPolicy("ARTEX", target.ID, accessPolicyInput{Scope: scope, Choice: "owner_only", Supersedes: unknown.ID, Source: accessPolicySourceFixture()})
	if err != nil || owner.Supersedes != unknown.ID || owner.Structured != (accessPolicyStructured{ExpectedAccess: "owner_only", Sharing: "resolved_none"}) {
		t.Fatalf("owner_only: %+v %v", owner, err)
	}
	again, err := r.putAccessPolicy("ARTEX", target.ID, accessPolicyInput{Scope: scope, Choice: "owner_only", Source: accessPolicySourceFixture()})
	if err != nil || again.ID != owner.ID {
		t.Fatalf("same answer not idempotent: %+v %v", again, err)
	}
	// 다른 범위(메서드·틀·종류)는 따로다
	for _, other := range []accessPolicyScope{
		{Kind: accessPolicyObject, Method: "DELETE", PathTemplate: "/api/Orders/{id}"},
		{Kind: accessPolicyObject, Method: "GET", PathTemplate: "/api/Users/{id}"},
		{Kind: accessPolicyFunction, Method: "GET", PathTemplate: "/api/Orders/{id}"},
	} {
		if _, ok, _ := r.currentAccessPolicy("ARTEX", target.ID, other); ok {
			t.Fatalf("policy leaked to another scope: %+v", other)
		}
	}
	if _, err := r.putAccessPolicy("ARTEX", target.ID, accessPolicyInput{Scope: scope, Choice: "admin_only", Supersedes: owner.ID, Source: accessPolicySourceFixture()}); err == nil {
		t.Fatal("function choice accepted for object scope")
	}
	if _, err := r.putAccessPolicy("other", target.ID, accessPolicyInput{Scope: scope, Choice: "public", Supersedes: owner.ID, Source: accessPolicySourceFixture()}); err == nil {
		t.Fatal("another principal stated a policy")
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := newProductTargetRegistry(root, r.policy, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if p, ok, _ := reopened.currentAccessPolicy("ARTEX", target.ID, scope); !ok || p.ID != owner.ID || p.Digest != owner.Digest {
		t.Fatalf("replayed current: %+v %v", p, ok)
	}
	// 대상 판이 바뀌면(철회) 지금 정책이 없다 — 질문이 다시 뜬다
	if _, err := reopened.revoke("ARTEX", target.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := reopened.currentAccessPolicy("ARTEX", target.ID, scope); ok {
		t.Fatal("policy survived target revocation")
	}
	reopened.Close()
}

func TestAccessPolicyReplayRejectsForged(t *testing.T) {
	for name, forge := range map[string]func(*productAccessPolicy){
		"digest":          func(p *productAccessPolicy) { p.Note = "changed" },
		"structured":      func(p *productAccessPolicy) { p.Structured.ExpectedAccess = "public" },
		"choice for kind": func(p *productAccessPolicy) { p.Choice = "admin_only" },
		"actor":           func(p *productAccessPolicy) { p.StatedBy = "someone" },
		"future revision": func(p *productAccessPolicy) { p.TargetRevision = 99 },
		"template":        func(p *productAccessPolicy) { p.PathTemplate = "/api/{x}" },
		"dangling supersedes": func(p *productAccessPolicy) {
			p.Supersedes = "ap-" + strings.Repeat("0", 32)
		},
	} {
		t.Run(name, func(t *testing.T) {
			r, root, target := accountTestTarget(t, true)
			p := productAccessPolicy{Version: accessPolicyVersion, ID: "ap-" + strings.Repeat("1", 32), TargetID: target.ID, TargetRevision: target.Revision,
				accessPolicyScope: accessPolicyScope{Kind: accessPolicyObject, Method: "GET", PathTemplate: "/api/Orders/{id}"}, Choice: "owner_only",
				Structured: accessPolicyStructuredOf(accessPolicyObject, "owner_only"), StatedBy: "ARTEX", StatedAt: r.now(), Source: accessPolicySourceFixture()}
			p.Digest, _ = p.digest()
			forge(&p)
			if name != "digest" && name != "structured" {
				p.Digest, _ = p.digest()
			}
			raw, _ := json.Marshal(p)
			if err := r.accessPolicyJournal.Append(raw); err != nil {
				t.Fatal(err)
			}
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			if reopened, err := newProductTargetRegistry(root, r.policy, func() error { return nil }); err == nil {
				reopened.Close()
				t.Fatal("forged policy line replayed")
			}
		})
	}
}
