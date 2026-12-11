package agent

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/Autumn-27/artex/db"
)

// 같은 의도 막기(E④의 첫 단계). 12/11 gpt-oss 회차: Planner가 라운드마다 같은 의도 묶음을 다시 넣어 의도 28개 중 고유한 것이
// 11개뿐이었고, 앞의 같은 의도는 모두 아직 open·running이었다. 요약(대소문자·일반 문장부호·공백을 접되 경로 구분자는 유지)과 자산 id 집합이 같은
// 의도가 아직 진행 중이면 새로 만들지 않는다. 끝난 의도(done 등)와 같은 요약은 다시 시험일 수 있어 막지 않는다.

// intentDedupScan은 같은 의도를 찾을 때 읽는 최근 진행 중 의도 수 상한이다.
const intentDedupScan = 500

// intentSummaryKey는 비교용 요약이다. 글자·숫자는 소문자로 남기고 공백·일반 문장부호는 접는다.
// 경로 구분자(/·-·_)는 서로 다른 URL 경로를 같은 의도로 막지 않도록 남긴다.
func intentSummaryKey(summary string) string {
	words := strings.FieldsFunc(strings.ToLower(summary), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && r != '/' && r != '-' && r != '_'
	})
	return strings.Join(words, " ")
}

func intentAssetKey(ids []int64) string {
	ids = slices.Clone(ids)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	return fmt.Sprint(ids)
}

// activeDuplicateIntent는 이 작업에서 요약·자산이 같은 진행 중 의도를 찾는다. 읽지 못하면 막지 않는다(중복 막기는 낭비를 줄이는
// 것이라, 확인 실패로 새 의도를 잃지 않는다).
func (t *ToolSet) activeDuplicateIntent(summary string, assets []int64) (*db.Node, bool) {
	key, assetKey := intentSummaryKey(summary), intentAssetKey(assets)
	if t.ts == nil {
		return nil, false
	}
	nodes, err := t.ts.ListActiveIntents(intentDedupScan)
	if err != nil {
		return nil, false
	}
	for _, n := range nodes {
		if n == nil {
			continue
		}
		var p struct {
			Summary  string  `json:"summary"`
			AssetIDs []int64 `json:"asset_ids"`
		}
		if json.Unmarshal(n.Payload, &p) != nil {
			continue
		}
		if intentSummaryKey(p.Summary) == key && intentAssetKey(p.AssetIDs) == assetKey {
			return n, true
		}
	}
	return nil, false
}
