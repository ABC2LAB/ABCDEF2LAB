package candidateverify

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2runner"
)

// 기능 수준 후보 시험의 관리자 기능 경로(합성). 같은 경로에 URL(질의)이 다른 요청을 따로 둔다.
var (
	evidenceAdminURL      = strings.Repeat("8", 64)
	evidenceAdminQueryURL = strings.Repeat("9", 64)
)

const evidenceAdminPath = "/admin/reports"

// functionEvidenceRequests는 crAPI 후보 97 모양의 호출이다: 로그인 → 일반 회원 B의 여러 조회 → 주장한 관리자 기능 조회(200) →
// 다른 기능 400 → 또 다른 조회. 주장과 같은 귀속 2xx 요청이 정확히 하나다.
func functionEvidenceRequests() []evidenceRequest {
	return []evidenceRequest{
		{sequence: 10, method: "POST", status: 200, url: evidenceLoginURL, login: true},
		{sequence: 11, method: "GET", status: 200, account: evidenceAccountB, url: evidenceMeURL},
		{sequence: 12, method: "GET", status: 200, account: evidenceAccountB, url: evidenceListURL},
		{sequence: 13, method: "GET", status: 200, account: evidenceAccountB, url: evidenceAdminURL},
		{sequence: 14, method: "GET", status: http.StatusBadRequest, account: evidenceAccountB, url: evidenceOtherURL},
		{sequence: 15, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL},
	}
}

// functionEvidenceCall은 functionEvidenceRequests 모양의 호출과 그 호출을 근거로 낸 기능 수준 후보(관리자 기능 조회 주장)다.
func functionEvidenceCall(t *testing.T, callRef string, requests []evidenceRequest) (db.DiagnosticCandidate, e2runner.TrustedResult) {
	t.Helper()
	evidencePathOverride(t, evidenceAdminURL, evidenceAdminPath)
	evidencePathOverride(t, evidenceAdminQueryURL, evidenceAdminPath)
	c, call := evidenceCall(t, callRef, "BFLA (Broken Function Level Authorization)", requests)
	c.ClaimedMethod, c.ClaimedPath = "GET", evidenceAdminPath
	return c, call
}

func functionPicks(candidates []db.DiagnosticCandidate, call e2runner.TrustedResult) EvidencePicks {
	return SelectedEvidenceAttempts(candidates, []e2runner.TrustedResult{call}, evidenceObjectLevel, FunctionLevelCandidate, evidenceDeclaredObject)
}

