package agent

import (
	"fmt"
	"hash"
	"net/url"
	"os"
	"regexp"
	"strings"

	"github.com/Autumn-27/artex/db"
)

// 시험 범위 하한(D11, 2026-12-12, 감독 D-46·최민준 결정). 같은 커밋 crAPI 세 회차의 후보 수가 10·5·7로 갈렸다. 세 회차 모두
// 목표 넷이 met으로 스스로 끝났고, 1·3회차는 탐색 폭(경로 틀 10개)이 같았는데 같은 끝점을 얼마나 깊게 시험했는지에서 갈렸다
// (3회차는 서비스 요청 객체 경로를 세션 없이만 보냈고, 쿠폰 확인 주입 시험은 정상 처리 응답 없이 오류만 받고 '시도함'으로 닫혔다).
// 그래서 시험 범위 목표(그 밖 유형·세션·설정)를 닫기 전에 두 하한을 더 본다. 둘 다 시험 범위 목표 확인(coverageGoalCheck)에
// 붙어서 거절·같은 거절 셈·미결 닫기(coverage_record_incomplete)·거절 깨움을 그대로 쓴다. 대상 이름·경로나 정답지는 쓰지 않는다.
//   - 폭 하한(CoverageObjectSessionFloorEnv): 객체 ID를 받는 조회(GET·HEAD, 메서드 없는 자산 포함) 끝점 자산마다 이 회차 시험
//     계정 세션으로 보내 형식 거절이 아닌 응답을 받은 진단 요청이 있다. 쓰기 메서드 자산은 보지 않는다: 회차의 쓰기 승인 범위가
//     E②에서 막으면 채울 수 없는 하한이 되어 목표가 미결로만 닫힌다. 이 회차에 시험 계정 세션 요청이 하나도 없으면(계정 없는
//     대상) 보지 않는다.
// 설정으로 따로 끈다(감독 D-49: 미리 돌린 회차에서 걸리면 깊이 하한만 뺀다).

// CoverageObjectSessionFloorEnv는 폭 하한 설정이다. off·0·false·no면 끈다. 비어 있거나 다른 값이면 켠다.
const CoverageObjectSessionFloorEnv = "ARTEX_COVERAGE_OBJECT_SESSION_FLOOR"

// coverageFloorOn은 하한 설정 값이 켬인지다. 확인할 때마다 읽어서 서버를 다시 띄우지 않아도 다음 확인부터 바뀐다.
func coverageFloorOn(name string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(name))) {
	case "off", "0", "false", "no":
		return false
	}
	return true
}

// coverageFloors는 이번 확인에 켠 하한이다.
type coverageFloors struct {
	objectSession bool
}

func coverageFloorsFromEnv() coverageFloors {
	return coverageFloors{objectSession: coverageFloorOn(CoverageObjectSessionFloorEnv)}
}

// coverageObjectSessionFloorNote는 폭 하한을 켰을 때 record_coverage 설명에 붙이는 문장이다. 거절을 받기 전에 알게 한다.
const coverageObjectSessionFloorNote = " When this run uses test account sessions, every GET or HEAD endpoint asset that takes an object ID (a path value such as {id}, an object ID in the path, or an ID query or parameter) also needs a diagnostic request sent with a test account session before these goals can be proved."

// coverageToolDescriptionFor는 켠 하한을 적은 record_coverage 설명이다.
func coverageToolDescriptionFor(f coverageFloors) string {
	d := coverageToolDescription
	if f.objectSession {
		d += coverageObjectSessionFloorNote
	}
	return d
}

// coverageIDParamName은 객체 ID로 보는 질의·경로 파라미터 이름이다: id·uuid·guid 자체, 또는 _id·-id 같은 꼬리, 또는 orderId처럼
// 낙타 표기 꼬리. 대상과 무관한 이름 모양만 본다.
var coverageIDParamName = regexp.MustCompile(`^(?i:id|uuid|guid)$|[_-](?i:id|uuid|guid)$|[a-z0-9](?:Id|ID|Uuid|UUID|Guid|GUID)$`)

// endpointObjectInput은 자산이 객체 ID를 받는지다: 경로 틀 조각({id}·:id), 객체 ID 모양 경로 조각(숫자·UUID·긴 16진수·이메일),
// 객체 ID 이름의 URL 질의, 객체 ID 이름의 경로·질의 파라미터.
func endpointObjectInput(ep db.EndpointAsset) bool {
	u, err := url.Parse(ep.URL)
	if err != nil {
		return false
	}
	for _, segment := range strings.Split(u.EscapedPath(), "/") {
		if segment != "" && (coverageTemplateSegment(segment) || coverageIDSegment(segment)) {
			return true
		}
	}
	if q, err := url.ParseQuery(u.RawQuery); err == nil {
		for name := range q {
			if coverageIDParamName.MatchString(name) {
				return true
			}
		}
	}
	for _, p := range ep.Params {
		if (p.Location == "path" || p.Location == "query") && coverageIDParamName.MatchString(p.Name) {
			return true
		}
	}
	return false
}

