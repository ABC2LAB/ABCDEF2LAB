package agent

import (
	"context"
	"fmt"
	"strings"
)

// 이 회차 E② 전송 요청 목록 훅(작업 54). 서버(E2HTTPRuntime)가 계획 문맥에 싣는다. 특정 목표에 묶지 않는다: 그 밖 유형 목표
// 확인(diagnostic_coverage.go)이 처음 쓰고, 다른 목표 확인도 같은 훅으로 메서드·경로를 읽을 수 있다.

// E2HTTPSentRequest는 이 회차 E② 전송 요청 하나의 메서드와 질의를 뺀 경로다(E② 관찰 request_compare_path).
type E2HTTPSentRequest struct {
	Method, Path string
	// 프로그램 응답 신호가 저장된 신뢰 관찰과 같은 송신인지 확인할 때만 쓴다.
	AttemptRef string
	Sequence   uint64
	// Status는 받은 HTTP 상태다. 0은 응답을 모른다는 뜻이다. 시험 범위 확인이 형식 거절만 받은 시험을 가르는 데 쓴다(작업 68).
	Status int
	// Account는 E②가 이 요청을 귀속한 시험 계정 판(E② request_account_ref, 비밀 아닌 값)이다. 세션 없이 보냈거나 귀속하지
	// 못한 요청은 비어 있다. 시험 범위 하한(D11, 2026-12-12)이 객체 끝점을 시험 계정·다른 객체(Path)로 요청했는지 보는 데 쓴다.
	Account string
	// IntentID는 이 요청을 보낸 Worker 의도다(E② 호출 기록의 intent). 시험 범위 tried 출처(작업 84 3바퀴)가 기록을 쓴 의도의
	// 요청만 세는 데 쓴다. 모르면 0이다.
	IntentID int64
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

// E2HTTPExcludedPaths는 이 회차 E② 정책의 운영자 제외 경로 목록을 읽는다(작업 84). 시험 범위 목표가 E②가 늘 거부하는 끝점을
// 분모에서 빼고, Planner 상황 입력이 그 경로에 계획하지 않게 알리는 데만 쓴다. 송신 허용·거부는 E②가 따로 집행하고, 이
// 목록으로 바뀌지 않는다. 비어 있으면 제외 경로가 없거나 아직 모른다.
type E2HTTPExcludedPaths func() []string

type e2HTTPExcludedPathsKey struct{}

// WithE2HTTPExcludedPaths는 진단 Planner 문맥에 운영자 제외 경로 목록 함수를 싣는다.
func WithE2HTTPExcludedPaths(ctx context.Context, read E2HTTPExcludedPaths) context.Context {
	return context.WithValue(ctx, e2HTTPExcludedPathsKey{}, read)
}

// E2HTTPExcludedPathsFrom은 진단 Planner 문맥의 운영자 제외 경로 목록 함수다. 없으면 nil이다(모든 endpoint 자산을 센다).
func E2HTTPExcludedPathsFrom(ctx context.Context) E2HTTPExcludedPaths {
	read, _ := ctx.Value(e2HTTPExcludedPathsKey{}).(E2HTTPExcludedPaths)
	return read
}

// E2HTTPModelMethods는 이 회차 E② 승인 규칙이 모델 진단 요청에 허용하는 메서드 목록을 읽는다(작업 84 2바퀴). 12/12 VAmPI
// 2바퀴에서 쓰기 승인이 POST/PUT/PATCH라 E②가 보내지 않는 DELETE 끝점 하나가 'tried'도(요청 없음), 주입 'not_applicable'도
// (입력 있는 끝점, #1303) 될 수 없어 시험 범위 목표 두 개를 35분 동안 막았다. 빈 목록이면 메서드로는 아무 자산도 빼지 않는다.
type E2HTTPModelMethods func() []string

type e2HTTPModelMethodsKey struct{}

// WithE2HTTPModelMethods는 진단 Planner 문맥에 승인 메서드 목록 함수를 싣는다.
func WithE2HTTPModelMethods(ctx context.Context, read E2HTTPModelMethods) context.Context {
	return context.WithValue(ctx, e2HTTPModelMethodsKey{}, read)
}

// E2HTTPModelMethodsFrom은 진단 Planner 문맥의 승인 메서드 목록 함수다. 없으면 nil이다(메서드로는 자산을 빼지 않음).
func E2HTTPModelMethodsFrom(ctx context.Context) E2HTTPModelMethods {
	read, _ := ctx.Value(e2HTTPModelMethodsKey{}).(E2HTTPModelMethods)
	return read
}

// renderE2HTTPModelMethods는 Planner 상황 입력의 승인 메서드 안내다. 목록이 비면 빈 문자열이다(입력 바이트 불변).
func renderE2HTTPModelMethods(methods []string) string {
	if len(methods) == 0 {
		return ""
	}
	return "\n\n[Approved methods] Worker requests in this run can use only these HTTP methods: " + strings.Join(methods, ", ") +
		". E2 refuses any other method, so do not plan tests that need one; endpoint assets with another method are not counted for the coverage goals."
}

// e2HTTPExcludedPathsShown은 Planner 상황 입력에 싣는 제외 경로 수 상한이다(정책 상한보다 작게 잘라 입력을 키우지 않음).
const e2HTTPExcludedPathsShown = 20

// renderE2HTTPExcludedPaths는 Planner 상황 입력의 운영자 제외 경로 안내다. 목록이 비면 빈 문자열이다(입력 바이트 불변).
func renderE2HTTPExcludedPaths(paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	shown := paths
	more := ""
	if len(shown) > e2HTTPExcludedPathsShown {
		shown = shown[:e2HTTPExcludedPathsShown]
		more = fmt.Sprintf(" and %d more", len(paths)-e2HTTPExcludedPathsShown)
	}
	return "\n\n[Operator-excluded paths] E2 refuses every request to these paths and their descendants (* matches one path segment), so do not plan tests on them; endpoint assets under them are not counted for the coverage goals: " +
		strings.Join(shown, ", ") + more
}
