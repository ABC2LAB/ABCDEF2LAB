package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/candidateverify"
)

// 저장 관찰에 남은 비교용 경로 칸(RequestComparePath)은 후보 검증 모델 입력에 싣지 않는다(이슈 #1214). 저장 행은 그대로다.
func TestModelObservationDropsComparePath(t *testing.T) {
	var row candidateverify.StoredObservationV2
	row.Source.CallRef = "compare-call"
	row.Source.Observation.AttemptRef = "compare-attempt"
	row.Source.Observation.RequestTarget = "/orders/7?order_id=7"
	row.Source.Observation.RequestComparePath = "/orders/compare-only-marker"
	for _, withEvidence := range []bool{false, true} {
		raw, err := json.Marshal(modelObservation(row, withEvidence))
		if err != nil || strings.Contains(string(raw), "request_compare_path") || strings.Contains(string(raw), "compare-only-marker") ||
			!strings.Contains(string(raw), "compare-attempt") {
			t.Fatalf("evidence=%v: model observation %s err=%v", withEvidence, raw, err)
		}
	}
	if row.Source.Observation.RequestComparePath != "/orders/compare-only-marker" {
		t.Fatal("model observation changed the stored row")
	}
}