// 요청이 여러 건인 호출에서 기능 수준 후보는 주장과 글자 그대로 같은 귀속 2xx 요청을 원본으로 얻는다. 그 행은 그 후보만 읽는다.
func TestSelectedEvidenceFunctionLevelStoresClaimedRequest(t *testing.T) {
	candidate, call := functionEvidenceCall(t, "call-admin", functionEvidenceRequests())
	if !FunctionLevelCandidate(candidate) || evidenceObjectLevel(candidate) {
		t.Fatalf("합성 후보가 기능 수준이 아님: %+v", candidate)
	}
	pick, ok := pickAt(functionPicks([]db.DiagnosticCandidate{candidate}, call), "call-admin")
	if !ok || pick.AttemptRef != "attempt-13" || pick.By != EvidencePickFunctionClaim || pick.CandidateID != candidate.ID || pick.GroupSize != 0 {
		t.Fatalf("기능 수준 후보의 주장 요청을 고르지 않음: ok=%v %+v", ok, pick)
	}
	row, ok := storedAttempts(t, candidate, []e2runner.TrustedResult{call}, candidate)["call-admin"]
	if !ok || row.Source.Observation.AttemptRef != "attempt-13" || row.EvidencePick != EvidencePickFunctionClaim || row.EvidenceCandidateID != candidate.ID ||
		row.Source.Observation.RequestAccountRef != evidenceAccountB {
		t.Fatalf("기능 수준 후보의 원본 관찰이 저장되지 않음: ok=%v row=%+v", ok, row)
	}
	if !ValidSelectedStoredObservation(candidate.TaskID, candidate.RunRef, row) {
		t.Fatal("기능 수준 주장 요청 행이 무효로 읽힘")
	}
	// 결속: 그 기능 수준 후보만 읽는다. 같은 호출의 다른 후보, 같은 번호라도 객체 수준·그 밖 유형으로 읽은 후보는 받지 않는다.
	if !CandidateOwnsStoredObservation(candidate, row, false) {
		t.Fatal("기능 수준 후보가 자기 주장 요청 행을 원본으로 못 읽음")
	}
	sibling := candidate
	sibling.ID = candidate.ID + 1
	object := candidate
	object.VulnClass = "IDOR/BOLA"
	other := candidate
	other.VulnClass = "sql_injection"
	for name, c := range map[string]db.DiagnosticCandidate{"같은 호출 다른 기능 후보": sibling, "객체 수준": object, "그 밖 유형": other} {
		if CandidateOwnsStoredObservation(c, row, evidenceObjectLevel(c)) {
			t.Fatalf("%s 후보가 기능 수준 주장 요청 행을 받음", name)
		}
	}
	// 객체 수준 표시의 행은 기능 수준 후보가 읽지 않는다.
	objectRow := row
	objectRow.EvidencePick = EvidencePickClaim
	if CandidateOwnsStoredObservation(candidate, objectRow, false) {
		t.Fatal("기능 수준 후보가 객체 수준 주장 요청 행을 받음")
	}
	// 종류 칸이 기능 수준이면 유형 낱말과 상관없이 기능 수준 규칙을 탄다(칸이 먼저). 서버와 같은 종류 판정(ObjectLevelCandidate)으로
	// 본다(시험 도우미 evidenceObjectLevel은 유형 낱말만 본다).
	field := candidate
	field.AccessKind, field.VulnClass = db.CandidateAccessKindFunction, "IDOR/BOLA"
	pick = pickOf(SelectedEvidenceAttempts([]db.DiagnosticCandidate{field}, []e2runner.TrustedResult{call}, ObjectLevelCandidate, FunctionLevelCandidate, evidenceDeclaredObject), "call-admin")
	if pick.By != EvidencePickFunctionClaim || pick.AttemptRef != "attempt-13" {
		t.Fatalf("종류 칸이 기능 수준인 후보: %+v", pick)
	}
	// 같은 URL을 다시 보낸 귀속 2xx 요청이 둘이면 어느 요청이든 같은 기능이라 가장 앞 시도를 고른다.
	repeat := append(functionEvidenceRequests(), evidenceRequest{sequence: 16, method: "GET", status: 200, account: evidenceAccountA, url: evidenceAdminURL})
	c, call2 := functionEvidenceCall(t, "call-admin", repeat)
	if pick := pickOf(functionPicks([]db.DiagnosticCandidate{c}, call2), "call-admin"); pick.AttemptRef != "attempt-13" || pick.By != EvidencePickFunctionClaim {
		t.Fatalf("같은 URL 반복에서 앞 시도가 아님: %+v", pick)
	}
	// 모양이 틀린 기능 수준 행·고르기는 무효다.
	for name, bad := range map[string]func(StoredObservationV2) StoredObservationV2{
		"건수 있음":    func(r StoredObservationV2) StoredObservationV2 { r.EvidenceGroupSize = 2; return r },
		"결속 후보 없음": func(r StoredObservationV2) StoredObservationV2 { r.EvidenceCandidateID = 0; return r },
	} {
		if ValidSelectedStoredObservation(candidate.TaskID, candidate.RunRef, bad(row)) {
			t.Fatalf("%s: 무효 기능 수준 행이 유효로 읽힘", name)
		}
	}
	bad := EvidencePick{AttemptRef: "attempt-13", By: EvidencePickFunctionClaim, CandidateID: candidate.ID, GroupSize: 2}
	if rows, err := ProjectTrustedSelectedPicked(candidate.TaskID, candidate.RunRef, []e2runner.TrustedResult{call}, picksOf(map[string]EvidencePick{"call-admin": bad})); err != nil || len(rows) != 0 {
		t.Fatalf("건수가 붙은 기능 수준 고르기가 저장됨: %d %v", len(rows), err)
	}
}

