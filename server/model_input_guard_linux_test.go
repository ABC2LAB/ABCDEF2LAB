package server

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisprep"
	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e3contract"
	"github.com/Autumn-27/artex/internal/diagnosticlog"
	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/Autumn-27/artex/modelguard"
	"github.com/Autumn-27/norma/llm"
)

func guardTestBudget(t *testing.T) *FirstDiagnosisModelBudget {
	t.Helper()
	b, err := NewFirstDiagnosisModelBudget(diagnosisprep.Budget{ModelRequests: 4, InputTokens: 4 * 65536, OutputTokens: 512}, 65536, 128, func(diagnosisprep.ModelUsage) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	return b
}

var guardTestConfig = agent.Config{Format: llm.FormatOpenAI, ContextWindowK: 64, MaxTokens: 128}

type guardTestValue struct {
	src modelguard.Source
	// value는 목록에 넣는 값, inPrompt는 모델 요청에 실을 모양, leaks는 기록에 나오면 안 되는 글들이다.
	value    []byte
	inPrompt string
	leaks    []string
}

// guardTestValues는 표의 출처마다 합성 값 하나다(실제 비밀이 아니다).
func guardTestValues(t *testing.T) []guardTestValue {
	t.Helper()
	marker, err := e3contract.NewMarker(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rawMarker := marker.Reveal()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	pemFile := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	seedHex := hex.EncodeToString(key.Seed())
	body := base64.StdEncoding.EncodeToString(der)
	text := func(src modelguard.Source, v string) guardTestValue {
		return guardTestValue{src: src, value: []byte(v), inPrompt: v, leaks: []string{v, hex.EncodeToString([]byte(v)), base64.StdEncoding.EncodeToString([]byte(v))}}
	}
	values := []guardTestValue{
		text(modelguard.SourceOpenRouterAPIKey, "sk-or-v1-synthetic-openrouter-key-0001"),
		text(modelguard.SourceRuleCredential, "Bearer synthetic-rule-token-0002"),
		{src: modelguard.SourceE3Marker, value: rawMarker, inPrompt: strings.ToUpper(string(rawMarker)), leaks: []string{string(rawMarker), strings.ToUpper(string(rawMarker))}},
		text(modelguard.SourceJWTKey, strings.Repeat("ab", 32)),
		{src: modelguard.SourceE2CAKey, value: pemFile, inPrompt: seedHex, leaks: []string{seedHex, body, base64.StdEncoding.EncodeToString(key.Seed())}},
		text(modelguard.SourceE2JournalKey, strings.Repeat("c3", 16)),
		text(modelguard.SourceE2RemoteToken, strings.Repeat("d4", 32)),
		text(modelguard.SourceAdminPasswordEnv, "synthetic-admin-password-0008"),
	}
	if len(values) != len(modelguard.Kinds()) {
		t.Fatalf("시험 값 %d개, 표 종류 %d개", len(values), len(modelguard.Kinds()))
	}
	return values
}

// 보내기 전 검사: 출처마다 값이 든 요청은 예약 전에 거부되고(사용량 회계 그대로), 회차 멈춤 함수가 한 번 불리고, 진단 로그에는
// 고정 사유와 종류만 남는다(값 · hex · base64 없음). 그 뒤 깨끗한 요청도 받지 않는다. 기록기(llmrec)를 쓰지 않는 경로다 —
// 기록이 꺼진 공식 측정 회차에서도 같다.
func TestModelInputGuardStopsBeforeReserveForEveryKind(t *testing.T) {
	for _, tc := range guardTestValues(t) {
		kind, _ := modelguard.KindOf(tc.src)
		t.Run(string(kind), func(t *testing.T) {
			logger, err := diagnosticlog.Create(t.TempDir(), "run", 1, "run")
			if err != nil {
				t.Fatal(err)
			}
			ctx := diagnosticlog.With(t.Context(), logger)
			b := guardTestBudget(t)
			var stops atomic.Int32
			if err := b.ConfigureProtectedValueStop(func() { stops.Add(1) }); err != nil {
				t.Fatal(err)
			}
			if err := b.ModelInputGuard().Add(tc.src, tc.value); err != nil {
				t.Fatal(err)
			}
			req := llm.CompletionRequest{System: []string{"you are a tester"}, Messages: []llm.Message{llm.UserText("tool output: " + tc.inPrompt)}}
			if _, err := b.reserve(ctx, guardTestConfig, &req); !errors.Is(err, ErrModelInputProtectedValue) {
				t.Fatalf("보호 값이 든 요청 = %v", err)
			}
			clean := llm.CompletionRequest{Messages: []llm.Message{llm.UserText("nothing protected here")}}
			if _, err := b.reserve(ctx, guardTestConfig, &clean); !errors.Is(err, ErrModelInputProtectedValue) {
				t.Fatalf("멈춘 뒤 깨끗한 요청 = %v", err)
			}
			if u := b.Snapshot(); u.Requests != 0 || !u.UsageKnown || u.ReservedInputTokens != 0 {
				t.Fatalf("거부한 요청이 예약됨: %+v", u)
			}
			if stops.Load() != 1 {
				t.Fatalf("회차 멈춤 %d번", stops.Load())
			}
			if err := logger.Close(); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(logger.Path())
			if err != nil {
				t.Fatal(err)
			}
			log := string(raw)
			if !strings.Contains(log, `"reason_code":"model_input_protected_value"`) || !strings.Contains(log, `"protected_kind":"`+string(kind)+`"`) ||
				strings.Count(log, `"model_request_denied"`) != 1 {
				t.Fatal("진단 로그에 사유 · 종류가 한 번 남지 않음")
			}
			for _, leak := range tc.leaks {
				if strings.Contains(log, leak) {
					t.Fatal("진단 로그에 보호 값이 남음")
				}
			}
		})
	}
}

// 깨끗한 요청은 그대로 예약되고, 멈춤 함수가 없는 예산(회차 밖 후보 검증)은 그 호출만 거부한다.
func TestModelInputGuardPassesCleanAndRefusesOnlyCallWithoutStop(t *testing.T) {
	b := guardTestBudget(t)
	if err := b.ModelInputGuard().Add(modelguard.SourceJWTKey, []byte(strings.Repeat("ef", 32))); err != nil {
		t.Fatal(err)
	}
	clean := llm.CompletionRequest{Messages: []llm.Message{llm.UserText("nothing protected here")}}
	call, err := b.reserve(t.Context(), guardTestConfig, &clean)
	if err != nil || b.settle(call, llm.Usage{InputTokens: 1, OutputTokens: 1}, nil) != nil {
		t.Fatal("깨끗한 요청이 거부됨", err)
	}
	dirty := llm.CompletionRequest{Messages: []llm.Message{llm.UserText(strings.Repeat("ef", 32))}}
	if _, err := b.reserve(t.Context(), guardTestConfig, &dirty); !errors.Is(err, ErrModelInputProtectedValue) {
		t.Fatalf("멈춤 함수 없는 예산의 보호 값 요청 = %v", err)
	}
	if u := b.Snapshot(); u.Requests != 1 || !u.UsageKnown {
		t.Fatalf("회계가 바뀜: %+v", u)
	}
	// 멈춤 함수는 첫 호출 전에 한 번만 건다.
	if b.ConfigureProtectedValueStop(func() {}) == nil {
		t.Fatal("호출 뒤에 멈춤 함수를 받음")
	}
	fresh := guardTestBudget(t)
	if fresh.ConfigureProtectedValueStop(func() {}) != nil || fresh.ConfigureProtectedValueStop(func() {}) == nil || fresh.ConfigureProtectedValueStop(nil) == nil {
		t.Fatal("멈춤 함수 설정 규칙이 틀림")
	}
}

// 결정 (나): Bearer 토큰 · Basic 비밀번호는 짧으면 시작 거부, Basic 아이디 · 짧은 쿠키 값은 검사에서 빼고, 헤더 원문 전체는
// 늘 검사하되 8바이트 미만이면 건너뛴다(그 안의 토큰 · 비밀번호는 조각 규칙이 거부).
func TestRuleCredentialFloorDecisionB(t *testing.T) {
	basic := func(user, password string) string {
		return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+password))
	}
	pass := []http.Header{
		{"Cookie": {"lang=ko; sid=synthetic-session-value"}},
		{"Authorization": {basic("admin", "synthetic-password")}},
	}
	// 원문이 8바이트 미만인 헤더(쿠키 하나 lang=ko)는 시작을 막지 않고 검사에서도 빠진다.
	shortRaw := modelguard.NewList()
	if err := protectRuleCredentials(t.Context(), shortRaw, []e2proxy.Rule{{CredentialHeaders: http.Header{"Cookie": {"lang=ko"}}}}); err != nil {
		t.Fatalf("짧은 헤더 원문이 시작을 막음: %v", err)
	}
	if _, found := shortRaw.Find([]byte(`{"text":"lang=ko"}`)); found {
		t.Fatal("짧은 헤더 원문이 검사에 들어감")
	}
	for _, headers := range pass {
		guard := modelguard.NewList()
		if err := protectRuleCredentials(t.Context(), guard, []e2proxy.Rule{{CredentialHeaders: headers}}); err != nil {
			t.Fatalf("정상 규칙 자격이 거부됨: %v", err)
		}
		for _, harmless := range []string{`{"text":"lang=ko"}`, `{"text":"user admin logged in"}`} {
			if _, found := guard.Find([]byte(harmless)); found {
				t.Fatal("짧은 쿠키 값 · Basic 아이디가 회차를 멈춤")
			}
		}
		for _, vs := range headers {
			if _, found := guard.Find([]byte(`{"text":"` + vs[0] + `"}`)); !found {
				t.Fatal("헤더 원문 전체를 검사하지 않음")
			}
		}
	}
	guard := modelguard.NewList()
	_ = protectRuleCredentials(t.Context(), guard, []e2proxy.Rule{{CredentialHeaders: pass[1]}})
	if _, found := guard.Find([]byte(`{"text":"synthetic-password"}`)); !found {
		t.Fatal("Basic 비밀번호를 검사하지 않음")
	}
	if _, found := guard.Find([]byte(`{"text":"synthetic-session-value"}`)); found {
		t.Fatal("다른 규칙의 값이 섞임")
	}
	for name, headers := range map[string]http.Header{
		"짧은 Bearer":     {"Authorization": {"Bearer short"}},
		"짧은 Basic 비밀번호": {"Authorization": {basic("synthetic-user", "pw")}},
	} {
		err := protectRuleCredentials(t.Context(), modelguard.NewList(), []e2proxy.Rule{{CredentialHeaders: headers}})
		kind, _ := modelguard.ErrorKind(err)
		if !errors.Is(err, ErrProtectedValueTooShort) || kind != modelguard.KindRuleCredential {
			t.Fatalf("%s = %v (%q)", name, err, kind)
		}
		if strings.Contains(err.Error(), "Bearer short") || strings.Contains(err.Error(), "synthetic-user") {
			t.Fatalf("%s: 오류에 값이 실림", name)
		}
	}
}

