package followup

// 계획 거절 단계(PrepareDetail): 같은 사유(예: original_request_unavailable)를 내는 검사가 여럿이라, 서버 로그에서 어느 검사에서
// 거절했는지 가르려고 검사마다 이름을 둔다. API·결과 이력에는 나가지 않는다.
const (
	StepVerdictNotConfirmed      = "verdict_not_confirmed"
	StepDeclarationUnverified    = "declaration_unverified"
	StepTypeNotDeclared          = "type_not_declared"
	StepTypeNotConfirmable       = "type_not_confirmable"
	StepDeclarationPairInvalid   = "declaration_pair_invalid"
	StepOriginalAccountUnknown   = "original_account_unknown"
	StepAccountRevisionChanged   = "account_revision_changed"
	StepCreateIDFieldMissing     = "create_id_field_missing"
	StepCreatedObjectConflict    = "created_object_conflict"
	StepCreatedObjectMissing     = "created_object_missing"
	StepCreatedObjectNeedsEscape = "created_object_needs_escape"
	StepReadPathInvalid          = "read_path_invalid"
	StepScopeNotAllowed          = "scope_not_allowed"
	// 읽기 기반 확정 갈래
	StepReadNotComparable         = "read_not_comparable"
	StepReadQueryID               = "read_query_id"
	StepReadDirectionMissing      = "read_direction_missing"
	StepReadDirectionPairMismatch = "read_direction_pair_mismatch"
	StepReadObjectPathCount       = "read_object_path_count"
	StepReadObjectPathShape       = "read_object_path_shape"
	StepReadObjectIDNeedsEscape   = "read_object_id_needs_escape"
	// 인증 없이 열림 확정(결정안 unauthenticated-owner-data-decision §3-6)은 세션 없는 조회까지 다시 봐야 고쳐짐을 말할 수 있다.
	// 세션 없는 조회는 읽기 기반 계획에만 있으므로, 읽기 기반 실행 기록이 없는 인증 없이 열림 확정은 계획을 만들지 않는다.
	StepAnonymousOpenNotSupported = "anonymous_open_not_supported"
)

// PlanSteps는 PrepareDetail이 낼 수 있는 거절 단계 전부다(이름이 겹치지 않는지 시험이 본다).
var PlanSteps = []string{
	StepVerdictNotConfirmed, StepDeclarationUnverified, StepTypeNotDeclared, StepTypeNotConfirmable, StepDeclarationPairInvalid,
	StepOriginalAccountUnknown, StepAccountRevisionChanged, StepCreateIDFieldMissing, StepCreatedObjectConflict, StepCreatedObjectMissing,
	StepCreatedObjectNeedsEscape, StepReadPathInvalid, StepScopeNotAllowed,
	StepReadNotComparable, StepReadQueryID, StepReadDirectionMissing, StepReadDirectionPairMismatch, StepReadObjectPathCount,
	StepReadObjectPathShape, StepReadObjectIDNeedsEscape, StepAnonymousOpenNotSupported,
}
