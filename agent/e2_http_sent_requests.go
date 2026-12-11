package agent

import "context"

// 이 회차 E② 전송 요청 목록 훅(작업 54). 서버(E2HTTPRuntime)가 계획 문맥에 싣는다. 특정 목표에 묶지 않는다: 그 밖 유형 목표
// 확인(diagnostic_coverage.go)이 처음 쓰고, 다른 목표 확인도 같은 훅으로 메서드·경로를 읽을 수 있다.

// E2HTTPSentRequest는 이 회차 E② 전송 요청 하나의 메서드와 질의를 뺀 경로다(E② 관찰 request_compare_path).
type E2HTTPSentRequest struct {
	Method, Path string
	// Status는 받은 HTTP 상태다. 0은 응답을 모른다는 뜻이다. 시험 범위 확인이 형식 거절만 받은 시험을 가르는 데 쓴다(작업 68).
	Status int
	// Account는 E②가 이 요청을 귀속한 시험 계정 판(E② request_account_ref, 비밀 아닌 값)이다. 세션 없이 보냈거나 귀속하지
	// 못한 요청은 비어 있다. URLDigest는 실제로 보낸 경로·질의의 SHA-256(E② request_url_digest)이고, 보호 값이 든 URL이면 비어
	// 있다. 둘 다 시험 범위 하한(D11, 2026-12-12)이 객체 끝점을 시험 계정·다른 객체로 요청했는지 보는 데 쓴다.
	Account, URLDigest string
}

// E2HTTPSentRequests는 이 회차 E② 전송 요청 목록을 읽는다. 읽지 못하면 ok가 거짓이다.
type E2HTTPSentRequests func() (requests []E2HTTPSentRequest, ok bool)

type e2HTTPSentRequestsKey struct{}

// WithE2HTTPSentRequests는 진단 Planner 문맥에 E② 전송 요청 목록 함수를 싣는다.
func WithE2HTTPSentRequests(ctx context.Context, read E2HTTPSentRequests) context.Context {
	return context.WithValue(ctx, e2HTTPSentRequestsKey{}, read)
}

// E2HTTPSentRequestsFrom은 진단 Planner 문맥의 E② 전송 요청 목록 함수다. 없으면 nil이다(그 밖 유형 목표 확인은 그때 거절한다).
func E2HTTPSentRequestsFrom(ctx context.Context) E2HTTPSentRequests {
	read, _ := ctx.Value(e2HTTPSentRequestsKey{}).(E2HTTPSentRequests)
	return read
}
