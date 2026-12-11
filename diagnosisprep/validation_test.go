package diagnosisprep

import (
	"encoding/json"
	"github.com/Autumn-27/artex/diagnosis"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCanonicalInputStrictLocalValidation(t *testing.T) {
	// http 대상도 받는다(C22). 기본 포트는 지운다.
	good := map[string]string{"http://example.test": "http://example.test/", "http://example.test:80/read": "http://example.test/read", "http://example.test:8080/read": "http://example.test:8080/read", "https://EXAMPLE.test:443": "https://example.test/", "https://example.test/read": "https://example.test/read", "https://[2001:db8::1]:8443/read": "https://[2001:db8::1]:8443/read"}
	for input, want := range good {
		t.Run(input, func(t *testing.T) {
			got, e := CanonicalInput(Input{TargetURL: input, ProfileID: "local"})
			if e != nil || got.TargetURL != want {
				t.Fatalf("%#v %v", got, e)
			}
		})
	}
	bad := []string{"ftp://example.test/", "ws://example.test/", "http://user@example.test/", "http://example.test/?x=1", "https://[owned.example]/", "https://[127.0.0.1]/", "https://2001:db8::1:443/", "file:///etc/passwd", "https://user@example.test/", "https://example.test/#", "https://example.test/?", "https://example.test/?x=1", "https://example.test/%2fread", "https://example.test/%252fread", "https://example.test/a/../b", "https://example.test/./b", "https://example.test//read", "https://example.test/\\read", "https://example.test./", "https://예제.test/", "https://127.1/", "https://2130706433/", "https://0177.0.0.1/", "https://0x7f000001/", "https://[::ffff:127.0.0.1]/", "https://[fe80::1%25eth0]/", "https://example.test:0443/", "https://example.test:/", "https://example.test:0/", "https://example.test:65536/", " https://example.test/", "https://example.test/\n", "https://example.test/a b"}
	for _, input := range bad {
		t.Run(input, func(t *testing.T) {
			if _, e := CanonicalInput(Input{TargetURL: input, ProfileID: "local"}); e == nil {
				t.Fatal("ambiguous URL accepted")
			}
		})
	}
}
func TestStrictJSONRejectsNonCanonicalFields(t *testing.T) {
	valid := `{"version":"diagnosis-preparation.v1","request_id":"r","command":"create","principal":"owner","idempotency_key":"key","input":{"target_url":"https://example.test/","profile_id":"local"}}`
	var request Request
	if e := strictDecode([]byte(valid), &request); e != nil {
		t.Fatal(e)
	}
	bad := []string{
		strings.Replace(valid, `"version"`, `"Version"`, 1),
		strings.Replace(valid, `"request_id":"r"`, `"request_id":"r","request_id":"r"`, 1),
		strings.Replace(valid, `"profile_id":"local"`, `"profile_id":"local","profile_id":"other"`, 1),
		strings.Replace(valid, `"profile_id":"local"`, `"profile_id":"local","file_path":"/secret"`, 1),
		strings.Replace(valid, `"profile_id":"local"`, `"profile_id":null`, 1),
		valid + " {}", valid + "\n{}",
	}
	for i, raw := range bad {
		if e := strictDecode([]byte(raw), new(Request)); e == nil {
			t.Fatalf("accepted malformed JSON %d", i)
		}
	}
}
func TestResponseFactsAndUnknownAreIndependent(t *testing.T) {
	base := Job{ID: "prep-job", Revision: 1, SourceDigest: strings.Repeat("a", 64), Input: Input{TargetURL: "https://example.test/", ProfileID: "local"}, State: Unknown, Phase: Closure, TaskID: "42", PreparationStarted: true, AuthorityState: AuthorityNotIssued}
	for _, drain := range []bool{false, true} {
		for _, result := range []bool{false, true} {
			j := base
			j.DrainComplete = drain
			j.ResultReady = result
			if !validJob(j) {
				t.Fatalf("unknown facts collapsed: drain %v result %v", drain, result)
			}
		}
	}
	bad := base
	bad.Started = true
	if validJob(bad) {
		t.Fatal("started without consumed authority accepted")
	}
	bad = base
	bad.TaskID = ""
	bad.ResultReady = true
	if validJob(bad) {
		t.Fatal("result without task accepted")
	}
	bad = base
	bad.State = Completed
	bad.DrainComplete = true
	bad.ResultReady = true
	if validJob(bad) {
		t.Fatal("completed without actual start accepted")
	}
	base.State = Failed
	base.DrainComplete = true
	if !validJob(base) {
		t.Fatal("closed preparation failure rejected")
	}
}
func TestRequestAndResponseShape(t *testing.T) {
	r := Request{Version: Version, RequestID: "r", Principal: "owner", Command: Stop, JobID: "prep-job", ExpectedRevision: 2}
	if ValidateRequest(r) != nil {
		t.Fatal("valid revision rejected")
	}
	r.ExpectedRevision = 0
	if ValidateRequest(r) == nil {
		t.Fatal("missing stop revision accepted")
	}
	r.Command = Catalog
	r.JobID = ""
	r.Input = &Input{}
	if ValidateRequest(r) == nil {
		t.Fatal("catalog input accepted")
	}
	r.Input = nil
	response := Response{Version: Version, RequestID: "wrong"}
	if ValidateResponse(r, response) == nil {
		t.Fatal("wrong correlation accepted")
	}
	response.RequestID = r.RequestID
	response.Error = "private raw error /secret"
	if ValidateResponse(r, response) == nil {
		t.Fatal("arbitrary error accepted")
	}
	raw, _ := json.Marshal(response)
	if len(raw) == 0 {
		t.Fatal("marshal")
	}
}

func TestAuthorizeResponseRequiresMatchingOwnedJob(t *testing.T) {
	r := Request{Version: Version, RequestID: "r", Command: AuthorizeTask, Principal: "owner", TaskID: "42"}
	yes := true
	res := Response{Version: Version, RequestID: "r", Authorized: &yes}
	if ValidateResponse(r, res) == nil {
		t.Fatal("missing owned job accepted")
	}
	res.Job = &Job{ID: "prep-job", Revision: 1, SourceDigest: strings.Repeat("a", 64), Input: Input{TargetURL: "https://example.test/", ProfileID: "local"}, State: Unknown, Phase: Planning, TaskID: "42", PreparationStarted: true, AuthorityState: AuthorityNotIssued}
	if ValidateResponse(r, res) != nil {
		t.Fatal("owned job rejected")
	}
	res.Job.TaskID = "43"
	if ValidateResponse(r, res) == nil {
		t.Fatal("wrong task mapping accepted")
	}
	yes = false
	if ValidateResponse(r, res) == nil {
		t.Fatal("unauthorized task data leaked")
	}
}

func TestSourceDigestBindsCanonicalInputAndInstallation(t *testing.T) {
	input := Input{TargetURL: "https://example.test/read", ProfileID: "local"}
	installation := strings.Repeat("a", 64)
	first := SourceDigest(input, installation)
	if !digestPattern.MatchString(first) || SourceDigest(input, installation) != first {
		t.Fatal("unstable source digest")
	}
	if SourceDigest(input, strings.Repeat("b", 64)) == first {
		t.Fatal("installation is not bound")
	}
	input.ProfileID = "another"
	if SourceDigest(input, installation) == first {
		t.Fatal("profile is not bound")
	}
}

// 실행 결과 칸 규칙(docs/contracts/run-outcome-states.md §3.2): outcome·closing_reason은 completed만,
// intent_outcomes는 completed·cancelled만, outcome은 개수 대조식과 맞아야 한다.
func TestJobRunResultFields(t *testing.T) {
	counts := func(c diagnosis.IntentOutcomes) *diagnosis.IntentOutcomes { return &c }
	completed := Job{ID: "prep-job", Revision: 1, SourceDigest: strings.Repeat("a", 64), Input: Input{TargetURL: "https://example.test/", ProfileID: "local"}, State: Completed, Phase: Report, TaskID: "42", PreparationStarted: true, AuthorityState: AuthorityConsumed, Started: true, DrainComplete: true, ResultReady: true}
	for _, tc := range []struct {
		name   string
		change func(*Job)
		ok     bool
	}{
		{"legacy_completed_without_result", func(*Job) {}, true},
		{"complete", func(j *Job) {
			j.Outcome, j.IntentOutcomes = diagnosis.OutcomeComplete, counts(diagnosis.IntentOutcomes{Done: 2, PolicyLimited: 1})
		}, true},
		{"partial_budget_limited", func(j *Job) {
			j.Outcome, j.ClosingReason, j.IntentOutcomes = diagnosis.OutcomePartial, diagnosis.ClosingBudgetLimited, counts(diagnosis.IntentOutcomes{Done: 1, Incomplete: 2})
		}, true},
		{"no_intents_budget_limited", func(j *Job) {
			j.Outcome, j.ClosingReason, j.IntentOutcomes = diagnosis.OutcomeNoIntents, diagnosis.ClosingBudgetLimited, counts(diagnosis.IntentOutcomes{})
		}, true},
		{"cancelled_counts", func(j *Job) {
			j.State, j.IntentOutcomes = Cancelled, counts(diagnosis.IntentOutcomes{Done: 1, Stopped: 1})
		}, true},
		{"outcome_mismatch", func(j *Job) {
			j.Outcome, j.IntentOutcomes = diagnosis.OutcomeComplete, counts(diagnosis.IntentOutcomes{Done: 1, Incomplete: 1})
		}, false},
		{"outcome_without_counts", func(j *Job) { j.Outcome = diagnosis.OutcomeComplete }, false},
		{"counts_without_outcome", func(j *Job) { j.IntentOutcomes = counts(diagnosis.IntentOutcomes{Done: 1}) }, false},
		{"closing_without_outcome", func(j *Job) { j.ClosingReason = diagnosis.ClosingBudgetLimited }, false},
		{"unknown_closing_reason", func(j *Job) {
			j.Outcome, j.ClosingReason, j.IntentOutcomes = diagnosis.OutcomeComplete, "time_limited", counts(diagnosis.IntentOutcomes{Done: 1})
		}, false},
		{"negative_count", func(j *Job) {
			j.Outcome, j.IntentOutcomes = diagnosis.OutcomePartial, counts(diagnosis.IntentOutcomes{Done: 1, Incomplete: 2, Stopped: -1})
		}, false},
		{"outcome_on_cancelled", func(j *Job) {
			j.State, j.Outcome, j.IntentOutcomes = Cancelled, diagnosis.OutcomeComplete, counts(diagnosis.IntentOutcomes{Done: 1})
		}, false},
		{"counts_on_failed", func(j *Job) { j.State, j.IntentOutcomes = Failed, counts(diagnosis.IntentOutcomes{Done: 1}) }, false},
		{"counts_on_unknown", func(j *Job) { j.State, j.IntentOutcomes = Unknown, counts(diagnosis.IntentOutcomes{Done: 1}) }, false},
		{"log_warning_on_completed", func(j *Job) { j.DiagnosticLogIncomplete = true }, true},
		{"log_warning_with_reason", func(j *Job) { j.DiagnosticLogIncomplete, j.ReasonCode = true, "budget_limited" }, true},
		{"log_warning_on_failed", func(j *Job) { j.State, j.DiagnosticLogIncomplete = Failed, true }, false},
		// 시험 계정별 인증 결과(§3.4): completed·cancelled·failed만, 라벨·결과 값 규칙.
		{"account_auth_on_completed", func(j *Job) {
			j.AccountAuth, j.AccountAuthAt = map[string]string{"tester-a": "authenticated"}, authAt("tester-a")
		}, true},
		{"account_auth_on_failed", func(j *Job) {
			j.State, j.AccountAuth, j.AccountAuthAt = Failed, map[string]string{"tester-a": "login_failed"}, authAt("tester-a")
		}, true},
		{"account_auth_on_cancelled", func(j *Job) {
			j.State, j.AccountAuth, j.AccountAuthAt = Cancelled, map[string]string{"tester-a": "not_sent"}, authAt("tester-a")
		}, true},
		{"account_auth_on_unknown", func(j *Job) {
			j.State, j.AccountAuth, j.AccountAuthAt = Unknown, map[string]string{"tester-a": "authenticated"}, authAt("tester-a")
		}, false},
		// 2026-11-25: 인증 준비 뒤의 실행 중(running·stopping)에도 싣는다. 변경 시각은 같은 라벨로 늘 함께다.
		{"account_auth_on_running", func(j *Job) {
			j.State, j.Phase, j.DrainComplete, j.ResultReady = Running, ExecutionPhase, false, false
			j.AccountAuth, j.AccountAuthAt = map[string]string{"tester-a": "authenticated"}, authAt("tester-a")
		}, true},
		// 이 칸 이전 영수증(끝난 상태에 account_auth만)은 그대로 읽는다(#936 이동찬 P1). 실행 중 값은 시각이 늘 함께다.
		{"legacy_terminal_account_auth_without_times", func(j *Job) { j.AccountAuth = map[string]string{"tester-a": "authenticated"} }, true},
		{"running_account_auth_without_times", func(j *Job) {
			j.State, j.Phase, j.DrainComplete, j.ResultReady = Running, ExecutionPhase, false, false
			j.AccountAuth = map[string]string{"tester-a": "authenticated"}
		}, false},
		{"account_auth_times_without_auth", func(j *Job) { j.AccountAuthAt = authAt("tester-a") }, false},
		{"account_auth_times_other_label", func(j *Job) {
			j.AccountAuth, j.AccountAuthAt = map[string]string{"tester-a": "authenticated"}, authAt("tester-b")
		}, false},
		{"account_auth_zero_time", func(j *Job) {
			j.AccountAuth, j.AccountAuthAt = map[string]string{"tester-a": "authenticated"}, map[string]time.Time{"tester-a": {}}
		}, false},
		{"account_auth_bad_result", func(j *Job) { j.AccountAuth = map[string]string{"tester-a": "session=abc"} }, false},
		{"account_auth_bad_label", func(j *Job) { j.AccountAuth = map[string]string{"Tester@x": "authenticated"} }, false},
		{"account_auth_empty", func(j *Job) { j.AccountAuth = map[string]string{} }, false},
	} {
		j := completed
		tc.change(&j)
		if validJob(j) != tc.ok {
			t.Fatalf("%s: valid=%v", tc.name, !tc.ok)
		}
	}
}

// 쓰기 메서드(POST·PUT·PATCH)는 승인 방식과 상관없이 범위에 둘 수 있다. 자동 모드(preauthorized_scope)도 대상에 승인한
// 쓰기를 건별 확인 없이 쓴다(C21). DELETE 같은 다른 메서드는 그대로 받지 않는다.
func TestScopeWriteMethodsDoNotNeedPerRequestApproval(t *testing.T) {
	base := Scope{TargetRef: "target", ScopeRef: "scope", Origin: "https://example.test", PathPrefixes: []string{"/read"}, QueryPolicy: "any", BodyPolicy: "bounded", MaxBodyBytes: 1024, AttestationRef: "attestation", Budget: Budget{Requests: 4, ModelRequests: 3, InputTokens: 30, OutputTokens: 20, CostUSDMicros: 10, DurationSeconds: 60}, ExpiresAt: time.Now().Add(time.Hour)}
	for _, mode := range []string{"preauthorized_scope", "workbench_selective_v1"} {
		s := base
		s.ApprovalMode, s.Methods = mode, []string{"GET", "HEAD", "PATCH", "POST", "PUT"}
		if !validScope(&s) {
			t.Fatalf("%s: approved write methods rejected", mode)
		}
		s.Methods = []string{"DELETE", "GET"}
		if validScope(&s) {
			t.Fatalf("%s: DELETE accepted", mode)
		}
	}
}

// 지금 보내는 모델은 3.6이지만, 2026-11-14 전에 만든 작업·설치 기록(3.5)도 읽을 수 있어야 한다. 다른 모델은 받지 않는다.
func TestModelInfoAcceptsCurrentAndRecordedModels(t *testing.T) {
	for model, ok := range map[string]bool{"qwen/qwen3.6-35b-a3b": true, "qwen/qwen3.5-35b-a3b": true, "qwen/qwen3.7-35b-a3b": false, "": false} {
		m := &ModelInfo{Mode: "openrouter", Model: model, Provider: "deepinfra/fp8", ExternalTransfer: true, InputPerCall: 262144, OutputPerCall: 100}
		if validModel(m) != ok {
			t.Fatalf("%q: valid=%v", model, !ok)
		}
	}
}

// 운영자 제외 경로 입력 검사는 E② 정책 검사와 같은 문법 함수(pathscope.ValidExcluded)·같은 개수 상한을 쓴다(#627).
// 입력이 받은 패턴을 E²가 거부해 실행이 시작되지 않는 일이 없게 한다.
func TestCanonicalInputExcludedPathsMatchE2Rules(t *testing.T) {
	base := Input{TargetURL: "https://example.test/read", ProfileID: "local", WorkflowMode: "ai_auto_v1"}
	ok := base
	ok.ExcludedPaths = "/read/über\n/read/*/secret\n/read/a;b"
	if _, err := CanonicalInput(ok); err != nil {
		t.Fatal("valid exclusions rejected:", err)
	}
	many := strings.TrimSuffix(strings.Repeat("/read/x\n", 33), "\n")
	for _, bad := range []string{"read", "/read/a*", "/read/%C3%BC", "/read/../x", "//read", "/read x", many} {
		in := base
		in.ExcludedPaths = bad
		if _, err := CanonicalInput(in); err == nil {
			t.Errorf("invalid exclusions accepted: %.20q", bad)
		}
	}
	thirtyTwo := base
	thirtyTwo.ExcludedPaths = strings.TrimSuffix(strings.Repeat("/read/x\n", 32), "\n")
	if _, err := CanonicalInput(thirtyTwo); err != nil {
		t.Fatal("32 exclusions rejected:", err)
	}
}

func authAt(labels ...string) map[string]time.Time {
	out := map[string]time.Time{}
	for _, label := range labels {
		out[label] = time.Date(2026, 11, 25, 3, 0, 0, 0, time.UTC)
	}
	return out
}

type closedProbeLeaf struct {
	P string `json:"p"`
}

type closedProbeInner struct {
	A string          `json:"a"`
	B int             `json:"b"`
	S closedProbeLeaf `json:"s"`
}

// ClosedProbePointerInner는 포인터로 품는 경우다. encoding/json은 내보내지 않은 구조체의 포인터를 품으면 채우지 못하므로
// 이름을 내보낸다.
type ClosedProbePointerInner struct {
	D string `json:"d"`
}

type closedProbeOuter struct {
	closedProbeInner `json:",omitempty"`
	*ClosedProbePointerInner
	B string `json:"b"`
	C string `json:"c"`
	// S는 품은 구조체의 객체 칸 s를 글자 칸으로 가린다. 바깥 칸이 이겨야 글자 값을 받는다.
	S string `json:"s"`
}

type closedCollisionA struct {
	Same string
}

type closedCollisionB struct {
	Same int
}

type closedCollisionOuter struct {
	closedCollisionA
	closedCollisionB
}

type closedTagWinnerA struct {
	Same closedProbeLeaf
}

type closedTagWinnerB struct {
	Value int `json:"Same"`
}

type closedTagWinnerOuter struct {
	closedTagWinnerA
	closedTagWinnerB
}

type closedTagOptions struct {
	Visible  string `json:"-,omitempty"`
	Ignored  string `json:"-"`
	hidden   string
	Original string `json:"bad\\name"`
}

type closedProbeTagged struct {
	closedProbeInner `json:"in"`
}

// 엄격 해독은 encoding/json과 같은 칸 이름을 안다: 태그 없이 품은 구조체(값·포인터)는 펼치고, 같은 이름은 바깥 칸이 이기며,
// 태그 이름을 단 품은 구조체는 그 이름의 객체 칸 하나다. 모르는 칸은 펼친 뒤에도 거절한다.
func TestStrictDecodePromotesEmbeddedStructFields(t *testing.T) {
	var outer closedProbeOuter
	if err := strictDecode([]byte(`{"a":"x","b":"바깥","c":"z","d":"w","s":"가림"}`), &outer); err != nil {
		t.Fatalf("품은 칸을 펼친 객체를 거절: %v", err)
	}
	if outer.A != "x" || outer.B != "바깥" || outer.C != "z" || outer.ClosedProbePointerInner == nil || outer.D != "w" || outer.S != "가림" {
		t.Fatalf("해독 값이 다름: %+v", outer)
	}
	for name, raw := range map[string]string{
		"모르는 칸":       `{"a":"x","e":1}`,
		"품은 타입 이름 칸":  `{"closedProbeInner":{"a":"x"}}`,
		"바깥 칸 타입 어긋남": `{"b":1}`,
		"가려진 품은 칸 모양": `{"s":{"p":"x"}}`,
	} {
		if strictDecode([]byte(raw), new(closedProbeOuter)) == nil {
			t.Fatalf("%s: 받음", name)
		}
	}
	var tagged closedProbeTagged
	if err := strictDecode([]byte(`{"in":{"a":"x","b":2}}`), &tagged); err != nil || tagged.A != "x" || tagged.closedProbeInner.B != 2 {
		t.Fatalf("태그 이름을 단 품은 구조체를 해독하지 못함: %v %+v", err, tagged)
	}
	if strictDecode([]byte(`{"a":"x"}`), new(closedProbeTagged)) == nil {
		t.Fatal("태그 이름을 단 품은 구조체의 칸을 펼쳐 받음")
	}
}

func TestStrictDecodeEmbeddedFieldSelectionMatchesJSON(t *testing.T) {
	if _, ok := closedFields(reflect.TypeFor[closedCollisionOuter]())["Same"]; ok {
		t.Fatal("같은 깊이에서 충돌한 칸을 닫힌 목록에 넣음")
	}
	if strictDecode([]byte(`{"Same":"x"}`), new(closedCollisionOuter)) == nil {
		t.Fatal("같은 깊이에서 충돌한 칸을 받음")
	}
	var winner closedTagWinnerOuter
	if err := strictDecode([]byte(`{"Same":7}`), &winner); err != nil || winner.closedTagWinnerB.Value != 7 {
		t.Fatalf("같은 깊이에서 태그 붙은 칸의 우선순위가 다름: %+v, %v", winner, err)
	}
	if strictDecode([]byte(`{"Same":"x"}`), new(closedTagWinnerOuter)) == nil {
		t.Fatal("태그 없는 동명 칸의 타입을 받음")
	}
	fields := closedFields(reflect.TypeFor[closedTagOptions]())
	for _, name := range []string{"-", "Original"} {
		if _, ok := fields[name]; !ok {
			t.Fatalf("encoding/json이 받는 %q 칸을 모름", name)
		}
	}
	for _, name := range []string{"Ignored", "hidden", "bad\\name"} {
		if _, ok := fields[name]; ok {
			t.Fatalf("encoding/json이 받지 않는 %q 칸을 넣음", name)
		}
	}
	var options closedTagOptions
	if err := strictDecode([]byte(`{"-":"x","Original":"y"}`), &options); err != nil || options.Visible != "x" || options.Original != "y" {
		t.Fatalf("태그·내보내기 규칙과 다름: %+v, %v", options, err)
	}
}
