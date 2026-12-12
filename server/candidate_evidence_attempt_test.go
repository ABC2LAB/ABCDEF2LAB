package server

import (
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
)

// storeMultiRequestCandidate는 요청이 여러 건인 Bash 호출을 근거로 한 후보를 실제 저장소에 넣고 그 호출의 신뢰 결과를 돌려준다.
// intent가 0이면 새 intent를 만들고, 아니면 그 intent의 같은 호출을 근거로 한 후보를 하나 더 낸다.
// claimPath가 있으면 후보의 주장 자원을 GET claimPath로 적는다. paths는 URL digest마다의 실제 경로(E② 관찰의 request_path)다.
func storeMultiRequestCandidate(t *testing.T, s *Server, taskID, intent int64, callRef, vulnClass, claimPath string, paths map[string]string, observations []e2proxy.HTTPObservation) (int64, e2runner.TrustedResult) {
	t.Helper()
	return storeMultiRequestCandidateInRun(t, s, taskID, intent, passiveRunRef, callRef, vulnClass, claimPath, paths, observations)
}

// storeMultiRequestCandidateInRun은 storeMultiRequestCandidate와 같고 후보·근거·저장 울타리의 회차만 runRef로 둔다.
func storeMultiRequestCandidateInRun(t *testing.T, s *Server, taskID, intent int64, runRef, callRef, vulnClass, claimPath string, paths map[string]string, observations []e2proxy.HTTPObservation) (int64, e2runner.TrustedResult) {
	t.Helper()
	return storeMultiRequestCandidateKind(t, s, taskID, intent, runRef, "", callRef, vulnClass, claimPath, paths, observations)
}

// storeMultiRequestCandidateKind는 storeMultiRequestCandidateInRun과 같고 후보 도구의 종류 칸(access_kind)을 kind로 둔다(빈 값은 칸 없음).
func storeMultiRequestCandidateKind(t *testing.T, s *Server, taskID, intent int64, runRef, kind, callRef, vulnClass, claimPath string, paths map[string]string, observations []e2proxy.HTTPObservation) (int64, e2runner.TrustedResult) {
	return storeMultiRequestCandidateKindWithAttempt(t, s, taskID, intent, runRef, kind, callRef, vulnClass, claimPath, "", paths, observations)
}

