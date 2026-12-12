package agent

import (
	"fmt"
	"log"
	"slices"
	"strings"
	"sync"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/responseevidence"
)

// 응답 패턴과 장부 유형의 유일한 대응표. 5xx 단독은 입력이 있는 요청에서만 injection으로 다룬다.
var responseSignalKinds = map[string][]string{
	responseevidence.SignalSQLError:        {"injection"},
	responseevidence.SignalStackTrace:      {"injection", "security_config"},
	responseevidence.SignalStackTraceField: {"injection", "security_config"},
	responseevidence.SignalExceptionName:   {"injection", "security_config"},
	responseevidence.SignalServerError:     {"injection", "security_config"},
	responseevidence.SignalDebugPage:       {"security_config"},
	responseevidence.SignalServerPath:      {"security_config"},
}

func responseSignalKind(code string) []string { return responseSignalKinds[code] }

const coverageMaxProgramSignals = 40
const coverageProgramSignalNote = "Program observed response pattern %s; compare with a normal request and reproduce before submitting a candidate"

// 여러 Worker가 같은 장부에 동시 기록할 때 회차 상한과 중복 키를 같은 읽기·쓰기 구간에서 확인한다.
var coverageProgramSignalMu sync.Mutex

func responseSignalCodes(call e2proxy.CallResult, obs e2proxy.HTTPObservation) []string {
	for _, ev := range call.ResponseEvidence {
		if ev.AttemptRef == obs.AttemptRef && ev.Sequence == obs.Sequence {
			var out []string
			for _, code := range ev.Evidence.Signals {
				if responseSignalKind(code) != nil && !slices.Contains(out, code) {
					out = append(out, code)
				}
			}
			return out
		}
	}
	return nil
}

func programSignalKinds(obs e2proxy.HTTPObservation, codes []string) []string {
	var kinds []string
	for _, code := range codes {
		for _, kind := range responseSignalKind(code) {
			if !slices.Contains(kinds, kind) {
				kinds = append(kinds, kind)
			}
		}
	}
	if len(kinds) == 0 && obs.StatusCode >= 500 && (obs.RequestQueryPresent || obs.RequestBodyPresent) {
		kinds = append(kinds, "injection")
	}
	return kinds
}

func programSignalAssets(endpoints []db.EndpointAsset, obs e2proxy.HTTPObservation) []db.EndpointAsset {
	if !obs.ForwardAttempted || (!obs.ResponseComplete && obs.StatusCode < 500) || !obs.AuditComplete || obs.RequestComparePath == "" {
		return nil
	}
	request := E2HTTPSentRequest{Method: obs.Method, Path: obs.RequestComparePath}
	var out []db.EndpointAsset
	for _, ep := range endpoints {
		if path, ok := endpointMatchPath(ep); ok && endpointSentMatches(ep, path, request) {
			out = append(out, ep)
		}
	}
	return out
}

// Worker 의도 종료 시 신뢰된 완결 응답만 자산에 귀속한다. 모델의 record_coverage 입력으로 이 출처 칸을 만들 수 없다.
func recordProgramResponseSignals(store coverageStore, taskID, intentID int64, origin string, calls []e2proxy.CallResult, sent E2HTTPSentRequests, candidateAssets map[int64]bool, candidateReader func() ([]db.DiagnosticCandidate, error)) {
	if store == nil || taskID <= 0 || intentID <= 0 || sent == nil {
		return
	}
	possible := false
	for _, call := range calls {
		if call.IntentID != intentID || !call.Final || !call.AuditComplete {
			continue
		}
		for _, obs := range call.Observations {
			if obs.StatusCode >= 500 || len(responseSignalCodes(call, obs)) > 0 {
				possible = true
				break
			}
		}
		if possible {
			break
		}
	}
	if !possible {
		return
	}
	coverageProgramSignalMu.Lock()
	defer coverageProgramSignalMu.Unlock()
	endpoints, truncated, err := store.TaskEndpointAssets(taskID, coverageMaxEndpoints)
	if err != nil || truncated {
		log.Printf("[response_signals] 작업=%d 의도=%d 자산 읽기 실패·초과로 프로그램 신호 기록 생략 잘림=%t 오류 유형=%T", taskID, intentID, truncated, err)
		return
	}
	records, truncated, err := readCoverageRecords(store)
	if err != nil || truncated {
		log.Printf("[response_signals] 작업=%d 의도=%d 장부 읽기 실패·초과로 프로그램 신호 기록 생략 잘림=%t 오류 유형=%T", taskID, intentID, truncated, err)
		return
	}
	requests, ok := sent()
	if !ok {
		log.Printf("[response_signals] 작업=%d 의도=%d 송신 기록을 읽지 못해 프로그램 신호 기록 생략", taskID, intentID)
		return
	}
	if candidateReader != nil {
		if candidateAssets == nil {
			candidateAssets = map[int64]bool{}
		}
		candidates, err := candidateReader()
		if err != nil {
			log.Printf("[response_signals] 작업=%d 저장 후보 읽기 실패 오류 유형=%T", taskID, err)
		} else {
			for _, candidate := range candidates {
				if candidate.IntentID != intentID {
					continue
				}
				for _, id := range candidateSignalAssets(endpoints, candidate, calls) {
					candidateAssets[id] = true
				}
			}
		}
	}
	seen := map[coverageSignalKey]bool{}
	count := 0
	for _, record := range records {
		for _, entry := range record.Entries {
			for _, signal := range entry.Signals {
				if !signal.Program {
					continue
				}
				for _, id := range entry.AssetIDs {
					for _, kind := range signal.Kinds {
						key := coverageSignalKey{id, kind}
						if !seen[key] {
							seen[key] = true
							count++
						}
					}
				}
			}
		}
	}
	var entries []coverageEntry
	limited := false
	for _, call := range calls {
		if call.IntentID != intentID || !call.Final || !call.AuditComplete {
			continue
		}
		for _, obs := range call.Observations {
			trustedSent := false
			for _, request := range requests {
				if request.IntentID == intentID && request.AttemptRef == obs.AttemptRef && request.Sequence == obs.Sequence {
					trustedSent = true
					break
				}
			}
			if !trustedSent {
				continue
			}
			codes := responseSignalCodes(call, obs)
			if len(codes) == 0 && obs.StatusCode < 500 {
				continue
			}
			kinds := programSignalKinds(obs, codes)
			for _, ep := range programSignalAssets(endpoints, obs) {
				if candidateAssets[ep.ID] {
					continue
				}
				var added []string
				for _, kind := range kinds {
					key := coverageSignalKey{ep.ID, kind}
					if seen[key] {
						continue
					}
					if count == coverageMaxProgramSignals {
						limited = true
						continue
					}
					seen[key] = true
					count++
					added = append(added, kind)
				}
				if len(added) == 0 {
					continue
				}
				label := strings.Join(codes, ",")
				if label == "" {
					label = "http_5xx"
				}
				entry := coverageEntry{AssetIDs: []int64{ep.ID}, Tried: []string{}, Signals: []coverageSignal{{Kinds: added, Note: fmt.Sprintf(coverageProgramSignalNote, label), Program: true}},
					SignalSent: map[int64]int{ep.ID: intentRequestsTo(ep, intentID, requests)}, SignalSentBy: map[int64]map[int64]int{ep.ID: sentByIntentTo(ep, requests)}}
				entries = append(entries, entry)
			}
		}
	}
	if limited {
		log.Printf("[response_signals] 작업=%d 프로그램 신호 상한 %d개 초과, 추가 기록 생략", taskID, coverageMaxProgramSignals)
	}
	if len(entries) == 0 {
		return
	}
	// 자산 하나씩 저장해 fact 앵커 상한을 지킨다. 기록 실패면 다음 의도에서 같은 관찰을 추정하지 않는다.
	for _, entry := range entries {
		if _, err := store.AddTaskFactFromIntent(taskID, map[string]any{"summary": "Program response signal", coveragePayloadKey: coverageRecord{Version: coverageRecordVersion, IntentID: intentID, Entries: []coverageEntry{entry}}}, origin, entry.AssetIDs, intentID); err != nil {
			log.Printf("[response_signals] 작업=%d 프로그램 신호 저장 실패 오류 유형=%T", taskID, err)
		}
	}
}

