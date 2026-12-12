package agent

import (
	"fmt"
	"hash"
	"sort"
	"strings"

	"github.com/Autumn-27/artex/db"
)

type coverageSignal struct {
	Kinds    []string `json:"kinds"`
	Note     string   `json:"note"`
	AssetIDs []int64  `json:"asset_ids,omitempty"`
	Program  bool     `json:"program,omitempty"`
}

var coverageSignalNoteDescription = fmt.Sprintf("What to check next after an anomalous response without a candidate or exclusion, at most %d bytes (about %d Korean characters); longer text is cut at that limit", coverageMaxReasonBytes, coverageMaxReasonBytes/3)

type openCoverageSignal struct {
	asset  db.EndpointAsset
	kind   string
	note   string
	intent int64
	sent   int
	sentBy map[int64]int
}

type coverageSignalKey struct {
	asset int64
	kind  string
}

// 기록 순서는 사실 id 순이다. 새 신호는 뒤 tried 의도의 자산 송신 수가 신호 시점보다 늘어야 닫힌다.
// 옛 신호(의도별 스냅샷 없음)는 이전 닫힘 규칙을 유지한다.
func openCoverageSignals(records []coverageRecord, endpoints []db.EndpointAsset) []openCoverageSignal {
	assets := make(map[int64]db.EndpointAsset, len(endpoints))
	for _, ep := range endpoints {
		assets[ep.ID] = ep
	}
	open := map[coverageSignalKey]openCoverageSignal{}
	for _, record := range records {
		for _, entry := range record.Entries {
			if !coverageEntryShapeOK(entry) {
				continue
			}
			for _, id := range entry.AssetIDs {
				ep, ok := assets[id]
				if !ok {
					continue
				}
				for _, kind := range entry.Tried {
					key := coverageSignalKey{id, kind}
					if signal, ok := open[key]; ok {
						if (signal.sentBy != nil && entry.TriedSent[id] > signal.sentBy[record.IntentID]) ||
							(signal.sentBy == nil && (signal.intent != record.IntentID || entry.TriedSent[id] > signal.sent)) {
							delete(open, key)
						}
					}
				}
				for _, group := range entry.Signals {
					if !signalTargetsAsset(group, id) {
						continue
					}
					for _, kind := range group.Kinds {
						open[coverageSignalKey{id, kind}] = openCoverageSignal{asset: ep, kind: kind, note: group.Note, intent: record.IntentID, sent: entry.SignalSent[id], sentBy: entry.SignalSentBy[id]}
					}
				}
			}
		}
		for _, id := range record.ResolvedAssets {
			for key := range open {
				if key.asset == id {
					delete(open, key)
				}
			}
		}
	}
	var result []openCoverageSignal
	for _, ep := range endpoints {
		for _, kind := range coverageKinds {
			if s, ok := open[coverageSignalKey{ep.ID, kind}]; ok {
				result = append(result, s)
			}
		}
	}
	return result
}

// asset_ids가 없는 옛 신호는 항목 전체 자산에 적용한다.
func signalTargetsAsset(signal coverageSignal, id int64) bool {
	if len(signal.AssetIDs) == 0 {
		return true
	}
	for _, target := range signal.AssetIDs {
		if target == id {
			return true
		}
	}
	return false
}

func writeOpenSignalsSignature(sig hash.Hash, open []openCoverageSignal) {
	sig.Write([]byte("|signals="))
	for _, s := range open {
		fmt.Fprintf(sig, "%d:%s:%d:%d:%q;", s.asset.ID, s.kind, s.intent, s.sent, s.note)
		if s.sentBy != nil {
			sig.Write([]byte("snapshot:"))
		}
		intents := make([]int64, 0, len(s.sentBy))
		for intent := range s.sentBy {
			intents = append(intents, intent)
		}
		sort.Slice(intents, func(i, j int) bool { return intents[i] < intents[j] })
		for _, intent := range intents {
			fmt.Fprintf(sig, "%d=%d,", intent, s.sentBy[intent])
		}
		sig.Write([]byte("|"))
	}
}

func writeOpenSignalsRefusal(b *strings.Builder, open []openCoverageSignal) {
	if len(open) == 0 {
		return
	}
	fmt.Fprintf(b, "%d open signals still need follow-up:", len(open))
	for i, s := range open {
		if i == coverageRefusalListed {
			fmt.Fprintf(b, " and %d more", len(open)-i)
			break
		}
		fmt.Fprintf(b, " asset %d %s, %s (note: %s; recorded by intent %d);", s.asset.ID, endpointLabel(s.asset), s.kind, s.note, s.intent)
	}
	b.WriteString(" Send a request to that asset after the signal, then record tried in a later record from the requesting intent. ")
}

const coveragePlannerSignalsShown = 10

func renderOpenCoverageSignals(open []openCoverageSignal) string {
	if len(open) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n[Open signals] Follow up each signal with a request to its asset after the signal, then record tried from that intent in a later coverage record:")
	for i, s := range open {
		if i == coveragePlannerSignalsShown {
			fmt.Fprintf(&b, " and %d more", len(open)-i)
			break
		}
		fmt.Fprintf(&b, " asset %d %s, %s: %s (intent %d);", s.asset.ID, endpointLabel(s.asset), s.kind, s.note, s.intent)
	}
	return b.String()
}

// Planner는 라운드마다 장부와 송신을 한 번 읽는다. 읽을 수 없으면 신호를 추측해 보여 주지 않는다.
func plannerOpenCoverageSignals(store coverageStore, taskID int64, sent E2HTTPSentRequests, excluded E2HTTPExcludedPaths, methods E2HTTPModelMethods) string {
	if store == nil || sent == nil {
		return ""
	}
	records, truncated, err := readCoverageRecords(store)
	if err != nil || truncated {
		return ""
	}
	hasSignals := false
	for _, record := range records {
		for _, entry := range record.Entries {
			if len(entry.Signals) > 0 {
				hasSignals = true
				break
			}
		}
		if hasSignals {
			break
		}
	}
	if !hasSignals {
		return ""
	}
	endpoints, truncated, err := store.TaskEndpointAssets(taskID, coverageMaxEndpoints)
	if err != nil || truncated {
		return ""
	}
	endpoints, _ = coverageWithoutExcluded(endpoints, excluded)
	endpoints, _, _ = coverageWithoutUnapprovedMethods(endpoints, methods)
	requests, ok := sent()
	if !ok {
		return ""
	}
	if coverageProvenanceOn() {
		records, _ = coverageWithProvenance(records, endpoints, requests)
	}
	return renderOpenCoverageSignals(openCoverageSignals(records, endpoints))
}
