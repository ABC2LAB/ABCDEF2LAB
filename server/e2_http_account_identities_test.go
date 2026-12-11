package server

import (
	"strings"
	"testing"

	"github.com/Autumn-27/artex/agent"
)

// 응답 속 다른 계정 값 신호(d-confirm-boost D1): 읽은 자격의 로그인 아이디는 관찰의 계정 판(CandidateAccountRevision)에 묶여 E②로
// 간다. 정책 계정에 없는 라벨, 판을 못 만드는 자격, 빈 아이디는 뺀다. 비밀번호는 넘기지 않는다.
func TestE2HTTPAccountIdentities(t *testing.T) {
	shaA, shaB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	accounts := []E2HTTPFileAuthAccount{
		{Label: "user_a", Credential: E2HTTPFilePin{SHA256: shaA}},
		{Label: "user_b", Credential: E2HTTPFilePin{SHA256: shaB}},
		{Label: "user_bad", Credential: E2HTTPFilePin{SHA256: "not-hex"}},
	}
	credentials := []agent.E2HTTPAccountCredential{
		{Label: "user_a", Username: "alpha@example.test", Password: "synthetic-password-a"},
		{Label: "user_b", Username: "", Password: "synthetic-password-b"},
		{Label: "user_bad", Username: "bad@example.test", Password: "synthetic-password-c"},
		{Label: "user_other", Username: "other@example.test", Password: "synthetic-password-d"},
	}
	got := e2HTTPAccountIdentities(accounts, credentials)
	if len(got) != 1 || got[0].AccountRef != CandidateAccountRevision("user_a", shaA) || got[0].AccountRef == "" || got[0].Identifier != "alpha@example.test" {
		t.Fatalf("identities = %d entries", len(got))
	}
}
