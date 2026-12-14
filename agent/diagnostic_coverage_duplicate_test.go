package agent

import (
	"strings"
	"testing"
)

// 겹친 유형은 어느 칸끼리 겹쳤는지와 함께 그 항목의 것을 모두 한 번에 알린다(2026-12-15 qwen4 Juice Shop: 칸 이름 없는
// 거절을 받고 같은 항목을 여섯 번 다시 보냈다).
func TestCoverageDuplicateKindsNamePlacesAndAll(t *testing.T) {
	known := map[int64]bool{11: true}
	rest := allKindsExcept("user_enumeration", "path_traversal", "data_exposure")
	entry := coverageEntry{AssetIDs: []int64{11},
		Tried:         []string{"user_enumeration", "path_traversal"},
		NotApplicable: rest,
		Untested:      []coverageNotApplicable{{Kinds: []string{"path_traversal", "data_exposure"}, Reason: "later"}},
		Signals:       []coverageSignal{{Kinds: []string{"user_enumeration", "data_exposure"}, Note: "different error text"}}}
	got := checkCoverageEntry(entry, known)
	for _, want := range []string{
		`kind "user_enumeration" appears more than once (in tried and in signals)`,
		`kind "path_traversal" appears more than once (in tried and in untested)`,
		`kind "data_exposure" appears more than once (in untested and in signals)`,
		coverageDuplicateRule,
		coverageSignalNotTried,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
	if strings.Count(got, "appears more than once") != 3 || strings.Count(got, coverageDuplicateRule) != 1 {
		t.Fatalf("each duplicate once, rule once: %q", got)
	}

	// 같은 칸에 두 번이면 그 칸을 말하고, tried·signals 겹침이 없으면 신호 안내는 붙이지 않는다.
	twice := coverageEntry{AssetIDs: []int64{11}, Tried: []string{"injection", "injection"}, NotApplicable: allKindsExcept("injection")}
	got = checkCoverageEntry(twice, known)
	if !strings.Contains(got, `kind "injection" appears more than once (twice in tried)`) || strings.Contains(got, coverageSignalNotTried) {
		t.Fatalf("same-place duplicate: %q", got)
	}

	// 세 번 이상 나온 유형은 나온 칸을 모두 횟수와 함께 알리고, 세 번째에 signals가 와도 신호 안내를 붙인다(Codex 리뷰 12/15).
	thrice := coverageEntry{AssetIDs: []int64{11}, Tried: []string{"injection", "injection"}, NotApplicable: allKindsExcept("injection"),
		Signals: []coverageSignal{{Kinds: []string{"injection"}, Note: "error text"}, {Kinds: []string{"injection"}, Note: "reflection"}}}
	got = checkCoverageEntry(thrice, known)
	if !strings.Contains(got, `kind "injection" appears more than once (twice in tried and twice in signals)`) || !strings.Contains(got, coverageSignalNotTried) {
		t.Fatalf("repeated duplicate lost a place: %q", got)
	}
	many := coverageEntry{AssetIDs: []int64{11}, Tried: []string{"injection", "injection", "injection"}, NotApplicable: allKindsExcept()}
	if got := checkCoverageEntry(many, known); !strings.Contains(got, `(3 times in tried and in not_applicable)`) || strings.Contains(got, coverageSignalNotTried) {
		t.Fatalf("count per place: %q", got)
	}

	// 겹침이 없는 항목은 그대로 통과하고, 모르는 유형은 겹침보다 먼저 지금처럼 바로 거절한다.
	if got := checkCoverageEntry(coverageEntry{AssetIDs: []int64{11}, Tried: []string{"injection"}, NotApplicable: allKindsExcept("injection")}, known); got != "" {
		t.Fatalf("valid entry rejected: %q", got)
	}
	unknown := coverageEntry{AssetIDs: []int64{11}, Tried: []string{"injection", "injection", "xss"}, NotApplicable: allKindsExcept("injection")}
	if got := checkCoverageEntry(unknown, known); !strings.HasPrefix(got, `unknown kind "xss"`) {
		t.Fatalf("unknown kind not reported first: %q", got)
	}
}
