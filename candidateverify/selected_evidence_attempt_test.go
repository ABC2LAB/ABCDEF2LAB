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
	// URL digest마다의 실제 경로(E② 관찰의 request_path). 로그인·목록·내 정보·책 둘.
	evidencePaths = map[string]string{
		evidenceLoginURL: "/users/v1/login", evidenceListURL: "/books/v1", evidenceMeURL: "/me",
		evidenceBookURL: evidenceBookPath, evidenceOtherURL: evidenceOtherPath,
	}
)

const (
	evidenceBookPath  = "/books/v1/quartz-atlas"
	evidenceOtherPath = "/books/v1/other-book"
)

type evidenceRequest struct {
	sequence   uint64
	method     string
	status     int
	account    string
	url        string
	valueOwner string
	login      bool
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
		o.RequestPath = evidencePaths[r.url]
		if r.valueOwner != "" {
			o.URLValueAccountRefs = []string{r.valueOwner}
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

func evidenceObjectLevel(c db.DiagnosticCandidate) bool {
	return strings.Contains(strings.ToLower(c.VulnClass), "bola")
}

func storedAttempts(t *testing.T, c db.DiagnosticCandidate, calls []e2runner.TrustedResult, candidates ...db.DiagnosticCandidate) map[string]StoredObservationV2 {
	t.Helper()
	rows, err := ProjectTrustedSelectedPicked(c.TaskID, c.RunRef, calls, SelectedEvidenceAttempts(candidates, calls, evidenceObjectLevel))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]StoredObservationV2{}
	for _, row := range rows {
		if !ValidSelectedStoredObservation(c.TaskID, c.RunRef, row) {
			t.Fatalf("저장 관찰이 유효하지 않음: %+v", row)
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
	// 같은 호출에 객체 수준 후보가 둘 이상이면 어느 후보의 근거인지 정할 수 없어 저장하지 않는다(순서와 상관없이).
	for _, both := range [][]db.DiagnosticCandidate{{candidate, sibling}, {sibling, candidate}, {candidate, sibling, sibling}} {
		if rows := storedAttempts(t, candidate, calls, both...); len(rows) != 0 {
			t.Fatalf("객체 수준 후보가 둘 이상인 호출에 관찰이 저장됨: %+v", rows)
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

// 같은 체인 후보 19의 호출 모양(합성): A의 생성·조회 요청에 계정 귀속이 없어(RequestAccountRef 빈 값) E②가 짝을 싣지 않았다.
// 프로그램이 고를 근거가 없으므로 추측하지 않고 지금처럼 저장하지 않는다.
func TestSelectedEvidenceObjectLevelWithoutPairStoresNothing(t *testing.T) {
	candidate, call := evidenceCall(t, "call-book-19", "IDOR/BOLA (Broken Object Level Authorization)", []evidenceRequest{
		{sequence: 39, method: "POST", status: 200, url: evidenceLoginURL, login: true},
		{sequence: 40, method: "POST", status: 200, url: evidenceLoginURL, login: true},
		{sequence: 41, method: "POST", status: 200, url: evidenceListURL},
		{sequence: 42, method: "GET", status: 200, url: evidenceBookURL},
		{sequence: 44, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL},
		{sequence: 45, method: "GET", status: 401, url: evidenceBookURL},
		{sequence: 49, method: "GET", status: 200, account: evidenceAccountB, url: evidenceMeURL},
	})
	if rows := storedAttempts(t, candidate, []e2runner.TrustedResult{call}, candidate); len(rows) != 0 {
		t.Fatalf("짝 기록 없는 객체 수준 후보에 관찰이 저장됨: %+v", rows)
	}
}

func TestSelectedEvidenceObjectLevelPairRules(t *testing.T) {
	pair := func(change func([]evidenceRequest) []evidenceRequest) int {
		requests := change([]evidenceRequest{
			{sequence: 1, method: "GET", status: 200, account: evidenceAccountA, url: evidenceBookURL},
			{sequence: 2, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL, valueOwner: evidenceAccountA},
			{sequence: 3, method: "GET", status: 200, account: evidenceAccountB, url: evidenceMeURL},
		})
		candidate, call := evidenceCall(t, "call-pair", "bola", requests)
		return len(storedAttempts(t, candidate, []e2runner.TrustedResult{call}, candidate))
	}
	if got := pair(func(r []evidenceRequest) []evidenceRequest { return r }); got != 1 {
		t.Fatalf("기준 짝이 저장되지 않음: %d", got)
	}
	for name, change := range map[string]func([]evidenceRequest) []evidenceRequest{
		"B 응답이 거부":  func(r []evidenceRequest) []evidenceRequest { r[1].status = http.StatusForbidden; return r },
		"A 응답이 거부":  func(r []evidenceRequest) []evidenceRequest { r[0].status = http.StatusNotFound; return r },
		"A가 다른 URL": func(r []evidenceRequest) []evidenceRequest { r[0].url = evidenceMeURL; return r },
		"A가 다른 메서드": func(r []evidenceRequest) []evidenceRequest { r[0].method = "POST"; return r },
		"B 자기 값":    func(r []evidenceRequest) []evidenceRequest { r[1].valueOwner = evidenceAccountB; return r },
		"B 계정 모름":   func(r []evidenceRequest) []evidenceRequest { r[1].account = ""; return r },
		"B 요청이 로그인": func(r []evidenceRequest) []evidenceRequest { r[1].login = true; return r },
		// B 쪽 요청이 둘이면 어느 쪽이 후보의 근거인지 모른다.
		"B 쪽 요청 둘": func(r []evidenceRequest) []evidenceRequest {
			return append(r, evidenceRequest{sequence: 4, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL, valueOwner: evidenceAccountA})
		},
	} {
		if got := pair(change); got != 0 {
			t.Fatalf("%s: 짝이 아닌데 관찰이 저장됨(%d)", name, got)
		}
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
	for name, claim := range map[string][2]string{
		"후보가 Y를 말함":    {"GET", evidenceOtherPath},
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
	// 주장과 같은 B 쪽 요청이 둘이면 어느 시도인지 모른다.
	twice := append(append([]evidenceRequest(nil), pairOnX...),
		evidenceRequest{sequence: 5, method: "GET", status: 200, account: evidenceAccountB, url: evidenceBookURL, valueOwner: evidenceAccountA})
	if got := stored(twice, "GET", evidenceBookPath); got != "" {
		t.Fatalf("주장과 같은 짝 요청이 둘인데 %q가 저장됨", got)
	}
	// E②가 실제 경로를 기록하지 못한 짝 요청(질의가 있거나 보호 값이 든 경로)은 주장과 맞춰 볼 수 없다. 경로를 비운 주장과도
	// 맞지 않는다(빈 값끼리 같다고 보지 않는다).
	candidate, call := evidenceCall(t, "call-two-resources", "bola", pairOnX)
	call.Call.Observations[1].RequestPath = ""
	if rows := storedAttempts(t, candidate, []e2runner.TrustedResult{call}, candidate); len(rows) != 0 {
		t.Fatalf("실제 경로 없는 짝 요청이 저장됨: %+v", rows)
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
	if rows, err := ProjectTrustedSelectedPicked(candidate.TaskID, candidate.RunRef, []e2runner.TrustedResult{call}, pick); err != nil || len(rows) != 1 {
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
		if rows, err := ProjectTrustedSelectedPicked(c.TaskID, c.RunRef, []e2runner.TrustedResult{bad}, pick); err != nil || len(rows) != 0 {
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
		if rows, err := ProjectTrustedSelectedPicked(candidate.TaskID, candidate.RunRef, []e2runner.TrustedResult{call}, picks); err != nil || len(rows) != 0 {
			t.Fatalf("%s: 관찰이 저장됨 count=%d err=%v", name, len(rows), err)
		}
	}
	// 같은 시도 참조가 둘이면 어느 쪽인지 모른다.
	c, twice := evidenceCall(t, "call-pick", "bola", requests)
	twice.Call.Observations[0].AttemptRef = "attempt-2"
	if rows, err := ProjectTrustedSelectedPicked(c.TaskID, c.RunRef, []e2runner.TrustedResult{twice}, pick); err != nil || len(rows) != 0 {
		t.Fatalf("둘인 시도 참조가 저장됨 count=%d err=%v", len(rows), err)
	}
}

// 요청이 1건인 호출은 짝과 상관없이 지금처럼 그 관찰이 저장되고, 그 호출의 후보는 모두 그 관찰을 원본으로 읽는다.
func TestSelectedEvidenceSingleRequestCallUnchanged(t *testing.T) {
	candidate, call := evidenceCall(t, "call-single", "sql_injection", []evidenceRequest{
		{sequence: 7, method: "GET", status: 200, account: evidenceAccountA, url: evidenceMeURL},
	})
	picks := map[string]EvidencePick{"call-single": {AttemptRef: "attempt-99", By: EvidencePickPair, CandidateID: 45}}
	rows, err := ProjectTrustedSelectedPicked(candidate.TaskID, candidate.RunRef, []e2runner.TrustedResult{call}, picks)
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
