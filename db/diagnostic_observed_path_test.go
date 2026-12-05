package db

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/remediation"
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

// E②의 표시 전용 요청 대상 원문(RequestTarget)을 먼저 쓴다: 질의 포함, RequestPath 상한(1024)을 넘는 경로, 보내지 않은 시도
// (뒤에 "(보내지 않음)"). 모양이 어긋나거나 RequestPath와 맞지 않으면 쓰지 않고, 원문이 없으면 옛 RequestPath 규칙 그대로다.
func TestDiagnosticObservedTarget(t *testing.T) {
	digest := func(p string) string { s := sha256.Sum256([]byte(p)); return hex.EncodeToString(s[:]) }
	long := "/api/files/" + strings.Repeat("a", 1500)
	for name, tc := range map[string]struct {
		o    e2proxy.HTTPObservation
		want string
	}{
		"질의 포함":       {e2proxy.HTTPObservation{ForwardAttempted: true, RequestTarget: "/api/search?q=a+b&page=2"}, "/api/search?q=a+b&page=2"},
		"질의·비교 키 함께":  {e2proxy.HTTPObservation{ForwardAttempted: true, RequestTarget: "/api/users/42?x=1", RequestPath: "/api/users/42", RequestPathDigest: digest("/api/users/42")}, "/api/users/42?x=1"},
		"1024 넘는 경로":  {e2proxy.HTTPObservation{ForwardAttempted: true, RequestTarget: long}, long},
		"보내지 않음":      {e2proxy.HTTPObservation{RequestTarget: "/admin/users?id=1"}, "/admin/users?id=1 (보내지 않음)"},
		"승인 밖 보내지 않음": {e2proxy.HTTPObservation{RequestTarget: "http://other.test:8080/x"}, "http://other.test:8080/x (보내지 않음)"},
		"옛 기록":        {e2proxy.HTTPObservation{ForwardAttempted: true, RequestPath: "/api/users/42", RequestPathDigest: digest("/api/users/42")}, "/api/users/42"},
	} {
		if got, ok := diagnosticObservedPath(tc.o); !ok || got != tc.want {
			t.Errorf("%s: %q %v, want %q", name, got, ok, tc.want)
		}
	}
	for name, o := range map[string]e2proxy.HTTPObservation{
		"보낸 절대 형식":     {ForwardAttempted: true, RequestTarget: "http://other.test/x"},
		"비교 키와 다름":     {ForwardAttempted: true, RequestTarget: "/api/users/43", RequestPath: "/api/users/42", RequestPathDigest: digest("/api/users/42")},
		"비교 키 앞부분만 같음": {ForwardAttempted: true, RequestTarget: "/api/users/421", RequestPath: "/api/users/42", RequestPathDigest: digest("/api/users/42")},
		"공백":           {ForwardAttempted: true, RequestTarget: "/a b"},
		"조각":           {ForwardAttempted: true, RequestTarget: "/a#b"},
		"상한 넘음":        {ForwardAttempted: true, RequestTarget: "/" + strings.Repeat("a", e2proxy.MaxRequestTargetBytes)},
	} {
		if got, ok := diagnosticObservedPath(o); ok || got != "" {
			t.Errorf("%s: 받으면 안 되는 원문을 받음 %q", name, got)
		}
	}
}

// 후보 근거의 관찰마다 표시 원문(경로·같은 요약을 원문으로 쓴 글)을 만든다. 바꿀 글(Replaces)은 저장 맥락에 들어간 요약과 같다.
func TestDiagnosticObservedContextDisplay(t *testing.T) {
	at := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	obs := []e2proxy.HTTPObservation{
		{Sequence: 1, AttemptRef: "a1", Method: "GET", Endpoint: "/api/{resource}", RequestTarget: "/api/search?q=a", ForwardAttempted: true, Decision: "allowed", ObservedAt: at},
		{Sequence: 2, AttemptRef: "a2", Method: "GET", Endpoint: "", RequestTarget: "/admin?id=1", Decision: "denied", ObservedAt: at},
		{Sequence: 3, AttemptRef: "a3", Method: "GET", Endpoint: "/api/{resource}", ForwardAttempted: true, Decision: "allowed", ObservedAt: at},
	}
	raw, err := json.Marshal(map[string]any{"trusted": map[string]any{"call": e2proxy.CallResult{CallRef: "c1", Observations: obs}}})
	if err != nil {
		t.Fatal(err)
	}
	var in remediation.Input
	if err := diagnosticObservedContext(&in, DiagnosticCandidate{CallRef: "c1", RunRef: "run-1", Evidence: string(raw)}); err != nil {
		t.Fatal(err)
	}
	if len(in.Context.Observations) != 3 || len(in.ObservedPaths) != 2 {
		t.Fatalf("관찰 %d, 표시 원문 %d", len(in.Context.Observations), len(in.ObservedPaths))
	}
	for i, want := range []string{"/api/search?q=a", "/admin?id=1 (보내지 않음)"} {
		row := in.Context.Observations[i]
		d := in.ObservedPaths[row.EvidenceRef]
		if d.Path != want || d.Replaces != row.Observation || d.Observation != obs[i].SummaryWithPath(want) || strings.Contains(d.Observation, "{") {
			t.Fatalf("%d: %+v / %q", i, d, row.Observation)
		}
	}
	if _, ok := in.ObservedPaths[in.Context.Observations[2].EvidenceRef]; ok {
		t.Fatal("원문 없는 관찰에 표시 원문을 만듦")
	}
	// 프롬프트용 원문은 라벨 없이 보낸 여부를 따로 둔다.
	if len(in.ObservedTargets) != 2 || in.ObservedTargets[0] != (remediation.ObservedTarget{EvidenceRef: in.Context.Observations[0].EvidenceRef, Method: "GET", Target: "/api/search?q=a", Sent: true}) ||
		in.ObservedTargets[1] != (remediation.ObservedTarget{EvidenceRef: in.Context.Observations[1].EvidenceRef, Method: "GET", Target: "/admin?id=1", Sent: false}) {
		t.Fatalf("프롬프트용 원문: %+v", in.ObservedTargets)
	}
	shown := in.Context.WithObservedPaths(in.ObservedPaths)
	if shown.Observations[0].Observation != obs[0].SummaryWithPath("/api/search?q=a") || shown.Observations[2].Observation != obs[2].Summary() {
		t.Fatalf("표시 사본: %+v", shown.Observations)
	}
}
