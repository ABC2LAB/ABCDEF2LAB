package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/llmpolicy"
	"github.com/Autumn-27/artex/server"
)

const testModel = "owned-check-model"

// fakeServer는 OpenAI 호환 Chat Completions의 비스트리밍 응답만 흉내 낸다. mode로 서버 설정 결함을 하나씩 켠다.
type fakeServer struct {
	mode             string
	requests         int
	contextMaxTokens int
}

func (f *fakeServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.requests++
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodGet && r.URL.Path == "/v1/models" {
		if f.mode == "list_missing" {
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"id": "server-alias"}}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"id": testModel}}})
		return
	}
	if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer local-managed" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	var req struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		Tools     []json.RawMessage `json:"tools"`
		MaxTokens int               `json:"max_tokens"`
	}
	if json.NewDecoder(r.Body).Decode(&req) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if req.Model != testModel && f.mode != "accept_unknown" {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"message":"model not found"}}`))
		return
	}
	if len(req.Tools) > 0 && f.mode == "tools_rejected" {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"auto tool choice requires --enable-auto-tool-choice"}}`))
		return
	}
	words, system, toolResults := 0, "", []string{}
	for _, m := range req.Messages {
		var text string
		if json.Unmarshal(m.Content, &text) != nil {
			var parts []struct {
				Text string `json:"text"`
			}
			_ = json.Unmarshal(m.Content, &parts)
			for _, p := range parts {
				text += p.Text
			}
		}
		words += len(strings.Fields(text))
		switch m.Role {
		case "system":
			system += text
		case "tool":
			toolResults = append(toolResults, text)
		}
	}
	if strings.Contains(system, "context length check") {
		f.contextMaxTokens = req.MaxTokens
	}
	message := map[string]any{"role": "assistant", "content": "OK"}
	finish := "stop"
	switch {
	case len(req.Tools) > 0 && len(toolResults) < 2:
		key := []string{"alpha", "bravo"}[len(toolResults)]
		message = map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{map[string]any{
			"id": fmt.Sprintf("call-%d", len(toolResults)), "type": "function",
			"function": map[string]any{"name": "lookup_marker", "arguments": fmt.Sprintf(`{"key":%q}`, key)},
		}}}
		finish = "tool_calls"
	case len(req.Tools) > 0:
		message["content"] = strings.Join(toolResults, " ")
	case strings.Contains(system, "JSON object"):
		message["content"] = `{"status": "ok", "count": 3}`
		if f.mode == "json_trailing" {
			message["content"] = `{"status": "ok", "count": 3} {"second": true}`
		}
	}
	if f.mode == "think" {
		message["content"] = "<think>reasoning</think>" + fmt.Sprint(message["content"])
	}
	prompt := max(words, 1)
	if f.mode == "truncate" {
		prompt = min(prompt, 50)
	}
	if f.mode == "usage_over_tools" && len(req.Tools) > 0 ||
		f.mode == "usage_over_json" && strings.Contains(system, "JSON object") ||
		f.mode == "usage_over_context" && strings.Contains(system, "context length check") {
		prompt = 1 << 20
	}
	body := map[string]any{"id": "owned-check", "object": "chat.completion", "model": req.Model,
		"choices": []any{map[string]any{"index": 0, "message": message, "finish_reason": finish}}}
	if f.mode != "no_usage" {
		body["usage"] = map[string]int{"prompt_tokens": prompt, "completion_tokens": 1, "total_tokens": prompt + 1}
	}
	_ = json.NewEncoder(w).Encode(body)
}

func startFake(t *testing.T, mode string) (*fakeServer, string) {
	t.Helper()
	f := &fakeServer{mode: mode}
	ts := httptest.NewServer(f)
	t.Cleanup(ts.Close)
	return f, ts.URL
}

func runCheck(t *testing.T, opts options) report {
	t.Helper()
	if opts.CallTimeout == 0 {
		opts.CallTimeout = 10 * time.Second
	}
	return check(opts)
}

func model(base string, addresses ...string) localModel {
	return localModel{Model: testModel, BaseURL: base + "/v1", Addresses: addresses, ContextWindowK: 16, MaxTokens: 256}
}

func result(t *testing.T, r report, name string) checkResult {
	t.Helper()
	for _, c := range r.Checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("check %q missing: %+v", name, r.Checks)
	return checkResult{}
}

