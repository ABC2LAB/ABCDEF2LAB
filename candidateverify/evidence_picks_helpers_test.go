package candidateverify

// 시험 도우미(작업 73 D5): 고르기 결과가 호출당 하나에서 후보당 하나(EvidencePicks)로 바뀌어, 호출 하나에 후보 하나인 기존 시험을
// 그대로 읽게 한다.

// pickAt은 호출 ref에서 고른 근거 시도가 정확히 하나일 때 그것이다.
func pickAt(p EvidencePicks, ref string) (EvidencePick, bool) {
	if len(p.ByCall[ref]) != 1 {
		return EvidencePick{}, false
	}
	return p.ByCall[ref][0], true
}

// picksOf는 호출 → 근거 시도 하나 모양을 EvidencePicks로 바꾼다.
func picksOf(m map[string]EvidencePick) EvidencePicks {
	out := EvidencePicks{ByCall: map[string][]EvidencePick{}, Shared: map[int64]bool{}}
	for ref, pick := range m {
		out.ByCall[ref] = []EvidencePick{pick}
	}
	return out
}

// pickCount는 고른 근거 시도 수다.
func pickCount(p EvidencePicks) int {
	n := 0
	for _, picks := range p.ByCall {
		n += len(picks)
	}
	return n
}

// pickOf는 pickAt의 값만이다(없으면 빈 값).
func pickOf(p EvidencePicks, ref string) EvidencePick {
	pick, _ := pickAt(p, ref)
	return pick
}
