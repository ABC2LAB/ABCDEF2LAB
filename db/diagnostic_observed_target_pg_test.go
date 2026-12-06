package db

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/remediation"
)

// 새로 만든 조치 자료는 AI 수정 작업용 프롬프트에 E②가 남긴 실제 요청 대상 원문을 싣는다. 이 칸이 생기기 전에 만든 조치 자료
// (저장 입력에 원문 칸이 없음)는 같은 근거에서 낡음으로 바뀌지 않고 그대로 유효하다.
func TestDiagnosticRemediationObservedTargetsAndLegacyRecord(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	task, err := d.CreateTask("synthetic observed target remediation", "no target", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Exec("DELETE FROM tasks WHERE id=$1", task.ID)
	defer d.Exec("DELETE FROM explorations WHERE id=$1", task.ExplorationID)
	s := d.Exploration(task.ExplorationID)
	intent, err := s.AddIntent(map[string]any{"summary": "synthetic"}, 5, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	c := syntheticDiagnosticCandidate(task.ID, intent, "observed-target-call")
	var evidence map[string]any
	if err := json.Unmarshal([]byte(c.Evidence), &evidence); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	evidence["trusted"].(map[string]any)["call"].(map[string]any)["observations"] = []e2proxy.HTTPObservation{
		{Sequence: 1, AttemptRef: "a1", Method: "GET", Endpoint: "/api/{resource}", RequestTarget: "/api/orders/12?view=full", ForwardAttempted: true, Decision: "allowed", ObservedAt: at},
		{Sequence: 2, AttemptRef: "a2", Method: "GET", Endpoint: "/admin/{resource}", RequestTarget: "/admin/orders/12", Decision: "denied", ObservedAt: at},
	}
	raw, err := json.Marshal(evidence)
	if err != nil {
		t.Fatal(err)
	}
	c.Evidence, c.EvidenceDigest = string(raw), DiagnosticEvidenceDigest(string(raw))
	id, err := s.RecordDiagnosticCandidate(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	entry := fmt.Sprintf("candidate-%d", id)
	source, err := LoadDiagnosticRemediationSource(context.Background(), d.DB, task.ID, entry)
	if err != nil {
		t.Fatal(err)
	}
	if len(source.ObservedTargets) != 2 || source.ObservedTargets[0].Target != "/api/orders/12?view=full" || !source.ObservedTargets[0].Sent ||
		source.ObservedTargets[1].Target != "/admin/orders/12" || source.ObservedTargets[1].Sent {
		t.Fatalf("근거의 원문을 입력에 싣지 못함: %+v", source.ObservedTargets)
	}
	record, err := d.SaveDiagnosticRemediation(context.Background(), task.ID, entry, source.SourceDigest, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(record.Bundle.AIPrompt, `"target":"/api/orders/12?view=full","sent":true`) || !strings.Contains(record.Bundle.AIPrompt, `"target":"/admin/orders/12","sent":false`) {
		t.Fatalf("새 조치 자료 프롬프트에 원문이 없음:\n%s", record.Bundle.AIPrompt)
	}
	got, err := GetDiagnosticRemediationRecord(context.Background(), d.DB, task.ID, entry)
	if err != nil || got == nil || got.Stale || got.Bundle.AIPrompt != record.Bundle.AIPrompt {
		t.Fatalf("새 조치 자료를 다시 읽을 때 달라짐: %+v %v", got, err)
	}

	// 이 칸이 생기기 전 생성기와 같은 모양(원문 칸 없음)으로 저장본을 바꿔 옛 조치 자료를 흉내 낸다.
	legacy := record
	legacy.ID = 0
	legacy.Source.ObservedTargets, legacy.Source.ObservedTargetsTruncated = nil, false
	if legacy.Bundle, err = remediation.Build(legacy.Source); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(legacy.Bundle.AIPrompt, "Actual request targets") || !remediation.IsStale(legacy.Bundle, source) {
		t.Fatal("시험 전제: 옛 묶음은 원문이 없고 단순 비교로는 낡음이어야 한다")
	}
	payload, err := json.Marshal(map[string]any{"summary": "Stored remediation proposal; not applied", "diagnostic_remediation_v1": legacy})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE exploration_nodes SET payload=$1 WHERE id=$2`, string(payload), record.ID); err != nil {
		t.Fatal(err)
	}
	old, err := GetDiagnosticRemediationRecord(context.Background(), d.DB, task.ID, entry)
	if err != nil || old == nil {
		t.Fatalf("옛 조치 자료 읽기: %v", err)
	}
	if old.Stale || old.Bundle.AIPrompt != legacy.Bundle.AIPrompt {
		t.Fatalf("옛 조치 자료를 낡음으로 바꿈: stale=%v", old.Stale)
	}
	// 호환 규칙은 원문 칸만 무시한다. 실제 후보 근거가 바뀌면 source/evidence digest로 낡음이 된다.
	evidence["trusted"].(map[string]any)["call"].(map[string]any)["observations"] = []e2proxy.HTTPObservation{
		{Sequence: 1, AttemptRef: "a1", Method: "GET", Endpoint: "/api/{resource}", RequestTarget: "/api/orders/13", ForwardAttempted: true, Decision: "allowed", ObservedAt: at},
	}
	changedEvidence, err := json.Marshal(evidence)
	if err != nil {
		t.Fatal(err)
	}
	c.Evidence, c.EvidenceDigest = string(changedEvidence), DiagnosticEvidenceDigest(string(changedEvidence))
	changedPayload, err := json.Marshal(map[string]any{"diagnostic_candidate_v1": c})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`UPDATE exploration_nodes SET payload=$1 WHERE id=$2`, string(changedPayload), id); err != nil {
		t.Fatal(err)
	}
	changed, err := GetDiagnosticRemediationRecord(context.Background(), d.DB, task.ID, entry)
	if err != nil || changed == nil || !changed.Stale {
		t.Fatalf("바뀐 근거를 옛 자료 호환 규칙이 가림: %+v %v", changed, err)
	}
}

// URL 원문은 JSON 이스케이프로 커질 수 있다. 저장 Source와 프롬프트를 함께 재서 256KiB 안에 맞춘다.
func TestDiagnosticRemediationObservedTargetsFitStoredRecord(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	task, err := d.CreateTask("synthetic large target remediation", "no target", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Exec("DELETE FROM tasks WHERE id=$1", task.ID)
	defer d.Exec("DELETE FROM explorations WHERE id=$1", task.ExplorationID)
	s := d.Exploration(task.ExplorationID)
	intent, err := s.AddIntent(map[string]any{"summary": "synthetic"}, 5, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	c := syntheticDiagnosticCandidate(task.ID, intent, "large-target-call")
	var evidence map[string]any
	if err := json.Unmarshal([]byte(c.Evidence), &evidence); err != nil {
		t.Fatal(err)
	}
	obs := make([]e2proxy.HTTPObservation, 12)
	for i := range obs {
		obs[i] = e2proxy.HTTPObservation{Sequence: uint64(i + 1), AttemptRef: fmt.Sprintf("a%d", i), Method: "GET", Endpoint: "/api/{resource}", RequestTarget: fmt.Sprintf("/api/orders/%d?q=", i) + strings.Repeat("<", 1990), ForwardAttempted: true, Decision: "allowed", ObservedAt: time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)}
	}
	evidence["trusted"].(map[string]any)["call"].(map[string]any)["observations"] = obs
	raw, err := json.Marshal(evidence)
	if err != nil {
		t.Fatal(err)
	}
	c.Evidence, c.EvidenceDigest = string(raw), DiagnosticEvidenceDigest(string(raw))
	id, err := s.RecordDiagnosticCandidate(context.Background(), c)
	if err != nil {
		t.Fatal(err)
	}
	entry := fmt.Sprintf("candidate-%d", id)
	source, err := LoadDiagnosticRemediationSource(context.Background(), d.DB, task.ID, entry)
	if err != nil {
		t.Fatal(err)
	}
	var tech []remediation.Technology
	for i := 0; i < 64; i++ {
		tech = append(tech, remediation.Technology{Kind: "server", Name: fmt.Sprintf("%03d", i) + strings.Repeat("n", 150), Component: strings.Repeat("c", 150), Source: "user_provided"})
	}
	record, err := d.SaveDiagnosticRemediation(context.Background(), task.ID, entry, source.SourceDigest, tech)
	if err != nil {
		t.Fatal(err)
	}
	if len(record.Source.ObservedTargets) >= 8 || !record.Source.ObservedTargetsTruncated {
		t.Fatalf("이스케이프 크기를 반영해 뒤 원문을 빼지 않음: %d %+v", len(record.Source.ObservedTargets), record.Source.ObservedTargetsTruncated)
	}
	stored, err := json.Marshal(map[string]any{"summary": "Stored remediation proposal; not applied", "diagnostic_remediation_v1": record})
	if err != nil || len(stored) > 256<<10 {
		t.Fatalf("저장 상한 초과: %d %v", len(stored), err)
	}
	got, err := GetDiagnosticRemediationRecord(context.Background(), d.DB, task.ID, entry)
	if err != nil || got == nil || got.Stale || got.Bundle.AIPrompt != record.Bundle.AIPrompt {
		t.Fatalf("잘린 자료가 즉시 낡음이 됨: %+v %v", got, err)
	}
}
