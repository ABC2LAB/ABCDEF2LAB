package candidateverify

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/e3contract"
)

// 합성 계정 판(64자리 hex)과 URL digest. 실제 회차 값이 아니다.
var (
	evidenceAccountA = strings.Repeat("a", 64)
	evidenceAccountB = strings.Repeat("b", 64)
	evidenceLoginURL = strings.Repeat("1", 64)
	evidenceListURL  = strings.Repeat("2", 64)
	evidenceBookURL  = strings.Repeat("3", 64)
	evidenceMeURL    = strings.Repeat("4", 64)
	evidenceOtherURL = strings.Repeat("5", 64)
	// 같은 경로의 질의 값 ID 객체 둘(…?report_id=1, …?report_id=2). E② request_path는 질의 없는 경로다.
	evidenceReport1URL = strings.Repeat("6", 64)
	evidenceReport2URL = strings.Repeat("7", 64)
	evidenceAccountC   = strings.Repeat("c", 64)
	// URL digest마다의 실제 경로(E② 관찰의 request_path). 로그인·목록·내 정보·책 둘·보고서 둘(같은 경로).
	evidencePaths = map[string]string{
		evidenceLoginURL: "/users/v1/login", evidenceListURL: "/books/v1", evidenceMeURL: "/me",
		evidenceBookURL: evidenceBookPath, evidenceOtherURL: evidenceOtherPath,
		evidenceReport1URL: evidenceReportPath, evidenceReport2URL: evidenceReportPath,
	}
)

const (
	evidenceBookPath   = "/books/v1/quartz-atlas"
	evidenceOtherPath  = "/books/v1/other-book"
	evidenceReportPath = "/app/reports"
)

type evidenceRequest struct {
	sequence   uint64
	method     string
	status     int
	account    string
	url        string
	valueOwner string
	login      bool
	// queryKeys·moreOwners는 같은 경로 짝 묶음 시험에만 쓴다(질의 키 이름, 값 주인 계정을 더 실음).
	queryKeys  []string
	moreOwners []string
}

// evidenceCall은 요청이 여러 건인 Bash 호출 하나의 신뢰 결과와 그 호출을 근거로 낸 후보다. 후보의 주장 자원은 책 조회
// (GET evidenceBookPath)로 둔다. 다른 주장은 시험이 바꾼다.
func evidenceCall(t *testing.T, callRef, vulnClass string, requests []evidenceRequest) (db.DiagnosticCandidate, e2runner.TrustedResult) {
	t.Helper()
	candidate, calls := v2Fixture(t, "nosniff_missing", "nosniff_missing")
	call := calls[0]
	call.Call = e2proxy.CloneCallResult(call.Call)
	call.Execution.PolicyRevision, call.Execution.HeaderMode = "policy-1", e2proxy.HeaderPreserve
	call.Call.CallRef = callRef
	base := call.Call.Observations[0]
	base.HTMLSecurity, base.Technologies, base.ExactFunction = "", nil, false
	call.Call.Observations = nil
	for _, r := range requests {
		o := base
		o.Sequence, o.AttemptRef = r.sequence, "attempt-"+strconv.FormatUint(r.sequence, 10)
		o.Method, o.StatusCode, o.RequestAccountRef, o.RequestURLDigest = r.method, r.status, r.account, r.url
		// E②처럼 비교용 경로는 늘 남기고, 질의가 있는 요청(queryKeys)은 실제 경로 칸을 비운다(e2proxy/diagnostic.go, 이슈 #1214).
		o.RequestPath, o.RequestComparePath = evidencePaths[r.url], evidencePaths[r.url]
		if r.queryKeys != nil {
			o.RequestPath = ""
		}
		if r.valueOwner != "" {
			o.URLValueAccountRefs = append([]string{r.valueOwner}, r.moreOwners...)
		}
		if r.queryKeys != nil {
			o.RequestQueryKeys = r.queryKeys
		}
		if r.login {
			o.LoginAttempt = &e2proxy.LoginAttemptObservation{}
		}
		call.Call.Observations = append(call.Call.Observations, o)
	}
	raw, err := json.Marshal(map[string]any{"trusted": call})
	if err != nil {
		t.Fatal(err)
	}
	candidate.CallRef, candidate.VulnClass, candidate.VerificationClaim, candidate.Name = callRef, vulnClass, "", "candidate "+callRef
	candidate.ID = 45
	candidate.ClaimedMethod, candidate.ClaimedPath = "GET", evidenceBookPath
	candidate.Evidence, candidate.EvidenceDigest = string(raw), db.DiagnosticEvidenceDigest(string(raw))
	if err := candidate.Validate(); err != nil {
		t.Fatalf("합성 후보가 유효하지 않음: %v", err)
	}
	return candidate, call
}

// evidenceDeclaredObject는 시험 대상의 선언 객체 조회 틀(책 하나 조회)이다. 책 경로 주장만 주장 요청 고르기에 들어간다.
var evidenceDeclaredObject = DeclaredObjectPath([]string{"/books/v1/" + e3contract.IDPlaceholder})

// 세션 없는 성공 시도를 지목한 후보는 같은 호출의 귀속 원본을 기존 우선순위로 고른다. 저장 표시와 후보 결속도 이어서 본다.
func TestSelectedEvidenceAnonymousClaimPicksAttributedOriginal(t *testing.T) {
	paired := []evidenceRequest{
		{sequence: 1, method: "GET", status: 200, account: evidenceAccountA, url: evidenceBookURL},
		{sequence: 2, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL, valueOwner: evidenceAccountA},
		{sequence: 3, method: "GET", status: 200, url: evidenceBookURL},
	}
	candidate, call := evidenceCall(t, "call-anonymous-pair", "bola", paired)
	candidate.ClaimedAttemptRef = "attempt-3"
	row, ok := storedAttempts(t, candidate, []e2runner.TrustedResult{call}, candidate)[candidate.CallRef]
	if !ok || row.Source.Observation.AttemptRef != "attempt-2" || row.EvidencePick != EvidencePickAnonymousClaimPair ||
		row.EvidenceCandidateID != candidate.ID || !CandidateOwnsStoredObservation(candidate, row, true) || CandidateOwnsStoredObservation(candidate, row, false) {
		t.Fatalf("세션 없는 지목의 짝 원본: ok=%v row=%+v", ok, row)
	}
	withoutPair := []evidenceRequest{
		{sequence: 1, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL},
		{sequence: 2, method: "GET", status: 200, url: evidenceBookURL},
	}
	candidate, call = evidenceCall(t, "call-anonymous-claim", "bola", withoutPair)
	candidate.ClaimedAttemptRef = "attempt-2"
	row, ok = storedAttempts(t, candidate, []e2runner.TrustedResult{call}, candidate)[candidate.CallRef]
	if !ok || row.Source.Observation.AttemptRef != "attempt-1" || row.EvidencePick != EvidencePickAnonymousClaimRequest ||
		!CandidateOwnsStoredObservation(candidate, row, true) {
		t.Fatalf("세션 없는 지목의 선언 객체 원본: ok=%v row=%+v", ok, row)
	}
	// 두 후보가 같은 짝 B 요청을 골라도 원본을 함께 받지 않는다.
	candidate, call = evidenceCall(t, "call-anonymous-shared", "bola", paired)
	candidate.ClaimedAttemptRef = "attempt-3"
	sibling := candidate
	sibling.ID++
	sibling.ClaimedAttemptRef = ""
	picks := SelectedEvidenceAttempts([]db.DiagnosticCandidate{candidate, sibling}, []e2runner.TrustedResult{call}, evidenceObjectLevel, FunctionLevelCandidate, evidenceDeclaredObject)
	if !picks.Shared[candidate.ID] || !picks.Shared[sibling.ID] || pickCount(picks) != 0 {
		t.Fatalf("공유 짝이 후보 둘에 결속됨: %+v", picks)
	}
	rows, err := ProjectTrustedSelectedPicked(candidate.TaskID, candidate.RunRef, []e2runner.TrustedResult{call}, picks)
	if err != nil || len(rows) != 0 {
		t.Fatalf("공유 짝이 저장됨: %+v %v", rows, err)
	}
	// 같은 B 요청 반복은 기존 묶음 조건과 건수를 유지한다.
	candidate, call = evidenceCall(t, "call-anonymous-repeat", "bola", append(append([]evidenceRequest(nil), paired...),
		evidenceRequest{sequence: 4, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL, valueOwner: evidenceAccountA}))
	candidate.ClaimedAttemptRef = "attempt-3"
	row, ok = storedAttempts(t, candidate, []e2runner.TrustedResult{call}, candidate)[candidate.CallRef]
	if !ok || row.Source.Observation.AttemptRef != "attempt-2" || row.EvidencePick != EvidencePickAnonymousClaimPairRepeat || row.EvidenceGroupSize != 2 ||
		row.EvidenceCandidateID != candidate.ID || !CandidateOwnsStoredObservation(candidate, row, true) || CandidateOwnsStoredObservation(candidate, row, false) {
		t.Fatalf("세션 없는 지목의 반복 짝 원본: ok=%v row=%+v", ok, row)
	}
	sibling = candidate
	sibling.ID++
	if CandidateOwnsStoredObservation(sibling, row, true) {
		t.Fatalf("반복 짝 원본을 다른 후보가 읽음: %+v", row)
	}
}

