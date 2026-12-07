package llmpolicy

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func openRouterV2Fixture(t *testing.T, limit int64) *OpenRouterPolicy {
	t.Helper()
	m := openRouterManifest{Version: 2, ProfileID: 7, Format: "openai", BaseURL: OpenRouterBaseURL, Model: OpenRouterDefaultModel,
		ProviderSlug: "fixture/endpoint", ExpectedProviderName: "Fixture", ApprovalID: "fixture-approval-v2",
		ExpiresAt: time.Now().Add(time.Hour), StrictPrivacyAck: true, AccountSpendCapAck: true,
		MaxRequests: 6, MaxInputTokens: 6 * openRouterContext, MaxOutputTokens: 600, MaxCostMicros: 2000000,
		MaxInputPerCall: openRouterContext, MaxOutputPerCall: 100, TimeoutSeconds: 2, MaxConcurrent: 1, InputPrice: 1000000, OutputPrice: 1000000,
		MaxConsecutiveTransient: limit}
	raw, _ := json.Marshal(m)
	p, err := ParseOpenRouterManifest(raw)
	if err != nil {
		t.Fatal(err)
	}
	p.ledger = func(int64, int64, int64) error { return nil }
	return p
}

func TestOpenRouterManifestTransientLimitByVersion(t *testing.T) {
	base := map[string]any{}
	raw, _ := json.Marshal(openRouterV2Fixture(t, 2).manifest)
	_ = json.Unmarshal(raw, &base)
	for name, tc := range map[string]struct {
		version any
		limit   any
		ok      bool
	}{
		"v2":              {2, 3, true},
		"v2-max":          {2, openRouterMaxConsecutiveTransient, true},
		"v2-missing":      {2, nil, false},
		"v2-zero":         {2, 0, false},
		"v2-over":         {2, openRouterMaxConsecutiveTransient + 1, false},
		"v1-with-limit":   {1, 2, false},
		"v1-without":      {1, nil, true},
		"unknown-version": {3, 2, false},
	} {
		t.Run(name, func(t *testing.T) {
			m := map[string]any{}
			for k, v := range base {
				m[k] = v
			}
			m["version"] = tc.version
			delete(m, "max_consecutive_transient_errors")
			if tc.limit != nil {
				m["max_consecutive_transient_errors"] = tc.limit
			}
			data, _ := json.Marshal(m)
			p, err := ParseOpenRouterManifest(data)
			if (err == nil) != tc.ok {
				t.Fatalf("accepted=%v", err == nil)
			}
			if tc.ok && tc.version == 1 && p.manifest.transientLimit() != 1 {
				t.Fatal("v1 limit is not the previous first-failure block")
			}
		})
	}
}

func openRouterStatus(status int) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("synthetic failure body")), Header: make(http.Header)}
}

type openRouterBrokenBody struct{}

func (openRouterBrokenBody) Read([]byte) (int, error) {
	return 0, errors.New("synthetic connection reset")
}
func (openRouterBrokenBody) Close() error { return nil }

