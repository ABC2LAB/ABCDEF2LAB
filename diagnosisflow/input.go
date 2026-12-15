package diagnosisflow

import (
	"encoding/json"
	"net/url"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

const MaxProjectionBytes = 48 << 10 // Leaves room for the 64KiB IPC envelope.

func normalizedMethod(method string) string {
	if len(method) > 7 {
		return "UNKNOWN"
	}
	switch strings.ToUpper(method) {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS":
		return strings.ToUpper(method)
	}
	return "UNKNOWN"
}

// maxPathBytes는 대상 경로의 인코딩된 표기(EscapedPath) 길이 상한이다.
const maxPathBytes = 128

func canonicalPath(u *url.URL) (string, bool) {
	if u == nil || !utf8.ValidString(u.Path) || u.RawPath != "" || strings.Contains(u.Path, "%") {
		return "", false
	}
	for _, r := range u.Path {
		if unicode.IsControl(r) || r == '\\' {
			return "", false
		}
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	if len(path) > maxPathBytes || !strings.HasPrefix(path, "/") || strings.Contains(path, "//") {
		return "", false
	}
	for _, p := range strings.Split(u.Path, "/") {
		if p == "." || p == ".." {
			return "", false
		}
	}
	return path, true
}

// diagnosisPath는 진단 단계 요청 경로를 한 번만 풀어 검사한다(2026-11-16 사용자 결정, 통제 경계 변경이라 이동찬 리뷰).
// 경로 조각은 흔한 주입 지점이라 인코딩한 값(따옴표·공백·세미콜론 등)을 막으면 진단 능력이 깎인다(VAmPI 실제 회차:
// E②가 승인 규칙으로 맞춘 GET /users/v1/<값> 요청이 여기서만 거부됨). 크롤·발견은 canonicalPath 그대로 엄격하다.
//
// decoded는 한 번 푼 경로로, 대상이 실제로 처리하는 경로라 범위·제외·위험 단어를 이것으로 본다. canonical은 decoded를
// Go 기본 규칙으로 다시 인코딩한 표기로 decoded와 1:1이다. 크롤이 저장한 끝점 경로(canonicalPath)와 같은 표기라 끝점
// 대조·결과 불명 기억 키에 쓴다. 그래서 같은 경로를 인코딩만 달리 보내도(%2D와 -) 같은 기억을 공유한다.
//
// 거부: 두 번 인코딩(푼 조각에 %가 남음), 조각 경계를 바꾸는 인코딩한 slash, 역슬래시, 제어 문자, 점 조각(;매개변수를
// 뗀 이름 포함), 인코딩한 점, 빈 조각(//), UTF-8 아님. 이 집합은 E② requestPath가 막는 것을 모두 포함한다
// (diagnosisflow 허용 ⊆ E② 허용, 차등 시험 TestDiagnosisEncodedPathAllowsAreWithinE2). 길이 상한은 지금처럼 인코딩된
// 표기에 건다: 보내는 표기(E②·대상이 보는 것)와 끝점·기억에 쓰는 정규 표기 둘 다 넘으면 안 된다. 풀린 경로는 인코딩된
// 표기보다 길 수 없어 따로 재지 않는다.
func diagnosisPath(u *url.URL) (canonical, decoded string, ok bool) {
	escaped := u.EscapedPath()
	if escaped == "" {
		escaped = "/"
	}
	// 점은 인코딩할 이유가 없는 문자이고 E②도 모든 %2e를 막는다. 여기서 받으면 E②보다 넓어진다.
	if len(escaped) > maxPathBytes || !strings.HasPrefix(escaped, "/") || strings.Contains(strings.ToLower(escaped), "%2e") {
		return "", "", false
	}
	segments := strings.Split(escaped, "/")
	for i, raw := range segments {
		segment, err := url.PathUnescape(raw)
		if err != nil || !utf8.ValidString(segment) {
			return "", "", false
		}
		// 한 번 푼 조각에 %가 남으면 두 번 인코딩(%252f → %2f)이다. 대상이 한 번 더 풀면 검사한 경로와 달라진다.
		if strings.Contains(segment, "%") {
			return "", "", false
		}
		// 인코딩한 slash는 조각 경계를, 역슬래시는 일부 서버의 경로 구분을 바꿔 범위 검사와 대상 해석이 갈린다.
		if strings.ContainsAny(segment, "/\\") {
			return "", "", false
		}
		for _, r := range segment {
			if unicode.IsControl(r) {
				return "", "", false
			}
		}
		// 경로 매개변수(;...)를 떼는 서버는 "..;"를 점 조각으로 풀어 승인 접두 밖으로 간다(E②와 같은 규칙).
		name, _, _ := strings.Cut(segment, ";")
		if segment == "." || segment == ".." || name == "." || name == ".." {
			return "", "", false
		}
		segments[i] = segment
	}
	decoded = strings.Join(segments, "/")
	if strings.Contains(decoded, "//") {
		return "", "", false
	}
	canonical = (&url.URL{Path: decoded}).EscapedPath()
	if len(canonical) > maxPathBytes {
		return "", "", false
	}
	return canonical, decoded, true
}

func boundedStatus(status int) int {
	if status >= 100 && status <= 599 {
		return status
	}
	return 0
}

func stripObservationDetail(e *Endpoint) {
	e.Request, e.Response, e.QueryKeys, e.BodyKeys, e.ContentType = "", "", nil, nil, ""
	e.CallRef, e.ObservationError, e.Transport, e.ExplorationSessionRef, e.ExplorationSeq = "", "", "", "", 0
}

// projectionKeepRank는 공개 투영이 끝점을 덜 때 남기는 순서다(클수록 오래 남는다). 고른 끝점 → 범위 안에서 사용자 모드가
// 고를 수 있는 끝점(Command selection과 같은 조건: 읽기 확인 끝점, 또는 쓰기 승인이 있으면 blocked가 아닌 끝점) → 범위 안 →
// 방문 → 관찰 근거 → API 순이다. 범위 밖·추정·정적 자원 끝점이 먼저 빠진다(계약: 미방문 범위 밖보다 적격 범위 안을 우선
// 보존). writes는 그 회차의 쓰기 승인(Snapshot.ReversibleWrites)이다.
func projectionKeepRank(e Endpoint, writes bool) int {
	rank := 0
	if e.Selected {
		rank += 32
	}
	if e.InScope {
		rank += 8
		if e.Change == "attested_read" || writes && e.Change != "blocked" {
			rank += 16
		}
	}
	if e.Visited {
		rank += 4
	}
	if (e.DiscoveryConfidence == "observed" || !inferredSource(e.Source)) && !coverageStaticPath(e.Path) {
		rank += 2
	}
	if e.Kind == "api" {
		rank++
	}
	return rank
}

// dropProjectionEndpoints는 투영 목록에서 over 바이트 이상을 덜어 낸다. 남기는 순서가 낮은 끝점부터, 같은 순서면 나중에
// 받은 끝점부터 뺀다. 남은 끝점의 순서는 그대로다. 뺀 수는 투영의 projection_omitted에만 남는다: 엔진 목록(선택·E② 판정·
// 모델 목록·시험 범위)은 이 투영과 따로 있어 그대로다(2026-12-14 Juice Shop 회차에서 48KiB 화면 투영이 진단 대상 끝점을
// 67개 자름). 뺄 끝점이 없으면 거짓이다.
func dropProjectionEndpoints(s *Snapshot, over int) bool {
	if len(s.Endpoints) == 0 || over <= 0 {
		return false
	}
	order := make([]int, len(s.Endpoints))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		ra, rb := projectionKeepRank(s.Endpoints[order[a]], s.ReversibleWrites), projectionKeepRank(s.Endpoints[order[b]], s.ReversibleWrites)
		if ra != rb {
			return ra < rb
		}
		return order[a] > order[b]
	})
	drop := map[int]bool{}
	for _, i := range order {
		if over <= 0 {
			break
		}
		raw, _ := json.Marshal(s.Endpoints[i])
		over -= len(raw) + 1 // 배열 원소 하나와 쉼표 하나
		drop[i] = true
	}
	kept := make([]Endpoint, 0, len(s.Endpoints)-len(drop))
	for i, e := range s.Endpoints {
		if !drop[i] {
			kept = append(kept, e)
		}
	}
	s.Endpoints = kept
	s.Counts.ProjectionOmitted += uint64(len(drop))
	return true
}

