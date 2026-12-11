package e2proxy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"mime"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// 계정별 값 기억(IDOR 근거, 사용자 결정 2026-12-03). 진단 Planner의 IDOR 목표 증명은 "같은 메서드·같은 경로를 두 계정이
// 요청"만으로는 받지 않는다 — 객체 ID 없는 경로(/dashboard·/me·목록)도 짝이 되기 때문이다(12/3 최종 체인 crAPI). 그래서 E②가
// 이 회차에 모델 요청이 주고받은 값마다 처음 나온 출처를 기억하고, B 계정 요청의 URL 경로 조각·질의 값에 A 계정 트래픽(A의
// 요청 본문, A가 받은 응답 본문)에서 처음 나온 값이 들어 있으면 그 관찰에 A의 계정 판을 싣는다(URLValueAccountRefs). 처음
// 출처만 보므로 A가 만든 객체가 나중에 B의 목록이나 세션 없는 목록에 나와도 A의 값이다(HTML 링크의 숫자 범위 값만 예외, 아래).
// 세션 없는 트래픽·요청 URL에 처음 나온 값, B가 앞서 보낸 URL의 값, B가 A와 같은 요청에서 본 값(페이지 장식)은 세지 않는다.
//
// 값 원문은 어디에도 남기지 않는다: 회차 메모리에는 값의 SHA-256만 두고, 관찰에는 계정 판만 싣는다.
//
// 숫자 값의 컬렉션 범위(2026-12-09 흐름 확인 체인): 값은 origin과 글자로만 묶여서, 짧은 숫자 객체 ID(주문 8·12)가 그 전에 다른
// 자리(사용자 번호·수량·가격·타임스탬프의 분)에서 먼저 나오면 엉뚱한 계정이 처음 출처가 되거나 근거 아님으로 굳었다(crAPI 숫자 ID
// 교차 조회 4건 모두 값 주인 없음, 긴 문자열 ID는 2건 모두 있음). 그래서 숫자로만 된 값은 전역 키에 더해 '범위 키'로도 기억한다:
// 요청 본문·응답의 항목 자신의 id 칸(jsonIDPosition, 폼은 id 칸)에 통째로 나온 숫자를 그 요청 경로와 한 단계 위 경로 범위에 묶는다.
// product_id·userId 같은 외래 키 칸과 항목이 품은 다른 객체의 id는 범위 출처가 아니다(민준 2026-12-10: A 주문 목록의 product_id 2가
// 범위 출처가 되면 B가 만든 주문 2를 B가 읽어도 A 값이 된다). URL의
// 숫자 조각은 그 조각 앞 경로(컬렉션, 질의 값은 경로 전체) 범위 키로 찾고, 그 범위에서 처음 출처를 정했으면 그것을, 아니면 지금처럼
// 전역 키를 쓴다. 거르기 규칙(처음 출처·세션 없음·요청 URL·같은 페이지)은 범위 키에도 그대로 건다. 글 안 낱말(날짜의 숫자 등)은
// 범위 키를 만들지 않는다. 받은 HTML의 같은 origin 링크는 요청 URL과 같은 규칙으로 링크 경로 범위 키를 만든다(NodeGoat
// /allocations/2). 이 링크 범위 키만은 B가 교차 요청 전에 자기 화면에서 같은 값을 봤으면 세지 않는다(fromHTML): 두 계정의 다른
// 페이지에 붙은 공통 숫자 메뉴 링크 때문이다. 전역 키·JSON 항목 id 범위 키는 HTML에서 처음 나와도 이 거르기를 받지 않는다(민준
// 2026-12-10).
//
// 값과 URL digest는 요청 origin(scheme·host·port)에 묶는다(#1111 이동찬 P2). 승인 origin이 여럿이면 origin A의 /books/1과
// origin B의 /books/1은 다른 객체라 짝이 되지 않고, 한 origin 트래픽에 나온 값이 다른 origin 요청의 근거가 되지도 않는다.
//
// 응답 속 다른 계정 값 신호(d-confirm-boost D1, 2026-12-11): 위 판정은 요청 URL 쪽만 본다. 그래서 B가 URL에 A 값 없이 목록·검색·
// 디버그 응답으로 A의 자료를 받는 모양은 E② 기록이 없었다(12/11 gemma4 VAmPI 회차 등). 받은 응답 본문에 다른 계정의 값이 통째로
// 나오면 그 관찰에 그 계정 판을 싣는다(ResponseValueAccountRefs). 그 계정의 값은 둘이다: 등록 계정 로그인 아이디(attachIdentities),
// 그 계정이 자기 요청 본문(로그인 아님)에 처음 통째로 쓴 MinAuthoredValueBytes 이상 값(authoredBy). 같은 요청 URL·본문에 실은
// 값(되울림), 자격 헤더 없이 받은 값(public), 요청한 계정 자신의 값은 세지 않는다. 목표 증명·E③ 판정·URL 판정은 이 칸을 쓰지 않는다
// (신호이지 증명이 아니다). 세션을 실었지만 등록 계정으로 풀리지 않은 요청도 요청한 쪽(계정 판 없음)으로 판정한다.
const (
	// MaxObjectValueBytes는 기억하는 값 하나의 길이 상한(바이트)이다. 넘는 값은 객체 ID로 보지 않는다.
	MaxObjectValueBytes = 128
	// MaxObjectValues는 실행 하나가 기억하는 값 개수 상한이다. 다 차면 새 값은 기억하지 않는다(이미 기억한 값의 출처는 계속 더한다).
	MaxObjectValues = 65536
	// MaxObjectValuesPerMessage는 본문 하나에서 뽑는 값 개수 상한이다.
	MaxObjectValuesPerMessage = 4096
	// MaxObjectValueAccounts는 값 하나에 계정 목록(seenBy·requestedBy·samePage)마다 기억하는 계정 수 상한이다. 넘치면 그 값은
	// 근거에서 뺀다(saturated): 목록에 못 넣은 계정이 자기 화면에서 본 값을 다른 계정 근거로 싣지 않게(제품은 시험 계정을
	// diagnosisprep.MaxTargetAccounts까지 허용한다).
	MaxObjectValueAccounts = 8
	// MaxObjectValueScanBytes는 본문 하나에서 값을 찾는 앞부분 길이 상한(바이트)이다. 뒷부분 값은 기억하지 않는다(근거를 놓치는
	// 쪽은 목표가 안 닫히는 쪽이다).
	MaxObjectValueScanBytes = 1 << 20
	// MaxURLValueAccountRefs는 URL 관찰 하나에 싣는 다른 계정 판 수 상한이다.
	MaxURLValueAccountRefs = 4
	// MaxResponseValueAccountRefs는 응답 관찰 하나에 싣는 다른 계정 판 수 상한이다.
	MaxResponseValueAccountRefs = MaxURLValueAccountRefs
	// MinAuthoredValueBytes는 계정이 자기 요청 본문에 쓴 값을 그 계정의 값(응답 속 다른 계정 값 신호)으로 칠 최소 길이(바이트)다.
	// 짧은 값(수량·상태·참거짓 같은 칸 값)은 계정과 상관없이 여러 응답에 겹쳐 나와 신호가 되지 못한다. 계정이 쓰는 식별 값(전자우편·
	// 사용자 이름·제목·전화번호)은 보통 이보다 길다.
	MinAuthoredValueBytes = 6
	// MaxDeferredAttributions는 로그인 확인을 기다리는 미확인 세션 요청(늦은 귀속) 수 상한이고, MaxDeferredKeys는 그 요청들이 든
	// 값 키 수 합의 상한이다(키 하나 32바이트라 2 MiB). 기다리는 요청 하나는 본문·자격 값 원문을 들지 않고 뽑은 값 키와 보낸 헤더
	// 값의 digest만 든다. 새 요청이 들어와 어느 상한이든 넘거나, 기다림이 쥔 순번 때문에 굳지 못한 기록의 본문 값 칸
	// (MaxObjectValues)이 차면 가장 오래 기다린 것부터 밀어내 지금 귀속 없이 기억한다(늦은 귀속 전과 같은 동작, #1230 이동찬 P1·
	// 민준 2026-12-09·윤재상 P2).
	MaxDeferredAttributions = 64
	MaxDeferredKeys         = 1 << 16
)

type objectValueSources struct {
	// first는 값이 처음 나온 출처 계정 판이다. 비어 있으면 근거가 되지 않는다(아직 안 정했거나 근거 아님으로 정함).
	// 출처는 요청 본문·받은 응답(본문·링크·폼)에 처음 나온 곳으로 정하고, 정한 뒤에는 바꾸지 않는다(사용자 2026-12-03: A가 만든
	// 객체가 나중에 B의 목록·세션 없는 목록에 나와도 A의 값이다). 요청 URL에서만 본 값은 출처를 정하지 않는다(사용자 2026-12-04:
	// NodeGoat에서 모델이 로그인 전 세션 없이 /allocations/2를 넣어 본 뒤 A 메뉴 링크에 2가 나와도 A 값이 못 됐다). 세션 없는
	// 요청의 본문 값도 요청 URL 값과 같이 정하지 않는다(사용자 2026-12-08: VAmPI에서 Worker가 빈 자격으로 보낸 책 만들기 401의
	// 본문이 책 이름을 근거 아님으로 굳혀, 뒤에 A가 같은 이름으로 만든 책을 B가 읽어도 A 값이 못 됐다. 세션 없는 요청 본문은
	// Worker가 보낸 값일 뿐이고 대상이 받아들이지 않은 요청은 객체를 만들지 않았다). 근거 아님으로 정하는 경우: 세션 없는 요청이
	// 받은 응답, 2xx를 받은 세션 없는 요청의 URL·본문(공개 자원), 그 계정이 앞서 요청 URL에 실은 값이 그 계정 응답에 처음
	// 나옴(자기 링크·정적 경로 낱말 — 이걸 A 값으로 치면 두 계정이 같이 여는 /dashboard 같은 메뉴가 짝이 된다).
	first string
	// decided는 출처를 정했는지다(first가 비어도 '근거 아님'으로 정했을 수 있다).
	decided bool
	// deferred는 요청 URL(또는 2xx가 아닌 세션 없는 요청 본문)에 먼저 나와 출처를 미뤘다가 뒤에 정한 값이다. 이런 값은 그 계정이 자기 응답·요청 본문에서 이미
	// 본 값이면 그 계정 요청의 근거에서 뺀다(seenBy). 세션 없이 넣어 본 메뉴 경로 낱말(/memos)이 A 메뉴에서 A 값이 된 뒤, B가
	// 자기 메뉴에서 같은 낱말을 보고 요청하면 짝이 되는 것을 막는다(A의 객체 id는 B 화면에 나오지 않아 남는다).
	deferred bool
	// fromHTML은 처음 출처가 HTML 링크의 숫자 범위 값(htmlLinkScopedValues)인 범위 키다. 두 계정의 다른 페이지에 붙은 공통
	// 숫자 메뉴 링크(/pages/1)가 객체처럼 잡히지 않게, 자기 화면에서 그 값을 본 계정의 근거로 세지 않는다. 전역 키(문자열 ID·
	// 링크·폼 값)와 JSON 항목 id의 범위 키는 HTML에서 처음 나와도 12/3 규칙대로 B 목록에 뒤늦게 나와도 A 값이다(민준 2026-12-10).
	fromHTML bool
	// seenBy는 출처를 정한 뒤 자기 요청 본문·받은 응답에서 그 값을 본 계정이다(처음 출처 계정 빼고).
	seenBy []string
	// firstPage는 first 계정이 값을 처음 본 요청(메서드·origin·경로·질의)의 키다.
	firstPage [sha256.Size]byte
	// firstShape는 숫자 ID가 다른 같은 경로 틀에서 반복되는 메뉴 값을 거르는 키다.
	firstShape [sha256.Size]byte
	// samePage는 first가 아닌 계정 가운데 그 값을 firstPage와 같은 요청이나 숫자 ID만 다른 같은 경로 틀에서 본 계정이다.
	// 모든 페이지에 붙는 메뉴 링크처럼 계정마다 같은 모양의 페이지에 나오는 장식 낱말을 거른다.
	samePage []string
	// requestedBy는 그 값을 요청 URL에 실은 계정이다. 그 계정이 앞서 보낸 URL의 값은 그 계정 요청의 근거에서 뺀다(정적 경로 단어 거르기).
	requestedBy []string
	// requestedPage는 requestedBy와 같은 자리 계정이 그 값을 처음 URL에 실은 요청(메서드·origin·경로·질의)의 키다. 그 요청을
	// 이미 다른 계정 값으로 셌을 때만 남기고, 아니면 0이다. 같은 계정이 그 요청을 다시 보내면 처음 판정을 그대로 둔다: B가 A 객체
	// URL을 같은 요청으로 다시 보낼 때 근거가 사라지면, A가 그 URL을 B보다 늦게 같은 세션으로 보낸 호출에서 짝이 서지 않는다(12/9
	// crAPI 차량 위치: 첫 호출 B 요청은 A 값으로 셌는데 A 요청이 귀속되지 않았고, 다음 호출에서 둘 다 귀속됐을 때 B 요청은
	// 근거가 비었다). 다른 요청(정적 낱말 /catalog → /catalog/77)과 출처를 정하기 전에 실은 값은 지금처럼 뺀다.
	requestedPage [][sha256.Size]byte
	// saturated는 위 계정 목록 하나라도 상한에 닿아 계정을 더 못 넣은 값이다. 어느 계정이 걸러졌어야 하는지 모르므로 이 값은
	// 누구의 근거도 되지 않는다(놓치는 쪽).
	saturated bool
	// authoredBy는 이 값을 처음 자기 요청 본문(로그인 아님)에 통째로 실은 계정 판이다(응답 속 다른 계정 값 신호). 처음 출처를 그
	// 요청 본문에서 정했고 MinAuthoredValueBytes 이상인 통째 값일 때만 둔다. 그 계정이 쓴(만든·고친) 자료라는 표시다.
	authoredBy string
	// public은 자격 헤더 없이 보낸 요청이 받은 응답, 또는 그런 요청이 2xx를 받은 URL·본문에 이 값이 나왔는지다. 누구나 받는 값이라
	// 응답 속 다른 계정 값으로 세지 않는다. 처음 출처와 상관없이 나올 때마다 표시한다.
	public bool
}

