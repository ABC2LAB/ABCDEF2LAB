package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/e2runner"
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
