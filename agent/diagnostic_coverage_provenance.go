package agent

import (
	"fmt"
	"hash"
	"slices"
	"sort"
	"strings"

	"github.com/Autumn-27/artex/db"
)

// 시험 범위 tried 출처(작업 84 3바퀴, 2026-12-12). 시험 범위 목표 확인은 tried로 적힌 자산에 이 회차 진단 요청이 "누구의
// 것이든 하나" 닿았는지만 봤다. 그래서 요청을 보내지 않은 의도가 다른 의도의 사실을 모아 자산 20개×유형 전부를 tried로 정산하면
// 목표가 닫혔다(3바퀴 VAmPI: 요청 0건인 의도 76의 기록 하나로 목표 4·5 met, 요청 599건·52분 남기고 종료. NodeGoat도 1·2·3바퀴
// 모두 장부 완결로 요청 187~290건을 남기고 끝남). 그래서 tried를 그 기록을 쓴 의도가 직접 보낸 요청에 묶는다.
//   - 기록을 쓴 의도(Worker)가 이 회차에 그 자산으로 보낸 진단 요청 수가, 그 의도가 그 자산에 tried로 적은 능동 유형 수 이상이어야
//     한다(능동 유형 하나에 그 시험을 실은 요청이 적어도 하나 있다는 하한). 응답에서 읽는 유형(known_versions·session_handling·
//     security_config·data_exposure)은 요청 하나면 된다.
//   - Planner가 쓴 기록(의도 0)은 요청을 보내지 않으므로 tried가 세어지지 않는다. Planner는 not_applicable·untested만 정리한다.
//   - 모자라면 그 의도가 그 자산에 적은 tried 가운데 능동 유형을 빼고(요청이 0이면 전부), 뺀 유형은 untested로 옮긴다. 다른
//     의도가 직접 시험해 기록한 tried는 그대로 남는다(합집합).
// E② 전송 기록에 본문 digest가 없어 요청이 실제로 그 유형의 변형을 실었는지는 가르지 못한다(D11과 같은 한계). 이 출처 하한은
// "보낸 적 없는 시험"을 세지 않게 할 뿐이다. 대상 이름·경로·정답지는 쓰지 않는다.

// CoverageTriedProvenanceEnv는 tried 출처 하한 설정이다. 값 규칙은 D11 하한과 같다(off·0·false·no면 끔, 그 밖은 켬).
const CoverageTriedProvenanceEnv = "ARTEX_COVERAGE_TRIED_PROVENANCE"

// coverageProvenanceOn은 tried 출처 하한이 켜졌는지다. 확인할 때마다 읽는다.
func coverageProvenanceOn() bool {
	return coverageFloorOn(CoverageTriedProvenanceEnv)
}

// coverageResponseKinds는 그 자산의 아무 응답에서나 읽는 유형이다. 나머지 유형은 그 시험을 실은 요청이 따로 있어야 한다.
var coverageResponseKinds = map[string]bool{"known_versions": true, "session_handling": true, "security_config": true, "data_exposure": true}

// coverageProvenanceNote는 출처 하한을 켰을 때 record_coverage 설명에 붙이는 문장이다. 거절을 받기 전에 알게 한다.
const coverageProvenanceNote = " tried counts for the goals only when the intent that writes the record sent its own diagnostic requests to that endpoint asset in this run:" +
	" at least as many requests as active tried kinds; known_versions, session_handling, security_config and data_exposure (read from any response) need one request total." +
	" A signal needs one request from its recording intent to that asset, regardless of signal kinds, and does not raise the tried floor. A Planner record sends no requests, so tried or signals in it do not count; record in each Worker intent the kinds that intent tested."

// coverageProvenanceKey는 출처를 묶는 단위(기록한 의도, 자산)다.
type coverageProvenanceKey struct {
	intent int64
	asset  int64
}

// coverageProvenanceDrop은 세지 않은 tried·signal 유형의 의도·자산 묶음이다. sent는 그 의도가 그 자산으로 보낸 요청 수다.
type coverageProvenanceDrop struct {
	asset  db.EndpointAsset
	intent int64
	sent   int
	kinds  []string
}