type objectValues struct {
	mu   sync.Mutex
	seen map[[sha256.Size]byte]*objectValueSources
	// events는 아직 순서가 굳지 않은 기록이다(order 순). 앞선 순번이 아직 진행 중(inflight)이면 그보다 뒤 기록은 나중에 앞
	// 기록이 끼어들 수 있어 되돌리기 기록(undo)과 같이 둔다. 앞선 순번이 다 끝나면 굳은 기록은 seen에만 남기고 뺀다(compact).
	// 그래서 다시 계산은 끼어든 자리 뒤 꼬리만 하고, 기록은 동시에 진행 중인 요청 수만큼만 남는다(#1111 사용자 결정 2026-12-03:
	// 800요청 동시 모양에서 기록 전체 다시 계산이 누적 42초·140MiB·락 174ms).
	events []objectValueEvent
	// pendingKeys는 events가 든 본문 값 수다. MaxObjectValues를 넘기면 새 기록의 본문 값은 기억하지 않는다(계약 §2 실행당 상한).
	pendingKeys int
	refs        map[uint64][]string
	attempts    map[string]uint64
	nextID      uint64
	nextOrder   uint64
	lastOrder   uint64
	// inflight는 받아 두었지만 아직 기록이 안 들어온 순번과 그 순번을 쥔 수다(reserveOrder·deferOrder·releaseOrder).
	inflight map[uint64]int
	// deferred는 로그인 확인을 기다리는 늦은 귀속이다(오래된 순, deferOrder·endDefer). deferredKeys는 그들이 든 값 키 수 합이다.
	deferred     []*deferredAttribution
	deferredKeys int
	// responseRefs는 응답 기록 id마다 그 응답에 나온 다른 계정 값의 계정 판이다(응답 속 다른 계정 값 신호). responseAttempts는
	// 시도 참조에서 그 응답 기록 id로 간다(늦은 귀속·호출 마감 때 관찰을 다시 채운다).
	responseRefs     map[uint64][]string
	responseAttempts map[string]uint64
	// identities는 등록 시험 계정 로그인 아이디의 키(승인 origin마다 objectValueKey)와 그 계정 판이다(attachIdentities). 두 계정의
	// 키가 겹치면 빈 값(누구 것인지 모름)이다. 아이디 원문은 두지 않는다.
	identities map[[sha256.Size]byte]string
}

// deferredAttribution은 기다리는 늦은 귀속 하나다. 밀려나면 그 자리에서 귀속 없이 기억되고 evicted가 닫힌다.
type deferredAttribution struct {
	order    uint64
	keys     int
	prepared preparedObjectValues
	evicted  chan struct{}
}

// 완료된 요청의 값은 해시만 보존한다. 늦게 끝난 앞선 요청이 있으면 전송 순서로 재판정한다.
type objectValueEvent struct {
	id, order                          uint64
	attempt                            string
	page, shape                        [sha256.Size]byte
	urlKeys, requestKeys, responseKeys [][sha256.Size]byte
	// urlScopedKeys는 urlKeys와 같은 자리의 범위 키다(숫자 조각이 아니면 0). 판정은 범위 키를 먼저 본다(crossAccountRefsLocked).
	urlScopedKeys          [][sha256.Size]byte
	account                string
	anonymous, includeRefs bool
	// publicURL은 2xx를 받은 세션 없는 요청이다. 그 URL·요청 본문 값은 공개 자원이라 처음 출처를 근거 아님으로 정한다.
	publicURL bool
	// htmlLinks는 responseKeys[htmlLinkStart:]가 HTML 링크의 숫자 범위 키인지다(처음 출처의 공통 숫자 메뉴 거르기에 쓴다). 기록
	// 상한은 뒤에서 자르므로 잘린 뒤에도 시작 자리는 그대로 맞다.
	htmlLinks     bool
	htmlLinkStart int
	// authoredKeys는 요청 본문에서 통째로 나온 MinAuthoredValueBytes 이상 값의 키다(응답 속 다른 계정 값 신호). 기록 상한으로 잘린
	// requestKeys 밖의 키는 쓰지 않는다.
	authoredKeys [][sha256.Size]byte
	// 응답 기록 전용(응답 속 다른 계정 값 신호): wholeKeys는 응답 본문에서 통째로 나온 값의 키, echoKeys는 같은 요청의 URL·본문
	// 값 키(되울림 거르기)다. responseAttempt는 응답 기록의 시도 참조, includeResponseRefs는 판정할지다.
	wholeKeys, echoKeys [][sha256.Size]byte
	responseAttempt     string
	includeResponseRefs bool
	// sessionless는 자격 헤더 없이 보낸 요청의 기록이다. 그 응답 값과 2xx를 받은 URL·본문 값을 공개(public)로 표시한다.
	sessionless bool
	// undo는 이 기록이 seen에 한 변경이다. 꼬리를 다시 계산할 때 거꾸로 되돌린다.
	undo []objectValueUndo
}

type objectValueUndo struct {
	key  [sha256.Size]byte
	kind uint8
}

// objectValueSite는 값이 나온 자리다. 처음 출처를 정하는 규칙이 자리마다 다르다.
type objectValueSite uint8

const (
	valueInURL objectValueSite = iota
	valueInRequestBody
	valueInResponse
)

const (
	undoCreated uint8 = iota
	undoRequestedBy
	undoSamePage
	// undoDecided는 이미 있던 값의 출처를 이 기록이 정한 것이다(되돌리면 안 정한 상태로).
	undoDecided
	undoSeenBy
	// undoSaturated는 이 기록이 값을 saturated로 바꾼 것이다(되돌리면 false).
	undoSaturated
	// undoPublic은 이 기록이 값을 public으로 바꾼 것이다(되돌리면 false).
	undoPublic
)

// objectTraffic은 요청 하나가 주고받은 본문이다. 관찰 기록 뒤 바로 버린다.
type objectTraffic struct {
	request        []byte
	requestType    string
	response       []byte
	responseType   string
	responseUsable bool
	requestUsable  bool
	modelRequest   bool
	anonymous      bool
	accountRef     string
	// sessionless는 자격 헤더(인증 헤더·쿠키·대상 자격 헤더) 없이 보낸 요청이다(관찰의 request_auth_context none). 세션을 실었지만
	// 등록 계정으로 풀리지 않은 요청(anonymous)과 달리 누구나 보낼 수 있는 요청이라, 받은 값을 공개로 본다.
	sessionless bool
	// origin은 요청 URL의 정규화한 origin이다(requestOrigin). 값 기억과 판정을 이 origin 안으로 묶는다.
	origin string
	// page는 이 요청의 메서드·origin·경로·질의 키다(requestPageKey). 같은 페이지 장식을 거르는 데 쓴다.
	page          [sha256.Size]byte
	shape         [sha256.Size]byte
	order         uint64
	responseOrder uint64
	urlComponents []string
	// urlScoped는 urlComponents와 같은 자리의 범위 값이다(숫자 조각만, 아니면 ""). scopes는 이 요청 본문·응답의 숫자 값을 묶는
	// 범위(요청 경로와 한 단계 위)다. 둘 다 비면 범위 키를 만들지 않는다(지금 동작).
	urlScoped []string
	scopes    []string
	// base는 요청 URL이다. HTML 응답 링크를 이 페이지 기준으로 풀어 범위 값을 만든다(htmlLinkScopedValues). nil이면 안 만든다.
	base *url.URL
}

// crossAccountRefs는 URL 조각 가운데 다른 계정 트래픽(요청 본문·받은 응답)에서 처음 나온 값의 계정 판을 고른다. 아래는 뺀다.
//   - 처음 출처를 아직 안 정했거나(요청 URL에서만 봄) 근거 아님으로 정한 값(세션 없는 트래픽, 2xx 세션 없는 요청 URL, 자기 링크).
//   - 이 요청을 보낸 계정 자신이 처음 출처인 값.
//   - 이 계정이 앞서 보낸 요청 URL에 실린 값. 단 이미 다른 계정 값으로 센 요청을 그대로 다시 보낸 것은 센다(requestedPage).
//   - 이 계정이 처음 출처 계정과 같은 요청(firstPage)에서 이미 본 값(페이지 장식).
//   - 출처를 미뤘던 값(요청 URL에 먼저 나옴)인데 이 계정이 자기 요청 본문·받은 응답에서 이미 본 값(메뉴 경로 낱말).
func (m *objectValues) crossAccountRefs(origin string, components []string, account string) []string {
	if account == "" || len(components) == 0 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.crossAccountRefsLocked(objectValueKeys(origin, components), nil, account, [sha256.Size]byte{})
}

