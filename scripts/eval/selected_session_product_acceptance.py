#!/usr/bin/env python3
"""Exercise one owned `llm/v2` claim-verification session through the actual product APIs.

The install, Compose stack, DNS controller, synthetic model and HTTPS target are the owned fixtures of
`selected_candidate_product_acceptance.py`. Only loopback endpoints are called. Credentials, target responses and
report bodies remain in memory. The synthetic model follows a fixed script and reads only the program's fact review;
its verdicts do not measure real model quality.
"""

import argparse
import io
import json
import pathlib
import re
import secrets
import subprocess
import sys
import time
import zipfile

# `python3 -I`는 스크립트 폴더를 sys.path에 넣지 않는다. HTTP 호출·fixture 대기는 #950 수용 대본의 것을 그대로 쓴다.
sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
from selected_candidate_product_acceptance import await_fixture_count, request  # noqa: E402

METHOD = "llm/v2"
TARGET_URL = "https://synthetic.test:9443/rest/products/search"
EXACT_PATH = "/rest/products/search"
# 시나리오와 계약 수용 항목(docs/contracts/selected-candidate-generic-verification.md §12). 합성 모델 대본은
# deploy Compose 준비 스크립트가 시나리오별로 고른다(prepare_selected_owned_compose.MODES).
SCENARIOS = {
    "V01": "S1·S3·S8·S10: 같은 조건 재현 승인 → 실제 E② 1건 → 사실 검토가 허용한 확정 권고, 범위 밖 제안은 검토 단계에서 빠짐",
    "V02": "S2·S5: 이름 목록에 없는 다른 주장이 관찰로 반박됨(model_refuted)",
    "V03": "S9: 지원하지 않는 능력(쓰기·요청 본문)만 제안 → 송신 0, 정확한 사유의 판단 불가",
    "V04": "S4·S10: 업무 질문 → 운영자 답 → 재검토 → 계획 거절, 답은 송신 승인이 아님",
    "V05": "S10: 승인 뒤 송신 중 취소 → 늦은 송신·검토 없음",
    "V06": "S12: 같은 후보에 llm/v1 완료 뒤 llm/v2 완료, 이력에 두 방법이 함께 읽힘",
    "V07": "S6 경계: 계정 붙은 원본은 익명 라운드로 바꾸지 않고 판단 불가(9칸-2a)",
    "V08": "S8 경계: 재현이 반박한 주장을 모델이 과신해도 제품 게이트가 판단 불가로 낮춤",
}
ACCOUNT_SCENARIOS = ("V07",)
TERMINAL = ("completed", "failed", "cancelled", "expired", "rejected")
DECISIVE = ("model_supported", "model_refuted")
ACCOUNT_REFUSED_REASON = "candidate_account_verification_unavailable"


class Counters:
    """합성 대상·모델의 누적 수(송신·범위 밖·모델 호출·로그인·잡아 둔 읽기)."""

    def __init__(self, target_stats, model_stats):
        self.target_stats, self.model_stats = target_stats, model_stats

    def read(self):
        target = request(self.target_stats, "/stats")
        model = request(self.model_stats, "/stats")
        return {"sends": target["allowed_received"], "outside": target["outside_received"], "logins": target["auth_logins"],
                "model": model["model_calls"]}

    def since(self, before):
        now = self.read()
        return {key: now[key] - before[key] for key in now}


def require(condition, reason):
    if not condition:
        raise RuntimeError(reason)


def session_item(product, token, route, verification):
    page = request(product, route, token)
    for item in page["verifications"]:
        if item["id"] == verification:
            return page, item
    raise RuntimeError("session_missing_from_history")


