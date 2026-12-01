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

// 쿼리 ID 조회 규칙(read.id_query)은 실행 정책 문서 검사와 실행 factory가 같은 키로 읽는다. 키는 지문에 들어가고, E③ 조회
// 목적이 아닌 규칙에 붙으면 두 경로 모두 거부한다(docs/contracts/e3-read-query-id-decision.md §3.2).
func TestE3ReadIDQueryRuleInBothPolicyPaths(t *testing.T) {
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
	read := E2HTTPFileRule{Ref: "e3-0-read", Purpose: e2proxy.PurposeE3Read, Origin: "https://example.invalid", ConnectIP: "127.0.0.1",
		PathPrefix: "/report", PathScopeRef: "e3-0-read-path", Methods: []string{"GET"}, IDQuery: "report_id"}
	keyed, keyedErr, keyedRun, keyedLoad := paths(with(read))
	if keyedErr != nil || keyedLoad != nil || keyed == "" || keyed != keyedRun {
		t.Fatalf("쿼리 ID 조회 규칙 거부 또는 두 경로 지문 다름: %v %v", keyedErr, keyedLoad)
	}
	other := read
	other.IDQuery = "other_id"
	otherDoc, otherErr, otherRun, otherLoad := paths(with(other))
	if otherErr != nil || otherLoad != nil || otherDoc != otherRun || otherDoc == keyed {
		t.Fatalf("다른 쿼리 키가 같은 지문: %v %v", otherErr, otherLoad)
	}
	for name, rule := range map[string]E2HTTPFileRule{
		"path_has_id": func() E2HTTPFileRule { r := read; r.PathPrefix = "/report/{id}"; return r }(),
		"bad_key":     func() E2HTTPFileRule { r := read; r.IDQuery = "report id"; return r }(),
		"identity": func() E2HTTPFileRule {
			r := read
			r.Ref, r.Purpose = "e3-identity", e2proxy.PurposeE3Identity
			return r
		}(),
		"worker": func() E2HTTPFileRule {
			r := read
			r.Ref, r.Purpose = "worker-query", ""
			return r
		}(),
	} {
		_, docErr, _, loadErr := paths(with(rule))
		if docErr == nil || loadErr == nil {
			t.Errorf("%s: 쿼리 키 규칙 수용: %v %v", name, docErr, loadErr)
		}
	}
	// 문서의 칸 이름은 닫혀 있다: 모르는 칸은 거부한다.
	raw, err := json.Marshal(with(read))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		t.Fatal("정책 JSON")
	}
	rules := doc["rules"].([]any)
	rules[len(rules)-1].(map[string]any)["id_query_value"] = "x"
	unknown, _ := json.Marshal(doc)
	if _, _, err := ValidateE2HTTPRunPolicyDocument(unknown); err == nil {
		t.Fatal("모르는 규칙 칸 수용")
	}
}