func storeMultiRequestCandidateKindWithAttempt(t *testing.T, s *Server, taskID, intent int64, runRef, kind, callRef, vulnClass, claimPath, claimedAttemptRef string, paths map[string]string, observations []e2proxy.HTTPObservation) (int64, e2runner.TrustedResult) {
	t.Helper()
	task := s.m.ResolveTask(fmt.Sprint(taskID))
	if intent == 0 {
		created, err := task.Store.AddIntent(map[string]any{"description": "synthetic multi-request call"}, 5, nil, "test")
		if err != nil {
			t.Fatal(err)
		}
		intent = created
	}
	for i := range observations {
		o := &observations[i]
		o.Endpoint, o.RuleRef, o.Decision, o.RequestAuthContext = "/books/{id}", "approved-rule", "allowed", "authorization"
		o.ResponseComplete, o.ForwardAttempted, o.AuditComplete, o.ObservedAt = true, true, true, time.Now().UTC()
		o.RequestPath = paths[o.RequestURLDigest]
	}
	raw, err := json.Marshal(map[string]any{"trusted": map[string]any{"classification": "completed", "final": true, "output_truncated": false,
		"execution": map[string]any{"scope": map[string]string{"TaskRef": fmt.Sprint(taskID), "RunRef": runRef}, "intent_id": intent, "policy_revision": "synthetic-policy", "header_mode": "preserve"},
		"call":      map[string]any{"call_ref": callRef, "intent_id": intent, "final": true, "audit_complete": true, "observations": observations},
	}})
	if err != nil {
		t.Fatal(err)
	}
	c := db.DiagnosticCandidate{TaskID: taskID, IntentID: intent, RunRef: runRef, CallRef: callRef, VulnClass: vulnClass, Name: "합성 후보 " + callRef, Summary: "모델 주장",
		Classification: "completed", Verification: "manual_review_required", EvidenceVersion: 1, Evidence: string(raw), EvidenceDigest: db.DiagnosticEvidenceDigest(string(raw)),
		ObservedAt: time.Now().UTC(), AccessKind: kind}
	if claimPath != "" {
		c.ClaimedMethod, c.ClaimedPath = "GET", claimPath
	}
	c.ClaimedAttemptRef = claimedAttemptRef
	var envelope struct {
		Trusted e2runner.TrustedResult `json:"trusted"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatal(err)
	}
	scope, err := json.Marshal(envelope.Trusted.Execution.Scope)
	if err != nil {
		t.Fatal(err)
	}
	id, err := task.Store.RecordDiagnosticCandidateWithFence(t.Context(), c, func() (db.DiagnosticCandidateSaveFence, error) {
		return db.DiagnosticCandidateSaveFence{AttemptHighWater: 1, TaskRef: fmt.Sprint(taskID), RunRef: runRef, ScopeDigest: db.DiagnosticEvidenceDigest(string(scope)), PolicyRevision: "synthetic-policy"}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	trusted := envelope.Trusted
	trusted.ProcessDrained, trusted.ProxyDrained, trusted.Execution.AuditComplete = true, true, true
	return id, trusted
}

// 회차 마감 저장과 정책 조회가 세션 없는 지목의 별도 표시를 유효한 후보 원본으로 받아야 한다.
func TestCandidateAnonymousClaimOriginalForPolicyPostgres(t *testing.T) {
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
	bookURL := strings.Repeat("3", 64)
	const bookPath = "/books/v1/quartz-atlas"
	id, call := storeMultiRequestCandidateKindWithAttempt(t, s, taskID, 0, passiveRunRef, db.CandidateAccessKindObject,
		"call-anonymous-book", "IDOR/BOLA", bookPath, "attempt-anonymous", map[string]string{bookURL: bookPath}, []e2proxy.HTTPObservation{
			{Sequence: 1, AttemptRef: "attempt-owner", Method: "GET", StatusCode: 200, RequestAccountRef: accountA, RequestURLDigest: bookURL},
			{Sequence: 2, AttemptRef: "attempt-cross", Method: "GET", StatusCode: 200, RequestAccountRef: accountB, RequestURLDigest: bookURL, URLValueAccountRefs: []string{accountA}},
			{Sequence: 3, AttemptRef: "attempt-anonymous", Method: "GET", StatusCode: 200, RequestURLDigest: bookURL},
		})
	state := requestApprovalRunState{RunRef: passiveRunRef, Phase: "closed", Outcome: "completed", DrainComplete: true}
	supervisor := &FirstDiagnosisSupervisor{}
	if err := supervisor.saveRunRecord(t.Context(), s.m.pg.DB, taskID, state, nil, nil, []e2runner.TrustedResult{call}); err != nil {
		t.Fatal(err)
	}
	got, found, err := ReadCandidateAccessObservation(t.Context(), s.m.pg.DB, taskID, id)
	if err != nil || !found || !got.RunCompleted || got.Original == nil ||
		got.Original.Source.Observation.AttemptRef != "attempt-cross" ||
		got.Original.EvidencePick != candidateverify.EvidencePickAnonymousClaimPair || got.Original.EvidenceCandidateID != id {
		t.Fatalf("정책 조회 원본: found=%v err=%v got=%+v", found, err, got)
	}
	data, err := loadDiagnosticReport(t.Context(), s.m.pg, taskID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range data.Entries {
		if e.ID == fmt.Sprintf("candidate-%d", id) {
			if e.OriginalRequest != "GET "+bookPath || !strings.Contains(e.OriginalPickReason, "세션 없는 시도를 지목한 후보라 같은 호출의 교차 계정 짝") {
				t.Fatalf("보고서 원본 선택 근거: %+v", e)
			}
			return
		}
	}
	t.Fatal("보고서에 후보 항목이 없음")
}

// 12/7 체인(d15dae17) VAmPI 책 BOLA 후보 45·19의 호출 모양(합성)을 실제 저장소·회차 마감·원본 관찰 읽기로 돌린다. 요청이 여러 건인
// 호출은 회차 마감이 저장하지 않아 후속 검토가 observation_unavailable이었다(#1064 새 흐름에서 생긴 구멍). 이제 객체 수준 후보는
// E② 짝 기록의 B 쪽 요청이 원본 관찰로 저장된다. 짝이 없으면 주장 자원과 같은 귀속 2xx 요청이 저장된다(2026-12-09, 소유는
// 후속 검토가 확인). 주장이 없거나 그 밖 유형이면 원본이 없다. 같은 주장의 객체 수준 후보 둘은 첫 후보만 원본을 받는다.
// 기능 수준 후보는 주장과 같은 귀속 2xx 요청이 원본이다(12/9 체인 crAPI 후보 97 모양, 역할 정책은 후속 검토가 확인).
func TestCandidateEvidenceAttemptStoredAtRunClosePostgres(t *testing.T) {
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
	loginURL, listURL, bookURL, meURL := strings.Repeat("1", 64), strings.Repeat("2", 64), strings.Repeat("3", 64), strings.Repeat("4", 64)
	sharedURL, otherURL, adminURL := strings.Repeat("5", 64), strings.Repeat("6", 64), strings.Repeat("7", 64)
	const bookPath, sharedPath, otherPath, adminPath = "/books/v1/quartz-atlas", "/books/v1/shared-book", "/books/v1/other-book", "/admin/reports"
	paths := map[string]string{loginURL: "/users/v1/login", listURL: "/books/v1", bookURL: bookPath, meURL: "/me", sharedURL: sharedPath, otherURL: otherPath, adminURL: adminPath}
	login := &e2proxy.LoginAttemptObservation{}
	// 후보 45 모양: A 로그인 → A 책 생성 → A 조회 → B 로그인 → B 조회(값이 A 트래픽에서 먼저 나옴).
	pairID, pairCall := storeMultiRequestCandidate(t, s, taskID, 0, "call-book-45", "IDOR/BOLA (Broken Object Level Authorization)", bookPath, paths, []e2proxy.HTTPObservation{
		{Sequence: 123, AttemptRef: "attempt-123", Method: "POST", StatusCode: 200, RequestURLDigest: loginURL, LoginAttempt: login},
		{Sequence: 124, AttemptRef: "attempt-124", Method: "POST", StatusCode: 200, RequestAccountRef: accountA, RequestURLDigest: listURL},
		{Sequence: 125, AttemptRef: "attempt-125", Method: "GET", StatusCode: 200, RequestAccountRef: accountA, RequestURLDigest: bookURL},
		{Sequence: 127, AttemptRef: "attempt-127", Method: "POST", StatusCode: 200, RequestURLDigest: loginURL, LoginAttempt: login},
		{Sequence: 128, AttemptRef: "attempt-128", Method: "GET", StatusCode: 200, RequestAccountRef: accountB, RequestURLDigest: bookURL, URLValueAccountRefs: []string{accountA}},
	})
	// 같은 호출을 근거로 낸 그 밖 유형 후보: 짝으로 고른 관찰을 물려받지 않는다.
	sameCallID, _ := storeMultiRequestCandidate(t, s, taskID, pairCall.Call.IntentID, "call-book-45", "information_disclosure", bookPath, paths, pairCall.Call.Observations)
	// 같은 호출의 기능 후보는 객체 후보와 따로 자기 주장 요청을 고른다(작업 73 D5: 저장 관찰은 후보당 하나). 같은 책 조회를
	// 주장했으므로 주장과 같은 귀속 2xx 가운데 가장 앞 시도(A 조회 125)이고, 객체 후보의 짝 관찰(B 조회 128)과 다른 행이다.
	sharedFunctionID, _ := storeMultiRequestCandidateKind(t, s, taskID, pairCall.Call.IntentID, passiveRunRef, db.CandidateAccessKindFunction,
		"call-book-45", "BFLA (Broken Function Level Authorization)", bookPath, paths, pairCall.Call.Observations)
	// 후보 19 모양: A의 생성·조회에 계정 귀속이 없어 E② 짝 기록이 없다. 주장한 책 조회를 B가 2xx로 받은 요청을 고른다.
	noPairID, noPairCall := storeMultiRequestCandidate(t, s, taskID, 0, "call-book-19", "IDOR/BOLA (Broken Object Level Authorization)", bookPath, paths, []e2proxy.HTTPObservation{
		{Sequence: 39, AttemptRef: "attempt-39", Method: "POST", StatusCode: 200, RequestURLDigest: loginURL, LoginAttempt: login},
		{Sequence: 41, AttemptRef: "attempt-41", Method: "POST", StatusCode: 200, RequestURLDigest: listURL},
		{Sequence: 42, AttemptRef: "attempt-42", Method: "GET", StatusCode: 200, RequestURLDigest: bookURL},
		{Sequence: 44, AttemptRef: "attempt-44", Method: "GET", StatusCode: 200, RequestAccountRef: accountB, RequestURLDigest: bookURL},
		{Sequence: 45, AttemptRef: "attempt-45", Method: "GET", StatusCode: 401, RequestURLDigest: bookURL},
	})
	// 같은 호출에서 같은 주장을 낸 객체 수준 후보가 둘이면 가장 작은 ID에만 원본을 저장한다.
	sharedFirstID, sharedCall := storeMultiRequestCandidate(t, s, taskID, 0, "call-book-shared", "IDOR/BOLA (Broken Object Level Authorization)", sharedPath, paths, []e2proxy.HTTPObservation{
		{Sequence: 80, AttemptRef: "attempt-80", Method: "GET", StatusCode: 200, RequestAccountRef: accountA, RequestURLDigest: sharedURL},
		{Sequence: 81, AttemptRef: "attempt-81", Method: "GET", StatusCode: 200, RequestAccountRef: accountB, RequestURLDigest: sharedURL, URLValueAccountRefs: []string{accountA}},
	})
	sharedSecondID, _ := storeMultiRequestCandidate(t, s, taskID, sharedCall.Call.IntentID, "call-book-shared", "BOLA — 다른 주장", sharedPath, paths, sharedCall.Call.Observations)
	// 한 호출이 자원 X·Y를 읽었고 짝은 X에만 있는데 유일한 후보가 Y를 말한다: X의 관찰을 붙이지 않는다(#1155 이동찬 P1). Y는
	// 짝이 없으니 Y 자기 요청(A 조회, 앞 시도)을 주장 요청으로 고른다.
	wrongResourceID, wrongResourceCall := storeMultiRequestCandidate(t, s, taskID, 0, "call-two-resources", "IDOR/BOLA (Broken Object Level Authorization)", otherPath, paths, []e2proxy.HTTPObservation{
		{Sequence: 90, AttemptRef: "attempt-90", Method: "GET", StatusCode: 200, RequestAccountRef: accountA, RequestURLDigest: sharedURL},
		{Sequence: 91, AttemptRef: "attempt-91", Method: "GET", StatusCode: 200, RequestAccountRef: accountB, RequestURLDigest: sharedURL, URLValueAccountRefs: []string{accountA}},
		{Sequence: 92, AttemptRef: "attempt-92", Method: "GET", StatusCode: 200, RequestAccountRef: accountA, RequestURLDigest: otherURL},
		{Sequence: 93, AttemptRef: "attempt-93", Method: "GET", StatusCode: 200, RequestAccountRef: accountB, RequestURLDigest: otherURL},
	})
	// 주장 자원을 적지 않은 객체 수준 후보: 짝이 있어도 저장하지 않는다.
	unclaimedID, unclaimedCall := storeMultiRequestCandidate(t, s, taskID, 0, "call-unclaimed", "IDOR/BOLA (Broken Object Level Authorization)", "", paths, []e2proxy.HTTPObservation{
		{Sequence: 95, AttemptRef: "attempt-95", Method: "GET", StatusCode: 200, RequestAccountRef: accountA, RequestURLDigest: otherURL},
		{Sequence: 96, AttemptRef: "attempt-96", Method: "GET", StatusCode: 200, RequestAccountRef: accountB, RequestURLDigest: otherURL, URLValueAccountRefs: []string{accountA}},
	})
	// 그 밖 유형 후보의 요청 여러 건 호출은 지금처럼 저장하지 않는다.
	otherID, otherCall := storeMultiRequestCandidate(t, s, taskID, 0, "call-sqli", "sql_injection", "/books/v1", paths, []e2proxy.HTTPObservation{
		{Sequence: 60, AttemptRef: "attempt-60", Method: "GET", StatusCode: 200, RequestAccountRef: accountA, RequestURLDigest: meURL},
		{Sequence: 61, AttemptRef: "attempt-61", Method: "GET", StatusCode: 500, RequestAccountRef: accountA, RequestURLDigest: listURL},
	})
	// crAPI 후보 49 모양(합성): 종류 칸은 객체 수준인데 그 호출은 로그인과 GET뿐이고 질의 값도 다른 계정 값도 없다. 근거 시도를
	// 못 고른 까닭이 '다른 계정 객체를 가리킨 요청 없음'으로 회차 끝 기록에 남는다(사용자 결정 2026-12-09).
	noReferenceID, noReferenceCall := storeMultiRequestCandidateKind(t, s, taskID, 0, passiveRunRef, db.CandidateAccessKindObject, "call-no-reference",
		"인증 토큰 서명 미검증", "/me", paths, []e2proxy.HTTPObservation{
			{Sequence: 70, AttemptRef: "attempt-70", Method: "POST", StatusCode: 200, RequestURLDigest: loginURL, LoginAttempt: login},
			{Sequence: 71, AttemptRef: "attempt-71", Method: "GET", StatusCode: 200, RequestAccountRef: accountB, RequestURLDigest: meURL},
			{Sequence: 72, AttemptRef: "attempt-72", Method: "GET", StatusCode: 200, RequestURLDigest: meURL},
		})
	// crAPI 후보 97·99 모양(합성): 기능 수준 후보가 로그인 뒤 여러 조회를 한 호출을 근거로 낸다. 같은 관리자 기능을 세션 없이도
	// 불렀지만(귀속 없음) 일반 회원 B의 귀속 200 요청이 주장과 같아 그 시도가 원본이다(역할 정책은 후속 검토가 확인).
	functionID, functionCall := storeMultiRequestCandidateKind(t, s, taskID, 0, passiveRunRef, db.CandidateAccessKindFunction, "call-admin-report",
		"BFLA (Broken Function Level Authorization)", adminPath, paths, []e2proxy.HTTPObservation{
			{Sequence: 100, AttemptRef: "attempt-100", Method: "POST", StatusCode: 200, RequestURLDigest: loginURL, LoginAttempt: login},
			{Sequence: 101, AttemptRef: "attempt-101", Method: "GET", StatusCode: 200, RequestURLDigest: adminURL},
			{Sequence: 102, AttemptRef: "attempt-102", Method: "GET", StatusCode: 200, RequestAccountRef: accountB, RequestURLDigest: meURL},
			{Sequence: 103, AttemptRef: "attempt-103", Method: "GET", StatusCode: 200, RequestAccountRef: accountB, RequestURLDigest: adminURL},
		})
	// crAPI 후보 106 모양(합성): 주장한 기능 요청이 404뿐이라 그 기능을 불러 성공한 관찰이 없다. 지금처럼 원본이 없다.
	functionFailedID, functionFailedCall := storeMultiRequestCandidateKind(t, s, taskID, 0, passiveRunRef, db.CandidateAccessKindFunction, "call-admin-missing",
		"BFLA (Broken Function Level Authorization)", adminPath, paths, []e2proxy.HTTPObservation{
			{Sequence: 110, AttemptRef: "attempt-110", Method: "POST", StatusCode: 200, RequestURLDigest: loginURL, LoginAttempt: login},
			{Sequence: 111, AttemptRef: "attempt-111", Method: "GET", StatusCode: 404, RequestAccountRef: accountB, RequestURLDigest: adminURL},
		})
	// crAPI 후보 47 모양(합성): 기능 수준 후보가 주장한 기능 요청이 그 호출에 없다(로그인과 다른 조회뿐). 원본이 없고 까닭은
	// '주장 요청 없음'이다.
	functionAbsentID, functionAbsentCall := storeMultiRequestCandidateKind(t, s, taskID, 0, passiveRunRef, db.CandidateAccessKindFunction, "call-admin-absent",
		"BFLA (Broken Function Level Authorization)", adminPath, paths, []e2proxy.HTTPObservation{
			{Sequence: 115, AttemptRef: "attempt-115", Method: "POST", StatusCode: 200, RequestURLDigest: loginURL, LoginAttempt: login},
			{Sequence: 116, AttemptRef: "attempt-116", Method: "GET", StatusCode: 200, RequestAccountRef: accountB, RequestURLDigest: meURL},
		})
	// 그 밖 까닭(작업 73 A3, 합성): 객체 수준 후보의 주장 요청이 서버 오류뿐(응답 실패), 주장 요청이 그 호출에 없음, 기능 수준
	// 후보의 주장 요청이 세션 없이만 성공(계정 귀속 없음). 쓰기 요청을 하나 섞어 '다른 계정 참조 없음'이 먼저 붙지 않게 한다.
	objectFailedID, objectFailedCall := storeMultiRequestCandidate(t, s, taskID, 0, "call-object-failed", "IDOR/BOLA (Broken Object Level Authorization)", otherPath, paths, []e2proxy.HTTPObservation{
		{Sequence: 130, AttemptRef: "attempt-130", Method: "POST", StatusCode: 201, RequestAccountRef: accountA, RequestURLDigest: listURL},
		{Sequence: 131, AttemptRef: "attempt-131", Method: "GET", StatusCode: 502, RequestAccountRef: accountB, RequestURLDigest: otherURL},
	})
	objectAbsentID, objectAbsentCall := storeMultiRequestCandidate(t, s, taskID, 0, "call-object-absent", "IDOR/BOLA (Broken Object Level Authorization)", otherPath, paths, []e2proxy.HTTPObservation{
		{Sequence: 135, AttemptRef: "attempt-135", Method: "POST", StatusCode: 201, RequestAccountRef: accountA, RequestURLDigest: listURL},
		{Sequence: 136, AttemptRef: "attempt-136", Method: "GET", StatusCode: 200, RequestAccountRef: accountB, RequestURLDigest: meURL},
	})
	functionUnattributedID, functionUnattributedCall := storeMultiRequestCandidateKind(t, s, taskID, 0, passiveRunRef, db.CandidateAccessKindFunction, "call-admin-unattributed",
		"BFLA (Broken Function Level Authorization)", adminPath, paths, []e2proxy.HTTPObservation{
			{Sequence: 140, AttemptRef: "attempt-140", Method: "POST", StatusCode: 200, RequestURLDigest: loginURL, LoginAttempt: login},
			{Sequence: 141, AttemptRef: "attempt-141", Method: "GET", StatusCode: 200, RequestURLDigest: adminURL},
			{Sequence: 142, AttemptRef: "attempt-142", Method: "GET", StatusCode: 200, RequestAccountRef: accountB, RequestURLDigest: meURL},
		})

	state := requestApprovalRunState{RunRef: passiveRunRef, Phase: "closed", Outcome: "completed", DrainComplete: true}
	// 시험 대상의 선언 객체 조회 틀(책 하나 조회): 짝 없는 책 경로 주장만 주장 요청으로 고른다(/me 등 틀 밖 주장은 고르지 않음).
	// 회차 시작 때 감독자가 받은 틀을 회차 마감이 쓰는 경로 그대로 거친다.
	supervisor := &FirstDiagnosisSupervisor{}
	if err := supervisor.SetDeclaredObjectPaths([]string{"/books/v1/" + e3contract.IDPlaceholder}); err != nil {
		t.Fatal(err)
	}
	if err := supervisor.saveRunRecord(t.Context(), s.m.pg.DB, taskID, state, nil, nil,
		[]e2runner.TrustedResult{pairCall, noPairCall, sharedCall, wrongResourceCall, unclaimedCall, otherCall, noReferenceCall, functionCall, functionFailedCall, functionAbsentCall,
			objectFailedCall, objectAbsentCall, functionUnattributedCall}); err != nil {
		t.Fatal(err)
	}
	read := func(id int64) CandidateAccessObservation {
		t.Helper()
		got, found, err := ReadCandidateAccessObservation(t.Context(), s.m.pg.DB, taskID, id)
		if err != nil || !found || !got.RunCompleted {
			t.Fatalf("후보 %d 읽기: found=%v completed=%v err=%v", id, found, got.RunCompleted, err)
		}
		return got
	}
	original := func(id int64) *candidateverify.StoredObservationV2 {
		t.Helper()
		return read(id).Original
	}
	// '다른 계정 참조 없음'은 후보 49 모양에만 붙는다. 짝·본문 가능 요청이 있는 호출, 그 밖 유형, 근거를 고른 후보에는 붙지 않는다.
	if got := read(noReferenceID); got.Original != nil || !got.CrossAccountReferenceAbsent {
		t.Fatalf("후보 49 모양: 원본 %+v, 다른 계정 참조 없음 %v", got.Original, got.CrossAccountReferenceAbsent)
	}
	for name, id := range map[string]int64{"pair": pairID, "same call other type": sameCallID, "no pair (unattributed POST)": noPairID,
		"two object candidates": sharedFirstID, "wrong resource": wrongResourceID, "unclaimed": unclaimedID, "other type": otherID,
		"function level": functionID, "function level failed": functionFailedID, "function level absent": functionAbsentID} {
		if read(id).CrossAccountReferenceAbsent {
			t.Errorf("%s: 다른 계정 참조 없음이 붙음", name)
		}
	}
	// 기능 수준 후보의 '주장 요청' 까닭은 후보 106 모양(404뿐)에 unsuccessful, 후보 47 모양(주장 요청 없음)에 absent로만 붙는다.
	// 원본을 고른 기능 수준 후보, 객체 수준·그 밖 유형 후보에는 붙지 않는다.
	if got := read(functionFailedID); got.Original != nil || got.FunctionClaimUnavailable != candidateverify.FunctionClaimUnsuccessful {
		t.Fatalf("후보 106 모양: 원본 %+v, 까닭 %q", got.Original, got.FunctionClaimUnavailable)
	}
	if got := read(functionAbsentID); got.Original != nil || got.FunctionClaimUnavailable != candidateverify.FunctionClaimAbsent {
		t.Fatalf("후보 47 모양: 원본 %+v, 까닭 %q", got.Original, got.FunctionClaimUnavailable)
	}
	for name, id := range map[string]int64{"pair": pairID, "same call other type": sameCallID, "no pair (unattributed POST)": noPairID,
		"two object candidates": sharedFirstID, "wrong resource": wrongResourceID, "unclaimed": unclaimedID, "other type": otherID,
		"no cross reference": noReferenceID, "function level picked": functionID} {
		if got := read(id).FunctionClaimUnavailable; got != "" {
			t.Errorf("%s: 주장 요청 까닭 %q가 붙음", name, got)
		}
	}
	if o := original(pairID); o == nil || o.Source.Observation.AttemptRef != "attempt-128" || o.EvidencePick != candidateverify.EvidencePickPair || o.EvidenceCandidateID != pairID ||
		o.Source.Observation.RequestAccountRef != accountB {
		t.Fatalf("짝이 있는 객체 수준 후보의 원본 관찰이 B 조회가 아님: %+v", o)
	}
	if o := original(sameCallID); o != nil {
		t.Fatalf("그 밖 유형 후보가 같은 호출의 짝 관찰을 받음: %+v", o)
	}
	if o := original(sharedFunctionID); o == nil || o.Source.Observation.AttemptRef != "attempt-125" || o.EvidencePick != candidateverify.EvidencePickFunctionClaim ||
		o.EvidenceCandidateID != sharedFunctionID || o.Source.CallRef != "call-book-45" {
		t.Fatalf("객체 후보와 같은 호출의 기능 후보가 자기 관찰을 받지 못함: %+v", o)
	}
	if o := original(sharedFirstID); o == nil || o.Source.Observation.AttemptRef != "attempt-81" || o.EvidencePick != candidateverify.EvidencePickPair || o.EvidenceCandidateID != sharedFirstID {
		t.Fatalf("같은 주장 첫 후보의 원본 관찰이 B 조회가 아님: %+v", o)
	}
	if o := original(sharedSecondID); o != nil {
		t.Fatalf("같은 주장 두 번째 후보에 원본 관찰이 생김: %+v", o)
	}
	if o := original(wrongResourceID); o == nil || o.Source.Observation.AttemptRef != "attempt-92" || o.EvidencePick != candidateverify.EvidencePickClaim ||
		o.EvidenceCandidateID != wrongResourceID {
		t.Fatalf("Y를 말하는 후보의 원본이 Y 자기 요청이 아님(X 짝 관찰이 붙으면 안 됨): %+v", o)
	}
	if o := original(unclaimedID); o != nil {
		t.Fatalf("주장 자원 없는 후보에 원본 관찰이 생김: %+v", o)
	}
	if o := original(noPairID); o == nil || o.Source.Observation.AttemptRef != "attempt-44" || o.EvidencePick != candidateverify.EvidencePickClaim ||
		o.EvidenceCandidateID != noPairID || o.Source.Observation.RequestAccountRef != accountB {
		t.Fatalf("짝 기록 없는 객체 수준 후보의 원본이 주장한 B 조회가 아님: %+v", o)
	}
	if o := original(otherID); o != nil {
		t.Fatalf("그 밖 유형 후보에 원본 관찰이 생김: %+v", o)
	}
	if o := original(functionID); o == nil || o.Source.Observation.AttemptRef != "attempt-103" || o.EvidencePick != candidateverify.EvidencePickFunctionClaim ||
		o.EvidenceCandidateID != functionID || o.Source.Observation.RequestAccountRef != accountB {
		t.Fatalf("기능 수준 후보의 원본이 주장한 B 기능 요청이 아님: %+v", o)
	}
	if o := original(functionFailedID); o != nil {
		t.Fatalf("주장 기능 요청이 성공하지 않은 기능 수준 후보에 원본 관찰이 생김: %+v", o)
	}
	var count int
	if err := s.m.pg.DB.QueryRowContext(t.Context(), `SELECT count(*) FROM diagnostic_candidate_observations_v2 WHERE task_id=$1`, taskID).Scan(&count); err != nil || count != 6 {
		t.Fatalf("저장 관찰 수=%d err=%v, 기대 6(짝으로 고른 B 조회 둘, 같은 호출 기능 후보의 A 조회, 주장 요청 둘, 기능 수준 주장 요청)", count, err)
	}
	// 기록 손상: '다른 계정 참조 없음' 칸은 정한 값 하나로, 근거를 기다리는 후보 행에만 붙는다. 어긋나면 회차 기록을 믿지 않는다.
	var saved []byte
	if err := s.m.pg.DB.QueryRowContext(t.Context(), `SELECT payload FROM exploration_nodes WHERE exploration_id=(SELECT exploration_id FROM tasks WHERE id=$1) AND origin=$2`,
		taskID, diagnosisRunOrigin).Scan(&saved); err != nil {
		t.Fatal(err)
	}
	write := func(payload []byte) {
		t.Helper()
		if _, err := s.m.pg.DB.ExecContext(t.Context(), `UPDATE exploration_nodes SET payload=$3::jsonb WHERE exploration_id=(SELECT exploration_id FROM tasks WHERE id=$1) AND origin=$2`,
			taskID, diagnosisRunOrigin, string(payload)); err != nil {
			t.Fatal(err)
		}
	}
	// editRow는 저장된 회차 기록에서 후보 id의 평가 행을 고친 기록을 쓴다.
	editRow := func(name string, id int64, edit func(row map[string]any)) {
		t.Helper()
		var payload map[string]any
		if err := json.Unmarshal(saved, &payload); err != nil {
			t.Fatal(err)
		}
		edited := false
		for _, raw := range payload["verification"].(map[string]any)["candidates"].([]any) {
			if row := raw.(map[string]any); row["candidate_id"].(float64) == float64(id) {
				edit(row)
				edited = true
			}
		}
		raw, err := json.Marshal(payload)
		if err != nil || !edited {
			t.Fatalf("%s: 기록을 고치지 못함 %v", name, err)
		}
		write(raw)
	}
	for name, edit := range map[string]func(row map[string]any){
		"unknown value":             func(row map[string]any) { row["cross_account_reference"] = "present" },
		"row not awaiting evidence": func(row map[string]any) { row["result"].(map[string]any)["reason"] = "run_not_completed" },
	} {
		editRow(name, noReferenceID, func(row map[string]any) {
			if row["cross_account_reference"] != "absent" {
				t.Fatalf("회차 기록의 후보 49 모양 행: %+v", row)
			}
			edit(row)
		})
		if _, _, err := ReadCandidateAccessObservation(t.Context(), s.m.pg.DB, taskID, noReferenceID); err == nil {
			t.Errorf("%s: 손상된 회차 기록을 받음", name)
		}
		write(saved)
	}
	// 기록과 후보가 어긋나면 까닭 기록을 쓰지 않는다: 근거 digest가 다른 행(그 후보의 근거가 아님), 고른 원본 관찰이 있는 후보.
	editRow("other evidence digest", noReferenceID, func(row map[string]any) { row["evidence_digest"] = strings.Repeat("e", 64) })
	if got := read(noReferenceID); got.CrossAccountReferenceAbsent {
		t.Error("근거 digest가 다른 평가 행의 까닭 기록을 씀")
	}
	write(saved)
	editRow("mark beside an original", pairID, func(row map[string]any) { row["cross_account_reference"] = "absent" })
	if got := read(pairID); got.Original == nil || got.CrossAccountReferenceAbsent {
		t.Errorf("원본 관찰이 있는 후보에 까닭 기록을 씀: 원본 %v, 없음 %v", got.Original != nil, got.CrossAccountReferenceAbsent)
	}
	write(saved)
	// 기록 손상: '주장 요청' 칸도 정한 값으로, 근거를 기다리는 후보 행에만, 다른 계정 참조 없음과 따로 붙는다.
	for name, edit := range map[string]func(row map[string]any){
		"function claim unknown value":     func(row map[string]any) { row["function_claim"] = "maybe" },
		"function claim not awaiting":      func(row map[string]any) { row["result"].(map[string]any)["reason"] = "run_not_completed" },
		"function claim beside cross mark": func(row map[string]any) { row["cross_account_reference"] = "absent" },
	} {
		editRow(name, functionFailedID, func(row map[string]any) {
			if row["function_claim"] != candidateverify.FunctionClaimUnsuccessful {
				t.Fatalf("회차 기록의 후보 106 모양 행: %+v", row)
			}
			edit(row)
		})
		if _, _, err := ReadCandidateAccessObservation(t.Context(), s.m.pg.DB, taskID, functionFailedID); err == nil {
			t.Errorf("%s: 손상된 회차 기록을 받음", name)
		}
		write(saved)
	}
	editRow("function claim beside an original", functionID, func(row map[string]any) { row["function_claim"] = candidateverify.FunctionClaimAbsent })
	if got := read(functionID); got.Original == nil || got.FunctionClaimUnavailable != "" {
		t.Errorf("원본 관찰이 있는 기능 수준 후보에 까닭 기록을 씀: 원본 %v, 까닭 %q", got.Original != nil, got.FunctionClaimUnavailable)
	}
	write(saved)
	// 그 밖 까닭(작업 73 A3): 호출 공유·응답 실패·주장 요청 없음·계정 귀속 없음은 원본 없는 후보에 그 값으로만 붙는다. 원본을 고른
	// 후보, 앞 두 까닭이 붙은 후보, 주장이 없거나 접근통제가 아닌 후보에는 붙지 않는다. 호출 공유는 같은 요청을 고른 후보끼리뿐이다
	// (작업 73 D5): 객체 후보 옆 기능 후보는 자기 관찰을 받아 까닭이 없다.
	for name, tc := range map[string]struct {
		id   int64
		want string
	}{
		"two object candidates (first)":  {sharedFirstID, ""},
		"two object candidates (second)": {sharedSecondID, candidateverify.PreparationGapCallShared},
		"function beside picked object":  {sharedFunctionID, ""},
		"object claim server error":      {objectFailedID, candidateverify.PreparationGapResponseFailed},
		"object claim absent":            {objectAbsentID, candidateverify.PreparationGapClaimAbsent},
		"function claim without account": {functionUnattributedID, candidateverify.PreparationGapAccountUnattributed},
		"pair":                           {pairID, ""}, "same call other type": {sameCallID, ""}, "no pair (unattributed POST)": {noPairID, ""},
		"wrong resource": {wrongResourceID, ""}, "unclaimed": {unclaimedID, ""}, "other type": {otherID, ""},
		"no cross reference": {noReferenceID, ""}, "function level picked": {functionID, ""},
		"function level failed": {functionFailedID, ""}, "function level absent": {functionAbsentID, ""},
	} {
		got := read(tc.id)
		if got.PreparationGap != tc.want || tc.want != "" && (got.Original != nil || got.CrossAccountReferenceAbsent || got.FunctionClaimUnavailable != "") {
			t.Errorf("%s: 까닭 %q, want %q (원본 %v)", name, got.PreparationGap, tc.want, got.Original != nil)
		}
	}
	// 기록 손상: 그 밖 까닭 칸도 정한 값으로, 근거를 기다리는 후보 행에만, 앞 두 까닭과 따로 붙는다.
	for name, edit := range map[string]func(row map[string]any){
		"gap unknown value":         func(row map[string]any) { row["preparation_gap"] = "maybe" },
		"gap not awaiting":          func(row map[string]any) { row["result"].(map[string]any)["reason"] = "run_not_completed" },
		"gap beside cross mark":     func(row map[string]any) { row["cross_account_reference"] = "absent" },
		"gap beside function claim": func(row map[string]any) { row["function_claim"] = candidateverify.FunctionClaimAbsent },
	} {
		editRow(name, objectFailedID, func(row map[string]any) {
			if row["preparation_gap"] != candidateverify.PreparationGapResponseFailed {
				t.Fatalf("회차 기록의 응답 실패 행: %+v", row)
			}
			edit(row)
		})
		if _, _, err := ReadCandidateAccessObservation(t.Context(), s.m.pg.DB, taskID, objectFailedID); err == nil {
			t.Errorf("%s: 손상된 회차 기록을 받음", name)
		}
		write(saved)
	}
	editRow("gap beside an original", pairID, func(row map[string]any) { row["preparation_gap"] = candidateverify.PreparationGapCallShared })
	if got := read(pairID); got.Original == nil || got.PreparationGap != "" {
		t.Errorf("원본 관찰이 있는 후보에 그 밖 까닭을 씀: 원본 %v, 까닭 %q", got.Original != nil, got.PreparationGap)
	}
	write(saved)
}

// 회차가 '완료'여도 마감이 실패했으면 후보 평가는 run_not_completed다. 그 행에는 '다른 계정 참조 없음'을 붙이지 않는다 — 붙이면
// 읽는 쪽이 회차 기록 전체를 손상으로 본다.
func TestCrossAccountReferenceNotMarkedWhenClosureFailedPostgres(t *testing.T) {
	s, finding, _ := trafficEvidenceServer(t)
	stored, err := s.m.pg.GetFinding(finding.FindingID)
	if err != nil || stored.TaskID == nil {
		t.Fatal(err)
	}
	taskID := *stored.TaskID
	if err := saveDiagnosisSelectedVerificationPolicy(t.Context(), s.m.pg.DB, taskID, passiveRunRef); err != nil {
		t.Fatal(err)
	}
	accountB, meURL := strings.Repeat("b", 64), strings.Repeat("4", 64)
	id, call := storeMultiRequestCandidateKind(t, s, taskID, 0, passiveRunRef, db.CandidateAccessKindObject, "call-no-reference",
		"인증 토큰 서명 미검증", "/me", map[string]string{meURL: "/me"}, []e2proxy.HTTPObservation{
			{Sequence: 71, AttemptRef: "attempt-71", Method: "GET", StatusCode: 200, RequestAccountRef: accountB, RequestURLDigest: meURL},
			{Sequence: 72, AttemptRef: "attempt-72", Method: "GET", StatusCode: 200, RequestAccountRef: accountB, RequestURLDigest: meURL},
		})
	// 기능 수준 후보 106 모양(주장 요청 404뿐)도 마감 실패 회차에는 '주장 요청' 까닭을 붙이지 않는다.
	adminURL := strings.Repeat("7", 64)
	functionID, functionCall := storeMultiRequestCandidateKind(t, s, taskID, 0, passiveRunRef, db.CandidateAccessKindFunction, "call-admin-missing",
		"BFLA (Broken Function Level Authorization)", "/admin/reports", map[string]string{meURL: "/me", adminURL: "/admin/reports"}, []e2proxy.HTTPObservation{
			{Sequence: 110, AttemptRef: "attempt-110", Method: "GET", StatusCode: 200, RequestAccountRef: accountB, RequestURLDigest: meURL},
			{Sequence: 111, AttemptRef: "attempt-111", Method: "GET", StatusCode: 404, RequestAccountRef: accountB, RequestURLDigest: adminURL},
		})
	state := requestApprovalRunState{RunRef: passiveRunRef, Phase: "failed", Outcome: "completed", ClosureFailed: true}
	if err := saveDiagnosisRunRecordGoal(t.Context(), s.m.pg.DB, taskID, state, nil, nil, nil, []e2runner.TrustedResult{call, functionCall}); err != nil {
		t.Fatal(err)
	}
	got, found, err := ReadCandidateAccessObservation(t.Context(), s.m.pg.DB, taskID, id)
	if err != nil || !found || got.CrossAccountReferenceAbsent {
		t.Fatalf("마감 실패 회차: found=%v 없음=%v err=%v", found, got.CrossAccountReferenceAbsent, err)
	}
	got, found, err = ReadCandidateAccessObservation(t.Context(), s.m.pg.DB, taskID, functionID)
	if err != nil || !found || got.FunctionClaimUnavailable != "" {
		t.Fatalf("마감 실패 회차 기능 수준 후보: found=%v 까닭=%q err=%v", found, got.FunctionClaimUnavailable, err)
	}
}

// llm/v1 후속 검증은 후보 근거의 요청 1건과 저장 관찰이 같아야 한다. 요청이 여러 건인 호출에서 고른 관찰은 그 경로의 원본도,
// 독립 재현 후보도 아니다(지금처럼 원본 없음).
func TestPickedObservationStaysOutOfLLMPath(t *testing.T) {
	picked := candidateverify.StoredObservationV2{Revision: 2, EvidencePick: candidateverify.EvidencePickPair}
	picked.Source.CallRef = "call-book-45"
	candidate := db.DiagnosticCandidate{CallRef: "call-book-45", Evidence: `{"trusted":{"call":{"observations":[{},{}]}}}`}
	for _, by := range []string{candidateverify.EvidencePickPair, candidateverify.EvidencePickClaim, candidateverify.EvidencePickFunctionClaim} {
		row := picked
		row.EvidencePick = by
		if bound, err := selectedOriginalObservation(candidate, []candidateverify.StoredObservationV2{row}); err != nil || bound != nil {
			t.Fatalf("%s로 고른 관찰이 llm 경로 원본이 됨: bound=%v err=%v", by, bound, err)
		}
	}
	unpicked := picked
	unpicked.EvidencePick = ""
	if _, err := selectedOriginalObservation(candidate, []candidateverify.StoredObservationV2{unpicked}); err == nil {
		t.Fatal("요청이 여러 건인 후보 근거와 고르지 않은 저장 관찰의 불일치를 놓침")
	}
}
