package server

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/report"
)

func TestAnonymousClaimPickReason(t *testing.T) {
	for by, want := range map[string]string{
		candidateverify.EvidencePickAnonymousClaimPair:       "교차 계정 짝",
		candidateverify.EvidencePickAnonymousClaimPairRepeat: "반복된 교차 계정 짝",
		candidateverify.EvidencePickAnonymousClaimRequest:    "선언 객체 경로에 맞는 귀속 요청",
	} {
		if got := anonymousClaimPickReason(by); !strings.Contains(got, "세션 없는 시도를 지목한 후보라 같은 호출") || !strings.Contains(got, want) {
			t.Errorf("%s: %q", by, got)
		}
	}
	if got := anonymousClaimPickReason(candidateverify.EvidencePickPair); got != "" {
		t.Fatalf("기존 짝에 새 이유를 표시함: %q", got)
	}
}

// 보고서 후보 항목의 '후보 주장 요청'은 후보에 저장된 주장 칸 그대로이고, '원본 관찰 요청'은 후속 검토가 쓰는 저장 원본 관찰 하나의
// 요청이다. 요청이 여러 건인 호출에서 원본 관찰이 없는 후보는 그 호출의 다른 요청으로 채우지 않는다(채점이 곁다리 요청으로 정답과
// 맞추지 않게, 2026-12-07 사용자 결정).
func TestReportShowsClaimedAndOriginalRequestsPostgres(t *testing.T) {
	s, finding, _ := trafficEvidenceServer(t)
	stored, err := s.m.pg.GetFinding(finding.FindingID)
	if err != nil || stored.TaskID == nil {
		t.Fatal(err)
	}
	taskID := *stored.TaskID
	if err := saveDiagnosisSelectedVerificationPolicy(t.Context(), s.m.pg.DB, taskID, passiveRunRef); err != nil {
		t.Fatal(err)
	}
	accountA, accountB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	bookURL, otherURL, userURL, singleURL, queryURL := strings.Repeat("3", 64), strings.Repeat("6", 64), strings.Repeat("7", 64), strings.Repeat("8", 64), strings.Repeat("9", 64)
	const bookPath, otherPath, userPath, singlePath = "/books/v1/quartz-atlas", "/books/v1/other-book", "/users/v1/someone", "/console"
	// queryURL은 경로가 없다: 질의가 붙은 요청은 E② 관찰에 실제 경로가 기록되지 않는다.
	paths := map[string]string{bookURL: bookPath, otherURL: otherPath, userURL: userPath, singleURL: singlePath}
	// 짝이 있고 주장이 그 요청과 같은 객체 수준 후보: 주장과 원본 관찰(B 조회)이 둘 다 보인다. 같은 호출의 곁다리 요청은 안 보인다.
	pairID, pairCall := storeMultiRequestCandidate(t, s, taskID, 0, "call-pair", "IDOR/BOLA (Broken Object Level Authorization)", bookPath, paths, []e2proxy.HTTPObservation{
		{Sequence: 10, AttemptRef: "attempt-10", Method: "GET", StatusCode: 200, RequestAccountRef: accountA, RequestURLDigest: bookURL},
		{Sequence: 11, AttemptRef: "attempt-11", Method: "GET", StatusCode: 200, RequestAccountRef: accountB, RequestURLDigest: bookURL, URLValueAccountRefs: []string{accountA}},
		{Sequence: 12, AttemptRef: "attempt-12", Method: "GET", StatusCode: 200, RequestAccountRef: accountB, RequestURLDigest: userURL},
	})
	// 같은 호출의 그 밖 유형 후보: 주장은 보이지만 다른 후보가 고른 관찰을 원본으로 받지 않는다.
	sameCallID, _ := storeMultiRequestCandidate(t, s, taskID, pairCall.Call.IntentID, "call-pair", "information_disclosure", userPath, paths, pairCall.Call.Observations)
	// 같은 호출의 기능 후보는 객체 후보와 다른 시도를 고른다. 보고서와 상세 조회가 각 후보의 행만 읽어야 한다.
	functionID, _ := storeMultiRequestCandidateKind(t, s, taskID, pairCall.Call.IntentID, passiveRunRef, db.CandidateAccessKindFunction,
		"call-pair", "BFLA (Broken Function Level Authorization)", userPath, paths, pairCall.Call.Observations)
	// 짝이 다른 자원에만 있는 후보: 자기 주장과 같은 요청을 원본으로 고른다. 다른 자원의 짝은 붙이지 않는다.
	wrongID, wrongCall := storeMultiRequestCandidate(t, s, taskID, 0, "call-wrong", "IDOR/BOLA (Broken Object Level Authorization)", otherPath, paths, []e2proxy.HTTPObservation{
		{Sequence: 20, AttemptRef: "attempt-20", Method: "GET", StatusCode: 200, RequestAccountRef: accountA, RequestURLDigest: bookURL},
		{Sequence: 21, AttemptRef: "attempt-21", Method: "GET", StatusCode: 200, RequestAccountRef: accountB, RequestURLDigest: bookURL, URLValueAccountRefs: []string{accountA}},
		{Sequence: 22, AttemptRef: "attempt-22", Method: "GET", StatusCode: 200, RequestAccountRef: accountB, RequestURLDigest: otherURL},
	})
	// 주장 없는 그 밖 유형 후보의 요청 여러 건 호출: 둘 다 없다.
	noneID, noneCall := storeMultiRequestCandidate(t, s, taskID, 0, "call-none", "sql_injection", "", paths, []e2proxy.HTTPObservation{
		{Sequence: 30, AttemptRef: "attempt-30", Method: "GET", StatusCode: 200, RequestAccountRef: accountA, RequestURLDigest: userURL},
		{Sequence: 31, AttemptRef: "attempt-31", Method: "GET", StatusCode: 500, RequestAccountRef: accountA, RequestURLDigest: otherURL},
	})
	// 요청 한 건 호출: 주장이 없어도 그 관찰이 원본이다.
	singleID, singleCall := storeMultiRequestCandidate(t, s, taskID, 0, "call-single", "security_misconfiguration", "", paths, []e2proxy.HTTPObservation{
		{Sequence: 40, AttemptRef: "attempt-40", Method: "GET", StatusCode: 200, RequestURLDigest: singleURL},
	})
	// 요청 한 건 호출인데 질의가 붙어 경로가 기록되지 않았다: 원본 관찰은 있어도 요청 칸은 비운다.
	queryID, queryCall := storeMultiRequestCandidate(t, s, taskID, 0, "call-query", "sql_injection", "", paths, []e2proxy.HTTPObservation{
		{Sequence: 50, AttemptRef: "attempt-50", Method: "GET", StatusCode: 200, RequestURLDigest: queryURL, RequestQueryKeys: []string{"q"}},
	})
	state := requestApprovalRunState{RunRef: passiveRunRef, Phase: "closed", Outcome: "completed", DrainComplete: true}
	// 시험 대상의 선언 객체 조회 틀(책 하나 조회): 짝 없는 책 경로 주장만 주장 요청으로 고른다(/me 등 틀 밖 주장은 고르지 않음).
	if err := saveDiagnosisRunRecordDeclared(t.Context(), s.m.pg.DB, taskID, state, nil, nil, nil, []string{"/books/v1/" + e3contract.IDPlaceholder},
		[]e2runner.TrustedResult{pairCall, wrongCall, noneCall, singleCall, queryCall}); err != nil {
		t.Fatal(err)
	}
	if got, found, err := ReadCandidateAccessObservation(t.Context(), s.m.pg.DB, taskID, queryID); err != nil || !found || got.Original == nil {
		t.Fatalf("질의 요청 한 건 호출의 원본 관찰이 저장되지 않음(시험 전제): found=%v err=%v", found, err)
	}
	if got, found, err := ReadCandidateAccessObservation(t.Context(), s.m.pg.DB, taskID, functionID); err != nil || !found || got.Original == nil ||
		got.Original.Source.Observation.AttemptRef != "attempt-12" || got.Original.EvidenceCandidateID != functionID {
		t.Fatalf("같은 호출의 기능 후보가 자기 관찰을 읽지 못함: found=%v original=%+v err=%v", found, got.Original, err)
	}
	data, err := loadDiagnosticReport(t.Context(), s.m.pg, taskID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][2]string{}
	for _, e := range data.Entries {
		if e.Kind == "candidate" {
			got[e.ID] = [2]string{e.ClaimedRequest, e.OriginalRequest}
		}
	}
	want := map[int64][2]string{
		pairID:     {"GET " + bookPath, "GET " + bookPath},
		sameCallID: {"GET " + userPath, ""},
		functionID: {"GET " + userPath, "GET " + userPath},
		wrongID:    {"GET " + otherPath, "GET " + otherPath},
		noneID:     {"", ""},
		singleID:   {"", "GET " + singlePath},
		queryID:    {"", ""},
	}
	if len(got) != len(want) {
		t.Fatalf("후보 항목 %d개, 기대 %d", len(got), len(want))
	}
	for id, w := range want {
		if g := got[fmt.Sprintf("candidate-%d", id)]; g != w {
			t.Errorf("후보 %d: 주장·원본 요청 = %q, 기대 %q", id, g, w)
		}
	}
	page, err := report.DiagnosticHTML(data)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(page), "<dt>원본 관찰 요청</dt>"); n != 4 {
		t.Errorf("HTML 원본 관찰 요청 칸 %d개, 기대 4", n)
	}
	// 행 자체의 digest와 건수만 맞춰 다른 후보에 다시 결속해도 종료 기록의 행 집합 digest가 달라진다.
	var savedRaw []byte
	var savedDigest string
	if err := s.m.pg.DB.QueryRowContext(t.Context(), `SELECT source,source_digest FROM diagnostic_candidate_observations_v2
WHERE task_id=$1 AND run_ref=$2 AND attempt_ref='attempt-12'`, taskID, passiveRunRef).Scan(&savedRaw, &savedDigest); err != nil {
		t.Fatal(err)
	}
	var changedRow candidateverify.StoredObservationV2
	if err := json.Unmarshal(savedRaw, &changedRow); err != nil {
		t.Fatal(err)
	}
	changedRow.EvidenceCandidateID = sameCallID
	changedRaw, err := json.Marshal(changedRow)
	if err != nil {
		t.Fatal(err)
	}
	changedSum := sha256.Sum256(changedRaw)
	setObservation := func(raw []byte, digest string) {
		t.Helper()
		if _, err := s.m.pg.DB.ExecContext(context.Background(), `UPDATE diagnostic_candidate_observations_v2 SET source=$3::jsonb,source_digest=$4
WHERE task_id=$1 AND run_ref=$2 AND attempt_ref='attempt-12'`, taskID, passiveRunRef, raw, digest); err != nil {
			t.Fatal(err)
		}
	}
	setObservation(changedRaw, hex.EncodeToString(changedSum[:]))
	t.Cleanup(func() { setObservation(savedRaw, savedDigest) })
	if _, _, err := ReadCandidateAccessObservation(t.Context(), s.m.pg.DB, taskID, functionID); err == nil {
		t.Fatal("종료 기록과 다른 후보 결속 행을 상세 조회가 받음")
	}
	changedReport, err := loadDiagnosticReport(t.Context(), s.m.pg, taskID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range changedReport.Entries {
		if e.OriginalRequest != "" {
			t.Fatalf("종료 기록과 다른 행이 보고서 원본 요청에 쓰임: %s %q", e.ID, e.OriginalRequest)
		}
	}
	setObservation(savedRaw, savedDigest)
	// 후속 검토(ReadCandidateAccessObservation)와 같은 규칙이어야 하는 두 경우.
	// (가) 고른 관찰이 결속된 후보가 지금 규칙으로는 객체 수준이 아니다(종류 판정 규칙이 바뀐 뒤 옛 회차를 읽을 때): 원본을 붙이지 않는다.
	// 저장된 유형만 바꿔 만들고, 아래 손상 검사가 짝 원본을 다시 쓰도록 확인 뒤 되돌린다.
	// (나) 다른 회차의 유효한 후보가 이 회차 관찰과 같은 호출 참조를 가진다: 이 회차 관찰을 원본으로 받지 않는다.
	const objectClass, otherClass = "IDOR/BOLA (Broken Object Level Authorization)", "information_disclosure"
	setPairClass := func(class string) {
		t.Helper()
		if _, err := s.m.pg.DB.ExecContext(t.Context(), `UPDATE exploration_nodes SET payload=jsonb_set(payload, '{diagnostic_candidate_v1,vulnclass}', to_jsonb($2::text)) WHERE id=$1`, pairID, class); err != nil {
			t.Fatal(err)
		}
	}
	setPairClass(otherClass)
	otherRunID, _ := storeMultiRequestCandidateInRun(t, s, taskID, 0, "synthetic-other-run", "call-single", "security_misconfiguration", singlePath, paths, []e2proxy.HTTPObservation{
		{Sequence: 60, AttemptRef: "attempt-60", Method: "GET", StatusCode: 200, RequestURLDigest: singleURL},
	})
	changed, err := loadDiagnosticReport(t.Context(), s.m.pg, taskID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	changedWant := map[string][2]string{
		fmt.Sprintf("candidate-%d", pairID):     {"GET " + bookPath, ""},
		fmt.Sprintf("candidate-%d", otherRunID): {"GET " + singlePath, ""},
		fmt.Sprintf("candidate-%d", singleID):   {"", "GET " + singlePath},
	}
	for _, e := range changed.Entries {
		if w, ok := changedWant[e.ID]; ok {
			if g := [2]string{e.ClaimedRequest, e.OriginalRequest}; g != w {
				t.Errorf("%s: 주장·원본 요청 = %q, 기대 %q", e.ID, g, w)
			}
			delete(changedWant, e.ID)
		}
	}
	if len(changedWant) != 0 {
		t.Fatalf("보고서에 없는 후보 항목: %v", changedWant)
	}
	setPairClass(objectClass)
	// 저장 관찰 수가 종료 기록과 다르면(손상) 보고서는 그대로 나오고 원본 관찰 요청만 비운다. 주장 칸은 후보 기록이라 남는다.
	if _, err := s.m.pg.DB.ExecContext(t.Context(), `DELETE FROM diagnostic_candidate_observations_v2 WHERE task_id=$1 AND call_ref='call-single'`, taskID); err != nil {
		t.Fatal(err)
	}
	damaged, err := loadDiagnosticReport(t.Context(), s.m.pg, taskID, time.Now())
	if err != nil {
		t.Fatalf("저장 관찰이 모자랄 때 보고서가 막힘: %v", err)
	}
	for _, e := range damaged.Entries {
		if e.OriginalRequest != "" {
			t.Errorf("저장 관찰 수가 맞지 않는데 %s에 원본 관찰 요청 %q", e.ID, e.OriginalRequest)
		}
		if e.ID == fmt.Sprintf("candidate-%d", pairID) && e.ClaimedRequest != "GET "+bookPath {
			t.Errorf("주장 요청이 사라짐: %q", e.ClaimedRequest)
		}
	}
}