// 일시 오류(429·5xx·연결 실패·본문 읽기 끊김)는 그 호출만 실패하고, 연속 상한에 닿을 때 막는다. 정상 응답이 연속 수를
// 되돌린다. 예약은 되돌리지 않는다(P3 결정안 C06).
func TestOpenRouterTransientFailuresBlockOnlyAtConsecutiveLimit(t *testing.T) {
	for name, fail := range map[string]func(*http.Request) (*http.Response, error){
		"429":     func(*http.Request) (*http.Response, error) { return openRouterStatus(429), nil },
		"503":     func(*http.Request) (*http.Response, error) { return openRouterStatus(503), nil },
		"connect": func(*http.Request) (*http.Response, error) { return nil, errOpenRouterConnect },
		"timeout": func(*http.Request) (*http.Response, error) { return nil, context.DeadlineExceeded },
		"broken-body": func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: openRouterBrokenBody{}, Header: make(http.Header)}, nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			openRouterNoCooldown(t) // 쉬는 총 시간이 0이면 상한에서 바로 잠근다(쉬었다 재시도는 openrouter_cooldown_test.go)
			p := openRouterV2Fixture(t, 2)
			script := []bool{false, true, false, false} // 실패, 성공, 실패, 실패
			hits := 0
			var wire int64
			client := openRouterClient(p, openRouterRT(func(r *http.Request) (*http.Response, error) {
				ok := script[hits]
				hits++
				wire = r.ContentLength
				if ok {
					return openRouterResponse(openRouterReply), nil
				}
				return fail(r)
			}))
			for i, ok := range script {
				resp, err := client.Do(openRouterRequest())
				if ok != (err == nil) {
					t.Fatalf("call %d err=%v", i, err)
				}
				if resp != nil {
					_ = resp.Body.Close()
				}
				if blocked := p.Snapshot().Blocked; blocked != (i == 3) {
					t.Fatalf("call %d blocked=%v", i, blocked)
				}
			}
			if _, err := client.Do(openRouterRequest()); err == nil || hits != 4 {
				t.Fatal("send after the consecutive limit")
			}
			// 막힘 원인이 연속 일시 오류 상한뿐임을 알린다(예산은 이 경우 회계를 계속 믿는다).
			if !p.Snapshot().TransientLimited {
				t.Fatal("transient-only lock not marked")
			}
			u := p.Snapshot()
			if u.Requests != 4 || u.Errors != 3 || u.ReservedInputTokens != 4*(wire+openRouterFramingTokens) || u.CostMicros != 12 {
				t.Fatalf("reservation refunded or usage lost: %+v", u)
			}
		})
	}
}

// 모델 출력이 도구 호출 계약에 어긋난 응답(finish_reason·등록 도구 이름·인수)은 사용량을 정산한 그 호출만
// 실패이고, 연속되면 일시 오류 상한에서 막는다(P3 결정안 C06 보완, 11/13 실제 모델 점검).
func TestOpenRouterToolContractViolationIsPerCall(t *testing.T) {
	badTool := strings.Replace(openRouterReply, `"finish_reason":"stop"`, `"finish_reason":"tool_calls"`, 1)
	p := openRouterV2Fixture(t, 2)
	script := []bool{false, true, false, false} // 위반, 정상, 위반, 위반
	hits := 0
	client := openRouterClient(p, openRouterRT(func(*http.Request) (*http.Response, error) {
		ok := script[hits]
		hits++
		if ok {
			return openRouterResponse(openRouterReply), nil
		}
		return openRouterResponse(badTool), nil
	}))
	slots := make([]*OpenRouterCall, len(script))
	for i, ok := range script {
		slots[i] = &OpenRouterCall{}
		resp, err := client.Do(openRouterRequest().WithContext(WithOpenRouterCall(context.Background(), slots[i])))
		if resp != nil {
			_ = resp.Body.Close()
		}
		if ok != (err == nil) {
			t.Fatalf("call %d err=%v", i, err)
		}
		if blocked := p.Snapshot().Blocked; blocked != (i == 3) {
			t.Fatalf("call %d blocked=%v", i, blocked)
		}
		// 위반한 호출도 제공자가 청구한 사용량은 호출 칸에 남아 예산 대조가 맞는다.
		if r := slots[i].Result(); !r.Reserved || !r.Succeeded || r.CostMicros <= 0 {
			t.Fatalf("call %d usage not settled: %+v", i, r)
		}
	}
	if _, err := client.Do(openRouterRequest()); err == nil || hits != 4 {
		t.Fatal("send after the consecutive limit")
	}
	if u := p.Snapshot(); u.Requests != 4 || u.Errors != 3 || u.CostMicros != 4*12 || u.FailureReason != "response_invalid" {
		t.Fatalf("usage of rejected calls lost: %+v", u)
	}
}

