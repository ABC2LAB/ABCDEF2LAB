package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"sort"
	"strings"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/diagnosisflow"
)

// 발견한 경로에 아직 안 보낸 승인 메서드(B 12번, 2026-12-09). 진단 Planner의 graph_overview에 method_gaps 블록으로 싣는다.
// 모델이 같은 경로의 다른 메서드(POST로만 본 경로의 GET 목록 조회, GET으로만 본 객체의 PUT·PATCH 수정)를 시도하게 하려는
// 정보다. 허용은 여전히 E②가 요청마다 판정한다. Worker 목표 문장은 건드리지 않는다.

// E2HTTPMethodSuggestions는 경로 하나에 진단 Planner에게 알려 줄 승인 메서드다. 서버가 회차의 흐름 통제
// (diagnosisflow.Controller.SuggestedMethods)를 넘긴다. 모델 입력에서 받지 않는다.
type E2HTTPMethodSuggestions func(path string) []string

type e2HTTPMethodSuggestionsKey struct{}

// WithE2HTTPMethodSuggestions는 진단 Planner 문맥에 메서드 제안 함수를 싣는다.
func WithE2HTTPMethodSuggestions(ctx context.Context, suggest E2HTTPMethodSuggestions) context.Context {
	return context.WithValue(ctx, e2HTTPMethodSuggestionsKey{}, suggest)
}

// E2HTTPMethodSuggestionsFrom은 진단 Planner 문맥의 메서드 제안 함수다. 없으면 nil이다(method_gaps 블록을 싣지 않는다).
func E2HTTPMethodSuggestionsFrom(ctx context.Context) E2HTTPMethodSuggestions {
	suggest, _ := ctx.Value(e2HTTPMethodSuggestionsKey{}).(E2HTTPMethodSuggestions)
	return suggest
}

// methodGapsMaxPaths는 method_gaps 블록의 경로 행 상한이다. 계획 라운드마다 실리므로 큰 대상에서 프롬프트를 키우지 않게 한다.
const methodGapsMaxPaths = 40
const methodGapsMaxBytes = 12 << 10

const methodGapsNote = "Approved methods not yet sent in this run on paths discovered for this task, other than the methods each path was discovered with. " +
	"A different method on a known path can expose hidden functions (a list read on a path seen only with POST, an update on an object seen only with GET). " +
	"E2 still decides every request: being listed does not make a request approved or safe. Never resend a request whose result is unknown."

// methodGapPath는 method_gaps 블록의 경로 행이다. path는 객체 ID 조각을 자리 표시로 바꾼 틀이다.
type methodGapPath struct {
	Path       string   `json:"path"`
	Discovered []string `json:"discovered"`
	Sent       []string `json:"sent,omitempty"`
	Untried    []string `json:"untried"`
}

// methodGapsBlock은 graph_overview에 싣는 method_gaps 블록이다. 제안 함수나 송신 기록 함수가 문맥에 없으면(진단 Planner가
// 아니면) 블록도 없다. 사용자 승인 모드는 제안 메서드가 없어 행이 없고 블록도 없다. 송신 기록이나 endpoint 자산을 읽지 못하면
// err를 돌려 빠진 칸으로 표시한다(다 시도한 것처럼 보이지 않게).
func (t *ToolSet) methodGapsBlock(ctx context.Context) (map[string]any, error) {
	suggest := E2HTTPMethodSuggestionsFrom(ctx)
	read := E2HTTPSentRequestsFrom(ctx)
	if suggest == nil || read == nil || t.as == nil || t.taskID <= 0 {
		return nil, nil
	}
	sent, ok := read()
	if !ok {
		return nil, errors.New("sent_requests_unreadable")
	}
	endpoints, truncated, err := t.as.TaskEndpointAssets(t.taskID, coverageMaxEndpoints)
	if err != nil {
		return nil, err
	}
	rows, omitted := methodGaps(endpoints, sent, suggest)
	if len(rows) == 0 && !truncated {
		return nil, nil
	}
	return boundedMethodGapsBlock(rows, omitted, truncated), nil
}