// crossAccountRefsLocked의 page는 이 요청의 키다(requestPageKey). 0이면 앞서 URL에 실은 값을 늘 뺀다. scoped는 keys와 같은
// 자리의 범위 키다(없으면 nil·0). 범위 키의 처음 출처를 정했으면 그 값으로, 아니면 전역 키로 판정한다.
func (m *objectValues) crossAccountRefsLocked(keys, scoped [][sha256.Size]byte, account string, page [sha256.Size]byte) []string {
	if account == "" {
		return nil
	}
	refs := map[string]bool{}
	for i := range keys {
		src := m.judgedSourceLocked(keys, scoped, i)
		if !src.countsAt(account, page) {
			continue
		}
		refs[src.first] = true
	}
	out := make([]string, 0, len(refs))
	for a := range refs {
		out = append(out, a)
	}
	sort.Strings(out)
	if len(out) > MaxURLValueAccountRefs {
		out = out[:MaxURLValueAccountRefs]
	}
	return out
}

// judgedSourceLocked는 URL 자리 i의 판정에 쓰는 출처다: 범위 키의 처음 출처를 정했으면 그것, 아니면 전역 키(없으면 nil).
func (m *objectValues) judgedSourceLocked(keys, scoped [][sha256.Size]byte, i int) *objectValueSources {
	if i < len(scoped) && scoped[i] != ([sha256.Size]byte{}) {
		if s := m.seen[scoped[i]]; s != nil && s.decided {
			return s
		}
	}
	return m.seen[keys[i]]
}

// countsAt은 이 값이 page 요청을 보낸 account에게 다른 계정 값으로 세는지다(nil이면 아님).
func (src *objectValueSources) countsAt(account string, page [sha256.Size]byte) bool {
	return src != nil && src.countsFor(account) && !src.requestedElsewhere(account, page)
}

// countsFor는 요청 URL의 앞선 사용을 빼고 이 값이 account 요청에서 다른 계정 값인지다. HTML 링크의 숫자 범위 값에서 처음
// 나온 범위 키는 자기 응답에서 같은 값을 본 계정을 뺀다(두 계정의 공통 숫자 메뉴 링크가 객체처럼 잡히지 않게).
func (src *objectValueSources) countsFor(account string) bool {
	return src.first != "" && src.first != account && !src.saturated && !containsString(src.samePage, account) &&
		!((src.deferred || src.fromHTML) && containsString(src.seenBy, account))
}

// requestedElsewhere는 account가 앞서 그 값을 요청 URL에 실었는데, 그게 page와 같은 요청을 다른 계정 값으로 센 것이 아닌지다.
func (src *objectValueSources) requestedElsewhere(account string, page [sha256.Size]byte) bool {
	for i, a := range src.requestedBy {
		if a == account {
			return src.requestedPage[i] == [sha256.Size]byte{} || src.requestedPage[i] != page
		}
	}
	return false
}

// remember는 값이 나온 출처를 더한다(url이 아니면 요청 본문 자리로 넣는다). 출처를 아직 안 정한 값이면 정한다: 계정 요청의
// 본문·받은 응답이면 그 계정(그 계정이 앞서 URL에 실은 값이면 근거 아님), 세션 없는 요청이 받은 응답이면 근거 아님, 요청 URL과
// 세션 없는 요청의 본문이면 정하지 않음(2xx 세션 없는 요청만 근거 아님). URL은 requestedBy에, 다른 계정이 처음 출처와 같은
// 요청에서 본 것은 samePage에 더한다.
func (m *objectValues) remember(origin string, page [sha256.Size]byte, values []string, account string, anonymous, url bool) {
	if len(values) == 0 || account == "" && !anonymous {
		return
	}
	event := objectValueEvent{page: page, shape: page, account: account, anonymous: anonymous}
	if url {
		event.urlKeys = objectValueKeys(origin, values)
	} else {
		event.requestKeys = objectValueKeys(origin, values)
	}
	m.appendEvent(event)
}

// counted는 URL 자리에서 keys와 같은 자리의 이 요청 판정이다(processEventLocked가 기억 전에 구함). 다시 보낸 같은 요청이 처음
// 판정을 따르도록 requestedPage에 적는다. 0 키는 건너뛴다(범위 키가 없는 자리).
func (m *objectValues) rememberKeysLocked(keys [][sha256.Size]byte, event *objectValueEvent, site objectValueSite, counted []bool) {
	// event.undo가 nil이 아니어도 늘 적는다. 굳으면 compact가 버린다.
	if event.account == "" && !event.anonymous {
		return
	}
	if m.seen == nil {
		m.seen = map[[sha256.Size]byte]*objectValueSources{}
	}
	url := site == valueInURL
	// 요청 URL 값과 세션 없는 요청의 본문 값은 Worker가 보낸 것일 뿐이라 처음 출처를 정하지 않는다. 그 요청이 세션 없이 2xx를
	// 받았을 때만(공개 자원) 근거 아님으로 정한다.
	sentOnly := url || event.anonymous && site == valueInRequestBody
	// 공개 표시(응답 속 다른 계정 값 신호): 자격 없이 보낸 요청이 받은 응답 값, 그런 요청이 2xx를 받은 URL·본문 값.
	public := event.sessionless && (site == valueInResponse || event.publicURL)
	var authored map[[sha256.Size]byte]bool
	if site == valueInRequestBody && !event.anonymous && len(event.authoredKeys) > 0 {
		authored = make(map[[sha256.Size]byte]bool, len(event.authoredKeys))
		for _, k := range event.authoredKeys {
			authored[k] = true
		}
	}
	for i, key := range keys {
		if key == ([sha256.Size]byte{}) {
			continue
		}
		src := m.seen[key]
		created := false
		if src == nil {
			if len(m.seen) >= MaxObjectValues {
				continue
			}
			src = &objectValueSources{}
			m.seen[key] = src
			created = true
			event.undo = append(event.undo, objectValueUndo{key, undoCreated})
		}
		if !src.decided && (!sentOnly || event.publicURL) {
			// 처음 출처 정하기. 계정 요청 본문·받은 응답이고, 그 계정이 앞서 요청 URL에 실은 값이 아닐 때만 그 계정 값이다.
			src.decided = true
			if !event.anonymous && !url && !containsString(src.requestedBy, event.account) {
				src.first, src.firstPage, src.firstShape, src.deferred = event.account, event.page, event.shape, !created
				src.fromHTML = site == valueInResponse && event.htmlLinks && i >= event.htmlLinkStart
				if authored[key] {
					src.authoredBy = event.account
				}
			}
			event.undo = append(event.undo, objectValueUndo{key, undoDecided})
		} else if !url && !event.anonymous && src.decided && src.first != "" && event.account != src.first &&
			!containsString(src.seenBy, event.account) {
			m.addAccountLocked(src, key, &src.seenBy, event, undoSeenBy)
		}
		if public && !src.public {
			src.public = true
			event.undo = append(event.undo, objectValueUndo{key, undoPublic})
		}
		switch {
		case event.anonymous:
		case url:
			if !containsString(src.requestedBy, event.account) {
				// 이 요청의 crossAccountRefsLocked 판정(전역·범위 키 가운데 판정에 쓴 출처)을 전역·범위 키 모두에 적는다. 판정에
				// 쓰지 않은 키에 따로 판정하면, 그 키가 뒤에 판정 출처가 됐을 때 처음 판정과 다른 결과가 난다.
				var page [sha256.Size]byte
				if i < len(counted) && counted[i] {
					page = event.page
				}
				if m.addAccountLocked(src, key, &src.requestedBy, event, undoRequestedBy) {
					src.requestedPage = append(src.requestedPage, page)
				}
			}
		case src.first != "" && event.account != src.first &&
			(event.page == src.firstPage || event.shape != ([sha256.Size]byte{}) && event.shape == src.firstShape) &&
			!containsString(src.samePage, event.account):
			m.addAccountLocked(src, key, &src.samePage, event, undoSamePage)
		}
	}
}

// addAccountLocked는 계정 목록에 계정을 더하고 더했는지 돌려준다. 상한에 닿아 못 더하면 값을 saturated로 바꾼다.
func (m *objectValues) addAccountLocked(src *objectValueSources, key [sha256.Size]byte, list *[]string, event *objectValueEvent, kind uint8) bool {
	if len(*list) < MaxObjectValueAccounts {
		*list = append(*list, event.account)
		event.undo = append(event.undo, objectValueUndo{key, kind})
		return true
	}
	if !src.saturated {
		src.saturated = true
		event.undo = append(event.undo, objectValueUndo{key, undoSaturated})
	}
	return false
}

// undoEventLocked는 processEventLocked가 seen에 한 변경을 거꾸로 되돌린다(뒤 기록부터 부른다).
func (m *objectValues) undoEventLocked(event *objectValueEvent) {
	for i := len(event.undo) - 1; i >= 0; i-- {
		u := event.undo[i]
		src := m.seen[u.key]
		if src == nil {
			continue
		}
		switch u.kind {
		case undoCreated:
			delete(m.seen, u.key)
		case undoRequestedBy:
			src.requestedBy = src.requestedBy[:len(src.requestedBy)-1]
			src.requestedPage = src.requestedPage[:len(src.requestedPage)-1]
		case undoSamePage:
			src.samePage = src.samePage[:len(src.samePage)-1]
		case undoDecided:
			src.decided, src.first, src.firstPage, src.firstShape, src.deferred, src.fromHTML = false, "", [sha256.Size]byte{}, [sha256.Size]byte{}, false, false
			src.authoredBy = ""
		case undoSeenBy:
			src.seenBy = src.seenBy[:len(src.seenBy)-1]
		case undoSaturated:
			src.saturated = false
		case undoPublic:
			src.public = false
		}
	}
	event.undo = event.undo[:0]
	delete(m.refs, event.id)
	delete(m.responseRefs, event.id)
}

func objectValueKeys(origin string, values []string) [][sha256.Size]byte {
	keys := make([][sha256.Size]byte, 0, len(values))
	for _, value := range values {
		keys = append(keys, objectValueKey(origin, value))
	}
	return keys
}

func (m *objectValues) processEventLocked(event *objectValueEvent) {
	// 응답 값은 이 응답을 기억하기 전에 본다(이 응답이 정하는 처음 출처·공개 표시는 이 판정에 들지 않는다).
	if event.includeResponseRefs {
		m.responseRefs[event.id] = m.responseAccountRefsLocked(event)
	}
	if event.includeRefs {
		m.refs[event.id] = m.crossAccountRefsLocked(event.urlKeys, event.urlScopedKeys, event.account, event.page)
	}
	// URL 기억은 출처·계정 목록 판정을 바꾸므로 판정을 먼저 구해 두 키에 같이 적는다.
	var counted []bool
	if event.account != "" && len(event.urlKeys) > 0 {
		counted = make([]bool, len(event.urlKeys))
		for i := range event.urlKeys {
			counted[i] = m.judgedSourceLocked(event.urlKeys, event.urlScopedKeys, i).countsAt(event.account, event.page)
		}
	}
	m.rememberKeysLocked(event.urlKeys, event, valueInURL, counted)
	m.rememberKeysLocked(event.urlScopedKeys, event, valueInURL, counted)
	m.rememberKeysLocked(event.requestKeys, event, valueInRequestBody, nil)
	m.rememberKeysLocked(event.responseKeys, event, valueInResponse, nil)
}

