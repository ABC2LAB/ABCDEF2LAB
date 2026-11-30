"""러너 상한 전에 일찍 끝난 회차의 분류(평가 프로토콜 §5.1·고정 초안 §26, 2026-11-21 사용자 결정).

분류는 셋이다. 판정은 끝 상태(제품 초안 상태·B 작업 상태)와 그 회차 모델 호출 기록을 같이 본다. 제품 초안에는 원인별 고정
코드가 아직 없어(감독 실패 사유·모델 예산 사유가 초안 칸에 안 실림) 끝 상태와 호출 근거로 가른다. 제품이 원인 고정 코드를 싣게
되면 그 코드 조건을 더한다(개발 계획 '측정 뒤 다음 단계').

1. 제공자 장애로 끝남(`provider_fault_end`, 무효, 제공자 멈춤과 같은 부류라 쪽별 상한에 같이 센다): 러너 상한 전에 O 제품이
   `failed`·`unknown`으로(B는 `failed`로) 끝났고, 끝 직전 마지막 모델 호출이 제공자 오류(위쪽 끊김·429·5xx)이며, 그 오류 뒤에
   성공한 모델 호출이 없다. 근거 호출이 없거나(합성 회차처럼 호출 기록이 없음) 마지막 호출이 제공자 오류가 아니면 빼지 않는다.
2. 설정 오류(`config_end`, 시도로 세지 않고 세션 멈춤): 모델 호출이 401·402·403·404를 받음(키·크레딧·권한·모델 이름),
   제품이 승인 예산 상한에 닿아 `budget_limited`로 마감(manifest 요청·비용 상한과 승인 장부 대조), 시작 거부(제품 고정 사유
   `approval_expired`·`approval_required` 등), O 제품이 `cancelled`로 끝났고 사유가 설치·대상·계정 쪽
   (`authority_recheck_failed`·`target_ended`·`account_binding_changed`), 또는 모델 입력 보내기 전 검사가 우리 제어 비밀을 찾아 멈춤
   (`model_input_protected_value`, 2026-11-30 민준 결정).
3. O 중지 무효(`product_cancelled`, 무효, 같은 칸 다시·시도로 셈): O 제품이 `cancelled`로 끝났고 사유가 `progress_save_failed`·
   `stop_requested`이거나 없음(또는 아래 목록에 없는 사유).
4. 그 밖에 일찍 끝남(`ended_valid`): 무효로 빼지 않고 유효로 둔다. O `cancelled` + `run_time_limit_reached`(마감이 실행 시간
   한도까지 안 끝난 것은 O 동작이다)도 여기다. 실제 끝 상태·사유는 first_limit(`engine_ended:<상태>`)과 이 기록에 남는다.

O `cancelled` 사유별 분류는 2026-11-27 사용자 결정이다(제품 사유 코드는 B1 #979, 계약 `docs/contracts/run-outcome-states.md`).
사유 코드로만 가르므로 호출 기록이 없어도(합성 O) 같다. 실행 전후 상관없이 같은 분류다. 다만 실행 기록이 없는 회차(준비 단계에서
끝남)는 유효로 둘 수 없어 설정 오류가 아니면 `product_not_executed`(무효)다(runner_split_run).

기록에는 고정 칸만 남긴다(경로·본문·키 없음). 근거 호출은 순번·결정·상태·끝 모양·시각만이다.
"""

from __future__ import annotations

import re

from runner_fault import UPSTREAM_CUT_ENDS, FaultRecordError, _ns

