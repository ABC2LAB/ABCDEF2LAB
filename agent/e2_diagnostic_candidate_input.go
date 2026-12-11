package agent

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// 후보 제출 입력 형식 오류를 모델이 고칠 수 있게 알린다(작업 84 1바퀴, 2026-12-12).
// 예전에는 `diagnostic_candidate_input_invalid` 코드만 돌려줘서, Qwen4가 필수 칸(call_ref·name·summary·vulnclass)을
// 빠뜨리거나 모르는 칸을 붙인 제출을 같은 모양으로 되풀이하다 후보를 버렸다(세 대상 제출 157회 중 35회 거절, 저장 못 한
// 후보 묶음 6개). 빠진 칸·모르는 칸 이름만 알리고 값은 되풀이하지 않는다.

// candidateRequiredFields는 후보 도구 스키마의 필수 칸이다(스키마 required와 같은 순서).
var candidateRequiredFields = []string{"call_ref", "vulnclass", "name", "summary"}

// candidateCallRefFromAttemptNote는 call_ref를 지목한 시도로 채워 저장했을 때 붙이는 안내다.
const candidateCallRefFromAttemptNote = " call_ref was missing, so it was taken from the call of this intent that holds claimed_attempt_ref; include call_ref next time."

// candidateInputWithCallRef는 call_ref가 없거나 빈 제출에서, claimed_attempt_ref가 이 의도의 근거 호출 하나에만 있으면 그
// 호출의 call_ref를 채운 입력을 돌려준다. 시도 참조는 호스트가 기록한 관찰에서만 찾으므로(규칙 4) 모델이 없는 호출을 가리킬
// 수 없다. 못 찾거나 여러 호출에 있으면 입력을 그대로 둔다(아래 형식 검사가 빠진 칸으로 알린다).
func candidateInputWithCallRef(input json.RawMessage, observations map[string]e2DiagnosticObservation) (json.RawMessage, bool) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(input, &fields) != nil || fields == nil {
		return input, false
	}
	if raw, ok := fields["call_ref"]; ok && !candidateBlankString(raw) {
		return input, false
	}
	var attempt string
	if json.Unmarshal(fields["claimed_attempt_ref"], &attempt) != nil {
		return input, false
	}
	attempt = strings.TrimSpace(attempt)
	if attempt == "" {
		return input, false
	}
	callRef := ""
	for ref, observed := range observations {
		if !candidateCallHasAttempt(observed, attempt) {
			continue
		}
		if callRef != "" {
			return input, false
		}
		callRef = ref
	}
	if callRef == "" {
		return input, false
	}
	encoded, err := json.Marshal(callRef)
	if err != nil {
		return input, false
	}
	fields["call_ref"] = encoded
	filled, err := json.Marshal(fields)
	if err != nil {
		return input, false
	}
	return filled, true
}

// candidateCallHasAttempt는 근거 호출의 신뢰 관찰에 그 시도 참조가 있는지 본다.
func candidateCallHasAttempt(observed e2DiagnosticObservation, attempt string) bool {
	var envelope struct {
		Trusted struct {
			Call struct {
				Observations []struct {
					AttemptRef string `json:"attempt_ref"`
				} `json:"observations"`
			} `json:"call"`
		} `json:"trusted"`
	}
	if json.Unmarshal([]byte(observed.Evidence), &envelope) != nil {
		return false
	}
	for _, o := range envelope.Trusted.Call.Observations {
		if o.AttemptRef == attempt {
			return true
		}
	}
	return false
}

// candidateInputProblem은 형식 검사에 걸린 제출의 거절 글이다. 빠진 필수 칸과 모르는 칸을 이름으로 알리고, 그 밖의 형식
// 오류는 검사기 문장(칸 경로와 기대 형식, 값 없음)을 붙인다.
func candidateInputProblem(input json.RawMessage, properties map[string]any, cause error) string {
	var fields map[string]json.RawMessage
	if json.Unmarshal(input, &fields) != nil || fields == nil {
		return "diagnostic_candidate_input_invalid: the input must be one JSON object with the candidate fields. Nothing was recorded; submit the candidate again as a single JSON object."
	}
	var missing, unknown []string
	for _, key := range candidateRequiredFields {
		if raw, ok := fields[key]; !ok || candidateBlankString(raw) {
			missing = append(missing, key)
		}
	}
	for key := range fields {
		if _, ok := properties[key]; !ok {
			unknown = append(unknown, key)
		}
	}
	sort.Strings(unknown)
	var parts []string
	if len(missing) > 0 {
		label := "missing required field "
		if len(missing) > 1 {
			label = "missing required fields "
		}
		parts = append(parts, label+strings.Join(missing, ", "))
	}
	if len(unknown) > 0 {
		allowed := make([]string, 0, len(properties))
		for key := range properties {
			allowed = append(allowed, key)
		}
		sort.Strings(allowed)
		parts = append(parts, fmt.Sprintf("unknown field %s (allowed fields: %s; put extra explanation in summary)", candidateQuotedNames(unknown), strings.Join(allowed, ", ")))
	}
	if len(parts) == 0 && cause != nil {
		parts = append(parts, cause.Error())
	}
	if len(parts) == 0 {
		parts = append(parts, "the input does not match the tool schema")
	}
	msg := "diagnostic_candidate_input_invalid: " + strings.Join(parts, "; ") + "."
	for _, key := range missing {
		if key == "call_ref" {
			msg += " call_ref is the call_ref of the Bash call of this intent whose trusted result shows the evidence; claimed_attempt_ref alone fills it only when that attempt_ref appears in exactly one call of this intent."
			break
		}
	}
	return msg + " Nothing was recorded; fix only these fields and submit the same candidate again."
}

// candidateRequiredBlank는 필수 칸 가운데 공백뿐인 문자열이나 null이 있는지 본다. 스키마 검사는 칸이 있는지만 봐서, 빈
// call_ref는 관찰 없음으로, 빈 제목·요약은 저장 검사 실패로 이유 없이 거절됐다.
func candidateRequiredBlank(input json.RawMessage) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(input, &fields) != nil {
		return false
	}
	for _, key := range candidateRequiredFields {
		if raw, ok := fields[key]; ok && candidateBlankString(raw) {
			return true
		}
	}
	return false
}

// candidateBlankString은 칸 값이 null이거나 공백뿐인 문자열인지 본다(필수 칸이 실제로 비었는지).
func candidateBlankString(raw json.RawMessage) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return true
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return false
	}
	return strings.TrimSpace(s) == ""
}

// candidateQuotedNames는 칸 이름을 따옴표로 묶어 잇는다. 모델이 지어낸 칸 이름이라 길이를 자른다.
func candidateQuotedNames(names []string) string {
	const nameLimit, listLimit = 64, 8
	out := make([]string, 0, min(len(names), listLimit))
	for i, name := range names {
		if i == listLimit {
			out = append(out, fmt.Sprintf("and %d more", len(names)-i))
			break
		}
		if len(name) > nameLimit {
			name = name[:nameLimit]
		}
		out = append(out, fmt.Sprintf("%q", name))
	}
	return strings.Join(out, ", ")
}
