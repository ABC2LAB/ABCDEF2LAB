//go:build linux

package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"testing"

	"github.com/Autumn-27/artex/e2proxy"
)

// 쿼리가 있는 기능 조회 규칙(R4)은 실행 정책 문서 검사와 실행 factory가 같은 정준 쿼리로 읽는다. 쿼리는 지문에 들어가고, 기능 조회
// 목적이 아닌 목적 규칙·정준 모양이 아닌 쿼리·GET이 아닌 메서드는 두 경로 모두 거부한다.
func TestE3FunctionExactQueryRuleInBothPolicyPaths(t *testing.T) {
	host, _, policy := e2HostPolicyFixture(t)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	paths := func(p E2HTTPFilePolicy) (string, error, string, error) {
		t.Helper()
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		_, document, docErr := ValidateE2HTTPRunPolicyDocument(raw)
		if err := os.WriteFile(host.PolicyFile, raw, 0600); err != nil {
			t.Fatal(err)
		}
		authority := &standaloneAuthorityFixture{ctx: ctx, digest: sha256.Sum256(raw)}
		loaded, loadErr := LoadE2HTTPRuntimeOptions(ctx, E2HTTPFileOptions{PolicyFile: host.PolicyFile, Authority: authority, Supervisor: standaloneSupervisorFixture{}})
		return document, docErr, loaded.PolicyFingerprintSHA256, loadErr
	}
	with := func(rule E2HTTPFileRule) E2HTTPFilePolicy {
		p := policy
		p.Rules = append(append([]E2HTTPFileRule(nil), policy.Rules...), rule)
		return p
	}
	function := E2HTTPFileRule{Ref: "e3-function", Purpose: e2proxy.PurposeE3FunctionRead, Origin: "https://example.invalid", ConnectIP: "127.0.0.1",
		PathPrefix: "/admin/report", PathScopeRef: "e3-function-path", Methods: []string{"GET"}, ExactQuery: "scope=all&view=full"}
	doc, docErr, run, loadErr := paths(with(function))
	if docErr != nil || loadErr != nil || doc == "" || doc != run {
		t.Fatalf("쿼리 기능 조회 규칙 거부 또는 두 경로 지문 다름: %v %v", docErr, loadErr)
	}
	other := function
	other.ExactQuery = "scope=mine&view=full"
	otherDoc, otherErr, otherRun, otherLoad := paths(with(other))
	if otherErr != nil || otherLoad != nil || otherDoc != otherRun || otherDoc == doc {
		t.Fatalf("다른 기능 쿼리가 같은 지문: %v %v", otherErr, otherLoad)
	}
	for name, rule := range map[string]E2HTTPFileRule{
		"not_canonical": func() E2HTTPFileRule { r := function; r.ExactQuery = "view=full&scope=all"; return r }(),
		"post":          func() E2HTTPFileRule { r := function; r.Methods = []string{"POST"}; return r }(),
		"read_purpose": func() E2HTTPFileRule {
			r := function
			r.Ref, r.Purpose, r.PathPrefix = "e3-0-read", e2proxy.PurposeE3Read, "/report/{id}"
			return r
		}(),
		"identity": func() E2HTTPFileRule {
			r := function
			r.Ref, r.Purpose = "e3-identity", e2proxy.PurposeE3Identity
			return r
		}(),
		"with_id_query": func() E2HTTPFileRule { r := function; r.IDQuery = "report_id"; return r }(),
	} {
		_, docErr, _, loadErr := paths(with(rule))
		if docErr == nil || loadErr == nil {
			t.Errorf("%s: 기능 쿼리 규칙 수용: %v %v", name, docErr, loadErr)
		}
	}
}