type coverageDroppedKinds struct {
	tried   map[string]bool
	signals map[string]bool
}

// coverageProvenanceUntestedReason은 세지 않은 tried·signal을 옮길 때 붙이는 이유다(프로그램이 씀).
const coverageProvenanceUntestedReason = "recorded without enough of the recording intent's own requests to this endpoint"

// coverageWithProvenance는 기록마다 tried를 그 기록을 쓴 의도의 요청에 맞춰 거른 기록과, 세지 않은 tried 목록을 돌려준다.
// endpoints 밖 자산(제외 경로·승인 밖 메서드·endpoint 아닌 자산)은 손대지 않는다. 옛 기록(의도 칸 없음)은 Planner 기록처럼
// 의도 0으로 본다. sent는 이 회차 E② 전송 요청 전체다.
func coverageWithProvenance(records []coverageRecord, endpoints []db.EndpointAsset, sent []E2HTTPSentRequest) ([]coverageRecord, []coverageProvenanceDrop) {
	byID := make(map[int64]db.EndpointAsset, len(endpoints))
	for _, ep := range endpoints {
		byID[ep.ID] = ep
	}
	// 의도·자산마다 tried로 적은 유형(여러 기록의 합)을 모은다. 같은 의도가 기록을 나눠 써도 같은 요청을 두 번 세지 않게 한다.
	claimed := map[coverageProvenanceKey]map[string]bool{}
	signaled := map[coverageProvenanceKey]map[string]bool{}
	keySet := map[coverageProvenanceKey]bool{}
	for _, r := range records {
		for _, e := range r.Entries {
			if !coverageEntryShapeOK(e) || len(e.Tried)+len(e.Signals) == 0 {
				continue
			}
			for _, id := range e.AssetIDs {
				if _, ok := byID[id]; !ok {
					continue
				}
				k := coverageProvenanceKey{r.IntentID, id}
				keySet[k] = true
				if claimed[k] == nil {
					claimed[k] = map[string]bool{}
				}
				for _, kind := range e.Tried {
					claimed[k][kind] = true
				}
				for _, signal := range e.Signals {
					if !signalTargetsAsset(signal, id) {
						continue
					}
					if signaled[k] == nil {
						signaled[k] = map[string]bool{}
					}
					for _, kind := range signal.Kinds {
						signaled[k][kind] = true
					}
				}
			}
		}
	}
	if len(keySet) == 0 {
		return records, nil
	}
	// 세지 않을 유형을 의도·자산마다 정한다.
	dropped := map[coverageProvenanceKey]coverageDroppedKinds{}
	var drops []coverageProvenanceDrop
	keys := make([]coverageProvenanceKey, 0, len(keySet))
	for k := range keySet {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].asset != keys[j].asset {
			return keys[i].asset < keys[j].asset
		}
		return keys[i].intent < keys[j].intent
	})
	for _, k := range keys {
		ep := byID[k.asset]
		n := intentRequestsTo(ep, k.intent, sent)
		var active []string
		for _, kind := range coverageKinds {
			if claimed[k][kind] && !coverageResponseKinds[kind] {
				active = append(active, kind)
			}
		}
		var lost coverageDroppedKinds
		switch {
		case n == 0:
			lost = coverageDroppedKinds{tried: claimed[k], signals: signaled[k]}
		case n < len(active):
			lost.tried = map[string]bool{}
			for _, kind := range active {
				lost.tried[kind] = true
			}
		}
		var drop []string
		for _, kind := range coverageKinds {
			if lost.tried[kind] || lost.signals[kind] {
				drop = append(drop, kind)
			}
		}
		if len(drop) == 0 {
			continue
		}
		dropped[k] = lost
		drops = append(drops, coverageProvenanceDrop{asset: ep, intent: k.intent, sent: n, kinds: drop})
	}
	if len(drops) == 0 {
		return records, nil
	}
	out := make([]coverageRecord, 0, len(records))
	for _, r := range records {
		nr := coverageRecord{Version: r.Version, IntentID: r.IntentID, ResolvedAssets: r.ResolvedAssets}
		for _, e := range r.Entries {
			if !coverageEntryShapeOK(e) || len(e.Tried)+len(e.Signals) == 0 {
				nr.Entries = append(nr.Entries, e)
				continue
			}
			// 세지 않을 유형이 있는 자산만 떼어 따로 항목을 만든다. 나머지 자산은 원래 항목 그대로다.
			var keep []int64
			for _, id := range e.AssetIDs {
				lost := dropped[coverageProvenanceKey{r.IntentID, id}]
				if len(lost.tried)+len(lost.signals) == 0 {
					keep = append(keep, id)
					continue
				}
				nr.Entries = append(nr.Entries, withoutTried(e, id, lost))
			}
			if len(keep) > 0 {
				kept := e
				kept.AssetIDs = keep
				nr.Entries = append(nr.Entries, kept)
			}
		}
		out = append(out, nr)
	}
	return out, drops
}