func (m *objectValues) appendEvent(event objectValueEvent) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.refs[m.appendEventLocked(event)]...)
}

// appendEventLocked는 기록 하나를 순번 자리에 끼우고 그 기록 id를 준다(판정은 m.refs·m.responseRefs에서 읽는다).
func (m *objectValues) appendEventLocked(event objectValueEvent) uint64 {
	// 기다리는 늦은 귀속이 순번을 쥐어 뒤 기록이 굳지 못하는 동안 본문 값 칸이 차면, 가장 오래 기다린 것부터 밀어내 굳힘을 푼다.
	// 밀어내지 않으면 그 동안 다른 요청이 받은 값이 칸에서 잘려 영영 기억되지 않는다(#1230 윤재상 P2).
	for len(m.deferred) > 0 && m.pendingKeys+len(event.requestKeys)+len(event.responseKeys) > MaxObjectValues {
		m.evictOldestLocked()
	}
	m.nextID++
	event.id = m.nextID
	if event.order == 0 {
		m.nextOrder++
		event.order = m.nextOrder
	} else if event.order > m.nextOrder {
		m.nextOrder = event.order
	}
	if m.refs == nil {
		m.refs = map[uint64][]string{}
	}
	if m.responseRefs == nil {
		m.responseRefs = map[uint64][]string{}
	}
	if event.attempt != "" {
		if m.attempts == nil {
			m.attempts = map[string]uint64{}
		}
		m.attempts[event.attempt] = event.id
	}
	if event.responseAttempt != "" {
		if m.responseAttempts == nil {
			m.responseAttempts = map[string]uint64{}
		}
		m.responseAttempts[event.responseAttempt] = event.id
	}
	// 끼어들 자리: order 순으로 둔다. 뒤에 있는 기록은 되돌렸다가 끼어든 기록 다음에 다시 적용한다.
	at := sort.Search(len(m.events), func(i int) bool {
		if m.events[i].order != event.order {
			return m.events[i].order > event.order
		}
		return m.events[i].id > event.id
	})
	for i := len(m.events) - 1; i >= at; i-- {
		m.undoEventLocked(&m.events[i])
	}
	m.events = append(m.events, objectValueEvent{})
	copy(m.events[at+1:], m.events[at:])
	m.events[at] = event
	// 기록 상한은 순번 자리를 정한 뒤 순번 순으로 건다(#1111 이동찬 P2: 상한이 찬 뒤 늦게 들어온 앞선 요청의 값을 먼저 자르면
	// 처음 출처가 뒤 계정으로 넘어감). 앞선 기록 값을 먼저 두고, 남은 칸을 넘는 뒤 기록의 본문 값은 기억하지 않는다. URL
	// 값(경로 조각 몇 개)은 판정과 정적 낱말 거르기에 써서 늘 둔다.
	room := MaxObjectValues
	for i := range m.events[:at] {
		room -= len(m.events[i].requestKeys) + len(m.events[i].responseKeys)
	}
	for i := at; i < len(m.events); i++ {
		e := &m.events[i]
		e.requestKeys = e.requestKeys[:min(len(e.requestKeys), max(room, 0))]
		room -= len(e.requestKeys)
		e.responseKeys = e.responseKeys[:min(len(e.responseKeys), max(room, 0))]
		room -= len(e.responseKeys)
	}
	m.pendingKeys = MaxObjectValues - max(room, 0)
	for i := at; i < len(m.events); i++ {
		m.processEventLocked(&m.events[i])
	}
	if event.order > m.lastOrder {
		m.lastOrder = event.order
	}
	return event.id
}

// responseAccountRefsLocked는 응답 기록의 통째 값 가운데 다른 계정의 값인 것의 계정 판을 고른다(응답 속 다른 계정 값 신호). 다른
// 계정의 값: 그 계정이 자기 요청 본문에 처음 쓴 값(authoredBy), 그 계정의 등록 로그인 아이디(identities). 빼는 것: 같은 요청의
// URL·본문에 실은 값(되울림), 공개 값(public), 요청한 계정 자신의 값.
func (m *objectValues) responseAccountRefsLocked(event *objectValueEvent) []string {
	if len(event.wholeKeys) == 0 {
		return nil
	}
	echo := make(map[[sha256.Size]byte]bool, len(event.echoKeys))
	for _, key := range event.echoKeys {
		echo[key] = true
	}
	refs := map[string]bool{}
	for _, key := range event.wholeKeys {
		src := m.seen[key]
		if echo[key] || src != nil && src.public {
			continue
		}
		if src != nil && src.authoredBy != "" && src.authoredBy != event.account {
			refs[src.authoredBy] = true
		}
		if owner := m.identities[key]; owner != "" && owner != event.account {
			refs[owner] = true
		}
	}
	if len(refs) == 0 {
		return nil
	}
	out := make([]string, 0, len(refs))
	for a := range refs {
		out = append(out, a)
	}
	sort.Strings(out)
	if len(out) > MaxResponseValueAccountRefs {
		out = out[:MaxResponseValueAccountRefs]
	}
	return out
}