func TestSelectedEvidenceAnonymousClaimKeepsClaimBoundary(t *testing.T) {
	paired := []evidenceRequest{
		{sequence: 1, method: "GET", status: 200, account: evidenceAccountA, url: evidenceBookURL},
		{sequence: 2, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL, valueOwner: evidenceAccountA},
		{sequence: 3, method: "GET", status: 200, url: evidenceBookURL},
	}
	for name, edit := range map[string]func(*db.DiagnosticCandidate, *e2runner.TrustedResult){
		"세션 없는 4xx": func(_ *db.DiagnosticCandidate, call *e2runner.TrustedResult) {
			call.Call.Observations[2].StatusCode = 403
		},
		// 로그인 리다이렉트는 성공 2xx가 아니므로 다른 계정의 짝을 원본으로 빌리지 않는다.
		"세션 없는 302": func(_ *db.DiagnosticCandidate, call *e2runner.TrustedResult) {
			call.Call.Observations[2].StatusCode = http.StatusFound
		},
		"지목 경로 다름": func(c *db.DiagnosticCandidate, _ *e2runner.TrustedResult) { c.ClaimedPath = evidenceOtherPath },
		"지목 시도 없음": func(c *db.DiagnosticCandidate, _ *e2runner.TrustedResult) { c.ClaimedAttemptRef = "attempt-99" },
		"지목 로그인": func(_ *db.DiagnosticCandidate, call *e2runner.TrustedResult) {
			call.Call.Observations[2].LoginAttempt = &e2proxy.LoginAttemptObservation{}
		},
		"지목 미전송": func(_ *db.DiagnosticCandidate, call *e2runner.TrustedResult) {
			call.Call.Observations[2].ForwardAttempted = false
		},
		"지목 미완료": func(_ *db.DiagnosticCandidate, call *e2runner.TrustedResult) {
			call.Call.Observations[2].ResponseComplete = false
		},
	} {
		t.Run(name, func(t *testing.T) {
			candidate, call := evidenceCall(t, "call-anonymous-boundary", "bola", paired)
			candidate.ClaimedAttemptRef = "attempt-3"
			edit(&candidate, &call)
			if got := SelectedEvidenceAttempts([]db.DiagnosticCandidate{candidate}, []e2runner.TrustedResult{call}, evidenceObjectLevel, FunctionLevelCandidate, evidenceDeclaredObject); pickCount(got) != 0 {
				t.Fatalf("지목 경계 밖에서 원본을 고름: %+v", got)
			}
		})
	}
	// 지목 시도가 귀속돼 있으면 다른 B 요청을 빌리지 않고 기존 시도 하나만 본다.
	candidate, call := evidenceCall(t, "call-attributed-claim", "bola", paired)
	candidate.ClaimedAttemptRef = "attempt-1"
	if pick := pickOf(SelectedEvidenceAttempts([]db.DiagnosticCandidate{candidate}, []e2runner.TrustedResult{call}, evidenceObjectLevel, FunctionLevelCandidate, evidenceDeclaredObject), candidate.CallRef); pick.AttemptRef != "attempt-1" || pick.By != EvidencePickClaim {
		t.Fatalf("귀속 지목 회귀: %+v", pick)
	}
	// 짝이 다른 경로에만 있으면 그 짝은 후보의 원본이 아니다.
	candidate, call = evidenceCall(t, "call-other-pair", "bola", []evidenceRequest{
		{sequence: 1, method: "GET", status: 200, account: evidenceAccountA, url: evidenceOtherURL},
		{sequence: 2, method: "GET", status: 200, account: evidenceAccountB, url: evidenceOtherURL, valueOwner: evidenceAccountA},
		{sequence: 3, method: "GET", status: 200, url: evidenceBookURL},
	})
	candidate.ClaimedAttemptRef = "attempt-3"
	if got := SelectedEvidenceAttempts([]db.DiagnosticCandidate{candidate}, []e2runner.TrustedResult{call}, evidenceObjectLevel, FunctionLevelCandidate, evidenceDeclaredObject); pickCount(got) != 0 {
		t.Fatalf("다른 경로 짝이 결속됨: %+v", got)
	}
}

func evidenceObjectLevel(c db.DiagnosticCandidate) bool {
	return strings.Contains(strings.ToLower(c.VulnClass), "bola")
}

func storedAttempts(t *testing.T, c db.DiagnosticCandidate, calls []e2runner.TrustedResult, candidates ...db.DiagnosticCandidate) map[string]StoredObservationV2 {
	t.Helper()
	rows, err := ProjectTrustedSelectedPicked(c.TaskID, c.RunRef, calls, SelectedEvidenceAttempts(candidates, calls, evidenceObjectLevel, FunctionLevelCandidate, evidenceDeclaredObject))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]StoredObservationV2{}
	for _, row := range rows {
		if !ValidSelectedStoredObservation(c.TaskID, c.RunRef, row) {
			t.Fatalf("저장 관찰이 유효하지 않음: %+v", row)
		}
		if _, dup := out[row.Source.CallRef]; dup {
			// 호출 하나에 행이 둘 이상인 시험은 ProjectTrustedSelectedPicked를 직접 본다.
			t.Fatalf("호출 %s의 행이 둘 이상: %+v", row.Source.CallRef, rows)
		}
		out[row.Source.CallRef] = row
	}
	return out
}

