package diagnosisflow

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"
)

// 경로 틀(작업 74). 탐색 모델이 API 문서·스크립트에서 읽은 경로 틀(/users/{name}, /orders/:id)은 값이 들어가는 경로 조각을
// 알려 준다. 구체 경로만 받던 때(2026-12-10 4차 체인)는 틀 보고 45건이 형식 오류로 버려져, 진단 모델이 /users/v1/<이름> 같은
// 끝점을 "입력 없는 조회"로 보고 주입 시험을 해당 없음으로 닫았다(3차에는 같은 경로 주입으로 후보가 나왔다). 경로 값은 질의·본문
// 칸처럼 서버가 처리하는 입력이다.
//
// 틀은 요청을 보낼 주소가 아니다. 그래서 끝점 목록(Snapshot.Endpoints: 선택·변경 분류·E② 판정의 입력)에는 넣지 않고 보호
// 발견 목록(DiscoveryInventory)에 추정 근거로만 둔다. 자동 모드 진단에서 모델 끝점 행과 시험 범위 자산으로만 보인다. 틀을 따라
// 만든 실제 요청은 다른 요청처럼 E②가 정한다.

// pathTemplateProbe는 틀의 값 조각 자리에 넣어 리터럴 조각의 형식·범위를 검사하는 값이다. 요청에는 쓰지 않는다.
const pathTemplateProbe = "x"

var (
	// OpenAPI·URI 템플릿 모양 {name}
	braceTemplateParam = regexp.MustCompile(`^\{([A-Za-z_][A-Za-z0-9_.-]{0,63})\}$`)
	// Express·Rails 모양 :name
	colonTemplateParam = regexp.MustCompile(`^:([A-Za-z_][A-Za-z0-9_]{0,63})$`)
	// Flask·Werkzeug 모양 <name>, <converter:name>
	angleTemplateParam = regexp.MustCompile(`^<(?:[A-Za-z]{1,16}:)?([A-Za-z_][A-Za-z0-9_]{0,63})>$`)
)

// pathTemplateParam은 조각이 값 자리 표시면 그 이름을 돌려준다.
func pathTemplateParam(segment string) (string, bool) {
	for _, re := range []*regexp.Regexp{braceTemplateParam, colonTemplateParam, angleTemplateParam} {
		if m := re.FindStringSubmatch(segment); m != nil {
			return m[1], true
		}
	}
	return "", false
}

// pathHasTemplateSyntax는 경로에 틀 표기로 보이는 조각이 있는지다. 있으면 구체 경로 검사가 아니라 틀 검사를 받는다(틀 모양이
// 아니면 거기서 버린다).
func pathHasTemplateSyntax(path string) bool {
	for _, segment := range strings.Split(path, "/") {
		if strings.HasPrefix(segment, ":") || strings.ContainsAny(segment, "{}<>") {
			return true
		}
	}
	return false
}

// parsePathTemplate은 틀을 정규형({name})과 검사용 경로(값 자리에 pathTemplateProbe)로 바꾼다. 값 자리가 하나도 없거나,
// 리터럴 조각에 틀 표기 글자가 섞였거나, 경로 모양이 아니면 ok가 거짓이다. 리터럴 조각의 인코딩·점 조각은 호출한 쪽이
// 검사용 경로로 다시 본다(resolve).
func parsePathTemplate(path string) (canonical, probe string, ok bool) {
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") || strings.ContainsAny(path, "?#") || len(path) > maxPathBytes {
		return "", "", false
	}
	segments := strings.Split(path, "/")
	canon := make([]string, len(segments))
	probes := make([]string, len(segments))
	params := 0
	for i, segment := range segments {
		if name, isParam := pathTemplateParam(segment); isParam {
			canon[i] = "{" + name + "}"
			probes[i] = pathTemplateProbe
			params++
			continue
		}
		if strings.HasPrefix(segment, ":") || strings.ContainsAny(segment, "{}<>") {
			return "", "", false
		}
		canon[i] = segment
		probes[i] = segment
	}
	if params == 0 {
		return "", "", false
	}
	return strings.Join(canon, "/"), strings.Join(probes, "/"), true
}

// canonicalPathTemplate은 저장된 경로가 정규형 틀인지다(발견 목록에는 구체 경로도 있다).
func canonicalPathTemplate(path string) bool {
	canonical, _, ok := parsePathTemplate(path)
	return ok && canonical == path && strings.Contains(path, "{")
}

