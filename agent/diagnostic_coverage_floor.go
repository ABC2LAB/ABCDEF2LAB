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
//   - 깊이 하한(CoverageDepthFloorEnv): ① 같은 객체 조회 자산에 시험 계정 둘 이상, 또는 서로 다른 URL 둘 이상(다른 객체 ID)으로
//     보낸 계정 세션 요청이 있다(한 계정으로 한 객체만 읽고 끝내지 않게). ② 입력이 있는 자산(작업 74 endpointInputs)에 주입을
//     tried로 적었으면 그 자산이 요청을 정상 처리했다는 응답(2xx·3xx·409, 또는 시험 계정 세션에 401·403·404·405)이 하나 이상
//     있다. 정상 대조 없이 오류 응답만 받은 주입 시험은 결과를 견줄 수 없다. 입력을 바꾼 요청인지는 E② 기록에 본문 digest가 없어
//     가르지 못한다(한계).
// 두 하한은 설정으로 따로 끈다(감독 D-49: 미리 돌린 회차에서 걸리면 깊이 하한만 뺀다).

// CoverageObjectSessionFloorEnv는 폭 하한 설정이다. off·0·false·no면 끈다. 비어 있거나 다른 값이면 켠다.
const CoverageObjectSessionFloorEnv = "ARTEX_COVERAGE_OBJECT_SESSION_FLOOR"

// CoverageDepthFloorEnv는 깊이 하한 설정이다. 값 규칙은 폭 하한과 같다.
const CoverageDepthFloorEnv = "ARTEX_COVERAGE_DEPTH_FLOOR"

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
	objectSession, depth bool
}

func coverageFloorsFromEnv() coverageFloors {
	return coverageFloors{objectSession: coverageFloorOn(CoverageObjectSessionFloorEnv), depth: coverageFloorOn(CoverageDepthFloorEnv)}
}

// coverageObjectSessionFloorNote는 폭 하한을 켰을 때 record_coverage 설명에 붙이는 문장이다. 거절을 받기 전에 알게 한다.
const coverageObjectSessionFloorNote = " When this run uses test account sessions, every GET or HEAD endpoint asset that takes an object ID (a path value such as {id}, an object ID in the path, or an ID query or parameter) also needs a diagnostic request sent with a test account session before these goals can be proved."

// coverageDepthFloorNote는 깊이 하한을 켰을 때 record_coverage 설명에 붙이는 문장이다.
const coverageDepthFloorNote = " Each such GET or HEAD object endpoint asset also needs test account requests from two test accounts, or for two different paths (another object ID in the path; requests that differ only in the query count as one)," +
	" and an endpoint asset that takes input with injection recorded as tried needs at least one request the endpoint processed normally to compare against" +
	" (a 2xx, 3xx or 409, or a 401, 403, 404 or 405 to a test account session); error responses alone do not count."

