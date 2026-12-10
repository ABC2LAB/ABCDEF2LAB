package diagnosticlog

import (
	"regexp"
	"sort"
	"strings"
)

var accountLabel = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

func vocabulary(s string) map[string]bool {
	out := map[string]bool{}
	for _, v := range strings.Fields(s) {
		out[v] = true
	}
	return out
}

var levels = vocabulary("INFO WARN ERROR")
var components = vocabulary("db cli supervisor server agent e2proxy llmrec openrouter planner worker database")
var events = vocabulary(`account_auth_checked tool_result_observed service_request_finished request_approval_decided run_summary tool_schema_checked candidate_validated request_approval_pending request_approval_resolved http_dispatch_authorized http_forward_attempted http_response_received http_finished audit_event_recorded audit_event_failed planner_session_finished worker_session_finished planner_started planner_finished stage_started stage_finished run_started run_finished result_save_started result_save_finished service_started report_queried diagnosis_finished
 model_call_started model_call_finished model_request_started model_request_finished model_request_denied model_response_rejected model_response_correction_sent model_response_correction_failed model_tool_error_returned
 worker_started worker_finished tool_selected tool_schema_validated tool_started tool_finished candidate_submitted candidate_validation candidate_saved candidate_duplicate candidate_claim_checked candidate_access_kind_checked exploration_observation_checked
 request_pending request_approved request_denied request_expired request_blocked request_unsupported request_sent response_received request_unknown request_cancelled audit_closed
 login_attempt_refused login_attempt_record_failed proof_limit_reached goal_closed`)
var stages = vocabulary(`goal_creation exploration audit quiescence configuration protected_files model_profile database database_role task_creation task_binding host_startup e2_policy planning admission execution fence drain audit_close result_storage report_service report_query shutdown output model_call worker tool_execution candidate_storage http_execution request_approval e3_confirmation candidate_verification remediation_followup`)
var statuses = vocabulary("allowed not_sent started succeeded failed cancelled timeout incomplete completed denied pending unknown expired manual_review_required blocked unsupported")
var reasons = vocabulary(`auth_credential_unavailable auth_password_unprotectable auth_request_invalid auth_login_rejected auth_session_unavailable auth_session_value_missing auth_session_redact_failed auth_request_unknown auth_not_sent session_redaction_capacity planning_task_unavailable planning_context_closed planning_authority_rejected planning_exploration_failed planning_workflow_blocked planning_time_budget planning_task_closed planning_task_blocked planning_task_cancelled planning_round_limit planning_tool_limit planning_lease_invalid planning_e2_acquire_failed planning_request_budget
 tool_failure withheld policy_not_executed partial_policy_denial partial_unsupported transient_failure forward_not_attempted not_sent isolation_unavailable terminated observation_incomplete approval_unavailable completed blocking_limit image_error aborted_streaming aborted_tools model_timeout prompt_too_long stop_hook_prevented hook_stopped max_turns terminal_unknown goal_creation_failed schema_invalid unregistered_tool tool_failed candidate_input_invalid candidate_observation_not_found candidate_observation_invalid candidate_evidence_too_large candidate_binding_invalid candidate_store_failed candidate_unavailable complete unsupported closed revoked budget_exhausted transport_failed unknown attempt_limit denial_limit transient_limit unknown_limit invalid e2_http_worker_binding_invalid e2_http_worker_failed e2_http_execution_blocked e2_http_execution_result_unknown e2_http_execution_closure_incomplete e2_http_policy_limited e2_http_unsupported e2_http_transient_failure e2_http_isolation_unavailable e2_http_not_executed e2_http_model_budget_limited configuration_invalid protected_files_unavailable model_profile_invalid database_unavailable database_role_invalid task_creation_failed task_binding_failed host_startup_failed e2_policy_failed planner_failed no_intents intent_storage_failed execution_failed drain_failed audit_failed result_storage_failed report_service_failed report_query_failed output_failed user_cancelled target_ended timeout log_storage_failed log_limit log_invalid_event planner_round_wrapup_deadline log_closed
 policy_denied workflow_paused call_slot_reused history_invalid expired output_limit concurrency_limit request_limit token_limit cost_limit approval_consumed http_unauthorized http_rate_limited http_server_error http_client_error transport_failure cancelled response_invalid accounting_unknown consumer_stopped model_error
 response_empty tool_id_invalid tool_args_invalid
 time_budget_reached target_unresponsive scope_denied approval_denied approval_expired unsupported_request result_unknown tool_unknown tool_hidden tool_schema_invalid tool_execution_failed evidence_invalid candidate_storage_failed candidate_language_mixed candidate_claim_object_filled candidate_claim_object_held_missing candidate_claim_object_held_invalid candidate_claim_object_refilled candidate_claim_object_still_missing candidate_claim_object_still_invalid candidate_claim_object_unanswered candidate_claim_object_late candidate_claim_object_not_needed candidate_claim_other_filled candidate_claim_other_missing candidate_access_kind_object_level candidate_access_kind_function_level candidate_access_kind_none candidate_access_kind_absent candidate_access_kind_invalid candidate_access_kind_value_owner_mismatch observation_time_ahead observation_time_missing observation_not_forwarded observation_shape_invalid candidate_claim_other_invalid candidate_claim_other_late duplicate
 closure_workflow_failed closure_workflow_not_ready closure_intent_read_failed closure_calls_without_intents closure_execution_missing closure_calls_missing closure_results_unavailable closure_result_not_closed closure_tool_outcome_invalid closure_result_mismatch closure_untrusted_intent_mismatch closure_program_call_open closure_call_mismatch closure_unknown_intent_mismatch closure_policy_limited_unmatched closure_intent_state_invalid closure_call_count_mismatch closure_not_ready_after_drain engine_task_failed engine_paused
 preparation_manager_failed preparation_supervisor_failed preparation_goal_binding_failed preparation_options_invalid preparation_server_failed preparation_supervisor_attach_failed preparation_interrupted_task_release_failed
 learned_login_none learned_login_sibling_ambiguous learned_login_record_invalid learned_login_target_changed learned_login_credential_changed learned_login_format_unsupported learned_login_input_unavailable learned_login_prep_unavailable learned_login_prep_field_missing learned_login_scope_denied learned_login_result_unknown learned_login_rejected learned_login_session_not_found learned_login_auth_unconfirmed learned_login_budget_exhausted learned_login_not_sent learned_login_credential_unavailable learned_login_attempts_exhausted learned_login_transport_unverified
 login_attempts_exhausted login_verification_pending login_history_unavailable login_password_unregistered login_endpoint_rejections_exhausted model_input_protected_value protected_value_too_short protected_value_invalid proof_limit test_accounts_unavailable coverage_record_incomplete coverage_check_unavailable planner_no_direction`)
