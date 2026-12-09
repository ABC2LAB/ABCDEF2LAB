package agent

import (
	"log"
	"slices"
	"strings"
)

// overviewUnavailableNote는 빠진 칸을 0건·빈 목록으로 읽지 말라는 설명이다. 모델이 읽는 글이라 영어다.
const overviewUnavailableNote = "Reading these fields failed this round, so they are omitted. Their absence does not mean none or zero; do not conclude anything from it."

// workerOutputUnavailablePrefix는 Worker 결과 상세를 읽지 못해 요약을 대신 보낼 때 앞에 붙인다.
// 원래 상세가 비어 있던 경우와 구분하려는 표시라 조회 실패일 때만 붙인다. 모델이 읽는 글이라 영어다.
const workerOutputUnavailablePrefix = "(Reading the full output failed; showing its summary instead.) "

// overviewGaps는 상황 요약(graph_overview)에서 이번에 읽지 못한 칸을 모은다.
// 조회 오류를 버리면 빈 목록·0이 그대로 모델 입력에 실려, 정말 아무것도 없던 회차와
// 조회에 실패한 회차가 같은 "없음"으로 읽힌다. 읽지 못한 칸은 키를 빼고 이름만 남긴다.
type overviewGaps struct {
	scope  string // 서버 로그 구분(현재 회차·연결 회차)
	expID  int64
	fields []string
}

// miss는 조회 실패를 서버 로그에 남기고, 그 때문에 빠지는 칸 이름을 모은다.
// fields가 없으면 모델 입력은 그대로 두고 로그만 남긴다(빠지는 칸 없이 덜 접히기만 하는 경우).
func (g *overviewGaps) miss(item string, err error, fields ...string) {
	log.Printf("[graph-overview] %s exp=%d %s 조회 실패, 빠지는 칸=%v: %v", g.scope, g.expID, item, fields, err)
	for _, field := range fields {
		if !slices.Contains(g.fields, field) {
			g.fields = append(g.fields, field)
		}
	}
}

// attach는 빠진 칸이 있을 때만 unavailable을 단다. 모두 읽었으면 출력은 예전과 같다.
func (g *overviewGaps) attach(out map[string]any) {
	if len(g.fields) == 0 {
		return
	}
	out["unavailable"] = map[string]any{"fields": g.fields, "note": overviewUnavailableNote}
}

// dropCoverageGaps는 Worker 보기에서 coverage·method_gaps를 지운 뒤 unavailable에 남은 그 칸 이름을 뺀다. Worker에게
// 보이지 않는 칸이 빠졌다는 안내를 주지 않으려는 것이다(#1185 민준 리뷰). 남는 이름이 없으면 unavailable도 뺀다.
// 이름 목록은 새로 만들어 Planner 쪽 값과 나눠 쓰지 않는다.
func dropCoverageGaps(data map[string]any) {
	u, ok := data["unavailable"].(map[string]any)
	if !ok {
		return
	}
	fields, _ := u["fields"].([]string)
	kept := make([]string, 0, len(fields))
	for _, field := range fields {
		if field != "coverage" && !strings.HasPrefix(field, "coverage.") && field != "method_gaps" && !strings.HasPrefix(field, "method_gaps.") {
			kept = append(kept, field)
		}
	}
	if len(kept) == 0 {
		delete(data, "unavailable")
		return
	}
	data["unavailable"] = map[string]any{"fields": kept, "note": u["note"]}
}

// workerOutputText는 Worker 결과로 모델에 줄 글을 고른다. 상세가 원래 비어 있으면 요약을 그대로 쓰고,
// 상세 조회가 실패했으면 표시를 붙인 요약을 쓴다. 두 경우가 같은 글이 되지 않게 하려는 것이다.
func workerOutputText(detail string, detailErr error, summary string) string {
	if detailErr != nil {
		return workerOutputUnavailablePrefix + summary
	}
	if detail == "" {
		return summary
	}
	return detail
}
