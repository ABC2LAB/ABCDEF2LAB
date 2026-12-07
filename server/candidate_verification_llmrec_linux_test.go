//go:build linux

package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/Autumn-27/artex/llmrec"
	"github.com/Autumn-27/artex/modelguard"
)

// candidateRecordRows는 이 프로필의 llm_records 행이다(행 전체 JSON에 needle이 든 행 수와 함께).
func candidateRecordRows(t *testing.T, pg *db.DB, profile, needle string) ([]db.LLMRecord, int) {
	t.Helper()
	rows, err := pg.Query(`SELECT id FROM llm_records WHERE profile_name=$1 ORDER BY id`, profile)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) != nil {
			t.Fatal("record id unreadable")
		}
		ids = append(ids, id)
	}
	_ = rows.Close()
	out := make([]db.LLMRecord, 0, len(ids))
	for _, id := range ids {
		rec, err := pg.GetLLMRecord(id)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, *rec)
	}
	var leaked int
	if needle != "" {
		if err := pg.QueryRow(`SELECT count(*) FROM llm_records r WHERE profile_name=$1 AND strpos(row_to_json(r)::text,$2)>0`, profile, needle).Scan(&leaked); err != nil {
			t.Fatal(err)
		}
	}
	return out, leaked
}

// 선택 후보 분석·최종 판정 호출은 설치 입력 llm_records를 켠 때만 기록되고, 원본 회차·일꾼 이름·검증 요청에 묶인다. 꺼지면
// 제공자를 감싸지 않는다. 사용량 행(llm_usage)과 요청 예산 회계는 켬·꺼짐이 같고, 보내기 전 검사에 막힌 호출은 행이 없다.
func TestSelectedCandidateModelLLMRecordsPostgres(t *testing.T) {
	s, _, _ := trafficEvidenceServer(t)
	if err := s.m.pg.EnsureLLMRecordsTable(); err != nil {
		t.Fatal(err)
	}
	c := syntheticCandidateAssessmentContext(t)
	var calls atomic.Int64
	var fail atomic.Bool
	modelHost := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if fail.Load() {
			http.Error(w, "synthetic upstream failure", http.StatusBadGateway)
			return
		}
		verdict := CandidateFinalVerdict{Version: "selected/final-v1", CandidateID: 1, Verdict: "confirmed", Claim: "Observed defect",
			NormalExplanation: "Normal case considered", Reason: "Independent observations agree", Limitations: "Only one read path",
			Remediation: "Remove disclosure", VerificationCriteria: "Repeat the read", Sources: []candidateVerificationSourceRef{
				{CallRef: "original-call", AttemptRef: "original-attempt", ObservationDigest: strings.Repeat("a", 64)},
				{CallRef: "followup-call", AttemptRef: "followup-attempt", ObservationDigest: strings.Repeat("b", 64)},
			}}
		content, _ := json.Marshal(verdict)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "synthetic-final", "object": "chat.completion", "model": "local:selected-record-test",
			"choices": []any{map[string]any{"index": 0, "message": map[string]any{"role": "assistant", "content": string(content)}, "finish_reason": "stop"}},
			"usage":   map[string]int{"prompt_tokens": 120, "completion_tokens": 70, "total_tokens": 190}})
	}))
	defer modelHost.Close()
	const apiKey = "synthetic-local-record-key"
	profile := &db.LLMProfile{Name: fmt.Sprintf("selected-record-test-%d", time.Now().UnixNano()), Format: "openai", Model: "local:selected-record-test",
		BaseURL: modelHost.URL + "/v1", APIKey: apiKey, Streaming: false, ContextWindowK: 64, MaxTokens: 512,
		ThinkingType: "enabled", ReasoningEffort: "high"}
	profileID, err := s.m.pg.SaveProfile(profile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = s.m.pg.DeleteProfile(profileID)
		_, _ = s.m.pg.Exec(`DELETE FROM llm_records WHERE profile_name=$1`, profile.Name)
	})
	manifestDir := t.TempDir()
	if os.Chmod(manifestDir, 0700) != nil {
		t.Fatal("synthetic manifest directory unavailable")
	}
	manifestPath := filepath.Join(manifestDir, "models.json")
	manifest := fmt.Sprintf(`{"version":1,"profiles":[{"profile_id":%d,"format":"openai","model":"local:selected-record-test","base_url":%q,"addresses":["127.0.0.1"]}]}`, profileID, profile.BaseURL)
	if os.WriteFile(manifestPath, []byte(manifest), 0600) != nil {
		t.Fatal("synthetic manifest unavailable")
	}
	keyDir := t.TempDir()
	jwtKey := strings.Repeat("6e", 32)
	if os.Chmod(keyDir, 0700) != nil || os.WriteFile(filepath.Join(keyDir, jwtKeyFilename), []byte(jwtKey+"\n"), 0600) != nil {
		t.Fatal("synthetic jwt key unavailable")
	}
	newModel := func(records bool) (*SelectedCandidateModel, *FirstDiagnosisModelBudget) {
		t.Helper()
		budget, err := NewFirstDiagnosisModelBudget(diagnosisprep.Budget{ModelRequests: 1, InputTokens: 65536, OutputTokens: 512, DurationSeconds: 180}, 65536, 512,
			func(diagnosisprep.ModelUsage) error { return nil })
		if err != nil {
			t.Fatal(err)
		}
		model, err := NewSelectedCandidateModel(t.Context(), s.m.pg.DB, profileID, FirstDiagnosisModelOptions{Mode: "local_only", LocalManifestPath: manifestPath, Budget: budget, KeyDir: keyDir, LLMRecords: records})
		if err != nil {
			t.Fatal(err)
		}
		return model, budget
	}
	usageRows := func() int {
		t.Helper()
		var n int
		if err := s.m.pg.QueryRow(`SELECT count(*) FROM llm_usage WHERE profile_name=$1`, profile.Name).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	admit := func(context.Context) error { return nil }

	// 꺼짐: 감싸지 않고 행이 없다.
	offModel, offBudget := newModel(false)
	if _, wrapped := offModel.provider.(*llmrec.Recorder); wrapped || offModel.records {
		t.Fatal("records off must keep the provider unwrapped")
	}
	if got, err := offModel.Assess(t.Context(), c, admit); err != nil || got.Verdict != "confirmed" {
		t.Fatalf("records off final verdict: %+v %v", got, err)
	}
	if rows, _ := candidateRecordRows(t, s.m.pg, profile.Name, ""); len(rows) != 0 {
		t.Fatalf("records off wrote %d rows", len(rows))
	}

	// 켬: 최종 판정 1회 = 행 1개, 원본 회차·일꾼·검증 요청 결속, 판정·회계는 꺼짐과 같다.
	onModel, onBudget := newModel(true)
	if _, wrapped := onModel.provider.(*llmrec.Recorder); !wrapped || !onModel.records {
		t.Fatal("records on must wrap the provider")
	}
	got, err := onModel.Assess(t.Context(), c, admit)
	if err != nil || got.Verdict != "confirmed" {
		t.Fatalf("records on changed the final verdict: %+v %v", got, err)
	}
	if on, off := onBudget.Snapshot(), offBudget.Snapshot(); on.Requests != off.Requests || on.InputTokens != off.InputTokens || on.OutputTokens != off.OutputTokens || on.CostUSDMicros != off.CostUSDMicros {
		t.Fatalf("records changed request accounting: on=%+v off=%+v", on, off)
	}
	rows, leaked := candidateRecordRows(t, s.m.pg, profile.Name, jwtKey)
	wantSession := fmt.Sprintf("candidate-%d-%s", c.Original.RequestID, candidateVerdictRecordWorker)
	if len(rows) != 1 || leaked != 0 || rows[0].TaskID != fmt.Sprint(c.Original.TaskID) || rows[0].Worker != candidateVerdictRecordWorker ||
		rows[0].SessionID != wantSession || rows[0].Status != "ok" || rows[0].Error != "" || rows[0].InputTokens != 120 || rows[0].OutputTokens != 70 {
		t.Fatalf("final verdict record = %+v (rows=%d leaked=%d)", rows, len(rows), leaked)
	}
	var reqBody, respBody struct {
		Format string `json:"format"`
		Text   string `json:"text"`
	}
	if json.Unmarshal([]byte(rows[0].RequestBody), &reqBody) != nil || json.Unmarshal([]byte(rows[0].ResponseBody), &respBody) != nil ||
		reqBody.Format != "llmrec_text_v1" || respBody.Format != "llmrec_text_v1" ||
		!strings.Contains(reqBody.Text, "followup-call") || !strings.Contains(reqBody.Text, `"thinking":{"type":"enabled","effort":"high"}`) ||
		!strings.Contains(respBody.Text, "Independent observations agree") || rows[0].RawRequest != "" || rows[0].RawResponse != "" {
		t.Fatal("final verdict bodies are not llmrec_text_v1 envelopes of the sent request and answer")
	}
	if _, apiKeyRows := candidateRecordRows(t, s.m.pg, profile.Name, apiKey); apiKeyRows != 0 {
		t.Fatal("model API key reached llm_records")
	}

	// 켬: 분석 호출은 같은 원본 회차에 candidate_analysis로 묶인다(응답이 분석 모양이 아니어도 호출 기록은 남는다).
	analysisModel, _ := newModel(true)
	analysisContext := c.Original
	analysisContext.OriginalObservation = nil // 원본 관찰 없는 선택(합성 문맥에 저장 관찰 행이 없다)
	before := calls.Load()
	if _, err := analysisModel.Analyze(t.Context(), analysisContext, admit); err == nil || calls.Load() != before+1 {
		t.Fatal("synthetic final-verdict answer must not parse as an analysis proposal")
	}
	rows, _ = candidateRecordRows(t, s.m.pg, profile.Name, "")
	wantSession = fmt.Sprintf("candidate-%d-%s", c.Original.RequestID, candidateAnalysisRecordWorker)
	if len(rows) != 2 || rows[1].TaskID != fmt.Sprint(c.Original.TaskID) || rows[1].Worker != candidateAnalysisRecordWorker || rows[1].SessionID != wantSession || rows[1].Status != "ok" {
		t.Fatalf("analysis record = %+v", rows)
	}

	// 켬: 제공자 HTTP 실패는 고정 사유 코드만 남고 본문은 없다. 다시 보내지 않는다.
	fail.Store(true)
	failModel, _ := newModel(true)
	before = calls.Load()
	if _, err := failModel.Assess(t.Context(), c, admit); !errors.Is(err, ErrCandidateModelUnavailable) {
		t.Fatalf("provider failure = %v", err)
	}
	fail.Store(false)
	rows, _ = candidateRecordRows(t, s.m.pg, profile.Name, "")
	if calls.Load() != before+1 || len(rows) != 3 || rows[2].Status != "error" || rows[2].Error != "http_server_error" || rows[2].RequestBody != "" || rows[2].ResponseBody != "" {
		t.Fatalf("failed call record = %+v calls=%d", rows, calls.Load()-before)
	}

	// 켬: 보내기 전 검사에 막힌 호출은 제공자·기록기 모두에 닿지 않는다.
	blockedModel, blockedBudget := newModel(true)
	if err := blockedBudget.ModelInputGuard().Add(modelguard.SourceRuleCredential, []byte("followup-call")); err != nil {
		t.Fatal(err)
	}
	before = calls.Load()
	if _, err := blockedModel.Assess(t.Context(), c, admit); !errors.Is(err, ErrModelInputProtectedValue) {
		t.Fatalf("protected final verdict request = %v", err)
	}
	if rows, _ = candidateRecordRows(t, s.m.pg, profile.Name, ""); calls.Load() != before || len(rows) != 3 {
		t.Fatalf("blocked call reached provider=%d or recorder rows=%d", calls.Load()-before, len(rows))
	}
	if usageRows() != 0 {
		t.Fatal("selected candidate records wrote metering rows")
	}
}