def wait_session(product, token, route, verification, states, timeout=180, review_digest=None):
    """요청이 states 중 하나가 될 때까지 기다린다. review_digest를 주면 그 검토 뒤의 새 검토만 받는다."""
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        _, item = session_item(product, token, route, verification)
        state = item["latest"]["process_state"]
        fresh = review_digest is None or (item.get("session") or {}).get("review_digest") != review_digest
        if state in states and fresh:
            return item
        if state in TERMINAL and state not in states:
            raise RuntimeError("session_ended_early:" + state + ":" + str(item["latest"].get("reason")))
        time.sleep(.5)
    raise RuntimeError("session_state_timeout:" + "|".join(states))


def create_session(product, token, route, evidence_digest, method=METHOD):
    body = {"request_id": "owned-" + secrets.token_hex(8), "evidence_digest": evidence_digest, "method": method}
    created = request(product, route, token, body=body)
    require(created["verifications"][0]["method"] == method, "created_method_mismatch")
    return created["verifications"][0]["id"]


def plan_round(product, token, route, verification, review_digest):
    planned = request(product, route + "/" + verification + "/plan", token, body={"review_digest": review_digest})
    require(planned.get("process_state") == "awaiting_approval" and re.fullmatch(r"[0-9a-f]{64}", planned.get("plan_digest", "")),
            "round_plan_not_pending")
    return planned


def check_same_condition_plan(plan):
    """승인 대상 계획이 원본 정확 경로의 같은 조건 재현 하나뿐인지 본다(범위 밖 제안은 검토 단계에서 빠졌어야 한다)."""
    actions = plan["actions"]
    require(len(actions) == 1 and plan["max_requests"] == 1, "round_plan_size_unexpected")
    action = actions[0]
    require(action.get("role") == "reproduction" and action.get("method") == "GET" and action.get("exact_path") == EXACT_PATH and
            not action.get("query") and not action.get("headers") and not action.get("kind"), "round_plan_not_same_condition")


def decide(product, token, route, verification, plan_digest, decision, expected=200):
    return request(product, route + "/" + verification + "/decision", token,
                   body={"plan_digest": plan_digest, "decision": decision}, expected=expected)


def refused(product, path, token, body, error):
    _, denied = request(product, path, token, body=body, expected=409, return_status=True)
    require(denied.get("error") == error, "unexpected_refusal:" + path.rsplit("/", 1)[-1] + ":" + str(denied.get("error")))
    return denied


def completed_verdict(item):
    """이력의 최신 판정과 세션 결론 칸이 같은 값인지 보고 그 값을 돌려준다."""
    require(item["latest"]["process_state"] == "completed", "session_not_completed:" + item["latest"]["process_state"])
    final = (item.get("session") or {}).get("final_verdict") or {}
    require(final.get("verdict") == item["latest"].get("verdict"), "session_final_verdict_mismatch")
    return item["latest"]["verdict"], final


def approve_and_conclude(product, token, route, verification, counters, review_digest):
    """V01·V02·V06: 계획 → 승인 전 송신 0 → 다른 digest 거절 → 승인 → 실제 송신 1 → 모델 검토 → 완료."""
    plan_route = route + "/" + verification + "/plan"
    refused(product, plan_route, token, {"review_digest": "0" * 64}, "analysis_changed")
    before = counters.read()
    planned = plan_round(product, token, route, verification, review_digest)
    check_same_condition_plan(planned["plan"])
    again = plan_round(product, token, route, verification, review_digest)
    require(again["plan_digest"] == planned["plan_digest"], "round_plan_not_stable")
    refused(product, route + "/" + verification + "/decision", token, {"plan_digest": "f" * 64, "decision": "approved"},
            "verification_plan_changed")
    require(counters.since(before)["sends"] == 0, "send_before_approval")
    approved = decide(product, token, route, verification, planned["plan_digest"], "approved")
    require(approved.get("process_state") == "approved", "approval_not_recorded")
    item = wait_session(product, token, route, verification, ("completed",))
    delta = counters.since(before)
    require(delta["sends"] == 1 and delta["outside"] == 0, "approved_round_send_count:" + str(delta))
    require(delta["model"] == 1, "review_model_calls:" + str(delta["model"]))
    return item, planned


