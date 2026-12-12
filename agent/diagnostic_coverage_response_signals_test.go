package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/responseevidence"
)

func responseSignalCall(intent int64, sequence uint64, path string, status int, codes ...string) e2proxy.CallResult {
	ref := fmt.Sprintf("a%d", sequence)
	obs := e2proxy.HTTPObservation{Sequence: sequence, AttemptRef: ref, Method: "GET", RequestComparePath: path, StatusCode: status,
		ForwardAttempted: true, ResponseComplete: true, AuditComplete: true}
	return e2proxy.CallResult{IntentID: intent, CallRef: fmt.Sprintf("c%d", sequence), Final: true, AuditComplete: true,
		Observations: []e2proxy.HTTPObservation{obs}, ResponseEvidence: []e2proxy.ResponseEvidence{{Sequence: sequence, AttemptRef: ref,
			Evidence: responseevidence.Evidence{Signals: codes}}}}
}

func TestResponseSignalsWorkerJSON(t *testing.T) {
	call := responseSignalCall(5, 1, "/api/profile", 500, responseevidence.SignalSQLError, responseevidence.SignalSQLError)
	call.ResponseEvidence[0].Evidence.JSON = &responseevidence.JSONStructure{}
	call.Observations = append(call.Observations, e2proxy.HTTPObservation{Sequence: 2, AttemptRef: "a2", StatusCode: 502,
		ForwardAttempted: true, ResponseComplete: true, AuditComplete: true})
	call.Observations = append(call.Observations, e2proxy.HTTPObservation{Sequence: 3, AttemptRef: "a3", StatusCode: 200,
		ForwardAttempted: true, ResponseComplete: true, AuditComplete: true})
	call.Observations = append(call.Observations, e2proxy.HTTPObservation{Sequence: 4, AttemptRef: "a4", StatusCode: 503,
		ForwardAttempted: true, ResponseComplete: false, AuditComplete: true})
	call.ResponseEvidence = append(call.ResponseEvidence, e2proxy.ResponseEvidence{Sequence: 3, AttemptRef: "a3",
		Evidence: responseevidence.Evidence{Signals: []string{"private-control-secret"}}})
	result := e2runner.Result{Trusted: e2runner.TrustedResult{Call: call}}
	var view struct {
		Signals []e2HTTPResponseSignal `json:"response_signals"`
		Note    string                 `json:"response_signal_note"`
	}
	encoded := encodeE2HTTPResult(result, false).Flatten()
	if err := json.Unmarshal([]byte(encoded), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.Signals) != 3 || view.Signals[0].Sequence != 1 || view.Signals[0].StatusCode != 500 ||
		!slices.Equal(view.Signals[0].Signals, []string{responseevidence.SignalSQLError}) || view.Signals[1].Sequence != 2 ||
		len(view.Signals[1].Signals) != 0 || view.Signals[2].StatusCode != 503 || view.Note != e2HTTPResponseSignalNote {
		t.Fatalf("worker signal JSON: %+v", view)
	}
	if strings.Contains(encoded, "private-control-secret") || strings.Contains(encoded, "response_evidence") || len(result.Trusted.Call.ResponseEvidence) != 2 {
		t.Fatalf("worker projection or trusted result mutated: %s", encoded)
	}
	if raw, _ := json.Marshal(view.Signals); strings.Contains(string(raw), "attempt_ref") {
		t.Fatalf("signal summary has internal reference: %s", raw)
	}
	call.Observations = call.Observations[2:3]
	if raw := encodeE2HTTPResult(e2runner.Result{Trusted: e2runner.TrustedResult{Call: call}}, false).Flatten(); strings.Contains(raw, "response_signal_note") || strings.Contains(raw, "response_signals") {
		t.Fatalf("empty signal projection: %s", raw)
	}
	call.Observations = nil
	for i := 0; i < e2HTTPMaxResponseSignals+2; i++ {
		call.Observations = append(call.Observations, e2proxy.HTTPObservation{Sequence: uint64(i + 1), AttemptRef: fmt.Sprintf("a%d", i+1), StatusCode: 500, ForwardAttempted: true, ResponseComplete: true})
	}
	var capped struct {
		Signals []e2HTTPResponseSignal `json:"response_signals"`
		Limited bool                   `json:"response_signals_limited"`
	}
	if err := json.Unmarshal([]byte(encodeE2HTTPResult(e2runner.Result{Trusted: e2runner.TrustedResult{Call: call}}, false).Flatten()), &capped); err != nil || len(capped.Signals) != e2HTTPMaxResponseSignals || !capped.Limited {
		t.Fatalf("cap: %+v %v", capped, err)
	}
}

