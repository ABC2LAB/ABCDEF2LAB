package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/e2proxy"
)

// 시도 기록의 쿼리 원문(R1 쿼리 ID 결속): 경로를 실은 행에만, 모양이 맞고 보호 값이 원문·푼 모양 어디에도 없을 때만 싣는다. 못 실으면
// 경로와 같은 어휘의 사유만 남긴다. 쿼리가 없으면 두 칸 모두 비어 이전 행과 같은 바이트다.
func TestAttemptPatternLineRecordsQuery(t *testing.T) {
	const secret = "s3cr3t-token"
	protected := func(v string) bool { return strings.Contains(v, secret) }
	row := func(path, query string) E2AttemptPatternRow {
		t.Helper()
		line, ok := e2AttemptPatternLine(e2proxy.Receipt{AttemptID: strings.Repeat("a", 32), ForwardAttempted: true},
			e2proxy.AttemptObservation{EscapedPath: path, RawQuery: query}, protected)
		var out E2AttemptPatternRow
		if !ok || json.Unmarshal(line, &out) != nil {
			t.Fatalf("line: %q %v", line, ok)
		}
		return out
	}
	if r := row("/api/books", "id=book+one"); r.ObservedQuery != "id=book+one" || r.QueryWithheld != "" || r.ObservedPath != "/api/books" {
		t.Fatalf("plain query: %+v", r)
	}
	if r := row("/api/books/7", ""); r.ObservedQuery != "" || r.QueryWithheld != "" || !r.QueryAbsent {
		t.Fatalf("no query: %+v", r)
	}
	line, ok := e2AttemptPatternLine(e2proxy.Receipt{AttemptID: strings.Repeat("b", 32)},
		e2proxy.AttemptObservation{EscapedPath: "/api/books/7", QueryPresent: true}, protected)
	var forced E2AttemptPatternRow
	if !ok || json.Unmarshal(line, &forced) != nil || forced.QueryAbsent || forced.QueryWithheld != E2PathWithheldInvalid {
		t.Fatalf("empty forced query was treated as absent: %+v", forced)
	}
	for query, reason := range map[string]string{
		"id=" + secret: E2PathWithheldProtected,
		"id=" + strings.ReplaceAll(secret, "3", "%33"): E2PathWithheldProtected, // 푼 모양에 보호 값
		"id=a%zz": E2PathWithheldInvalid, // 쿼리로 풀 수 없는 인코딩
		"id=a b":  E2PathWithheldInvalid,
		"id=" + strings.Repeat("x", ObservedPathMaxBytes): E2PathWithheldTooLong,
	} {
		if r := row("/api/books", query); r.ObservedQuery != "" || r.QueryWithheld != reason {
			t.Errorf("query %.20q: %+v want %s", query, r, reason)
		}
	}
	// 경로를 싣지 못한 행에는 쿼리도 싣지 않는다.
	if r := row("/api/"+secret, "id=7"); r.ObservedPath != "" || r.ObservedQuery != "" || r.QueryWithheld != "" {
		t.Fatalf("withheld path carried a query: %+v", r)
	}
}