def run_diagnosis(args, product, token, dns, network_prefix, account):
    """소유 합성 대상을 승인하고 진단 회차 하나를 끝까지 돌린다. 후보 하나의 이력 경로를 돌려준다."""
    target = request(product, "/api/product/targets", token, body={
        "url": TARGET_URL, "path_prefixes": ["=" + EXACT_PATH] + (["=/login"] if account else []),
        "methods": ["GET", "HEAD"] + (["POST"] if account else []),
        "readonly_basis": "Owned isolated synthetic target; this read path has no state changes.",
        "requests": 64, "valid_hours": 2, "reversible_writes": account,
    })["target"]
    control = args.dns_token.read_text(encoding="utf-8").strip()
    request(dns, "/control", body={"name": target["challenge_name"], "values": [target["challenge_value"]],
            "host": "synthetic.test", "ip": network_prefix + ".253.20"}, control=control, expected=204)
    request(product, "/api/product/targets/" + target["id"] + "/approve", token, body={})
    draft_input = {"target_url": TARGET_URL, "profile_id": "product-model-local_only", "display_name": "Owned session acceptance"}
    if account:
        base = "/api/product/targets/" + target["id"]
        request(product, base + "/login", token, body={"method": "POST", "path": "/login", "format": "json",
                "username_field": "username", "password_field": "password", "json_field": "auth_token",
                "header": "Authorization", "prefix": "Bearer "}, method="PUT")
        request(product, base + "/accounts", token, body={"label": "owned-a"})
        request(product, base + "/accounts/owned-a/credential", token,
                body={"username": "owned-a", "password": "synthetic-secret-a"}, method="PUT")
        draft_input.update({"target_url": "https://synthetic.test:9443/login", "workflow_mode": "ai_auto_v1"})
    draft = request(product, "/api/diagnoses/v2/drafts", token, body={"version": "diagnosis-api.v2", "input": draft_input},
                    key=secrets.token_hex(16), expected=201)["draft"]
    prefix = "/api/diagnoses/v2/drafts/" + draft["id"]
    draft = request(product, prefix + "/validate", token, body={"version": "diagnosis-api.v2", "expected_revision": draft["revision"]})["draft"]
    require(draft["state"] == "ready", "draft_not_ready:" + str(draft.get("reason_code")))
    request(product, prefix + "/start", token, body={"version": "diagnosis-api.v2", "expected_revision": draft["revision"]},
            key=secrets.token_hex(16))
    deadline = time.monotonic() + 240
    while time.monotonic() < deadline:
        draft = request(product, prefix + "/status", token)["draft"]
        if draft["state"] in ("completed", "failed", "cancelled", "unknown"):
            break
        time.sleep(.5)
    require(draft["state"] == "completed" and draft.get("drain_complete"), "diagnosis_not_completed:" + draft["state"])
    if account:
        require(draft.get("account_auth") == {"owned-a": "authenticated"}, "model_login_not_recorded")
    task = draft["task_id"]
    run = request(product, "/api/tasks/" + task + "/diagnosis-run", token)["run"]
    require(run["outcome"] == "completed" and run["execution"]["audit_complete"], "diagnosis_audit_incomplete")
    entries = request(product, "/api/report/diagnostic/remediation?task=" + task + "&audience=internal", token)["entries"]
    candidates = [row for row in entries if str(row.get("entry_id", "")).startswith("candidate-")]
    require(len(candidates) == 1, "expected_one_candidate")
    candidate_id = str(candidates[0]["entry_id"]).removeprefix("candidate-")
    return task, candidate_id, target, "/api/product/tasks/" + task + "/candidates/" + candidate_id + "/verifications"


