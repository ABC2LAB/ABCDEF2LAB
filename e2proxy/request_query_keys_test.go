package e2proxy

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 관찰의 쿼리 키 근거: 실제로 보낸 요청의 키 이름만(값 없음·정렬·중복 없음·상한), 선언 키 모양이 아니거나 보호 값이 든 이름은 뺀다.
func TestRequestQueryKeys(t *testing.T) {
	redact := func(b []byte) []byte { return bytes.ReplaceAll(b, []byte("secretvalue"), []byte("[REDACTED]")) }
	many := make([]string, 0, MaxRequestQueryKeys+4)
	for i := 0; i < MaxRequestQueryKeys+4; i++ {
		many = append(many, "k"+strings.Repeat("x", i+1)+"=1")
	}
	for _, tc := range []struct {
		raw  string
		want []string
	}{
		{"", nil},
		{"report_id=a", []string{"report_id"}},
		{"sort=x&report_id=a&page=1", []string{"page", "report_id", "sort"}},
		{"report_id=a&report_id=b", []string{"report_id"}},
		{"report%5Fid=a", []string{"report_id"}},
		{"report_id", []string{"report_id"}},
		{"a+b=1&c%20d=2&e%=3&=4&ids[]=5&x=1", []string{"x"}},
		{"secretvalue=1&page=1", []string{"page"}},
		{"a;report_id=1", nil},
		{strings.Join(many, "&"), func() []string {
			out := make([]string, 0, MaxRequestQueryKeys)
			for i := 0; i < MaxRequestQueryKeys; i++ {
				out = append(out, strings.SplitN(many[i], "=", 2)[0])
			}
			return out
		}()},
	} {
		got := requestQueryKeys(tc.raw, redact)
		if strings.Join(got, ",") != strings.Join(tc.want, ",") || len(got) != len(tc.want) {
			t.Errorf("%q = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

// 진단 요청 관찰에 실제로 보낸 쿼리 키 이름이 실린다(값 없음). 보내지 않은 요청에는 없다.
func TestHTTPObservationCarriesSentQueryKeyNames(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") }))
	defer target.Close()
	e, c := coreOpen(t, coreConfig(t, target.URL, &coreRecorder{}, 4))
	resp, _, err := c.Do(t.Context(), coreRequest(t, "GET", target.URL+"/allowed/report?sort=new&report_id=secret-value-1"))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if _, _, err := c.Do(t.Context(), coreRequest(t, "GET", target.URL+"/denied?report_id=x")); err == nil {
		t.Fatal("범위 밖 요청이 나감")
	}
	e.mu.Lock()
	obs := cloneHTTPObservations(c.diagnostics)
	e.mu.Unlock()
	if len(obs) != 2 {
		t.Fatalf("관찰 수: %d", len(obs))
	}
	if strings.Join(obs[0].RequestQueryKeys, ",") != "report_id,sort" || len(obs[1].RequestQueryKeys) != 0 {
		t.Fatalf("쿼리 키 근거: %v / %v", obs[0].RequestQueryKeys, obs[1].RequestQueryKeys)
	}
	// 쿼리 값은 표시 전용 요청 대상 원문(RequestTarget)에만 남는다(절대규칙 2). 키 근거·비교 칸에는 값이 없다.
	if obs[0].RequestTarget != "/allowed/report?sort=new&report_id=secret-value-1" || obs[1].RequestTarget != "/denied?report_id=x" {
		t.Fatalf("요청 대상 원문: %q / %q", obs[0].RequestTarget, obs[1].RequestTarget)
	}
	keysOnly := cloneHTTPObservations(obs)
	for i := range keysOnly {
		keysOnly[i].RequestTarget = ""
	}
	raw, _ := json.Marshal(keysOnly)
	if bytes.Contains(raw, []byte("secret-value-1")) || bytes.Contains(raw, []byte(`"new"`)) {
		t.Fatal("관찰에 쿼리 값이 남음")
	}
	cloned := cloneHTTPObservations(obs)
	cloned[0].RequestQueryKeys[0] = "changed"
	if obs[0].RequestQueryKeys[0] != "report_id" {
		t.Fatal("관찰 사본이 키 목록을 공유함")
	}
}