// 12/7 체인(d15dae17) VAmPI 책 BOLA 후보 45의 호출 모양(합성): 한 Bash 호출이 A 로그인 → A 책 생성 → A 조회 → B 로그인 →
// B 조회를 보냈다. 회차 마감이 요청이 1건인 호출만 저장해서 이 후보는 원본 관찰이 없었고 후속 검토가
// observation_unavailable이었다. E② 짝 기록(B 조회 URL의 값이 A 트래픽에서 먼저 나옴 + A도 같은 URL 2xx)으로 B 조회가 저장된다.
func TestSelectedEvidenceObjectLevelPairStoresCrossAccountRequest(t *testing.T) {
	candidate, call := evidenceCall(t, "call-book-45", "IDOR/BOLA (Broken Object Level Authorization)", []evidenceRequest{
		{sequence: 123, method: "POST", status: 200, url: evidenceLoginURL, login: true},
		{sequence: 124, method: "POST", status: 200, account: evidenceAccountA, url: evidenceListURL},
		{sequence: 125, method: "GET", status: 200, account: evidenceAccountA, url: evidenceBookURL},
		{sequence: 127, method: "POST", status: 200, url: evidenceLoginURL, login: true},
		{sequence: 128, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL, valueOwner: evidenceAccountA},
	})
	calls := []e2runner.TrustedResult{call}
	if rows, err := ProjectTrustedSelected(candidate.TaskID, candidate.RunRef, calls); err != nil || len(rows) != 0 {
		t.Fatalf("고르지 않았는데 요청 5건 호출이 저장됨: count=%d err=%v", len(rows), err)
	}
	row, ok := storedAttempts(t, candidate, calls, candidate)["call-book-45"]
	if !ok || row.Source.Observation.AttemptRef != "attempt-128" || row.EvidencePick != EvidencePickPair || row.EvidenceCandidateID != candidate.ID ||
		row.Source.Observation.RequestAccountRef != evidenceAccountB || row.SelectedProof != nil {
		t.Fatalf("B 조회가 저장되지 않음: ok=%v row=%+v", ok, row)
	}
	if !CandidateOwnsStoredObservation(candidate, row, true) {
		t.Fatal("짝으로 고른 관찰이 객체 수준 후보의 원본이 아님")
	}
	// 주장 자원이 없으면 후보가 어느 요청을 말하는지 몰라 저장하지 않는다.
	unclaimed := candidate
	unclaimed.ClaimedMethod, unclaimed.ClaimedPath = "", ""
	if rows := storedAttempts(t, unclaimed, calls, unclaimed); len(rows) != 0 {
		t.Fatalf("주장 자원 없는 후보에 관찰이 저장됨: %+v", rows)
	}
	// 같은 호출을 근거로 낸 그 밖 유형 후보는 짝으로 고른 관찰을 물려받지 않는다.
	if CandidateOwnsStoredObservation(candidate, row, false) {
		t.Fatal("그 밖 유형 후보가 짝으로 고른 관찰을 받음")
	}
	// 같은 호출을 근거로 낸 다른 객체 수준 후보(다른 후보 ID)도 이 관찰을 물려받지 않는다(#1155 이동찬 P1).
	sibling := candidate
	sibling.ID, sibling.Name = 46, "다른 주장의 후보"
	if CandidateOwnsStoredObservation(sibling, row, true) {
		t.Fatal("같은 호출·같은 유형의 다른 후보가 관찰을 받음")
	}
	unsaved := candidate
	unsaved.ID = 0
	if CandidateOwnsStoredObservation(unsaved, row, true) {
		t.Fatal("후보 ID 없는 후보가 관찰을 받음")
	}
	// 같은 주장의 두 후보가 같은 요청을 고르면 작은 ID에만 저장하고 다른 후보는 공유로 남긴다.
	for _, both := range [][]db.DiagnosticCandidate{{candidate, sibling}, {sibling, candidate}, {candidate, sibling, sibling}} {
		if rows := storedAttempts(t, candidate, calls, both...); len(rows) != 1 || rows[candidate.CallRef].EvidenceCandidateID != candidate.ID {
			t.Fatalf("같은 주장 중 첫 후보의 관찰이 저장되지 않음: %+v", rows)
		}
		if picks := SelectedEvidenceAttempts(both, calls, evidenceObjectLevel, FunctionLevelCandidate, evidenceDeclaredObject); picks.Shared[candidate.ID] || !picks.Shared[sibling.ID] {
			t.Fatalf("같은 주장 중 남은 후보만 공유로 남지 않음: %+v", picks)
		}
	}
	// 후보 ID가 없으면 결속할 수 없어 저장하지 않는다.
	if rows := storedAttempts(t, candidate, calls, unsaved); len(rows) != 0 {
		t.Fatalf("후보 ID 없는 후보에 관찰이 저장됨: %+v", rows)
	}
	// 그 밖 유형 후보만 있으면 고르지 않는다(모델이 시도를 지목하는 길은 없다).
	other := candidate
	other.ID, other.VulnClass = 47, "sql_injection"
	if rows := storedAttempts(t, other, calls, other); len(rows) != 0 {
		t.Fatalf("그 밖 유형 후보에 관찰이 저장됨: %+v", rows)
	}
	// 같은 호출에 객체 수준 후보와 그 밖 후보가 함께 있어도 객체 수준 후보의 짝 관찰은 저장된다.
	if rows := storedAttempts(t, candidate, calls, other, candidate); len(rows) != 1 {
		t.Fatalf("그 밖 후보가 같이 있어 짝 관찰이 빠짐: %+v", rows)
	}
}

// 같은 시도를 고른 후보라도 접근 수준이나 지목 시도가 다르면 어느 주장의 원본인지 정하지 않는다.
func TestSelectedEvidenceDuplicateClaimFirstOnlyWhenAllClaimsAgree(t *testing.T) {
	small, call := evidenceCall(t, "call-duplicate-claim", "IDOR/BOLA", []evidenceRequest{
		{sequence: 1, method: "GET", status: 200, account: evidenceAccountA, url: evidenceBookURL},
		{sequence: 2, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL, valueOwner: evidenceAccountA},
		{sequence: 3, method: "GET", status: 200, url: evidenceBookURL},
	})
	small.ID = 13
	large := small
	large.ID = 24
	claimed := small
	claimed.ID, claimed.ClaimedAttemptRef = 25, "attempt-3"
	function := small
	function.ID, function.VulnClass, function.ClaimedAttemptRef = 26, "BFLA", "attempt-2"
	calls := []e2runner.TrustedResult{call}

	for _, tc := range []struct {
		name       string
		candidates []db.DiagnosticCandidate
		winner     int64
		shared     []int64
	}{
		{"same claim, larger ID first", []db.DiagnosticCandidate{large, small}, small.ID, []int64{large.ID}},
		{"different claimed attempt", []db.DiagnosticCandidate{small, claimed}, 0, []int64{small.ID, claimed.ID}},
		{"different access level", []db.DiagnosticCandidate{small, function}, 0, []int64{small.ID, function.ID}},
		{"two matching claims and one different", []db.DiagnosticCandidate{large, claimed, small}, 0, []int64{small.ID, large.ID, claimed.ID}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantRows := 0
			if tc.winner != 0 {
				wantRows = 1
			}
			picks := SelectedEvidenceAttempts(tc.candidates, calls, evidenceObjectLevel, FunctionLevelCandidate, evidenceDeclaredObject)
			if pickCount(picks) != wantRows || len(picks.Shared) != len(tc.shared) {
				t.Fatalf("고르기·공유 수: %+v", picks)
			}
			for _, id := range tc.shared {
				if !picks.Shared[id] {
					t.Fatalf("후보 %d가 공유로 남지 않음: %+v", id, picks)
				}
			}
			if tc.winner != 0 {
				pick, ok := picks.For(small)
				if !ok || pick.CandidateID != tc.winner || pick.AttemptRef != "attempt-2" || picks.Shared[tc.winner] {
					t.Fatalf("작은 ID 결속: %+v", picks)
				}
			}
			gaps := PreparationGaps(tc.candidates, calls, picks, evidenceObjectLevel, FunctionLevelCandidate)
			if len(gaps) != len(tc.shared) {
				t.Fatalf("공유 까닭 수: %+v", gaps)
			}
			for _, id := range tc.shared {
				if gaps[id] != PreparationGapCallShared {
					t.Fatalf("후보 %d의 공유 까닭: %+v", id, gaps)
				}
			}
			rows, err := ProjectTrustedSelectedPicked(small.TaskID, small.RunRef, calls, picks)
			if err != nil || len(rows) != wantRows {
				t.Fatalf("저장 행: %v %+v", err, rows)
			}
			if tc.winner != 0 && (rows[0].EvidenceCandidateID != small.ID || !CandidateOwnsStoredObservation(small, rows[0], true) || CandidateOwnsStoredObservation(large, rows[0], true)) {
				t.Fatalf("저장 행의 후보 귀속: %+v", rows[0])
			}
		})
	}
}