// 기능 수준 후보도 주장과 같은 귀속 2xx 요청이 정확히 한 URL로 있을 때만 고른다. 그 밖은 지금처럼 저장하지 않는다(관찰 없음).
func TestSelectedEvidenceFunctionLevelNoPick(t *testing.T) {
	at := func(r []evidenceRequest, sequence uint64) *evidenceRequest {
		for i := range r {
			if r[i].sequence == sequence {
				return &r[i]
			}
		}
		t.Fatalf("순번 %d 없음", sequence)
		return nil
	}
	for name, tc := range map[string]struct {
		change func([]evidenceRequest) []evidenceRequest
		edit   func(*db.DiagnosticCandidate, *e2runner.TrustedResult)
		others func(*testing.T, db.DiagnosticCandidate, e2runner.TrustedResult) []db.DiagnosticCandidate
		level  func(db.DiagnosticCandidate) bool
	}{
		// 세션 없거나 시험 계정으로 풀리지 않는 요청은 그 계정이 기능을 부른 근거가 아니다(crAPI 후보 99의 무인증 요청).
		"주장 요청 귀속 없음": {change: func(r []evidenceRequest) []evidenceRequest { at(r, 13).account = ""; return r }},
		"주장 요청 거부":    {change: func(r []evidenceRequest) []evidenceRequest { at(r, 13).status = http.StatusForbidden; return r }},
		// crAPI 후보 106: 주장 요청이 404뿐이다.
		"주장 요청 없는 기능": {change: func(r []evidenceRequest) []evidenceRequest { at(r, 13).status = http.StatusNotFound; return r }},
		"주장 요청이 로그인":  {change: func(r []evidenceRequest) []evidenceRequest { at(r, 13).login = true; return r }},
		"같은 경로 다른 URL": {change: func(r []evidenceRequest) []evidenceRequest {
			return append(r, evidenceRequest{sequence: 16, method: "GET", status: 200, account: evidenceAccountB, url: evidenceAdminQueryURL})
		}},
		"주장 없음":     {edit: func(c *db.DiagnosticCandidate, _ *e2runner.TrustedResult) { c.ClaimedMethod, c.ClaimedPath = "", "" }},
		"주장 메서드 다름": {edit: func(c *db.DiagnosticCandidate, _ *e2runner.TrustedResult) { c.ClaimedMethod = "POST" }},
		// VAmPI 후보 47: 주장 요청이 그 호출에 없다.
		"주장 요청이 호출에 없음": {edit: func(c *db.DiagnosticCandidate, _ *e2runner.TrustedResult) { c.ClaimedPath = "/admin/unseen" }},
		"관찰이 잘린 호출":     {edit: func(_ *db.DiagnosticCandidate, call *e2runner.TrustedResult) { call.Call.ObservationsTruncated = true }},
		// 같은 주장의 기능 후보 둘은 같은 시도로 모여 어느 쪽에도 결속하지 않는다(한 관찰을 두 후보의 원본으로 주지 않음).
		"같은 호출 같은 주장 기능 후보 둘": {others: func(_ *testing.T, c db.DiagnosticCandidate, _ e2runner.TrustedResult) []db.DiagnosticCandidate {
			c.ID++
			return []db.DiagnosticCandidate{c}
		}},
		"기능 수준 판정 없음": {level: func(db.DiagnosticCandidate) bool { return false }},
	} {
		requests := functionEvidenceRequests()
		if tc.change != nil {
			requests = tc.change(requests)
		}
		c, call := functionEvidenceCall(t, "call-admin", requests)
		if tc.edit != nil {
			tc.edit(&c, &call)
		}
		candidates := []db.DiagnosticCandidate{c}
		if tc.others != nil {
			candidates = append(candidates, tc.others(t, c, call)...)
		}
		level := FunctionLevelCandidate
		if tc.level != nil {
			level = tc.level
		}
		if pick, ok := pickAt(SelectedEvidenceAttempts(candidates, []e2runner.TrustedResult{call}, evidenceObjectLevel, level, evidenceDeclaredObject), "call-admin"); ok {
			t.Fatalf("%s: 고르면 안 되는데 %+v", name, pick)
		}
	}
	// 기능 수준 판정을 넘기지 않으면(nil) 지금처럼 기능 수준 후보를 고르지 않는다.
	c, call := functionEvidenceCall(t, "call-admin", functionEvidenceRequests())
	if pick, ok := pickAt(SelectedEvidenceAttempts([]db.DiagnosticCandidate{c}, []e2runner.TrustedResult{call}, evidenceObjectLevel, nil, evidenceDeclaredObject), "call-admin"); ok {
		t.Fatalf("기능 수준 판정 nil인데 고름: %+v", pick)
	}
	// 같은 호출 참조가 둘이면 어느 결과의 요청인지 몰라 고르지 않는다.
	if pick, ok := pickAt(SelectedEvidenceAttempts([]db.DiagnosticCandidate{c}, []e2runner.TrustedResult{call, call}, evidenceObjectLevel, FunctionLevelCandidate, evidenceDeclaredObject), "call-admin"); ok {
		t.Fatalf("호출 참조 중복인데 고름: %+v", pick)
	}
}