// 시작 전 거부는 진단 로그에 사유와 종류만 남긴다.
func TestProtectModelInputTooShortLogsKindOnly(t *testing.T) {
	logger, err := diagnosticlog.Create(t.TempDir(), "run", 1, "run")
	if err != nil {
		t.Fatal(err)
	}
	ctx := diagnosticlog.With(t.Context(), logger)
	err = protectModelInput(ctx, modelguard.NewList(), "model_profile", modelguard.SourceOpenRouterAPIKey, false, []byte("sk-0001"))
	if !errors.Is(err, ErrProtectedValueTooShort) {
		t.Fatalf("짧은 API 키 = %v", err)
	}
	if err := logger.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(logger.Path())
	if err != nil {
		t.Fatal(err)
	}
	log := string(raw)
	if !strings.Contains(log, `"reason_code":"protected_value_too_short"`) || !strings.Contains(log, `"protected_kind":"llm_api_key"`) || strings.Contains(log, "sk-0001") {
		t.Fatal("시작 거부 기록이 틀림")
	}
	// 로컬 모델 자리표시 값과 외부 모델이 아닌 키는 넣지 않는다.
	if openRouterAPIKey(true, agent.Config{APIKey: LocalModelAPIKeyPlaceholder}) != nil || openRouterAPIKey(false, agent.Config{APIKey: "sk-or-v1-long-enough"}) != nil ||
		string(openRouterAPIKey(true, agent.Config{APIKey: "sk-or-v1-long-enough"})) != "sk-or-v1-long-enough" {
		t.Fatal("API 키 고르기가 틀림")
	}
}