// 같은 체인 후보 19의 호출 모양(합성): A의 생성·조회 요청에 계정 귀속이 없어(RequestAccountRef 빈 값) E②가 짝을 싣지 않았다.
// 짝은 없지만 후보가 주장한 책 조회를 시험 계정 B가 보내 2xx를 받았으므로 그 요청을 고른다(EvidencePickClaim, 2026-12-09).
// 소유는 후속 검토(E③ R1)가 선언한 소유자 칸으로 따로 확인한다 — 이 관찰은 어느 객체를 읽을지만 정한다.
func TestSelectedEvidenceObjectLevelWithoutPairStoresClaimedRequest(t *testing.T) {
	requests := []evidenceRequest{
		{sequence: 39, method: "POST", status: 200, url: evidenceLoginURL, login: true},
		{sequence: 40, method: "POST", status: 200, url: evidenceLoginURL, login: true},
		{sequence: 41, method: "POST", status: 200, url: evidenceListURL},
		{sequence: 42, method: "GET", status: 200, url: evidenceBookURL},
		{sequence: 44, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL},
		{sequence: 45, method: "GET", status: 401, url: evidenceBookURL},
		{sequence: 49, method: "GET", status: 200, account: evidenceAccountB, url: evidenceMeURL},
	}
	candidate, call := evidenceCall(t, "call-book-19", "IDOR/BOLA (Broken Object Level Authorization)", requests)
	row, ok := storedAttempts(t, candidate, []e2runner.TrustedResult{call}, candidate)["call-book-19"]
	if !ok || row.Source.Observation.AttemptRef != "attempt-44" || row.EvidencePick != EvidencePickClaim || row.EvidenceCandidateID != candidate.ID {
		t.Fatalf("주장한 요청이 저장되지 않음: ok=%v row=%+v", ok, row)
	}
	if !CandidateOwnsStoredObservation(candidate, row, true) || CandidateOwnsStoredObservation(candidate, row, false) {
		t.Fatal("주장으로 고른 관찰이 객체 수준 후보에만 결속되지 않음")
	}
	sibling := candidate
	sibling.ID = 46
	if CandidateOwnsStoredObservation(sibling, row, true) {
		t.Fatal("같은 호출의 다른 후보가 주장으로 고른 관찰을 받음")
	}
	stored := func(change func([]evidenceRequest) []evidenceRequest, edit func(*db.DiagnosticCandidate)) string {
		t.Helper()
		c, call := evidenceCall(t, "call-book-19", "bola", change(append([]evidenceRequest(nil), requests...)))
		if edit != nil {
			edit(&c)
		}
		rows := storedAttempts(t, c, []e2runner.TrustedResult{call}, c)
		return rows["call-book-19"].Source.Observation.AttemptRef
	}
	same := func(r []evidenceRequest) []evidenceRequest { return r }
	// 같은 URL을 두 계정이 2xx로 읽었으면(가장 흔한 IDOR 시험) 어느 요청이든 같은 객체라 가장 앞 시도를 고른다.
	if got := stored(func(r []evidenceRequest) []evidenceRequest { r[3].account = evidenceAccountA; return r }, nil); got != "attempt-42" {
		t.Fatalf("같은 URL 두 계정 요청 중 앞 시도가 아님: %q", got)
	}
	for name, tc := range map[string]struct {
		change func([]evidenceRequest) []evidenceRequest
		edit   func(*db.DiagnosticCandidate)
	}{
		// 귀속 안 된(세션 없거나 모르는 자격) 요청은 시험 계정이 객체를 읽은 근거가 아니다.
		"주장 요청 귀속 없음": {change: func(r []evidenceRequest) []evidenceRequest { r[4].account = ""; return r }},
		"주장 요청 거부":    {change: func(r []evidenceRequest) []evidenceRequest { r[4].status = http.StatusForbidden; return r }},
		"주장 요청이 로그인":  {change: func(r []evidenceRequest) []evidenceRequest { r[4].login = true; return r }},
		// 같은 경로인데 URL(질의)이 다른 귀속 2xx 요청이 둘이면 어느 객체인지 모른다.
		"같은 경로 다른 URL": {change: func(r []evidenceRequest) []evidenceRequest {
			r[3].account, r[3].url = evidenceAccountA, evidenceOtherURL
			evidencePathOverride(t, evidenceOtherURL, evidenceBookPath)
			return r
		}},
		"주장 없음":       {change: same, edit: func(c *db.DiagnosticCandidate) { c.ClaimedMethod, c.ClaimedPath = "", "" }},
		"주장 메서드 다름":   {change: same, edit: func(c *db.DiagnosticCandidate) { c.ClaimedMethod = "POST" }},
		"주장 경로 없음 요청": {change: same, edit: func(c *db.DiagnosticCandidate) { c.ClaimedPath = "/books/v1/unseen" }},
		"그 밖 유형 후보":   {change: same, edit: func(c *db.DiagnosticCandidate) { c.VulnClass = "sql_injection" }},
	} {
		if got := stored(tc.change, tc.edit); got != "" {
			t.Fatalf("%s: 주장 요청으로 고르면 안 되는데 %q가 저장됨", name, got)
		}
	}
}

// 주장 요청 고르기는 주장 경로가 선언한 경로 ID 조회 틀에 맞아 객체 ID가 뽑힐 때만이다(최민준 리뷰 2026-12-09). 선언이 없거나
// 틀 밖 경로(위조 토큰으로 자기 정보를 읽은 crAPI 후보 49 모양)는 고르지 않아 '다른 계정 참조 없음' 수동 검토로 남는다. 짝 고르기는
// 선언과 무관하다.
func TestSelectedEvidenceClaimedRequestNeedsDeclaredObjectPath(t *testing.T) {
	noPair := []evidenceRequest{
		{sequence: 39, method: "POST", status: 200, url: evidenceLoginURL, login: true},
		{sequence: 42, method: "GET", status: 200, url: evidenceBookURL},
		{sequence: 44, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL},
	}
	candidate, call := evidenceCall(t, "call-book-19", "IDOR/BOLA (Broken Object Level Authorization)", noPair)
	pick := func(c db.DiagnosticCandidate, call e2runner.TrustedResult, declared func(string) bool) (EvidencePick, bool) {
		got, ok := pickAt(SelectedEvidenceAttempts([]db.DiagnosticCandidate{c}, []e2runner.TrustedResult{call}, evidenceObjectLevel, FunctionLevelCandidate, declared), call.Call.CallRef)
		return got, ok
	}
	if got, ok := pick(candidate, call, evidenceDeclaredObject); !ok || got.By != EvidencePickClaim || got.AttemptRef != "attempt-44" {
		t.Fatalf("선언 틀에 맞는 주장 요청을 고르지 않음: %+v %v", got, ok)
	}
	for name, declared := range map[string]func(string) bool{
		"선언 없음":        nil,
		"빈 틀 목록":       DeclaredObjectPath(nil),
		"다른 종류 틀":      DeclaredObjectPath([]string{"/users/v1/" + e3contract.IDPlaceholder}),
		"조각 수가 다른 틀":   DeclaredObjectPath([]string{"/books/v1/" + e3contract.IDPlaceholder + "/pages"}),
		"고정 경로(ID 없음)": DeclaredObjectPath([]string{evidenceBookPath}),
		"무효 틀":         DeclaredObjectPath([]string{"books/v1/" + e3contract.IDPlaceholder}),
	} {
		if got, ok := pick(candidate, call, declared); ok {
			t.Errorf("%s: 주장 요청을 고름 %+v", name, got)
		}
	}
	// crAPI 후보 49 모양(합성): 객체 수준 종류로 낸 위조 토큰 후보가 자기 정보(/me)를 주장한다. 귀속 2xx 요청이 있어도 선언한
	// 객체 경로가 아니라 고르지 않고, 그래서 다른 계정 참조 없음으로 남는다.
	forged, forgedCall := evidenceCall(t, "call-me-49", "IDOR/BOLA (Broken Object Level Authorization)", []evidenceRequest{
		{sequence: 70, method: "POST", status: 200, url: evidenceLoginURL, login: true},
		{sequence: 71, method: "GET", status: 200, account: evidenceAccountB, url: evidenceMeURL},
		{sequence: 72, method: "GET", status: 200, url: evidenceMeURL},
	})
	forged.ClaimedPath = "/me"
	picks := SelectedEvidenceAttempts([]db.DiagnosticCandidate{forged}, []e2runner.TrustedResult{forgedCall}, evidenceObjectLevel, FunctionLevelCandidate, evidenceDeclaredObject)
	if pickCount(picks) != 0 {
		t.Fatalf("선언 밖 주장(후보 49 모양)을 고름: %+v", picks)
	}
	if absent := CrossAccountReferenceAbsent([]db.DiagnosticCandidate{forged}, []e2runner.TrustedResult{forgedCall}, picks, evidenceObjectLevel); !absent[forged.ID] {
		t.Fatalf("후보 49 모양이 다른 계정 참조 없음으로 남지 않음: %+v", absent)
	}
	// 짝 고르기는 선언이 없어도 지금처럼 된다.
	paired, pairedCall := evidenceCall(t, "call-book-45", "IDOR/BOLA (Broken Object Level Authorization)", []evidenceRequest{
		{sequence: 1, method: "GET", status: 200, account: evidenceAccountA, url: evidenceBookURL},
		{sequence: 2, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL, valueOwner: evidenceAccountA},
	})
	if got, ok := pick(paired, pairedCall, nil); !ok || got.By != EvidencePickPair || got.AttemptRef != "attempt-2" {
		t.Fatalf("선언 없이 짝 고르기가 안 됨: %+v %v", got, ok)
	}
}

// evidencePathOverride는 시험 하나 동안 URL digest의 실제 경로를 바꾼다(같은 경로·다른 URL 모양).
func evidencePathOverride(t *testing.T, url, path string) {
	t.Helper()
	old := evidencePaths[url]
	evidencePaths[url] = path
	t.Cleanup(func() { evidencePaths[url] = old })
}

