//go:build linux

package server

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/e2proxy"
)

// 화면용 요청/응답 기록은 보낸 시도마다 0700 디렉터리 안 0600 파일 하나다. 대상 값(세션, 응답)은 그대로 두고, 보호 값이
// 든 헤더 값은 [REDACTED], 보호 값이 든 본문과 이진 본문은 사유만 남긴다. 본문은 상한에서 자른다. 보내지 않은 시도, 시도
// ID가 틀린 영수증, 보호 값 판단이 없는 훅은 남기지 않고, 같은 시도 파일을 덮지 않으며 링크를 따라가지 않는다.
func TestProductAttemptExchangesWritesPrivateRows(t *testing.T) {
	dir := t.TempDir()
	const secret = "synthetic-control-secret"
	protected := func(v string) bool { return strings.Contains(v, secret) }
	observe := productAttemptExchanges(dir, protected)
	id := strings.Repeat("a", 32)
	sent := e2proxy.Receipt{AttemptID: id, Method: http.MethodPost, RequestWritten: true}
	long := strings.Repeat("가", E2ExchangeBodyMaxBytes) // 3바이트 글자라 상한이 글자 중간에 걸린다
	observe(sent, e2proxy.AttemptExchange{Method: http.MethodPost, Host: "target.test", Target: "/api/users/123?debug=1",
		RequestHeaders: http.Header{"Authorization": {"Bearer target-session"}, "X-Control": {"k " + secret}},
		RequestBody:    []byte(`{"password":"test-account-pass"}`),
		ResponseShown:  true, ResponseHeaders: http.Header{"Content-Type": {"application/json"}},
		ResponseBody: []byte(long)})
	path := filepath.Join(dir, E2AttemptExchangesDir, id+".json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal("exchange file not private")
	}
	if info, err := os.Stat(filepath.Dir(path)); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatal("exchange dir not private")
	}
	if strings.Contains(string(raw), secret) {
		t.Fatal("protected value written")
	}
	var row E2AttemptExchangeRow
	if err := json.Unmarshal(raw, &row); err != nil {
		t.Fatal(err)
	}
	wantHeaders := []E2ExchangeHeader{{Name: "Authorization", Value: "Bearer target-session"}, {Name: "X-Control", Value: "[REDACTED]"}}
	if row.Version != E2AttemptExchangeVersion || row.AttemptID != id || row.Method != http.MethodPost || row.Host != "target.test" || row.Target != "/api/users/123?debug=1" ||
		!reflect.DeepEqual(row.RequestHeaders.Lines, wantHeaders) || row.RequestBody.Text != `{"password":"test-account-pass"}` || !row.ResponseShown {
		t.Fatalf("row %+v", row)
	}
	res := row.ResponseBody
	if res == nil || !res.Truncated || res.Size != len(long) || len(res.Text) > E2ExchangeBodyMaxBytes || !strings.HasPrefix(long, res.Text) || res.Text == "" {
		t.Fatalf("response body %+v", res)
	}
	// 같은 시도 파일은 덮지 않는다
	observe(sent, e2proxy.AttemptExchange{Method: http.MethodGet, RequestHeaders: http.Header{}})
	if again, _ := os.ReadFile(path); string(again) != string(raw) {
		t.Fatal("exchange file overwritten")
	}
	// 보호 값이 든 본문, 이진 본문은 사유만, 응답을 돌려주지 않은 시도는 응답 칸이 없다
	other := strings.Repeat("b", 32)
	observe(e2proxy.Receipt{AttemptID: other, Method: http.MethodPut, RequestWritten: true}, e2proxy.AttemptExchange{Method: http.MethodPut,
		Target: "/x/" + secret, RequestHeaders: http.Header{}, RequestBody: []byte("token=" + secret)})
	third := strings.Repeat("c", 32)
	observe(e2proxy.Receipt{AttemptID: third, Method: http.MethodPost, RequestWritten: true}, e2proxy.AttemptExchange{Method: http.MethodPost,
		RequestHeaders: http.Header{}, RequestBody: []byte{0xff, 0xfe}, ResponseShown: true, ResponseHeaders: http.Header{}, ResponseBody: nil})
	for _, c := range []struct {
		id               string
		body             E2ExchangeBody
		target, withheld string
		shown            bool
	}{
		{other, E2ExchangeBody{Size: len("token=" + secret), Withheld: E2ExchangeWithheldProtected}, "", E2ExchangeWithheldProtected, false},
		{third, E2ExchangeBody{Size: 2, Withheld: E2ExchangeWithheldBinary}, "", "", true},
	} {
		raw, err := os.ReadFile(filepath.Join(dir, E2AttemptExchangesDir, c.id+".json"))
		var row E2AttemptExchangeRow
		if err != nil || json.Unmarshal(raw, &row) != nil || strings.Contains(string(raw), secret) || row.RequestBody != c.body ||
			row.Target != c.target || row.TargetWithheld != c.withheld || row.ResponseShown != c.shown || (row.ResponseBody != nil) != c.shown {
			t.Fatalf("row %s = %+v (%v)", c.id, row, err)
		}
	}
	// 보내지 않은 시도, 틀린 시도 ID, 보호 값 판단 없는 훅은 남기지 않는다
	quiet := t.TempDir()
	productAttemptExchanges(quiet, protected)(e2proxy.Receipt{AttemptID: id}, e2proxy.AttemptExchange{RequestHeaders: http.Header{}})
	productAttemptExchanges(quiet, protected)(e2proxy.Receipt{AttemptID: "../x", RequestWritten: true}, e2proxy.AttemptExchange{RequestHeaders: http.Header{}})
	productAttemptExchanges(quiet, nil)(sent, e2proxy.AttemptExchange{RequestHeaders: http.Header{}})
	if entries, _ := os.ReadDir(filepath.Join(quiet, E2AttemptExchangesDir)); len(entries) != 0 {
		t.Fatalf("unexpected rows: %d", len(entries))
	}
	// 디렉터리 자리가 링크면 쓰지 않는다
	linked := t.TempDir()
	elsewhere := t.TempDir()
	if err := os.Symlink(elsewhere, filepath.Join(linked, E2AttemptExchangesDir)); err != nil {
		t.Fatal(err)
	}
	productAttemptExchanges(linked, protected)(sent, e2proxy.AttemptExchange{RequestHeaders: http.Header{}})
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Fatal("exchange written through a symlink")
	}
}