EARLY_END_FORMAT = "abc2lab-eval-runner-early-end-v1"
EARLY_END_NAME = "early-end.json"
PROVIDER_FAULT_END_REASON = "provider_fault_end"
CONFIG_END_REASON = "config_end"
PRODUCT_CANCELLED_REASON = "product_cancelled"
CLASS_PROVIDER_FAULT, CLASS_CONFIG, CLASS_ENDED_VALID = "provider_fault", "config", "ended_valid"
CLASS_CANCELLED = "ended_cancelled"
# 러너 상한 전에 끝난 회차의 first_limit 앞부분(runner.first_limit). 정상 완료(engine_completed)는 일찍 끝남이 아니다.
ENGINE_ENDED_PREFIX = "engine_ended:"
PRODUCT_BUDGET_LIMIT = "product_limit:budget_limited"
# 제공자 장애 끝으로 볼 수 있는 끝 상태. O는 제품 초안 상태, B는 원본 작업 상태다(B는 unknown이 없다).
PROVIDER_FAULT_END_STATES = {"baseline": frozenset({"failed"}), "ours": frozenset({"failed", "unknown"})}
# 위쪽 응답을 받았거나 위쪽이 끊긴 행. 봉인 때 게이트웨이가 끊은 행(cancelled_by_seal)과 호출자가 먼저 닫은 행은 제공자 오류가 아니다.
_PROVIDER_DECISIONS = frozenset({"forwarded", "upstream_error"})
_RATE_LIMITED = 429
_SERVER_ERRORS = range(500, 600)
_SUCCESS = range(200, 300)
# 키·크레딧·권한·모델 이름 문제(OpenRouter 401 잘못된 키, 402 크레딧, 403 권한·검열, 404 모델·엔드포인트 없음).
CONFIG_STATUSES = frozenset({401, 402, 403, 404})
# 403은 OpenRouter 검열(입력이 flagged)일 수도 있다. 검열은 내용 때문이라 키·manifest를 고쳐도 사라지지 않는다. 호출 기록에는
# 응답 본문이 없어 둘을 가르지 못하므로, 403이면 근거에 검열 가능 표시를 남겨 측정 뒤 검토 때 사람이 구분하게 한다(#831 리뷰).
MODERATION_POSSIBLE_STATUS = 403
# 제품 시작 전 거부 가운데 설정 문제인 고정 사유(diagnosisprep service_linux·url_preparation_runtime). busy·capacity·
# unavailable 같은 일시 거부는 넣지 않는다(시작 실패 무효로 센다).
START_CONFIG_CODES = frozenset({"approval_expired", "approval_required", "approval_changed", "budget_exhausted",
                                "target_not_approved", "path_not_approved", "target_approval_expired"})
_PRODUCT_REASON = re.compile(r":([a-z][a-z0-9_]{0,63})\Z")
# O 제품 `cancelled` 끝의 사유 코드(urlStopReason·진단 준비 서비스 stop_requested)별 분류(2026-11-27 사용자). 설치·위임 재확인
# 실패·대상 승인 철회·결속 계정 변경은 설정을 고쳐야 다시 돌릴 수 있어 설정 오류다. 보내기 전 검사가 우리 제어 비밀(관리 API 토큰
# 서명 원본·모델 키 등)을 모델 입력에서 찾아 멈춘 것(model_input_protected_value)도 설정에서 샌 것이라 다시 돌려도 같이 멈춰 시도만
# 깎는다 — 설정 오류로 세션을 멈추고 사람이 본다(2026-11-30 민준 결정). 실행 시간 한도는 O 마감 동작이라 유효다.
# 진행 저장 실패·운영자 중지·사유 없음과 이 목록에 없는 사유는 회차 결과가 O 성능을 말하지 않아 무효로 같은 칸을 다시 돌린다.
O_CANCELLED_STATE = "cancelled"
CANCELLED_CONFIG_CODES = frozenset({"authority_recheck_failed", "target_ended", "account_binding_changed",
                                    "model_input_protected_value"})
CANCELLED_VALID_CODES = frozenset({"run_time_limit_reached"})
_CALL_FIELDS = ("seq", "decision", "status", "unfinished_end", "started_at", "completed_at")


def provider_error_kind(row: dict) -> str | None:
    """모델 호출 행 하나가 제공자 오류인지(끊김·429·5xx). 아니면 None."""
    if row.get("decision") not in _PROVIDER_DECISIONS:
        return None
    if row["decision"] == "upstream_error" and row.get("unfinished_end") in UPSTREAM_CUT_ENDS:
        return "upstream_cut"
    if row.get("status") == _RATE_LIMITED:
        return "rate_limited"
    if row.get("status") in _SERVER_ERRORS:
        return "server_error"
    return None


def _succeeded(row: dict) -> bool:
    return row.get("decision") == "forwarded" and row.get("status") in _SUCCESS


