package claimverify

import "strings"

// Capability는 행동 능력 하나의 지원·허용 상태다. 지원(구현돼 있음)과 허용(이 설치에서 쓸 수 있음)은 따로다. 지원한다고 모든
// 대상에서 쓸 권한이 생기지 않고, 허용돼도 행동마다 운영자 승인과 E② 검사를 지나야 송신된다.
type Capability struct {
	Name      string `json:"name"`
	Supported bool   `json:"supported"`
	Enabled   bool   `json:"enabled"`
	Reason    string `json:"reason,omitempty"`
}

// 능력이 막힌 사유다.
const (
	ReasonWriteContract      = "write_action_requires_isolated_environment_contract"
	ReasonMethodUnsupported  = "action_method_unsupported"
	ReasonBodyUnsupported    = "request_body_unsupported"
	ReasonDynamicUnsupported = "dynamic_input_unsupported"
)

// 읽기 메서드다. 읽기라고 안전하다고 가정하지 않는다(GET도 상태를 바꿀 수 있음): 승인된 읽기 범위·운영자 승인·E② 검사를 그대로 지난다.
var readMethods = map[string]bool{"GET": true, "HEAD": true}

// 쓰기 메서드다. 운영 대상 데이터 오염을 막는 안전 계약(소유한 격리 시험 환경·복구·결과 불명 처리)이 팀에서 정해지기 전까지
// 지원하지 않는다. 취약점 유형에 따라 예외로 열지 않는다.
var writeMethods = map[string]bool{"POST": true, "PUT": true, "PATCH": true, "DELETE": true}

// MethodCapability는 요청 메서드 능력이다.
func MethodCapability(method string) Capability {
	m := strings.ToUpper(strings.TrimSpace(method))
	switch {
	case m != method:
		return Capability{Name: method, Reason: ReasonMethodUnsupported}
	case readMethods[m]:
		return Capability{Name: m, Supported: true, Enabled: true}
	case writeMethods[m]:
		return Capability{Name: m, Reason: ReasonWriteContract}
	}
	return Capability{Name: method, Reason: ReasonMethodUnsupported}
}

// Capabilities는 모델에게 알리는 행동 능력 목록이다. 지원하지 않는 능력도 이유와 함께 알려 모델이 한계로 적게 한다.
func Capabilities() []Capability {
	return []Capability{
		MethodCapability("GET"), MethodCapability("HEAD"),
		{Name: "POST/PUT/PATCH/DELETE", Reason: ReasonWriteContract},
		{Name: "request_body", Reason: ReasonBodyUnsupported},
		{Name: "value_from_previous_response", Reason: ReasonDynamicUnsupported},
		{Name: "query_parameters", Supported: true, Enabled: true},
		{Name: "headers_accept_accept_language_x_requested_with", Supported: true, Enabled: true},
	}
}
