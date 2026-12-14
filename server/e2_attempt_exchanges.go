package server

import (
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sort"
	"unicode/utf8"

	"github.com/Autumn-27/artex/e2proxy"
)

// E2AttemptExchangesDir는 제품 실행의 시도별 화면용 요청/응답 원문 기록 디렉터리다(실행 상태 디렉터리 아래, 계약
// docs/contracts/workbench-live-data.md §4.1). 모델 진단 요청이 대상에 실제로 쓰였을 때 시도마다 파일 하나
// (<attempt_id>.json)를 남긴다. 서명 감사 저널과 따로 쓰는 표시용 기록이며, 허용 판단, 송신, 감사, 계수에 영향이 없다.
// 대상 응답과 시험 계정 자격, 세션 값은 가리지 않는다(절대규칙 2, 2026-11-26 DLP 폐기). 우리 보호 값(제어 비밀,
// E③ 표식)은 남기지 않는다. 평가 회차에는 만들지 않는다(합성 확인 기준선을 바꾸지 않음).
const E2AttemptExchangesDir = "attempt-exchanges"

// E2AttemptExchangeVersion은 E2AttemptExchangeRow 형식이다.
const E2AttemptExchangeVersion = 1

// 화면용 기록 하나의 상한이다. 본문은 앞부분만, 헤더는 이름과 값 길이 합으로 자른다. 진단 회차의 시도 상한만큼 쌓여도
// 상태 디렉터리가 크게 늘지 않을 크기로 잡았다.
const (
	E2ExchangeBodyMaxBytes    = 32 << 10
	E2ExchangeHeadersMaxBytes = 16 << 10
	// E2ExchangeFileMaxBytes는 읽는 쪽 상한이다. JSON 이스케이프로 늘어난 크기까지 담는다.
	E2ExchangeFileMaxBytes = 1 << 20
)

// 본문을 싣지 않은 사유다(withheld).
const (
	// E2ExchangeWithheldProtected는 그 칸에 우리 보호 값(제어 비밀, E③ 표식)이 있었다는 뜻이다.
	E2ExchangeWithheldProtected = "protected"
	// E2ExchangeWithheldBinary는 본문이 UTF-8 글이 아니라는 뜻이다(이진 본문은 화면에 싣지 않는다).
	E2ExchangeWithheldBinary = "binary"
)

// E2ExchangeHeader는 헤더 한 줄이다. 값에 보호 값이 있으면 값만 "[REDACTED]"로 둔다.
type E2ExchangeHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// E2ExchangeHeaders는 헤더 목록이다(이름순, 같은 이름은 보낸 순서). 상한을 넘은 뒤 줄은 빼고 Truncated를 세운다.
type E2ExchangeHeaders struct {
	Lines     []E2ExchangeHeader `json:"lines"`
	Truncated bool               `json:"truncated,omitempty"`
}

// E2ExchangeBody는 본문이다. Text 또는 Withheld 중 하나다(빈 본문은 둘 다 없고 Size 0). Size는 자르기 전 바이트 수다.
type E2ExchangeBody struct {
	Text      string `json:"text,omitempty"`
	Size      int    `json:"size"`
	Truncated bool   `json:"truncated,omitempty"`
	Withheld  string `json:"withheld,omitempty"`
}

// E2AttemptExchangeRow는 E2AttemptExchangesDir 파일 하나다. 응답은 도구에 돌려준 표현만 싣고, 돌려주지 않은 시도는
// ResponseShown이 거짓이고 응답 칸이 없다.
type E2AttemptExchangeRow struct {
	Version        int               `json:"version"`
	AttemptID      string            `json:"attempt_id"`
	Method         string            `json:"method"`
	Host           string            `json:"host,omitempty"`
	Target         string            `json:"target,omitempty"`
	TargetWithheld string            `json:"target_withheld,omitempty"`
	RequestHeaders E2ExchangeHeaders `json:"request_headers"`
	RequestBody    E2ExchangeBody    `json:"request_body"`
	ResponseShown  bool              `json:"response_shown"`
	// ResponseHeaders, ResponseBody는 ResponseShown일 때만 있다.
	ResponseHeaders *E2ExchangeHeaders `json:"response_headers,omitempty"`
	ResponseBody    *E2ExchangeBody    `json:"response_body,omitempty"`
}

