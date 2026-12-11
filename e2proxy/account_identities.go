package e2proxy

// AccountIdentity는 등록 시험 계정 하나의 로그인 아이디와 그 계정 판(관찰의 request_account_ref와 같은 값)이다. 응답 속 다른 계정
// 값 신호(object_values.go)가 다른 계정의 아이디가 응답에 나왔는지 보는 데만 쓴다. 아이디는 승인 origin에 묶은 SHA-256 키로 바꿔
// 두고 원문은 두지 않는다.
type AccountIdentity struct {
	AccountRef string
	Identifier string
}

func (AccountIdentity) String() string   { return "e2proxy.AccountIdentity[protected]" }
func (AccountIdentity) GoString() string { return "e2proxy.AccountIdentity[protected]" }

// AttachAccountIdentities는 등록 시험 계정의 로그인 아이디를 이 실행의 승인 origin마다 값 키로 붙인다. Worker 첫 요청 전에 부른다.
// 다시 부르면 바꾼다. 비어 있으면 아이디 신호 없이 계정이 쓴 값만 본다.
func (e *Execution) AttachAccountIdentities(ids []AccountIdentity) {
	if e == nil {
		return
	}
	e.mu.Lock()
	seen := map[string]bool{}
	var origins []string
	for _, rule := range e.rules {
		if rule.origin == nil {
			continue
		}
		if origin := requestOrigin(rule.origin); !seen[origin] {
			seen[origin] = true
			origins = append(origins, origin)
		}
	}
	e.mu.Unlock()
	e.objectValues.attachIdentities(origins, ids)
}