// coverageToolDescriptionFor는 켠 하한을 적은 record_coverage 설명이다.
func coverageToolDescriptionFor(f coverageFloors) string {
	d := coverageToolDescription
	if f.objectSession || f.depth {
		d += coverageObjectSessionFloorNote
	}
	if f.depth {
		d += coverageDepthFloorNote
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
// 모르는) 요청의 계정 판과 비교 경로(질의를 뺀 경로) 모음이다. 질의만 다른 요청(같은 객체의 정렬·필터 등)은 한 경로로 센다
// (동찬 #1330 P2), 인코딩·경로 매개변수만 다른 요청도 한 경로다(objectPathKey). 자산 경로의 고정 조각은 같아야 맞으므로 경로가 다르면 경로의 틀·ID 자리 값이 다르다. 질의로만 객체를 받는
// 자산은 경로가 늘 하나라 계정 둘로만 채운다(질의 속 ID 값은 비교하지 않음).
func objectSessionRequests(ep db.EndpointAsset, sent []E2HTTPSentRequest) (accounts, paths map[string]bool) {
	accounts, paths = map[string]bool{}, map[string]bool{}
	path, ok := endpointMatchPath(ep)
	if !ok {
		return accounts, paths
	}
	for _, s := range sent {
		if s.Account == "" || coverageRejectedStatuses[s.Status] || !endpointSentMatches(ep, path, s) {
			continue
		}
		accounts[s.Account] = true
		paths[objectPathKey(s.Path)] = true
	}
	return accounts, paths
}

// objectPathKey는 같은 객체 경로를 한 값으로 모은다. 조각마다 퍼센트 인코딩을 풀고 ';' 뒤(경로 매개변수)를 뺀다. /api/items/7,
// /api/items/%37, /api/items/7;x=1은 한 객체다(jsang01 #1330 P3, diagnosisPath 정규화와 같은 방향).
func objectPathKey(path string) string {
	segments := strings.Split(path, "/")
	for i, segment := range segments {
		if decoded, err := url.PathUnescape(segment); err == nil {
			segment = decoded
		}
		if cut := strings.IndexByte(segment, ';'); cut >= 0 {
			segment = segment[:cut]
		}
		segments[i] = segment
	}
	return strings.Join(segments, "/")
}

// withMissingKind는 assets의 kind를 빠진 유형으로 더한 목록이다(자산 순서는 endpoints, 유형 순서는 coverageKinds).
func withMissingKind(uncovered []uncoveredEndpoint, endpoints, assets []db.EndpointAsset, kind string) []uncoveredEndpoint {
	if len(assets) == 0 {
		return uncovered
	}
	missing := map[int64]map[string]bool{}
	for _, u := range uncovered {
		missing[u.asset.ID] = map[string]bool{}
		for _, k := range u.missing {
			missing[u.asset.ID][k] = true
		}
	}
	for _, ep := range assets {
		if missing[ep.ID] == nil {
			missing[ep.ID] = map[string]bool{}
		}
		missing[ep.ID][kind] = true
	}
	var out []uncoveredEndpoint
	for _, ep := range endpoints {
		if m := missing[ep.ID]; m != nil {
			u := uncoveredEndpoint{asset: ep}
			for _, k := range coverageKinds {
				if m[k] {
					u.missing = append(u.missing, k)
				}
			}
			out = append(out, u)
		}
	}
	return out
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

// coverageBaselineStatus는 자산이 요청을 정상 처리했다고 보는 응답인지다(깊이 하한 ②). 상태 모름(0)은 그렇다고 친다(§4와
// 같다). 2xx·3xx·409(현재 상태와 부딪힘 = 처리함)는 누구에게든, 401·403·404·405는 시험 계정 세션 요청이거나 이 회차에 세션
// 요청이 없을 때만 친다: 시험 계정에게 끝점이 내린 확정 답이다. 세션 없는 401은 세션 있는 회차에서는 처리 전에 막힌 것이다.
// 형식 거절(400·415·422)과 5xx는 치지 않는다.
func coverageBaselineStatus(s E2HTTPSentRequest, runHasSessions bool) bool {
	switch {
	case s.Status == 0, s.Status >= 200 && s.Status < 400, s.Status == 409:
		return true
	case s.Status == 401, s.Status == 403, s.Status == 404, s.Status == 405:
		return s.Account != "" || !runHasSessions
	}
	return false
}

// injectionBaselined는 자산에 간 요청 가운데 정상 처리 응답이 있는지다.
func injectionBaselined(ep db.EndpointAsset, sent []E2HTTPSentRequest, runHasSessions bool) bool {
	path, ok := endpointMatchPath(ep)
	if !ok {
		return false
	}
	for _, s := range sent {
		if endpointSentMatches(ep, path, s) && coverageBaselineStatus(s, runHasSessions) {
			return true
		}
	}
	return false
}

// coverageFloorGaps는 하한을 채우지 못한 자산 목록이다.
type coverageFloorGaps struct {
	// objectNoSession은 객체 ID를 받는데 시험 계정 세션 요청이 닿지 않은 자산이다(폭 하한).
	objectNoSession []db.EndpointAsset
	// objectSingleProbe는 객체 ID를 받는데 계정 하나·경로 하나로만 요청한 자산이다(깊이 하한 ①). 폭 하한을 켰으면 세션 요청이
	// 없는 자산은 폭 목록에만 있다.
	objectSingleProbe []db.EndpointAsset
	// injectionNoBaseline은 입력이 있고 주입을 tried로 적었는데 정상 처리 응답이 없는 자산이다(깊이 하한 ②).
	injectionNoBaseline []db.EndpointAsset
	// injectionWithdrawn은 ②에 걸릴 자산 가운데 주입의 마지막 기록이 untested인 것이다. 시도함은 기록 전체의 합이라 뒤
	// untested로 지워지지 않으므로(§4), ② 목록에서 빼고 목표 확인이 주입을 빠진 유형으로 더한다(동찬·jsang01 #1330 P2, 감독
	// (가)). 대조를 받은 자산은 뒤 기록이 untested여도 그대로 둔다(다른 의도의 'untested'가 앞 시험을 지우지 않게).
	injectionWithdrawn []db.EndpointAsset
}

func (g coverageFloorGaps) empty() bool {
	return len(g.objectNoSession) == 0 && len(g.objectSingleProbe) == 0 && len(g.injectionNoBaseline) == 0
}

// coverageFloorCheck는 켠 하한을 본다. 자산 순서는 endpoints 순서다. byID는 자산별 기록 합(주입 시도함을 본다)이다.
func coverageFloorCheck(f coverageFloors, endpoints []db.EndpointAsset, sent []E2HTTPSentRequest, byID map[int64]*endpointCoverage) coverageFloorGaps {
	var g coverageFloorGaps
	sessions := sentWithSession(sent)
	for _, ep := range endpoints {
		if sessions && (f.objectSession || f.depth) && coverageReadMethod(ep.Method) && endpointObjectInput(ep) {
			accounts, paths := objectSessionRequests(ep, sent)
			switch {
			case len(accounts) == 0 && f.objectSession:
				g.objectNoSession = append(g.objectNoSession, ep)
			case f.depth && len(accounts) < 2 && len(paths) < 2:
				g.objectSingleProbe = append(g.objectSingleProbe, ep)
			}
		}
		if f.depth {
			if c := byID[ep.ID]; c != nil && c.triedKinds[coverageInputKind] && len(endpointInputs(ep)) > 0 && !injectionBaselined(ep, sent, sessions) {
				if c.injectionUntestedLast {
					g.injectionWithdrawn = append(g.injectionWithdrawn, ep)
				} else {
					g.injectionNoBaseline = append(g.injectionNoBaseline, ep)
				}
			}
		}
	}
	return g
}

// writeSignature는 같은 거절 셈에 하한 목록을 넣는다(전체, 앞 10개로 자르지 않음).
func (g coverageFloorGaps) writeSignature(sig hash.Hash) {
	for _, list := range []struct {
		name   string
		assets []db.EndpointAsset
	}{{"object_no_session", g.objectNoSession}, {"object_single_probe", g.objectSingleProbe}, {"injection_no_baseline", g.injectionNoBaseline}} {
		fmt.Fprintf(sig, "|%s=", list.name)
		for _, ep := range list.assets {
			fmt.Fprintf(sig, "%d;", ep.ID)
		}
	}
}

// writeRefusal은 거절 글에 하한 목록을 붙인다.
func (g coverageFloorGaps) writeRefusal(b *strings.Builder) {
	if len(g.objectNoSession) > 0 {
		fmt.Fprintf(b, "%d GET or HEAD endpoint assets take an object ID (a path value such as {id}, an object ID in the path, or an ID query or parameter), but this run has no diagnostic request to them sent with a test account session:", len(g.objectNoSession))
		writeAssetList(b, g.objectNoSession)
		b.WriteString(" Request each one as a test account, with object IDs that account or another test account received. ")
	}
	if len(g.objectSingleProbe) > 0 {
		fmt.Fprintf(b, "%d GET or HEAD endpoint assets take an object ID, but this run requested each of them with at most one test account for one path (requests that differ only in the query are one path):", len(g.objectSingleProbe))
		writeAssetList(b, g.objectSingleProbe)
		b.WriteString(" Request each one again as another test account for the same object, or, when the object ID is in the path, for another object ID in the path (one that another test account received). ")
	}
	if len(g.injectionNoBaseline) > 0 {
		fmt.Fprintf(b, "%d endpoint assets that take input have injection recorded as tried, but no diagnostic request to them in this run got a response showing the endpoint processed it (a 2xx, 3xx or 409, or a 401, 403, 404 or 405 to a test account session), so the injection results have nothing to compare against:", len(g.injectionNoBaseline))
		writeAssetList(b, g.injectionNoBaseline)
		b.WriteString(" Send a request each endpoint processes normally (valid values, as a test account) as the baseline, or, if none can be processed normally, record injection as untested on them (it is then listed as a missing kind). ")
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