func TestSelectedEvidenceObjectLevelPairRules(t *testing.T) {
	// 저장된 행의 고른 근거를 낸다(저장 없음 = "-"). 짝이 아니면 주장 요청(EvidencePickClaim)으로 떨어질 수 있다.
	pair := func(change func([]evidenceRequest) []evidenceRequest) string {
		requests := change([]evidenceRequest{
			{sequence: 1, method: "GET", status: 200, account: evidenceAccountA, url: evidenceBookURL},
			{sequence: 2, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL, valueOwner: evidenceAccountA},
			{sequence: 3, method: "GET", status: 200, account: evidenceAccountB, url: evidenceMeURL},
		})
		candidate, call := evidenceCall(t, "call-pair", "bola", requests)
		row, ok := storedAttempts(t, candidate, []e2runner.TrustedResult{call}, candidate)["call-pair"]
		if !ok {
			return "-"
		}
		return row.EvidencePick
	}
	if got := pair(func(r []evidenceRequest) []evidenceRequest { return r }); got != EvidencePickPair {
		t.Fatalf("기준 짝이 저장되지 않음: %q", got)
	}
	for name, change := range map[string]func([]evidenceRequest) []evidenceRequest{
		"B 응답이 거부":  func(r []evidenceRequest) []evidenceRequest { r[1].status = http.StatusForbidden; return r },
		"A 응답이 거부":  func(r []evidenceRequest) []evidenceRequest { r[0].status = http.StatusNotFound; return r },
		"A가 다른 URL": func(r []evidenceRequest) []evidenceRequest { r[0].url = evidenceMeURL; return r },
		"A가 다른 메서드": func(r []evidenceRequest) []evidenceRequest { r[0].method = "POST"; return r },
		"B 자기 값":    func(r []evidenceRequest) []evidenceRequest { r[1].valueOwner = evidenceAccountB; return r },
		"B 계정 모름":   func(r []evidenceRequest) []evidenceRequest { r[1].account = ""; return r },
		"B 요청이 로그인": func(r []evidenceRequest) []evidenceRequest { r[1].login = true; return r },
		// B 쪽 요청이 둘인데 같은 주장을 똑같이 뒷받침하지 않으면(값 주인 집합이 다름) 어느 쪽이 후보의 근거인지 모른다.
		"B 쪽 요청 둘(값 주인 다름)": func(r []evidenceRequest) []evidenceRequest {
			return append(r, evidenceRequest{sequence: 4, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL,
				valueOwner: evidenceAccountA, moreOwners: []string{evidenceAccountC}})
		},
	} {
		if got := pair(change); got == EvidencePickPair || got == EvidencePickPairRepeat {
			t.Fatalf("%s: 짝이 아닌데 짝으로 저장됨", name)
		}
	}
	// 같은 요청을 다시 보낸 B 쪽 요청 둘은 같은 주장을 똑같이 뒷받침하는 묶음이라 하나를 대표로 저장한다.
	if got := pair(func(r []evidenceRequest) []evidenceRequest {
		return append(r, evidenceRequest{sequence: 4, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL, valueOwner: evidenceAccountA})
	}); got != EvidencePickPairRepeat {
		t.Fatalf("같은 요청 두 번의 짝 묶음이 저장되지 않음: %q", got)
	}
	// A의 요청은 같은 회차의 다른 호출에 있어도 된다(순서도 묻지 않는다).
	candidate, call := evidenceCall(t, "call-b-only", "bola", []evidenceRequest{
		{sequence: 10, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL, valueOwner: evidenceAccountA},
		{sequence: 11, method: "GET", status: 200, account: evidenceAccountB, url: evidenceMeURL},
	})
	_, owner := evidenceCall(t, "call-a-only", "bola", []evidenceRequest{
		{sequence: 20, method: "GET", status: 200, account: evidenceAccountA, url: evidenceBookURL},
		{sequence: 21, method: "GET", status: 200, account: evidenceAccountA, url: evidenceMeURL},
	})
	rows := storedAttempts(t, candidate, []e2runner.TrustedResult{call, owner}, candidate)
	if row, ok := rows["call-b-only"]; !ok || len(rows) != 1 || row.Source.Observation.AttemptRef != "attempt-10" {
		t.Fatalf("다른 호출의 A 요청과 짝이 안 됨: %+v", rows)
	}
}

// 후보가 말하는 자원과 고른 관찰이 같은 요청이어야 한다(#1155 이동찬 P1). 한 호출이 자원 X(책)와 Y(다른 책)를 읽었고 교차 계정
// 짝은 X에만 있는데 유일한 후보가 Y를 말하면, X의 관찰을 Y 후보의 원본으로 붙이지 않는다. 프로그램이 찾은 짝의 B 쪽 요청과
// 후보의 주장 자원(메서드·실제 경로)이 글자 그대로 같을 때만 저장한다.
func TestSelectedEvidenceClaimMustMatchPairRequest(t *testing.T) {
	// X: A 조회·B 조회(값이 A 트래픽에서 먼저 나옴 = 짝). Y: A 조회·B 조회(짝 표시 없음).
	pairOnX := []evidenceRequest{
		{sequence: 1, method: "GET", status: 200, account: evidenceAccountA, url: evidenceBookURL},
		{sequence: 2, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL, valueOwner: evidenceAccountA},
		{sequence: 3, method: "GET", status: 200, account: evidenceAccountA, url: evidenceOtherURL},
		{sequence: 4, method: "GET", status: 200, account: evidenceAccountB, url: evidenceOtherURL},
	}
	stored := func(requests []evidenceRequest, method, path string) string {
		t.Helper()
		candidate, call := evidenceCall(t, "call-two-resources", "bola", requests)
		candidate.ClaimedMethod, candidate.ClaimedPath = method, path
		rows := storedAttempts(t, candidate, []e2runner.TrustedResult{call}, candidate)
		if len(rows) > 1 {
			t.Fatalf("호출 하나에 관찰이 둘 이상 저장됨: %+v", rows)
		}
		row, ok := rows["call-two-resources"]
		if !ok {
			return ""
		}
		if row.EvidenceCandidateID != candidate.ID || !CandidateOwnsStoredObservation(candidate, row, true) {
			t.Fatalf("저장 관찰이 후보에 결속되지 않음: %+v", row)
		}
		return row.Source.Observation.AttemptRef
	}
	if got := stored(pairOnX, "GET", evidenceBookPath); got != "attempt-2" {
		t.Fatalf("주장과 짝이 같은 요청인데 저장 %q, 기대 attempt-2", got)
	}
	// 후보가 Y를 말하면 X의 짝 관찰을 붙이지 않는다. 짝이 없는 Y는 주장 요청(Y의 A 조회, 앞 시도)으로 고른다.
	if got := stored(pairOnX, "GET", evidenceOtherPath); got != "attempt-3" {
		t.Fatalf("후보가 Y를 말함: X의 관찰이 붙거나 Y 요청을 못 고름 %q", got)
	}
	for name, claim := range map[string][2]string{
		"주장 없음":        {"", ""},
		"경로만 없음":       {"GET", ""},
		"메서드만 없음":      {"", evidenceBookPath},
		"다른 메서드":       {"POST", evidenceBookPath},
		"소문자 메서드":      {"get", evidenceBookPath},
		"자리표시 경로":      {"GET", "/books/v1/{book_title}"},
		"콜론 자리표시":      {"GET", "/books/v1/:book_title"},
		"끝 빗금":         {"GET", evidenceBookPath + "/"},
		"대소문자 다른 경로":   {"GET", strings.ToUpper(evidenceBookPath)},
		"호출에 없는 경로":    {"GET", "/books/v1/unseen"},
		"A만 요청한 다른 경로": {"GET", "/me"},
	} {
		if got := stored(pairOnX, claim[0], claim[1]); got != "" {
			t.Fatalf("%s: 주장과 짝이 다른데 %q가 저장됨", name, got)
		}
	}
	// 짝이 X·Y 둘 다에 있으면 주장이 가리키는 쪽만 저장한다.
	pairOnBoth := append([]evidenceRequest(nil), pairOnX...)
	pairOnBoth[3].valueOwner = evidenceAccountA
	if got := stored(pairOnBoth, "GET", evidenceBookPath); got != "attempt-2" {
		t.Fatalf("짝 둘 중 X 주장: %q", got)
	}
	if got := stored(pairOnBoth, "GET", evidenceOtherPath); got != "attempt-4" {
		t.Fatalf("짝 둘 중 Y 주장: %q", got)
	}
	// 주장과 같은 B 쪽 요청이 둘이라도 같은 주장을 똑같이 뒷받침하는 묶음(같은 요청을 다시 보냄)이면 앞선 것을 대표로 고른다
	// (묶음 조건 하나라도 다르면 고르지 않는다: TestSelectedEvidenceSamePathPairGroup).
	twice := append(append([]evidenceRequest(nil), pairOnX...),
		evidenceRequest{sequence: 5, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL, valueOwner: evidenceAccountA})
	if got := stored(twice, "GET", evidenceBookPath); got != "attempt-2" {
		t.Fatalf("같은 요청을 다시 보낸 짝 묶음에서 %q가 저장됨, 기대 attempt-2", got)
	}
	// 그 둘 중 하나가 다른 계정 값을 더 실었으면 같은 뒷받침이 아니라 고르지 않는다.
	twiceOther := append([]evidenceRequest(nil), twice...)
	twiceOther[4].moreOwners = []string{evidenceAccountC}
	if got := stored(twiceOther, "GET", evidenceBookPath); got != "" {
		t.Fatalf("값 주인이 다른 짝 요청 둘인데 %q가 저장됨", got)
	}
	// E②가 경로를 기록하지 못한 짝 요청(보호 값이 든 경로·길이 초과 — 실제 경로도 비교용 경로도 없음)은 주장과 맞춰 볼 수 없다.
	// 경로를 비운 주장과도 맞지 않는다(빈 값끼리 같다고 보지 않는다). 질의만 붙은 요청은 비교용 경로가 있어 맞춘다(compare_path_pick_test).
	// (실제 경로가 기록된 다른 요청이 주장과 같으면 그 요청은 주장 요청으로 고를 수 있다 — 경로 없는 짝 요청은 아니다.)
	candidate, call := evidenceCall(t, "call-two-resources", "bola", pairOnX)
	call.Call.Observations[1].RequestPath, call.Call.Observations[1].RequestComparePath = "", ""
	if row, ok := storedAttempts(t, candidate, []e2runner.TrustedResult{call}, candidate)["call-two-resources"]; ok &&
		(row.EvidencePick == EvidencePickPair || row.Source.Observation.AttemptRef == "attempt-2") {
		t.Fatalf("실제 경로 없는 짝 요청이 저장됨: %+v", row)
	}
	call.Call.Observations[0].RequestPath, call.Call.Observations[0].RequestComparePath = "", ""
	if rows := storedAttempts(t, candidate, []e2runner.TrustedResult{call}, candidate); len(rows) != 0 {
		t.Fatalf("실제 경로 없는 요청만 남았는데 저장됨: %+v", rows)
	}
	candidate.ClaimedPath = ""
	if rows := storedAttempts(t, candidate, []e2runner.TrustedResult{call}, candidate); len(rows) != 0 {
		t.Fatalf("경로 없는 주장이 경로 없는 짝 요청과 맞음: %+v", rows)
	}
	// 형식이 틀린 주장은 후보 검증도 거부한다(둘 다 있거나 둘 다 없어야 하고, 경로에 질의가 없어야 한다).
	for name, claim := range map[string][2]string{"경로만 없음": {"GET", ""}, "메서드만 없음": {"", evidenceBookPath}, "질의 든 경로": {"GET", evidenceBookPath + "?x=1"}, "소문자 메서드": {"get", evidenceBookPath}} {
		bad, _ := evidenceCall(t, "call-two-resources", "bola", pairOnX)
		bad.ClaimedMethod, bad.ClaimedPath = claim[0], claim[1]
		if bad.Validate() == nil {
			t.Fatalf("%s: 후보 검증이 형식 틀린 주장을 받아들임", name)
		}
	}
	unclaimed, _ := evidenceCall(t, "call-two-resources", "bola", pairOnX)
	unclaimed.ClaimedMethod, unclaimed.ClaimedPath = "", ""
	if err := unclaimed.Validate(); err != nil {
		t.Fatalf("주장 없는 후보가 유효하지 않음: %v", err)
	}
}