func TestCompatibleServerPassesEveryCheck(t *testing.T) {
	f, base := startFake(t, "")
	r := runCheck(t, options{LocalModel: model(base, "127.0.0.1")})
	if r.State != stateCompatible {
		t.Fatalf("state = %s, checks %+v", r.State, r.Checks)
	}
	want := map[string]string{"input": "input_valid", "policy": "policy_valid", "models": "model_listed", "chat": "chat_completed",
		"tools": "tool_round_trip_completed", "json": "json_followed", "context": "context_accepted", "unknown_model": "unknown_model_rejected"}
	for name, code := range want {
		if got := result(t, r, name); got.Result != resultPass || got.Code != code {
			t.Fatalf("%s = %+v, want pass/%s", name, got, code)
		}
	}
	ctx := result(t, r, "context")
	if ctx.RequestBytes > r.ProductMaxRequestBytes || ctx.RequestBytes < r.ProductMaxRequestBytes-64 || r.MaxRequestInputTokens <= 0 {
		t.Fatalf("context request %d bytes, limit %d, tokens %d", ctx.RequestBytes, r.ProductMaxRequestBytes, r.MaxRequestInputTokens)
	}
	if f.contextMaxTokens != 256 {
		t.Fatalf("context max_tokens = %d, want install value 256", f.contextMaxTokens)
	}
}

func TestServerDefectsAreIncompatible(t *testing.T) {
	for _, tc := range []struct{ mode, check, code string }{
		{"no_usage", "chat", "usage_missing"},
		{"think", "chat", "reasoning_in_content"},
		{"truncate", "context", "context_truncated"},
		{"tools_rejected", "tools", "tools_rejected"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			_, base := startFake(t, tc.mode)
			r := runCheck(t, options{LocalModel: model(base, "127.0.0.1")})
			if got := result(t, r, tc.check); r.State != stateIncompatible || got.Result != resultFail || got.Code != tc.code {
				t.Fatalf("state %s, %s = %+v", r.State, tc.check, got)
			}
		})
	}
}

func TestUnknownModelAcceptedIsOnlyWarning(t *testing.T) {
	_, base := startFake(t, "accept_unknown")
	r := runCheck(t, options{LocalModel: model(base, "127.0.0.1")})
	if got := result(t, r, "unknown_model"); r.State != stateCompatible || got.Result != resultWarn || got.Code != "model_name_not_enforced" {
		t.Fatalf("state %s, unknown_model %+v", r.State, got)
	}
}

func TestOptionalModelListDoesNotOverrideWorkingChat(t *testing.T) {
	_, base := startFake(t, "list_missing")
	r := runCheck(t, options{LocalModel: model(base, "127.0.0.1")})
	if got := result(t, r, "models"); r.State != stateCompatible || got.Result != resultWarn || got.Code != "model_not_listed" {
		t.Fatalf("state %s, models %+v", r.State, got)
	}
}

func TestEveryCompletedCallUsesProductSettlementConditions(t *testing.T) {
	for _, tc := range []struct{ mode, check string }{
		{"usage_over_tools", "tools"},
		{"usage_over_json", "json"},
		{"usage_over_context", "context"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			_, base := startFake(t, tc.mode)
			r := runCheck(t, options{LocalModel: model(base, "127.0.0.1")})
			if got := result(t, r, tc.check); r.State != stateIncompatible || got.Result != resultFail || got.Code != "usage_over_reservation" {
				t.Fatalf("state %s, %s %+v", r.State, tc.check, got)
			}
		})
	}
}

func TestJSONRejectsSecondTopLevelValue(t *testing.T) {
	_, base := startFake(t, "json_trailing")
	r := runCheck(t, options{LocalModel: model(base, "127.0.0.1")})
	if got := result(t, r, "json"); r.State != stateModelLimited || got.Result != resultModel || got.Code != "json_not_followed" {
		t.Fatalf("state %s, json %+v", r.State, got)
	}
}

func TestInputAndPolicyFailuresStopBeforeSending(t *testing.T) {
	f, base := startFake(t, "")
	for _, tc := range []struct {
		name  string
		model localModel
		check string
		code  string
	}{
		{"trailing slash", localModel{Model: testModel, BaseURL: base + "/v1/", Addresses: []string{"127.0.0.1"}, ContextWindowK: 16, MaxTokens: 256}, "input", "base_url_not_normalized"},
		{"full endpoint", localModel{Model: testModel, BaseURL: base + "/v1/chat/completions", Addresses: []string{"127.0.0.1"}, ContextWindowK: 16, MaxTokens: 256}, "input", "base_url_not_normalized"},
		{"public pin", model(base, "8.8.8.8"), "policy", "policy_invalid"},
		{"literal mismatch", model(base, "127.0.0.2"), "policy", "policy_invalid"},
		{"context range", localModel{Model: testModel, BaseURL: base + "/v1", Addresses: []string{"127.0.0.1"}, ContextWindowK: 2, MaxTokens: 256}, "input", "context_window_out_of_range"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := runCheck(t, options{LocalModel: tc.model})
			if got := result(t, r, tc.check); r.State != stateIncompatible || got.Code != tc.code {
				t.Fatalf("state %s, %s = %+v", r.State, tc.check, got)
			}
		})
	}
	if f.requests != 0 {
		t.Fatalf("model server received %d requests", f.requests)
	}
}

