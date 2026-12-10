package agent

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/e2proxy"
	"github.com/Autumn-27/artex/e2runner"
	"github.com/Autumn-27/artex/responseevidence"
)

// 합성 응답 헤더 값. 실제 대상 값이 아니다. 도구 결과에는 이 값·쿠키 이름이 나오면 안 된다.
const (
	headerFactCookieName  = "synthetic_session_name"
	headerFactCookieValue = "synthetic-session-value"
	headerFactBanner      = "SyntheticFramework"
)

func headerFactEvidence(attempt string, header http.Header) e2proxy.ResponseEvidence {
	ev := responseevidence.Extract(responseevidence.Response{Received: true, Complete: true, StatusCode: 200, Method: "GET",
		ContentType: "application/json", Header: header, Body: []byte(`{"body_field_name":1}`)}, responseevidence.Limits{}, nil)
	return e2proxy.ResponseEvidence{AttemptRef: attempt, Evidence: ev}
}

func headerFactResult(evidence ...e2proxy.ResponseEvidence) e2runner.Result {
	var observations []e2proxy.HTTPObservation
	for i, ev := range evidence {
		observations = append(observations, e2proxy.HTTPObservation{Sequence: uint64(i + 1), AttemptRef: ev.AttemptRef, Method: "GET", Endpoint: "/page",
			Decision: "allowed", StatusCode: 200, ResponseComplete: true, ForwardAttempted: true, AuditComplete: true, ObservedAt: time.Now().UTC()})
	}
	return e2runner.Result{ToolOutput: "HTTP/1.1 200 OK\r\nContent-Type: text/html\r\n\r\n<p>synthetic</p>", Trusted: e2runner.TrustedResult{
		Final: true, Classification: "completed", Call: e2proxy.CallResult{CallRef: "header-call", Final: true, AuditComplete: true,
			Observations: observations, ResponseEvidence: evidence}}}
}

type headerFactView struct {
	ResponseHeaders []struct {
		AttemptRefs        []string                  `json:"attempt_refs"`
		Present            []string                  `json:"present"`
		ContentTypeOptions string                    `json:"content_type_options"`
		CORSAllowOrigin    string                    `json:"cors_allow_origin"`
		Cookies            *responseevidence.Cookies `json:"cookies"`
	} `json:"response_headers"`
	Limited       bool            `json:"response_headers_limited"`
	WorkerControl json.RawMessage `json:"worker_control"`
}

// E²가 응답마다 모은 헤더 사실(값·쿠키 이름 없음)을 진단 Worker 도구 결과에 같은 사실끼리 묶어 싣는다(작업 73 A4b). 보안 설정·
// 세션 쿠키 시험 재료를 모델이 curl -i를 쓴 때에만 보던 것을 바꾼다. 본문 구조·저장용 응답 근거·회차 끝 신뢰 결과는 그대로다.
func TestResponseHeaderFactsReachWorkerModel(t *testing.T) {
	session := http.Header{}
	session.Add("Set-Cookie", headerFactCookieName+"="+headerFactCookieValue+"; Path=/; HttpOnly")
	session.Set("X-Powered-By", headerFactBanner)
	hardened := http.Header{}
	hardened.Set("X-Content-Type-Options", "nosniff")
	hardened.Set("Access-Control-Allow-Origin", "*")
	result := headerFactResult(headerFactEvidence("a1", session), headerFactEvidence("a2", session.Clone()), headerFactEvidence("a3", hardened),
		e2proxy.ResponseEvidence{AttemptRef: "a4"})
	encoded := encodeE2HTTPResult(result, false).Flatten()
	for _, leaked := range []string{headerFactCookieName, headerFactCookieValue, headerFactBanner, "body_field_name", "response_evidence"} {
		if strings.Contains(encoded, leaked) {
			t.Fatalf("도구 결과에 %q가 실림: %s", leaked, encoded)
		}
	}
	var view headerFactView
	if err := json.Unmarshal([]byte(encoded), &view); err != nil {
		t.Fatal(err)
	}
	if len(view.ResponseHeaders) != 2 || view.Limited || view.WorkerControl != nil {
		t.Fatalf("헤더 사실 묶음이 다름: %s", encoded)
	}
	first, second := view.ResponseHeaders[0], view.ResponseHeaders[1]
	if strings.Join(first.AttemptRefs, ",") != "a1,a2" || first.Cookies == nil || first.Cookies.Count != 1 || first.Cookies.HTTPOnly != 1 ||
		first.Cookies.Secure != 0 || first.Cookies.SameSiteMissing != 1 || !strings.Contains(strings.Join(first.Present, ","), "X-Powered-By") {
		t.Fatalf("세션 쿠키 응답 사실이 다름: %+v", first)
	}
	if strings.Join(second.AttemptRefs, ",") != "a3" || second.ContentTypeOptions != "nosniff" || second.CORSAllowOrigin != "wildcard" {
		t.Fatalf("두 번째 응답 사실이 다름: %+v", second)
	}
	if len(result.Trusted.Call.ResponseEvidence) != 4 || result.Trusted.Call.ResponseEvidence[0].Evidence.Headers == nil {
		t.Fatal("인코딩이 회차 끝에 다시 읽는 신뢰 결과를 바꿈")
	}
	// 작업자 통제 칸은 지금처럼 있을 때만 실린다.
	withControl := encodeE2HTTPResult(result, false, E2HTTPControlView{}).Flatten()
	if err := json.Unmarshal([]byte(withControl), &view); err != nil || view.WorkerControl == nil {
		t.Fatalf("worker_control이 빠짐: %v %s", err, withControl)
	}
	// 헤더 사실이 없으면 칸 자체가 없다.
	if plain := encodeE2HTTPResult(headerFactResult(e2proxy.ResponseEvidence{AttemptRef: "a9"}), false).Flatten(); strings.Contains(plain, "response_headers") {
		t.Fatalf("헤더 사실 없는 결과에 칸이 생김: %s", plain)
	}
}

