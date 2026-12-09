package e2proxy

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
)

// lateDeferredState는 기다리는 늦은 귀속 수·든 값 키 수·진행 중 순번 수다.
func lateDeferredState(e *Execution) (deferred, keys, inflight int) {
	e.objectValues.mu.Lock()
	defer e.objectValues.mu.Unlock()
	return len(e.objectValues.deferred), e.objectValues.deferredKeys, len(e.objectValues.inflight)
}

func waitDeferredDrained(t *testing.T, e *Execution) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		deferred, _, inflight := lateDeferredState(e)
		if deferred == 0 && inflight == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("늦은 귀속이 순번을 놓지 않음: 기다림 %d·진행 중 %d", deferred, inflight)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func heapInUse() uint64 {
	runtime.GC()
	var s runtime.MemStats
	runtime.ReadMemStats(&s)
	return s.HeapAlloc
}

// 확인이 늦는 미확인 세션으로 큰 응답을 여러 번 받아도(#1230 이동찬 P1, 민준 2026-12-09) 기다리는 귀속은 본문·자격 값을 들지
// 않고 수·키 상한까지만 남으며, 넘치면 가장 오래된 것부터 지금 귀속 없이 기억한다. 확인·실패·상한 시간 뒤에는 기다림과 쥔 순번이
// 모두 비고(재상 P3), 확인되면 남아 있던 요청의 값으로 B 요청을 다시 계산하고 밀려난 요청의 값은 A 값으로 세지 않는다.
func TestLateAttributionBoundedUnderLargeResponses(t *testing.T) {
	// 응답은 값 찾는 앞부분 상한(MaxObjectValueScanBytes)만큼이다. 기다리는 쪽이 본문을 들면 64건이면 64 MiB가 남는다.
	const responseBytes = MaxObjectValueScanBytes
	refA, refB := strings.Repeat("a", 64), strings.Repeat("b", 64)
	// 호출 상한 시간은 큰 응답을 순서대로 다 보낼 만큼 넉넉히 둔다(-race에서 1분으로는 모자랐다, #1230 이동찬 리뷰). 상한 시간
	// 갈래는 작은 응답 몇 건만 보내고 그 시간에 호출이 닫히는 것을 본다.
	for name, tc := range map[string]struct {
		resolve     string
		callTimeout time.Duration
		sent        int
		padBytes    int
	}{
		"confirmed": {"confirmed", 10 * time.Minute, MaxDeferredAttributions + 8, responseBytes},
		"failed":    {"failed", 10 * time.Minute, MaxDeferredAttributions + 8, responseBytes},
		"timeout":   {"", 5 * time.Second, 4, 1024},
	} {
		t.Run(name, func(t *testing.T) {
			pad := strings.Repeat("x", tc.padBytes)
			target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == "/allowed/big" {
					_, _ = fmt.Fprintf(w, `{"item":"it-%s","pad":"%s"}`, r.URL.Query().Get("n"), pad)
					return
				}
				_, _ = w.Write([]byte(`{"ok":true}`))
			}))
			t.Cleanup(target.Close)
			accounts := newLateAccounts(map[string]string{"token-a": refA, "token-b": refB}, map[string]string{"token-a": "pending", "token-b": "confirmed"})
			cfg := coreConfig(t, target.URL, &coreRecorder{}, 1000)
			cfg.Limits.MaxBodyBytes = 2 * responseBytes
			cfg.Limits.CallTimeout = tc.callTimeout
			accounts.install(&cfg)
			e, call := coreOpen(t, cfg)
			baseHeap, baseRoutines := heapInUse(), runtime.NumGoroutine()
			attempts := make([]string, tc.sent+1)
			for i := 1; i <= tc.sent; i++ {
				attempts[i] = lateSend(t, call, fmt.Sprintf("%s/allowed/big?n=%d", target.URL, 5500+i), "token-a")
			}
			deferred, keys, _ := lateDeferredState(e)
			// 기다리는 요청마다 URL·응답 값 키를 든다(키 수가 크기 상한에 들어감).
			if tc.resolve != "" && (deferred != MaxDeferredAttributions || keys > MaxDeferredKeys || keys < 2*deferred) {
				t.Fatalf("기다리는 귀속 %d(상한 %d)·키 %d", deferred, MaxDeferredAttributions, keys)
			}
			if grown := runtime.NumGoroutine() - baseRoutines; grown > MaxDeferredAttributions+16 {
				t.Fatalf("고루틴이 %d개 늘어남", grown)
			}
			// 기다리는 귀속이 본문을 들면 상한만큼 응답(64 × 1 MiB)이 남는다. 값 키·digest만 들면 그보다 훨씬 작다.
			if held := int64(heapInUse()) - int64(baseHeap); held > 32<<20 {
				t.Fatalf("기다리는 동안 힙 %d MiB를 쥠", held>>20)
			}
			if tc.resolve != "" {
				accounts.set("token-a", tc.resolve)
			}
			waitDeferredDrained(t, e)
			// 관찰의 계정 칸: 확인되면 남아 있던 요청만 A로 고쳐지고, 밀려난 요청은 미귀속 그대로다(#1230 이동찬 P2).
			wantLast := ""
			if tc.resolve == "confirmed" {
				wantLast = refA
			}
			// 호출 관찰은 앞쪽 일부만 남으므로(ObservationsTruncated) 남은 관찰마다 밀려났는지(앞 sent−64건)로 기대를 정한다.
			index := map[string]int{}
			for i, a := range attempts {
				index[a] = i
			}
			evictedSeen, keptSeen := 0, 0
			for _, o := range call.Result().Observations {
				i, ok := index[o.AttemptRef]
				if !ok || i == 0 {
					continue
				}
				want := wantLast
				if i <= tc.sent-MaxDeferredAttributions {
					want = ""
					evictedSeen++
				} else {
					keptSeen++
				}
				if o.RequestAccountRef != want {
					t.Fatalf("요청 %d의 관찰 계정 %q, 기대 %q(앞 %d건은 밀려남)", i, o.RequestAccountRef, want, tc.sent-MaxDeferredAttributions)
				}
			}
			if tc.resolve != "" && (evictedSeen == 0 || keptSeen == 0) {
				t.Fatalf("시험 전제: 밀려난 관찰 %d·남은 관찰 %d", evictedSeen, keptSeen)
			}
			next := coreNextCall(t, e)
			bRefs := func(n int) []string {
				b := lateSend(t, next, fmt.Sprintf("%s/allowed/items/it-%d", target.URL, 5500+n), "token-b")
				return lateObservation(t, next, b).URLValueAccountRefs
			}
			last := bRefs(tc.sent)
			if tc.resolve == "confirmed" {
				if len(last) != 1 || last[0] != refA {
					t.Fatalf("확인 뒤 B 요청이 A 값으로 다시 계산되지 않음: %v", last)
				}
				if first := bRefs(1); len(first) != 0 {
					t.Fatalf("기다림 상한에서 밀려난 요청의 값을 A 값으로 셈: %v", first)
				}
			} else if len(last) != 0 {
				t.Fatalf("확인 안 된 세션이 받은 값을 A 값으로 셈: %v", last)
			}
		})
	}
}
