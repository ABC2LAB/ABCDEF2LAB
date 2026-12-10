package diagnosisflow

import (
	"path"
	"strings"
)

// CoverageEndpoint는 진단 시험 범위(그 밖 유형 목표가 확인하는 작업의 endpoint 자산)에 올릴 고른 끝점이다. 경로와 요청 모양의
// 이름만 있고 값은 없다. URL은 승인 origin과 끝점 경로를 이은 것이다.
type CoverageEndpoint struct {
	ID, Method, URL     string
	QueryKeys, BodyKeys []string
	// PathParams는 경로 틀 자산(작업 74)의 값 조각 이름이다. 구체 끝점은 비어 있다.
	PathParams []string
}

// coverageEndpointKinds는 시험 범위에 올리는 끝점 종류다. 서버가 그리는 페이지는 그 자체가 입력 표면이라 넣는다. 스크립트
// 번들은 입력 표면이 아니라 빼고, 앞으로 생길 새 종류도 시험 대상인지 정하기 전까지 넣지 않는다.
var coverageEndpointKinds = map[string]bool{"page": true, "api": true, "form": true}

// coverageStaticExts는 시험 범위에서 빼는 정적 자원 확장자다. 진단 WebFetch가 거부하는 목록(agent e2HTTPWebFetchStaticExts)과
// 같다. 브라우저가 받은 스타일·이미지도 api 종류로 들어와서(12/9 crAPI 2차) 종류만으로는 가를 수 없다.
var coverageStaticExts = map[string]bool{
	".js": true, ".mjs": true, ".cjs": true, ".css": true, ".map": true,
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".svg": true,
	".webp": true, ".avif": true, ".ico": true, ".bmp": true,
	".woff": true, ".woff2": true, ".ttf": true, ".otf": true, ".eot": true,
	".wasm": true, ".mp4": true, ".webm": true, ".mp3": true, ".wav": true, ".ogg": true,
}

func coverageStaticPath(p string) bool {
	return coverageStaticExts[strings.ToLower(path.Ext(p))]
}

// CoverageEndpoints는 진단 단계에서 고른 범위 안 끝점 가운데 시험 범위에 올릴 것이다(작업 68). 그 밖 유형 목표 확인은 작업의
// endpoint 자산만 분모로 봤는데, 그 자산은 Worker가 insert_assets로 직접 올린 것뿐이었다. 그래서 탐색이 찾아 모델에게 준
// 끝점이 시험 기록 없이 남아도 목표가 닫혔다(12/9 crAPI 2차: 탐색 API 55개 중 25개만 자산, 회원 가입·쿠폰·주문·보고서
// 내려받기 등 입력 표면 11개가 빠짐). 범위 선택을 기다리는 동안에는 선택이 바뀔 수 있어 비운다. 모델에게 주는 고른 끝점
// 목록(modelEndpointsLocked)과 같은 선택 기준이고, 길이 상한으로 모델 목록에서 빠진 끝점도 넣는다(허용 범위는 같다).
func (c *Controller) CoverageEndpoints() []CoverageEndpoint {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.poisoned || c.record.Snapshot.Stage != "diagnosing" {
		return nil
	}
	var out []CoverageEndpoint
	for _, e := range c.record.Snapshot.Endpoints {
		if !e.Selected || !e.InScope || !coverageEndpointKinds[e.Kind] || coverageStaticPath(e.Path) {
			continue
		}
		out = append(out, CoverageEndpoint{
			ID: e.ID, Method: e.Method, URL: c.origin + e.Path,
			QueryKeys: append([]string(nil), e.QueryKeys...),
			BodyKeys:  append([]string(nil), e.BodyKeys...),
		})
	}
	// 자동 모드는 발견한 경로 틀도 시험 범위에 올린다(작업 74). 틀의 값 조각에 넣은 요청은 그 틀 자산의 요청으로 맞춰진다
	// (agent coveragePathMatches의 틀 조각). 구체 끝점 하나만 자산이면 그 이름 조각 자리를 시험하지 않아도 범위가 닫힌다.
	for _, t := range c.diagnosisPathTemplatesLocked() {
		if coverageStaticPath(t.Path) {
			continue
		}
		out = append(out, CoverageEndpoint{
			ID: endpointID(c.origin, t.Method, t.Path), Method: t.Method, URL: c.origin + t.Path,
			QueryKeys:  append([]string(nil), t.QueryKeys...),
			BodyKeys:   append([]string(nil), t.BodyKeys...),
			PathParams: pathTemplateParamNames(t.Path),
		})
	}
	return out
}
