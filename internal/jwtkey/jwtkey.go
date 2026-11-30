// Package jwtkey는 jwt.key 파일 내용에서 관리 API 토큰 서명 값을 꺼내는 한 곳이다. 서버(server/auth.go의 두 읽기와 보내기 전
// 검사 목록)와 보내기 전 검사 합성 대상(cmd/product-fixture protected-echo-target)이 같은 함수로 읽어 같은 값을 쓴다.
package jwtkey

import "bytes"

// MinBytes는 서명 값의 하한이다(새로 만들 때 32바이트 이상).
const MinBytes = 32

// SigningKeyOf는 파일 내용의 앞뒤 공백을 뺀 값이다. MinBytes보다 짧으면 false다. 돌려주는 값은 사본이다.
func SigningKeyOf(body []byte) ([]byte, bool) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) < MinBytes {
		return nil, false
	}
	return bytes.Clone(trimmed), true
}