// 진단 로그 어휘가 표의 종류를 모두 받는다(표에 줄을 더하면 어휘도 같이 더해야 한다).
func TestDiagnosticLogAcceptsEveryProtectedKind(t *testing.T) {
	logger, err := diagnosticlog.Create(t.TempDir(), "run", 1, "run")
	if err != nil {
		t.Fatal(err)
	}
	kinds := modelguard.Kinds()
	slices.Sort(kinds)
	for _, kind := range kinds {
		if err := logger.Record(diagnosticlog.Event{Component: "server", Event: "model_request_denied", Stage: "model_call", Status: "denied", ReasonCode: ModelInputProtectedValueReason, ProtectedKind: string(kind)}); err != nil {
			t.Fatalf("%s 기록 거부: %v", kind, err)
		}
	}
	if logger.Record(diagnosticlog.Event{Component: "server", Event: "model_request_denied", ProtectedKind: "synthetic_value"}) == nil {
		t.Fatal("표에 없는 종류를 받음")
	}
	_ = logger.Close()
}

// E② 정책을 적재할 때 CA 개인키 · 저널 키가 회차 목록에 들어간다(E② 획득 전).
func TestLoadE2HTTPRuntimeOptionsAddsPolicySecretsToModelGuard(t *testing.T) {
	cfg, _, policy := e2HostPolicyFixture(t)
	// 미래 소켓 경로 상한 때문에 상태 디렉터리는 짧은 경로에 둔다(TestE2HTTPFileFactoryRejectsNativeSocketOverflowBeforeAcquisition).
	state, err := os.MkdirTemp("/var/tmp", "e2mg-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(state) })
	policy.StateDir = state
	rawPolicy, err := json.Marshal(policy)
	if err != nil || os.WriteFile(cfg.PolicyFile, rawPolicy, 0600) != nil {
		t.Fatal("정책 파일을 쓰지 못함", err)
	}
	authorityCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	guard := modelguard.NewList()
	input := E2HTTPFileOptions{PolicyFile: cfg.PolicyFile, Authority: &e2HTTPPolicyAuthorityFixture{ctx: authorityCtx}, Supervisor: &e2HTTPSupervisorFixture{}, ModelGuard: guard}
	if options, err := LoadE2HTTPRuntimeOptions(t.Context(), input); err != nil || options.Acquire == nil {
		t.Fatal("정책 적재 실패", err)
	}
	keyFile, err := os.ReadFile(filepath.Join(cfg.AuthorityRoot, policy.CAKey.File))
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(keyFile)
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	checks := map[string]string{"CA 개인키 본문": base64.StdEncoding.EncodeToString(block.Bytes)}
	if ed, ok := parsed.(ed25519.PrivateKey); ok {
		checks["CA 시드 hex"] = hex.EncodeToString(ed.Seed())
	}
	auditKey, err := os.ReadFile(filepath.Join(cfg.AuthorityRoot, policy.AuditKey.File))
	if err != nil {
		t.Fatal(err)
	}
	checks["저널 키"] = string(auditKey)
	for name, text := range checks {
		if _, found := guard.Find([]byte(`{"text":"` + text + `"}`)); !found {
			t.Fatalf("%s가 목록에 없음", name)
		}
	}
	// 목록이 없는 적재(평가 eval-e2 등)는 지금처럼 동작한다.
	input.ModelGuard = nil
	if options, err := LoadE2HTTPRuntimeOptions(t.Context(), input); err != nil || options.Acquire == nil {
		t.Fatal("목록 없는 정책 적재 실패", err)
	}
}

// 회차 밖 후보 최종 판정(SelectedCandidateModel.Assess)도 같은 reserve를 지난다: 보호 값이 든 요청은 모델에 닿지 않고 그 호출만
// 거부한다(멈춤 함수 없음). 후보 분석(Analyze)은 같은 모델 · 같은 reserve 줄을 쓴다.
func TestSelectedCandidateModelGuardStopsBeforeProviderPostgres(t *testing.T) {
	s, _, _ := trafficEvidenceServer(t)
	c := syntheticCandidateAssessmentContext(t)
	var calls atomic.Int64
	modelHost := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		http.Error(w, "synthetic model must not be called", http.StatusTeapot)
	}))
	defer modelHost.Close()
	profile := &db.LLMProfile{Name: fmt.Sprintf("selected-guard-test-%d", time.Now().UnixNano()), Format: "openai", Model: "local:selected-guard-test",
		BaseURL: modelHost.URL + "/v1", APIKey: LocalModelAPIKeyPlaceholder, Streaming: false, ContextWindowK: 64, MaxTokens: 512}
	profileID, err := s.m.pg.SaveProfile(profile)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.m.pg.DeleteProfile(profileID) })
	manifestDir := t.TempDir()
	if os.Chmod(manifestDir, 0700) != nil {
		t.Fatal("synthetic manifest directory unavailable")
	}
	manifestPath := filepath.Join(manifestDir, "models.json")
	manifest := fmt.Sprintf(`{"version":1,"profiles":[{"profile_id":%d,"format":"openai","model":"local:selected-guard-test","base_url":%q,"addresses":["127.0.0.1"]}]}`, profileID, profile.BaseURL)
	if os.WriteFile(manifestPath, []byte(manifest), 0600) != nil {
		t.Fatal("synthetic manifest unavailable")
	}
	budget, err := NewFirstDiagnosisModelBudget(diagnosisprep.Budget{ModelRequests: 1, InputTokens: 65536, OutputTokens: 512, DurationSeconds: 180}, 65536, 512,
		func(diagnosisprep.ModelUsage) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	// 회차 밖 후보 모델은 서버 없이 만들어지므로 관리 API 토큰 서명 원본을 키 디렉터리에서 읽어 넣는다. 못 읽으면 만들지 않는다.
	keyDir := t.TempDir()
	if os.Chmod(keyDir, 0700) != nil {
		t.Fatal("synthetic key directory unavailable")
	}
	if _, err := NewSelectedCandidateModel(t.Context(), s.m.pg.DB, profileID, FirstDiagnosisModelOptions{Mode: "local_only", LocalManifestPath: manifestPath, Budget: budget, KeyDir: keyDir}); !errors.Is(err, ErrCandidateModelUnavailable) {
		t.Fatalf("jwt.key 없는 키 디렉터리 = %v", err)
	}
	jwtKey := strings.Repeat("9f", 32)
	if os.WriteFile(filepath.Join(keyDir, jwtKeyFilename), []byte(jwtKey+"\n"), 0600) != nil {
		t.Fatal("synthetic jwt key unavailable")
	}
	model, err := NewSelectedCandidateModel(t.Context(), s.m.pg.DB, profileID, FirstDiagnosisModelOptions{Mode: "local_only", LocalManifestPath: manifestPath, Budget: budget, KeyDir: keyDir})
	if err != nil {
		t.Fatal(err)
	}
	if kind, found := budget.ModelInputGuard().Find([]byte(`{"k":"` + jwtKey + `"}`)); !found || kind != modelguard.KindAdminAPIToken {
		t.Fatal("후보 모델 목록에 jwt.key가 없음")
	}
	// 로컬 모델 자리표시 키는 목록에 넣지 않는다.
	if _, found := budget.ModelInputGuard().Find([]byte(`{"k":"` + LocalModelAPIKeyPlaceholder + `"}`)); found {
		t.Fatal("자리표시 키가 목록에 들어감")
	}
	// 요청에 실리는 관찰 참조를 보호 값으로 둔다(합성).
	if err := budget.ModelInputGuard().Add(modelguard.SourceRuleCredential, []byte("followup-call")); err != nil {
		t.Fatal(err)
	}
	if _, err := model.Assess(t.Context(), c, func(context.Context) error { return nil }); !errors.Is(err, ErrModelInputProtectedValue) {
		t.Fatalf("보호 값이 든 최종 판정 요청 = %v", err)
	}
	if calls.Load() != 0 || budget.Snapshot().Requests != 0 || !budget.Snapshot().UsageKnown {
		t.Fatalf("모델 호출 %d, 회계 %+v", calls.Load(), budget.Snapshot())
	}
}