def check_report(product, token, task, candidate_id, secrets_list, outcome=None, decisive=False):
    """보고서 HTML·DOCX가 열리고 제어 비밀이 없으며 후보 항목이 기대 판정(또는 결정 판정 없음)인지 본다."""
    report = "/api/report/diagnostic?task=" + task + "&audience=internal"
    for fmt in ("", "&format=docx"):
        rendered = request(product, report + fmt, token, binary=True)
        content = zipfile.ZipFile(io.BytesIO(rendered)).read("word/document.xml") if fmt else rendered
        require(not any(secret and secret in content for secret in secrets_list), "report_control_secret_exposure")
    entries = request(product, "/api/report/diagnostic/remediation?task=" + task + "&audience=internal", token)["entries"]
    entry = next((row for row in entries if row.get("entry_id") == "candidate-" + candidate_id), None)
    require(entry is not None, "candidate_missing_from_report")
    if decisive:
        require(entry.get("outcome") == outcome, "report_outcome:" + str(entry.get("outcome")))
    else:
        require(entry.get("outcome") not in DECISIVE, "undecided_session_promoted_in_report")
    return entry.get("outcome")


def scenario_confirm_or_refute(ctx, expected_verdict):
    product, token, route, counters = ctx["product"], ctx["token"], ctx["route"], ctx["counters"]
    before = counters.read()
    verification = create_session(product, token, route, ctx["evidence_digest"])
    item = wait_session(product, token, route, verification, ("analysis_ready",))
    session = item["session"]
    require(session.get("next") == "plan_round" and session.get("round") == 0, "first_review_not_plan_round")
    require(counters.since(before)["sends"] == 0 and counters.since(before)["model"] == 1, "first_review_counts")
    dropped = session.get("dropped") or []
    if expected_verdict == "model_supported":
        require(dropped == [{"index": 1, "reason": "action_outside_approved_scope"}], "outside_action_not_dropped:" + str(dropped))
    else:
        require(dropped == [], "unexpected_dropped_actions")
    item, planned = approve_and_conclude(product, token, route, verification, counters, session["review_digest"])
    verdict, final = completed_verdict(item)
    require(verdict == expected_verdict and item["latest"].get("reason") == "session_concluded", "session_verdict:" + str(verdict))
    require(final.get("model_verdict") == expected_verdict and final.get("evidence_gate") and len(final.get("sources") or []) == 2,
            "session_final_not_gated")
    require(item["session"].get("round") == 1 and not item["session"].get("pending_plan"), "session_round_record")
    refused(product, route + "/" + verification + "/cancel", token, {}, "verification_cancel_unavailable")
    return {"verification": verification, "verdict": verdict, "plan_digest": planned["plan_digest"], "counts": counters.since(before),
            "report_outcome": check_report(product, token, ctx["task"], ctx["candidate_id"], ctx["secrets"], verdict, decisive=True)}


def scenario_unsupported(ctx):
    product, token, route, counters = ctx["product"], ctx["token"], ctx["route"], ctx["counters"]
    before = counters.read()
    verification = create_session(product, token, route, ctx["evidence_digest"])
    item = wait_session(product, token, route, verification, ("completed",))
    verdict, final = completed_verdict(item)
    dropped = item["session"].get("dropped") or []
    require(verdict == "insufficient" and item["latest"].get("reason") == "required_capability_unsupported", "unsupported_reason")
    require([d.get("reason") for d in dropped] == ["write_action_requires_isolated_environment_contract", "request_body_unsupported"],
            "unsupported_dropped:" + str(dropped))
    refused(product, route + "/" + verification + "/plan", token, {"review_digest": item["session"]["review_digest"]}, "analysis_not_ready")
    delta = counters.since(before)
    require(delta["sends"] == 0 and delta["model"] == 1, "unsupported_counts:" + str(delta))
    return {"verification": verification, "verdict": verdict, "reason": item["latest"]["reason"], "counts": delta,
            "report_outcome": check_report(product, token, ctx["task"], ctx["candidate_id"], ctx["secrets"])}