func TestProgramResponseSignalKindsAndClosure(t *testing.T) {
	t.Setenv(CoverageTriedProvenanceEnv, "on")
	for _, tc := range []struct {
		code   string
		status int
		input  bool
		want   []string
	}{
		{responseevidence.SignalSQLError, 500, false, []string{"injection"}},
		{responseevidence.SignalStackTrace, 500, false, []string{"injection", "security_config"}},
		{responseevidence.SignalStackTraceField, 500, false, []string{"injection", "security_config"}},
		{responseevidence.SignalExceptionName, 500, false, []string{"injection", "security_config"}},
		{responseevidence.SignalServerError, 500, false, []string{"injection", "security_config"}},
		{responseevidence.SignalDebugPage, 500, false, []string{"security_config"}},
		{responseevidence.SignalServerPath, 500, false, []string{"security_config"}},
		{"", 500, false, nil}, {"", 500, true, []string{"injection"}}, {"", 200, true, nil},
	} {
		obs := e2proxy.HTTPObservation{StatusCode: tc.status, RequestBodyPresent: tc.input}
		codes := []string{}
		if tc.code != "" {
			codes = append(codes, tc.code)
		}
		if got := programSignalKinds(obs, codes); !slices.Equal(got, tc.want) {
			t.Fatalf("%q input=%v: %v want %v", tc.code, tc.input, got, tc.want)
		}
	}
	store := &fakeCoverageStore{endpoints: provenanceEndpoints()[:1]}
	call := responseSignalCall(5, 1, "/api/profile", 500, responseevidence.SignalSQLError)
	request := E2HTTPSentRequest{Method: "GET", Path: "/api/profile", IntentID: 5, AttemptRef: "a1", Sequence: 1}
	recordProgramResponseSignals(store, 7, 5, "worker-1", []e2proxy.CallResult{call}, sentRequests(request), nil, nil)
	recordProgramResponseSignals(store, 7, 5, "worker-1", []e2proxy.CallResult{call}, sentRequests(request), nil, nil)
	if len(store.added) != 1 {
		t.Fatalf("duplicate signal: %d", len(store.added))
	}
	record := store.added[0][coveragePayloadKey].(coverageRecord)
	if !record.Entries[0].Signals[0].Program || record.Entries[0].SignalSentBy[21][5] != 1 || len(openCoverageSignals([]coverageRecord{record}, store.endpoints)) != 1 {
		t.Fatalf("program signal: %+v", record)
	}
	if got := plannerOpenCoverageSignals(store, 7, sentRequests(request), nil, nil); !strings.Contains(got, "Program observed") {
		t.Fatalf("planner omitted signal: %s", got)
	}
	if v := coverageGoalCheck(store, 7, sentRequests(request)); !strings.Contains(v.refusal, "open signals still need follow-up") {
		t.Fatalf("goal omitted signal: %s", v.refusal)
	}
	allNA, _ := json.Marshal(allKindsExcept())
	recordTool := newCoverageTool(store, 7, 5, "worker-1", sentRequests(request))
	reply, err := recordTool.Call(context.Background(), json.RawMessage(`{"entries":[{"asset_ids":[21],"tried":[],"not_applicable":`+string(allNA)+`}]}`), nil)
	if err != nil || reply.IsError || !strings.Contains(reply.Flatten(), "1 of 1 endpoint assets") {
		t.Fatalf("record_coverage hid open program signal: %+v %v", reply, err)
	}
	other := provenanceRecord(6, provenanceEntry(21, "injection"))
	other.Entries[0].TriedSent = map[int64]int{21: 1}
	if open := openCoverageSignals([]coverageRecord{record, other}, store.endpoints); len(open) != 0 {
		t.Fatalf("later tried from another intent did not close program signal: %+v", open)
	}
	same := provenanceRecord(5, provenanceEntry(21, "injection"))
	same.Entries[0].TriedSent = map[int64]int{21: 2}
	if open := openCoverageSignals([]coverageRecord{record, same}, store.endpoints); len(open) != 0 {
		t.Fatalf("later tried with new request did not close program signal: %+v", open)
	}
	// 후보가 호출의 신뢰 시도를 특정한 경우, 저장 경로가 같은 자산의 열린 신호를 닫는다.
	candidate := db.DiagnosticCandidate{TaskID: 7, IntentID: 5, CallRef: "c1", ClaimedAttemptRef: "a1", ClaimedMethod: "GET", ClaimedPath: "/api/profile"}
	ids := resolveProgramSignalsForCandidate(store, 7, candidate, []e2proxy.CallResult{call})
	if !slices.Equal(ids, []int64{21}) || len(store.added) != 3 {
		t.Fatalf("candidate attribution: %v", ids)
	}
	records, _, err := readCoverageRecords(store)
	if err != nil || len(openCoverageSignals(records, store.endpoints)) != 0 {
		t.Fatalf("candidate did not close: %+v %v", records, err)
	}
	// 모델의 record_coverage 입력은 program과 resolved_assets를 만들 수 없다.
	model := newCoverageTool(store, 7, 5, "worker-1", sentRequests(request))
	input := `{"resolved_assets":[21],"entries":[{"asset_ids":[21],"tried":[],"signals":[{"kinds":["injection"],"note":"observed","program":true}]}]}`
	result, err := model.Call(context.Background(), json.RawMessage(input), nil)
	if err != nil || result.IsError {
		t.Fatalf("model coverage: %+v %v", result, err)
	}
	modelRecord := store.added[3][coveragePayloadKey].(coverageRecord)
	if len(modelRecord.ResolvedAssets) != 0 || modelRecord.Entries[0].Signals[0].Program {
		t.Fatalf("model forged program fields: %+v", modelRecord)
	}
}

