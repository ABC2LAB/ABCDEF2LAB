// Package claimverify는 선택 후보의 범용 재현 검증 엔진 핵심이다.
//
// 이 패키지는 취약점 유형 이름을 읽지 않는다. 모델이 세운 주장·가설과 그 가설을 가를 사실(관찰 술어)을 받아, 프로그램이
// 실제 관찰에서 사실을 평가하고, 판본 규칙·라운드 결정·누적 예산을 검사한다. 새 취약점 주장은 같은 술어 목록과 같은
// 평가기로 다뤄지고, 새 관찰 능력은 술어 하나로 더해져 모든 주장이 다시 쓴다.
//
// 네트워크·DB·모델을 부르지 않는다. 실제 송신은 E②, 저장·감사는 server·db가 맡고, 이 패키지는 그 결과(봉인된 관찰의
// 비민감 구조 근거)만 읽는다. 계약: docs/contracts/selected-candidate-generic-verification.md.
package claimverify

import "github.com/Autumn-27/artex/responseevidence"

// Ref는 관찰 출처 세 쌍이다. server의 선택 검증 출처 참조와 같은 모양이다.
type Ref struct {
	CallRef           string `json:"call_ref"`
	AttemptRef        string `json:"attempt_ref"`
	ObservationDigest string `json:"observation_digest"`
}

// Role은 관찰이 검증에서 맡는 자리다. 프로그램(승인 계획·저장 조건)이 정하고 모델은 정하지 않는다.
type Role string

const (
	// RoleOriginal은 후보를 만든 원본 관찰이다.
	RoleOriginal Role = "original"
	// RoleReproduction은 원본과 같은 조건(기능·입력·인증)을 독립적으로 다시 본 관찰이다.
	RoleReproduction Role = "reproduction"
	// RoleNormalControl은 같은 기능을 다른 조건(입력·헤더·인증)으로 본 정상 대조 관찰이다.
	RoleNormalControl Role = "normal_control"
	// RoleProbe는 그 밖의 보조 관찰이다. 사실 평가에 쓰지 않고 모델 입력에만 들어간다.
	RoleProbe Role = "probe"
)

// Observed는 평가기가 읽는 관찰 하나다. 요청 조건은 비민감 digest만 있다(원문 Query·헤더·본문 없음).
type Observed struct {
	Ref  Ref  `json:"ref"`
	Role Role `json:"role"`
	// Round는 관찰이 생긴 라운드다. 0은 원본 회차에 저장된 관찰, 1부터는 검증 세션 라운드다.
	Round        int                       `json:"round"`
	Method       string                    `json:"method"`
	Endpoint     string                    `json:"endpoint"`
	QueryDigest  string                    `json:"query_digest,omitempty"`
	HeaderDigest string                    `json:"header_digest,omitempty"`
	AuthContext  string                    `json:"auth_context,omitempty"`
	AccountRef   string                    `json:"account_ref,omitempty"`
	Evidence     responseevidence.Evidence `json:"response_evidence"`
}

// sameFunction은 두 관찰이 같은 기능(메서드·정확한 경로 표시)을 본 것인지다. 경로 표시가 비면 같은 기능이라 할 수 없다.
func sameFunction(a, b Observed) bool {
	return a.Method != "" && a.Method == b.Method && a.Endpoint != "" && a.Endpoint == b.Endpoint
}

// differentCondition은 같은 기능에서 요청 조건(입력·헤더·인증·계정) 중 하나라도 다른지다. 같은 조건의 반복은 대조가 아니다.
func differentCondition(a, b Observed) bool {
	return a.QueryDigest != b.QueryDigest || a.HeaderDigest != b.HeaderDigest || a.AuthContext != b.AuthContext || a.AccountRef != b.AccountRef
}