// coverageReadMethod는 하한이 보는 조회 메서드인지다(메서드 없는 자산은 어느 메서드 요청이든 맞으므로 넣는다).
func coverageReadMethod(method string) bool {
	switch strings.ToUpper(method) {
	case "", "GET", "HEAD":
		return true
	}
	return false
}

// endpointSentMatches는 이 회차 E② 전송 요청이 자산에 간 것인지다(endpointReachOf와 같은 메서드·경로 규칙).
func endpointSentMatches(ep db.EndpointAsset, path string, s E2HTTPSentRequest) bool {
	if ep.Method != "" && !strings.EqualFold(ep.Method, s.Method) {
		return false
	}
	return coveragePathMatches(path, s.Path)
}

// endpointMatchPath는 자산의 비교용 경로다. URL을 읽지 못하면 false다.
func endpointMatchPath(ep db.EndpointAsset) (string, bool) {
	u, err := url.Parse(ep.URL)
	if err != nil {
		return "", false
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	return path, true
}

// objectSessionRequests는 자산에 간 요청 가운데 시험 계정 세션으로 보내 형식 거절(400·415·422)이 아닌 응답을 받은(또는 응답을
// 모르는) 요청의 계정 판과 URL digest 모음이다.
func objectSessionRequests(ep db.EndpointAsset, sent []E2HTTPSentRequest) (accounts, urls map[string]bool) {
	accounts, urls = map[string]bool{}, map[string]bool{}
	path, ok := endpointMatchPath(ep)
	if !ok {
		return accounts, urls
	}
	for _, s := range sent {
		if s.Account == "" || coverageRejectedStatuses[s.Status] || !endpointSentMatches(ep, path, s) {
			continue
		}
		accounts[s.Account] = true
		if s.URLDigest != "" {
			urls[s.URLDigest] = true
		}
	}
	return accounts, urls
}

// sentWithSession은 이 회차에 시험 계정 세션으로 보낸 진단 요청이 하나라도 있는지다. 없으면(계정 없는 회차) 객체 하한은 볼
// 수 없어 건너뛴다.
func sentWithSession(sent []E2HTTPSentRequest) bool {
	for _, s := range sent {
		if s.Account != "" {
			return true
		}
	}
	return false
}

// coverageFloorGaps는 하한을 채우지 못한 자산 목록이다.
type coverageFloorGaps struct {
	// objectNoSession은 객체 ID를 받는데 시험 계정 세션 요청이 닿지 않은 자산이다(폭 하한).
	objectNoSession []db.EndpointAsset
}

func (g coverageFloorGaps) empty() bool {
	return len(g.objectNoSession) == 0
}

// coverageFloorCheck는 켠 하한을 본다. 자산 순서는 endpoints 순서다.
func coverageFloorCheck(f coverageFloors, endpoints []db.EndpointAsset, sent []E2HTTPSentRequest) coverageFloorGaps {
	var g coverageFloorGaps
	if f.objectSession && sentWithSession(sent) {
		for _, ep := range endpoints {
			if !coverageReadMethod(ep.Method) || !endpointObjectInput(ep) {
				continue
			}
			if accounts, _ := objectSessionRequests(ep, sent); len(accounts) == 0 {
				g.objectNoSession = append(g.objectNoSession, ep)
			}
		}
	}
	return g
}

// writeSignature는 같은 거절 셈에 하한 목록을 넣는다(전체, 앞 10개로 자르지 않음).
func (g coverageFloorGaps) writeSignature(sig hash.Hash) {
	sig.Write([]byte("|object_no_session="))
	for _, ep := range g.objectNoSession {
		fmt.Fprintf(sig, "%d;", ep.ID)
	}
}

// writeRefusal은 거절 글에 하한 목록을 붙인다.
func (g coverageFloorGaps) writeRefusal(b *strings.Builder) {
	if len(g.objectNoSession) > 0 {
		fmt.Fprintf(b, "%d GET or HEAD endpoint assets take an object ID (a path value such as {id}, an object ID in the path, or an ID query or parameter), but this run has no diagnostic request to them sent with a test account session:", len(g.objectNoSession))
		writeAssetList(b, g.objectNoSession)
		b.WriteString(" Request each one as a test account, with object IDs that account or another test account received. ")
	}
}

// writeAssetList는 자산을 앞 coverageRefusalListed개까지 적는다.
func writeAssetList(b *strings.Builder, assets []db.EndpointAsset) {
	for i, ep := range assets {
		if i == coverageRefusalListed {
			fmt.Fprintf(b, " and %d more", len(assets)-i)
			break
		}
		fmt.Fprintf(b, " asset %d %s;", ep.ID, endpointLabel(ep))
	}
}

// gapSurfaces는 미결 기록에 남길 자산 목록(상한까지)과 전체 수다.
func gapSurfaces(assets []db.EndpointAsset) ([]CoverageGapSurface, int) {
	var out []CoverageGapSurface
	for _, ep := range assets[:min(len(assets), coverageGapRecordLimit)] {
		out = append(out, CoverageGapSurface{AssetID: ep.ID, Method: ep.Method, Path: endpointPath(ep)})
	}
	return out, len(assets)
}
