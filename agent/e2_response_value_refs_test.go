package agent

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
)

// 응답 값의 다른 계정 판(작업 73 D1): 프롬프트가 관찰 칸 이름 그대로 설명하고, 모델에게 가는 결과에도 그 칸이 남는다.
func TestE2HTTPPromptExplainsResponseValueAccountRefs(t *testing.T) {
	field, ok := reflect.TypeOf(e2proxy.HTTPObservation{}).FieldByName("ResponseValueAccountRefs")
	if !ok {
		t.Fatal("observation field missing")
	}
	name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
	if !strings.Contains(e2HTTPSystemPrompt, "- "+name+" (in a trusted call observation, when present)") ||
		!strings.Contains(e2HTTPSystemPrompt, "not proof") {
		t.Fatalf("system prompt does not explain %s", name)
	}
	var result e2runner.Result
	result.Trusted.Call.Observations = []e2proxy.HTTPObservation{{AttemptRef: "a1", ResponseValueAccountRefs: []string{"ref-a"}}}
	encoded := encodeE2HTTPResult(result, false).Flatten()
	if text := encoded; !strings.Contains(text, `"`+name+`":["ref-a"]`) {
		t.Fatalf("model result drops %s: %s", name, text)
	}
}