// withoutTried는 항목 e에서 자산 id 하나만 떼어, 출처가 없는 유형을 untested로 옮긴 항목이다.
func withoutTried(e coverageEntry, id int64, lost coverageDroppedKinds) coverageEntry {
	out := coverageEntry{AssetIDs: []int64{id}, NotApplicable: e.NotApplicable, Untested: slices.Clone(e.Untested)}
	if e.SignalSent != nil {
		out.SignalSent = map[int64]int{id: e.SignalSent[id]}
	}
	if by := e.SignalSentBy[id]; by != nil {
		out.SignalSentBy = map[int64]map[int64]int{id: by}
	}
	if e.TriedSent != nil {
		out.TriedSent = map[int64]int{id: e.TriedSent[id]}
	}
	var moved []string
	for _, kind := range e.Tried {
		if lost.tried[kind] {
			moved = append(moved, kind)
			continue
		}
		out.Tried = append(out.Tried, kind)
	}
	for _, signal := range e.Signals {
		if !signalTargetsAsset(signal, id) {
			continue
		}
		kept := coverageSignal{Note: signal.Note, AssetIDs: []int64{id}, Program: signal.Program}
		for _, kind := range signal.Kinds {
			if lost.signals[kind] {
				moved = append(moved, kind)
			} else {
				kept.Kinds = append(kept.Kinds, kind)
			}
		}
		if len(kept.Kinds) > 0 {
			out.Signals = append(out.Signals, kept)
		}
	}
	if len(moved) > 0 {
		out.Untested = append(out.Untested, coverageNotApplicable{Kinds: moved, Reason: coverageProvenanceUntestedReason})
	}
	return out
}

// intentRequestsTo는 의도 intent가 이 회차에 자산 ep로 보낸 진단 요청 수다. 의도 0(Planner·옛 기록)은 늘 0이다. 형식 거절만
// 받은 자산은 목표 확인이 따로 거절하므로(reachRejected) 여기서는 보낸 요청을 모두 센다.
func intentRequestsTo(ep db.EndpointAsset, intent int64, sent []E2HTTPSentRequest) int {
	if intent <= 0 {
		return 0
	}
	path, ok := endpointMatchPath(ep)
	if !ok {
		return 0
	}
	n := 0
	for _, s := range sent {
		if s.IntentID == intent && endpointSentMatches(ep, path, s) {
			n++
		}
	}
	return n
}

// sentByIntentTo는 신호를 적는 순간 그 자산으로 보낸 의도별 요청 수다. 0건 의도는 저장하지 않는다.
func sentByIntentTo(ep db.EndpointAsset, sent []E2HTTPSentRequest) map[int64]int {
	counts := map[int64]int{}
	path, ok := endpointMatchPath(ep)
	if !ok {
		return counts
	}
	for _, request := range sent {
		if request.IntentID > 0 && endpointSentMatches(ep, path, request) {
			counts[request.IntentID]++
		}
	}
	return counts
}