// 요청 내용 거부(400·413·422)는 그 호출만 실패로 두고 연속 상한에서 막는다. 같은 요청을 다시 보내지 않게 호출 칸에 남기고,
// 청구 여부를 확인하지 않았으므로 예약은 되돌리지 않는다(P3 결정안 C06 보완, 2026-11-14 점검 회차의 Worker 400).
func TestOpenRouterRequestRejectionIsPerCall(t *testing.T) {
	for _, status := range []int{400, 413, 422} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			p := openRouterV2Fixture(t, 2)
			script := []bool{false, true, false, false} // 거부, 정상, 거부, 거부
			hits := 0
			var wire int64
			client := openRouterClient(p, openRouterRT(func(r *http.Request) (*http.Response, error) {
				ok := script[hits]
				hits++
				wire = r.ContentLength
				if ok {
					return openRouterResponse(openRouterReply), nil
				}
				return openRouterStatus(status), nil
			}))
			for i, ok := range script {
				slot := &OpenRouterCall{}
				resp, err := client.Do(openRouterRequest().WithContext(WithOpenRouterCall(context.Background(), slot)))
				if resp != nil {
					_ = resp.Body.Close()
				}
				if ok != (err == nil) {
					t.Fatalf("call %d err=%v", i, err)
				}
				if blocked := p.Snapshot().Blocked; blocked != (i == 3) {
					t.Fatalf("call %d blocked=%v", i, blocked)
				}
				if r := slot.Result(); r.Rejected == ok || !r.Reserved || r.NotBilled || r.Succeeded == !ok {
					t.Fatalf("call %d slot %+v", i, r)
				}
			}
			if _, err := client.Do(openRouterRequest()); err == nil || hits != 4 {
				t.Fatal("send after the consecutive limit")
			}
			// 거부만 이어져 막힌 것은 회계를 계속 믿는다(예약을 쓴 것으로 둔 실패 호출).
			u := p.Snapshot()
			if !u.TransientLimited || u.Requests != 4 || u.Errors != 3 || u.ReservedInputTokens != 4*(wire+openRouterFramingTokens) || u.CostMicros != 12 {
				t.Fatalf("rejection accounting %+v", u)
			}
		})
	}
}

// 설정 오류(그 밖의 4xx)·응답 형식 위반(JSON 깨짐·모델/제공자 불일치·사용량 없음)·주소 정책 위반은 상한과 무관하게 첫 번에 막는다.
func TestOpenRouterConfigurationFailuresBlockImmediately(t *testing.T) {
	for name, fail := range map[string]func(*http.Request) (*http.Response, error){
		"401": func(*http.Request) (*http.Response, error) { return openRouterStatus(401), nil },
		"402": func(*http.Request) (*http.Response, error) { return openRouterStatus(402), nil },
		"403": func(*http.Request) (*http.Response, error) { return openRouterStatus(403), nil },
		"404": func(*http.Request) (*http.Response, error) { return openRouterStatus(404), nil },
		"302": func(*http.Request) (*http.Response, error) { return openRouterStatus(302), nil },
		"accounting": func(*http.Request) (*http.Response, error) {
			return openRouterResponse(strings.Replace(openRouterReply, `"Fixture"`, `"Fallback"`, 1)), nil
		},
		"oversized":      func(*http.Request) (*http.Response, error) { return openRouterStatus(503), nil },
		"address-policy": func(*http.Request) (*http.Response, error) { return nil, errOpenRouterAddressPolicy },
	} {
		t.Run(name, func(t *testing.T) {
			p := openRouterV2Fixture(t, 3)
			hits := 0
			client := openRouterClient(p, openRouterRT(func(r *http.Request) (*http.Response, error) {
				hits++
				if name == "oversized" {
					return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader(strings.Repeat("x", openRouterResponseLimit+1))), Header: make(http.Header)}, nil
				}
				return fail(r)
			}))
			if _, err := client.Do(openRouterRequest()); !errors.Is(err, ErrOpenRouterPolicy) {
				t.Fatal("failure accepted")
			}
			if u := p.Snapshot(); !u.Blocked || u.TransientLimited {
				t.Fatal("configuration failure counted as transient")
			}
			if _, err := client.Do(openRouterRequest()); err == nil || hits != 1 {
				t.Fatal("send after configuration failure")
			}
		})
	}
}