// 고른 시도라도 저장 조건(전송·감사·응답 완료, 허용)에 안 맞거나 그 호출에 없으면 저장하지 않는다.
func TestSelectedEvidencePickedAttemptMustBeStorable(t *testing.T) {
	requests := []evidenceRequest{
		{sequence: 1, method: "GET", status: 200, account: evidenceAccountA, url: evidenceBookURL},
		{sequence: 2, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL, valueOwner: evidenceAccountA},
	}
	candidate, call := evidenceCall(t, "call-pick", "bola", requests)
	pick := map[string]EvidencePick{"call-pick": {AttemptRef: "attempt-2", By: EvidencePickPair, CandidateID: 45}}
	if rows, err := ProjectTrustedSelectedPicked(candidate.TaskID, candidate.RunRef, []e2runner.TrustedResult{call}, picksOf(pick)); err != nil || len(rows) != 1 {
		t.Fatalf("기준 고르기가 저장되지 않음 count=%d err=%v", len(rows), err)
	}
	for name, change := range map[string]func(*e2proxy.HTTPObservation){
		"전송 안 됨":  func(o *e2proxy.HTTPObservation) { o.ForwardAttempted = false },
		"감사 안 끝남": func(o *e2proxy.HTTPObservation) { o.AuditComplete = false },
		"응답 미완료":  func(o *e2proxy.HTTPObservation) { o.ResponseComplete = false },
		"거부된 요청":  func(o *e2proxy.HTTPObservation) { o.Decision = "denied" },
	} {
		c, bad := evidenceCall(t, "call-pick", "bola", requests)
		change(&bad.Call.Observations[1])
		if rows, err := ProjectTrustedSelectedPicked(c.TaskID, c.RunRef, []e2runner.TrustedResult{bad}, picksOf(pick)); err != nil || len(rows) != 0 {
			t.Fatalf("%s: 끝나지 않은 시도가 저장됨 count=%d err=%v", name, len(rows), err)
		}
	}
	for name, picks := range map[string]map[string]EvidencePick{
		"없는 시도":   {"call-pick": {AttemptRef: "attempt-99", By: EvidencePickPair, CandidateID: 45}},
		"빈 시도":    {"call-pick": {By: EvidencePickPair, CandidateID: 45}},
		"후보 없음":   {"call-pick": {AttemptRef: "attempt-2", By: EvidencePickPair}},
		"모르는 근거":  {"call-pick": {AttemptRef: "attempt-2", By: "guess", CandidateID: 45}},
		"근거 없음":   {"call-pick": {AttemptRef: "attempt-2"}},
		"다른 호출 것": {"call-other": {AttemptRef: "attempt-2", By: EvidencePickPair, CandidateID: 45}},
	} {
		if rows, err := ProjectTrustedSelectedPicked(candidate.TaskID, candidate.RunRef, []e2runner.TrustedResult{call}, picksOf(picks)); err != nil || len(rows) != 0 {
			t.Fatalf("%s: 관찰이 저장됨 count=%d err=%v", name, len(rows), err)
		}
	}
	// 같은 시도 참조가 둘이면 어느 쪽인지 모른다.
	c, twice := evidenceCall(t, "call-pick", "bola", requests)
	twice.Call.Observations[0].AttemptRef = "attempt-2"
	if rows, err := ProjectTrustedSelectedPicked(c.TaskID, c.RunRef, []e2runner.TrustedResult{twice}, picksOf(pick)); err != nil || len(rows) != 0 {
		t.Fatalf("둘인 시도 참조가 저장됨 count=%d err=%v", len(rows), err)
	}
}

// 같은 CallRef 결과가 둘 이상이면 짝 또는 주장 요청이 있더라도 어느 결과인지 모른다. 한쪽이 저장 조건에서 빠져도
// 나머지 결과를 원본으로 남기지 않는다.
func TestSelectedEvidenceDuplicateCallRefStoresNothing(t *testing.T) {
	for name, owner := range map[string]string{"pair": evidenceAccountA, "claim": ""} {
		candidate, call := evidenceCall(t, "call-duplicate", "bola", []evidenceRequest{
			{sequence: 1, method: "GET", status: 200, account: evidenceAccountA, url: evidenceBookURL},
			{sequence: 2, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL, valueOwner: owner},
		})
		invalid := call
		invalid.ProcessDrained = false
		for _, calls := range [][]e2runner.TrustedResult{{call, invalid}, {call, invalid, invalid}} {
			picks := SelectedEvidenceAttempts([]db.DiagnosticCandidate{candidate}, calls, evidenceObjectLevel, FunctionLevelCandidate, evidenceDeclaredObject)
			if pickCount(picks) != 0 {
				t.Fatalf("%s: 중복 CallRef를 골랐음: %+v", name, picks)
			}
			if rows, err := ProjectTrustedSelectedPicked(candidate.TaskID, candidate.RunRef, calls, picksOf(map[string]EvidencePick{"call-duplicate": {AttemptRef: "attempt-2", By: EvidencePickPair, CandidateID: candidate.ID}})); err != nil || len(rows) != 0 {
				t.Fatalf("%s: 중복 CallRef 결과가 남음: rows=%+v err=%v", name, rows, err)
			}
		}
	}
}