// writeProvenanceSignature는 같은 거절 셈에 세지 않은 유형 목록을 넣는다(전체).
func writeProvenanceSignature(sig hash.Hash, drops []coverageProvenanceDrop) {
	sig.Write([]byte("|provenance="))
	for _, d := range drops {
		fmt.Fprintf(sig, "%d:%d:%d:%s;", d.asset.ID, d.intent, d.sent, strings.Join(d.kinds, ","))
	}
}

// writeProvenanceRefusal은 세지 않은 tried를 거절 글에 알린다. 그 자산들은 빠진 유형 목록에도 나온다.
func writeProvenanceRefusal(b *strings.Builder, drops []coverageProvenanceDrop) {
	if len(drops) == 0 {
		return
	}
	fmt.Fprintf(b, "%d intent-and-asset coverage groups do not count, because the recording intent did not send enough of its own diagnostic requests to that endpoint asset in this run "+
		"(at least as many requests as active tried kinds; response-read tried kinds need one request; signals need one request and do not raise the tried floor; a Planner record sends none):", len(drops))
	for i, d := range drops {
		if i == coverageRefusalListed {
			fmt.Fprintf(b, " and %d more", len(drops)-i)
			break
		}
		who := fmt.Sprintf("intent %d", d.intent)
		if d.intent <= 0 {
			who = "a Planner record"
		}
		fmt.Fprintf(b, " asset %d %s (by %s, %d of its own requests; not counted: %s);", d.asset.ID, endpointLabel(d.asset), who, d.sent, strings.Join(d.kinds, ", "))
	}
	b.WriteString(" Send enough requests from each recording intent, or have the testing Worker intent record its own kinds; otherwise record those kinds as untested. ")
}

// coverageProvenanceWriteNote는 저장 후 누적 기록에서 이 의도의 tried가 세어지지 않을 자산을 알린다.
// 기록은 그대로 저장한다(거절하면 재제출 호출만 늘어난다).
func coverageProvenanceWriteNote(intentID int64, drops []coverageProvenanceDrop) string {
	var own []coverageProvenanceDrop
	for _, d := range drops {
		if d.intent == intentID {
			own = append(own, d)
		}
	}
	if len(own) == 0 {
		return ""
	}
	ids := make([]string, 0, len(own))
	for i, d := range own {
		if i == coverageRefusalListed {
			ids = append(ids, fmt.Sprintf("and %d more", len(own)-i))
			break
		}
		ids = append(ids, fmt.Sprintf("%d (%s)", d.asset.ID, strings.Join(d.kinds, ", ")))
	}
	if intentID <= 0 {
		return "; tried or signals in this Planner record do not count for the coverage goals (the Planner sends no requests): assets " + strings.Join(ids, "; ") +
			". The Worker intent that tests a kind records it as tried"
	}
	return "; this intent has tried or signal kinds that do not count for the coverage goals because it did not send enough of its own requests to those assets (" +
		"at least as many requests as active tried kinds; response-read tried kinds and signals need one request; signals do not raise the tried floor): assets " + strings.Join(ids, "; ") +
		". Send enough requests from this intent before proving the goals, or record those kinds as untested. A different testing intent must write its own coverage record"
}

// provenanceDropsMissing은 세지 않은 tried 가운데 그 때문에 자산에 빠진 유형이 남은 것만 남긴다. 다른 의도가 같은 유형을 직접
// 시험해 기록했으면 목표에 모자람이 없으므로 거절 글에 싣지 않는다.
func provenanceDropsMissing(drops []coverageProvenanceDrop, uncovered []uncoveredEndpoint) []coverageProvenanceDrop {
	if len(drops) == 0 {
		return nil
	}
	missing := map[int64]map[string]bool{}
	for _, u := range uncovered {
		set := map[string]bool{}
		for _, kind := range u.missing {
			set[kind] = true
		}
		missing[u.asset.ID] = set
	}
	var out []coverageProvenanceDrop
	for _, d := range drops {
		var still []string
		for _, kind := range d.kinds {
			if missing[d.asset.ID][kind] {
				still = append(still, kind)
			}
		}
		if len(still) > 0 {
			d.kinds = still
			out = append(out, d)
		}
	}
	return out
}