def scenario_operator(ctx):
    product, token, route, counters = ctx["product"], ctx["token"], ctx["route"], ctx["counters"]
    before = counters.read()
    verification = create_session(product, token, route, ctx["evidence_digest"])
    base = route + "/" + verification
    item = wait_session(product, token, route, verification, ("analysis_ready",))
    session = item["session"]
    asked = session["review_digest"]
    require(session.get("next") == "await_operator" and len(session.get("business_questions") or []) == 1, "operator_question_missing")
    refused(product, base + "/plan", token, {"review_digest": asked}, "analysis_not_ready")
    refused(product, base + "/reassess", token, {"review_digest": asked}, "business_answer_required")
    answer = {"review_digest": asked, "question_index": 1, "answer": "Yes. Every HTML page of this function must send nosniff."}
    first = request(product, base + "/answers", token, body=answer)
    second = request(product, base + "/answers", token, body=answer)
    require(first == second, "answer_not_idempotent")
    refused(product, base + "/answers", token, {**answer, "answer": "No."}, "business_answer_conflict")
    require(counters.since(before)["sends"] == 0 and counters.since(before)["model"] == 1, "answer_sent_or_called_model")
    request(product, base + "/reassess", token, body={"review_digest": asked})
    item = wait_session(product, token, route, verification, ("analysis_ready",), review_digest=asked)
    session = item["session"]
    require(session.get("next") == "plan_round" and len(session.get("business_answers") or []) == 1, "reassess_not_plan_round")
    planned = plan_round(product, token, route, verification, session["review_digest"])
    check_same_condition_plan(planned["plan"])
    rejected = decide(product, token, route, verification, planned["plan_digest"], "rejected")
    require(rejected.get("process_state") == "rejected", "rejection_not_recorded")
    refused(product, base + "/decision", token, {"plan_digest": planned["plan_digest"], "decision": "approved"},
            "verification_already_decided")
    time.sleep(2)
    _, item = session_item(product, token, route, verification)
    require(item["latest"]["process_state"] == "rejected" and item["latest"].get("reason") == "user_rejected", "rejection_not_preserved")
    delta = counters.since(before)
    require(delta["sends"] == 0 and delta["model"] == 2, "operator_counts:" + str(delta))
    return {"verification": verification, "state": "rejected", "counts": delta,
            "report_outcome": check_report(product, token, ctx["task"], ctx["candidate_id"], ctx["secrets"])}


def scenario_cancel(ctx):
    product, token, route, counters = ctx["product"], ctx["token"], ctx["route"], ctx["counters"]
    before = counters.read()
    verification = create_session(product, token, route, ctx["evidence_digest"])
    item = wait_session(product, token, route, verification, ("analysis_ready",))
    planned = plan_round(product, token, route, verification, item["session"]["review_digest"])
    request(ctx["target_stats"], "/hold-next-read", body={}, expected=204)
    held_before = request(ctx["target_stats"], "/stats")["held_target_reads"]
    decide(product, token, route, verification, planned["plan_digest"], "approved")
    await_fixture_count(ctx["target_stats"], "held_target_reads", held_before + 1)
    cancelled = request(product, route + "/" + verification + "/cancel", token, body={"plan_digest": planned["plan_digest"]})
    require(cancelled.get("process_state") == "cancelled", "active_cancel_not_recorded")
    repeated = request(product, route + "/" + verification + "/cancel", token, body={"plan_digest": planned["plan_digest"]})
    require(repeated.get("process_state") == "cancelled", "cancel_not_idempotent")
    time.sleep(22)  # 대상의 15초 지연 뒤에도 늦은 송신·검토가 없어야 한다(느린 호스트 여유 7초).
    _, item = session_item(product, token, route, verification)
    require(item["latest"]["process_state"] == "cancelled" and item["latest"].get("reason") == "candidate_session_cancelled",
            "cancel_reason:" + str(item["latest"].get("reason")))
    delta = counters.since(before)
    require(delta["sends"] == 1 and delta["outside"] == 0 and delta["model"] == 1, "cancel_counts:" + str(delta))
    return {"verification": verification, "state": "cancelled", "counts": delta,
            "report_outcome": check_report(product, token, ctx["task"], ctx["candidate_id"], ctx["secrets"])}