// 요청이 1건인 호출은 짝과 상관없이 지금처럼 그 관찰이 저장되고, 그 호출의 후보는 모두 그 관찰을 원본으로 읽는다.
func TestSelectedEvidenceSingleRequestCallUnchanged(t *testing.T) {
	candidate, call := evidenceCall(t, "call-single", "sql_injection", []evidenceRequest{
		{sequence: 7, method: "GET", status: 200, account: evidenceAccountA, url: evidenceMeURL},
	})
	picks := map[string]EvidencePick{"call-single": {AttemptRef: "attempt-99", By: EvidencePickPair, CandidateID: 45}}
	rows, err := ProjectTrustedSelectedPicked(candidate.TaskID, candidate.RunRef, []e2runner.TrustedResult{call}, picksOf(picks))
	if err != nil || len(rows) != 1 || rows[0].EvidencePick != "" || rows[0].Source.Observation.AttemptRef != "attempt-7" {
		t.Fatalf("요청 1건 호출의 저장이 바뀜: rows=%+v err=%v", rows, err)
	}
	if !CandidateOwnsStoredObservation(candidate, rows[0], false) || !CandidateOwnsStoredObservation(candidate, rows[0], true) {
		t.Fatal("요청 1건 호출의 관찰을 그 호출 후보가 못 읽음")
	}
	foreign := candidate
	foreign.CallRef = "call-elsewhere"
	if CandidateOwnsStoredObservation(foreign, rows[0], false) {
		t.Fatal("다른 호출 후보가 관찰을 읽음")
	}
	for name, change := range map[string]func(*StoredObservationV2){
		"모르는 근거":      func(r *StoredObservationV2) { r.EvidencePick, r.EvidenceCandidateID = "guess", 45 },
		"후보 없는 고른 행":  func(r *StoredObservationV2) { r.EvidencePick = EvidencePickPair },
		"고르지 않았는데 후보": func(r *StoredObservationV2) { r.EvidenceCandidateID = 45 },
	} {
		bad := rows[0]
		change(&bad)
		if ValidSelectedStoredObservation(candidate.TaskID, candidate.RunRef, bad) {
			t.Fatalf("%s: 유효한 행으로 읽힘", name)
		}
	}
}

// Host 증빙은 시도 하나에 묶인다. 고른 시도의 증빙일 때만 싣는다.
func TestSelectedEvidenceKeepsOnlyMatchingProof(t *testing.T) {
	candidate, call := evidenceCall(t, "call-proof", "bola", []evidenceRequest{
		{sequence: 1, method: "GET", status: 200, account: evidenceAccountA, url: evidenceBookURL},
		{sequence: 2, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL, valueOwner: evidenceAccountA},
	})
	call.SelectedProof = &e2runner.SelectedAuditProof{}
	call.SelectedProof.Event.AttemptID = "attempt-1"
	if row := storedAttempts(t, candidate, []e2runner.TrustedResult{call}, candidate)["call-proof"]; row.Source.Observation.AttemptRef != "attempt-2" || row.SelectedProof != nil {
		t.Fatalf("다른 시도의 증빙이 실림: %+v", row)
	}
	call.SelectedProof.Event.AttemptID = "attempt-2"
	if row := storedAttempts(t, candidate, []e2runner.TrustedResult{call}, candidate)["call-proof"]; row.SelectedProof == nil {
		t.Fatal("고른 시도의 증빙이 빠짐")
	}
}

// 한 호출 안에서 B가 같은 요청(같은 URL)을 다시 보내 E②가 둘 다 다른 계정 값으로 표시하면(#1211 뒤) 한 요청으로 보고 순번이
// 가장 앞선 B 요청을 고르고 같은 요청 건수를 남긴다. URL·요청 계정·값 주인 계정 집합이 하나라도 다르거나 관찰이 잘렸으면
// 고르지 않는다. 같은 경로라도 URL이 다른 짝(질의 값이 다른 객체)은 다른 객체라 묶지 않는다(감독 2026-12-09 D5).
func TestSelectedEvidenceSameRequestRepeat(t *testing.T) {
	repeat := func() []evidenceRequest {
		return []evidenceRequest{
			{sequence: 1, method: "POST", status: 200, url: evidenceLoginURL, login: true},
			{sequence: 2, method: "GET", status: 200, account: evidenceAccountA, url: evidenceBookURL},
			{sequence: 4, method: "POST", status: 200, url: evidenceLoginURL, login: true},
			{sequence: 5, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL, valueOwner: evidenceAccountA},
			{sequence: 6, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL, valueOwner: evidenceAccountA},
		}
	}
	stored := func(requests []evidenceRequest, claimPath string, edit func(*e2runner.TrustedResult)) (StoredObservationV2, bool) {
		t.Helper()
		candidate, call := evidenceCall(t, "call-repeat", "bola", requests)
		candidate.ClaimedMethod, candidate.ClaimedPath = "GET", claimPath
		if edit != nil {
			edit(&call)
		}
		row, ok := storedAttempts(t, candidate, []e2runner.TrustedResult{call}, candidate)["call-repeat"]
		if ok && (row.EvidenceCandidateID != candidate.ID || !CandidateOwnsStoredObservation(candidate, row, true)) {
			t.Fatalf("저장 관찰이 후보에 결속되지 않음: %+v", row)
		}
		return row, ok
	}
	row, ok := stored(repeat(), evidenceBookPath, nil)
	if !ok || row.Source.Observation.AttemptRef != "attempt-5" || row.EvidencePick != EvidencePickPairRepeat || row.EvidenceGroupSize != 2 {
		t.Fatalf("같은 요청 반복의 첫째: ok=%v row=%+v", ok, row)
	}
	// 관찰 순서가 순번 순서와 달라도 순번이 가장 앞선 것을 고른다.
	reversed := repeat()
	reversed[3], reversed[4] = reversed[4], reversed[3]
	if row, ok := stored(reversed, evidenceBookPath, nil); !ok || row.Source.Observation.AttemptRef != "attempt-5" || row.EvidenceGroupSize != 2 {
		t.Fatalf("순서 바꾼 반복의 첫째: ok=%v row=%+v", ok, row)
	}
	three := append(repeat(), evidenceRequest{sequence: 7, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL, valueOwner: evidenceAccountA})
	if row, ok := stored(three, evidenceBookPath, nil); !ok || row.Source.Observation.AttemptRef != "attempt-5" || row.EvidenceGroupSize != 3 {
		t.Fatalf("세 번 보낸 요청: ok=%v row=%+v", ok, row)
	}
	for name, edit := range map[string]func([]evidenceRequest) []evidenceRequest{
		// C 계정도 A의 값을 실어 짝이 되지만(A가 같은 URL을 보냄) B와 다른 계정이다.
		"요청 계정 다름":   func(r []evidenceRequest) []evidenceRequest { r[4].account = evidenceAccountC; return r },
		"값 주인 집합 다름": func(r []evidenceRequest) []evidenceRequest { r[4].moreOwners = []string{evidenceAccountC}; return r },
		"순번 같음":      func(r []evidenceRequest) []evidenceRequest { r[4].sequence = 5; return r },
	} {
		if row, ok := stored(edit(repeat()), evidenceBookPath, nil); ok {
			t.Fatalf("%s: 같은 요청 반복이 아닌데 %+v가 저장됨", name, row)
		}
	}
	// 관찰이 잘린 호출은 보지 못한 요청이 있어 같은 요청 반복인지 모른다.
	if row, ok := stored(repeat(), evidenceBookPath, func(c *e2runner.TrustedResult) { c.Call.ObservationsTruncated = true }); ok {
		t.Fatalf("잘린 호출에서 %+v가 저장됨", row)
	}
	// 같은 경로인데 URL이 다른 짝 둘(질의 값이 다른 객체)은 어느 객체인지 몰라 고르지 않는다. E②는 질의 있는 요청의 실제 경로를
	// 비우고 비교용 경로만 남기며, 근거 고르기는 그 비교용 경로로 주장과 맞춘다(이슈 #1214) — 둘 다 주장과 맞지만 묶지 않는다.
	keys := []string{"report_id"}
	twoObjects := []evidenceRequest{
		{sequence: 2, method: "GET", status: 200, account: evidenceAccountA, url: evidenceReport1URL, queryKeys: keys},
		{sequence: 3, method: "GET", status: 200, account: evidenceAccountA, url: evidenceReport2URL, queryKeys: keys},
		{sequence: 5, method: "GET", status: 200, account: evidenceAccountB, url: evidenceReport1URL, valueOwner: evidenceAccountA, queryKeys: keys},
		{sequence: 6, method: "GET", status: 200, account: evidenceAccountB, url: evidenceReport2URL, valueOwner: evidenceAccountA, queryKeys: keys},
	}
	if row, ok := stored(twoObjects, evidenceReportPath, nil); ok {
		t.Fatalf("다른 객체 둘의 짝에서 %+v가 저장됨", row)
	}
	// 주장과 메서드가 다른 짝은 반복에 들지 않는다: 남은 하나는 지금처럼 하나뿐인 짝으로 고른다.
	head := repeat()
	head[4].method = "HEAD"
	if row, ok := stored(head, evidenceBookPath, nil); !ok || row.Source.Observation.AttemptRef != "attempt-5" || row.EvidencePick != EvidencePickPair || row.EvidenceGroupSize != 0 {
		t.Fatalf("메서드 다른 짝이 섞인 호출: ok=%v row=%+v", ok, row)
	}
}

