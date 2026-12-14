package e2proxy

import "net/http"

// AttemptExchange는 모델 진단 요청 한 건이 대상에 실제로 보낸 요청과, 그 응답 중 도구(모델)에 돌려준 표현이다. 작업대
// 요청 상세가 헤더/본문을 보이는 데만 쓴다(계약 docs/contracts/workbench-live-data.md §4.1). 대상 응답과 시험 계정 자격,
// 세션 값은 그대로 둔다(절대규칙 2, 2026-11-26 DLP 폐기). 우리 보호 값(제어 비밀, E③ 표식)은 RedactRecord로 가린 뒤 넘긴다.
type AttemptExchange struct {
	Method string
	// Host는 요청의 Host다(없으면 요청 URL의 authority).
	Host string
	// Target은 origin-form 요청 대상(경로 + 질의)이다.
	Target         string
	RequestHeaders http.Header
	RequestBody    []byte
	// ResponseShown은 응답을 도구에 돌려줬는지다. 돌려주지 않은 응답(보류, 끊김, 미전송)은 헤더/본문을 넘기지 않는다.
	ResponseShown   bool
	ResponseHeaders http.Header
	// ResponseBody는 도구에 돌려준 본문이다(보호 값 가림, 본문 상한 자름 뒤).
	ResponseBody []byte
}

// AttemptExchangeObserver는 제품 실행의 화면용 요청/응답 원문 훅이다. 모델이 만든 진단 요청이 대상에 실제로 쓰였을 때만,
// 결과 영수증이 감사 기록된 뒤 Execution 잠금 밖에서 한 번 불린다. 프로그램 요청(인증 준비, 학습 로그인, E③ 확정, 후속
// 읽기)은 부르지 않는다. 허용 판단, 송신, 감사, 계수에 영향을 주지 않으며 오류를 돌려주지 않는다. 넘긴 값은 감사 저널과
// 영수증에 넣지 않는다.
type AttemptExchangeObserver func(r Receipt, x AttemptExchange)

// observeAttemptExchange는 보낸 요청과 도구에 돌려준 응답을 훅에 넘긴다. 헤더 값과 본문은 RedactRecord를 거친 사본이다.
func (c *Call) observeAttemptExchange(req *http.Request, sent http.Header, body []byte, resp *http.Response, shown []byte, r Receipt) {
	observer := c.e.cfg.AttemptExchangeObserver
	if observer == nil || req == nil || req.URL == nil || !r.RequestWritten {
		return
	}
	host := req.Host
	if host == "" {
		host = req.URL.Host
	}
	x := AttemptExchange{Method: req.Method, Host: string(c.e.RedactRecord([]byte(host))),
		Target: string(c.e.RedactRecord([]byte(req.URL.RequestURI()))), RequestHeaders: c.redactHeaders(sent),
		RequestBody: c.e.RedactRecord(body)}
	if resp != nil {
		x.ResponseShown = true
		x.ResponseHeaders = c.redactHeaders(resp.Header)
		x.ResponseBody = c.e.RedactRecord(shown)
	}
	observer(r, x)
}

// redactHeaders는 헤더 값마다 RedactRecord를 거친 사본이다. 이름은 그대로 둔다.
func (c *Call) redactHeaders(h http.Header) http.Header {
	out := make(http.Header, len(h))
	for name, values := range h {
		copied := make([]string, len(values))
		for i, v := range values {
			copied[i] = string(c.e.RedactRecord([]byte(v)))
		}
		out[name] = copied
	}
	return out
}