// DNS 이름 base_url은 해석된 주소가 모두 핀 안일 때만 나간다. 주소가 바뀌면(컨테이너 재기동으로 IP 변경) 보내기 전에 막는다.
func TestHostnameBindingAndAddressChange(t *testing.T) {
	f, base := startFake(t, "")
	_, port, err := net.SplitHostPort(strings.TrimPrefix(base, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	named := "http://local-model.internal:" + port
	answer := netip.MustParseAddr("127.0.0.1")
	lookup := func(context.Context, string) ([]netip.Addr, error) { return []netip.Addr{answer}, nil }
	r := runCheck(t, options{LocalModel: model(named, "127.0.0.1"), lookupIP: lookup})
	if r.State != stateCompatible {
		t.Fatalf("pinned name: state %s, checks %+v", r.State, r.Checks)
	}
	sent := f.requests
	answer = netip.MustParseAddr("127.0.0.2")
	r = runCheck(t, options{LocalModel: model(named, "127.0.0.1"), lookupIP: lookup})
	if got := result(t, r, "chat"); r.State != stateIncompatible || got.Code != "policy_blocked" {
		t.Fatalf("changed address: state %s, chat %+v", r.State, got)
	}
	if f.requests != sent {
		t.Fatalf("changed address reached the server: %d -> %d", sent, f.requests)
	}
}

func TestRunReadsOnlyLocalModelFromInstall(t *testing.T) {
	_, base := startFake(t, "")
	dir := t.TempDir()
	path := filepath.Join(dir, "install.json")
	install := map[string]any{"admin_password": "never-printed-password", "local_model": model(base, "127.0.0.1")}
	data, err := json.Marshal(install)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--from-install", path, "--call-timeout", "10s"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d, stderr %q, stdout %s", code, stderr.String(), stdout.String())
	}
	if strings.Contains(stdout.String(), "never-printed-password") || strings.Contains(stdout.String(), "OK") {
		t.Fatalf("output carries install secrets or model text: %s", stdout.String())
	}
	var out report
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil || out.State != stateCompatible {
		t.Fatalf("output %s: %v", stdout.String(), err)
	}
}

func TestUsageErrors(t *testing.T) {
	var stdout, stderr bytes.Buffer
	for _, args := range [][]string{{}, {"--base-url", "http://127.0.0.1/v1"}, {"--from-install", "x", "--model", "m"}, {"--call-timeout", "0s"}} {
		if code := run(args, &stdout, &stderr); code != 2 {
			t.Fatalf("%v: exit %d", args, code)
		}
	}
	if code := run([]string{"--from-install", filepath.Join(t.TempDir(), "absent.json")}, &stdout, &stderr); code != 2 {
		t.Fatalf("absent install: exit %d", code)
	}
}

// 설치기는 입력 base_url을 그대로 manifest에 적고, 실행 경로(server.loadProfileConfig)는 agent.ConfigFrom으로 정규화한
// 값으로 해석한다. 끝 '/'가 있으면 둘이 어긋나 실행 때 결속이 실패한다는 것을 실제 llmpolicy로 고정한다(input 점검의 근거).
func TestInstallManifestTrailingSlashBreaksRuntimeBinding(t *testing.T) {
	raw := "http://127.0.0.1:8080/v1/"
	manifest := fmt.Sprintf(`{"version":1,"profiles":[{"profile_id":1,"format":"openai","model":%q,"base_url":%q,"addresses":["127.0.0.1"]}]}`, testModel, raw)
	resolver, err := llmpolicy.ParseProfileManifest([]byte(manifest))
	if err != nil {
		t.Fatalf("installer-shaped manifest rejected: %v", err)
	}
	if _, err := resolver.Resolve(llmpolicy.ProfileTarget{ID: 1, Format: "openai", Model: testModel, BaseURL: raw}); err != nil {
		t.Fatalf("install-time target (raw) must resolve: %v", err)
	}
	runtime := agent.ConfigFrom("openai", testModel, raw, localModelAPIKey, "")
	if _, err := resolver.Resolve(llmpolicy.ProfileTarget{ID: 1, Format: string(runtime.Format), Model: runtime.Model, BaseURL: runtime.BaseURL}); err == nil {
		t.Fatal("runtime target with normalized base_url unexpectedly resolved")
	}
}

func TestProductConstantsMatch(t *testing.T) {
	if localModelAPIKey != server.LocalModelAPIKeyPlaceholder {
		t.Fatalf("placeholder %q differs from server %q", localModelAPIKey, server.LocalModelAPIKeyPlaceholder)
	}
}