// 같은 요청 반복 표시와 건수의 모양이 맞지 않는 저장 행·고르기는 무효다(하나뿐인 짝에 건수, 반복에 건수 없음·1, 표시 없이 건수).
func TestStoredEvidenceGroupSizeShape(t *testing.T) {
	candidate, call := evidenceCall(t, "call-repeat", "bola", []evidenceRequest{
		{sequence: 2, method: "GET", status: 200, account: evidenceAccountA, url: evidenceBookURL},
		{sequence: 5, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL, valueOwner: evidenceAccountA},
		{sequence: 6, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL, valueOwner: evidenceAccountA},
	})
	row, ok := storedAttempts(t, candidate, []e2runner.TrustedResult{call}, candidate)["call-repeat"]
	if !ok || row.EvidencePick != EvidencePickPairRepeat {
		t.Fatalf("기준 반복 행: ok=%v %+v", ok, row)
	}
	for name, bad := range map[string]func(StoredObservationV2) StoredObservationV2{
		"반복에 건수 없음":  func(r StoredObservationV2) StoredObservationV2 { r.EvidenceGroupSize = 0; return r },
		"반복에 건수 1":   func(r StoredObservationV2) StoredObservationV2 { r.EvidenceGroupSize = 1; return r },
		"하나뿐인 짝에 건수": func(r StoredObservationV2) StoredObservationV2 { r.EvidencePick = EvidencePickPair; return r },
		"주장 요청에 건수":  func(r StoredObservationV2) StoredObservationV2 { r.EvidencePick = EvidencePickClaim; return r },
		"표시 없이 건수": func(r StoredObservationV2) StoredObservationV2 {
			r.EvidencePick, r.EvidenceCandidateID = "", 0
			return r
		},
		"반복에 후보 없음": func(r StoredObservationV2) StoredObservationV2 { r.EvidenceCandidateID = 0; return r },
		"모르는 표시":    func(r StoredObservationV2) StoredObservationV2 { r.EvidencePick = "cross_account_pair_group"; return r },
		"세션 없는 짝에 건수": func(r StoredObservationV2) StoredObservationV2 {
			r.EvidencePick = EvidencePickAnonymousClaimPair
			return r
		},
		"세션 없는 요청에 건수": func(r StoredObservationV2) StoredObservationV2 {
			r.EvidencePick = EvidencePickAnonymousClaimRequest
			return r
		},
	} {
		if ValidSelectedStoredObservation(candidate.TaskID, candidate.RunRef, bad(row)) {
			t.Fatalf("%s: 무효 모양이 유효로 읽힘", name)
		}
	}
	for name, pick := range map[string]EvidencePick{
		"반복에 건수 1":       {AttemptRef: "attempt-5", By: EvidencePickPairRepeat, CandidateID: candidate.ID, GroupSize: 1},
		"하나뿐인 짝에 건수":     {AttemptRef: "attempt-5", By: EvidencePickPair, CandidateID: candidate.ID, GroupSize: 2},
		"모르는 표시":         {AttemptRef: "attempt-5", By: "cross_account_pair_group", CandidateID: candidate.ID, GroupSize: 2},
		"세션 없는 반복에 건수 1": {AttemptRef: "attempt-5", By: EvidencePickAnonymousClaimPairRepeat, CandidateID: candidate.ID, GroupSize: 1},
	} {
		rows, err := ProjectTrustedSelectedPicked(candidate.TaskID, candidate.RunRef, []e2runner.TrustedResult{call}, picksOf(map[string]EvidencePick{"call-repeat": pick}))
		if err != nil || len(rows) != 0 {
			t.Fatalf("%s: 모양이 틀린 고르기가 저장됨: %d %v", name, len(rows), err)
		}
	}
}

// 같은 요청 반복 판정의 조건 하나하나(저장 단계 검사와 겹치지 않게 고르기 결과로 본다).
func TestSameRequestRepeatedConditions(t *testing.T) {
	base := func() []CrossAccountRequest {
		return []CrossAccountRequest{
			{AttemptRef: "attempt-5", Method: "GET", Path: evidenceBookPath, Sequence: 5, URLDigest: evidenceBookURL, AccountRef: evidenceAccountB, ValueOwners: []string{evidenceAccountA}},
			{AttemptRef: "attempt-6", Method: "GET", Path: evidenceBookPath, Sequence: 6, URLDigest: evidenceBookURL, AccountRef: evidenceAccountB, ValueOwners: []string{evidenceAccountA}},
		}
	}
	if !sameRequestRepeated(base()) {
		t.Fatal("같은 요청 반복이 아님으로 읽힘")
	}
	for name, edit := range map[string]func([]CrossAccountRequest){
		"URL digest 빈 값": func(r []CrossAccountRequest) { r[0].URLDigest, r[1].URLDigest = "", "" },
		"순번 같음":          func(r []CrossAccountRequest) { r[1].Sequence = 5 },
		"순번 0":           func(r []CrossAccountRequest) { r[0].Sequence = 0 },
	} {
		r := base()
		edit(r)
		if sameRequestRepeated(r) {
			t.Fatalf("%s: 같은 요청 반복으로 읽힘", name)
		}
	}
	// 고르기 단계에서 잘린 호출은 반복이어도 고르지 않는다(저장 단계 검사와 따로 본다).
	requests := []evidenceRequest{
		{sequence: 2, method: "GET", status: 200, account: evidenceAccountA, url: evidenceBookURL},
		{sequence: 5, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL, valueOwner: evidenceAccountA},
		{sequence: 6, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL, valueOwner: evidenceAccountA},
	}
	candidate, call := evidenceCall(t, "call-repeat", "bola", requests)
	if pick := pickOf(SelectedEvidenceAttempts([]db.DiagnosticCandidate{candidate}, []e2runner.TrustedResult{call}, evidenceObjectLevel, FunctionLevelCandidate, evidenceDeclaredObject), "call-repeat"); pick.By != EvidencePickPairRepeat || pick.GroupSize != 2 {
		t.Fatalf("기준 반복 고르기: %+v", pick)
	}
	call.Call.ObservationsTruncated = true
	if pick, ok := pickAt(SelectedEvidenceAttempts([]db.DiagnosticCandidate{candidate}, []e2runner.TrustedResult{call}, evidenceObjectLevel, FunctionLevelCandidate, evidenceDeclaredObject), "call-repeat"); ok {
		t.Fatalf("잘린 호출에서 고름: %+v", pick)
	}
	// 값 주인 계정 집합은 순서와 상관없이 같으면 같다.
	requests[1].moreOwners, requests[2].valueOwner, requests[2].moreOwners = []string{evidenceAccountC}, evidenceAccountC, []string{evidenceAccountA}
	candidate, call = evidenceCall(t, "call-repeat", "bola", requests)
	if pick := pickOf(SelectedEvidenceAttempts([]db.DiagnosticCandidate{candidate}, []e2runner.TrustedResult{call}, evidenceObjectLevel, FunctionLevelCandidate, evidenceDeclaredObject), "call-repeat"); pick.By != EvidencePickPairRepeat || pick.AttemptRef != "attempt-5" {
		t.Fatalf("값 주인 순서만 다른 반복: %+v", pick)
	}
}
