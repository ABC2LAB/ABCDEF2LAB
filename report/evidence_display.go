package report

import "encoding/json"

// PublicEvidence removes exact E² attempt paths only when presenting candidate evidence.
// PrepareDiagnostic validates the unchanged Evidence against its stored digest first.
func (e DiagnosticEntry) PublicEvidence() string {
	if e.Kind != "candidate" {
		return e.Evidence
	}
	var root map[string]any
	if json.Unmarshal([]byte(e.Evidence), &root) != nil {
		return e.Evidence
	}
	changed := false
	strip := func(envelope any) {
		outer, ok := envelope.(map[string]any)
		if !ok {
			return
		}
		trusted, ok := outer["trusted"].(map[string]any)
		if !ok {
			return
		}
		call, ok := trusted["call"].(map[string]any)
		if !ok {
			return
		}
		observations, ok := call["observations"].([]any)
		if !ok {
			return
		}
		for _, value := range observations {
			observation, ok := value.(map[string]any)
			if !ok {
				continue
			}
			if _, ok := observation["request_path"]; ok {
				delete(observation, "request_path")
				changed = true
			}
			if _, ok := observation["request_path_digest"]; ok {
				delete(observation, "request_path_digest")
				changed = true
			}
		}
	}
	strip(root)
	if related, ok := root["related_calls"].([]any); ok {
		for _, value := range related {
			strip(value)
		}
	}
	if !changed {
		return e.Evidence
	}
	projection, err := json.Marshal(root)
	if err != nil {
		return "관찰 표시를 생성할 수 없습니다. 원본은 보호된 저장소에서 확인하세요."
	}
	return string(projection)
}
