package responseevidence

import "slices"

// TrackedHeaders는 근거가 있음·없음을 기록하는 응답 헤더 이름 목록이다(정렬된 사본). 이 목록 밖의 헤더는 근거에 남지 않으므로
// 관찰 술어가 그 헤더의 유무를 묻지 못한다. 범용 검증 엔진이 관찰 기능 목록을 이 추출기에서 그대로 가져가려고 둔다.
func TrackedHeaders() []string {
	out := slices.Clone(securityHeaders)
	slices.Sort(out)
	return out
}

// SignalCodes는 추출기가 기록할 수 있는 고정 오류 신호 코드다(정렬된 사본). 응답 문구의 일부가 고정 패턴과 맞았다는 관찰일 뿐
// 취약점 판정이 아니다.
func SignalCodes() []string {
	out := make([]string, 0, len(signalPatterns))
	for _, p := range signalPatterns {
		out = append(out, p.code)
	}
	if !slices.Contains(out, SignalStackTraceField) {
		out = append(out, SignalStackTraceField)
	}
	slices.Sort(out)
	return out
}