// TLS 인증서 검증 실패는 중간자 가능성이라 상한과 무관하게 막는다.
func TestOpenRouterTLSFailureBlocksDespiteTransientLimit(t *testing.T) {
	local := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(200) }))
	defer local.Close()
	base := &http.Transport{Proxy: nil, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12, ServerName: "openrouter.ai"}, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", local.Listener.Addr().String())
	}}
	defer base.CloseIdleConnections()
	p := openRouterV2Fixture(t, 3)
	if _, err := openRouterClient(p, base).Do(openRouterRequest()); err == nil {
		t.Fatal("untrusted TLS certificate accepted")
	}
	if !p.Snapshot().Blocked {
		t.Fatal("TLS verification failure counted as transient")
	}
}

// 다이얼 실패 분류: 주소 정책 위반은 막고, 이름 풀이·연결 실패는 일시 오류다. 실제 망에 나가지 않는다.
func TestOpenRouterDialFailureClassification(t *testing.T) {
	public := netip.MustParseAddr("8.8.8.8")
	ok := func(context.Context) ([]netip.Addr, error) { return []netip.Addr{public}, nil }
	noDial := func(context.Context, string, string) (net.Conn, error) { t.Fatal("dialled"); return nil, nil }
	failDial := func(context.Context, string, string) (net.Conn, error) { return nil, errors.New("synthetic refused") }
	for name, tc := range map[string]struct {
		network, address string
		lookup           func(context.Context) ([]netip.Addr, error)
		dial             func(context.Context, string, string) (net.Conn, error)
		want             error
	}{
		"wrong-address": {"tcp", "example.invalid:443", ok, noDial, errOpenRouterAddressPolicy},
		"private":       {"tcp", "openrouter.ai:443", func(context.Context) ([]netip.Addr, error) { return []netip.Addr{netip.MustParseAddr("10.0.0.1")}, nil }, noDial, errOpenRouterAddressPolicy},
		"lookup-failed": {"tcp", "openrouter.ai:443", func(context.Context) ([]netip.Addr, error) { return nil, errors.New("synthetic dns") }, noDial, errOpenRouterConnect},
		"dial-failed":   {"tcp", "openrouter.ai:443", ok, failDial, errOpenRouterConnect},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := openRouterDialWith(context.Background(), tc.network, tc.address, tc.lookup, tc.dial)
			if !errors.Is(err, tc.want) || !errors.Is(err, ErrOpenRouterPolicy) {
				t.Fatalf("err=%v", err)
			}
			if openRouterTransientError(err) != (tc.want == errOpenRouterConnect) {
				t.Fatal("dial failure misclassified")
			}
		})
	}
}

// 영구 HTTP 상태는 본문이 끊겨도 일시 오류가 되지 않는다. 일시 상태(429·5xx)의 본문 끊김은 일시 오류다.
func TestOpenRouterBrokenBodyKeepsStatusClassification(t *testing.T) {
	for _, tc := range []struct {
		status  int
		blocked bool
	}{{400, false}, {413, false}, {422, false}, {401, true}, {402, true}, {403, true}, {404, true}, {302, true}, {200, false}, {429, false}, {503, false}} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			p := openRouterV2Fixture(t, 3)
			client := openRouterClient(p, openRouterRT(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.status, Body: openRouterBrokenBody{}, Header: make(http.Header)}, nil
			}))
			if _, err := client.Do(openRouterRequest()); err == nil {
				t.Fatal("broken body accepted")
			}
			if p.Snapshot().Blocked != tc.blocked {
				t.Fatalf("status %d with broken body blocked=%v", tc.status, p.Snapshot().Blocked)
			}
		})
	}
}

