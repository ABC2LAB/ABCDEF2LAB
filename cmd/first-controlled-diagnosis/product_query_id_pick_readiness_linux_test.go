//go:build linux

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/server"
)

// 질의 ID 객체(R1)는 근거 시도로 고른 관찰이 있으면 정책 확인 관찰을 거쳐 후속 검토 준비 계획까지 간다: 저장된 고른 관찰(B 쪽
// 교차 계정 요청) + 회차 시도 기록의 질의 원문 → candidateAccessObservation → accessReviewReadiness(합성 입력, 감독 12/9 조건 4).
// 질의 ID 객체에서 막히던 곳은 근거 시도 고르기였다: E②가 질의 있는 요청의 실제 경로 칸을 비워 주장과 맞출 수 없었다(이슈 #1214,
// 이제 질의 뺀 비교용 경로로 맞춘다 — candidateverify compare_path_pick_test). 저장 행에는 실제 경로도 비교용 경로도 없고, 준비는
// 시도 기록의 경로·질의 원문으로 객체를 정한다.
func TestPickedQueryIDObservationReachesReadiness(t *testing.T) {
	r, _, target, _ := declarationTestTarget(t)
	for _, label := range []string{"tester-a", "tester-b"} {
		if _, err := r.registerAccount("ARTEX", target.ID, label); err != nil {
			t.Fatal(err)
		}
		if _, err := r.setAccountCredential("ARTEX", target.ID, label, diagnosisprep.AccountCredential{Username: "u-" + label, Password: "p-" + label}); err != nil {
			t.Fatal(err)
		}
		if _, err := r.setAccountRole("ARTEX", target.ID, label, diagnosisprep.AccountRoleMember); err != nil {
			t.Fatal(err)
		}
	}
	in := declarationTestInput()
	in.Types = append(in.Types, e3contract.TypeDeclaration{Type: "report", Sharing: e3contract.SharingOwnerOnly, OwnerOnlyFields: []string{"details"},
		Read: e3contract.ReadSpec{PathTemplate: "/app/reports", IDQuery: "report_id", DataPath: ".", OwnerPath: "owner"}})
	if _, err := r.putDeclaration("ARTEX", target.ID, target.Revision, in); err != nil {
		t.Fatal(err)
	}
	shaA, shaB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	runsDir, _ := liveRunFixtureWith(t, nil, func(p *server.E2HTTPFilePolicy) {
		p.Auth.Accounts = []server.E2HTTPFileAuthAccount{
			{Label: "tester-a", Role: diagnosisprep.AccountRoleMember, Credential: server.E2HTTPFilePin{File: "a.json", SHA256: shaA}},
			{Label: "tester-b", Role: diagnosisprep.AccountRoleMember, Credential: server.E2HTTPFilePin{File: "b.json", SHA256: shaB}}}
	})
	attempt := strings.Repeat("c", 32)
	row, err := json.Marshal(server.E2AttemptPatternRow{AttemptID: attempt, ObservedPath: "/app/reports", ObservedQuery: "report_id=7",
		DisplayVersion: server.E2AttemptObservedDisplayVersion})
	if err != nil || os.WriteFile(filepath.Join(runsDir, liveJob, "state", server.E2AttemptPatternsFile), append(row, '\n'), 0o600) != nil {
		t.Fatal("시도 기록")
	}
	b := &urlPreparationRuntime{product: &productRuntime{targets: r}, config: urlPreparationInstallation{RunsDir: runsDir}}
	job := &diagnosisprep.Job{ID: liveJob, TaskID: "9", Scope: &diagnosisprep.Scope{TargetRef: target.ID}}
	picked := &candidateverify.StoredObservationV2{EvidencePick: candidateverify.EvidencePickPair, EvidenceCandidateID: 91,
		Source: candidateverify.SourceV2{CallRef: "call-91", Observation: e2proxy.HTTPObservation{AttemptRef: attempt, Method: "GET", StatusCode: 200,
			RequestAuthContext: "authorization", RequestAccountRef: server.CandidateAccountRevision("tester-b", shaB),
			URLValueAccountRefs: []string{server.CandidateAccountRevision("tester-a", shaA)}, RequestQueryKeys: []string{"report_id"}}}}
	obs := b.candidateAccessObservation(job, server.CandidateAccessObservation{Original: picked})
	if obs == nil || obs.Path != "/app/reports" || obs.Template != "/app/reports" || obs.query != "report_id=7" || obs.AccountLabel != "tester-b" {
		t.Fatalf("정책 확인 관찰: %+v", obs)
	}
	waits, plan := b.accessReviewReadiness(job, obs, 91, nil)
	if len(waits) != 0 || plan == nil || plan.object.IDQuery != "report_id" || plan.object.ObjectID != "7" || plan.object.Path != "/app/reports" {
		t.Fatalf("후속 검토 준비: 대기 %v 계획 %+v", waits, plan)
	}
}