// 행 수와 별개로 전체 JSON 바이트도 제한한다. 긴 대상 경로 하나가 계획 입력을 크게 만들면
// 그 행을 빼고 omitted에 남긴다. 전부 빠져도 omitted를 담은 블록은 싣는다.
func boundedMethodGapsBlock(rows []methodGapPath, omitted int, truncated bool) map[string]any {
	if rows == nil {
		rows = []methodGapPath{}
	}
	block := map[string]any{"paths": rows, "note": methodGapsNote}
	if truncated {
		block["endpoints_truncated"] = true
		block["note"] = methodGapsNote + " The endpoint inventory is truncated; an empty paths list does not prove that no gaps remain."
	}
	for {
		if omitted > 0 {
			block["omitted"] = omitted
		}
		raw, _ := json.Marshal(block)
		if len(raw) <= methodGapsMaxBytes || len(rows) == 0 {
			return block
		}
		rows = rows[:len(rows)-1]
		omitted++
		block["paths"] = rows
	}
}

// methodGaps는 endpoint 자산을 경로 틀로 묶고, 틀마다 제안 메서드에서 발견한 메서드와 이 회차에 보낸 메서드를 뺀 나머지를
// 고른다. 남는 메서드가 없는 틀은 싣지 않는다. 쓰기 메서드로만 발견한 틀(읽기 회차의 GET 제안)을 먼저, 그다음 틀 순서로
// 싣고 상한을 넘으면 넘은 수를 돌려준다.
func methodGaps(endpoints []db.EndpointAsset, sent []E2HTTPSentRequest, suggest E2HTTPMethodSuggestions) ([]methodGapPath, int) {
	type group struct {
		template, sample string
		paths            []string
		discovered       []string
	}
	groups := map[string]*group{}
	// 명시적 이름 틀과 같은 깊이의 정적 형제 경로는 별도 기능일 수 있다. 발견 메서드가
	// 틀과 다르면 구체 경로를 이 틀에 묶지 않고, 그 경로의 송신도 틀의 송신으로 세지 않는다.
	var explicitTemplates []string
	explicitMethods := map[string][]string{}
	concreteMethods := map[string][]string{}
	for _, ep := range endpoints {
		path := endpointPath(ep)
		if methodGapTemplated(path) {
			if !slices.Contains(explicitTemplates, path) {
				explicitTemplates = append(explicitTemplates, path)
			}
			if ep.Method != "" && !slices.Contains(explicitMethods[path], ep.Method) {
				explicitMethods[path] = append(explicitMethods[path], ep.Method)
			}
		} else if ep.Method != "" && !slices.Contains(concreteMethods[path], ep.Method) {
			concreteMethods[path] = append(concreteMethods[path], ep.Method)
		}
	}
	sort.Strings(explicitTemplates)
	ambiguousNames := map[string]bool{}
	for _, candidate := range explicitTemplates {
		if !methodGapNameTemplate(candidate) {
			continue
		}
		for path, methods := range concreteMethods {
			if methodGapSentMatches(candidate, []string{candidate}, path) && methodGapStaticSibling(explicitMethods[candidate], methods) {
				ambiguousNames[candidate] = true
				break
			}
		}
	}
	for _, ep := range endpoints {
		path := endpointPath(ep)
		if !strings.HasPrefix(path, "/") {
			continue // URL을 읽지 못한 자산
		}
		template := diagnosisflow.PathTemplate(path)
		if !methodGapTemplated(path) {
			matched := ""
			for _, candidate := range explicitTemplates {
				if ambiguousNames[candidate] {
					continue
				}
				if methodGapSentMatches(candidate, []string{candidate}, path) {
					if matched != "" {
						matched = "" // 모호한 틀에는 묶지 않는다.
						break
					}
					matched = candidate
				}
			}
			if matched != "" {
				template = diagnosisflow.PathTemplate(matched)
			}
		}
		g := groups[template]
		if g == nil {
			g = &group{template: template, sample: path}
			groups[template] = g
		}
		// 틀 조각({id}, :id)이 없는 실제 경로를 제안 판정의 표본으로 쓴다.
		if methodGapTemplated(g.sample) && !methodGapTemplated(path) {
			g.sample = path
		}
		g.paths = append(g.paths, path)
		if ep.Method != "" && !slices.Contains(g.discovered, ep.Method) {
			g.discovered = append(g.discovered, ep.Method)
		}
	}
	var rows []methodGapPath
	for _, g := range groups {
		var sentMethods []string
		for _, s := range sent {
			method := strings.ToUpper(s.Method)
			if s.Path == "" || slices.Contains(sentMethods, method) {
				continue
			}
			if len(explicitMethods[g.template]) > 0 && methodGapNameTemplate(g.template) &&
				methodGapStaticSibling(explicitMethods[g.template], concreteMethods[s.Path]) {
				continue
			}
			if methodGapSentMatches(g.template, g.paths, s.Path) {
				sentMethods = append(sentMethods, method)
			}
		}
		var untried []string
		for _, m := range suggest(g.sample) {
			if !slices.Contains(g.discovered, m) && !slices.Contains(sentMethods, m) {
				untried = append(untried, m)
			}
		}
		if len(untried) == 0 {
			continue
		}
		sort.Strings(g.discovered)
		sort.Strings(sentMethods)
		rows = append(rows, methodGapPath{Path: g.template, Discovered: g.discovered, Sent: sentMethods, Untried: untried})
	}
	sort.Slice(rows, func(i, j int) bool {
		wi, wj := methodGapWriteOnly(rows[i].Discovered), methodGapWriteOnly(rows[j].Discovered)
		if wi != wj {
			return wi
		}
		return rows[i].Path < rows[j].Path
	})
	if len(rows) > methodGapsMaxPaths {
		return rows[:methodGapsMaxPaths], len(rows) - methodGapsMaxPaths
	}
	return rows, 0
}

