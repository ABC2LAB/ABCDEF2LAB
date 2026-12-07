package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/report"
)

// 후보 유형 분기(작업 지시 §3·§3.4): 객체 수준은 수평, 기능 수준은 수직, 둘 다 적힌 모호한 후보는 어느 판정기에도 넣지 않는다.
func TestAccessPolicyKindOfSeparatesAmbiguous(t *testing.T) {
	cases := []struct {
		labels []string
		want   string
	}{
		{[]string{"idor", "주문 조회", ""}, AccessPolicyObject},
		{[]string{"broken_access", "", "Object-Level authorization"}, AccessPolicyObject},
		{[]string{"access_control", "", "다른 회원 주문 노출"}, AccessPolicyObject},
		{[]string{"bfla", "", "관리자 목록"}, AccessPolicyFunction},
		{[]string{"access_control", "function-level", "관리자 기능"}, AccessPolicyFunction},
		{[]string{"idor", "", "BFLA 겸 관리자 주문 조회"}, AccessPolicyAmbiguous},
		{[]string{"bola", "privilege escalation", ""}, AccessPolicyAmbiguous},
		{[]string{"xss", "", "반사형 스크립트"}, ""},
		{[]string{"sqli", "", ""}, ""},
	}
	for _, c := range cases {
		if got := AccessPolicyKindOf(c.labels...); got != c.want {
			t.Errorf("%v: %q want %q", c.labels, got, c.want)
		}
	}
}

// 후보 종류는 후보 도구의 종류 칸이 먼저다(결정안 docs/access-review-followup-decision.md §2). 후속 검토를 받을 수 있는지, 보고서
// 분류가 무엇인지가 칸 값을 따르고, 칸 없는 후보만 유형 낱말을 따른다.
func TestCandidateAccessPolicyKindFieldFirst(t *testing.T) {
	for name, tc := range map[string]struct {
		kind, vulnClass string
		want            string
		review          bool
		class           string
	}{
		"field object korean class":      {db.CandidateAccessKindObject, "다른 사용자 책 열람", AccessPolicyObject, true, report.AccessClassBOLA},
		"field function korean class":    {db.CandidateAccessKindFunction, "관리자 기능 사용", AccessPolicyFunction, true, report.AccessClassBFLA},
		"field function ambiguous words": {db.CandidateAccessKindFunction, "BFLA 겸 IDOR", AccessPolicyFunction, true, report.AccessClassBFLA},
		"field function object words":    {db.CandidateAccessKindFunction, "IDOR/BOLA", AccessPolicyFunction, true, report.AccessClassBFLA},
		"field none object words":        {db.CandidateAccessKindNone, "IDOR/BOLA", "", false, ""},
		"no field object words":          {"", "IDOR/BOLA", AccessPolicyObject, true, report.AccessClassBOLA},
		"no field ambiguous words":       {"", "BFLA 겸 IDOR", AccessPolicyAmbiguous, false, ""},
		"no field korean class":          {"", "다른 사용자 책 열람", "", false, ""},
	} {
		c := db.DiagnosticCandidate{VulnClass: tc.vulnClass, Name: "합성 후보", AccessKind: tc.kind}
		if got := CandidateAccessPolicyKind(c); got != tc.want {
			t.Errorf("%s: 종류 %q, 기대 %q", name, got, tc.want)
		}
		if got := AccessReviewCandidate(c); got != tc.review {
			t.Errorf("%s: 후속 검토 후보 %v, 기대 %v", name, got, tc.review)
		}
		class := ""
		if derived := accessClassOfCandidate(c); derived != nil {
			class = derived.Class
		}
		if class != tc.class {
			t.Errorf("%s: 보고서 분류 %q, 기대 %q", name, class, tc.class)
		}
	}
}

// 모호한 접근통제 후보는 e3/v1·llm/v1 둘 다 거절하고 선택 기록을 남기지 않는다(확인되지 않은 상태 + 사유).
func TestAccessKindAmbiguousRejectedPostgres(t *testing.T) {
	s, finding, _ := trafficEvidenceServer(t)
	stored, err := s.m.pg.GetFinding(finding.FindingID)
	if err != nil || stored.TaskID == nil {
		t.Fatal(err)
	}
	taskID := *stored.TaskID
	if err := saveDiagnosisSelectedVerificationPolicy(t.Context(), s.m.pg.DB, taskID, passiveRunRef); err != nil {
		t.Fatal(err)
	}
	ambiguous := storeAccessCandidate(t, s, taskID, accessCandidateFixture{vulnClass: "idor", name: "관리자 주문 조회 BFLA 겸 IDOR 의심",
		endpoint: "/api/admin/orders/7", attempt: "access-attempt-amb", call: "access-call-amb", sequence: 4})
	rows, err := s.m.ResolveTask(fmt.Sprint(taskID)).Store.ListDiagnosticCandidates(taskID, passiveRunRef, 4)
	if err != nil || len(rows) != 1 {
		t.Fatalf("candidate read: count=%d err=%v", len(rows), err)
	}
	var envelope struct {
		Trusted e2runner.TrustedResult `json:"trusted"`
	}
	if err := json.Unmarshal([]byte(rows[0].Evidence), &envelope); err != nil {
		t.Fatal(err)
	}
	trusted := envelope.Trusted
	trusted.ProcessDrained, trusted.ProxyDrained, trusted.Execution.AuditComplete = true, true, true
	state := requestApprovalRunState{RunRef: passiveRunRef, Phase: "closed", Outcome: "completed", DrainComplete: true}
	if err := saveDiagnosisRunRecordGoal(t.Context(), s.m.pg.DB, taskID, state, nil, nil, nil, []e2runner.TrustedResult{trusted}); err != nil {
		t.Fatal(err)
	}
	owner := &verificationOwnerEndpoint{task: fmt.Sprint(taskID)}
	for _, method := range []string{`,"method":"e3/v1"`, ""} {
		body := fmt.Sprintf(`{"request_id":"ambiguous-review","evidence_digest":"%s"%s}`, rows[0].EvidenceDigest, method)
		req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/api/product/tasks/%d/candidates/%d/verifications", taskID, ambiguous), strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		candidateVerificationHTTP(w, req, s.m.pg.DB, func(*http.Request) (string, error) { return "ARTEX", nil }, owner)
		if w.Code != 409 || !strings.Contains(w.Body.String(), "access_kind_ambiguous") {
			t.Fatalf("ambiguous candidate %q: status=%d body=%s", method, w.Code, w.Body.String())
		}
	}
	var requests int
	if err := s.m.pg.QueryRowContext(t.Context(), `SELECT count(*) FROM diagnostic_candidate_verification_requests WHERE candidate_id=$1`, ambiguous).Scan(&requests); err != nil || requests != 0 {
		t.Fatalf("ambiguous candidate gained a request row: count=%d err=%v", requests, err)
	}
}
