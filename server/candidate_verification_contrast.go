package server

import (
	"context"
	"io"
	"log"
	"net/http"
	"net/url"
	"slices"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/learnedlogin"
	"github.com/Autumn-27/artex/loginattempt"
	"github.com/Autumn-27/artex/responseevidence"
)

// 선택 후보 학습 로그인 실행의 인증 대조(docs/contracts/selected-candidate-learned-login.md §4-1, 2026-12-04 팀 결정).
// 로그인 성공의 근거는 모델 로그인 계약 §4 authenticated_contrast 하나다: 질의 값까지 같은 GET URL에서 세션을 실은 응답이
// 열림이고 세션 없는 응답이 막힘이거나, 세션 없는 응답이 404이고 세션을 실은 응답이 200(로그인 화면 아님)이다. 세션 없는 응답은
// 이 실행이 계획 GET과 같은 URL로 다시 보내는 대조 요청(E② 프로그램 호출 login_contrast)에서만 얻는다. 대조 요청은 URL마다
// 하나, 계획의 contrast_requests(서로 다른 GET URL 수, 최대 3)까지이고 대조가 서면 더 보내지 않는다. 로그인 시도가 아니므로
// 연속 실패에 세지 않는다.

// CandidateAuthCheck는 학습 로그인 실행 하나의 인증 대조 결과다(값 없음).
type CandidateAuthCheck struct {
	// Contrast는 이번 실행에서 authenticated_contrast가 섰는지다.
	Contrast bool
	// ContrastRequests는 연 대조 요청 수(E② 호출 기준, 결과와 무관)다.
	ContrastRequests int
	// SessionEnded는 대조가 선 뒤 같은 대조 URL을 세션으로 다시 열어 막힘이었는지다(§4 session_ended, 실패 아님).
	SessionEnded bool
}

// selectedSessionState는 세션을 실은 계획 GET 응답의 §4 분류다.
type selectedSessionState int

const (
	// selectedSessionUnknown: 귀속·완료·근거가 부족하거나 열림·막힘 어느 쪽도 아니다(예: 404·500, 비밀번호 칸 화면).
	selectedSessionUnknown selectedSessionState = iota
	selectedSessionOpen
	selectedSessionBlocked
)

// selectedAnonResponse는 URL 하나의 대조 요청 결과다. sent가 거짓이면 보내지 못했거나 결과를 모른다(다시 보내지 않음).
type selectedAnonResponse struct {
	sent    bool
	status  int
	blocked bool
}

type selectedContrast struct {
	limit      int
	loginPaths []string
	anon       map[string]selectedAnonResponse
	// established는 대조가 선 URL이다(세션 끊김 판정에만 씀).
	established string
	check       CandidateAuthCheck
	// send는 계획 행동과 같은 URL로 대조 요청 하나를 보낸다(실행기는 sendSelectedContrast, 시험은 가짜).
	send func(CandidateLLMPlanAction) selectedAnonResponse
}

func newSelectedContrast(actions []CandidateLLMPlanAction, loginPaths []string, send func(CandidateLLMPlanAction) selectedAnonResponse) *selectedContrast {
	return &selectedContrast{limit: CandidateContrastRequests(actions), loginPaths: append([]string(nil), loginPaths...),
		anon: map[string]selectedAnonResponse{}, send: send}
}

// selectedActionURL은 계획 행동의 정확한 경로·질의 값이다(대조 비교 단위).
func selectedActionURL(action CandidateLLMPlanAction) string {
	u := action.ExactPath
	if query := selectedActionQuery(action.Query); query != "" {
		u += "?" + query
	}
	return u
}

// selectedSessionResponse는 세션을 실은 계획 GET 응답을 §4로 나눈다. 이 계정 세션 귀속과 완료가 확인된 응답만 쓴다.
//   - 막힘: 401·403이거나, 3xx이고 Location 경로가 로그인 화면 경로다.
//   - 열림: 400 미만이고 로그인 화면 경로로 리다이렉트되지 않았고 로그인 화면(HTML에 password 입력 칸)이 아니다. 3xx는 같은
//     origin의 Location 경로를 읽을 수 있을 때만, 2xx HTML은 구조 근거가 끝까지 있을 때만 열림이다.
func selectedSessionResponse(trusted e2runner.TrustedResult, accountRef string, loginPaths []string) (selectedSessionState, int) {
	if len(trusted.Call.Observations) != 1 {
		return selectedSessionUnknown, 0
	}
	o := trusted.Call.Observations[0]
	if !o.ResponseComplete || o.StatusCode == 0 || o.RequestAccountRef != accountRef || o.RequestAuthContext == "" ||
		o.RequestAuthContext == "none" || o.RequestAuthContext == "unknown" {
		return selectedSessionUnknown, 0
	}
	switch {
	case o.StatusCode == http.StatusUnauthorized || o.StatusCode == http.StatusForbidden:
		return selectedSessionBlocked, o.StatusCode
	case o.StatusCode >= 300 && o.StatusCode < 400:
		switch {
		case o.ResponseRedirectPath == "":
			return selectedSessionUnknown, o.StatusCode
		case slices.Contains(loginPaths, o.ResponseRedirectPath):
			return selectedSessionBlocked, o.StatusCode
		}
		return selectedSessionOpen, o.StatusCode
	case o.StatusCode >= 400 || o.StatusCode < 200 || o.Method != http.MethodGet:
		return selectedSessionUnknown, o.StatusCode
	}
	ev := selectedResponseEvidence(trusted, o)
	if ev == nil || ev.State != responseevidence.StateComplete {
		return selectedSessionUnknown, o.StatusCode
	}
	if ev.MediaClass != "html" {
		return selectedSessionOpen, o.StatusCode
	}
	if !selectedHTMLComplete(ev) {
		return selectedSessionUnknown, o.StatusCode
	}
	for _, form := range ev.HTML.Forms {
		for _, input := range form.Inputs {
			if input.Type == "password" {
				return selectedSessionUnknown, o.StatusCode
			}
		}
	}
	return selectedSessionOpen, o.StatusCode
}

