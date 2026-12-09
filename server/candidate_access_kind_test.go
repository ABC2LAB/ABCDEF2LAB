package server

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/candidateverify"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
)

// 회차 마감은 후보 도구의 종류 칸으로 객체 수준 후보를 가린다(결정안 docs/access-review-followup-decision.md §2). 유형 이름이
// 한국어여도 칸이 객체 수준이면 요청 여러 건 호출의 근거 시도를 객체 수준 규칙으로 고르고, 유형에 IDOR가 적혀 있어도 칸이 기능
// 수준이면 객체 수준 규칙이 아니라 기능 수준 규칙(주장 요청, function_claimed_request)으로 고른다. 칸이 그 밖이면 고르지 않는다.
// 칸이 기능 수준·그 밖인데 가리킨 요청에 값 주인 기록이 있는 후보는 종류를 바꾸지 않고 진단 로그에 한 번씩 센다.
func TestCandidateAccessKindAtRunClosePostgres(t *testing.T) {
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
	bookURL, userURL := strings.Repeat("3", 64), strings.Repeat("7", 64)
	const bookPath, userPath = "/books/v1/quartz-atlas", "/users/v1/someone"
	paths := map[string]string{bookURL: bookPath, userURL: userPath}
	pairCall := func() []e2proxy.HTTPObservation {
		return []e2proxy.HTTPObservation{
			{Sequence: 10, AttemptRef: "attempt-a", Method: "GET", StatusCode: 200, RequestAccountRef: accountA, RequestURLDigest: bookURL},
			{Sequence: 11, AttemptRef: "attempt-b", Method: "GET", StatusCode: 200, RequestAccountRef: accountB, RequestURLDigest: bookURL, URLValueAccountRefs: []string{accountA}},
			{Sequence: 12, AttemptRef: "attempt-c", Method: "GET", StatusCode: 200, RequestAccountRef: accountB, RequestURLDigest: userURL},
		}
	}
	renumber := func(prefix string, observations []e2proxy.HTTPObservation) []e2proxy.HTTPObservation {
		for i := range observations {
			observations[i].AttemptRef = prefix + "-" + observations[i].AttemptRef
		}
		return observations
	}
	store := func(kind, callRef, vulnClass, claim string) (int64, e2runner.TrustedResult) {
		return storeMultiRequestCandidateKind(t, s, taskID, 0, passiveRunRef, kind, callRef, vulnClass, claim, paths, renumber(callRef, pairCall()))
	}
	// 칸이 객체 수준, 유형 이름은 한국어: 근거 시도를 고른다.
	objectID, objectCall := store(db.CandidateAccessKindObject, "call-object", "다른 사용자 책 열람", bookPath)
	// 칸이 기능 수준, 유형에는 IDOR: 객체 수준 규칙이 아니라 기능 수준 규칙으로 주장 요청(같은 URL 귀속 2xx 둘 중 앞 시도)을 고른다
	// (12/9 기능 수준 후보 원본, function_claimed_request). 주장 요청에 값 주인 기록이 있어 어긋남 한 건.
	functionID, functionCall := store(db.CandidateAccessKindFunction, "call-function", "IDOR/BOLA", bookPath)
	// 칸이 그 밖, 유형에는 IDOR: 고르지 않는다. 어긋남 한 건.
	noneID, noneCall := store(db.CandidateAccessKindNone, "call-none", "IDOR/BOLA", bookPath)
	// 칸이 기능 수준이고 주장 요청에 값 주인 기록이 없다: 어긋남이 아니다. 주장한 사용자 경로 요청을 기능 수준 원본으로 고른다.
	plainID, plainCall := store(db.CandidateAccessKindFunction, "call-plain", "관리자 기능 사용", userPath)
	// 칸 없는 옛 모양 후보: 지금처럼 유형 낱말로 객체 수준이고 근거 시도를 고른다. 어긋남으로 세지 않는다.
	wordsID, wordsCall := store("", "call-words", "IDOR/BOLA", bookPath)

	log, err := diagnosticlog.Create(t.TempDir(), "run", taskID, passiveRunRef)
	if err != nil {
		t.Fatal(err)
	}
	state := requestApprovalRunState{RunRef: passiveRunRef, Phase: "closed", Outcome: "completed", DrainComplete: true}
	if err := saveDiagnosisRunRecordGoal(diagnosticlog.With(t.Context(), log), s.m.pg.DB, taskID, state, nil, nil, nil,
		[]e2runner.TrustedResult{objectCall, functionCall, noneCall, plainCall, wordsCall}); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		id       int64
		kind     string
		original string // 원본 관찰 경로, 빈 값은 원본 없음
		pick     string
	}{
		"object":   {objectID, db.CandidateAccessKindObject, bookPath, candidateverify.EvidencePickPair},
		"function": {functionID, db.CandidateAccessKindFunction, bookPath, candidateverify.EvidencePickFunctionClaim},
		"none":     {noneID, db.CandidateAccessKindNone, "", ""},
		"plain":    {plainID, db.CandidateAccessKindFunction, userPath, candidateverify.EvidencePickFunctionClaim},
		"words":    {wordsID, "", bookPath, candidateverify.EvidencePickPair},
	} {
		got, found, err := ReadCandidateAccessObservation(t.Context(), s.m.pg.DB, taskID, tc.id)
		if err != nil || !found {
			t.Fatalf("%s: 후보를 읽지 못함: found=%v err=%v", name, found, err)
		}
		if got.Candidate.AccessKind != tc.kind {
			t.Errorf("%s: 저장된 종류 칸 %q, 기대 %q", name, got.Candidate.AccessKind, tc.kind)
		}
		if (got.Original != nil) != (tc.original != "") {
			t.Errorf("%s: 원본 관찰 있음=%v, 기대 %v", name, got.Original != nil, tc.original != "")
			continue
		}
		if got.Original != nil && (got.Original.Source.Observation.RequestPath != tc.original || got.Original.EvidencePick != tc.pick || got.Original.EvidenceCandidateID != tc.id) {
			t.Errorf("%s: 원본 관찰 경로 %q 표시 %q 결속 %d", name, got.Original.Source.Observation.RequestPath, got.Original.EvidencePick, got.Original.EvidenceCandidateID)
		}
	}
	if err := log.Close(); err != nil || log.Err() != nil || log.Incomplete() {
		t.Fatalf("진단 로그 상태: close=%v err=%v incomplete=%v", err, log.Err(), log.Incomplete())
	}
	raw, err := os.ReadFile(log.Path())
	if err != nil {
		t.Fatal(err)
	}
	mismatches := 0
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var e diagnosticlog.Event
		if json.Unmarshal([]byte(line), &e) != nil {
			t.Fatal("진단 로그 줄이 JSON이 아님")
		}
		if e.Event != "candidate_access_kind_checked" {
			continue
		}
		if e.ReasonCode != "candidate_access_kind_value_owner_mismatch" || e.Status != "completed" || e.Stage != "result_storage" || e.CallRef == "" {
			t.Fatalf("candidate_access_kind_checked 줄: %+v", e)
		}
		mismatches++
	}
	if mismatches != 2 {
		t.Fatalf("칸과 값 주인 기록이 어긋난 후보 %d건, 기대 2건", mismatches)
	}
}