// attachIdentities는 등록 시험 계정의 로그인 아이디를 승인 origin마다 값 키로 바꿔 둔다(응답 속 다른 계정 값 신호). 아이디 원문은
// 두지 않는다. 다시 부르면 바꾼다.
func (m *objectValues) attachIdentities(origins []string, ids []AccountIdentity) {
	keys := map[[sha256.Size]byte]string{}
	for _, id := range ids {
		if id.AccountRef == "" || !validObjectValue(id.Identifier) {
			continue
		}
		for _, origin := range origins {
			key := objectValueKey(origin, id.Identifier)
			if owner, ok := keys[key]; ok && owner != id.AccountRef {
				keys[key] = ""
				continue
			}
			keys[key] = id.AccountRef
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.identities = keys
}

// reserveOrder는 다음 순번을 받고 기록이 들어올 때까지 진행 중으로 둔다. 진행 중 순번보다 뒤 기록만 다시 계산 대상이다.
func (m *objectValues) reserveOrder() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextOrder++
	if m.inflight == nil {
		m.inflight = map[uint64]int{}
	}
	m.inflight[m.nextOrder] = 1
	return m.nextOrder
}

// deferOrder는 값 키 p를 든 늦은 귀속 하나를 시작한다. 그 순번이 아직 진행 중이면 순번을 한 번 더 쥐고 기다림 목록 끝에 넣는다.
// 넣으면 수·키 상한을 넘는 동안 가장 오래된 것부터 밀어낸다(evictOldestLocked). nil이면 기다리지 않는다(쥔 것 없음 — 부른 쪽이
// 지금 기억한다). nil이 아니면 기다림이 끝날 때 settleDeferred를 꼭 부른다.
func (m *objectValues) deferOrder(order uint64, p preparedObjectValues) *deferredAttribution {
	keys := p.keyCount()
	m.mu.Lock()
	defer m.mu.Unlock()
	if order == 0 || m.inflight[order] == 0 || keys > MaxDeferredKeys {
		return nil
	}
	for len(m.deferred) > 0 && (len(m.deferred) >= MaxDeferredAttributions || m.deferredKeys+keys > MaxDeferredKeys) {
		m.evictOldestLocked()
	}
	d := &deferredAttribution{order: order, keys: keys, prepared: p, evicted: make(chan struct{})}
	m.inflight[order]++
	m.deferred = append(m.deferred, d)
	m.deferredKeys += keys
	return d
}

// evictOldestLocked는 가장 오래 기다린 늦은 귀속을 밀어낸다: 그 자리에서 귀속 없이 기억하고 쥔 순번을 놓은 뒤 evicted를 닫는다.
// 밀어냄과 기억을 같은 잠금 안에서 하므로, 그 뒤 로그인이 확인돼도 settleDeferred가 다시 기억하지 않는다(#1230 이동찬 P2).
func (m *objectValues) evictOldestLocked() {
	d := m.deferred[0]
	m.deferred = m.deferred[1:]
	m.deferredKeys -= d.keys
	m.commitLocked(d.prepared, "", true)
	m.releaseOrderLocked(d.order)
	close(d.evicted)
}

// settleDeferred는 기다림이 끝난 늦은 귀속을 계정 판 ref로(빈 값이면 귀속 없이) 기억하고 쥔 순번을 놓는다. 이미 밀려났으면
// (그때 귀속 없이 기억함) 아무것도 하지 않고 거짓이다. 밀려남 판정과 기억을 같은 잠금 안에서 한다(#1230 이동찬 P2).
func (m *objectValues) settleDeferred(d *deferredAttribution, ref string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := slices.Index(m.deferred, d)
	if i < 0 {
		return false
	}
	m.deferred = slices.Delete(m.deferred, i, i+1)
	m.deferredKeys -= d.keys
	m.commitLocked(d.prepared, ref, ref == "")
	m.releaseOrderLocked(d.order)
	return true
}

// releaseOrder는 그 순번의 기록이 들어왔거나(observe 뒤) 들어오지 않게 된 순번을 놓고, 굳은 기록을 events에서 뺀다.
func (m *objectValues) releaseOrder(order uint64) {
	if order == 0 {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.releaseOrderLocked(order)
}

func (m *objectValues) releaseOrderLocked(order uint64) {
	if m.inflight[order] > 1 {
		m.inflight[order]--
		return
	}
	delete(m.inflight, order)
	m.compactLocked()
}

// compactLocked는 진행 중인 가장 이른 순번보다 앞선 기록을 굳힌다. 그 앞에는 더 끼어들 기록이 없다(순번은 받을 때 늘 커진다).
func (m *objectValues) compactLocked() {
	boundary := uint64(1<<64 - 1)
	for o := range m.inflight {
		boundary = min(boundary, o)
	}
	n := 0
	for n < len(m.events) && m.events[n].order < boundary {
		m.pendingKeys -= len(m.events[n].requestKeys) + len(m.events[n].responseKeys)
		n++
	}
	if n == 0 {
		return
	}
	clear(m.events[:n])
	m.events = append(m.events[:0], m.events[n:]...)
}

// responseRefsForAttempt는 그 시도 응답의 다른 계정 판이다(응답 기록이 없으면 거짓).
func (m *objectValues) responseRefsForAttempt(attempt string) ([]string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.responseAttempts[attempt]
	return append([]string(nil), m.responseRefs[id]...), ok
}

func (m *objectValues) refsForAttempt(attempt string) ([]string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id, ok := m.attempts[attempt]
	return append([]string(nil), m.refs[id]...), ok
}

// observe는 관찰 하나에 URL 값의 다른 계정 판을 싣고, 이 요청이 주고받은 값을 기억한다. URL 값은 이 요청의 값을 기억하기
// 전에 본다(같은 요청 안의 값은 '먼저 나온' 값이 아니다). URL을 본문보다 먼저 기억하므로, 요청 URL과 받은 응답에 같이 처음
// 나온 값(자기 링크)은 그 계정이 URL에 먼저 실은 값이라 근거 아님으로 정한다.
//
// 모델 로그인 시도(LoginAttempt)는 세지 않는다. 로그인 요청은 세션 없이 나가 세션 없는 트래픽으로 잡히는데, 그 본문에는 그 계정
// 아이디가 들어 있어 그 아이디가 늘 '세션 없는 값'이 되기 때문이다(아이디로 객체를 고르는 /users/{username} 모양을 못 셈).
func (m *objectValues) observe(obs *HTTPObservation, t objectTraffic) {
	if p, ok := prepareObjectValues(obs, t); ok {
		obs.URLValueAccountRefs, obs.ResponseValueAccountRefs = m.commit(p, t.accountRef, t.anonymous)
	}
}

// preparedObjectValues는 요청 하나에서 뽑은 값 키다(계정은 아직 없음). 본문·값 원문은 들지 않는다. 늦은 귀속은 응답을 받은 직후
// 이것만 들고 본문은 놓는다(#1230 이동찬 P1).
type preparedObjectValues struct {
	request, response objectValueEvent
	hasResponse       bool
	// urlDigest·status는 귀속이 정해진 뒤 기록 모양을 정하는 데 쓰는 관찰 값이다(includeRefs·publicURL).
	urlDigest bool
	status    int
	// sessionless는 자격 헤더 없이 보낸 요청이다(objectTraffic.sessionless). 귀속 없이 기억할 때만 공개 표시에 쓴다.
	sessionless bool
}

// keyCount는 든 값 키 수다(기다림 크기 상한에 쓴다).
func (p preparedObjectValues) keyCount() int {
	return len(p.request.urlKeys) + len(p.request.urlScopedKeys) + len(p.request.requestKeys) + len(p.request.authoredKeys) +
		len(p.response.responseKeys) + len(p.response.wholeKeys) + len(p.response.echoKeys)
}

// prepareObjectValues는 기억할 요청이면 값 키를 뽑는다. 계정 귀속과 상관없는 부분만 한다.
func prepareObjectValues(obs *HTTPObservation, t objectTraffic) (preparedObjectValues, bool) {
	if !t.modelRequest || !obs.ForwardAttempted || obs.LoginAttempt != nil {
		return preparedObjectValues{}, false
	}
	p := preparedObjectValues{request: objectValueEvent{order: t.order, attempt: obs.AttemptRef, page: t.page, shape: t.shape,
		urlKeys: objectValueKeys(t.origin, t.urlComponents), urlScopedKeys: scopedValueKeys(t.origin, t.urlScoped)},
		urlDigest: obs.RequestURLDigest != "", status: obs.StatusCode, sessionless: t.sessionless}
	if t.requestUsable {
		values, whole := objectValuesAndWhole(t.request, t.requestType)
		p.request.requestKeys = append(objectValueKeys(t.origin, values),
			scopedValueKeys(t.origin, scopedValues(t.scopes, wholeNumericValues(t.request, t.requestType)))...)
		p.request.authoredKeys = objectValueKeys(t.origin, authoredValues(whole))
	}
	if t.responseUsable {
		// 응답 값은 요청을 보낸 때가 아니라 완결 응답을 받은 때 처음 보인다.
		p.hasResponse = true
		var itemIDs, linkIDs, values, whole []string
		if textObjectBody(t.response, mediaTypeOf(t.responseType)) { // responseObjectValues와 같은 바이너리 판별
			itemIDs = scopedValues(t.scopes, wholeNumericValues(t.response, t.responseType))
			linkIDs = htmlLinkScopedValues(t.response, t.responseType, t.base)
			values, whole = objectValuesAndWhole(t.response, t.responseType)
		}
		keys := append(objectValueKeys(t.origin, values),
			scopedValueKeys(t.origin, itemIDs)...)
		// HTML 링크의 숫자 범위 키는 맨 뒤에 두고 그 시작 자리를 적는다(공통 숫자 메뉴 거르기는 이 키에만 건다).
		p.response = objectValueEvent{order: t.responseOrder, page: t.page, shape: t.shape,
			htmlLinks: len(linkIDs) > 0, htmlLinkStart: len(keys),
			responseKeys: append(keys, scopedValueKeys(t.origin, linkIDs)...)}
		// 응답 속 다른 계정 값 신호: 통째 값과, 같은 요청 URL·본문 값(되울림 거르기). 기록 상한으로 자르기 전 키다.
		p.response.responseAttempt = obs.AttemptRef
		p.response.wholeKeys = objectValueKeys(t.origin, whole)
		p.response.echoKeys = append(slices.Clone(p.request.urlKeys), p.request.requestKeys...)
	}
	return p, true
}

// commit은 뽑은 값 키를 그 계정(또는 세션 없음)으로 기억하고 요청 URL의 다른 계정 판과 받은 응답 속 다른 계정 판을 준다. 귀속도
// 세션 없음도 아니면 기억하지 않는다.
func (m *objectValues) commit(p preparedObjectValues, account string, anonymous bool) (urlRefs, responseRefs []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.commitLocked(p, account, anonymous)
}

func (m *objectValues) commitLocked(p preparedObjectValues, account string, anonymous bool) (urlRefs, responseRefs []string) {
	if account == "" && !anonymous {
		return nil, nil
	}
	// 늦은 귀속에서 밀려나 귀속 없이 기억하는 요청은 세션을 실었으므로(sessionless 거짓) 공개로 표시하지 않는다.
	sessionless := anonymous && p.sessionless
	p.request.account, p.request.anonymous, p.request.sessionless = account, anonymous, sessionless
	p.request.includeRefs = p.urlDigest && account != ""
	p.request.publicURL = anonymous && p.status >= 200 && p.status < 300
	urlRefs = append([]string(nil), m.refs[m.appendEventLocked(p.request)]...)
	if p.hasResponse {
		p.response.account, p.response.anonymous, p.response.sessionless = account, anonymous, sessionless
		p.response.includeResponseRefs = true
		responseRefs = append([]string(nil), m.responseRefs[m.appendEventLocked(p.response)]...)
	}
	return urlRefs, responseRefs
}

// objectValueKey는 origin에 묶은 값의 키다(값 원문은 두지 않는다). 0 바이트로 나눠 origin·값 경계가 섞이지 않게 한다.
func objectValueKey(origin, value string) [sha256.Size]byte {
	return sha256.Sum256([]byte(origin + "\x00" + value))
}

// requestPageKey는 요청 하나의 메서드·origin·경로·질의 키다(계정과 상관없다). 값 원문은 두지 않는다.
func requestPageKey(method string, u *url.URL) [sha256.Size]byte {
	target := u.EscapedPath()
	if u.RawQuery != "" {
		target += "?" + u.RawQuery
	}
	return sha256.Sum256([]byte(method + " " + requestOrigin(u) + target))
}

// requestPageShapeKey는 숫자 객체 ID가 다른 같은 요청 경로 틀을 묶는다. 정적 경로(/home, /feed)는 합치지 않는다.
func requestPageShapeKey(method string, u *url.URL) [sha256.Size]byte {
	parts := strings.Split(u.EscapedPath(), "/")
	for i, part := range parts {
		decoded, err := url.PathUnescape(part)
		if err != nil {
			continue
		}
		hasDigit := false
		for j := 0; j < len(decoded); j++ {
			if decoded[j] >= '0' && decoded[j] <= '9' {
				hasDigit = true
				break
			}
		}
		if hasDigit {
			parts[i] = "{id}"
		}
	}
	return sha256.Sum256([]byte(method + " " + requestOrigin(u) + strings.Join(parts, "/") + "?" + u.RawQuery))
}

// requestOrigin은 요청 URL의 정규화한 origin이다: 소문자 scheme·host, 포트는 늘 적는다(생략이면 scheme 기본 포트).
func requestOrigin(u *url.URL) string {
	scheme, host, port := strings.ToLower(u.Scheme), strings.ToLower(u.Hostname()), u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[scheme]
	}
	return scheme + "://" + net.JoinHostPort(host, port)
}

// urlObjectComponents는 URL 경로 조각(한 번 푼 값)과 질의 값이다. 질의 키는 객체가 아니라 뺀다.
func urlObjectComponents(u *url.URL) []string {
	out, _ := urlObjectComponentsScoped(u)
	return out
}

// urlObjectComponentsScoped는 urlObjectComponents와 같은 자리의 범위 값도 낸다. 숫자로만 된 조각은 그 조각 앞 경로(컬렉션)에,
// 숫자로만 된 질의 값은 경로 전체에 묶는다. 나머지 자리는 ""다.
func urlObjectComponentsScoped(u *url.URL) (out, scoped []string) {
	segments := scopeSegments(u)
	for i, part := range segments {
		if decoded, err := url.PathUnescape(part); err == nil {
			part = decoded
		}
		if validObjectValue(part) {
			out = append(out, part)
			scoped = append(scoped, scopedValue(scopeJoin(segments[:i]), part))
		}
	}
	path := scopeJoin(segments)
	if q, err := url.ParseQuery(u.RawQuery); err == nil {
		for _, values := range q {
			for _, v := range values {
				if validObjectValue(v) {
					out = append(out, v)
					scoped = append(scoped, scopedValue(path, v))
				}
			}
		}
	}
	return out, scoped
}

// requestScopes는 요청 본문·응답의 항목 id 숫자 값을 묶는 범위다: 요청 경로와 한 단계 위 경로. 만들기(POST /orders → id)와 목록
// (GET /orders/all → id들)이 그 객체 URL(/orders/{id})의 컬렉션과 맞는다.
func requestScopes(u *url.URL) []string {
	segments := scopeSegments(u)
	path := scopeJoin(segments)
	if len(segments) == 0 {
		return []string{path}
	}
	return []string{path, scopeJoin(segments[:len(segments)-1])}
}

// scopeSegments는 범위를 만드는 경로 조각이다(인코딩한 그대로, 빈 조각은 뺀다). URL 조각과 본문 범위가 같은 표기를 쓴다.
func scopeSegments(u *url.URL) []string {
	var out []string
	for _, part := range strings.Split(u.EscapedPath(), "/") {
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func scopeJoin(segments []string) string { return "/" + strings.Join(segments, "/") }

// scopedValue는 숫자로만 된 값이면 범위에 묶은 값(범위와 값 사이에 0x01)을, 아니면 ""를 낸다.
func scopedValue(scope, value string) string {
	if !digitsOnly(value) {
		return ""
	}
	return scope + "\x01" + value
}

// scopedValues는 숫자 값마다 범위 수만큼 범위 값을 낸다.
func scopedValues(scopes, values []string) []string {
	if len(scopes) == 0 || len(values) == 0 {
		return nil
	}
	out := make([]string, 0, len(scopes)*len(values))
	for _, v := range values {
		for _, scope := range scopes {
			if s := scopedValue(scope, v); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

// scopedValueKeys는 자리를 지킨 범위 키다(빈 값은 0 키). 전역 값에는 제어 문자가 들어갈 수 있으므로 해시
// 입력 첫 바이트로 두 종류를 갈라, 전역 문자열 "<scope>\x01<value>"가 범위 출처를 차지하지 못하게 한다.
func scopedValueKeys(origin string, values []string) [][sha256.Size]byte {
	var keys [][sha256.Size]byte
	for i, v := range values {
		if v != "" {
			if keys == nil {
				keys = make([][sha256.Size]byte, len(values))
			}
			keys[i] = sha256.Sum256([]byte("\x01" + origin + "\x00" + v))
		}
	}
	return keys
}

func digitsOnly(v string) bool {
	if v == "" || len(v) > MaxObjectValueBytes {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < '0' || v[i] > '9' {
			return false
		}
	}
	return true
}

// ownIDField는 항목 자신을 가리키는 id 칸 이름이다(대소문자 무관). product_id·userId처럼 다른 객체를 가리키는 칸과 orderId처럼
// 이름에 컬렉션이 붙은 칸은 가를 수 없어 함께 뺀다(민준 2026-12-10, 계약 한계).
func ownIDField(key string) bool { return strings.EqualFold(key, "id") }

// numericValueSet은 본문 하나의 통째 숫자 값을 겹침 없이 MaxObjectValuesPerMessage까지 모은다.
type numericValueSet struct {
	seen map[string]bool
	out  []string
}

func (s *numericValueSet) add(v []byte) bool {
	if len(s.out) >= MaxObjectValuesPerMessage {
		return false
	}
	if digitsOnly(string(v)) && !s.seen[string(v)] {
		if s.seen == nil {
			s.seen = map[string]bool{}
		}
		s.seen[string(v)] = true
		s.out = append(s.out, string(v))
	}
	return true
}

// wholeNumericValues는 항목 자신의 id 칸에 통째로 나온 숫자만 범위 키에 쓴다. JSON은 항목 자리(jsonIDPosition)의 id 칸과 그 배열
// 원소, 폼은 id 칸을 본다. 외래 키 칸·품은 객체의 id·일반 수량·가격과 글 안 낱말은 제외한다(전역 값 추출은 그대로).
func wholeNumericValues(body []byte, contentType string) []string {
	if len(body) == 0 {
		return nil
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') && json.Valid(trimmed) {
		var own, wrapped numericValueSet
		rootID := jsonObjectValuesAt(trimmed, func(v []byte, pos jsonIDPosition) bool {
			switch pos {
			case jsonOwnID:
				return own.add(v)
			case jsonWrappedID:
				return wrapped.add(v)
			}
			return true
		}, nil, true) // 훑기 경계에서 잘린 값은 뺀다.
		// 최상위 객체에 id 칸이 있으면 그 객체가 항목이고 바로 아래 배열은 품은 다른 객체다. 앞 1 MiB만 훑었으면 뒤에 id 칸이
		// 있을 수 있어 감싼 목록으로 보지 않는다(근거를 놓치는 쪽).
		if rootID || len(trimmed) > MaxObjectValueScanBytes {
			return own.out
		}
		return append(own.out, wrapped.out...)
	}
	var form numericValueSet
	if strings.EqualFold(mediaTypeOf(contentType), "application/x-www-form-urlencoded") {
		scan := body[:min(len(body), MaxObjectValueScanBytes)]
		truncated := len(scan) < len(body)
		for rest := scan; len(rest) > 0; {
			var pair []byte
			var complete bool
			pair, rest, complete = bytes.Cut(rest, []byte("&"))
			if truncated && !complete {
				break
			}
			key, value, _ := bytes.Cut(pair, []byte("="))
			if bytes.ContainsAny(key, "%+") {
				decoded, err := url.QueryUnescape(string(key))
				if err != nil {
					continue
				}
				key = []byte(decoded)
			}
			if !ownIDField(string(key)) {
				continue
			}
			if bytes.ContainsAny(value, "%+") {
				decoded, err := url.QueryUnescape(string(value))
				if err != nil {
					continue
				}
				value = []byte(decoded)
			}
			if !form.add(value) {
				break
			}
		}
	}
	return form.out
}

// htmlLinkScopedValues는 HTML 응답의 링크(href·src·action)를 요청 URL(base) 또는 첫 base href 기준으로 풀어, 같은 origin 링크의 숫자 경로
// 조각·질의 값을 요청 URL과 같은 규칙(urlObjectComponentsScoped)의 범위 값으로 낸다. 링크 경로 자체가 컬렉션을 알려 준다:
// 계정 페이지의 /allocations/2 링크는 (/allocations, 2)다. 폼 값·본문 글자는 범위 값을 만들지 않는다(어느 컬렉션인지 모름).
// 12/9 흐름 확인 체인 NodeGoat: 세션 없는 JS·CSS 글 낱말의 2·3이 전역 값을 근거 아님으로 굳혀, A 대시보드 링크의
// /allocations/2를 B가 처음 요청해도 값 주인이 없었다(요청 526건 중 0).
func htmlLinkScopedValues(body []byte, contentType string, base *url.URL) []string {
	if base == nil || len(body) == 0 || !htmlMediaType(mediaTypeOf(contentType)) {
		return nil
	}
	origin := requestOrigin(base)
	scan := body[:min(len(body), MaxObjectValueScanBytes)]
	// 첫 base href는 문서 전체의 상대 링크에 적용된다. 뒤에 나온 링크도 같은 기준으로 풀기 위해 원문만 먼저 모은다.
	var baseHref string
	hasBaseHref := false
	var links []string
	htmlObjectValues(scan, func(raw string, baseLink bool) bool {
		if baseLink {
			if !hasBaseHref {
				baseHref, hasBaseHref = raw, true
			}
		} else {
			links = append(links, raw)
		}
		return true
	}, func([]byte) bool { return true }, true)
	documentBase := base
	if hasBaseHref {
		ref, err := url.Parse(strings.TrimSpace(baseHref))
		if err != nil {
			documentBase = nil // 잘못된 기준 URL이면 상대 링크는 버린다.
		} else {
			documentBase = base.ResolveReference(ref)
		}
	}
	seen := map[string]bool{}
	var out []string
	for _, raw := range links {
		ref, err := url.Parse(strings.TrimSpace(raw))
		if err != nil {
			continue
		}
		if documentBase == nil && !ref.IsAbs() {
			continue
		}
		u := ref
		if documentBase != nil {
			u = documentBase.ResolveReference(ref)
		}
		if requestOrigin(u) != origin { // 다른 origin·mailto·javascript 링크는 빠진다
			continue
		}
		_, scoped := urlObjectComponentsScoped(u)
		for _, s := range scoped {
			if s == "" || seen[s] {
				continue
			}
			if len(out) >= MaxObjectValuesPerMessage {
				return out
			}
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func htmlMediaType(mediaType string) bool {
	return strings.EqualFold(mediaType, "text/html") || strings.EqualFold(mediaType, "application/xhtml+xml")
}

func mediaTypeOf(contentType string) string {
	mediaType, _, _ := mime.ParseMediaType(contentType)
	return mediaType
}

func validObjectValue(v string) bool {
	return v != "" && len(v) <= MaxObjectValueBytes && utf8.ValidString(v)
}

// objectValuesFrom은 본문에서 값을 뽑는다. JSON은 키를 빼고 값만(문자열은 통째와 낱말, 수는 그 표기), 폼은 값만(통째와 낱말),
// HTML은 링크 속성 URL(href·src·action)과 폼 값(input·option의 value)에서만(htmlObjectValues), 그 밖(글)은 낱말만 뽑는다. 겹치는
// 값은 한 번만 낸다.
//
// 메모리(#1111 이동찬 P2): 본문 앞 MaxObjectValueScanBytes만 보고, 매치를 한꺼번에 모으지 않고 차례로 훑으며 상한을 건다.
// 같은 낱말이 많이 반복되는 큰 응답도 고른 값 수만큼만 할당한다. JSON은 트리로 풀지 않고 토큰으로 읽는다.
func objectValuesFrom(body []byte, contentType string) []string {
	return bodyObjectValues(body, contentType, true)
}

// objectValuesAndWhole은 한 본문에서 기존 값과 통째 값을 뽑을 때 JSON 유효성 검사 결과를 공유한다. 큰 JSON에서 통째 값 신호가
// 전체 본문을 한 번 더 검사하지 않게 하고, 두 값 추출은 각자 앞 MaxObjectValueScanBytes까지만 훑는다.
func objectValuesAndWhole(body []byte, contentType string) (values, whole []string) {
	jsonBody := validObjectJSON(body)
	return bodyObjectValuesKnownJSON(body, contentType, true, jsonBody), bodyObjectValuesKnownJSON(body, contentType, false, jsonBody)
}

// wholeObjectValues는 본문에서 통째 값만 뽑는다(응답 속 다른 계정 값 신호): JSON 문자열·수 값, 폼 값, HTML 폼 값(input·option의
// value). 낱말로 쪼개지 않고 HTML 링크·그 밖의 글 응답은 보지 않는다. 낱말까지 보면 긴 글 속 흔한 낱말이 다른 계정 값으로 잡힌다.
func wholeObjectValues(body []byte, contentType string) []string {
	return bodyObjectValues(body, contentType, false)
}

// authoredObjectValues는 요청 본문의 통째 값 가운데 MinAuthoredValueBytes 이상인 값이다(그 계정이 쓴 값 후보).
func authoredObjectValues(body []byte, contentType string) []string {
	return authoredValues(wholeObjectValues(body, contentType))
}

func authoredValues(whole []string) []string {
	var out []string
	for _, v := range whole {
		if len(v) >= MinAuthoredValueBytes {
			out = append(out, v)
		}
	}
	return out
}

// bodyObjectValues는 objectValuesFrom(words 참)과 wholeObjectValues(words 거짓)의 공통 몸체다.
func bodyObjectValues(body []byte, contentType string, words bool) []string {
	return bodyObjectValuesKnownJSON(body, contentType, words, validObjectJSON(body))
}

func validObjectJSON(body []byte) bool {
	trimmed := bytes.TrimSpace(body)
	return len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') && json.Valid(trimmed)
}

func bodyObjectValuesKnownJSON(body []byte, contentType string, words, jsonBody bool) []string {
	if len(body) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(v []byte) bool {
		if len(out) >= MaxObjectValuesPerMessage {
			return false
		}
		if len(v) == 0 || len(v) > MaxObjectValueBytes || seen[string(v)] || !utf8.Valid(v) {
			return true
		}
		value := string(v)
		seen[value] = true
		out = append(out, value)
		return true
	}
	addText := add
	var cut func([]byte)
	if words {
		addText = func(s []byte) bool {
			return add(s) && eachObjectValueRun(s, add)
		}
		cut = func(prefix []byte) { eachObjectValueRun(prefix, add) }
	}
	mediaType, _, _ := mime.ParseMediaType(contentType)
	if jsonBody {
		jsonObjectValues(bytes.TrimSpace(body), addText, cut)
		return out
	}
	scan := body
	truncated := len(scan) > MaxObjectValueScanBytes
	if len(scan) > MaxObjectValueScanBytes {
		scan = scan[:MaxObjectValueScanBytes]
	}
	if strings.EqualFold(mediaType, "application/x-www-form-urlencoded") {
		for rest := scan; len(rest) > 0; {
			var pair []byte
			var complete bool
			pair, rest, complete = bytes.Cut(rest, []byte("&"))
			if truncated && !complete {
				break // 경계에 걸친 폼 값은 원문의 끝을 모르므로 버린다.
			}
			_, value, _ := bytes.Cut(pair, []byte("="))
			// 인코딩이 없는 값은 그대로 본다(반복 값이 많은 큰 폼도 값마다 새로 만들지 않는다).
			if bytes.ContainsAny(value, "%+") {
				decoded, err := url.QueryUnescape(string(value))
				if err != nil {
					continue
				}
				value = []byte(decoded)
			}
			if !addText(value) {
				break
			}
		}
		return out
	}
	if htmlMediaType(mediaType) {
		var link func(string, bool) bool
		if words {
			link = func(raw string, _ bool) bool { return htmlURLObjectValues(raw, add, addText) }
		}
		htmlObjectValues(scan, link, addText, false)
		return out
	}
	if !words {
		return out
	}
	if truncated && len(scan) > 0 && objectValueByte(scan[len(scan)-1]) && objectValueByte(body[len(scan)]) {
		// 일반 본문도 경계에서 끊긴 낱말의 접두어를 값으로 만들지 않는다.
		i := len(scan) - 1
		for i >= 0 && objectValueByte(scan[i]) {
			i--
		}
		scan = scan[:i+1]
	}
	eachObjectValueRun(scan, add)
	return out
}

// responseObjectValues는 받은 응답 본문의 값이다. 바이너리 응답은 값을 뽑지 않는다(textObjectBody). 요청 본문에는 이 판별을
// 걸지 않는다(#1146 재상 봇 P3): 요청 값은 그 계정을 처음 출처로 정하는 표시라, 덜 뽑으면 그 계정이 스스로 보낸 값이 다른
// 계정 값으로 잡혀 짝이 늘 수 있다(multipart 파일 칸의 NUL 하나로 같은 본문의 글 칸까지 빠지는 경우).
func responseObjectValues(body []byte, contentType string) []string {
	mediaType, _, _ := mime.ParseMediaType(contentType)
	if !textObjectBody(body, mediaType) {
		return nil
	}
	return objectValuesFrom(body, contentType)
}

// textObjectBody는 응답 본문이 값을 뽑을 글인지다. 바이너리(이미지·글꼴·소리·영상·octet-stream)는 뽑지 않는다(12/6 b801b618 체인
// NodeGoat: 세션 없는 /favicon.ico(image/x-icon 334KB)를 글처럼 낱말로 훑어 바이트 속 우연한 낱말 1·2·3이 계정 트래픽 전에
// '근거 아님'으로 굳어 /allocations/{n} 교차 계정 짝이 0이 됨, 사용자 12/7 중간안). 글 종류(text/*·JSON·JS·XML·CSS·폼)는
// 그대로 둔다 — 세션 없는 글 응답이 정하는 '공개' 표시(근거 아님)를 잃지 않기 위해서다. Content-Type이 없거나 위 어느 쪽도
// 아니면 본문 앞 MaxObjectValueScanBytes가 UTF-8이고 NUL이 없을 때만 글로 본다.
// mediaType은 mime.ParseMediaType이 낸 값(소문자)이다.
func textObjectBody(body []byte, mediaType string) bool {
	major, minor, _ := strings.Cut(mediaType, "/")
	switch {
	case major == "image" || major == "font" || major == "audio" || major == "video" || mediaType == "application/octet-stream":
		return false
	case major == "text",
		mediaType == "application/json", strings.HasSuffix(minor, "+json"),
		mediaType == "application/xml", strings.HasSuffix(minor, "+xml"),
		mediaType == "application/javascript", mediaType == "application/x-javascript", mediaType == "application/ecmascript",
		mediaType == "application/x-www-form-urlencoded":
		return true
	}
	scan := body
	if len(scan) > MaxObjectValueScanBytes {
		scan = scan[:MaxObjectValueScanBytes]
		// 경계에서 잘린 여러 바이트 글자 하나는 UTF-8 오류로 치지 않는다.
		for i := len(scan) - 1; i >= 0 && i >= len(scan)-utf8.UTFMax; i-- {
			if utf8.RuneStart(scan[i]) {
				if !utf8.FullRune(scan[i:]) {
					scan = scan[:i]
				}
				break
			}
		}
	}
	return bytes.IndexByte(scan, 0) < 0 && utf8.Valid(scan)
}

// htmlObjectValues는 HTML에서 객체를 가리키는 자리만 본다: 링크 속성 URL(모든 요소의 href·src·action)의 경로 낱말과 질의 값(통째와
// 낱말), 폼 값(input의 value — hidden 포함, option의 value, 통째와 낱말). 본문 글자(텍스트 노드)·그 밖의 속성·주석·스크립트·스타일은
// 보지 않는다(12/4 마지막 체인 NodeGoat: 시드 ID 2·3이 세션 없는 /tutorial 안내문 글자에 먼저 나와 처음 출처가 세션 없는 트래픽이
// 되어 계정 페이지 링크의 ID가 근거가 못 됨). 닫는 '>'가 없는 태그(본문 앞 MaxObjectValueScanBytes 경계에서 잘린 것 포함)는 속성
// 값이 잘렸을 수 있어 버린다.
//
// 메모리(#1111 이동찬 P2와 같은 기준): 글자는 건너뛰기만 하고 토큰을 만들지 않는다(html.Tokenizer는 긴 텍스트 노드를 통째로 버퍼에
// 모은다). 고른 속성 값만 할당한다.
// link는 링크 속성 값(엔티티를 푼 원문)과 base href 여부를, values는 폼 값을 받는다. link가 nil이면 링크는 값 상한에도
// 넣지 않고 건너뛴다. 둘 중 하나가 false면 멈춘다.
// scanBaseHref는 속성 상한 뒤에도 base href만 찾는다. 전역 값 경로는 기존 상한 동작을 유지한다.
func htmlObjectValues(scan []byte, link func(string, bool) bool, values func([]byte) bool, scanBaseHref bool) {
	type pick struct {
		url, baseHref bool
		raw           []byte
	}
	// 고른 속성은 태그를 닫는 '>'를 볼 때까지 이 고정 버퍼에만 둔다(#1123 이동찬 P2: 속성 수만큼 늘던 임시 목록이 긴 태그 하나에
	// 할당 8.7 MB). 태그 하나에서 htmlMaxTagPicks개 뒤의 고른 속성은 버린다(놓치는 쪽).
	var pickBuf [htmlMaxTagPicks]pick
	picks := pickBuf[:0]
	// 같은 속성 값(메뉴 링크 등 페이지마다 반복)은 한 번만 푼다. 서로 다른 값도 본문 하나의 값 상한만큼만 본다.
	seenURL, seenValue := map[string]bool{}, map[string]bool{}
	for i := 0; i < len(scan); {
		lt := bytes.IndexByte(scan[i:], '<')
		if lt < 0 {
			return
		}
		i += lt
		rest := scan[i:]
		switch {
		case bytes.HasPrefix(rest, []byte("<!--")):
			end := bytes.Index(rest[4:], []byte("-->"))
			if end < 0 {
				return
			}
			i += 4 + end + 3
			continue
		case len(rest) < 2 || !htmlNameStart(rest[1]):
			// 닫는 태그·선언·처리 지시·태그 아닌 '<'는 속성을 보지 않는다.
			i++
			continue
		}
		j := 1
		for j < len(rest) && htmlNameByte(rest[j]) {
			j++
		}
		tag := rest[1:j]
		picks = picks[:0]
		closed := false
		for j < len(rest) && !closed {
			c := rest[j]
			switch {
			case c == '>':
				closed = true
				j++
				continue
			case c == '/' || c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f':
				j++
				continue
			}
			nameStart := j
			for j < len(rest) && !htmlAttrNameEnd(rest[j]) {
				j++
			}
			name := rest[nameStart:j]
			for j < len(rest) && htmlSpace(rest[j]) {
				j++
			}
			var value []byte
			if j < len(rest) && rest[j] == '=' {
				j++
				for j < len(rest) && htmlSpace(rest[j]) {
					j++
				}
				if j < len(rest) && (rest[j] == '"' || rest[j] == '\'') {
					q := rest[j]
					end := bytes.IndexByte(rest[j+1:], q)
					if end < 0 {
						return // 값이 닫히지 않았다(경계에서 잘림).
					}
					value = rest[j+1 : j+1+end]
					j += end + 2
				} else {
					start := j
					for j < len(rest) && !htmlSpace(rest[j]) && rest[j] != '>' {
						j++
					}
					value = rest[start:j]
				}
			}
			switch {
			case len(picks) == cap(picks):
				// 상한을 넘은 속성은 읽고 지나가기만 한다. 태그가 닫히는지는 끝까지 본다.
			case bytes.EqualFold(name, []byte("href")) || bytes.EqualFold(name, []byte("src")) || bytes.EqualFold(name, []byte("action")):
				picks = append(picks, pick{url: true, baseHref: bytes.EqualFold(tag, []byte("base")) && bytes.EqualFold(name, []byte("href")), raw: value})
			case bytes.EqualFold(name, []byte("value")) && (bytes.EqualFold(tag, []byte("input")) || bytes.EqualFold(tag, []byte("option"))):
				picks = append(picks, pick{raw: value})
			}
		}
		if !closed {
			return // 닫는 '>' 없이 끝났다(경계에서 잘린 태그).
		}
		i += j
		for _, p := range picks {
			if p.url && link == nil {
				continue
			}
			v := p.raw
			seen := seenValue
			if p.url {
				seen = seenURL
			}
			if seen[string(v)] && !(scanBaseHref && p.baseHref) { // 링크 범위에서는 앞선 링크와 값이 같은 base href도 본다.
				continue
			}
			if len(seenURL)+len(seenValue) >= MaxObjectValuesPerMessage {
				if !scanBaseHref {
					return
				}
				if !p.baseHref {
					continue // 링크 범위에서는 뒤의 base href까지 확인하되 일반 값은 더 모으지 않는다.
				}
			}
			seen[string(v)] = true
			if bytes.IndexByte(v, '&') >= 0 {
				v = []byte(html.UnescapeString(string(v)))
			}
			ok := false
			if p.url {
				ok = link(string(v), p.baseHref)
			} else {
				ok = values(v)
			}
			if !ok {
				return
			}
		}
		// 스크립트·스타일 안 글자는 태그처럼 보여도 태그가 아니다. 닫는 태그까지 건너뛴다.
		for _, raw := range htmlRawTextTags {
			if bytes.EqualFold(tag, []byte(raw.name)) {
				end := htmlRawTextEnd(scan[i:], raw.closer)
				if end < 0 {
					return
				}
				i += end
				break
			}
		}
	}
}

// htmlMaxTagPicks는 태그 하나에서 고르는 속성 수 상한이다. 보통 태그의 링크·폼 속성은 하나다.
const htmlMaxTagPicks = 16

// htmlRawTextTags는 안쪽 글자를 태그로 읽지 않는 요소(raw text·escapable raw text)와 그 닫는 태그 접두어다.
var htmlRawTextTags = []struct{ name, closer string }{
	{"script", "</script"}, {"style", "</style"}, {"textarea", "</textarea"}, {"title", "</title"},
}

// htmlRawTextEnd는 raw-text 구간 s에서 진짜 닫는 태그(closer 뒤에 '>'·공백·'/'가 옴, 대소문자 무시)가 시작하는 자리다(없으면 -1).
// '</scripture>'처럼 이름이 이어지는 것은 글자다(#1123 이동찬 P2). closer가 본문 끝에 닿아 뒤를 볼 수 없으면 잘린 것으로 본다.
func htmlRawTextEnd(s []byte, closer string) int {
	for off := 0; ; {
		idx := htmlIndexFold(s[off:], closer)
		if idx < 0 {
			return -1
		}
		k := off + idx + len(closer)
		if k >= len(s) {
			return -1
		}
		if c := s[k]; c == '>' || c == '/' || htmlSpace(c) {
			return off + idx
		}
		off += idx + 1
	}
}

func htmlNameStart(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func htmlNameByte(c byte) bool {
	return htmlNameStart(c) || c >= '0' && c <= '9' || c == '-' || c == ':' || c == '_'
}
func htmlSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' }
func htmlAttrNameEnd(c byte) bool {
	return htmlSpace(c) || c == '=' || c == '>' || c == '/'
}

// htmlIndexFold는 s에서 ASCII 대소문자를 가리지 않고 needle이 처음 나오는 자리다(없으면 -1). 할당하지 않는다.
func htmlIndexFold(s []byte, needle string) int {
	for i := 0; i+len(needle) <= len(s); i++ {
		if bytes.EqualFold(s[i:i+len(needle)], []byte(needle)) {
			return i
		}
	}
	return -1
}

// htmlURLObjectValues는 링크 속성 URL의 경로 낱말과 질의 값(통째와 낱말)을 넘긴다. 경로·질의는 퍼센트 인코딩을 푼 값이다(요청
// URL 쪽 urlObjectComponents와 같은 값). 못 읽는 URL은 낱말만 본다.
func htmlURLObjectValues(raw string, words, values func([]byte) bool) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return eachObjectValueRun([]byte(raw), words)
	}
	if !eachObjectValueRun([]byte(u.Path), words) {
		return false
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return eachObjectValueRun([]byte(u.RawQuery), words)
	}
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys) // 값 수 상한에 닿을 때 어느 값을 남길지 응답마다 같게 한다.
	for _, k := range keys {
		for _, v := range q[k] {
			if !values([]byte(v)) {
				return false
			}
		}
	}
	return true
}

// eachObjectValueRun은 낱말(영숫자와 . _ @ -, 경로 조각·ID·이메일·UUID가 끊기지 않게)을 차례로 넘긴다. 매치를 모아 두지 않는다.
// yield가 false면 멈추고 false를 돌려준다.
func eachObjectValueRun(s []byte, yield func([]byte) bool) bool {
	start := -1
	for i := 0; i <= len(s); i++ {
		word := i < len(s) && objectValueByte(s[i])
		if word && start < 0 {
			start = i
		}
		if !word && start >= 0 {
			if !yield(s[start:i]) {
				return false
			}
			start = -1
		}
	}
	return true
}

func objectValueByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '@' || c == '-'
}

// jsonObjectValues는 JSON 값(키 아님)을 차례로 넘긴다. 문자열은 그 글(이스케이프가 있으면 푼 글), 수는 그 표기다. body는
// json.Valid를 통과한 JSON이다. 토큰 값을 따로 만들지 않고 바이트를 훑으며, 앞 MaxObjectValueScanBytes만 본다(그 경계에
// 걸친 문자열은 경계까지). add가 false면 멈춘다.
// cut은 훑기 경계에서 잘린 문자열의 앞부분을 받는다(nil이면 버린다).
func jsonObjectValues(body []byte, add func([]byte) bool, cut func([]byte)) {
	jsonObjectValuesAt(body, func(v []byte, _ jsonIDPosition) bool { return add(v) }, cut, false)
}

// jsonIDPosition은 JSON 값이 항목 자신의 id 칸(그 칸의 배열 원소 포함)에 있는지다. 항목 자리는 최상위 객체 자신, 최상위 배열의
// 원소 객체, 최상위 객체 바로 아래 배열의 원소 객체({"orders":[{"id":7}]})뿐이다. 항목이 품은 객체·배열({"product":{"id":2}},
// {"id":7,"items":[{"id":3}]})의 id는 다른 객체를 가리키므로 항목 자리가 아니다(민준 2026-12-10의 외래 키 칸과 같은 까닭).
type jsonIDPosition uint8

const (
	jsonNotID jsonIDPosition = iota
	// jsonOwnID는 최상위 객체 자신이나 최상위 배열 원소 객체의 id 칸이다.
	jsonOwnID
	// jsonWrappedID는 최상위 객체 바로 아래 배열의 원소 객체 id 칸이다. 최상위 객체에 id 칸이 없을 때(감싼 목록)만 항목 자리다.
	jsonWrappedID
)

// jsonRole은 객체·배열이 항목 자리를 정하는 데서 맡는 역할이다.
type jsonRole uint8

const (
	jsonOtherRole jsonRole = iota
	jsonRootObject
	jsonRootArray
	jsonWrapperArray
	jsonOwnItem
	jsonWrappedItem
)

// jsonObjectValuesAt은 값이 항목 자신의 id 칸에 있는지(jsonIDPosition)도 넘기고, 최상위 객체에 id 칸이 있었는지 돌려준다.
func jsonObjectValuesAt(body []byte, add func([]byte, jsonIDPosition) bool, cut func([]byte), trackID bool) (rootID bool) {
	type frame struct {
		object, expectKey bool
		role              jsonRole
		// keyPos는 객체의 지금 키 자리, arrayPos는 id 칸 값인 배열의 원소 자리다.
		keyPos, arrayPos jsonIDPosition
	}
	var stack []frame
	valueDone := func() {
		if n := len(stack); n > 0 && stack[n-1].object {
			stack[n-1].expectKey = true
		}
	}
	atID := func() jsonIDPosition {
		if !trackID || len(stack) == 0 {
			return jsonNotID
		}
		p := stack[len(stack)-1]
		if p.object {
			return p.keyPos
		}
		return p.arrayPos
	}
	// childRole은 새로 여는 객체·배열의 역할이다. id 칸 값으로 연 것은 항목 자리를 만들지 않는다.
	childRole := func(open byte, parentPos jsonIDPosition) jsonRole {
		n := len(stack)
		if n == 0 {
			if open == '{' {
				return jsonRootObject
			}
			return jsonRootArray
		}
		if parentPos != jsonNotID {
			return jsonOtherRole
		}
		switch p := stack[n-1].role; {
		case p == jsonRootObject && open == '[':
			return jsonWrapperArray
		case p == jsonRootArray && open == '{':
			return jsonOwnItem
		case p == jsonWrapperArray && open == '{':
			return jsonWrappedItem
		}
		return jsonOtherRole
	}
	limit := min(len(body), MaxObjectValueScanBytes)
	for i := 0; i < limit; {
		switch c := body[i]; {
		case c == '{' || c == '[':
			parentPos := atID()
			role := childRole(c, parentPos)
			valueDone()
			f := frame{object: c == '{', expectKey: c == '{', role: role}
			if c == '[' {
				f.arrayPos = parentPos
			}
			stack = append(stack, f)
			i++
		case c == '}' || c == ']':
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
			i++
		case c == '"':
			end, escaped := i+1, false
			for end < len(body) && body[end] != '"' {
				if body[end] == '\\' {
					escaped = true
					end++
				}
				end++
			}
			if n := len(stack); n > 0 && stack[n-1].object && stack[n-1].expectKey {
				stack[n-1].keyPos = jsonNotID
				if trackID && end < limit && end-i <= MaxObjectValueBytes+1 {
					key := string(body[i+1 : end])
					if escaped {
						var decoded string
						if json.Unmarshal(body[i:end+1], &decoded) == nil {
							key = decoded
						}
					}
					if ownIDField(key) {
						switch stack[n-1].role {
						case jsonRootObject:
							stack[n-1].keyPos, rootID = jsonOwnID, true
						case jsonOwnItem:
							stack[n-1].keyPos = jsonOwnID
						case jsonWrappedItem:
							stack[n-1].keyPos = jsonWrappedID
						}
					}
				}
				stack[n-1].expectKey = false
				i = end + 1
				continue
			}
			idPosition := atID()
			valueDone()
			// The full JSON string is incomplete. Its complete words can still be used,
			// but a word cut by the boundary cannot become an object ID.
			if end >= limit {
				if !escaped {
					prefix := body[i+1 : limit]
					if len(prefix) > 0 && limit < len(body) && objectValueByte(prefix[len(prefix)-1]) && objectValueByte(body[limit]) {
						j := len(prefix) - 1
						for j >= 0 && objectValueByte(prefix[j]) {
							j--
						}
						prefix = prefix[:j+1]
					}
					if cut != nil {
						cut(prefix)
					}
				}
				return
			}
			value := body[i+1 : end]
			if escaped && end < limit {
				var text string
				if json.Unmarshal(body[i:end+1], &text) == nil {
					value = []byte(text)
				}
			}
			if !add(value, idPosition) {
				return
			}
			i = end + 1
		case c == '-' || c >= '0' && c <= '9':
			end := i
			for end < limit && strings.IndexByte("+-.0123456789eE", body[end]) >= 0 {
				end++
			}
			if end == limit && len(body) > limit {
				return // 경계에서 끊긴 수는 전체 표기인지 알 수 없다.
			}
			idPosition := atID()
			valueDone()
			if !add(body[i:end], idPosition) {
				return
			}
			i = end
		case c == 't' || c == 'f' || c == 'n':
			for i < limit && body[i] >= 'a' && body[i] <= 'z' {
				i++
			}
			valueDone()
		default:
			i++
		}
	}
	return rootID
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// requestURLDigest는 실제로 보낸 origin·경로·질의의 SHA-256이다(값 원문은 남기지 않는다). origin이 다르면 경로가 같아도 digest가
// 다르다. 우리 제어 비밀·E③ 표식이 든 URL은 비운다.
func (c *Call) requestURLDigest(u *url.URL) string {
	target := u.EscapedPath()
	if u.RawQuery != "" {
		target += "?" + u.RawQuery
	}
	if !strings.HasPrefix(target, "/") || !c.requestURLUnprotected(u) {
		return ""
	}
	sum := sha256.Sum256([]byte(requestOrigin(u) + target))
	return hex.EncodeToString(sum[:])
}

// requestURLUnprotected는 요청 URL의 경로·질의에 우리 제어 비밀·E③ 표식이 없는지 본다. 질의도 경로처럼 URL 인코딩을 풀어
// 가며 보호 값을 찾는다(#1111 이동찬 P2: `?q=%73ecret…`). 폼 표기의 + 는 공백으로도 본다.
func (c *Call) requestURLUnprotected(u *url.URL) bool {
	if !c.diagnosticPathUnprotected(u.EscapedPath()) || !c.diagnosticPathUnprotected(u.RawQuery) {
		return false
	}
	// 폼의 '+' 표기도 URL 인코딩을 여러 번 푼 매 단계에서 확인한다. 먼저 '+'를 바꾼 뒤 디코딩만 하면
	// %2B 또는 %252B가 뒤늦게 '+'가 되는 경우의 보호 값을 놓친다.
	query := u.RawQuery
	for i := 0; i < 8; i++ {
		form := strings.ReplaceAll(query, "+", " ")
		if string(c.e.RedactRecord([]byte(form))) != form {
			return false
		}
		decoded, err := url.PathUnescape(query)
		if err != nil {
			return false
		}
		if decoded == query {
			return true
		}
		query = decoded
	}
	return false
}

func responseContentType(resp *http.Response) string {
	if resp == nil {
		return ""
	}
	return resp.Header.Get("Content-Type")
}