// established는 세션 응답과 대조 요청 결과가 §4 authenticated_contrast인지다.
func (a selectedAnonResponse) established(state selectedSessionState, sessionStatus int) bool {
	if !a.sent || state != selectedSessionOpen {
		return false
	}
	return a.blocked || a.status == http.StatusNotFound && sessionStatus == http.StatusOK
}

// step은 계획 행동 하나를 보낸 뒤 대조를 이어 간다. 대조 전이면 열림인 GET URL에 대조 요청을 하나 보내고, 대조가 선 뒤에는
// 같은 대조 URL의 막힘만 세션 끊김으로 남긴다. 실패한 대조 요청은 그 요청만 실패다(다시 보내지 않음).
func (c *selectedContrast) step(action CandidateLLMPlanAction, trusted e2runner.TrustedResult, accountRef string) {
	if c == nil || action.Method != http.MethodGet {
		return
	}
	key := selectedActionURL(action)
	state, status := selectedSessionResponse(trusted, accountRef, c.loginPaths)
	if c.check.Contrast {
		if key == c.established && state == selectedSessionBlocked {
			c.check.SessionEnded = true
		}
		return
	}
	anon, tried := c.anon[key]
	if !tried && state == selectedSessionOpen && c.check.ContrastRequests < c.limit {
		c.check.ContrastRequests++
		if c.send != nil {
			anon = c.send(action)
		}
		c.anon[key] = anon
	}
	if anon.established(state, status) {
		c.check.Contrast, c.established = true, key
	}
}

// sendSelectedContrast는 계획 GET과 같은 URL·같은 승인 헤더로 세션 없는 GET을 하나 보낸다. E②가 보호 세션을 붙이지 않고
// 인증 헤더가 실리면 거부한다(ProgramLoginContrast). 승인 규칙 범위·제외 경로·예산·감사는 그대로 받는다.
func (r *E2HTTPRuntime) sendSelectedContrast(ctx context.Context, lease *E2HTTPRunOptions, origin string, action CandidateLLMPlanAction,
	loginPaths []string) selectedAnonResponse {
	originURL, err := url.Parse(origin)
	if lease == nil || lease.Execution == nil || err != nil || originURL.Host == "" {
		return selectedAnonResponse{}
	}
	call, err := lease.Execution.BeginProgramCall(ctx, e2proxy.ProgramLoginContrast, "login-contrast")
	if err != nil {
		log.Print("[candidate-e2] 대조 요청 호출을 열지 못함")
		return selectedAnonResponse{}
	}
	lease.programCalls.add(call.Ref())
	defer func() {
		if _, closeErr := call.Close(context.WithoutCancel(ctx)); closeErr != nil {
			log.Print("[candidate-e2] 대조 요청 호출을 닫지 못함")
		}
	}()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+selectedActionURL(action), nil)
	if err != nil {
		return selectedAnonResponse{}
	}
	for name, value := range action.Headers {
		req.Header.Set(name, value)
	}
	resp, _, err := call.Do(ctx, req)
	if err != nil || resp == nil {
		return selectedAnonResponse{}
	}
	if _, err := io.Copy(io.Discard, io.LimitReader(resp.Body, loginattempt.MaxObservedBodyBytes)); err != nil {
		log.Print("[candidate-e2] 대조 요청 응답 본문을 다 읽지 못함")
	}
	if err := resp.Body.Close(); err != nil {
		log.Print("[candidate-e2] 대조 요청 응답을 닫지 못함")
	}
	out := selectedAnonResponse{sent: true, status: resp.StatusCode}
	redirect := learnedlogin.RedirectPath(originURL, learnedlogin.Response{Status: resp.StatusCode, Header: resp.Header})
	out.blocked = resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden ||
		redirect != "" && slices.Contains(loginPaths, redirect)
	return out
}
