package main

import "encoding/json"

// 선택 후보 시나리오 진단 Worker의 시험 범위 기록(#1240 뒤).
//
// 제품 진단 회차의 두 시험 범위 고정 목표는 record_coverage 기록이 작업 범위의 endpoint 자산을 모두 덮어야 prove_goal을
// 받는다. 자산이 하나도 없는데 이 회차 E② 진단 요청이 있으면 거절된다(계약 docs/contracts/diagnostic-coverage-record.md §4).
// 이 fixture는 자산을 만들지 않으므로 기록이 없으면 그 목표가 거절되고, 목표마다 한 번만 증명하는 fixture Planner는 다시
// 깨지 않아 회차가 시간 상한까지 running에 머문다(2026-12-09 dev ed5fab3d 합성 모델이 같은 기전으로 실패, #1253).
// 그래서 Worker가 마지막 단계 뒤에 읽은 승인 끝점을 insert_assets로 넣고, 그 자산을 record_coverage에 적는다.
// fixture는 목록의 유형을 하나도 시험하지 않으므로 모든 유형을 해당 없음으로 적는다. 시도함이 없어 E② 요청 대조는 걸리지
// 않고, 기록이 실제로 한 일보다 넓게 말하지 않는다.

// fixtureCoverageReason은 해당 없음 이유다. 제품 상한(300바이트) 안이다.
const fixtureCoverageReason = "Owned synthetic fixture: it only reads the approved endpoint and checks the response; it does not test any listed kind."

// 시험 범위 기록 두 단계(fixtureCoverageStep의 step).
const (
	fixtureCoverageInsert = iota
	fixtureCoverageRecord
)

// fixtureCoverageKinds는 record_coverage 도구 스키마의 유형 목록(entries.items.tried.items.enum)이다. 목록을 이 코드에 두지
// 않아 제품 유형 목록이 바뀌어도 따라간다. 읽지 못하면 nil이다.
func fixtureCoverageKinds(parameters json.RawMessage) []string {
	var schema struct {
		Properties struct {
			Entries struct {
				Items struct {
					Properties struct {
						Tried struct {
							Items struct {
								Enum []string `json:"enum"`
							} `json:"items"`
						} `json:"tried"`
					} `json:"properties"`
				} `json:"items"`
			} `json:"entries"`
		} `json:"properties"`
	}
	if json.Unmarshal(parameters, &schema) != nil {
		return nil
	}
	return schema.Properties.Entries.Items.Properties.Tried.Items.Enum
}

// fixtureCoverageStep은 시험 범위 기록의 step번째 도구 호출을 낸다(insert_assets → record_coverage). insertResult는
// insert_assets 도구 결과다. 유형을 읽지 못했거나 자산 번호를 받지 못했으면 아무것도 내지 않는다(그 회차는 목표가 열린 채
// 남아 배선 고장이 수용 실패로 드러난다).
func fixtureCoverageStep(tool func(string, string, any), step int, endpoint string, kinds []string, insertResult json.RawMessage) {
	if len(kinds) == 0 {
		return
	}
	switch step {
	case fixtureCoverageInsert:
		tool("insert_assets", "owned-coverage-asset", map[string]any{"assets": []any{map[string]any{"type": "endpoint", "url": endpoint, "method": "GET"}}})
	case fixtureCoverageRecord:
		id := fixtureInsertedAssetID(insertResult)
		if id <= 0 {
			return
		}
		tool("record_coverage", "owned-coverage", map[string]any{"entries": []any{map[string]any{
			"asset_ids": []int64{id}, "tried": []string{},
			"not_applicable": []any{map[string]any{"kinds": kinds, "reason": fixtureCoverageReason}},
		}}})
	}
}

// fixtureInsertedAssetID는 자산 하나를 넣은 insert_assets 결과({results:[{index,id}], errors})의 자산 번호다. 오류가 있거나
// 번호가 없으면 0이다.
func fixtureInsertedAssetID(raw json.RawMessage) int64 {
	var text string
	if json.Unmarshal(raw, &text) != nil {
		return 0
	}
	var out struct {
		Results []struct {
			Index int   `json:"index"`
			ID    int64 `json:"id"`
		} `json:"results"`
		Errors []json.RawMessage `json:"errors"`
	}
	if json.Unmarshal([]byte(text), &out) != nil || len(out.Errors) > 0 {
		return 0
	}
	for _, row := range out.Results {
		if row.Index == 0 && row.ID > 0 {
			return row.ID
		}
	}
	return 0
}

// fixtureLastToolResult는 대화의 마지막 도구 결과다. 없으면 nil이다.
func fixtureLastToolResult(messages []fixtureMessage) json.RawMessage {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role == "tool" {
			return messages[i].Content
		}
	}
	return nil
}