// 보호 발견 목록에서 경로 틀이 쓸 수 있는 몫(#1303 감독 리뷰 P3). 틀과 탐색 경계의 관찰(observed)은 같은 목록(수·바이트 상한)을
// 쓴다. 문서·스크립트에 틀이 많은 대상에서 틀 보고가 먼저 오면 뒤에 오는 관찰이 상한에 밀려 빠지고 탐색이 부분으로 끝난다. 관찰은
// 진단 끝점과 증거의 근거라 틀보다 먼저 지킨다. 그래서 틀은 수·바이트 모두 목록의 4분의 1까지만 쓰고, 나머지 4분의 3은
// 관찰·구체 추정 근거 몫으로 남긴다. 12/10 4차 체인의 틀 보고(crAPI 38건, 그때 버려짐)와 그 회차 보호 목록(최대 130칸)은 이 몫과
// 남는 몫 안에 함께 든다.
const (
	maxPathTemplateInventory      = maxDiscoveryInventory / 4
	maxPathTemplateInventoryBytes = maxDiscoveryInventoryBytes / 4
)

// inventoryPathTemplate은 보호 목록 근거가 경로 틀인지다. 틀은 탐색 모델의 추정 보고로만 들어온다(reportPathTemplateLocked).
func inventoryPathTemplate(e DiscoveryEvidence) bool {
	return e.Confidence == "inferred" && canonicalPathTemplate(e.Path)
}

// pathTemplateShareFits는 목록의 경로 틀 근거가 틀 몫(수·바이트) 안인지다.
func pathTemplateShareFits(entries []DiscoveryEvidence) bool {
	var templates []DiscoveryEvidence
	for _, e := range entries {
		if inventoryPathTemplate(e) {
			templates = append(templates, e)
		}
	}
	if len(templates) > maxPathTemplateInventory {
		return false
	}
	raw, err := json.Marshal(templates)
	return err == nil && len(raw) <= maxPathTemplateInventoryBytes
}

// reportPathTemplateLocked는 틀 발견 하나를 검사해 보호 발견 목록에 넣는다. 끝점은 만들지 않는다.
func (c *Controller) reportPathTemplateLocked(item Discovery, method, source string, query, body []string, contentType string) discoveryResult {
	canonical, probe, ok := parsePathTemplate(item.Path)
	if !ok {
		return discoveryRejected
	}
	// 리터럴 조각은 구체 경로와 같은 규칙(인코딩·점 조각 없음)이고 승인 범위 안이어야 한다.
	if resolved, ok := c.resolve(probe, "/"); !ok || resolved != probe {
		return discoveryRejected
	}
	if in, _ := c.endpointScope(method, probe, discoveryKind, source); !in {
		return discoveryRejected
	}
	if !c.inventoryLocked(DiscoveryEvidence{Method: method, Path: canonical, Kind: discoveryKind, Source: source, Confidence: "inferred", InScope: true, Transport: item.Transport, QueryKeys: query, BodyKeys: body, ContentType: contentType}) {
		return discoveryOmitted
	}
	return discoveryStored
}

// pathTemplateRow는 진단에 쓸 틀 하나다(같은 메서드·틀의 보고를 합친 것).
type pathTemplateRow struct {
	Method, Path        string
	QueryKeys, BodyKeys []string
	ContentType         string
}

// diagnosisPathTemplatesLocked는 자동 모드 진단에서 모델과 시험 범위에 보일 틀이다. 수동 모드는 선택한 끝점만 시험하므로(이름
// 조각이 다른 경로는 선택 밖) 틀을 주지 않는다. HTTP 송신이 아닌 틀은 E②가 다루지 않아 뺀다. 메서드·경로 순서로 돌려준다.
func (c *Controller) diagnosisPathTemplatesLocked() []pathTemplateRow {
	if c.binding.Mode != Auto || c.record.Snapshot.Stage != "diagnosing" {
		return nil
	}
	byKey := map[string]*pathTemplateRow{}
	var keys []string
	for _, fact := range c.record.DiscoveryInventory {
		if !inventoryPathTemplate(fact) || !fact.InScope || fact.Kind != discoveryKind || fact.Transport != "" && fact.Transport != "http" {
			continue
		}
		key := fact.Method + " " + fact.Path
		row := byKey[key]
		if row == nil {
			row = &pathTemplateRow{Method: fact.Method, Path: fact.Path}
			byKey[key] = row
			keys = append(keys, key)
		}
		row.QueryKeys = mergeDiscoveryKeys(row.QueryKeys, fact.QueryKeys)
		row.BodyKeys = mergeDiscoveryKeys(row.BodyKeys, fact.BodyKeys)
		if row.ContentType == "" {
			row.ContentType = fact.ContentType
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := byKey[keys[i]], byKey[keys[j]]
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		return a.Method < b.Method
	})
	out := make([]pathTemplateRow, 0, len(keys))
	for _, key := range keys {
		out = append(out, *byKey[key])
	}
	return out
}

// pathTemplateParamNames는 정규형 틀의 값 조각 이름이다.
func pathTemplateParamNames(path string) []string {
	var names []string
	for _, segment := range strings.Split(path, "/") {
		if name, ok := pathTemplateParam(segment); ok {
			names = append(names, name)
		}
	}
	return names
}