// methodGapWriteOnly는 발견한 메서드가 있고 모두 쓰기 메서드인지다(읽기 회차에서 GET 제안이 새 정보인 경로).
func methodGapWriteOnly(discovered []string) bool {
	return len(discovered) > 0 && !slices.Contains(discovered, "GET") && !slices.Contains(discovered, "HEAD")
}

func methodGapTemplated(path string) bool {
	return slices.ContainsFunc(strings.Split(path, "/"), coverageTemplateSegment)
}

func methodGapNameTemplate(path string) bool {
	for _, segment := range strings.Split(path, "/") {
		if coverageTemplateSegment(segment) && !methodGapIDPlaceholder(segment) {
			return true
		}
	}
	return false
}

func methodGapStaticSibling(templateMethods, concreteMethods []string) bool {
	for _, method := range concreteMethods {
		if !slices.Contains(templateMethods, method) {
			return true
		}
	}
	return false
}

// 범위 기록의 coveragePathMatches는 숫자와 UUID도 같은 ID로 보고, {id}는 아무 문자열과 맞춘다.
// method_gaps에서는 다른 기능 경로의 송신이 제안을 지우지 않게 같은 ID 종류를 요구한다.
// ID류 명시적 틀({id}, :userId)은 실제 ID 모양 값과만, 이름·슬러그 틀({username})은
// 빈 값이 아닌 어떤 경로 조각과도 맞춘다.
func methodGapSentMatches(template string, paths []string, sentPath string) bool {
	if diagnosisflow.PathTemplate(sentPath) == template {
		return true
	}
	sentSegments := strings.Split(sentPath, "/")
	for _, assetPath := range paths {
		if !methodGapTemplated(assetPath) || !coveragePathMatches(assetPath, sentPath) {
			continue
		}
		assetSegments := strings.Split(assetPath, "/")
		matches := true
		for i, segment := range assetSegments {
			value := sentSegments[i]
			if coverageTemplateSegment(segment) {
				decoded := value
				if unescaped, err := url.PathUnescape(value); err == nil {
					decoded = unescaped
				}
				if methodGapIDPlaceholder(segment) && diagnosisflow.PathTemplate("/"+decoded) == "/"+decoded {
					matches = false
					break
				}
			} else if diagnosisflow.PathTemplate("/"+segment) != diagnosisflow.PathTemplate("/"+value) {
				matches = false
				break
			}
		}
		if matches {
			return true
		}
	}
	return false
}

// methodGapIDPlaceholder는 ID 모양만 허용할 명시적 틀이다. 이름·슬러그 틀은 일반 문자열도 받는다.
func methodGapIDPlaceholder(segment string) bool {
	if decoded, err := url.PathUnescape(segment); err == nil {
		segment = decoded
	}
	segment = strings.TrimPrefix(segment, ":")
	segment = strings.TrimSuffix(strings.TrimPrefix(segment, "{"), "}")
	name := strings.ToLower(segment)
	return name == "id" || name == "uuid" || strings.HasSuffix(name, "id")
}
