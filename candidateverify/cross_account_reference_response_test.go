package candidateverify

import (
	"testing"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
)

// 응답 속 다른 계정 값 신호(d-confirm-boost D1): 받은 응답에 다른 계정의 값이 나온 요청이 있으면 '다른 계정 객체를 가리킨 요청
// 없음'이 아니다. 요청한 쪽이 계정에 귀속되지 않아도(세션 없음) 같다. 근거 판정만 막고 근거 시도를 새로 고르지는 않는다.
func TestCrossAccountReferenceResponseValues(t *testing.T) {
	get := func(attempt, account string) e2proxy.HTTPObservation {
		o := e2proxy.HTTPObservation{AttemptRef: attempt, Method: "GET", RequestPath: "/api/orders", RequestAccountRef: account,
			ForwardAttempted: true, ResponseComplete: true, StatusCode: 200}
		if account != "" {
			o.RequestURLDigest = "digest-" + attempt
		}
		return o
	}
	call := func(observations ...e2proxy.HTTPObservation) e2runner.TrustedResult {
		var r e2runner.TrustedResult
		r.Call.Observations = observations
		return r
	}
	if !callWithoutCrossAccountReference(call(get("a1", "rev-b"), get("a2", "rev-b"))) {
		t.Fatal("baseline without any account value should be absent")
	}
	for name, o := range map[string]e2proxy.HTTPObservation{
		"attributed response with another account's values": func() e2proxy.HTTPObservation {
			o := get("a2", "rev-b")
			o.ResponseValueAccountRefs = []string{"rev-a"}
			return o
		}(),
		"sessionless response with an account's values": func() e2proxy.HTTPObservation {
			o := get("a2", "")
			o.ResponseValueAccountRefs = []string{"rev-a"}
			return o
		}(),
	} {
		if callWithoutCrossAccountReference(call(get("a1", "rev-b"), o)) {
			t.Fatalf("%s: marked absent", name)
		}
	}
}
