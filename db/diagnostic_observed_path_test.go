package db

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/e2proxy"
)

// 실제 요청 경로 원문은 E②가 남긴 digest와 맞고 모양이 맞을 때만 표시에 쓴다.
func TestDiagnosticObservedPath(t *testing.T) {
	digest := func(p string) string { s := sha256.Sum256([]byte(p)); return hex.EncodeToString(s[:]) }
	ok := e2proxy.HTTPObservation{Endpoint: "/api/users/{resource}", RequestPath: "/api/users/42%2F7", RequestPathDigest: digest("/api/users/42%2F7")}
	if got, valid := diagnosticObservedPath(ok); !valid || got != "/api/users/42%2F7" {
		t.Fatalf("정상 원문 경로를 버림: %q %v", got, valid)
	}
	for name, o := range map[string]e2proxy.HTTPObservation{
		"원문 없음":      {Endpoint: "/api/{segment}"},
		"digest 불일치": {RequestPath: "/api/users/42", RequestPathDigest: digest("/api/users/43")},
		"digest 없음":  {RequestPath: "/api/users/42"},
		"상대 경로":      {RequestPath: "api/users", RequestPathDigest: digest("api/users")},
		"query 포함":   {RequestPath: "/a?b=1", RequestPathDigest: digest("/a?b=1")},
		"너무 김":       {RequestPath: "/" + strings.Repeat("a", diagnosticObservedPathMaxBytes), RequestPathDigest: digest("/" + strings.Repeat("a", diagnosticObservedPathMaxBytes))},
	} {
		if got, valid := diagnosticObservedPath(o); valid || got != "" {
			t.Fatalf("%s: 받으면 안 되는 경로를 받음 %q", name, got)
		}
	}
}