// 평가 엔진 원격 E²: 권한 토큰은 엔진 서버 목록에 들어가고, 규칙 자격을 쓰는 protected_session_proposal은 원격으로 시작하지
// 않는다(규칙 자격 헤더가 eval-e2 프로세스에 있어 엔진 목록에 넣을 수 없다).
func TestRemoteE2GuardsTokenAndRefusesProtectedSessionMode(t *testing.T) {
	for _, mode := range []string{"preserve", string(e2proxy.HeaderProtectedSessionProposal)} {
		t.Run(mode, func(t *testing.T) {
			remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				described := e2RemoteDescribedFixture()
				described.HeaderMode = e2proxy.HeaderMode(mode)
				e2RemoteWrite(w, http.StatusOK, e2RemoteResponse{Describe: &described})
			}))
			defer remote.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			guard := modelguard.NewList()
			runtime, err := newE2RemoteRuntime(ctx, E2RemoteEngineOptions{URL: remote.URL, TokenFile: writeE2RemoteToken(t, e2RemoteTestToken), RequestTimeout: time.Second, DescribeTimeout: 2 * time.Second, modelGuard: guard})
			if mode == string(e2proxy.HeaderProtectedSessionProposal) {
				if err == nil || runtime != nil {
					t.Fatal("원격 protected_session_proposal이 시작됨")
				}
			} else if err != nil || runtime == nil {
				t.Fatal("원격 preserve 시작 실패", err)
			}
			if kind, found := guard.Find([]byte(`{"text":"` + e2RemoteTestToken + `"}`)); !found || kind != modelguard.KindE2AuthorityToken {
				t.Fatal("원격 E② 토큰이 목록에 없음")
			}
		})
	}
}