// 서로 다른 헤더 모양이 상한보다 많으면 앞 묶음만 싣고 response_headers_limited로 알린다(같은 모양 시도는 계속 묶는다).
func TestResponseHeaderFactsLimited(t *testing.T) {
	var evidence []e2proxy.ResponseEvidence
	for i := 0; i < e2HTTPMaxResponseHeaderGroups+2; i++ {
		h := http.Header{}
		for j := 0; j <= i; j++ {
			h.Add("Set-Cookie", "c"+strconv.Itoa(j)+"=v; Secure")
		}
		evidence = append(evidence, headerFactEvidence("shape-"+strconv.Itoa(i), h))
	}
	same := evidence[0]
	same.AttemptRef = "shape-0-again"
	evidence = append(evidence, same)
	groups, limited := e2HTTPResponseHeaderGroups(evidence)
	if len(groups) != e2HTTPMaxResponseHeaderGroups || !limited || strings.Join(groups[0].AttemptRefs, ",") != "shape-0,shape-0-again" {
		t.Fatalf("상한 처리가 다름: groups=%d limited=%v first=%v", len(groups), limited, groups[0].AttemptRefs)
	}
	for len(evidence) < 32 {
		duplicate := evidence[0]
		duplicate.AttemptRef = fmt.Sprintf("%032x", len(evidence))
		evidence = append(evidence, duplicate)
	}
	result := headerFactResult(evidence...)
	encoded := encodeE2HTTPResult(result, false).Flatten()
	var view headerFactView
	if err := json.Unmarshal([]byte(encoded), &view); err != nil || !view.Limited || len(view.ResponseHeaders) != e2HTTPMaxResponseHeaderGroups {
		t.Fatalf("도구 결과의 생략 표시가 다름: %v %s", err, encoded)
	}
	withoutEvidence := result
	withoutEvidence.Trusted.Call.ResponseEvidence = nil
	addedBytes := len(encoded) - len(encodeE2HTTPResult(withoutEvidence, false).Flatten())
	if addedBytes > 10<<10 {
		t.Fatalf("32개 시도와 8개 묶음의 도구 결과 증가량이 너무 큼: %d바이트", addedBytes)
	}
	t.Logf("32개 시도와 8개 묶음의 도구 결과 증가량: %d바이트", addedBytes)
}

// 시스템 프롬프트가 적는 present 대상 목록은 E²가 실제로 보는 고정 목록과 같아야 한다(없음을 추론하는 근거라서).
func TestResponseHeaderListMatchesPrompt(t *testing.T) {
	if e2HTTPSecurityHeaderList != strings.Join(responseevidence.SecurityHeaderNames(), ", ") {
		t.Fatalf("프롬프트 헤더 목록이 E² 목록과 다름:\n%s\n%s", e2HTTPSecurityHeaderList, strings.Join(responseevidence.SecurityHeaderNames(), ", "))
	}
	if !strings.Contains(e2HTTPSystemPrompt, "- response_headers (when present)") || !strings.Contains(e2HTTPSystemPrompt, e2HTTPSecurityHeaderList) {
		t.Fatal("시스템 프롬프트에 response_headers 설명이 없음")
	}
	if !strings.Contains(e2HTTPSystemPrompt, "- not_run (when present)") {
		t.Fatal("시스템 프롬프트에 not_run 설명이 없음")
	}
	if !strings.Contains(e2HTTPSystemPrompt, "If response_headers_limited\n  is true, facts for some attempts were omitted") {
		t.Fatal("시스템 프롬프트에 상한 때문에 빠진 시도 설명이 없음")
	}
}

// WebFetch 변환은 tool_output만 바꾸고 response_headers는 바이트 그대로 둔다.
func TestResponseHeaderFactsSurviveWebFetch(t *testing.T) {
	h := http.Header{}
	h.Set("X-Frame-Options", "DENY")
	encoded := encodeE2HTTPResult(headerFactResult(headerFactEvidence("w1", h)), false)
	var before map[string]json.RawMessage
	if err := json.Unmarshal([]byte(encoded.Flatten()), &before); err != nil || before["response_headers"] == nil {
		t.Fatalf("변환 전 칸 없음: %v", err)
	}
	rendered := e2HTTPWebFetchRender(encoded, false, func(b []byte) []byte { return b })
	var after map[string]json.RawMessage
	if err := json.Unmarshal([]byte(rendered.Flatten()), &after); err != nil || string(after["response_headers"]) != string(before["response_headers"]) {
		t.Fatalf("WebFetch 변환이 response_headers를 바꿈: %v %s", err, after["response_headers"])
	}
}