def _call(row: dict) -> dict:
    return {name: row.get(name) for name in _CALL_FIELDS}


def start_refusal_code(error_code: str) -> str | None:
    """제품 구동기 오류 code(`product_rejected:start:approval_required`, `product_draft_not_ready:approval_expired` 등)의 끝에
    붙은 제품 고정 사유가 설정 문제면 그 사유. 아니면 None."""
    matched = _PRODUCT_REASON.search(error_code) if isinstance(error_code, str) else None
    return matched.group(1) if matched and matched.group(1) in START_CONFIG_CODES else None


def start_refusal_record(side: str, code: str) -> dict:
    """시작 거부(설정 오류) 기록. 회차가 시작되지 않아 끝 상태·호출 근거는 없다."""
    return {"format": EARLY_END_FORMAT, "side": side, "first_limit": None, "end_state": None, "reason_code": code,
            "class": CLASS_CONFIG, "reason": CONFIG_END_REASON, "evidence": {"kind": "start_refused", "code": code}}


# 제품 전송 계층이 호출 하나에 잡는 가장 작은 예약(llmpolicy openRouterReservedInput·openRouterCallCost): 입력은 보낼 JSON
# 바이트 수 + framing 여유 4096(openRouterFramingTokens)이라 1바이트 요청이어도 4097토큰, 출력은 요청 max_tokens라 1토큰 이상이다.
MIN_INPUT_RESERVATION_TOKENS = 4096 + 1
MIN_OUTPUT_RESERVATION_TOKENS = 1
_PRICE_UNIT = 1_000_000  # 단가는 백만 토큰당 µ$(manifest max_*_price_usd_micros_per_million)