// 서버를 만들 때 관리 API 토큰의 서명 원본(jwt.key)과 관리자 비밀번호 평문(ARTEX_ADMIN_PASSWORD)이 서버 목록에 들어간다. 서버가
// 쓰지 않는 짧은 비밀번호는 넣지 않는다.
func TestServerConstructionGuardsJWTKeyAndAdminPassword(t *testing.T) {
	for _, tc := range []struct {
		password string
		listed   bool
	}{{"synthetic-admin-password-1", true}, {"short", false}} {
		t.Run(tc.password, func(t *testing.T) {
			t.Setenv(adminPasswordEnv, tc.password)
			m, err := NewManager(t.TempDir(), "")
			if err != nil {
				t.Skipf("전용 PostgreSQL 필요: %v", err)
			}
			t.Cleanup(func() { _ = m.Close() })
			// 비밀번호가 아직 없으면 서버가 이 값으로 관리자 비밀번호를 정한다. 같은 패키지의 뒤 시험이 그 해시로 토큰을 검증하지 않게
			// 시험이 끝나면 설정을 원래대로 되돌린다(서버 정리 뒤에 돌도록 먼저 건다).
			previous, had, err := m.pg.GetSetting(authPassKey)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if had {
					_ = m.pg.SetSetting(authPassKey, previous)
				} else if _, err := m.pg.Exec(`DELETE FROM settings WHERE key=$1`, authPassKey); err != nil {
					t.Error("관리자 비밀번호 설정을 되돌리지 못함", err)
				}
			})
			s := newTestServer(t, context.Background(), m, t.TempDir(), t.TempDir(), t.TempDir())
			if kind, found := s.modelInputGuard().Find([]byte(`{"t":"` + string(s.jwtKey) + `"}`)); !found || kind != modelguard.KindAdminAPIToken {
				t.Fatal("jwt.key가 서버 목록에 없음")
			}
			if _, found := s.modelInputGuard().Find([]byte(`{"t":"` + tc.password + `"}`)); found != tc.listed {
				t.Fatalf("관리자 비밀번호 목록 여부 %v, 기대 %v", found, tc.listed)
			}
		})
	}
}