// Only optional observation detail is trimmed first. Scope, selected IDs and command
// receipts stay intact; clipping is explicit and never grants authority. When the
// endpoint list alone still exceeds the projection, low-priority endpoints leave the
// projection only (dropProjectionEndpoints); the engine list keeps them.
func compactProjection(s Snapshot) Snapshot {
	size := func() int { raw, _ := json.Marshal(s); return len(raw) }
	for size() > MaxProjectionBytes {
		s.DetailTruncated = true
		switch {
		case len(s.Activity) > 0:
			s.Activity = s.Activity[:len(s.Activity)-1]
		case len(s.Plan) > 0:
			s.Plan = s.Plan[:len(s.Plan)-1]
		case len(s.Events) > 0:
			s.Events = s.Events[1:]
		default:
			changed := false
			for i := range s.Endpoints {
				e := &s.Endpoints[i]
				if e.Request != "" || e.Response != "" {
					e.Request = ""
					e.Response = ""
					changed = true
				}
			}
			// 그래도 넘으면 보고된 요청 모양(이름 목록)을 지운다. 범위·선택에는 쓰지 않는 보조 정보다.
			if !changed {
				for i := range s.Endpoints {
					e := &s.Endpoints[i]
					if len(e.QueryKeys) > 0 || len(e.BodyKeys) > 0 || e.ContentType != "" {
						e.QueryKeys, e.BodyKeys, e.ContentType = nil, nil, ""
						changed = true
					}
				}
			}
			// 그래도 넘으면 관찰 세부(호출 참조·관찰 오류·전송 방식·탐색 세션 참조)를 지운다. 범위·선택·크롤 문서 기준
			// (From)에는 쓰지 않는다.
			if !changed {
				for i := range s.Endpoints {
					e := &s.Endpoints[i]
					if e.CallRef != "" || e.ObservationError != "" || e.Transport != "" || e.ExplorationSessionRef != "" || e.ExplorationSeq != 0 {
						stripObservationDetail(e)
						changed = true
					}
				}
			}
			// 그래도 넘으면 투영 목록에서만 끝점을 뺀다(엔진 목록은 그대로).
			if !changed && !dropProjectionEndpoints(&s, size()-MaxProjectionBytes) {
				return s
			}
		}
	}
	return s
}