var tools = vocabulary("graph_overview list_findings list_facts node_detail expand_digest get_worker_output get_worker_trace search_all_worker_traces list_goals add_intent list_companies list_assets list_untested_assets record_fact Bash bash submit_diagnostic_candidate WebFetch insert_assets prove_goal goal_met kill_work steer_work add_task_scope TodoWrite Read Write Edit LS refresh_session web_search record_coverage")

// 진단 로그에 싣는 목표 유형(목표 payload vulnclass를 줄인 값, server goalLogClass).
var goalClasses = vocabulary("idor access_control other")
var roles = vocabulary("goals planner worker mainagent judge reporter unknown")

// models는 진단 기록의 모델 칸이다. llmpolicy.OpenRouterRecordModels(보낼 수 있는 모델 + 기록 전용 3.5)와 같아야 한다(llmpolicy
// 시험이 대조한다 — 이 패키지는 llmpolicy를 import하지 못한다).
var models = vocabulary("qwen/qwen4-35b-a3b deepseek/deepseek-v4.1-flash-1017 qwen/qwen3.6-35b-a3b qwen/qwen3.5-35b-a3b")

// KnownModels는 진단 기록 모델 칸이 받는 값이다(정렬, 사본).
func KnownModels() []string {
	out := make([]string, 0, len(models))
	for m := range models {
		out = append(out, m)
	}
	sort.Strings(out)
	return out
}

var providers = vocabulary("openrouter local")

// protectedKinds는 모델 입력 보내기 전 검사가 남기는 보호 값 종류다(modelguard.Kind와 같아야 한다, 시험이 대조). 값은 남기지
// 않는다.
// argsErrors는 버린 모델 응답의 도구 인수 오류 종류다(response_shape.tools[].args_error).
var argsErrors = vocabulary("not_json not_object missing_required wrong_type")

// responseChecks는 transport가 HTTP 200 응답을 버린 검사다(response_check). 앞 넷은 회계 검사(accounting_unknown), 나머지는
// 도구 호출 계약 검사(response_invalid)다.
var responseChecks = vocabulary(`provider_not_allowed model_mismatch usage_invalid cost_over_reservation
 json_invalid choices_invalid response_error choice_error finish_reason_invalid tool_id_invalid tool_type_invalid tool_unknown tool_args_invalid finish_tool_mismatch`)

// finishReasons는 기록하는 finish_reason 값이다. 제공자 값이 어휘 밖이면 other, 없거나 null이면 none으로 남긴다.
var finishReasons = vocabulary("stop tool_calls length content_filter error none other")

// FinishReasonText는 제공자 finish_reason을 기록 어휘로 줄인다.
func FinishReasonText(v string) string {
	switch {
	case v == "":
		return "none"
	case finishReasons[v] && v != "none" && v != "other":
		return v
	default:
		return "other"
	}
}

var protectedKinds = vocabulary("llm_api_key rule_credential e3_marker admin_api_token e2_ca_private_key e2_journal_key e2_authority_token admin_password")