// 후보의 실제 호출 관찰과 메서드·경로가 일치한 경우에만 자산 귀속을 인정한다.
func candidateSignalAssets(endpoints []db.EndpointAsset, c db.DiagnosticCandidate, calls []e2proxy.CallResult) []int64 {
	seen := map[int64]bool{}
	var ids []int64
	for _, call := range calls {
		if call.IntentID != c.IntentID || call.CallRef != c.CallRef || !call.Final || !call.AuditComplete {
			continue
		}
		for _, obs := range call.Observations {
			if c.ClaimedAttemptRef != "" && obs.AttemptRef != c.ClaimedAttemptRef {
				continue
			}
			if c.ClaimedMethod != "" && (obs.Method != c.ClaimedMethod || obs.RequestComparePath != c.ClaimedPath) {
				continue
			}
			if c.ClaimedAttemptRef == "" && c.ClaimedMethod == "" && len(call.Observations) != 1 {
				continue
			}
			for _, ep := range programSignalAssets(endpoints, obs) {
				if !seen[ep.ID] {
					ids = append(ids, ep.ID)
					seen[ep.ID] = true
				}
			}
		}
	}
	return ids
}

func resolveProgramSignalsForCandidate(store coverageStore, taskID int64, c db.DiagnosticCandidate, calls []e2proxy.CallResult) []int64 {
	if store == nil {
		return nil
	}
	coverageProgramSignalMu.Lock()
	defer coverageProgramSignalMu.Unlock()
	endpoints, truncated, err := store.TaskEndpointAssets(taskID, coverageMaxEndpoints)
	if err != nil || truncated {
		log.Printf("[response_signals] 작업=%d 후보 신호 해소용 자산 읽기 실패·초과 잘림=%t 오류 유형=%T", taskID, truncated, err)
		return nil
	}
	ids := candidateSignalAssets(endpoints, c, calls)
	if len(ids) == 0 {
		return nil
	}
	records, truncated, err := readCoverageRecords(store)
	if err != nil || truncated {
		log.Printf("[response_signals] 작업=%d 후보 신호 해소용 장부 읽기 실패·초과 잘림=%t 오류 유형=%T", taskID, truncated, err)
		return ids
	}
	open := map[int64]bool{}
	for _, signal := range openCoverageSignals(records, endpoints) {
		open[signal.asset.ID] = true
	}
	var resolved []int64
	for _, id := range ids {
		if open[id] {
			resolved = append(resolved, id)
		}
	}
	for len(resolved) > 0 {
		batch := resolved[:min(len(resolved), db.MaxTaskAssetMutationCount)]
		_, err = store.AddTaskFactFromIntent(taskID, map[string]any{"summary": "Candidate resolved response signal", coveragePayloadKey: coverageRecord{Version: coverageRecordVersion, IntentID: c.IntentID, ResolvedAssets: batch}}, "program", batch, c.IntentID)
		if err != nil {
			log.Printf("[response_signals] 작업=%d 후보 신호 해소 저장 실패 오류 유형=%T", taskID, err)
			break
		}
		resolved = resolved[len(batch):]
	}
	return ids
}
