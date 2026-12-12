package agent

import (
	"fmt"
	"hash"
	"strings"

	"github.com/Autumn-27/artex/db"
)

type coverageSignal struct {
	Kinds []string `json:"kinds"`
	Note  string   `json:"note"`
}

var coverageSignalNoteDescription = fmt.Sprintf("What to check next after an anomalous response without a candidate or exclusion, at most %d bytes (about %d Korean characters); longer text is cut at that limit", coverageMaxReasonBytes, coverageMaxReasonBytes/3)

type openCoverageSignal struct {
	asset  db.EndpointAsset
	kind   string
	note   string
	intent int64
	sent   int
}

type coverageSignalKey struct {
	asset int64
	kind  string
}

// 기록 순서는 사실 id 순이다. 뒤의 tried만 신호를 닫는다. 같은 의도의 뒤 기록은 신호를 적은 뒤 자기 송신이 늘어야 한다.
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
					if signal, ok := open[key]; ok && (signal.intent != record.IntentID || entry.TriedSent[id] > signal.sent) {
						delete(open, key)
					}
				}
				for _, group := range entry.Signals {
					for _, kind := range group.Kinds {
						open[coverageSignalKey{id, kind}] = openCoverageSignal{asset: ep, kind: kind, note: group.Note, intent: record.IntentID, sent: entry.SignalSent[id]}
					}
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

func writeOpenSignalsSignature(sig hash.Hash, open []openCoverageSignal) {
	sig.Write([]byte("|signals="))
	for _, s := range open {
		fmt.Fprintf(sig, "%d:%s:%d:%d:%q;", s.asset.ID, s.kind, s.intent, s.sent, s.note)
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
	b.WriteString(" Record a candidate and then tried in a later record, or run a follow-up test and record tried after resolving the signal. ")
}

const coveragePlannerSignalsShown = 10

func renderOpenCoverageSignals(open []openCoverageSignal) string {
	if len(open) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n\n[Open signals] Follow up each signal with a new intent, or record a candidate and then close it with tried in a later coverage record. The same intent needs another request to the asset after the signal:")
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