// E2AttemptExchangeIDValid는 기록 파일 이름으로 쓰는 시도 ID 모양이다(16바이트 소문자 hex).
func E2AttemptExchangeIDValid(v string) bool {
	b, err := hex.DecodeString(v)
	return err == nil && len(b) == 16 && hex.EncodeToString(b) == v
}

// e2AttemptExchangeRow는 훅이 넘긴 값으로 기록 한 건을 만든다. protected는 우리 보호 값이 있는지 본다(있으면 그 칸을
// 싣지 않는다). 시도 ID가 맞지 않으면 남기지 않는다.
func e2AttemptExchangeRow(r e2proxy.Receipt, x e2proxy.AttemptExchange, protected func(string) bool) (E2AttemptExchangeRow, bool) {
	// 보호 값 판단이 없으면 아무 칸도 싣지 않는다(원문을 증명 없이 남기지 않음).
	if protected == nil || !E2AttemptExchangeIDValid(r.AttemptID) || !r.RequestWritten {
		return E2AttemptExchangeRow{}, false
	}
	row := E2AttemptExchangeRow{Version: E2AttemptExchangeVersion, AttemptID: r.AttemptID, Method: r.Method,
		RequestHeaders: exchangeHeaders(x.RequestHeaders, protected), RequestBody: exchangeBody(x.RequestBody, false, protected)}
	if x.Host != "" && !protected(x.Host) && utf8.ValidString(x.Host) {
		row.Host = x.Host
	}
	switch {
	case x.Target == "":
	case protected(x.Target) || !utf8.ValidString(x.Target):
		row.TargetWithheld = E2ExchangeWithheldProtected
	case len(x.Target) > ObservedPathMaxBytes:
		row.TargetWithheld = E2PathWithheldTooLong
	default:
		row.Target = x.Target
	}
	if x.ResponseShown {
		h := exchangeHeaders(x.ResponseHeaders, protected)
		b := exchangeBody(x.ResponseBody, r.ResponseTruncated, protected)
		row.ResponseShown, row.ResponseHeaders, row.ResponseBody = true, &h, &b
	}
	return row, true
}

// e2AttemptExchangeJSON은 기록 한 건의 파일 내용이다.
func e2AttemptExchangeJSON(row E2AttemptExchangeRow) ([]byte, bool) {
	raw, err := json.Marshal(row)
	if err != nil || len(raw) > E2ExchangeFileMaxBytes {
		return nil, false
	}
	return append(raw, '\n'), true
}

func exchangeHeaders(h http.Header, protected func(string) bool) E2ExchangeHeaders {
	names := make([]string, 0, len(h))
	for name := range h {
		names = append(names, name)
	}
	sort.Strings(names)
	out := E2ExchangeHeaders{Lines: []E2ExchangeHeader{}}
	used := 0
	for _, name := range names {
		if !utf8.ValidString(name) || protected(name) {
			continue
		}
		for _, v := range h[name] {
			if !utf8.ValidString(v) || protected(v) {
				v = "[REDACTED]"
			}
			used += len(name) + len(v)
			if used > E2ExchangeHeadersMaxBytes {
				out.Truncated = true
				return out
			}
			out.Lines = append(out.Lines, E2ExchangeHeader{Name: name, Value: v})
		}
	}
	return out
}

// exchangeBody는 본문 칸이다. 보호 값 검사는 자르기 전 전체에 한다. alreadyTruncated는 E②가 도구에 줄 때 이미 잘랐는지다.
func exchangeBody(b []byte, alreadyTruncated bool, protected func(string) bool) E2ExchangeBody {
	out := E2ExchangeBody{Size: len(b), Truncated: alreadyTruncated}
	if len(b) == 0 {
		return out
	}
	if !utf8.Valid(b) {
		out.Withheld = E2ExchangeWithheldBinary
		return out
	}
	text := string(b)
	if protected(text) {
		out.Withheld = E2ExchangeWithheldProtected
		return out
	}
	if len(text) > E2ExchangeBodyMaxBytes {
		cut := E2ExchangeBodyMaxBytes
		for cut > 0 && !utf8.RuneStart(text[cut]) {
			cut--
		}
		text, out.Truncated = text[:cut], true
	}
	out.Text = text
	return out
}