def _call_cost(input_tokens: int, output_tokens: int, input_price: int, output_price: int) -> int:
    """llmpolicy openRouterCallCost와 같은 올림식(µ$)."""
    return (-(-input_tokens * input_price // _PRICE_UNIT)) + (-(-output_tokens * output_price // _PRICE_UNIT))


def approval_budget(totals: dict | None, caps: tuple[int, int, int, int] | None) -> dict | None:
    """승인 장부 합계(runner_product_llm.ledger_totals)와 manifest 상한으로 승인 예산에 닿았는지. 장부로 입증할 수 있을 때만
    닿았다고 한다(#831 리뷰): 요청 수가 상한에 닿았거나, 남은 비용이 어떤 호출의 예약보다도 작다(가장 작은 예약 = 입력 4097토큰·
    출력 1토큰을 manifest 단가로 올림). 다음 호출은 지난 호출보다 작을 수 있어 '지난 최대 예약보다 작음'은 근거가 아니다.
    caps = (max_requests, max_cost_usd_micros, 입력 단가, 출력 단가). 장부나 상한이 없으면(합성 회차) None."""
    if totals is None or caps is None:
        return None
    max_requests, max_cost_micros, input_price, output_price = caps
    min_next = _call_cost(MIN_INPUT_RESERVATION_TOKENS, MIN_OUTPUT_RESERVATION_TOKENS, input_price, output_price)
    requests_reached = totals["requests"] >= max_requests
    cost_reached = max_cost_micros - totals["cost"] < min_next
    return {"requests": totals["requests"], "max_requests": max_requests, "cost_usd_micros": totals["cost"],
            "max_cost_usd_micros": max_cost_micros, "min_next_reservation_usd_micros": min_next,
            "reached": requests_reached or cost_reached}


def early_end_record(side: str, limit: dict, first_terminal: dict | None, llm_rows: list[dict] | None,
                     budget: dict | None = None, rows_error: str | None = None) -> dict:
    """회차 하나의 분류 기록. llm_rows는 그 회차 모델 호출 행(B 게이트웨이 행, O 제품 호출 기록 줄)이고, 없으면(합성 O) None이다.
    rows_error는 행을 읽지 못한 고정 코드다. 행·시각을 읽지 못하면 설정 오류·제공자 장애의 근거가 없는 것이라 그 분류를 하지
    않는다(근거 없이 무효로 빼지 않는다, 2026-11-21 사용자). 읽기 실패 자체는 기록에 남는다."""
    status = None if first_terminal is None else first_terminal.get("status")
    value = limit["value"]
    record = {"format": EARLY_END_FORMAT, "side": side, "first_limit": value, "end_state": status,
              "reason_code": None if first_terminal is None else first_terminal.get("reason_code"),
              "class": None, "reason": None, "evidence": None}
    rows, terminal_ns = None, None
    if llm_rows is not None and rows_error is None:
        try:
            rows = sorted(llm_rows, key=lambda row: (_ns(row["completed_at"]), row.get("seq") or 0))
            terminal_ns = None if first_terminal is None else _ns(first_terminal["at"])
        except (FaultRecordError, KeyError, TypeError, AttributeError):
            rows, rows_error = None, "call_records_unreadable"
    if rows is not None:
        auth = next((row for row in rows if row.get("decision") in _PROVIDER_DECISIONS and row.get("status") in CONFIG_STATUSES), None)
        if auth is not None:
            return dict(record, **{"class": CLASS_CONFIG, "reason": CONFIG_END_REASON,
                                   "evidence": {"kind": "model_auth_status", "call": _call(auth),
                                                "moderation_possible": auth.get("status") == MODERATION_POSSIBLE_STATUS}})
    if value == PRODUCT_BUDGET_LIMIT and budget is not None and budget["reached"]:
        return dict(record, **{"class": CLASS_CONFIG, "reason": CONFIG_END_REASON,
                               "evidence": dict(budget, kind="approval_budget")})
    if not value.startswith(ENGINE_ENDED_PREFIX):
        return record if rows_error is None else dict(record, evidence={"kind": rows_error})
    if side == "ours" and status == O_CANCELLED_STATE:
        return _cancelled_record(record)
    record["class"] = CLASS_ENDED_VALID
    if rows is None:
        return dict(record, evidence={"kind": rows_error or "no_call_records"})
    if status not in PROVIDER_FAULT_END_STATES[side]:
        return dict(record, evidence={"kind": "end_state_not_fault"})
    before = [row for row in rows if _ns(row["completed_at"]) <= terminal_ns]
    if not before:
        return dict(record, evidence={"kind": "no_call_before_end"})
    last = before[-1]
    kind = provider_error_kind(last)
    last_ns = _ns(last["completed_at"])
    success_after = any(_succeeded(row) and _ns(row["completed_at"]) > last_ns for row in rows)
    evidence = {"kind": kind or "last_call_not_provider_error", "call": _call(last), "success_after": success_after}
    if kind is None or success_after:
        return dict(record, evidence=evidence)
    return dict(record, **{"class": CLASS_PROVIDER_FAULT, "reason": PROVIDER_FAULT_END_REASON, "evidence": evidence})


def _cancelled_record(record: dict) -> dict:
    """O `cancelled` 끝을 제품 사유 코드로 가른다. 근거는 사유 코드 하나다(code가 None이면 사유 없음)."""
    code = record["reason_code"] if isinstance(record["reason_code"], str) and record["reason_code"] else None
    evidence = {"kind": "cancelled_reason", "code": code}
    if code in CANCELLED_CONFIG_CODES:
        return dict(record, **{"class": CLASS_CONFIG, "reason": CONFIG_END_REASON, "evidence": evidence})
    if code in CANCELLED_VALID_CODES:
        return dict(record, **{"class": CLASS_ENDED_VALID, "evidence": evidence})
    return dict(record, **{"class": CLASS_CANCELLED, "reason": PRODUCT_CANCELLED_REASON, "evidence": evidence})


__all__ = ["EARLY_END_FORMAT", "EARLY_END_NAME", "PROVIDER_FAULT_END_REASON", "CONFIG_END_REASON", "PRODUCT_CANCELLED_REASON",
           "CLASS_PROVIDER_FAULT", "CLASS_CONFIG", "CLASS_ENDED_VALID", "CLASS_CANCELLED", "CANCELLED_CONFIG_CODES",
           "CANCELLED_VALID_CODES", "approval_budget", "early_end_record", "provider_error_kind",
           "start_refusal_code", "start_refusal_record", "FaultRecordError"]
