//go:build linux

package main

import (
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/followup"
)

// markerPlanDigestGolden은 읽기 기반 칸이 생기기 전 코드(dev f71cf097)에서 아래 입력으로 계산한 계획 digest다.
const markerPlanDigestGolden = "94a6e8b0846590ffda494ac69e5e5779aa28801c35bb9500eba2527bd0e3ab6c"

func digestFixtureMarkerPlan() followup.Plan {
	return followup.Plan{ResourceType: "book", OwnerLabel: "acct-a", OwnerRevision: "rev-a1", CrossLabel: "acct-b", CrossRevision: "rev-b1",
		Identity: e3contract.IdentitySpec{Path: "/me", SubjectIDPath: "data.username"},
		Read:     e3contract.ReadSpec{PathTemplate: "/books/v1/{id}", DataPath: ".", StatusPath: "status", NormalValue: "ok"},
		ObjectID: "e3id-0123456789abcdef0123456789abcdef", Path: "/books/v1/e3id-0123456789abcdef0123456789abcdef", MarkerField: "secret",
		PolicyDigest: strings.Repeat("ab", 32), MaxRequests: followup.MaxRequestsPerItem}
}

func digestFixture(plan followup.Plan) string {
	return productFollowupPlanDigest(7, 3, []db.FollowupSelection{{RecordID: 5, EntryID: "product-verdict-11", OriginalDigest: strings.Repeat("cd", 32)}},
		[]followup.Plan{plan}, map[string]string{"acct-a": strings.Repeat("1", 64), "acct-b": strings.Repeat("2", 64)}, strings.Repeat("ef", 32))
}

// 표식 확정 후보의 이행점검 계획 digest는 읽기 기반 갈래가 생기기 전과 글자 그대로 같다(결정안
// docs/remediation-followup-read-based-decision.md: 표식 확정 이행점검은 지금 동작 그대로). 운영자 승인이 이 digest에 묶이므로,
// followup.Plan에 칸을 더하면서 비어 있을 때 직렬화에서 빼지 않으면 여기서 깨진다.
func TestProductFollowupPlanDigestUnchangedForMarkerPlan(t *testing.T) {
	if got := digestFixture(digestFixtureMarkerPlan()); got != markerPlanDigestGolden {
		t.Fatalf("표식 확정 계획 digest가 바뀜: %s (고치기 전 %s)", got, markerPlanDigestGolden)
	}
	// 읽기 기반 계획은 비교 칸이 달라 같은 객체여도 다른 digest다(승인이 두 갈래를 구별한다).
	read := digestFixtureMarkerPlan()
	read.MarkerField, read.ReadBased, read.OwnerOnlyFields = "", true, []string{"secret"}
	read.Read.OwnerPath = "owner"
	if got := digestFixture(read); got == "" || got == markerPlanDigestGolden {
		t.Fatalf("읽기 기반 계획 digest가 표식 계획과 구별되지 않음: %q", got)
	}
	// 읽기 기반 칸 하나만 달라도 digest가 달라진다(칸이 digest에 실제로 들어간다).
	other := read
	other.OwnerOnlyFields = []string{"secret", "phone"}
	flag := read
	flag.ReadBased = false
	if digestFixture(other) == digestFixture(read) || digestFixture(flag) == digestFixture(read) {
		t.Fatal("읽기 기반 칸이 계획 digest에 들어가지 않음")
	}
}
