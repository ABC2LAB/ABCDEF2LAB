package e2proxy

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"sort"
	"testing"
)

func partSet(parts []CredentialPart) map[CredentialPartKind][]string {
	out := map[CredentialPartKind][]string{}
	for _, p := range parts {
		out[p.Kind] = append(out[p.Kind], string(p.Value))
	}
	for k := range out {
		sort.Strings(out[k])
	}
	return out
}

// 규칙 자격 헤더에서 꺼내는 값과 자리. E② 보호 값 목록(credentialValues)도 같은 값 집합이다(리팩터 전과 같음).
func TestRuleCredentialPartsKindsAndSameValuesAsExecutionSecrets(t *testing.T) {
	basic := base64.StdEncoding.EncodeToString([]byte("admin:s3cr3t-pass"))
	rules := []Rule{
		{CredentialHeaders: http.Header{"Authorization": {"Bearer tok-abcdefgh"}}},
		{CredentialHeaders: http.Header{"Authorization": {"Basic " + basic}, "Cookie": {`lang=ko; sid="quoted-session-1"`}, "X-Api-Key": {"key-12345678"}}},
	}
	got := partSet(RuleCredentialParts(rules))
	want := map[CredentialPartKind][]string{
		CredentialHeaderValue:   {"Basic " + basic, "Bearer tok-abcdefgh", "key-12345678", `lang=ko; sid="quoted-session-1"`},
		CredentialAuthToken:     {basic, "tok-abcdefgh"},
		CredentialBasicPair:     {"admin:s3cr3t-pass"},
		CredentialBasicUser:     {"admin"},
		CredentialBasicPassword: {"s3cr3t-pass"},
		CredentialCookieValue:   {`"quoted-session-1"`, "ko", "ko", "quoted-session-1"},
	}
	gotJSON, _ := json.Marshal(got)
	wantJSON, _ := json.Marshal(want)
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("자리별 값이 다름")
	}
	// E② 실행의 보호 값(응답 보류 · 가림)은 자리와 상관없이 같은 값 집합이다.
	compiled := []compiledRule{{Rule: rules[0]}, {Rule: rules[1]}}
	secrets := map[string]bool{}
	for _, v := range credentialValues(compiled) {
		secrets[string(v)] = true
	}
	union := map[string]bool{}
	for _, vs := range want {
		for _, v := range vs {
			union[v] = true
		}
	}
	if len(secrets) != len(union) {
		t.Fatalf("E② 보호 값 %d개, 자리 값 %d개", len(secrets), len(union))
	}
	for v := range union {
		if !secrets[v] {
			t.Fatal("자리 값이 E② 보호 값에 없음")
		}
	}
}
