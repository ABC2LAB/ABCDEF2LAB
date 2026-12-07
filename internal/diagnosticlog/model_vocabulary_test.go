package diagnosticlog

import "testing"

// 진단 기록의 모델 칸은 보낼 수 있는 모델(Qwen4·DeepSeek V4.1 Flash·3.6)과 2026-11-14 전 기록의 모델(3.5)만 받는다.
func TestModelVocabularyKeepsRecordedModel(t *testing.T) {
	for model, ok := range map[string]bool{"qwen/qwen4-35b-a3b": true, "deepseek/deepseek-v4.1-flash-1017": true, "qwen/qwen3.6-35b-a3b": true, "qwen/qwen3.5-35b-a3b": true,
		"qwen/qwen3.7-35b-a3b": false, "deepseek/deepseek-v4.1-flash": false} {
		if allowed(models, model, true) != ok {
			t.Fatalf("%q: allowed=%v", model, !ok)
		}
	}
}