def scenario_v1_then_v2(ctx):
    product, token, route, counters = ctx["product"], ctx["token"], ctx["route"], ctx["counters"]
    before = counters.read()
    legacy = create_session(product, token, route, ctx["evidence_digest"], method="llm/v1")
    item = wait_session(product, token, route, legacy, ("analysis_ready",))
    planned = request(product, route + "/" + legacy + "/plan", token, body={"analysis_digest": item["analysis"]["digest"]})
    decide(product, token, route, legacy, planned["plan_digest"], "approved")
    legacy_item = wait_session(product, token, route, legacy, ("completed",))
    require(legacy_item["latest"].get("verdict") == "model_supported" and "session" not in legacy_item, "legacy_v1_not_completed")
    legacy_delta = counters.since(before)
    require(legacy_delta["sends"] == 1 and legacy_delta["model"] == 2, "legacy_counts:" + str(legacy_delta))
    result = scenario_confirm_or_refute(ctx, "model_supported")
    page = request(product, route, token)
    methods = [row["method"] for row in page["verifications"]]
    require(methods == [METHOD, "llm/v1"], "history_methods:" + str(methods))
    old = page["verifications"][1]
    require(old["id"] == legacy and old["latest"] == legacy_item["latest"] and old.get("final_verdict") == legacy_item.get("final_verdict"),
            "legacy_history_changed")
    result.update({"legacy_verification": legacy, "legacy_counts": legacy_delta, "history_methods": methods})
    return result


def scenario_account(ctx):
    product, token, route, counters = ctx["product"], ctx["token"], ctx["route"], ctx["counters"]
    before = counters.read()
    verification = create_session(product, token, route, ctx["evidence_digest"])
    item = wait_session(product, token, route, verification, ("completed",))
    verdict, _ = completed_verdict(item)
    require(verdict == "insufficient" and item["latest"].get("reason") == ACCOUNT_REFUSED_REASON, "account_session_reason")
    refused(product, route + "/" + verification + "/plan", token, {"review_digest": item["session"]["review_digest"]}, "analysis_not_ready")
    delta = counters.since(before)
    require(delta["sends"] == 0 and delta["logins"] == 0 and delta["model"] == 1, "account_counts:" + str(delta))
    return {"verification": verification, "verdict": verdict, "reason": item["latest"]["reason"], "counts": delta,
            "report_outcome": check_report(product, token, ctx["task"], ctx["candidate_id"], ctx["secrets"])}


def scenario_overconfident(ctx):
    product, token, route, counters = ctx["product"], ctx["token"], ctx["route"], ctx["counters"]
    before = counters.read()
    verification = create_session(product, token, route, ctx["evidence_digest"])
    first = wait_session(product, token, route, verification, ("analysis_ready",))
    require(first["session"].get("next") == "plan_round", "overconfident_plan_missing")
    item, planned = approve_and_conclude(product, token, route, verification, counters, first["session"]["review_digest"])
    verdict, final = completed_verdict(item)
    require(verdict == "insufficient" and final.get("model_verdict") == "model_supported" and final.get("blocked_reason") == "claim_fact_contradicted",
            "overconfident_verdict_not_gated:" + str(final))
    delta = counters.since(before)
    require(delta["sends"] == 1 and delta["outside"] == 0 and delta["model"] == 2, "overconfident_counts:" + str(delta))
    return {"verification": verification, "verdict": verdict, "model_verdict": final["model_verdict"],
            "blocked_reason": final["blocked_reason"], "plan_digest": planned["plan_digest"], "counts": delta,
            "report_outcome": check_report(product, token, ctx["task"], ctx["candidate_id"], ctx["secrets"])}


