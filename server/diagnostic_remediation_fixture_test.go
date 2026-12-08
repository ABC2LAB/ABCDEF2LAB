package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/followup"
	"github.com/Autumn-27/artex/oracle"
)

// serverRemediationFixture는 웹 조치 자료 파서 시험(web/src/lib/diagnosis/server-remediation-fixture.test.ts)이 읽는 서버 실제
// 응답이다. 이 시험이 만든 응답의 모양(칸 이름·형식·식별자 종류)이 고정 파일과 다르면 실패한다. 서버 모양을 바꿨으면
// ABC2LAB_UPDATE_REPORT_FIXTURE=1로 다시 뽑고 웹 시험을 돌린다 — 웹 파서가 새 모양을 받지 못하면 거기서 깨진다(12/2 #1097:
// 서버가 product-verdict 행을 더했는데 웹 파서가 거부해 보고서가 통째로 안 열렸다).
const serverRemediationFixture = "../web/src/lib/diagnosis/__fixtures__/server-remediation.json"

// 서버가 만드는 조치 자료(GET /api/report/diagnostic/remediation)를 E③ 확정 판정·저장한 조치·후속 실행 결과(fixed)가 있는
// 회차로 뽑는다. 후보 행과 제품 확정 판정 행이 같이 실린다.
func TestServerRemediationReportFixture(t *testing.T) {
	s, recorded, _ := trafficEvidenceServer(t)
	finding, err := s.m.pg.GetFinding(recorded.FindingID)
	if err != nil || finding.TaskID == nil {
		t.Fatal("fixture task missing")
	}
	task := *finding.TaskID
	diagnosticServerCandidate(t, s, task, "completed")
	verdict := storeProductVerdictKind(t, s.m.pg, task, "document", "revision-1", oracle.Confirmed)
	entryID := "product-verdict-" + strconv.FormatInt(verdict.VerdictID, 10)
	ctx := context.WithValue(t.Context(), diagnosticProductContextKey{}, diagnosticProductBinding{
		taskID: strconv.FormatInt(task, 10), jobID: productListJob,
		reader: fixedProductContext{productListContext(matchedProductSource(), nil)},
	})
	path := fmt.Sprintf("/api/report/diagnostic/remediation?task=%d&audience=internal", task)
	list := func() []byte {
		t.Helper()
		w := httptest.NewRecorder()
		s.listDiagnosticRemediation(w, httptest.NewRequest(http.MethodGet, path, nil).WithContext(ctx))
		if w.Code != http.StatusOK {
			t.Fatalf("remediation list status=%d", w.Code)
		}
		return w.Body.Bytes()
	}
	var before struct {
		Entries []diagnosticRemediationEntryDTO `json:"entries"`
	}
	if err := json.Unmarshal(list(), &before); err != nil {
		t.Fatal(err)
	}
	digest := ""
	for _, e := range before.Entries {
		if e.EntryID == entryID {
			digest = e.SourceDigest
		}
	}
	if digest == "" {
		t.Fatal("product verdict row missing")
	}
	w := httptest.NewRecorder()
	s.createDiagnosticRemediation(w, httptest.NewRequest(http.MethodPost, path,
		strings.NewReader(fmt.Sprintf(`{"entry_id":%q,"expected_source_digest":%q}`, entryID, digest))).WithContext(ctx))
	if w.Code != http.StatusOK {
		t.Fatalf("product remediation save status=%d", w.Code)
	}
	record, err := db.GetDiagnosticRemediationRecord(t.Context(), s.m.pg.DB, task, entryID)
	if err != nil || record == nil {
		t.Fatal("saved product remediation missing")
	}
	// 후속 실행(이행점검)이 fixed로 끝나도 원래 확정·저장 조치는 그대로다(조치 자료에는 후속 결과 칸이 없다).
	request, err := s.m.pg.CreateRemediationFollowupRequest(t.Context(), task, "ARTEX", "fixture-followup-001",
		[]db.FollowupSelection{{RecordID: record.ID, EntryID: entryID, OriginalDigest: record.Bundle.InputDigest}})
	if err != nil {
		t.Fatal(err)
	}
	plan := db.FollowupPlan{Digest: strings.Repeat("a", 64), ScopeDigest: strings.Repeat("b", 64), MaxRequests: 10, RequestTimeoutMS: 10000, ExpiresAt: time.Now().Add(time.Minute)}
	if err := s.m.pg.PlanRemediationFollowup(t.Context(), request.ID, plan); err != nil {
		t.Fatal(err)
	}
	if err := s.m.pg.AppendRemediationFollowupEvent(t.Context(), request.ID, "approved", "operator_approved", "approval-fixture", 0, ""); err != nil {
		t.Fatal(err)
	}
	run, err := s.m.pg.CreateTask("fixture remediation followup", "fixture read", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	// 실행 참조는 DB 전체에서 하나만 '실행 중'일 수 있다(remediation_followup_execution_run_once_idx). 같은 시험 DB를 다시 쓰면
	// 앞 실행이 남긴 행과 겹치므로 이 실행의 task 번호로 만든다(고정 파일은 값이 아니라 모양만 비교한다).
	runRef := "run-fixture-" + strconv.FormatInt(run.ID, 10)
	if err := s.m.pg.AppendRemediationFollowupEvent(t.Context(), request.ID, "running", "execution_started", "approval-fixture", run.ID, runRef); err != nil {
		t.Fatal(err)
	}
	result := db.FollowupResult{Position: 1, Outcome: followup.Fixed, Reason: followup.ReasonCrossReadDenied, RuleVersion: followup.Version,
		EvidenceDigest: strings.Repeat("c", 64), AuditRefs: []db.FollowupAuditRef{{CallRef: "call-fixture", AttemptRef: "attempt-fixture"}}}
	if err := s.m.pg.CompleteRemediationFollowup(t.Context(), request.ID, []db.FollowupResult{result}); err != nil {
		t.Fatal(err)
	}
	body := list()
	var got map[string]any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	kinds := remediationEntryKinds(got)
	if !kinds["candidate"] || !kinds["product-verdict"] {
		t.Fatalf("fixture rows %v", kinds)
	}
	if os.Getenv("ABC2LAB_UPDATE_REPORT_FIXTURE") == "1" {
		pretty, err := json.MarshalIndent(got, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(serverRemediationFixture), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(serverRemediationFixture, append(pretty, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	raw, err := os.ReadFile(serverRemediationFixture)
	if err != nil {
		t.Fatalf("고정 파일 없음 — ABC2LAB_UPDATE_REPORT_FIXTURE=1로 뽑는다: %v", err)
	}
	var fixture map[string]any
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	want, have := jsonShape(fixture), jsonShape(got)
	if strings.Join(want, "\n") != strings.Join(have, "\n") {
		t.Fatalf("서버 조치 자료 모양이 웹 고정 파일과 다르다 — ABC2LAB_UPDATE_REPORT_FIXTURE=1로 다시 뽑고 웹 파서 시험을 돌린다\n고정 파일만: %v\n지금 응답만: %v",
			setMinus(want, have), setMinus(have, want))
	}
	if strings.Join(sortedKeys(remediationEntryKinds(fixture)), ",") != strings.Join(sortedKeys(kinds), ",") {
		t.Fatalf("행 종류가 다르다: 고정 %v 지금 %v", remediationEntryKinds(fixture), kinds)
	}
}

// remediationEntryKinds는 응답 행의 식별자 종류(candidate·finding·verdict·product-verdict)다.
func remediationEntryKinds(v map[string]any) map[string]bool {
	out := map[string]bool{}
	entries, _ := v["entries"].([]any)
	for _, e := range entries {
		row, _ := e.(map[string]any)
		id, _ := row["entry_id"].(string)
		if i := strings.LastIndex(id, "-"); i > 0 {
			out[id[:i]] = true
		}
	}
	return out
}

// jsonShape는 값 하나의 모양을 "경로 형식" 줄 목록으로 편다. 배열 원소는 하나로 합치고(원소마다 다른 칸은 모두 남음),
// 숫자·글·참/거짓·null·객체·배열을 가른다. 값은 보지 않는다.
func jsonShape(v any) []string {
	set := map[string]bool{}
	var walk func(prefix string, v any)
	walk = func(prefix string, v any) {
		switch x := v.(type) {
		case map[string]any:
			set[prefix+" object"] = true
			for k, child := range x {
				walk(prefix+"."+k, child)
			}
		case []any:
			set[prefix+" array"] = true
			for _, child := range x {
				walk(prefix+"[]", child)
			}
		case string:
			set[prefix+" string"] = true
		case float64:
			set[prefix+" number"] = true
		case bool:
			set[prefix+" bool"] = true
		case nil:
			set[prefix+" null"] = true
		}
	}
	walk("$", v)
	return sortedKeys(set)
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func setMinus(a, b []string) []string {
	in := map[string]bool{}
	for _, x := range b {
		in[x] = true
	}
	out := []string{}
	for _, x := range a {
		if !in[x] {
			out = append(out, x)
		}
	}
	return out
}
