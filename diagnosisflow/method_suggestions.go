package diagnosisflow

import "sort"

// SuggestedMethods는 진단 Planner에게 "발견한 경로에 아직 안 보낸 메서드"로 알려 줄 수 있는 이 경로의 승인 메서드다(B 12번,
// 2026-12-09). E②의 진단 단계 판정(diagnosisChangeLocked)과 같은 범위 규칙으로 고른다: 승인 메서드, 경로 접두·제외 경로·
// 위험 단어, 그리고 확인한 읽기가 아니면 되돌릴 수 있는 쓰기 승인. 그래서 목록의 요청은 E②가 범위 밖으로 막지 않을 모양이다.
// 다만 이 함수는 허용 판정이 아니며, 보낼 때마다 E②(Before)가 다시 판정한다.
//
// 자동 모드만 고른다. 사용자 승인 모드는 운영자가 고른 끝점만 보내므로 다른 메서드 제안이 송신으로 이어지지 않는다. HEAD는 GET보다
// 얻는 것이 없어서, DELETE는 되돌릴 수 없는 삭제라서 제안하지 않는다. OPTIONS는 진단 승인 메서드가 아니다.
func (c *Controller) SuggestedMethods(path string) []string {
	if c == nil || c.binding.Mode != Auto || path == "" {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, method := range c.binding.Methods {
		method = normalizedMethod(method)
		if method == "HEAD" || method == "DELETE" || method == "OPTIONS" || has(out, method) {
			continue
		}
		in, _ := c.endpointScope(method, path, "request", "diagnosis_request")
		if !in {
			continue
		}
		// 발견한 GET 폼처럼 같은 경로의 실제 끝점에 부작용 근거가 있으면
		// diagnosisChangeLocked가 읽기 분류를 possible로 좁힌다. 제안도 그 분류를 따른다.
		if e := c.requestEndpointLocked(method, path); e != nil && (!e.InScope || e.Change == "blocked") {
			continue
		}
		change, ok := c.diagnosisChangeLocked(method, path)
		if ok && (change == "attested_read" || c.binding.ReversibleWrites) {
			out = append(out, method)
		}
	}
	sort.Strings(out)
	return out
}

// PathTemplate은 경로의 객체 ID 조각(숫자·UUID·긴 16진수 등)을 종류 자리 표시로 바꾼 틀이다. 진단 단계가 끝점을 묶는 규칙과
// 같다(/users/1과 /users/2는 같은 틀).
func PathTemplate(path string) string {
	template, _ := pathTemplate(path)
	return template
}