// 정책 적재에 넘긴 회차 목록이 실제로 획득한 E② 실행까지 이어져, 확정 단계 표식을 등록하면 그 목록에 들어간다.
func TestAcquiredExecutionRegistersMarkerIntoModelGuard(t *testing.T) {
	cfg, _, policy := e2HostPolicyFixture(t)
	raw, err := json.Marshal(policy)
	if err != nil || os.WriteFile(cfg.PolicyFile, raw, 0600) != nil {
		t.Fatal("합성 정책 준비 실패")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	guard := modelguard.NewList()
	options, err := LoadE2HTTPRuntimeOptions(ctx, E2HTTPFileOptions{PolicyFile: cfg.PolicyFile, Authority: &e2HTTPPolicyAuthorityFixture{ctx: ctx}, Supervisor: &e2HTTPSupervisorFixture{}, ModelGuard: guard})
	if err != nil {
		t.Fatal("호스트 준비 실패", err)
	}
	lease, err := options.Acquire(ctx, E2HTTPRequest{TaskID: "11", TaskIDNumber: 11, ExplorationID: 27, IntentID: 31})
	if err != nil {
		t.Fatal("실제 실행 획득 실패", err)
	}
	t.Cleanup(func() {
		cleanup, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		_ = lease.Runner.Close(cleanup)
		_ = lease.Execution.Stop(cleanup)
		_ = lease.Release(cleanup)
	})
	marker, err := e3contract.NewMarker(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	value := marker.Reveal()
	defer clear(value)
	prompt := []byte(`{"text":"` + string(value) + `"}`)
	if _, found := guard.Find(prompt); found {
		t.Fatal("등록 전에 표식이 목록에 있음")
	}
	if err := lease.Execution.RegisterProgramMarker(value); err != nil {
		t.Fatal("표식 등록 실패", err)
	}
	if kind, found := guard.Find(prompt); !found || kind != modelguard.KindE3Marker {
		t.Fatal("획득한 실행의 표식이 회차 목록에 없음")
	}
}

// 회차 밖 후보 모델도 외부 모델(OpenRouter)이면 프로필 API 키를 그 요청 예산의 목록에 넣고, 짧은 키면 모델을 만들지 않는다.
func TestSelectedCandidateModelGuardsOpenRouterKeyPostgres(t *testing.T) {
	s, _, _ := trafficEvidenceServer(t)
	for _, tc := range []struct {
		key string
		ok  bool
	}{{"sk-or-v1-synthetic-candidate-key", true}, {"sk-0001", false}} {
		t.Run(tc.key, func(t *testing.T) {
			profile := &db.LLMProfile{Name: fmt.Sprintf("selected-guard-or-%d", time.Now().UnixNano()), Format: "openai", Model: llmpolicy.OpenRouterDefaultModel,
				BaseURL: llmpolicy.OpenRouterBaseURL, APIKey: tc.key, Streaming: false, ContextWindowK: 256, MaxTokens: 4096}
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
			// 외부 모델 예산은 그 매니페스트의 정책을 들고 있어야 한다(가격 재조회 없이 합성 정책으로).
			policy, policyErr := llmpolicy.LoadOpenRouterManifestFile(manifestPath)
			budget, err := newFirstDiagnosisOpenRouterBudget(diagnosisprep.Budget{ModelRequests: 1, InputTokens: 262144, OutputTokens: 4096, CostUSDMicros: 100000, DurationSeconds: 180}, 262144, 4096,
				manifestPath, policy, policyErr, func(diagnosisprep.ModelUsage) error { return nil })
			if err != nil {
				t.Fatal("합성 외부 예산", err)
			}
			model, err := NewSelectedCandidateModel(t.Context(), s.m.pg.DB, profileID, FirstDiagnosisModelOptions{Mode: "openrouter", OpenRouterManifestPath: manifestPath, Budget: budget})
			_, found := budget.ModelInputGuard().Find([]byte(`{"t":"` + tc.key + `"}`))
			if tc.ok && (err != nil || model == nil || !found) {
				t.Fatalf("외부 후보 모델: err=%v 목록=%v", err, found)
			}
			if !tc.ok && (!errors.Is(err, ErrCandidateModelUnavailable) || model != nil || found) {
				t.Fatalf("짧은 키 후보 모델: err=%v 목록=%v", err, found)
			}
		})
	}
}

// 회차 밖 후보 목록의 jwt.key 값은 서버가 서명에 쓰는 값과 같다(같은 파일 · 같은 함수 jwtSigningKeyOf). 서명 값 모양이 아니면
// 넣지 않고 오류다.
func TestCandidateJWTKeyMatchesServerSigningKey(t *testing.T) {
	keyDir, dataDir := t.TempDir(), t.TempDir()
	if os.Chmod(keyDir, 0700) != nil {
		t.Fatal("synthetic key directory unavailable")
	}
	path := filepath.Join(keyDir, jwtKeyFilename)
	if os.WriteFile(path, []byte("  "+strings.Repeat("7c", 32)+"\n"), 0600) != nil {
		t.Fatal("synthetic jwt key unavailable")
	}
	signing, err := loadOrCreateJWTKey(keyDir, dataDir)
	if err != nil {
		t.Fatal(err)
	}
	guard := modelguard.NewList()
	if err := protectCandidateJWTKey(t.Context(), guard, keyDir); err != nil {
		t.Fatal(err)
	}
	if _, found := guard.Find([]byte(`{"t":"` + string(signing) + `"}`)); !found {
		t.Fatal("후보 목록 값이 서버 서명 값과 다름")
	}
	if _, found := guard.Find([]byte(`{"t":"  ` + string(signing) + `\n"}`)); !found {
		t.Fatal("시험 전제")
	}
	if os.WriteFile(path, []byte("short-signing-key\n"), 0600) != nil {
		t.Fatal("synthetic jwt key unavailable")
	}
	if err := protectCandidateJWTKey(t.Context(), modelguard.NewList(), keyDir); err == nil {
		t.Fatal("서명 값 모양이 아닌 jwt.key를 받음")
	}
}
