package agent

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/e2proxy"
)

// 진단 Worker 지침의 결과 읽기 단락이 알리는 관찰 칸 이름이 E② 관찰의 실제 JSON 칸과 같아야 한다(d-confirm-boost D1). 칸 이름이
// 바뀌면 모델이 엉뚱한 칸을 찾으므로 여기서 먼저 깨진다.
func TestE2HTTPDiagnosticPromptExplainsAccountRefFields(t *testing.T) {
	tags := map[string]bool{}
	typ := reflect.TypeOf(e2proxy.HTTPObservation{})
	for i := 0; i < typ.NumField(); i++ {
		name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		tags[name] = true
	}
	for _, field := range []string{"request_account_ref", "url_value_account_refs", "response_value_account_refs"} {
		if !tags[field] {
			t.Fatalf("observation has no JSON field %q", field)
		}
		if !strings.Contains(e2HTTPDiagnosticPrompt, field) {
			t.Fatalf("diagnostic prompt does not explain %q", field)
		}
	}
	if !strings.Contains(e2HTTPDiagnosticPrompt, "a lead, not proof") || !strings.Contains(e2HTTPDiagnosticPrompt, "submit a candidate with that call_ref") {
		t.Fatal("account ref guidance lost its lead-not-proof rule")
	}
}