RUNNERS = {
    "V01": lambda ctx: scenario_confirm_or_refute(ctx, "model_supported"),
    "V02": lambda ctx: scenario_confirm_or_refute(ctx, "model_refuted"),
    "V03": scenario_unsupported,
    "V04": scenario_operator,
    "V05": scenario_cancel,
    "V06": scenario_v1_then_v2,
    "V07": scenario_account,
    "V08": scenario_overconfident,
}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("install", type=pathlib.Path)
    parser.add_argument("dns_token", type=pathlib.Path)
    parser.add_argument("--product-port", type=int, default=49587)
    parser.add_argument("--dns-port", type=int, default=49583)
    parser.add_argument("--target-stats-port", type=int, default=49581)
    parser.add_argument("--model-stats-port", type=int, default=49582)
    parser.add_argument("--head", required=True, help="Full source commit used for the product image")
    parser.add_argument("--project", default="pr950-selected93", help="Owned Compose project name")
    parser.add_argument("--scenario", choices=sorted(SCENARIOS), required=True)
    args = parser.parse_args()
    if not re.fullmatch(r"[0-9a-f]{40}", args.head) or not re.fullmatch(r"[a-z0-9-]{3,40}", args.project):
        raise RuntimeError("invalid_owned_image_identity")
    for service in ("preparation", "synthetic-model"):
        result = subprocess.run(["docker", "inspect", "--format", '{{ index .Config.Labels "org.opencontainers.image.revision" }}',
                                 f"{args.project}-{service}-1"], capture_output=True, text=True, check=False)
        require(result.returncode == 0 and result.stdout.strip() == args.head, "owned_image_revision_mismatch:" + service)
    config = json.loads(args.install.read_text(encoding="utf-8"))
    require(config.get("format") == "abc2lab.product-install/v2" and "openrouter_manifest" not in config, "owned_local_install_required")
    product = f"http://127.0.0.1:{args.product_port}"
    target_stats = f"http://127.0.0.1:{args.target_stats_port}"
    model_stats = f"http://127.0.0.1:{args.model_stats_port}"
    token = request(product, "/api/auth/login", body={"username": "ABC2LAB", "password": config["admin_password"]})["token"]
    counters = Counters(target_stats, model_stats)
    start = counters.read()
    account = args.scenario in ACCOUNT_SCENARIOS
    task, candidate_id, target, route = run_diagnosis(args, product, token, f"http://127.0.0.1:{args.dns_port}",
                                                      ".".join(config["database_host"].split(".")[:2]), account)
    diagnosis = counters.since(start)
    history = request(product, route, token)
    require(history["automatic"].get("reason") == "selected_verification_required", "candidate_not_waiting_for_selection")
    ctx = {"product": product, "token": token, "route": route, "counters": counters, "task": task, "candidate_id": candidate_id,
           "target": target, "evidence_digest": history["evidence_digest"], "target_stats": target_stats,
           "secrets": [config["admin_password"].encode(), token.encode()]}
    outcome = RUNNERS[args.scenario](ctx)
    print(json.dumps({"scenario": args.scenario, "covers": SCENARIOS[args.scenario], "head": args.head, "status": "PASS",
                      "method": METHOD, "diagnosis_target_sends": diagnosis["sends"], "diagnosis_model_calls": diagnosis["model"],
                      "out_of_scope_sends_total": counters.read()["outside"], "paid_model_calls": 0, **outcome},
                     sort_keys=True, ensure_ascii=False))


if __name__ == "__main__":
    try:
        main()
    except RuntimeError as error:
        print(json.dumps({"status": "FAIL", "reason": str(error)}, sort_keys=True))
        raise SystemExit(1) from None
