package e2proxy

import "net/http"

// AttemptPathObserver는 시도마다 한 번, 결과 영수증이 감사 기록된 뒤 Execution 잠금 밖에서 불린다.
// escapedPath는 정규화한 요청의 url.URL.EscapedPath()로, 계측기가 전달 요청에서 보는 표현과 같다.
// 거부된 요청도 같은 규칙으로 만들지만 보낸 것으로 표시하지 않는다(영수증의 decision·forward_attempted 그대로).
// 요청 URL을 만들 수 없던 거부(형식 오류·CONNECT 단계)는 ""다.
// 평가 전용 경로 투영(진단 요청 반복 차단 수, browser-acceptance.md §6)을 위한 것이고 허용 판단·송신·감사·계수에
// 영향을 주지 않는다. 오류를 돌려주지 않으며 짧게 끝나야 한다. 이 훅의 경로 원문은 감사 저널·영수증에 넣지 않는다.
// 진단 HTTPObservation의 별도 RequestPath는 보호값·query·길이 검사를 통과한 송신 시도에만 남긴다. 표시 전용 RequestTarget은
// 질의를 포함해 보내지 않은 시도에도 남기되 같은 보호 검사를 거친다(diagnostic.go).
type AttemptPathObserver func(r Receipt, escapedPath string)

// AttemptObservation은 제품 화면용 시도 기록 한 건이다(AttemptObserver). 계정 귀속 두 칸은 진단 관찰(HTTPObservation)의
// RequestAuthContext·RequestAccountRef와 같은 시점·같은 계산으로 정한 값이다(값·헤더 이름 없음). 전달을 시도하지 않은
// 시도는 둘 다 빈 값이다. AccountRef가 빈 값이면 실제로 실은 자격을 한 계정에 묶지 못한 것이다(세션 없음·섞임·미확인).
type AttemptObservation struct {
	EscapedPath string
	// RawQuery는 그 시도 요청의 쿼리 원문이다(없으면 빈 값). 화면용 시도 기록에서 쿼리 ID 객체 결속(R1)에만 쓰고, 허용 판단·송신·
	// 감사·계수에는 영향이 없다.
	RawQuery string
	// QueryPresent는 값이 없는 '?'도 원래 요청에 쿼리가 있었음을 보존한다. 경로 ID 객체를 쿼리 없이 다시 읽어도 같은 요청인지
	// 판단할 때 쓴다.
	QueryPresent bool
	AuthContext  string
	AccountRef   string
}

// AttemptObserver는 제품 실행의 화면용 시도 기록 훅이다(경로 원문 + 계정 귀속, docs/contracts/multi-account-authorization.md
// §3-1). AttemptPathObserver와 같은 때·같은 규칙으로 불리고, 허용 판단·송신·감사·계수에 영향을 주지 않는다. 계정 귀속은
// 표시·집계용이고 감사 저널·영수증에 넣지 않는다.
type AttemptObserver func(r Receipt, o AttemptObservation)

func (c *Call) observeAttemptPath(req *http.Request, r Receipt, account ...string) {
	pathObserver, observer := c.e.cfg.AttemptPathObserver, c.e.cfg.AttemptObserver
	if pathObserver == nil && observer == nil {
		return
	}
	path := ""
	if req != nil && req.URL != nil {
		path = req.URL.EscapedPath()
	}
	if pathObserver != nil {
		pathObserver(r, path)
	}
	if observer != nil {
		o := AttemptObservation{EscapedPath: path}
		if req != nil && req.URL != nil {
			o.RawQuery = req.URL.RawQuery
			o.QueryPresent = req.URL.RawQuery != "" || req.URL.ForceQuery
		}
		if len(account) == 2 {
			o.AuthContext, o.AccountRef = account[0], account[1]
		}
		observer(r, o)
	}
}