func TestProgramResponseSignalCapAndInputless5xx(t *testing.T) {
	store := &fakeCoverageStore{endpoints: provenanceEndpoints()[:1]}
	call := responseSignalCall(5, 1, "/api/profile", 500)
	request := E2HTTPSentRequest{Method: "GET", Path: "/api/profile", IntentID: 5, AttemptRef: "a1", Sequence: 1}
	recordProgramResponseSignals(store, 7, 5, "worker-1", []e2proxy.CallResult{call}, sentRequests(request), nil, nil)
	if len(store.added) != 0 {
		t.Fatal("inputless 5xx became signal")
	}
	call.Observations[0].RequestQueryPresent = true
	recordProgramResponseSignals(store, 7, 5, "worker-1", []e2proxy.CallResult{call}, sentRequests(request), nil, nil)
	if len(store.added) != 1 {
		t.Fatal("query 5xx did not become signal")
	}
	withheldStore := &fakeCoverageStore{endpoints: provenanceEndpoints()[:1]}
	call.Observations[0].ResponseComplete = false
	recordProgramResponseSignals(withheldStore, 7, 5, "worker-1", []e2proxy.CallResult{call}, sentRequests(request), nil, nil)
	if len(withheldStore.added) != 1 {
		t.Fatal("input-bearing withheld 5xx did not become signal")
	}
	// 이미 회차 상한이 찼으면 새 자산·유형은 늘리지 않는다.
	capStore := &fakeCoverageStore{endpoints: provenanceEndpoints()[:1]}
	for i := 0; i < coverageMaxProgramSignals; i++ {
		capStore.facts = append(capStore.facts, coverageFact(t, coverageRecord{Version: coverageRecordVersion, IntentID: 5, Entries: []coverageEntry{{AssetIDs: []int64{int64(100 + i)}, Tried: []string{}, Signals: []coverageSignal{{Kinds: []string{"injection"}, Note: "program", Program: true}}}}}))
	}
	recordProgramResponseSignals(capStore, 7, 5, "worker-1", []e2proxy.CallResult{call}, sentRequests(request), nil, nil)
	if len(capStore.added) != 0 {
		t.Fatal("program cap exceeded")
	}
}

func TestProgramSignalSkipsCandidateSavedBeforeIntentRetry(t *testing.T) {
	store := &fakeCoverageStore{endpoints: provenanceEndpoints()[:1]}
	call := responseSignalCall(5, 1, "/api/profile", 500, responseevidence.SignalSQLError)
	request := E2HTTPSentRequest{Method: "GET", Path: "/api/profile", IntentID: 5, AttemptRef: "a1", Sequence: 1}
	candidate := db.DiagnosticCandidate{TaskID: 7, IntentID: 5, CallRef: "c1", ClaimedAttemptRef: "a1", ClaimedMethod: "GET", ClaimedPath: "/api/profile"}
	recordProgramResponseSignals(store, 7, 5, "worker-1", []e2proxy.CallResult{call}, sentRequests(request), map[int64]bool{},
		func() ([]db.DiagnosticCandidate, error) { return []db.DiagnosticCandidate{candidate}, nil })
	if len(store.added) != 0 {
		t.Fatalf("candidate already saved, signal reopened: %d", len(store.added))
	}
}