// 동시에 나간 두 호출이 서로 다른 원인으로 실패하면, 막힘 원인이 연속 일시 오류 상한뿐일 때만 TransientLimited다.
// 일시 오류로 잠긴 뒤 다른 호출이 설정 오류로 끝나거나, 설정 오류로 막힌 뒤 일시 오류가 상한에 닿아도 회계 막힘으로 남는다.
func TestOpenRouterTransientLimitedOnlyWhenTransientAlone(t *testing.T) {
	openRouterNoCooldown(t)
	for name, order := range map[string][2]int{"transient-then-config": {429, 401}, "config-then-transient": {401, 429}} {
		t.Run(name, func(t *testing.T) {
			p := openRouterV2Fixture(t, 1)
			p.manifest.MaxConcurrent = 2
			arrived := make(chan struct{}, 2)
			release := [2]chan struct{}{make(chan struct{}), make(chan struct{})}
			var mu sync.Mutex
			n := 0
			client := openRouterClient(p, openRouterRT(func(*http.Request) (*http.Response, error) {
				mu.Lock()
				i := n
				n++
				mu.Unlock()
				arrived <- struct{}{}
				<-release[i]
				return openRouterStatus(order[i]), nil
			}))
			done := [2]chan struct{}{make(chan struct{}), make(chan struct{})}
			for i := range 2 {
				go func() {
					defer close(done[i])
					if resp, err := client.Do(openRouterRequest()); err == nil {
						_ = resp.Body.Close()
						t.Error("failure accepted")
					}
				}()
				<-arrived
			}
			close(release[0])
			<-done[0]
			if u := p.Snapshot(); !u.Blocked || u.TransientLimited != (order[0] == 429) {
				t.Fatalf("after first failure: %+v", u)
			}
			close(release[1])
			<-done[1]
			if u := p.Snapshot(); !u.Blocked || u.TransientLimited {
				t.Fatalf("mixed failure marked transient-only: %+v", u)
			}
		})
	}
}

// 요청 내용 거부 중 context 초과만 호출 칸에 고정 표시로 남는다(#1048 이동찬·윤재상 P2). 413은 늘 context 초과다. 본문
// 원문은 오류에도 칸에도 남지 않고, 오류는 지금처럼 정책 오류 하나다. 다른 거부 문구는 표시하지 않는다.
func TestOpenRouterContextOverflowRejectionMarksSlot(t *testing.T) {
	overflowBody := `{"error":{"message":"This endpoint's maximum context length is 262144 tokens. However, you requested about 300000 tokens","code":400}}`
	for _, tc := range []struct {
		name     string
		status   int
		body     string
		overflow bool
	}{
		{"400 context length", 400, overflowBody, true},
		{"422 raw context_length_exceeded", 422, `{"error":{"message":"Provider returned error","metadata":{"raw":"{\"error\":{\"code\":\"context_length_exceeded\"}}"}}}`, true},
		{"413 any body", 413, "synthetic failure body", true},
		{"400 other rejection", 400, `{"error":{"message":"Invalid tool schema for function x","code":400}}`, false},
		{"400 not json", 400, "synthetic failure body", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := openRouterV2Fixture(t, 2)
			client := openRouterClient(p, openRouterRT(func(r *http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body)), Header: make(http.Header)}, nil
			}))
			slot := &OpenRouterCall{}
			resp, err := client.Do(openRouterRequest().WithContext(WithOpenRouterCall(context.Background(), slot)))
			if resp != nil {
				_ = resp.Body.Close()
			}
			if !errors.Is(err, ErrOpenRouterPolicy) || strings.Contains(err.Error(), "262144") || strings.Contains(err.Error(), "maximum context") {
				t.Fatalf("거부 오류: %v", err)
			}
			if r := slot.Result(); !r.Rejected || r.ContextOverflow != tc.overflow || r.Succeeded || r.TimedOut {
				t.Fatalf("호출 칸 %+v", r)
			}
		})
	}
}