// 외부 모델(OpenRouter) 후보 모델도 켠 때만 기록 전용 감싸기를 쓴다(HTTP 상태는 OpenRouter 상태 칸에서 읽는다). 시험은 외부로
// 보내지 않으므로 제공자 호출 없이 감싸기 선택만 본다(행 규칙은 llmrec 시험이 본다).
func TestSelectedCandidateOpenRouterModelLLMRecordsWrapPostgres(t *testing.T) {
	s, _, _ := trafficEvidenceServer(t)
	profile := &db.LLMProfile{Name: fmt.Sprintf("selected-record-or-%d", time.Now().UnixNano()), Format: "openai", Model: llmpolicy.OpenRouterDefaultModel,
		BaseURL: llmpolicy.OpenRouterBaseURL, APIKey: "sk-or-v1-synthetic-record-key", Streaming: false, ContextWindowK: 256, MaxTokens: 4096}
	profileID, err := s.m.pg.SaveProfile(profile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.m.pg.DeleteProfile(profileID) })
	manifestDir := t.TempDir()
	if os.Chmod(manifestDir, 0700) != nil {
		t.Fatal("synthetic manifest directory unavailable")
	}
	manifest := map[string]any{"version": 1, "profile_id": profileID, "format": "openai", "base_url": llmpolicy.OpenRouterBaseURL, "model": llmpolicy.OpenRouterDefaultModel, "provider_slug": "parasail/fp8", "expected_provider_name": "Parasail", "approval_id": "synthetic-owned-approval", "expires_at": time.Now().Add(time.Hour).UTC(), "strict_privacy_ack": true, "account_spend_cap_ack": true, "max_requests": 2, "max_input_tokens": 524288, "max_output_tokens": 8192, "max_cost_usd_micros": 1000000, "max_input_tokens_per_call": 262144, "max_output_tokens_per_call": 4096, "timeout_seconds": 30, "max_concurrent": 1, "max_input_price_usd_micros_per_million": 150000, "max_output_price_usd_micros_per_million": 1000000}
	raw, _ := json.Marshal(manifest)
	manifestPath := filepath.Join(manifestDir, "model.json")
	if os.WriteFile(manifestPath, raw, 0600) != nil {
		t.Fatal("synthetic manifest unavailable")
	}
	for _, records := range []bool{false, true} {
		policy, policyErr := llmpolicy.LoadOpenRouterManifestFile(manifestPath)
		budget, err := newFirstDiagnosisOpenRouterBudget(diagnosisprep.Budget{ModelRequests: 1, InputTokens: 262144, OutputTokens: 4096, CostUSDMicros: 100000, DurationSeconds: 180}, 262144, 4096,
			manifestPath, policy, policyErr, func(diagnosisprep.ModelUsage) error { return nil })
		if err != nil {
			t.Fatal("synthetic external budget", err)
		}
		model, err := NewSelectedCandidateModel(t.Context(), s.m.pg.DB, profileID, FirstDiagnosisModelOptions{Mode: "openrouter", OpenRouterManifestPath: manifestPath, Budget: budget, LLMRecords: records})
		if err != nil {
			t.Fatal(err)
		}
		if _, wrapped := model.provider.(*llmrec.Recorder); wrapped != records || model.records != records {
			t.Fatalf("records=%v: OpenRouter candidate provider wrapped=%v", records, wrapped)
		}
	}
}