// 객체 수준 후보와 기능 수준 후보가 같은 호출을 근거로 내면 각자 자기 주장 요청을 고르고(작업 73 D5), 행 둘이 각 후보에만 결속된다.
// 객체 수준 후보가 고를 요청이 없어도 기능 수준 후보는 자기 주장으로 고른다.
func TestSelectedEvidenceObjectAndFunctionPickSeparately(t *testing.T) {
	requests := append(functionEvidenceRequests(),
		evidenceRequest{sequence: 20, method: "GET", status: 200, account: evidenceAccountA, url: evidenceBookURL},
		evidenceRequest{sequence: 21, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL, valueOwner: evidenceAccountA})
	function, call := functionEvidenceCall(t, "call-mixed", requests)
	object := function
	object.ID, object.VulnClass, object.ClaimedPath = function.ID+10, "IDOR/BOLA", evidenceBookPath
	picks := functionPicks([]db.DiagnosticCandidate{function, object}, call)
	objectPick, objectOK := picks.For(object)
	functionPick, functionOK := picks.For(function)
	if !objectOK || objectPick.By != EvidencePickPair || objectPick.AttemptRef != "attempt-21" ||
		!functionOK || functionPick.By != EvidencePickFunctionClaim || functionPick.AttemptRef != "attempt-13" || len(picks.Shared) != 0 {
		t.Fatalf("섞인 호출의 후보별 고르기: %+v", picks)
	}
	rows, err := ProjectTrustedSelectedPicked(object.TaskID, object.RunRef, []e2runner.TrustedResult{call}, picks)
	if err != nil || len(rows) != 2 {
		t.Fatalf("섞인 호출 행: %v %+v", err, rows)
	}
	for _, row := range rows {
		if !ValidSelectedStoredObservation(object.TaskID, object.RunRef, row) {
			t.Fatalf("저장 관찰이 유효하지 않음: %+v", row)
		}
		objectRow := row.Source.Observation.AttemptRef == "attempt-21"
		if CandidateOwnsStoredObservation(object, row, true) != objectRow || CandidateOwnsStoredObservation(function, row, false) == objectRow {
			t.Fatalf("섞인 호출의 행 결속: %+v", row)
		}
	}
	// 세 기능 후보가 같은 시도로 모여도 각자 공유로 남고, 다른 시도를 고른 객체 후보의 행은 유지한다.
	function2, function3 := function, function
	function2.ID, function3.ID = function.ID+1, function.ID+2
	picks = functionPicks([]db.DiagnosticCandidate{function, object, function2, function3}, call)
	if len(picks.Shared) != 3 || !picks.Shared[function.ID] || !picks.Shared[function2.ID] || !picks.Shared[function3.ID] || picks.Shared[object.ID] {
		t.Fatalf("세 후보의 공유가 독립 객체 후보를 막음: %+v", picks)
	}
	if _, ok := picks.For(function); ok {
		t.Fatalf("공유 기능 후보가 근거 시도를 받음: %+v", picks)
	}
	if pick, ok := picks.For(object); !ok || pick.AttemptRef != "attempt-21" {
		t.Fatalf("독립 객체 후보가 근거 시도를 잃음: %+v", picks)
	}
	rows, err = ProjectTrustedSelectedPicked(object.TaskID, object.RunRef, []e2runner.TrustedResult{call}, picks)
	if err != nil || len(rows) != 1 || rows[0].EvidenceCandidateID != object.ID {
		t.Fatalf("세 후보 공유 뒤 독립 행: err=%v rows=%+v", err, rows)
	}
	unseen := object
	unseen.ClaimedPath = "/books/v1/unseen"
	picks = functionPicks([]db.DiagnosticCandidate{function, unseen}, call)
	if _, ok := picks.For(unseen); ok {
		t.Fatalf("주장 요청 없는 객체 후보를 고름: %+v", picks)
	}
	if pick, ok := picks.For(function); !ok || pick.AttemptRef != "attempt-13" {
		t.Fatalf("객체 후보를 못 골랐다고 기능 후보도 안 고름: %+v", picks)
	}
}
